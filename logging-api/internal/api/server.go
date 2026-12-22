// Package api is the HTTP interface of the logging service (Va.Si.Li-Lab Documentation/LoggingProtocol.md, section 9).
package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/store"
)

type Config struct {
	// Keys accepted as "Authorization: Bearer <key>". Every endpoint except /v1/health needs one.
	Keys []string
	// OperatorKeys are accepted everywhere, and are the only keys for the operator endpoints (experiments and
	// assignments). Headsets get an ingest key (Keys) only, so a key taken from a build can't change study metadata.
	OperatorKeys []string
	// MaxBodyBytes limits the compressed upload, MaxUncompressedBytes the decompressed segment.
	MaxBodyBytes         int64
	MaxUncompressedBytes int64
	Limits               protocol.Limits
}

const defaultGapMs = 2000

type server struct {
	store  store.Store
	config Config
	// claimsMu makes handing out study lists one at a time, so two headsets never get the same list
	claimsMu sync.Mutex
}

func NewServer(st store.Store, config Config) http.Handler {
	s := &server{store: st, config: config}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/health", s.health)
	mux.HandleFunc("POST /v1/time", s.authorized(s.time))
	mux.HandleFunc("PUT /v1/runs/{run}/segments/{index}", s.authorized(s.upload(recordSegments(st))))
	mux.HandleFunc("PUT /v1/runs/{run}/blobs/{index}", s.authorized(s.upload(blobSegments(st))))
	mux.HandleFunc("GET /v1/runs/{run}/receipt", s.authorized(s.receipt))
	mux.HandleFunc("GET /v1/sessions", s.operator(s.sessions))
	mux.HandleFunc("GET /v1/sessions/{session}/coverage", s.operator(s.coverage))
	mux.HandleFunc("GET /v1/sessions/{session}/audio.wav", s.operator(s.audioWav))
	mux.HandleFunc("GET /v1/sessions/{session}/audio.json", s.operator(s.audioManifest))
	mux.HandleFunc("GET /v1/sessions/{session}/audio/streams", s.operator(s.audioStreams))
	mux.HandleFunc("GET /v1/sessions/{session}/clock", s.operator(s.clockOfSession))
	mux.HandleFunc("GET /v1/sessions/{session}/assignments", s.operator(s.assignments))
	mux.HandleFunc("POST /v1/sessions/{session}/assignments", s.operator(s.assign))
	mux.HandleFunc("GET /v1/experiments", s.operator(s.experiments))
	mux.HandleFunc("POST /v1/experiments", s.operator(s.createExperiment))
	mux.HandleFunc("GET /v1/experiments/{experiment}", s.operator(s.experiment))
	mux.HandleFunc("PATCH /v1/experiments/{experiment}", s.operator(s.updateExperiment))
	mux.HandleFunc("POST /v1/experiments/{experiment}/windows", s.operator(s.startWindow))
	mux.HandleFunc("GET /v1/windows", s.operator(s.windows))
	mux.HandleFunc("POST /v1/windows/{window}/stop", s.operator(s.stopWindow))
	mux.HandleFunc("GET /v1/studies", s.operator(s.studies))
	mux.HandleFunc("GET /v1/studies/{study}/claims", s.operator(s.claimsOfStudy))
	mux.HandleFunc("POST /v1/studies/{study}/claims", s.authorized(s.claimList))
	mux.HandleFunc("POST /v1/studies/{study}/claims/{claim}/heartbeat", s.authorized(s.heartbeat))
	mux.HandleFunc("POST /v1/studies/{study}/claims/{claim}/complete", s.authorized(s.completeClaim))
	mux.HandleFunc("POST /v1/studies/{study}/claims/{claim}/release", s.operator(s.releaseClaim))
	mux.HandleFunc("GET /{$}", s.overview)
	return mux
}

// segmentKind is what differs between uploading record segments and blob segments.
type segmentKind struct {
	name   string
	parse  func(r io.Reader, run string, index int, limits protocol.Limits) (*protocol.Segment, error)
	find   func(ctx context.Context, run string, index int) (string, bool, error)
	insert func(ctx context.Context, segment *protocol.Segment, hash string, receivedAt time.Time) error
}

func recordSegments(st store.Store) segmentKind {
	return segmentKind{name: "segments", parse: protocol.ParseSegment, find: st.FindSegment, insert: st.InsertSegment}
}

func blobSegments(st store.Store) segmentKind {
	return segmentKind{name: "blobs", parse: protocol.ParseBlobSegment, find: st.FindBlobSegment, insert: st.InsertBlobSegment}
}

func (s *server) authorized(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || !(matchesKey(token, s.config.Keys) || matchesKey(token, s.config.OperatorKeys)) {
			writeError(w, http.StatusUnauthorized, "missing or invalid API key")
			return
		}
		next(w, r)
	}
}

func (s *server) operator(next http.HandlerFunc) http.HandlerFunc {
	return s.authorized(func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !matchesKey(token, s.config.OperatorKeys) {
			writeError(w, http.StatusForbidden, "this endpoint needs an operator key")
			return
		}
		next(w, r)
	})
}

func matchesKey(token string, keys []string) bool {
	valid := false
	for _, key := range keys {
		if subtle.ConstantTimeCompare([]byte(token), []byte(key)) == 1 {
			valid = true
		}
	}
	return valid
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		slog.Error("health check failed", "err", err)
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// time answers a clock probe. t1 is taken first and t2 last, so the client can subtract the server's
// processing time from the round trip.
func (s *server) time(w http.ResponseWriter, r *http.Request) {
	t1 := time.Now().UnixMicro()
	var probe struct {
		T0 *int64 `json:"t0"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&probe); err != nil || probe.T0 == nil {
		writeError(w, http.StatusBadRequest, `expected {"t0": <client mono µs>}`)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"t0": *probe.T0, "t1": t1, "t2": time.Now().UnixMicro()})
}

// upload stores one segment of the given kind: 201 when new, 200 for an identical retry, 409 for different
// content under the same run and index, 422 when invalid (protocol section 9).
func (s *server) upload(kind segmentKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { s.putSegment(w, r, kind) }
}

func (s *server) putSegment(w http.ResponseWriter, r *http.Request, kind segmentKind) {
	run := r.PathValue("run")
	index, err := strconv.Atoi(r.PathValue("index"))
	if !protocol.IsUUID(run) || err != nil || index < 0 {
		writeError(w, http.StatusBadRequest, "expected /v1/runs/{run UUID}/"+kind.name+"/{index >= 0}")
		return
	}
	if !strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		writeError(w, http.StatusUnsupportedMediaType, "segments must be sent with Content-Encoding: gzip")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.config.MaxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "segment too large")
			return
		}
		writeError(w, http.StatusBadRequest, "could not read body")
		return
	}
	digest := sha256.Sum256(body)
	hash := hex.EncodeToString(digest[:])

	existing, found, err := kind.find(r.Context(), run, index)
	if err != nil {
		s.internalError(w, "looking up segment", err)
		return
	}
	if found {
		if existing == hash {
			writeJSON(w, http.StatusOK, map[string]any{"status": "duplicate"})
		} else {
			writeError(w, http.StatusConflict, "a different segment with this run and index is already stored")
		}
		return
	}

	plain, status, message := s.decompress(body)
	if status != 0 {
		writeError(w, status, message)
		return
	}
	segment, err := kind.parse(bytes.NewReader(plain), run, index, s.config.Limits)
	if err != nil {
		var invalid *protocol.ValidationError
		if errors.As(err, &invalid) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": invalid.Error(), "line": invalid.Line})
			return
		}
		writeError(w, http.StatusBadRequest, "could not read segment")
		return
	}

	if err := kind.insert(r.Context(), segment, hash, time.Now()); err != nil {
		s.internalError(w, "storing segment", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"status": "stored", "records": len(segment.Records)})
}

func (s *server) decompress(body []byte) (plain []byte, status int, message string) {
	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, http.StatusBadRequest, "body is not valid gzip"
	}
	plain, err = io.ReadAll(io.LimitReader(reader, s.config.MaxUncompressedBytes+1))
	if err != nil {
		return nil, http.StatusBadRequest, "body is not valid gzip"
	}
	if int64(len(plain)) > s.config.MaxUncompressedBytes {
		return nil, http.StatusRequestEntityTooLarge, "segment too large when decompressed"
	}
	return plain, 0, ""
}

func (s *server) receipt(w http.ResponseWriter, r *http.Request) {
	run := r.PathValue("run")
	if !protocol.IsUUID(run) {
		writeError(w, http.StatusBadRequest, "run must be a UUID")
		return
	}
	receipt, err := s.store.Receipt(r.Context(), run)
	if err != nil {
		s.internalError(w, "reading receipt", err)
		return
	}
	writeJSON(w, http.StatusOK, receipt)
}

func (s *server) sessions(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	filter := store.SessionFilter{Device: query.Get("device"), Room: query.Get("room"), Experiment: query.Get("experiment"), Limit: 200}
	if filter.Device != "" && !protocol.IsUUID(filter.Device) {
		writeError(w, http.StatusBadRequest, "device must be a UUID")
		return
	}
	if filter.Experiment != "" && !protocol.IsUUID(filter.Experiment) {
		writeError(w, http.StatusBadRequest, "experiment must be a UUID")
		return
	}
	if limit := query.Get("limit"); limit != "" {
		n, err := strconv.Atoi(limit)
		if err != nil || n < 1 || n > 10_000 {
			writeError(w, http.StatusBadRequest, "limit must be between 1 and 10000")
			return
		}
		filter.Limit = n
	}
	sessions, err := s.store.Sessions(r.Context(), filter)
	if err != nil {
		s.internalError(w, "listing sessions", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

func (s *server) coverage(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("session")
	if !protocol.IsUUID(session) {
		writeError(w, http.StatusBadRequest, "session must be a UUID")
		return
	}
	gapMs := int64(defaultGapMs)
	if value := r.URL.Query().Get("gapMs"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed < 1 {
			writeError(w, http.StatusBadRequest, "gapMs must be a positive integer")
			return
		}
		gapMs = parsed
	}
	channels, err := s.store.Coverage(r.Context(), session, gapMs*1000)
	if err != nil {
		s.internalError(w, "computing coverage", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"session": session, "gapThresholdMs": gapMs, "channels": channels})
}

func (s *server) internalError(w http.ResponseWriter, action string, err error) {
	slog.Error(action+" failed", "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Error("writing response failed", "err", err)
	}
}
