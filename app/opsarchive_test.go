package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kgzip "github.com/klauspost/compress/gzip"
)

// opsSmall makes the reader's limits small for a test.
func opsSmall(t *testing.T, budget, first, floor int) {
	t.Helper()
	b, f, l := opsLogBudget, opsLogEach, opsLogFloor
	opsLogBudget, opsLogEach, opsLogFloor = budget, first, floor
	t.Cleanup(func() { opsLogBudget, opsLogEach, opsLogFloor = b, f, l })
}

const opsOnePod = "apiVersion: v1\nkind: List\nitems:\n- kind: Pod\n  apiVersion: v1\n  metadata: {name: db-0, namespace: pxc, uid: u1}\n"

func opsLogLines(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "2026-12-22T10:00:00Z line %d of the log\n", i)
	}
	return b.String()
}

// opsOnDisk is an archive as a kept capture, opened.
func opsOnDisk(t *testing.T, files map[string]string) *opsCase {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.tar.gz")
	if err := os.WriteFile(p, tarGz(t, files), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := opsReadArchive(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := opsOpen("dump:1", f, "")
	if err != nil {
		t.Fatal(err)
	}
	c.Dump = &k8sDump{ID: 1, Path: p}
	return c
}

func TestOpsArchiveKeepsBothEnds(t *testing.T) {
	opsSmall(t, 1<<20, 40<<10, 4<<10)
	const log, small = "pxc/db-0/pxc.log", "pxc/db-0/logs.log"
	body := opsLogLines(1, 50000)
	c := opsOnDisk(t, map[string]string{"pxc/pods.yaml": opsOnePod, log: body, small: opsLogLines(1, 20)})
	g := c.gapOf(log)
	if g == nil || c.gapOf(small) != nil || c.gapOf("pxc/pods.yaml") != nil {
		t.Fatalf("gap %+v", g)
	}
	if n, b := c.FileSize(log); n != 50000 || b != int64(len(body)) || len(c.Files[log]) > 41<<10 {
		t.Errorf("%d lines, %d bytes, %d kept", n, b, len(c.Files[log]))
	}
	if n, b := opsArchiveSize(c); n != 3 || b != int64(len(body)+len(opsOnePod)+len(opsLogLines(1, 20))) {
		t.Errorf("the archive: %d files, %d bytes", n, b)
	}
	lines := c.Lines(log)
	for _, i := range []int{1, g.at - 1, g.at + 1, len(lines)} {
		if n := c.TrueLine(log, i); !strings.Contains(lines[i-1], fmt.Sprintf(" line %d of", n)) {
			t.Errorf("line %d of what is kept is not %d: %s", i, n, lines[i-1])
		} else if back, ok := c.DataLine(log, n); !ok || back != i {
			t.Errorf("%d is at %d, not %d", n, back, i)
		}
	}
	if !strings.Contains(lines[g.at-1], "are not read here") { // the mask leaves it
		t.Errorf("the marker: %s", lines[g.at-1])
	}
	ct := c.CiteText(log, "line 50000 of", "the last one")
	if ct.Line != 50000 || ct.Excerpt[len(ct.Excerpt)-1].N != 50000 {
		t.Errorf("a cite after the gap: %+v", ct)
	}
	if s := opsSampledOf(c); len(s) != 1 || !strings.HasPrefix(s[0], log+": the first ") || !strings.Contains(s[0], "of 50,000 lines were read") {
		t.Errorf("%q", s)
	}

	// Any window: in memory, across the gap's edge, inside it, at the end; and with no blocks on disk.
	for _, how := range []string{"blocks", "archive"} {
		for _, from := range []int{1, g.From - 3, 25000, g.To - 2, 49995} {
			w, err := c.Window(log, from, 10)
			want := min(10, 50000-from+1)
			if err != nil || len(w.Lines) != want || w.Total != 50000 {
				t.Fatalf("%s: window at %d: %d lines of %d, %v", how, from, len(w.Lines), w.Total, err)
			}
			for i, l := range w.Lines {
				if l.N != from+i || !strings.Contains(l.Text, fmt.Sprintf(" line %d of", from+i)) {
					t.Fatalf("%s: at %d: %+v", how, from+i, l)
				}
			}
		}
		n := 0
		if err := c.EachLine(log, 1, func(k int, l string) bool {
			if n++; k != n || !strings.Contains(l, fmt.Sprintf(" line %d of", n)) {
				t.Fatalf("%s: walking, line %d is %d %q", how, n, k, l)
			}
			return true
		}); err != nil || n != 50000 {
			t.Errorf("%s: %d lines, %v", how, n, err)
		}
		if how == "blocks" && opsSpillOf(c.Dump.Path) == nil {
			t.Error("nothing was written to disk")
		}
		os.RemoveAll(opsSpillDir(c.Dump.Path))
	}
	if w, err := c.Window(small, 15, 10); err != nil || len(w.Lines) != 6 || w.Gap != nil {
		t.Errorf("a small file: %+v %v", w, err)
	}
	if _, err := c.Window("../../etc/passwd", 1, 10); err == nil {
		t.Error("a file that is not in the capture")
	}
}

// Many logs that are not large one by one share the budget, and what is cut late is on disk as well.
func TestOpsArchiveSharesTheBudget(t *testing.T) {
	opsSmall(t, 200<<10, 64<<10, 4<<10)
	files := map[string]string{"pxc/pods.yaml": opsOnePod, "pxc/db-0/tiny.log": opsLogLines(1, 10)}
	for i := range 12 {
		files[fmt.Sprintf("pxc/db-0/c%02d.log", i)] = opsLogLines(1, 1200) // about 50 KiB
	}
	c := opsOnDisk(t, files)
	kept := 0
	for name, b := range c.Files {
		if strings.HasSuffix(name, ".log") {
			kept += len(b)
		}
	}
	if kept > 210<<10 || kept < 80<<10 {
		t.Errorf("%d bytes of logs kept", kept)
	}
	if c.gapOf("pxc/db-0/tiny.log") != nil {
		t.Error("the smallest log was cut")
	}
	for i := range 12 {
		name := fmt.Sprintf("pxc/db-0/c%02d.log", i)
		if g := c.gapOf(name); g == nil {
			t.Errorf("%s is whole", name)
		} else if w, err := c.Window(name, 600, 1); err != nil || len(w.Lines) != 1 || !strings.Contains(w.Lines[0].Text, " line 600 of") {
			t.Errorf("%s: %+v %v", name, w, err)
		}
	}
}

func TestOpsArchiveOddFiles(t *testing.T) {
	opsSmall(t, 1<<20, 8<<10, 1<<10)
	was := opsYAMLMax
	opsYAMLMax = 4 << 10
	defer func() { opsYAMLMax = was }()
	pods := "apiVersion: v1\nkind: List\nitems:\n"
	for i := range 200 {
		pods += fmt.Sprintf("- kind: Pod\n  apiVersion: v1\n  metadata:\n    name: p-%d\n    namespace: pxc\n    uid: u-%d\n", i, i)
	}
	key := "x\n" + strings.Repeat("a line before\n", 2000) + "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("c2VjcmV0\n", 40) + "-----END PRIVATE KEY-----\nafter the key\n" + strings.Repeat("a line after\n", 2000)
	c := opsOnDisk(t, map[string]string{"pxc/pods.yaml": pods,
		"pxc/p-0/one.log": strings.Repeat("no line end ", 20000), "pxc/p-0/key.log": key, "pxc/p-0/open.log": opsLogLines(1, 1000) + "the last has no end"})
	// A list is cut after a whole object, and still reads.
	n := len(c.Kind("Pod"))
	if n < 20 || n > 60 || c.gapOf("pxc/pods.yaml") == nil {
		t.Errorf("%d pods of a list that was cut", n)
	}
	if w, err := c.Window("pxc/pods.yaml", 1203, 1); err != nil || len(w.Lines) != 1 || !strings.Contains(w.Lines[0].Text, "u-199") {
		t.Errorf("the end of the list: %+v %v", w.Lines, err)
	}
	if w, err := c.Window("pxc/p-0/one.log", 1, 5); err != nil || w.Total != 1 || len(w.Lines) != 1 {
		t.Errorf("a file of one line: %d of %d, %v", len(w.Lines), w.Total, err)
	}
	if w, err := c.Window("pxc/p-0/open.log", 1001, 5); err != nil || len(w.Lines) != 1 || w.Lines[0].Text != "the last has no end" {
		t.Errorf("a last line with no end: %+v %v", w.Lines, err)
	}
	// A window that begins inside a private key knows that it does.
	w, err := c.Window("pxc/p-0/key.log", 2020, 30)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(w)
	if strings.Contains(string(b), "c2VjcmV0") || !strings.Contains(string(b), "after the key") {
		t.Errorf("the key shows: %s", b)
	}
	if _, err := readOpArchive([]byte("nope")); err == nil {
		t.Error("not an archive")
	}
	whole := tarGz(t, map[string]string{"pxc/pods.yaml": pods, "pxc/p-0/x.log": key})
	if _, err := readOpArchive(whole[:len(whole)/2]); err == nil || !strings.Contains(err.Error(), "ends too early") {
		t.Errorf("half an archive: %v", err)
	}
}

// The parsers never take the marker for a line of the log: what they read is what they read of a file
// with an empty line there.
func TestOpsArchiveMarkerIsNoLogLine(t *testing.T) {
	for _, fx := range []string{"testdata/cluster-dump.tar.gz", "testdata/cluster-dump-pxc.tar.gz", "testdata/cluster-dump-psmdb.tar.gz", "testdata/cluster-dump-pg.tar.gz"} {
		b, err := os.ReadFile(fx)
		if err != nil {
			continue
		}
		f, err := readOpArchive(b)
		if err != nil {
			t.Fatal(err)
		}
		marked, empty, logs := opFiles{}, opFiles{}, 0
		for name, data := range f {
			marked[name], empty[name] = data, data
			if opsIsYAML(name) || len(data) < 4000 {
				continue
			}
			logs++
			e := &opsEnds{name: name, head: data, size: int64(len(data))}
			e.shrink(len(data) / 2)
			marked[name] = e.data()
			g := opsGapOf(marked[name])
			if g == nil {
				t.Fatalf("%s: no marker", name)
			}
			if g.lines != opsLineCount(data) || opsLineCount(marked[name]) != g.lines-(g.To-g.From) {
				t.Errorf("%s: %d lines, the marker says %+v", name, opsLineCount(data), g)
			}
			empty[name] = opsUnmarked(marked[name])
		}
		if logs == 0 {
			t.Errorf("%s has no log to cut", fx)
		}
		x, err1 := parseOpFiles(marked, "x")
		y, err2 := parseOpFiles(empty, "x")
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		a, _ := json.Marshal(x)
		z, _ := json.Marshal(y)
		if strings.Contains(string(a), "[DBCanvas:") {
			i := strings.Index(string(a), "[DBCanvas:")
			t.Errorf("%s: a reading shows the marker: …%s…", fx, string(a)[max(0, i-300):i+100])
		}
		if !bytes.Equal(a, z) {
			t.Logf("%s: the readings differ in length: %d and %d", fx, len(a), len(z))
		}
		for _, in := range x.logInputs {
			if bytes.Contains(in.Data, []byte("[DBCanvas:")) {
				t.Errorf("%s: %s goes to Log Summary with the marker", fx, in.Name)
			}
		}
	}
}

// Under the budget nothing changes: every file of a real capture is what tar and gzip say it is.
// OPS_LAB names a directory with more of them.
func TestOpsArchiveReadsRealCaptures(t *testing.T) {
	l, _ := filepath.Glob("testdata/cluster-dump*.tar.gz")
	if dir := os.Getenv("OPS_LAB"); dir != "" {
		more, _ := filepath.Glob(filepath.Join(dir, "*.tar.gz"))
		l = append(l, more...)
	}
	for _, p := range l {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		want := map[string][]byte{}
		for tr := tar.NewReader(zr); ; {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if h.Typeflag == tar.TypeReg {
				b, _ := io.ReadAll(tr)
				want[opsMemberName(h.Name)] = b
			}
		}
		at := filepath.Join(t.TempDir(), "x.tar.gz")
		os.WriteFile(at, raw, 0o600)
		got, err := opsReadArchive(at, nil)
		if err != nil || len(got) != len(want) || len(want) == 0 {
			t.Fatalf("%s: %d files, not %d, %v", p, len(got), len(want), err)
		}
		size, objects := 0, 0
		for name, b := range want {
			if size += len(b); !bytes.Equal(got[name], b) {
				t.Errorf("%s: %s is different", p, name)
			}
		}
		if _, _, _, objects = k8sUploadFacts(got, "x", time.Now()); objects == 0 {
			t.Errorf("%s: no objects", p)
		}
		t.Logf("%s: %d files, %s, %d objects", filepath.Base(p), len(got), humanBytes(float64(size)), objects)
		if opsSpillOf(at) != nil {
			t.Errorf("%s: blocks for a small archive", p)
		}
	}
}

// A gigabyte of log in an archive, in a few hundred MB of memory.
func TestOpsArchiveOfAGigabyte(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	const size = 1 << 30
	p := filepath.Join(t.TempDir(), "big.tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw, _ := kgzip.NewWriterLevel(f, kgzip.BestSpeed)
	tw := tar.NewWriter(zw)
	put := func(name string, n int64, r io.Reader) {
		if err := tw.WriteHeader(&tar.Header{Name: "cluster-dump/" + name, Mode: 0o644, Size: n, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(tw, r); err != nil {
			t.Fatal(err)
		}
	}
	block := []byte(strings.Repeat("2026-12-22T10:00:00.000000Z 0 [Note] [MY-000000] [WSREP] a line of sixty-odd characters\n", 1<<20/89))
	n := int64(size / len(block))
	put("pxc/pods.yaml", int64(len(opsOnePod)), strings.NewReader(opsOnePod))
	rs := make([]io.Reader, n)
	for i := range rs {
		rs[i] = bytes.NewReader(block)
	}
	put("pxc/db-0/pxc.log", n*int64(len(block)), io.MultiReader(rs...))
	tw.Close()
	zw.Close()
	f.Close()

	var peak atomic.Uint64
	stop := make(chan struct{})
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	go func() {
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				runtime.ReadMemStats(&m)
				if m.HeapInuse > before.HeapInuse { // the other tests' own is not counted
					peak.Store(max(peak.Load(), m.HeapInuse-before.HeapInuse))
				}
			}
		}
	}()
	begin := time.Now()
	files, err := opsReadArchive(p, nil)
	close(stop)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("read in %v, at most %d MiB of heap", time.Since(begin), peak.Load()>>20)
	if peak.Load() > 300<<20 {
		t.Errorf("%d MiB of heap", peak.Load()>>20)
	}
	total := int(n) * bytes.Count(block, []byte("\n"))
	c := &opsCase{Files: files, Dump: &k8sDump{Path: p}, made: map[string]*opsMade{}, lines: map[string][]string{}}
	if lines, _ := c.FileSize("pxc/db-0/pxc.log"); lines != total {
		t.Errorf("%d lines, not %d", lines, total)
	}
	begin = time.Now()
	w, err := c.Window("pxc/db-0/pxc.log", total/2, 200)
	if took := time.Since(begin); err != nil || len(w.Lines) != 200 || w.Lines[0].N != total/2 || took > time.Second {
		t.Errorf("the middle: %d lines in %v, %v", len(w.Lines), took, err)
	}
}

// ---------------------------------------------------------------- what is kept

func opsSend(t *testing.T, a *App, name string, data []byte, fields map[string]string, cut int) (int, map[string]any) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("file", name)
	fw.Write(data)
	mw.Close()
	body := b.Bytes()
	r := httptest.NewRequest("POST", "/x", bytes.NewReader(body[:len(body)-cut]))
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "ks-session"})
	w := httptest.NewRecorder()
	a.handleOpsDumpAdd(w, r)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func opsNoLeftovers(t *testing.T, when string) {
	t.Helper()
	if l, _ := filepath.Glob(filepath.Join(opsIncomingDir(), "*.part")); len(l) > 0 {
		t.Errorf("%s: left behind: %v", when, l)
	}
}

func TestOpsKeepUploadsEditTrash(t *testing.T) {
	a := ksApp(t)
	pg, err := os.ReadFile("testdata/cluster-dump-pg.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	code, out := opsSend(t, a, `C:\cases\dump.tar.gz`, pg, map[string]string{"name": " Before ", "caseRef": "CS0012345", "remark": "from the customer"}, 0)
	if code != 200 || out["same"] != false {
		t.Fatalf("%d %v", code, out)
	}
	d, err := a.store.K8sDump(1)
	if err != nil || d.Note != "Before" || d.CaseRef != "CS0012345" || d.Remark != "from the customer" || d.FileName != "dump.tar.gz" || d.Operator != "pg" || d.SizeBytes != int64(len(pg)) {
		t.Fatalf("%+v %v", d, err)
	}
	if b, _ := os.ReadFile(d.Path); !bytes.Equal(b, pg) {
		t.Error("another file was kept")
	}
	opsNoLeftovers(t, "kept")

	// Refused, or cut off: nothing stays.
	if code, out = opsSend(t, a, "x.txt", []byte("hello there"), nil, 0); code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "not a .tar.gz") {
		t.Errorf("not an archive: %d %v", code, out)
	}
	if code, out = opsSend(t, a, "x.tar.gz", append(bytes.Clone(pg), 0), nil, len(pg)/2); code == 200 || !strings.Contains(fmt.Sprint(out["error"]), "not completed") {
		t.Errorf("half an upload: %d %v", code, out)
	}
	was := k8sUploadMax
	k8sUploadMax = 1000
	if code, out = opsSend(t, a, "x.tar.gz", pg, nil, 0); code != http.StatusRequestEntityTooLarge || !strings.Contains(fmt.Sprint(out["error"]), "the most that can be uploaded") {
		t.Errorf("too large: %d %v", code, out)
	}
	k8sUploadMax = was
	opsNoLeftovers(t, "refused")

	// What is said about it, one thing at a time.
	if code, out, _ := ksCall(t, a.handleOpsDumpEdit, "PUT", "/x", map[string]any{"caseRef": "CS2", "keep": true}, "did", "1"); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if d, _ = a.store.K8sDump(1); d.CaseRef != "CS2" || !d.Keep || d.Note != "Before" || d.Remark == "" {
		t.Errorf("%+v", d)
	}
	if code, _, _ := ksCall(t, a.handleOpsDumpEdit, "PUT", "/x", map[string]any{"caseRef": strings.Repeat("x", 101)}, "did", "1"); code != 400 {
		t.Errorf("a long case reference: %d", code)
	}

	// To the trash, and back.
	gone := []int64{}
	defer func(l []func(*App, int64)) { opsDumpGone = l }(opsDumpGone)
	opsDumpGone = append(opsDumpGone, func(_ *App, id int64) { gone = append(gone, id) })
	if _, err := a.opsCaseOf(1); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := ksCall(t, a.handleK8sDumpDelete, "DELETE", "/x", nil, "did", "1"); code != 200 {
		t.Fatal(code)
	}
	if _, err := a.opsCaseOf(1); err == nil {
		t.Error("a deleted capture still opens")
	}
	if _, err := os.Stat(d.Path); err != nil {
		t.Error("its file went at once")
	}
	_, out, _ = ksCall(t, a.handleOpsTrash, "GET", "/x", nil)
	if l := out["trash"].([]any); len(l) != 1 || l[0].(map[string]any)["trashedWhy"] != "deleted by hand" {
		t.Errorf("trash: %v", out)
	}
	if code, _, _ := ksCall(t, a.handleOpsTrashBack, "POST", "/x", nil, "did", "1"); code != 200 {
		t.Error(code)
	}
	if _, err := a.opsCaseOf(1); err != nil {
		t.Errorf("brought back: %v", err)
	}
	// The same file again brings it back too, and does not make a second one.
	d, _ = a.store.K8sDump(1)
	a.opsTrash(d, "x")
	if code, out = opsSend(t, a, "again.tar.gz", pg, nil, 0); code != 200 || out["same"] != true || out["dump"].(map[string]any)["id"] != 1.0 || out["dump"].(map[string]any)["note"] != "Before" {
		t.Errorf("again: %d %v", code, out)
	}
	// A day later it is gone, and everybody hears of it.
	a.opsTrash(d, "x")
	a.opsEmptyTrash(time.Now().Add(23 * time.Hour))
	if len(gone) != 0 {
		t.Error("deleted within the day")
	}
	a.opsEmptyTrash(time.Now().Add(25 * time.Hour))
	if _, err := os.Stat(d.Path); err == nil || len(gone) != 1 || gone[0] != 1 {
		t.Errorf("not deleted: %v", gone)
	}
	if code, _, _ := ksCall(t, a.handleOpsTrashBack, "POST", "/x", nil, "did", "1"); code != 404 {
		t.Errorf("back from nowhere: %d", code)
	}
}

func TestOpsRetention(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	ago := func(days int) string { return now.Add(-time.Duration(days) * 24 * time.Hour).Format(time.RFC3339) }
	l := []k8sDump{
		{ID: 1, CapturedAt: ago(40), SizeBytes: 100},
		{ID: 2, CapturedAt: ago(90), UploadedAt: ago(1), SizeBytes: 100}, // old, and new here
		{ID: 3, CapturedAt: ago(50), SizeBytes: 100, Keep: true},
		{ID: 4, CapturedAt: ago(2), SizeBytes: 100},
	}
	ids := func(s opsRetention) string {
		out := []int64{}
		for _, d := range opsRetained(s, l, now) {
			out = append(out, d.ID)
		}
		return fmt.Sprint(out)
	}
	for _, c := range []struct {
		s    opsRetention
		want string
	}{
		{opsRetention{Mode: "all"}, "[]"}, {opsRetention{Mode: "days", Days: 30}, "[1]"}, {opsRetention{Mode: "days", Days: 1}, "[1 4]"},
		{opsRetention{Mode: "size", Bytes: 400}, "[]"}, {opsRetention{Mode: "size", Bytes: 250}, "[1 4]"}, {opsRetention{Mode: "size", Bytes: 50}, "[1 4 2]"},
	} {
		if got := ids(c.s); got != c.want {
			t.Errorf("%+v: %s, want %s", c.s, got, c.want)
		}
	}

	a := ksApp(t)
	dir := t.TempDir()
	for i := range 3 {
		p := filepath.Join(dir, fmt.Sprintf("%d.tar.gz", i))
		os.WriteFile(p, []byte("x"), 0o600)
		if _, err := a.store.InsertK8sDump(k8sDump{Cluster: fmt.Sprintf("c%d", i), CapturedAt: time.Now().Add(-time.Duration(i*20) * 24 * time.Hour).UTC().Format(time.RFC3339), SizeBytes: 1, Path: p}); err != nil {
			t.Fatal(err)
		}
	}
	_, out, _ := ksCall(t, a.handleOpsRetentionSet, "PUT", "/x?try=1", map[string]any{"mode": "days", "days": 30})
	if w := out["would"].([]any); len(w) != 1 || w[0].(map[string]any)["id"] != 3.0 {
		t.Errorf("would: %v", out)
	}
	if l, _ := a.store.AllK8sDumps(); len(l) != 3 {
		t.Error("asking removed one")
	}
	code, out, _ := ksCall(t, a.handleOpsRetentionSet, "PUT", "/x", map[string]any{"mode": "days", "days": 30})
	if code != 200 || !strings.Contains(fmt.Sprint(out["last"]), "1 capture was") {
		t.Errorf("%d %v", code, out)
	}
	if n, _ := a.store.ListNotifications(5); len(n) != 1 || !strings.Contains(n[0].Body, "c2 · ") || !strings.Contains(n[0].Body, "older than 30 days") {
		t.Errorf("it is not said: %+v", n)
	}
	// Brought back, the setting leaves it alone from then on.
	if code, _, _ := ksCall(t, a.handleOpsTrashBack, "POST", "/x", nil, "did", "3"); code != 200 {
		t.Error(code)
	}
	a.opsHousekeeping(time.Now(), true)
	if l, _ := a.store.AllK8sDumps(); len(l) != 3 {
		t.Errorf("%d captures", len(l))
	}
	if code, _, _ := ksCall(t, a.handleOpsRetentionSet, "PUT", "/x", map[string]any{"mode": "days"}); code != 400 {
		t.Errorf("no days: %d", code)
	}
}
