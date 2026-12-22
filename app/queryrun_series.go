package main

// Query Runner — what is kept of a run: per card and per second, counts and a latency
// histogram; per session, its segments (waiting, gated, running, cut); and a log of
// statements. Totals are derived from the seconds, never kept beside them, so a range
// of seconds gives its own totals.

import (
	"math"
	"sort"
	"sync"
	"time"
)

// Fixed logarithmic buckets from 1 µs to 10 minutes, eight per doubling (about 9 %
// apart), so a percentile read from them is within 9 % of the true value.
const (
	qrBucketsPerDoubling = 8
	qrMinLatUs           = 1.0
	qrMaxLatUs           = 600e6
)

var qrNumBuckets = int(math.Ceil(math.Log2(qrMaxLatUs/qrMinLatUs)*qrBucketsPerDoubling)) + 1

func qrBucketOf(d time.Duration) int {
	us := float64(d.Nanoseconds()) / 1e3
	if us <= qrMinLatUs {
		return 0
	}
	b := int(math.Log2(us/qrMinLatUs) * qrBucketsPerDoubling)
	if b >= qrNumBuckets {
		b = qrNumBuckets - 1
	}
	return b
}

// qrBucketMs is a bucket's upper bound in milliseconds.
func qrBucketMs(b int) float64 {
	return qrMinLatUs * math.Pow(2, float64(b+1)/qrBucketsPerDoubling) / 1000
}

// qrHist is a sparse histogram: bucket → count.
type qrHist map[int]int64

func (h qrHist) add(o qrHist) {
	for k, v := range o {
		h[k] += v
	}
}

func (h qrHist) count() int64 {
	var n int64
	for _, v := range h {
		n += v
	}
	return n
}

// quantile reads a quantile (0..1) as the upper bound of the bucket it falls in.
func (h qrHist) quantile(q float64) float64 {
	n := h.count()
	if n == 0 {
		return 0
	}
	keys := make([]int, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	target := int64(math.Ceil(q * float64(n)))
	if target < 1 {
		target = 1
	}
	var acc int64
	for _, k := range keys {
		acc += h[k]
		if acc >= target {
			return round2(qrBucketMs(k))
		}
	}
	return round2(qrBucketMs(keys[len(keys)-1]))
}

// qrSecond is one card's one second.
type qrSecond struct {
	T         int              `json:"t"` // seconds from the run's start
	Started   int64            `json:"started"`
	Completed int64            `json:"completed"`
	Failed    int64            `json:"failed"`
	Cut       int64            `json:"cut"`
	Errors    map[string]int64 `json:"errors,omitempty"` // by class
	Lat       qrHist           `json:"lat,omitempty"`    // completed iterations
	FailLat   qrHist           `json:"failLat,omitempty"`
	MaxMs     float64          `json:"maxMs,omitempty"`
	P50       float64          `json:"p50,omitempty"`
	P95       float64          `json:"p95,omitempty"`
	P99       float64          `json:"p99,omitempty"`
	// Sessions in each state at the end of the second (the band height in a lane).
	Running int `json:"running,omitempty"`
	Blocked int `json:"blocked,omitempty"` // running a statement the server has waiting (a lock)
	Waiting int `json:"waiting,omitempty"` // not started yet (a start rule)
	Gated   int `json:"gated,omitempty"`
	GatedMs int `json:"gatedMs,omitempty"` // session-milliseconds spent gated
}

// qrSeg is one stretch of one session in one state; End 0 while it lasts.
type qrSeg struct {
	State string `json:"s"` // waiting | gated | running | sleep | cut | left
	Start int64  `json:"a"` // ms from the run's start
	End   int64  `json:"b,omitempty"`
	Why   string `json:"why,omitempty"`
}

// qrStmtLog is one statement in the drawer.
type qrStmtLog struct {
	Session   int    `json:"session"`
	Iteration int64  `json:"iteration"`
	Step      int    `json:"step"`
	Part      string `json:"part,omitempty"` // setup | body | teardown
	SQL       string `json:"sql"`            // its first 300 bytes
	Full      string `json:"full,omitempty"` // the whole of a longer one, within qrLogText
	Start     int64  `json:"start"`          // ms from the run's start
	End       int64  `json:"end"`
	Outcome   string `json:"outcome"` // ok | error | cut | left running
	Class     string `json:"class,omitempty"`
	Code      string `json:"code,omitempty"`
	Message   string `json:"message,omitempty"`
	Rows      *int64 `json:"rows,omitempty"`
}

const (
	qrLogRecent  = 2000
	qrLogNotable = 10000
	qrSegsMax    = 2000 // per session; older ones merge into one
	// qrLogText bounds the whole statement texts one card keeps: a card of megabyte INSERTs
	// would otherwise hold them all, and save them. The oldest give theirs up first.
	qrLogText = 4 << 20
)

// qrErrClass is what is kept of one class of error on one card.
type qrErrClass struct {
	Class   string `json:"class"`
	Code    string `json:"code,omitempty"`
	Count   int64  `json:"count"`
	FirstMs int64  `json:"firstMs"`
	LastMs  int64  `json:"lastMs"`
	Message string `json:"message"`
	SQL     string `json:"sql,omitempty"`
}

// qrRecorder keeps one card's seconds, segments and statements.
type qrRecorder struct {
	mu      sync.Mutex
	t0      time.Time
	secs    []*qrSecond
	segs    [][]qrSeg // per session
	recent  []qrStmtLog
	notable []qrStmtLog
	text    int // bytes of Full in recent and notable
	errs    map[string]*qrErrClass
	total   qrHist
}

func newQRRecorder(t0 time.Time, sessions int) *qrRecorder {
	return &qrRecorder{t0: t0, segs: make([][]qrSeg, sessions), errs: map[string]*qrErrClass{}, total: qrHist{}}
}

func (r *qrRecorder) ms(t time.Time) int64 { return t.Sub(r.t0).Milliseconds() }

// sec returns the second t falls in, creating the seconds up to it. Caller holds mu.
func (r *qrRecorder) sec(t time.Time) *qrSecond {
	i := int(t.Sub(r.t0) / time.Second)
	if i < 0 {
		i = 0
	}
	for len(r.secs) <= i {
		r.secs = append(r.secs, &qrSecond{T: len(r.secs)})
	}
	return r.secs[i]
}

func (r *qrRecorder) started(t time.Time) {
	r.mu.Lock()
	r.sec(t).Started++
	r.mu.Unlock()
}

// done records one finished iteration: completed, failed (with its class) or cut.
func (r *qrRecorder) done(t time.Time, d time.Duration, outcome, class string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sec(t)
	ms := float64(d.Microseconds()) / 1000
	switch outcome {
	case "ok":
		s.Completed++
		if s.Lat == nil {
			s.Lat = qrHist{}
		}
		b := qrBucketOf(d)
		s.Lat[b]++
		r.total[b]++
		if ms > s.MaxMs {
			s.MaxMs = round2(ms)
		}
	case "cut":
		s.Cut++
	case "left":
		// Still running on the server: neither done nor failed.
	default:
		s.Failed++
		if s.FailLat == nil {
			s.FailLat = qrHist{}
		}
		s.FailLat[qrBucketOf(d)]++
		if s.Errors == nil {
			s.Errors = map[string]int64{}
		}
		s.Errors[class]++
	}
}

// errorSeen keeps a class's first and last time and one full message. It reports
// whether this was the card's first error of any class.
func (r *qrRecorder) errorSeen(t time.Time, class, code, msg, sql string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	first := len(r.errs) == 0
	e := r.errs[class]
	if e == nil {
		e = &qrErrClass{Class: class, Code: code, FirstMs: r.ms(t), Message: msg, SQL: qrClip(sql, 400)}
		r.errs[class] = e
	}
	e.Count++
	e.LastMs = r.ms(t)
	return first
}

// seg starts a new state for a session, ending the one before.
func (r *qrRecorder) seg(session int, state, why string, t time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	at := r.ms(t)
	l := r.segs[session]
	if n := len(l); n > 0 && l[n-1].End == 0 {
		if l[n-1].State == state && l[n-1].Why == why {
			return
		}
		l[n-1].End = at
		if l[n-1].End == l[n-1].Start {
			l[n-1].End = at + 1
		}
	}
	if state != "" {
		l = append(l, qrSeg{State: state, Start: at, Why: why})
	}
	if len(l) > qrSegsMax {
		// Fold the oldest two into one, keeping the newest exact.
		l[1].Start = l[0].Start
		l = l[1:]
	}
	r.segs[session] = l
}

// stmt logs one statement: kept among the recent ones, and among the notable ones too
// when it failed or waited longer than a second.
func (r *qrRecorder) stmt(l qrStmtLog) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(l.Full) > qrLogText/4 {
		l.Full = ""
	}
	r.recent = append(r.recent, l)
	r.text += len(l.Full)
	for len(r.recent) > qrLogRecent {
		r.text -= len(r.recent[0].Full)
		r.recent = r.recent[1:]
	}
	if (l.Outcome != "ok" || l.End-l.Start > 1000) && len(r.notable) < qrLogNotable {
		r.notable = append(r.notable, l)
		r.text += len(l.Full)
	}
	if r.text > qrLogText {
		// Down to three quarters, so that this is not done again for every statement.
		for _, list := range [][]qrStmtLog{r.recent, r.notable} {
			for i := range list {
				if r.text <= qrLogText/4*3 {
					return
				}
				r.text -= len(list[i].Full)
				list[i].Full = ""
			}
		}
	}
}

// qrWhole is a statement's text for the log when its first 300 bytes are not all of it.
func qrWhole(sql string) string {
	if len(sql) <= 300 {
		return ""
	}
	return sql
}

// sample sets the session counts of the current second.
func (r *qrRecorder) sample(t time.Time, running, blocked, waiting, gated, gatedMs int) {
	r.mu.Lock()
	s := r.sec(t)
	s.Running, s.Blocked, s.Waiting, s.Gated, s.GatedMs = running, blocked, waiting, gated, s.GatedMs+gatedMs
	r.mu.Unlock()
}

// seconds returns copies of the seconds from `since` on, with their percentiles filled.
func (r *qrRecorder) seconds(since int) []qrSecond {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []qrSecond
	for i := since; i < len(r.secs); i++ {
		s := *r.secs[i]
		s.P50, s.P95, s.P99 = qrCap(s.Lat.quantile(.5), s.MaxMs), qrCap(s.Lat.quantile(.95), s.MaxMs), qrCap(s.Lat.quantile(.99), s.MaxMs)
		out = append(out, s)
	}
	return out
}

// segments returns each session's segments that end at or after sinceMs (or still last).
func (r *qrRecorder) segments(sinceMs int64) [][]qrSeg {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([][]qrSeg, len(r.segs))
	for i, l := range r.segs {
		for _, s := range l {
			if s.End == 0 || s.End >= sinceMs {
				out[i] = append(out[i], s)
			}
		}
	}
	return out
}

// closeSegs ends every open segment at t.
func (r *qrRecorder) closeSegs(t time.Time) {
	for i := range r.segs {
		r.seg(i, "", "", t)
	}
}

func (r *qrRecorder) errorClasses() []qrErrClass {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]qrErrClass, 0, len(r.errs))
	for _, e := range r.errs {
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out
}

// statements returns the log for a range, recent and notable merged, oldest first.
func (r *qrRecorder) statements(fromMs, toMs int64, class string) []qrStmtLog {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[[3]int64]bool{}
	var out []qrStmtLog
	for _, list := range [][]qrStmtLog{r.notable, r.recent} {
		for _, l := range list {
			if l.End < fromMs || (toMs > 0 && l.Start > toMs) || (class != "" && l.Class != class) {
				continue
			}
			k := [3]int64{int64(l.Session), l.Iteration*1000 + int64(l.Step), l.Start}
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// qrTotals is a card's figures over a range of seconds.
type qrTotals struct {
	Started   int64            `json:"started"`
	Completed int64            `json:"completed"`
	Failed    int64            `json:"failed"`
	Cut       int64            `json:"cut"`
	Errors    map[string]int64 `json:"errors,omitempty"`
	P50       float64          `json:"p50Ms"`
	P95       float64          `json:"p95Ms"`
	P99       float64          `json:"p99Ms"`
	MaxMs     float64          `json:"maxMs"`
	GatedMs   int64            `json:"gatedMs"`
	RatePerS  float64          `json:"ratePerS"`
}

func qrSumSeconds(secs []qrSecond, from, to int) qrTotals {
	var t qrTotals
	h := qrHist{}
	n := 0
	for _, s := range secs {
		if s.T < from || (to >= 0 && s.T > to) {
			continue
		}
		n++
		t.Started += s.Started
		t.Completed += s.Completed
		t.Failed += s.Failed
		t.Cut += s.Cut
		t.GatedMs += int64(s.GatedMs)
		h.add(s.Lat)
		if s.MaxMs > t.MaxMs {
			t.MaxMs = s.MaxMs
		}
		for k, v := range s.Errors {
			if t.Errors == nil {
				t.Errors = map[string]int64{}
			}
			t.Errors[k] += v
		}
	}
	t.P50, t.P95, t.P99 = qrCap(h.quantile(.5), t.MaxMs), qrCap(h.quantile(.95), t.MaxMs), qrCap(h.quantile(.99), t.MaxMs)
	if n > 0 {
		t.RatePerS = round2(float64(t.Completed) / float64(n))
	}
	return t
}

func qrClip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// qrCap keeps a percentile read from a bucket's upper bound from passing the true
// maximum of the same samples.
func qrCap(v, max float64) float64 {
	if max > 0 && v > max {
		return max
	}
	return v
}
