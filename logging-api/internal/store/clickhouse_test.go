package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/audio"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/clickhouse"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
)

// Integration tests against a real ClickHouse, e.g. `docker compose up -d clickhouse` and
// LOGGING_TEST_CLICKHOUSE_URL=http://localhost:8123 (user/password from LOGGING_TEST_CLICKHOUSE_USER/_PASSWORD,
// default logging/logging). Every run uses its own database, dropped afterwards.

const (
	nilUUID = "00000000-0000-0000-0000-000000000000"
	device  = "91aa0b1c-0000-4000-8000-000000000003"
)

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func newTestStore(t *testing.T) *ClickHouseStore {
	t.Helper()
	url := os.Getenv("LOGGING_TEST_CLICKHOUSE_URL")
	if url == "" {
		t.Skip("LOGGING_TEST_CLICKHOUSE_URL not set")
	}
	user := env("LOGGING_TEST_CLICKHOUSE_USER", "logging")
	password := env("LOGGING_TEST_CLICKHOUSE_PASSWORD", "logging")
	database := fmt.Sprintf("logging_test_%d", time.Now().UnixNano())
	ctx := context.Background()

	admin := clickhouse.New(url, "default", user, password)
	if err := admin.Exec(ctx, "CREATE DATABASE "+database, nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+database, nil) })

	st := NewClickHouseStore(clickhouse.New(url, database, user, password))
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return st
}

func rec(channel string, seq int64, mono int64, data string) protocol.Record {
	return protocol.Record{Channel: channel, Seq: seq, Version: 1, Mono: mono, UTC: 1_761_134_400_000_000 + mono, Frame: int32(seq), Data: json.RawMessage(data)}
}

func seg(run, session string, index int, records ...protocol.Record) *protocol.Segment {
	return &protocol.Segment{
		Header:  protocol.Header{Run: run, Index: index, Session: session, Device: device, Created: 1, Protocol: 1},
		Records: records,
	}
}

func TestMigrate_IsIdempotent(t *testing.T) {
	st := newTestStore(t)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestInsertSegment_FindAndReceipt(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run, session := newUUID(), newUUID()

	if _, found, err := st.FindSegment(ctx, run, 0); err != nil || found {
		t.Fatalf("found = %v, err = %v before insert", found, err)
	}
	err := st.InsertSegment(ctx, seg(run, nilUUID, 0, rec("app.pause", 0, 10, `{}`)), "hash-0", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	err = st.InsertSegment(ctx, seg(run, session, 1,
		rec("app.pause", 0, 20, `{}`), rec("app.pause", 1, 30, `{}`), rec("app.resume", 0, 40, `{}`)), "hash-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	hash, found, err := st.FindSegment(ctx, run, 1)
	if err != nil || !found || hash != "hash-1" {
		t.Fatalf("FindSegment = %q, %v, %v", hash, found, err)
	}

	receipt, err := st.Receipt(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Segments != 2 {
		t.Errorf("segments = %d", receipt.Segments)
	}
	want := map[string]ReceiptRow{
		nilUUID + "/app.pause":  {Records: 1, MaxSeq: 0},
		session + "/app.pause":  {Records: 2, MaxSeq: 1},
		session + "/app.resume": {Records: 1, MaxSeq: 0},
	}
	if len(receipt.Channels) != len(want) {
		t.Fatalf("receipt rows = %+v", receipt.Channels)
	}
	for _, row := range receipt.Channels {
		expected, ok := want[row.Session+"/"+row.Channel]
		if !ok || row.Records != expected.Records || row.MaxSeq != expected.MaxSeq {
			t.Errorf("unexpected row %+v", row)
		}
	}
}

func TestInsertSegment_RetryDoesNotDuplicateRecords(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run := newUUID()
	segment := seg(run, nilUUID, 0, rec("app.pause", 0, 10, `{}`), rec("app.pause", 1, 20, `{}`))

	// A retry after a failure between the record insert and the segment registration
	for i := 0; i < 2; i++ {
		if err := st.InsertSegment(ctx, segment, "same-hash", time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	receipt, err := st.Receipt(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if len(receipt.Channels) != 1 || receipt.Channels[0].Records != 2 {
		t.Fatalf("receipt = %+v", receipt)
	}
	if receipt.Segments != 1 {
		t.Errorf("segments = %d", receipt.Segments)
	}
}

func TestRecords_KeepPayloadBytes(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run := newUUID()
	payload := `{"position":{"x":0.0,"y":1.600000023841858,"z":-0.4},"rotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0}}`
	if err := st.InsertSegment(ctx, seg(run, nilUUID, 0, rec("player.head", 0, 10, payload)), "h", time.Now()); err != nil {
		t.Fatal(err)
	}

	var rows []struct {
		Data string `json:"data"`
	}
	if err := st.client.Query(ctx, "SELECT data FROM raw_record WHERE run_id = {run:UUID}", map[string]string{"run": run}, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Data != payload {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestSessions_SummarizeSessionSignals(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run, first, second := newUUID(), newUUID(), newUUID()
	start := func(prev string, index int, role string) string {
		return fmt.Sprintf(`{"prevSessionId":"%s","sessionIndex":%d,"roomId":"room-uuid","roomName":"Interview 7","peerId":"peer-1","scene":"InterView","role":"%s","clockSynced":true,"clockOffsetUs":12}`, prev, index, role)
	}

	err := st.InsertSegment(ctx, seg(run, first, 0,
		rec("session.start", 0, 100, start(nilUUID, 0, "")),
		rec("session.roleChanged", 0, 200, `{"role":"interviewer","mode":"Player"}`),
		rec("session.end", 0, 900, `{"reason":"left"}`)), "a", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	err = st.InsertSegment(ctx, seg(run, second, 1, rec("session.start", 0, 1000, start(first, 1, "interviewer"))), "b", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	sessions, err := st.Sessions(ctx, SessionFilter{Device: device, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Session{}
	for _, s := range sessions {
		byID[s.Session] = s
	}
	got, ok := byID[first]
	if !ok {
		t.Fatalf("first session missing: %+v", sessions)
	}
	if got.Run != run || got.Device != device || got.RoomName != "Interview 7" || got.Scene != "InterView" ||
		got.Role != "interviewer" || got.EndReason != "left" || got.StartUTCUs != 1_761_134_400_000_100 ||
		got.EndUTCUs != 1_761_134_400_000_900 || got.Records != 3 || got.SessionIndex != 0 {
		t.Errorf("first session = %+v", got)
	}
	if next := byID[second]; next.PrevSession != first || next.SessionIndex != 1 || next.EndUTCUs != 0 || next.Role != "interviewer" {
		t.Errorf("second session = %+v", next)
	}

	if none, err := st.Sessions(ctx, SessionFilter{Room: "another room", Limit: 10}); err != nil || len(none) != 0 {
		t.Errorf("room filter: %+v, %v", none, err)
	}
}

func TestCoverage_ReportsRateDropsAndGaps(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run, session := newUUID(), newUUID()

	var records []protocol.Record
	mono := int64(0)
	for seq := int64(0); seq < 60; seq++ {
		if seq == 10 || seq == 11 {
			continue // dropped on the client
		}
		if seq == 30 {
			mono += 3_000_000 // tracking stalled for 3 s
		}
		records = append(records, rec("player.head", seq, mono, `{"position":{"x":0,"y":0,"z":0},"rotation":{"x":0,"y":0,"z":0,"w":1}}`))
		mono += 33_333
	}
	if err := st.InsertSegment(ctx, seg(run, session, 0, records...), "c", time.Now()); err != nil {
		t.Fatal(err)
	}

	channels, err := st.Coverage(ctx, session, 2_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(channels) != 1 {
		t.Fatalf("channels = %+v", channels)
	}
	c := channels[0]
	if c.Channel != "player.head" || c.Records != 58 || c.MinSeq != 0 || c.MaxSeq != 59 || c.MissingSeq != 2 {
		t.Errorf("counts = %+v", c)
	}
	if len(c.Gaps) != 1 || c.Gaps[0].LengthUs != 3_033_333 || c.MaxGapUs != 3_033_333 {
		t.Errorf("gaps = %+v, max %d", c.Gaps, c.MaxGapUs)
	}
	if c.MeasuredRateHz < 10 || c.MeasuredRateHz > 30 {
		t.Errorf("rate = %f", c.MeasuredRateHz)
	}
}

func TestObjectMotion_ReconstructsATrajectory(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run, session := newUUID(), newUUID()
	const mug = "net:0000abcd-00001234"
	pose := func(id string, x, y float64) string {
		return fmt.Sprintf(`{"objectId":"%s","position":{"x":%g,"y":%g,"z":0.0},"rotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0}}`, id, x, y)
	}

	err := st.InsertSegment(ctx, seg(run, session, 0,
		rec("object.spawn", 0, 100, `{"objectId":"`+mug+`","name":"Mug(Clone)","prefab":"Mug","catalogueIndex":3,"scope":"peer","origin":"local","peerId":"p","position":{"x":0.0,"y":1.0,"z":0.0},"rotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0}}`),
		rec("object.pose", 0, 200, pose(mug, 0.1, 1.0)),
		rec("object.pose", 1, 233, pose(mug, 0.2, 0.9)),
		rec("object.pose", 2, 266, pose("net:other", 5, 5)),
		rec("object.rest", 0, 800, pose(mug, 0.2, 0.8)),
		rec("object.despawn", 0, 900, `{"objectId":"`+mug+`","name":"Mug(Clone)","reason":"despawned"}`),
		rec("interaction.grab", 0, 150, `{"action":"grab","side":"right","input":"hand","interactor":"HandGrabInteractor","objectId":"`+mug+`","objectName":"Mug(Clone)"}`),
		rec("interaction.ui", 0, 950, `{"action":"select","side":"left","input":"controller","interactor":"RayInteractor","elementId":"path:Start/Canvas/Join","elementName":"Join","canvas":"Canvas"}`),
	), "m", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	var motion []struct {
		Kind    string  `json:"kind"`
		HasPose uint8   `json:"has_pose"`
		X       float64 `json:"px"`
		Y       float64 `json:"py"`
		W       float64 `json:"rw"`
	}
	err = st.client.Query(ctx, `SELECT kind, has_pose, px, py, rw FROM object_motion
		WHERE session_id = {session:UUID} AND object_id = {object:String} ORDER BY mono_us`,
		map[string]string{"session": session, "object": mug}, &motion)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, m := range motion {
		kinds = append(kinds, m.Kind)
	}
	if fmt.Sprint(kinds) != "[spawn pose pose rest despawn]" {
		t.Fatalf("kinds = %v", kinds)
	}
	if motion[2].X != 0.2 || motion[2].Y != 0.9 || motion[3].Y != 0.8 || motion[3].W != 1 || motion[4].HasPose != 0 || motion[3].HasPose != 1 {
		t.Errorf("motion = %+v", motion)
	}

	var interactions []struct {
		Channel    string `json:"channel"`
		Action     string `json:"action"`
		Side       string `json:"side"`
		Input      string `json:"input"`
		TargetID   string `json:"target_id"`
		TargetName string `json:"target_name"`
	}
	err = st.client.Query(ctx, `SELECT channel, action, side, input, target_id, target_name FROM interaction
		WHERE session_id = {session:UUID} ORDER BY mono_us`, map[string]string{"session": session}, &interactions)
	if err != nil {
		t.Fatal(err)
	}
	if len(interactions) != 2 || interactions[0].TargetID != mug || interactions[0].Action != "grab" ||
		interactions[1].TargetName != "Join" || interactions[1].Side != "left" || interactions[1].Input != "controller" {
		t.Errorf("interactions = %+v", interactions)
	}
}

func TestPlayerPose_CombinesPoseChannels(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run, session := newUUID(), newUUID()
	at := func(x float64) string {
		return fmt.Sprintf(`"position":{"x":%g,"y":0.0,"z":0.0},"rotation":{"x":0.0,"y":0.0,"z":0.0,"w":1.0}`, x)
	}

	err := st.InsertSegment(ctx, seg(run, session, 0,
		rec("player.head", 0, 100, "{"+at(1)+"}"),
		rec("player.hand", 0, 100, `{"side":"left",`+at(2)+"}"),
		rec("player.hand", 1, 100, `{"side":"right",`+at(3)+"}"),
		rec("player.root", 0, 100, "{"+at(4)+"}"),
		rec("player.trackingSpace", 0, 100, "{"+at(5)+"}"),
	), "p", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	var rows []struct {
		Part string  `json:"part"`
		Side string  `json:"side"`
		X    float64 `json:"px"`
	}
	err = st.client.Query(ctx, `SELECT part, side, px FROM player_pose WHERE session_id = {session:UUID} ORDER BY px`,
		map[string]string{"session": session}, &rows)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%v", rows) != "[{head  1} {hand left 2} {hand right 3} {root  4} {trackingSpace  5}]" {
		t.Errorf("rows = %v", rows)
	}
}

func blob(channel string, seq, mono int64, data string, body []byte) protocol.Record {
	r := rec(channel, seq, mono, data)
	r.Body = body
	return r
}

func audioChunk(seq, index, count, mono int64) protocol.Record {
	body := make([]byte, 2*count)
	for i := range body {
		body[i] = byte(int(seq)*7 + i) // every byte value, including invalid UTF-8 and zeros
	}
	data := fmt.Sprintf(`{"run":0,"firstSampleIndex":%d,"sampleCount":%d,"sampleRate":16000,"firstSampleMono":%d,"rms":0.1,"peak":0.5}`, index, count, mono)
	return blob("audio.mic", seq, mono+count*62, data, body)
}

func TestBlobSegment_StoreRetryReceiptAndAudio(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run, session := newUUID(), newUUID()
	first, second := audioChunk(0, 0, 160, 1_000_000), audioChunk(1, 160, 160, 1_010_000)
	packet := []byte{0, 0xff, '\n', 0x80, 1}
	blobs := seg(run, session, 4, first, second, blob("avatar.stream", 0, 1_005_000, `{"lod":"Medium","stateBytes":2,"packetBytes":3}`, packet))

	if _, found, err := st.FindBlobSegment(ctx, run, 4); err != nil || found {
		t.Fatalf("found = %v, err = %v before insert", found, err)
	}
	for i := 0; i < 2; i++ { // the retry must not duplicate anything
		if err := st.InsertBlobSegment(ctx, blobs, "blob-hash", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// A record segment with the same index is a different file
	if err := st.InsertSegment(ctx, seg(run, session, 4, rec("app.pause", 0, 10, `{}`)), "json-hash", time.Now()); err != nil {
		t.Fatal(err)
	}
	if hash, found, err := st.FindBlobSegment(ctx, run, 4); err != nil || !found || hash != "blob-hash" {
		t.Fatalf("FindBlobSegment = %q, %v, %v", hash, found, err)
	}

	receipt, err := st.Receipt(ctx, run)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Segments != 2 {
		t.Errorf("segments = %d (record and blob segment)", receipt.Segments)
	}
	got := map[string]ReceiptRow{}
	for _, row := range receipt.Channels {
		got[row.Channel] = row
	}
	if got["audio.mic"].Records != 2 || got["audio.mic"].MaxSeq != 1 || got["avatar.stream"].Records != 1 || got["app.pause"].Records != 1 {
		t.Errorf("receipt = %+v", receipt.Channels)
	}

	coverage, err := st.Coverage(ctx, session, 2_000_000)
	if err != nil {
		t.Fatal(err)
	}
	var audioCoverage *ChannelCoverage
	for i := range coverage {
		if coverage[i].Channel == "audio.mic" {
			audioCoverage = &coverage[i]
		}
	}
	if audioCoverage == nil || audioCoverage.Records != 2 {
		t.Errorf("coverage = %+v", coverage)
	}

	chunks, err := st.AudioChunks(ctx, session, audio.Mic)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 || chunks[1].Seq != 1 || chunks[1].FirstSampleIndex != 160 || chunks[1].SampleCount != 160 ||
		chunks[1].SampleRate != 16000 || chunks[1].FirstSampleMono != 1_010_000 || chunks[0].Run != 0 {
		t.Fatalf("chunks = %+v", chunks)
	}
	bodies, err := st.AudioBodies(ctx, session, audio.Mic, []int64{0, 1, 7})
	if err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || !bytes.Equal(bodies[0], first.Body) || !bytes.Equal(bodies[1], second.Body) {
		t.Errorf("bodies differ: %d found", len(bodies))
	}
}

func TestClockInput_ProbesAndResumesOfTheSessionsRun(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run, session := newUUID(), newUUID()
	probe := func(seq, t0 int64) protocol.Record {
		return rec("clock.sync", seq, t0+2_040, fmt.Sprintf(`{"t0":%d,"t1":%d,"t2":%d,"t3":%d,"rttUs":2000,"offsetUs":0}`,
			t0, t0+1_761_134_400_001_000, t0+1_761_134_400_001_040, t0+2_040))
	}
	segments := []*protocol.Segment{
		// Probes before joining a room are logged without a session; they belong to the run all the same
		seg(run, nilUUID, 0, probe(0, 1_000_000), rec("app.resume", 0, 5_000_000, `{}`)),
		seg(run, session, 1, probe(1, 20_000_000), rec("app.pause", 0, 21_000_000, `{}`)),
		seg(newUUID(), newUUID(), 0, probe(0, 7_000_000), rec("app.resume", 0, 8_000_000, `{}`)),
	}
	for _, s := range segments {
		if err := st.InsertSegment(ctx, s, "hash", time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	input, found, err := st.ClockInput(ctx, session)
	if err != nil || !found {
		t.Fatalf("found = %v, err = %v", found, err)
	}
	if input.Run != run || len(input.Probes) != 2 || input.Probes[0].T0 != 1_000_000 ||
		input.Probes[1].T1 != 20_000_000+1_761_134_400_001_000 || input.Probes[1].T3 != 20_002_040 {
		t.Errorf("input = %+v", input)
	}
	if len(input.Resumes) != 1 || input.Resumes[0] != 5_000_000 {
		t.Errorf("resumes = %v", input.Resumes)
	}

	if _, found, err := st.ClockInput(ctx, newUUID()); err != nil || found {
		t.Errorf("unknown session: found = %v, err = %v", found, err)
	}
}

func receivedChunk(seq int64, path, peer string, mono int64) protocol.Record {
	body := []byte{byte(100 + seq), 0, byte(200 + seq), 0}
	data := fmt.Sprintf(`{"run":0,"firstSampleIndex":%d,"sampleCount":2,"sampleRate":16000,"firstSampleMono":%d,"rms":0.1,"peak":0.5,"path":"%s","peer":"%s"}`,
		2*seq, mono, path, peer)
	return blob("audio.remote", seq, mono+125, data, body)
}

func TestAudioStreams_KeepTheMicrophoneAndWhatWasHeardApart(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	run, session, peerA, peerB := newUUID(), newUUID(), newUUID(), newUUID()
	blobs := seg(run, session, 0,
		audioChunk(0, 0, 2, 1_000_000),
		receivedChunk(0, "webrtc", peerA, 1_100_000),
		receivedChunk(1, "webrtc", peerA, 1_100_125),
		receivedChunk(2, "fallback", peerB, 1_300_000))
	if err := st.InsertBlobSegment(ctx, blobs, "hash", time.Now()); err != nil {
		t.Fatal(err)
	}

	streams, err := st.AudioStreams(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	want := []audio.Stream{
		{StreamKey: audio.Mic, Chunks: 1, FirstSampleMono: 1_000_000},
		{StreamKey: audio.StreamKey{Path: "fallback", Peer: peerB}, Chunks: 1, FirstSampleMono: 1_300_000},
		{StreamKey: audio.StreamKey{Path: "webrtc", Peer: peerA}, Chunks: 2, FirstSampleMono: 1_100_000},
	}
	if fmt.Sprint(streams) != fmt.Sprint(want) {
		t.Errorf("streams = %+v", streams)
	}

	heard := audio.StreamKey{Path: "webrtc", Peer: peerA}
	chunks, err := st.AudioChunks(ctx, session, heard)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 || chunks[1].Seq != 1 || chunks[1].FirstSampleIndex != 2 || chunks[1].FirstSampleMono != 1_100_125 {
		t.Fatalf("chunks = %+v", chunks)
	}
	// Sequence numbers count per channel: seq 0 is both a mic chunk and a received one
	bodies, err := st.AudioBodies(ctx, session, heard, []int64{0, 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 || !bytes.Equal(bodies[0], blobs.Records[1].Body) {
		t.Errorf("bodies = %v", bodies)
	}
}
