package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func k8sTestJournal(t testing.TB, dir string) *k8sJournal {
	t.Helper()
	j, err := openK8sJournal(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(j.close)
	return j
}

func k8sTestObject(uid string, n int) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"kind":"Pod","apiVersion":"v1","metadata":{"name":%q,"uid":%q,"resourceVersion":"%d"},"spec":{"n":%d}}`, uid, uid, n, n))
}

// k8sModel is the cluster kept the simple way: every moment whole.
type k8sModel struct {
	at     []int64
	states []map[string]string
	events []map[string]int64 // uid|count → when it was seen
}

func (m *k8sModel) put(t int64, f func(state map[string]string, ev map[string]int64)) {
	st, ev := map[string]string{}, map[string]int64{}
	if n := len(m.at); n > 0 {
		for k, v := range m.states[n-1] {
			st[k] = v
		}
		for k, v := range m.events[n-1] {
			ev[k] = v
		}
	}
	f(st, ev)
	m.at, m.states, m.events = append(m.at, t), append(m.states, st), append(m.events, ev)
}

func (m *k8sModel) moment(t int64) (map[string]string, map[string]bool) {
	st, ev := map[string]string{}, map[string]bool{}
	for i := len(m.at) - 1; i >= 0; i-- {
		if m.at[i] <= t {
			for k, seen := range m.events[i] {
				if seen >= t-k8sEventMemory.Milliseconds() {
					ev[k] = true
				}
			}
			return m.states[i], ev
		}
	}
	return st, ev
}

func k8sCheckModel(t *testing.T, what string, j *k8sJournal, model *k8sModel, at int64) {
	t.Helper()
	m := j.moment(at)
	st, ev := map[string]string{}, map[string]bool{}
	for i := range m.Items {
		st[k8sUID(&m.Items[i])] = m.Items[i].Metadata.ResourceVersion
	}
	for _, e := range m.Events {
		ev[fmt.Sprintf("%s|%d", e.UID, e.Count)] = true
	}
	wantSt, wantEv := model.moment(at)
	if !reflect.DeepEqual(st, wantSt) || !reflect.DeepEqual(ev, wantEv) {
		t.Fatalf("%s, at %d:\nobjects %v\nwant    %v\nevents %v\nwant   %v", what, at, st, wantSt, ev, wantEv)
	}
	for uid, rv := range wantSt {
		if it := j.itemAt(uid, at); it == nil || it.Metadata.ResourceVersion != rv {
			t.Fatalf("%s: itemAt %s at %d is %v, want version %s", what, uid, at, it, rv)
		}
	}
	if it := j.itemAt("never", at); it != nil {
		t.Fatal("an object that never was")
	}
}

// Whatever is trimmed, copied, reopened or refused by the disk, every moment that is left shows
// the cluster as it was.
func TestK8sJournalModel(t *testing.T) {
	for seed := int64(1); seed <= 12; seed++ {
		r := rand.New(rand.NewSource(seed))
		dir := filepath.Join(t.TempDir(), "rec")
		j := k8sTestJournal(t, dir)
		model := &k8sModel{}
		now := int64(1_800_000_000_000)
		n, full, lost := 0, false, int64(0)
		for step := 0; step < 900; step++ {
			now += int64(r.Intn(20_000))
			var in []k8sNewEntry
			model.put(now, func(st map[string]string, ev map[string]int64) {
				for k := r.Intn(3) + 1; k > 0; k-- {
					uid := fmt.Sprintf("u%d", r.Intn(25))
					n++
					e := k8sEntry{T: now, UID: uid, Kind: "Pod", Name: uid}
					_, had := st[uid]
					switch x := r.Intn(12); {
					case x == 0:
						e.Op = jNote
						in = append(in, k8sNewEntry{e, nil})
					case x < 3:
						ue := fmt.Sprintf("e%d", r.Intn(8))
						e.Op, e.Event = jEvent, &k8sEvent{UID: ue, Count: n}
						for k := range ev {
							if strings.HasPrefix(k, ue+"|") {
								delete(ev, k)
							}
						}
						ev[fmt.Sprintf("%s|%d", ue, n)] = now
						in = append(in, k8sNewEntry{e, nil})
					case had && x < 6:
						e.Op = jDel
						delete(st, uid)
						in = append(in, k8sNewEntry{e, nil})
					default:
						e.Op = jMod
						if !had {
							e.Op = jAdd
						}
						st[uid] = fmt.Sprint(n)
						in = append(in, k8sNewEntry{e, k8sTestObject(uid, n)})
					}
				}
			})
			was := full
			if r.Intn(60) == 0 {
				full = !full
				if full {
					// The disk takes a few bytes of each write and no more.
					j.write = func(f *os.File, b []byte) (int, error) { n, _ := f.Write(b[:len(b)/3]); return n, syscall.ENOSPC }
				} else {
					j.write = nil
				}
			}
			j.add(in...)
			if full || was { // what was missed stands at the moment it was caught up with
				lost = now
			}
			switch r.Intn(40) {
			case 0:
				j.maxAge = time.Duration(30+r.Intn(90)) * time.Minute
				if err := j.trim(time.UnixMilli(now)); err != nil && !full {
					t.Fatal(err)
				}
			case 1:
				j.maxAge, j.maxSize = 0, 20_000
				if err := j.trim(time.UnixMilli(now)); err != nil && !full {
					t.Fatal(err)
				}
				j.maxSize = 0
			case 2:
				if !full {
					j.close()
					j = k8sTestJournal(t, dir)
				}
			}
			if full || step%7 != 0 {
				continue
			}
			from, to := j.span()
			k8sCheckModel(t, fmt.Sprint("seed ", seed, " step ", step, " now"), j, model, now)
			// Moments in which the disk was full are marked as such and not looked at here.
			if at := from + r.Int63n(to-from+1); at > lost {
				k8sCheckModel(t, fmt.Sprint("seed ", seed, " step ", step), j, model, at)
			}
			if at := from + r.Int63n(to-from+1); at > lost && step%3 == 0 {
				end := at + r.Int63n(now-at+1)
				out := filepath.Join(t.TempDir(), "copy")
				if err := j.copyTo(out, at, end); err != nil {
					t.Fatal(err)
				}
				c, err := openK8sJournal(out, true)
				if err != nil {
					t.Fatal(err)
				}
				if a, b := c.span(); a < at || b > end {
					t.Fatalf("a copy of %d..%d holds %d..%d", at, end, a, b)
				}
				k8sCheckModel(t, "copy from", c, model, at)
				k8sCheckModel(t, "copy to", c, model, end)
				c.close()
				os.RemoveAll(out)
			}
		}
		if bad, _ := filepath.Glob(filepath.Join(dir, "*.new")); len(bad) > 0 {
			t.Errorf("left behind: %v", bad)
		}
	}
}

func TestK8sJournalCrash(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rec")
	j := k8sTestJournal(t, dir)
	for i := 1; i <= 5; i++ {
		j.add(k8sNewEntry{k8sEntry{T: int64(i * 1000), Op: jAdd, UID: fmt.Sprint("u", i)}, k8sTestObject(fmt.Sprint("u", i), i)})
	}
	j.close()
	idx, bin := filepath.Join(dir, "journal.jsonl"), filepath.Join(dir, "objects.bin")
	whole, _ := os.ReadFile(idx)
	objects, _ := os.ReadFile(bin)
	reopen := func(what string, want int) {
		t.Helper()
		j := k8sTestJournal(t, dir)
		if n := len(j.between(0, 0)); n != want {
			t.Errorf("%s: %d entries, want %d", what, n, want)
		}
		if m := j.moment(9000); len(m.Items) != want {
			t.Errorf("%s: %d objects, want %d", what, len(m.Items), want)
		}
		// It goes on after what was left.
		j.add(k8sNewEntry{k8sEntry{T: 9000, Op: jAdd, UID: "new"}, k8sTestObject("new", 99)})
		j.close()
		j = k8sTestJournal(t, dir)
		if it := j.itemAt("new", 9000); it == nil || it.Metadata.ResourceVersion != "99" || len(j.moment(9000).Items) != want+1 {
			t.Errorf("%s: it does not go on", what)
		}
		j.close()
	}
	for _, cut := range []int{1, 10, 60} {
		os.WriteFile(idx, whole[:len(whole)-cut], 0o600)
		os.WriteFile(bin, objects, 0o600)
		reopen(fmt.Sprint("the last line cut by ", cut), 4)
	}
	os.WriteFile(idx, whole, 0o600)
	os.WriteFile(bin, objects[:len(objects)-3], 0o600)
	reopen("the last object cut", 4)
	os.WriteFile(idx, append(append([]byte{}, whole...), "\x00\x00garbage\n"...), 0o600)
	os.WriteFile(bin, append(append([]byte{}, objects...), "tail nobody points at"...), 0o600)
	reopen("garbage after the end", 5)

	// A crash while a trim takes its place: before, between and after the renames.
	os.WriteFile(idx, whole, 0o600)
	os.WriteFile(bin, objects, 0o600)
	for stage := 0; stage < 3; stage++ {
		os.WriteFile(idx, whole, 0o600)
		os.WriteFile(bin, objects, 0o600)
		cut := filepath.Join(t.TempDir(), "cut")
		j := k8sTestJournal(t, dir)
		if err := j.copyTo(cut, 3000, 0); err != nil {
			t.Fatal(err)
		}
		j.close()
		for _, f := range k8sJournalFiles {
			b, _ := os.ReadFile(filepath.Join(cut, f))
			os.WriteFile(filepath.Join(dir, f+".new"), b, 0o600)
		}
		if stage > 0 {
			os.WriteFile(filepath.Join(dir, k8sCutDone), nil, 0o600)
		}
		if stage > 1 {
			os.Rename(bin+".new", bin)
		}
		j = k8sTestJournal(t, dir)
		m := j.moment(9000)
		if len(m.Items) != 5 {
			t.Errorf("stage %d: %d objects", stage, len(m.Items))
		}
		for i := range m.Items {
			if it := m.Items[i]; it.Metadata.Name != "u"+it.Metadata.ResourceVersion {
				t.Errorf("stage %d: %s is %s", stage, it.Metadata.Name, it.Raw)
			}
		}
		j.close()
		if left, _ := filepath.Glob(filepath.Join(dir, "*.new")); len(left) > 0 {
			t.Errorf("stage %d leaves %v", stage, left)
		}
	}
}

func TestK8sJournalFullDisk(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rec")
	j := k8sTestJournal(t, dir)
	put := func(ts int64, op, uid string, n int) {
		e := k8sNewEntry{k8sEntry{T: ts, Op: op, UID: uid, Changes: []k8sChange{{Key: "n", From: fmt.Sprint(n - 1), To: fmt.Sprint(n)}}}, k8sTestObject(uid, n)}
		if op == jDel {
			e.raw = nil
		}
		if out := j.add(e); len(out) != 1 || out[0].Seq == 0 {
			t.Fatalf("viewers get %v", out)
		}
	}
	put(1000, jAdd, "a", 1)
	put(1000, jAdd, "b", 2)
	size := j.size()
	j.write = func(f *os.File, b []byte) (int, error) { f.Write(b[:len(b)/2]); return len(b) / 2, syscall.ENOSPC }
	put(2000, jMod, "a", 3)
	put(3000, jMod, "a", 4)
	put(3000, jAdd, "c", 5)
	put(3500, jDel, "b", 0)
	if !errors.Is(j.trouble(), syscall.ENOSPC) || j.size() != size {
		t.Errorf("trouble %v, size %d was %d", j.trouble(), j.size(), size)
	}
	if st, _ := os.Stat(filepath.Join(dir, "objects.bin")); st.Size() != j.blobLen {
		t.Errorf("half a write is left in the file: %d, not %d", st.Size(), j.blobLen)
	}
	j.write = nil
	j.trim(time.UnixMilli(4000)) // what the housekeeping does, with nothing new to write
	if j.trouble() != nil {
		t.Errorf("still in trouble: %v", j.trouble())
	}
	var got []string
	for _, e := range j.between(1500, 0) {
		got = append(got, fmt.Sprint(e.Op, " ", e.UID, " ", e.T, " ", e.Until, " ", e.Changes))
	}
	want := []string{"gap  2000 4000 []", "mod a 4000 0 [{n 2 4 }]", "add c 4000 0 [{n 4 5 }]", "del b 4000 0 [{n -1 0 }]"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("caught up with\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if m := j.moment(4000); len(m.Items) != 2 || j.itemAt("a", 4000).Metadata.ResourceVersion != "4" {
		t.Errorf("%d objects", len(m.Items))
	}
}

func TestK8sJournalCopyKeepsMarks(t *testing.T) {
	j := k8sTestJournal(t, filepath.Join(t.TempDir(), "rec"))
	add := func(e k8sEntry) {
		var raw json.RawMessage
		if e.Op == jAdd {
			raw = k8sTestObject(e.UID, 1)
		}
		j.add(k8sNewEntry{e, raw})
	}
	add(k8sEntry{T: 1000, Op: jAdd, UID: "a"})
	add(k8sEntry{T: 2000, Op: jGap, Until: 5000})
	add(k8sEntry{T: 6000, Op: jAdd, UID: "b"})
	add(k8sEntry{T: 9000, Op: jBookmark, Until: 6500, Text: "about 6500"})
	add(k8sEntry{T: 9000, Op: jBookmark, Until: 1500, Text: "about 1500"})
	add(k8sEntry{T: 9500, Op: jAlarmForTest, UID: "a", Text: "an alarm"})
	dir := filepath.Join(t.TempDir(), "c")
	if err := j.copyTo(dir, 4000, 7000); err != nil {
		t.Fatal(err)
	}
	c, err := openK8sJournal(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	var got []string
	for _, e := range c.between(0, 0) {
		got = append(got, fmt.Sprint(e.Op, " ", e.T, " ", e.Until, " ", e.UID, e.Text))
	}
	if want := []string{"base 4000 0 a", "gap 4000 5000 ", "add 6000 0 b", "bookmark 6500 0 about 6500"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
	if c.add(k8sNewEntry{k8sEntry{Op: jAdd}, nil}) != nil {
		t.Error("a kept recording was written to")
	}
	if it := j.itemAt("a", 9999); it == nil {
		t.Error("an alarm about an object hides it")
	}
}

const jAlarmForTest = jMark

func TestK8sJournalFilesAreOwnerOnly(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.Put("Pod", "default", "a", k8sRunningPod)
	target := f.Target("live:1/a")
	w := k8sTestWatch(t, target)
	k8sNow(t, w)
	w.keep(true, time.Hour)
	w.j.addSample(k8sMetrics{At: time.Now()})
	w.j.mu.Lock()
	w.j.maxAge = time.Nanosecond
	w.j.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	w.mark(k8sEntry{Op: jNote})
	if err := w.j.trim(time.Now()); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(filepath.Dir(target.Dir), "kept", "1")
	if err := w.j.copyTo(copied, 0, 0); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, d := range []string{target.Dir, copied} {
		filepath.Walk(d, func(p string, st os.FileInfo, err error) error {
			if n++; st.Mode().Perm()&0o077 != 0 {
				t.Errorf("%s is %v", p, st.Mode())
			}
			return nil
		})
	}
	if n < 9 { // a trim may just be at work
		t.Errorf("%d files and folders looked at", n)
	}
}

// k8sBigCluster is n objects made from a real cluster's, names and uids changed.
func k8sBigCluster(t testing.TB, n int) []k3dRawItem {
	var src []k3dRawItem
	switch t := t.(type) {
	case *testing.T:
		m, _ := k8sFixture(t, "pxc-drained")
		src = m.Items
	}
	out := make([]k3dRawItem, 0, n)
	for i := 0; len(out) < n; i++ {
		s := fmt.Sprintf("-x%d", i/len(src))
		it := src[i%len(src)]
		raw := string(it.Raw)
		if i >= len(src) {
			raw = strings.ReplaceAll(raw, "kpxc", "k"+s[1:]+"pxc")
			raw = strings.Replace(raw, `"uid":"`+it.Metadata.UID, `"uid":"`+it.Metadata.UID[:len(it.Metadata.UID)-1]+s, 1)
			raw = strings.Replace(raw, `"uid": "`+it.Metadata.UID, `"uid": "`+it.Metadata.UID[:len(it.Metadata.UID)-1]+s, 1)
		}
		kept, err := k8sKeepItem([]byte(raw), it.APIVersion, it.Kind)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, kept)
	}
	return out
}

func k8sHeap() uint64 {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// k8sTouched is an object with another resourceVersion and restart count.
func k8sTouched(it k3dRawItem, n int) json.RawMessage {
	raw := strings.Replace(string(it.Raw), `"resourceVersion":"`+it.Metadata.ResourceVersion, fmt.Sprintf(`"resourceVersion":"%d`, n), 1)
	return json.RawMessage(strings.Replace(raw, `"restartCount":0`, fmt.Sprintf(`"restartCount":%d`, n), 1))
}

// Two hours of a busy cluster: what a step of a replay takes, and what it takes to hold it.
func TestK8sJournalSpeed(t *testing.T) {
	items := k8sBigCluster(t, 300)
	dir := filepath.Join(t.TempDir(), "rec")
	before := k8sHeap()
	j := k8sTestJournal(t, dir)
	j.maxAge, j.maxSize = 0, 0
	start := int64(1_800_000_000_000)
	var in []k8sNewEntry
	for _, it := range items {
		in = append(in, k8sNewEntry{k8sEntry{T: start, Op: jBase, UID: k8sUID(&it), Kind: it.Kind, Namespace: it.Metadata.Namespace, Name: it.Metadata.Name}, it.Raw})
	}
	j.add(in...)
	r := rand.New(rand.NewSource(1))
	const n = 20000
	began := time.Now()
	for i := 0; i < n; i++ {
		it := items[r.Intn(len(items))]
		e := k8sEntry{T: start + int64(i)*360, Op: jMod, UID: k8sUID(&it), Kind: it.Kind, Namespace: it.Metadata.Namespace, Name: it.Metadata.Name,
			Tone: toneOK, WasTone: toneOK, Changes: []k8sChange{{Key: "Restarts", From: "0", To: fmt.Sprint(i)}}}
		var raw json.RawMessage
		if i%4 == 0 {
			e.Op, e.Changes = jEvent, nil
			e.Event = &k8sEvent{UID: fmt.Sprint("e", r.Intn(300)), Type: "Warning", Reason: "Unhealthy", Message: "Readiness probe failed: x", Count: i, ObjUID: e.UID, Kind: it.Kind, Namespace: e.Namespace, Name: e.Name}
		} else {
			raw = k8sTouched(it, i)
		}
		j.add(k8sNewEntry{e, raw})
	}
	t.Logf("%d entries written in %v (%v each), %.1f MB on disk", n, time.Since(began).Round(time.Millisecond), (time.Since(began) / n).Round(time.Microsecond), float64(j.size())/(1<<20))
	t.Logf("held while recording: %.1f MB", float64(k8sHeap()-before)/(1<<20))
	j.close()
	j = nil
	began = time.Now()
	j = k8sTestJournal(t, dir)
	t.Logf("opened again in %v, %.1f MB", time.Since(began).Round(time.Millisecond), float64(k8sHeap()-before)/(1<<20))
	_, end := j.span()
	step := func(what string, at []int64, limit time.Duration) {
		t.Helper()
		var moments, boards, worst time.Duration
		for _, x := range at {
			a := time.Now()
			m := j.moment(x)
			b := time.Now()
			k8sBuildBoard(m)
			moments, boards = moments+b.Sub(a), boards+time.Since(b)
			if d := time.Since(a); d > worst {
				worst = d
			}
			if len(m.Items) != 300 {
				t.Fatalf("%d objects", len(m.Items))
			}
		}
		k := time.Duration(len(at))
		t.Logf("%s: moment %v, board %v, worst %v", what, (moments / k).Round(time.Microsecond), (boards / k).Round(time.Microsecond), worst.Round(time.Microsecond))
		if (moments+boards)/k > limit {
			t.Errorf("%s takes %v a step", what, (moments+boards)/k)
		}
	}
	step("the first", []int64{end}, time.Second)
	var play, jump []int64
	for i := int64(0); i < 200; i++ {
		play = append(play, start+(end-start)/2+i*3200) // ×32, ten boards a second
		jump = append(jump, start+r.Int63n(end-start))
	}
	step("playing at x32", play, 60*time.Millisecond)
	step("jumping about", jump, 300*time.Millisecond)
	t.Logf("held after replaying: %.1f MB", float64(k8sHeap()-before)/(1<<20))
	began = time.Now()
	j.maxAge = time.Hour
	if err := j.trim(time.UnixMilli(end)); err != nil {
		t.Fatal(err)
	}
	t.Logf("trimmed to half in %v", time.Since(began).Round(time.Millisecond))
}

// A cluster whose objects alone are over the limit still has a past.
func TestK8sJournalBaseOverLimit(t *testing.T) {
	j := k8sTestJournal(t, filepath.Join(t.TempDir(), "rec"))
	j.maxAge, j.maxSize = 0, 20_000
	for i := 0; i < 5000; i++ {
		uid := fmt.Sprint("u", i%300)
		op := jMod
		if i < 300 {
			op = jAdd
		}
		j.add(k8sNewEntry{k8sEntry{T: int64(i+1) * 1000, Op: op, UID: uid}, k8sTestObject(uid, i)})
		if i%10 == 0 {
			if err := j.trim(time.UnixMilli(int64(i+1) * 1000)); err != nil {
				t.Fatal(err)
			}
		}
	}
	all := j.between(0, 0)
	n := 0
	for _, e := range all {
		if e.Op != jBase {
			n++
		}
	}
	if n < 100 || len(all) > 1200 {
		t.Errorf("%d changes left of %d lines, %d bytes", n, len(all), j.size())
	}
	if len(j.moment(5_000_000).Items) != 300 {
		t.Error("objects are missing")
	}
}

// Taking a bookmark out or putting one in moves the lines after it: replays go on being right.
func TestK8sJournalRewriteKeepsMoments(t *testing.T) {
	j := k8sTestJournal(t, filepath.Join(t.TempDir(), "rec"))
	seq := int64(0)
	for i := 0; i < 2000; i++ {
		uid := fmt.Sprint("u", i%40)
		op := jMod
		if i < 40 {
			op = jAdd
		}
		j.add(k8sNewEntry{k8sEntry{T: int64(i+1) * 1000, Op: op, UID: uid}, k8sTestObject(uid, i)})
		if i == 700 {
			seq = j.add(k8sNewEntry{k8sEntry{T: int64(i+1) * 1000, Op: jBookmark, Text: "x"}, nil})[0].Seq
		}
	}
	read := func() string {
		var out []string
		for _, at := range []int64{600_000, 1_300_000, 2_000_000} {
			for _, it := range j.moment(at).Items {
				out = append(out, it.Metadata.Name+"@"+it.Metadata.ResourceVersion)
			}
		}
		return strings.Join(out, " ")
	}
	want := read()
	if err := j.remove(seq); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != want {
		t.Error("after taking a bookmark out other objects are shown")
	}
	if _, err := j.insert(k8sEntry{T: 300_000, Op: jBookmark, Text: "y"}); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != want {
		t.Error("after putting a bookmark in other objects are shown")
	}
	j.add(k8sNewEntry{k8sEntry{T: 3_000_000, Op: jDel, UID: "u1"}, nil})
	j.close()
	j = k8sTestJournal(t, j.dir)
	if n := len(j.moment(3_000_000).Items); n != 39 {
		t.Errorf("%d objects after opening it again", n)
	}
}
