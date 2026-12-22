package store

import "testing"

const (
	minute     = int64(60_000_000)
	experiment = "7a1c2a9e-0000-4000-8000-000000000001"
	other      = "7a1c2a9e-0000-4000-8000-000000000002"
)

func headsetSession(room string, start, end int64) Session {
	return Session{Session: newUUID(), RoomName: room, RoomID: "bd46668d-ecc1-470a-a7c1-8e00808167f7", Role: "A",
		Included: true, StartUTCUs: start, EndUTCUs: end, LastUTCUs: end}
}

func TestApplyWindows_SessionsInTheRoomDuringTheWindow(t *testing.T) {
	windows := []Window{{ID: "w", ExperimentID: experiment, Room: "FACES_", StartUTCUs: 10 * minute, StopUTCUs: 20 * minute}}
	sessions := []Session{
		headsetSession("FACES_", 12*minute, 18*minute), // inside
		headsetSession("FACES_", 5*minute, 11*minute),  // joined before the start
		headsetSession("FACES_", 19*minute, 25*minute), // still there at the stop
		headsetSession("FACES_", 1*minute, 9*minute),   // before
		headsetSession("FACES_", 21*minute, 30*minute), // after
		headsetSession("InterView", 12*minute, 18*minute),
	}

	applyWindows(sessions, windows)

	for i, want := range []bool{true, true, true, false, false, false} {
		got := sessions[i].ExperimentID == experiment
		if got != want || (sessions[i].Window != nil) != want {
			t.Errorf("session %d: experiment %q, window %v", i, sessions[i].ExperimentID, sessions[i].Window)
		}
	}
	if sessions[0].Participant != "A" {
		t.Errorf("participant = %q, want the role", sessions[0].Participant)
	}
}

func TestApplyWindows_ARunningWindowAndAnOpenSession(t *testing.T) {
	windows := []Window{{ID: "w", ExperimentID: experiment, Room: "FACES_", StartUTCUs: 10 * minute}}
	open := headsetSession("FACES_", 5*minute, 0)
	open.LastUTCUs = 11 * minute // no session.end uploaded yet
	sessions := []Session{open, headsetSession("FACES_", 40*minute, 50*minute)}

	applyWindows(sessions, windows)

	if sessions[0].ExperimentID != experiment || sessions[1].ExperimentID != experiment {
		t.Errorf("sessions = %+v", sessions)
	}
}

func TestApplyWindows_MatchesTheRoomIDToo(t *testing.T) {
	session := headsetSession("FACES_", 12*minute, 18*minute)
	sessions := []Session{session}

	applyWindows(sessions, []Window{{ID: "w", ExperimentID: experiment, Room: session.RoomID, StartUTCUs: 10 * minute}})

	if sessions[0].ExperimentID != experiment {
		t.Errorf("experiment = %q", sessions[0].ExperimentID)
	}
}

func TestApplyWindows_AnAssignmentWins(t *testing.T) {
	session := headsetSession("FACES_", 12*minute, 18*minute)
	session.Assignment = &Assignment{Version: 1, ExperimentID: other}
	session.ExperimentID = other
	sessions := []Session{session}

	applyWindows(sessions, []Window{{ID: "w", ExperimentID: experiment, Room: "FACES_", StartUTCUs: 10 * minute}})

	if sessions[0].ExperimentID != other || sessions[0].Window != nil {
		t.Errorf("session = %+v", sessions[0])
	}
}

func TestApplyWindows_TheLaterStartWins(t *testing.T) {
	// A session spanning the stop of one experiment and the start of the next
	windows := []Window{
		{ID: "late", ExperimentID: other, Room: "FACES_", StartUTCUs: 20 * minute},
		{ID: "early", ExperimentID: experiment, Room: "FACES_", StartUTCUs: 10 * minute, StopUTCUs: 20 * minute},
	}
	sessions := []Session{headsetSession("FACES_", 15*minute, 25*minute)}

	applyWindows(sessions, windows)

	if sessions[0].ExperimentID != other {
		t.Errorf("experiment = %q", sessions[0].ExperimentID)
	}
}

func TestFilterSessions_ByEffectiveExperimentAndLimit(t *testing.T) {
	sessions := []Session{{ExperimentID: experiment}, {ExperimentID: other}, {ExperimentID: experiment}, {}}

	if got := filterSessions(sessions, experiment, 10); len(got) != 2 {
		t.Errorf("by experiment: %d sessions", len(got))
	}
	if got := filterSessions(sessions, "", 3); len(got) != 3 {
		t.Errorf("limit: %d sessions", len(got))
	}
}
