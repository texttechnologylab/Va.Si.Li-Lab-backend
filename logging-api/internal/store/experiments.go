package store

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

const nilUUIDString = "00000000-0000-0000-0000-000000000000"

func clickHouseMicros(us int64) string { return time.UnixMicro(us).UTC().Format(clickHouseTime) }

func (s *ClickHouseStore) SaveExperiment(ctx context.Context, e Experiment) error {
	row, err := json.Marshal(map[string]any{
		"experiment_id": e.ID,
		"version":       e.Version,
		"schedule_code": e.ScheduleCode,
		"name":          e.Name,
		"is_test":       e.IsTest,
		"status":        e.Status,
		"source":        e.Source,
		"notes":         e.Notes,
		"author":        e.Author,
		"reason":        e.Reason,
		"updated_at":    clickHouseMicros(e.UpdatedUTCUs),
	})
	if err != nil {
		return err
	}
	return s.client.Insert(ctx, "INSERT INTO experiment FORMAT JSONEachRow", row, nil)
}

func (s *ClickHouseStore) Experiments(ctx context.Context) ([]Experiment, error) {
	experiments := []Experiment{}
	// Columns renamed first: ClickHouse would resolve e.g. "version" inside argMax to the alias of max(version)
	err := s.client.Query(ctx, `
		SELECT
			toString(e_id) AS id,
			max(e_version) AS version,
			argMax(e_code, e_version) AS scheduleCode,
			argMax(e_name, e_version) AS name,
			argMax(e_test, e_version) AS isTest,
			argMax(e_status, e_version) AS status,
			argMax(e_source, e_version) AS source,
			argMax(e_notes, e_version) AS notes,
			argMax(e_author, e_version) AS author,
			argMax(e_reason, e_version) AS reason,
			toUnixTimestamp64Micro(argMin(e_updated, e_version)) AS createdUtcUs,
			toUnixTimestamp64Micro(argMax(e_updated, e_version)) AS updatedUtcUs
		FROM
		(
			SELECT experiment_id AS e_id, version AS e_version, schedule_code AS e_code, name AS e_name,
				is_test AS e_test, status AS e_status, source AS e_source, notes AS e_notes, author AS e_author,
				reason AS e_reason, updated_at AS e_updated
			FROM experiment FINAL
		)
		GROUP BY e_id
		ORDER BY createdUtcUs DESC`, nil, &experiments)
	return experiments, err
}

func (s *ClickHouseStore) ExperimentHistory(ctx context.Context, id string) ([]Experiment, error) {
	history := []Experiment{}
	err := s.client.Query(ctx, `
		SELECT
			toString(experiment_id) AS id, version, schedule_code AS scheduleCode, name, is_test AS isTest, status,
			source, notes, author, reason, toUnixTimestamp64Micro(updated_at) AS updatedUtcUs
		FROM experiment FINAL
		WHERE experiment_id = {id:UUID}
		ORDER BY version`, map[string]string{"id": id}, &history)
	for i := range history {
		history[i].CreatedUTCUs = history[0].UpdatedUTCUs
	}
	return history, err
}

func (s *ClickHouseStore) AddAssignment(ctx context.Context, a Assignment) error {
	experiment := a.ExperimentID
	if experiment == "" {
		experiment = nilUUIDString
	}
	row, err := json.Marshal(map[string]any{
		"session_id":    a.Session,
		"version":       a.Version,
		"experiment_id": experiment,
		"participant":   a.Participant,
		"role":          a.Role,
		"included":      a.Included,
		"reason":        a.Reason,
		"author":        a.Author,
		"decided_at":    clickHouseMicros(a.DecidedUTCUs),
	})
	if err != nil {
		return err
	}
	return s.client.Insert(ctx, "INSERT INTO session_assignment FORMAT JSONEachRow", row, nil)
}

func (s *ClickHouseStore) Assignments(ctx context.Context, session string) ([]Assignment, error) {
	assignments := []Assignment{}
	err := s.client.Query(ctx, `
		SELECT
			toString(session_id) AS session, version,
			if(experiment_id = toUUID('`+nilUUIDString+`'), '', toString(experiment_id)) AS experimentId,
			participant, role, included, reason, author, toUnixTimestamp64Micro(decided_at) AS decidedUtcUs
		FROM session_assignment FINAL
		WHERE session_id = {session:UUID}
		ORDER BY version`, map[string]string{"session": session}, &assignments)
	return assignments, err
}

func (s *ClickHouseStore) Markers(ctx context.Context, experiment string, sessions []string) ([]Marker, error) {
	quoted := make([]string, len(sessions))
	for i, session := range sessions {
		quoted[i] = "'" + strings.ReplaceAll(session, "'", "") + "'"
	}
	markers := []Marker{}
	err := s.client.Query(ctx, `
		SELECT
			toString(session_id) AS session, toString(device_id) AS device, channel,
			JSONExtractString(data, 'experimentId') AS experimentId, JSONExtractString(data, 'note') AS note,
			utc_us AS utcUs, mono_us AS monoUs
		FROM raw_record FINAL
		WHERE channel IN ('recording.start', 'recording.stop', 'recording.aborted')
			AND (JSONExtractString(data, 'experimentId') = {experiment:String}
				OR has({sessions:Array(String)}, toString(session_id)))
		ORDER BY utc_us, mono_us`,
		map[string]string{"experiment": experiment, "sessions": "[" + strings.Join(quoted, ",") + "]"}, &markers)
	return markers, err
}
