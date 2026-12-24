package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// What leaves Operator Summary: the case note, the report in its three forms, the evidence and the
// command line. The problems are made by hand on the objects of a real capture, so that these tests
// do not depend on which rules exist.

const opsAwayPass = "Sup3rS3cretPw99"

// opsAwayCase is the PXC fixture with one problem of every kind of content.
func opsAwayCase(t testing.TB) (*opsCase, *opsProblem) {
	t.Helper()
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	return c, opsAwayFill(c)
}

func opsAwayFill(c *opsCase) *opsProblem {
	pod := c.Obj("Pod", "default", "k3d-00-pxc-0")
	cl := c.Clusters()[0].ID
	at := c.At.UnixMilli()
	p := &opsProblem{ID: "oom-k3d-00-pxc-0", Sig: "oom:Pod/pxc", Rule: "oom", Severity: "critical", Title: "k3d-00-pxc-0 is killed for memory | again", Detail: "Its buffer pool is larger than the limit",
		Rank: "one of three members", Stake: opsStakeRedundancy, Since: at - 3600_000, Now: true, Cluster: cl, Obj: pod.Ref(), Explains: []string{"f1"},
		Steps: []opsStep{
			{Role: opsCause, Title: "The image is what the resource names", Trust: opsRecorded, At: at - 3600_000, Obj: pod.Ref(), Evidence: []opsCite{c.Cite(pod, "spec.containers[name=pxc].image", "The container's image")}},
			{Role: opsConsequence, Title: "The container ends", Detail: "the server was started with --password=" + opsAwayPass, Trust: opsInferred, Rule: "oom"},
			{Role: opsRisk, Title: "The next member follows", Trust: opsMissing}},
		Alts:  []opsAlternative{{What: "A leak", Why: "Memory would grow for hours", Cmd: "kubectl top pod k3d-00-pxc-0"}},
		Next:  []opsNext{{Title: "Raise the limit", Text: "In the custom resource", Cmd: "kubectl -n default patch pxc k3d-00 --type merge -p '{\"spec\":{\"pxc\":{\"resources\":{\"limits\":{\"memory\":\"4Gi\"}}}}}'", Doc: "https://docs.percona.com/x"}},
		Ask:   []opsAsk{{What: "The log of the killed container", Cost: "why it ended", Cmd: "kubectl logs k3d-00-pxc-0 -c pxc --previous"}},
		Known: []opsKnown{{Key: "K8SPXC-1", Title: "An example", Fixed: "1.21.0", Checked: "2026-12-01"}}, SeenIn: []opsSeen{{Dump: 7, Name: "lab", At: "2026-12-11T08:00:00Z"}}}
	aside := &opsProblem{ID: "tls", Sig: "tls", Severity: "warning", Title: "TLS ends soon", Stake: opsStakeDeadline, Since: at + 86400_000, Cluster: cl}
	opsMemo(c, "problems", func() []*opsProblem { return []*opsProblem{p, aside} })
	opsMemo(c, "findings", func() []*opsFinding {
		return []*opsFinding{{ID: "f1", Severity: "critical", Title: "The pod is failing"}, {ID: "f2", Severity: "warning", Title: "A finding on its own", Detail: "mysql://root:" + opsAwayPass + "@db", Evidence: []opsCite{c.Cite(pod, "metadata.name", "x")}}, {ID: "f3", Severity: "note", Title: "Only a note"}}
	})
	opsMemo(c, "moments", func() []opsMoment {
		ct := c.Cite(pod, "metadata.name", "x")
		l := []opsMoment{{At: at - 3600_000, Kind: "exit", Tone: "bad", Text: "OOMKilled, exit 137", Trust: opsRecorded, Obj: pod.Ref(), Cite: &ct, Prob: p.ID}, {At: at - 3590_000, End: at, Kind: "event", Tone: "warn", Text: "Back-off, MYSQL_PASSWORD=" + opsAwayPass, Count: 14, Trust: opsInferred, Lane: "events"}}
		for i := range 500 {
			l = append(l, opsMoment{At: at - int64(1000*i), Kind: "log", Tone: "none", Text: fmt.Sprintf("line %d", i), Trust: opsRecorded, Lane: "operator"})
		}
		return l
	})
	opsMemo(c, "missing", func() []opsAsk {
		return []opsAsk{{What: "Services", Why: "the collector does not write them", Cost: "whether traffic arrives", Cmd: "kubectl get svc"}}
	})
	return p
}

func opsAwayHas(t *testing.T, what, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("%s: no %q in\n%.4000s", what, w, s)
		}
	}
}

func TestOpsAwayNote(t *testing.T) {
	c, p := opsAwayCase(t)
	d, ok := (*App)(nil).opsNoteFor(c, "all", "")
	if !ok {
		t.Fatal("no note")
	}
	s := d.Markdown()
	opsAwayHas(t, "note", s, "### 1. k3d-00-pxc-0 is killed for memory", "**Critical**, since ", "still so at the capture", "**Cause:** ", "The server was started", "**Then:** ", "**What comes next:** ", "recorded, `default/pods.yaml:",
		"inferred, by the rule oom", "not in the capture", "```sh\nkubectl -n default patch pxc k3d-00 --type merge -p '{\"spec\"", "Seen before in: lab (2026-12-11 08:00 UTC)",
		"### Also found", "A finding on its own", "### To ask for", "kubectl logs k3d-00-pxc-0 -c pxc --previous", "kubectl get svc", "due "+opsOutTime(c.At.UnixMilli()+86400_000))
	for _, no := range []string{opsAwayPass, "The pod is failing", "Only a note", "%!"} {
		if strings.Contains(s, no) {
			t.Errorf("the note says %q", no)
		}
	}
	if d, ok = (*App)(nil).opsNoteFor(c, "all", p.ID); !ok || strings.Contains(d.Markdown(), "TLS ends soon") {
		t.Error("the note of one problem")
	}
	if _, ok = (*App)(nil).opsNoteFor(c, "all", "nothing"); ok {
		t.Error("a problem that is not there")
	}
	// Set aside: named, and not among the problems.
	r := (*App)(nil).opsReport(c, "all")
	r.Problems[0].Aside = &opsMark{By: "Jaime", Reason: "a lab"}
	r.Problems[1].Known = p.Known // the catalogue fills this in anew for every report
	s = opsNoteOf(r, nil, nil).Markdown()
	opsAwayHas(t, "set aside", s, "K8SPXC-1, An example. Fixed in 1.21.0.", "which is not a diagnosis", "### Set aside", "Jaime: a lab.", "### 1. TLS ends soon")
}

// opsPDFRead checks the file's structure and gives the text of its pages.
func opsPDFRead(t *testing.T, b []byte) string {
	t.Helper()
	if !bytes.HasPrefix(b, []byte("%PDF-1.4")) || !bytes.HasSuffix(b, []byte("%%EOF\n")) {
		t.Fatalf("not a PDF: %.40q", b)
	}
	start := bytes.LastIndex(b, []byte("startxref\n"))
	n, _ := strconv.Atoi(strings.Fields(string(b[start:]))[1])
	if !bytes.HasPrefix(b[n:], []byte("xref\n0 ")) {
		t.Fatal("startxref does not lead to the table")
	}
	for i, l := range strings.Split(string(b[n:start]), "\n")[2:] {
		if f := strings.Fields(l); len(f) == 3 && f[2] == "n" {
			o, _ := strconv.Atoi(f[0])
			if want := fmt.Sprintf("%d 0 obj", i); !bytes.HasPrefix(b[o:], []byte(want)) {
				t.Fatalf("object %d is not at %d", i, o)
			}
		}
	}
	var out strings.Builder
	show := regexp.MustCompile(`\(((?:[^()\\]|\\.)*)\) Tj`)
	for _, s := range bytes.Split(b, []byte("stream\n"))[1:] {
		if zr, err := zlib.NewReader(bytes.NewReader(s)); err == nil {
			p, err := io.ReadAll(zr)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range show.FindAllSubmatch(p, -1) {
				out.WriteString(regexp.MustCompile(`\\(.)`).ReplaceAllString(string(m[1]), "$1") + " ")
			}
			out.WriteString("\f")
		}
	}
	return out.String()
}

func TestOpsAwayReport(t *testing.T) {
	c, _ := opsAwayCase(t)
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	get := func(format string) []byte {
		f := &opsReportFile{}
		b, err := (*App)(nil).opsReportFileOf(c, "all", f.moments(format)).render(format, now)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	md := string(get("md"))
	opsAwayHas(t, "report", md, "# Operator Summary: ", "## Problems", ">", "image: ", "## Timeline", "382 moments are left out", "OOMKilled, exit 137", "(14 times) (inferred)", "| UTC | Object |", "What it costs: whether traffic arrives.", "2026-12-23 10:00 UTC")
	if n := strings.Count(md[strings.Index(md, "## Timeline"):], "\n| 20"); n != opsReportMoments {
		t.Errorf("%d rows in the timeline", n)
	}
	pdf := get("pdf")
	text := opsPDFRead(t, pdf)
	flat := strings.Join(strings.Fields(text), " ")
	opsAwayHas(t, "pdf", flat, "Page 1 of ", "killed for memory", "OOMKilled, exit 137", "kubectl get svc")
	if pages := strings.Count(text, "\f"); !strings.Contains(flat, fmt.Sprintf("Page %d of %d", pages, pages)) {
		t.Errorf("%d pages, not all numbered", pages)
	}
	if bin, err := exec.LookPath("qpdf"); err == nil {
		file := filepath.Join(t.TempDir(), "r.pdf")
		os.WriteFile(file, pdf, 0o600)
		if out, err := exec.Command(bin, "--check", file).CombinedOutput(); err != nil {
			t.Errorf("qpdf: %v\n%s", err, out)
		}
	}
	var f struct {
		Format    string
		WrittenAt string
		Report    struct {
			Problems []opsProblem
			Clusters []opsCluster
		}
		Timeline []opsMoment
	}
	js := get("json")
	if err := json.Unmarshal(js, &f); err != nil {
		t.Fatal(err)
	}
	if f.Format != opsReportFormat || f.WrittenAt != "2026-12-23T10:00:00Z" || len(f.Report.Problems) != 2 || len(f.Timeline) != 502 || f.Report.Problems[0].Since == 0 {
		t.Errorf("json: %s %s, %d problems, %d moments", f.Format, f.WrittenAt, len(f.Report.Problems), len(f.Timeline))
	}
	if regexp.MustCompile(`"(problems|findings|databases|settings|asks|timeline|messages|certificates|clusters|tiles|folds|nodes|missing)": null`).Match(js) {
		t.Error("a list is null")
	}
	for what, s := range map[string]string{"md": md, "pdf": flat, "json": string(js)} {
		if strings.Contains(s, opsAwayPass) {
			t.Errorf("%s holds the password", what)
		}
	}
}

func TestOpsAwayMask(t *testing.T) {
	for in, want := range map[string]string{
		"--from-literal=AWS_ACCESS_KEY_ID=… --from-literal=AWS_SECRET_ACCESS_KEY=…": "--from-literal=AWS_ACCESS_KEY_ID=… --from-literal=AWS_SECRET_ACCESS_KEY=…",
		"password=…" + opsAwayPass:                                "password=***",
		"kubectl get secret a -o jsonpath='{.data}' | jq -c keys": "kubectl get secret a -o jsonpath='{.data}' | jq -c keys",
	} {
		if got := opsOutText(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestOpsAwayPDFLayout(t *testing.T) {
	d := &opsOutDoc{Title: "Größe (1) \\ ünïcode → ok"}
	d.head(1, d.Title)
	d.para(opsT(strings.Repeat("word ", 400)), opsBold("bold"), opsCode(strings.Repeat("x", 300)))
	d.item("-", opsT("one"))
	d.code("sh", strings.Repeat("a very long command ", 30)+"\n\nlast")
	d.add(opsOutBlock{Kind: opsOutBlockCode, Lines: []opsLine{{N: 2339, Text: "  terminated:"}, {N: 2340, Text: "    reason: OOMKilled", Mark: "OOMKilled"}}})
	var rows [][]string
	for i := range 90 {
		rows = append(rows, []string{fmt.Sprint(i), strings.Repeat("some text of a cell ", i%7), "x"})
	}
	rows = append(rows, []string{"long", strings.Repeat("a cell longer than a page ", 900), ""})
	d.table([]string{"N", "Text", "Third"}, rows)
	d.head(2, "End")
	b := d.PDF()
	s := opsPDFRead(t, b)
	opsAwayHas(t, "pdf", strings.Join(strings.Fields(s), " "), "2340", "reason: OOMKilled", "End", "-> ok")
	if n := strings.Count(s, "Third"); n < 5 {
		t.Errorf("the head of the table is on %d pages", n)
	}
	for _, w := range opsPDFColumns([]string{"a", "b", "c"}, [][]string{{"x", strings.Repeat("y ", 900), strings.Repeat("z ", 60)}}, 8, 3, 500) {
		if w < 8 {
			t.Errorf("a column of %.1f", w)
		}
	}
	if got := opsPDFWrap([]opsOutRun{{T: ""}}, 9, 100); len(got) != 1 {
		t.Errorf("an empty cell has %d lines", len(got))
	}
}

func TestOpsAwayCompareDoc(t *testing.T) {
	x := &opsComparison{A: opsCompareSide{Name: "first", At: 1798009382140}, B: opsCompareSide{Name: "second", At: 1798019382140}, Line: "3 hours apart", Plain: "One setting changed.",
		New: []opsCompareProblem{{Severity: "critical", Title: "Killed for memory", Unsure: true}}, Gone: []opsCompareProblem{{Severity: "warning", Title: "TLS"}},
		Rows:   []opsDiffRow{{Obj: opsRef{Kind: "ConfigMap", NS: "pxc", Name: "cluster1-pxc"}, Field: "innodb_buffer_pool_size", A: "1G", B: "3G", At: 1798010000000, First: true}},
		Config: []opsConfigDiff{{Title: "ConfigMap cluster1-pxc", Lines: []k8sDiffLine{{Op: "fold", N: 12}, {Op: " ", Text: "[mysqld]"}, {Op: "-", Text: "root_password=" + opsAwayPass}, {Op: "+", Text: "innodb_buffer_pool_size=3G"}}}},
		Notes:  []string{"no events"}}
	s := opsCompareDoc(x).Markdown()
	opsAwayHas(t, "comparison", s, "## New problems", "not certain", "## Still there\n\nNone.", "## Gone", "| 1G | 3G | First. 2026-12-23", "@@ 12 lines are the same @@", "+ innodb_buffer_pool_size=3G", "- root_password=***", "No events.")
	if strings.Contains(s, opsAwayPass) {
		t.Error("the password is in the difference")
	}
	opsPDFRead(t, opsCompareDoc(x).PDF())
	var b bytes.Buffer
	opsCLICompared(&b, x)
	opsAwayHas(t, "text", b.String(), "New: 1 problem", "Still there: 0 problems", "innodb_buffer_pool_size", "first")
}

// ---------------------------------------------------------------- evidence

func opsAwayApp(t *testing.T) (*App, User, int64) {
	t.Helper()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "dbcanvas.db"))
	a := newTestApp(t)
	u, err := a.store.CreateUser("ana")
	if err != nil {
		t.Fatal(err)
	}
	file, err := filepath.Abs("testdata/cluster-dump-pxc.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(t.TempDir(), "cluster-dump.tar.gz")
	data, _ := os.ReadFile(file)
	os.WriteFile(copied, data, 0o600)
	id, err := a.store.InsertK8sDump(k8sDump{Cluster: "k3d-00", Operator: "pxc", CapturedAt: opsFixture(t, "cluster-dump-pxc.tar.gz").At.UTC().Format(time.RFC3339), Path: copied, SizeBytes: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	c, err := a.opsCaseOf(id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { opsForget(c.Src) })
	opsAwayFill(c)
	return a, u, id
}

func TestOpsAwayEvidence(t *testing.T) {
	a, u, id := opsAwayApp(t)
	c, _ := a.opsCaseOf(id)
	at := c.At.UnixMilli()
	sent, code, err := a.opsSendCase(u, c, opsCaseReq{Problem: "oom-k3d-00-pxc-0", Note: "look here"})
	if err != nil {
		t.Fatal(code, err)
	}
	if len(sent.Added) != 1 || !strings.Contains(sent.Title, "killed for memory") || !strings.Contains(sent.Links[0], "#diagnose/k8s-dump?src=dump:") || !strings.Contains(sent.Links[0], "&problem=oom-k3d-00-pxc-0") {
		t.Errorf("%+v", sent)
	}
	for _, req := range []opsCaseReq{{CaseID: sent.CaseID, At: at - 3600_000}, {CaseID: sent.CaseID}} {
		if got, _, err := a.opsSendCase(u, c, req); err != nil || len(got.Added) != 1 {
			t.Fatalf("%+v: %+v %v", req, got, err)
		}
	}
	k, err := a.store.CaseGet(u.ID, sent.CaseID)
	if err != nil {
		t.Fatal(err)
	}
	if len(k.Items) != 3 {
		t.Fatalf("%d items", len(k.Items))
	}
	for _, it := range k.Items {
		if it.Medium != medOpSummary || it.Link == nil || it.Link.Kind != "opsummary" || !it.Clock.Fixed {
			t.Errorf("%s: %s %+v %+v", it.Name, it.Medium, it.Link, it.Clock)
		}
		b := caseItemBytes(k.ID, it)
		if len(b) == 0 || bytes.Contains(b, []byte(opsAwayPass)) {
			t.Errorf("%s is empty or holds the password", it.Name)
		}
	}
	out := caseRead(&k)
	var problem, killed, moment, taken bool
	for _, r := range out.Readings {
		switch {
		case r.Kind == "finding" && strings.Contains(r.Title, "killed for memory") && r.Level == vsCrit && r.At == (at-3600_000)/1000 && r.Advice != "":
			problem = true
		case strings.Contains(r.Title, "OOMKilled"):
			killed = true
		case strings.Contains(r.Title, "Back-off"):
			moment = r.Confidence == "inferred"
		case r.Title == "The cluster was captured":
			taken = r.At == at/1000
		}
	}
	if !problem || !killed || !moment || !taken || len(out.NotRead) > 0 {
		t.Errorf("problem %v, killed %v, moment %v, taken %v, not read %v", problem, killed, moment, taken, out.NotRead)
	}
	if _, code, err := a.opsSendCase(u, c, opsCaseReq{At: 1000}); err == nil || code != http.StatusNotFound {
		t.Error("a moment with no record was sent")
	}
	if _, code, _ := a.opsSendCase(u, c, opsCaseReq{Problem: "x", At: 5}); code != http.StatusBadRequest {
		t.Error("a problem and a moment")
	}
}

func TestOpsAwayRoutes(t *testing.T) {
	a, u, id := opsAwayApp(t)
	mux := http.NewServeMux()
	a.registerRoutes(mux)
	get := func(method, p, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, withPrincipal(httptest.NewRequest(method, "/api/opsummary/"+p, strings.NewReader(body)), principal{User: u}))
		return w
	}
	src := fmt.Sprintf("src=dump:%d", id)
	if w := get("GET", "note?"+src, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "killed for memory") {
		t.Errorf("note: %d %.300s", w.Code, w.Body)
	}
	for format, typ := range opsReportTypes {
		w := get("GET", "report?"+src+"&format="+format, "")
		if w.Code != 200 || w.Header().Get("Content-Type") != typ || !strings.HasSuffix(w.Header().Get("Content-Disposition"), "."+format+`"`) || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
			t.Errorf("%s: %d %v", format, w.Code, w.Header())
		}
	}
	for p, want := range map[string]int{"report?format=doc&" + src: 400, "report?with=dump:999&" + src: 404, "report?with=dump:" + fmt.Sprint(id) + "&" + src: 400, "note?problem=no&" + src: 404, "note?src=dump:99": 404} {
		if w := get("GET", p, ""); w.Code != want {
			t.Errorf("%s: %d, not %d: %s", p, w.Code, want, w.Body)
		}
	}
	if w := get("POST", "case", fmt.Sprintf(`{"src":"dump:%d","problem":"tls"}`, id)); w.Code != 201 || !strings.Contains(w.Body.String(), `"skipped":[]`) {
		t.Errorf("case: %d %s", w.Code, w.Body)
	}
}

// Every address of Operator Summary stands in the reference.
func TestOpsRoutesDocumented(t *testing.T) {
	b, err := os.ReadFile("../docs/API_REFERENCE.md")
	if err != nil {
		t.Skip("the docs are not here")
	}
	for _, rt := range apiRoutes() {
		if strings.HasPrefix(rt.Path, "/api/opsummary/") && !strings.Contains(string(b), rt.Path) {
			t.Errorf("%s %s is not in docs/API_REFERENCE.md", rt.Method, rt.Path)
		}
	}
}

// ---------------------------------------------------------------- the command line

func TestOpsAwayCLIFile(t *testing.T) {
	t.Setenv("DBCANVAS_DATA", filepath.Join(t.TempDir(), "never")) // no service is started for a file
	t.Setenv("TMPDIR", t.TempDir())
	const file = "testdata/cluster-dump-pxc.tar.gz"
	run := func(want int, args ...string) string {
		t.Helper()
		out, errs, code := dexCLIRun(t, "", cliOpSummary, args...)
		if code != want {
			t.Errorf("%v: exit %d, not %d: %s", args, code, want, errs)
		}
		return out + errs
	}
	opsAwayHas(t, "read", run(0, "read", file), "k3d-00", "Captured ")
	var r opsReport
	if err := json.Unmarshal([]byte(run(0, "read", file, "--json")), &r); err != nil || len(r.Clusters) == 0 {
		t.Errorf("read --json: %v", err)
	}
	opsAwayHas(t, "read --md", run(0, "read", file, "--md", "--cluster", "k3d-00"), "## What the capture of default/k3d-00 says", "Written by DBCanvas")
	run(1, "read", file, "--cluster", "nope")
	run(1, "read", "testdata/no-such-file.tar.gz")
	run(1, "read", "testdata")
	run(1, "read", "opsaway_test.go")
	run(1, "read", file, "--fail-on", "sometimes")
	run(0, "ask", file)
	run(0, "copy", file)
	opsAwayHas(t, "script", run(0, "still", file, "--script"), "#!/bin/")
	run(1, "still", file)
	opsAwayHas(t, "a file", run(0, "file", file, "default/pods.yaml:5", "--around", "1"), ">      5  ")
	opsAwayHas(t, "files", run(0, "file", file), "default/pods.yaml")
	opsAwayHas(t, "a folder", run(0, "file", file, "default"), "default/pods.yaml")
	run(1, "file", file, "default/pods.yaml:99999999")
	run(1, "file", file, "nothing.yaml")
	run(1, "compare", file, file)
	opsAwayHas(t, "compare", run(0, "compare", file, "testdata/cluster-dump.tar.gz"), "Before: ", "After: ")
	dir := t.TempDir()
	for _, f := range []string{"r.pdf", "r.md", "r.json"} {
		run(0, "report", file, "-o", filepath.Join(dir, f))
	}
	b, _ := os.ReadFile(filepath.Join(dir, "r.pdf"))
	opsPDFRead(t, b)
	run(0, "report", file, "testdata/cluster-dump.tar.gz", "--format", "json")
	run(1, "report", file, "--format", "pdf")
	if l, _ := filepath.Glob(filepath.Join(os.TempDir(), "dbcanvas-opsummary-*")); len(l) > 0 {
		t.Errorf("left behind: %v", l)
	}
	if _, err := os.Stat("testdata/opened"); err == nil {
		t.Error("something was written beside the archive")
	}
}

func TestOpsAwayCLIText(t *testing.T) {
	c, p := opsAwayCase(t)
	r := (*App)(nil).opsReport(c, "all")
	var b bytes.Buffer
	opsCLIReport(&b, r, "f.tar.gz")
	opsAwayHas(t, "text", b.String(), "1. CRITICAL k3d-00-pxc-0 is killed for memory", "cause  The image is what the resource names [default/pods.yaml:", "do     Raise the limit", "kubectl -n default patch pxc", "warning: A finding on its own", "1 note that no problem", "opsummary ask f.tar.gz")
	opsCLIOne(&b, r, p, "", true)
	opsAwayHas(t, "one", b.String(), "What else would look like this:", "What would settle it:", ">  ")
	if strings.Contains(b.String(), opsAwayPass) {
		t.Error("the text holds the password")
	}
	for in, want := range map[string]string{"1": p.ID, "2": "tls", "tls": "tls", "3": ""} {
		if got, err := opsCLIProblem(r, in); (err != nil) != (want == "") || got != nil && got.ID != want {
			t.Errorf("problem %s: %v %v", in, got, err)
		}
	}
	two := []opsCluster{{ID: "a/X/c1", Label: "a/c1", Obj: &opsRef{Name: "c1"}}, {ID: "b/X/c1", Label: "b/c1", Obj: &opsRef{Name: "c1"}}}
	for in, want := range map[string]string{"": "all", "a/c1": "a/X/c1", "b/X/c1": "b/X/c1", "c1": "", "zz": ""} {
		if got, err := opsCLIPick(two, in); got != want || (err != nil) != (want == "") {
			t.Errorf("--cluster %q: %q %v", in, got, err)
		}
	}
}

func opsAwayService(t *testing.T) int64 {
	t.Helper()
	a, _, id := opsAwayApp(t)
	dir := t.TempDir()
	t.Setenv("DBCANVAS_DATA", dir)
	poll := opsCLIPoll
	opsCLIPoll = 5 * time.Millisecond
	t.Cleanup(func() { opsCLIPoll = poll })
	mux := http.NewServeMux()
	a.registerRoutes(mux)
	polls := 0
	srv := httptest.NewUnstartedServer(a.ctlSocketHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.Method + " " + r.URL.Path; p {
		case "POST /api/system/docker/check":
			writeJSON(w, 200, dockerHealth{Up: true})
		case "GET /api/k8sstates/clusters":
			io.WriteString(w, `{"clusters":[{"src":"kc:4","name":"prod"}]}`)
		case "GET /api/opsummary/capture/options":
			fmt.Fprintf(w, `{"commands":[{"version":"3.7","line":"pt-k8s-debug-collector --resource %s","after":["it adds Services"]}]}`, r.URL.Query().Get("resource"))
		case "POST /api/opsummary/capture":
			b, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(b), `"src":"kc:4"`) || !strings.Contains(string(b), `"namespaces":["db"]`) {
				t.Errorf("asked for %s", b)
			}
			io.WriteString(w, `{"job":"kc:4","label":"prod"}`)
		case "GET /api/opsummary/capture":
			if polls++; polls < 3 {
				io.WriteString(w, `{"status":"running","message":"Collecting"}`)
				return
			}
			io.WriteString(w, `{"status":"done","message":"ready","dump":12,"warnings":["no Services"]}`)
		case "POST /api/opsummary/still":
			io.WriteString(w, `{"label":"prod","checkedAt":1798009382140,"notes":[],"rows":[{"title":"TLS","severity":"warning","answer":"still","say":"Not renewed: 12 days left."},{"title":"OOM","severity":"critical","answer":"fixed","say":"Good."}]}`)
		case "GET /api/opsummary/copy":
			io.WriteString(w, `{"ok":true,"says":"A copy of k3d-00.","changes":[{"what":"Storage class","was":"gp3","now":"local-path","why":"K3D has only that."}],"file":"kind: Stack\n"}`)
		case "GET /api/opsummary/ask":
			io.WriteString(w, `{"asks":[],"text":"Hello,\n"}`)
		default:
			mux.ServeHTTP(w, r)
		}
	})))
	l, err := listenCtlSocket(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.CloseClientConnections)
	return id
}

func TestOpsAwayCLIKept(t *testing.T) {
	id := fmt.Sprint(opsAwayService(t))
	run := func(want int, args ...string) (string, string) {
		t.Helper()
		out, errs, code := dexCLIRun(t, "", cliOpSummary, args...)
		if code != want {
			t.Errorf("%v: exit %d, not %d: %s", args, code, want, errs)
		}
		return out, errs
	}
	out, _ := run(0, "list")
	opsAwayHas(t, "list", out, "ID", "k3d-00", "pxc")
	out, _ = run(0, "read", id)
	opsAwayHas(t, "read", out, "1. CRITICAL", "killed for memory")
	run(3, "read", "dump:"+id, "--fail-on", "critical", "--json")
	run(0, "read", id, "--problem", "tls", "--fail-on", "critical")
	run(3, "read", id, "--problem", "tls", "--fail-on", "warning")
	out, _ = run(0, "read", id, "--md", "--problem", "1")
	opsAwayHas(t, "note", out, "## k3d-00-pxc-0 is killed")
	run(1, "read", "99999")
	out, _ = run(0, "report", id)
	opsAwayHas(t, "report", out, "## Timeline")
	out, _ = run(0, "file", id, "default/pods.yaml:5")
	opsAwayHas(t, "file", out, ">      5")
	out, _ = run(0, "compare", id, "testdata/cluster-dump.tar.gz")
	opsAwayHas(t, "a kept one and a file", out, "Before: ")
	out, _ = run(0, "ask", id)
	opsAwayHas(t, "ask", out, "Hello,")
	out, errs := run(0, "copy", id)
	if out != "kind: Stack\n" {
		t.Errorf("copy prints %q", out)
	}
	opsAwayHas(t, "copy", errs, "Storage class: gp3 -> local-path. K3D has only that.")
	out, _ = run(0, "still", id, "prod", "--fail-on", "critical")
	opsAwayHas(t, "still", out, "still true", "fixed", "12 days left")
	run(3, "still", id, "--fail-on", "warning")
	run(1, "still", id, "prod", "--script")
	out, errs = run(0, "capture", "prod", "-n", "db", "--no-summaries")
	opsAwayHas(t, "capture", out+errs, "Kept as capture 12", "Collecting", "no Services")
	out, _ = run(0, "capture", "kc:4", "--command", "--resource", "pxc")
	opsAwayHas(t, "command", out, "--resource pxc", "# then it adds Services")
}

// ---------------------------------------------------------------- no secret leaves

// opsAwaySecrets are the words the mask took out of an archive's files: what must be in no output. A word
// that also stands somewhere unmasked, such as a user's name, is none.
func opsAwaySecrets(c *opsCase) (out []string) {
	hidden, shown := map[string]bool{}, map[string]bool{}
	word := func(r rune) bool { return strings.ContainsRune(" \t\"',;:=()[]{}<>@", r) }
	for name, data := range c.Files {
		raw := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		for i, l := range c.Lines(name) {
			for _, w := range strings.FieldsFunc(l, word) {
				shown[w] = true
			}
			// What "make it happen" notes in a copy names Secrets behind the word secrets, and holds no value.
			if i < len(raw) && strings.Contains(l, k8sMasked) && !strings.Contains(raw[i], `: '{"at":`) && !strings.Contains(raw[i], "dbcanvas-make") {
				for _, w := range strings.FieldsFunc(raw[i], word) {
					if len(w) >= 8 && strings.Trim(w, "*") != "" { // mysqld writes ******** itself
						hidden[w] = true
					}
				}
			}
		}
	}
	for w := range hidden {
		if !shown[w] {
			out = append(out, w)
		}
	}
	return out
}

// opsAwayAll is everything that leaves for a capture, by name.
func opsAwayAll(t *testing.T, c *opsCase) map[string]string {
	t.Helper()
	out := map[string]string{}
	a := (*App)(nil)
	for _, format := range []string{"md", "pdf", "json"} {
		f := &opsReportFile{}
		b, err := a.opsReportFileOf(c, "all", f.moments(format)).render(format, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if out["report "+format] = string(b); format == "pdf" {
			out["report pdf"] = opsPDFRead(t, b)
		}
	}
	d, _ := a.opsNoteFor(c, "all", "")
	out["note"] = d.Markdown()
	probs := a.opsProblemsFor(c, "all")
	for i, p := range probs {
		if d, ok := a.opsNoteFor(c, "all", p.ID); ok {
			out["note of "+p.ID] = d.Markdown()
		}
		if ev, err := a.opsEvidenceOf(c, "all", p.ID, 0); err == nil && i < 5 {
			up, _ := opsEvidenceUpload(ev, "all")
			out["evidence of "+p.ID] = string(up.Data) + fmt.Sprint(*up.Facts, *up.Link)
		}
	}
	ev, err := a.opsEvidenceOf(c, "all", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	up, _ := opsEvidenceUpload(ev, "all")
	out["evidence"] = string(up.Data) + fmt.Sprint(*up.Facts, *up.Link)
	var b bytes.Buffer
	r := a.opsReport(c, "all")
	opsCLIReport(&b, r, "x")
	for _, p := range r.Problems {
		opsCLIOne(&b, r, p, "", true)
	}
	out["command line"] = b.String()
	out["request"] = opsOutText(opsAskText(c, opsAsksFor(c, probs, "all")))
	out["copy"] = opsCopyOf(c, c.Clusters()[0].ID, nil, opsMachine{}).File
	script, _ := opsStillScriptOf(c, probs)
	out["script"] = script
	return out
}

// opsAwayArchives are every real capture there is: the fixtures, and those in the folder OPS_LAB.
func opsAwayArchives() []string {
	l, _ := filepath.Glob("testdata/cluster-dump*.tar.gz")
	if dir := os.Getenv("OPS_LAB"); dir != "" {
		lab, _ := filepath.Glob(filepath.Join(dir, "*.tar.gz"))
		l = append(l, lab...)
	}
	return l
}

func TestOpsAwayNoSecretLeaves(t *testing.T) {
	n := 0
	for _, file := range opsAwayArchives() {
		c, done, err := opsCLIOpen(file, filepath.Base(file), "")
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		secrets := opsAwaySecrets(c)
		n += len(secrets)
		all := opsAwayAll(t, c)
		for what, s := range all {
			for _, w := range secrets {
				if strings.Contains(s, w) {
					t.Errorf("%s: the %s holds something the mask took out (%d letters, beginning with %.3s)", filepath.Base(file), what, len(w), w)
				}
			}
			if strings.Contains(s, "PRIVATE KEY-----\n") {
				t.Errorf("%s: the %s holds a private key", filepath.Base(file), what)
			}
		}
		t.Logf("%s: %d masked words, %d outputs, note of %d bytes", filepath.Base(file), len(secrets), len(all), len(all["note"]))
		done()
	}
	if n == 0 {
		t.Error("nothing was masked anywhere, so this test proves nothing")
	}
}

// The same with a password put where one can stand, in every kind of file.
func TestOpsAwayPlantedSecret(t *testing.T) {
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	f := opFiles{}
	for name, data := range c.Files {
		s := string(data)
		switch {
		case strings.HasSuffix(name, ".log"), strings.HasSuffix(name, "logs.txt"):
			s += "\n2026-07-01T10:00:00.000Z\tERROR\tReconciler error\t{\"error\": \"dial mysql://root:" + opsAwayPass + "@db:3306: password=" + opsAwayPass + "\"}\n" +
				"2026-07-01T10:00:00.000000Z 0 [ERROR] [MY-000000] [Server] ALTER USER 'root'@'%' IDENTIFIED BY '" + opsAwayPass + "'\n"
		case strings.HasSuffix(name, "configmaps.yaml"):
			s = strings.Replace(s, "\n  data:\n", "\n  data:\n    planted.cnf: |\n      [client]\n      password="+opsAwayPass+"\n", 1)
		}
		f[name] = []byte(s)
	}
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for name, data := range f {
		tw.WriteHeader(&tar.Header{Name: "cluster-dump/" + name, Mode: 0o600, Size: int64(len(data))})
		tw.Write(data)
	}
	tw.Close()
	zw.Close()
	file := filepath.Join(t.TempDir(), "planted.tar.gz")
	os.WriteFile(file, b.Bytes(), 0o600)
	c, done, err := opsCLIOpen(file, "planted", "")
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	opsAwayFill(c)
	for what, s := range opsAwayAll(t, c) {
		if strings.Contains(s, opsAwayPass) {
			i := strings.Index(s, opsAwayPass)
			t.Errorf("the %s holds the password: …%.200s", what, s[max(0, i-100):])
		}
	}
	out, _, _ := dexCLIRun(t, "", cliOpSummary, "file", file, "default/configmaps.yaml")
	if strings.Contains(out, opsAwayPass) {
		t.Error("opsummary file prints the password")
	}
}
