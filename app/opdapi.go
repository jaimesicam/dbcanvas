package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// opdapi.go: the Operator Debugger's HTTP surface that belongs to no single part: which operators
// there are, the session's socket, and snapshots.
//
// A debugger is remote code execution by design: it reads any memory of the operator and, with
// function calls allowed, runs its code. The boundary is the stack, as for the web terminal. The
// socket needs a write token; what only watches is plain GET.

func opdItemDoc(it *k3dRawItem) map[string]any {
	var d map[string]any
	if json.Unmarshal(it.Raw, &d) != nil {
		return nil
	}
	return d
}

// opdSessionReq resolves ?src= to its source and session, writing the error itself.
func (a *App) opdSessionReq(w http.ResponseWriter, r *http.Request) (*k8sSource, *opdSession, bool) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return nil, nil, false
	}
	if src.target == nil {
		writeErr(w, http.StatusBadRequest, "the operator debugger works on running clusters: this source is a capture or a recording")
		return nil, nil, false
	}
	s, err := a.opdSessionOf(r.Context(), src)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return nil, nil, false
	}
	return src, s, true
}

type opdTarget struct {
	Src         string          `json:"src"`
	StackID     int64           `json:"stackId"`
	FrameID     string          `json:"frameId"`
	StackName   string          `json:"stackName"`
	Label       string          `json:"label"`
	Operator    string          `json:"operator"`
	OperatorVer string          `json:"operatorVer"`
	Cluster     string          `json:"cluster"`
	Namespace   string          `json:"namespace"`
	CR          string          `json:"cr"`
	Level       string          `json:"level"` // watch | step: the most it allows
	DebugStatus string          `json:"debugStatus"`
	Why         string          `json:"why,omitempty"` // why it can only be watched
	CanMake     bool            `json:"canMake"`
	Making      bool            `json:"making"`
	HostPort    int             `json:"hostPort,omitempty"`
	NodePort    int             `json:"nodePort,omitempty"`
	StartFile   string          `json:"startFile,omitempty"`
	Controllers []opdController `json:"controllers"`
	Attached    bool            `json:"attached"`
	Status      string          `json:"status"`
	Kubeadm     bool            `json:"kubeadm,omitempty"`
}

// opdTargets lists every operator DBCanvas runs, and the clusters added by a kubeconfig.
func (a *App) opdTargets(ctx context.Context) []opdTarget {
	out := []opdTarget{}
	stacks, _ := a.store.ListStacks()
	// Each cluster by itself: one that is slow to say what it runs does not hold up the others.
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, sm := range stacks {
		st, err := a.store.GetStack(sm.ID)
		if err != nil {
			continue
		}
		var doc designDoc
		if json.Unmarshal(st.Design, &doc) != nil {
			continue
		}
		for _, f := range doc.Frames {
			if f.Type != "k3d" && f.Type != "kubeadm" {
				continue
			}
			wg.Go(func() {
				if t, ok := a.opdTargetRow(ctx, st, f); ok {
					mu.Lock()
					out = append(out, t)
					mu.Unlock()
				}
			})
		}
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Src < out[j].Src })
	for _, k := range a.opdKubeconfigs() {
		out = append(out, opdTarget{Src: "kc:" + k[0], Label: k[1], StackName: "By kubeconfig", Level: "watch", Status: opdWatching,
			Why: "This cluster is not DBCanvas's own, so its operator can only be watched.", Controllers: []opdController{}})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Level == "step") != (out[j].Level == "step") {
			return out[i].Level == "step"
		}
		return out[i].StackName < out[j].StackName
	})
	return out
}

// opdTargetRow is one cluster's operator, false when it has none.
func (a *App) opdTargetRow(ctx context.Context, st Stack, f designFrame) (opdTarget, bool) {
	src, _, err := a.k8sSourceOf(ctx, fmt.Sprintf("live:%d/%s", st.ID, f.ID))
	if err != nil {
		return opdTarget{}, false
	}
	var cfg k3dConfig
	json.Unmarshal(src.Dep.Config, &cfg)
	if op := a.opdOperatorOf(ctx, src); op.Op != "" {
		src.Operator, src.Namespace = orDefault(op.Op, src.Operator), orDefault(op.Namespace, src.Namespace)
		cfg.OperatorVer = orDefault(cfg.OperatorVer, op.Version)
		if op.Version != "" && k3dOperatorRepos[op.Op] == "" {
			cfg.OperatorVer = op.Version // what was recorded is the Helm chart's version
		}
	}
	if src.Operator == "" {
		return opdTarget{}, false
	}
	t := opdTarget{Src: src.ID, StackID: st.ID, FrameID: f.ID, StackName: st.Name, Label: orDefault(f.Label, f.ID),
		Operator: src.Operator, OperatorVer: cfg.OperatorVer, Cluster: cfg.Cluster, Namespace: src.Namespace, CR: k3dCRName(f),
		Level: "watch", DebugStatus: cfg.DebugStatus, StartFile: k3dDebugStartFile[src.Operator], Kubeadm: f.Type == "kubeadm",
		Status: opdWatching, Controllers: []opdController{}}
	dt, why := src.debugTarget()
	if why == "" && dt.Status == "listening" {
		t.Level, t.HostPort, t.NodePort = "step", dt.HostPort, dt.NodePort
	} else {
		t.Why = why
		t.CanMake, t.Making = a.opdCanMake(src, &t.Why)
	}
	t.Controllers = opdControllersOf(src.Operator, cfg.OperatorVer, nil)
	if v, ok := a.debugSessions.Load(src.ID); ok {
		s := v.(*opdSession)
		s.mu.Lock()
		t.Attached, t.Status = s.cli != nil, s.status
		if s.ctls != nil {
			t.Controllers = s.ctls
		}
		s.mu.Unlock()
	}
	if t.Controllers == nil {
		t.Controllers = []opdController{}
	}
	return t, true
}

func (a *App) handleOpdTargets(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"targets": a.opdTargets(r.Context())})
}

func (a *App) handleOpdSnapshots(w http.ResponseWriter, r *http.Request) {
	_, s, ok := a.opdSessionReq(w, r)
	if !ok {
		return
	}
	type row struct {
		ID       string `json:"id"`
		At       int64  `json:"at"`
		Total    int    `json:"total"`
		Verdict  string `json:"verdict"`
		Tone     string `json:"tone"`
		PausedUS int64  `json:"pausedUs"`
		Why      string `json:"why,omitempty"`
		Kept     bool   `json:"kept,omitempty"`
	}
	out := []row{}
	for _, x := range slices.Backward(s.snapshots()) {
		out = append(out, row{x.ID, x.At, x.Total, x.Verdict, x.Tone, x.PausedUS, x.Why, x.Kept})
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": out})
}

// handleOpdSnapshot: GET one, POST {src} takes one.
func (a *App) handleOpdSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var in struct{ Src string }
		if !opdBody(w, r, &in) {
			return
		}
	}
	if r.Method == http.MethodGet { // a kept one outlives its cluster
		if _, ok := a.currentUser(r); ok {
			q := r.URL.Query()
			if _, live := a.debugSessions.Load(q.Get("src")); !live {
				if x := a.opdKeptSnapshot(q.Get("src"), q.Get("id")); x != nil {
					writeJSON(w, http.StatusOK, x)
					return
				}
			}
		}
	}
	_, s, ok := a.opdSessionReq(w, r)
	if !ok {
		return
	}
	if r.Method == http.MethodPost {
		if err := s.heldFrom(opdWho(a, r)); err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		sn, err := s.snapshot(r.Context(), opdWho(a, r), "")
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, sn)
		return
	}
	id := r.URL.Query().Get("id")
	for _, x := range s.snapshots() {
		if x.ID == id {
			writeJSON(w, http.StatusOK, x)
			return
		}
	}
	if x := a.opdKeptSnapshot(s.src, id); x != nil {
		writeJSON(w, http.StatusOK, x)
		return
	}
	writeErr(w, http.StatusNotFound, "that snapshot is not here any more")
}

// opdBody decodes a POST body that carries src beside its own fields, and puts src where every
// other handler looks for it.
func opdBody(w http.ResponseWriter, r *http.Request, into any) bool {
	var raw json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&raw); err != nil {
		writeErr(w, http.StatusBadRequest, "the body is not JSON")
		return false
	}
	var h struct{ Src string }
	json.Unmarshal(raw, &h)
	if into != nil {
		if err := json.Unmarshal(raw, into); err != nil {
			writeErr(w, http.StatusBadRequest, "the body cannot be read: "+err.Error())
			return false
		}
	}
	if h.Src != "" {
		q := r.URL.Query()
		q.Set("src", h.Src)
		r.URL.RawQuery = q.Encode()
	}
	return true
}

// ---------------------------------------------------------------- the socket

type opdCmd struct {
	ID       int             `json:"id"`
	Cmd      string          `json:"cmd"`
	Level    string          `json:"level"`
	File     string          `json:"file"`
	Line     int             `json:"line"`
	Group    string          `json:"group"`
	Groups   map[string]bool `json:"groups"`
	Stay     bool            `json:"stay"`
	On       bool            `json:"on"`
	Seconds  int             `json:"seconds"`
	Pct      float64         `json:"pct"`
	Patterns []string        `json:"patterns"`
	Set      []opdMarker     `json:"set"`
	IDs      []string        `json:"ids"`
	Frame    int             `json:"frame"`
	Ref      int             `json:"ref"`
	From     int             `json:"from"`
	Expr     string          `json:"expr"`
	As       string          `json:"as"`
	Q        string          `json:"q"`
	Name     string          `json:"name"`
	Value    string          `json:"value"`
	N        int             `json:"n"`
	Watch    bool            `json:"watch"`   // eval: a watched expression, kept with the stop
	FrameID  int             `json:"frameId"` // the old socket's name of Frame
}

// opdDrive are the commands that act on the operator or the session: only who drives may.
var opdDrive = map[string]bool{"attach": true, "detach": true, "level": true, "continue": true, "pause": true, "next": true, "stepIn": true,
	"stepOut": true, "toCursor": true, "toNextCall": true, "finishPass": true, "more": true, "idle": true, "allowCalls": true,
	"stopOnPanic": true, "stopOnError": true, "autoSnapshot": true, "markers": true, "unmark": true, "clearMarkers": true, "groups": true,
	"budget": true, "skip": true, "set": true, "undo": true, "reconcile": true, "breakpoint": true, "fnbreakpoint": true,
	"clearBreakpoints": true, "setVariable": true}

func (a *App) handleOpdWS(w http.ResponseWriter, r *http.Request) {
	src, s, ok := a.opdSessionReq(w, r)
	if !ok {
		return
	}
	a.opdServeWS(w, r, src, s, false)
}

// handleK3DDebugWS is the address the debugger's socket had before: the same session, attached at
// once and at the Step level, as scripts written for it expect.
func (a *App) handleK3DDebugWS(w http.ResponseWriter, r *http.Request) {
	st, tgt, ok := a.k3dDebugContext(w, r)
	if !ok {
		return
	}
	src, code, err := a.k8sSourceOf(r.Context(), fmt.Sprintf("live:%d/%s", st.ID, tgt.FrameID))
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	s, err := a.opdSessionOf(r.Context(), src)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	a.opdServeWS(w, r, src, s, true)
}

func (a *App) opdServeWS(w http.ResponseWriter, r *http.Request, src *k8sSource, s *opdSession, old bool) {
	who := opdWho(a, r)
	user, may := who, a.k8sFollowerOf(r)
	// A script may say what it is. A page's name for its user adds nothing.
	n := strings.Join(strings.Fields(r.URL.Query().Get("name")), " ")
	if script := may.p.Token != nil || may.p.Socket; script && n != "" && n != who {
		who += " (" + k8sCutText(n, 40) + ")"
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(4 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	go s.prepareLater()
	id, events := s.join(user, who)
	defer s.leave(id)
	if old {
		go s.setLevel(ctx, "step", who)
	}

	out := make(chan []byte, 256) // one writer: a WebSocket allows no more
	go func() {
		for {
			select {
			case buf, live := <-events:
				if !live {
					cancel()
					return
				}
				select {
				case out <- buf:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		defer cancel()
		for {
			typ, data, err := c.Read(ctx)
			if err != nil {
				return
			}
			var cmd opdCmd
			if typ != websocket.MessageText || json.Unmarshal(data, &cmd) != nil {
				continue
			}
			// Each in its own goroutine: a large value must not hold up Continue.
			go func() {
				var data any
				err := may.opdMay(cmd)
				if err == nil {
					data, err = a.opdRun(ctx, src, s, id, who, cmd)
				}
				if cmd.ID == 0 {
					if err != nil {
						s.pushTo(id, map[string]any{"type": "notice", "tone": "danger", "text": err.Error()})
					}
					return
				}
				reply := map[string]any{"type": "reply", "id": cmd.ID, "ok": err == nil}
				if err != nil {
					reply["error"] = opdErrPlain(err)
				} else if data != nil {
					reply["data"] = data
				}
				select {
				case out <- mustJSON(reply):
				case <-ctx.Done():
				}
			}()
		}
	}()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	again := time.NewTicker(k8sFollowCheck)
	defer again.Stop()
	for {
		select {
		case <-again.C:
			if !may.mayWrite() { // the socket outlives the check that opened it
				c.Close(websocket.StatusPolicyViolation, "you may not use this session any more")
				return
			}
		case buf := <-out:
			if err := c.Write(ctx, websocket.MessageText, may.shown(buf)); err != nil {
				return
			}
		case <-ping.C:
			pctx, pc := context.WithTimeout(ctx, 10*time.Second)
			err := c.Ping(pctx)
			pc()
			if err != nil {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// opdMay says whether whoever is at the other end may still give this command. A guest may have
// lost control, a token may be revoked; and where a shared session hides passwords, nothing that
// shows memory unmasked is for a guest.
func (f k8sWho) opdMay(c opdCmd) error {
	if !f.mayWrite() {
		return errors.New("you are watching: ask the host for control first")
	}
	if f.p.Guest != nil && f.p.Guest.HideSecrets && (c.Cmd == "reveal" || c.Cmd == "allowCalls") {
		return errors.New("this shared session hides passwords, so a guest cannot do that")
	}
	return nil
}

func opdErrPlain(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "the debugger did not answer in time"
	}
	return strings.TrimSpace(err.Error())
}

func (s *opdSession) pushTo(id string, v any) {
	s.submu.Lock()
	defer s.submu.Unlock()
	if sub := s.subs[id]; sub != nil {
		select {
		case sub.ch <- mustJSON(v):
		default:
		}
	}
}

func (s *opdSession) prepareLater() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	s.mu.Lock()
	have := s.ctls != nil || s.tgt.SrcDir == ""
	s.mu.Unlock()
	if !have {
		s.prepare(ctx)
		s.publish()
	}
}

func (a *App) opdRun(ctx context.Context, src *k8sSource, s *opdSession, id, who string, c opdCmd) (any, error) {
	if opdDrive[c.Cmd] && !s.drives(id) {
		return nil, errors.New("somebody else drives this session: take over first")
	}
	if (c.Cmd == "eval" || c.Cmd == "evaluate") && k3dDebugLooksLikeCall(c.Expr) && !s.drives(id) {
		return nil, errors.New("that runs code in the operator, and somebody else drives this session: take over first")
	}
	if c.Frame == 0 {
		c.Frame = c.FrameID
	}
	switch c.Cmd {
	case "attach":
		return nil, s.setLevel(ctx, orDefault(c.Level, "step"), who)
	case "detach":
		s.detach("asked to", who)
		return nil, nil
	case "take":
		s.take(id)
		return nil, nil
	case "level":
		return nil, s.setLevel(ctx, c.Level, who)
	case "continue", "pause", "next", "stepIn", "stepOut":
		return nil, s.step(ctx, who, c.Cmd)
	case "toCursor":
		return nil, s.toCursor(ctx, who, c.File, c.Line)
	case "toNextCall":
		return nil, s.toNextCall(ctx, who, c.Group)
	case "finishPass":
		return nil, s.finishPass(ctx, who, c.Stay)
	case "more":
		sec := c.Seconds
		if sec <= 0 {
			sec = 300
		}
		s.more(time.Duration(sec) * time.Second)
		return nil, nil
	case "idle":
		s.setIdle(max(0, c.Seconds))
		return nil, nil
	case "allowCalls":
		s.mu.Lock()
		s.allowCalls = c.On
		s.mu.Unlock()
		if c.On {
			s.logf("warn", who, "function calls in expressions are allowed now: they run inside the operator")
		}
		s.publish()
		return nil, nil
	case "stopOnPanic", "stopOnError":
		s.mu.Lock()
		if c.Cmd == "stopOnPanic" {
			s.stopOnPanic = c.On
		} else {
			s.stopOnError = c.On
		}
		s.mu.Unlock()
		return nil, s.rearm(ctx)
	case "autoSnapshot":
		s.mu.Lock()
		s.autoSnap = max(0, c.Seconds)
		s.mu.Unlock()
		s.publish()
		return nil, nil
	case "markers":
		return nil, s.setMarkers(ctx, who, c.Set)
	case "unmark":
		return nil, s.unmark(ctx, c.IDs, false)
	case "clearMarkers", "clearBreakpoints":
		return nil, s.unmark(ctx, nil, true)
	case "groups":
		return nil, s.setGroups(ctx, c.Groups)
	case "budget":
		if c.Pct <= 0 || c.Pct > 50 {
			return nil, errors.New("the budget is a share of the time, from 0.1 to 50 percent")
		}
		s.mu.Lock()
		b := s.budget
		s.mu.Unlock()
		if b == nil {
			return nil, errOpdDetached
		}
		b.SetMax(c.Pct / 100)
		s.publish()
		return nil, nil
	case "skip":
		s.mu.Lock()
		s.skip = append([]string{}, c.Patterns...)
		s.mu.Unlock()
		s.publish()
		return nil, nil
	case "values":
		fv, err := s.values(ctx, c.Frame)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		b := mustJSON(map[string]any{"args": opdSome(fv.args), "locals": opdSome(fv.locals)})
		return json.RawMessage(b), nil
	case "children":
		kids, more, err := s.children(ctx, c.Ref, c.From)
		return map[string]any{"kids": opdSome(kids), "more": more}, err
	case "yaml":
		d, o, err := s.doc(ctx, c.Ref, c.Frame, c.Expr)
		if err != nil {
			return nil, err
		}
		return map[string]any{"yaml": opdYAMLOf(d), "object": o}, nil
	case "copy":
		t, err := s.copyAs(ctx, c.Ref, c.Frame, c.Expr, c.As)
		return map[string]any{"text": t}, err
	case "cluster":
		return s.cluster(ctx, c.Ref, c.Frame, c.Expr)
	case "find":
		vals, err := s.find(ctx, c.Frame, c.Q)
		if vals == nil {
			vals = []opdFound{}
		}
		return map[string]any{"values": vals}, err
	case "eval":
		v, err := s.eval(ctx, who, c.Expr, c.Frame)
		if err == nil && c.Watch {
			s.watched(v)
		}
		return v, err
	case "evaluate": // the old socket's name and shape
		v, err := s.eval(ctx, who, c.Expr, c.Frame)
		return map[string]any{"result": map[string]any{"name": v.Name, "value": orDefault(v.Raw, v.Text), "type": v.Type, "variablesReference": v.Ref}}, err
	case "set", "setVariable":
		return s.set(ctx, who, c.Ref, c.Frame, orDefault(c.Expr, c.Name), c.Value)
	case "undo":
		e, err := s.undo(ctx, who)
		return map[string]any{"expr": e}, err
	case "reveal":
		return s.reveal(ctx, who, c.Ref, c.Frame, c.Expr)
	case "inline":
		return map[string]any{"lines": s.inline(c.Frame)}, nil
	case "hits":
		files, inPass := s.hitLines()
		return map[string]any{"files": files, "pass": inPass}, nil
	case "stop":
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, x := range s.stops {
			if x.N == c.N {
				return json.RawMessage(mustJSON(x)), nil
			}
		}
		return nil, errors.New("that stop is not kept any more")
	case "stopKeep":
		s.mu.Lock()
		var keep *opdStop
		for _, x := range s.stops {
			if x.N == c.N {
				x.Kept = c.On
				if x == s.stop {
					s.saveOpenLocked() // it lasts still: what is on screen now
				}
				cp := *x
				keep = &cp
			}
		}
		s.mu.Unlock()
		if keep == nil {
			return nil, errors.New("that stop is not here any more")
		}
		err := a.opdKeepStop(s.src, keep, c.On)
		s.publish()
		return nil, err
	case "snapshot":
		// It lets the operator run on, so it is refused only while somebody else has it stopped.
		if !s.drives(id) && s.state().Status == opdStopped {
			return nil, errors.New("somebody else has the operator stopped: take over, or wait until it runs")
		}
		return s.snapshot(ctx, who, "")
	case "reconcile":
		said, err := a.opdDoRun(ctx, src, who, "force", nil)
		return map[string]any{"says": said}, err
	case "breakpoint":
		m := opdMarker{Kind: "stop", File: c.File, Line: c.Line}
		if !c.On {
			return nil, s.unmark(ctx, []string{opdMarkerID(m)}, false)
		}
		return nil, s.setMarkers(ctx, who, []opdMarker{m})
	case "fnbreakpoint":
		m := opdMarker{Kind: "stop", Func: c.Name}
		if !c.On {
			return nil, s.unmark(ctx, []string{opdMarkerID(m)}, false)
		}
		return nil, s.setMarkers(ctx, who, []opdMarker{m})
	case "state":
		return map[string]any{"state": s.state()}, nil
	}
	return nil, fmt.Errorf("unknown command %q", c.Cmd)
}

func opdSome(v []opdValue) []opdValue {
	if v == nil {
		return []opdValue{}
	}
	return v
}

// opdKubeconfigs are the clusters added by a kubeconfig: id and name.
func (a *App) opdKubeconfigs() (out [][2]string) {
	rows, err := a.store.db.Query(`SELECT id, name FROM k8s_clusters ORDER BY name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if rows.Scan(&id, &name) == nil {
			out = append(out, [2]string{strconv.FormatInt(id, 10), name})
		}
	}
	return out
}
