package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// opdkeepapi.go: the endpoints for what is kept: keep, list, delete, report, send to an investigation.
//
// They answer for a cluster that is gone too, as long as something of it is kept.

// opdLive is the source's running session, nil when nobody has debugged it since DBCanvas started.
func (a *App) opdLive(src string) *opdSession {
	v, _ := a.debugSessions.Load(src)
	s, _ := v.(*opdSession)
	return s
}

// keptStops are the session's stops, masked. The session goes on changing its own.
func (s *opdSession) keptStops(is func(*opdStop) bool) []*opdStop {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*opdStop
	for _, x := range s.stops {
		if is == nil || is(x) {
			out = append(out, opdMaskStop(x))
		}
	}
	return out
}

func (s *opdSession) keptSnaps(is func(*opdSnapshot) bool) []*opdSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*opdSnapshot
	for _, x := range s.snaps {
		if is == nil || is(x) {
			out = append(out, opdMaskSnapshot(x))
		}
	}
	return out
}

// noteKept shows on the session's own stop or snapshot whether it is kept.
func (s *opdSession) noteKept(id string, kept bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.stops {
		if opdStopID(x) == id {
			x.Kept = kept
		}
	}
	for _, x := range s.snaps {
		if opdSnapshotID(x) == id {
			x.Kept = kept
		}
	}
}

func (s *opdSession) tracerOf() opdTracer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tracer
}

// opdKeepSrc is the source of a request.
type opdKeepSrc struct {
	Src    string
	Meta   opdKeepMeta
	store  *opdKeepStore
	source *k8sSource // nil when the cluster is gone
}

// opdKeepSource resolves the source a request names, in ?src= or its body. It writes the error itself.
func (a *App) opdKeepSource(w http.ResponseWriter, r *http.Request, src string) (*opdKeepSrc, bool) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	src = strings.TrimSpace(firstNonEmpty(src, r.URL.Query().Get("src")))
	s, given := r.Context().Value(k8sSourceKey{}).(*k8sSource)
	code, err := 0, error(nil)
	if !given {
		s, code, err = a.k8sSourceOf(r.Context(), src)
	}
	if err != nil {
		if src == "" {
			writeErr(w, http.StatusBadRequest, "src is missing: live:<stack>/<frame> or kc:<id>")
			return nil, false
		}
		if _, gone := os.Stat(opdKeepDir(src)); gone != nil {
			writeErr(w, code, err.Error())
			return nil, false
		}
		s = nil
	} else {
		src = s.ID
	}
	st, err := opdKeepOf(src)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "what was kept could not be read: "+err.Error())
		return nil, false
	}
	k := &opdKeepSrc{Src: src, store: st, source: s}
	if s != nil {
		m := opdKeepMeta{Src: src, Label: s.Label, Operator: s.Operator, Namespace: s.Namespace}
		var cfg k3dConfig
		if len(s.Dep.Config) > 0 && json.Unmarshal(s.Dep.Config, &cfg) == nil {
			m.OperatorVer = cfg.OperatorVer
		}
		st.describe(m)
	}
	st.mu.Lock()
	k.Meta = st.meta
	st.mu.Unlock()
	return k, true
}

func (k *opdKeepSrc) reportOf(t *opdKeptThing) opdReportOf {
	of := opdReportOf{Label: k.Meta.Label, Operator: k.Meta.Operator, OperatorVer: k.Meta.OperatorVer, Now: time.Now()}
	if t != nil {
		of.Link = opdPageLink(k.Src, t)
	}
	return of
}

// target is the source's debugger as far as it is known: what a script by hand needs.
func (a *App) opdKeepTarget(k *opdKeepSrc) k3dDebugTarget {
	t := k3dDebugTarget{Operator: k.Meta.Operator, OperatorVer: k.Meta.OperatorVer, Namespace: k.Meta.Namespace, Deployment: k3dOperatorRepos[k.Meta.Operator]}
	if k.source == nil || k.source.StackID == 0 || a.store == nil {
		return t
	}
	st, err := a.store.GetStack(k.source.StackID)
	if err != nil {
		return t
	}
	var doc designDoc
	if json.Unmarshal(st.Design, &doc) != nil {
		return t
	}
	if full, err := a.k3dDebugResolveTarget(st, doc, k.source.FrameID); err == nil {
		return full
	}
	return t
}

// opdRawRef is a reference that came as a number or as a string.
func opdRawRef(b json.RawMessage) string {
	var s string
	if json.Unmarshal(b, &s) == nil {
		return strings.TrimSpace(s)
	}
	var n int64
	if json.Unmarshal(b, &n) == nil && n > 0 {
		return strconv.FormatInt(n, 10)
	}
	return ""
}

// opdFindThing finds a pass (on disk, or one Watch still holds), a stop or a snapshot. An id with
// its kind in front, stop:… or snapshot:…, says what it is itself.
func (a *App) opdFindThing(k *opdKeepSrc, typ, ref string) *opdKeptThing {
	switch {
	case strings.HasPrefix(ref, "stop:"):
		typ = opdThingStop
	case strings.HasPrefix(ref, "snapshot:"):
		typ = opdThingSnapshot
	}
	live := a.opdLive(k.Src)
	switch typ {
	case opdThingStop:
		if live != nil {
			if l := live.keptStops(func(s *opdStop) bool { return opdStopIs(s, ref) }); len(l) > 0 {
				return opdStopThing(l[len(l)-1])
			}
		}
		if s := k.store.stop(ref); s != nil {
			return opdStopThing(s)
		}
	case opdThingSnapshot:
		if live != nil {
			want := "snapshot:" + strings.TrimPrefix(ref, "snapshot:")
			if l := live.keptSnaps(func(s *opdSnapshot) bool { return opdSnapshotID(s) == want }); len(l) > 0 {
				return opdSnapshotThing(l[0])
			}
		}
		if s := k.store.snapshot(ref); s != nil {
			return opdSnapshotThing(s)
		}
	default:
		if p := a.opdKeptPass(k.Src, ref); p != nil {
			return opdPassThing(p)
		}
		if live != nil {
			if t := live.tracerOf(); t != nil {
				if p := t.Get(ref); p != nil {
					return opdPassThing(opdMaskPass(p))
				}
			}
		}
		if k.source != nil {
			if w, err := a.opdWatcherFor(k.source); err == nil && w != nil {
				if p := w.Pass(ref); p != nil {
					return opdPassThing(opdMaskPass(p))
				}
			}
		}
	}
	return nil
}

func (a *App) opdKeepThing(src string, t *opdKeptThing, by string) error {
	err := errors.New("nothing to keep")
	switch {
	case t.Pass != nil:
		err = a.opdKeepPassBy(src, t.Pass, true, by)
	case t.Stop != nil:
		err = a.opdKeepStopBy(src, t.Stop, true, by)
	case t.Snapshot != nil:
		err = a.opdKeepSnapshotBy(src, t.Snapshot, true, by)
	}
	if live := a.opdLive(src); live != nil && err == nil {
		live.noteKept(t.ID, true)
	}
	return err
}

func (t *opdKeptThing) maskThing() {
	switch {
	case t.Pass != nil:
		t.Pass = opdMaskPass(t.Pass)
		t.Pass.Kept = true
	case t.Stop != nil:
		t.Stop = opdMaskStop(t.Stop)
		t.Stop.Kept = true
	case t.Snapshot != nil:
		t.Snapshot = opdMaskSnapshot(t.Snapshot)
		t.Snapshot.Kept = true
	}
}

// opdIsKept says whether a pass was kept for good.
func (a *App) opdIsKept(src, id string) bool {
	s, err := opdKeepOf(src)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.kept[id] != nil
}

// ---------------------------------------------------------------- keep, list, delete

func (a *App) handleOpdPassKeep(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req struct {
		Src      string          `json:"src"`
		ID       string          `json:"id"`
		Stop     json.RawMessage `json:"stop"`
		Snapshot string          `json:"snapshot"`
		On       *bool           `json:"on"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body: "+err.Error())
		return
	}
	typ, ref := opdThingPass, req.ID
	if s := opdRawRef(req.Stop); ref == "" && s != "" {
		typ, ref = opdThingStop, s
	} else if ref == "" && req.Snapshot != "" {
		typ, ref = opdThingSnapshot, req.Snapshot
	}
	if ref == "" {
		writeErr(w, http.StatusBadRequest, "name what to keep: id of a pass, stop or snapshot")
		return
	}
	k, ok := a.opdKeepSource(w, r, req.Src)
	if !ok {
		return
	}
	t := a.opdFindThing(k, typ, ref)
	if t == nil {
		writeErr(w, http.StatusNotFound, "that "+typ+" is not there any more")
		return
	}
	if req.On != nil && !*req.On {
		if err := a.opdLetGo(k, t); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": t.ID, "type": t.Type, "kept": false})
		return
	}
	if err := a.opdKeepThing(k.Src, t, opdWho(a, r)); err != nil {
		writeErr(w, http.StatusInternalServerError, "it could not be kept: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": t.ID, "type": t.Type, "kept": true, "link": opdPageLink(k.Src, t)})
}

// opdLetGo stops keeping a thing. A traced pass goes back among the ones that age.
func (a *App) opdLetGo(k *opdKeepSrc, t *opdKeptThing) error {
	if live := a.opdLive(k.Src); live != nil {
		live.noteKept(t.ID, false)
	}
	s := k.store
	s.mu.Lock()
	defer s.mu.Unlock()
	was, err := s.drop(t.ID)
	if err != nil || !was {
		return err
	}
	for _, st := range s.stops {
		if opdStopID(st) == t.ID {
			st.Kept = false
		}
	}
	for _, sn := range s.snaps {
		if opdSnapshotID(sn) == t.ID {
			sn.Kept = false
		}
	}
	if t.Pass == nil || t.Pass.How != "traced" || t.Pass.DurMs < 0 {
		return nil
	}
	if _, there := s.at[t.ID]; there {
		return nil
	}
	t.Pass.Kept = false
	return s.append(t.Pass)
}

// opdKeptList is what GET kept answers.
type opdKeptList struct {
	Src    string          `json:"src"`
	Label  string          `json:"label"`
	Kept   []*opdKeptThing `json:"kept"` // newest first, light
	Bytes  int64           `json:"bytes"`
	Recent struct {
		Passes int   `json:"passes"`
		Bytes  int64 `json:"bytes"`
		From   int64 `json:"from,omitempty"`
		To     int64 `json:"to,omitempty"`
	} `json:"recent"` // traced passes on disk that age
	Limits struct {
		Bytes int64 `json:"bytes"`
		Days  int   `json:"days"`
	} `json:"limits"`
}

func (a *App) handleOpdKept(w http.ResponseWriter, r *http.Request) {
	k, ok := a.opdKeepSource(w, r, "")
	if !ok {
		return
	}
	s := k.store
	if r.Method == http.MethodDelete {
		id := r.URL.Query().Get("id")
		s.mu.Lock()
		was, err := s.drop(id)
		s.mu.Unlock()
		if live := a.opdLive(k.Src); live != nil && was {
			live.noteKept(id, false)
		}
		switch {
		case err != nil:
			writeErr(w, http.StatusInternalServerError, err.Error())
		case !was:
			writeErr(w, http.StatusNotFound, "nothing is kept under that id")
		default:
			writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
		}
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := opdKeptList{Src: k.Src, Label: k.Meta.Label, Kept: []*opdKeptThing{}}
	for _, t := range s.kept {
		out.Kept = append(out.Kept, t)
		out.Bytes += t.SizeBytes
	}
	sort.Slice(out.Kept, func(i, j int) bool { return out.Kept[i].At > out.Kept[j].At })
	out.Recent.Passes = len(s.at)
	for _, at := range s.at {
		if out.Recent.From == 0 || at.start < out.Recent.From {
			out.Recent.From = at.start
		}
		out.Recent.To = max64(out.Recent.To, at.start)
	}
	for _, g := range s.segs {
		out.Recent.Bytes += g.size
	}
	out.Limits.Bytes, out.Limits.Days = opdKeepBytes, int(opdKeepFor/(24*time.Hour))
	writeJSON(w, http.StatusOK, out)
}

// ---------------------------------------------------------------- reports

func opdWriteReport(w http.ResponseWriter, r *http.Request, name, text string) {
	how := "inline"
	if r.URL.Query().Get("download") != "" {
		how = "attachment"
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", how+`; filename="`+orDefault(caseSlug(name), "operator")+`.md"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write([]byte(text))
}

// opdPassHand completes a pass with how to do it by hand: the places it went through as markers.
func (a *App) opdPassHand(k *opdKeepSrc, p *opdPass) []opdByHand {
	if len(p.By) > 0 {
		return p.By
	}
	t := a.opdKeepTarget(k)
	if p.How != "traced" && t.Status != "listening" {
		return opdByHandFor(t, nil)
	}
	return opdByHandFor(t, opdPassMarkers(p))
}

// opdPassMarkers are the places a pass went through, to see the next one like it.
func opdPassMarkers(p *opdPass) []opdMarker {
	seen := map[string]bool{}
	var out []opdMarker
	add := func(m opdMarker) {
		if m.Func != "" && !seen[m.Func] {
			seen[m.Func] = true
			out = append(out, m)
		}
	}
	for _, s := range p.Steps {
		m := opdMarker{Kind: "trace", Func: s.Func, File: s.File, Line: s.Line, Label: s.Name}
		if strings.HasSuffix(s.Func, ".Reconcile") {
			m.Object = p.Object
		}
		for _, v := range s.Values {
			m.Exprs = append(m.Exprs, v.Name)
		}
		add(m)
	}
	for _, c := range p.Calls {
		if opdIsWrite(c) && !c.Noop {
			add(opdMarker{Kind: "stop", Func: c.Func, Label: "the code of " + opdCallText(c)})
		}
	}
	return out
}

func (a *App) handleOpdPassReport(w http.ResponseWriter, r *http.Request) {
	k, ok := a.opdKeepSource(w, r, "")
	if !ok {
		return
	}
	id := r.URL.Query().Get("id")
	t := a.opdFindThing(k, opdThingPass, id)
	if t == nil {
		writeErr(w, http.StatusNotFound, "that pass is not there any more")
		return
	}
	a.opdReportThing(w, r, k, t)
}

func (a *App) opdReportThing(w http.ResponseWriter, r *http.Request, k *opdKeepSrc, t *opdKeptThing) {
	of := k.reportOf(t)
	switch {
	case t.Pass != nil:
		t.Pass.By = a.opdPassHand(k, t.Pass)
		opdWriteReport(w, r, "operator pass "+t.Pass.Object+" "+opdFileTime(t.At), opdPassReport(t.Pass, of))
	case t.Stop != nil:
		tgt := a.opdKeepTarget(k)
		opdWriteReport(w, r, "operator stop "+strconv.Itoa(t.Stop.N)+" "+opdFileTime(t.At), opdStopReport(t.Stop, of, opdByHandFor(tgt, a.opdStopMarkers(k, t.Stop))))
	case t.Snapshot != nil:
		opdWriteReport(w, r, "operator snapshot "+opdFileTime(t.At), opdSnapshotReport(t.Snapshot, of))
	}
}

func opdFileTime(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02 150405") }

// opdStopMarkers is the marker a stop was made by, or the place it was at.
func (a *App) opdStopMarkers(k *opdKeepSrc, s *opdStop) []opdMarker {
	if live := a.opdLive(k.Src); live != nil && s.Marker != "" {
		for _, m := range live.state().Markers {
			if m.ID == s.Marker {
				return []opdMarker{m}
			}
		}
	}
	for _, f := range s.Frames {
		if f.Own && f.File != "" {
			m := opdMarker{Kind: "stop", File: f.File, Line: f.Line, Label: opdCodePlace(f.File, f.Line)}
			if s.Pass != nil && strings.HasSuffix(f.Name, ".Reconcile") {
				m.Object = s.Pass.Object
			}
			return []opdMarker{m}
		}
	}
	return nil
}

func (a *App) handleOpdStopReport(w http.ResponseWriter, r *http.Request) {
	k, ok := a.opdKeepSource(w, r, "")
	if !ok {
		return
	}
	q := r.URL.Query()
	ref := firstNonEmpty(q.Get("n"), q.Get("id"))
	if at := q.Get("at"); at != "" && !strings.Contains(ref, "@") {
		ref += "@" + at
	}
	t := a.opdFindThing(k, opdThingStop, ref)
	if t == nil || t.Stop == nil {
		writeErr(w, http.StatusNotFound, "that stop is not there any more")
		return
	}
	a.opdReportThing(w, r, k, t)
}

func (a *App) handleOpdSessionReport(w http.ResponseWriter, r *http.Request) {
	k, ok := a.opdKeepSource(w, r, "")
	if !ok {
		return
	}
	v := a.opdSessionViewOf(r.Context(), k)
	opdWriteReport(w, r, "operator session "+k.Meta.Label+" "+opdFileTime(time.Now().UnixMilli()), opdSessionReport(v, k.reportOf(nil)))
}

// opdSessionViewOf gathers a session: what the running one says, and what is held of it here. With
// nothing to say when it began, it is the last hour.
func (a *App) opdSessionViewOf(_ context.Context, k *opdKeepSrc) opdSessionView {
	v := opdSessionView{Target: a.opdKeepTarget(k)}
	if live := a.opdLive(k.Src); live != nil {
		st := live.state()
		v.Markers, v.StoppedMs, v.PausedUS = st.Markers, st.StoppedMs, st.Trace.PausedUS
		v.Stops, v.Snapshots = live.keptStops(nil), live.keptSnaps(nil)
		live.mu.Lock()
		if !live.started.IsZero() {
			v.Since = live.started.UnixMilli()
		}
		live.mu.Unlock()
		if t := live.tracerOf(); t != nil {
			for _, p := range t.List() {
				if p != nil {
					v.Passes = append(v.Passes, opdMaskPass(p))
				}
			}
			sort.SliceStable(v.Passes, func(i, j int) bool { return v.Passes[i].Start > v.Passes[j].Start })
		}
		live.submu.Lock()
		v.Log = append(v.Log, live.log...)
		live.submu.Unlock()
	}
	s := k.store
	s.mu.Lock()
	if len(v.Stops) == 0 {
		v.Stops = append(v.Stops, s.stops...)
	}
	if len(v.Snapshots) == 0 {
		v.Snapshots = append(v.Snapshots, s.snaps...)
	}
	s.mu.Unlock()
	if v.StoppedMs == 0 {
		for _, st := range v.Stops {
			if st.Until > st.At {
				v.StoppedMs += st.Until - st.At
			}
		}
	}
	if v.Since == 0 {
		v.Since = time.Now().Add(-time.Hour).UnixMilli()
		if len(v.Stops) > 0 && v.Stops[0].At < v.Since {
			v.Since = v.Stops[0].At
		}
	}
	if len(v.Passes) == 0 {
		full := 0
		for _, p := range a.opdKeptPasses(k.Src) {
			if p.Start < v.Since {
				break
			}
			if p.Class != "quiet" && full < opdReportFull {
				if whole := a.opdKeptPass(k.Src, p.ID); whole != nil {
					p = whole
					full++
				}
			}
			v.Passes = append(v.Passes, p)
		}
	}
	if v.PausedUS == 0 {
		for _, p := range v.Passes {
			v.PausedUS += p.PausedUS
		}
	}
	if len(v.Markers) == 0 {
		v.Places = true
		seen := map[string]bool{}
		for _, p := range v.Passes {
			for _, m := range opdPassMarkers(p) {
				if !seen[m.Func] {
					seen[m.Func] = true
					v.Markers = append(v.Markers, m)
				}
			}
		}
	}
	return v
}
