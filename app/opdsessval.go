package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// opdsessval.go: reading and changing values at a stop, moving through the code, and snapshots.

// opdRefV is a value the page can ask more of. References are good for one stop.
type opdRefV struct {
	val   *opdValue
	v     *dlvVariable
	scope dlvScope
	expr  string // names it in the source's terms: cr.Spec.PXC.Size
	level int
}

type opdFrameValues struct {
	args, locals []opdValue
}

// How much is loaded at once. Two levels show an object's name and state on its own line.
var (
	opdLoadFrame = dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 2, MaxStringLen: 400, MaxArrayValues: 64, MaxStructFields: -1}
	opdLoadDeep  = dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 12, MaxStringLen: 1 << 16, MaxArrayValues: 1000, MaxStructFields: -1}
)

const opdPageSize = 64

func (s *opdSession) readOpts() opdReadOpts {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.book == nil {
		s.book = &opdSecretBook{}
	}
	return opdReadOpts{Tags: s.ix, Depth: 1, Now: time.Now(), Book: s.book}
}

// fresh puts what was written at this stop into values read since: Delve keeps the stack memory it
// has read until the operator moves, and would show the old value beside the new one.
func (s *opdSession) fresh(vs ...*dlvVariable) {
	s.mu.Lock()
	edits := append(slices.Clone(s.undone), s.edits...)
	s.mu.Unlock()
	if len(edits) == 0 {
		return
	}
	var walk func(v *dlvVariable)
	walk = func(v *dlvVariable) {
		for _, e := range edits {
			if e.addr != 0 && v.Addr == e.addr && v.Type == e.typ && !v.OnlyAddr {
				name := v.Name
				*v = e.value
				v.Name = name
			}
		}
		for i := range v.Children {
			walk(&v.Children[i])
		}
	}
	for _, v := range vs {
		walk(v)
	}
}

func (s *opdSession) readAll(vs []dlvVariable) []opdValue {
	for i := range vs {
		s.fresh(&vs[i])
	}
	return s.readAllAsIs(vs)
}

func (s *opdSession) readAllAsIs(vs []dlvVariable) []opdValue { return opdReadAll(vs, s.readOpts()) }

// opdAddrExpr names a value by where it is, which works whatever its path: values behind an
// interface or in a map have no other name.
func opdAddrExpr(v *dlvVariable) string {
	if v == nil || v.Addr == 0 || v.Flags&32 != 0 || v.Type == "" {
		return ""
	}
	return fmt.Sprintf("*(*%q)(%#x)", v.Type, v.Addr)
}

// refer gives a value and its loaded children references, and their expressions.
func (s *opdSession) refer(vals []opdValue, sc dlvScope, parent string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.referLocked(vals, sc, parent, 0)
}

func (s *opdSession) referLocked(vals []opdValue, sc dlvScope, parent string, level int) {
	for i := range vals {
		v := &vals[i]
		switch {
		case parent == "":
			v.Expr = v.Name
			if strings.HasPrefix(v.Name, "~") {
				v.Expr = "" // the compiler's own name: it cannot be written in an expression
			}
		case v.Seg != "":
			v.Expr = parent + v.Seg
		}
		v.Edit = v.Expr != "" && !v.Secret && !v.Nil && len(v.Kids) == 0 && v.V != nil && len(v.V.Children) == 0 && v.Reader == ""
		if v.V != nil && (v.V.Kind == 24 || v.V.Kind <= 16) && v.Expr != "" && !v.Secret {
			v.Edit = true
		}
		if v.V != nil && (len(v.Kids) > 0 || v.More > 0 || v.V.OnlyAddr || len(v.V.Children) > 0 && v.V.Kind != 24) || v.Secret {
			s.refN++
			v.Ref = s.refN
			s.refs[v.Ref] = &opdRefV{val: v, v: v.V, scope: sc, expr: v.Expr, level: level}
		}
		s.referLocked(v.Kids, sc, orDefault(v.Expr, "?"), level+1)
		if v.Expr == "" {
			for j := range v.Kids {
				v.Kids[j].Expr = ""
			}
		}
	}
}

func (s *opdSession) current() (*opdStop, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cli == nil {
		return nil, errOpdDetached
	}
	if s.stop == nil {
		return nil, errOpdRunning
	}
	return s.stop, nil
}

// values reads a frame of the current stop: once, then from memory until it runs again.
func (s *opdSession) values(ctx context.Context, frame int) (*opdFrameValues, error) {
	stop, err := s.current()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	got := s.cache[frame]
	s.mu.Unlock()
	if got != nil {
		s.touch()
		return got, nil
	}
	fv := &opdFrameValues{}
	err = s.atStop(ctx, func(ctx context.Context, c *dlvClient) error {
		sc := dlvScope{GoroutineID: stop.Goroutine, Frame: frame}
		args, err := c.args(ctx, sc, opdLoadFrame)
		if err != nil {
			return err
		}
		locals, err := c.locals(ctx, sc, opdLoadFrame)
		if err != nil {
			return err
		}
		sort.SliceStable(locals, func(i, j int) bool { return locals[i].DeclLine < locals[j].DeclLine })
		fv.args, fv.locals = s.readAll(args), s.readAll(locals)
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if frame < len(stop.Frames) {
		if was := s.lastVals[stop.Frames[frame].Name]; was != nil {
			opdMarkChanged(was, fv.args)
			opdMarkChanged(was, fv.locals)
		}
	}
	s.cache[frame] = fv
	s.mu.Unlock()
	sc := dlvScope{GoroutineID: stop.Goroutine, Frame: frame}
	s.refer(fv.args, sc, "")
	s.refer(fv.locals, sc, "")
	return fv, nil
}

func (s *opdSession) ref(id int) (*opdRefV, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.refs[id]
	if r == nil {
		return nil, errors.New("that value belongs to an earlier stop: read it again")
	}
	return r, nil
}

// children loads what is behind a value. Sixty-four at a time.
func (s *opdSession) children(ctx context.Context, ref, from int) ([]opdValue, int, error) {
	r, err := s.ref(ref)
	if err != nil {
		return nil, 0, err
	}
	var full dlvVariable
	err = s.atStop(ctx, func(ctx context.Context, c *dlvClient) error {
		expr := orDefault(opdAddrExpr(r.v), r.expr)
		if expr == "" {
			return errors.New("this value has no name the debugger can read it by")
		}
		if from > 0 {
			expr = "(" + expr + fmt.Sprintf(")[%d:]", from)
		}
		full, err = c.eval(ctx, r.scope, expr, opdLoadFrame)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	o := s.readOpts()
	o.Offset, o.Secret = from, r.val.Secret
	full.Name = r.val.Name
	s.fresh(&full)
	val := opdRead(full, o)
	s.mu.Lock()
	kids := val.Kids
	expr := r.expr
	s.referLocked(kids, r.scope, orDefault(expr, "?"), r.level+1)
	if expr == "" {
		for i := range kids {
			kids[i].Expr = ""
		}
	}
	if from == 0 {
		r.val.Kids = kids
	} else {
		r.val.Kids = append(r.val.Kids, kids...)
	}
	r.val.More = val.More
	s.mu.Unlock()
	return kids, val.More, nil
}

// target finds what a command is about: a reference, or an expression in a frame.
func (s *opdSession) load(ctx context.Context, ref, frame int, expr string, cfg dlvLoadConfig) (dlvVariable, string, error) {
	stop, err := s.current()
	if err != nil {
		return dlvVariable{}, "", err
	}
	sc := dlvScope{GoroutineID: stop.Goroutine, Frame: frame}
	name := expr
	if ref > 0 {
		r, err := s.ref(ref)
		if err != nil {
			return dlvVariable{}, "", err
		}
		sc, name = r.scope, orDefault(r.expr, r.val.Name)
		expr = orDefault(opdAddrExpr(r.v), r.expr)
	} else if err := s.mayCall(expr); err != nil {
		return dlvVariable{}, "", err
	}
	if strings.TrimSpace(expr) == "" {
		return dlvVariable{}, "", errors.New("this value has no name the debugger can read it by")
	}
	var v dlvVariable
	err = s.atStop(ctx, func(ctx context.Context, c *dlvClient) (err error) {
		v, err = c.eval(ctx, sc, expr, cfg)
		return err
	})
	v.Name = name
	s.fresh(&v)
	return v, name, err
}

func (s *opdSession) mayCall(expr string) error {
	s.mu.Lock()
	allow := s.allowCalls
	s.mu.Unlock()
	if !allow && k3dDebugLooksLikeCall(expr) {
		return errors.New("that expression calls a function, which runs code in the operator: allow function calls first")
	}
	return nil
}

func (s *opdSession) eval(ctx context.Context, by, expr string, frame int) (opdValue, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return opdValue{}, errors.New("no expression")
	}
	stop, err := s.current()
	if err != nil {
		return opdValue{}, err
	}
	if err := s.mayCall(expr); err != nil {
		return opdValue{}, err
	}
	sc := dlvScope{GoroutineID: stop.Goroutine, Frame: frame}
	var v dlvVariable
	if k3dDebugLooksLikeCall(expr) {
		s.logf("warn", by, "called %s in the operator", expr)
		err = s.atStop(ctx, func(ctx context.Context, c *dlvClient) error {
			st, err := c.command(ctx, "call", map[string]any{"expr": expr, "goroutineID": stop.Goroutine, "ReturnInfoLoadConfig": opdLoadFrame})
			if err != nil {
				return err
			}
			if th := st.CurrentThread; th != nil && len(th.ReturnValues) > 0 {
				v = th.ReturnValues[0]
				if len(th.ReturnValues) > 1 {
					v = dlvVariable{Kind: 25, Type: "results", Children: th.ReturnValues, Len: int64(len(th.ReturnValues))}
				}
			}
			return nil
		})
		s.mu.Lock()
		s.cache = map[int]*opdFrameValues{} // it may have changed anything
		s.mu.Unlock()
	} else {
		err = s.atStop(ctx, func(ctx context.Context, c *dlvClient) (err error) {
			v, err = c.eval(ctx, sc, expr, opdLoadFrame)
			return err
		})
	}
	if err != nil {
		return opdValue{}, err
	}
	v.Name = expr
	s.fresh(&v)
	vals := []opdValue{opdRead(v, s.readOpts())}
	s.refer(vals, sc, "")
	return vals[0], nil
}

// ---------------------------------------------------------------- objects

func (s *opdSession) doc(ctx context.Context, ref, frame int, expr string) (any, *opdObjRef, error) {
	v, _, err := s.load(ctx, ref, frame, expr, opdLoadDeep)
	if err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	ix := s.ix
	s.mu.Unlock()
	return opdDoc(v, ix), opdRefOf(v), nil
}

func (s *opdSession) copyAs(ctx context.Context, ref, frame int, expr, as string) (string, error) {
	if as == "go" {
		v, _, err := s.load(ctx, ref, frame, expr, opdLoadDeep)
		return opdGoLiteral(v), err
	}
	d, _, err := s.doc(ctx, ref, frame, expr)
	if err != nil {
		return "", err
	}
	if as == "json" {
		return opdJSONOf(d), nil
	}
	return opdYAMLOf(d), nil
}

type opdClusterView struct {
	Diff     []opdDiffLine `json:"diff"`
	Says     string        `json:"says"`
	InMemory string        `json:"inMemory"`
	Live     string        `json:"live"`
	Object   *opdObjRef    `json:"object"`
	AtMs     int64         `json:"at"`
}

// cluster compares the copy the operator holds with the object in the API server now.
func (s *opdSession) cluster(ctx context.Context, ref, frame int, expr string) (*opdClusterView, error) {
	v, _, err := s.load(ctx, ref, frame, expr, opdLoadDeep)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	ix := s.ix
	s.mu.Unlock()
	d, o := opdDocReveal(v, ix), opdRefOf(v)
	if o == nil || o.Name == "" {
		return nil, errors.New("this value is not a Kubernetes object with a name")
	}
	live, err := s.live(ctx, *o)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	diff, says := opdClusterDiff(d, live, now)
	return &opdClusterView{Diff: diff, Says: says, InMemory: opdYAMLOf(d), Live: opdYAMLOf(live), Object: o, AtMs: now.UnixMilli()}, nil
}

// opdLiveObject reads an object from Kubernetes States' live copy, which is a watch old, and from
// the API server itself when that does not hold its kind.
func (a *App) opdLiveObject(ctx context.Context, src *k8sSource, ref opdObjRef) (map[string]any, error) {
	if m, err := src.Moment(ctx, 0); err == nil {
		if it := m.find(ref.Kind, ref.NS, ref.Name); it != nil {
			if d := opdItemDoc(it); d != nil {
				return d, nil
			}
		}
	}
	if src.target == nil || src.target.Kubectl == nil {
		return nil, fmt.Errorf("%s %s is not in the cluster", ref.Kind, ref.Name)
	}
	kind := strings.ToLower(ref.Kind)
	if g, _, ok := strings.Cut(ref.APIVersion, "/"); ok {
		kind += "." + g
	}
	args := []string{"get", kind, ref.Name, "-o", "json"}
	if ref.NS != "" {
		args = append([]string{"-n", ref.NS}, args...)
	}
	out, err := src.target.Kubectl(ctx, args...)
	if err != nil {
		if strings.Contains(err.Error(), "NotFound") || strings.Contains(err.Error(), "not found") {
			return nil, fmt.Errorf("%s %s is not in the cluster", ref.Kind, ref.Name)
		}
		return nil, err
	}
	var d map[string]any
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		return nil, err
	}
	k8sKeep(d)
	return d, nil
}

// ---------------------------------------------------------------- changing

func (s *opdSession) set(ctx context.Context, by string, ref, frame int, name, value string) (opdValue, error) {
	r, err := s.ref(ref)
	expr, sc := name, dlvScope{}
	if err == nil {
		expr, sc = orDefault(r.expr, name), r.scope
	} else {
		stop, serr := s.current()
		if serr != nil {
			return opdValue{}, serr
		}
		sc = dlvScope{GoroutineID: stop.Goroutine, Frame: frame}
	}
	if expr == "" {
		return opdValue{}, errors.New("this value has no name to change it by")
	}
	if err := s.mayCall(value); err != nil {
		return opdValue{}, err
	}
	var was, now dlvVariable
	err = s.atStop(ctx, func(ctx context.Context, c *dlvClient) (err error) {
		if was, err = c.eval(ctx, sc, expr, opdLoadDeep); err != nil {
			return err
		}
		if err = opdWrite(ctx, c, sc, expr, &was, value); err != nil {
			return err
		}
		// By address: Delve answers from the stack memory it read before, until the operator moves.
		now, err = c.eval(ctx, sc, orDefault(opdAddrExpr(&was), expr), opdLoadFrame)
		return err
	})
	hide := opdHoldsSecret(opdLastName(expr)) || opdSecretData.MatchString(expr) || r != nil && r.val != nil && r.val.Secret
	shown := func(t string) string {
		if hide {
			return "••••"
		}
		if t = strings.Join(strings.Fields(t), " "); utf8.RuneCountInString(t) > 160 {
			t = string([]rune(t)[:160]) + "…" // a whole object: the value has it
		}
		return t
	}
	if err != nil {
		s.logf("warn", by, "could not set %s to %s: %v", expr, shown(value), err)
		return opdValue{}, err
	}
	lit := opdGoLiteral(was)
	s.mu.Lock()
	s.edits = append(s.edits, opdEdit{name: name, was: lit, now: value, scope: sc, expr: expr, addr: was.Addr, typ: was.Type, value: now})
	s.cache = map[int]*opdFrameValues{}
	s.mu.Unlock()
	s.logf("warn", by, "set %s = %s in the running operator (it was %s)", expr, shown(value), shown(lit))
	now.Name = name
	vals := []opdValue{opdRead(now, s.readOpts())}
	if !hide {
		vals[0].Edited = lit
	}
	s.refer(vals, sc, "")
	vals[0].Expr = expr
	s.publish()
	return vals[0], nil
}

// opdWrite sets a value. The text of a string needs memory of the operator's own, which Delve gets
// by an assignment through its call command: the allocator runs, nothing of the operator's code.
func opdWrite(ctx context.Context, c *dlvClient, sc dlvScope, expr string, at *dlvVariable, value string) error {
	by := opdAddrExpr(at)
	if at.Kind != 24 || by == "" || strings.TrimSpace(value) == `""` {
		return c.set(ctx, sc, expr, value)
	}
	_, err := c.command(ctx, "call", map[string]any{"expr": by + " = " + value, "goroutineID": sc.GoroutineID, "ReturnInfoLoadConfig": opdLoadFrame})
	if err != nil && strings.Contains(err.Error(), "safe point") {
		return errors.New("a text cannot be changed at exactly this place: step once and try again")
	}
	return err
}

// opdSecretData is a value in the data of a Secret, whatever its key is called. A ConfigMap's looks
// the same here; what is hidden is only the line in the log.
var opdSecretData = regexp.MustCompile(`\b(String)?Data\[`)

func opdLastName(expr string) string {
	expr = strings.TrimRight(expr, `])"`)
	return expr[strings.LastIndexAny(expr, `."[`)+1:]
}

func (s *opdSession) undo(ctx context.Context, by string) (string, error) {
	s.mu.Lock()
	if len(s.edits) == 0 {
		s.mu.Unlock()
		return "", errors.New("nothing was changed at this stop")
	}
	e := s.edits[len(s.edits)-1]
	s.mu.Unlock()
	var now dlvVariable
	err := s.atStop(ctx, func(ctx context.Context, c *dlvClient) (err error) {
		if err = opdWrite(ctx, c, e.scope, e.expr, &dlvVariable{Addr: e.addr, Type: e.typ, Kind: e.value.Kind}, e.was); err != nil {
			return err
		}
		now, err = c.eval(ctx, e.scope, orDefault(opdAddrExpr(&dlvVariable{Addr: e.addr, Type: e.typ}), e.expr), opdLoadFrame)
		return err
	})
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.edits = s.edits[:len(s.edits)-1]
	e.value = now
	s.undone = append(s.undone, e)
	s.cache = map[int]*opdFrameValues{}
	s.mu.Unlock()
	s.logf("warn", by, "put %s back to what it was", e.expr)
	s.publish()
	return e.expr, nil
}

func (s *opdSession) reveal(ctx context.Context, by string, ref, frame int, expr string) (opdValue, error) {
	v, name, err := s.load(ctx, ref, frame, expr, opdLoadFrame)
	if err != nil {
		return opdValue{}, err
	}
	o := s.readOpts()
	o.Reveal = true
	val := opdRead(v, o)
	s.logf("warn", by, "showed the hidden value of %s", name)
	return val, nil
}

// ---------------------------------------------------------------- inline values

var opdIdentRE = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*`)

// opdRanKey is one run of a function: a worker's goroutine goes through the same one pass after pass.
func opdRanKey(stop *opdStop) string {
	pass := ""
	if stop.Pass != nil {
		pass = stop.Pass.ID
	}
	return fmt.Sprintf("%d/%s/%s/%d", stop.Goroutine, pass, stop.Frames[0].Name, len(stop.Frames))
}

// recordLines notes, at every stop in a function, the values of the line that has just run.
func (s *opdSession) recordLines(ctx context.Context, c *dlvClient, stop *opdStop) {
	s.mu.Lock()
	ix := s.ix
	s.mu.Unlock()
	if ix == nil || len(stop.Frames) == 0 || !stop.Frames[0].Own {
		return
	}
	f := stop.Frames[0]
	fn := ix.FuncAt(f.File, f.Line)
	if fn == nil {
		return
	}
	key := opdRanKey(stop)
	sc := dlvScope{GoroutineID: stop.Goroutine}
	args, err := c.args(ctx, sc, opdLoadFrame)
	if err != nil {
		return
	}
	locals, _ := c.locals(ctx, sc, opdLoadFrame)
	vals := map[string]string{}
	for _, v := range s.readAll(append(args, locals...)) {
		if !v.Shadowed {
			vals[v.Name] = opdShortText(v.Text)
			for _, k := range v.Kids {
				if k.Seg != "" {
					vals[v.Name+k.Seg] = opdShortText(k.Text)
				}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	run := s.ran[key]
	if run == nil {
		if len(s.ran) > 40 {
			s.ran, s.leftAt = map[string]map[int]map[string]string{}, map[string]int{}
		}
		run = map[int]map[string]string{}
		s.ran[key] = run
	}
	note := func(line int) {
		got := map[string]string{}
		for _, id := range ix.Idents(f.File, line) {
			if t, ok := vals[id]; ok {
				got[id] = t
			} else if i := strings.IndexByte(id, '.'); i > 0 {
				if t, ok := vals[id[:i]]; ok && len(got) == 0 {
					got[id[:i]] = t
				}
			}
		}
		if len(got) > 0 {
			run[line] = got
		}
	}
	// The parameters, the statement the operator has just left, and what it went through from there.
	note(fn.Line)
	from, _ := ix.Statement(f.File, f.Line)
	left, been := s.leftAt[key]
	s.leftAt[key] = f.Line
	start := fn.Line + 1
	if been {
		a, b := ix.Statement(f.File, left)
		for l := a; l <= b && left != f.Line; l++ {
			note(l)
		}
		start = b + 1
	}
	for _, l := range ix.Passed(f.File, start, f.Line) {
		if l < from {
			note(l)
		}
	}
}

func opdShortText(t string) string {
	r := []rune(strings.Join(strings.Fields(t), " "))
	if len(r) > 80 {
		return string(r[:79]) + "…"
	}
	return string(r)
}

func (s *opdSession) inline(frame int) map[string][]opdNamed {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string][]opdNamed{}
	if s.stop == nil || frame >= len(s.stop.Frames) || frame != 0 {
		return out
	}
	f := s.stop.Frames[0]
	for l, vals := range s.ran[opdRanKey(s.stop)] {
		if l >= f.Line {
			continue
		}
		names := make([]string, 0, len(vals))
		for n := range vals {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			out[fmt.Sprint(l)] = append(out[fmt.Sprint(l)], opdNamed{Name: n, Value: vals[n]})
		}
	}
	return out
}

// hitLines is how often the marked lines were reached: in the pass the operator is stopped in, or
// altogether while it runs.
func (s *opdSession) hitLines() (files map[string]map[string]uint64, inPass bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]map[string]uint64{}
	var of map[string]uint64
	if inPass = s.stop != nil && s.stop.Pass != nil; inPass {
		of = s.passHits[s.stop.Goroutine]
	}
	for _, b := range s.armed {
		hits := b.m.Hits
		if inPass {
			hits = of[b.m.ID]
		}
		if b.m.AtFile == "" || hits == 0 || b.m.Return {
			continue
		}
		if out[b.m.AtFile] == nil {
			out[b.m.AtFile] = map[string]uint64{}
		}
		out[b.m.AtFile][fmt.Sprint(b.m.AtLine)] += hits
	}
	return out, inPass
}

// ---------------------------------------------------------------- moving

func (s *opdSession) step(ctx context.Context, by, cmd string) error {
	switch cmd {
	case "pause":
		return s.do(ctx, false, func(context.Context, *dlvClient) (*opdRun, error) {
			return &opdRun{cmd: "", why: "paused by " + by}, nil
		})
	case "continue":
		return s.do(ctx, true, func(context.Context, *dlvClient) (*opdRun, error) { return &opdRun{cmd: "continue"}, nil })
	}
	d, ok := map[string]string{"next": "next", "stepIn": "step", "stepOut": "stepOut"}[cmd]
	if !ok {
		return fmt.Errorf("unknown command %q", cmd)
	}
	return s.do(ctx, true, func(context.Context, *dlvClient) (*opdRun, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		run := &opdRun{cmd: d, g: s.stop.Goroutine, why: cmd}
		if len(s.stop.Frames) > 0 {
			run.from, run.line, run.depth = s.stop.Frames[0].Name, s.stop.Frames[0].Line, len(s.stop.Frames)
		}
		return run, nil
	})
}

// skipped sends a step into out again when it landed in code nobody means: logging, errors.Wrap.
func (s *opdSession) skipped(run *opdRun, at opdFrame) *opdRun {
	if run == nil || run.why != "stepIn" || run.skips >= 24 {
		return nil
	}
	s.mu.Lock()
	skip := s.skip
	s.mu.Unlock()
	n := *run
	n.skips++
	if at.Name == run.from && at.Line == run.line && run.skips > 0 {
		n.cmd = "step" // back on the line: into the next call on it
		return &n
	}
	if at.Name == run.from {
		return nil
	}
	for _, p := range skip {
		if opdSkipMatch(p, at.Name) {
			n.cmd = "stepOut"
			return &n
		}
	}
	return nil
}

func opdSkipMatch(pattern, fn string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(fn, strings.TrimSuffix(pattern, "*")) || strings.HasPrefix(opdShort(fn), strings.TrimSuffix(pattern, "*"))
	}
	return fn == pattern || opdShort(fn) == pattern
}

// temporary runs on until one of some markers is reached by the same goroutine, or any stop comes first.
func (s *opdSession) temporary(ctx context.Context, by string, what string, make func(ctx context.Context, c *dlvClient, stop *opdStop) ([]opdMarker, error),
	at func(ctx context.Context, c *dlvClient, st *dlvState, stop *opdStop) *opdRun) error {
	return s.do(ctx, true, func(ctx context.Context, c *dlvClient) (*opdRun, error) {
		s.mu.Lock()
		stop := s.stop
		s.mu.Unlock()
		ms, err := make(ctx, c, stop)
		if err != nil {
			return nil, err
		}
		run := &opdRun{cmd: "continue", why: what, at: at}
		msg := ""
		for i := range ms {
			m := &ms[i]
			m.Kind, m.Off, m.ID = "stop", false, fmt.Sprintf("temp:%d:%s", i, opdMarkerID(*m))
			m.Cond = fmt.Sprintf("runtime.curg.goid == %d", stop.Goroutine)
			m.Label = what
			m.Exprs = nil
			if s.place(ctx, c, m) {
				run.temp = append(run.temp, m)
			} else {
				msg = m.Message
			}
		}
		if len(run.temp) == 0 {
			return nil, fmt.Errorf("nowhere to stop: %s", orDefault(msg, "there is no such place in this release"))
		}
		return run, nil
	})
}

func (s *opdSession) toCursor(ctx context.Context, by, file string, line int) error {
	return s.temporary(ctx, by, "at the cursor", func(context.Context, *dlvClient, *opdStop) ([]opdMarker, error) {
		return []opdMarker{{File: file, Line: line}}, nil
	}, nil)
}

func (s *opdSession) toNextCall(ctx context.Context, by, group string) error {
	if group != "db" {
		group = "api"
	}
	what := map[string]string{"api": "at the next API write", "db": "at the next database call"}[group]
	return s.temporary(ctx, by, what, func(ctx context.Context, c *dlvClient, _ *opdStop) ([]opdMarker, error) {
		s.mu.Lock()
		tr := s.tracer
		s.mu.Unlock()
		if tr == nil {
			return nil, errors.New("nothing is traced")
		}
		return tr.CallMarkers(group), nil
	}, nil)
}

// finishPass runs to the return of Reconcile and shows what it returned; then on, or it stays.
func (s *opdSession) finishPass(ctx context.Context, by string, stay bool) error {
	return s.temporary(ctx, by, "at the end of the pass", func(ctx context.Context, c *dlvClient, stop *opdStop) ([]opdMarker, error) {
		if stop.Pass == nil || stop.Pass.Frame < 0 || stop.Pass.Frame >= len(stop.Frames) {
			return nil, errors.New("this stop is not inside a pass")
		}
		return []opdMarker{{Func: stop.Frames[stop.Pass.Frame].Name, Return: true}}, nil
	}, func(ctx context.Context, c *dlvClient, st *dlvState, stop *opdStop) *opdRun {
		if !strings.HasPrefix(stop.Marker, "temp:") {
			return nil // something else stopped it first
		}
		var parts []string
		for _, v := range stop.Returned {
			parts = append(parts, v.Text)
		}
		s.logf("info", "", "the pass returned %s", strings.Join(parts, ", "))
		if stay {
			return nil
		}
		s.notice("info", "The pass returned %s. The operator runs on.", strings.Join(parts, ", "))
		return &opdRun{cmd: "continue"}
	})
}

// ---------------------------------------------------------------- this pass

func (s *opdSession) passCard(ctx context.Context, c *dlvClient, stop *opdStop, fr []dlvStackframe) *opdPassCard {
	obj, frame := s.objectIn(ctx, c, stop.Goroutine, fr)
	if frame < 0 {
		return nil
	}
	s.mu.Lock()
	ctls, tr, w := s.ctls, s.tracer, s.watcher
	s.mu.Unlock()
	card := &opdPassCard{Object: obj, Frame: frame, Why: opdWhy{How: "inferred", Kind: "unknown", Text: "not known"}}
	name := opdShort(fr[frame].fn())
	var ctl *opdController
	for i := range ctls {
		if opdShort(ctls[i].Reconcile) == name || strings.HasSuffix(fr[frame].fn(), ctls[i].Reconcile) {
			ctl = &ctls[i]
		}
	}
	if ctl != nil {
		card.Controller, card.Kind = ctl.Name, ctl.Kind
		for i := 0; i <= frame && i < len(fr); i++ {
			for _, st := range ctl.Steps {
				if opdShort(st.Func) == opdShort(fr[i].fn()) {
					card.Here = st.ID
				}
			}
		}
	} else {
		card.Controller = name
	}
	if tr != nil {
		if p := tr.LastOf(stop.Goroutine); p != nil {
			card.ID, card.Why, card.Start, card.Steps = p.ID, p.Why, p.Start, p.Steps
			card.Kind = orDefault(card.Kind, p.Kind)
			card.N, _ = strconv.Atoi(p.ID[strings.LastIndexByte(p.ID, '-')+1:]) // the tracer counts them
			if obj == "" && p.DurMs < 0 {                                       // read when the pass began, and not from the stack of a panic
				obj, card.Object = p.Object, p.Object
			}
		}
	}
	if card.Start == 0 && w != nil {
		card.Why = w.Why(card.Controller, obj, time.Now().UnixMilli())
	}
	if len(card.Why.Candidates) > 3 {
		card.Why.Candidates = card.Why.Candidates[:3]
	}
	if ns, n, ok := strings.Cut(obj, "/"); ok && card.Kind != "" {
		lctx, cancel := context.WithTimeout(ctx, time.Second)
		if d, err := s.live(lctx, opdObjRef{Kind: card.Kind, NS: ns, Name: n}); err == nil {
			meta, _ := d["metadata"].(map[string]any)
			st, _ := d["status"].(map[string]any)
			card.Generation = opdJSONInt(meta["generation"])
			card.Observed = opdJSONInt(st["observedGeneration"])
			for _, k := range []string{"state", "status", "phase"} {
				if v, ok := st[k].(string); ok && card.State == "" {
					card.State = v
				}
			}
		}
		cancel()
	}
	return card
}

func opdJSONInt(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

// ---------------------------------------------------------------- snapshots

func (s *opdSession) snapshot(ctx context.Context, by, why string) (*opdSnapshot, error) {
	s.mu.Lock()
	t, attached, w := s.tgt, s.cli != nil, s.watcher
	var prev *opdSnapshot
	if len(s.snaps) > 0 {
		prev = s.snaps[len(s.snaps)-1]
	}
	s.mu.Unlock()
	if !attached {
		// Taken from Watch: attach for the moment it takes, and leave again.
		if err := s.attach(ctx, by); err != nil {
			return nil, err
		}
		defer func() {
			s.mu.Lock()
			wanted := s.level != "watch" // somebody went on to Trace or Step meanwhile
			s.mu.Unlock()
			if wanted {
				return
			}
			s.detach("the snapshot is taken", by)
			s.mu.Lock()
			s.status = opdWatching
			s.mu.Unlock()
			s.publish()
		}()
	}
	in := &opdSnapIn{Prev: prev, Target: t, Stacks: map[int64][]dlvStackframe{},
		Source: func(p string) (string, bool) { return opdRel(t.BuildDir, p) },
		Pod: func(ip string) (string, string) {
			if w == nil {
				return "", ""
			}
			return w.PodByIP(ip)
		}}
	var read any
	err := s.with(ctx, func(ctx context.Context, c *dlvClient) error {
		in.At = time.Now()
		gs, _, err := c.goroutines(ctx, 0, 0)
		if err != nil {
			return err
		}
		in.Goroutines = gs
		for _, g := range gs {
			if fr, err := c.stacktrace(ctx, g.ID, 50, nil); err == nil {
				in.Stacks[g.ID] = fr
			}
		}
		in.Eval = func(g int64, frame int, expr string) (dlvVariable, error) {
			return c.eval(ctx, dlvScope{GoroutineID: g, Frame: frame}, expr, dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 2, MaxStringLen: 300, MaxArrayValues: 64, MaxStructFields: -1})
		}
		read = opdSnapRead(in)
		in.Paused = time.Since(in.At)
		s.mu.Lock()
		in.Halts = slices.Clone(s.halts)
		if s.stop != nil {
			in.Halts = append(in.Halts, opdSpan{s.stop.At, in.At.UnixMilli()})
		}
		s.mu.Unlock()
		return nil
	})
	if err != nil {
		return nil, err
	}
	in.Eval = nil
	sn := opdSnapBuild(in, read)
	s.lastWords(sn, w)
	if sn.ID == "" {
		sn.ID = fmt.Sprintf("s%d", in.At.UnixMilli())
	}
	sn.At, sn.PausedUS, sn.By, sn.Why = in.At.UnixMilli(), in.Paused.Microseconds(), by, why
	s.mu.Lock()
	s.snaps = append(s.snaps, sn)
	if len(s.snaps) > 30 {
		s.snaps = slices.Delete(s.snaps, 0, 1)
	}
	s.mu.Unlock()
	go s.a.opdKeepSnapshot(s.src, sn, false)
	s.logf("info", by, "snapshot of %d goroutines, the operator paused for %.0f ms", sn.Total, float64(sn.PausedUS)/1000)
	s.push(map[string]any{"type": "snapshot", "id": sn.ID, "verdict": sn.Verdict, "why": why})
	return sn, nil
}

var opdPodName = regexp.MustCompile(`^[a-z0-9][a-z0-9.\-]*$`)

// lastWords adds what the operator itself last said in the pass its worker is in: a worker that
// polls ("waits on a timer, then looks again") says in its log what it looks at.
func (s *opdSession) lastWords(sn *opdSnapshot, w *opdWatcher) {
	if w == nil || sn.Tone != "danger" && sn.Tone != "warn" {
		return
	}
	for _, g := range sn.Groups {
		for _, r := range g.Rows {
			if r.Purpose != "worker" || r.Object == "" || r.PassMs <= 0 {
				continue
			}
			now := time.Now().UnixMilli()
			from := now - r.PassMs
			if r.PassStart > 0 {
				from = r.PassStart
			}
			lines := w.LogBetween(from, now, "", r.Object)
			if len(lines) == 0 {
				continue
			}
			l := lines[len(lines)-1]
			say := l.Msg
			var kv []string
			for _, x := range l.KV {
				if len(kv) < 4 && len(x.Value) < 80 {
					kv = append(kv, x.Name+" "+x.Value)
				}
			}
			if len(kv) > 0 {
				say += " (" + strings.Join(kv, ", ") + ")"
			}
			sn.Verdict += fmt.Sprintf(" The operator's last log line of this pass, %s before: %s.", opdSnapSpan(max(0, now-l.At)), strings.TrimSuffix(k8sMaskText(say), "."))
			// A pass that polls looks at the pod its log names.
			for _, x := range l.KV {
				if x.Name != "pod" || r.Wait.Pod != "" || !opdPodName.MatchString(x.Value) {
					continue
				}
				ns, _, _ := strings.Cut(r.Object, "/")
				pod, _, _ := strings.Cut(x.Value, ".") // some lines give its host name
				sn.Next = append([]opdNext{{ID: "states", Label: "Open the pod in States", Text: "The pod the log names: its containers, probes and events", Arg: ns + "/" + pod}}, sn.Next...)
			}
			return
		}
	}
}

// maybeAutoSnap takes a snapshot of a pass that runs longer than the threshold. Off by default, once per pass.
func (s *opdSession) maybeAutoSnap(p *opdPass) {
	s.mu.Lock()
	sec, attached := s.autoSnap, s.cli != nil
	s.mu.Unlock()
	if sec <= 0 || !attached || p.DurMs >= 0 {
		return
	}
	id := p.ID
	wait := time.Until(time.UnixMilli(p.Start).Add(time.Duration(sec) * time.Second))
	time.AfterFunc(max(wait, 0), func() {
		s.mu.Lock()
		tr, done, stopped := s.tracer, s.autoSnapped[id], s.stop != nil
		s.mu.Unlock()
		if done || stopped || tr == nil {
			return
		}
		if q := tr.Get(id); q == nil || q.DurMs >= 0 {
			return
		}
		s.autoSnapNow(id, time.UnixMilli(p.Start), fmt.Sprintf("the pass over %s ran longer than %d s", p.Object, sec))
	})
}

func (s *opdSession) autoSnapQueues() {
	s.mu.Lock()
	sec, w, stopped, t := s.autoSnap, s.watcher, s.stop != nil, s.tgt
	s.mu.Unlock()
	if sec <= 0 || w == nil || stopped || t.Status != "listening" {
		return
	}
	for _, q := range w.Queues() {
		if q.WaitingSec > float64(sec) {
			key := fmt.Sprintf("q:%s:%d", q.Controller, (time.Now().Unix()-int64(q.WaitingSec))/5)
			go s.autoSnapNow(key, time.Now().Add(-time.Duration(q.WaitingSec*float64(time.Second))), fmt.Sprintf("a pass of %s runs for %.0f s", q.Controller, q.WaitingSec))
			return
		}
	}
}

// autoSnapNow takes one for a pass that began at since. The tracer and the metrics both notice a long
// pass, and one snapshot shows every goroutine: a second for the same time would say the same.
func (s *opdSession) autoSnapNow(key string, since time.Time, why string) {
	s.mu.Lock()
	if s.autoSnapped[key] || len(s.autoSnapped) > 500 || s.autoSnapAt.After(since) {
		s.mu.Unlock()
		return
	}
	s.autoSnapped[key], s.autoSnapAt = true, time.Now()
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := s.snapshot(ctx, "", why); err != nil {
		s.logf("warn", "", "the automatic snapshot failed: %v", err)
	}
}

func (s *opdSession) snapshots() []*opdSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.snaps)
}

// find searches a frame's values by name or content, below what is open too. The receiver is left
// out: behind it are the operator's client and its caches, tens of megabytes of somebody else's.
func (s *opdSession) find(ctx context.Context, frame int, q string) ([]opdFound, error) {
	fv, err := s.values(ctx, frame)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	deep := s.deep[frame]
	s.mu.Unlock()
	if deep == nil {
		stop, err := s.current()
		if err != nil {
			return nil, err
		}
		var names []string
		for i, v := range append(append([]opdValue{}, fv.args...), fv.locals...) {
			if i == 0 && len(stop.Frames) > frame && strings.Contains(stop.Frames[frame].Name, ".(*") || v.Expr == "" || strings.HasPrefix(strings.TrimLeft(v.Type, "*"), "context.") {
				continue
			}
			names = append(names, v.Expr)
		}
		var vs []dlvVariable
		err = s.atStop(ctx, func(ctx context.Context, c *dlvClient) error {
			for _, n := range names {
				if v, err := c.eval(ctx, dlvScope{GoroutineID: stop.Goroutine, Frame: frame}, n, opdLoadDeep); err == nil {
					v.Name = n
					vs = append(vs, v)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		o := s.readOpts()
		o.Depth = 14
		deep = opdReadAll(vs, o)
		s.mu.Lock()
		if s.stop == stop {
			s.deep[frame] = deep
		}
		s.mu.Unlock()
	}
	return slices.DeleteFunc(opdValueSearch(deep, q), func(f opdFound) bool { return strings.Contains(f.Path, ".ManagedFields") }), nil
}
