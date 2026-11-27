package store

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/audio"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
)

func (s *ClickHouseStore) FindBlobSegment(ctx context.Context, run string, index int) (string, bool, error) {
	var rows []struct {
		Hash string `json:"sha256"`
	}
	err := s.client.Query(ctx,
		"SELECT sha256 FROM blob_segment FINAL WHERE run_id = {run:UUID} AND segment_index = {index:UInt32} LIMIT 1",
		map[string]string{"run": run, "index": strconv.Itoa(index)}, &rows)
	if err != nil || len(rows) == 0 {
		return "", false, err
	}
	return rows[0].Hash, true, nil
}

type blobRecordRow struct {
	rawRecordRow
	Body string `json:"body"` // base64: JSON strings can't carry arbitrary bytes
}

// Bodies travel base64-encoded and are decoded by ClickHouse on insert.
const insertBlobRecords = `INSERT INTO blob_record
	SELECT run_id, session_id, device_id, segment_index, channel, seq, schema_version, mono_us, utc_us, frame,
		received_at, data, base64Decode(body)
	FROM input('run_id UUID, session_id UUID, device_id UUID, segment_index UInt32, channel String, seq UInt64,
		schema_version UInt16, mono_us Int64, utc_us Int64, frame Int32, received_at DateTime64(6, ''UTC''),
		data String, body String')
	FORMAT JSONEachRow`

// InsertBlobSegment works like InsertSegment: one deduplicated insert of all records, then the registration.
func (s *ClickHouseStore) InsertBlobSegment(ctx context.Context, segment *protocol.Segment, hash string, receivedAt time.Time) error {
	h := segment.Header
	received := receivedAt.UTC().Format(clickHouseTime)

	totalBytes := 0
	if len(segment.Records) > 0 {
		var body bytes.Buffer
		encoder := json.NewEncoder(&body)
		for _, r := range segment.Records {
			totalBytes += len(r.Body)
			err := encoder.Encode(blobRecordRow{
				rawRecordRow: rawRecordRow{
					RunID: h.Run, SessionID: h.Session, DeviceID: h.Device, SegmentIndex: h.Index,
					Channel: r.Channel, Seq: r.Seq, SchemaVersion: r.Version, MonoUs: r.Mono, UTCUs: r.UTC, Frame: r.Frame,
					ReceivedAt: received, Data: string(r.Data),
				},
				Body: base64.StdEncoding.EncodeToString(r.Body),
			})
			if err != nil {
				return err
			}
		}
		settings := map[string]string{
			"insert_deduplicate":         "1",
			"insert_deduplication_token": fmt.Sprintf("blob:%s:%d:%s", h.Run, h.Index, hash),
			"date_time_input_format":     "best_effort",
		}
		if err := s.client.Insert(ctx, insertBlobRecords, body.Bytes(), settings); err != nil {
			return fmt.Errorf("inserting blob records: %w", err)
		}
	}

	row, err := json.Marshal(map[string]any{
		"run_id": h.Run, "segment_index": h.Index, "session_id": h.Session, "device_id": h.Device,
		"sha256": hash, "records": len(segment.Records), "bytes": totalBytes, "created_us": h.Created, "received_at": received,
	})
	if err != nil {
		return err
	}
	if err := s.client.Insert(ctx, "INSERT INTO blob_segment FORMAT JSONEachRow", row, map[string]string{"date_time_input_format": "best_effort"}); err != nil {
		return fmt.Errorf("registering blob segment: %w", err)
	}
	return nil
}

// streamFilter selects one audio stream's records: the mic channel, or one path and peer of audio.remote.
func streamFilter(session string, stream audio.StreamKey) (string, map[string]string) {
	params := map[string]string{"session": session, "path": stream.Path, "peer": stream.Peer}
	if stream == audio.Mic {
		return "session_id = {session:UUID} AND channel = 'audio.mic'", params
	}
	return `session_id = {session:UUID} AND channel = 'audio.remote'
		AND JSONExtractString(data, 'path') = {path:String} AND JSONExtractString(data, 'peer') = {peer:String}`, params
}

func (s *ClickHouseStore) AudioStreams(ctx context.Context, session string) ([]audio.Stream, error) {
	streams := []audio.Stream{}
	err := s.client.Query(ctx, `
		SELECT if(channel = 'audio.mic', 'mic', JSONExtractString(data, 'path')) AS path,
			if(channel = 'audio.mic', '', JSONExtractString(data, 'peer')) AS peer,
			count() AS chunks,
			min(JSONExtractInt(data, 'firstSampleMono')) AS firstSampleMono
		FROM blob_record FINAL
		WHERE session_id = {session:UUID} AND channel IN ('audio.mic', 'audio.remote')
		GROUP BY path, peer
		ORDER BY path != 'mic', path, peer`, map[string]string{"session": session}, &streams)
	return streams, err
}

func (s *ClickHouseStore) AudioChunks(ctx context.Context, session string, stream audio.StreamKey) ([]audio.Chunk, error) {
	where, params := streamFilter(session, stream)
	chunks := []audio.Chunk{}
	err := s.client.Query(ctx, `
		SELECT seq,
			JSONExtractInt(data, 'run') AS run,
			JSONExtractInt(data, 'firstSampleIndex') AS firstSampleIndex,
			JSONExtractInt(data, 'sampleCount') AS sampleCount,
			JSONExtractInt(data, 'sampleRate') AS sampleRate,
			JSONExtractInt(data, 'firstSampleMono') AS firstSampleMono
		FROM blob_record FINAL
		WHERE `+where+`
		ORDER BY seq`, params, &chunks)
	return chunks, err
}

func (s *ClickHouseStore) AudioBodies(ctx context.Context, session string, stream audio.StreamKey, seqs []int64) (map[int64][]byte, error) {
	if len(seqs) == 0 {
		return map[int64][]byte{}, nil
	}
	list := make([]string, len(seqs))
	for i, seq := range seqs {
		list[i] = strconv.FormatInt(seq, 10)
	}
	var rows []struct {
		Seq  int64  `json:"seq"`
		Body string `json:"body"`
	}
	where, params := streamFilter(session, stream)
	params["seqs"] = "[" + strings.Join(list, ",") + "]"
	err := s.client.Query(ctx, `
		SELECT seq, base64Encode(body) AS body
		FROM blob_record FINAL
		WHERE `+where+` AND seq IN {seqs:Array(UInt64)}`, params, &rows)
	if err != nil {
		return nil, err
	}
	bodies := make(map[int64][]byte, len(rows))
	for _, row := range rows {
		body, err := base64.StdEncoding.DecodeString(row.Body)
		if err != nil {
			return nil, fmt.Errorf("audio chunk %d: %w", row.Seq, err)
		}
		bodies[row.Seq] = body
	}
	return bodies, nil
}
