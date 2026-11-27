package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/store"
)

// Operator endpoints: experiments (C-ID1) and corrections of session assignments (C-ID2, C-ID3). Every change
// appends a new version with its author and reason; nothing is overwritten.

var (
	experimentStatuses = map[string]bool{"planned": true, "valid": true, "pilot": true, "aborted": true}
	experimentSources  = map[string]bool{"manual": true, "import": true}
)

const maxOperatorBody = 64 << 10

// experimentFields is the body of POST and PATCH /v1/experiments; nil fields are left unchanged.
type experimentFields struct {
	ScheduleCode *string `json:"scheduleCode"`
	Name         *string `json:"name"`
	IsTest       *bool   `json:"isTest"`
	Status       *string `json:"status"`
	Source       *string `json:"source"`
	Notes        *string `json:"notes"`
	Author       string  `json:"author"`
	Reason       string  `json:"reason"`
}

func (f experimentFields) applyTo(e *store.Experiment) {
	set(&e.ScheduleCode, f.ScheduleCode)
	set(&e.Name, f.Name)
	set(&e.IsTest, f.IsTest)
	set(&e.Status, f.Status)
	set(&e.Source, f.Source)
	set(&e.Notes, f.Notes)
	e.Author, e.Reason = f.Author, f.Reason
}

// assignmentFields is the body of POST /v1/sessions/{session}/assignments; nil fields keep the current value.
type assignmentFields struct {
	ExperimentID *string `json:"experimentId"` // "" removes the session from its experiment
	Participant  *string `json:"participant"`
	Role         *string `json:"role"`
	Included     *bool   `json:"included"`
	Author       string  `json:"author"`
	Reason       string  `json:"reason"`
}

func set[T any](target *T, value *T) {
	if value != nil {
		*target = *value
	}
}

// decodeStrict reads a JSON body and rejects unknown fields, so a typo can't silently change nothing.
func decodeStrict(w http.ResponseWriter, r *http.Request, into any) bool {
	decoder := json.NewDecoder(io.LimitReader(r.Body, maxOperatorBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

func validateExperiment(e store.Experiment) error {
	switch {
	case e.Author == "":
		return errors.New("author is required")
	case e.Name == "" && e.ScheduleCode == "":
		return errors.New("name or scheduleCode is required")
	case !experimentStatuses[e.Status]:
		return errors.New("status must be planned, valid, pilot or aborted")
	case !experimentSources[e.Source]:
		return errors.New("source must be manual or import")
	}
	return nil
}

// scheduleCodeTaken reports whether another experiment already uses the (non-empty) schedule code.
func (s *server) scheduleCodeTaken(r *http.Request, e store.Experiment) (bool, error) {
	if e.ScheduleCode == "" {
		return false, nil
	}
	experiments, err := s.store.Experiments(r.Context())
	if err != nil {
		return false, err
	}
	for _, other := range experiments {
		if other.ID != e.ID && other.ScheduleCode == e.ScheduleCode {
			return true, nil
		}
	}
	return false, nil
}

func (s *server) experiments(w http.ResponseWriter, r *http.Request) {
	experiments, err := s.store.Experiments(r.Context())
	if err != nil {
		s.internalError(w, "listing experiments", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"experiments": experiments})
}

func (s *server) createExperiment(w http.ResponseWriter, r *http.Request) {
	var fields experimentFields
	if !decodeStrict(w, r, &fields) {
		return
	}
	now := time.Now().UnixMicro()
	experiment := store.Experiment{ID: newUUID(), Version: 1, Status: "planned", Source: "manual", CreatedUTCUs: now, UpdatedUTCUs: now}
	fields.applyTo(&experiment)
	s.saveExperiment(w, r, experiment, http.StatusCreated)
}

func (s *server) updateExperiment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("experiment")
	if !protocol.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "experiment must be a UUID")
		return
	}
	var fields experimentFields
	if !decodeStrict(w, r, &fields) {
		return
	}
	current, found := s.currentExperiment(w, r, id)
	if !found {
		return
	}
	next := current
	next.Version++
	next.UpdatedUTCUs = max(time.Now().UnixMicro(), current.UpdatedUTCUs)
	fields.applyTo(&next)
	s.saveExperiment(w, r, next, http.StatusOK)
}

func (s *server) saveExperiment(w http.ResponseWriter, r *http.Request, experiment store.Experiment, status int) {
	if err := validateExperiment(experiment); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	taken, err := s.scheduleCodeTaken(r, experiment)
	if err != nil {
		s.internalError(w, "checking schedule codes", err)
		return
	}
	if taken {
		writeError(w, http.StatusConflict, "another experiment already has this schedule code")
		return
	}
	if err := s.store.SaveExperiment(r.Context(), experiment); err != nil {
		s.internalError(w, "saving experiment", err)
		return
	}
	writeJSON(w, status, experiment)
}

// currentExperiment returns the latest version, or answers 404 (or 500) and returns false.
func (s *server) currentExperiment(w http.ResponseWriter, r *http.Request, id string) (store.Experiment, bool) {
	history, err := s.store.ExperimentHistory(r.Context(), id)
	if err != nil {
		s.internalError(w, "reading experiment", err)
		return store.Experiment{}, false
	}
	if len(history) == 0 {
		writeError(w, http.StatusNotFound, "no such experiment")
		return store.Experiment{}, false
	}
	return history[len(history)-1], true
}

// experiment answers everything about one experiment: its versions, its sessions (after assignments) and the
// recording markers logged for it or in its sessions.
func (s *server) experiment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("experiment")
	if !protocol.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "experiment must be a UUID")
		return
	}
	history, err := s.store.ExperimentHistory(r.Context(), id)
	if err != nil {
		s.internalError(w, "reading experiment", err)
		return
	}
	if len(history) == 0 {
		writeError(w, http.StatusNotFound, "no such experiment")
		return
	}
	sessions, err := s.store.Sessions(r.Context(), store.SessionFilter{Experiment: id, Limit: 10_000})
	if err != nil {
		s.internalError(w, "listing sessions", err)
		return
	}
	ids := make([]string, len(sessions))
	for i, session := range sessions {
		ids[i] = session.Session
	}
	markers, err := s.store.Markers(r.Context(), id, ids)
	if err != nil {
		s.internalError(w, "listing markers", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"experiment": history[len(history)-1], "history": history, "sessions": sessions, "markers": markers,
	})
}

func (s *server) assignments(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("session")
	if !protocol.IsUUID(session) {
		writeError(w, http.StatusBadRequest, "session must be a UUID")
		return
	}
	assignments, err := s.store.Assignments(r.Context(), session)
	if err != nil {
		s.internalError(w, "listing assignments", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session": session, "assignments": assignments})
}

// assign appends a correction: the session's current effective assignment with the given fields changed.
func (s *server) assign(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("session")
	if !protocol.IsUUID(session) {
		writeError(w, http.StatusBadRequest, "session must be a UUID")
		return
	}
	var fields assignmentFields
	if !decodeStrict(w, r, &fields) {
		return
	}
	switch {
	case fields.Author == "" || fields.Reason == "":
		writeError(w, http.StatusBadRequest, "author and reason are required")
		return
	case fields.ExperimentID == nil && fields.Participant == nil && fields.Role == nil && fields.Included == nil:
		writeError(w, http.StatusBadRequest, "nothing to change: give experimentId, participant, role or included")
		return
	case fields.ExperimentID != nil && *fields.ExperimentID != "" && !protocol.IsUUID(*fields.ExperimentID):
		writeError(w, http.StatusBadRequest, `experimentId must be a UUID or ""`)
		return
	}

	sessions, err := s.store.Sessions(r.Context(), store.SessionFilter{Session: session, Limit: 1})
	if err != nil {
		s.internalError(w, "reading session", err)
		return
	}
	if len(sessions) == 0 {
		writeError(w, http.StatusNotFound, "no such session")
		return
	}
	if fields.ExperimentID != nil && *fields.ExperimentID != "" {
		history, err := s.store.ExperimentHistory(r.Context(), *fields.ExperimentID)
		if err != nil {
			s.internalError(w, "reading experiment", err)
			return
		}
		if len(history) == 0 {
			writeError(w, http.StatusUnprocessableEntity, "no such experiment")
			return
		}
	}

	current := sessions[0]
	assignment := store.Assignment{
		Session: session, Version: 1, ExperimentID: current.ExperimentID, Participant: current.Participant,
		Role: current.Role, Included: current.Included, Author: fields.Author, Reason: fields.Reason,
		DecidedUTCUs: time.Now().UnixMicro(),
	}
	if current.Assignment != nil {
		assignment.Version = current.Assignment.Version + 1
	}
	set(&assignment.ExperimentID, fields.ExperimentID)
	set(&assignment.Participant, fields.Participant)
	set(&assignment.Role, fields.Role)
	set(&assignment.Included, fields.Included)
	if err := s.store.AddAssignment(r.Context(), assignment); err != nil {
		s.internalError(w, "saving assignment", err)
		return
	}
	writeJSON(w, http.StatusCreated, assignment)
}

// newUUID returns a random (version 4) UUID in the protocol's form.
func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}
