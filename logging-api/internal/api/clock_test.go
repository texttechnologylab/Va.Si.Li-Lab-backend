package api

import (
	"net/http"
	"testing"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/audio"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/clock"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/store"
)

// serverOffset is server UTC minus client mono in these tests.
const serverOffset = int64(1_761_134_400_000_000)

// exactProbe is a probe at client mono t0 with 1 ms each way, so its offset is exactly serverOffset.
func exactProbe(t0 int64) clock.Probe {
	t1 := t0 + 1_000 + serverOffset
	return clock.Probe{T0: t0, T1: t1, T2: t1 + 40, T3: t0 + 2_040}
}

type clockResponse struct {
	Session  string          `json:"session"`
	Run      string          `json:"run"`
	Version  int             `json:"version"`
	Probes   int             `json:"probes"`
	Segments []clock.Segment `json:"segments"`
}

func TestClock_FitsTheSessionsRun(t *testing.T) {
	st := newFakeStore()
	st.clockInputs[session] = store.ClockInput{Run: run, Probes: []clock.Probe{exactProbe(900_000), exactProbe(15_900_000)}}

	rec := get(newServer(st), "/v1/sessions/"+session+"/clock", operatorKey)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	got := decode[clockResponse](t, rec)
	if got.Session != session || got.Run != run || got.Version != clock.Version || got.Probes != 2 || len(got.Segments) != 1 {
		t.Fatalf("clock = %+v", got)
	}
	s := got.Segments[0]
	if s.OffsetUs != serverOffset || s.Probes != 2 {
		t.Errorf("segment = %+v", s)
	}
}

func TestClock_NotFound(t *testing.T) {
	st := newFakeStore()
	st.clockInputs[session] = store.ClockInput{Run: run}
	h := newServer(st)

	if rec := get(h, "/v1/sessions/"+session+"/clock", operatorKey); rec.Code != http.StatusNotFound {
		t.Errorf("no probes: status %d", rec.Code)
	}
	if rec := get(h, "/v1/sessions/"+device+"/clock", operatorKey); rec.Code != http.StatusNotFound {
		t.Errorf("unknown session: status %d", rec.Code)
	}
	if rec := get(h, "/v1/sessions/nope/clock", operatorKey); rec.Code != http.StatusBadRequest {
		t.Errorf("bad session: status %d", rec.Code)
	}
}

func TestClock_NeedsOperator(t *testing.T) {
	st := newFakeStore()
	st.clockInputs[session] = store.ClockInput{Run: run, Probes: []clock.Probe{exactProbe(900_000)}}

	if rec := get(newServer(st), "/v1/sessions/"+session+"/clock", key); rec.Code != http.StatusForbidden {
		t.Errorf("ingest key: status %d", rec.Code)
	}
}

func TestAudio_ManifestMapsOntoServerTime(t *testing.T) {
	st := newFakeStore()
	st.audioChunks[audio.Mic] = []audio.Chunk{
		{Seq: 0, Run: 0, FirstSampleIndex: 0, SampleCount: 2, SampleRate: 16000, FirstSampleMono: 1_000_000},
		{Seq: 1, Run: 1, FirstSampleIndex: 0, SampleCount: 1, SampleRate: 16000, FirstSampleMono: 3_000_000},
	}
	h := newServer(st)

	manifest := decode[audio.Layout](t, get(h, "/v1/sessions/"+session+"/audio.json", operatorKey))
	if manifest.FirstSampleServerUs != nil || manifest.Placements[0].FirstSampleServerUs != nil {
		t.Errorf("server time without clock probes: %+v", manifest)
	}

	st.clockInputs[session] = store.ClockInput{Run: run, Probes: []clock.Probe{exactProbe(900_000)}}
	manifest = decode[audio.Layout](t, get(h, "/v1/sessions/"+session+"/audio.json", operatorKey))
	if manifest.FirstSampleServerUs == nil || *manifest.FirstSampleServerUs != 1_000_000+serverOffset {
		t.Fatalf("firstSampleServerUs = %v", manifest.FirstSampleServerUs)
	}
	if p := manifest.Placements[1].FirstSampleServerUs; p == nil || *p != 3_000_000+serverOffset {
		t.Errorf("second placement = %+v", manifest.Placements[1])
	}
	if manifest.ClockVersion != clock.Version {
		t.Errorf("clockVersion = %d", manifest.ClockVersion)
	}
}

func TestAudio_ReceivedStreams(t *testing.T) {
	const peer = "ec1639a1-766f-4737-951a-daac5636b714"
	st := newFakeStore()
	received := audio.StreamKey{Path: "webrtc", Peer: peer}
	st.audioStreams = []audio.Stream{
		{StreamKey: audio.Mic, Chunks: 3, FirstSampleMono: 1_000_000},
		{StreamKey: received, Chunks: 1, FirstSampleMono: 1_200_000},
	}
	st.audioChunks[received] = []audio.Chunk{{Seq: 5, Run: 0, SampleCount: 2, SampleRate: 16000, FirstSampleMono: 1_200_000}}
	st.audioBodies[5] = pcm(7, 8)
	h := newServer(st)

	streams := decode[[]audio.Stream](t, get(h, "/v1/sessions/"+session+"/audio/streams", operatorKey))
	if len(streams) != 2 || streams[1].Path != "webrtc" || streams[1].Peer != peer || streams[1].Chunks != 1 {
		t.Fatalf("streams = %+v", streams)
	}

	rec := get(h, "/v1/sessions/"+session+"/audio.wav?path=webrtc&peer="+peer, operatorKey)
	if rec.Code != http.StatusOK || string(rec.Body.Bytes()[44:]) != string(pcm(7, 8)) {
		t.Fatalf("status %d: %v", rec.Code, rec.Body.Bytes())
	}
	for _, q := range st.audioQueries {
		if q != received {
			t.Errorf("loaded stream %+v", q)
		}
	}
	manifest := decode[audio.Layout](t, get(h, "/v1/sessions/"+session+"/audio.json?path=webrtc&peer="+peer, operatorKey))
	if manifest.Path != "webrtc" || manifest.Peer != peer {
		t.Errorf("manifest stream = %q %q", manifest.Path, manifest.Peer)
	}
}

func TestAudio_StreamQueryIsChecked(t *testing.T) {
	h := newServer(newFakeStore())
	for _, query := range []string{"?path=webrtc", "?path=mic&peer=x", "?peer=x"} {
		if rec := get(h, "/v1/sessions/"+session+"/audio.wav"+query, operatorKey); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", query, rec.Code)
		}
	}
	if rec := get(h, "/v1/sessions/"+session+"/audio/streams", key); rec.Code != http.StatusForbidden {
		t.Errorf("streams with ingest key: status %d", rec.Code)
	}
}
