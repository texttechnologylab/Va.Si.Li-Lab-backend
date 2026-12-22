package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/store"
)

func startWindow(h http.Handler, experiment, body string) (*store.Window, int) {
	rec := call(h, http.MethodPost, "/v1/experiments/"+experiment+"/windows", body, operatorKey)
	if rec.Code != http.StatusCreated {
		return nil, rec.Code
	}
	var w store.Window
	if err := json.Unmarshal(rec.Body.Bytes(), &w); err != nil {
		return nil, -1
	}
	return &w, rec.Code
}

func TestWindows_StartAndStop(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)
	e := createExperiment(t, h, `{"name":"Interview 18","author":"ps"}`)

	started, code := startWindow(h, e.ID, `{"room":"FACES_","author":"ps"}`)
	if code != http.StatusCreated || started.ExperimentID != e.ID || started.Room != "FACES_" || started.Version != 1 ||
		started.StartUTCUs == 0 || started.StopUTCUs != 0 || started.Author != "ps" {
		t.Fatalf("start: %d %+v", code, started)
	}

	rec := call(h, http.MethodPost, "/v1/windows/"+started.ID+"/stop", `{"author":"ab"}`, operatorKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop: %d %s", rec.Code, rec.Body)
	}
	stopped := decode[store.Window](t, rec)
	if stopped.ID != started.ID || stopped.Version != 2 || stopped.StopUTCUs < started.StartUTCUs || stopped.Author != "ab" ||
		stopped.StartUTCUs != started.StartUTCUs {
		t.Errorf("stopped = %+v", stopped)
	}
	if len(st.windows) != 2 {
		t.Errorf("saved %d versions, want both", len(st.windows))
	}

	if rec := call(h, http.MethodPost, "/v1/windows/"+started.ID+"/stop", `{"author":"ab"}`, operatorKey); rec.Code != http.StatusConflict {
		t.Errorf("stopping twice: %d", rec.Code)
	}
	list := decode[map[string][]store.Window](t, get(h, "/v1/windows", operatorKey))
	if len(list["windows"]) != 1 || list["windows"][0].Version != 2 {
		t.Errorf("windows = %+v", list)
	}
}

func TestWindows_OneExperimentPerRoomAtATime(t *testing.T) {
	h := newServer(newFakeStore())
	first := createExperiment(t, h, `{"name":"Interview 18","author":"ps"}`)
	second := createExperiment(t, h, `{"name":"Interview 19","author":"ps"}`)

	if _, code := startWindow(h, first.ID, `{"room":"FACES_","author":"ps"}`); code != http.StatusCreated {
		t.Fatalf("start: %d", code)
	}
	if _, code := startWindow(h, second.ID, `{"room":"FACES_","author":"ps"}`); code != http.StatusConflict {
		t.Errorf("a second experiment in the same room: %d", code)
	}
	if _, code := startWindow(h, second.ID, `{"room":"InterView","author":"ps"}`); code != http.StatusCreated {
		t.Errorf("another room: %d", code)
	}
}

func TestWindows_Validation(t *testing.T) {
	h := newServer(newFakeStore())
	e := createExperiment(t, h, `{"name":"Interview 18","author":"ps"}`)

	for body, want := range map[string]int{
		`{"room":"FACES_"}`:                     http.StatusBadRequest, // no author
		`{"author":"ps"}`:                       http.StatusBadRequest, // no room
		`{"room":"FACES_","author":"ps","x":1}`: http.StatusBadRequest,
	} {
		if _, code := startWindow(h, e.ID, body); code != want {
			t.Errorf("%s: %d", body, code)
		}
	}
	if _, code := startWindow(h, "7a1c2a9e-0000-4000-8000-00000000dead", `{"room":"FACES_","author":"ps"}`); code != http.StatusNotFound {
		t.Errorf("unknown experiment: %d", code)
	}
	if rec := call(h, http.MethodPost, "/v1/windows/7a1c2a9e-0000-4000-8000-00000000dead/stop", `{"author":"ps"}`, operatorKey); rec.Code != http.StatusNotFound {
		t.Errorf("stopping an unknown window: %d", rec.Code)
	}
	if rec := call(h, http.MethodPost, "/v1/windows/x/stop", `{"author":"ps"}`, operatorKey); rec.Code != http.StatusBadRequest {
		t.Errorf("bad window id: %d", rec.Code)
	}
	if rec := call(h, http.MethodGet, "/v1/windows", "", key); rec.Code != http.StatusForbidden {
		t.Errorf("list with the ingest key: %d", rec.Code)
	}
	if rec := call(h, http.MethodPost, "/v1/experiments/"+e.ID+"/windows", `{"room":"FACES_","author":"ps"}`, key); rec.Code != http.StatusForbidden {
		t.Errorf("start with the ingest key: %d", rec.Code)
	}
}

func TestOverviewPage_IsServedWithoutAKey(t *testing.T) {
	rec := get(newServer(newFakeStore()), "/", "")

	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") ||
		!strings.Contains(rec.Body.String(), "/v1/experiments") {
		t.Fatalf("status %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec := get(newServer(newFakeStore()), "/nope", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown path: %d", rec.Code)
	}
}
