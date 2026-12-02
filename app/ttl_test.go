package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A TTL is any whole number of minutes from 30m to 30d, stored in one spelling; the presets read
// as themselves.
func TestParseTTL(t *testing.T) {
	ok := map[string]struct {
		d   time.Duration
		can string
	}{
		"30m": {30 * time.Minute, "30m"}, "90m": {90 * time.Minute, "90m"}, "1h30m": {90 * time.Minute, "90m"},
		"6h": {6 * time.Hour, "6h"}, "360m": {6 * time.Hour, "6h"}, " 6H ": {6 * time.Hour, "6h"},
		"2h": {2 * time.Hour, "2h"}, "4h": {4 * time.Hour, "4h"}, "8h": {8 * time.Hour, "8h"},
		"24h": {24 * time.Hour, "24h"}, "48h": {48 * time.Hour, "2d"}, "3d": {72 * time.Hour, "3d"},
		"1d": {24 * time.Hour, "24h"}, "14d": {14 * 24 * time.Hour, "2w"}, "2w": {14 * 24 * time.Hour, "2w"},
		"30d": {30 * 24 * time.Hour, "30d"}, "720h": {30 * 24 * time.Hour, "30d"},
	}
	for in, want := range ok {
		d, can, good := parseTTL(in)
		if !good || d != want.d || can != want.can {
			t.Errorf("parseTTL(%q) = %v %q %v; want %v %q", in, d, can, good, want.d, want.can)
		}
	}
	for _, in := range []string{"", "29m", "31d", "5w", "721h", "infinity", "0", "6", "h", "-2h", "6x", "90s", "1h30s", "2d3h", "99999999999d"} {
		if _, _, good := parseTTL(in); good {
			t.Errorf("parseTTL(%q) accepted", in)
		}
	}
	for _, p := range ttlPresets {
		if _, can, good := parseTTL(p); !good || can != p {
			t.Errorf("preset %q reads as %q (%v)", p, can, good)
		}
	}
	if _, _, good := parseTTL(ttlLongest); !good || ttlDuration(ttlLongest) != maxStackLife {
		t.Error("the longest TTL is not the longest a stack may live")
	}
	if !strings.Contains(ttlRefusal("infinity"), "cannot be kept forever") || !strings.Contains(ttlRefusal("5w"), "30m to 30d") {
		t.Error("refusals")
	}
}

// A token's max-ttl takes any TTL, is stored canonical, and caps by duration.
func TestTokenMaxTTLIsAnyDuration(t *testing.T) {
	l := &tokenLimit{MaxTTL: "360m"}
	if err := l.validate(); err != nil || l.MaxTTL != "6h" {
		t.Fatalf("validate: %v, %q", err, l.MaxTTL)
	}
	if err := (&tokenLimit{MaxTTL: "infinity"}).validate(); err == nil {
		t.Error("max-ttl infinity was accepted")
	}
	if ttlDuration("90m") > ttlDuration(l.MaxTTL) || ttlDuration("8h") <= ttlDuration(l.MaxTTL) {
		t.Error("durations do not compare")
	}
}

// A stack made with a custom TTL keeps its canonical spelling and expires that long from now; a
// token's cap applies by duration; extending by a custom TTL works.
func TestCustomTTLThroughTheAPI(t *testing.T) {
	app := newTestApp(t)
	app.docker = NewDocker(t.TempDir() + "/none.sock")
	u, _ := app.ensureOwner()
	w := httptest.NewRecorder()
	app.handleCreateStack(w, asToken(t, app, u, nil, "POST", "/api/stacks", `{"name":"six","ttl":"360m"}`))
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("create with 360m: %d %s", w.Code, w.Body)
	}
	st, _ := app.store.GetStack(app.store.StackIDByName("six"))
	if st.TTL != "6h" || st.ExpiresAt == nil {
		t.Fatalf("stored ttl %q, expiry %v", st.TTL, st.ExpiresAt)
	}
	end, _ := time.Parse(time.RFC3339, *st.ExpiresAt)
	if left := time.Until(end); left < 6*time.Hour-time.Minute || left > 6*time.Hour+time.Minute {
		t.Errorf("a 6h stack expires in %v", left)
	}

	w = httptest.NewRecorder()
	app.handleCreateStack(w, asToken(t, app, u, nil, "POST", "/api/stacks", `{"name":"forever","ttl":"infinity"}`))
	if w.Code != http.StatusBadRequest {
		t.Errorf("infinity: %d %s", w.Code, w.Body)
	}

	capped := &tokenLimit{MaxTTL: "6h"}
	w = httptest.NewRecorder()
	app.handleCreateStack(w, asToken(t, app, u, capped, "POST", "/api/stacks", `{"name":"seven","ttl":"7h"}`))
	if w.Code != http.StatusForbidden {
		t.Errorf("7h under a 6h cap: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	app.handleCreateStack(w, asToken(t, app, u, capped, "POST", "/api/stacks", `{"name":"five","ttl":"5h"}`))
	if w.Code == http.StatusForbidden || w.Code == http.StatusBadRequest {
		t.Errorf("5h under a 6h cap: %d %s", w.Code, w.Body)
	}

	file, _ := json.Marshal(map[string]any{"file": "name: filed\nttl: 90m\ndesign:\n  nodes: []\n  edges: []\n"})
	w = httptest.NewRecorder()
	app.handleApplyStackFile(w, asToken(t, app, u, nil, "POST", "/api/stacks/apply", string(file)))
	if w.Code != http.StatusOK {
		t.Fatalf("a stack file with ttl 90m: %d %s", w.Code, w.Body)
	}
	if st, _ := app.store.GetStack(app.store.StackIDByName("filed")); st.TTL != "90m" {
		t.Errorf("the stack file's ttl was stored as %q", st.TTL)
	}
}
