package store

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/clickhouse"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
)

//go:embed migrations/*.sql
var migrations embed.FS

const clickHouseTime = "2006-01-02 15:04:05.000000"

type ClickHouseStore struct {
	client *clickhouse.Client
}

func NewClickHouseStore(client *clickhouse.Client) *ClickHouseStore {
	return &ClickHouseStore{client: client}
}

func (s *ClickHouseStore) Ping(ctx context.Context) error { return s.client.Ping(ctx) }

// Migrate applies the embedded migrations that haven't run yet, in file name order. Forward only.
func (s *ClickHouseStore) Migrate(ctx context.Context) error {
	err := s.client.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations
		(version String, applied_at DateTime64(3, 'UTC')) ENGINE = ReplacingMergeTree ORDER BY version`, nil)
	if err != nil {
		return err
	}
	var applied []struct {
		Version string `json:"version"`
	}
	if err := s.client.Query(ctx, "SELECT version FROM schema_migrations FINAL", nil, &applied); err != nil {
		return err
	}
	done := map[string]bool{}
	for _, row := range applied {
		done[row.Version] = true
	}

	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, file := range files {
		version := strings.TrimSuffix(strings.TrimPrefix(file, "migrations/"), ".sql")
		if done[version] {
			continue
		}
		content, err := migrations.ReadFile(file)
		if err != nil {
			return err
		}
		for _, statement := range splitStatements(string(content)) {
			if err := s.client.Exec(ctx, statement, nil); err != nil {
				return fmt.Errorf("migration %s: %w", version, err)
			}
		}
		row, _ := json.Marshal(map[string]string{"version": version, "applied_at": time.Now().UTC().Format(clickHouseTime)})
		if err := s.client.Insert(ctx, "INSERT INTO schema_migrations FORMAT JSONEachRow", row, nil); err != nil {
			return err
		}
	}
	return nil
}

// splitStatements splits a migration file on semicolons that end a line; comment lines are dropped.
func splitStatements(sql string) []string {
	var statements []string
	var current strings.Builder
	for _, line := range strings.Split(sql, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "--") || trimmed == "" {
			continue
		}
		current.WriteString(line)
		current.WriteString("\n")
		if strings.HasSuffix(trimmed, ";") {
			statements = append(statements, strings.TrimSuffix(strings.TrimSpace(current.String()), ";"))
			current.Reset()
		}
	}
	if rest := strings.TrimSpace(current.String()); rest != "" {
		statements = append(statements, rest)
	}
	return statements
}

func (s *ClickHouseStore) FindSegment(ctx context.Context, run string, index int) (string, bool, error) {
	var rows []struct {
		Hash string `json:"sha256"`
	}
	err := s.client.Query(ctx,
		"SELECT sha256 FROM segment FINAL WHERE run_id = {run:UUID} AND segment_index = {index:UInt32} LIMIT 1",
		map[string]string{"run": run, "index": strconv.Itoa(index)}, &rows)
	if err != nil || len(rows) == 0 {
		return "", false, err
	}
	return rows[0].Hash, true, nil
}

type rawRecordRow struct {
	RunID         string `json:"run_id"`
	SessionID     string `json:"session_id"`
	DeviceID      string `json:"device_id"`
	SegmentIndex  int    `json:"segment_index"`
	Channel       string `json:"channel"`
	Seq           int64  `json:"seq"`
	SchemaVersion int    `json:"schema_version"`
	MonoUs        int64  `json:"mono_us"`
	UTCUs         int64  `json:"utc_us"`
	Frame         int32  `json:"frame"`
	ReceivedAt    string `json:"received_at"`
	Data          string `json:"data"`
}

// InsertSegment writes all records in one INSERT (one block, so atomic), deduplicated by a token derived from
// the segment's identity and content, then registers the segment. If the second step fails, the client's
// retry repeats the first step as a no-op.
func (s *ClickHouseStore) InsertSegment(ctx context.Context, segment *protocol.Segment, hash string, receivedAt time.Time) error {
	h := segment.Header
	received := receivedAt.UTC().Format(clickHouseTime)

	if len(segment.Records) > 0 {
		var body bytes.Buffer
		encoder := json.NewEncoder(&body)
		for _, r := range segment.Records {
			err := encoder.Encode(rawRecordRow{
				RunID: h.Run, SessionID: h.Session, DeviceID: h.Device, SegmentIndex: h.Index,
				Channel: r.Channel, Seq: r.Seq, SchemaVersion: r.Version, MonoUs: r.Mono, UTCUs: r.UTC, Frame: r.Frame,
				ReceivedAt: received, Data: string(r.Data),
			})
			if err != nil {
				return err
			}
		}
		settings := map[string]string{
			"insert_deduplicate":               "1",
			"insert_deduplication_token":       fmt.Sprintf("%s:%d:%s", h.Run, h.Index, hash),
			"date_time_input_format":           "best_effort",
			"input_format_skip_unknown_fields": "0",
		}
		if err := s.client.Insert(ctx, "INSERT INTO raw_record FORMAT JSONEachRow", body.Bytes(), settings); err != nil {
			return fmt.Errorf("inserting records: %w", err)
		}
	}

	row, err := json.Marshal(map[string]any{
		"run_id": h.Run, "segment_index": h.Index, "session_id": h.Session, "device_id": h.Device,
		"sha256": hash, "records": len(segment.Records), "created_us": h.Created, "received_at": received,
	})
	if err != nil {
		return err
	}
	if err := s.client.Insert(ctx, "INSERT INTO segment FORMAT JSONEachRow", row, map[string]string{"date_time_input_format": "best_effort"}); err != nil {
		return fmt.Errorf("registering segment: %w", err)
	}
	return nil
}

func (s *ClickHouseStore) Receipt(ctx context.Context, run string) (*Receipt, error) {
	params := map[string]string{"run": run}
	receipt := &Receipt{Run: run, Channels: []ReceiptRow{}}
	err := s.client.Query(ctx, `
		SELECT toString(session_id) AS session, channel, count() AS records, max(seq) AS maxSeq
		FROM
		(
			SELECT session_id, channel, seq FROM raw_record FINAL WHERE run_id = {run:UUID}
			UNION ALL
			SELECT session_id, channel, seq FROM blob_record FINAL WHERE run_id = {run:UUID}
		)
		GROUP BY session_id, channel
		ORDER BY session, channel`, params, &receipt.Channels)
	if err != nil {
		return nil, err
	}

	var segments []struct {
		Count uint64 `json:"count"`
	}
	err = s.client.Query(ctx, `
		SELECT (SELECT count() FROM segment FINAL WHERE run_id = {run:UUID})
			+ (SELECT count() FROM blob_segment FINAL WHERE run_id = {run:UUID}) AS count`, params, &segments)
	if err != nil {
		return nil, err
	}
	if len(segments) == 1 {
		receipt.Segments = segments[0].Count
	}
	return receipt, nil
}

// sessionRow is one row of the Sessions query: the session's own records summarised, joined with its latest
// assignment (assignmentVersion 0: none).
type sessionRow struct {
	Session              string `json:"session"`
	Run                  string `json:"run"`
	Device               string `json:"device"`
	PrevSession          string `json:"prevSession"`
	SessionIndex         int64  `json:"sessionIndex"`
	RoomID               string `json:"roomId"`
	RoomName             string `json:"roomName"`
	PeerID               string `json:"peerId"`
	Scene                string `json:"scene"`
	CapturedRole         string `json:"capturedRole"`
	CapturedExperiment   string `json:"capturedExperiment"`
	CapturedParticipant  string `json:"capturedParticipant"`
	StartUTCUs           int64  `json:"startUtcUs"`
	EndUTCUs             int64  `json:"endUtcUs"`
	LastUTCUs            int64  `json:"lastUtcUs"`
	EndReason            string `json:"endReason"`
	Records              uint64 `json:"records"`
	AssignmentVersion    uint64 `json:"assignmentVersion"`
	AssignedExperiment   string `json:"assignedExperiment"`
	AssignedParticipant  string `json:"assignedParticipant"`
	AssignedRole         string `json:"assignedRole"`
	AssignedIncluded     bool   `json:"assignedIncluded"`
	AssignedReason       string `json:"assignedReason"`
	AssignedAuthor       string `json:"assignedAuthor"`
	AssignedDecidedUTCUs int64  `json:"assignedDecidedUtcUs"`
}

func (row sessionRow) session() Session {
	s := Session{
		Session: row.Session, Run: row.Run, Device: row.Device, PrevSession: row.PrevSession,
		SessionIndex: row.SessionIndex, RoomID: row.RoomID, RoomName: row.RoomName, PeerID: row.PeerID, Scene: row.Scene,
		Role: row.CapturedRole, ExperimentID: row.CapturedExperiment, Participant: row.CapturedParticipant, Included: true,
		StartUTCUs: row.StartUTCUs, EndUTCUs: row.EndUTCUs, LastUTCUs: row.LastUTCUs, EndReason: row.EndReason, Records: row.Records,
		Captured: Captured{Role: row.CapturedRole, ExperimentID: row.CapturedExperiment, Participant: row.CapturedParticipant},
	}
	if row.AssignmentVersion > 0 {
		s.Assignment = &Assignment{
			Session: row.Session, Version: row.AssignmentVersion, ExperimentID: row.AssignedExperiment,
			Participant: row.AssignedParticipant, Role: row.AssignedRole, Included: row.AssignedIncluded,
			Reason: row.AssignedReason, Author: row.AssignedAuthor, DecidedUTCUs: row.AssignedDecidedUTCUs,
		}
		s.Role, s.ExperimentID, s.Participant, s.Included = row.AssignedRole, row.AssignedExperiment, row.AssignedParticipant, row.AssignedIncluded
	}
	return s
}

func (s *ClickHouseStore) Sessions(ctx context.Context, filter SessionFilter) ([]Session, error) {
	var rows []sessionRow
	err := s.client.Query(ctx, `
		SELECT
			session, run, device, prevSession, sessionIndex, roomId, roomName, peerId, scene,
			capturedRole, capturedExperiment, capturedParticipant, startUtcUs, endUtcUs, lastUtcUs, endReason, records,
			assignmentVersion, assignedExperiment, assignedParticipant, assignedRole, assignedIncluded,
			assignedReason, assignedAuthor, assignedDecidedUtcUs
		FROM
		(
			SELECT
				session_id AS sid,
				toString(session_id) AS session,
				toString(any(run_id)) AS run,
				toString(any(device_id)) AS device,
				anyIf(JSONExtractString(data, 'prevSessionId'), channel = 'session.start') AS prevSession,
				anyIf(JSONExtractInt(data, 'sessionIndex'), channel = 'session.start') AS sessionIndex,
				anyIf(JSONExtractString(data, 'roomId'), channel = 'session.start') AS roomId,
				anyIf(JSONExtractString(data, 'roomName'), channel = 'session.start') AS roomName,
				anyIf(JSONExtractString(data, 'peerId'), channel = 'session.start') AS peerId,
				anyIf(JSONExtractString(data, 'scene'), channel = 'session.start') AS scene,
				argMaxIf(JSONExtractString(data, 'role'), mono_us, channel IN ('session.start', 'session.roleChanged')) AS capturedRole,
				argMaxIf(JSONExtractString(data, 'experimentId'), mono_us, channel = 'experiment.context') AS capturedExperiment,
				argMaxIf(JSONExtractString(data, 'participant'), mono_us, channel = 'experiment.context') AS capturedParticipant,
				minIf(utc_us, channel = 'session.start') AS startUtcUs,
				maxIf(utc_us, channel = 'session.end') AS endUtcUs,
				max(utc_us) AS lastUtcUs,
				anyIf(JSONExtractString(data, 'reason'), channel = 'session.end') AS endReason,
				count() AS records
			FROM raw_record FINAL
			WHERE session_id != toUUID('00000000-0000-0000-0000-000000000000')
				AND ({session:String} = '' OR session_id = toUUIDOrZero({session:String}))
			GROUP BY session_id
			HAVING ({device:String} = '' OR device = {device:String})
				AND ({room:String} = '' OR roomName = {room:String} OR roomId = {room:String})
		) AS s
		LEFT JOIN
		(
			SELECT
				session_id AS sid,
				max(version) AS assignmentVersion,
				argMax(if(experiment_id = toUUID('00000000-0000-0000-0000-000000000000'), '', toString(experiment_id)), version) AS assignedExperiment,
				argMax(participant, version) AS assignedParticipant,
				argMax(role, version) AS assignedRole,
				argMax(included, version) AS assignedIncluded,
				argMax(reason, version) AS assignedReason,
				argMax(author, version) AS assignedAuthor,
				argMax(toUnixTimestamp64Micro(decided_at), version) AS assignedDecidedUtcUs
			FROM session_assignment FINAL
			GROUP BY session_id
		) AS a ON s.sid = a.sid
		ORDER BY startUtcUs DESC`,
		map[string]string{"session": filter.Session, "device": filter.Device, "room": filter.Room}, &rows)
	if err != nil {
		return nil, err
	}
	sessions := make([]Session, 0, len(rows))
	for _, row := range rows {
		sessions = append(sessions, row.session())
	}
	// Windows place sessions by time, so the experiment filter and the limit apply after them
	windows, err := s.Windows(ctx)
	if err != nil {
		return nil, err
	}
	applyWindows(sessions, windows)
	return filterSessions(sessions, filter.Experiment, filter.Limit), nil
}

func (s *ClickHouseStore) Coverage(ctx context.Context, session string, gapThresholdUs int64) ([]ChannelCoverage, error) {
	var rows []struct {
		ChannelCoverage
		RawGaps [][]int64 `json:"rawGaps"`
	}
	err := s.client.Query(ctx, `
		SELECT
			channel, records, minSeq, maxSeq, toInt64(maxSeq) - toInt64(minSeq) + 1 - toInt64(records) AS missingSeq,
			firstMonoUs, lastMonoUs, firstUtcUs, lastUtcUs,
			if(length(t) > 1, arrayMax(arrayPopFront(arrayDifference(t))), 0) AS maxGapUs,
			arraySlice(arrayFilter(g -> g.2 > {gap:Int64}, arrayZip(arrayPopBack(t), arrayPopFront(arrayDifference(t)))), 1, 100) AS rawGaps
		FROM
		(
			SELECT channel, count() AS records, min(seq) AS minSeq, max(seq) AS maxSeq,
				min(mono_us) AS firstMonoUs, max(mono_us) AS lastMonoUs, min(utc_us) AS firstUtcUs, max(utc_us) AS lastUtcUs,
				arraySort(groupArray(mono_us)) AS t
			FROM
			(
				SELECT channel, seq, mono_us, utc_us FROM raw_record FINAL WHERE session_id = {session:UUID}
				UNION ALL
				SELECT channel, seq, mono_us, utc_us FROM blob_record FINAL WHERE session_id = {session:UUID}
			)
			GROUP BY channel
		)
		ORDER BY channel`,
		map[string]string{"session": session, "gap": strconv.FormatInt(gapThresholdUs, 10)}, &rows)
	if err != nil {
		return nil, err
	}

	channels := make([]ChannelCoverage, 0, len(rows))
	for _, row := range rows {
		c := row.ChannelCoverage
		c.Gaps = make([]Gap, 0, len(row.RawGaps))
		for _, g := range row.RawGaps {
			if len(g) == 2 {
				c.Gaps = append(c.Gaps, Gap{StartMonoUs: g[0], LengthUs: g[1]})
			}
		}
		if c.Records > 1 && c.LastMonoUs > c.FirstMonoUs {
			c.MeasuredRateHz = float64(c.Records-1) / (float64(c.LastMonoUs-c.FirstMonoUs) / 1e6)
		}
		channels = append(channels, c)
	}
	return channels, nil
}
