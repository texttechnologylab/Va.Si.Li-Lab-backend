package api

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/texttechnologylab/Va.Si.Li-Lab-backend/logging-api/internal/store"
)

type claimResponse struct {
	Claim   store.Claim `json:"claim"`
	Warning string      `json:"warning"`
}

func claimFor(t *testing.T, h http.Handler, body string) claimResponse {
	t.Helper()
	rec := call(h, http.MethodPost, "/v1/studies/negunc/claims", body, key)
	if rec.Code != http.StatusCreated {
		t.Fatalf("claim: %d %s", rec.Code, rec.Body)
	}
	return decode[claimResponse](t, rec)
}

func TestClaims_HandOutTheLowestFreeList(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)
	first := claimFor(t, h, `{"lists": 3, "code": "AAAAA"}`)
	second := claimFor(t, h, `{"lists": 3}`)
	if first.Claim.ListNumber != 1 || second.Claim.ListNumber != 2 {
		t.Fatalf("lists %d, %d; want 1, 2", first.Claim.ListNumber, second.Claim.ListNumber)
	}
	// a completed list stays taken, a released one is free again
	if rec := call(h, http.MethodPost, "/v1/studies/negunc/claims/"+first.Claim.ID+"/complete", `{}`, key); rec.Code != http.StatusOK {
		t.Fatalf("complete: %d %s", rec.Code, rec.Body)
	}
	if rec := call(h, http.MethodPost, "/v1/studies/negunc/claims/"+second.Claim.ID+"/release", `{"author": "op", "reason": "stopped"}`, operatorKey); rec.Code != http.StatusOK {
		t.Fatalf("release: %d %s", rec.Code, rec.Body)
	}
	if got := claimFor(t, h, `{"lists": 3}`).Claim.ListNumber; got != 2 {
		t.Fatalf("after release: list %d; want 2", got)
	}
	if got := claimFor(t, h, `{"lists": 3}`).Claim.ListNumber; got != 3 {
		t.Fatalf("next: list %d; want 3", got)
	}
	if rec := call(h, http.MethodPost, "/v1/studies/negunc/claims", `{"lists": 3}`, key); rec.Code != http.StatusConflict {
		t.Fatalf("all taken: %d; want 409", rec.Code)
	}
	// a heartbeat on a released claim tells the headset
	if rec := call(h, http.MethodPost, "/v1/studies/negunc/claims/"+second.Claim.ID+"/heartbeat", ``, key); rec.Code != http.StatusConflict {
		t.Fatalf("heartbeat after release: %d; want 409", rec.Code)
	}
}

func TestClaims_ExpiredAndTestClaimsDontHoldARealList(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)
	old := time.Now().Add(-time.Hour).UnixMicro()
	st.claims = append(st.claims, store.Claim{ID: newUUID(), Version: 1, Study: "negunc", ListNumber: 1, Lists: 5,
		Status: "open", ClaimedUTCUs: old, SeenUTCUs: old, ChangedUTCUs: old})
	if got := claimFor(t, h, `{"lists": 5, "test": true}`).Claim.ListNumber; got != 1 {
		t.Fatalf("test pool: list %d; want 1", got)
	}
	if got := claimFor(t, h, `{"lists": 5}`).Claim.ListNumber; got != 1 {
		t.Fatalf("after an expired claim: list %d; want 1 again", got)
	}
}

func TestClaims_ExperimenterChoiceReplacesTheClaimAndWarns(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)
	running := claimFor(t, h, `{"lists": 9}`) // list 1 on another headset
	mine := claimFor(t, h, `{"lists": 9}`)    // list 2 here
	chosen := claimFor(t, h, fmt.Sprintf(`{"lists": 9, "list": 1, "replaces": "%s"}`, mine.Claim.ID))
	if chosen.Claim.ListNumber != 1 || chosen.Warning == "" {
		t.Fatalf("chosen list %d, warning %q; want 1 and a warning", chosen.Claim.ListNumber, chosen.Warning)
	}
	claims, _ := st.Claims(t.Context(), "negunc")
	for _, c := range claims {
		if c.ID == mine.Claim.ID && c.Status != "released" {
			t.Fatalf("the replaced claim is %s; want released", c.Status)
		}
	}
	// list 2 is free again
	if got := claimFor(t, h, `{"lists": 9}`).Claim.ListNumber; got != 2 {
		t.Fatalf("next: list %d; want 2", got)
	}
	_ = running
}

func TestClaims_HeadsetsStartingTogetherGetDifferentLists(t *testing.T) {
	st := newFakeStore()
	h := newServer(st)
	const headsets = 20
	lists := make([]int, headsets)
	var wg sync.WaitGroup
	for i := range headsets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := call(h, http.MethodPost, "/v1/studies/negunc/claims", `{"lists": 144}`, key)
			if rec.Code == http.StatusCreated {
				lists[i] = decode[claimResponse](t, rec).Claim.ListNumber
			}
		}()
	}
	wg.Wait()
	seen := map[int]bool{}
	for _, n := range lists {
		if n == 0 || seen[n] {
			t.Fatalf("lists %v: want %d different ones", lists, headsets)
		}
		seen[n] = true
	}
}

func TestClaims_OnlyOperatorsSeeAndReleaseClaims(t *testing.T) {
	h := newServer(newFakeStore())
	c := claimFor(t, h, `{"lists": 3}`)
	if rec := call(h, http.MethodGet, "/v1/studies/negunc/claims", "", key); rec.Code != http.StatusForbidden {
		t.Fatalf("list with a headset key: %d; want 403", rec.Code)
	}
	if rec := call(h, http.MethodPost, "/v1/studies/negunc/claims/"+c.Claim.ID+"/release", `{"author": "x", "reason": "y"}`, key); rec.Code != http.StatusForbidden {
		t.Fatalf("release with a headset key: %d; want 403", rec.Code)
	}
	rec := call(h, http.MethodGet, "/v1/studies/negunc/claims", "", operatorKey)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	got := decode[struct {
		Claims []claimView `json:"claims"`
		Next   int         `json:"next"`
	}](t, rec)
	if len(got.Claims) != 1 || got.Claims[0].State != "running" || got.Next != 2 {
		t.Fatalf("got %+v; want one running claim and next 2", got)
	}
	if rec := call(h, http.MethodPost, "/v1/studies/Bad.Name/claims", `{"lists": 3}`, key); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad study name: %d; want 400", rec.Code)
	}
}
