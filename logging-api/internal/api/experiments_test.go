package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/store"
)

func call(h http.Handler, method, path, body, auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func createExperiment(t *testing.T, h http.Handler, body string) store.Experiment {
	t.Helper()
	rec := call(h, http.MethodPost, "/v1/experiments", body, operatorKey)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: status %d %s", rec.Code, rec.Body)
	}
	return decode[store.Experiment](t, rec)
}

func TestOperatorEndpoints_NeedTheOperatorKey(t *testing.T) {
	h := newServer(newFakeStore())
	for _, endpoint := range []struct{ method, path string }{
		{http.MethodGet, "/v1/experiments"},
		{http.MethodPost, "/v1/experiments"},
		{http.MethodGet, "/v1/experiments/7a1c2a9e-0000-4000-8000-000000000001"},
		{http.MethodPatch, "/v1/experiments/7a1c2a9e-0000-4000-8000-000000000001"},
		{http.MethodGet, "/v1/sessions/" + session + "/assignments"},
		{http.MethodPost, "/v1/sessions/" + session + "/assignments"},
		{http.MethodGet, "/v1/sessions"},
		{http.MethodGet, "/v1/sessions/" + session + "/coverage"},
		{http.MethodGet, "/v1/sessions/" + session + "/audio.wav"},
		{http.MethodGet, "/v1/sessions/" + session + "/audio.json"},
	} {
		if rec := call(h, endpoint.method, endpoint.path, `{}`, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without key: %d", endpoint.method, endpoint.path, rec.Code)
		}
		if rec := call(h, endpoint.method, endpoint.path, `{}`, key); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s with the ingest key: %d", endpoint.method, endpoint.path, rec.Code)
		}
	}
	if rec := call(h, http.MethodPost, "/v1/time", `{"t0":1}`, operatorKey); rec.Code != http.StatusOK {
		t.Errorf("the operator key must also do what clients do: %d %s", rec.Code, rec.Body)
	}
}

func TestCreateExperiment_StoresTheFirstVersion(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)

	created := createExperiment(t, h, `{"scheduleCode":"fw2UfYz","name":"Interview 18","notes":"room 2","author":"ps"}`)

	if !protocol.IsUUID(created.ID) || created.Version != 1 || created.ScheduleCode != "fw2UfYz" || created.Name != "Interview 18" ||
		created.Status != "planned" || created.Source != "manual" || created.IsTest || created.Notes != "room 2" ||
		created.Author != "ps" || created.CreatedUTCUs == 0 || created.UpdatedUTCUs != created.CreatedUTCUs {
		t.Errorf("created = %+v", created)
	}
	if len(st.experiments) != 1 || st.experiments[0] != created {
		t.Errorf("stored = %+v", st.experiments)
	}

	rec := call(h, http.MethodGet, "/v1/experiments", "", operatorKey)
	if list := decode[map[string][]store.Experiment](t, rec)["experiments"]; rec.Code != http.StatusOK || len(list) != 1 || list[0] != created {
		t.Errorf("list: %d %s", rec.Code, rec.Body)
	}
}

func TestCreateExperiment_RejectsInvalidInput(t *testing.T) {
	h := newServer(newFakeStore())
	for name, body := range map[string]string{
		"no author":           `{"name":"Interview 18"}`,
		"no name and no code": `{"author":"ps"}`,
		"unknown status":      `{"name":"x","status":"done","author":"ps"}`,
		"unknown source":      `{"name":"x","source":"guess","author":"ps"}`,
		"unknown field":       `{"name":"x","author":"ps","isTset":true}`,
		"not json":            `name=x`,
		"id chosen by client": `{"id":"7a1c2a9e-0000-4000-8000-000000000001","name":"x","author":"ps"}`,
		"version chosen":      `{"version":3,"name":"x","author":"ps"}`,
	} {
		if rec := call(h, http.MethodPost, "/v1/experiments", body, operatorKey); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestCreateExperiment_ScheduleCodeMustBeUnique(t *testing.T) {
	h := newServer(newFakeStore())
	createExperiment(t, h, `{"scheduleCode":"fw2UfYz","author":"ps"}`)

	if rec := call(h, http.MethodPost, "/v1/experiments", `{"scheduleCode":"fw2UfYz","author":"ps"}`, operatorKey); rec.Code != http.StatusConflict {
		t.Errorf("duplicate code: %d %s", rec.Code, rec.Body)
	}
}

func TestUpdateExperiment_AppendsAVersion(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)
	created := createExperiment(t, h, `{"scheduleCode":"fw2UfYz","name":"Interview 18","author":"ps"}`)
	path := "/v1/experiments/" + created.ID

	rec := call(h, http.MethodPatch, path, `{"status":"aborted","isTest":true,"author":"kb","reason":"fire alarm"}`, operatorKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	updated := decode[store.Experiment](t, rec)
	if updated.ID != created.ID || updated.Version != 2 || updated.Status != "aborted" || !updated.IsTest ||
		updated.Name != "Interview 18" || updated.ScheduleCode != "fw2UfYz" || updated.Author != "kb" ||
		updated.Reason != "fire alarm" || updated.CreatedUTCUs != created.CreatedUTCUs || updated.UpdatedUTCUs < created.UpdatedUTCUs {
		t.Errorf("updated = %+v", updated)
	}
	if len(st.experiments) != 2 || st.experiments[0] != created {
		t.Errorf("the first version must be kept: %+v", st.experiments)
	}

	for name, tc := range map[string]struct {
		path, body string
		status     int
	}{
		"unknown":        {"/v1/experiments/7a1c2a9e-0000-4000-8000-00000000ffff", `{"status":"valid","author":"ps"}`, http.StatusNotFound},
		"not a uuid":     {"/v1/experiments/18", `{"status":"valid","author":"ps"}`, http.StatusBadRequest},
		"no author":      {path, `{"status":"valid"}`, http.StatusBadRequest},
		"unknown status": {path, `{"status":"done","author":"ps"}`, http.StatusBadRequest},
		"unknown field":  {path, `{"stauts":"valid","author":"ps"}`, http.StatusBadRequest},
	} {
		if rec := call(h, http.MethodPatch, tc.path, tc.body, operatorKey); rec.Code != tc.status {
			t.Errorf("%s: status %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestExperimentDetail_ShowsHistorySessionsAndMarkers(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)
	created := createExperiment(t, h, `{"scheduleCode":"fw2UfYz","author":"ps"}`)
	st.sessions[0].ExperimentID = created.ID
	st.markers = []store.Marker{{Session: session, Channel: "recording.start", ExperimentID: created.ID, UTCUs: 5}}

	rec := call(h, http.MethodGet, "/v1/experiments/"+created.ID, "", operatorKey)
	type detail struct {
		Experiment store.Experiment   `json:"experiment"`
		History    []store.Experiment `json:"history"`
		Sessions   []store.Session    `json:"sessions"`
		Markers    []store.Marker     `json:"markers"`
	}
	got := decode[detail](t, rec)
	if rec.Code != http.StatusOK || got.Experiment != created || len(got.History) != 1 || len(got.Sessions) != 1 ||
		got.Sessions[0].Session != session || len(got.Markers) != 1 {
		t.Errorf("detail: %d %s", rec.Code, rec.Body)
	}
	if q := st.markerQueries; len(q) != 1 || q[0].experiment != created.ID || len(q[0].sessions) != 1 || q[0].sessions[0] != session {
		t.Errorf("markers must be looked up for the experiment and its sessions: %+v", q)
	}

	if rec := call(h, http.MethodGet, "/v1/experiments/7a1c2a9e-0000-4000-8000-00000000ffff", "", operatorKey); rec.Code != http.StatusNotFound {
		t.Errorf("unknown: %d", rec.Code)
	}
}

func TestAssign_MergesIntoTheCurrentAssignment(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)
	experiment := createExperiment(t, h, `{"scheduleCode":"fw2UfYz","author":"ps"}`)
	path := "/v1/sessions/" + session + "/assignments"

	rec := call(h, http.MethodPost, path, `{"experimentId":"`+experiment.ID+`","participant":"B","author":"ps","reason":"set after the fact"}`, operatorKey)
	if rec.Code != http.StatusCreated {
		t.Fatalf("first: %d %s", rec.Code, rec.Body)
	}
	first := decode[store.Assignment](t, rec)
	if first.Session != session || first.Version != 1 || first.ExperimentID != experiment.ID || first.Participant != "B" ||
		first.Role != "interviewer" || !first.Included || first.Author != "ps" || first.Reason != "set after the fact" || first.DecidedUTCUs == 0 {
		t.Errorf("first = %+v (unchanged fields must come from the session)", first)
	}

	rec = call(h, http.MethodPost, path, `{"included":false,"author":"kb","reason":"participant withdrew"}`, operatorKey)
	if rec.Code != http.StatusCreated {
		t.Fatalf("second: %d %s", rec.Code, rec.Body)
	}
	second := decode[store.Assignment](t, rec)
	if second.Version != 2 || second.Included || second.Participant != "B" || second.ExperimentID != experiment.ID || second.Author != "kb" {
		t.Errorf("second = %+v (must keep the first correction)", second)
	}

	rec = call(h, http.MethodPost, path, `{"experimentId":"","author":"kb","reason":"not part of an interview"}`, operatorKey)
	if third := decode[store.Assignment](t, rec); rec.Code != http.StatusCreated || third.ExperimentID != "" {
		t.Errorf("removing the experiment: %d %s", rec.Code, rec.Body)
	}

	rec = call(h, http.MethodGet, path, "", operatorKey)
	type history struct {
		Session     string             `json:"session"`
		Assignments []store.Assignment `json:"assignments"`
	}
	if got := decode[history](t, rec); rec.Code != http.StatusOK || got.Session != session || len(got.Assignments) != 3 ||
		got.Assignments[0] != first || got.Assignments[1] != second {
		t.Errorf("history: %d %s", rec.Code, rec.Body)
	}
}

func TestAssign_RejectsInvalidInput(t *testing.T) {
	h := newServer(newFakeStore())
	path := "/v1/sessions/" + session + "/assignments"
	for name, tc := range map[string]struct {
		path, body string
		status     int
	}{
		"no reason":          {path, `{"included":false,"author":"ps"}`, http.StatusBadRequest},
		"no author":          {path, `{"included":false,"reason":"x"}`, http.StatusBadRequest},
		"nothing to change":  {path, `{"author":"ps","reason":"x"}`, http.StatusBadRequest},
		"unknown field":      {path, `{"particpant":"B","author":"ps","reason":"x"}`, http.StatusBadRequest},
		"bad experiment id":  {path, `{"experimentId":"18","author":"ps","reason":"x"}`, http.StatusBadRequest},
		"unknown experiment": {path, `{"experimentId":"7a1c2a9e-0000-4000-8000-00000000ffff","author":"ps","reason":"x"}`, http.StatusUnprocessableEntity},
		"unknown session":    {"/v1/sessions/7a1c2a9e-0000-4000-8000-00000000eeee/assignments", `{"included":false,"author":"ps","reason":"x"}`, http.StatusNotFound},
		"not a uuid":         {"/v1/sessions/abc/assignments", `{"included":false,"author":"ps","reason":"x"}`, http.StatusBadRequest},
	} {
		if rec := call(h, http.MethodPost, tc.path, tc.body, operatorKey); rec.Code != tc.status {
			t.Errorf("%s: status %d %s", name, rec.Code, rec.Body)
		}
	}
}
