package api

import (
	"net/http"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/clock"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
)

// clockFit fits the clock of the session's run from what is stored now, so it improves as segments arrive;
// found is false for an unknown session.
func (s *server) clockFit(r *http.Request, session string) (fit clock.Fit, run string, found bool, err error) {
	input, found, err := s.store.ClockInput(r.Context(), session)
	if err != nil || !found {
		return clock.Fit{}, "", found, err
	}
	return clock.Estimate(input.Probes, input.Resumes), input.Run, true, nil
}

// clockOfSession returns the fit that maps the session's mono times onto server UTC.
func (s *server) clockOfSession(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("session")
	if !protocol.IsUUID(session) {
		writeError(w, http.StatusBadRequest, "session must be a UUID")
		return
	}
	fit, run, found, err := s.clockFit(r, session)
	if err != nil {
		s.internalError(w, "fitting the clock", err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "unknown session")
		return
	}
	if len(fit.Segments) == 0 {
		writeError(w, http.StatusNotFound, "no clock probes in this session's run")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Session string `json:"session"`
		Run     string `json:"run"`
		clock.Fit
	}{session, run, fit})
}
