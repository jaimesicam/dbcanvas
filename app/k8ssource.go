package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"sigs.k8s.io/yaml"
)

// k8ssource.go: where a board comes from, and the endpoints that serve one.
//
// A source is one string: live:<stack>/<frame>, dump:<id> (upload:<id> is the same), rec:<id> (a recording
// that was kept), kc:<id> (a cluster added by its kubeconfig). Everything under /api/k8sstates
// takes ?src= and an optional ?at= (milliseconds), so a pane never asks what it is looking at.

type k8sSource struct {
	ID        string
	Kind      string // live | dump | rec | kc
	Label     string
	Operator  string
	Namespace string
	StackID   int64 // live: the stack, its frame and the server node
	FrameID   string
	Dep       Deployment
	Files     opFiles // dump
	path      string  // dump: its file, which the cache goes by

	a      *App
	target *k8sWatchTarget // live, kc
	rec    *k8sJournal     // rec
	when   string          // a capture's time
}

// k8sStatesDir holds the recordings: live/<cluster>/ while one is made, kept/<id>/ for good.
func k8sStatesDir() string {
	dir := filepath.Dir(envOr("DB_PATH", "dbcanvas.db"))
	return filepath.Join(dir, "k8sstates")
}

func k8sLiveDir(id string) string {
	return filepath.Join(k8sStatesDir(), "live", strings.NewReplacer(":", "-", "/", "-").Replace(id))
}

// k8sForgetStack stops watching a stack's clusters and drops their running recordings. What was
// kept stays.
func (a *App) k8sForgetStack(stackID int64) {
	prefix := fmt.Sprintf("live:%d/", stackID)
	k8sStopWatchers(prefix)
	dirs, _ := filepath.Glob(k8sLiveDir(prefix) + "*")
	for _, d := range dirs {
		os.RemoveAll(d)
	}
}

// k8sHasTime says whether the source has more than one moment.
func (s *k8sSource) hasTime() bool { return s.target != nil || s.rec != nil }

// k8sSourceKey carries a source that is resolved already: a test's cluster.
type k8sSourceKey struct{}

// k8sSource resolves ?src=. It writes the error itself.
func (a *App) k8sSource(w http.ResponseWriter, r *http.Request) (*k8sSource, bool) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	if s, ok := r.Context().Value(k8sSourceKey{}).(*k8sSource); ok {
		return s, true
	}
	s, code, err := a.k8sSourceOf(r.Context(), strings.TrimSpace(r.URL.Query().Get("src")))
	if err != nil {
		writeErr(w, code, err.Error())
		return nil, false
	}
	return s, true
}

// k8sSourceOf resolves a source by its string, for callers with no request.
func (a *App) k8sSourceOf(ctx context.Context, src string) (*k8sSource, int, error) {
	kind, ref, ok := strings.Cut(src, ":")
	if !ok || ref == "" {
		return nil, http.StatusBadRequest, errors.New("src is missing: live:<stack>/<frame>, dump:<id>, rec:<id> or kc:<id>")
	}
	s := &k8sSource{ID: src, Kind: kind, a: a}
	switch kind {
	case "live":
		sid, fid, _ := strings.Cut(ref, "/")
		id, err := strconv.ParseInt(sid, 10, 64)
		if err != nil {
			return nil, http.StatusBadRequest, errors.New("src is not live:<stack>/<frame>")
		}
		st, err := a.store.GetStack(id)
		if err != nil {
			return nil, http.StatusNotFound, errors.New("that stack is not here any more")
		}
		var doc designDoc
		if json.Unmarshal(st.Design, &doc) != nil {
			return nil, http.StatusInternalServerError, errors.New("invalid stack design")
		}
		frame, dep, err := a.k8sFrameAndServer(st, doc, fid)
		if err != nil {
			return nil, http.StatusConflict, err
		}
		var cfg k3dConfig
		json.Unmarshal(dep.Config, &cfg)
		s.StackID, s.FrameID, s.Dep = id, fid, dep
		s.Label = st.Name + " · " + orDefault(frame.Label, fid)
		s.Operator, s.Namespace = cfg.Operator, cfg.Namespace
		if s.Operator == "" && cfg.OpdMade != nil { // found there, and put under the debugger (opdmake.go)
			s.Operator = cfg.OpdMade.Operator
		}
		s.target = &k8sWatchTarget{ID: src, Label: s.Label, Operator: s.Operator, Namespace: s.Namespace, StackID: id, FrameID: fid,
			Dep: dep, Kubeadm: frame.Type == "kubeadm", Dir: k8sLiveDir(src),
			Connect: func(ctx context.Context) (*k8sAPI, error) {
				return a.k8sConnectStack(withEngine(ctx, a.depEngine(st, dep.NodeID)), id, dep)
			},
			Kubectl: func(ctx context.Context, args ...string) (string, error) {
				ctx, cancel := context.WithTimeout(withEngine(ctx, a.depEngine(st, dep.NodeID)), time.Minute)
				defer cancel()
				return a.kubectl(ctx, dep.ContainerID, args...)
			}}
	case "kc":
		name, conf, err := a.k8sKubeconfigOf(ref)
		if err != nil {
			return nil, http.StatusNotFound, err
		}
		s.Label = name
		s.target = &k8sWatchTarget{ID: src, Label: name, Dir: k8sLiveDir(src),
			Connect: func(ctx context.Context) (*k8sAPI, error) { return newK8sAPI(conf, "", "", nil) }}
	case "rec":
		label, dir, op, ns, err := a.k8sKeptRecording(ref)
		if err != nil {
			return nil, http.StatusNotFound, err
		}
		if s.rec, err = k8sOpenKept(dir); err != nil {
			return nil, http.StatusGone, errors.New("the recording's files are missing from this installation")
		}
		s.Label, s.Operator, s.Namespace = label, op, ns
	case "dump", "upload": // an upload is a capture that was not taken here
		n, err := strconv.ParseInt(ref, 10, 64)
		if err != nil {
			return nil, http.StatusBadRequest, errors.New("bad capture id")
		}
		d, err := a.store.K8sDump(n)
		if err != nil {
			return nil, http.StatusNotFound, errors.New("that capture is not here any more")
		}
		s.ID, s.Kind = fmt.Sprintf("dump:%d", n), "dump"
		s.Label, s.Operator, s.when, s.path = d.label(), d.Operator, d.CapturedAt, d.Path
		if s.Files, err = k8sArchiveFiles(d.Path); err != nil {
			return nil, http.StatusGone, errors.New("the capture file is missing from this installation or cannot be read")
		}
	default:
		return nil, http.StatusBadRequest, fmt.Errorf("src %q is not a kind of source", kind)
	}
	return s, 0, nil
}

// k8sConnectStack is a client for the API server of a cluster in a stack. The node's own
// kubeconfig points at its loopback, so the address is the node's on the stack network; the
// certificate is checked for the name every cluster has for itself.
func (a *App) k8sConnectStack(ctx context.Context, stackID int64, dep Deployment) (*k8sAPI, error) {
	conf, err := a.kubectl(ctx, dep.ContainerID, "config", "view", "--raw")
	if err != nil {
		return nil, err
	}
	addr, err := a.engCtx(ctx).ContainerIP(ctx, dep.ContainerID, networkName(stackID))
	if err != nil || addr == "" {
		return nil, errors.New("the control plane has no address on the stack's network")
	}
	return newK8sAPI([]byte(conf), "https://"+addr+":6443", "kubernetes", a.stackNodeDial(stackID, dep.ContainerID))
}

// ---------------------------------------------------------------- captures

// k8sArchiveCache holds the last few captures unpacked: every pane of one asks for it again.
var k8sArchiveCache = struct {
	sync.Mutex
	order   []string
	files   map[string]opFiles
	moments map[string]*k8sMoment
	reading map[string]*opsReading
}{files: map[string]opFiles{}, moments: map[string]*k8sMoment{}, reading: map[string]*opsReading{}}

// k8sArchiveFiles is the content of a kept capture, by its path. Two who ask at once wait for one
// reading, and other captures can be opened meanwhile.
func k8sArchiveFiles(file string) (opFiles, error) {
	c := &k8sArchiveCache
	c.Lock()
	if f := c.files[file]; f != nil {
		c.Unlock()
		return f, nil
	}
	if r := c.reading[file]; r != nil {
		c.Unlock()
		<-r.done
		return r.files, r.err
	}
	r := &opsReading{done: make(chan struct{}), err: errors.New("the capture could not be read")}
	c.reading[file] = r
	c.Unlock()
	defer func() {
		c.Lock()
		defer c.Unlock()
		if c.reading[file] == r { // not deleted meanwhile
			delete(c.reading, file)
			if r.err == nil {
				c.files[file] = r.files
				c.order = append(c.order, file)
			}
		}
		for len(c.order) > 3 {
			delete(c.files, c.order[0])
			delete(c.moments, c.order[0])
			c.order = c.order[1:]
		}
		close(r.done)
	}()
	r.files, r.err = opsReadArchive(file, r)
	return r.files, r.err
}

// k8sForgetArchive drops a deleted capture from the cache.
func k8sForgetArchive(key string) {
	c := &k8sArchiveCache
	c.Lock()
	defer c.Unlock()
	delete(c.files, key)
	delete(c.moments, key)
	delete(c.reading, key)
	c.order = slices.DeleteFunc(c.order, func(k string) bool { return k == key })
}

// k8sMomentOfArchive reads a pt-k8s-debug-collector capture as a moment.
func k8sMomentOfArchive(f opFiles, when string) *k8sMoment {
	l := k3dReadArchiveLayout(f)
	events := map[string]bool{}
	m := &k8sMoment{Source: "capture", Files: func(name string) []byte { return f[name] }, FileNames: func() []string { return sortedFileNames(f) }}
	for _, e := range l.Events {
		events[e] = true
		for _, raw := range k3dArchiveItems(f, e) {
			if ev, ok := k8sParseEvent(raw); ok {
				if ev.UID == "event//" {
					ev.UID = "event/" + e + "/" + strconv.Itoa(len(m.Events))
				}
				ev.Message = k8sMaskText(ev.Message)
				m.Events = append(m.Events, ev)
			}
		}
	}
	whole := map[string]bool{} // cluster-scoped objects already taken
	for _, file := range l.Resources {
		if events[file] {
			continue
		}
		for _, raw := range k3dArchiveItems(f, file) {
			group := k8sResourceGroup(file)
			if group != "" {
				group += "/"
			}
			it, err := k8sKeepItem(raw, group, k3dResourceKind(file))
			if err != nil || it.Metadata.Name == "" {
				continue
			}
			if k8sClusterScoped[it.Kind] {
				key := it.Kind + "/" + it.Metadata.Name
				if !whole[key] {
					whole[key] = true
					it.Metadata.Namespace = ""
					m.Items = append(m.Items, it)
				}
				continue
			}
			// The collector strips what the file's place already says.
			if it.Metadata.Namespace == "" {
				if ns := path.Dir(file); ns != "." && ns != "cluster-scope" && !strings.Contains(ns, "/") {
					it.Metadata.Namespace = ns
				}
			}
			m.Items = append(m.Items, it)
		}
	}
	if t, err := time.Parse(time.RFC3339, when); err == nil {
		m.At = t
	} else {
		for _, e := range m.Events {
			if t, err := time.Parse(time.RFC3339Nano, e.Last); err == nil && t.After(m.At) {
				m.At = t
			}
		}
	}
	m.MetricsNote = "A capture holds no CPU or memory readings."
	return m
}

func sortedFileNames(f opFiles) []string {
	names := map[string]bool{}
	for n := range f {
		names[n] = true
	}
	return sortedBoolKeys(names)
}

// ---------------------------------------------------------------- moments

// Moment is the source at a time in milliseconds, 0 for the latest it has.
func (s *k8sSource) Moment(ctx context.Context, at int64) (*k8sMoment, error) {
	var m *k8sMoment
	switch {
	case s.Files != nil:
		c := &k8sArchiveCache
		c.Lock()
		defer c.Unlock()
		if m = c.moments[s.path]; m == nil {
			m = k8sMomentOfArchive(s.Files, s.when)
			m.Operator = s.Operator
			k8sNameOperator(m)
			m.objects() // filled once here: the moment is shared from now on
			m.graph()
			k8sRolesOf(m)
			m.placement()
			c.moments[s.path] = m
		}
		return m, nil
	case s.rec != nil:
		m = s.rec.moment(k8sWithin(s.rec, at))
	case s.target != nil:
		w, err := s.a.k8sWatch(*s.target)
		if err != nil {
			return nil, err
		}
		if from, _ := w.j.span(); at == 0 || from == 0 {
			m, _, err := w.now(ctx)
			if at == 0 || err != nil {
				return m, err
			}
		}
		m = w.j.moment(k8sWithin(w.j, at))
	}
	m.Operator, m.Namespace = s.Operator, s.Namespace
	k8sNameOperator(m)
	return m, nil
}

// k8sWithin keeps a moment inside a recording: before its start the cluster was not empty, it is
// not known. 0 is the last.
func k8sWithin(j *k8sJournal, at int64) int64 {
	from, to := j.span()
	if at == 0 {
		return to
	}
	return max64(at, from)
}

// Journal is the source's recording, or nil for a capture. A live cluster's starts its watcher.
func (s *k8sSource) Journal() *k8sJournal {
	if s.target != nil {
		if w, err := s.a.k8sWatch(*s.target); err == nil {
			return w.j
		}
		return nil
	}
	return s.rec
}

// Watcher is a live cluster's watcher, started if need be; nil for anything else.
func (s *k8sSource) Watcher() *k8sWatcher {
	if s.target == nil {
		return nil
	}
	w, _ := s.a.k8sWatch(*s.target)
	return w
}

// API is the cluster's API server, for a source that is a running cluster.
func (s *k8sSource) API(ctx context.Context) (*k8sAPI, error) {
	if s.target == nil {
		return nil, errors.New("this is not a running cluster")
	}
	if w := k8sWatchRunning(s.ID); w != nil {
		w.mu.Lock()
		api := w.api
		w.mu.Unlock()
		if api != nil {
			return api, nil
		}
	}
	return s.target.Connect(ctx)
}

// k8sKeptOpen holds the kept recordings read last: every step of a replay asks for one.
var k8sKeptOpen = struct {
	sync.Mutex
	m     map[string]*k8sJournal
	order []string // by dir, the one asked for last at the end
}{m: map[string]*k8sJournal{}}

func k8sOpenKept(dir string) (*k8sJournal, error) {
	c := &k8sKeptOpen
	c.Lock()
	defer c.Unlock()
	j := c.m[dir]
	if j == nil {
		var err error
		if j, err = openK8sJournal(dir, true); err != nil {
			return nil, err
		}
		c.m[dir] = j
	}
	c.order = append(slices.DeleteFunc(c.order, func(d string) bool { return d == dir }), dir)
	for len(c.order) > 4 {
		// Not closed: somebody may be reading from it. Its files close with the last who holds it.
		delete(c.m, c.order[0])
		c.order = c.order[1:]
	}
	return j, nil
}

// k8sCloseKept forgets an open recording before its files are removed.
func k8sCloseKept(dir string) {
	k8sKeptOpen.Lock()
	defer k8sKeptOpen.Unlock()
	if j := k8sKeptOpen.m[dir]; j != nil {
		j.close()
		delete(k8sKeptOpen.m, dir)
		k8sKeptOpen.order = slices.DeleteFunc(k8sKeptOpen.order, func(d string) bool { return d == dir })
	}
}

// ---------------------------------------------------------------- endpoints

func k8sAt(r *http.Request, name string) int64 {
	n, _ := strconv.ParseInt(r.URL.Query().Get(name), 10, 64)
	return n
}

func (a *App) handleK8sBoard(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	at := k8sAt(r, "at")
	if s.target != nil && at == 0 {
		wt, err := a.k8sWatch(*s.target)
		if err == nil {
			var b *k8sBoard
			if _, b, err = wt.now(r.Context()); err == nil {
				writeJSON(w, http.StatusOK, b)
				return
			}
		}
		writeErr(w, http.StatusBadGateway, "read the cluster: "+err.Error())
		return
	}
	m, err := s.Moment(r.Context(), at)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	b := k8sBuildBoard(m)
	if s.Files != nil {
		b.Warnings = k8sArchiveWarnings(s.Files, len(b.Objects))
	}
	writeJSON(w, http.StatusOK, b)
}

// k8sArchiveWarnings is what a capture could not say.
func k8sArchiveWarnings(f opFiles, objects int) []string {
	var out []string
	if n, first := k3dArchiveCollectorErrors(f); n > 0 {
		out = append(out, fmt.Sprintf("The collector could not read %s. The first: %s", fmt.Sprintf("%d %s", n, plural(n, "thing", "things")), first))
	}
	for _, name := range sortedFileNames(f) {
		if !opsIsYAML(name) {
			continue
		}
		if g := opsGapOf(f[name]); g != nil {
			out = append(out, fmt.Sprintf("%s is %s: only the objects in its first %s lines are shown.", name, humanBytes(float64(g.size)), opsThousands(g.From-1)))
		}
	}
	if objects == 0 {
		out = append(out, "There are no objects in this archive. Is it a pt-k8s-debug-collector cluster-dump?")
	}
	return out
}

func (a *App) handleK8sObject(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	uid, at := r.URL.Query().Get("uid"), k8sAt(r, "at")
	var it *k3dRawItem
	if j := s.Journal(); j != nil && at > 0 {
		it = j.itemAt(uid, at)
	} else {
		m, err := s.Moment(r.Context(), at)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		it = m.item(uid)
	}
	if it == nil {
		writeErr(w, http.StatusNotFound, "that object is not in the cluster at this moment")
		return
	}
	out, err := yaml.JSONToYAML(it.Raw)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"uid": uid, "kind": it.Kind, "namespace": it.Metadata.Namespace, "name": it.Metadata.Name, "yaml": string(out), "at": at})
}

// k8sEntriesMax is the most lines one answer holds; the newest are kept.
const k8sEntriesMax = 20000

func (a *App) handleK8sEntries(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	j := s.Journal()
	if j == nil {
		writeJSON(w, http.StatusOK, map[string]any{"entries": []k8sEntry{}, "from": 0, "to": 0})
		return
	}
	out := k8sEntryFilter(j, r)
	cut := len(out) > k8sEntriesMax
	if cut {
		out = out[len(out)-k8sEntriesMax:]
	}
	from, to := j.span()
	bytes, age := j.limits()
	writeJSON(w, http.StatusOK, map[string]any{"entries": out, "from": from, "to": to, "bytes": j.size(), "cut": cut,
		"limits": map[string]any{"bytes": bytes, "ms": age.Milliseconds(), "entries": k8sEntriesMax}})
}

// handleK8sStatesWS is a viewer of a live cluster: a board, then what changes on it.
func (a *App) handleK8sStatesWS(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	if s.target == nil {
		writeErr(w, http.StatusBadRequest, "only a running cluster is followed; read this one with /api/k8sstates/board")
		return
	}
	wt, err := a.k8sWatch(*s.target)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	who, u := a.k8sFollowerOf(r), ""
	if x, ok := a.currentUser(r); ok {
		u = x.Username
		if who.p.Guest != nil {
			u = who.p.Guest.Name // they act as the host, and are not the host
		}
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionContextTakeover})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(64 << 10)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	v := wt.join(u)
	defer wt.leave(v)
	refused := make(chan []byte, 4)
	again := time.NewTicker(k8sFollowCheck)
	defer again.Stop()
	go func() {
		defer cancel()
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var cmd struct {
				Cmd     string `json:"cmd"`
				UID     string `json:"uid"`
				View    string `json:"view"`
				On      bool   `json:"on"`
				Minutes int    `json:"minutes"`
				Kind    string `json:"kind"`
			}
			if json.Unmarshal(data, &cmd) != nil {
				continue
			}
			if cmd.Cmd != "look" && !who.mayWrite() {
				select {
				case refused <- mustJSON(map[string]any{"type": "refused", "cmd": cmd.Cmd, "text": "You can look, not change what is recorded or read."}):
				default:
				}
				continue
			}
			switch cmd.Cmd {
			case "look":
				wt.look(v, cmd.UID, cmd.View)
			case "keep":
				wt.keep(cmd.On, time.Duration(cmd.Minutes)*time.Minute)
			case "dbreads":
				wt.setDBReads(cmd.On)
			case "kind":
				wt.watchKind(cmd.Kind, cmd.On)
			}
		}
	}()
	send := func(b []byte) bool {
		wctx, done := context.WithTimeout(ctx, 20*time.Second)
		defer done()
		return c.Write(wctx, websocket.MessageText, who.shown(b)) == nil
	}
	for {
		select {
		case b, live := <-v.ch:
			if !live {
				return // let go for falling behind, or the watcher stopped: it connects again
			}
			if !send(b) {
				return
			}
		case b := <-refused:
			if !send(b) {
				return
			}
		case <-again.C:
			if !who.mayRead() {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}
