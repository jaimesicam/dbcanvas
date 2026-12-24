package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// coreqrlink.go — a core and the Query Runner run that took it (spec section 10, phase 8).
//
// When a run takes a core of a server (a live core, or a fatal one: gcore / abort, from the
// Evidence panel or an evidence trigger), the take is recorded here with what the run knew at
// that moment: the run, its scenario, when into the run, the server, and each card's sessions by
// connection id. The record names the core twice: where it lies on the database node, and where
// the collection puts it (the collected directory an analysis client mounts, and the file name),
// so the core found in GET /api/gdb/cores is matched to its run, and the run's take to its core.
//
// The records live in one small JSON file beside the readers' host cache: runs are kept in
// memory and saved runs keep only their report, but a core outlives both.

type coreQRCard struct {
	ID    string  `json:"id"`
	Label string  `json:"label"`
	Conns []int64 `json:"conns,omitempty"` // the card's sessions' connection ids (pids on PostgreSQL)
	// Seen: what the core shows of each of those sessions, filled when the core is served.
	Seen []string `json:"seen,omitempty"`
}

// coreQRExpect is one of the run's expectations, with the run's own check once it has one and
// what the core shows of the sessions it is about.
type coreQRExpect struct {
	Line string   `json:"line"`
	Card string   `json:"card,omitempty"`
	Note string   `json:"note,omitempty"`
	Pass *bool    `json:"pass,omitempty"`
	Seen string   `json:"seen,omitempty"` // what the run measured
	Core []string `json:"core,omitempty"` // what the core shows
}

type coreQRLink struct {
	RunID    string         `json:"runId"`
	Scenario string         `json:"scenario,omitempty"`
	Kind     string         `json:"kind"` // gcore | abort
	Server   string         `json:"server"`
	AtMs     int64          `json:"atMs"` // into the run
	At       time.Time      `json:"at"`
	StackID  int64          `json:"stackId"`
	NodeID   string         `json:"nodeId"` // the database node
	CorePath string         `json:"corePath,omitempty"`
	CoreDir  string         `json:"coreDir,omitempty"` // where the collection puts it
	Core     string         `json:"core,omitempty"`    // its file name there
	Cards    []coreQRCard   `json:"cards,omitempty"`
	Expect   []coreQRExpect `json:"expect,omitempty"`
	Text     string         `json:"text"` // "Taken by Query Runner run … at 41 s (live core of ps-01)"
	// Source is who took the core: "" for a Query Runner run, "packets" for a Packets flight
	// recorder's hit (pktcore.go), "crash" for a crash the armed watch caught (corearm.go).
	Source string `json:"source,omitempty"`
	// CaptureID, Hit, HitWhat and AfterHitMs: the Packets capture, which of its hits (from 1),
	// what fired it, and how long after the hit the core was written.
	CaptureID  string `json:"captureId,omitempty"`
	Hit        int    `json:"hit,omitempty"`
	HitWhat    string `json:"hitWhat,omitempty"`
	AfterHitMs int64  `json:"afterHitMs,omitempty"`
	// CrashAt: when the caught crash core was written (its mtime on the node).
	CrashAt string `json:"crashAt,omitempty"`
}

// The sources of a core's record besides the Query Runner.
const (
	coreLinkPackets = "packets"
	coreLinkCrash   = "crash"
)

var coreQRLinks = struct {
	sync.Mutex
	loaded bool
	list   []coreQRLink
}{}

// coreQRLinkMax: the newest records kept.
const coreQRLinkMax = 500

func coreQRLinkFile() string { return filepath.Join(coreReaderCacheDir(), "_queryrun-links.json") }

func coreQRLoadLocked() {
	if coreQRLinks.loaded {
		return
	}
	coreQRLinks.loaded = true
	if b, err := os.ReadFile(coreQRLinkFile()); err == nil {
		_ = json.Unmarshal(b, &coreQRLinks.list)
	}
}

// coreQRCoreName: a core's name as the collection leaves it (no compression suffix).
func coreQRCoreName(p string) string {
	n := path.Base(p)
	for _, s := range []string{".zst", ".lz4", ".xz", ".gz"} {
		n = strings.TrimSuffix(n, s)
	}
	return n
}

func coreQRLinkText(l coreQRLink) string {
	switch l.Source {
	case coreLinkPackets:
		t := "Taken at the Packets hit"
		if l.Hit > 1 {
			t = fmt.Sprintf("Taken at Packets hit %d", l.Hit)
		}
		if l.HitWhat != "" {
			t += fmt.Sprintf(" %q", pktTrimRunes(l.HitWhat, 120))
		}
		t += fmt.Sprintf(" (capture %s)", l.CaptureID)
		if l.AfterHitMs > 0 {
			t += fmt.Sprintf(", %s after it", coreSecs(float64(l.AfterHitMs)/1000))
		}
		return t + ": a live core of " + l.Server
	case coreLinkCrash:
		t := "Caught by the armed watch: " + l.Server + " crashed"
		if l.CrashAt != "" {
			t += " at " + l.CrashAt
		}
		return t + " and left this core"
	}
	what := "a live core"
	if l.Kind == "abort" {
		what = "a fatal core (SIGABRT)"
	}
	t := fmt.Sprintf("Taken by Query Runner run %s", l.RunID)
	if l.Scenario != "" {
		t += fmt.Sprintf(" (%s)", l.Scenario)
	}
	t += fmt.Sprintf(" at %s into the run: %s of %s", coreSecs(float64(l.AtMs)/1000), what, l.Server)
	return t
}

// recordCoreQRLink keeps a take; a record of the same run, kind and moment is replaced (an abort
// is recorded when it is sent, and again when its core is found).
func recordCoreQRLink(l coreQRLink) {
	if l.Core == "" && l.CorePath != "" {
		l.Core = coreQRCoreName(l.CorePath)
	}
	l.Text = coreQRLinkText(l)
	coreQRLinks.Lock()
	defer coreQRLinks.Unlock()
	coreQRLoadLocked()
	out := coreQRLinks.list[:0]
	for _, x := range coreQRLinks.list {
		if x.RunID == l.RunID && x.Kind == l.Kind && x.AtMs == l.AtMs && x.Server == l.Server &&
			x.Source == l.Source && x.CaptureID == l.CaptureID && (l.Source == "" || x.CorePath == l.CorePath) {
			continue
		}
		out = append(out, x)
	}
	out = append(out, l)
	if len(out) > coreQRLinkMax {
		out = out[len(out)-coreQRLinkMax:]
	}
	coreQRLinks.list = out
	if b, err := json.MarshalIndent(out, "", " "); err == nil {
		_ = os.MkdirAll(filepath.Dir(coreQRLinkFile()), 0o755)
		tmp := coreQRLinkFile() + ".tmp"
		if os.WriteFile(tmp, b, 0o644) == nil {
			_ = os.Rename(tmp, coreQRLinkFile())
		}
	}
}

// coreQRLinkFor: the run that took the core named name in the collected directory dir.
func coreQRLinkFor(dir, name string) *coreQRLink {
	if dir == "" || name == "" {
		return nil
	}
	dir, name = path.Clean(dir), coreQRCoreName(name)
	coreQRLinks.Lock()
	defer coreQRLinks.Unlock()
	coreQRLoadLocked()
	for i := len(coreQRLinks.list) - 1; i >= 0; i-- {
		l := coreQRLinks.list[i]
		if l.Core == name && l.CoreDir != "" && path.Clean(l.CoreDir) == dir {
			return &l
		}
	}
	return nil
}

// coreQRLinksOfRun: a run's takes that left a core.
func coreQRLinksOfRun(runID string) []coreQRLink {
	coreQRLinks.Lock()
	defer coreQRLinks.Unlock()
	coreQRLoadLocked()
	var out []coreQRLink
	for _, l := range coreQRLinks.list {
		if l.RunID == runID {
			out = append(out, l)
		}
	}
	return out
}

// coreCollectDirOf is where startCoreCollect puts a node's cores.
func coreCollectDirOf(st Stack, dep Deployment, nid string) string {
	host := hostnameOf(dep)
	if host == "" {
		host = nid
	}
	return path.Join(gdbMountRoot(), coreCollectSub, sanitizeName(fmt.Sprintf("%s-%s", st.Name, host)), "cores")
}

// qrCoreLink is the record of a take of run, before its core is known.
func (run *qrRun) qrCoreLink(t qrFaultTarget, kind string, atMs int64) coreQRLink {
	l := coreQRLink{RunID: run.id, Scenario: run.scenario, Kind: kind, Server: t.label, AtMs: atMs, At: time.Now().UTC(),
		StackID: t.stackID, NodeID: t.nodeID}
	run.mu.Lock()
	cards := append([]*qrCard(nil), run.cards...)
	for _, e := range run.expect {
		l.Expect = append(l.Expect, coreQRExpect{Line: qrExpectLine(e), Card: e.Card, Note: e.Note})
	}
	run.mu.Unlock()
	for _, c := range cards {
		if c.target.key != t.key {
			continue
		}
		qc := coreQRCard{ID: c.spec.ID, Label: c.label}
		c.mu.Lock()
		for _, s := range c.sessions {
			if s != nil && s.serverID > 0 {
				qc.Conns = append(qc.Conns, s.serverID)
			}
		}
		c.mu.Unlock()
		l.Cards = append(l.Cards, qc)
	}
	return l
}

// coreIDForDir finds the analysis client that mounts a collected directory: the {core} of the
// core's API, or "" when no client mounts it yet.
func (a *App) coreIDForDir(dir, name string) string {
	if dir == "" || name == "" || a.store == nil {
		return ""
	}
	stacks, _ := a.store.ListStacks()
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		for _, n := range buildDoc(st).Nodes {
			if n.Type == "linuxclient" && n.GDBEnabled && path.Clean(n.GDBCoreDir) == path.Clean(dir) {
				return coreID{StackID: st.ID, NodeID: n.ID, Core: name}.String()
			}
		}
	}
	// No Linux Client mounts it: the stack's hidden analysis client reads it (corehelper.go),
	// under the id the collection recorded.
	for _, c := range coreHelpers.collected() {
		if c.ID != "" && coreQRCoreName(c.Core) == coreQRCoreName(name) && path.Clean(c.CoreDir) == path.Clean(dir) {
			return c.ID
		}
	}
	return ""
}

// coreFileOf is the host directory a core of a target lies in and its file name there: the
// target's mounted directory on a Linux Client; on a hidden analysis client, which mounts all of
// GDB_MOUNT_ROOT, the directory the core was collected (or uploaded) to, and the file name it has
// there (the client may know it by another: coreRecordCollected). A Query Runner take records both.
func coreFileOf(tgt gdbTarget, core string) (dir, file string) {
	if tgt.Hidden {
		if c, ok := coreHelperRecord(tgt.StackID, tgt.NodeID, core); ok && c.CoreDir != "" {
			return path.Clean(c.CoreDir), c.Core
		}
	}
	return tgt.CoreDir, core
}

// qrExpectLine is an expectation as the run's check names it ("alter waited ms > 5000").
func qrExpectLine(e qrExpect) string {
	who := e.Card
	if who == "" {
		who = "run"
	}
	for _, m := range []struct {
		name string
		b    *qrBound
	}{{"executed", e.Executed}, {"completed", e.Completed}, {"waited ms", e.WaitedMs}, {"p50 ms", e.P50Ms}, {"p95 ms", e.P95Ms},
		{"p99 ms", e.P99Ms}, {"max ms", e.MaxMs}, {"rate /s", e.RatePerS}, {"duration ms", e.DurationMs}} {
		if m.b != nil {
			return fmt.Sprintf("%s %s %s", who, m.name, m.b.String())
		}
	}
	if e.Errors != nil {
		name := "errors"
		if e.Errors.Class != "" {
			name = e.Errors.Class + " errors"
		}
		return fmt.Sprintf("%s %s %s", who, name, qrBound{Lt: e.Errors.Lt, Gt: e.Errors.Gt, Between: e.Errors.Between}.String())
	}
	if e.Status != "" {
		return fmt.Sprintf("%s ends %s", who, e.Status)
	}
	return who
}

// coreQRSeenOf says what the core shows of one session of the run: the wait it is in, what it
// holds that others wait for, or its state; or that it is not in the core.
func coreQRSeenOf(w *coreWaits, conn int64) string {
	if w == nil {
		return ""
	}
	var id string
	for _, k := range []string{"session:", "backend:"} {
		if w.byID[k+strconv.FormatInt(conn, 10)] != nil {
			id = k + strconv.FormatInt(conn, 10)
			break
		}
	}
	if id == "" {
		return fmt.Sprintf("conn %d: not in this core's wait graph (ended, or no sessions reader has run)", conn)
	}
	n := w.byID[id]
	name := cmpNodeName(n, id)
	for _, e := range w.Edges {
		if e.From == id {
			t := fmt.Sprintf("%s waits on %s", name, coreWaitWhat(e, w))
			if e.SinceS != nil {
				t += " for " + coreSecs(*e.SinceS)
			}
			return t
		}
	}
	for _, r := range w.Roots {
		if r.ID == id && r.Behind > 0 {
			return fmt.Sprintf("%s is a root: %d wait behind it%s", name, r.Behind, coreSuffix(coreOr(n.State, n.Sub)))
		}
	}
	return name + ": " + coreOr(coreOr(n.State, n.Sub), "not waiting")
}

// coreQRAnnotate fills what the core shows of the run's sessions and expectations, and the run's
// own checks when the run is still held. It returns a copy.
func coreQRAnnotate(l *coreQRLink, w *coreWaits) *coreQRLink {
	if l == nil {
		return nil
	}
	c := *l
	c.Cards = append([]coreQRCard(nil), l.Cards...)
	c.Expect = append([]coreQRExpect(nil), l.Expect...)
	byCard := map[string][]string{}
	var all []string
	for i := range c.Cards {
		c.Cards[i].Seen = nil
		for _, conn := range c.Cards[i].Conns {
			if s := coreQRSeenOf(w, conn); s != "" {
				c.Cards[i].Seen = append(c.Cards[i].Seen, s)
			}
		}
		byCard[c.Cards[i].ID] = c.Cards[i].Seen
		byCard[c.Cards[i].Label] = c.Cards[i].Seen
		all = append(all, c.Cards[i].Seen...)
	}
	var checks []qrExpectResult
	qrRuns.Lock()
	run := qrRuns.m[l.RunID]
	qrRuns.Unlock()
	if run != nil {
		run.mu.Lock()
		checks = append(checks, run.checks...)
		run.mu.Unlock()
	}
	for i := range c.Expect {
		if c.Expect[i].Card != "" {
			c.Expect[i].Core = byCard[c.Expect[i].Card]
		} else {
			c.Expect[i].Core = all
		}
		if i < len(checks) && checks[i].Line == c.Expect[i].Line {
			p := checks[i].Pass
			c.Expect[i].Pass = &p
			c.Expect[i].Seen = coreOr(checks[i].Text, strconv.FormatFloat(checks[i].Seen, 'f', -1, 64))
		}
	}
	return &c
}
