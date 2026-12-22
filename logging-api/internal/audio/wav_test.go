package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

const rate = 16000

func chunk(seq, run, index, count, mono int64) Chunk {
	return Chunk{Seq: seq, Run: run, FirstSampleIndex: index, SampleCount: count, SampleRate: rate, FirstSampleMono: mono}
}

func offsets(placements []Placement) []int64 {
	var out []int64
	for _, p := range placements {
		out = append(out, p.Offset)
	}
	return out
}

func TestLayout_ContiguousRun(t *testing.T) {
	layout, err := Plan([]Chunk{chunk(0, 0, 0, rate, 1_000_000), chunk(1, 0, rate, rate, 2_000_000), chunk(2, 0, 2*rate, rate, 3_000_000)})
	if err != nil {
		t.Fatal(err)
	}
	if layout.SampleRate != rate || layout.TotalSamples != 3*rate {
		t.Errorf("layout = %+v", layout)
	}
	if got := offsets(layout.Placements); len(got) != 3 || got[0] != 0 || got[1] != rate || got[2] != 2*rate {
		t.Errorf("offsets = %v", got)
	}
}

func TestLayout_MissingChunkBecomesSilenceBySampleIndex(t *testing.T) {
	// The mono stamps would put the third chunk 2.2 s in; within a run only the sample index counts
	layout, err := Plan([]Chunk{chunk(0, 0, 0, rate, 1_000_000), chunk(2, 0, 2*rate, rate, 3_200_000)})
	if err != nil {
		t.Fatal(err)
	}
	if got := offsets(layout.Placements); got[1] != 2*rate || layout.TotalSamples != 3*rate {
		t.Errorf("offsets = %v, total %d", got, layout.TotalSamples)
	}
}

func TestLayout_NewRunIsPlacedByMonoTime(t *testing.T) {
	layout, err := Plan([]Chunk{
		chunk(0, 0, 0, rate, 1_000_000),
		chunk(1, 1, 0, rate/2, 3_000_000), // mic restarted after a pause, 2 s after the first run started
		chunk(2, 1, rate/2, rate/2, 3_500_000),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := offsets(layout.Placements); got[1] != 2*rate || got[2] != 2*rate+rate/2 {
		t.Errorf("offsets = %v", got)
	}
	if layout.TotalSamples != 3*rate {
		t.Errorf("total = %d", layout.TotalSamples)
	}
}

func TestLayout_RunStartsWithLostChunk(t *testing.T) {
	// The run's first chunk (index 0) is missing: its anchor still comes from the sample index
	layout, err := Plan([]Chunk{chunk(5, 3, rate, rate, 2_000_000)})
	if err != nil {
		t.Fatal(err)
	}
	if got := offsets(layout.Placements); got[0] != 0 || layout.TotalSamples != rate {
		t.Errorf("offsets = %v, total %d", got, layout.TotalSamples)
	}
}

func TestLayout_OverlapIsTrimmed(t *testing.T) {
	layout, err := Plan([]Chunk{
		chunk(0, 0, 0, rate, 1_000_000),
		chunk(1, 1, 0, rate, 1_900_000), // starts 0.1 s before the previous run ended
	})
	if err != nil {
		t.Fatal(err)
	}
	p := layout.Placements[1]
	if p.Offset != rate || p.Skip != rate/10 || p.Samples != rate-rate/10 {
		t.Errorf("placement = %+v", p)
	}
	if layout.TotalSamples != 2*rate-rate/10 {
		t.Errorf("total = %d", layout.TotalSamples)
	}
}

func TestLayout_FullyCoveredChunkIsDropped(t *testing.T) {
	layout, err := Plan([]Chunk{chunk(0, 0, 0, 2*rate, 1_000_000), chunk(1, 1, 0, rate/2, 1_500_000)})
	if err != nil {
		t.Fatal(err)
	}
	if len(layout.Placements) != 1 || layout.TotalSamples != 2*rate {
		t.Errorf("layout = %+v", layout)
	}
}

func TestLayout_InputOrderDoesNotMatter(t *testing.T) {
	layout, err := Plan([]Chunk{chunk(1, 0, rate, rate, 2_000_000), chunk(0, 0, 0, rate, 1_000_000)})
	if err != nil {
		t.Fatal(err)
	}
	if layout.Placements[0].Seq != 0 || layout.Placements[1].Offset != rate {
		t.Errorf("placements = %+v", layout.Placements)
	}
}

func TestLayout_Errors(t *testing.T) {
	if _, err := Plan(nil); !errors.Is(err, ErrNoAudio) {
		t.Errorf("empty: %v", err)
	}
	mixed := []Chunk{chunk(0, 0, 0, rate, 1_000_000), {Seq: 1, Run: 1, SampleCount: 48000, SampleRate: 48000, FirstSampleMono: 3_000_000}}
	if _, err := Plan(mixed); err == nil {
		t.Error("mixed sample rates must fail")
	}
}

func samples(values ...int16) []byte {
	b := make([]byte, 2*len(values))
	for i, v := range values {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(v))
	}
	return b
}

func TestWriteWAV_PadsGapsAndTrimsOverlaps(t *testing.T) {
	layout := Layout{
		SampleRate:   8,
		TotalSamples: 7,
		Placements: []Placement{
			{Chunk: Chunk{Seq: 0, SampleCount: 2}, Offset: 0, Samples: 2},
			{Chunk: Chunk{Seq: 1, SampleCount: 3}, Offset: 4, Skip: 1, Samples: 2},
			{Chunk: Chunk{Seq: 2, SampleCount: 1}, Offset: 6, Samples: 1},
		},
	}
	bodies := map[int64][]byte{0: samples(1, 2), 1: samples(9, 3, 4), 2: samples(5)}

	var out bytes.Buffer
	err := WriteWAV(&out, layout, func(seqs []int64) (map[int64][]byte, error) {
		found := map[int64][]byte{}
		for _, s := range seqs {
			found[s] = bodies[s]
		}
		return found, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	wav := out.Bytes()
	if len(wav) != 44+14 || string(wav[0:4]) != "RIFF" || string(wav[8:16]) != "WAVEfmt " || string(wav[36:40]) != "data" {
		t.Fatalf("header = %q", wav[:44])
	}
	le := binary.LittleEndian
	if le.Uint32(wav[4:]) != 36+14 || le.Uint16(wav[20:]) != 1 || le.Uint16(wav[22:]) != 1 ||
		le.Uint32(wav[24:]) != 8 || le.Uint32(wav[28:]) != 16 || le.Uint16(wav[32:]) != 2 || le.Uint16(wav[34:]) != 16 ||
		le.Uint32(wav[40:]) != 14 {
		t.Errorf("header fields = %v", wav[:44])
	}
	if !bytes.Equal(wav[44:], samples(1, 2, 0, 0, 3, 4, 5)) {
		t.Errorf("data = %v", wav[44:])
	}
}

func TestWriteWAV_MissingBodyFails(t *testing.T) {
	layout := Layout{SampleRate: 8, TotalSamples: 1, Placements: []Placement{{Chunk: Chunk{Seq: 0, SampleCount: 1}, Samples: 1}}}
	err := WriteWAV(&bytes.Buffer{}, layout, func([]int64) (map[int64][]byte, error) { return map[int64][]byte{}, nil })
	if err == nil {
		t.Fatal("expected an error for a missing chunk body")
	}
}
