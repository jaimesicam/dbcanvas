package main

import (
	"encoding/csv"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// k8stimeline.go: a window of the journal in a few words: the strip's marks and named bursts,
// and the line that says what happened while nobody looked.

// k8sStretch is something that happened over a stretch of the strip.
type k8sStretch struct {
	From int64  `json:"from"`
	To   int64  `json:"to"`
	N    int    `json:"n"` // changes in it
	Text string `json:"text"`
	Kind string `json:"kind"` // drain | cordon | rolling | scale | backup | restore | failover | switch | restarts | resize | created | deleted | burst
	Tone string `json:"tone,omitempty"`
	UID  string `json:"uid,omitempty"`
	Seq  int64  `json:"seq"` // its first change

	pods int    // drain: how many left
	ns   string // of the object
}

const (
	k8sBurstGap = 5 * 1000 // ms: changes closer than this belong together
	k8sBurstMin = 8        // fewer changes than this need no name of their own
)

func k8sIsChange(e *k8sEntry) bool { return e.Op == jAdd || e.Op == jMod || e.Op == jDel }

func (e *k8sEntry) change(keys ...string) *k8sChange {
	for i := range e.Changes {
		if slices.Contains(keys, e.Changes[i].Key) {
			return &e.Changes[i]
		}
	}
	return nil
}

func k8sSecs(ms int64) string {
	switch s := (ms + 500) / 1000; {
	case s < 1:
		return "1 s"
	case s < 120:
		return fmt.Sprintf("%d s", s)
	case s < 7200:
		return fmt.Sprintf("%d min", (s+30)/60)
	default:
		return fmt.Sprintf("%d h", (s+1800)/3600)
	}
}

func k8sTally(n int, one, many string) string { return fmt.Sprintf("%d %s", n, plural(n, one, many)) }

// k8sBefore is an object as it was before entry i, or nil.
func k8sBefore(j *k8sJournal, list []k8sEntry, i int) *k3dRawItem {
	for k := i - 1; k >= 0; k-- {
		if list[k].UID != list[i].UID {
			continue
		}
		if list[k].Op == jDel {
			return nil
		}
		if list[k].Len > 0 {
			return j.decoded(list[k])
		}
	}
	return nil
}

// k8sIsAsk says whether a kind is a request for a backup or a restore, not the schedule of them.
func k8sIsAsk(kind, what string) bool {
	k := strings.ToLower(kind)
	return strings.HasSuffix(k, what) && !strings.Contains(k, "schedule")
}

// k8sBurstsOf names what can be named between from and to. list is the whole journal up to to.
func k8sBurstsOf(j *k8sJournal, list []k8sEntry, from int64) []k8sStretch {
	start := sort.Search(len(list), func(i int) bool { return list[i].T >= from })
	var out []k8sStretch
	taken := make([]bool, len(list)) // changes a named burst accounts for
	// run extends from entry i while changes keep coming and says where it ends.
	run := func(i int, most int64) (end int, n int) {
		end = i
		for k := i; k < len(list); k++ {
			e := &list[k]
			if e.T-list[end].T > k8sBurstGap || e.T-list[i].T > most {
				break
			}
			if e.Quiet || !k8sIsChange(e) {
				continue
			}
			end, n = k, n+1
		}
		return end, n
	}
	claim := func(i, end int) {
		for k := i; k <= end; k++ {
			taken[k] = true
		}
	}
	one := func(e *k8sEntry, kind, text, tone string) {
		out = append(out, k8sStretch{From: e.T, To: e.T, N: 1, Text: text, Kind: kind, Tone: tone, UID: e.UID, Seq: e.Seq, ns: e.Namespace})
	}
	lastAsk := map[string]int64{} // backup, restore → when one last started: its Job is the same one
	restarts := map[string]int{}  // pod → its burst
	hadWriter := map[string]bool{}
	rolling := map[string]int{} // workload → its burst
	for i := start; i < len(list); i++ {
		e := &list[i]
		if e.Quiet || !k8sIsChange(e) {
			continue
		}
		kind := strings.ToLower(e.Kind)
		switch {
		case kind == "node" && e.Op == jMod:
			c := e.change("Scheduling", "spec.unschedulable")
			if c == nil {
				break
			}
			if c.To == "" || c.To == "false" {
				one(e, "cordon", e.Name+" takes new pods again", "")
				break
			}
			// Evictions follow a cordon within minutes; the budget may hold some of them up.
			end, pods, last := i, 0, e.T
			for k := i + 1; k < len(list) && list[k].T-last < 5*60*1000; k++ {
				d := &list[k]
				if d.UID == e.UID && d.change("Scheduling", "spec.unschedulable") != nil {
					break // it takes pods again: what goes later is not this drain
				}
				if d.Op != jDel || d.Kind != "Pod" {
					continue
				}
				if was := k8sBefore(j, list, k); was != nil && k3dStateOf(*was).Node == e.Name {
					end, last = k, d.T
					pods++
				}
			}
			if pods == 0 {
				one(e, "cordon", e.Name+" cordoned: no new pods go there", toneWarn)
				break
			}
			end, _ = run(end, 30*1000)
			n := 0
			for k := i; k <= end; k++ {
				if !list[k].Quiet && k8sIsChange(&list[k]) {
					n++
				}
			}
			claim(i, end)
			out = append(out, k8sStretch{From: e.T, To: list[end].T, N: n, Kind: "drain", Tone: toneWarn, UID: e.UID, Seq: e.Seq, pods: pods,
				Text: fmt.Sprintf("%s drained: %s in %s", e.Name, k8sTally(n, "change", "changes"), k8sSecs(list[end].T-e.T))})
		case e.Op == jAdd && (k8sIsAsk(kind, "backup") || (kind == "job" && k8sNamesBackup(e.Name))):
			if t, had := lastAsk["backup"]; !had || kind != "job" || e.T-t > 3*60*1000 {
				one(e, "backup", "backup started", "")
			}
			lastAsk["backup"] = e.T
		case e.Op == jAdd && k8sIsAsk(kind, "restore"):
			lastAsk["restore"] = e.T
			one(e, "restore", "restore started", "")
		case e.Op == jMod && (k8sIsAsk(kind, "backup") || k8sIsAsk(kind, "restore")):
			what := "backup"
			if k8sIsAsk(kind, "restore") {
				what = "restore"
			}
			if c := e.change("state", "State", "phase", "Phase", "status.state", "status.phase"); c != nil {
				switch {
				case k8sFailed(c.To) && !k8sFailed(c.From):
					one(e, what, what+" failed", toneBad)
				case k8sFinished(c.To) && !k8sFinished(c.From):
					one(e, what, what+" finished", "")
				}
			}
		case e.Op == jMod && (kind == "statefulset" || kind == "deployment" || kind == "daemonset"):
			if c := e.change("spec.replicas"); c != nil {
				one(e, "scale", fmt.Sprintf("%s scaled %s → %s", e.Name, orDefault(c.From, "0"), orDefault(c.To, "0")), "")
			}
			for _, c := range e.Changes {
				if !strings.HasPrefix(c.Key, "spec.template") {
					continue
				}
				if k, had := rolling[e.UID]; had && e.T-out[k].To < 5*60*1000 {
					break // the same roll-out, asked for in two writes
				}
				rolling[e.UID] = len(out)
				one(e, "rolling", e.Name+": rolling update", "")
				break
			}
		case kind == "persistentvolumeclaim" && e.Op == jMod && e.change("spec.resources.requests.storage") != nil:
			c := e.change("spec.resources.requests.storage")
			one(e, "resize", fmt.Sprintf("%s resized %s → %s", e.Name, c.From, c.To), "")
		case kind == "pod" && e.Op == jMod && e.change("Restarts") != nil:
			c := e.change("Restarts")
			was, _ := strconv.Atoi(c.From)
			now, _ := strconv.Atoi(c.To)
			if now <= was {
				break
			}
			k, had := restarts[e.UID]
			if !had || e.T-out[k].To > 10*60*1000 {
				k = len(out)
				restarts[e.UID] = k
				one(e, "restarts", "", toneWarn)
				out[k].N = 0
			}
			out[k].N += now - was
			out[k].To = e.T
			out[k].Text = e.Name + " restarted"
			if out[k].N > 1 {
				out[k].Text += fmt.Sprintf(" %d times", out[k].N)
			}
		case e.Op == jMod && k8sWriterChange(e) != nil:
			c := k8sWriterChange(e)
			if c.From != "none" && c.From != "" {
				hadWriter[e.UID+c.Key] = true
			}
			if c.To == "none" {
				one(e, "failover", e.Name+": no member takes writes", toneBad)
			} else if (c.From == "none" || c.From == "") && !hadWriter[e.UID+c.Key] {
				one(e, "failover", fmt.Sprintf("%s: writes go to %s", e.Name, c.To), "")
			} else {
				one(e, "failover", fmt.Sprintf("%s: writes moved to %s", e.Name, c.To), toneWarn)
			}
		case (e.Op == jAdd || e.Op == jDel) && k8sDatabaseKind[e.Kind]:
			if e.Op == jAdd {
				one(e, "created", e.Name+" created", "")
			} else {
				one(e, "deleted", e.Name+" deleted", toneWarn)
			}
		}
		// A roll-out lasts as long as its pods are being replaced.
		if kind == "pod" && (e.Op == jDel || e.Op == jAdd) {
			for uid, k := range rolling {
				w := &out[k]
				name := strings.TrimSuffix(w.Text, ": rolling update")
				if e.T-w.To < 10*60*1000 && strings.HasPrefix(e.Name, name+"-") && w.UID == uid {
					w.To, w.N = e.T, w.N+1
				}
			}
		}
	}
	// What is left and dense gets a line of its own, by what it mostly was.
	for i := start; i < len(list); i++ {
		if taken[i] || list[i].Quiet || !k8sIsChange(&list[i]) {
			continue
		}
		end, _ := run(i, 5*60*1000)
		var es []k8sEntry
		for k := i; k <= end; k++ {
			if !taken[k] && !list[k].Quiet && k8sIsChange(&list[k]) {
				es = append(es, list[k])
			}
		}
		if len(es) >= k8sBurstMin && !k8sNamedIn(out, list[i].T, list[end].T) {
			out = append(out, k8sStretch{From: es[0].T, To: es[len(es)-1].T, N: len(es), Kind: "burst", Seq: es[0].Seq,
				Text: fmt.Sprintf("%s: %s in %s", k8sMostly(es), k8sTally(len(es), "change", "changes"), k8sSecs(es[len(es)-1].T-es[0].T))})
		}
		i = end
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].From < out[j].From })
	return k8sOneStretch(out)
}

// k8sOneStretch leaves one stretch where two would begin at the same moment about the same thing:
// one write that did two things, and a dense stretch that begins in the second of a named one.
func k8sOneStretch(in []k8sStretch) []k8sStretch {
	out := []k8sStretch{}
	for _, b := range in {
		joined := false
		for i := len(out) - 1; i >= 0 && b.From-out[i].From < 1000 && !joined; i-- {
			a := &out[i]
			switch {
			case a.Seq == b.Seq && a.UID == b.UID && a.UID != "":
				name, _, _ := strings.Cut(b.Text, ": ")
				a.Text += ", " + strings.TrimPrefix(b.Text, name+": ")
				a.N, a.To = max(a.N, b.N), max64(a.To, b.To)
				if a.Tone == "" {
					a.Tone = b.Tone
				}
			case (a.Kind == "burst") != (b.Kind == "burst"):
				named, dense := *a, b
				if a.Kind == "burst" {
					named, dense = b, *a
				}
				if named.To < dense.To {
					named.Text += fmt.Sprintf("; %s in %s", k8sTally(dense.N, "change", "changes"), k8sSecs(dense.To-dense.From))
				}
				named.N, named.To = max(named.N, dense.N), max64(named.To, dense.To)
				*a = named
			default:
				continue
			}
			joined = true
		}
		if !joined {
			out = append(out, b)
		}
	}
	return out
}

// k8sDatabaseKind lists the custom resources that are a whole cluster.
var k8sDatabaseKind = map[string]bool{"PerconaXtraDBCluster": true, "PerconaServerMySQL": true, "PerconaServerMongoDB": true,
	"PerconaPGCluster": true, "PostgresCluster": true, "Cluster": true, "DatabaseCluster": true}

func k8sNamesBackup(job string) bool {
	return strings.HasPrefix(job, "xb-") || strings.Contains(job, "backup") && !strings.Contains(job, "restore")
}

func k8sFinished(state string) bool {
	switch strings.ToLower(state) {
	case "succeeded", "ready", "completed", "complete", "done":
		return true
	}
	return false
}

func k8sFailed(state string) bool {
	s := strings.ToLower(state)
	return strings.Contains(s, "fail") || strings.Contains(s, "error")
}

func k8sWriterChange(e *k8sEntry) *k8sChange {
	for i := range e.Changes {
		if k := e.Changes[i].Key; k == "Writer" || strings.HasPrefix(k, "Writer of ") {
			return &e.Changes[i]
		}
	}
	return nil
}

// k8sNamedIn says whether a dense stretch already has a name that covers most of it.
func k8sNamedIn(out []k8sStretch, from, to int64) bool {
	for _, b := range out {
		if b.Kind == "drain" && b.From <= to && b.To >= from {
			return true
		}
		if (b.Kind == "created" || b.Kind == "deleted" || b.Kind == "rolling") && b.From <= to && b.To >= from-k8sBurstGap {
			return true
		}
	}
	return false
}

// k8sMostly describes a set of changes by its two largest parts.
func k8sMostly(es []k8sEntry) string {
	type part struct{ op, kind string }
	uids := map[part]map[string]bool{}
	for _, e := range es {
		p := part{e.Op, e.Kind}
		if uids[p] == nil {
			uids[p] = map[string]bool{}
		}
		uids[p][e.UID] = true
	}
	var parts []part
	for p := range uids {
		parts = append(parts, p)
	}
	sort.Slice(parts, func(i, j int) bool {
		a, b := parts[i], parts[j]
		if la, lb := len(uids[a]), len(uids[b]); la != lb {
			return la > lb
		}
		return a.op+a.kind < b.op+b.kind
	})
	verb := map[string]string{jAdd: "created", jMod: "changed", jDel: "deleted"}
	var out []string
	for _, p := range parts[:min(2, len(parts))] {
		n := len(uids[p])
		out = append(out, k8sTally(n, p.kind, k8sPlural(p.kind))+" "+verb[p.op])
	}
	return strings.Join(out, ", ")
}

func k8sPlural(kind string) string {
	switch {
	case strings.HasSuffix(kind, "s"):
		return kind + "es"
	case strings.HasSuffix(kind, "y"):
		return strings.TrimSuffix(kind, "y") + "ies"
	}
	return kind + "s"
}

// k8sWithOperations adds the operations the board recognised and the names above missed.
func k8sWithOperations(in []k8sStretch, ops []k8sOperation, list []k8sEntry, from, to int64) []k8sStretch {
	for _, op := range ops {
		end := op.Ended
		if end == 0 {
			end = to
		}
		if op.Since > to || end < from || op.Since == 0 {
			continue
		}
		known := false
		for _, b := range in {
			near := b.From-op.Since < 2*60*1000 && op.Since-b.From < 2*60*1000
			if near && b.Kind != "burst" && (b.UID == op.UID || slices.Contains(op.UIDs, b.UID)) {
				known = true
			}
		}
		if known {
			continue
		}
		b := k8sStretch{From: op.Since, To: min64(end, to), Kind: op.Kind, UID: op.UID, Text: op.Title}
		if !op.Seen {
			b.Text = "looks like: " + b.Text
		}
		if op.Failed {
			b.Tone = toneBad
		}
		touched := map[string]bool{op.UID: true}
		for _, u := range op.UIDs {
			touched[u] = true
		}
		for i := range list {
			if e := &list[i]; e.T >= b.From && e.T <= b.To && k8sIsChange(e) && !e.Quiet && touched[e.UID] {
				if b.N == 0 {
					b.Seq = e.Seq
				}
				b.N++
			}
		}
		in = append(in, b)
	}
	sort.SliceStable(in, func(i, j int) bool { return in[i].From < in[j].From })
	return k8sOneStretch(in)
}

// k8sSaidByOperations lets the stretches say what the operations know: a drain that goes on is not
// over, and a writer that moved in an update or a restore is no failover. Only a move that the
// operations call one is.
func k8sSaidByOperations(in []k8sStretch, ops []k8sOperation) {
	during := map[string]string{k8sOpUpdate: "the update", k8sOpVersion: "the update", k8sOpRestore: "the restore"}
	for i := range in {
		b := &in[i]
		if b.Kind == "drain" {
			for k := range ops {
				if op := &ops[k]; op.Kind == k8sOpDrain && op.UID == b.UID && op.Ended == 0 && op.Since-b.From < 2000 && b.From-op.Since < 2000 {
					b.Text = strings.Replace(b.Text, " drained: ", " is being drained: ", 1)
				}
			}
		}
		if b.Kind != "failover" {
			continue
		}
		within := func(op *k8sOperation, after int64) bool {
			return b.From >= op.Since-2000 && (op.Ended == 0 || b.From <= op.Ended+after)
		}
		real, part := false, ""
		for k := range ops {
			op := &ops[k]
			real = real || op.Kind == k8sOpFailover && op.UID == b.UID && within(op, 2000)
			if w := during[op.Kind]; w != "" && op.Namespace == b.ns && within(op, 20_000) {
				part = " during " + w
			}
		}
		if !real {
			b.Kind, b.Tone, b.Text = "switch", "", b.Text+part
		}
	}
}

// k8sFirstLook is the time up to which the journal only says what was there already.
func k8sFirstLook(list []k8sEntry) int64 {
	if len(list) == 0 || list[0].Op != jBase {
		return 0
	}
	return list[0].T
}

// k8sQuietText counts what is folded: "34 scheduling retries and 3 lease updates".
func k8sQuietText(list []k8sEntry, from, first int64) (int, string) {
	names := [][2]string{{"scheduling retry", "scheduling retries"}, {"repeated event", "repeated events"}, {"lease update", "lease updates"}, {"small status update", "small status updates"}}
	n := make([]int, len(names))
	for i := range list {
		e := &list[i]
		if !e.Quiet || e.T < from || (e.Op == jEvent && e.T == first) {
			continue
		}
		switch {
		case e.Op == jEvent && e.Event != nil && e.Event.Reason == "FailedScheduling":
			n[0]++
		case e.Op == jEvent:
			n[1]++
		case e.Kind == "Lease":
			n[2]++
		default:
			n[3]++
		}
	}
	sum := 0
	var parts []string
	for i, c := range n {
		if sum += c; c > 0 {
			parts = append(parts, k8sTally(c, names[i][0], names[i][1]))
		}
	}
	return sum, vsJoinAnd(parts)
}

type k8sBucket struct {
	T      int64  `json:"t"`
	Add    int    `json:"add"`
	Mod    int    `json:"mod"`
	Del    int    `json:"del"`
	Tone   int    `json:"tone"` // changes that changed a colour
	Events int    `json:"events"`
	Worst  string `json:"worst"`
}
type k8sGap struct {
	From int64  `json:"from"`
	To   int64  `json:"to"`
	Text string `json:"text"`
}
type k8sTimeline struct {
	From     int64        `json:"from"`
	To       int64        `json:"to"`
	BucketMs int64        `json:"bucketMs"`
	Buckets  []k8sBucket  `json:"buckets"`
	Bursts   []k8sStretch `json:"bursts"`
	Gaps     []k8sGap     `json:"gaps"`
	Marks    []k8sEntry   `json:"marks"`
	Quiet    struct {
		N    int    `json:"n"`
		Text string `json:"text"`
	} `json:"quiet"`
}

// k8sTimelineOf reads the window from..to (0: open) into n buckets.
func k8sTimelineOf(j *k8sJournal, operator, namespace string, from, to int64, n int) *k8sTimeline {
	v := &k8sTimeline{Buckets: []k8sBucket{}, Bursts: []k8sStretch{}, Gaps: []k8sGap{}, Marks: []k8sEntry{}}
	all := j.all()
	if len(all) == 0 {
		return v
	}
	first, last := all[0].T, all[len(all)-1].T
	if from <= 0 {
		from = first
	}
	if to <= 0 {
		to = last
	}
	if to < from {
		to = from
	}
	v.From, v.To = from, to
	v.BucketMs = max64(1, (to-from)/int64(n)+1)
	for i := 0; i < n; i++ {
		v.Buckets = append(v.Buckets, k8sBucket{T: from + int64(i)*v.BucketMs})
	}
	stop := sort.Search(len(all), func(i int) bool { return all[i].T > to })
	list := all[:stop:stop]
	for i := range all {
		e := &all[i]
		if e.saysMoment() {
			if t := e.moment(); t >= from && t <= to {
				v.Marks = append(v.Marks, *e)
			}
			continue
		}
		if e.Op == jGap {
			if e.T <= to && e.Until >= from {
				v.Gaps = append(v.Gaps, k8sGap{max64(e.T, from), min64(e.Until, to), orDefault(e.Text, "not watched")})
			}
			continue
		}
		if e.T < from || e.T > to || e.Quiet || e.Op == jBase {
			continue
		}
		b := &v.Buckets[(e.T-from)/v.BucketMs]
		switch e.Op {
		case jAdd:
			b.Add++
		case jMod:
			b.Mod++
		case jDel:
			b.Del++
		case jEvent:
			b.Events++
			continue
		}
		if e.Op != jDel && e.Tone != e.WasTone && (e.Tone == toneBad || (e.Tone == toneWarn && b.Worst == "")) {
			b.Worst = e.Tone
		}
		if e.Op == jMod && e.Tone != e.WasTone {
			b.Tone++
		}
	}
	sort.SliceStable(v.Marks, func(a, b int) bool { return v.Marks[a].moment() < v.Marks[b].moment() })
	v.Bursts = append(v.Bursts, k8sBurstsOf(j, list, from)...)
	m := j.moment(to)
	m.Operator, m.Namespace = operator, namespace
	ops := k8sOperationsWithin(m, time.Duration(to-from)*time.Millisecond)
	k8sSaidByOperations(v.Bursts, ops)
	v.Bursts = k8sWithOperations(v.Bursts, ops, list, from, to)
	v.Quiet.N, v.Quiet.Text = k8sQuietText(list, from, k8sFirstLook(all))
	return v
}

func (a *App) handleK8sSummary(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	n := int(k8sAt(r, "n"))
	if n <= 0 {
		n = 240
	}
	n = min(n, 2000)
	j := s.Journal()
	if j == nil {
		j = &k8sJournal{}
	}
	writeJSON(w, http.StatusOK, k8sTimelineOf(j, s.Operator, s.Namespace, k8sAt(r, "from"), k8sAt(r, "to"), n))
}

// ---------------------------------------------------------------- while you were away

type k8sAway struct {
	Since   int64     `json:"since"`
	To      int64     `json:"to"`
	N       int       `json:"n"`
	Text    string    `json:"text"`
	Parts   []string  `json:"parts"`
	First   *k8sEntry `json:"first"`
	Partial bool      `json:"partial,omitempty"` // the recording starts later than that
}

func k8sAwayOf(j *k8sJournal, since int64) *k8sAway {
	all := j.all()
	v := &k8sAway{Since: since, To: since, Parts: []string{}}
	if len(all) == 0 {
		return v
	}
	v.To = all[len(all)-1].T
	v.Partial = since < all[0].T
	after := since + 1
	start := sort.Search(len(all), func(i int) bool { return all[i].T >= after })
	deleted, created, objects := 0, 0, map[string]bool{}
	var unwatched int64
	for i := start; i < len(all); i++ {
		e := &all[i]
		if e.Op == jGap {
			unwatched += e.Until - max64(e.T, since)
		}
		if e.Quiet || !k8sIsChange(e) {
			continue
		}
		if v.First == nil {
			x := *e
			v.First = &x
		}
		v.N++
		objects[e.UID] = true
		if e.Kind == "Pod" {
			switch e.Op {
			case jDel:
				deleted++
			case jAdd:
				created++
			}
		}
	}
	if v.N == 0 {
		if unwatched > 0 {
			v.Parts = append(v.Parts, "not watched for "+k8sSecs(unwatched))
			v.Text = v.Parts[0]
		}
		return v
	}
	say := func(n int, one, many string) {
		if n > 0 {
			v.Parts = append(v.Parts, k8sTally(n, one, many))
		}
	}
	count := map[string]int{}
	restarted := map[string]bool{}
	for _, b := range k8sBurstsOf(j, all, after) {
		key := b.Kind
		if b.Kind == "backup" || b.Kind == "restore" {
			_, how, _ := strings.Cut(b.Text, " ")
			key += " " + how
		}
		if b.Kind == "cordon" && b.Tone == "" {
			key = "uncordon"
		}
		if b.Kind == "restarts" {
			restarted[b.UID] = true
		}
		count[key]++
	}
	unplaced, bad := 0, 0
	m := j.moment(v.To)
	for i := range m.Items {
		it := &m.Items[i]
		if !objects[k8sUID(it)] {
			continue // as it was before
		}
		o := k3dStateOf(*it)
		if it.Kind == "Pod" && k8sPropOf(&o, "Unschedulable") != "" {
			unplaced++
		} else if o.Tone == toneBad {
			bad++
		}
	}
	// The writer also moves in every rolling update and restore, because the operator moves it.
	failovers := 0
	for _, op := range k8sOperationsWithin(m, time.Duration(v.To-since+1)*time.Millisecond) {
		if op.Kind == k8sOpFailover && op.Since > since {
			failovers++
		}
	}
	say(failovers, "failover", "failovers")
	say(count["drain"], "node drained", "nodes drained")
	say(count["cordon"], "node cordoned", "nodes cordoned")
	say(count["uncordon"], "node takes pods again", "nodes take pods again")
	say(count["created"], "database cluster created", "database clusters created")
	say(count["deleted"], "database cluster deleted", "database clusters deleted")
	say(deleted, "pod deleted", "pods deleted")
	say(unplaced, "pod cannot be placed", "pods cannot be placed")
	say(bad, "object is broken now", "objects are broken now")
	say(len(restarted), "pod restarted", "pods restarted")
	say(count["rolling"], "rolling update", "rolling updates")
	say(count["scale"], "workload scaled", "workloads scaled")
	say(count["resize"], "volume resized", "volumes resized")
	for _, k := range []string{"backup", "restore"} {
		for _, how := range []string{"started", "finished", "failed"} {
			say(count[k+" "+how], k+" "+how, k+"s "+how)
		}
	}
	if created > deleted {
		say(created-deleted, "pod added", "pods added")
	}
	if len(v.Parts) == 0 {
		v.Parts = append(v.Parts, k8sTally(v.N, "change", "changes")+" to "+k8sTally(len(objects), "object", "objects"))
	}
	if unwatched > 0 {
		v.Parts = append(v.Parts, "not watched for "+k8sSecs(unwatched))
	}
	v.Text = strings.Join(v.Parts, ", ")
	return v
}

func k8sPropOf(o *k3dStateObj, key string) string {
	for _, p := range o.Props {
		if p.Key == key {
			return p.Value
		}
	}
	return ""
}

func (a *App) handleK8sAway(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	j := s.Journal()
	if j == nil {
		j = &k8sJournal{}
	}
	writeJSON(w, http.StatusOK, k8sAwayOf(j, k8sAt(r, "since")))
}

// k8sMarkCapture puts a capture on the strip of a cluster that is being recorded.
func (a *App) k8sMarkCapture(d k8sDump) {
	w := k8sWatchRunning(fmt.Sprintf("live:%d/%s", d.StackID, d.FrameID))
	if w == nil {
		return
	}
	at, err := time.Parse(time.RFC3339, d.CapturedAt)
	if err != nil {
		at = time.Now()
	}
	w.mark(k8sEntry{T: at.UnixMilli(), Op: jMark, Text: "Capture taken for Operator Summary", ByText: "DBCanvas", Ref: fmt.Sprintf("dump:%d", d.ID)})
}

// ---------------------------------------------------------------- the journal as a table

// k8sEntryFilter is what ?from=&to=&uid=&kind=&quiet=1 ask of the journal.
func k8sEntryFilter(j *k8sJournal, r *http.Request) []k8sEntry {
	q := r.URL.Query()
	quiet, uid, kind := q.Get("quiet") == "1", q.Get("uid"), q.Get("kind")
	out := []k8sEntry{}
	for _, e := range j.between(k8sAt(r, "from"), k8sAt(r, "to")) {
		if (e.Quiet && !quiet) || (uid != "" && e.UID != uid) || (kind != "" && !strings.EqualFold(kind, e.Kind)) || (e.Op == jBase && uid == "") {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (a *App) handleK8sEntriesCSV(w http.ResponseWriter, r *http.Request) {
	s, j, ok := a.k8sTimed(w, r)
	if !ok {
		return
	}
	name := caseSlug(s.Label)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", orDefault(name, "cluster")+"-journal.csv"))
	k8sWriteCSV(w, k8sEntryFilter(j, r))
}

func k8sWriteCSV(w io.Writer, list []k8sEntry) {
	c := csv.NewWriter(w)
	c.Write([]string{"time (UTC)", "operation", "kind", "namespace", "name", "what changed", "state before", "state after", "changed by", "folded"})
	// A spreadsheet runs a cell that starts like a formula.
	safe := func(s string) string {
		if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
			return "'" + s
		}
		return s
	}
	for i := range list {
		e := &list[i]
		folded := ""
		if e.Quiet {
			folded = "yes"
		}
		what := k8sEntryWords(e)
		if e.Op == jGap {
			what += " until " + time.UnixMilli(e.Until).UTC().Format("2006-01-02 15:04:05")
		}
		c.Write([]string{time.UnixMilli(e.moment()).UTC().Format("2006-01-02 15:04:05.000"), e.Op, e.Kind, e.Namespace, safe(e.Name),
			safe(what), e.WasTone, e.Tone, safe(orDefault(e.ByText, e.By)), folded})
	}
	c.Flush()
}
