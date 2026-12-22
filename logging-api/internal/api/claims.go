package api

import (
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/protocol"
	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/store"
)

// Study claims: which participant list of a study (e.g. NegUnc's list numbers) a headset runs. A headset claims the
// next free list when the app starts (or one the experimenter chose), sends a heartbeat while it runs and reports
// when the run is complete. Claims are handed out one at a time, so headsets starting together never get the same
// list. A list is free again once its claim is released (operator page) or expires (no heartbeat for a while: the
// run was abandoned, and a replacement runs the same list). Test runs have lists of their own.

const (
	claimRunningUs = int64(2 * time.Minute / time.Microsecond)  // heartbeat this recent: running
	claimExpiryUs  = int64(30 * time.Minute / time.Microsecond) // open without a heartbeat this long: expired, list free
	maxLists       = 10_000
)

var studyNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// claimView is a claim with its state: running, idle (no recent heartbeat), expired, completed or released.
type claimView struct {
	store.Claim
	State string `json:"state"`
}

func claimState(c store.Claim, now int64) string {
	if c.Status != "open" {
		return c.Status
	}
	switch age := now - c.SeenUTCUs; {
	case age <= claimRunningUs:
		return "running"
	case age <= claimExpiryUs:
		return "idle"
	default:
		return "expired"
	}
}

// keepsList reports whether the claim holds its list: completed, or open and not expired.
func keepsList(c store.Claim, now int64) bool {
	state := claimState(c, now)
	return state == "completed" || state == "running" || state == "idle"
}

// nextList is the lowest list of the pool (test or not) that no claim holds; 0 if all are held.
func nextList(claims []store.Claim, test bool, lists int, now int64) int {
	held := map[int]bool{}
	for _, c := range claims {
		if c.Test == test && keepsList(c, now) {
			held[c.ListNumber] = true
		}
	}
	for n := 1; n <= lists; n++ {
		if !held[n] {
			return n
		}
	}
	return 0
}

func (s *server) study(w http.ResponseWriter, r *http.Request) (string, bool) {
	study := r.PathValue("study")
	if !studyNamePattern.MatchString(study) {
		writeError(w, http.StatusBadRequest, "study must be lower case letters, digits, - or _ (at most 32)")
		return "", false
	}
	return study, true
}

// claimList hands a list to a headset: the next free one, or the one given (the experimenter's choice, e.g. a
// replacement for a drop-out). replaces releases the headset's earlier claim of this run.
func (s *server) claimList(w http.ResponseWriter, r *http.Request) {
	study, ok := s.study(w, r)
	if !ok {
		return
	}
	var body struct {
		Session  string `json:"session"`
		Device   string `json:"device"`
		Code     string `json:"code"`
		Lists    int    `json:"lists"`
		List     int    `json:"list"`
		Test     bool   `json:"test"`
		Replaces string `json:"replaces"`
	}
	if !decodeStrict(w, r, &body) {
		return
	}
	switch {
	case body.Lists < 1 || body.Lists > maxLists:
		writeError(w, http.StatusBadRequest, "lists must be between 1 and 10000")
		return
	case body.List < 0 || body.List > body.Lists:
		writeError(w, http.StatusBadRequest, "list must be between 1 and lists (0 for the next free one)")
		return
	case body.Session != "" && !protocol.IsUUID(body.Session), body.Device != "" && !protocol.IsUUID(body.Device),
		body.Replaces != "" && !protocol.IsUUID(body.Replaces):
		writeError(w, http.StatusBadRequest, "session, device and replaces must be UUIDs")
		return
	case len(body.Code) > 32:
		writeError(w, http.StatusBadRequest, "code is too long")
		return
	}

	s.claimsMu.Lock()
	defer s.claimsMu.Unlock()
	claims, err := s.store.Claims(r.Context(), study)
	if err != nil {
		s.internalError(w, "listing claims", err)
		return
	}
	now := time.Now().UnixMicro()
	if body.Replaces != "" {
		for i, c := range claims {
			if c.ID == body.Replaces && c.Status == "open" {
				c.Version++
				c.Status, c.Note, c.Author, c.ChangedUTCUs = "released", "replaced by the experimenter's choice", "headset", now
				if err := s.store.SaveClaim(r.Context(), c); err != nil {
					s.internalError(w, "saving claim", err)
					return
				}
				claims[i] = c
			}
		}
	}

	list, note, warning := body.List, "", ""
	if list == 0 {
		if list = nextList(claims, body.Test, body.Lists, now); list == 0 {
			writeError(w, http.StatusConflict, "every list of this study is taken")
			return
		}
	} else {
		note = "chosen by the experimenter"
		for _, c := range claims {
			if c.Test == body.Test && c.ListNumber == list && keepsList(c, now) {
				if claimState(c, now) == "completed" {
					warning = "this list was already completed"
				} else {
					warning = "this list is also running on another headset"
				}
			}
		}
	}
	claim := store.Claim{ID: newUUID(), Version: 1, Study: study, ListNumber: list, Lists: body.Lists, Test: body.Test,
		Status: "open", Session: body.Session, Device: body.Device, Code: strings.TrimSpace(body.Code), Note: note,
		Author: "headset", ClaimedUTCUs: now, SeenUTCUs: now, ChangedUTCUs: now}
	if err := s.store.SaveClaim(r.Context(), claim); err != nil {
		s.internalError(w, "saving claim", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"claim": claim, "warning": warning})
}

// changeClaim appends the next version of an open claim after change; 409 if it isn't open any more (e.g.
// released on the operator page). An expired claim is still open: its run went on without a connection.
func (s *server) changeClaim(w http.ResponseWriter, r *http.Request, change func(c *store.Claim, now int64)) {
	study, ok := s.study(w, r)
	if !ok {
		return
	}
	id := r.PathValue("claim")
	if !protocol.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "claim must be a UUID")
		return
	}
	s.claimsMu.Lock()
	defer s.claimsMu.Unlock()
	claims, err := s.store.Claims(r.Context(), study)
	if err != nil {
		s.internalError(w, "listing claims", err)
		return
	}
	for _, c := range claims {
		if c.ID != id {
			continue
		}
		if c.Status != "open" {
			writeError(w, http.StatusConflict, "the claim is "+c.Status)
			return
		}
		now := time.Now().UnixMicro()
		c.Version++
		c.ChangedUTCUs = now
		change(&c, now)
		if err := s.store.SaveClaim(r.Context(), c); err != nil {
			s.internalError(w, "saving claim", err)
			return
		}
		writeJSON(w, http.StatusOK, claimView{c, claimState(c, now)})
		return
	}
	writeError(w, http.StatusNotFound, "no such claim")
}

func (s *server) heartbeat(w http.ResponseWriter, r *http.Request) {
	s.changeClaim(w, r, func(c *store.Claim, now int64) { c.SeenUTCUs = now })
}

func (s *server) completeClaim(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note string `json:"note"`
	}
	if !decodeStrict(w, r, &body) {
		return
	}
	s.changeClaim(w, r, func(c *store.Claim, now int64) {
		c.Status, c.SeenUTCUs, c.Author = "completed", now, "headset"
		if body.Note != "" {
			c.Note = body.Note
		}
	})
}

// releaseClaim (operator) frees the list of an open claim, e.g. of a run that was stopped.
func (s *server) releaseClaim(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Author string `json:"author"`
		Reason string `json:"reason"`
	}
	if !decodeStrict(w, r, &body) {
		return
	}
	if body.Author == "" || body.Reason == "" {
		writeError(w, http.StatusBadRequest, "author and reason are required")
		return
	}
	s.changeClaim(w, r, func(c *store.Claim, now int64) {
		c.Status, c.Author, c.Note = "released", body.Author, body.Reason
	})
}

// claimsOfStudy (operator) lists every claim with its state, and the list each pool would hand out next.
func (s *server) claimsOfStudy(w http.ResponseWriter, r *http.Request) {
	study, ok := s.study(w, r)
	if !ok {
		return
	}
	claims, err := s.store.Claims(r.Context(), study)
	if err != nil {
		s.internalError(w, "listing claims", err)
		return
	}
	now := time.Now().UnixMicro()
	views := make([]claimView, len(claims))
	lists := map[bool]int{}
	for i, c := range claims {
		views[i] = claimView{c, claimState(c, now)}
		lists[c.Test] = max(lists[c.Test], c.Lists)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"study": study, "claims": views, "nowUtcUs": now,
		"lists": lists[false], "next": nextList(claims, false, lists[false], now),
		"testLists": lists[true], "testNext": nextList(claims, true, lists[true], now),
	})
}

// studies (operator) lists the studies that have claims.
func (s *server) studies(w http.ResponseWriter, r *http.Request) {
	claims, err := s.store.Claims(r.Context(), "")
	if err != nil {
		s.internalError(w, "listing claims", err)
		return
	}
	seen := map[string]bool{}
	names := []string{}
	for _, c := range claims {
		if !seen[c.Study] {
			seen[c.Study] = true
			names = append(names, c.Study)
		}
	}
	sort.Strings(names)
	writeJSON(w, http.StatusOK, map[string]any{"studies": names})
}
