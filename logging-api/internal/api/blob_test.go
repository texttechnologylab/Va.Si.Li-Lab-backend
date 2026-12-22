package api

import (
	"encoding/binary"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/audio"
)

func blobPath(index int) string { return fmt.Sprintf("/v1/runs/%s/blobs/%d", run, index) }

// blobSegmentBody is a blob segment with one audio.mic chunk per body (int16 samples, 2 bytes each).
func blobSegmentBody(index int, bodies ...[]byte) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, `{"segment":{"run":"%s","index":%d,"session":"%s","device":"%s","created":1,"protocol":1}}`+"\n", run, index, session, device)
	for i, body := range bodies {
		fmt.Fprintf(&sb, `{"ch":"audio.mic","seq":%d,"v":1,"mono":%d,"utc":%d,"frame":1,"bytes":%d,"data":{"run":0,"firstSampleIndex":%d,"sampleCount":%d,"sampleRate":16000,"firstSampleMono":%d,"rms":0.0,"peak":0.0}}`+"\n",
			i, i, i, len(body), i*len(body)/2, len(body)/2, i)
		sb.Write(body)
	}
	return sb.String()
}

func TestBlobUpload_StoresValidSegment(t *testing.T) {
	st := newFakeStore()
	rec := put(t, newServer(st), blobPath(3), gzipped(t, blobSegmentBody(3, []byte{1, 0, 0xff, 0x7f})), true, key)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if len(st.insertedBlobs) != 1 || len(st.inserted) != 0 || string(st.insertedBlobs[0].Records[0].Body) != "\x01\x00\xff\x7f" {
		t.Fatalf("inserted blobs %+v, segments %+v", st.insertedBlobs, st.inserted)
	}
}

func TestBlobUpload_RetryAndConflict(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)
	body := gzipped(t, blobSegmentBody(3, []byte{1, 0}))
	put(t, h, blobPath(3), body, true, key)

	if rec := put(t, h, blobPath(3), body, true, key); rec.Code != http.StatusOK {
		t.Errorf("identical retry: status %d", rec.Code)
	}
	if rec := put(t, h, blobPath(3), gzipped(t, blobSegmentBody(3, []byte{2, 0})), true, key); rec.Code != http.StatusConflict {
		t.Errorf("different content: status %d", rec.Code)
	}
	// Segment and blob indexes are separate namespaces
	if rec := put(t, h, segmentPath(3), gzipped(t, segmentBody(3, `{}`)), true, key); rec.Code != http.StatusCreated {
		t.Errorf("record segment with the same index: status %d", rec.Code)
	}
	if len(st.insertedBlobs) != 1 {
		t.Errorf("inserted %d blob segments", len(st.insertedBlobs))
	}
}

func TestBlobUpload_InvalidIsUnprocessable(t *testing.T) {
	broken := strings.Replace(blobSegmentBody(3, []byte{1, 0}), `"sampleCount":1`, `"sampleCount":5`, 1)
	rec := put(t, newServer(newFakeStore()), blobPath(3), gzipped(t, broken), true, key)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
}

func TestBlobUpload_NeedsKeyAndGzip(t *testing.T) {
	h := newServer(newFakeStore())
	if rec := put(t, h, blobPath(3), gzipped(t, blobSegmentBody(3)), true, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no key: status %d", rec.Code)
	}
	if rec := put(t, h, blobPath(3), []byte(blobSegmentBody(3)), false, key); rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("not gzip-encoded: status %d", rec.Code)
	}
}

func pcm(values ...int16) []byte {
	b := make([]byte, 2*len(values))
	for i, v := range values {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(v))
	}
	return b
}

func TestAudio_WavWithGapAndManifest(t *testing.T) {
	st := newFakeStore()
	st.audioChunks[audio.Mic] = []audio.Chunk{
		{Seq: 0, Run: 0, FirstSampleIndex: 0, SampleCount: 2, SampleRate: 16000, FirstSampleMono: 1_000_000},
		{Seq: 2, Run: 0, FirstSampleIndex: 4, SampleCount: 1, SampleRate: 16000, FirstSampleMono: 1_000_250},
	}
	st.audioBodies[0] = pcm(10, 20)
	st.audioBodies[2] = pcm(30)
	h := newServer(st)

	rec := get(h, "/v1/sessions/"+session+"/audio.wav", operatorKey)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "audio/wav" {
		t.Fatalf("status %d, type %q: %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
	wav := rec.Body.Bytes()
	if len(wav) != 44+10 || string(wav[44:]) != string(pcm(10, 20, 0, 0, 30)) {
		t.Errorf("wav data = %v", wav[44:])
	}

	rec = get(h, "/v1/sessions/"+session+"/audio.json", operatorKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest: status %d %s", rec.Code, rec.Body)
	}
	manifest := decode[audio.Layout](t, rec)
	if manifest.SampleRate != 16000 || manifest.TotalSamples != 5 || len(manifest.Placements) != 2 || manifest.Placements[1].Offset != 4 {
		t.Errorf("manifest = %+v", manifest)
	}
}

func TestAudio_NoAudioIsNotFound(t *testing.T) {
	h := newServer(newFakeStore())
	if rec := get(h, "/v1/sessions/"+session+"/audio.wav", operatorKey); rec.Code != http.StatusNotFound {
		t.Errorf("wav: status %d", rec.Code)
	}
	if rec := get(h, "/v1/sessions/"+session+"/audio.json", operatorKey); rec.Code != http.StatusNotFound {
		t.Errorf("manifest: status %d", rec.Code)
	}
	if rec := get(h, "/v1/sessions/nope/audio.wav", operatorKey); rec.Code != http.StatusBadRequest {
		t.Errorf("bad session: status %d", rec.Code)
	}
}
