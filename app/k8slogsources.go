package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// k8slogsources.go: which logs there are to read from an object, the operator's among them, the
// code behind an operator's line, and the way to Log Summary.

type k8sLogOffer struct {
	Src       string `json:"src"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	NS        string `json:"ns"`
	UID       string `json:"uid"`
	Label     string `json:"label"`
	Node      string `json:"node,omitempty"`
	Main      bool   `json:"main"`
	Init      bool   `json:"init,omitempty"`
	State     string `json:"state,omitempty"`
	Restarts  int    `json:"restarts"`
	Previous  bool   `json:"previous"`
	Ready     bool   `json:"ready"`
	Gone      bool   `json:"gone,omitempty"`
	Bytes     int    `json:"bytes,omitempty"`
	Selected  bool   `json:"selected"`

	bad bool
}

type k8sLogGroup struct {
	ID       string        `json:"id"`
	Label    string        `json:"label"`
	Kind     string        `json:"kind"`
	UID      string        `json:"uid,omitempty"`
	NS       string        `json:"ns"`
	Operator bool          `json:"operator,omitempty"`
	Related  bool          `json:"related"`
	Sources  []k8sLogOffer `json:"sources"`

	cluster bool // its pods belong to a custom resource
}

type k8sLogOffers struct {
	UID         string        `json:"uid,omitempty"`
	Title       string        `json:"title,omitempty"`
	Capture     bool          `json:"capture"`
	Live        bool          `json:"live"`
	Note        string        `json:"note,omitempty"`
	Groups      []k8sLogGroup `json:"groups"`
	Preselected []string      `json:"preselected"`
	Events      bool          `json:"events"`
	Changes     bool          `json:"changes"`
}

// k8sLogMains are the containers a pod is there for, the more telling first.
var k8sLogMains = []string{"pxc", "mysql", "mongod", "mongos", "postgres", "database", "haproxy", "proxysql", "router",
	"orchestrator", "pgbouncer", "xtrabackup", "pgbackrest", "manager", "operator"}

// k8sPreselectMax is how many logs open at once without being asked for.
const k8sPreselectMax = 12

type k8sCont struct {
	Name string
	Init bool
}

func k8sPodContainers(pod *k3dRawItem) []k8sCont {
	sp := k8sPodSpecOf(pod)
	var out []k8sCont
	for _, c := range sp.Containers {
		out = append(out, k8sCont{c.Name, false})
	}
	for _, c := range sp.InitContainers {
		out = append(out, k8sCont{c.Name, true})
	}
	return out
}

// k8sLogMain is the container a pod is there for.
func k8sLogMain(pod *k3dRawItem) string {
	cs := k8sPodContainers(pod)
	have := map[string]bool{}
	for _, c := range cs {
		if !c.Init {
			have[c.Name] = true
		}
	}
	for _, n := range k8sLogMains {
		if have[n] {
			return n
		}
	}
	for _, c := range cs {
		if !c.Init && (strings.HasSuffix(c.Name, "-operator") || strings.Contains(pod.Metadata.Name, c.Name)) {
			return c.Name
		}
	}
	if len(cs) > 0 {
		return cs[0].Name
	}
	return ""
}

func k8sIsCustom(it *k3dRawItem) bool { return len(k8sManagedGroups[k8sGroupOf(it)]) > 0 }

// k8sKin is the relations the logs are chosen by.
type k8sKin struct {
	m         *k8sMoment
	owner     map[string]string   // object → its owner
	owned     map[string][]string // owner → what it owns
	toPods    map[string][]string // node, claim, Service, … → pods
	managedBy map[string]string   // custom resource → operator Deployment
	operators map[string]bool     // operator Deployments
}

func k8sKinOf(m *k8sMoment) *k8sKin {
	k := &k8sKin{m: m, owner: map[string]string{}, owned: map[string][]string{}, toPods: map[string][]string{}, managedBy: map[string]string{}, operators: map[string]bool{}}
	claims := map[string][]string{}
	for _, e := range m.graph() {
		switch e.Type {
		case edgeOwns:
			if k.owner[e.To] == "" {
				k.owner[e.To] = e.From
			}
			k.owned[e.From] = append(k.owned[e.From], e.To)
		case edgeMadeBy:
			k.owned[e.To] = append(k.owned[e.To], e.From)
		case edgeManages:
			k.managedBy[e.To], k.operators[e.From] = e.From, true
		case edgeRunsOn, edgeUses, edgeMounts:
			if it := m.item(e.From); it != nil && it.Kind == "Pod" {
				k.toPods[e.To] = append(k.toPods[e.To], e.From)
			} else if it != nil && it.Kind == "PersistentVolumeClaim" {
				claims[e.To] = append(claims[e.To], e.From)
			}
		case edgeSelects, edgeServes:
			k.toPods[e.From] = append(k.toPods[e.From], e.To)
		}
	}
	for vol, cs := range claims {
		for _, c := range cs {
			k.toPods[vol] = append(k.toPods[vol], k.toPods[c]...)
		}
	}
	return k
}

// podsUnder lists every pod an object owns, at any depth.
func (k *k8sKin) podsUnder(uid string, seen map[string]bool) []string {
	if seen[uid] {
		return nil
	}
	seen[uid] = true
	var out []string
	if it := k.m.item(uid); it != nil && it.Kind == "Pod" {
		out = append(out, uid)
	}
	for _, c := range k.owned[uid] {
		out = append(out, k.podsUnder(c, seen)...)
	}
	return out
}

// workload is the object whose pods go together: the topmost owner that is not a custom
// resource, or the custom resource when it owns the pod itself.
func (k *k8sKin) workload(pod string) string {
	top := pod
	for i := 0; i < 8; i++ {
		o := k.owner[top]
		it := k.m.item(o)
		if it == nil || (k8sIsCustom(it) && top != pod) {
			break
		}
		top = o
		if k8sIsCustom(it) {
			break
		}
	}
	return top
}

// root is the custom resource an object belongs to, or "".
func (k *k8sKin) root(uid string) string {
	last := ""
	for i := 0; i < 10 && uid != ""; i++ {
		if it := k.m.item(uid); it != nil && k8sIsCustom(it) {
			last = uid
		}
		uid = k.owner[uid]
	}
	return last
}

func (k *k8sKin) operatorOf(uid string) string {
	for i := 0; i < 10 && uid != ""; i++ {
		if d := k.managedBy[uid]; d != "" {
			return d
		}
		uid = k.owner[uid]
	}
	return ""
}

// LogSources lists what can be read, and what to open with for one object.
func (s *k8sSource) LogSources(ctx context.Context, uid string, at, seq int64) (*k8sLogOffers, error) {
	out := &k8sLogOffers{UID: uid, Capture: s.Files != nil, Live: s.target != nil, Groups: []k8sLogGroup{}, Preselected: []string{}, Events: true, Changes: s.hasTime()}
	if s.rec != nil {
		out.Note = "A recording keeps events and changes, not logs."
	}
	now, err := s.Moment(ctx, 0)
	if err != nil {
		return nil, err
	}
	m := now
	j := s.Journal()
	if j != nil && uid != "" {
		// A deleted object is looked up in the last moment that had it.
		if seq > 0 {
			for _, e := range j.between(0, 0) {
				if e.Seq == seq {
					at = e.T
				}
			}
		}
		if at > 0 {
			if t, err := s.Moment(ctx, at); err == nil && len(t.Items) > 0 {
				m = t
			}
		}
		if m.item(uid) == nil {
			es := j.between(0, at)
			for i := len(es) - 1; i >= 0; i-- {
				if es[i].UID == uid && es[i].Op == jDel {
					if t := j.moment(es[i].T - 1); t.item(uid) != nil {
						m = t
						break
					}
				}
			}
		}
	}
	k := k8sKinOf(m)
	operators := map[string]bool{}
	for d := range k.operators {
		for _, p := range k.podsUnder(d, map[string]bool{}) {
			operators[p] = true
		}
	}

	// The pods that belong to the object, and the ones that are it.
	related, own := map[string]bool{}, map[string]bool{}
	wantOp := map[string]bool{}
	var it *k3dRawItem
	if uid != "" {
		if it = m.item(uid); it == nil {
			return nil, errors.New("that object is not in the cluster at this moment, and the recording does not hold it")
		}
		out.Title = k8sObjName(it.Kind, it.Metadata.Name)
		mark := func(ps []string) {
			for _, p := range ps {
				related[p] = true
			}
		}
		switch {
		case it.Kind == "Pod":
			own[uid], related[uid] = true, true
			if w := k.workload(uid); !k8sIsSystemPod(it) {
				mark(k.podsUnder(w, map[string]bool{}))
			}
		case k.operators[uid]:
			mark(k.podsUnder(uid, map[string]bool{}))
		default:
			mark(k.podsUnder(uid, map[string]bool{}))
			for _, p := range k.toPods[uid] {
				if o := m.item(p); it.Kind != "Node" || !k8sIsSystemPod(o) {
					related[p] = true
				}
			}
			if len(related) == 0 {
				// A Secret, a claim or a job without pods of its own: its owner's.
				if o := k.owner[uid]; o != "" {
					mark(k.podsUnder(o, map[string]bool{}))
				}
			}
		}
		if d := k.operatorOf(uid); d != "" {
			wantOp[d] = true
		}
		for p := range related {
			if d := k.operatorOf(p); d != "" {
				wantOp[d] = true
			}
		}
	}

	groups := map[string]*k8sLogGroup{}
	for _, pod := range m.ofKind("Pod") {
		pid := k8sUID(pod)
		wid := k.workload(pid)
		w := m.item(wid)
		if w == nil {
			w, wid = pod, pid
		}
		g := groups[wid]
		if g == nil {
			g = &k8sLogGroup{ID: k8sRefKey(w.Kind, w.Metadata.Namespace, w.Metadata.Name), Label: w.Metadata.Name, Kind: w.Kind, UID: wid,
				NS: pod.Metadata.Namespace, Operator: operators[pid], cluster: k.root(pid) != ""}
			groups[wid] = g
		}
		g.Related = g.Related || related[pid]
		var offers []k8sLogOffer
		if s.Files != nil {
			offers = s.fileOffers(pod)
		} else {
			offers = k8sPodOffers(pod)
		}
		cur := now.find("Pod", pod.Metadata.Namespace, pod.Metadata.Name)
		o := m.object(pid)
		for _, f := range offers {
			f.Gone = cur == nil
			if o != nil {
				f.Node = o.Node
			}
			switch {
			case uid == "":
				f.Selected = f.Main && ((g.cluster && !k8sIsJobPod(pod)) || g.Operator)
			case own[pid]:
				f.Selected = f.Main || f.bad
			case related[pid]:
				f.Selected = f.Main && !(k8sIsJobPod(pod) && len(own) > 0)
			case g.Operator:
				f.Selected = f.Main && wantOp[wid]
			}
			g.Sources = append(g.Sources, f)
		}
	}
	for _, g := range groups {
		sort.SliceStable(g.Sources, func(i, j int) bool {
			a, b := g.Sources[i], g.Sources[j]
			if a.Pod != b.Pod {
				return a.Pod < b.Pod
			}
			return a.Main && !b.Main
		})
		if len(g.Sources) > 0 {
			out.Groups = append(out.Groups, *g)
		}
	}
	sort.Slice(out.Groups, func(i, j int) bool {
		a, b := &out.Groups[i], &out.Groups[j]
		rank := func(g *k8sLogGroup) int {
			switch {
			case g.Related:
				return 0
			case g.Operator:
				return 1
			case g.cluster:
				return 2
			}
			return 3
		}
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra < rb
		}
		if a.NS != b.NS {
			return a.NS < b.NS
		}
		return a.Label < b.Label
	})
	// The object's own logs first, then the operator's, then the others until it is enough.
	var picked []*k8sLogOffer
	for pass := 0; pass < 3; pass++ {
		for gi := range out.Groups {
			g := &out.Groups[gi]
			for i := range g.Sources {
				f := &g.Sources[i]
				p := 2
				if own[f.UID] {
					p = 0
				} else if g.Operator {
					p = 1
				}
				if !f.Selected || p != pass {
					continue
				}
				if len(picked) >= k8sPreselectMax {
					f.Selected = false
					continue
				}
				picked = append(picked, f)
			}
		}
	}
	for _, f := range picked {
		out.Preselected = append(out.Preselected, f.Src)
	}
	return out, nil
}

func k8sIsSystemPod(pod *k3dRawItem) bool {
	return pod == nil || isSystemNamespace(pod.Metadata.Namespace)
}

func k8sIsJobPod(pod *k3dRawItem) bool {
	for _, o := range pod.Metadata.OwnerReferences {
		if o.Kind == "Job" {
			return true
		}
	}
	return false
}

func k8sPodOffers(pod *k3dRawItem) []k8sLogOffer {
	main := k8sLogMain(pod)
	var out []k8sLogOffer
	for _, c := range k8sPodContainers(pod) {
		r := k8sContainerRun(pod, c.Name)
		f := k8sLogOffer{Src: pod.Metadata.Namespace + "/" + pod.Metadata.Name + "/" + c.Name, Pod: pod.Metadata.Name, Container: c.Name,
			NS: pod.Metadata.Namespace, UID: k8sUID(pod), Label: pod.Metadata.Name + " / " + c.Name, Main: c.Name == main, Init: c.Init,
			State: orDefault(r.Reason, r.State), Restarts: r.Restarts, Previous: r.Last, Ready: r.Ready}
		// A container that failed is read as well as the one the pod is there for.
		f.bad = (r.State == "terminated" && r.Exit != 0) || (r.State == "waiting" && r.Restarts > 0) || (c.Init && r.State == "running")
		out = append(out, f)
	}
	return out
}

// k8sIsLogFile says whether a file the collector kept for a pod is a log.
func k8sIsLogFile(f string) bool {
	base := path.Base(f)
	switch {
	case base == "pgbackrest-info.log", base == "patronictl-list.log":
		return false // a command's output
	case base == "logs.txt", strings.HasSuffix(base, ".log"), strings.HasSuffix(base, ".err"):
		return true
	}
	return strings.HasPrefix(f, "pg_log/") || strings.HasPrefix(f, "pgbackrest_log/")
}

func (s *k8sSource) fileOffers(pod *k3dRawItem) []k8sLogOffer {
	ns, name := pod.Metadata.Namespace, pod.Metadata.Name
	main := k8sLogMain(pod)
	var out []k8sLogOffer
	hasMain := false
	for _, f := range k3dArchivePodFiles(s.Files, ns, name) {
		if !k8sIsLogFile(f) {
			continue
		}
		cont := strings.TrimSuffix(f, ".log")
		o := k8sLogOffer{Src: ns + "/" + name + "/" + f, Pod: name, Container: f, NS: ns, UID: k8sUID(pod), Label: name + " / " + f,
			Main: f == "logs.txt" || cont == main, Bytes: len(s.Files[ns+"/"+name+"/"+f])}
		if !strings.Contains(f, "/") {
			r := k8sContainerRun(pod, cont)
			o.State, o.Restarts, o.Ready = orDefault(r.Reason, r.State), r.Restarts, r.Ready
		}
		hasMain = hasMain || o.Main
		out = append(out, o)
	}
	if !hasMain && len(out) > 0 {
		out[0].Main = true
	}
	return out
}

func (a *App) handleK8sLogSources(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	o, err := s.LogSources(r.Context(), r.URL.Query().Get("uid"), k8sAt(r, "at"), k8sAt(r, "seq"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, o)
}

// ---------------------------------------------------------------- the operator's code

type k8sLogOperator struct {
	Sources    []string         `json:"sources"`
	Debuggable bool             `json:"debuggable"`
	Code       bool             `json:"code"`
	Note       string           `json:"note,omitempty"`
	StackID    int64            `json:"stackId,omitempty"`
	FrameID    string           `json:"frameId,omitempty"`
	Link       string           `json:"link,omitempty"`
	Handoff    *k8sDebugHandoff `json:"handoff,omitempty"`
}

// logOperator says which of the chosen logs are the operator's, and whether its code is at hand.
func (s *k8sSource) logOperator(m *k8sMoment, srcs []k8sLogSrc) *k8sLogOperator {
	if m == nil || len(srcs) == 0 {
		return nil
	}
	k := k8sKinOf(m)
	pods := map[string]bool{}
	for d := range k.operators {
		for _, u := range k.podsUnder(d, map[string]bool{}) {
			if p := m.item(u); p != nil {
				pods[p.Metadata.Namespace+"/"+p.Metadata.Name] = true
			}
		}
	}
	o := &k8sLogOperator{Sources: []string{}}
	for _, x := range srcs {
		if pods[x.NS+"/"+x.Pod] {
			o.Sources = append(o.Sources, x.Key)
		}
	}
	if len(o.Sources) == 0 {
		return nil
	}
	t, note := s.debugTarget()
	o.Code, o.Note = t.SrcDir != "", note
	if o.Debuggable = note == ""; o.Debuggable {
		o.StackID, o.FrameID, o.Link, o.Handoff = t.StackID, t.FrameID, k8sDebugLink, &k8sDebugHandoff{Target: t.key()}
	}
	return o
}

// k8sDebugLink opens the Operator debugger. It takes what to show through the page's own handoff
// ("dbcanvas.debugTarget"), whose value is k8sDebugHandoff.
const k8sDebugLink = "#diagnose/k8s-debugger"

type k8sDebugHandoff struct {
	Target string `json:"target"` // <stack>/<frame>
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
}

// debugTarget is the operator's source on the cluster's node, and its debugger when it has one.
// note says why it cannot be debugged; SrcDir is empty when there is no source to read either.
func (s *k8sSource) debugTarget() (k3dDebugTarget, string) {
	var t k3dDebugTarget
	if s.Kind != "live" || s.a == nil || s.a.store == nil {
		return t, "The operator's code can be read on DBCanvas's own running clusters."
	}
	st, err := s.a.store.GetStack(s.StackID)
	if err != nil {
		return t, "That stack is not here any more."
	}
	var doc designDoc
	if json.Unmarshal(st.Design, &doc) != nil {
		return t, "invalid stack design"
	}
	t, err = s.a.k3dDebugResolveTarget(st, doc, s.FrameID)
	if err == nil {
		return t, ""
	}
	// Its source was unpacked on the node all the same, for a Percona operator.
	var cfg k3dConfig
	json.Unmarshal(s.Dep.Config, &cfg)
	t = k3dDebugTarget{StackID: s.StackID, FrameID: s.FrameID, Operator: cfg.Operator, OperatorVer: cfg.OperatorVer, SrcDir: cfg.OperatorSrc, ServerID: s.Dep.ContainerID}
	if t.SrcDir == "" {
		return t, "The source of this operator is not on the cluster."
	}
	if !k3dDebuggableOperator(cfg.Operator) {
		return t, "This operator cannot be run under the debugger."
	}
	return t, "The operator was not deployed under the debugger. Its code can be read; stepping through it needs the Debugger option of the cluster and a new deployment."
}

type k8sCodeMatch struct {
	File  string `json:"file"`
	Line  int    `json:"line"`
	Text  string `json:"text"`
	Func  string `json:"func,omitempty"`
	score int
}

type k8sCodeSnippet struct {
	File  string   `json:"file"`
	From  int      `json:"from"`
	Line  int      `json:"line"`
	Lines []string `json:"lines"`
}

type k8sLogCode struct {
	Found      bool             `json:"found"`
	Debuggable bool             `json:"debuggable"`
	Note       string           `json:"note,omitempty"`
	Message    string           `json:"message"`
	Matches    []k8sCodeMatch   `json:"matches"`
	Snippet    *k8sCodeSnippet  `json:"snippet,omitempty"`
	Operator   string           `json:"operator,omitempty"`
	Version    string           `json:"version,omitempty"`
	StackID    int64            `json:"stackId,omitempty"`
	FrameID    string           `json:"frameId,omitempty"`
	Link       string           `json:"link,omitempty"`
	Handoff    *k8sDebugHandoff `json:"handoff,omitempty"`
}

var (
	k8sCodeCaller = regexp.MustCompile(`^([\w./\-]+\.go):(\d+)$`)
	k8sCodeCall   = regexp.MustCompile(`(?i)\b(log|logger|l|r\.log|klog|recorder|ctrl)\w*(\(\w*\))?\.(\w*(info|error|debug|warn|event|fatal|print)\w*|v\(|with)|errorf\(|errors\.|wrap\w*\(`)
	k8sGoFunc     = regexp.MustCompile(`^func (?:\([^)]*\) )?(\w+)`)
	k8sVaries     = regexp.MustCompile(`[0-9"'{}\[\]<>/]`)
)

// k8sCodeWords are the texts to look for in the source for a line: the whole message, then its
// parts (an error is wrapped at each ": "), then each without the words a run fills in.
func k8sCodeWords(message string, more []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.Trim(strings.TrimSpace(s), `:,.`)
		if len(s) >= 6 && !seen[s] && len(out) < 14 {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, m := range append([]string{message}, more...) {
		m, _, _ = strings.Cut(m, "\n")
		add(m)
		parts := strings.Split(m, ": ")
		for _, p := range parts {
			add(p)
		}
		for _, p := range parts {
			// The longest stretch of plain words.
			best, cur := "", []string{}
			for _, w := range append(strings.Fields(p), "0") {
				if k8sVaries.MatchString(w) || strings.Count(w, "-") > 1 {
					if s := strings.Join(cur, " "); len(cur) > 1 && len(s) > len(best) {
						best = s
					}
					cur = nil
					continue
				}
				cur = append(cur, w)
			}
			add(best)
		}
	}
	return out
}

// k8sFindLogCode looks for the statement that writes a line. grep finds a text in the source;
// read returns one file.
func k8sFindLogCode(line string, grep func(words string) ([]k8sCodeMatch, error), read func(file string) (string, error)) (*k8sLogCode, error) {
	r := k8sReadLine(line)
	out := &k8sLogCode{Message: k8sMaskLine(strings.TrimSpace(line)), Matches: []k8sCodeMatch{}}
	var more []string
	if r.json != nil {
		out.Message = k8sMaskLine(r.json.Message)
		for _, f := range r.json.Fields {
			switch f.K {
			case "caller":
				if m := k8sCodeCaller.FindStringSubmatch(f.V); m != nil {
					// The line names the statement itself; the source is searched for its file.
					n, _ := strconv.Atoi(m[2])
					hits, err := grep(r.json.Message)
					if err != nil {
						return nil, err
					}
					for _, h := range hits {
						if strings.HasSuffix("/"+h.File, "/"+m[1]) && h.Line >= n && h.Line < n+6 {
							h.score = 100
							out.Matches = append(out.Matches, h)
						}
					}
				}
			case "error", "err":
				more = append(more, f.V)
			}
		}
	}
	msg := strings.TrimSpace(line)
	if r.json != nil {
		msg = r.json.Message
	}
	if len(out.Matches) == 0 {
		for i, words := range k8sCodeWords(msg, more) {
			hits, err := grep(words)
			if err != nil {
				return nil, err
			}
			if len(hits) == 0 || len(hits) > 60 {
				continue // too common to say anything
			}
			for _, h := range hits {
				if strings.HasSuffix(h.File, "_test.go") {
					continue
				}
				h.score = 40 - i
				if strings.Contains(h.Text, `"`+words+`"`) {
					h.score += 20
				}
				if k8sCodeCall.MatchString(h.Text) {
					h.score += 15
				}
				if strings.Contains(h.File, "controller") {
					h.score += 5
				}
				if strings.HasPrefix(strings.TrimSpace(h.Text), "//") {
					h.score -= 30
				}
				out.Matches = append(out.Matches, h)
			}
			if len(out.Matches) > 0 {
				break
			}
		}
	}
	sort.SliceStable(out.Matches, func(i, j int) bool { return out.Matches[i].score > out.Matches[j].score })
	if len(out.Matches) > 8 {
		out.Matches = out.Matches[:8]
	}
	if len(out.Matches) == 0 {
		out.Note = "This text is not in the operator's source as it stands. It may come from a library, or be put together as it runs."
		return out, nil
	}
	out.Found = true
	files := map[string][]string{}
	for i := range out.Matches {
		x := &out.Matches[i]
		x.Text = strings.TrimSpace(x.Text)
		if files[x.File] == nil && len(files) < 3 {
			if body, err := read(x.File); err == nil {
				files[x.File] = strings.Split(body, "\n")
			}
		}
		lines := files[x.File]
		for n := min(x.Line, len(lines)); n > 0; n-- {
			if m := k8sGoFunc.FindStringSubmatch(lines[n-1]); m != nil {
				x.Func = m[1]
				break
			}
		}
		if i == 0 && x.Line <= len(lines) {
			from, to := max(1, x.Line-8), min(len(lines), x.Line+8)
			out.Snippet = &k8sCodeSnippet{x.File, from, x.Line, lines[from-1 : to]}
		}
	}
	return out, nil
}

func (a *App) handleK8sLogCode(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	text := r.URL.Query().Get("text")
	if strings.TrimSpace(text) == "" {
		writeErr(w, http.StatusBadRequest, "text is the line to look for")
		return
	}
	text, _ = k8sCutLine(text)
	t, note := s.debugTarget()
	if t.SrcDir == "" {
		writeJSON(w, http.StatusOK, &k8sLogCode{Note: note, Message: k8sMaskLine(text), Matches: []k8sCodeMatch{}})
		return
	}
	st, err := a.store.GetStack(s.StackID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "that stack is not here any more")
		return
	}
	ctx, cancel := context.WithTimeout(withEngine(r.Context(), a.depEngine(st, s.Dep.NodeID)), 40*time.Second)
	defer cancel()
	grep := func(words string) ([]k8sCodeMatch, error) {
		res, err := a.engCtx(ctx).Exec(ctx, t.ServerID, []string{"sh", "-c", "cd " + shellQuote(t.SrcDir) +
			" && find . -name '*.go' ! -path '*/vendor/*' -print0 | xargs -0 grep -nF -- " + shellQuote(words) + " /dev/null | head -n 100"}, nil)
		if err != nil {
			return nil, err
		}
		return k8sGrepMatches(res.Stdout), nil
	}
	c, err := k8sFindLogCode(text, grep, func(f string) (string, error) { return a.k3dDebugReadSource(ctx, t, f) })
	if err != nil {
		writeErr(w, http.StatusBadGateway, "read the operator's source: "+err.Error())
		return
	}
	c.Operator, c.Version, c.StackID, c.FrameID = t.Operator, t.OperatorVer, t.StackID, t.FrameID
	if c.Debuggable = note == ""; c.Debuggable && c.Found {
		c.Link, c.Handoff = k8sDebugLink, &k8sDebugHandoff{t.key(), c.Matches[0].File, c.Matches[0].Line}
	} else if c.Note == "" {
		c.Note = note
	}
	writeJSON(w, http.StatusOK, c)
}

func k8sGrepMatches(out string) []k8sCodeMatch {
	var ms []k8sCodeMatch
	for _, l := range strings.Split(out, "\n") {
		p := strings.SplitN(l, ":", 3)
		if len(p) != 3 {
			continue
		}
		n, err := strconv.Atoi(p[1])
		if err != nil {
			continue
		}
		ms = append(ms, k8sCodeMatch{File: strings.TrimPrefix(p[0], "./"), Line: n, Text: k8sMaskLine(p[2])})
	}
	return ms
}

// ---------------------------------------------------------------- Log Summary

const (
	k8sToSummaryEach = 16 << 20
	k8sToSummaryAll  = 64 << 20
)

// SummaryInputs reads the chosen logs whole, as Log Summary takes them.
func (s *k8sSource) SummaryInputs(ctx context.Context, q *k8sLogQuery) (inputs []lsInput, notes []k8sLogNote, err error) {
	notes = []k8sLogNote{}
	now, merr := s.Moment(ctx, 0)
	if merr != nil && s.target == nil {
		return nil, nil, merr
	}
	readAt := 0.0
	var api *k8sAPI
	switch {
	case s.target != nil:
		readAt = float64(time.Now().UnixMilli()) / 1e3
		if q.To > 0 {
			readAt = math.Min(readAt, float64(q.To)/1e9)
		}
		if len(q.Sources) > 0 {
			if api, err = s.API(ctx); err != nil {
				return nil, nil, fmt.Errorf("the cluster does not answer: %s", k8sPlainErr(err))
			}
		}
	case s.rec != nil && len(q.Sources) > 0:
		notes = append(notes, k8sLogNote{"", "no-recording", "A recording keeps events and changes, not logs."})
	}
	each := min64(int64(k8sToSummaryEach), int64(k8sToSummaryAll/max(1, len(q.Sources))))
	texts := make([]string, len(q.Sources))
	said := make([]*k8sLogNote, len(q.Sources))
	var wg sync.WaitGroup
	gate := make(chan struct{}, k8sLogAtOnce)
	for i, src := range q.Sources {
		if api == nil && s.Files == nil {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			gate <- struct{}{}
			defer func() { <-gate }()
			var b strings.Builder
			if s.Files != nil {
				t, _ := k3dArchiveFile(s.Files, src.NS, src.Pod, src.Container)
				if int64(len(t)) > each {
					t = t[int64(len(t))-each:]
					said[i] = &k8sLogNote{src.Key, "cut", fmt.Sprintf("Only the last %d MB of %s / %s were taken.", each>>20, src.Pod, src.Container)}
				}
				texts[i] = t
				return
			}
			v := url.Values{}
			if q.From > 0 {
				v.Set("sinceTime", time.Unix(0, q.From).UTC().Format(time.RFC3339))
			}
			body, err := api.stream(ctx, k8sLogPath(src, v))
			capped := false
			if err == nil {
				capped, err = k8sEachLine(body, each, func(ns int64, text string) bool {
					if q.To > 0 && ns > q.To {
						return false
					}
					if ns >= q.From {
						b.WriteString(text)
						b.WriteByte('\n')
					}
					return true
				}, func(string) {})
				body.Close()
			}
			if err != nil {
				_, code, text := k8sLogErr(src, err)
				said[i] = &k8sLogNote{src.Key, code, text}
			} else if capped {
				said[i] = &k8sLogNote{src.Key, "cut", fmt.Sprintf("Only the first %d MB of %s / %s were taken. Narrow the time to see the rest.", each>>20, src.Pod, src.Container)}
			}
			texts[i] = b.String()
		}()
	}
	wg.Wait()
	for i, src := range q.Sources {
		if said[i] != nil {
			notes = append(notes, *said[i])
		}
		if strings.TrimSpace(texts[i]) == "" {
			continue
		}
		data := texts[i]
		if strings.HasPrefix(strings.TrimSpace(data), `{"log":`) || strings.Contains(data, "\n{\"log\":") {
			data = lsK8sUnwrapCollector(data)
		}
		lines := strings.Split(data, "\n")
		for k := range lines {
			lines[k] = k8sMaskLine(lines[k])
		}
		name := src.Pod + "/" + strings.TrimSuffix(src.Container, ".log")
		if src.Prev {
			name += " (previous run)"
		}
		inputs = append(inputs, lsInput{Name: name, Path: src.Key, Origin: "node", Node: src.Pod, ReadAt: readAt, Data: []byte(strings.Join(lines, "\n"))})
	}
	if q.Events && now != nil {
		in := k8sLogScope(q, now)
		all := now.Events
		if j := s.Journal(); j != nil {
			// The recording holds more than the last hour.
			byUID := map[string]k8sEvent{}
			for _, e := range j.between(0, 0) {
				if e.Event != nil {
					byUID[e.Event.UID] = *e.Event
				}
			}
			all = all[:0:0]
			for _, e := range byUID {
				all = append(all, e)
			}
			sort.Slice(all, func(i, k int) bool {
				if all[i].First != all[k].First {
					return all[i].First < all[k].First
				}
				return all[i].UID < all[k].UID
			})
		}
		type ref struct {
			Kind      string `json:"kind"`
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		}
		var items []map[string]any
		for _, e := range all {
			a, b := k8sParseTime(e.First).UnixNano(), k8sParseTime(e.Last).UnixNano()
			if !in(e.ObjUID, e.Kind, e.Namespace, e.Name) || (q.From > 0 && b < q.From) || (q.To > 0 && a > q.To) {
				continue
			}
			items = append(items, map[string]any{"kind": "Event", "type": e.Type, "reason": e.Reason, "message": e.Message, "count": e.Count,
				"firstTimestamp": e.First, "lastTimestamp": e.Last, "involvedObject": ref{e.Kind, e.Name, e.Namespace}, "source": map[string]string{"component": e.Source}})
		}
		if len(items) > 0 {
			inputs = append(inputs, lsInput{Name: "events", Path: "events", Origin: "node", Engine: pktEngineK8sEvents, ReadAt: readAt,
				Data: mustJSON(map[string]any{"kind": "List", "items": items})})
		}
	}
	return inputs, notes, nil
}

func (a *App) handleK8sToLogSummary(w http.ResponseWriter, r *http.Request) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	var req struct {
		Sources []string `json:"sources"`
		From    int64    `json:"from"`
		To      int64    `json:"to"`
		Events  bool     `json:"events"`
		Scope   string   `json:"scope"`
		UIDs    []string `json:"uids"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	v := url.Values{"sources": {strings.Join(req.Sources, ",")}, "scope": {req.Scope}, "uids": {strings.Join(req.UIDs, ",")}}
	if req.Events {
		v.Set("events", "1")
	}
	for k, t := range map[string]int64{"from": req.From, "to": req.To} {
		if t > 0 {
			v.Set(k, strconv.FormatInt(t, 10))
		}
	}
	q, err := k8sParseLogQuery(v, s.Files != nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	inputs, notes, err := s.SummaryInputs(ctx, q)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	if len(inputs) == 0 {
		msg := "there is nothing in these logs to read"
		if len(notes) > 0 {
			msg = notes[0].Text
		}
		writeErr(w, http.StatusConflict, msg)
		return
	}
	origin := "node"
	if s.Files != nil {
		origin = "upload"
	}
	rec := lsNewBundle("Kubernetes States · "+s.Label, origin, s.StackID, s.Label, inputs)
	link := "#diagnose/logs?bundle=" + rec.ID
	if q.From > 0 && q.To > 0 {
		link += fmt.Sprintf("&from=%d&to=%d", q.From/1e9, (q.To+1e9-1)/1e9)
	}
	writeJSON(w, http.StatusOK, map[string]any{"bundle": rec.ID, "link": link, "sources": len(inputs), "notes": notes})
}
