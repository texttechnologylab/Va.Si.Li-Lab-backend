package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestExperiments_KeepHistoryAndListTheLatest(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	id, other := newUUID(), newUUID()

	first := Experiment{ID: id, Version: 1, ScheduleCode: "fw2UfYz", Name: "Interview 18", Status: "planned",
		Source: "manual", Author: "ps", UpdatedUTCUs: 1_000_000}
	second := first
	second.Version, second.Status, second.Notes, second.Reason, second.UpdatedUTCUs = 2, "valid", "ok", "ran as planned", 2_000_000
	for _, e := range []Experiment{first, second, second, {ID: other, Version: 1, Name: "Pilot", IsTest: true,
		Status: "pilot", Source: "manual", Author: "ps", UpdatedUTCUs: 3_000_000}} {
		if err := st.SaveExperiment(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	experiments, err := st.Experiments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(experiments) != 2 {
		t.Fatalf("experiments = %+v", experiments)
	}
	byID := map[string]Experiment{}
	for _, e := range experiments {
		byID[e.ID] = e
	}
	want := second
	want.CreatedUTCUs = 1_000_000
	if got := byID[id]; got != want {
		t.Errorf("latest = %+v\nwant     %+v", got, want)
	}
	if got := byID[other]; !got.IsTest || got.Status != "pilot" {
		t.Errorf("other = %+v", got)
	}

	history, err := st.ExperimentHistory(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[0].Version != 1 || history[1].Version != 2 || history[0].Status != "planned" {
		t.Errorf("history (the retried version must not count twice) = %+v", history)
	}
	if none, err := st.ExperimentHistory(ctx, newUUID()); err != nil || len(none) != 0 {
		t.Errorf("unknown experiment: %+v, %v", none, err)
	}
}

func TestSessions_AssignmentOverridesWhatTheClientClaimed(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run, session, claimed, corrected := newUUID(), newUUID(), newUUID(), newUUID()

	err := st.InsertSegment(ctx, seg(run, session, 0,
		rec("session.start", 0, 100, fmt.Sprintf(`{"prevSessionId":"%s","sessionIndex":0,"roomId":"r","roomName":"Interview 18","peerId":"p","scene":"InterView","role":"interviewer","clockSynced":true,"clockOffsetUs":0}`, nilUUID)),
		rec("experiment.context", 0, 150, fmt.Sprintf(`{"experimentId":"%s","participant":"A","recording":false}`, claimed))),
		"a", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	only := func() Session {
		t.Helper()
		sessions, err := st.Sessions(ctx, SessionFilter{Session: session, Limit: 10})
		if err != nil || len(sessions) != 1 {
			t.Fatalf("sessions = %+v, %v", sessions, err)
		}
		return sessions[0]
	}

	got := only()
	captured := Captured{Role: "interviewer", ExperimentID: claimed, Participant: "A"}
	if got.ExperimentID != claimed || got.Participant != "A" || got.Role != "interviewer" || !got.Included ||
		got.Captured != captured || got.Assignment != nil {
		t.Errorf("before any assignment: %+v", got)
	}

	correction := Assignment{Session: session, Version: 1, ExperimentID: corrected, Participant: "B", Role: "interviewee",
		Included: false, Reason: "headsets were swapped", Author: "ps", DecidedUTCUs: 5_000_000}
	if err := st.AddAssignment(ctx, correction); err != nil {
		t.Fatal(err)
	}
	got = only()
	if got.ExperimentID != corrected || got.Participant != "B" || got.Role != "interviewee" || got.Included ||
		got.Captured != captured || got.Assignment == nil || *got.Assignment != correction {
		t.Errorf("after the correction: %+v (assignment %+v)", got, got.Assignment)
	}

	for experiment, want := range map[string]int{corrected: 1, claimed: 0} {
		sessions, err := st.Sessions(ctx, SessionFilter{Experiment: experiment, Limit: 10})
		if err != nil || len(sessions) != want {
			t.Errorf("filter experiment %s: %+v, %v", experiment, sessions, err)
		}
	}

	second := correction
	second.Version, second.Included, second.Reason, second.DecidedUTCUs = 2, true, "included after review", 6_000_000
	if err := st.AddAssignment(ctx, second); err != nil {
		t.Fatal(err)
	}
	if got = only(); !got.Included || got.Assignment.Version != 2 {
		t.Errorf("latest assignment must win: %+v", got)
	}
	history, err := st.Assignments(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 2 || history[0] != correction || history[1] != second {
		t.Errorf("history = %+v", history)
	}
}

func TestMarkers_OfAnExperimentAndItsSessions(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run, participant, operator, stranger, experiment := newUUID(), newUUID(), newUUID(), newUUID(), newUUID()
	marker := func(note string) string {
		return fmt.Sprintf(`{"experimentId":"%s","note":"%s"}`, experiment, note)
	}

	err := st.InsertSegment(ctx, seg(run, participant, 0,
		rec("recording.start", 0, 100, marker("")),
		rec("recording.aborted", 0, 200, marker("wrong room")),
		rec("recording.start", 1, 300, marker("")),
		rec("recording.stop", 0, 400, marker("done"))), "a", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// The operator's client hadn't set the experiment: its marker counts because its session belongs to it
	err = st.InsertSegment(ctx, seg(run, operator, 1, rec("recording.start", 0, 250, `{"experimentId":"","note":"by operator"}`)), "b", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	err = st.InsertSegment(ctx, seg(run, stranger, 2, rec("recording.start", 0, 260, fmt.Sprintf(`{"experimentId":"%s","note":""}`, newUUID()))), "c", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	markers, err := st.Markers(ctx, experiment, []string{operator})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range markers {
		got = append(got, m.Channel+"/"+m.Note)
	}
	want := []string{"recording.start/", "recording.aborted/wrong room", "recording.start/by operator", "recording.start/", "recording.stop/done"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("markers = %v\nwant      %v", got, want)
	}
	if m := markers[2]; m.Session != operator || m.Device != device || m.UTCUs != 1_761_134_400_000_250 || m.MonoUs != 250 {
		t.Errorf("operator marker = %+v", m)
	}
}

func TestWindows_KeepHistoryAndPlaceSessions(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run, session, experiment := newUUID(), newUUID(), newUUID()
	const base = 1_761_134_400_000_000 // utc of mono 0 in rec()

	err := st.InsertSegment(ctx, seg(run, session, 0,
		rec("session.start", 0, 60_000_000, fmt.Sprintf(`{"prevSessionId":"%s","sessionIndex":0,"roomId":"r","roomName":"FACES_","peerId":"p","scene":"FACES_","role":"B","clockSynced":true,"clockOffsetUs":0}`, nilUUID)),
		rec("app.pause", 0, 120_000_000, `{}`)),
		"a", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	started := Window{ID: newUUID(), Version: 1, ExperimentID: experiment, Room: "FACES_", StartUTCUs: base + 90_000_000,
		Author: "ps", ChangedUTCUs: base + 90_000_000}
	stopped := started
	stopped.Version, stopped.StopUTCUs, stopped.ChangedUTCUs = 2, base+300_000_000, base+300_000_000
	for _, w := range []Window{started, stopped} {
		if err := st.SaveWindow(ctx, w); err != nil {
			t.Fatal(err)
		}
	}

	windows, err := st.Windows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 1 || windows[0] != stopped {
		t.Fatalf("windows = %+v", windows)
	}

	// The session has no session.end: it lasts until its last record, which is inside the window
	sessions, err := st.Sessions(ctx, SessionFilter{Experiment: experiment, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Session != session || sessions[0].Participant != "B" ||
		sessions[0].Window == nil || sessions[0].Window.ID != started.ID || sessions[0].LastUTCUs != base+120_000_000 {
		t.Fatalf("sessions = %+v", sessions)
	}
}
