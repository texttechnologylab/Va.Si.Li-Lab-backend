package api

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/audio"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
)

// audioStream reads which stream a request is for: ?path=mic (the default) or ?path=<path>&peer=<peer> for what
// was heard from a peer. It writes the error response and returns false when the query is invalid.
func audioStream(w http.ResponseWriter, r *http.Request) (audio.StreamKey, bool) {
	query := r.URL.Query()
	stream := audio.StreamKey{Path: query.Get("path"), Peer: query.Get("peer")}
	if stream.Path == "" {
		stream.Path = audio.Mic.Path
	}
	if (stream.Path == audio.Mic.Path) != (stream.Peer == "") {
		writeError(w, http.StatusBadRequest, "path=mic takes no peer; any other path needs one")
		return audio.StreamKey{}, false
	}
	return stream, true
}

// audioLayout plans one audio stream of a session; it writes the error response and returns false when there is none.
func (s *server) audioLayout(w http.ResponseWriter, r *http.Request) (string, audio.StreamKey, audio.Layout, bool) {
	session := r.PathValue("session")
	if !protocol.IsUUID(session) {
		writeError(w, http.StatusBadRequest, "session must be a UUID")
		return "", audio.StreamKey{}, audio.Layout{}, false
	}
	stream, ok := audioStream(w, r)
	if !ok {
		return "", audio.StreamKey{}, audio.Layout{}, false
	}
	chunks, err := s.store.AudioChunks(r.Context(), session, stream)
	if err != nil {
		s.internalError(w, "listing audio", err)
		return "", audio.StreamKey{}, audio.Layout{}, false
	}
	layout, err := audio.Plan(chunks)
	if errors.Is(err, audio.ErrNoAudio) {
		writeError(w, http.StatusNotFound, "no audio in this session")
		return "", audio.StreamKey{}, audio.Layout{}, false
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return "", audio.StreamKey{}, audio.Layout{}, false
	}
	layout.StreamKey = stream
	return session, stream, layout, true
}

// audioWav streams one audio stream of the session as one 16-bit mono WAV, gaps filled with silence.
func (s *server) audioWav(w http.ResponseWriter, r *http.Request) {
	session, stream, layout, ok := s.audioLayout(w, r)
	if !ok {
		return
	}
	name := session
	if stream != audio.Mic {
		name += "-" + stream.Path + "-" + stream.Peer
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.wav"`)
	err := audio.WriteWAV(w, layout, func(seqs []int64) (map[int64][]byte, error) {
		return s.store.AudioBodies(r.Context(), session, stream, seqs)
	})
	if err != nil {
		// The header is out already; the client sees a short file
		slog.Error("writing audio failed", "session", session, "err", err)
	}
}

// audioManifest maps WAV samples to the chunks they came from, and onto server time when the clock was probed.
func (s *server) audioManifest(w http.ResponseWriter, r *http.Request) {
	session, _, layout, ok := s.audioLayout(w, r)
	if !ok {
		return
	}
	fit, _, found, err := s.clockFit(r, session)
	if err != nil {
		s.internalError(w, "fitting the clock", err)
		return
	}
	if found && len(fit.Segments) > 0 {
		layout.MapToServer(func(mono int64) int64 {
			server, _ := fit.ServerUs(mono)
			return server
		}, fit.Version)
	}
	writeJSON(w, http.StatusOK, layout)
}

// audioStreams lists the session's audio streams.
func (s *server) audioStreams(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("session")
	if !protocol.IsUUID(session) {
		writeError(w, http.StatusBadRequest, "session must be a UUID")
		return
	}
	streams, err := s.store.AudioStreams(r.Context(), session)
	if err != nil {
		s.internalError(w, "listing audio streams", err)
		return
	}
	writeJSON(w, http.StatusOK, streams)
}
