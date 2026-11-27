package store

import (
	"context"
	"encoding/json"
	"math"
)

func (s *ClickHouseStore) SaveWindow(ctx context.Context, w Window) error {
	row, err := json.Marshal(map[string]any{
		"window_id":     w.ID,
		"version":       w.Version,
		"experiment_id": w.ExperimentID,
		"room":          w.Room,
		"started_at":    clickHouseMicros(w.StartUTCUs),
		"stopped_at":    clickHouseMicros(w.StopUTCUs),
		"author":        w.Author,
		"changed_at":    clickHouseMicros(w.ChangedUTCUs),
	})
	if err != nil {
		return err
	}
	return s.client.Insert(ctx, "INSERT INTO experiment_window FORMAT JSONEachRow", row, nil)
}

func (s *ClickHouseStore) Windows(ctx context.Context) ([]Window, error) {
	windows := []Window{}
	// Columns renamed first, as in Experiments
	err := s.client.Query(ctx, `
		SELECT
			toString(w_id) AS id,
			max(w_version) AS version,
			toString(argMax(w_experiment, w_version)) AS experimentId,
			argMax(w_room, w_version) AS room,
			toUnixTimestamp64Micro(argMax(w_started, w_version)) AS startUtcUs,
			toUnixTimestamp64Micro(argMax(w_stopped, w_version)) AS stopUtcUs,
			argMax(w_author, w_version) AS author,
			toUnixTimestamp64Micro(argMax(w_changed, w_version)) AS changedUtcUs
		FROM
		(
			SELECT window_id AS w_id, version AS w_version, experiment_id AS w_experiment, room AS w_room,
				started_at AS w_started, stopped_at AS w_stopped, author AS w_author, changed_at AS w_changed
			FROM experiment_window FINAL
		)
		GROUP BY w_id
		ORDER BY startUtcUs`, nil, &windows)
	return windows, err
}

// applyWindows places every session without an assignment in the window of its room that overlaps it, the latest
// started one if several do. The session's own times are the headset's clock.
// shortcut: device UTC instead of the clock fit, fine at the scale of minutes; use the fit if windows get tight.
func applyWindows(sessions []Session, windows []Window) {
	for i := range sessions {
		s := &sessions[i]
		if s.Assignment != nil {
			continue
		}
		end := s.EndUTCUs
		if end == 0 {
			end = s.LastUTCUs
		}
		var match *Window
		for j := range windows {
			w := &windows[j]
			stop := w.StopUTCUs
			if stop == 0 {
				stop = math.MaxInt64
			}
			if (w.Room == s.RoomName || w.Room == s.RoomID) && s.StartUTCUs < stop && end > w.StartUTCUs &&
				(match == nil || w.StartUTCUs > match.StartUTCUs) {
				match = w
			}
		}
		if match != nil {
			window := *match
			s.Window = &window
			s.ExperimentID, s.Participant = window.ExperimentID, s.Role
		}
	}
}

// filterSessions keeps the sessions of the experiment ("" for all), at most limit.
func filterSessions(sessions []Session, experiment string, limit int) []Session {
	kept := sessions[:0]
	for _, s := range sessions {
		if len(kept) == limit {
			break
		}
		if experiment == "" || s.ExperimentID == experiment {
			kept = append(kept, s)
		}
	}
	return kept
}
