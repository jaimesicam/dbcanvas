package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// k8slogs.go: one stream in time order from many containers, the cluster's events and the
// changes the recording holds.
//
// The API server can only be asked for a log from a time on, never up to one. A page is
// therefore read from some time before it, keeping the end; when that is not enough the read
// starts further back. The kubelet keeps about 10 MB per container, so even the whole log is a
// short read. A page never splits rows of the same nanosecond, so its first and last time are
// all the next page needs to know.

const (
	k8sLogSources  = 40
	k8sLogAtOnce   = 8
	k8sLogLimit    = 500
	k8sLogLimitMax = 5000
	k8sLogKeep     = 64 << 20 // text kept for one answer, over all its sources
	k8sLogRead     = 48 << 20 // read from one container for one answer
	k8sLogPatience = 25 * time.Second
	k8sLogTimeFmt  = "2006-01-02T15:04:05.000000000Z07:00"
)

type k8sLogNote struct {
	Src  string `json:"src,omitempty"`
	Code string `json:"code"`
	Text string `json:"text"`
}

// k8sLogSrc is one container's log, or one file of a pod in a capture.
type k8sLogSrc struct {
	Key       string
	NS, Pod   string
	Container string // the file's path on a capture
	Prev      bool
}

func k8sParseLogSrc(key string, file bool) (k8sLogSrc, error) {
	s := k8sLogSrc{Key: key}
	rest := key
	if !file {
		rest, s.Prev = strings.CutSuffix(key, ":previous")
	}
	p := strings.SplitN(rest, "/", 3)
	bad := fmt.Errorf("%q is not a source: <namespace>/<pod>/<container>", k3dShortWant(key))
	if len(p) != 3 || !k3dDNSSubdomain.MatchString(p[0]) || !k3dDNSSubdomain.MatchString(p[1]) || p[2] == "" {
		return s, bad
	}
	if (!file && !k3dDNSSubdomain.MatchString(p[2])) || strings.Contains(p[2], "..") {
		return s, bad
	}
	s.NS, s.Pod, s.Container = p[0], p[1], p[2]
	return s, nil
}

// k8sLogQuery is what a caller asks for.
type k8sLogQuery struct {
	Sources         []k8sLogSrc
	From, To        int64 // ns, both included; 0 open
	Before, After   int64 // ns, neither included; 0 none
	Around          int64 // ns
	Limit           int
	Level           string
	Match           func(string) bool // nil: every line
	Events, Changes bool
	Quiet           bool
	Scope           string // related | ns | all
	UIDs            []string
	TooMany         int
}

func (q *k8sLogQuery) keeps(r *k8sLogRow) bool {
	return k8sLevelRank[r.Level] >= k8sLevelRank[q.Level]
}

func k8sLogTime(q url.Values, name string) (int64, error) {
	v := strings.TrimSpace(q.Get(name))
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s is a time in milliseconds or a cursor", name)
	}
	if n < 1e15 {
		n *= 1e6 // a cursor is in nanoseconds, a time in milliseconds
	}
	return n, nil
}

func k8sParseLogQuery(v url.Values, file bool) (*k8sLogQuery, error) {
	q := &k8sLogQuery{Limit: k8sLogLimit, Scope: orDefault(v.Get("scope"), "ns"), Events: v.Get("events") == "1",
		Changes: v.Get("changes") == "1", Quiet: v.Get("quiet") == "1"}
	seen := map[string]bool{}
	for _, k := range strings.Split(v.Get("sources"), ",") {
		if k = strings.TrimSpace(k); k == "" || seen[k] {
			continue
		}
		seen[k] = true
		s, err := k8sParseLogSrc(k, file)
		if err != nil {
			return nil, err
		}
		if len(q.Sources) == k8sLogSources {
			q.TooMany++
			continue
		}
		q.Sources = append(q.Sources, s)
	}
	var err error
	for name, p := range map[string]*int64{"from": &q.From, "to": &q.To, "before": &q.Before, "after": &q.After, "around": &q.Around} {
		if *p, err = k8sLogTime(v, name); err != nil {
			return nil, err
		}
	}
	if q.To > 0 && len(v.Get("to")) < 16 {
		q.To += 999_999 // the whole of that millisecond
	}
	if n, err := strconv.Atoi(v.Get("limit")); err == nil && n > 0 {
		q.Limit = min(n, k8sLogLimitMax)
	}
	switch l := v.Get("level"); l {
	case "", "all", k8sLevelDebug:
	case k8sLevelInfo, k8sLevelWarn, k8sLevelError:
		q.Level = l
	default:
		return nil, errors.New("level is warn or error")
	}
	switch q.Scope {
	case "related", "ns", "all":
	default:
		return nil, errors.New("scope is related, ns or all")
	}
	for _, u := range strings.Split(v.Get("uids"), ",") {
		if u = strings.TrimSpace(u); u != "" {
			q.UIDs = append(q.UIDs, u)
		}
	}
	if s := v.Get("q"); len(s) > 2 && strings.HasPrefix(s, "/") && strings.HasSuffix(s, "/") {
		re, err := regexp.Compile("(?i)" + s[1:len(s)-1])
		if err != nil {
			return nil, fmt.Errorf("the search is not a regular expression: %v", err)
		}
		q.Match = re.MatchString
	} else if s != "" {
		s = strings.ToLower(s)
		q.Match = func(l string) bool { return strings.Contains(strings.ToLower(l), s) }
	}
	return q, nil
}

// k8sLogSpan is one read: the rows with lo < ns < hi, from the end or from the start.
type k8sLogSpan struct {
	lo, hi int64 // neither included; 0 open
	back   bool  // keep the newest
	limit  int
}

// spans turns the question into the reads that answer it.
func (q *k8sLogQuery) spans() []k8sLogSpan {
	lo, hi := int64(0), int64(0)
	if q.From > 0 {
		lo = q.From - 1
	}
	if q.To > 0 {
		hi = q.To + 1
	}
	switch {
	case q.Around > 0:
		half := max(1, q.Limit/2)
		return []k8sLogSpan{{lo, q.Around, true, half}, {q.Around - 1, hi, false, half}}
	case q.Before > 0:
		if hi == 0 || q.Before < hi {
			hi = q.Before
		}
		return []k8sLogSpan{{lo, hi, true, q.Limit}}
	case q.After > 0:
		return []k8sLogSpan{{max64(lo, q.After), hi, false, q.Limit}}
	}
	return []k8sLogSpan{{lo, hi, q.From == 0, q.Limit}}
}

// ---------------------------------------------------------------- what a read keeps

// k8sLogBox holds the rows of one source that belong to a page: the newest or the oldest of
// them, up to the limit and a share of the memory.
type k8sLogBox struct {
	sp     k8sLogSpan
	q      *k8sLogQuery
	src    k8sLogSrc
	rd     *k8sLogReader
	maxLen int

	pend   []*k8sLogRow // not yet judged
	rows   []*k8sLogRow
	size   int
	more   bool // there are rows past the kept ones, on the far side
	full   bool // for memory, not for the limit
	enough bool // reading from the start: nothing further is wanted
	lastNS int64
	k      int
	seen   int   // lines in the span, whatever the filter says
	first  int64 // of the whole read
}

// add takes the next line. It returns false when nothing further is wanted.
func (b *k8sLogBox) add(ns int64, text string, approx bool) bool {
	if b.first == 0 {
		b.first = ns
	}
	if ns != b.lastNS {
		b.lastNS, b.k = ns, 0
	} else {
		b.k++
	}
	if b.sp.lo > 0 && ns <= b.sp.lo {
		return true
	}
	if b.sp.hi > 0 && ns >= b.sp.hi {
		return false
	}
	b.seen++
	// With a level asked for, every line is read first: a stack trace takes the level of the line
	// above it. Without one, a line that does not match costs nothing more.
	if b.q.Level == "" && b.q.Match != nil && !(b.q.Match(text) && b.q.Match(k8sMaskLine(text))) {
		return !b.enough
	}
	text, cut := k8sCutLine(text)
	b.pend = append(b.pend, &k8sLogRow{ID: b.src.Key + "@" + strconv.FormatInt(ns, 10) + "." + strconv.Itoa(b.k), T: float64(ns) / 1e6,
		Src: b.src.Key, Kind: "log", Text: text, Cut: cut, Approx: approx, NS: b.src.NS, Name: b.src.Pod, ObjKind: "Pod", ns: ns, n: b.seen})
	if b.q.Level == "" || len(b.pend) >= 1000 {
		b.settle()
	}
	return !b.enough
}

// settle judges the pending rows and keeps what belongs.
func (b *k8sLogBox) settle() {
	if len(b.pend) == 0 {
		return
	}
	rows := b.pend
	b.pend = nil
	if b.q.Level != "" {
		b.rd.fill(rows)
		kept := rows[:0]
		for _, r := range rows {
			if b.q.keeps(r) && (b.q.Match == nil || b.q.Match(r.Text)) {
				kept = append(kept, r)
			}
		}
		rows = kept
	}
	for _, r := range rows {
		if b.enough {
			return
		}
		if !b.sp.back && len(b.rows) > 0 && r.ns != b.rows[len(b.rows)-1].ns && (len(b.rows) >= b.sp.limit || b.size > b.maxLen) {
			b.more, b.enough = true, true
			b.full = b.full || b.size > b.maxLen
			return
		}
		b.rows = append(b.rows, r)
		b.size += len(r.Text) + 300
	}
	if b.sp.back {
		for len(b.rows) > b.sp.limit || (b.size > b.maxLen && len(b.rows) > 1) {
			// Everything of the oldest time goes together.
			i := 0
			for i < len(b.rows) && b.rows[i].ns == b.rows[0].ns {
				b.size -= len(b.rows[i].Text) + 300
				i++
			}
			if i == len(b.rows) || (len(b.rows)-i < b.sp.limit && b.size <= b.maxLen && len(b.rows) > b.sp.limit) {
				// One time holds more rows than a page: it is kept whole.
				for _, r := range b.rows[:i] {
					b.size += len(r.Text) + 300
				}
				return
			}
			b.full = b.full || (len(b.rows) <= b.sp.limit)
			b.rows, b.more = b.rows[i:], true
		}
	}
}

// ---------------------------------------------------------------- reading a running container

// k8sLogPath is the API server's address of one container's log.
func k8sLogPath(s k8sLogSrc, v url.Values) string {
	v.Set("container", s.Container)
	v.Set("timestamps", "true")
	if s.Prev {
		v.Set("previous", "true")
	}
	return "/api/v1/namespaces/" + s.NS + "/pods/" + s.Pod + "/log?" + v.Encode()
}

// k8sEachLine hands every line of a log to f until it refuses one. A line longer than anybody
// reads is cut while it is read. stray gets lines that carry no time: the kubelet's own words.
func k8sEachLine(body io.Reader, limit int64, f func(ns int64, text string) bool, stray func(string)) (capped bool, err error) {
	br := bufio.NewReaderSize(body, 64<<10)
	var read int64
	var line []byte
	for {
		part, err := br.ReadSlice('\n')
		read += int64(len(part))
		if len(line) <= k8sLogLineMax+64 {
			line = append(line, part...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if len(line) > 0 {
			s := strings.TrimRight(string(line), "\r\n")
			line = line[:0]
			at, text, _ := strings.Cut(s, " ")
			if t, terr := time.Parse(time.RFC3339Nano, at); terr == nil {
				if !f(t.UnixNano(), text) {
					return false, nil
				}
			} else if s != "" {
				stray(s)
			}
		}
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return false, err
		}
		if read > limit {
			return true, nil
		}
	}
}

// k8sLogResult is what one source gave.
type k8sLogResult struct {
	box   *k8sLogBox
	state string
	notes []k8sLogNote
	whole bool // the log was read from its first line
	endAt int64
}

func (r *k8sLogResult) note(src, code, text string) {
	r.notes = append(r.notes, k8sLogNote{src, code, text})
}

// k8sLogErr puts the API server's refusal in words. The codes are the ones of the notes.
func k8sLogErr(s k8sLogSrc, err error) (state, code, text string) {
	msg := k8sPlainErr(err)
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "previous terminated container"), s.Prev && strings.Contains(low, "unable to retrieve container logs"):
		return "gone", "no-previous", s.Container + " in " + s.Pod + " has no earlier run whose log is still held."
	case strings.Contains(low, "is waiting to start"):
		why := msg[strings.Index(low, "is waiting to start")+len("is waiting to start"):]
		return "waiting", "waiting", s.Container + " in " + s.Pod + " has not started yet" + orDefault(strings.TrimRight(why, "."), "") + "."
	case k8sAPICode(err) == 404 && strings.Contains(low, "pods "):
		return "gone", "gone", s.Pod + " is not in the cluster any more, and Kubernetes drops a pod's log with the pod."
	case strings.Contains(low, "is not valid for pod"):
		return "gone", "gone", s.Pod + " has no container named " + s.Container + "."
	case k8sAPICode(err) == 401 || k8sAPICode(err) == 403:
		return "failed", "failed", "This access to the cluster may not read the logs of " + s.Pod + "."
	case errors.Is(err, context.DeadlineExceeded):
		return "failed", "failed", "The log of " + s.Pod + " / " + s.Container + " did not arrive in time."
	}
	return "failed", "failed", "The log of " + s.Pod + " / " + s.Container + " cannot be read: " + msg
}

// k8sContRun is what a pod's status says of one container.
type k8sContRun struct {
	Found    bool
	State    string // running | waiting | terminated
	Reason   string
	ID       string
	Restarts int
	Started  time.Time
	Ready    bool
	Last     bool // an earlier run is known
	LastFrom time.Time
	Exit     int
}

func k8sContainerRun(pod *k3dRawItem, name string) k8sContRun {
	type term struct {
		Reason    string    `json:"reason"`
		StartedAt time.Time `json:"startedAt"`
		ExitCode  int       `json:"exitCode"`
	}
	type cont struct {
		Name         string `json:"name"`
		ContainerID  string `json:"containerID"`
		Ready        bool   `json:"ready"`
		RestartCount int    `json:"restartCount"`
		State        struct {
			Running *struct {
				StartedAt time.Time `json:"startedAt"`
			} `json:"running"`
			Waiting *struct {
				Reason string `json:"reason"`
			} `json:"waiting"`
			Terminated *term `json:"terminated"`
		} `json:"state"`
		LastState struct {
			Terminated *term `json:"terminated"`
		} `json:"lastState"`
	}
	var st struct {
		C []cont `json:"containerStatuses"`
		I []cont `json:"initContainerStatuses"`
		E []cont `json:"ephemeralContainerStatuses"`
	}
	if pod == nil || json.Unmarshal(pod.Status, &st) != nil {
		return k8sContRun{}
	}
	for _, c := range append(append(st.C, st.I...), st.E...) {
		if c.Name != name {
			continue
		}
		r := k8sContRun{Found: true, State: "waiting", ID: c.ContainerID, Restarts: c.RestartCount, Ready: c.Ready, Last: c.LastState.Terminated != nil || c.RestartCount > 0}
		switch {
		case c.State.Running != nil:
			r.State, r.Started = "running", c.State.Running.StartedAt
		case c.State.Terminated != nil:
			r.State, r.Reason, r.Started, r.Exit = "terminated", c.State.Terminated.Reason, c.State.Terminated.StartedAt, c.State.Terminated.ExitCode
		case c.State.Waiting != nil:
			r.Reason = c.State.Waiting.Reason
			if t := c.LastState.Terminated; t != nil {
				// In a back-off the log that can be read is the run that just ended.
				r.Started = t.StartedAt
			}
		}
		if t := c.LastState.Terminated; t != nil {
			r.LastFrom = t.StartedAt
		}
		return r
	}
	return k8sContRun{}
}

// k8sReadContainer reads one span of one container's log.
func k8sReadContainer(ctx context.Context, api *k8sAPI, s k8sLogSrc, q *k8sLogQuery, sp k8sLogSpan, run k8sContRun, now time.Time, share int) *k8sLogResult {
	res := &k8sLogResult{state: "read"}
	budget := int64(k8sLogRead)
	started := run.Started
	if s.Prev {
		started = run.LastFrom
	}
	// Each step looks further back; the last one reads everything.
	var starts []int64
	switch {
	case !sp.back:
		starts = []int64{sp.lo}
	case sp.lo > 0:
		starts = []int64{sp.lo}
		fallthrough
	default:
		end := sp.hi
		if end == 0 {
			end = now.UnixNano()
		}
		var steps []int64
		for _, d := range []time.Duration{2 * time.Minute, 20 * time.Minute, 3 * time.Hour} {
			if at := end - int64(d); at > sp.lo && at > started.UnixNano() {
				steps = append(steps, at)
			}
		}
		if len(starts) == 0 {
			starts = []int64{0}
		}
		starts = append(steps, starts...)
	}
	var stray []string
	tail := sp.back && sp.hi == 0 && q.Match == nil && q.Level == ""
	for i, since := range starts {
		box := &k8sLogBox{sp: sp, q: q, src: s, maxLen: share, rd: &k8sLogReader{name: s.Pod + "/" + s.Container, now: now}}
		v := url.Values{}
		if since > 0 {
			v.Set("sinceTime", time.Unix(0, since).UTC().Format(time.RFC3339))
		}
		if tail {
			// The newest lines are the one end the API server can be asked for.
			v = url.Values{"tailLines": {strconv.Itoa(sp.limit + 1)}}
			if sp.lo > 0 {
				v.Set("sinceTime", time.Unix(0, sp.lo).UTC().Format(time.RFC3339))
			}
		}
		rctx, cancel := context.WithCancel(ctx)
		body, err := api.stream(rctx, k8sLogPath(s, v))
		var capped bool
		if err == nil {
			capped, err = k8sEachLine(body, budget, func(ns int64, text string) bool { return box.add(ns, text, false) }, func(l string) { stray = append(stray, l) })
			body.Close()
		}
		cancel()
		box.settle()
		res.box = box
		if err != nil {
			state, code, text := k8sLogErr(s, err)
			if len(box.rows) > 0 {
				state, code, text = "cut", "cut", "The log of "+s.Pod+" / "+s.Container+" stopped arriving part of the way: "+k8sPlainErr(err)
			}
			res.state = state
			res.note(s.Key, code, text)
			return res
		}
		if capped {
			res.state = "cut"
			res.endAt = box.lastNS
			box.more = true
			res.note(s.Key, "cut", fmt.Sprintf("Reading %s / %s stopped after %d MB, at %s. Narrow the time or the search to see the rest.",
				s.Pod, s.Container, k8sLogRead>>20, time.Unix(0, box.lastNS).UTC().Format("15:04:05 UTC")))
			break
		}
		if tail {
			if box.seen <= sp.limit {
				res.whole = sp.lo == 0
			}
			break
		}
		res.whole = since == 0
		if !sp.back || box.more || len(box.rows) >= sp.limit || i == len(starts)-1 {
			break
		}
	}
	box := res.box
	if box.full {
		res.state = "cut"
		res.note(s.Key, "cut", fmt.Sprintf("%s / %s wrote more than one page may hold: fewer lines are shown at a time.", s.Pod, s.Container))
	}
	if !sp.back && !res.whole {
		res.whole = sp.lo == 0
	}
	for _, l := range stray {
		// The kubelet answers "it is gone" as a line of the log.
		low := strings.ToLower(l)
		if strings.Contains(low, "unable to retrieve container logs") || strings.Contains(low, "failed to try resolving symlinks") || strings.Contains(low, "no such file or directory") {
			state, code, text := k8sLogErr(s, errors.New(l))
			if code == "failed" {
				state, code, text = "gone", "gone", "The node no longer holds the log of "+s.Pod+" / "+s.Container+"."
			}
			res.state = state
			res.note(s.Key, code, text)
			break
		}
	}
	if res.whole && box.first > 0 && !started.IsZero() && len(box.rows) > 0 && !box.more {
		if late := time.Unix(0, box.first).Sub(started); late > time.Minute {
			res.note(s.Key, "rotated", fmt.Sprintf("The oldest line still held of %s / %s is from %s, %s after the container started. What it wrote before was rotated away, or it was silent.",
				s.Pod, s.Container, time.Unix(0, box.first).UTC().Format("2006-01-02 15:04:05 UTC"), k8sPlainSpan(late)))
		}
	}
	if len(box.rows) == 0 && sp.hi > 0 && !started.IsZero() && !s.Prev && started.UnixNano() >= sp.hi && res.state == "read" {
		t := fmt.Sprintf("%s in %s has run since %s, which is after this time.", s.Container, s.Pod, started.UTC().Format("2006-01-02 15:04:05 UTC"))
		if run.Last {
			t += " The run before it may hold it: choose its previous log."
		}
		res.note(s.Key, "later", t)
	}
	if res.state == "read" && len(box.rows) == 0 {
		res.state = "empty"
	}
	return res
}

func k8sPlainSpan(d time.Duration) string {
	switch {
	case d < 2*time.Minute:
		return fmt.Sprintf("%d seconds", int(d.Seconds()))
	case d < 2*time.Hour:
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// ---------------------------------------------------------------- reading a capture

type k8sUntimed struct {
	Src   string       `json:"src"`
	Rows  []*k8sLogRow `json:"rows"`
	Total int          `json:"total"`
	Cut   bool         `json:"cut"`
}

// k8sFileLine is one line of a capture's file with the time it stands at.
type k8sFileLine struct {
	ns     int64
	text   string
	approx bool
	n      int
}

// k8sFileLines gives a file's lines their times. A line without one takes the time of the line
// above, and those before the first take that one's. timed is false when no line has a time.
func k8sFileLines(data []byte, now time.Time) (lines []k8sFileLine, timed bool) {
	text := strings.TrimRight(string(data), "\n")
	if text == "" {
		return nil, false
	}
	last := int64(0)
	for i, l := range strings.Split(text, "\n") {
		fl := k8sFileLine{text: strings.TrimRight(l, "\r"), n: i + 1}
		if fl.ns = k8sOwnTime(fl.text, now); fl.ns == 0 {
			fl.ns, fl.approx = last, true
		} else if last == 0 {
			for k := range lines {
				lines[k].ns = fl.ns
			}
		}
		last = max64(fl.ns, 0)
		lines = append(lines, fl)
	}
	timed = last != 0
	// logs.txt of an older collector is every container of the pod, one after another.
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].ns < lines[j].ns })
	return lines, timed
}

func k8sReadFile(f opFiles, s k8sLogSrc, q *k8sLogQuery, sp k8sLogSpan, now time.Time, share int, firstPage bool) (*k8sLogResult, *k8sUntimed) {
	res := &k8sLogResult{state: "read", box: &k8sLogBox{sp: sp, q: q, src: s, maxLen: share, rd: &k8sLogReader{name: s.Pod + "/" + s.Container, now: now}}, whole: true}
	text, ok := k3dArchiveFile(f, s.NS, s.Pod, s.Container)
	if !ok {
		res.state = "gone"
		res.note(s.Key, "gone", "The capture holds no "+s.Container+" for "+s.Pod+".")
		return res, nil
	}
	if strings.HasPrefix(text, "error: exit status") {
		msg, _, _ := strings.Cut(text, "\n")
		_, msg, _ = strings.Cut(msg, "stderr: ")
		res.note(s.Key, "failed", "The collector could not read all of the log of "+s.Pod+": "+k8sMaskLine(strings.TrimPrefix(msg, "Error from server (BadRequest): ")))
	}
	lines, timed := k8sFileLines([]byte(text), now)
	if len(lines) == 0 {
		res.state = "empty"
		return res, nil
	}
	if !timed {
		if firstPage {
			res.note(s.Key, "untimed", s.Pod+" / "+s.Container+" writes no times, so its lines are shown on their own.")
		}
		u := &k8sUntimed{Src: s.Key, Total: len(lines)}
		// In order, so the newest are the last: the box keeps those.
		res.box.sp = k8sLogSpan{back: true, limit: sp.limit}
		for i := range lines {
			lines[i].ns = int64(i + 1)
		}
		k8sFillBox(res.box, lines)
		u.Rows, u.Cut = res.box.rows, res.box.more
		res.box = &k8sLogBox{sp: sp, q: q, src: s, rd: res.box.rd}
		for _, r := range u.Rows {
			r.T, r.ns, r.Approx = 0, 0, true
		}
		return res, u
	}
	k8sFillBox(res.box, lines)
	if len(res.box.rows) == 0 {
		res.state = "empty"
	}
	return res, nil
}

func k8sFillBox(b *k8sLogBox, lines []k8sFileLine) {
	for _, l := range lines {
		if !b.add(l.ns, l.text, l.approx) {
			break
		}
		if n := len(b.rows); n > 0 && b.rows[n-1].n == b.seen {
			b.rows[n-1].ID = b.src.Key + "@L" + strconv.Itoa(l.n)
		} else if n := len(b.pend); n > 0 && b.pend[n-1].n == b.seen {
			b.pend[n-1].ID = b.src.Key + "@L" + strconv.Itoa(l.n)
		}
	}
	b.settle()
}

// ---------------------------------------------------------------- one page

type k8sLogSrcAnswer struct {
	Src   string `json:"src"`
	State string `json:"state"`
	Rows  int    `json:"rows"`
	First int64  `json:"first,omitempty"`
	Last  int64  `json:"last,omitempty"`
	Note  string `json:"note,omitempty"`
}

type k8sLogPage struct {
	Rows     []*k8sLogRow      `json:"rows"`
	Older    string            `json:"older,omitempty"`
	Newer    string            `json:"newer,omitempty"`
	From     int64             `json:"from"`
	To       int64             `json:"to"`
	Untimed  []*k8sUntimed     `json:"untimed,omitempty"`
	Sources  []k8sLogSrcAnswer `json:"sources"`
	Notes    []k8sLogNote      `json:"notes"`
	Clocks   k8sClocks         `json:"clocks"`
	Operator *k8sLogOperator   `json:"operator,omitempty"`
	Levels   map[string]int    `json:"levels"`

	newerSure bool // rows are known to follow, not only possible
}

// k8sLogPart is one source's share of a span: rows in order, and whether more follow.
type k8sLogPart struct {
	rows []*k8sLogRow
	more bool
}

// k8sMergeLogs makes one span of its parts: in time order, cut where a part has a gap, and to
// the limit. low and high are the times the rows are complete between when more says so.
func k8sMergeLogs(parts []k8sLogPart, sp k8sLogSpan) (rows []*k8sLogRow, more bool) {
	bound := int64(0)
	for _, p := range parts {
		if !p.more {
			continue
		}
		more = true
		if len(p.rows) == 0 {
			continue
		}
		if sp.back {
			bound = max64(bound, p.rows[0].ns)
		} else if at := p.rows[len(p.rows)-1].ns; bound == 0 || at < bound {
			bound = at
		}
	}
	for _, p := range parts {
		for _, r := range p.rows {
			if bound == 0 || (sp.back && r.ns >= bound) || (!sp.back && r.ns <= bound) {
				rows = append(rows, r)
			}
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].ns < rows[j].ns })
	if n := len(rows); n > sp.limit {
		if sp.back {
			i := n - sp.limit
			for i > 0 && rows[i-1].ns == rows[i].ns {
				i--
			}
			more = more || i > 0
			rows = rows[i:]
		} else {
			i := sp.limit
			for i < n && rows[i].ns == rows[i-1].ns {
				i++
			}
			more = more || i < n
			rows = rows[:i]
		}
	}
	return rows, more
}

// Logs answers one question about a source's logs, events and changes.
func (s *k8sSource) Logs(ctx context.Context, q *k8sLogQuery) (*k8sLogPage, error) {
	ctx, cancel := context.WithTimeout(ctx, k8sLogPatience)
	defer cancel()
	page := &k8sLogPage{Rows: []*k8sLogRow{}, Sources: []k8sLogSrcAnswer{}, Notes: []k8sLogNote{}, Levels: map[string]int{}}
	if q.TooMany > 0 {
		page.Notes = append(page.Notes, k8sLogNote{"", "too-many", fmt.Sprintf("The first %d logs are read. %s left out.", k8sLogSources, plural(q.TooMany, "1 more is", strconv.Itoa(q.TooMany)+" more are"))})
	}
	m, err := s.Moment(ctx, 0)
	if err != nil && s.target == nil {
		return nil, err
	}
	now := time.Now()
	if s.target == nil {
		now = m.At
	}
	then := m
	if at := max64(q.To, max64(q.Around, q.Before)); at > 0 && s.hasTime() && m != nil {
		if t, err := s.Moment(ctx, at/1e6); err == nil && len(t.Items) > 0 {
			then = t
		}
	}

	var api *k8sAPI
	if len(q.Sources) > 0 && s.Files == nil {
		if s.target == nil {
			page.Notes = append(page.Notes, k8sLogNote{"", "no-recording", "A recording keeps events and changes, not logs."})
			for _, x := range q.Sources {
				page.Sources = append(page.Sources, k8sLogSrcAnswer{Src: x.Key, State: "gone"})
			}
		} else if api, err = s.API(ctx); err != nil {
			return nil, fmt.Errorf("the cluster does not answer: %s", k8sPlainErr(err))
		}
	}
	var clocks atomic.Pointer[map[string]k8sNodeClock]
	clocksDone := make(chan struct{})
	if api != nil {
		go func() { defer close(clocksDone); c := k8sNodeClocks(ctx, s.ID, api); clocks.Store(&c) }()
	} else {
		close(clocksDone)
	}

	spans := q.spans()
	share := k8sLogKeep / max(1, len(q.Sources)*len(spans))
	var all []*k8sLogRow
	answers := map[string]*k8sLogSrcAnswer{}
	readers := map[string]*k8sLogReader{}
	olderMore, newerMore := false, false
	for si, sp := range spans {
		results := make([]*k8sLogResult, len(q.Sources))
		untimed := make([]*k8sUntimed, len(q.Sources))
		if s.Files != nil || api != nil {
			var wg sync.WaitGroup
			gate := make(chan struct{}, k8sLogAtOnce)
			for i, src := range q.Sources {
				wg.Add(1)
				go func() {
					defer wg.Done()
					gate <- struct{}{}
					defer func() { <-gate }()
					if s.Files != nil {
						results[i], untimed[i] = k8sReadFile(s.Files, src, q, sp, now, share, q.Before == 0 && q.After == 0 && si == 0)
						return
					}
					run := k8sContRun{}
					if m != nil {
						run = k8sContainerRun(m.find("Pod", src.NS, src.Pod), src.Container)
					}
					results[i] = k8sReadContainer(ctx, api, src, q, sp, run, now, share)
				}()
			}
			wg.Wait()
		}
		var parts []k8sLogPart
		for i, r := range results {
			if r == nil {
				continue
			}
			src := q.Sources[i]
			readers[src.Key] = r.box.rd
			parts = append(parts, k8sLogPart{r.box.rows, r.box.more})
			a := answers[src.Key]
			if a == nil {
				a = &k8sLogSrcAnswer{Src: src.Key, State: r.state}
				answers[src.Key] = a
			} else if a.State == "empty" || (r.state != "read" && r.state != "empty") {
				a.State = r.state
			}
			for _, n := range r.notes {
				if !k8sHasNote(page.Notes, n) {
					page.Notes = append(page.Notes, n)
				}
				a.Note = n.Text
			}
			if u := untimed[i]; u != nil && q.Before == 0 && q.After == 0 && si == 0 {
				readers[src.Key].fillOnce(u.Rows)
				page.Untimed = append(page.Untimed, u)
			}
		}
		if q.Events || q.Changes {
			parts = append(parts, k8sLogPart{rows: s.boardRows(q, sp, m, then)})
		}
		rows, more := k8sMergeLogs(parts, sp)
		if sp.back {
			olderMore = more
		} else {
			newerMore = more
		}
		all = append(all, rows...)
	}

	// Read what is shown, source by source, in order.
	bySrc := map[string][]*k8sLogRow{}
	for _, r := range all {
		if r.Kind == "log" {
			bySrc[r.Src] = append(bySrc[r.Src], r)
		}
	}
	uids := map[string]string{}
	for key, rows := range bySrc {
		readers[key].fillOnce(rows)
		for _, mm := range []*k8sMoment{then, m} {
			if mm != nil && uids[key] == "" {
				if p := mm.find("Pod", rows[0].NS, rows[0].Name); p != nil {
					uids[key] = k8sUID(p)
				}
			}
		}
		for _, r := range rows {
			r.UID = uids[key]
		}
	}
	page.Rows = append(page.Rows, all...)
	for _, r := range all {
		page.Levels[r.Level]++
	}
	for _, src := range q.Sources {
		if a := answers[src.Key]; a != nil {
			if rows := bySrc[src.Key]; len(rows) > 0 {
				a.Rows, a.First, a.Last = len(rows), rows[0].ns/1e6, rows[len(rows)-1].ns/1e6
				if a.State == "empty" {
					a.State = "read"
				}
			}
			page.Sources = append(page.Sources, *a)
		}
	}

	// Where the next pages begin.
	lo, hi := spans[0].lo, spans[len(spans)-1].hi
	first, last := lo+1, hi-1
	if n := len(all); n > 0 {
		if olderMore || lo == 0 {
			first = all[0].ns
		}
		if newerMore || hi == 0 {
			last = all[n-1].ns
		}
	} else {
		if lo == 0 {
			first = 0
		}
		if hi == 0 {
			last = now.UnixNano()
		}
	}
	page.From, page.To = first/1e6, last/1e6
	page.newerSure = newerMore
	if (olderMore || lo > 0) && !(q.Before > 0 && q.From > 0 && first <= q.From) {
		page.Older = strconv.FormatInt(first, 10)
	}
	if (newerMore || hi > 0 || s.target != nil) && !(q.After > 0 && q.To > 0 && last >= q.To) {
		page.Newer = strconv.FormatInt(last, 10)
	}
	if q.Match != nil && len(all) == 0 && ctx.Err() == nil {
		page.Notes = append(page.Notes, k8sLogNote{"", "searched", "No line matches in " + k8sSearchedIn(first, last, lo, hi) + "."})
	}
	if ctx.Err() != nil {
		page.Notes = append(page.Notes, k8sLogNote{"", "cut", "The cluster took too long: what arrived in time is shown."})
	}
	<-clocksDone
	nodes := map[string]k8sNodeClock{}
	if c := clocks.Load(); c != nil {
		nodes = *c
	}
	page.Clocks = k8sClocksOf(m, bySrc, nodes)
	page.Operator = s.logOperator(m, q.Sources)
	return page, nil
}

func k8sSearchedIn(first, last, lo, hi int64) string {
	f := func(ns int64) string { return time.Unix(0, ns).UTC().Format("2006-01-02 15:04:05 UTC") }
	switch {
	case lo > 0 && hi > 0:
		return f(first) + " to " + f(last)
	case lo > 0:
		return "anything after " + f(first)
	case hi > 0:
		return "anything before " + f(last)
	}
	return "all these sources hold"
}

func k8sHasNote(notes []k8sLogNote, n k8sLogNote) bool {
	for _, x := range notes {
		if x == n {
			return true
		}
	}
	return false
}

// fillOnce reads the rows that a level filter has not read already.
func (r *k8sLogReader) fillOnce(rows []*k8sLogRow) {
	if len(rows) > 0 && !rows[0].done {
		r.fill(rows)
	}
}

// ---------------------------------------------------------------- endpoints

func (a *App) k8sLogRequest(w http.ResponseWriter, r *http.Request) (*k8sSource, *k8sLogQuery, bool) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return nil, nil, false
	}
	q, err := k8sParseLogQuery(r.URL.Query(), s.Files != nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return nil, nil, false
	}
	return s, q, true
}

func (a *App) handleK8sStream(w http.ResponseWriter, r *http.Request) {
	s, q, ok := a.k8sLogRequest(w, r)
	if !ok {
		return
	}
	p, err := s.Logs(r.Context(), q)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// k8sDownloadMax is the most text one download holds.
const k8sDownloadMax = 64 << 20

func (a *App) handleK8sStreamDownload(w http.ResponseWriter, r *http.Request) {
	if s, q, ok := a.k8sLogRequest(w, r); ok {
		k8sWriteDownload(r.Context(), w, s, q)
	}
}

func k8sWriteDownload(ctx context.Context, w http.ResponseWriter, s *k8sSource, q *k8sLogQuery) {
	q.Limit, q.Around, q.Before = k8sLogLimitMax, 0, 0
	if q.From == 0 && q.After == 0 {
		q.After = 1 // from the first line on
	}
	p, err := s.Logs(ctx, q)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+k8sFileName(s.Label)+`-logs.txt"`)
	bw := bufio.NewWriterSize(w, 64<<10)
	defer bw.Flush()
	fmt.Fprintf(bw, "# %s\n", s.Label)
	for _, x := range q.Sources {
		fmt.Fprintf(bw, "# source %s\n", x.Key)
	}
	said := map[k8sLogNote]bool{}
	size := 0
	for {
		for _, n := range p.Notes {
			if !said[n] && n.Code != "untimed" {
				said[n] = true
				fmt.Fprintf(bw, "# %s\n", n.Text)
			}
		}
		for _, row := range p.Rows {
			n, _ := fmt.Fprintf(bw, "%s %s %s %s\n", time.Unix(0, row.ns).UTC().Format(k8sLogTimeFmt), row.Src, strings.ToUpper(row.Level), row.Text)
			size += n
		}
		for _, u := range p.Untimed {
			fmt.Fprintf(bw, "# %s: these lines carry no time\n", u.Src)
			for _, row := range u.Rows {
				n, _ := fmt.Fprintf(bw, "- %s %s %s\n", row.Src, strings.ToUpper(row.Level), row.Text)
				size += n
			}
		}
		if size > k8sDownloadMax {
			fmt.Fprintf(bw, "# cut here: a download holds up to %d MB\n", k8sDownloadMax>>20)
			return
		}
		if !p.newerSure || len(p.Rows) == 0 {
			return
		}
		q.From, q.After = 0, p.Rows[len(p.Rows)-1].ns
		if p, err = s.Logs(ctx, q); err != nil {
			fmt.Fprintf(bw, "# stopped here: %s\n", err)
			return
		}
	}
}

var k8sNotFileName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func k8sFileName(s string) string {
	return orDefault(strings.Trim(k8sNotFileName.ReplaceAllString(s, "-"), "-."), "cluster")
}
