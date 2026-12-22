package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

// A run's takes and its link to the cores outlive a restart: the run is kept in the database
// with its cards, expectations and takes, and GET /api/queryrun/runs and …/takes answer from
// there (retest 5: they lived in memory only).
func TestQueryRunKeptAcrossRestart(t *testing.T) {
	withQRLinkDir(t)
	path := t.TempDir() + "/runs.db"
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	app := &App{store: s}
	run := &qrRun{id: "qr-persist-1", app: app, scenario: "ALTER behind an idle holder", phase: "running",
		start: time.Now().Add(-time.Minute)}
	run.checks = []qrExpectResult{{Line: "alter waited ms > 5000", Pass: true}}
	run.faults = &qrFaultState{done: make(chan struct{})}
	run.faults.takes = []qrTakeResult{{Kind: "gcore", Server: "ps-01", AtMs: 41000, Core: "/var/lib/mysql/core.mysqld.4242"}}
	tgt := qrFaultTarget{key: "3/ps-01", label: "ps-01", engine: "mysql", stackID: 3, nodeID: "ps-01"}
	l := run.qrCoreLink(tgt, "gcore", 41000)
	l.CorePath, l.CoreDir = "/var/lib/mysql/core.mysqld.4242", "/srv/dbcanvas/lab-ps-01/cores"
	recordCoreQRLink(l)
	run.save() // as a take does, while the run goes on
	s.db.Close()

	// "restart": a new store on the same file, nothing in memory
	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	app = &App{store: s}
	if qrGet(run.id) != nil {
		t.Fatal("the run must not be in memory")
	}
	call := func(h func(*App, *httptest.ResponseRecorder, string), id string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h(app, w, id)
		return w
	}
	list := call(func(a *App, w *httptest.ResponseRecorder, _ string) {
		r := withPrincipal(httptest.NewRequest("GET", "/api/queryrun/runs", nil), principal{User: User{ID: 1}})
		a.handleQueryRunList(w, r)
	}, "")
	var rows []map[string]any
	if list.Code != 200 || json.Unmarshal(list.Body.Bytes(), &rows) != nil {
		t.Fatalf("runs after a restart: %d %s", list.Code, list.Body.String())
	}
	var row map[string]any
	for _, x := range rows { // other tests' runs may be in memory
		if x["id"] == run.id {
			row = x
		}
	}
	if row == nil || row["saved"] != true || row["status"] != "stopped" || row["takes"] != float64(1) {
		t.Fatalf("runs after a restart: %s", list.Body.String())
	}
	takes := call(func(a *App, w *httptest.ResponseRecorder, id string) {
		r := withPrincipal(httptest.NewRequest("GET", "/api/queryrun/runs/"+id+"/takes", nil), principal{User: User{ID: 1}})
		r.SetPathValue("id", id)
		a.handleQueryRunTakes(w, r)
	}, run.id)
	var tk struct {
		Takes []qrTakeResult `json:"takes"`
	}
	if takes.Code != 200 || json.Unmarshal(takes.Body.Bytes(), &tk) != nil || len(tk.Takes) != 1 ||
		tk.Takes[0].CoreDir != "/srv/dbcanvas/lab-ps-01/cores" || tk.Takes[0].CoreName != "core.mysqld.4242" {
		t.Fatalf("takes after a restart: %d %s", takes.Code, takes.Body.String())
	}
	status := call(func(a *App, w *httptest.ResponseRecorder, id string) {
		r := withPrincipal(httptest.NewRequest("GET", "/api/queryrun/runs/"+id, nil), principal{User: User{ID: 1}})
		r.SetPathValue("id", id)
		a.handleQueryRunStatus(w, r)
	}, run.id)
	var v qrRunView
	if status.Code != 200 || json.Unmarshal(status.Body.Bytes(), &v) != nil || len(v.Expect) != 1 || v.Expect[0].Line != "alter waited ms > 5000" ||
		v.Status != "stopped" || len(v.Takes) != 1 {
		t.Fatalf("status after a restart: %d %s", status.Code, status.Body.String())
	}
	// the core still names its run
	if got := coreQRLinkFor("/srv/dbcanvas/lab-ps-01/cores", "core.mysqld.4242"); got == nil || got.RunID != run.id {
		t.Fatalf("core → run: %+v", got)
	}
}
