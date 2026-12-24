package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// opsseen.go: the problems of every kept capture, by signature, so that "seen before" and the strip of a
// cluster's captures open no archive. A capture is written down when it is read or kept; the older ones are
// read one at a time in the background.

const opsSeenSchema = `
CREATE TABLE IF NOT EXISTS ops_captures (
  dump_id  INTEGER PRIMARY KEY,          -- k8s_dumps.id
  rules    TEXT NOT NULL,                -- which version of the rules read it
  read_at  TEXT NOT NULL,
  error    TEXT NOT NULL DEFAULT '',     -- why it could not be read
  clusters TEXT NOT NULL DEFAULT '[]'    -- the database clusters in it
);
CREATE TABLE IF NOT EXISTS ops_signatures (
  dump_id  INTEGER NOT NULL,
  n        INTEGER NOT NULL,             -- its place among the capture's problems
  sig      TEXT NOT NULL,
  cluster  TEXT NOT NULL DEFAULT '',     -- opsSeenCluster.Key
  prob_id  TEXT NOT NULL,
  title    TEXT NOT NULL,
  severity TEXT NOT NULL,
  now      INTEGER NOT NULL DEFAULT 0,   -- still happening at the capture
  PRIMARY KEY (dump_id, n)
);
CREATE INDEX IF NOT EXISTS idx_ops_signatures ON ops_signatures(sig);
CREATE TRIGGER IF NOT EXISTS ops_seen_deleted AFTER DELETE ON k8s_dumps BEGIN
  DELETE FROM ops_captures WHERE dump_id = OLD.id;
  DELETE FROM ops_signatures WHERE dump_id = OLD.id;
END;`

// opsSeenRules goes up when the rules find other problems than they did: every capture is read again then.
// A release reads them again too.
const opsSeenRules = "1"

func opsSeenVersion() string { return appVersion + "/" + opsSeenRules }

// opsSeenCluster is a cluster of a capture as it is written down.
type opsSeenCluster struct {
	Key    string `json:"key"` // the custom resource's uid; for a namespace without one, the node it is on and its name
	ID     string `json:"id"`
	Label  string `json:"label"`
	Engine string `json:"engine,omitempty"`
	State  string `json:"state,omitempty"`
}

type opsSeenProblem struct {
	ID       string `json:"id"`
	Sig      string `json:"sig"`
	Title    string `json:"title"`
	Severity string `json:"severity"`
	Now      bool   `json:"now"`
	Cluster  string `json:"-"`
}

type opsSeenCapture struct {
	Clusters []opsSeenCluster
	Problems []opsSeenProblem
	Error    string
}

// opsClusterKey is what a cluster is known by in every capture of it.
func opsClusterKey(c *opsCase, cl *opsCluster) string {
	if uid := opsCmpClusterUID(c, cl); uid != "" {
		return uid
	}
	oldest := ""
	at := int64(0)
	for _, n := range c.Kind("Node") {
		// The later nodes of a cluster come and go.
		id := orDefault(opsCmpUID(c, n), n.Metadata.Name)
		if t := n.Created(); oldest == "" || t < at || t == at && id < oldest {
			oldest, at = id, t
		}
	}
	return oldest + "/" + cl.ID
}

// opsSeenOf is what is written down of a capture.
func opsSeenOf(c *opsCase) opsSeenCapture {
	s := opsSeenCapture{Clusters: []opsSeenCluster{}}
	key := map[string]string{}
	for i := range c.clusters {
		cl := &c.clusters[i]
		key[cl.ID] = opsClusterKey(c, cl)
		s.Clusters = append(s.Clusters, opsSeenCluster{Key: key[cl.ID], ID: cl.ID, Label: cl.Label, Engine: cl.Engine, State: cl.State})
	}
	for _, p := range c.Problems() {
		s.Problems = append(s.Problems, opsSeenProblem{ID: p.ID, Sig: p.Sig, Title: p.Title, Severity: p.Severity, Now: p.Now, Cluster: key[p.Cluster]})
	}
	return s
}

// opsSeenSig is a signature without the cluster's name some have in a capture of several clusters.
func opsSeenSig(sig string) string { s, _, _ := strings.Cut(sig, "@"); return s }

// ---------------------------------------------------------------- the tables

func (s *Store) opsSeenPut(id int64, x opsSeenCapture) error {
	cl, err := json.Marshal(opsSome(x.Clusters))
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Only a capture that is still kept: one can be deleted while it is read.
	res, err := tx.Exec(`INSERT OR REPLACE INTO ops_captures (dump_id, rules, read_at, error, clusters) SELECT id, ?, ?, ?, ? FROM k8s_dumps WHERE id=?`,
		opsSeenVersion(), nowRFC3339(), x.Error, string(cl), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if _, err = tx.Exec(`DELETE FROM ops_signatures WHERE dump_id=?`, id); err != nil {
		return err
	}
	for i, p := range x.Problems {
		if _, err = tx.Exec(`INSERT INTO ops_signatures (dump_id, n, sig, cluster, prob_id, title, severity, now) VALUES (?,?,?,?,?,?,?,?)`,
			id, i, opsSeenSig(p.Sig), p.Cluster, p.ID, p.Title, p.Severity, p.Now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type opsSeenRow struct {
	Rules    string
	Error    string
	Clusters []opsSeenCluster
	Problems []opsSeenProblem
}

func (s *Store) opsSeenAll() (map[int64]*opsSeenRow, error) {
	out := map[int64]*opsSeenRow{}
	rows, err := s.db.Query(`SELECT dump_id, rules, error, clusters FROM ops_captures`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var cl string
		r := &opsSeenRow{Problems: []opsSeenProblem{}}
		if err = rows.Scan(&id, &r.Rules, &r.Error, &cl); err != nil {
			break
		}
		json.Unmarshal([]byte(cl), &r.Clusters)
		out[id] = r
	}
	rows.Close()
	if err = errors.Join(err, rows.Err()); err != nil {
		return nil, err
	}
	rows, err = s.db.Query(`SELECT dump_id, sig, cluster, prob_id, title, severity, now FROM ops_signatures ORDER BY dump_id, n`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var p opsSeenProblem
		if err = rows.Scan(&id, &p.Sig, &p.Cluster, &p.ID, &p.Title, &p.Severity, &p.Now); err != nil {
			return nil, err
		}
		if out[id] != nil {
			out[id].Problems = append(out[id].Problems, p)
		}
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- filling them

// opsSeenNote writes a capture down that is open, once.
func (a *App) opsSeenNote(c *opsCase) {
	if a == nil || a.store == nil || c.Dump == nil {
		return
	}
	id := c.Dump.ID
	opsMemo(c, "seen.noted", func() bool { return a.store.opsSeenPut(id, opsSeenOf(c)) == nil })
}

var opsSeenWork = struct {
	sync.Mutex
	on map[*Store]bool // at work; true: asked for again meanwhile
}{on: map[*Store]bool{}}

// opsSeenFill reads the captures that are not written down yet, one after the other, in the background.
// It is asked for when a capture is kept and when somebody looks at one.
func (a *App) opsSeenFill() {
	if a == nil || a.store == nil {
		return
	}
	w := &opsSeenWork
	w.Lock()
	defer w.Unlock()
	if _, on := w.on[a.store]; on {
		w.on[a.store] = true
		return
	}
	w.on[a.store] = false
	go func() {
		for {
			a.opsSeenPass()
			w.Lock()
			if !w.on[a.store] {
				delete(w.on, a.store)
				w.Unlock()
				return
			}
			w.on[a.store] = false
			w.Unlock()
		}
	}()
}

// opsSeenMissing are the captures to read, the small ones first: they are the most and take the least.
func (a *App) opsSeenMissing() []k8sDump {
	dumps, err := a.store.AllK8sDumps()
	if err != nil {
		return nil
	}
	seen, err := a.store.opsSeenAll()
	if err != nil {
		return nil
	}
	dumps = slices.DeleteFunc(dumps, func(d k8sDump) bool { r := seen[d.ID]; return r != nil && r.Rules == opsSeenVersion() })
	sort.SliceStable(dumps, func(i, j int) bool { return dumps[i].SizeBytes < dumps[j].SizeBytes })
	return dumps
}

func (a *App) opsSeenPass() {
	for i, d := range a.opsSeenMissing() {
		if i > 0 {
			time.Sleep(200 * time.Millisecond) // somebody may be working with the page meanwhile
		}
		if a.store.opsSeenPut(d.ID, a.opsSeenRead(d)) != nil {
			return // the store is closed, or full
		}
	}
}

// opsSeenRead opens a capture for its problems alone and lets go of it.
func (a *App) opsSeenRead(d k8sDump) (out opsSeenCapture) {
	defer func() {
		if e := recover(); e != nil {
			out = opsSeenCapture{Error: "it could not be read"}
		}
	}()
	src := fmt.Sprintf("dump:%d", d.ID)
	opsCases.Lock()
	c := opsCases.m[src]
	opsCases.Unlock()
	if c == nil {
		k8sArchiveCache.Lock()
		held := k8sArchiveCache.files[d.Path] != nil
		k8sArchiveCache.Unlock()
		f, err := opsReadDump(d)
		if !held {
			k8sForgetArchive(d.Path)
		}
		if err != nil {
			return opsSeenCapture{Error: k8sMaskText(err.Error())}
		}
		if c, err = opsOpen(src, f, d.CapturedAt); err != nil {
			return opsSeenCapture{Error: k8sMaskText(err.Error())}
		}
		c.Dump, c.App = &d, a
	}
	return opsSeenOf(c)
}

// ---------------------------------------------------------------- seen before

const opsSeenMax = 8

// opsSeenIn fills SeenIn: the other kept captures with the same signature, this cluster's first, then the newest.
func (a *App) opsSeenIn(c *opsCase, probs []*opsProblem) {
	if a == nil || a.store == nil {
		return
	}
	a.opsSeenNote(c)
	a.opsSeenFill()
	if len(probs) == 0 {
		return
	}
	dumps, err := a.store.AllK8sDumps()
	if err != nil {
		return
	}
	seen, err := a.store.opsSeenAll()
	if err != nil {
		return
	}
	self := int64(0)
	if c.Dump != nil {
		self = c.Dump.ID
	}
	for _, p := range probs {
		p.SeenIn = nil
		key := ""
		if cl := c.Cluster(p.Cluster); cl != nil {
			key = opsClusterKey(c, cl)
		}
		var same, others []opsSeen
		for _, d := range dumps { // newest first
			r := seen[d.ID]
			if d.ID == self || r == nil {
				continue
			}
			hit := opsSeen{}
			for _, q := range r.Problems {
				if q.Sig != opsSeenSig(p.Sig) || hit.Prob != "" && (hit.Same || q.Cluster != key || key == "") {
					continue
				}
				hit = opsSeen{Dump: d.ID, Name: orDefault(d.Note, d.label()), At: d.CapturedAt, Prob: q.ID, Same: key != "" && q.Cluster == key}
			}
			switch {
			case hit.Prob == "":
			case hit.Same:
				same = append(same, hit)
			default:
				others = append(others, hit)
			}
		}
		p.SeenIn = append(same, others...)
		if len(p.SeenIn) > opsSeenMax {
			p.SeenIn = p.SeenIn[:opsSeenMax]
		}
	}
}

// ---------------------------------------------------------------- the captures of a cluster

// opsSeries is the answer of GET /api/opsummary/series.
type opsSeries struct {
	Cluster     string          `json:"cluster"`
	Label       string          `json:"label"`
	Captures    []opsSeriesItem `json:"captures"` // newest first, this one among them
	LastHealthy int64           `json:"lastHealthy,omitempty"`
	Healthy     string          `json:"healthy"`           // when it was last healthy, in a sentence
	Pending     int             `json:"pending,omitempty"` // captures still being read: they can be of this cluster
}

type opsSeriesItem struct {
	Dump     int64            `json:"dump"`
	Src      string           `json:"src"`
	Name     string           `json:"name"`
	Note     string           `json:"note,omitempty"`
	At       int64            `json:"at"`
	Here     bool             `json:"here,omitempty"`  // the capture that was asked about
	Cluster  string           `json:"cluster"`         // its id there
	Again    bool             `json:"again,omitempty"` // the same name and place, another custom resource
	Healthy  bool             `json:"healthy"`
	State    string           `json:"state,omitempty"`
	Say      string           `json:"say"` // "3 problems", "healthy"
	Problems []opsSeenProblem `json:"problems"`
}

// opsSeriesOf puts the captures of one cluster together from what is written down of all of them.
func opsSeriesOf(self int64, cl opsSeenCluster, dumps []k8sDump, seen map[int64]*opsSeenRow) *opsSeries {
	out := &opsSeries{Cluster: cl.ID, Label: cl.Label, Captures: []opsSeriesItem{}}
	home := ""
	for _, d := range dumps {
		if d.ID == self && d.StackID != 0 {
			home = fmt.Sprintf("%d/%s", d.StackID, d.FrameID)
		}
	}
	for _, d := range dumps {
		r := seen[d.ID]
		if r == nil {
			out.Pending++
			continue
		}
		for _, x := range r.Clusters {
			again := x.Key != cl.Key
			if again && (home == "" || x.ID != cl.ID || home != fmt.Sprintf("%d/%s", d.StackID, d.FrameID)) {
				continue
			}
			it := opsSeriesItem{Dump: d.ID, Src: fmt.Sprintf("dump:%d", d.ID), Name: d.label(), Note: d.Note, At: opsMS(d.CapturedAt), Here: d.ID == self,
				Cluster: x.ID, Again: again, State: x.State, Problems: []opsSeenProblem{}}
			notes := 0
			for _, p := range r.Problems {
				if p.Cluster != x.Key && p.Cluster != "" {
					continue
				}
				if p.Severity == "note" {
					notes++
				} else {
					it.Problems = append(it.Problems, p)
				}
			}
			resting := x.State == "" || opsCmpWordTone(x.State) == "good"
			it.Healthy = len(it.Problems) == 0 && resting
			switch n := len(it.Problems); {
			case n > 0:
				it.Say = k8sCount(n, "problem", "problems")
			case !resting:
				it.Say = "no problem found, " + x.State
			default:
				it.Say = "healthy"
			}
			if notes > 0 && len(it.Problems) == 0 {
				it.Say += ", " + k8sCount(notes, "note", "notes")
			}
			out.Captures = append(out.Captures, it)
			break
		}
	}
	sort.SliceStable(out.Captures, func(i, j int) bool { return out.Captures[i].At > out.Captures[j].At })
	n := len(out.Captures)
	i := slices.IndexFunc(out.Captures, func(x opsSeriesItem) bool { return x.Healthy && !x.Again })
	at := func(ms int64) string { return time.UnixMilli(ms).UTC().Format("2 Jan 15:04 UTC") }
	switch {
	case n == 0:
		out.Healthy = "No capture of this cluster has been read yet."
	case i == 0:
		out.LastHealthy = out.Captures[0].At
		out.Healthy = "Healthy in the newest capture."
	case i > 0:
		out.LastHealthy = out.Captures[i].At
		out.Healthy = "Last healthy at " + at(out.LastHealthy) + ". The next capture, " + at(out.Captures[i-1].At) + ", is the first with a problem."
		if len(out.Captures[i-1].Problems) == 0 {
			out.Healthy = "Last healthy at " + at(out.LastHealthy) + "."
		}
	case n == 1:
		out.Healthy = "This is the only capture of this cluster, and it is not healthy."
		if !out.Captures[0].Here {
			out.Healthy = "There is one capture of this cluster, and it is not healthy."
		}
	default:
		out.Healthy = "No capture of this cluster is healthy: the oldest, " + at(out.Captures[n-1].At) + ", has problems already."
		if len(out.Captures[n-1].Problems) == 0 {
			out.Healthy = "No capture of this cluster shows it healthy."
		}
	}
	return out
}

func (a *App) handleOpsSeries(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	a.opsSeenNote(c)
	dumps, err := a.store.AllK8sDumps()
	if err == nil {
		var seen map[int64]*opsSeenRow
		if seen, err = a.store.opsSeenAll(); err == nil {
			a.opsSeenFill()
			pick := c.opsPick(r)
			list := []*opsSeries{}
			for i := range c.clusters {
				cl := &c.clusters[i]
				if opsIn(cl.ID, pick) {
					list = append(list, opsSeriesOf(c.Dump.ID, opsSeenCluster{Key: opsClusterKey(c, cl), ID: cl.ID, Label: cl.Label}, dumps, seen))
				}
			}
			writeJSON(w, http.StatusOK, map[string]any{"series": list, "pending": len(a.opsSeenMissing())})
			return
		}
	}
	writeErr(w, http.StatusInternalServerError, "The kept captures could not be listed: "+err.Error())
}

func init() {
	opsRoutes = append(opsRoutes, apiRoute{Method: "GET", Path: "/api/opsummary/series", Group: gOpSum, Handler: m((*App).handleOpsSeries),
		Summary: "The kept captures of the same database cluster, newest first, with the problems found in each and when it was last healthy. ?src=dump:<id>, ?cluster=."})
}
