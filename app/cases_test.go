package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func caseTestItem(t *testing.T, path string) caseItem {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	medium, _ := caseDetect(path, data)
	it := caseItem{ID: "i-" + strings.ReplaceAll(path, "/", "-"), Name: path[strings.LastIndex(path, "/")+1:], Medium: medium, Size: int64(len(data))}
	caseReadFacts(&it, data)
	return it
}

func TestCaseDetect(t *testing.T) {
	cases := map[string]string{
		"testdata/stalksummary/q-idle/sps-1.tar.gz":     medPtStalk,
		"testdata/logsummary/s03-crash-kill9/pxc01.err": medMySQLLog,
		"testdata/stalksummary/q-restart/sps-3.log":     medMySQLLog,
	}
	for p, want := range cases {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := caseDetect(p, data); got != want {
			t.Errorf("%s: detected %s, want %s", p, got, want)
		}
	}
	pcap := []byte{0xd4, 0xc3, 0xb2, 0xa1, 2, 0, 4, 0}
	if got, _ := caseDetect("x.pcap", pcap); got != medPackets {
		t.Errorf("pcap detected as %s", got)
	}
	if got, _ := caseDetect("slow.log", []byte("# Time: 2026-12-11T10:00:00Z\n# Query_time: 2.5  Lock_time: 0.0\nSELECT 1;\n")); got != medSlowLog {
		t.Errorf("slow log detected as %s", got)
	}
	if got, _ := caseDetect("x.bin", []byte{1, 2, 3, 0, 5}); got != medUnknown {
		t.Errorf("binary detected as %s", got)
	}
	// An archive of logs is its members.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, n := range []string{"pxc01.err", "pxc02.err"} {
		b, _ := os.ReadFile("testdata/logsummary/s03-crash-kill9/" + n)
		_ = tw.WriteHeader(&tar.Header{Name: "logs/" + n, Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(b)
	}
	tw.Close()
	gz.Close()
	if got, members := caseDetect("logs.tar.gz", buf.Bytes()); got != "archive" || len(members) != 2 {
		t.Errorf("an archive of two logs: %s with %d members", got, len(members))
	}
}

// Three members' logs propose one Galera frame of three nodes, each log on its own node,
// named from its own lines (My UUID and the views), not from the file name.
func TestCaseGaleraProposal(t *testing.T) {
	c := caseRecord{}
	for _, n := range []string{"pxc01", "pxc02", "pxc03"} {
		c.Items = append(c.Items, caseTestItem(t, "testdata/logsummary/s03-crash-kill9/"+n+".err"))
	}
	caseRebuild(&c)
	if len(c.Frames) != 1 || c.Frames[0].Kind != "galera" {
		t.Fatalf("want one galera frame, got %+v", c.Frames)
	}
	if len(c.Nodes) != 3 {
		t.Fatalf("want 3 nodes, got %+v", c.Nodes)
	}
	for _, it := range c.Items {
		var node caseNode
		for _, n := range c.Nodes {
			if n.ID == it.NodeID {
				node = n
			}
		}
		if caseNorm(node.Name) != caseNorm(strings.TrimSuffix(it.Name, ".err")) {
			t.Errorf("%s placed on %q (%s)", it.Name, node.Name, it.Why)
		}
		if !it.Clock.Fixed || it.Window.From == 0 {
			t.Errorf("%s: clock %+v window %+v", it.Name, it.Clock, it.Window)
		}
	}
}

// One member's log names the other two in its views: they appear, empty, in its frame.
func TestCaseMembersFromOneLog(t *testing.T) {
	c := caseRecord{Items: []caseItem{caseTestItem(t, "testdata/logsummary/s03-crash-kill9/pxc01.err")}}
	caseRebuild(&c)
	if len(c.Nodes) != 3 || len(c.Frames) != 1 {
		t.Fatalf("one log should propose 3 nodes in 1 frame: %d nodes, %d frames", len(c.Nodes), len(c.Frames))
	}
	empty := 0
	for _, n := range c.Nodes {
		if n.FrameID != c.Frames[0].ID {
			t.Errorf("%s is outside the frame", n.Name)
		}
		if strings.Contains(n.Why, "no evidence") {
			empty++
		}
	}
	if empty != 2 {
		t.Errorf("want 2 empty members, got %d", empty)
	}
}

// A source's capture and a replica's capture make one replication frame; the replica's
// capture names its source.
func TestCaseReplicationFrame(t *testing.T) {
	c := caseRecord{Items: []caseItem{
		caseTestItem(t, "testdata/stalksummary/q-idle/sps-1.tar.gz"),
		caseTestItem(t, "testdata/stalksummary/q-light/sps-2.tar.gz"),
	}}
	caseRebuild(&c)
	if len(c.Frames) != 1 || c.Frames[0].Kind != "replication" || len(c.Nodes) != 2 {
		t.Fatalf("want one replication frame of 2 nodes: %+v / %+v", c.Frames, c.Nodes)
	}
}

// A capture taken just after a restart and that node's error log: the server start fixes
// the capture's clock to the log's, which carries its zone.
func TestCaseServerStartAnchor(t *testing.T) {
	c := caseRecord{Items: []caseItem{
		caseTestItem(t, "testdata/stalksummary/q-restart/sps-3.tar.gz"),
		caseTestItem(t, "testdata/stalksummary/q-restart/sps-3.log"),
	}}
	caseRebuild(&c)
	if c.Items[0].NodeID == "" || c.Items[0].NodeID != c.Items[1].NodeID {
		t.Fatalf("capture and log should be on one node: %q (%s) / %q (%s)", c.Items[0].NodeID, c.Items[0].Why, c.Items[1].NodeID, c.Items[1].Why)
	}
	if len(c.Anchors) == 0 {
		t.Fatalf("no anchor; starts %v / %v", c.Items[0].Facts.Starts, c.Items[1].Facts.Starts)
	}
	if !c.Items[0].Clock.Fixed || absI64(c.Items[0].Clock.Offset) > 2 {
		t.Errorf("capture clock: %+v (anchors %+v)", c.Items[0].Clock, c.Anchors)
	}
}

// A manual tag stands, and a contradiction with the item's own identity is flagged.
func TestCaseManualTagConflict(t *testing.T) {
	c := caseRecord{}
	for _, n := range []string{"pxc01", "pxc02"} {
		c.Items = append(c.Items, caseTestItem(t, "testdata/logsummary/s03-crash-kill9/"+n+".err"))
	}
	caseRebuild(&c)
	// Tag pxc02's log to pxc-1's node by hand (the handler marks the node the person's).
	c.Items[1].NodeID, c.Items[1].Manual = c.Items[0].NodeID, true
	for i := range c.Nodes {
		if c.Nodes[i].ID == c.Items[0].NodeID {
			c.Nodes[i].Manual = true
		}
	}
	caseRebuild(&c)
	if c.Items[1].NodeID != c.Items[0].NodeID {
		t.Fatal("a manual tag must stand")
	}
	if c.Items[1].Conflict == "" {
		t.Error("a log tagged to a node its own lines contradict should be flagged")
	}
}

func TestCaseNorm(t *testing.T) {
	for in, want := range map[string]string{"pxc-01.example.net": "pxc1", "pxc1": "pxc1", "sps-3": "sps3", "PXC_2": "pxc2", "db": "db", "10.0.0.5": "10.0.0.5"} {
		if got := caseNorm(in); got != want {
			t.Errorf("caseNorm(%q) = %q, want %q", in, got, want)
		}
	}
}

// caseFromFiles builds a stored case from fixture files, in a temporary data folder.
func caseFromFiles(t *testing.T, paths ...string) caseRecord {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DB_PATH", dir+"/x.db")
	c := caseRecord{ID: 0}
	if err := os.MkdirAll(caseItemPath(0, "x")[:len(caseItemPath(0, "x"))-2], 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		it := caseTestItem(t, p)
		data, _ := os.ReadFile(p)
		it.ID = "i" + strings.NewReplacer("/", "", ".", "", "-", "").Replace(p)[len("itestdata"):]
		if err := os.WriteFile(caseItemPath(0, it.ID), data, 0o600); err != nil {
			t.Fatal(err)
		}
		c.Items = append(c.Items, it)
	}
	caseRebuild(&c)
	return c
}

// Three PXC members' logs: the readings come from Log Summary, placed on the case's nodes;
// the questions logs can answer are answered and the ones needing captures are not.
func TestCaseReadingLogs(t *testing.T) {
	c := caseFromFiles(t, "testdata/logsummary/s03-crash-kill9/pxc01.err", "testdata/logsummary/s03-crash-kill9/pxc02.err", "testdata/logsummary/s03-crash-kill9/pxc03.err")
	out := caseRead(&c)
	restart := false
	for _, r := range out.Readings {
		if r.Topic == "restart" && r.Level == vsCrit && len(r.Nodes) > 0 {
			restart = true
		}
	}
	if !restart {
		t.Fatalf("want a critical restart reading on a node: %+v", out.Readings)
	}
	if len(out.Incidents) == 0 {
		t.Error("want at least one incident")
	}
	q := map[string]caseQuestion{}
	for _, x := range out.Questions {
		q[x.ID] = x
	}
	if q["restart"].Status != "answered" || q["restart"].Answer != "yes" {
		t.Errorf("restart question: %+v", q["restart"])
	}
	if q["stall"].Status != "blind" {
		t.Errorf("a cluster stall needs captures: %+v", q["stall"])
	}
	md := caseReportMarkdown(&c, out)
	for _, s := range []string{"## 1. Summary", "## 3. What happened", "## 5. What is not covered", "## 7. What to collect next"} {
		if !strings.Contains(md, s) {
			t.Errorf("report lacks %q", s)
		}
	}
	red := caseRedact(&c, md)
	if strings.Contains(strings.ToLower(red), "pxc-1") || strings.Contains(strings.ToLower(red), "pxc01") {
		t.Error("redaction left a node name in the report")
	}
	if !strings.Contains(caseMarkdownHTML(c.Title, red), "<h2>") {
		t.Error("the HTML report has no sections")
	}
}

// The capture says the replica's SQL thread stopped with 1062; the replica's log says the
// same at the same second: one joined finding, two media.
func TestCaseReadingJoinsCaptureAndLog(t *testing.T) {
	c := caseFromFiles(t, "testdata/stalksummary/f-replica-write/sps-2.tar.gz", "testdata/stalksummary/f-replica-write/sps-2.log")
	if c.Items[0].NodeID == "" || c.Items[0].NodeID != c.Items[1].NodeID {
		t.Fatalf("capture and log should share a node: %q / %q (%s)", c.Items[0].NodeID, c.Items[1].NodeID, c.Items[1].Why)
	}
	out := caseRead(&c)
	var topics []string
	joined := false
	for _, r := range out.Readings {
		topics = append(topics, r.Kind+":"+r.Topic+":"+strings.Join(r.Media, "+"))
		if r.Kind == "joined" && r.Relation == "corroborates" && r.Topic == "replica" {
			joined = true
		}
	}
	if !joined {
		t.Errorf("want the stopped replica corroborated by capture and log; readings: %v", topics)
	}
}

func TestCaseFileNode(t *testing.T) {
	for in, want := range map[string]string{"pxc01.err": "pxc1", "sps-3.log": "sps3", "error.log.1": "", "mysqld.log": "", "ptstalk-db-2.tar.gz": "db2"} {
		if got := caseNorm(caseFileNode(in)); got != caseNorm(want) {
			t.Errorf("caseFileNode(%q) = %q, want %q", in, got, want)
		}
	}
}

// Three PXC members captured during a TOI ALTER, with their error logs: one Galera frame,
// each capture and log on its member, and the cluster-wide stall answered by the captures.
func TestCasePXCStall(t *testing.T) {
	var paths []string
	for _, n := range []string{"1", "2", "3"} {
		paths = append(paths, "testdata/stalksummary/x-toi/spx-"+n+".tar.gz", "testdata/stalksummary/x-toi/spx-"+n+".log")
	}
	c := caseFromFiles(t, paths...)
	if len(c.Frames) != 1 || c.Frames[0].Kind != "galera" || len(c.Nodes) != 3 {
		t.Fatalf("want one galera frame of 3: %+v / %+v", c.Frames, c.Nodes)
	}
	for _, it := range c.Items {
		if it.NodeID == "" || !strings.Contains(it.NodeID, strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(it.Name, "spx-"), ".tar.gz"), ".log")) {
			t.Errorf("%s on %q (%s)", it.Name, it.NodeID, it.Why)
		}
	}
	out := caseRead(&c)
	stalls := 0
	for _, r := range out.Readings {
		if r.Topic == "stall" && r.Kind == "finding" {
			stalls++
		}
	}
	if stalls < 3 {
		t.Errorf("want the stall on all three members, got %d", stalls)
	}
	for _, q := range out.Questions {
		if q.ID == "stall" && (q.Status != "answered" || q.Answer != "yes") {
			t.Errorf("cluster stall question: %+v", q)
		}
	}
	inc := 0
	for _, in := range out.Incidents {
		if len(in.Nodes) == 3 {
			inc++
		}
	}
	if inc == 0 {
		t.Errorf("the three members' stalls should be one incident: %+v", out.Incidents)
	}
}

// Export then import gives the same case: items, nodes and clocks.
func TestCaseExportImport(t *testing.T) {
	c := caseFromFiles(t, "testdata/logsummary/s03-crash-kill9/pxc01.err", "testdata/logsummary/s03-crash-kill9/pxc02.err")
	for i := range c.Items {
		data, _ := os.ReadFile(caseItemPath(0, c.Items[i].ID))
		sum := sha256.Sum256(data)
		c.Items[i].SHA256 = hex.EncodeToString(sum[:])
		old := caseItemPath(0, c.Items[i].ID)
		c.Items[i].ID = "i" + c.Items[i].SHA256[:12]
		_ = os.Rename(old, caseItemPath(0, c.Items[i].ID))
	}
	c.Title = "export test"
	app, u := caseTestApp(t)
	id, err := app.store.CaseCreate(u.ID, caseRecord{Title: c.Title})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Dir(caseItemPath(id, "x")), 0o700)
	for _, it := range c.Items {
		data, _ := os.ReadFile(caseItemPath(0, it.ID))
		_ = os.WriteFile(caseItemPath(id, it.ID), data, 0o600)
	}
	c.ID = id
	caseRebuild(&c)
	if err := app.store.CaseSave(u.ID, &c); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", fmt.Sprintf("/api/cases/%d/export", id), nil)
	req.SetPathValue("cid", fmt.Sprint(id))
	req = caseAs(req, u)
	rec := httptest.NewRecorder()
	app.handleCaseExport(rec, req)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "x.case.tar.gz")
	_, _ = fw.Write(rec.Body.Bytes())
	mw.Close()
	req2 := httptest.NewRequest("POST", "/api/cases/import", &body)
	req2.Header.Set("Content-Type", mw.FormDataContentType())
	req2 = caseAs(req2, u)
	rec2 := httptest.NewRecorder()
	app.handleCaseImport(rec2, req2)
	if rec2.Code != 200 {
		t.Fatalf("import: %d %s", rec2.Code, rec2.Body.String())
	}
	var out struct {
		Case    caseRecord `json:"case"`
		Dropped []string   `json:"dropped"`
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &out)
	if len(out.Case.Items) != 2 || len(out.Dropped) != 0 || len(out.Case.Nodes) != len(c.Nodes) {
		t.Errorf("imported %d items (%v dropped), %d nodes; want 2, none, %d", len(out.Case.Items), out.Dropped, len(out.Case.Nodes), len(c.Nodes))
	}
}

func caseTestApp(t *testing.T) (*App, User) {
	t.Helper()
	app := newTestApp(t)
	u, err := app.store.CreateUser("owner")
	if err != nil {
		t.Fatal(err)
	}
	return app, u
}

func caseAs(r *http.Request, u User) *http.Request { return withPrincipal(r, principal{User: u}) }
