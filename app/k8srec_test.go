package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A recording is what `kubectl get --raw …?watch=1` printed while something was done to a real
// cluster: <resource>.watch, each line with the second it arrived, and marks.txt saying what was
// done. Replayed through the watcher's own code it becomes the journal DBCanvas would have made.

type k8sRecLine struct {
	at   int64 // seconds
	typ  string
	kind string
	raw  json.RawMessage
}

type k8sRec struct {
	t     *testing.T
	lines []k8sRecLine
	marks map[int64]string
	first int64
	disk  *k8sJournal // when set, the journal is written to it too
}

func k8sRecPath(name string) string {
	// K8S_RECS holds the untrimmed recordings of the lab; the ones the tests need are in testdata.
	if dir := os.Getenv("K8S_RECS"); dir != "" {
		if p := filepath.Join(dir, "rec-"+name+".tgz"); fileThere(p) {
			return p
		}
	}
	return "testdata/k8sstates/rec-" + name + ".tgz"
}

func fileThere(p string) bool { _, err := os.Stat(p); return err == nil }

func k8sReadRec(t *testing.T, name string) *k8sRec {
	t.Helper()
	p := k8sRecPath(name)
	if !fileThere(p) {
		t.Skipf("no recording %s", p)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	r := &k8sRec{t: t, marks: map[int64]string{}}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		base := path.Base(h.Name)
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		if base == "marks.txt" {
			for _, ln := range strings.Split(string(b), "\n") {
				if at, text, ok := strings.Cut(ln, " "); ok {
					n, _ := strconv.ParseInt(at, 10, 64)
					r.marks[n] = strings.TrimSpace(r.marks[n] + " " + text)
				}
			}
		}
		if !strings.HasSuffix(base, ".watch") {
			continue
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(nil, 8<<20)
		for sc.Scan() {
			at, doc, ok := strings.Cut(sc.Text(), " ")
			n, err := strconv.ParseInt(at, 10, 64)
			var w struct {
				Type   string
				Object json.RawMessage
			}
			if !ok || err != nil || json.Unmarshal([]byte(doc), &w) != nil {
				continue
			}
			var o struct{ Kind string }
			json.Unmarshal(w.Object, &o)
			if o.Kind == "" || o.Kind == "Status" || w.Type == "BOOKMARK" {
				continue
			}
			r.lines = append(r.lines, k8sRecLine{n, w.Type, o.Kind, w.Object})
		}
	}
	sort.SliceStable(r.lines, func(i, j int) bool { return r.lines[i].at < r.lines[j].at })
	if len(r.lines) == 0 {
		t.Fatal("the recording is empty")
	}
	r.first = r.lines[0].at
	return r
}

// play replays the recording a second at a time and hands each moment to see. What was there in
// the first two seconds is the base of the recording.
func (r *k8sRec) play(see func(at int64, was, now *k8sMoment, added []k8sEntry)) {
	w := &k8sWatcher{items: map[string]*k3dRawItem{}, events: map[string]k8sEvent{}}
	var journal []k8sEntry
	var was *k8sMoment
	seq := int64(0)
	write := func(in []k8sNewEntry) []k8sEntry {
		if r.disk != nil {
			r.disk.add(in...)
		}
		var out []k8sEntry
		for _, n := range in {
			seq++
			e := n.k8sEntry
			e.Seq = seq
			out = append(out, e)
		}
		journal = append(journal, out...)
		return out
	}
	for i := 0; i < len(r.lines); {
		at := r.lines[i].at
		when := time.Unix(at, 0)
		var fresh []k8sNewEntry
		for ; i < len(r.lines) && r.lines[i].at == at; i++ {
			ln := r.lines[i]
			switch {
			case ln.kind == "Event":
				if ln.typ != "DELETED" {
					fresh = append(fresh, w.applyEvent(ln.raw, when)...)
				}
			default:
				it, err := k8sKeepItem(ln.raw, "", ln.kind)
				if err != nil {
					r.t.Fatal(err)
				}
				if ln.typ == "DELETED" {
					fresh = append(fresh, w.applyGone(k8sUID(&it), when)...)
				} else {
					fresh = append(fresh, w.applyItem(it, when)...)
				}
			}
		}
		if at <= r.first+1 {
			for k := range fresh {
				if fresh[k].Op != jEvent {
					fresh[k].Op, fresh[k].Changes = jBase, nil
				}
			}
		}
		added := write(fresh)
		m := w.snapshot(when)
		m.Recent = journal
		if was != nil {
			var roles []k8sNewEntry
			for uid, ch := range k8sRoleChanges(k8sRolesOf(was), k8sRolesOf(m)) {
				if it := m.item(uid); it != nil {
					roles = append(roles, k8sNewEntry{k8sEntry{T: when.UnixMilli(), Op: jMod, UID: uid, Kind: it.Kind, Namespace: it.Metadata.Namespace, Name: it.Metadata.Name, Changes: ch}, nil})
				}
			}
			sort.Slice(roles, func(i, j int) bool { return roles[i].Name < roles[j].Name })
			added = append(added, write(roles)...)
			m.Recent = journal
		}
		see(at, was, m, added)
		was = m
	}
}

// k8sRecOp is an operation over the whole recording: what each moment said of it.
type k8sRecOp struct {
	k8sOperation
	from, to int64    // first and last second it was listed as going on
	said     []string // "+12 step | wait", each once
	titles   []string
	last     string
}

var k8sRecClock = regexp.MustCompile(`\d+ (s|min|h)\b`)

func (r *k8sRec) operations() (ops []*k8sRecOp, roles []string) {
	by := map[string]*k8sRecOp{}
	r.play(func(at int64, _, now *k8sMoment, added []k8sEntry) {
		for _, e := range added {
			for _, c := range e.Changes {
				if c.Key == "Role" || strings.HasPrefix(c.Key, "Writer") || strings.HasPrefix(c.Key, "Cluster size") || strings.HasPrefix(c.Key, "Size of") {
					roles = append(roles, fmt.Sprintf("+%d %s %s: %s > %s", at-r.first, e.Name, c.Key, c.From, c.To))
				}
			}
		}
		for _, op := range k8sOperationsOf(now) {
			o := by[op.ID]
			if o == nil {
				o = &k8sRecOp{from: at}
				by[op.ID] = o
				ops = append(ops, o)
			}
			o.k8sOperation = op
			if op.Ended == 0 {
				o.to = at
			}
			say := op.Step + " | " + op.Wait
			if op.Ended > 0 {
				say = "ENDED " + say
			}
			// A length of time that grows is the same thing said again.
			if key := k8sRecClock.ReplaceAllString(say, "#"); o.last != key {
				o.last = key
				o.said = append(o.said, fmt.Sprintf("+%d %s", at-r.first, say))
			}
			if n := len(o.titles); n == 0 || o.titles[n-1] != op.Title {
				o.titles = append(o.titles, op.Title)
			}
		}
	})
	return
}

func (r *k8sRec) report() string {
	var b strings.Builder
	ops, roles := r.operations()
	secs := []int64{}
	for s := range r.marks {
		secs = append(secs, s)
	}
	sort.Slice(secs, func(i, j int) bool { return secs[i] < secs[j] })
	for _, s := range secs {
		fmt.Fprintf(&b, "\n   mark +%d %s", s-r.first, r.marks[s])
	}
	for _, x := range roles {
		b.WriteString("\n   role " + x)
	}
	for _, o := range ops {
		fmt.Fprintf(&b, "\n%s %s since +%d ended +%d failed=%v seen=%v past=%q id=%s", strings.ToUpper(o.Kind), o.Name, o.Since/1000-r.first, o.Ended/1000-r.first, o.Failed, o.Seen, o.Past, o.ID)
		for _, x := range o.titles {
			b.WriteString("\n     = " + x)
		}
		for _, x := range o.said {
			b.WriteString("\n       " + x)
		}
		for _, x := range o.Steps {
			fmt.Fprintf(&b, "\n         [%s] %s (%s)", x.State, x.Text, x.Note)
		}
	}
	return b.String()
}

// TestK8sRecReport prints everything a recording is read as: K8S_REC=pxc-drain go test -run RecReport -v
func TestK8sRecReport(t *testing.T) {
	names := os.Getenv("K8S_REC")
	if names == "" {
		t.Skip("K8S_REC names no recording")
	}
	for _, n := range strings.Split(names, ",") {
		t.Logf("#### %s%s", n, k8sReadRec(t, n).report())
	}
}

// reading is what a recording is read as: each operation that was going on in it, with its seconds,
// how it ended and what it said on the way, without the steps a pod starts in.
func (r *k8sRec) reading() []string {
	var out []string
	ops, roles := r.operations()
	for _, x := range roles {
		if strings.Contains(x, " Writer") {
			out = append(out, x)
		}
	}
	for _, o := range ops {
		if o.Ended > 0 && o.Ended/1000 < r.first {
			continue
		}
		end := "goes on"
		if o.Ended > 0 {
			end = fmt.Sprintf("+%d", o.Ended/1000-r.first)
		}
		since := fmt.Sprintf("+%d", o.Since/1000-r.first)
		if o.Since/1000 < r.first {
			since = "before"
		}
		flag := ""
		if o.Failed {
			flag = " FAILED"
		}
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s [%s, %s]%s %s | %s | %s %s", o.Kind, since, end, flag, o.Title, o.Step, o.Wait, o.Past)))
	}
	return out
}

// TestK8sRecReadings holds what every recording of the lab is read as against what really happened
// in it. K8S_REC_WRITE=1 writes the list anew: read the difference before keeping it.
func TestK8sRecReadings(t *testing.T) {
	const list = "testdata/k8sstates/readings.txt"
	files, _ := filepath.Glob("testdata/k8sstates/rec-*.tgz")
	if len(files) < 18 {
		t.Fatalf("only %d recordings", len(files))
	}
	var b strings.Builder
	for _, f := range files {
		n := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "rec-"), ".tgz")
		fmt.Fprintf(&b, "## %s\n%s\n", n, strings.Join(k8sReadRec(t, n).reading(), "\n"))
	}
	if os.Getenv("K8S_REC_WRITE") != "" {
		if err := os.WriteFile(list, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	got, exp := strings.Split(b.String(), "\n"), strings.Split(string(want), "\n")
	for i := range max(len(got), len(exp)) {
		var g, e string
		if i < len(got) {
			g = got[i]
		}
		if i < len(exp) {
			e = exp[i]
		}
		if g != e {
			t.Fatalf("line %d reads\n  %s\nand it was\n  %s", i+1, g, e)
		}
	}
}

// An operation that is over keeps its end and its title, and does not begin again.
func TestK8sRecStaysOver(t *testing.T) {
	files, _ := filepath.Glob("testdata/k8sstates/rec-*.tgz")
	for _, f := range files {
		n := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "rec-"), ".tgz")
		r := k8sReadRec(t, n)
		over, bad := map[string]k8sOperation{}, map[string]bool{}
		r.play(func(at int64, _, now *k8sMoment, _ []k8sEntry) {
			for _, op := range k8sOperationsOf(now) {
				was, had := over[op.ID]
				if op.Kind == k8sOpDrain && strings.HasSuffix(op.Title, "takes pods again") {
					continue // drained, and uncordoned later: that is news
				}
				if had && !bad[op.ID] && (op.Ended != was.Ended || op.Title != was.Title || op.Step != was.Step) {
					bad[op.ID] = true
					t.Errorf("%s +%d: %q ended +%d (%s), now %q +%d (%s)", n, at-r.first, was.Title, was.Ended/1000-r.first, was.Step, op.Title, op.Ended/1000-r.first, op.Step)
				}
				if op.Ended > 0 {
					over[op.ID] = op
				}
			}
		})
	}
}

// Tell me when, over real recordings: each condition once, at its second.
func TestK8sRecTellMeWhen(t *testing.T) {
	pod := func(kind, name, when string) k8sAlarmSpec {
		return k8sAlarmSpec{Kind: kind, ObjKind: "Pod", Namespace: "default", Name: name, When: when}
	}
	for _, c := range []struct {
		rec    string
		during string // an operation to wait for as soon as it is seen
		ask    []k8sAlarmSpec
		want   []string
	}{
		{"pxc-rolling", k8sOpUpdate, []k8sAlarmSpec{
			pod("object", "kpxc-pxc-4", "appears"), pod("object", "kpxc-pxc-4", "disappears"),
			{Kind: "restart", Namespace: "default", Name: "kpxc-pxc-*"}, // replaced is not restarted
			{Kind: "property", ObjKind: "PerconaXtraDBCluster", Namespace: "default", Name: "kpxc", Key: "State", When: "is", Value: "ready"},
		}, []string{"+186 kpxc-pxc was restarted pod by pod.", "+192 kpxc: State is ready.", "+287 Pod kpxc-pxc-4 appeared.", "+389 Pod kpxc-pxc-4 is gone."}},
		{"events-mount-pull", "", []k8sAlarmSpec{{Kind: "restart", Name: "live-fails"}}, []string{"+27 live-fails restarted (1 time in all)."}},
	} {
		r := k8sReadRec(t, c.rec)
		a := k8sAlarmApp(t)
		const src = "live:1/f"
		var got []string
		add := func(m *k8sMoment, spec k8sAlarmSpec) {
			if why := spec.check(); why != "" {
				t.Fatal(why)
			}
			al := &k8sAlarm{UserID: 1, Src: src, k8sAlarmSpec: spec}
			al.last, _ = al.value(m)
			if err := a.store.K8sAlarmAdd(al); err != nil {
				t.Fatal(err)
			}
			a.k8sAlarmBook().forget()
		}
		asked := c.during == ""
		r.play(func(at int64, was, now *k8sMoment, added []k8sEntry) {
			if was == nil {
				for _, spec := range c.ask {
					add(now, spec)
				}
				return
			}
			for _, op := range k8sOperationsOf(now) {
				if !asked && op.Kind == c.during && op.Ended == 0 {
					asked = true
					add(now, k8sAlarmSpec{Kind: "operation", Operation: op.ID, Title: op.Title})
				}
			}
			for _, al := range a.k8sAlarmsFired(src, now, added) {
				got = append(got, fmt.Sprintf("+%d %s", at-r.first, al.FiredText))
			}
		})
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s:\n  %s", c.rec, strings.Join(got, "\n  "))
		}
	}
}

// The writer also moves when an update or a restore moves it: that is a step of it, with how long
// nobody took writes, and the line about the time away counts only the failovers nobody asked for.
func TestK8sRecPlannedMoves(t *testing.T) {
	for _, c := range []struct{ rec, kind, step, away string }{
		{"pxc-rolling", k8sOpUpdate, "kpxc-pxc-2 took the writes while kpxc-pxc-0 was away ()", ""},
		{"psmdb-rolling", k8sOpUpdate, "The writes moved from kpsmdb-rs0-1 to kpsmdb-rs0-2 (nowhere to go for 32 s)", ""},
		{"cnpg-rolling", k8sOpUpdate, "kcnpg-2 takes the writes again (nowhere to go for 14 s)", ""},
		{"pxc-backup-restore", k8sOpRestore, "kpxc-pxc-0 takes the writes again (nowhere to go for 4 min)", ""},
		{"pg-ops", k8sOpRestore, "kpg-instance1-9mmb-0 takes the writes again (nowhere to go for 26 s)", "1 failover,"},
		{"pgo-ops", k8sOpRestore, "kpgo-instance1-lmxj-0 takes the writes again (nowhere to go for 14 s)", "1 failover,"},
		{"ps-ops", k8sOpRestore, "kps-mysql-0 takes the writes again (nowhere to go for 66 s)", "1 failover,"},
		{"pxc-failover", "", "", "2 failovers,"},
	} {
		r := k8sReadRec(t, c.rec)
		var err error
		if r.disk, err = openK8sJournal(t.TempDir(), false); err != nil {
			t.Fatal(err)
		}
		during, done := false, false
		r.play(func(_ int64, _, now *k8sMoment, _ []k8sEntry) {
			for _, op := range k8sOperationsOf(now) {
				for _, s := range op.Steps {
					during = during || op.Kind == c.kind && s.Text == "No member takes writes" && s.State == "now"
					done = done || op.Kind == c.kind && fmt.Sprintf("%s (%s)", s.Text, s.Note) == c.step
				}
			}
		})
		if c.kind != "" && !done {
			t.Errorf("%s: no step %q", c.rec, c.step)
		}
		if strings.Contains(c.step, "nowhere") && !during {
			t.Errorf("%s: it did not say that nobody takes writes while it was so", c.rec)
		}
		away := k8sAwayOf(r.disk, r.first*1000+2000).Text
		if c.away == "" && strings.Contains(away, "failover") || !strings.Contains(away, c.away) {
			t.Errorf("%s: away: %s", c.rec, away)
		}
		// The strip has the failover mark for as many as that, and none for a move of an update or a restore.
		marks, moves := 0, 0
		for _, b := range k8sTimelineOf(r.disk, "", "", 0, 0, 100).Bursts {
			if b.Kind == "failover" && b.Tone == toneWarn {
				marks++
			}
			if b.Kind == "switch" && b.Tone == "" && strings.Contains(b.Text, " during the ") {
				moves++
			}
		}
		if n, _ := strconv.Atoi(strings.SplitN(c.away, " ", 2)[0]); marks != n || (moves > 0) != (c.kind != "") {
			t.Errorf("%s: %d failover marks, want %d; %d planned moves", c.rec, marks, n, moves)
		}
		r.disk.close()
	}
}
