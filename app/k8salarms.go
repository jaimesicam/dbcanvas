package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// k8salarms.go: tell me when. A condition on a live cluster, kept in the database and looked at by
// the cluster's watcher after every change. When it comes true the person gets a notification and
// the recording a mark; it can also start a capture, or let the recording end.
//
// A waiting condition keeps its watcher running with nobody looking, and starts it again after
// DBCanvas itself was restarted (k8sAlarmsLoop).

const k8sAlarmsSchema = `
CREATE TABLE IF NOT EXISTS k8s_alarms (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id    INTEGER NOT NULL,
  src        TEXT NOT NULL,            -- live:<stack>/<frame> or kc:<id>
  spec       TEXT NOT NULL,            -- k8sAlarmSpec
  last       TEXT NOT NULL DEFAULT '', -- what it was when last looked at
  created_at TEXT NOT NULL,
  fired_at   TEXT NOT NULL DEFAULT '', -- one that fired is over, unless it repeats
  fired_text TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_k8s_alarms_src ON k8s_alarms(src);`

// k8sAlarmSpec is the condition. An object goes by its address: a pod that is replaced keeps it.
type k8sAlarmSpec struct {
	Kind      string `json:"kind"`                // property | tone | operation | restart | object, and for a capture (opswhen.go) unready | restarts | backup
	ObjKind   string `json:"objKind,omitempty"`   // "PerconaXtraDBCluster"
	Namespace string `json:"namespace,omitempty"` // restart, object: "" is every namespace
	Name      string `json:"name,omitempty"`      // restart, object: may hold *, "" is any
	Key       string `json:"key,omitempty"`       // property: the card's row
	When      string `json:"when,omitempty"`      // property: is | not | changes; tone: ok | bad; object: appears | disappears
	Value     string `json:"value,omitempty"`     // property: the value it reaches or leaves
	Operation string `json:"operation,omitempty"` // operation: its id
	Title     string `json:"title,omitempty"`     // operation: what it is called
	Then      string `json:"then,omitempty"`      // capture | stop
	Repeat    bool   `json:"repeat,omitempty"`    // stays after it fired
	More      int    `json:"more,omitempty"`      // restarts: more than so many since it was set, or since it fired last
	Cool      int    `json:"cool,omitempty"`      // minutes in which it does not fire again
}

type k8sAlarm struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"-"`
	Src       string `json:"src"`
	Text      string `json:"text"` // the condition in words
	CreatedAt string `json:"createdAt"`
	FiredAt   string `json:"firedAt,omitempty"`
	FiredText string `json:"firedText,omitempty"`
	k8sAlarmSpec
	last string
}

func (al *k8sAlarm) waiting() bool { return al.FiredAt == "" || al.Repeat }

const k8sAlarmsMax = 50 // for one cluster and person

// check says what is wrong with a condition, "" for nothing.
func (s *k8sAlarmSpec) check() string {
	in := func(v string, of ...string) bool {
		for _, o := range of {
			if v == o {
				return true
			}
		}
		return false
	}
	for _, v := range []string{s.ObjKind, s.Namespace, s.Name, s.Key, s.Value, s.Operation, s.Title} {
		if len(v) > 300 {
			return "that is too long"
		}
	}
	if !in(s.Then, "", "capture", "stop") {
		return "then is capture or stop, or left out"
	}
	needs := s.ObjKind == "" || s.Name == ""
	switch s.Kind {
	case "property":
		switch {
		case needs || s.Key == "":
			return "name the object and its property"
		case !in(s.When, "is", "not", "changes"):
			return "when is one of is, not, changes"
		case s.When != "changes" && s.Value == "":
			return "say which value"
		}
	case "tone":
		if needs || !in(s.When, "ok", "bad") {
			return "name the object, and say ok or bad"
		}
	case "operation":
		if s.Operation == "" {
			return "say which operation"
		}
	case "restart":
	case "unready", "restarts", "backup":
		if s.More < 0 || s.More > 1000 {
			return "the number of restarts is from 0 to 1000"
		}
	case "object":
		if s.ObjKind == "" || !in(s.When, "appears", "disappears") {
			return "name the kind of object, and say appears or disappears"
		}
	default:
		return "kind is one of property, tone, operation, restart, object"
	}
	if s.Cool < 0 || s.Cool > 7*24*60 {
		return "the pause between two is at most a week"
	}
	if _, err := path.Match(s.Name, ""); err != nil {
		return "the name is not a pattern: " + s.Name
	}
	return ""
}

func (s *k8sAlarmSpec) words() string {
	where := ""
	if s.Namespace != "" {
		where = " in " + s.Namespace
	}
	switch s.Kind {
	case "property":
		switch s.When {
		case "is":
			return fmt.Sprintf("%s: %s is %s", s.Name, s.Key, s.Value)
		case "not":
			return fmt.Sprintf("%s: %s is no longer %s", s.Name, s.Key, s.Value)
		}
		return fmt.Sprintf("%s: %s changes", s.Name, s.Key)
	case "tone":
		if s.When == "ok" {
			return s.Name + " is healthy"
		}
		return s.Name + " is broken"
	case "operation":
		return "It ends: " + orDefault(s.Title, s.Operation)
	case "restart":
		if s.Name != "" {
			return "A pod named " + s.Name + where + " restarts"
		}
		return "Any pod" + where + " restarts"
	case "unready", "restarts", "backup":
		return s.whenWords(where)
	}
	who := "A " + s.ObjKind
	if s.Name != "" {
		who = s.ObjKind + " " + s.Name
	}
	return who + where + " " + s.When
}

// ---------------------------------------------------------------- store

const k8sAlarmCols = `SELECT id, user_id, src, spec, last, created_at, fired_at, fired_text FROM k8s_alarms`

func (s *Store) k8sAlarmsQuery(where string, args ...any) ([]*k8sAlarm, error) {
	rows, err := s.db.Query(k8sAlarmCols+" "+where+" ORDER BY id DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*k8sAlarm{}
	for rows.Next() {
		al, spec := &k8sAlarm{}, ""
		if err := rows.Scan(&al.ID, &al.UserID, &al.Src, &spec, &al.last, &al.CreatedAt, &al.FiredAt, &al.FiredText); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(spec), &al.k8sAlarmSpec) == nil {
			al.Text = al.words()
			out = append(out, al)
		}
	}
	return out, rows.Err()
}

func (s *Store) K8sAlarmAdd(al *k8sAlarm) error {
	spec, _ := json.Marshal(al.k8sAlarmSpec)
	al.CreatedAt, al.Text = nowRFC3339(), al.words()
	res, err := s.db.Exec(`INSERT INTO k8s_alarms (user_id, src, spec, last, created_at) VALUES (?,?,?,?,?)`, al.UserID, al.Src, string(spec), al.last, al.CreatedAt)
	if err == nil {
		al.ID, err = res.LastInsertId()
	}
	return err
}

func (s *Store) k8sAlarmSave(al *k8sAlarm) error {
	_, err := s.db.Exec(`UPDATE k8s_alarms SET last=?, fired_at=?, fired_text=? WHERE id=?`, al.last, al.FiredAt, al.FiredText, al.ID)
	return err
}

// ---------------------------------------------------------------- what waits

// k8sAlarmBook holds the waiting conditions by cluster: the watcher asks after every change.
type k8sAlarmBook struct {
	mu  sync.Mutex
	src map[string][]*k8sAlarm
}

var k8sAlarmBooks sync.Map // *Store → *k8sAlarmBook

func (a *App) k8sAlarmBook() *k8sAlarmBook {
	if b, ok := k8sAlarmBooks.Load(a.store); ok {
		return b.(*k8sAlarmBook)
	}
	b, _ := k8sAlarmBooks.LoadOrStore(a.store, &k8sAlarmBook{})
	return b.(*k8sAlarmBook)
}

// load fills the book from the database; the caller holds mu.
func (b *k8sAlarmBook) load(s *Store) {
	if b.src != nil || s == nil {
		return
	}
	list, err := s.k8sAlarmsQuery("")
	if err != nil {
		log.Printf("k8s alarms: %v", err)
		return
	}
	b.src = map[string][]*k8sAlarm{}
	for _, al := range list {
		if al.waiting() {
			b.src[al.Src] = append(b.src[al.Src], al)
		}
	}
}

func (b *k8sAlarmBook) forget() {
	b.mu.Lock()
	b.src = nil
	b.mu.Unlock()
}

// k8sAlarmsWaiting says whether somebody waits for something on that cluster.
func (a *App) k8sAlarmsWaiting(src string) bool {
	b := a.k8sAlarmBook()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.load(a.store)
	return len(b.src[src]) > 0
}

// k8sAlarmsLoop keeps a watcher running for every cluster somebody waits on: after a restart of
// DBCanvas, and when the cluster itself was away.
func (a *App) k8sAlarmsLoop(ctx context.Context) {
	for {
		a.k8sAlarmsResume(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// k8sSourceGone says whether a stack or a kubeconfig was removed for good. One that only cannot be
// read now is not gone.
func (a *App) k8sSourceGone(src string) bool {
	kind, ref, _ := strings.Cut(src, ":")
	id, _, _ := strings.Cut(ref, "/")
	table := map[string]string{"live": "stacks", "kc": "k8s_clusters"}[kind]
	if table == "" {
		return true
	}
	var n int
	return a.store.db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE id=?`, id).Scan(&n) == nil && n == 0
}

func (a *App) k8sAlarmsResume(ctx context.Context) {
	b := a.k8sAlarmBook()
	b.mu.Lock()
	b.load(a.store)
	var srcs []string
	for src, list := range b.src {
		if len(list) > 0 {
			srcs = append(srcs, src)
		}
	}
	b.mu.Unlock()
	for _, src := range srcs {
		if k8sWatchRunning(src) != nil {
			continue
		}
		s, code, err := a.k8sSourceOf(ctx, src)
		if err != nil {
			if code == http.StatusNotFound && a.k8sSourceGone(src) {
				if _, err := a.store.db.Exec(`DELETE FROM k8s_alarms WHERE src=?`, src); err == nil {
					b.forget()
				}
			}
			continue
		}
		s.Watcher()
	}
}

// ---------------------------------------------------------------- looking

// k8sAlarmsCheck looks at a cluster's conditions after a change. was is nil for the first look
// after the watcher started: what a condition last saw is kept with it, so what happened in
// between still counts.
func (a *App) k8sAlarmsCheck(w *k8sWatcher, was, now *k8sMoment, entries []k8sEntry) {
	for _, al := range a.k8sAlarmsFired(w.t.ID, now, entries) {
		a.k8sAlarmFire(w, al, now)
	}
}

// k8sAlarmsFired are the cluster's conditions that have just come true, marked so.
func (a *App) k8sAlarmsFired(src string, now *k8sMoment, entries []k8sEntry) (fired []*k8sAlarm) {
	b := a.k8sAlarmBook()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.load(a.store)
	list := b.src[src]
	if len(list) == 0 {
		return nil
	}
	var ops []k8sOperation
	for _, al := range list {
		if al.Kind == "operation" && ops == nil {
			ops = k8sOperationsOf(now)
		}
	}
	kept := list[:0:0]
	for _, al := range list {
		last := al.last
		text := al.look(now, ops, entries)
		// A condition that repeats is not said more than once a minute, or as often as it asked for.
		quiet := max(time.Minute, time.Duration(al.Cool)*time.Minute)
		if at, err := time.Parse(time.RFC3339, al.FiredAt); text != "" && err == nil && now.At.Sub(at) < quiet {
			text = ""
		}
		if text != "" {
			al.whenFired(now)
			al.FiredAt, al.FiredText = now.At.UTC().Format(time.RFC3339), text
			c := *al
			fired = append(fired, &c)
		}
		if text != "" || al.last != last {
			if err := a.store.k8sAlarmSave(al); err != nil {
				log.Printf("k8s alarms: %v", err)
			}
		}
		if al.waiting() {
			kept = append(kept, al)
		}
	}
	b.src[src] = kept
	return fired
}

// look says what happened when the condition is true now and was not, "" otherwise.
func (al *k8sAlarm) look(now *k8sMoment, ops []k8sOperation, entries []k8sEntry) string {
	switch al.Kind {
	case "property", "tone":
		v, there := al.value(now)
		if !there {
			return "" // gone for the moment: it is looked at again under the same address
		}
		was := al.last
		al.last = v
		if was == v || was == "" {
			return ""
		}
		switch {
		case al.Kind == "tone":
			if v == al.When {
				return al.words() + "."
			}
		case al.When == "changes":
			return fmt.Sprintf("%s: %s is %s (was %s).", al.Name, al.Key, orNothing(v), orNothing(was))
		case al.When == "is" && strings.EqualFold(v, al.Value):
			return fmt.Sprintf("%s: %s is %s.", al.Name, al.Key, v)
		case al.When == "not" && strings.EqualFold(was, al.Value):
			return fmt.Sprintf("%s: %s is %s (was %s).", al.Name, al.Key, orNothing(v), was)
		}
	case "operation":
		for _, op := range ops {
			if op.ID != al.Operation {
				continue
			}
			al.last = "running"
			if op.Ended == 0 {
				return ""
			}
			return op.Title + "."
		}
		return "It is over: " + orDefault(al.Title, al.Operation) + "."
	case "unready", "restarts", "backup":
		return al.whenLook(now)
	case "restart":
		for _, e := range entries {
			if e.Kind != "Pod" || e.Op != jMod || !al.fits(e) {
				continue
			}
			for _, c := range e.Changes {
				from, _ := strconv.Atoi(c.From)
				if to, _ := strconv.Atoi(c.To); c.Key == "Restarts" && to > from {
					return fmt.Sprintf("%s restarted (%s).", e.Name, k8sCount(to, "time in all", "times in all"))
				}
			}
		}
	case "object":
		op, word := jAdd, "appeared"
		if al.When == "disappears" {
			op, word = jDel, "is gone"
		}
		for _, e := range entries {
			if e.Op == op && strings.EqualFold(e.Kind, al.ObjKind) && al.fits(e) {
				return fmt.Sprintf("%s %s %s.", e.Kind, e.Name, word)
			}
		}
	}
	return ""
}

func orNothing(s string) string {
	if s == k8sAlarmNothing {
		return "not there"
	}
	return s
}

// k8sAlarmNothing is a property the card has no row for: "Restarts" before the first one.
const k8sAlarmNothing = "(none)"

// value is what a property or tone condition looks at.
func (al *k8sAlarm) value(m *k8sMoment) (string, bool) {
	it := m.find(al.ObjKind, al.Namespace, al.Name)
	if it == nil {
		return "", false
	}
	uid := k8sUID(it)
	o := m.object(uid)
	if o == nil {
		return "", false
	}
	if al.Kind == "tone" {
		if o.Tone == toneDone {
			return toneOK, true
		}
		return o.Tone, true
	}
	switch al.Key {
	case "Summary":
		return o.Summary, true
	case "Role":
		if r, ok := k8sRolesOf(m)[uid]; ok {
			return r.Role, true
		}
	case "Writer":
		for _, r := range k8sRolesOf(m) {
			if r.Cluster == uid && r.Writer {
				return r.Pod, true
			}
		}
		return k8sNoWriter, true
	}
	for _, p := range o.Props {
		if p.Key == al.Key {
			return orDefault(p.Value, k8sAlarmNothing), true
		}
	}
	return k8sAlarmNothing, true
}

func (al *k8sAlarm) fits(e k8sEntry) bool {
	if al.Namespace != "" && al.Namespace != e.Namespace {
		return false
	}
	ok, _ := path.Match(orDefault(al.Name, "*"), e.Name)
	return ok
}

// k8sAlarmFire tells the person, marks the recording and does what was asked besides.
func (a *App) k8sAlarmFire(w *k8sWatcher, al *k8sAlarm, now *k8sMoment) {
	did := ""
	switch al.Then {
	case "capture":
		did = " A capture has started; it will be in Operator Summary."
		started, err := a.opsCaptureFor(w.t.StackID, w.t.FrameID, opsCaptureWhy{Trigger: al.FiredText, When: al.ID}, nil)
		if err != nil {
			did = " The capture could not be started: " + err.Error() + "."
		} else if !started {
			did = " A capture was running already; it will be in Operator Summary."
		}
	case "stop":
		w.keep(false, 0)
		did = " The recording is not kept going any longer."
	}
	severity := "success"
	if al.Kind == "restart" || al.whenKind() || al.Kind == "tone" && al.When == "bad" || al.Kind == "object" && al.When == "disappears" {
		severity = "warning"
	}
	a.notify(Notification{Type: "k8s.alarm", Severity: severity, Title: strings.TrimSuffix(al.FiredText, "."),
		Body: "You asked to be told, on " + w.t.Label + "." + did, StackID: w.t.StackID})
	e := k8sEntry{Op: jMark, Kind: al.ObjKind, Namespace: al.Namespace, Name: al.Name, Text: al.FiredText + did}
	if it := now.find(al.ObjKind, al.Namespace, al.Name); it != nil {
		e.UID = k8sUID(it)
	}
	w.mark(e)
}

// k8sCaptureTakes says which clusters of a stack a capture can be taken from.
func k8sCaptureTakes(kubeadm bool) bool { return true }

var errK8sCaptureTakes = errors.New("an alarm takes captures of clusters of a stack only. Take one of this cluster in Operator Summary, under Capture now")

// k8sCaptureNow starts a capture of a cluster of a stack, as Operator Summary's button does.
// It says no when one was running already.
func (a *App) k8sCaptureNow(stackID int64, frameID string) (bool, error) {
	st, err := a.store.GetStack(stackID)
	if err != nil {
		return false, errors.New("its stack is gone")
	}
	var doc designDoc
	if json.Unmarshal(st.Design, &doc) != nil {
		return false, errors.New("its stack cannot be read")
	}
	frame, dep, err := a.k8sFrameAndServer(st, doc, frameID)
	if err != nil {
		return false, err
	}
	return a.k8sStartCollect(context.Background(), st, frame, dep), nil
}

// ---------------------------------------------------------------- HTTP

func (a *App) handleK8sAlarms(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	list, err := a.store.k8sAlarmsQuery("WHERE user_id=? AND src=?", u.ID, r.URL.Query().Get("src"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out, over := []*k8sAlarm{}, 0
	for _, al := range list {
		if !al.waiting() {
			if over++; over > 10 {
				continue
			}
		}
		out = append(out, al)
	}
	writeJSON(w, http.StatusOK, map[string]any{"alarms": out})
}

func (a *App) handleK8sAlarmAdd(w http.ResponseWriter, r *http.Request) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	u, _ := a.currentUser(r)
	al := &k8sAlarm{UserID: u.ID, Src: src.ID}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&al.k8sAlarmSpec) != nil {
		writeErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	if src.target == nil {
		writeErr(w, http.StatusConflict, "only a live cluster can be waited on; this one does not change any more")
		return
	}
	if why := al.check(); why != "" {
		writeErr(w, http.StatusBadRequest, why)
		return
	}
	if al.Then == "capture" && (src.StackID == 0 || !k8sCaptureTakes(src.target.Kubeadm)) {
		writeErr(w, http.StatusConflict, errK8sCaptureTakes.Error())
		return
	}
	had, err := a.store.k8sAlarmsQuery("WHERE user_id=? AND src=?", u.ID, src.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	n := 0
	for _, h := range had {
		if h.waiting() {
			n++
		}
	}
	if n >= k8sAlarmsMax {
		writeErr(w, http.StatusConflict, fmt.Sprintf("%d conditions wait on this cluster already; delete one first", n))
		return
	}
	m, err := src.Moment(r.Context(), 0)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	// What it is now is where a change is measured from.
	already := false
	switch al.Kind {
	case "property", "tone":
		v, there := al.value(m)
		if !there {
			writeErr(w, http.StatusNotFound, al.ObjKind+" "+al.Name+" is not in the cluster")
			return
		}
		al.last = v
		already = al.Kind == "tone" && v == al.When || al.When == "is" && strings.EqualFold(v, al.Value)
	case "unready", "restarts", "backup":
		al.whenLook(m)
	case "operation":
		found := false
		for _, op := range k8sOperationsOf(m) {
			found = found || op.ID == al.Operation && op.Ended == 0
		}
		if !found {
			writeErr(w, http.StatusConflict, "that has ended already")
			return
		}
	}
	if err := a.store.K8sAlarmAdd(al); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.k8sAlarmBook().forget()
	writeJSON(w, http.StatusOK, map[string]any{"alarm": al, "already": already})
}

func (a *App) handleK8sAlarmDelete(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	res, err := a.store.db.Exec(`DELETE FROM k8s_alarms WHERE id=? AND user_id=?`, id, u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, http.StatusNotFound, "no such condition")
		return
	}
	a.k8sAlarmBook().forget()
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}
