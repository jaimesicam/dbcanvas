package main

// Query Runner — evidence from the server (spec 7.3 and 7.4). The point of an
// experiment is to learn what a cause looks like from the outside, so a run collects,
// from every server it touches, what a DBA would look at, on the run's clock: once a
// second a lane of counters and session states, and at triggers a whole snapshot
// (processlist, locks, transactions, InnoDB status…). Everything is read on one
// connection per server whose statements carry the token dbcanvas-qr-evidence, and
// those statements are taken out of the counters they would otherwise inflate.
//
// The engine-specific reads are in queryrun_evidence_mysql.go and _pg.go.

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	qrEvToken        = "dbcanvas-qr-evidence"
	qrEvQueryTimeout = 3 * time.Second
	qrEvMaxRows      = 500
	qrEvMaxSnapshots = 120 // per server
	qrEvMaxLogLines  = 5000
	qrEvFileEvery    = 5 * time.Second
)

// qrEvTrigger is one thing that takes a whole snapshot when it happens.
type qrEvTrigger struct {
	// On: card (a card's Event), counter (Counter Op Value starts to hold), state (a
	// session in a state matching State appears), log (an error-log line matching
	// LogPattern), every (each EveryS seconds).
	On         string  `json:"on" yaml:"on"`
	Card       string  `json:"card,omitempty" yaml:"card,omitempty"`
	Event      string  `json:"event,omitempty" yaml:"event,omitempty"` // start | finish | first-error
	Counter    string  `json:"counter,omitempty" yaml:"counter,omitempty"`
	Op         string  `json:"op,omitempty" yaml:"op,omitempty"`
	Value      float64 `json:"value,omitempty" yaml:"value,omitempty"`
	State      string  `json:"state,omitempty" yaml:"state,omitempty"`
	LogPattern string  `json:"logPattern,omitempty" yaml:"logPattern,omitempty"`
	EveryS     int     `json:"everyS,omitempty" yaml:"everyS,omitempty"`
}

// qrEvidenceSpec is a scenario's evidence settings. Evidence is on by default
// (decision 6), with snapshots at the run's start and end and at each card's first
// error.
type qrEvidenceSpec struct {
	Off bool `json:"off,omitempty" yaml:"off,omitempty"`
	// Sources limits what is read: status, processlist, trx, locks, mdl, metrics,
	// errorlog, errorfile, slowlog, statements, innodb (and on PostgreSQL activity,
	// locks, database, statements, serverlog). Empty reads them all.
	Sources []string `json:"sources,omitempty" yaml:"sources,omitempty"`
	// EverySecond adds status counters (MySQL global status names) to the lane.
	EverySecond []string      `json:"everySecond,omitempty" yaml:"everySecond,omitempty"`
	Triggers    []qrEvTrigger `json:"triggers,omitempty" yaml:"triggers,omitempty"`
	// Take is what a trigger takes besides the snapshot: stacks, gcore, abort (the
	// faults work; gcore and abort are confirmed on each run).
	Take []string `json:"take,omitempty" yaml:"take,omitempty"`
	// Settings raised for the run's length and put back after: MySQL global variables,
	// consumer.<name> and instrument.<name>; PostgreSQL parameters.
	Settings map[string]string `json:"settings,omitempty" yaml:"settings,omitempty"`
}

// qrLaneSecond is one server's one second.
type qrLaneSecond struct {
	T int `json:"t"`
	// States: sessions by processlist state (MySQL) or state and wait event (PostgreSQL).
	States map[string]int `json:"states,omitempty"`
	// Values: counters as per-second deltas and gauges as read (see Gauges in the view).
	Values map[string]float64 `json:"values,omitempty"`
	// Blocked: waiter → blocker pairs while anyone waits (PostgreSQL).
	Blocked [][2]int64 `json:"blocked,omitempty"`
	Err     string     `json:"err,omitempty"`
}

// qrEvSection is one source in a snapshot: a table, or text.
type qrEvSection struct {
	Name    string     `json:"name"`
	Columns []string   `json:"columns,omitempty"`
	Rows    [][]string `json:"rows,omitempty"`
	Text    string     `json:"text,omitempty"`
	Error   string     `json:"error,omitempty"`
	More    bool       `json:"more,omitempty"`
}

type qrEvSnapshot struct {
	ID       int           `json:"id"`
	Server   string        `json:"server"`
	Ms       int64         `json:"ms"`
	Why      []string      `json:"why"`
	Sections []qrEvSection `json:"sections,omitempty"`
	Reading  []string      `json:"reading,omitempty"`
	TookMs   int64         `json:"tookMs"`
}

type qrEvMark struct {
	ID  int      `json:"id"`
	Ms  int64    `json:"ms"`
	Why []string `json:"why"`
}

// qrEvLogLine is one line of an error log, server log or slow log.
type qrEvLogLine struct {
	Ms     int64  `json:"ms"`
	Source string `json:"source"` // error_log (performance_schema), file, slow, server log
	Prio   string `json:"prio,omitempty"`
	Code   string `json:"code,omitempty"`
	Text   string `json:"text"`
	Card   string `json:"card,omitempty"` // the card whose token the line carries
}

type qrEvSettingChange struct {
	Name     string `json:"name"`
	Before   string `json:"before"`
	Set      string `json:"set"`
	Restored bool   `json:"restored"`
	Note     string `json:"note,omitempty"`
}

// qrEvServer is the collector of one server.
type qrEvServer struct {
	prepared    bool // connected, baseline read, settings raised
	ok          bool // prepare succeeded
	run         *qrRun
	key         string
	label       string
	engine      string
	stackID     int64
	containerID string
	canExec     bool
	srv         *qrServer

	mu   sync.Mutex // the connection: one statement at a time
	conn *sql.Conn

	// What the collector keeps; guarded by dmu.
	dmu       sync.Mutex
	lane      []qrLaneSecond
	snaps     []*qrEvSnapshot
	logs      []qrEvLogLine
	settings  map[string]string
	changes   []qrEvSettingChange
	notes     []string
	readings  []string
	seen      map[string]int // lines per log source
	lastSnap  time.Time
	pending   []string // trigger reasons waiting for the one-a-second limit
	nextSnap  int
	prevState map[string]bool // trigger conditions that held last second

	// Engine readers' state.
	prev          map[string]float64
	prevMet       map[string]float64
	lastReconnect time.Time // last reconnect attempt (q, exec)
	reconnects    int       // INNODB_METRICS counts of the last read (prev is replaced each second)
	own           int64     // statements this collector sent since the last status read
	ownSelect     int64
	logMark       time.Time // newest performance_schema.error_log row read
	logFile       string
	fileOff       int64
	filePart      string
	lastFile      time.Time
	slowFile      string
	pgStmts       bool
	dbName        string
	at            string // the server in dexServerOf's words
}

// ownSent is how many statements DBCanvas has sent to look at the server since the last call, and
// how many of them are SELECTs: this collector's, the gate poller's and the Explorer's.
func (s *qrEvServer) ownSent() (all, selects float64) {
	poll := s.srv.sent.Swap(0)
	dexAll, dexSelects := dexObsTake(s.at)
	all, selects = float64(s.own+poll+dexAll), float64(s.ownSelect+poll+dexSelects)
	s.own, s.ownSelect = 0, 0
	return all, selects
}

// qrEvidenceState is a run's evidence collector.
type qrEvidenceState struct {
	spec     qrEvidenceSpec
	servers  []*qrEvServer
	triggers []qrEvCompiled
	stop     chan struct{}
	wg       sync.WaitGroup
	stopped  bool
}

type qrEvCompiled struct {
	t      qrEvTrigger
	stateR *regexp.Regexp
	logR   *regexp.Regexp
}

func (run *qrRun) evState() *qrEvidenceState {
	run.mu.Lock()
	defer run.mu.Unlock()
	return run.ev
}

func (s *qrEvServer) has(src string) bool {
	srcs := s.run.evState().spec.Sources
	if len(srcs) == 0 {
		return true
	}
	for _, x := range srcs {
		if x == src {
			return true
		}
	}
	return false
}

// evidenceStart begins collecting when the run's cards start (after Setup).
func (run *qrRun) evidencePrepare() {
	spec := qrEvidenceSpec{}
	if run.sc.Evidence != nil {
		spec = *run.sc.Evidence
	}
	if spec.Off {
		return
	}
	ev := &qrEvidenceState{spec: spec, stop: make(chan struct{})}
	dexObsWatch(true)
	for _, t := range spec.Triggers {
		c := qrEvCompiled{t: t}
		var err error
		if t.State != "" {
			if c.stateR, err = regexp.Compile(t.State); err != nil {
				continue
			}
		}
		if t.LogPattern != "" {
			if c.logR, err = regexp.Compile(t.LogPattern); err != nil {
				continue
			}
		}
		ev.triggers = append(ev.triggers, c)
	}
	keys := make([]string, 0, len(run.servers))
	for k := range run.servers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		srv := run.servers[k]
		if srv.proxy {
			continue // a proxy's counters are not the server's
		}
		s := &qrEvServer{run: run, key: k, label: srv.label, engine: srv.engine, srv: srv,
			seen: map[string]int{}, prevState: map[string]bool{}, prev: map[string]float64{}}
		for _, c := range run.cards {
			if c.target.key == k {
				s.stackID, s.containerID = c.target.stackID, c.target.containerID
				s.canExec = c.target.k8s == nil && c.target.containerID != ""
				s.dbName = c.spec.Database
				break
			}
		}
		ev.servers = append(ev.servers, s)
	}
	run.mu.Lock()
	run.ev = ev
	run.mu.Unlock()
	// Connect, read the baseline and raise the settings on every server at once, and
	// wait: the cards start only after.
	var wg sync.WaitGroup
	for _, s := range ev.servers {
		wg.Add(1)
		go func(s *qrEvServer) {
			defer wg.Done()
			s.ok = s.prepare(ev)
		}(s)
	}
	wg.Wait()
}

// evidenceStart starts each server's collector once the cards have started.
func (run *qrRun) evidenceStart() {
	ev := run.evState()
	if ev == nil {
		return
	}
	for _, s := range ev.servers {
		if !s.ok {
			continue
		}
		ev.wg.Add(1)
		go func(s *qrEvServer) {
			defer ev.wg.Done()
			s.collect(ev)
		}(s)
	}
}

// prepare connects, reads the settings and the counters' baseline, and raises what the
// run asked for. It runs before the cards start (evidencePrepare), so the first second's
// deltas and the raised settings cover the whole run.
func (s *qrEvServer) prepare(ev *qrEvidenceState) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	conn, err := s.srv.db.Conn(ctx)
	cancel()
	if err != nil {
		s.note("evidence: cannot connect to %s: %v", s.label, err)
		return false
	}
	s.conn = conn
	s.mu.Lock()
	s.init()
	s.raiseSettings(ev.spec.Settings)
	s.mu.Unlock()
	s.prepared = true
	return true
}

// collect is one server's collector: take the start snapshot, then a lane second each
// second until stopped.
func (s *qrEvServer) collect(ev *qrEvidenceState) {
	if !s.prepared && !s.prepare(ev) {
		return
	}
	s.snapshot("run start")
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ev.stop:
			return
		case <-tick.C:
			s.second(ev)
		}
	}
}

// second reads one lane second, the error log, and fires triggers.
func (s *qrEvServer) second(ev *qrEvidenceState) {
	now := time.Now()
	t := int(now.Sub(s.run.start) / time.Second)
	var ls qrLaneSecond
	var lines []qrEvLogLine
	s.mu.Lock()
	if s.engine == "mysql" {
		ls, lines = s.mysqlSecond()
	} else {
		ls, lines = s.pgSecond()
	}
	s.mu.Unlock()
	ls.T = t
	if s.canExec && time.Since(s.lastFile) >= qrEvFileEvery {
		s.lastFile = time.Now()
		lines = append(lines, s.tailFile()...)
	}
	s.dmu.Lock()
	s.lane = append(s.lane, ls)
	s.addLogs(lines)
	pending := s.pending
	s.pending = nil
	s.dmu.Unlock()
	// Triggers.
	var why []string
	why = append(why, pending...)
	for i, c := range ev.triggers {
		key := strconv.Itoa(i)
		holds := false
		switch c.t.On {
		case "counter":
			if v, ok := ls.Values[c.t.Counter]; ok {
				holds = qrCompare(v, c.t.Op, c.t.Value)
			}
			if holds && !s.prevState[key] {
				why = append(why, fmt.Sprintf("%s %s %g", c.t.Counter, c.t.Op, c.t.Value))
			}
		case "state":
			for st, n := range ls.States {
				if n > 0 && c.stateR != nil && c.stateR.MatchString(st) {
					holds = true
					if !s.prevState[key] {
						why = append(why, fmt.Sprintf("state seen: %s", st))
					}
					break
				}
			}
		case "log":
			for _, l := range lines {
				if c.logR != nil && c.logR.MatchString(l.Code+" "+l.Text) {
					why = append(why, "log line: "+qrClip(l.Text, 60))
					break
				}
			}
		case "every":
			if c.t.EveryS > 0 && t > 0 && t%c.t.EveryS == 0 {
				why = append(why, fmt.Sprintf("every %d s", c.t.EveryS))
			}
		}
		s.prevState[key] = holds
	}
	if fired := why[len(pending):]; len(fired) > 0 {
		qrPktNotify(s.run.id, "evidence", strings.Join(fired, "; "))
	}
	if len(why) > 0 {
		s.snapshot(why...)
	}
}

// evidenceEvent is told of card events: "start", "finish", "first-error".
func (run *qrRun) evidenceEvent(kind string, c *qrCard) {
	ev := run.evState()
	if ev == nil || ev.stopped {
		return
	}
	var why string
	for _, t := range ev.triggers {
		if t.t.On != "card" || t.t.Event != kind {
			continue
		}
		if t.t.Card != "" && t.t.Card != c.spec.ID && !strings.EqualFold(t.t.Card, c.label) {
			continue
		}
		why = fmt.Sprintf("%s %s", c.label, strings.ReplaceAll(kind, "-", " "))
	}
	if why != "" {
		qrPktNotify(run.id, "evidence", why)
	}
	if kind == "first-error" && why == "" {
		why = c.label + " first error" // always, by default
	}
	if why == "" {
		return
	}
	for _, s := range ev.servers {
		if c.server == nil || s.key == c.server.key {
			go s.snapshot(why)
		}
	}
}

// evidenceStop ends collection when every card has finished, before the run is saved:
// the end snapshot, the last log lines, the slow log of the run's window, the readings,
// and the settings put back.
func (run *qrRun) evidenceStop() {
	ev := run.evState()
	if ev == nil || ev.stopped {
		return
	}
	ev.stopped = true
	defer dexObsWatch(false)
	close(ev.stop)
	ev.wg.Wait()
	var wg sync.WaitGroup
	for _, s := range ev.servers {
		if s.conn == nil {
			continue
		}
		wg.Add(1)
		go func(s *qrEvServer) {
			defer wg.Done()
			// One last second, so the counters' deltas run to the end of the run. The card
			// sessions are closed by now; PostgreSQL backends publish their pending counters
			// as they exit, so it is read a moment later.
			if s.engine == "postgres" {
				time.Sleep(500 * time.Millisecond)
			}
			s.second(ev)
			s.dmu.Lock()
			s.lastSnap = time.Time{} // the end snapshot is never held back
			s.dmu.Unlock()
			s.snapshot("run end")
			if s.canExec {
				lines := s.tailFile()
				if s.engine == "mysql" {
					lines = append(lines, s.mysqlSlowLog()...)
				}
				s.dmu.Lock()
				s.addLogs(lines)
				s.dmu.Unlock()
			}
			s.runReadings()
			s.mu.Lock()
			s.restoreSettings()
			s.mu.Unlock()
			s.conn.Close()
		}(s)
	}
	wg.Wait()
}

// ---- reading helpers ----

// q runs one evidence statement on the collector's connection, counted as its own.
func (s *qrEvServer) q(sqlText string, args ...any) (*sql.Rows, context.CancelFunc, error) {
	ctx, cancel := context.WithTimeout(context.Background(), qrEvQueryTimeout)
	s.own++
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(sqlText)), "SELECT") {
		s.ownSelect++
	}
	rows, err := s.conn.QueryContext(ctx, dexTaggedLook(s.engine, sqlText, qrEvToken), args...)
	if err != nil && qrEvConnGone(err) && s.reconnect() {
		rows, err = s.conn.QueryContext(ctx, dexTaggedLook(s.engine, sqlText, qrEvToken), args...)
	}
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return rows, cancel, nil
}

// qrEvConnGone tells whether err means the collector's connection is gone (the server
// restarted or dropped it), so a new connection may succeed.
func qrEvConnGone(err error) bool {
	if errors.Is(err, sql.ErrConnDone) || errors.Is(err, driver.ErrBadConn) {
		return true
	}
	m := err.Error()
	for _, t := range []string{"connection is already closed", "invalid connection", "broken pipe",
		"connection reset", "Server shutdown in progress", "server closed the connection", "EOF",
		"terminating connection due to administrator command"} {
		if strings.Contains(m, t) {
			return true
		}
	}
	return false
}

// reconnect replaces the collector's connection, at most once every 2 s so a server
// that is still down is not hammered each second.
func (s *qrEvServer) reconnect() bool {
	if time.Since(s.lastReconnect) < 2*time.Second {
		return false
	}
	s.lastReconnect = time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := s.srv.db.Conn(ctx)
	if err != nil {
		return false
	}
	if err := conn.PingContext(ctx); err != nil {
		conn.Close()
		return false
	}
	if s.conn != nil {
		s.conn.Close()
	}
	s.conn = conn
	s.reconnects++
	if s.reconnects == 1 {
		s.note("evidence: reconnected to %s after the connection was lost", s.label)
	}
	return true
}

// exec runs a statement that returns nothing.
func (s *qrEvServer) exec(sqlText string, args ...any) error {
	ctx, cancel := context.WithTimeout(context.Background(), qrEvQueryTimeout)
	defer cancel()
	s.own++
	_, err := s.conn.ExecContext(ctx, dexTaggedLook(s.engine, sqlText, qrEvToken), args...)
	if err != nil && qrEvConnGone(err) && s.reconnect() {
		_, err = s.conn.ExecContext(ctx, dexTaggedLook(s.engine, sqlText, qrEvToken), args...)
	}
	return err
}

// table reads a statement as a section, at most qrEvMaxRows rows.
func (s *qrEvServer) table(name, sqlText string, args ...any) qrEvSection {
	sec := qrEvSection{Name: name}
	rows, cancel, err := s.q(sqlText, args...)
	if err != nil {
		sec.Error = err.Error()
		return sec
	}
	defer cancel()
	defer rows.Close()
	sec.Columns, _ = rows.Columns()
	vals := make([]sql.RawBytes, len(sec.Columns))
	ptrs := make([]any, len(vals))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if len(sec.Rows) >= qrEvMaxRows {
			sec.More = true
			continue
		}
		if err := rows.Scan(ptrs...); err != nil {
			sec.Error = err.Error()
			return sec
		}
		// SHOW ENGINE INNODB STATUS is one long text that names, among the transactions,
		// this collector's own statement: it is kept whole and not taken for that statement.
		whole := name == "InnoDB status"
		row := make([]string, len(vals))
		for i, v := range vals {
			switch {
			case v == nil:
				row[i] = "NULL"
			case whole:
				row[i] = qrClip(string(v), 1<<20)
			default:
				row[i] = qrClip(string(v), 2000)
			}
		}
		if !whole && strings.Contains(strings.Join(row, " "), qrEvToken) {
			continue // this collector's own statement
		}
		sec.Rows = append(sec.Rows, row)
	}
	if err := rows.Err(); err != nil {
		sec.Error = err.Error()
	}
	return sec
}

// pairs reads two-column rows (name, number).
func (s *qrEvServer) pairs(sqlText string, args ...any) (map[string]float64, error) {
	rows, cancel, err := s.q(sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer cancel()
	defer rows.Close()
	out := map[string]float64{}
	for rows.Next() {
		var k string
		var v sql.NullString
		if rows.Scan(&k, &v) != nil {
			continue
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(v.String), 64); err == nil {
			out[k] = f
		}
	}
	return out, rows.Err()
}

// one reads a single value.
func (s *qrEvServer) one(sqlText string, args ...any) (string, error) {
	rows, cancel, err := s.q(sqlText, args...)
	if err != nil {
		return "", err
	}
	defer cancel()
	defer rows.Close()
	var v sql.NullString
	if rows.Next() {
		if err := rows.Scan(&v); err != nil {
			return "", err
		}
	}
	return v.String, rows.Err()
}

func (s *qrEvServer) note(f string, a ...any) {
	s.dmu.Lock()
	s.notes = append(s.notes, fmt.Sprintf(f, a...))
	s.dmu.Unlock()
}

// qrEvDeltas turns counters into per-second deltas against the last read. A counter
// that went down (a restart, a FLUSH STATUS) counts from zero. Gauges are kept as read.
// own is subtracted from each counter named in ownOf (the collector's own statements).
func qrEvDeltas(prev, cur map[string]float64, gauges map[string]bool, ownOf map[string]float64) map[string]float64 {
	out := map[string]float64{}
	for k, v := range cur {
		if gauges[k] {
			out[k] = v
			continue
		}
		p, ok := prev[k]
		if !ok {
			continue // the first read has no delta
		}
		d := v - p
		if d < 0 {
			d = v
		}
		d -= ownOf[k]
		if d < 0 {
			d = 0
		}
		out[k] = d
	}
	return out
}

// ---- snapshots ----

// snapshot takes a whole snapshot, at most one a second: a trigger inside the second
// after the last one waits for the next second, its reason kept.
func (s *qrEvServer) snapshot(why ...string) {
	if s.conn == nil {
		return
	}
	if ev := s.run.evState(); ev != nil && ev.stopped && (len(why) == 0 || why[0] != "run end") {
		return // a late trigger after the run's end
	}
	s.dmu.Lock()
	if !s.lastSnap.IsZero() && time.Since(s.lastSnap) < time.Second {
		s.pending = qrEvMergeWhy(s.pending, why)
		s.dmu.Unlock()
		return
	}
	if len(s.snaps) >= qrEvMaxSnapshots && why[0] != "run end" {
		s.dmu.Unlock()
		return
	}
	s.lastSnap = time.Now()
	s.nextSnap++
	id := s.nextSnap
	s.dmu.Unlock()
	start := time.Now()
	snap := &qrEvSnapshot{ID: id, Server: s.label, Ms: start.Sub(s.run.start).Milliseconds(), Why: why}
	s.mu.Lock()
	if s.engine == "mysql" {
		snap.Sections = s.mysqlSnapshot(why)
	} else {
		snap.Sections = s.pgSnapshot(why)
	}
	s.mu.Unlock()
	for _, k := range s.run.evState().spec.Take {
		if k == "" || k == "snapshot" {
			continue
		}
		out, err := s.run.faultsTake(s.key, k)
		sec := qrEvSection{Name: qrEvTakeName(k), Text: out}
		if err != nil {
			sec.Error = err.Error()
		}
		snap.Sections = append(snap.Sections, sec)
	}
	snap.TookMs = time.Since(start).Milliseconds()
	s.dmu.Lock()
	settings := s.settings
	s.dmu.Unlock()
	snap.Reading = qrEvReadings(s.engine, snap, settings)
	s.dmu.Lock()
	s.snaps = append(s.snaps, snap)
	s.dmu.Unlock()
}

func qrEvTakeName(k string) string {
	switch k {
	case "stacks":
		return "Stacks"
	case "gcore":
		return "Live core"
	case "abort":
		return "Abort"
	}
	return k
}

func qrEvMergeWhy(have, add []string) []string {
	for _, w := range add {
		dup := false
		for _, h := range have {
			if h == w {
				dup = true
			}
		}
		if !dup {
			have = append(have, w)
		}
	}
	return have
}

// takeNow is the page's "take a snapshot now".
func (s *qrEvServer) takeNow() *qrEvSnapshot {
	s.dmu.Lock()
	s.lastSnap = time.Time{}
	n := len(s.snaps)
	s.dmu.Unlock()
	s.snapshot("taken from the page")
	s.dmu.Lock()
	defer s.dmu.Unlock()
	if len(s.snaps) > n {
		return s.snaps[len(s.snaps)-1]
	}
	return nil
}

// ---- logs ----

// addLogs keeps log lines, tagging each with the card whose token it carries. Caller
// holds dmu.
func (s *qrEvServer) addLogs(lines []qrEvLogLine) {
	for _, l := range lines {
		if strings.Contains(l.Text, qrEvToken) {
			continue
		}
		if i := strings.Index(l.Text, qrMarker+"-"+s.run.id+"-"); i >= 0 {
			rest := l.Text[i+len(qrMarker+"-"+s.run.id+"-"):]
			if j := strings.IndexAny(rest, " */"); j > 0 {
				rest = rest[:j]
			}
			if c := s.run.cardByID(rest); c != nil {
				l.Card = c.label
			}
		}
		s.seen[l.Source]++
		if len(s.logs) < qrEvMaxLogLines {
			s.logs = append(s.logs, l)
		}
	}
}

// nodeExec runs a shell script on the server's node, as the node's exec endpoint does.
func (s *qrEvServer) nodeExec(script string, args ...string) (string, error) {
	if !s.canExec || s.run.app == nil {
		return "", fmt.Errorf("no shell on this target")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	eng := s.run.app.dialEngine(s.stackID, s.containerID)
	cmd := append([]string{"/bin/sh", "-c", script, "sh"}, args...)
	res, err := eng.ExecInput(withEngine(ctx, eng), s.containerID, "", cmd, nil, nil)
	if err != nil {
		return "", err
	}
	if res.Code != 0 {
		return res.Stdout, fmt.Errorf("exit %d: %s", res.Code, qrClip(strings.TrimSpace(res.Stderr), 200))
	}
	return res.Stdout, nil
}

// tailFile reads what the log file gained since the last read (256 KiB at most each
// time). The first call only finds the file's end.
func (s *qrEvServer) tailFile() []qrEvLogLine {
	if s.logFile == "" || !s.has("errorfile") && !s.has("serverlog") {
		return nil
	}
	if s.fileOff < 0 {
		return nil
	}
	out, err := s.nodeExec(`f="$1"; off="$2"; [ -r "$f" ] || exit 3; sz=$(stat -c %s "$f"); [ "$sz" -lt "$off" ] && off=0; echo "$sz"; tail -c +$((off+1)) "$f" | head -c 262144`, s.logFile, strconv.FormatInt(s.fileOff, 10))
	if err != nil {
		s.fileOff = -1
		s.note("evidence: cannot read %s on %s: %v", s.logFile, s.label, err)
		return nil
	}
	nl := strings.IndexByte(out, '\n')
	if nl < 0 {
		return nil
	}
	size, _ := strconv.ParseInt(strings.TrimSpace(out[:nl]), 10, 64)
	body := out[nl+1:]
	prevOff := s.fileOff
	if size < prevOff {
		prevOff = 0
	}
	s.fileOff = prevOff + int64(len(body))
	if s.fileOff > size {
		s.fileOff = size
	}
	text := s.filePart + body
	lines := strings.Split(text, "\n")
	s.filePart = lines[len(lines)-1]
	lines = lines[:len(lines)-1]
	src := "file"
	if s.engine == "postgres" {
		src = "server log"
	}
	var res []qrEvLogLine
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		ms := time.Since(s.run.start).Milliseconds()
		if t, ok := qrEvLineTime(l); ok {
			ms = t.Sub(s.run.start).Milliseconds()
		}
		ll := qrEvLogLine{Ms: ms, Source: src, Text: qrClip(l, 2000)}
		if m := qrEvMyCode.FindStringSubmatch(l); m != nil {
			ll.Prio, ll.Code = m[1], m[2]
		} else if m := qrEvPgLevel.FindStringSubmatch(l); m != nil {
			ll.Prio = m[1]
		}
		res = append(res, ll)
	}
	return res
}

var (
	qrEvMyCode  = regexp.MustCompile(`\[(System|ERROR|Error|Warning|Note)\] \[(MY-\d+)\]`)
	qrEvPgLevel = regexp.MustCompile(`\b(LOG|ERROR|WARNING|FATAL|PANIC|DETAIL|STATEMENT|HINT|CONTEXT):`)
	qrEvTimeRe  = regexp.MustCompile(`^(\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(?:\.\d+)?)(Z|[+-]\d\d:?\d\d| [A-Z]{2,5})?`)
)

// qrEvLineTime reads a log line's leading timestamp: MySQL's 2026-12-18T12:19:51.674855Z,
// PostgreSQL's 2026-12-18 12:19:51.674 UTC.
func qrEvLineTime(l string) (time.Time, bool) {
	m := qrEvTimeRe.FindStringSubmatch(l)
	if m == nil {
		return time.Time{}, false
	}
	ts := strings.Replace(m[1], " ", "T", 1)
	zone := strings.TrimSpace(m[2])
	switch {
	case zone == "" || zone == "Z" || zone == "UTC" || zone == "GMT":
		t, err := time.Parse("2006-01-02T15:04:05.999999999", ts)
		return t.UTC(), err == nil
	case zone[0] == '+' || zone[0] == '-':
		if len(zone) == 5 {
			zone = zone[:3] + ":" + zone[3:]
		}
		t, err := time.Parse(time.RFC3339Nano, ts+zone)
		return t, err == nil
	}
	if loc, err := time.LoadLocation(zone); err == nil {
		t, err := time.ParseInLocation("2006-01-02T15:04:05.999999999", ts, loc)
		return t, err == nil
	}
	return time.Time{}, false
}

// ---- settings ----

func (s *qrEvServer) raiseSettings(want map[string]string) {
	if len(want) == 0 {
		return
	}
	want = qrEvImpliedSettings(s.engine, want, s.settings)
	names := make([]string, 0, len(want))
	for k := range want {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		var ch qrEvSettingChange
		var err error
		if s.engine == "mysql" {
			ch, err = s.mysqlRaise(name, want[name])
		} else {
			ch, err = s.pgRaise(name, want[name])
		}
		if err != nil {
			s.note("evidence: could not set %s = %s on %s: %v", name, want[name], s.label, err)
			continue
		}
		s.dmu.Lock()
		s.changes = append(s.changes, ch)
		s.dmu.Unlock()
	}
}

// qrEvImpliedSettings adds what a setting needs to show anything:
// innodb_print_all_deadlocks writes nothing below log_error_verbosity 3 (Appendix B3).
func qrEvImpliedSettings(engine string, want, current map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range want {
		out[k] = v
	}
	if engine == "mysql" {
		if v, ok := out["innodb_print_all_deadlocks"]; ok && qrEvOn(v) {
			if _, set := out["log_error_verbosity"]; !set && current["log_error_verbosity"] != "3" {
				out["log_error_verbosity"] = "3"
			}
		}
	}
	return out
}

func qrEvOn(v string) bool {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "1", "ON", "TRUE", "YES":
		return true
	}
	return false
}

// restoreSettings puts back what the run changed, unless someone changed it meanwhile.
// qrEvAlreadyBack is returned by a restore that found the setting at its own value
// again, typically because the server restarted during the run.
type qrEvAlreadyBack struct{}

func (qrEvAlreadyBack) Error() string {
	return "already back to its own value (the server restarted during the run?)"
}

func (s *qrEvServer) restoreSettings() {
	// A reconnect may be needed after a restart; allow it at once.
	s.lastReconnect = time.Time{}
	s.dmu.Lock()
	changes := append([]qrEvSettingChange(nil), s.changes...)
	s.dmu.Unlock()
	for i := len(changes) - 1; i >= 0; i-- {
		ch := &changes[i]
		var err error
		if s.engine == "mysql" {
			err = s.mysqlRestore(ch)
		} else {
			err = s.pgRestore(ch)
		}
		var back qrEvAlreadyBack
		switch {
		case errors.As(err, &back):
			ch.Restored = true
			ch.Note = back.Error()
		case err != nil:
			ch.Note = err.Error()
		default:
			ch.Restored = true
		}
	}
	s.dmu.Lock()
	s.changes = changes
	s.dmu.Unlock()
}

// ---- readings ----

// qrEvSection lookup by name.
func qrEvFind(snap *qrEvSnapshot, name string) *qrEvSection {
	for i := range snap.Sections {
		if snap.Sections[i].Name == name {
			return &snap.Sections[i]
		}
	}
	return nil
}

func (sec *qrEvSection) col(name string) int {
	for i, c := range sec.Columns {
		if strings.EqualFold(c, name) {
			return i
		}
	}
	return -1
}

// qrEvReadings says what a snapshot shows, in the form of Appendix B's readings.
func qrEvReadings(engine string, snap *qrEvSnapshot, settings map[string]string) []string {
	if engine == "postgres" {
		return qrEvPgReadings(snap)
	}
	var out []string
	// Metadata-lock queue: a pending EXCLUSIVE with others pending behind it.
	if ml := qrEvFind(snap, "Metadata locks"); ml != nil {
		out = append(out, qrEvMDLReading(ml)...)
	}
	// Row-lock waits hidden behind `updating`.
	if lw := qrEvFind(snap, "sys.innodb_lock_waits"); lw != nil && len(lw.Rows) > 0 {
		out = append(out, qrEvRowLockReading(lw, qrEvFind(snap, "Processlist"))...)
	}
	return out
}

// qrEvMDLReading follows the metadata-lock queue to the lock everyone waits on.
func qrEvMDLReading(ml *qrEvSection) []string {
	ty, sch, obj, lt, st, pid := ml.col("OBJECT_TYPE"), ml.col("OBJECT_SCHEMA"), ml.col("OBJECT_NAME"), ml.col("LOCK_TYPE"), ml.col("LOCK_STATUS"), ml.col("PROCESSLIST_ID")
	if ty < 0 || obj < 0 || lt < 0 || st < 0 || pid < 0 {
		return nil
	}
	type lock struct{ kind, status, pid string }
	byObj := map[string][]lock{}
	var order []string
	for _, r := range ml.Rows {
		if r[ty] != "TABLE" {
			continue
		}
		name := r[obj]
		if sch >= 0 && r[sch] != "NULL" {
			name = r[sch] + "." + r[obj]
		}
		if _, ok := byObj[name]; !ok {
			order = append(order, name)
		}
		byObj[name] = append(byObj[name], lock{r[lt], r[st], r[pid]})
	}
	var out []string
	for _, name := range order {
		locks := byObj[name]
		var excl string
		var holders, waiters []string
		for _, l := range locks {
			switch {
			case l.status == "PENDING" && l.kind == "EXCLUSIVE":
				excl = l.pid
			case l.status == "PENDING":
				waiters = append(waiters, l.pid)
			}
		}
		if excl == "" {
			continue
		}
		for _, l := range locks {
			if l.status == "GRANTED" && l.pid != excl && strings.HasPrefix(l.kind, "SHARED") {
				holders = append(holders, fmt.Sprintf("id %s (%s)", l.pid, l.kind))
			}
		}
		holder := "a session holding a shared lock"
		if len(holders) > 0 {
			holder = strings.Join(qrEvUniq(holders), ", ")
		}
		if len(waiters) > 0 {
			out = append(out, fmt.Sprintf("The %d session(s) waiting on %s queue behind id %s's pending EXCLUSIVE metadata lock, not behind %s, whose shared lock would let them in. Killing id %s frees them at once; ending %s lets id %s finish first.",
				len(qrEvUniq(waiters)), name, excl, holder, excl, holder, excl))
		} else {
			out = append(out, fmt.Sprintf("id %s waits for an EXCLUSIVE metadata lock on %s, held by %s: an open transaction or a running statement.", excl, name, holder))
		}
	}
	if len(out) > 0 {
		out = append(out, "InnoDB knows nothing of metadata locks and nothing is logged: only the processlist and metadata_locks show this cause.")
	}
	return out
}

// qrEvRowLockReading names the root blocker of row-lock waits and says how the
// processlist shows them.
func qrEvRowLockReading(lw, pl *qrEvSection) []string {
	wp, bp := lw.col("waiting_pid"), lw.col("blocking_pid")
	if wp < 0 || bp < 0 {
		return nil
	}
	waiting := map[string]bool{}
	for _, r := range lw.Rows {
		waiting[r[wp]] = true
	}
	var roots []string
	for _, r := range lw.Rows {
		if !waiting[r[bp]] {
			roots = append(roots, r[bp])
		}
	}
	roots = qrEvUniq(roots)
	out := []string{fmt.Sprintf("%d session(s) wait on row locks; the root blocker is id %s, the one that is not itself waiting (sys.innodb_lock_waits lists every pair, waiters included).",
		len(waiting), strings.Join(roots, ", id "))}
	if pl != nil {
		id, state := pl.col("ID"), pl.col("STATE")
		if id >= 0 && state >= 0 {
			states := map[string]int{}
			for _, r := range pl.Rows {
				if waiting[r[id]] {
					states[r[state]]++
				}
			}
			var parts []string
			for k, v := range states {
				if k == "" || k == "NULL" {
					k = "(no state)"
				}
				parts = append(parts, fmt.Sprintf("%q × %d", k, v))
			}
			sort.Strings(parts)
			if len(parts) > 0 {
				out = append(out, "The processlist shows these waiters as "+strings.Join(parts, ", ")+": no state says \"lock\", so never read \"no lock state\" as \"no lock wait\".")
			}
		}
	}
	return out
}

func qrEvUniq(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range in {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// runReadings reads the whole run on one server: deadlock counts, what the error log
// could show.
func (s *qrEvServer) runReadings() {
	s.dmu.Lock()
	lane := s.lane
	// The settings as they were during the run: what was read at its start, with what
	// the run raised for its length.
	settings := make(map[string]string, len(s.settings))
	for k, v := range s.settings {
		settings[k] = v
	}
	for _, ch := range s.changes {
		settings[ch.Name] = ch.Set
	}
	var latestDeadlock bool
	if n := len(s.snaps); n > 0 {
		if sec := qrEvFind(s.snaps[n-1], "InnoDB status: LATEST DETECTED DEADLOCK"); sec != nil && strings.TrimSpace(sec.Text) != "" {
			latestDeadlock = true
		}
	}
	errLines := s.seen["error_log"] + s.seen["file"]
	s.dmu.Unlock()
	var clientDeadlocks int64
	var limits []string // innodb_lock_wait_timeout of the cards that ran into it
	for _, c := range s.run.cards {
		if c.server != nil && c.server.key == s.key && c.rec != nil {
			for _, e := range c.rec.errorClasses() {
				switch e.Class {
				case qrClassDeadlock:
					clientDeadlocks += e.Count
				case qrClassLockTimeout:
					limits = append(limits, qrEvCardLockWait(c.label, c.lockWaitS, c.spec.SQL))
				}
			}
		}
	}
	r := qrEvRunReadings(s.engine, lane, settings, latestDeadlock, errLines, clientDeadlocks, limits)
	s.dmu.Lock()
	s.readings = r
	s.dmu.Unlock()
}

// qrEvCardLockWait is the innodb_lock_wait_timeout of a card's sessions: as it was after their
// Setup, unless the body sets it itself.
func qrEvCardLockWait(label, afterSetup, body string) string {
	if afterSetup == "" || strings.Contains(strings.ToLower(body), "innodb_lock_wait_timeout") {
		return "set by " + label
	}
	return afterSetup + " s in " + label
}

// qrEvRunReadings is the run-level reading of one server's lane and settings. limits are the
// innodb_lock_wait_timeout of the cards whose statements timed out (qrEvCardLockWait).
func qrEvRunReadings(engine string, lane []qrLaneSecond, settings map[string]string, latestDeadlock bool, errLines int, clientDeadlocks int64, limits []string) []string {
	var out []string
	sum := func(k string) float64 {
		var t float64
		for _, l := range lane {
			t += l.Values[k]
		}
		return t
	}
	if engine == "mysql" {
		dl := sum("lock_deadlocks")
		if dl > 1 && latestDeadlock {
			out = append(out, fmt.Sprintf("%.0f deadlocks in this run (INNODB_METRICS lock_deadlocks); SHOW ENGINE INNODB STATUS shows only the latest one, so the rate is in the counter or the clients' errors.", dl))
		} else if dl > 0 {
			out = append(out, fmt.Sprintf("%.0f deadlock(s) in this run (lock_deadlocks).", dl))
		}
		if v := settings["log_error_verbosity"]; v != "" && v != "3" {
			if qrEvOn(settings["innodb_print_all_deadlocks"]) {
				out = append(out, fmt.Sprintf("innodb_print_all_deadlocks is ON but log_error_verbosity is %s: the deadlock dumps are Notes, which are not written. Raise verbosity to 3 to see them.", v))
			} else if dl > 0 {
				out = append(out, fmt.Sprintf("The error log was read at log_error_verbosity %s: an error log without deadlock dumps does not mean there were none.", v))
			}
		}
		if lt := sum("lock_timeouts"); lt > 0 {
			limit := settings["innodb_lock_wait_timeout"] + " s"
			if len(limits) > 0 {
				limit = strings.Join(limits, ", ") + "; the server's own is " + limit
			}
			out = append(out, fmt.Sprintf("%.0f lock wait timeout(s) (lock_timeouts); Innodb_row_lock_time_max reaching innodb_lock_wait_timeout (%s) is their trace in a status capture.", lt, limit))
		}
	} else {
		dl := sum("deadlocks")
		if dl > 0 || clientDeadlocks > 0 {
			match := "matching"
			if float64(clientDeadlocks) != dl {
				match = "against"
			}
			out = append(out, fmt.Sprintf("pg_stat_database.deadlocks rose by %.0f, %s the clients' %d 40P01 error(s).", dl, match, clientDeadlocks))
		}
		if settings["log_lock_waits"] == "off" {
			out = append(out, "log_lock_waits is off: lock waits longer than deadlock_timeout are not logged.")
		}
	}
	if errLines == 0 && engine == "mysql" {
		out = append(out, "Error log: no lines in this run.")
	}
	return out
}

// ---- the view ----

type qrEvServerView struct {
	Key       string              `json:"key"`
	Label     string              `json:"label"`
	Engine    string              `json:"engine"`
	Gauges    []string            `json:"gauges,omitempty"`
	Lane      []qrLaneSecond      `json:"lane,omitempty"`
	Marks     []qrEvMark          `json:"marks,omitempty"`
	Logs      []qrEvLogLine       `json:"logs,omitempty"`
	Seen      map[string]int      `json:"seen,omitempty"`
	Settings  map[string]string   `json:"settings,omitempty"`
	Changes   []qrEvSettingChange `json:"changes,omitempty"`
	Notes     []string            `json:"notes,omitempty"`
	Readings  []string            `json:"readings,omitempty"`
	Snapshots []*qrEvSnapshot     `json:"snapshots,omitempty"`
}

type qrEvidenceView struct {
	Servers []qrEvServerView `json:"servers"`
}

// evidenceView is the run's evidence from second `since` on; full adds every snapshot
// (a saved run keeps them).
func (run *qrRun) evidenceView(since int, full bool) *qrEvidenceView {
	ev := run.evState()
	if ev == nil {
		return nil
	}
	v := &qrEvidenceView{}
	for _, s := range ev.servers {
		v.Servers = append(v.Servers, s.view(since, full, 0, -1))
	}
	return v
}

func (s *qrEvServer) view(since int, full bool, fromMs, toMs int64) qrEvServerView {
	s.dmu.Lock()
	defer s.dmu.Unlock()
	sv := qrEvServerView{Key: s.key, Label: s.label, Engine: s.engine, Settings: s.settings,
		Changes: s.changes, Notes: s.notes, Readings: s.readings, Seen: map[string]int{}}
	for k, n := range s.seen {
		sv.Seen[k] = n
	}
	if s.engine == "mysql" {
		sv.Gauges = qrEvMyGaugeList
	} else {
		sv.Gauges = qrEvPgGaugeList
	}
	from := since - 1
	for _, l := range s.lane {
		if l.T >= from && (toMs < 0 || int64(l.T)*1000 <= toMs) && int64(l.T)*1000 >= fromMs {
			sv.Lane = append(sv.Lane, l)
		}
	}
	for _, sn := range s.snaps {
		sv.Marks = append(sv.Marks, qrEvMark{ID: sn.ID, Ms: sn.Ms, Why: sn.Why})
		if full {
			sv.Snapshots = append(sv.Snapshots, sn)
		}
	}
	sinceMs := int64(from) * 1000
	if fromMs > sinceMs {
		sinceMs = fromMs
	}
	for _, l := range s.logs {
		if l.Ms >= sinceMs && (toMs < 0 || l.Ms <= toMs) {
			sv.Logs = append(sv.Logs, l)
		}
	}
	return sv
}

// ---- HTTP ----

// handleQueryRunEvidence is a run's evidence: ?server= (key or label), ?source=lane,
// logs, snapshots or settings (all when absent), ?snapshot=<id> for one snapshot whole,
// ?from=&to= in ms from the run's start.
func (a *App) handleQueryRunEvidence(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	q := r.URL.Query()
	run := qrGet(r.PathValue("id"))
	if run == nil {
		// A saved run carries its evidence in its snapshot.
		if raw := a.qrSaved(r.PathValue("id")); raw != nil {
			var saved struct {
				Evidence json.RawMessage `json:"evidence"`
			}
			json.Unmarshal(raw, &saved)
			if len(saved.Evidence) == 0 {
				saved.Evidence = json.RawMessage(`{"servers":[]}`)
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write(saved.Evidence)
			return
		}
		writeErr(w, http.StatusNotFound, "run not found")
		return
	}
	ev := run.evState()
	if ev == nil {
		writeJSON(w, http.StatusOK, qrEvidenceView{Servers: []qrEvServerView{}})
		return
	}
	from, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	to := int64(-1)
	if x := q.Get("to"); x != "" {
		to, _ = strconv.ParseInt(x, 10, 64)
	}
	want := q.Get("server")
	if id := q.Get("snapshot"); id != "" {
		n, _ := strconv.Atoi(id)
		for _, s := range ev.servers {
			if want != "" && want != s.key && want != s.label {
				continue
			}
			s.dmu.Lock()
			for _, sn := range s.snaps {
				if sn.ID == n {
					s.dmu.Unlock()
					writeJSON(w, http.StatusOK, sn)
					return
				}
			}
			s.dmu.Unlock()
		}
		writeErr(w, http.StatusNotFound, "no such snapshot")
		return
	}
	src := q.Get("source")
	out := qrEvidenceView{Servers: []qrEvServerView{}}
	for _, s := range ev.servers {
		if want != "" && want != s.key && want != s.label {
			continue
		}
		sv := s.view(0, src == "snapshots", from, to)
		switch src {
		case "lane":
			sv.Logs, sv.Marks = nil, nil
		case "logs":
			sv.Lane, sv.Marks = nil, nil
		case "snapshots":
			sv.Lane, sv.Logs = nil, nil
		case "settings":
			sv.Lane, sv.Logs, sv.Marks = nil, nil, nil
		}
		out.Servers = append(out.Servers, sv)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleQueryRunEvidenceSnapshot takes a snapshot now: {server?, take?: [stacks|gcore]}.
func (a *App) handleQueryRunEvidenceSnapshot(w http.ResponseWriter, r *http.Request) {
	run, ok := a.qrOwnedRun(w, r)
	if !ok {
		return
	}
	var body struct {
		Server string   `json:"server"`
		Take   []string `json:"take"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	ev := run.evState()
	if ev == nil || ev.stopped {
		writeErr(w, http.StatusConflict, "evidence is collected only while the run is running")
		return
	}
	var out []*qrEvSnapshot
	for _, s := range ev.servers {
		if body.Server != "" && body.Server != s.key && body.Server != s.label {
			continue
		}
		sn := s.takeNow()
		if sn == nil {
			continue
		}
		for _, k := range body.Take {
			if k == "" || k == "snapshot" {
				continue
			}
			txt, err := run.faultsTake(s.key, k)
			sec := qrEvSection{Name: qrEvTakeName(k), Text: txt}
			if err != nil {
				sec.Error = err.Error()
			}
			s.dmu.Lock()
			sn.Sections = append(sn.Sections, sec)
			s.dmu.Unlock()
		}
		out = append(out, sn)
	}
	if len(out) == 0 {
		writeErr(w, http.StatusNotFound, "no server of this run matches")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// handleQueryRunEvidenceCase hands the run's evidence to Case Analysis as one case:
// the error logs and slow log as files, each snapshot as text, and the lanes as a
// timeline (CSV).
func (a *App) handleQueryRunEvidenceCase(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	run := qrGet(r.PathValue("id"))
	if run == nil {
		writeErr(w, http.StatusNotFound, "run not found (evidence is kept in memory until the app restarts)")
		return
	}
	ev := run.evState()
	if ev == nil {
		writeErr(w, http.StatusConflict, "this run collected no evidence")
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	json.NewDecoder(r.Body).Decode(&body)
	title := strings.TrimSpace(body.Title)
	if title == "" {
		name := run.scenario
		if name == "" {
			name = "Query Runner run"
		}
		title = fmt.Sprintf("%s, %s", name, run.start.Format("2 Jan 15:04"))
	}
	if len(title) > caseMaxTitle {
		title = title[:caseMaxTitle]
	}
	c := caseRecord{Title: title, Notes: "Evidence of Query Runner run " + run.id + ".",
		Frames: []caseFrame{}, Nodes: []caseNode{}, Items: []caseItem{}}
	cid, err := a.store.CaseCreate(u.ID, c)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var ups []caseUpload
	for _, s := range ev.servers {
		ups = append(ups, qrEvCaseFiles(s)...)
	}
	added, skipped, err := a.caseAdd(u, cid, ups, "", []string{"query-runner"})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"caseId": cid, "added": added, "skipped": skipped})
}

// qrEvCaseFiles is one server's evidence as files.
func qrEvCaseFiles(s *qrEvServer) []caseUpload {
	s.dmu.Lock()
	defer s.dmu.Unlock()
	base := caseSlug(s.label)
	if base == "" {
		base = "server"
	}
	var ups []caseUpload
	bySrc := map[string]*strings.Builder{}
	for _, l := range s.logs {
		b := bySrc[l.Source]
		if b == nil {
			b = &strings.Builder{}
			bySrc[l.Source] = b
		}
		b.WriteString(l.Text)
		b.WriteByte('\n')
	}
	names := map[string]string{"file": "mysqld.log", "error_log": "error_log.txt", "slow": "slow.log", "server log": "postgresql.log"}
	for src, b := range bySrc {
		n := names[src]
		if n == "" {
			n = caseSlug(src) + ".log"
		}
		ups = append(ups, caseUpload{Name: base + "-" + n, Data: []byte(b.String())})
	}
	for _, sn := range s.snaps {
		var b strings.Builder
		fmt.Fprintf(&b, "Snapshot %d of %s at %.1f s (%s)\n", sn.ID, s.label, float64(sn.Ms)/1000, strings.Join(sn.Why, "; "))
		for _, r := range sn.Reading {
			b.WriteString("Reading: " + r + "\n")
		}
		for _, sec := range sn.Sections {
			b.WriteString("\n===== " + sec.Name + " =====\n")
			if sec.Error != "" {
				b.WriteString("(error: " + sec.Error + ")\n")
			}
			if sec.Text != "" {
				b.WriteString(sec.Text + "\n")
			}
			if len(sec.Columns) > 0 {
				b.WriteString(strings.Join(sec.Columns, "\t") + "\n")
				for _, row := range sec.Rows {
					b.WriteString(strings.Join(row, "\t") + "\n")
				}
			}
		}
		ups = append(ups, caseUpload{Name: fmt.Sprintf("%s-snapshot-%03d.txt", base, sn.ID), Data: []byte(b.String())})
	}
	// The lane as a timeline.
	keys := map[string]bool{}
	for _, l := range s.lane {
		for k := range l.Values {
			keys[k] = true
		}
	}
	cols := make([]string, 0, len(keys))
	for k := range keys {
		cols = append(cols, k)
	}
	sort.Strings(cols)
	var b strings.Builder
	b.WriteString("time," + strings.Join(cols, ",") + "\n")
	for _, l := range s.lane {
		b.WriteString(s.run.start.Add(time.Duration(l.T) * time.Second).UTC().Format(time.RFC3339))
		for _, k := range cols {
			b.WriteString("," + strconv.FormatFloat(l.Values[k], 'f', -1, 64))
		}
		b.WriteByte('\n')
	}
	ups = append(ups, caseUpload{Name: base + "-lane.csv", Data: []byte(b.String())})
	return ups
}

// qrValidateEvidence checks a scenario's evidence settings.
func qrValidateEvidence(e *qrEvidenceSpec, cards []qrCardSpec) qrProblems {
	var p qrProblems
	if e == nil {
		return p
	}
	add := func(field, f string, a ...any) {
		p = append(p, qrProblem{Field: field, Message: fmt.Sprintf(f, a...)})
	}
	for i, t := range e.Triggers {
		f := fmt.Sprintf("evidence.triggers[%d]", i)
		switch t.On {
		case "card":
			if t.Card != "" && qrFindSpec(cards, t.Card) == nil {
				add(f, "no card %q", t.Card)
			}
			if t.Event != "start" && t.Event != "finish" && t.Event != "first-error" {
				add(f, "event is start, finish or first-error")
			}
		case "counter":
			if t.Counter == "" || !qrMetricOps[t.Op] {
				add(f, "a counter, an operator (> >= < <= = !=) and a value")
			}
		case "state":
			if _, err := regexp.Compile(t.State); err != nil || t.State == "" {
				add(f, "state needs a valid pattern")
			}
		case "log":
			if _, err := regexp.Compile(t.LogPattern); err != nil || t.LogPattern == "" {
				add(f, "logPattern needs a valid pattern")
			}
		case "every":
			if t.EveryS < 1 || t.EveryS > 3600 {
				add(f, "everyS between 1 and 3600")
			}
		default:
			add(f, "on is card, counter, state, log or every")
		}
	}
	for _, k := range e.Take {
		switch k {
		case "snapshot", "stacks", "gcore", "abort":
		default:
			add("evidence.take", "unknown %q (snapshot, stacks, gcore or abort)", k)
		}
	}
	for name := range e.Settings {
		n := strings.TrimPrefix(strings.TrimPrefix(name, "consumer."), "instrument.")
		if n == "" || (!qrEvSettingName.MatchString(n) && !strings.HasPrefix(name, "instrument.")) {
			add("evidence.settings", "%q is not a setting name", name)
		}
	}
	for _, n := range e.EverySecond {
		if !qrEvSettingName.MatchString(n) {
			add("evidence.everySecond", "%q is not a status counter name", n)
		}
	}
	return p
}
