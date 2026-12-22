package protocol

import (
	"fmt"
	"strings"
	"testing"
)

const (
	testRun     = "6f1c2a9e-0000-4000-8000-000000000001"
	testSession = "b0e2c1d3-0000-4000-8000-000000000002"
	testDevice  = "91aa0b1c-0000-4000-8000-000000000003"
	nilSession  = "00000000-0000-0000-0000-000000000000"
)

func header(run string, index int, session string) string {
	return fmt.Sprintf(`{"segment":{"run":"%s","index":%d,"session":"%s","device":"%s","created":1761134400123456,"protocol":1}}`,
		run, index, session, testDevice)
}

func record(channel string, seq int, data string) string {
	return fmt.Sprintf(`{"ch":"%s","seq":%d,"v":1,"mono":%d,"utc":%d,"frame":%d,"data":%s}`,
		channel, seq, 1000+seq, 1761134400200000+seq, 10+seq, data)
}

const headPose = `{"position":{"x":0.0,"y":1.6,"z":-0.4},"rotation":{"x":0.0,"y":0.38,"z":0.0,"w":0.92}}`

func segment(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

func parse(t *testing.T, body string) (*Segment, error) {
	t.Helper()
	return ParseSegment(strings.NewReader(body), testRun, 42, DefaultLimits())
}

func mustFail(t *testing.T, body string, wantLine int, wantText string) {
	t.Helper()
	_, err := parse(t, body)
	if err == nil {
		t.Fatalf("expected an error containing %q", wantText)
	}
	verr, ok := err.(*ValidationError)
	if !ok {
		t.Fatalf("expected *ValidationError, got %T: %v", err, err)
	}
	if verr.Line != wantLine {
		t.Errorf("line = %d, want %d (%v)", verr.Line, wantLine, err)
	}
	if !strings.Contains(verr.Error(), wantText) {
		t.Errorf("error %q does not contain %q", verr.Error(), wantText)
	}
}

func TestParseSegment_Valid(t *testing.T) {
	seg, err := parse(t, segment(
		header(testRun, 42, testSession),
		record("player.head", 0, headPose),
		record("app.pause", 0, `{}`),
	))
	if err != nil {
		t.Fatal(err)
	}
	if seg.Header.Run != testRun || seg.Header.Index != 42 || seg.Header.Session != testSession || seg.Header.Device != testDevice {
		t.Errorf("unexpected header %+v", seg.Header)
	}
	if seg.Header.Created != 1761134400123456 {
		t.Errorf("created = %d", seg.Header.Created)
	}
	if len(seg.Records) != 2 {
		t.Fatalf("records = %d, want 2", len(seg.Records))
	}
	r := seg.Records[0]
	if r.Channel != "player.head" || r.Seq != 0 || r.Version != 1 || r.Mono != 1000 || r.UTC != 1761134400200000 || r.Frame != 10 {
		t.Errorf("unexpected record %+v", r)
	}
	if string(r.Data) != headPose {
		t.Errorf("data = %s, want the original bytes", r.Data)
	}
}

func TestParseSegment_HeaderOnly_IsValid(t *testing.T) {
	seg, err := parse(t, segment(header(testRun, 42, nilSession)))
	if err != nil {
		t.Fatal(err)
	}
	if len(seg.Records) != 0 {
		t.Errorf("records = %d", len(seg.Records))
	}
}

func TestParseSegment_WithoutTrailingNewline_IsValid(t *testing.T) {
	body := header(testRun, 42, testSession) + "\n" + record("app.pause", 0, `{}`)
	if _, err := parse(t, body); err != nil {
		t.Fatal(err)
	}
}

func TestParseSegment_HeaderErrors(t *testing.T) {
	mustFail(t, "", 1, "empty")
	mustFail(t, segment(record("app.pause", 0, `{}`)), 1, "header")
	mustFail(t, segment(header("6f1c2a9e-0000-4000-8000-0000000000ff", 42, testSession)), 1, "run")
	mustFail(t, segment(header(testRun, 41, testSession)), 1, "index")
	mustFail(t, segment(header(testRun, 42, "not-a-uuid")), 1, "session")
	mustFail(t, segment(strings.Replace(header(testRun, 42, testSession), `"protocol":1`, `"protocol":2`, 1)), 1, "protocol")
	mustFail(t, segment(strings.Replace(header(testRun, 42, testSession), `,"created":1761134400123456`, ``, 1)), 1, "created")
}

func TestParseSegment_RecordErrors(t *testing.T) {
	h := header(testRun, 42, testSession)
	mustFail(t, segment(h, `{"ch":"app.pause"`), 2, "JSON")
	mustFail(t, segment(h, record("app.pause", 0, `{}`), ""), 3, "empty line")
	mustFail(t, segment(h, record("nope.channel", 0, `{}`)), 2, "unknown channel")
	mustFail(t, segment(h, strings.Replace(record("app.pause", 0, `{}`), `"v":1`, `"v":9`, 1)), 2, "version 9")
	mustFail(t, segment(h, strings.Replace(record("app.pause", 0, `{}`), `"seq":0,`, ``, 1)), 2, "seq")
	mustFail(t, segment(h, strings.Replace(record("app.pause", 0, `{}`), `"seq":0`, `"seq":-1`, 1)), 2, "seq")
	mustFail(t, segment(h, strings.Replace(record("app.pause", 0, `{}`), `}}`, `},"extra":1}`, 1)), 2, "extra")
	mustFail(t, segment(h, record("app.pause", 3, `{}`), record("app.pause", 3, `{}`)), 3, "duplicate")
}

func TestParseSegment_PayloadErrors(t *testing.T) {
	h := header(testRun, 42, testSession)
	mustFail(t, segment(h, record("player.head", 0, `{"position":{"x":0,"y":1,"z":2}}`)), 2, "rotation")
	mustFail(t, segment(h, record("player.head", 0, `{"position":{"x":0,"y":1},"rotation":{"x":0,"y":0,"z":0,"w":1}}`)), 2, "position")
	mustFail(t, segment(h, record("player.head", 0, `{"position":"up","rotation":{"x":0,"y":0,"z":0,"w":1}}`)), 2, "position")
	mustFail(t, segment(h, record("app.pause", 0, `{"surprise":true}`)), 2, "surprise")
	mustFail(t, segment(h, record("app.pause", 0, `[]`)), 2, "object")
	mustFail(t, segment(h, record("clock.sync", 0, `{"t0":1.5,"t1":2,"t2":3,"t3":4,"rttUs":1,"offsetUs":0}`)), 2, "t0")
}

func TestParseSegment_LineTooLong(t *testing.T) {
	limits := DefaultLimits()
	limits.MaxLineBytes = 400 // the header line is about 200 bytes
	body := segment(header(testRun, 42, testSession), record("app.start", 0, `{"appVersion":"`+strings.Repeat("x", 600)+`"}`))
	_, err := ParseSegment(strings.NewReader(body), testRun, 42, limits)
	if verr, ok := err.(*ValidationError); !ok || verr.Line != 2 || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("expected line 2 too long, got %v", err)
	}
}

func TestParseSegment_TooManyRecords(t *testing.T) {
	limits := DefaultLimits()
	limits.MaxRecords = 2
	_, err := ParseSegment(strings.NewReader(segment(header(testRun, 42, testSession),
		record("app.pause", 0, `{}`), record("app.pause", 1, `{}`), record("app.pause", 2, `{}`))), testRun, 42, limits)
	if err == nil || !strings.Contains(err.Error(), "records") {
		t.Fatalf("expected record limit error, got %v", err)
	}
}

func TestKnownChannels_HaveSchemas(t *testing.T) {
	for _, name := range []string{
		"app.start", "app.pause", "app.resume", "app.focusLost", "app.focusGained", "app.quit",
		"log.heartbeat", "player.head", "clock.sync",
		"session.start", "session.end", "session.roleChanged",
		"player.root", "player.trackingSpace", "player.hand",
		"interaction.grab", "interaction.ui",
		"object.spawn", "object.despawn", "object.pose", "object.rest", "scene.snapshot",
		"level.status", "level.changed", "area.entered", "area.exited",
		"unity.log", "input.controller", "input.mode", "avatar.selected",
		"meta.hand", "meta.face", "meta.eyes", "meta.status", "clock.ovr",
		"audio.micStart", "audio.micStop", "audio.mute", "audio.remoteStart", "audio.remoteStop",
		"experiment.context", "recording.start", "recording.stop", "recording.aborted",
	} {
		if _, ok := Channels[name][1]; !ok {
			t.Errorf("no v1 schema for %s", name)
		}
	}
}

// Payloads as the Unity client writes them (JsonUtility: floats with ".0", empty strings for null, fields in
// declaration order); the client's PayloadContractTests pin the same field lists.
var clientPayloads = map[string]string{
	"player.root":          headPose,
	"player.trackingSpace": headPose,
	"player.hand":          `{"side":"left","position":{"x":0.2,"y":1.1,"z":0.3},"rotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0}}`,
	"interaction.grab":     `{"action":"grab","side":"right","input":"hand","interactor":"HandGrabInteractor","objectId":"net:0000abcd-00001234","objectName":"Mug(Clone)"}`,
	"interaction.ui":       `{"action":"select","side":"left","input":"controller","interactor":"RayInteractor","elementId":"path:Start/Menu/Canvas/Join","elementName":"Join","canvas":"Canvas"}`,
	"object.spawn":         `{"objectId":"net:0000abcd-00001234","name":"Mug(Clone)","prefab":"Mug","catalogueIndex":3,"scope":"peer","origin":"local","peerId":"peer-1","position":{"x":0.0,"y":1.0,"z":0.0},"rotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0}}`,
	"object.despawn":       `{"objectId":"net:0000abcd-00001234","name":"Mug(Clone)","reason":"despawned"}`,
	"object.pose":          `{"objectId":"net:0000abcd-00001234","position":{"x":0.1,"y":1.0,"z":0.0},"rotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0}}`,
	"object.rest":          `{"objectId":"net:0000abcd-00001234","position":{"x":0.1,"y":0.8,"z":0.0},"rotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0}}`,
	"scene.snapshot":       `{"reason":"periodic","scene":"InterView","level":1,"levelStatus":"RUNNING","networkRootPosition":{"x":0.0,"y":0.0,"z":0.0},"networkRootRotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0},"objects":[{"objectId":"net:0000abcd-00001234","name":"Mug(Clone)","prefab":"Mug","ownership":"owner","position":{"x":0.1,"y":0.8,"z":0.0},"rotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0}}]}`,
	"level.status":         `{"level":1,"levelId":7,"status":"READY"}`,
	"level.changed":        `{"level":2,"levelId":8}`,
	"area.entered":         `{"area":"Classroom","areaId":"guid:7a1c2a9e-0000-4000-8000-000000000001"}`,
	"area.exited":          `{"area":"Classroom","areaId":"guid:7a1c2a9e-0000-4000-8000-000000000001"}`,
	"unity.log":            `{"type":"Exception","message":"NullReferenceException","stackTrace":"at Foo()","suppressed":0}`,
	"input.controller":     `{"side":"left","trigger":0.5,"grip":1.0,"thumbstick":{"x":0.0,"y":-1.0},"primaryButton":true,"secondaryButton":false,"thumbstickButton":false,"menuButton":false}`,
	"input.mode":           `{"mode":"hands","activeController":"Hands"}`,
	"avatar.selected":      `{"avatarId":"12","platform":"Android"}`,
	"meta.hand": `{"side":"left","status":3,"tracked":true,"highConfidence":true,"skeleton":"openxr","scale":1.02,` +
		`"rootPosition":{"x":0.1,"y":1.0,"z":0.2},"rootRotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0},` +
		`"positions":[0.1,1.0,0.2,0.11,1.0,0.2],"rotations":[0.0,0.0,0.0,1.0,0.0,0.0,0.0,1.0],` +
		`"pinchStrength":[0.0,0.5,0.0,0.0,0.0],"fingerHighConfidence":[true,true,true,false,true],` +
		`"pointerValid":true,"pointerPosition":{"x":0.1,"y":1.0,"z":0.3},"pointerRotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0},` +
		`"sampleTime":12345.678901}`,
	"meta.face": `{"valid":true,"eyeFollowingValid":true,"expressionSet":"v2","dataSource":"visual",` +
		`"weights":[0.0,0.25,1.0],"confidences":[0.9,0.8],"sampleTime":12345.6}`,
	"meta.eyes": `{"leftValid":true,"leftConfidence":0.9,"leftPosition":{"x":-0.03,"y":1.6,"z":0.0},"leftRotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0},` +
		`"rightValid":false,"rightConfidence":0.0,"rightPosition":{"x":0.0,"y":0.0,"z":0.0},"rightRotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0},"sampleTime":12345.6}`,
	"meta.status": `{"headset":"Meta_Quest_Pro","runtimeVersion":"1.116.0","nativeSdkVersion":"77.0.0","handSkeleton":"openxr",` +
		`"handTrackingEnabled":true,"faceTrackingEnabled":true,"eyeTrackingEnabled":false,"bodyTrackingEnabled":false,` +
		`"faceTrackingPermission":true,"eyeTrackingPermission":false,"bodyTrackingPermission":false,` +
		`"faceExpressionSet":"v2","faceExpressions":["Brow_Lowerer_L","Brow_Lowerer_R"],"handJoints":["XRHand_Palm","XRHand_Wrist"]}`,
	"clock.ovr":         `{"ovrSeconds":12345.678901}`,
	"audio.micStart":    `{"run":0,"sampleRate":16000,"channels":1,"format":"s16le","source":"ubiqMicrophoneVoipSource","device":"Headset Microphone"}`,
	"audio.micStop":     `{"run":0,"reason":"paused","samples":480000}`,
	"audio.remoteStart": `{"run":0,"path":"webrtc","peer":"ec1639a1-766f-4737-951a-daac5636b714","sampleRate":16000,"sourceSampleRate":48000,"sourceChannels":2}`,
	"audio.remoteStop":  `{"run":0,"path":"webrtc","peer":"ec1639a1-766f-4737-951a-daac5636b714","reason":"peerLeft","samples":16000}`,

	"experiment.context": `{"experimentId":"7a1c2a9e-0000-4000-8000-000000000001","participant":"A","recording":false}`,
	"recording.start":    `{"experimentId":"7a1c2a9e-0000-4000-8000-000000000001","note":""}`,
	"recording.stop":     `{"experimentId":"","note":"done"}`,
	"recording.aborted":  `{"experimentId":"7a1c2a9e-0000-4000-8000-000000000001","note":"participant felt sick"}`,
	"audio.mute":         `{"muted":true}`,
}

func TestChannels_AcceptClientPayloads(t *testing.T) {
	for name, data := range clientPayloads {
		schema, ok := Channels[name][1]
		if !ok {
			t.Errorf("no v1 schema for %s", name)
			continue
		}
		if err := schema.Validate([]byte(data)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestIsUUID(t *testing.T) {
	for _, ok := range []string{testRun, nilSession} {
		if !IsUUID(ok) {
			t.Errorf("%s should be valid", ok)
		}
	}
	for _, bad := range []string{"", "6F1C2A9E-0000-4000-8000-000000000001", "6f1c2a9e00004000800000000000000001", "x"} {
		if IsUUID(bad) {
			t.Errorf("%q should be invalid", bad)
		}
	}
}
