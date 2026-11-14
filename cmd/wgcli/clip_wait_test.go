package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func clipTestFlags(t *testing.T, serverURL string) *globalFlags {
	t.Helper()
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	if err := parseFlags(fs, g, []string{"-url", serverURL}); err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	return g
}

func writeClipState(t *testing.T, w http.ResponseWriter, s clipStateResponse) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(s); err != nil {
		t.Errorf("encode: %v", err)
	}
}

func noteWithText(id, rev int64, text string) clipNoteMeta {
	return clipNoteMeta{ID: id, TS: rev, Data: base64.StdEncoding.EncodeToString([]byte(text))}
}

// TestPollClipReplyLongPoll holds the first wait request, then answers it with
// a note, and checks the waiting request carried the wait flag.
func TestPollClipReplyLongPoll(t *testing.T) {
	t.Parallel()
	var sawWait atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("since") == "0" {
			writeClipState(t, w, clipStateResponse{Rev: 5})
			return
		}
		sawWait.Store(q.Has("wait"))
		writeClipState(t, w, clipStateResponse{Rev: 6, Changed: []clipNoteMeta{noteWithText(1, 6, "reply")}})
	}))
	defer ts.Close()

	found, _, rev, err := pollClipReply(clipTestFlags(t, ts.URL), -1, 10*time.Second, "", "all", false, false)
	if err != nil {
		t.Fatalf("pollClipReply: %v", err)
	}
	if len(found) != 1 || rev != 6 {
		t.Fatalf("found %d notes, rev %d; want 1 note, rev 6", len(found), rev)
	}
	if !sawWait.Load() {
		t.Error("the waiting request didn't carry the wait flag")
	}
}

// TestPollClipReplyTimeout bounds a perpetually held request by -timeout via
// the per-request context deadline.
func TestPollClipReplyTimeout(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("since") == "0" {
			writeClipState(t, w, clipStateResponse{Rev: 5})
			return
		}
		<-r.Context().Done()
	}))
	defer ts.Close()

	start := time.Now()
	timeout := minLongPollGap + 500*time.Millisecond
	_, _, _, err := pollClipReply(clipTestFlags(t, ts.URL), -1, timeout, "", "all", false, false)
	if !errors.Is(err, errWaitTimeout) {
		t.Fatalf("err = %v; want errWaitTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > timeout+time.Second {
		t.Fatalf("returned after %s; want about %s", elapsed, timeout)
	}
}

// TestPollClipReplyFallback drops to plain polling after a gateway cut and
// still returns the note.
func TestPollClipReplyFallback(t *testing.T) {
	t.Parallel()
	var cut atomic.Bool
	var planReq atomic.Value // the query of the request that returned the note
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("since") == "0" {
			writeClipState(t, w, clipStateResponse{Rev: 5})
			return
		}
		if cut.CompareAndSwap(false, true) {
			http.Error(w, "proxy cut", http.StatusBadGateway)
			return
		}
		planReq.Store(q.Has("wait"))
		writeClipState(t, w, clipStateResponse{Rev: 6, Changed: []clipNoteMeta{noteWithText(1, 6, "reply")}})
	}))
	defer ts.Close()

	found, _, _, err := pollClipReply(clipTestFlags(t, ts.URL), -1, 30*time.Second, "", "all", false, false)
	if err != nil {
		t.Fatalf("pollClipReply: %v", err)
	}
	if len(found) != 1 {
		t.Fatalf("found %d notes; want 1", len(found))
	}
	if waited, _ := planReq.Load().(bool); waited {
		t.Error("the request after the gateway cut still used the wait flag")
	}
}

// TestFetchClipStateWaitQuery confirms the wait flag reaches the server only
// when asked.
func TestFetchClipStateWaitQuery(t *testing.T) {
	t.Parallel()
	seen := make(chan url.Values, 2)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.URL.Query()
		writeClipState(t, w, clipStateResponse{Rev: 1})
	}))
	defer ts.Close()
	g := clipTestFlags(t, ts.URL)

	if _, err := fetchClipState(t.Context(), g, 1, false); err != nil {
		t.Fatalf("fetchClipState: %v", err)
	}
	if q := <-seen; q.Has("wait") {
		t.Error("wait sent without asking")
	}
	if _, err := fetchClipState(t.Context(), g, 1, true); err != nil {
		t.Fatalf("fetchClipState wait: %v", err)
	}
	if q := <-seen; !q.Has("wait") {
		t.Error("wait not sent")
	}
}

func TestNoLongPollFlagEnv(t *testing.T) {
	t.Setenv("WGCLI_NO_LONG_POLL", "1")
	fs := flag.NewFlagSet("clip wait", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	noLongPoll := addLongPollFlag(fs)
	if err := parseFlags(fs, g, nil); err != nil {
		t.Fatalf("parseFlags: %v", err)
	}
	if !*noLongPoll {
		t.Error("WGCLI_NO_LONG_POLL didn't set -no-long-poll")
	}
}
