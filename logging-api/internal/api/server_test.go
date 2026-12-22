package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/audio"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/store"
)

const (
	key         = "test-key"
	operatorKey = "operator-key"
	run         = "6f1c2a9e-0000-4000-8000-000000000001"
	session     = "b0e2c1d3-0000-4000-8000-000000000002"
	device      = "91aa0b1c-0000-4000-8000-000000000003"
)

type segmentKey struct {
	run   string
	index int
}

type fakeStore struct {
	segments      map[segmentKey]string
	inserted      []*protocol.Segment
	blobSegments  map[segmentKey]string
	insertedBlobs []*protocol.Segment
	insertErr     error
	pingErr       error
	coverage      []store.ChannelCoverage
	audioChunks   map[audio.StreamKey][]audio.Chunk
	audioBodies   map[int64][]byte
	audioStreams  []audio.Stream
	audioQueries  []audio.StreamKey // streams whose chunks or bodies were loaded
	clockInputs   map[string]store.ClockInput
	sessions      []store.Session
	experiments   []store.Experiment // every saved version, in order
	assignments   []store.Assignment
	markers       []store.Marker
	markerQueries []markerQuery
	windows       []store.Window // every saved version, in order
	claims        []store.Claim  // every saved version, in order
	claimsMu      sync.Mutex
}

func (f *fakeStore) SaveWindow(_ context.Context, w store.Window) error {
	f.windows = append(f.windows, w)
	return nil
}

func (f *fakeStore) Windows(context.Context) ([]store.Window, error) {
	latest := map[string]int{}
	found := []store.Window{}
	for _, w := range f.windows {
		if i, seen := latest[w.ID]; seen {
			found[i] = w
		} else {
			latest[w.ID] = len(found)
			found = append(found, w)
		}
	}
	return found, nil
}

func (f *fakeStore) SaveClaim(_ context.Context, c store.Claim) error {
	f.claimsMu.Lock()
	defer f.claimsMu.Unlock()
	f.claims = append(f.claims, c)
	return nil
}

func (f *fakeStore) Claims(_ context.Context, study string) ([]store.Claim, error) {
	f.claimsMu.Lock()
	defer f.claimsMu.Unlock()
	latest := map[string]int{}
	found := []store.Claim{}
	for _, c := range f.claims {
		if study != "" && c.Study != study {
			continue
		}
		if i, seen := latest[c.ID]; seen {
			found[i] = c
		} else {
			latest[c.ID] = len(found)
			found = append(found, c)
		}
	}
	return found, nil
}

type markerQuery struct {
	experiment string
	sessions   []string
}

func newFakeStore() *fakeStore {
	return &fakeStore{segments: map[segmentKey]string{}, blobSegments: map[segmentKey]string{}, audioBodies: map[int64][]byte{},
		audioChunks: map[audio.StreamKey][]audio.Chunk{}, clockInputs: map[string]store.ClockInput{},
		sessions: []store.Session{{Session: session, Run: run, Role: "interviewer", Included: true,
			Captured: store.Captured{Role: "interviewer"}}}}
}

func (f *fakeStore) FindBlobSegment(_ context.Context, run string, index int) (string, bool, error) {
	hash, ok := f.blobSegments[segmentKey{run, index}]
	return hash, ok, nil
}

func (f *fakeStore) InsertBlobSegment(_ context.Context, s *protocol.Segment, hash string, _ time.Time) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	f.insertedBlobs = append(f.insertedBlobs, s)
	f.blobSegments[segmentKey{s.Header.Run, s.Header.Index}] = hash
	return nil
}

func (f *fakeStore) AudioStreams(context.Context, string) ([]audio.Stream, error) {
	return f.audioStreams, nil
}

func (f *fakeStore) AudioChunks(_ context.Context, _ string, stream audio.StreamKey) ([]audio.Chunk, error) {
	f.audioQueries = append(f.audioQueries, stream)
	return f.audioChunks[stream], nil
}

func (f *fakeStore) AudioBodies(_ context.Context, _ string, stream audio.StreamKey, seqs []int64) (map[int64][]byte, error) {
	f.audioQueries = append(f.audioQueries, stream)
	found := map[int64][]byte{}
	for _, seq := range seqs {
		if body, ok := f.audioBodies[seq]; ok {
			found[seq] = body
		}
	}
	return found, nil
}

func (f *fakeStore) ClockInput(_ context.Context, session string) (store.ClockInput, bool, error) {
	input, ok := f.clockInputs[session]
	return input, ok, nil
}

func (f *fakeStore) Ping(context.Context) error { return f.pingErr }

func (f *fakeStore) FindSegment(_ context.Context, run string, index int) (string, bool, error) {
	hash, ok := f.segments[segmentKey{run, index}]
	return hash, ok, nil
}

func (f *fakeStore) InsertSegment(_ context.Context, s *protocol.Segment, hash string, _ time.Time) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	f.inserted = append(f.inserted, s)
	f.segments[segmentKey{s.Header.Run, s.Header.Index}] = hash
	return nil
}

func (f *fakeStore) Receipt(_ context.Context, run string) (*store.Receipt, error) {
	return &store.Receipt{Run: run, Segments: uint64(len(f.inserted))}, nil
}

func (f *fakeStore) Sessions(_ context.Context, filter store.SessionFilter) ([]store.Session, error) {
	found := []store.Session{}
	for _, s := range f.sessions {
		if (filter.Session == "" || s.Session == filter.Session) && (filter.Experiment == "" || s.ExperimentID == filter.Experiment) {
			found = append(found, s)
		}
	}
	return found, nil
}

func (f *fakeStore) Coverage(_ context.Context, _ string, _ int64) ([]store.ChannelCoverage, error) {
	return f.coverage, nil
}

func (f *fakeStore) SaveExperiment(_ context.Context, e store.Experiment) error {
	f.experiments = append(f.experiments, e)
	return nil
}

func (f *fakeStore) Experiments(context.Context) ([]store.Experiment, error) {
	latest := map[string]store.Experiment{}
	var order []string
	for _, e := range f.experiments {
		if _, seen := latest[e.ID]; !seen {
			order = append(order, e.ID)
		}
		latest[e.ID] = e
	}
	experiments := []store.Experiment{}
	for _, id := range order {
		experiments = append(experiments, latest[id])
	}
	return experiments, nil
}

func (f *fakeStore) ExperimentHistory(_ context.Context, id string) ([]store.Experiment, error) {
	history := []store.Experiment{}
	for _, e := range f.experiments {
		if e.ID == id {
			history = append(history, e)
		}
	}
	return history, nil
}

// AddAssignment also applies the assignment to the fake's session, as the real store's Sessions does.
func (f *fakeStore) AddAssignment(_ context.Context, a store.Assignment) error {
	f.assignments = append(f.assignments, a)
	for i := range f.sessions {
		if s := &f.sessions[i]; s.Session == a.Session {
			s.ExperimentID, s.Participant, s.Role, s.Included = a.ExperimentID, a.Participant, a.Role, a.Included
			assignment := a
			s.Assignment = &assignment
		}
	}
	return nil
}

func (f *fakeStore) Assignments(_ context.Context, session string) ([]store.Assignment, error) {
	found := []store.Assignment{}
	for _, a := range f.assignments {
		if a.Session == session {
			found = append(found, a)
		}
	}
	return found, nil
}

func (f *fakeStore) Markers(_ context.Context, experiment string, sessions []string) ([]store.Marker, error) {
	f.markerQueries = append(f.markerQueries, markerQuery{experiment, sessions})
	return f.markers, nil
}

func newServer(st *fakeStore) http.Handler {
	return NewServer(st, Config{Keys: []string{key}, OperatorKeys: []string{operatorKey}, MaxBodyBytes: 1 << 20,
		MaxUncompressedBytes: 4 << 20, Limits: protocol.DefaultLimits()})
}

func segmentBody(index int, records ...string) string {
	lines := []string{fmt.Sprintf(`{"segment":{"run":"%s","index":%d,"session":"%s","device":"%s","created":1,"protocol":1}}`, run, index, session, device)}
	for i, data := range records {
		lines = append(lines, fmt.Sprintf(`{"ch":"app.pause","seq":%d,"v":1,"mono":%d,"utc":%d,"frame":1,"data":%s}`, i, i, i, data))
	}
	return strings.Join(lines, "\n") + "\n"
}

func gzipped(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func put(t *testing.T, h http.Handler, path string, body []byte, gzipEncoded bool, auth string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/x-ndjson")
	if gzipEncoded {
		req.Header.Set("Content-Encoding", "gzip")
	}
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func segmentPath(index int) string { return fmt.Sprintf("/v1/runs/%s/segments/%d", run, index) }

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("invalid JSON response %q: %v", rec.Body.String(), err)
	}
	return v
}

func TestUpload_StoresValidSegment(t *testing.T) {
	st := newFakeStore()
	rec := put(t, newServer(st), segmentPath(3), gzipped(t, segmentBody(3, `{}`, `{}`)), true, key)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if len(st.inserted) != 1 || len(st.inserted[0].Records) != 2 {
		t.Fatalf("expected one inserted segment with two records, got %+v", st.inserted)
	}
	if body := decode[map[string]any](t, rec); body["status"] != "stored" || body["records"] != float64(2) {
		t.Errorf("unexpected body %v", body)
	}
}

func TestUpload_IdenticalRetry_IsAcknowledgedWithoutSecondInsert(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)
	body := gzipped(t, segmentBody(3, `{}`))
	put(t, h, segmentPath(3), body, true, key)

	rec := put(t, h, segmentPath(3), body, true, key)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if len(st.inserted) != 1 {
		t.Errorf("inserted %d times", len(st.inserted))
	}
	if decode[map[string]any](t, rec)["status"] != "duplicate" {
		t.Errorf("unexpected body %s", rec.Body)
	}
}

func TestUpload_SameKeyDifferentContent_Conflicts(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)
	put(t, h, segmentPath(3), gzipped(t, segmentBody(3, `{}`)), true, key)

	rec := put(t, h, segmentPath(3), gzipped(t, segmentBody(3, `{}`, `{}`)), true, key)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
}

func TestUpload_InvalidSegment_IsUnprocessableWithLine(t *testing.T) {
	rec := put(t, newServer(newFakeStore()), segmentPath(3), gzipped(t, segmentBody(3, `{}`, `{"x":1}`)), true, key)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	body := decode[map[string]any](t, rec)
	if body["line"] != float64(3) || !strings.Contains(body["error"].(string), `"x"`) {
		t.Errorf("unexpected body %v", body)
	}
}

func TestUpload_HeaderNotMatchingURL_IsUnprocessable(t *testing.T) {
	rec := put(t, newServer(newFakeStore()), segmentPath(4), gzipped(t, segmentBody(3, `{}`)), true, key)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
}

func TestUpload_Authentication(t *testing.T) {
	h := newServer(newFakeStore())
	body := gzipped(t, segmentBody(3, `{}`))

	if rec := put(t, h, segmentPath(3), body, true, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no key: status %d", rec.Code)
	}
	if rec := put(t, h, segmentPath(3), body, true, "wrong"); rec.Code != http.StatusUnauthorized {
		t.Errorf("wrong key: status %d", rec.Code)
	}
}

func TestUpload_BadRequests(t *testing.T) {
	h := newServer(newFakeStore())
	body := gzipped(t, segmentBody(3, `{}`))

	if rec := put(t, h, "/v1/runs/not-a-uuid/segments/3", body, true, key); rec.Code != http.StatusBadRequest {
		t.Errorf("bad run: status %d", rec.Code)
	}
	if rec := put(t, h, fmt.Sprintf("/v1/runs/%s/segments/-1", run), body, true, key); rec.Code != http.StatusBadRequest {
		t.Errorf("bad index: status %d", rec.Code)
	}
	if rec := put(t, h, segmentPath(3), []byte(segmentBody(3, `{}`)), false, key); rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("not gzip-encoded: status %d", rec.Code)
	}
	if rec := put(t, h, segmentPath(3), []byte("not gzip"), true, key); rec.Code != http.StatusBadRequest {
		t.Errorf("corrupt gzip: status %d", rec.Code)
	}
}

func TestUpload_TooLarge(t *testing.T) {
	st := newFakeStore()
	h := NewServer(st, Config{Keys: []string{key}, MaxBodyBytes: 64, MaxUncompressedBytes: 1 << 20, Limits: protocol.DefaultLimits()})
	big := gzipped(t, segmentBody(3, strings.Repeat(`{}`, 1)))
	big = append(big, bytes.Repeat([]byte{0}, 100)...)

	if rec := put(t, h, segmentPath(3), big, true, key); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("compressed too large: status %d", rec.Code)
	}

	h = NewServer(st, Config{Keys: []string{key}, MaxBodyBytes: 1 << 20, MaxUncompressedBytes: 100, Limits: protocol.DefaultLimits()})
	if rec := put(t, h, segmentPath(3), gzipped(t, segmentBody(3, `{}`, `{}`, `{}`)), true, key); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("uncompressed too large: status %d", rec.Code)
	}
}

func TestUpload_StoreFailure_IsServerError(t *testing.T) {
	st := newFakeStore()
	st.insertErr = errors.New("clickhouse down")

	rec := put(t, newServer(st), segmentPath(3), gzipped(t, segmentBody(3, `{}`)), true, key)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "clickhouse down") {
		t.Errorf("internal error leaked to client: %s", rec.Body)
	}
}

func TestTime_EchoesProbeWithServerStamps(t *testing.T) {
	h := newServer(newFakeStore())
	req := httptest.NewRequest(http.MethodPost, "/v1/time", strings.NewReader(`{"t0":123456}`))
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	before := time.Now().UnixMicro()

	h.ServeHTTP(rec, req)

	after := time.Now().UnixMicro()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	body := decode[map[string]int64](t, rec)
	if body["t0"] != 123456 {
		t.Errorf("t0 = %d", body["t0"])
	}
	if body["t1"] < before || body["t1"] > body["t2"] || body["t2"] > after {
		t.Errorf("stamps out of order: before %d, t1 %d, t2 %d, after %d", before, body["t1"], body["t2"], after)
	}
}

func TestTime_InvalidBody(t *testing.T) {
	h := newServer(newFakeStore())
	req := httptest.NewRequest(http.MethodPost, "/v1/time", strings.NewReader(`{"t0":"soon"}`))
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d", rec.Code)
	}
}

func get(h http.Handler, path, auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealth_NeedsNoKeyAndReflectsStore(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)

	if rec := get(h, "/v1/health", ""); rec.Code != http.StatusOK {
		t.Errorf("healthy: status %d", rec.Code)
	}
	st.pingErr = errors.New("down")
	if rec := get(h, "/v1/health", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("store down: status %d", rec.Code)
	}
}

func TestReadEndpoints(t *testing.T) {
	st := newFakeStore()
	st.coverage = []store.ChannelCoverage{{Channel: "player.head", Records: 10, Gaps: []store.Gap{}}}
	h := newServer(st)

	if rec := get(h, "/v1/runs/"+run+"/receipt", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("receipt without key: status %d", rec.Code)
	}
	rec := get(h, "/v1/runs/"+run+"/receipt", key)
	if rec.Code != http.StatusOK || decode[store.Receipt](t, rec).Run != run {
		t.Errorf("receipt: status %d %s", rec.Code, rec.Body)
	}

	rec = get(h, "/v1/sessions", operatorKey)
	if rec.Code != http.StatusOK || len(decode[map[string][]store.Session](t, rec)["sessions"]) != 1 {
		t.Errorf("sessions: status %d %s", rec.Code, rec.Body)
	}

	rec = get(h, "/v1/sessions/"+session+"/coverage", operatorKey)
	type coverageResponse struct {
		Session        string                  `json:"session"`
		GapThresholdMs int64                   `json:"gapThresholdMs"`
		Channels       []store.ChannelCoverage `json:"channels"`
	}
	if rec.Code != http.StatusOK || decode[coverageResponse](t, rec).Channels[0].Records != 10 {
		t.Errorf("coverage: status %d %s", rec.Code, rec.Body)
	}
	if rec := get(h, "/v1/sessions/nope/coverage", operatorKey); rec.Code != http.StatusBadRequest {
		t.Errorf("coverage with bad id: status %d", rec.Code)
	}
	if rec := get(h, "/v1/sessions/"+session+"/coverage?gapMs=abc", operatorKey); rec.Code != http.StatusBadRequest {
		t.Errorf("coverage with bad gapMs: status %d", rec.Code)
	}
}
