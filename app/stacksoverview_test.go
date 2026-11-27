package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// A load line is the hour in buckets: the highest sample of each, a gap carried over rather
// than drawn as zero, nothing before the first sample, and samples outside the hour ignored.
func TestLoadSeries(t *testing.T) {
	from, to := int64(0), int64(300)
	got := loadSeries(map[int64]float64{
		70: 20, 100: 50, // bucket 1: the higher one
		250: 10,          // bucket 4; buckets 2 and 3 carry 50
		-5:  99, 400: 99, // outside the hour
	}, from, to, 5)
	want := []float64{50, 50, 50, 10}
	if len(got) != len(want) {
		t.Fatalf("series = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("series = %v, want %v", got, want)
		}
	}
	if s := loadSeries(nil, from, to, 5); len(s) != 0 {
		t.Fatalf("no samples gave %v", s)
	}
}

// The endpoint answers for every stack, with an empty load line and no alerts for one the
// watcher has nothing on, and says how this machine is doing.
func TestStacksOverviewEndpoint(t *testing.T) {
	app := newTestApp(t)
	u, _ := app.store.CreateUser("testuser01")
	st, err := app.store.CreateStack("lab", "2h", nil, []byte(defaultDesign))
	if err != nil {
		t.Fatal(err)
	}
	r := withPrincipal(httptest.NewRequest("GET", "/api/stacks/overview", nil), principal{User: u})
	w := httptest.NewRecorder()
	app.handleStacksOverview(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		Stacks map[string]stackOverview `json:"stacks"`
		Host   *hostLoad                `json:"host"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	ov, ok := body.Stacks[strconv.FormatInt(st.ID, 10)]
	if !ok || ov.Load == nil || ov.Alerts == nil || len(ov.Load) != 0 || len(ov.Alerts) != 0 {
		t.Fatalf("overview for an idle stack = %+v (present %v)", ov, ok)
	}
	if body.Host == nil {
		t.Fatal("no host figures")
	}
}
