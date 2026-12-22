// Package store defines what the API needs from the database; clickhouse.go implements it.
package store

import (
	"context"
	"time"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/audio"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/clock"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
)

type Store interface {
	Ping(ctx context.Context) error

	// FindSegment returns the content hash of an already stored segment.
	FindSegment(ctx context.Context, run string, index int) (hash string, found bool, err error)

	// InsertSegment stores all records of a validated segment in one insert, then registers the segment.
	// Retrying after a failure must not duplicate records.
	InsertSegment(ctx context.Context, segment *protocol.Segment, hash string, receivedAt time.Time) error

	// FindBlobSegment and InsertBlobSegment do the same for blob segments (their own index sequence).
	FindBlobSegment(ctx context.Context, run string, index int) (hash string, found bool, err error)
	InsertBlobSegment(ctx context.Context, segment *protocol.Segment, hash string, receivedAt time.Time) error

	// AudioStreams lists a session's audio streams: its microphone and every peer it heard, by path and peer.
	// AudioChunks lists one stream's chunks (metadata only); AudioBodies loads their samples.
	AudioStreams(ctx context.Context, session string) ([]audio.Stream, error)
	AudioChunks(ctx context.Context, session string, stream audio.StreamKey) ([]audio.Chunk, error)
	AudioBodies(ctx context.Context, session string, stream audio.StreamKey, seqs []int64) (map[int64][]byte, error)

	// ClockInput loads the clock.sync probes and app.resume times of the session's run (mono is per run);
	// found is false for an unknown session.
	ClockInput(ctx context.Context, session string) (input ClockInput, found bool, err error)

	// Receipt and Coverage include blob records.
	Receipt(ctx context.Context, run string) (*Receipt, error)
	Sessions(ctx context.Context, filter SessionFilter) ([]Session, error)
	Coverage(ctx context.Context, session string, gapThresholdUs int64) ([]ChannelCoverage, error)

	// SaveExperiment appends a version of an experiment; Experiments lists the latest version of each,
	// ExperimentHistory all versions of one, oldest first (empty if unknown).
	SaveExperiment(ctx context.Context, experiment Experiment) error
	Experiments(ctx context.Context) ([]Experiment, error)
	ExperimentHistory(ctx context.Context, id string) ([]Experiment, error)

	// AddAssignment appends a correction of a session's assignment; Assignments lists them, oldest first.
	// Sessions reports the latest one.
	AddAssignment(ctx context.Context, assignment Assignment) error
	Assignments(ctx context.Context, session string) ([]Assignment, error)

	// Markers lists the recording.* markers naming the experiment or logged in one of the sessions, by time.
	Markers(ctx context.Context, experiment string, sessions []string) ([]Marker, error)

	// SaveWindow appends a version of an experiment window; Windows lists the latest version of each, by start.
	// Sessions places sessions in them.
	SaveWindow(ctx context.Context, window Window) error
	Windows(ctx context.Context) ([]Window, error)

	// SaveClaim appends a version of a study claim; Claims lists the latest version of each claim of the study
	// ("" for every study), oldest claim first.
	SaveClaim(ctx context.Context, claim Claim) error
	Claims(ctx context.Context, study string) ([]Claim, error)
}

// Claim is one version of a headset's claim on a participant list of a study (which list it runs). Status is open,
// completed or released; the API reports an open claim without a recent heartbeat as expired.
type Claim struct {
	ID           string `json:"id"`
	Version      uint64 `json:"version"`
	Study        string `json:"study"`
	ListNumber   int    `json:"listNumber"`
	Lists        int    `json:"lists"` // how many lists the study has, as the headset reported
	Test         bool   `json:"test"`  // test runs have their own lists, so they never use up a real one
	Status       string `json:"status"`
	Session      string `json:"session"` // logging session of the run, "" if none
	Device       string `json:"device"`
	Code         string `json:"code"` // the participant code shown in the headset
	Note         string `json:"note"`
	Author       string `json:"author"` // "headset" or the operator who changed it
	ClaimedUTCUs int64  `json:"claimedUtcUs"`
	SeenUTCUs    int64  `json:"seenUtcUs"` // last heartbeat
	ChangedUTCUs int64  `json:"changedUtcUs"`
}

// Window is one version of a stretch of time during which an experiment ran in a room (matched against a
// session's room name or id).
type Window struct {
	ID           string `json:"id"`
	Version      uint64 `json:"version"`
	ExperimentID string `json:"experimentId"`
	Room         string `json:"room"`
	StartUTCUs   int64  `json:"startUtcUs"`
	StopUTCUs    int64  `json:"stopUtcUs"` // 0 while running
	Author       string `json:"author"`    // of this version
	ChangedUTCUs int64  `json:"changedUtcUs"`
}

// ClockInput is what a run's clock fit is computed from.
type ClockInput struct {
	Run     string
	Probes  []clock.Probe
	Resumes []int64 // mono µs of the run's app.resume records
}

// Receipt is what the server holds for one run: used to prove that nothing was lost.
type Receipt struct {
	Run      string       `json:"run"`
	Segments uint64       `json:"segments"` // record and blob segments
	Channels []ReceiptRow `json:"channels"`
}

type ReceiptRow struct {
	Session string `json:"session"`
	Channel string `json:"channel"`
	Records uint64 `json:"records"`
	MaxSeq  int64  `json:"maxSeq"`
}

type SessionFilter struct {
	Session    string
	Device     string
	Room       string
	Experiment string // effective experiment (after assignments)
	Limit      int
}

// Session summarises one room join. Role, ExperimentID, Participant and Included are effective: the latest
// assignment if there is one, else the experiment window the session falls in (participant = role), else what the
// client claimed (Captured).
type Session struct {
	Session      string      `json:"session"`
	Run          string      `json:"run"`
	Device       string      `json:"device"`
	PrevSession  string      `json:"prevSession"`
	SessionIndex int64       `json:"sessionIndex"`
	RoomID       string      `json:"roomId"`
	RoomName     string      `json:"roomName"`
	PeerID       string      `json:"peerId"`
	Scene        string      `json:"scene"`
	Role         string      `json:"role"`
	ExperimentID string      `json:"experimentId"` // "" for none
	Participant  string      `json:"participant"`
	Included     bool        `json:"included"`
	StartUTCUs   int64       `json:"startUtcUs"`
	EndUTCUs     int64       `json:"endUtcUs"`  // 0 while the session has no session.end
	LastUTCUs    int64       `json:"lastUtcUs"` // of its latest record
	EndReason    string      `json:"endReason"`
	Records      uint64      `json:"records"`
	Captured     Captured    `json:"captured"`
	Assignment   *Assignment `json:"assignment"` // latest correction, nil if none
	Window       *Window     `json:"window"`     // the experiment window that placed it, nil if none
}

// Captured is what the client logged: the last role and experiment.context of the session.
type Captured struct {
	Role         string `json:"role"`
	ExperimentID string `json:"experimentId"`
	Participant  string `json:"participant"`
}

// Experiment is one version of an experiment (C-ID1).
type Experiment struct {
	ID           string `json:"id"`
	Version      uint64 `json:"version"`
	ScheduleCode string `json:"scheduleCode"` // survey token
	Name         string `json:"name"`
	IsTest       bool   `json:"isTest"`
	Status       string `json:"status"` // planned, valid, pilot, aborted
	Source       string `json:"source"` // manual, import
	Notes        string `json:"notes"`
	Author       string `json:"author"`
	Reason       string `json:"reason"`
	CreatedUTCUs int64  `json:"createdUtcUs"` // time of version 1
	UpdatedUTCUs int64  `json:"updatedUtcUs"` // time of this version
}

// Assignment is one version of a session's corrected assignment (C-ID2, C-ID3): the full state, not a diff.
type Assignment struct {
	Session      string `json:"session"`
	Version      uint64 `json:"version"`
	ExperimentID string `json:"experimentId"` // "" for none
	Participant  string `json:"participant"`
	Role         string `json:"role"`
	Included     bool   `json:"included"`
	Reason       string `json:"reason"`
	Author       string `json:"author"`
	DecidedUTCUs int64  `json:"decidedUtcUs"`
}

// Marker is a recording.start, recording.stop or recording.aborted record.
type Marker struct {
	Session      string `json:"session"`
	Device       string `json:"device"`
	Channel      string `json:"channel"`
	ExperimentID string `json:"experimentId"`
	Note         string `json:"note"`
	UTCUs        int64  `json:"utcUs"`
	MonoUs       int64  `json:"monoUs"`
}

type ChannelCoverage struct {
	Channel        string  `json:"channel"`
	Records        uint64  `json:"records"`
	MinSeq         int64   `json:"minSeq"`
	MaxSeq         int64   `json:"maxSeq"`
	MissingSeq     int64   `json:"missingSeq"` // gaps in seq: records the client dropped
	FirstMonoUs    int64   `json:"firstMonoUs"`
	LastMonoUs     int64   `json:"lastMonoUs"`
	FirstUTCUs     int64   `json:"firstUtcUs"`
	LastUTCUs      int64   `json:"lastUtcUs"`
	MeasuredRateHz float64 `json:"measuredRateHz"`
	MaxGapUs       int64   `json:"maxGapUs"`
	Gaps           []Gap   `json:"gaps"`
}

type Gap struct {
	StartMonoUs int64 `json:"startMonoUs"`
	LengthUs    int64 `json:"lengthUs"`
}
