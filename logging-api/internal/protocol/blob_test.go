package protocol

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// blobRecord is one record of a blob segment: the JSON line with "bytes", then the raw body.
func blobRecord(channel string, seq int, data string, body []byte) string {
	return fmt.Sprintf(`{"ch":"%s","seq":%d,"v":1,"mono":%d,"utc":%d,"frame":%d,"bytes":%d,"data":%s}`+"\n",
		channel, seq, 1000+seq, 1761134400200000+seq, 10+seq, len(body), data) + string(body)
}

func blobSegment(records ...string) string {
	return header(testRun, 42, testSession) + "\n" + strings.Join(records, "")
}

func audioData(samples int) string {
	return fmt.Sprintf(`{"run":0,"firstSampleIndex":0,"sampleCount":%d,"sampleRate":16000,"firstSampleMono":1000,"rms":0.1,"peak":0.5}`, samples)
}

func parseBlobs(t *testing.T, body string) (*Segment, error) {
	t.Helper()
	return ParseBlobSegment(strings.NewReader(body), testRun, 42, DefaultLimits())
}

func mustFailBlobs(t *testing.T, body string, wantRecord int, wantText string) {
	t.Helper()
	_, err := parseBlobs(t, body)
	verr, ok := err.(*ValidationError)
	if !ok {
		t.Fatalf("expected *ValidationError containing %q, got %T: %v", wantText, err, err)
	}
	if verr.Line != wantRecord || !strings.Contains(verr.Error(), wantText) {
		t.Errorf("got %q at %d, want %q at %d", verr.Error(), verr.Line, wantText, wantRecord)
	}
}

func TestParseBlobSegment_Valid(t *testing.T) {
	// Bodies are arbitrary bytes, including newlines and invalid UTF-8
	samples := []byte{0x00, 0x80, '\n', 0xff}
	packet := []byte{1, 2, 3, '\n', 0xfe, 0, 9}
	seg, err := parseBlobs(t, blobSegment(
		blobRecord("audio.mic", 0, audioData(2), samples),
		blobRecord("avatar.stream", 0, `{"lod":"Medium","stateBytes":3,"packetBytes":4}`, packet),
	))
	if err != nil {
		t.Fatal(err)
	}
	if seg.Header.Index != 42 || len(seg.Records) != 2 {
		t.Fatalf("segment = %+v", seg)
	}
	if !bytes.Equal(seg.Records[0].Body, samples) || !bytes.Equal(seg.Records[1].Body, packet) {
		t.Errorf("bodies = %v, %v", seg.Records[0].Body, seg.Records[1].Body)
	}
	if seg.Records[1].Channel != "avatar.stream" || seg.Records[1].Mono != 1000 || string(seg.Records[1].Data) != `{"lod":"Medium","stateBytes":3,"packetBytes":4}` {
		t.Errorf("record = %+v", seg.Records[1])
	}
}

func TestParseBlobSegment_HeaderOnly_IsValid(t *testing.T) {
	seg, err := parseBlobs(t, blobSegment())
	if err != nil || len(seg.Records) != 0 {
		t.Fatalf("seg = %+v, err = %v", seg, err)
	}
}

func TestParseBlobSegment_Errors(t *testing.T) {
	audio := blobRecord("audio.mic", 0, audioData(2), []byte{1, 2, 3, 4})
	mustFailBlobs(t, header(testRun, 7, testSession)+"\n", 1, "index")
	mustFailBlobs(t, blobSegment(audio, blobRecord("audio.mic", 0, audioData(1), []byte{1, 2})), 3, "duplicate")
	mustFailBlobs(t, blobSegment(blobRecord("app.pause", 0, `{}`, nil)), 2, "unknown blob channel")
	mustFailBlobs(t, blobSegment(blobRecord("audio.mic", 0, audioData(3), []byte{1, 2})), 2, "body")
	mustFailBlobs(t, blobSegment(blobRecord("audio.mic", 0, `{"run":0}`, []byte{1, 2})), 2, "missing field")
	mustFailBlobs(t, blobSegment(`{"ch":"audio.mic","seq":0,"v":1,"mono":1,"utc":1,"frame":1,"data":`+audioData(1)+"}\n\x01\x02"), 2, "missing bytes")
	mustFailBlobs(t, blobSegment(strings.TrimSuffix(audio, "\x03\x04")), 2, "truncated")
	mustFailBlobs(t, blobSegment(`{"ch":"audio.mic","seq":0,"v":1,"mono":1,"utc":1,"frame":1,"bytes":-1,"data":`+audioData(0)+"}\n"), 2, "bytes")
}

func TestParseBlobSegment_BodyLimit(t *testing.T) {
	limits := DefaultLimits()
	limits.MaxBlobBytes = 3
	_, err := ParseBlobSegment(strings.NewReader(blobSegment(blobRecord("audio.mic", 0, audioData(2), []byte{1, 2, 3, 4}))), testRun, 42, limits)
	if err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("expected body limit error, got %v", err)
	}
}

func TestParseSegment_RejectsBlobChannels(t *testing.T) {
	mustFail(t, segment(header(testRun, 42, testSession), record("audio.mic", 0, audioData(0))), 2, "unknown channel")
}

func TestKnownBlobChannels_HaveSchemas(t *testing.T) {
	for _, name := range []string{"audio.mic", "audio.remote", "avatar.stream"} {
		if _, ok := BlobChannels[name][1]; !ok {
			t.Errorf("no v1 blob schema for %s", name)
		}
	}
}

func receivedData(samples int) string {
	return fmt.Sprintf(`{"run":0,"firstSampleIndex":0,"sampleCount":%d,"sampleRate":16000,"firstSampleMono":1000,"rms":0.1,"peak":0.5,`+
		`"path":"janus","peer":"janus:4711"}`, samples)
}

func TestParseBlobSegment_ReceivedAudio(t *testing.T) {
	if _, err := parseBlobs(t, blobSegment(blobRecord("audio.remote", 0, receivedData(2), []byte{1, 2, 3, 4}))); err != nil {
		t.Fatal(err)
	}
	mustFailBlobs(t, blobSegment(blobRecord("audio.remote", 0, receivedData(3), []byte{1, 2})), 2, "body")
	mustFailBlobs(t, blobSegment(blobRecord("audio.remote", 0, audioData(1), []byte{1, 2})), 2, "missing field")
}
