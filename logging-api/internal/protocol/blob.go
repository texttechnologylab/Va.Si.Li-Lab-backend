package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// BlobSchema describes a blob channel: Fields validates the record's data, Body (optional) checks the raw bytes
// against it.
type BlobSchema struct {
	Fields Schema
	Body   func(data json.RawMessage, body []byte) error
}

// int16Samples checks that an audio body holds sampleCount int16 samples.
func int16Samples(data json.RawMessage, body []byte) error {
	var meta struct {
		SampleCount int `json:"sampleCount"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		return err
	}
	if len(body) != 2*meta.SampleCount {
		return fmt.Errorf("body: expected %d bytes for %d int16 samples, got %d", 2*meta.SampleCount, meta.SampleCount, len(body))
	}
	return nil
}

// BlobChannels is the server's copy of the blob channels (LoggingProtocol.md, section 8). Blob channels are only
// accepted in blob segments, record channels only in record segments.
var BlobChannels = map[string]map[int]BlobSchema{
	// Microphone audio: int16 little-endian mono samples (stage 6)
	"audio.mic": {1: {
		Fields: Schema{
			"run":              Int, // counts mic starts within the app run; sample indexes restart with every run
			"firstSampleIndex": Int,
			"sampleCount":      Int,
			"sampleRate":       Int,
			"firstSampleMono":  Int, // client mono µs of the first sample
			"rms":              Number,
			"peak":             Number,
		},
		Body: int16Samples,
	}},

	// What this device played back from one peer, the same format; one stream per path and peer (stage 9)
	"audio.remote": {1: {
		Fields: Schema{
			"run":              Int, // counts starts of this stream; sample indexes restart with every run
			"firstSampleIndex": Int,
			"sampleCount":      Int,
			"sampleRate":       Int,
			"firstSampleMono":  Int, // client mono µs at which the first sample was played
			"rms":              Number,
			"peak":             Number,
			"path":             String, // webrtc, fallback, janus
			"peer":             String, // Ubiq peer UUID, or janus:<feed id>
		},
		Body: int16Samples,
	}},

	// Meta avatar network stream: the pose state message followed by the avatar SDK packet (stage 5)
	"avatar.stream": {1: {
		Fields: Schema{
			"lod":         String,
			"stateBytes":  Int,
			"packetBytes": Int,
		},
		Body: func(data json.RawMessage, body []byte) error {
			var meta struct {
				StateBytes  int `json:"stateBytes"`
				PacketBytes int `json:"packetBytes"`
			}
			if err := json.Unmarshal(data, &meta); err != nil {
				return err
			}
			if len(body) != meta.StateBytes+meta.PacketBytes {
				return fmt.Errorf("body: expected %d bytes, got %d", meta.StateBytes+meta.PacketBytes, len(body))
			}
			return nil
		},
	}},
}

type rawBlobRecord struct {
	rawRecord
	Bytes *int `json:"bytes"`
}

// ParseBlobSegment reads an uncompressed blob segment: the segment header line, then per record its JSON line
// (envelope, "bytes" and data) followed by exactly that many raw bytes. Validated completely, like ParseSegment;
// a ValidationError's Line is the record's position (the header is 1).
func ParseBlobSegment(r io.Reader, run string, index int, limits Limits) (*Segment, error) {
	reader := bufio.NewReader(r)
	headerLine, err := readLine(reader, limits)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, invalid(1, "empty segment")
		}
		return nil, invalid(1, "%v", err)
	}
	header, err := parseHeader(headerLine, run, index)
	if err != nil {
		return nil, err
	}

	segment := &Segment{Header: header}
	seen := map[recordKey]bool{}
	for line := 2; ; line++ {
		text, err := readLine(reader, limits)
		if errors.Is(err, io.EOF) {
			return segment, nil
		}
		if err != nil {
			return nil, invalid(line, "%v", err)
		}
		record, err := parseBlobRecord(text, line, reader, limits)
		if err != nil {
			return nil, err
		}
		key := recordKey{record.Channel, record.Seq}
		if seen[key] {
			return nil, invalid(line, "duplicate record %s seq %d", record.Channel, record.Seq)
		}
		seen[key] = true
		if len(segment.Records) >= limits.MaxRecords {
			return nil, invalid(line, "too many records (limit %d)", limits.MaxRecords)
		}
		segment.Records = append(segment.Records, record)
	}
}

// readLine returns the next line without its newline; io.EOF only at a clean end of input.
func readLine(reader *bufio.Reader, limits Limits) ([]byte, error) {
	text, err := reader.ReadBytes('\n')
	if len(text) > limits.MaxLineBytes {
		return nil, fmt.Errorf("line too long (limit %d bytes)", limits.MaxLineBytes)
	}
	if err != nil {
		if errors.Is(err, io.EOF) && len(text) > 0 {
			return nil, fmt.Errorf("incomplete line at the end")
		}
		return nil, err
	}
	return bytes.TrimSuffix(text[:len(text)-1], []byte("\r")), nil
}

func parseBlobRecord(text []byte, line int, reader io.Reader, limits Limits) (Record, error) {
	var raw rawBlobRecord
	if err := decodeStrict(text, &raw); err != nil {
		return Record{}, invalid(line, "invalid JSON record: %v", err)
	}
	record, err := envelope(raw.rawRecord, line)
	if err != nil {
		return Record{}, err
	}
	switch {
	case raw.Bytes == nil:
		return Record{}, invalid(line, "missing bytes")
	case *raw.Bytes < 0:
		return Record{}, invalid(line, "bytes must not be negative")
	case *raw.Bytes > limits.MaxBlobBytes:
		return Record{}, invalid(line, "body of %d bytes exceeds the limit of %d", *raw.Bytes, limits.MaxBlobBytes)
	}

	record.Body = make([]byte, *raw.Bytes)
	if _, err := io.ReadFull(reader, record.Body); err != nil {
		return Record{}, invalid(line, "truncated body: %v", err)
	}

	versions, ok := BlobChannels[record.Channel]
	if !ok {
		return Record{}, invalid(line, "unknown blob channel %q", record.Channel)
	}
	schema, ok := versions[record.Version]
	if !ok {
		return Record{}, invalid(line, "unknown version %d of blob channel %q", record.Version, record.Channel)
	}
	if err := schema.Fields.Validate(record.Data); err != nil {
		return Record{}, invalid(line, "%s v%d: %v", record.Channel, record.Version, err)
	}
	if schema.Body != nil {
		if err := schema.Body(record.Data, record.Body); err != nil {
			return Record{}, invalid(line, "%s v%d: %v", record.Channel, record.Version, err)
		}
	}
	return record, nil
}
