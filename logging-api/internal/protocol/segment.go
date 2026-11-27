// Package protocol parses and validates segment files (Va.Si.Li-Lab Documentation/LoggingProtocol.md).
package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Version is the segment format version this server understands.
const Version = 1

// Header is line 1 of a segment.
type Header struct {
	Run      string
	Index    int
	Session  string
	Device   string
	Created  int64
	Protocol int
}

// Record is one sample or signal. Data keeps the client's bytes unchanged. Body is the raw payload of a
// blob record (nil for records from a record segment).
type Record struct {
	Channel string
	Seq     int64
	Version int
	Mono    int64
	UTC     int64
	Frame   int32
	Data    json.RawMessage
	Body    []byte
}

type Segment struct {
	Header  Header
	Records []Record
}

type Limits struct {
	MaxLineBytes int
	MaxRecords   int
	MaxBlobBytes int
}

func DefaultLimits() Limits {
	return Limits{MaxLineBytes: 1 << 20, MaxRecords: 500_000, MaxBlobBytes: 16 << 20}
}

// ValidationError points at the line that made a segment invalid. The client quarantines such segments.
type ValidationError struct {
	Line    int
	Message string
}

func (e *ValidationError) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Message) }

func invalid(line int, format string, args ...any) error {
	return &ValidationError{Line: line, Message: fmt.Sprintf(format, args...)}
}

type rawHeader struct {
	Segment *struct {
		Run      *string `json:"run"`
		Index    *int    `json:"index"`
		Session  *string `json:"session"`
		Device   *string `json:"device"`
		Created  *int64  `json:"created"`
		Protocol *int    `json:"protocol"`
	} `json:"segment"`
}

type rawRecord struct {
	Channel *string         `json:"ch"`
	Seq     *int64          `json:"seq"`
	Version *int            `json:"v"`
	Mono    *int64          `json:"mono"`
	UTC     *int64          `json:"utc"`
	Frame   *int32          `json:"frame"`
	Data    json.RawMessage `json:"data"`
}

type recordKey struct {
	channel string
	seq     int64
}

// ParseSegment reads an uncompressed segment and validates it completely: header against the upload URL
// (run, index), every record's envelope, and every payload against its channel schema.
func ParseSegment(r io.Reader, run string, index int, limits Limits) (*Segment, error) {
	scanner := bufio.NewScanner(r)
	// The scanner's limit is the larger of max and the buffer's capacity, so the buffer must not exceed it
	scanner.Buffer(make([]byte, 0, min(64*1024, limits.MaxLineBytes)), limits.MaxLineBytes)

	segment := &Segment{}
	seen := map[recordKey]bool{}
	line := 0
	for scanner.Scan() {
		line++
		text := bytes.TrimSuffix(scanner.Bytes(), []byte("\r"))
		if line == 1 {
			header, err := parseHeader(text, run, index)
			if err != nil {
				return nil, err
			}
			segment.Header = header
			continue
		}

		if len(text) == 0 {
			return nil, invalid(line, "empty line")
		}
		record, err := parseRecord(text, line)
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

	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return nil, invalid(line+1, "line too long (limit %d bytes)", limits.MaxLineBytes)
		}
		return nil, err
	}
	if line == 0 {
		return nil, invalid(1, "empty segment")
	}
	return segment, nil
}

func decodeStrict(text []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return fmt.Errorf("trailing data after the JSON object")
	}
	return nil
}

func parseHeader(text []byte, run string, index int) (Header, error) {
	var raw rawHeader
	if err := decodeStrict(text, &raw); err != nil || raw.Segment == nil {
		return Header{}, invalid(1, "expected the segment header line")
	}
	s := raw.Segment
	switch {
	case s.Run == nil:
		return Header{}, invalid(1, "header: missing run")
	case s.Index == nil:
		return Header{}, invalid(1, "header: missing index")
	case s.Session == nil:
		return Header{}, invalid(1, "header: missing session")
	case s.Device == nil:
		return Header{}, invalid(1, "header: missing device")
	case s.Created == nil:
		return Header{}, invalid(1, "header: missing created")
	case s.Protocol == nil:
		return Header{}, invalid(1, "header: missing protocol")
	}

	header := Header{Run: *s.Run, Index: *s.Index, Session: *s.Session, Device: *s.Device, Created: *s.Created, Protocol: *s.Protocol}
	switch {
	case header.Protocol != Version:
		return Header{}, invalid(1, "header: unsupported protocol %d", header.Protocol)
	case header.Run != run:
		return Header{}, invalid(1, "header: run %s does not match the upload URL (%s)", header.Run, run)
	case header.Index != index:
		return Header{}, invalid(1, "header: index %d does not match the upload URL (%d)", header.Index, index)
	case !IsUUID(header.Session):
		return Header{}, invalid(1, "header: session is not a UUID")
	case !IsUUID(header.Device):
		return Header{}, invalid(1, "header: device is not a UUID")
	}
	return header, nil
}

func parseRecord(text []byte, line int) (Record, error) {
	var raw rawRecord
	if err := decodeStrict(text, &raw); err != nil {
		return Record{}, invalid(line, "invalid JSON record: %v", err)
	}
	record, err := envelope(raw, line)
	if err != nil {
		return Record{}, err
	}
	versions, ok := Channels[record.Channel]
	if !ok {
		return Record{}, invalid(line, "unknown channel %q", record.Channel)
	}
	schema, ok := versions[record.Version]
	if !ok {
		return Record{}, invalid(line, "unknown version %d of channel %q", record.Version, record.Channel)
	}
	if err := schema.Validate(record.Data); err != nil {
		return Record{}, invalid(line, "%s v%d: %v", record.Channel, record.Version, err)
	}
	return record, nil
}

// envelope checks the fields every record has and copies them into a Record.
func envelope(raw rawRecord, line int) (Record, error) {
	switch {
	case raw.Channel == nil:
		return Record{}, invalid(line, "missing ch")
	case raw.Seq == nil:
		return Record{}, invalid(line, "missing seq")
	case raw.Version == nil:
		return Record{}, invalid(line, "missing v")
	case raw.Mono == nil:
		return Record{}, invalid(line, "missing mono")
	case raw.UTC == nil:
		return Record{}, invalid(line, "missing utc")
	case raw.Frame == nil:
		return Record{}, invalid(line, "missing frame")
	case raw.Data == nil:
		return Record{}, invalid(line, "missing data")
	case *raw.Seq < 0:
		return Record{}, invalid(line, "seq must not be negative")
	}

	return Record{
		Channel: *raw.Channel, Seq: *raw.Seq, Version: *raw.Version,
		Mono: *raw.Mono, UTC: *raw.UTC, Frame: *raw.Frame, Data: raw.Data,
	}, nil
}
