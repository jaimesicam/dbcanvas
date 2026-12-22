package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const secTestOut = "noise\n" +
	`<<DBCANVAS-SECRETS any.example>> {"s1":{"label":"MYSQL_PWD","value":"hunter2-XYZ"},"bad":{"value":"x"}}` + "\n" +
	`<<DBCANVAS any.example>> {"reader":"any.example","v":1,"ok":true,"sections":[{"kind":"kv","title":"Env","items":[{"label":"MYSQL_PWD","value":"******** (set, 11 bytes, ref s1)"}]}]}` + "\n"

func TestCoreTakeSecrets(t *testing.T) {
	out, secs := coreTakeSecrets(secTestOut)
	if strings.Contains(out, "hunter2") || strings.Contains(out, "DBCANVAS-SECRETS") {
		t.Fatalf("secret left in output: %q", out)
	}
	if secs["any.example"]["s1"].Value != "hunter2-XYZ" || secs["any.example"]["s1"].Label != "MYSQL_PWD" || len(secs["any.example"]) != 1 {
		t.Fatalf("secrets: %+v", secs)
	}
	if _, _, err := parseCoreEnvelope(out, "any.example"); err != nil {
		t.Fatal(err)
	}
	// no line: output untouched
	if o, s := coreTakeSecrets("a\nb"); o != "a\nb" || s != nil {
		t.Fatal(o, s)
	}
	if coreRefStrip("x ******** (set, 11 bytes, ref s1) y") != "x ******** (set, 11 bytes) y" {
		t.Fatal(coreRefStrip("x ******** (set, 11 bytes, ref s1) y"))
	}
}

// The secrets line never reaches the stored envelope (memory, host cache, node copy), the values
// are sealed at rest, and Reveal is admin-only, audited, and answers the value once.
func TestCoreSecretsStoredApartAndRevealed(t *testing.T) {
	dir := t.TempDir()
	old := coreReaderCacheDir
	coreReaderCacheDir = func() string { return dir }
	defer func() { coreReaderCacheDir = old }()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	store, err := OpenStore(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	app := &App{store: store}
	u, _ := store.CreateUser("owner")
	st, err := store.CreateStack("s", "2h", nil, []byte(defaultDesign))
	if err != nil {
		t.Fatal(err)
	}

	id := coreID{StackID: st.ID, NodeID: "n1", Core: "core.1"}
	cs := &coreRunState{id: id, buildID: "abc", runs: map[string]*coreRun{}, vars: map[string]map[string]string{}}
	var nodeCopy json.RawMessage
	cs.store = func(rid string, raw json.RawMessage) { nodeCopy = raw }
	cs.secrets = app.coreKeepSecrets(id)
	cs.run = func(ctx context.Context, rd *coreReader, vars map[string]string) (string, error) {
		return secTestOut, nil
	}
	done := make(chan struct{}, 1)
	cs.idle = func() { done <- struct{}{} }
	cs.enqueue([]string{"any.example"}, nil)
	<-done
	cs.mu.Lock()
	r := cs.runs["any.example"]
	cs.mu.Unlock()
	if r.State != "done" {
		t.Fatalf("%+v", r)
	}
	b, _ := json.Marshal(r) // what GET …/readers/{rid} answers
	cache, _ := os.ReadFile(filepath.Join(cs.cacheDir(), "any.example.json"))
	for what, s := range map[string]string{"GET": string(b), "cache": string(cache)} {
		if strings.Contains(s, "hunter2") || strings.Contains(s, "SECRETS") {
			t.Fatalf("%s holds the secret: %s", what, s)
		}
		if !strings.Contains(s, "ref s1") {
			t.Fatalf("%s lost the ref: %s", what, s)
		}
	}
	for i := 0; i < 50 && nodeCopy == nil; i++ {
		waitShort()
	}
	if strings.Contains(string(nodeCopy), "hunter2") {
		t.Fatal("node copy holds the secret")
	}
	// sealed at rest: not in the database file in clear
	store.db.Exec("PRAGMA wal_checkpoint(FULL)")
	for _, f := range []string{dbPath, dbPath + "-wal"} {
		if raw, _ := os.ReadFile(f); bytes.Contains(raw, []byte("hunter2")) {
			t.Fatalf("%s holds the value in clear", f)
		}
	}
	if _, v, err := store.CoreSecret(id.String(), "any.example", "s1"); err != nil || v != "hunter2-XYZ" {
		t.Fatalf("stored: %q %v", v, err)
	}

	// the route needs the admin scope: a write token is refused, a guest too
	var route apiRoute
	for _, rt := range apiRoutes() {
		if rt.Path == "/api/gdb/cores/{core}/readers/{rid}/reveal" {
			route = rt
		}
	}
	if route.Auth != authAdmin || routeScope(route) != ScopeAdmin || scopeAllows(ScopeWrite, routeScope(route)) {
		t.Fatalf("reveal must be admin-only: %+v", route)
	}
	reveal := func(p principal, field string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/x", strings.NewReader(`{"field":"`+field+`"}`))
		req.SetPathValue("core", id.String())
		req.SetPathValue("rid", "any.example")
		req = withPrincipal(req, p)
		rec := httptest.NewRecorder()
		app.handleCoreReveal(rec, req)
		return rec
	}
	if rec := reveal(principal{User: u, Guest: &guestPrincipal{GuestID: 1}}, "s1"); rec.Code != http.StatusForbidden {
		t.Fatalf("guest: %d", rec.Code)
	}
	if es, _ := store.AuditList(10); len(es) != 0 {
		t.Fatal("a refused reveal is not audited as one")
	}
	rec := reveal(principal{User: u, Token: &APIToken{Name: "ci", Scope: ScopeAdmin}}, "s1")
	if rec.Code != 200 {
		t.Fatalf("reveal: %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Value string `json:"value"`
		ShowS int    `json:"showS"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Value != "hunter2-XYZ" || got.ShowS != 30 {
		t.Fatalf("%+v", got)
	}
	es, _ := store.AuditList(10)
	if len(es) != 1 || es[0].Action != "core.reveal" || es[0].Target != id.String() || !strings.Contains(es[0].Who, "owner (API token ci)") ||
		!strings.Contains(es[0].Detail, "any.example") || !strings.Contains(es[0].Detail, "s1") {
		t.Fatalf("audit: %+v", es)
	}
	ab, _ := json.Marshal(es)
	if strings.Contains(string(ab), "hunter2") {
		t.Fatal("the audit log holds the value")
	}
	if rec := reveal(principal{User: u}, "s9"); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown ref: %d", rec.Code)
	}

	// a run again replaces the values; removing the core's results forgets them
	if err := store.CoreSecretsReplace(id.String(), "any.example", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CoreSecret(id.String(), "any.example", "s1"); err == nil {
		t.Fatal("re-run must replace the values")
	}
}

func TestCoreSecretsBatchStripped(t *testing.T) {
	dir := t.TempDir()
	old := coreReaderCacheDir
	coreReaderCacheDir = func() string { return dir }
	defer func() { coreReaderCacheDir = old }()
	id := coreID{StackID: 1, NodeID: "n1", Core: "core.2"}
	cs := &coreRunState{id: id, buildID: "abc", runs: map[string]*coreRun{}, vars: map[string]map[string]string{}}
	var kept map[string]coreSecretIn
	cs.secrets = func(rid string, v map[string]coreSecretIn) { kept = v }
	cs.runMany([]string{"any.example"}, nil, func(ctx context.Context, rds []*coreReader, vars map[string]string) (string, string, error) {
		return secTestOut, "", nil
	})
	if r := cs.runs["any.example"]; r == nil || r.State != "done" || strings.Contains(string(r.Raw), "hunter2") {
		t.Fatalf("%+v", r)
	}
	if kept["s1"].Value != "hunter2-XYZ" {
		t.Fatalf("%+v", kept)
	}
}

func TestCoreCompareIgnoresRefs(t *testing.T) {
	mk := func(ref string) []*coreEnvelope {
		return []*coreEnvelope{{Reader: "any.example", OK: true, Sections: []json.RawMessage{json.RawMessage(
			`{"kind":"kv","title":"Env","items":[{"label":"MYSQL_PWD","value":"******** (set, 3 bytes, ref ` + ref + `)"}]}`)}}}
	}
	a, b := coreEnvsNoRefs(mk("s1")), coreEnvsNoRefs(mk("s7"))
	if string(a[0].Sections[0]) != string(b[0].Sections[0]) || strings.Contains(string(a[0].Sections[0]), "ref") {
		t.Fatalf("%s / %s", a[0].Sections[0], b[0].Sections[0])
	}
}

func waitShort() { time.Sleep(10 * time.Millisecond) }
