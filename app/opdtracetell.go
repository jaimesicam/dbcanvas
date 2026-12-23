package main

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
)

// opdtracetell.go: what the hits of a pass mean: why it ran, what each write changed, and the pass
// in words. All of it runs after the operator does again.

// ---------------------------------------------------------------- why a pass ran

// why notes what puts an object in a queue. An event handler and the queue run on one goroutine, one
// inside the other, so what was put in the queue is known to come from that event.
func (t *opdPassTracer) why(h opdHit, pt opdTracePoint) {
	s := t.gs[h.G]
	if s == nil {
		s = &opdTG{}
		t.gs[h.G] = s
	}
	wrapper := h.Thread.Function != nil && strings.Contains(h.Thread.Function.Name, "[") && !strings.Contains(h.Thread.Function.Name, "[go.shape")
	if wrapper && pt.Kind != "event" {
		return // the shape's own function follows
	}
	args := t.args(h)
	if pt.Kind == "event" {
		// The wrapper knows the type of an object that is not behind an interface; the function it calls
		// only knows its shape, so what the wrapper said stays when the second hit says nothing.
		x := func(field string) string {
			for _, e := range h.Marker.Exprs {
				if strings.HasSuffix(e, field) {
					return opdTraceExpr(h, e)
				}
			}
			return ""
		}
		n := func(field string) (v int64) { fmt.Sscan(x(field), &v); return v }
		r := opdTReason{at: h.At, kind: "change", verb: pt.Verb}
		obj := "Object"
		if pt.Verb == "changed" {
			obj = "ObjectNew"
		}
		for i := range args {
			if f := opdFieldOf(&args[i], obj); f != nil {
				r.ref = opdTraceTypeRef(f)
				if opdStr(&args[i], "IsInInitialList") == "true" {
					r.kind = "start"
				}
			}
		}
		at := obj + ".ObjectMeta."
		r.ref.NS, r.ref.Name, r.uid, r.ref.RV, r.gen = x(at+"Namespace"), x(at+"Name"), x(at+"UID"), x(at+"ResourceVersion"), n(at+"Generation")
		r.oldRV, r.oldGen = x("ObjectOld.ObjectMeta.ResourceVersion"), n("ObjectOld.ObjectMeta.Generation")
		if r.ref.RV != "" && r.ref.RV == r.oldRV {
			r.kind = "resync"
		}
		if s.event != nil && h.At.Sub(s.event.at) < 100*time.Millisecond && (r.ref.Name == "" || r.ref.Kind == "") {
			return
		}
		s.event = &r
		return
	}
	// The queue. Which controller it belongs to is learned from the workers, which add to their own.
	queue := ""
	for i := range args {
		if a := &args[i]; a.Kind == dkPtr && a.Flags&16 == 0 {
			queue = a.Value
			break
		}
	}
	if pt.Kind == "next" { // a worker asks for its next object: this is its controller's queue
		s.queue = queue
		if s.done != nil {
			t.queues[queue] = s.done.p.Controller
		}
		return
	}
	r := opdTReason{at: h.At, kind: "other"}
	if o := opdTraceArg(args, "o"); o != nil {
		if v := opdFieldOf(o, "After"); v != nil {
			r.after = time.Duration(opdInt(v))
		}
		r.rateLtd = opdStr(o, "RateLimited") == "true"
	}
	switch {
	case s.done != nil: // a worker, right after its pass
		p := s.done.p
		t.queues[queue] = p.Controller
		r.kind = "requeue"
		if p.Err != "" {
			r.kind, r.err = "retry", p.Err
		}
	case s.event != nil:
		e := *s.event
		e.at, e.after = r.at, r.after
		r = e
	case h.Stack != nil: // a worker whose pass began before the markers were there?
		if fr, err := h.Stack(6); err == nil && slices.ContainsFunc(fr, func(f dlvStackframe) bool { return strings.HasSuffix(f.fn(), ").reconcileHandler") }) {
			if r.kind = "requeue"; r.rateLtd {
				r.kind = "retry"
			}
		}
	}
	name := "items"
	if opdTraceArg(args, name) == nil {
		if name = "item"; opdTraceArg(args, name) == nil {
			return // asking for a name that is not there costs 100 ms
		}
	}
	v, err := t.eval(h, name, dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 3, MaxStringLen: 300, MaxArrayValues: 32, MaxStructFields: 8})
	if err != nil {
		return
	}
	items := []dlvVariable{v}
	if v.Kind == dkSlice {
		items = v.Children
	}
	for i := range items {
		if ns, n := opdTraceNS(&items[i]); n != "" {
			k := opdTKey{queue, opdNSName(ns, n)}
			if l := t.pending[k]; len(l) >= 12 {
				t.pending[k] = l[1:]
			}
			t.pending[k] = append(t.pending[k], r)
		}
	}
	if len(t.pending) > 2000 { // objects of a queue nobody watches
		clear(t.pending)
	}
}

// takeReasons moves what was waiting for this object into its pass.
func (t *opdPassTracer) takeReasons(p *opdTPass, queue string) {
	if queue != "" {
		t.queues[queue] = p.p.Controller
	}
	for k, l := range t.pending {
		if k.object != p.p.Object {
			continue
		}
		if queue != "" && k.queue != queue {
			continue
		}
		if c := t.queues[k.queue]; c != "" && c != p.p.Controller {
			continue
		} else if c == "" && len(t.deps.Controllers) > 1 && !t.fits(k.queue, l, p) {
			continue
		}
		p.reasons = append(p.reasons, l...)
		delete(t.pending, k)
	}
	sort.SliceStable(p.reasons, func(i, j int) bool { return p.reasons[i].at.Before(p.reasons[j].at) })
}

// fits: a queue whose owner is not known yet can only be this controller's when no other controller
// has the same kind of object, or one of its events is about the very object.
func (t *opdPassTracer) fits(queue string, l []opdTReason, p *opdTPass) bool {
	for _, r := range l {
		if r.ref.Kind == p.p.Kind && opdNSName(r.ref.NS, r.ref.Name) == p.p.Object {
			return true
		}
		for _, c := range t.deps.Controllers {
			if c.Name != p.p.Controller && r.ref.Kind == c.Kind {
				return false // the object of another controller
			}
		}
	}
	return true
}

func (r opdTReason) text(own map[string]opdTWrote) string {
	what := strings.TrimSpace(orDefault(r.ref.Kind, "An object") + " " + r.ref.Name)
	switch r.kind {
	case "start":
		return "The operator started: it looks at every " + orDefault(r.ref.Kind, "object") + " once"
	case "resync":
		return "Resync: " + what + " is looked at again, nothing changed"
	case "requeue":
		if r.after > 0 {
			return "The pass before asked to run again after " + opdTraceDur(r.after)
		}
		return "The pass before asked to run again"
	case "retry":
		return "Retry: the pass before returned an error"
	case "other":
		return "Put in the queue by the operator's own code, not by a change"
	}
	if r.verb != "changed" {
		return what + " " + r.verb
	}
	how := ""
	switch {
	case r.gen > 0 && r.gen != r.oldGen:
		how = fmt.Sprintf(" (its spec: generation %d to %d)", r.oldGen, r.gen)
	case r.gen > 0:
		how = " (its status or metadata, not its spec)"
	}
	if _, mine := own[r.ref.RV]; mine {
		return what + " changed by the operator's own write" + how
	}
	return what + " changed" + how
}

// whyText puts the reasons in words: what changed first, a timer only when nothing did.
func (t *opdPassTracer) whyText(p *opdTPass) opdWhy {
	rank := func(r opdTReason) int {
		switch r.kind {
		case "change":
			if _, mine := t.wrote[r.ref.RV]; mine {
				return 2
			}
			if r.verb == "changed" && r.gen > 0 && r.gen == r.oldGen {
				return 1
			}
			return 0
		case "retry":
			return 3
		case "requeue":
			return 4
		case "start":
			return 5
		case "resync":
			return 6
		}
		return 7
	}
	best := -1
	for i, r := range p.reasons {
		if best < 0 || rank(r) < rank(p.reasons[best]) {
			best = i
		}
	}
	if best < 0 {
		return opdWhy{Text: "Not known: it was put in the queue before the markers were there", How: "inferred", Kind: "unknown"}
	}
	r := p.reasons[best]
	w := opdWhy{Text: r.text(t.wrote), How: "traced", Kind: r.kind, UID: r.uid}
	if r.kind == "other" {
		w.Kind = "unknown"
	}
	for i, o := range p.reasons {
		if s := o.text(t.wrote); i != best && s != w.Text && !slices.Contains(w.Candidates, s) {
			w.Candidates = append(w.Candidates, s)
		}
	}
	return w
}

// ---------------------------------------------------------------- what a write changed

// opdTraceStrip leaves what a client can set: not what the API server writes itself.
func opdTraceStrip(doc map[string]any, status bool) map[string]any {
	if doc == nil {
		return nil
	}
	out := map[string]any{}
	for k, v := range doc {
		switch k {
		case "status":
			if !status {
				continue
			}
		case "apiVersion", "kind", "metadata":
		default:
			if status {
				continue
			}
		}
		out[k] = v
	}
	if m, ok := out["metadata"].(map[string]any); ok {
		c := map[string]any{}
		for k, v := range m {
			switch k {
			case "managedFields", "resourceVersion", "uid", "creationTimestamp", "generation", "selfLink":
				continue
			}
			if status && k != "name" && k != "namespace" {
				continue
			}
			c[k] = v
		}
		out["metadata"] = c
	}
	return out
}

func opdTraceDocRV(doc map[string]any) string {
	m, _ := doc["metadata"].(map[string]any)
	s, _ := m["resourceVersion"].(string)
	return s
}

// opdTraceAsked is the object as the write asks for it. What a client sends is seldom the whole
// object: fields the API server fills in are missing, amounts are written another way. So where the
// server has the same before and after, the write asked for nothing there; after is nil when that is
// not known, and then a missing field is taken to be left alone. partial: the write names only the
// fields it wants (a patch).
func opdTraceAsked(sent, before, after any, known, partial bool) any {
	if known && before != nil && reflect.DeepEqual(before, after) {
		return before
	}
	switch s := sent.(type) {
	case map[string]any:
		b, _ := before.(map[string]any)
		if b == nil {
			return sent
		}
		a, _ := after.(map[string]any)
		out := map[string]any{}
		for k, v := range b {
			if _, has := s[k]; has {
				continue
			}
			av, still := a[k]
			switch {
			case partial, !known, still && reflect.DeepEqual(v, av):
				out[k] = v
			case still: // the server changed it by itself
				out[k] = v
			}
		}
		for k, v := range s {
			if v == nil && partial {
				if bv, had := b[k]; had && known && reflect.DeepEqual(bv, a[k]) {
					out[k] = bv // taken away, and filled in again by the server
				}
				continue // null in a patch takes the field away
			}
			if v == nil {
				if _, had := b[k]; !had {
					continue
				}
			}
			out[k] = opdTraceAsked(v, b[k], a[k], known, partial)
		}
		return out
	case []any:
		b, _ := before.([]any)
		if b == nil {
			return sent
		}
		a, _ := after.([]any)
		key := opdTraceListKey(s, b)
		if key == "" {
			if len(s) != len(b) {
				return sent
			}
			out := make([]any, len(s))
			for i := range s {
				var av any
				if i < len(a) {
					av = a[i]
				}
				out[i] = opdTraceAsked(s[i], b[i], av, known && i < len(a), partial)
			}
			return out
		}
		find := func(l []any, v any) any {
			for _, x := range l {
				if m, ok := x.(map[string]any); ok && reflect.DeepEqual(m[key], v) {
					return m
				}
			}
			return nil
		}
		var out []any
		for _, x := range b { // the order of the cluster, so that a diff shows changes and not moves
			id := x.(map[string]any)[key]
			if m := find(s, id); m != nil {
				av := find(a, id)
				out = append(out, opdTraceAsked(m, x, av, known && av != nil, partial))
			} else if partial || !known || find(a, id) != nil {
				out = append(out, x)
			}
		}
		for _, x := range s {
			if find(b, x.(map[string]any)[key]) == nil {
				out = append(out, x)
			}
		}
		return out
	}
	return sent
}

// opdTraceListKey is the field that tells the elements of a list apart, "" when there is none.
func opdTraceListKey(lists ...[]any) string {
next:
	for _, k := range []string{"name", "mountPath", "containerPort", "port", "uid", "type", "key", "topologyKey"} {
		n := 0
		for _, l := range lists {
			seen := map[string]bool{}
			for _, x := range l {
				m, ok := x.(map[string]any)
				if !ok {
					return ""
				}
				v, ok := m[k]
				if id := fmt.Sprint(v); !ok || seen[id] {
					continue next
				} else {
					seen[id] = true
				}
				n++
			}
		}
		if n > 0 {
			return k
		}
	}
	return ""
}

// opdTraceMergePatch is the JSON merge patch that leads from one object to the other: what
// client.MergeFrom sends.
func opdTraceMergePatch(from, to any) any {
	a, ok1 := from.(map[string]any)
	b, ok2 := to.(map[string]any)
	if !ok1 || !ok2 {
		return to
	}
	out := map[string]any{}
	for k, v := range b {
		w, had := a[k]
		if had && reflect.DeepEqual(v, w) {
			continue
		}
		if _, m := v.(map[string]any); m && had {
			out[k] = opdTraceMergePatch(w, v)
		} else {
			out[k] = v
		}
	}
	for k := range a {
		if _, has := b[k]; !has {
			out[k] = nil
		}
	}
	return out
}

// opdTracePlain makes a patch comparable and keeps its nulls, which take fields away.
func opdTracePlain(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = opdTracePlain(x)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = opdTracePlain(x)
		}
		return out
	case nil:
		return nil
	}
	return opdPlain(v)
}

func opdTraceAsMap(v any) map[string]any {
	m, _ := opdPlainDoc(v).(map[string]any)
	return m
}

// settle turns one write into YAML, a diff and a verdict.
func (t *opdPassTracer) settle(p *opdTPass, w *opdTWrite) {
	tags := t.deps.Sources
	before := opdTraceAsMap(w.live)
	var sent map[string]any
	partial, patchOnly := w.how != "full", false
	switch {
	case w.data != "":
		switch d := opdTraceJSON(w.data).(type) {
		case map[string]any:
			sent = d
			patchOnly = w.how == "merge"
		case []any: // a JSON patch is a list of operations
			sent = map[string]any{"operations": d}
			patchOnly = true
		}
		if sent != nil && w.ref.Kind == "Secret" {
			for _, k := range []string{"data", "stringData"} {
				if m, ok := sent[k].(map[string]any); ok {
					for n := range m {
						m[n] = k8sMasked
					}
				}
			}
		}
		sent, _ = opdTracePlain(opdMaskDoc(sent)).(map[string]any)
	case w.how == "merge" && w.from != nil && w.obj != nil:
		from, to := opdTraceAsMap(opdDoc(*w.from, tags)), opdTraceAsMap(opdDoc(*w.obj, tags))
		sent, _ = opdTraceMergePatch(opdTraceStrip(from, w.status), opdTraceStrip(to, w.status)).(map[string]any)
		patchOnly = true
	case w.obj != nil:
		sent = opdTraceAsMap(opdDoc(*w.obj, tags))
	}
	gone := w.err == "" && w.verb == "Delete"
	rv0 := opdTraceDocRV(w.live)
	noop := w.err == "" && w.afterRV != "" && (w.afterRV == w.ref.RV || w.afterRV == rv0)
	// The object as the server has it now says which differences the server saw. The copy DBCanvas
	// reads may lag a moment behind the write.
	var after map[string]any
	if w.err == "" && !noop && !gone && before != nil && w.afterRV != "" && t.deps.Live != nil {
		for end := time.Now().Add(opdTraceAfterMax); time.Now().Before(end); time.Sleep(120 * time.Millisecond) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			d, err := t.deps.Live(ctx, opdObjRef{APIVersion: w.ref.APIVersion, Kind: w.ref.Kind, NS: w.ref.NS, Name: w.ref.Name})
			cancel()
			if err != nil {
				break
			}
			if a, b := opdVersionNumber(opdTraceDocRV(d)), opdVersionNumber(w.afterRV); a >= b && b > 0 || opdTraceDocRV(d) == w.afterRV {
				after = opdTraceAsMap(d)
				break
			}
		}
	}
	sb := opdTraceStrip(before, w.status)
	// What was not read of the object would look like something it took away. The object as it was
	// after the write is the truth instead, when it is known.
	partly := ""
	if w.partial && !gone && !noop {
		if sent, partial, patchOnly = nil, false, false; after != nil {
			sent, partly = after, "Reading what was sent took too long. This is what the cluster had after the write."
		} else {
			partly = "Reading what was sent took too long, so it is not shown."
		}
	}
	var ss, asked map[string]any
	if patchOnly {
		ss = sent
		if sb != nil && w.data == "" || w.how == "merge" {
			asked, _ = opdTraceAsked(opdTraceStrip(sent, w.status), sb, opdTraceStripOr(after, w.status), after != nil, true).(map[string]any)
		} else if after != nil { // JSON patch operations: what came of them
			asked = opdTraceStrip(after, w.status)
		}
	} else if sent != nil {
		ss = opdTraceStrip(sent, w.status)
		asked, _ = opdTraceAsked(ss, sb, opdTraceStripOr(after, w.status), after != nil, partial).(map[string]any)
	}
	var diff []opdDiffLine
	var changes []opdTraceChange
	switch {
	case gone, noop:
	case sb != nil && asked != nil:
		diff = opdDocDiff(sb, asked)
		changes = opdTraceChanges(sb, asked)
		if len(changes) == 0 && after != nil && reflect.DeepEqual(sb, opdTraceStrip(after, w.status)) {
			noop = true // a new version, and all that differs is the record of who wrote which field
		}
	case w.verb == "Create" && ss != nil:
		diff = opdDiffText("", opdYAMLOf(ss))
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	c := &p.p.Calls[w.i]
	c.Noop, c.Diff = noop, diff
	if sb != nil {
		c.Before = opdYAMLOf(sb)
	}
	if ss != nil {
		c.Sent = opdYAMLOf(ss)
	}
	c.Text = orDefault(c.Text, partly)
	c.Kubectl = opdTraceKubectl(c, w)
	w.changes, w.rev = changes, opdTraceRevision(before, after)
	p.size += len(c.Before) + len(c.Sent)
	for _, l := range c.Diff {
		p.size += len(l.Text) + 24
	}
	w.obj, w.from, w.live, w.data = nil, nil, nil, ""
}

func opdTraceStripOr(doc map[string]any, status bool) any {
	if doc == nil {
		return nil
	}
	return opdTraceStrip(doc, status)
}

func opdTraceRevision(before, after map[string]any) string {
	get := func(d map[string]any) string {
		s, _ := d["status"].(map[string]any)
		r, _ := s["updateRevision"].(string)
		return r
	}
	if r := get(after); r != "" && r != get(before) {
		return r
	}
	return ""
}

func opdTraceKubectl(c *opdCall, w *opdTWrite) string {
	kind, ns, sub := opdTraceKubeKind(w.ref), opdTraceKubeNS(c.NS), ""
	if w.status {
		sub = " --subresource=status"
	}
	note := ""
	if strings.Contains(c.Sent, k8sMasked) {
		note = "# the hidden values have to be filled in\n"
	}
	in := func(cmd string) string { return note + cmd + " -f - <<'EOF'\n" + c.Sent + "EOF" }
	switch {
	case w.verb == "Delete":
		return "kubectl delete " + kind + " " + c.Name + ns
	case c.Sent == "":
		return ""
	case w.verb == "Create":
		return in("kubectl create")
	case w.how == "full":
		return in("kubectl replace" + sub)
	case w.how == "apply":
		return in("kubectl apply --server-side --field-manager=by-hand" + sub)
	case w.how == "json":
		return note + "# a JSON patch: the operations are the ones above\nkubectl patch " + kind + " " + c.Name + ns + sub + " --type json --patch-file ops.yaml"
	}
	return note + "kubectl patch " + kind + " " + c.Name + ns + sub + " --type merge --patch-file /dev/stdin <<'EOF'\n" + c.Sent + "EOF"
}

// opdTraceChange is one field a write changed.
type opdTraceChange struct{ Path, A, B string }

func opdTraceChanges(a, b any) (out []opdTraceChange) {
	var walk func(path string, a, b any)
	text := func(v any) string {
		switch x := v.(type) {
		case nil:
			return ""
		case map[string]any, []any:
			return strings.TrimSpace(opdYAMLOf(x))
		}
		return fmt.Sprint(v)
	}
	walk = func(path string, a, b any) {
		if len(out) >= 60 || reflect.DeepEqual(a, b) {
			return
		}
		x, ok1 := a.(map[string]any)
		y, ok2 := b.(map[string]any)
		if ok1 && ok2 {
			keys := map[string]bool{}
			for k := range x {
				keys[k] = true
			}
			for k := range y {
				keys[k] = true
			}
			names := make([]string, 0, len(keys))
			for k := range keys {
				names = append(names, k)
			}
			sort.Strings(names)
			for _, k := range names {
				walk(strings.TrimPrefix(path+"."+k, "."), x[k], y[k])
			}
			return
		}
		l, ok1 := a.([]any)
		m, ok2 := b.([]any)
		if ok1 && ok2 && len(l) == len(m) {
			key := opdTraceListKey(l, m)
			for i := range l {
				at := fmt.Sprintf("%s[%d]", path, i)
				if key != "" {
					at = fmt.Sprintf("%s[%v]", path, m[i].(map[string]any)[key])
				}
				walk(at, l[i], m[i])
			}
			return
		}
		out = append(out, opdTraceChange{path, text(a), text(b)})
	}
	walk("", a, b)
	return out
}

// ---------------------------------------------------------------- the pass in words

// finish completes a pass that came to its end. The operator's log arrives a moment later than the
// return, so it is asked for after a pause, beside the worker.
func (t *opdPassTracer) finish(p *opdTPass, end time.Time) {
	go func() {
		w := t.deps.Watcher
		if w != nil {
			time.Sleep(time.Until(end.Add(700 * time.Millisecond)))
		}
		t.mu.Lock()
		from, ctl, obj, id := p.p.Start, p.p.Controller, p.p.Object, p.p.ReconcileID
		t.mu.Unlock()
		var log []opdLogLine
		if w != nil {
			for _, l := range w.LogBetween(from, end.UnixMilli()+50, ctl, obj) {
				if id == "" || l.ReconcileID == "" || l.ReconcileID == id {
					log = append(log, l)
				}
			}
			if len(log) > 500 {
				log = log[:500]
			}
		}
		t.mu.Lock()
		p.p.Log = log
		if !p.guess {
			p.p.Why = t.whyText(p) // by now it is known which changes were the operator's own
		}
		p.p.Writes = 0
		for i := range p.p.Calls {
			if opdTraceWrote(&p.p.Calls[i]) {
				p.p.Writes++
			}
		}
		opdTraceVerdict(p.p)
		if p.cut {
			p.p.Did, p.p.Returned = "Followed in part: the markers were changed. "+p.p.Did, ""
			if p.p.Writes == 0 {
				p.p.Did = "Followed in part: the markers were changed"
			}
		}
		p.p.Markers = len(p.marks)
		p.p.Chain = t.chain(p)
		p.p.Story = opdTraceStory(p.p, p.over, t.stepName)
		p.p.By = t.byHand(p.p)
		for _, c := range p.p.Calls {
			p.size += len(c.Text) + len(c.Err) + len(c.Kubectl) + 300
		}
		for _, l := range p.p.Log {
			p.size += 2*len(l.Raw) + 200
		}
		p.told = true
		t.boundLocked()
		t.mu.Unlock()
		t.tell(p)
	}()
}

func (t *opdPassTracer) stepName(id string) string {
	for _, s := range t.steps {
		if s.ID == id {
			return s.Name
		}
	}
	return opdTraceFuncName(id)
}

func opdTraceIsWrite(c *opdCall) bool {
	return c.Group == "api" && c.Verb != "Get" && c.Verb != "List"
}

// opdTraceWrote: the call changed something in the cluster.
func opdTraceWrote(c *opdCall) bool {
	return opdTraceIsWrite(c) && !c.Noop && c.Err == "" && c.DurUS >= 0
}

func opdTraceVerbWord(c *opdCall) string {
	switch c.Verb {
	case "Create":
		return "created"
	case "Delete":
		return "deleted"
	case "StatusUpdate", "StatusPatch":
		return "updated the status of"
	case "Patch":
		return "patched"
	}
	return "updated"
}

func opdTraceObject(c *opdCall) string {
	if c.Name == "" && c.Verb == "Delete" {
		return "every " + c.Kind + " that matches"
	}
	return strings.TrimSpace(c.Kind + " " + c.Name)
}

// opdTraceDone lists what the writes did, one entry per verb: "updated StatefulSet a and Service b".
func opdTraceDone(p *opdPass, most int) (out []string, status []string) {
	order := []string{}
	by := map[string][]string{}
	for i := range p.Calls {
		c := &p.Calls[i]
		if !opdTraceWrote(c) {
			continue
		}
		w := opdTraceVerbWord(c)
		o := opdTraceObject(c)
		if strings.HasPrefix(c.Verb, "Status") {
			if !slices.Contains(status, o) {
				status = append(status, o)
			}
			continue
		}
		if by[w] == nil {
			order = append(order, w)
		}
		if !slices.Contains(by[w], o) {
			by[w] = append(by[w], o)
		}
	}
	for _, w := range order {
		l := by[w]
		if n := len(l) - most; n > 0 {
			l = append(slices.Clone(l[:most]), fmt.Sprintf("%d more", n))
		}
		out = append(out, w+" "+opdTraceAnd(l))
	}
	return out, status
}

func opdUpper1(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func opdTraceVerdict(p *opdPass) {
	done, status := opdTraceDone(p, 2)
	switch {
	case p.Err != "":
		p.Did, p.Tone, p.Class = opdCut(p.Err, 300), "danger", "errors"
	case len(done) > 0:
		p.Did, p.Tone, p.Class = opdUpper1(strings.Join(done, ", ")), "ok", "changes"
		for i := range p.Calls {
			if c := &p.Calls[i]; opdTraceWrote(c) && c.Verb == "Delete" && c.Kind == "Pod" {
				p.Tone = "warn"
			}
		}
	case len(status) > 0:
		p.Did, p.Tone, p.Class = "Updated the status of "+opdTraceAnd(status), "ok", "changes"
	default:
		p.Did, p.Tone, p.Class = "No change", "quiet", "quiet"
	}
}

// opdTraceStory is the pass in one paragraph.
func opdTraceStory(p *opdPass, over int, stepName func(string) string) string {
	var s []string
	switch why := p.Why; why.Kind {
	case "", "unknown":
		s = append(s, "Why this pass ran is not known.")
	case "change", "forced":
		s = append(s, "This pass ran because of a change: "+strings.TrimSuffix(why.Text, ".")+".")
	default:
		s = append(s, strings.TrimSuffix(why.Text, ".")+".")
	}
	if p.Why.How == "inferred" && p.Why.Kind != "unknown" && p.Why.Kind != "" {
		s[0] = strings.TrimSuffix(s[0], ".") + " (inferred, not traced)."
	}
	done, status := opdTraceDone(p, 4)
	noop, failed := 0, []string{}
	fails := map[string]int{}
	verbs, looked := 0, 0
	for i := range p.Calls {
		c := &p.Calls[i]
		if opdTraceIsWrite(c) {
			verbs++
			if c.Noop {
				noop++
			}
		}
		if opdTraceLooked(c) {
			looked++
		} else if c.Err != "" && !strings.Contains(c.Err, "not found") && !strings.Contains(c.Err, "already exists") {
			fails[c.Group]++
		}
	}
	for i := range p.Calls { // the first failure of each sort, and how many there were
		c := &p.Calls[i]
		n := fails[c.Group]
		if n == 0 || c.Err == "" || opdTraceLooked(c) || strings.Contains(c.Err, "not found") || strings.Contains(c.Err, "already exists") {
			continue
		}
		fails[c.Group] = 0
		more := ""
		if n > 1 {
			more = fmt.Sprintf(" (and %d more like it)", n-1)
		}
		failed = append(failed, opdTraceCallName(c)+" failed: "+opdCut(c.Err, 160)+more)
	}
	if len(done) > 0 {
		s = append(s, "It "+opdTraceAnd(done)+".")
	}
	if len(p.Chain) > 1 {
		var hash []string
		for _, c := range p.Chain {
			if c.Call != "" && strings.Contains(c.Label, " → ") && len(hash) < 3 {
				hash = append(hash, c.Label)
			}
		}
		if len(hash) > 0 {
			s = append(s, "What it changed: "+strings.Join(hash, "; ")+".")
		}
	}
	var earlier []string
	for _, c := range p.Chain {
		if c.Call == "" && strings.Contains(c.Label, " → ") && len(earlier) < 2 {
			earlier = append(earlier, c.Label)
		}
	}
	if len(earlier) > 0 {
		s = append(s, "An earlier pass had changed the pod template: "+strings.Join(earlier, "; ")+".")
	}
	if len(status) > 0 {
		s = append(s, "It wrote the status of "+opdTraceAnd(status)+".")
	}
	switch {
	case noop > 0 && len(done)+len(status) == 0:
		s = append(s, opdTraceCount(noop, "write")+" sent what was there already, so nothing changed in the cluster.")
	case noop > 0:
		s = append(s, opdTraceCount(noop, "other write")+" changed nothing.")
	case verbs == 0:
		s = append(s, "It wrote nothing to the cluster.")
	}
	db, ex := map[string]int{}, 0
	var hosts []string
	for i := range p.Calls {
		switch c := &p.Calls[i]; c.Group {
		case "db":
			h := orDefault(c.Name, opdTraceHostWords(c.Host))
			if db[h]++; db[h] == 1 {
				hosts = append(hosts, h)
			}
		case "exec":
			ex++
		}
	}
	if len(hosts) > 0 {
		var l []string
		for _, h := range hosts[:min(3, len(hosts))] {
			l = append(l, h+" "+opdTraceTimes(db[h]))
		}
		if n := len(hosts) - 3; n > 0 {
			l = append(l, fmt.Sprintf("%d more", n))
		}
		s = append(s, "It asked "+opdTraceAnd(l)+".")
	}
	if ex > 0 {
		more := ""
		if looked > 0 {
			more = fmt.Sprintf(", %d of them to look for a file that is not there", looked)
		}
		s = append(s, "It ran "+opdTraceCount(ex, "command")+" in pods"+more+".")
	}
	s = append(s, opdTraceEnd(failed)...)
	if p.DurMs > 0 && !p.Stopped {
		best, sum := "", map[string]int64{}
		for _, st := range p.Steps {
			if st.Depth == 0 && st.DurUS > 0 {
				if sum[st.Step] += st.DurUS; best == "" || sum[st.Step] > sum[best] {
					best = st.Step
				}
			}
		}
		if share := float64(sum[best]) / 1000 / p.DurMs; best != "" && share >= 0.4 {
			s = append(s, fmt.Sprintf("Most of its %s went into %s (%s).", opdTraceMs(int64(p.DurMs*1000)), opdQuoteStep(stepName(best)), opdTraceMs(sum[best])))
		} else {
			s = append(s, "It took "+opdTraceMs(int64(p.DurMs*1000))+".")
		}
	}
	if p.Stopped {
		s = append(s, "A stop happened in it, so its times mean nothing.")
	}
	switch {
	case p.Err != "" && p.Returned == "":
		s = append(s, opdUpper1(p.Err)+".")
	case p.Err != "":
		s = append(s, "It returned an error and will be tried again: "+opdCut(strings.TrimSuffix(p.Err, "."), 300)+".")
	case p.Requeue == "now":
		s = append(s, "It asked to run again at once.")
	case p.Requeue != "":
		s = append(s, "It asked to run again "+p.Requeue+".")
	}
	if over > 0 {
		s = append(s, fmt.Sprintf("%d more calls were not recorded.", over))
	}
	return strings.Join(s, " ")
}

// opdTraceLooked: a command that only asks whether a file is there, and it is not.
func opdTraceLooked(c *opdCall) bool {
	return c.Group == "exec" && strings.HasSuffix(c.Err, "exit code 1") && (strings.HasPrefix(c.Text, "cat /") || strings.HasPrefix(c.Text, "test ") || strings.HasPrefix(c.Text, "ls /"))
}

func opdQuoteStep(s string) string { return "“" + s + "”" }

func opdTraceEnd(l []string) []string {
	out := make([]string, len(l))
	for i, x := range l {
		out[i] = opdUpper1(strings.TrimSuffix(x, ".")) + "."
	}
	return out
}

func opdTraceTimes(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}

func opdTraceCount(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// opdTraceHostWords names where a statement went. A MongoDB client that knows several members picks
// one by itself, so the first of its list is not the one that was asked.
func opdTraceHostWords(host string) string {
	l := strings.Split(host, ",")
	if host == "" {
		return "the database"
	}
	first := opdTraceHostOnly(l[0])
	if len(l) == 1 {
		return first
	}
	name, _, _ := strings.Cut(first, ".")
	if i := strings.LastIndexByte(name, '-'); i > 0 {
		name = name[:i]
	}
	return fmt.Sprintf("the %d members of %s", len(l), name)
}

func opdTraceCallName(c *opdCall) string {
	switch c.Group {
	case "api":
		return strings.TrimSpace(c.Verb + " " + c.Kind + " " + c.Name)
	case "db":
		return "the statement on " + orDefault(c.Name, opdTraceHostWords(c.Host))
	}
	return "the command in " + orDefault(c.Name, "a pod")
}

// ---------------------------------------------------------------- the chain

// chain links what made the pass run to what it did, by the values that changed on the way. When a
// pod is deleted for a template an earlier pass wrote, that pass's links come first.
func (t *opdPassTracer) chain(p *opdTPass) []opdChain {
	var out []opdChain
	why := p.p.Why
	if why.Kind == "change" || why.Kind == "forced" {
		out = append(out, opdChain{Label: why.Text, How: why.How, UID: why.UID, Value: strings.Join(append([]string{why.Text}, why.Candidates...), "\n")})
	}
	hash := false
	for _, w := range p.writes {
		for _, c := range w.changes {
			hash = hash || opdTraceIsHash(c.Path)
		}
	}
	if hash && !(len(out) > 0 && (strings.HasPrefix(why.Text, "ConfigMap") || strings.HasPrefix(why.Text, "Secret"))) {
		for _, c := range why.Candidates { // the queue folds changes: a second one may be the cause
			if strings.HasPrefix(c, "ConfigMap") || strings.HasPrefix(c, "Secret") {
				out = append(out, opdChain{Label: c, How: why.How, Value: c})
				break
			}
		}
	}
	if n := t.templateOf(p); n != nil {
		for _, l := range t.links(n) {
			l.Call = "" // it is in another pass
			l.Value += "\nin an earlier pass, " + opdTraceDur(time.Duration(p.p.Start-n.p.Start)*time.Millisecond) + " before this one"
			out = append(out, l)
		}
	}
	out = append(out, t.links(p)...)
	if len(out) == 1 && len(p.writes) == 0 {
		return nil // one link is not a chain
	}
	if len(out) > 14 {
		out = out[:14]
	}
	return out
}

func opdTraceIsHash(path string) bool {
	return strings.Contains(path, "annotations") && strings.Contains(strings.ToLower(path[strings.LastIndexAny(path, "./")+1:]), "hash")
}

// templateOf finds the earlier pass that changed the pod template of the pods this one deletes.
func (t *opdPassTracer) templateOf(p *opdTPass) *opdTPass {
	var pods []string
	for _, w := range p.writes {
		if len(w.changes) > 0 && opdTraceTemplate(w) {
			return nil
		}
		if w.verb == "Delete" && w.ref.Kind == "Pod" && w.err == "" {
			pods = append(pods, w.ref.Name)
		}
	}
	if len(pods) == 0 {
		return nil
	}
	for i := len(t.passes) - 1; i >= 0; i-- {
		q := t.passes[i]
		if q == p || !q.ended || q.p.Start > p.p.Start || q.p.Controller != p.p.Controller || q.p.Object != p.p.Object {
			continue
		}
		for _, w := range q.writes {
			if opdTraceTemplate(w) && slices.ContainsFunc(pods, func(n string) bool { return strings.HasPrefix(n, w.ref.Name+"-") }) {
				return q
			}
		}
	}
	return nil
}

func opdTraceTemplate(w *opdTWrite) bool {
	return w.err == "" && slices.ContainsFunc(w.changes, func(c opdTraceChange) bool { return strings.HasPrefix(c.Path, "spec.template") })
}

func (t *opdPassTracer) links(p *opdTPass) (out []opdChain) {
	for _, w := range p.writes {
		c := &p.p.Calls[w.i]
		if !opdTraceWrote(c) || strings.HasPrefix(c.Verb, "Status") && len(p.writes) > 1 && len(out) > 0 {
			continue
		}
		link := func(label, value, how string) {
			for i := range out {
				if out[i].Label == label { // the same annotation on the object and on its pods
					out[i].Value += "\n\n" + value
					return
				}
			}
			out = append(out, opdChain{Label: label, Value: value, How: how, Call: c.ID, File: c.File, Line: c.Line})
		}
		obj := opdTraceObject(c)
		switch w.verb {
		case "Delete":
			link(obj+" deleted", opdTraceObject(c)+" in namespace "+c.NS, "traced")
			continue
		case "Create":
			link(obj+" created", c.Sent[:min(len(c.Sent), 1500)], "traced")
			continue
		}
		shown, n := 0, 0
		// A whole configuration kept in an annotation says nothing by itself, and nothing at all beside
		// the field it is about.
		big := func(x opdTraceChange) bool { return len(x.A)+len(x.B) > 300 }
		small := slices.ContainsFunc(w.changes, func(x opdTraceChange) bool { return !big(x) && x.A+x.B != "" })
		for _, x := range w.changes {
			n++
			if small && big(x) {
				continue
			}
			if shown == 2 && !opdTraceIsHash(x.Path) || shown > 3 {
				continue
			}
			if strings.Contains(x.A+x.B, "\n") || x.A == "" && x.B == "" || strings.Contains(x.Path, "lastTransitionTime") || strings.Contains(x.Path, "conditions[") {
				continue
			}
			name := x.Path[strings.LastIndexByte(x.Path, '.')+1:]
			if i := strings.Index(x.Path, "annotations."); i >= 0 {
				name = x.Path[i+len("annotations."):]
				name = name[strings.LastIndexByte(name, '/')+1:]
			}
			if i := strings.Index(x.Path, "labels."); i >= 0 {
				name = x.Path[i+len("labels."):]
			}
			if at := strings.Split(x.Path, "."); w.status && len(at) > 2 && !strings.Contains(at[len(at)-2], "[") {
				name = at[len(at)-2] + " " + name // which member, which replica set
			}
			short := func(s string) string {
				if opdTraceIsHash(x.Path) {
					return orDefault(s[:min(len(s), 8)], "none")
				}
				return orDefault(opdCut(s, 40), "none")
			}
			label := fmt.Sprintf("%s: %s %s → %s", obj, name, short(x.A), short(x.B))
			if big(x) { // a whole configuration kept under the name of a hash
				label = fmt.Sprintf("%s: %s changed", obj, name)
			}
			link(label, x.Path+"\n"+orDefault(opdCut(x.A, 600), "(not there)")+"\n→ "+orDefault(opdCut(x.B, 600), "(taken away)"), "traced")
			shown++
		}
		if shown == 0 {
			label := obj + " updated"
			if n > 0 {
				label = fmt.Sprintf("%s: %s changed", obj, opdTraceCount(n, "field"))
			}
			var paths []string
			for _, x := range w.changes[:min(20, len(w.changes))] {
				paths = append(paths, x.Path)
			}
			link(label, strings.Join(paths, "\n"), "traced")
		}
		if w.rev != "" {
			link(obj+": revision "+w.rev[strings.LastIndexByte(w.rev, '-')+1:], "status.updateRevision "+w.rev, "read")
		}
	}
	return out
}

// ---------------------------------------------------------------- by hand

func (t *opdPassTracer) byHand(p *opdPass) (out []opdByHand) {
	var sh []string
	n := 0
	for i := range p.Calls {
		c := &p.Calls[i]
		if opdTraceWrote(c) && c.Kubectl != "" && n < 12 {
			sh = append(sh, "# "+opdUpper1(opdTraceVerbWord(c))+" "+opdTraceObject(c)+"\n"+c.Kubectl)
			n++
		}
	}
	if len(sh) > 0 {
		out = append(out, opdByHand{Label: "The writes of this pass, with kubectl", Lang: "sh", Text: strings.Join(sh, "\n\n") + "\n"})
	}
	return append(out, opdByHand{Label: "The same trace with nothing from DBCanvas", Lang: "dlv", Text: t.dlvScript(p)})
}

// dlvScript traces the same places with Delve alone. The returns of a function are where dlv's own
// trace command looks, so each place is one line.
func (t *opdPassTracer) dlvScript(p *opdPass) string {
	tg := t.deps.Target
	node := orDefault(tg.Cluster, "<node>")
	if tg.Cluster != "" {
		node = "k3d-" + tg.Cluster + "-server-0"
	}
	port := orZero(tg.NodePort, 30400)
	var b strings.Builder
	fmt.Fprintf(&b, "# dlv connect %s:%d   (from a machine that reaches the node; the operator runs on between the places)\nhalt\n", node, port)
	seen := map[string]bool{}
	i := 0
	put := func(fn string, exprs []string) {
		if fn == "" || seen[fn] {
			return
		}
		seen[fn] = true
		i++
		fmt.Fprintf(&b, "trace t%d %s\n", i, fn)
		for _, e := range exprs {
			fmt.Fprintf(&b, "on t%d print %s\n", i, e)
		}
	}
	for _, c := range t.deps.Controllers {
		if c.Name == p.Controller {
			put(c.Reconcile, nil)
		}
	}
	for _, s := range p.Steps {
		put(s.Func, nil)
	}
	used := map[string]bool{}
	for i := range p.Calls {
		used[p.Calls[i].Verb+p.Calls[i].Group] = true
	}
	for _, f := range t.order {
		pt := t.points[f]
		g := pt.Group
		if g == "reads" {
			g = "api"
		}
		if used[pt.Verb+g] {
			put(pt.Func, pt.Exprs)
		}
	}
	b.WriteString("continue\n# to leave: Ctrl+C and p, then: clearall, exit -c\n")
	return b.String()
}
