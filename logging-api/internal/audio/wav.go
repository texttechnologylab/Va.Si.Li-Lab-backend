// Package audio turns the stored chunks of one audio stream (the microphone on audio.mic, or what was heard from
// one peer on audio.remote) into one gap-padded WAV file (LoggingProtocol.md, audio.mic).
package audio

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
)

// ErrNoAudio means a session has no audio chunks.
var ErrNoAudio = errors.New("no audio")

// StreamKey names one audio stream of a session: Path "mic" for the microphone, otherwise how a peer's voice was
// heard ("webrtc", "fallback", "janus") and Peer who it came from.
type StreamKey struct {
	Path string `json:"path"`
	Peer string `json:"peer"`
}

// Mic is the session's own microphone.
var Mic = StreamKey{Path: "mic"}

// Stream summarises one audio stream of a session.
type Stream struct {
	StreamKey
	Chunks          int64 `json:"chunks"`
	FirstSampleMono int64 `json:"firstSampleMono"`
}

// Chunk is the metadata of one audio.mic or audio.remote record.
type Chunk struct {
	Seq              int64 `json:"seq"`
	Run              int64 `json:"run"`
	FirstSampleIndex int64 `json:"firstSampleIndex"`
	SampleCount      int64 `json:"sampleCount"`
	SampleRate       int64 `json:"sampleRate"`
	FirstSampleMono  int64 `json:"firstSampleMono"`
}

// Placement is where a chunk ends up in the WAV: Samples samples starting at its sample Skip are written at
// sample Offset. Skip > 0 when the chunk overlapped the audio before it.
type Placement struct {
	Chunk
	Offset              int64  `json:"offset"`
	Skip                int64  `json:"skip"`
	Samples             int64  `json:"samples"`
	FirstSampleServerUs *int64 `json:"firstSampleServerUs,omitempty"` // server UTC µs of the sample written at Offset
}

// Layout is the WAV's sample timeline; it doubles as the manifest that maps WAV samples back to chunks.
type Layout struct {
	StreamKey
	SampleRate          int64       `json:"sampleRate"`
	TotalSamples        int64       `json:"totalSamples"`
	FirstSampleMono     int64       `json:"firstSampleMono"`     // client mono µs of WAV sample 0
	FirstSampleServerUs *int64      `json:"firstSampleServerUs"` // server UTC µs of WAV sample 0, null without clock probes
	ClockVersion        int         `json:"clockVersion,omitempty"`
	Placements          []Placement `json:"placements"`
}

// MapToServer adds server times to the layout, mapped with serverUs (a clock fit of the given version).
func (l *Layout) MapToServer(serverUs func(mono int64) int64, version int) {
	first := serverUs(l.FirstSampleMono)
	l.FirstSampleServerUs = &first
	l.ClockVersion = version
	for i := range l.Placements {
		p := &l.Placements[i]
		server := serverUs(p.FirstSampleMono + p.Skip*1_000_000/l.SampleRate)
		p.FirstSampleServerUs = &server
	}
}

// Plan places chunks on one timeline. Within a mic run (sample indexes counted from that run's start) a chunk's
// position follows from its sample index alone, so the audio keeps its own clock. Each run is anchored at the
// mono time of its sample 0, relative to the earliest chunk. Gaps become silence; overlaps (a run starting before
// the previous one ended) are trimmed from the later chunk.
func Plan(chunks []Chunk) (Layout, error) {
	if len(chunks) == 0 {
		return Layout{}, ErrNoAudio
	}
	rate := chunks[0].SampleRate
	if rate <= 0 {
		return Layout{}, fmt.Errorf("invalid sample rate %d", rate)
	}

	anchors := map[int64]float64{} // run -> mono µs of its sample 0, from its earliest chunk
	earliest := map[int64]int64{}
	start := int64(math.MaxInt64)
	for _, c := range chunks {
		if c.SampleRate != rate {
			return Layout{}, fmt.Errorf("mixed sample rates %d and %d", rate, c.SampleRate)
		}
		if index, ok := earliest[c.Run]; !ok || c.FirstSampleIndex < index {
			earliest[c.Run] = c.FirstSampleIndex
			anchors[c.Run] = float64(c.FirstSampleMono) - float64(c.FirstSampleIndex)*1e6/float64(rate)
		}
		start = min(start, c.FirstSampleMono)
	}

	placed := make([]Placement, len(chunks))
	for i, c := range chunks {
		runOffset := int64(math.Round((anchors[c.Run] - float64(start)) * float64(rate) / 1e6))
		placed[i] = Placement{Chunk: c, Offset: max(0, runOffset+c.FirstSampleIndex), Samples: c.SampleCount}
	}
	sort.SliceStable(placed, func(a, b int) bool { return placed[a].Offset < placed[b].Offset })

	layout := Layout{SampleRate: rate, FirstSampleMono: start, Placements: make([]Placement, 0, len(placed))}
	for _, p := range placed {
		if overlap := layout.TotalSamples - p.Offset; overlap > 0 {
			if overlap >= p.Samples {
				continue
			}
			p.Skip, p.Offset, p.Samples = overlap, layout.TotalSamples, p.Samples-overlap
		}
		layout.Placements = append(layout.Placements, p)
		layout.TotalSamples = p.Offset + p.Samples
	}
	return layout, nil
}

// BodyLoader returns the int16 sample bytes of the chunks with the given sequence numbers.
type BodyLoader func(seqs []int64) (map[int64][]byte, error)

const loadBatch = 32

// WriteWAV writes a 16-bit mono PCM WAV of the layout, loading chunk bodies in batches so a long session is
// streamed rather than held in memory.
func WriteWAV(w io.Writer, layout Layout, load BodyLoader) error {
	dataBytes := 2 * layout.TotalSamples
	if dataBytes > math.MaxUint32-36 {
		return fmt.Errorf("audio too long for a WAV file")
	}
	header := make([]byte, 44)
	le := binary.LittleEndian
	copy(header[0:], "RIFF")
	le.PutUint32(header[4:], uint32(36+dataBytes))
	copy(header[8:], "WAVEfmt ")
	le.PutUint32(header[16:], 16)                          // fmt chunk size
	le.PutUint16(header[20:], 1)                           // PCM
	le.PutUint16(header[22:], 1)                           // mono
	le.PutUint32(header[24:], uint32(layout.SampleRate))   // sample rate
	le.PutUint32(header[28:], uint32(2*layout.SampleRate)) // byte rate
	le.PutUint16(header[32:], 2)                           // block align
	le.PutUint16(header[34:], 16)                          // bits per sample
	copy(header[36:], "data")
	le.PutUint32(header[40:], uint32(dataBytes))
	if _, err := w.Write(header); err != nil {
		return err
	}

	written := int64(0)
	silence := make([]byte, 4096)
	for start := 0; start < len(layout.Placements); start += loadBatch {
		batch := layout.Placements[start:min(start+loadBatch, len(layout.Placements))]
		seqs := make([]int64, len(batch))
		for i, p := range batch {
			seqs[i] = p.Seq
		}
		bodies, err := load(seqs)
		if err != nil {
			return err
		}
		for _, p := range batch {
			body, ok := bodies[p.Seq]
			if !ok || int64(len(body)) < 2*(p.Skip+p.Samples) {
				return fmt.Errorf("audio chunk %d is missing or too short", p.Seq)
			}
			for gap := 2 * (p.Offset - written); gap > 0; {
				n := min(gap, int64(len(silence)))
				if _, err := w.Write(silence[:n]); err != nil {
					return err
				}
				gap -= n
			}
			if _, err := w.Write(body[2*p.Skip : 2*(p.Skip+p.Samples)]); err != nil {
				return err
			}
			written = p.Offset + p.Samples
		}
	}
	return nil
}
