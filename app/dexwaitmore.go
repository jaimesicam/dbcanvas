package main

// Database Explorer — the waits that are not a row or a table: a cluster that has to take the
// write, a lock MongoDB does not name the holder of, a schema change on MariaDB. And the reading
// of a busy server kept bounded.
//
// However many tabs run something on one server, it is asked for its sessions once a second and
// not once per tab (dexSharedSnapshot); each reading has a time limit, and the next one waits for
// at least as long as the last one took; and on a server with many connections those that are idle
// without a transaction are left out, since they hold nothing a statement waits for.

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/bson"
)

const (
	dexSnapFor  = 900 * time.Millisecond
	dexSnapMany = 500 // connections, from which idle ones are left out
)

type dexSnapRead struct {
	at   time.Time
	done chan struct{}
	snap *actSnapshot
	err  error
}

var dexSnaps = struct {
	sync.Mutex
	m map[string]*dexSnapRead
}{m: map[string]*dexSnapRead{}}

// dexSharedSnapshot gives every watcher of one server the same reading. One begun before the
// watcher's statement is not used: the statement is not in it.
func dexSharedSnapshot(ctx context.Context, key string, since time.Time, read func() (*actSnapshot, error)) (*actSnapshot, error) {
	dexSnaps.Lock()
	r := dexSnaps.m[key]
	if r != nil && r.at.After(since) && time.Since(r.at) < dexSnapFor {
		dexSnaps.Unlock()
		select {
		case <-r.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if r.err == nil {
			return r.snap, nil
		}
		return read() // the other's time limit or connection, not this one's
	}
	r = &dexSnapRead{at: time.Now(), done: make(chan struct{})}
	for k, x := range dexSnaps.m {
		if time.Since(x.at) > time.Minute {
			delete(dexSnaps.m, k)
		}
	}
	dexSnaps.m[key] = r
	dexSnaps.Unlock()
	r.snap, r.err = read()
	close(r.done)
	return r.snap, r.err
}

// dexTrimIdle narrows the sessions section of Activity's reading on a server with many
// connections. The rest of the statement stays the same.
func dexTrimIdle(q string) string {
	for from, to := range map[string]string{
		"AND t.PROCESSLIST_COMMAND NOT IN (": "AND (t.PROCESSLIST_COMMAND <> 'Sleep' OR x.trx_id IS NOT NULL) AND t.PROCESSLIST_COMMAND NOT IN (",
		"AND p.COMMAND NOT IN (":             "AND (p.COMMAND <> 'Sleep' OR x.trx_id IS NOT NULL) AND p.COMMAND NOT IN (",
		"a.backend_type = 'client backend')": "a.backend_type = 'client backend' AND a.state <> 'idle')",
		"'blockedBy', " + lockPGBlockers:     "'blockedBy', " + lockPGBlockersFew,
	} {
		q = strings.Replace(q, from, to, 1)
	}
	return q
}

const dexTrimNote = "This server has many connections: idle ones without a transaction are left out of this reading."

// ---------------------------------------------------------------- Galera and PXC

// dexWaitBehind is the member a cluster waits for.
type dexWaitBehind struct {
	Label  string `json:"label"`
	Queue  int64  `json:"queue"`            // write sets it has yet to apply
	Paused int64  `json:"paused,omitempty"` // how often it asked the others to pause
}

var dexWsrepNames = []struct{ name, label string }{
	{"wsrep_flow_control_paused", "Paused by flow control"},
	{"wsrep_local_send_queue", "Write sets waiting to be sent"},
	{"wsrep_local_recv_queue", "Write sets waiting to be applied here"},
	{"wsrep_cert_deps_distance", "Write sets that could apply side by side"},
	{"wsrep_local_cert_failures", "Writes that lost at certification"},
}

// dexWsrepState: a processlist state in which a write waits for the cluster. PXC says "wsrep: …",
// MariaDB's Galera build names the step.
func dexWsrepState(state string) bool {
	s := strings.ToLower(state)
	return strings.HasPrefix(s, "wsrep") || strings.Contains(s, "certif") || strings.Contains(s, "total order isolation")
}

// dexWsrepFrom puts what a member reports into the wait: which part of the write it is in, whether
// flow control holds it, and the queues.
func dexWsrepFrom(v *dexWaitView, status map[string]string, paused bool) {
	st := strings.ToLower(v.State)
	v.Kind = "cluster"
	v.Queries = []string{"SHOW GLOBAL STATUS LIKE 'wsrep%'"}
	v.Thing = &dexWaitThing{Text: "the cluster to take this write"}
	v.Sentence = "Waiting for the cluster to take this write."
	switch {
	case paused || status["wsrep_flow_control_status"] == "ON" || status["wsrep_flow_control_active"] == "true":
		v.Thing.Text = "flow control"
		v.Sentence = "Waiting: flow control has paused writes until a member that is behind catches up."
	case strings.Contains(st, "replicating"):
		v.Thing.Text = "the other members"
		v.Sentence = "Waiting for the cluster: the write is being sent to the other members and checked against theirs."
	case strings.Contains(st, "certif"):
		v.Thing.Text = "certification"
		v.Sentence = "Waiting for certification: the cluster checks this write against those of the other members, in order."
	case strings.Contains(st, "isolation") || strings.Contains(st, "toi"):
		v.Thing.Text = "its turn on the whole cluster"
		v.Sentence = "Waiting for its turn on the whole cluster: a schema change runs on every member at the same point."
	case strings.Contains(st, "commit"):
		v.Thing.Text = "the commits before it"
		v.Sentence = "Waiting to commit: write sets commit in the cluster's order, and earlier ones are not done."
	}
	for _, n := range dexWsrepNames {
		val, ok := status[n.name]
		if !ok {
			continue
		}
		if n.name == "wsrep_flow_control_paused" {
			f, _ := strconv.ParseFloat(val, 64)
			val = strconv.FormatFloat(f*100, 'f', 1, 64) + "% of the time since the counters were reset"
		}
		v.Facts = append(v.Facts, dexProp{Label: n.label, Value: val})
	}
	if s := status["wsrep_cluster_status"]; s != "" && s != "Primary" {
		v.Notes = append(v.Notes, "This member is not in the primary component ("+s+"), so it takes no writes.")
	}
}

// wsrepPaused is whether flow control has held writes since the last reading. The status itself is
// on and off many times a second, so a reading seldom meets it.
func (w *dexWatch) wsrepPaused(status map[string]string) bool {
	now := dexIntText(status["wsrep_flow_control_paused_ns"])
	was := w.pausedNS
	w.pausedNS = now
	return was > 0 && now > was
}

func dexWsrepRead(ctx context.Context, r *dexReader) map[string]string {
	set, err := r.read(ctx, "SHOW GLOBAL STATUS WHERE Variable_name LIKE 'wsrep%'")
	if err != nil {
		return nil
	}
	out := map[string]string{}
	for _, row := range set.Rows {
		out[dexStr(row[0])] = dexStr(row[1])
	}
	return out
}

// dexWsrepBehind asks the members which of them is furthest behind. It runs once in five seconds
// for a statement, with its own short time limit.
func (a *App) dexWsrepBehind(ctx context.Context, s *dexSession, w *dexWatch) *dexWaitBehind {
	if time.Since(w.behindAt) < 5*time.Second {
		return w.behind
	}
	w.behindAt = time.Now()
	c := a.dexClusterOf(ctx, s.Target)
	got := dexFan(ctx, a, c.Members, 1500*time.Millisecond, func(ctx context.Context, i int, t dexTarget, ad dexAdapter) (dexWaitBehind, error) {
		r, err := dexReaderOn(ctx, ad, "")
		if err != nil {
			return dexWaitBehind{}, err
		}
		defer r.Close()
		st := dexWsrepRead(ctx, r)
		return dexWaitBehind{Label: c.Members[i].Label, Queue: dexIntText(st["wsrep_local_recv_queue"]), Paused: dexIntText(st["wsrep_flow_control_sent"])}, nil
	})
	var all []dexWaitBehind
	for _, g := range got {
		if g.Err == nil {
			all = append(all, g.Val)
		}
	}
	w.behind = dexFurthest(all)
	return w.behind
}

// dexFurthest is the member with the longest queue, or the one that paused the others most when no
// queue is left to see. nil when nothing points at one.
func dexFurthest(all []dexWaitBehind) *dexWaitBehind {
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Queue != all[j].Queue {
			return all[i].Queue > all[j].Queue
		}
		return all[i].Paused > all[j].Paused
	})
	if len(all) == 0 || all[0].Queue == 0 && all[0].Paused == 0 {
		return nil
	}
	return &all[0]
}

// ---------------------------------------------------------------- MariaDB

// dexReDDLTable is the table of an ALTER, DROP, TRUNCATE or CREATE INDEX.
var dexReDDLTable = regexp.MustCompile(`(?is)\b(?:TABLE(?:\s+IF\s+EXISTS)?|ON)\s+(?:` + dexIdentRe + `\s*\.\s*)?(` + dexIdentRe + `)`)

// dexMariaMDL is who holds a table's metadata lock, from MariaDB's metadata_lock_info plugin. ok is
// false where the plugin is not installed, which is the default.
func dexMariaMDL(ctx context.Context, r *dexReader, id, stmt string) (holders []string, mode string, ok bool) {
	var names []string
	for _, t := range dexTablesOf(dexMySQL, stmt) {
		names = append(names, dexQuoteLiteral(dexMySQL, t.Name))
	}
	if m := dexReDDLTable.FindStringSubmatch(stmt); m != nil {
		names = append(names, dexQuoteLiteral(dexMySQL, dexBare(m[1])))
	}
	if len(names) == 0 {
		names = []string{"NULL"}
	}
	set, err := r.read(ctx, `SELECT h.THREAD_ID, h.LOCK_MODE FROM information_schema.METADATA_LOCK_INFO h
		WHERE h.TABLE_NAME IN (`+strings.Join(names, ", ")+`) AND h.THREAD_ID <> `+id+` ORDER BY h.LOCK_MODE LIKE '%SHARED%', h.THREAD_ID`)
	if err != nil {
		return nil, "", false
	}
	for _, row := range set.Rows {
		holders = append(holders, dexStr(row[0]))
		if mode == "" {
			mode = dexStr(row[1])
		}
	}
	return holders, mode, true
}

// dexMariaStage is the progress MariaDB reports for a statement in its processlist: ALTER TABLE,
// CREATE INDEX, OPTIMIZE, CHECK, LOAD DATA.
func dexMariaStage(row []string, state string) (phase string, done, total float64, ok bool) {
	if len(row) != 3 {
		return "", 0, 0, false
	}
	stages := dexIntText(row[1])
	if stages <= 0 {
		return "", 0, 0, false
	}
	pct, _ := strconv.ParseFloat(row[2], 64)
	if state == "" {
		state = "working"
	}
	return fmt.Sprintf("%s (stage %s of %s)", state, row[0], row[1]), pct, 100, true
}

// ---------------------------------------------------------------- MongoDB

// dexMongoStrong: a mode that keeps every other operation out of a collection or a database.
// currentOp writes W (exclusive), R (shared), w and r (intent).
func dexMongoStrong(mode string) bool { return mode == "W" || mode == "R" }

// dexMongoHolders are the operations whose locks on the same namespace keep the waiting one out,
// as far as currentOp's own list of locks says. sure is false when they are only the ones that
// have some lock there.
func dexMongoHolders(op bson.M, ops []bson.M) (ids []string, sure bool) {
	ns, _ := op["ns"].(string)
	db, _, _ := strings.Cut(ns, ".")
	// What it wants is in locks too: an exclusive wish waits for anybody with an intent lock.
	wants := ""
	if l, ok := op["locks"].(bson.M); ok {
		wants, _ = l["Collection"].(string)
		if wants == "" {
			wants, _ = l["Database"].(string)
		}
	}
	var strong, weak []string
	for _, o := range ops {
		id := dexMongoOpID1(o)
		if id == "" || id == dexMongoOpID1(op) || o["waitingForLock"] == true {
			continue
		}
		l, ok := o["locks"].(bson.M)
		if !ok {
			continue
		}
		ons, _ := o["ns"].(string)
		odb, _, _ := strings.Cut(ons, ".")
		coll, _ := l["Collection"].(string)
		dbm, _ := l["Database"].(string)
		global, _ := l["Global"].(string)
		switch {
		case global == "W" || global == "R", dexMongoStrong(dbm) && odb == db, dexMongoStrong(coll) && ons == ns:
			strong = append(strong, id)
		case ons == ns && coll != "":
			weak = append(weak, id)
		}
	}
	if len(strong) > 0 {
		return strong, true
	}
	return weak, dexMongoStrong(wants) && len(weak) > 0
}

// dexMongoOpID1 is an operation's id as Activity writes it.
func dexMongoOpID1(op bson.M) string {
	if op["opid"] == nil {
		if h := mongoLSID(op); h != "" {
			return "lsid:" + h
		}
		return ""
	}
	if id, ok := op["opid"].(string); ok {
		return id
	}
	n, _ := dexMongoNumber(op["opid"])
	return strconv.FormatInt(n, 10)
}
