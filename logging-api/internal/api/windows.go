package api

import (
	_ "embed"
	"net/http"
	"strings"
	"time"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/store"
)

// Experiment windows: when an experiment ran in a room. Starting and stopping each append a version, stamped with
// the server's time, so sessions are placed by when they were recorded however late they upload.

//go:embed overview.html
var overviewPage []byte

// overview serves the operator page; it holds no data itself and asks for the operator key to call the API.
func (s *server) overview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(overviewPage)
}

func (s *server) windows(w http.ResponseWriter, r *http.Request) {
	windows, err := s.store.Windows(r.Context())
	if err != nil {
		s.internalError(w, "listing windows", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"windows": windows})
}

func (s *server) startWindow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("experiment")
	if !protocol.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "experiment must be a UUID")
		return
	}
	var body struct {
		Room   string `json:"room"`
		Author string `json:"author"`
	}
	if !decodeStrict(w, r, &body) {
		return
	}
	body.Room = strings.TrimSpace(body.Room)
	if body.Room == "" || body.Author == "" {
		writeError(w, http.StatusBadRequest, "room and author are required")
		return
	}
	if _, found := s.currentExperiment(w, r, id); !found {
		return
	}
	windows, err := s.store.Windows(r.Context())
	if err != nil {
		s.internalError(w, "listing windows", err)
		return
	}
	for _, other := range windows {
		if other.Room == body.Room && other.StopUTCUs == 0 {
			writeError(w, http.StatusConflict, "an experiment is already running in this room; stop it first")
			return
		}
	}
	now := time.Now().UnixMicro()
	window := store.Window{ID: newUUID(), Version: 1, ExperimentID: id, Room: body.Room, StartUTCUs: now,
		Author: body.Author, ChangedUTCUs: now}
	if err := s.store.SaveWindow(r.Context(), window); err != nil {
		s.internalError(w, "saving window", err)
		return
	}
	writeJSON(w, http.StatusCreated, window)
}

func (s *server) stopWindow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("window")
	if !protocol.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "window must be a UUID")
		return
	}
	var body struct {
		Author string `json:"author"`
	}
	if !decodeStrict(w, r, &body) {
		return
	}
	if body.Author == "" {
		writeError(w, http.StatusBadRequest, "author is required")
		return
	}
	windows, err := s.store.Windows(r.Context())
	if err != nil {
		s.internalError(w, "listing windows", err)
		return
	}
	for _, window := range windows {
		if window.ID != id {
			continue
		}
		if window.StopUTCUs != 0 {
			writeError(w, http.StatusConflict, "already stopped")
			return
		}
		now := max(time.Now().UnixMicro(), window.StartUTCUs)
		window.Version++
		window.StopUTCUs, window.Author, window.ChangedUTCUs = now, body.Author, now
		if err := s.store.SaveWindow(r.Context(), window); err != nil {
			s.internalError(w, "saving window", err)
			return
		}
		writeJSON(w, http.StatusOK, window)
		return
	}
	writeError(w, http.StatusNotFound, "no such window")
}
