package store

import (
	"context"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/clock"
)

func (s *ClickHouseStore) ClockInput(ctx context.Context, session string) (ClockInput, bool, error) {
	var runs []struct {
		Run string `json:"run_id"`
	}
	err := s.client.Query(ctx, "SELECT run_id FROM raw_record WHERE session_id = {session:UUID} LIMIT 1",
		map[string]string{"session": session}, &runs)
	if err != nil || len(runs) == 0 {
		return ClockInput{}, false, err
	}

	// Probes outside a room are logged without a session; mono is shared by the whole run
	input := ClockInput{Run: runs[0].Run, Probes: []clock.Probe{}, Resumes: []int64{}}
	params := map[string]string{"run": input.Run}
	err = s.client.Query(ctx, `
		SELECT JSONExtractInt(data, 't0') AS t0, JSONExtractInt(data, 't1') AS t1,
			JSONExtractInt(data, 't2') AS t2, JSONExtractInt(data, 't3') AS t3
		FROM raw_record FINAL
		WHERE run_id = {run:UUID} AND channel = 'clock.sync'
		ORDER BY t0`, params, &input.Probes)
	if err != nil {
		return ClockInput{}, false, err
	}
	var resumes []struct {
		Mono int64 `json:"mono_us"`
	}
	err = s.client.Query(ctx, `
		SELECT mono_us FROM raw_record FINAL
		WHERE run_id = {run:UUID} AND channel = 'app.resume'
		ORDER BY mono_us`, params, &resumes)
	if err != nil {
		return ClockInput{}, false, err
	}
	for _, r := range resumes {
		input.Resumes = append(input.Resumes, r.Mono)
	}
	return input, true, nil
}
