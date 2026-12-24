package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// opsaccount.go: what a capture says, in one paragraph; the seven checks; the lines that are folded.
//
// opsAccWriteAccount is the paragraph as a pure function of what is known: who serves (opsAccServe), the
// problems with their marks, the findings and the checks. Everything above it only gathers those.

// ---------------------------------------------------------------- words

var opsAccCountWords = []string{"no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten", "eleven", "twelve"}

// opsCount is a small number as a word: "three", "14".
func opsCount(n int) string {
	if n >= 0 && n < len(opsAccCountWords) {
		return opsAccCountWords[n]
	}
	return fmt.Sprint(n)
}

// opsAccWhen writes a time beside the capture's: "13:12 UTC" on its day, "19 Dec 02:00 UTC" before it.
func opsAccWhen(c *opsCase, ms int64) string { return opsAccWhenAt(c.At, ms) }

func opsAccWhenAt(at time.Time, ms int64) string {
	t, at := time.UnixMilli(ms).UTC(), at.UTC()
	switch {
	case ms == 0:
		return "an unknown time"
	case t.YearDay() == at.YearDay() && t.Year() == at.Year():
		return t.Format("15:04 UTC")
	case t.Year() == at.Year():
		return t.Format("2 Jan 15:04 UTC")
	}
	return t.Format("2 Jan 2006 15:04 UTC")
}

// opsAccDay is a date alone: "3 Jan", with the year when it is another one.
func opsAccDay(at time.Time, ms int64) string {
	t := time.UnixMilli(ms).UTC()
	if t.Year() == at.UTC().Year() {
		return t.Format("2 Jan")
	}
	return t.Format("2 Jan 2006")
}

// opsSpan is a length of time in its largest unit: "3 days", "4 hours", "less than a minute".
func opsSpan(ms int64) string {
	if ms < 0 {
		ms = -ms
	}
	if days := ms / (24 * time.Hour).Milliseconds(); days >= 730 {
		return fmt.Sprintf("%d years", days/365)
	}
	d := time.Duration(ms) * time.Millisecond
	for _, u := range []struct {
		of   time.Duration
		name string
	}{{24 * time.Hour, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}} {
		// Two units before the larger one is used: "36 hours", not "1 day".
		if n := int(d / u.of); n >= 2 || n == 1 && (u.of != 24*time.Hour || d < u.of+time.Hour) {
			return fmt.Sprintf("%d %s", n, plural(n, u.name, u.name+"s"))
		}
	}
	return "less than a minute"
}

// opsAccAnd joins a list as one says it: "a", "a and b", "a, b and c".
func opsAccAnd(l []string) string {
	switch len(l) {
	case 0:
		return ""
	case 1:
		return l[0]
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

// opsAccSomeOf names the first few of a list and counts the rest.
func opsAccSomeOf(l []string, limit int) string {
	if len(l) > limit+1 {
		return strings.Join(l[:limit], ", ") + fmt.Sprintf(" and %d more", len(l)-limit)
	}
	return opsAccAnd(l)
}

// ---------------------------------------------------------------- who serves

// opsAccPart is one part of a cluster: the pods of a replica set, of HAProxy …
type opsAccPart struct {
	Name        string
	Want, Ready int
}

// opsAccServe is one cluster as a client meets it.
type opsAccServe struct {
	Cluster opsCluster
	Name    string // short, unless two clusters share it
	Want    int    // database members asked for
	Ready   int
	Down    []string     // members that are not ready, or not there
	Since   int64        // when the newest of them went
	Sets    []opsAccPart // MongoDB: its replica sets
	Fronts  []opsAccPart // HAProxy, ProxySQL, MySQL Router, mongos, PgBouncer
	Paused  bool
	Began   int64 // the first sign of it, ms
	Started bool  // it has been ready before
	Up      bool  // the database's own view: a primary, or a component that serves
	Denied  []opsMember
	Lead    string // the database's own words when it does not serve
	Refused string // no pod was made: what the operator says is wrong with the resource
	Brief   bool   // a problem says why it does not serve
}

var opsAccFrontNames = map[string]string{"haproxy": "HAProxy", "proxysql": "ProxySQL", "router": "MySQL Router", "pgbouncer": "PgBouncer", "mongos": "mongos"}

// opsAccBegan is the first sign of a cluster in the capture. The newer collector drops creation times, so
// conditions and the pods' start times stand in for them.
func opsAccBegan(c *opsCase, o *opsObj, pods []*opsObj) (began int64) {
	first := func(ms int64) {
		if ms > 0 && (began == 0 || ms < began) {
			began = ms
		}
	}
	for _, x := range append([]*opsObj{o}, pods...) {
		if x == nil {
			continue
		}
		first(x.Created())
		if e := c.accExtra().Obj(x.Kind, x.Metadata.Namespace, x.Metadata.Name); e != nil {
			first(opsMS(e.Created))
		}
		if x == o && began > 0 {
			return began
		}
		first(opsMS(x.Str("status.startTime")))
		for _, cd := range opsList(x.Get("status.conditions")) {
			first(opsMS(opsText1(cd["lastTransitionTime"])))
		}
	}
	return began
}

// opsAccRoleOf reads what a pod, or a workload's template, is in a database cluster.
func opsAccRoleOf(name string, labels map[string]string) (k8sDBPod, bool) {
	it := &k3dRawItem{}
	it.Metadata.Name, it.Metadata.Labels = name, labels
	return k8sDBPodOf(it)
}

func opsAccLabels(v any) map[string]string {
	out := map[string]string{}
	m, _ := v.(map[string]any)
	for k, x := range m {
		out[k] = opsText1(x)
	}
	return out
}

func opsAccIsMember(kind string) bool {
	return kind == "pxc" || kind == "mysql" || kind == "mongo" || kind == "pg" || kind == "config"
}

// opsAccRefusal is what an operator holds against a custom resource it does not act on, "" when it says
// nothing: "HAProxy size must be at least 2".
func opsAccRefusal(o *opsObj) string {
	said := ""
	for _, cd := range opsList(o.Get("status.conditions")) {
		if strings.EqualFold(opsText1(cd["type"]), "error") && strings.EqualFold(opsText1(cd["status"]), "true") {
			said = opsText1(cd["message"])
		}
	}
	if l, _ := o.Get("status.message").([]any); said == "" && len(l) > 0 && strings.EqualFold(firstNonEmpty(o.Str("status.state"), o.Str("status.status")), "error") {
		said = opsText1(l[0])
	} else if m, ok := o.Get("status.message").(string); ok && said == "" && strings.EqualFold(firstNonEmpty(o.Str("status.state"), o.Str("status.status")), "error") {
		said = m
	}
	said = strings.Join(strings.Fields(k8sMaskText(said)), " ")
	for _, lead := range []string{"Error: ", "check safe defaults: ", "wrong options: ", "invalid cr: "} {
		said = strings.TrimPrefix(said, lead)
	}
	said, _, _ = strings.Cut(said, ". ")
	return strings.TrimRight(whyCut(said, 200), ".")
}

func opsAccServeOf(c *opsCase, cl opsCluster) *opsAccServe {
	s := &opsAccServe{Cluster: cl, Name: cl.Label}
	if cl.Obj != nil {
		s.Name = cl.Obj.Name
		for _, other := range c.Clusters() {
			if other.ID != cl.ID && other.Obj != nil && other.Obj.Name == cl.Obj.Name {
				s.Name = cl.Label
			}
		}
	}
	cr := c.ByRef(cl.Obj)
	parts, order := map[string]*opsAccPart{}, []string{}
	part := func(kind, name string) *opsAccPart {
		k := kind + "/" + name
		if parts[k] == nil {
			parts[k] = &opsAccPart{Name: name}
			order = append(order, k)
		}
		return parts[k]
	}
	of := func(p k8sDBPod) *opsAccPart {
		switch {
		case p.kind == "mongos":
			return part("front", "mongos")
		case p.kind == "proxy":
			return part("front", firstNonEmpty(opsAccFrontNames[p.proxy], p.proxy))
		case opsAccIsMember(p.kind):
			return part("member", p.set)
		}
		return nil
	}
	// What was asked for: the workloads, and the resource itself where it runs its pods without one.
	for _, w := range c.Kind("StatefulSet", "Deployment") {
		if c.ClusterOf(w.Ref()) != cl.ID {
			continue
		}
		if p, ok := opsAccRoleOf(w.Metadata.Name, opsAccLabels(w.Get("spec.template.metadata.labels"))); ok {
			if n, ok := w.Num("spec.replicas"); ok {
				of(p).Want += int(n)
			}
		}
	}
	if cl.Engine == "cnpg" {
		if n, ok := cr.Num("spec.instances"); ok {
			part("member", "").Want = int(n)
		}
	}
	var pods []*opsObj
	seen := map[string]int{}
	for _, o := range c.Kind("Pod") {
		if c.ClusterOf(o.Ref()) != cl.ID {
			continue
		}
		p, ok := k8sDBPodOf(o.k3dRawItem)
		if !ok {
			continue
		}
		pt := of(p)
		pods = append(pods, o)
		seen[pt.Name+"/"+map[bool]string{true: "m"}[opsAccIsMember(p.kind)]]++
		switch {
		case p.ready:
			pt.Ready++
		case opsAccIsMember(p.kind):
			s.Down = append(s.Down, o.Metadata.Name)
			at := opsMS(o.Str("status.conditions[type=Ready].lastTransitionTime"))
			if o.Str("status.conditions[type=Ready].status") == "True" { // it is being deleted: that time is when it became ready
				at = opsDeletedAt(o)
			}
			s.Since = max(s.Since, at)
		}
	}
	for _, k := range order {
		p := parts[k]
		front := strings.HasPrefix(k, "front/")
		p.Want = max(p.Want, seen[p.Name+"/"+map[bool]string{true: "m"}[!front]])
		if front {
			if p.Want > 0 {
				s.Fronts = append(s.Fronts, *p)
			}
			continue
		}
		s.Want, s.Ready = s.Want+p.Want, s.Ready+p.Ready
		if p.Name != "" {
			s.Sets = append(s.Sets, *p)
		}
	}
	under := c.ByRef(cl.Under)
	if len(pods) == 0 {
		for _, o := range []*opsObj{under, cr} {
			if s.Refused == "" && o != nil {
				s.Refused = opsAccRefusal(o)
			}
		}
	}
	if cr != nil {
		s.Paused = cr.Str("spec.pause") == "true" || cr.Str("spec.paused") == "true" || cr.Str("spec.shutdown") == "true"
		if s.Want == 0 { // no workload yet: what the resource asks for
			for _, p := range []string{"spec.pxc.size", "spec.mysql.size", "spec.engine.replicas"} {
				if n, ok := cr.Num(p); ok && !s.Paused {
					s.Want = int(n)
				}
			}
		}
		for _, cd := range opsList(cr.Get("status.conditions")) {
			if t := strings.ToLower(opsText1(cd["type"])); t == "ready" && strings.EqualFold(opsText1(cd["status"]), "true") {
				s.Started = true
			}
		}
	}
	s.Began = opsAccBegan(c, cr, pods)
	if v := c.DBView(cl.ID); v != nil {
		ready := map[string]bool{}
		for _, o := range pods {
			ready[o.Metadata.Name] = k8sPodReady(o.k3dRawItem)
		}
		good := 0
		for _, m := range v.Members {
			name := m.Name
			if m.Obj != nil {
				name = m.Obj.Name
			}
			p, ok := k8sDBPod{}, false
			if o := c.Obj("Pod", cl.NS, name); o != nil {
				p, ok = k8sDBPodOf(o.k3dRawItem)
			}
			switch {
			case m.Tone == "good":
				good++
			case m.Tone == "bad" && ready[name] && ok && opsAccIsMember(p.kind):
				s.Denied = append(s.Denied, m)
			}
		}
		s.Up = good > 0 && v.Tone != "bad"
		if good == 0 && v.Tone == "bad" {
			s.Lead = strings.TrimRight(v.Lead, ".")
		}
	}
	return s
}

func opsAccServes(c *opsCase, pick string) (out []*opsAccServe) {
	all := opsMemo(c, "serves", func() (l []*opsAccServe) {
		for _, cl := range c.Clusters() {
			l = append(l, opsAccServeOf(c, cl))
		}
		return l
	})
	database := slices.ContainsFunc(all, func(s *opsAccServe) bool { return s.Cluster.Obj != nil })
	for _, s := range all {
		if s.Cluster.Obj == nil && database && s.Cluster.ID != pick {
			continue // a namespace beside the databases is not what the capture is about
		}
		if opsIn(s.Cluster.ID, pick) {
			out = append(out, s)
		}
	}
	return out
}

// serving is how many members do what a client needs of them.
func (s *opsAccServe) serving() int { return s.Ready - len(s.Denied) }

// short is a replica set that cannot elect a primary, by its count alone.
func (s *opsAccServe) shortSet() *opsAccPart {
	if s.Up {
		return nil
	}
	for i, p := range s.Sets {
		if p.Want > 1 && p.Ready > 0 && p.Ready*2 <= p.Want {
			return &s.Sets[i]
		}
	}
	return nil
}

const opsAccStartingFor = 10 * time.Minute

func (s *opsAccServe) starting(at time.Time) bool {
	return !s.Paused && !s.Started && s.serving() < s.Want && s.Began > 0 && at.UnixMilli()-s.Began < opsAccStartingFor.Milliseconds()
}

// keptAwayBy: the problem is about a member that does not serve.
func (s *opsAccServe) keptAwayBy(p *opsProblem) bool {
	if p.Stake == opsStakeDeadline {
		return false
	}
	text := p.Clause + " " + p.Title
	for _, d := range s.Down {
		if strings.Contains(text, d) || p.Obj != nil && p.Obj.Name == d {
			return true
		}
	}
	return false
}

func opsAccStateFine(state string) bool {
	switch strings.ToLower(state) {
	case "", "ready", "running", "healthy", "cluster in healthy state":
		return true
	}
	return false
}

// ok: every member and everything in front of them is there.
func (s *opsAccServe) ok() bool {
	for _, f := range s.Fronts {
		if f.Ready < f.Want {
			return false
		}
	}
	return !s.Paused && s.Lead == "" && s.Want > 0 && s.serving() >= s.Want && opsAccStateFine(s.Cluster.State)
}

// members says how many: "all three members", "both members", "its one member", "two of three members".
func (s *opsAccServe) members() string {
	n := s.serving()
	switch {
	case n >= s.Want && s.Want == 1:
		return "its one member"
	case n >= s.Want && s.Want == 2:
		return "both members"
	case n >= s.Want:
		return "all " + opsCount(s.Want) + " members"
	}
	return opsCount(n) + " of " + opsCount(s.Want) + " members"
}

// say is the sentence about a cluster, without its full stop. told is what the problems will say after
// it: a member they name is not named twice.
func (s *opsAccServe) say(at time.Time, told string) []opsText {
	t := func(x string) opsText { return opsText{T: x} }
	b := func(x string) opsText { return opsText{T: x, Bold: true} }
	// "is not ready", or, when the capture says from when, "has not been ready since 13:14 UTC".
	notReady := func(n int) string {
		if s.Since > 0 {
			return plural(n, " has", " have") + " not been ready since " + opsAccWhenAt(at, s.Since)
		}
		return plural(n, " is", " are") + " not ready"
	}
	left := opsCount(s.Want) + " members"
	switch {
	case s.Cluster.Obj == nil:
		return []opsText{t("namespace " + s.Name + " has workloads and no database resource")}
	case s.Paused:
		return []opsText{t(s.Name + " is "), b("paused"), t(": its resource says so, and " + map[bool]string{true: "none of its members runs", false: opsCount(s.Ready) + " of its members still " + plural(s.Ready, "runs", "run")}[s.Ready == 0])}
	case s.Refused != "":
		return []opsText{t(s.Name + " has "), b("no pods"), t(", because the operator refuses the custom resource: " + s.Refused)}
	case s.Want == 0:
		return []opsText{t(s.Name + " has "), b("no database pods"), t(" in this capture")}
	case s.starting(at):
		n := opsCount(s.serving()) + " of " + left
		if s.serving() == 0 {
			n = "none of its " + left
			if s.Want == 1 {
				n = "its one member"
			}
		}
		return []opsText{t(s.Name + " was "), b("still starting"), t(" when this was taken, " + opsSpan(at.UnixMilli()-s.Began) + " after it began: " + n + " " +
			map[bool]string{true: "was not", false: plural(max(1, s.serving()), "was", "were")}[s.Want == 1 && s.serving() == 0] + " ready")}
	case s.Ready == 0:
		who := "none of its " + left + " is ready"
		if s.Since > 0 {
			who = "none of its " + left + " has been ready since " + opsAccWhenAt(at, s.Since)
		}
		if s.Want == 1 {
			who = "its one member" + notReady(1)
		}
		return []opsText{t(s.Name + " is "), b("down"), t(": " + who)}
	case s.serving() <= 0 || s.Lead != "":
		why := s.Lead
		if why == "" {
			why = "the database says " + firstNonEmpty(s.Denied[0].State, "it does not serve")
		} else {
			why = opsAccLower(why)
		}
		has := opsCount(s.Ready) + " of " + left
		if s.Ready >= s.Want {
			has = "all " + left
			if s.Want == 1 {
				has = "its one member"
			}
		}
		if s.Brief {
			return []opsText{t(s.Name + " is "), b("not serving"), t(", though Kubernetes has " + has + " ready")}
		}
		return []opsText{t(s.Name + " is "), b("not serving"), t(": Kubernetes has " + has + " ready, but " + why)}
	}
	if p := s.shortSet(); p != nil {
		return []opsText{t(s.Name + " "), b("cannot take writes"), t(fmt.Sprintf(": %s of %s members of %s %s up, and electing a primary takes %s", opsCount(p.Ready), opsCount(p.Want), p.Name, plural(p.Ready, "is", "are"), opsCount(p.Want/2+1)))}
	}
	out := []opsText{t(s.Name + " is serving on "), b(s.members())}
	if s.serving() < s.Want {
		var miss []string
		for _, d := range s.Down {
			if !strings.Contains(told, d) {
				miss = append(miss, d)
			}
		}
		for _, d := range s.Denied {
			if !strings.Contains(told, d.Name) {
				miss = append(miss, d.Name)
			}
		}
		switch {
		case len(miss) > 0 && len(miss) == len(s.Down) && told == "":
			out = append(out, t(": "+opsAccSomeOf(miss, 2)+notReady(len(miss))))
		case len(miss) > 0 && told == "":
			out = append(out, t(": "+opsAccSomeOf(miss, 2)+plural(len(miss), " does", " do")+" not serve"))
		}
	}
	for _, f := range s.Fronts {
		if f.Ready == 0 && f.Want > 0 && !strings.Contains(strings.ToLower(told), strings.ToLower(f.Name)) {
			out = append(out, t(", but "+map[bool]string{true: "its one " + f.Name + " pod is not ready", false: "none of its " + opsCount(f.Want) + " " + f.Name + " pods is ready"}[f.Want == 1]+", so clients that connect through "+f.Name+" get no answer"))
			break
		}
	}
	if s.serving() >= s.Want && !opsAccStateFine(s.Cluster.State) && !strings.Contains(told, s.Cluster.State) {
		out = append(out, t(", though its operator calls it "+s.Cluster.State))
	}
	return out
}

// ---------------------------------------------------------------- the paragraph

// opsAccountIn is all the paragraph is made of.
type opsAccountIn struct {
	At       time.Time
	Serves   []*opsAccServe
	Probs    []*opsProblem // most urgent first, marks filled in
	Finds    []*opsFinding
	Checks   []opsAccCheck
	Read     int    // files
	Operator bool   // an operator is in the capture
	Headline string // made elsewhere: it reads the objects
}

type opsAccWriter struct{ l []opsText }

func (w *opsAccWriter) add(l ...opsText) {
	for _, x := range l {
		if x.T == "" {
			continue
		}
		if n := len(w.l); n > 0 && w.l[n-1].Prob == x.Prob && w.l[n-1].Bold == x.Bold {
			w.l[n-1].T += x.T
			continue
		}
		w.l = append(w.l, x)
	}
}
func (w *opsAccWriter) text(s string) { w.add(opsText{T: s}) }

// opsAccNamey is a word that keeps its first letter: cluster1-pxc-1, pxc/cluster1, a name in the list.
func opsAccNamey(word string, names []string) bool {
	if strings.ContainsAny(word, "0123456789-/._") {
		return true
	}
	for _, n := range names {
		if n == word {
			return true
		}
	}
	return false
}

func opsAccFirstWord(s string) string {
	w, _, _ := strings.Cut(s, " ")
	return strings.TrimRight(w, ",.:;")
}

// opsAccUpper begins a sentence, but never spells an object's name differently.
func opsAccUpper(s string, names ...string) string {
	if s == "" || opsAccNamey(opsAccFirstWord(s), names) {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// opsAccLower puts a sentence inside another one: "No backup …" becomes "no backup …"; TLS, HAProxy and
// PersistentVolumeClaim stay.
func opsAccLower(s string, names ...string) string {
	w := opsAccFirstWord(s)
	if s == "" || opsAccNamey(w, names) || w[1:] != strings.ToLower(w[1:]) || len(w) == 1 && w != "A" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

var opsAccSaysWhen = regexp.MustCompile(`(?i)\bsince\b|\d\d:\d\d|\bfor (the last )?\d|\bago\b|still starting`)
var opsAccSaysOver = regexp.MustCompile(`(?i)no longer|recovered|by itself|has ended|was over|earlier`)

func opsAccNamesOf(p *opsProblem) (names []string) {
	for _, r := range append([]opsRef{}, p.Objs...) {
		names = append(names, r.Name)
	}
	if p.Obj != nil {
		names = append(names, p.Obj.Name)
	}
	return names
}

// opsAccClauseOf is a problem as a clause of the account.
func opsAccClauseOf(p *opsProblem, at time.Time) string {
	names := opsAccNamesOf(p)
	s := opsAccLower(strings.TrimRight(strings.TrimSpace(firstNonEmpty(p.Clause, p.Title)), ". "), names...)
	if p.Stake == opsStakeDeadline {
		return s
	}
	if p.Now {
		if p.Since > 0 && !opsAccSaysWhen.MatchString(s) {
			add := " (since " + opsAccWhenAt(at, p.Since) + ")"
			return s + add
		}
		return s
	}
	if !opsAccSaysOver.MatchString(s) {
		if p.Since > 0 && !opsAccSaysWhen.MatchString(s) {
			s += " at " + opsAccWhenAt(at, p.Since)
		}
		s += ", which was over by the time of the capture"
	}
	return s
}

func opsAccWriteAccount(in opsAccountIn) opsAccount {
	out := opsAccount{Headline: in.Headline, Pieces: []opsText{}}
	var active, small, aside []*opsProblem
	for _, p := range in.Probs {
		switch {
		case p.Aside != nil:
			aside = append(aside, p)
		case p.Severity == "note":
			small = append(small, p)
		default:
			active = append(active, p)
		}
	}
	out.Aside = opsAccAsideLine(aside)

	explained := map[string]bool{}
	for _, p := range in.Probs {
		for _, id := range p.Explains {
			explained[id] = true
		}
	}
	var loose []*opsFinding // critical, and part of no problem
	for _, f := range in.Finds {
		if f.Severity == "critical" && f.Group != "collector" && !explained[f.ID] {
			loose = append(loose, f)
		}
	}
	var attention []opsAccCheck
	for _, k := range in.Checks {
		if k.Tone == "bad" || k.Tone == "warn" {
			attention = append(attention, k)
		}
	}
	allUp := len(in.Serves) > 0
	for _, s := range in.Serves {
		allUp = allUp && s.ok()
	}
	w := &opsAccWriter{}
	if out.Healthy = allUp && len(active)+len(loose)+len(attention)+len(aside) == 0; out.Healthy {
		w.text(opsAccHealthySentence(in))
	} else {
		opsAccUnwell(w, in, active, loose, attention, aside)
	}
	if len(small) > 0 {
		w.text(fmt.Sprintf(" %s smaller %s below.", opsAccUpper(opsCount(len(small))), plural(len(small), "thing is", "things are")))
	}
	out.Pieces = append(out.Pieces, w.l...)
	for _, p := range out.Pieces {
		out.Plain += p.T
	}
	out.Read = opsAccReadLine(in, explained)
	return out
}

func opsAccAsideLine(l []*opsProblem) string {
	if len(l) == 0 {
		return ""
	}
	var by []string
	seen := map[string]bool{}
	for _, p := range l {
		if n := p.Aside.By; n != "" && !seen[n] {
			seen[n] = true
			by = append(by, n)
		}
	}
	s := fmt.Sprintf("%d %s set aside", len(l), plural(len(l), "problem", "problems"))
	if len(by) > 0 {
		s += " by " + opsAccAnd(by)
	}
	return s
}

// opsAccComing are the rules that hold for any cluster on its first way up: "still starting" says it better.
var opsAccComing = map[string]bool{"galera-down": true, "no-primary": true, "not-ready": true, "slow-start": true}

// opsAccUnwell writes what serves, what does not, what else is wrong and the nearest deadline.
func opsAccUnwell(w *opsAccWriter, in opsAccountIn, active []*opsProblem, loose []*opsFinding, attention []opsAccCheck, aside []*opsProblem) {
	told := ""
	for _, p := range active {
		told += firstNonEmpty(p.Clause, p.Title) + "\n"
	}
	of := map[string][]*opsProblem{}
	known := map[string]bool{}
	for _, s := range in.Serves {
		known[s.Cluster.ID] = true
	}
	for _, p := range active {
		k := p.Cluster
		if len(in.Serves) == 1 {
			k = in.Serves[0].Cluster.ID // what is wrong with the nodes or the operator is this cluster's trouble too
		} else if !known[k] {
			k = ""
		}
		of[k] = append(of[k], p)
	}
	limit := 4
	if len(in.Serves) > 1 {
		limit = 2
	}
	left := 0
	begin := func() {
		if len(w.l) > 0 {
			w.text(" ")
		}
	}
	// Problems after the sentence about their cluster: the first follows from it, the others stand beside it.
	tell := func(l []*opsProblem, lead string, alone bool) {
		sort.SliceStable(l, func(i, j int) bool { return l[i].Stake != opsStakeDeadline && l[j].Stake == opsStakeDeadline })
		if len(l) > limit {
			// The nearest deadline is always told.
			keep := append([]*opsProblem{}, l[:limit]...)
			if last := l[len(l)-1]; last.Stake == opsStakeDeadline && keep[limit-1].Stake != opsStakeDeadline {
				for _, p := range l {
					if p.Stake == opsStakeDeadline {
						last = p
						break
					}
				}
				keep[limit-1] = last
			}
			left += len(l) - limit
			l = keep
		}
		for i, p := range l {
			cl := opsAccClauseOf(p, in.At)
			names := opsAccNamesOf(p)
			switch {
			case i == 0 && lead != "":
				begin()
				w.text(lead)
			case i == 0:
				begin()
				cl = opsAccUpper(cl, names...)
			case i == 1 && !alone:
				w.text(". Separately, ")
			case i == 1:
				w.text(". Also, ")
			case i == len(l)-1:
				w.text(", and ")
			default:
				w.text(". " + "") // three and more independent ones: a sentence each
				cl = opsAccUpper(cl, names...)
			}
			w.add(opsText{T: cl, Prob: p.ID})
		}
		if len(l) > 0 {
			w.text(".")
		}
	}

	var fine, rest []*opsAccServe
	for _, s := range in.Serves {
		if len(in.Serves) > 1 && s.ok() && len(of[s.Cluster.ID]) == 0 {
			fine = append(fine, s)
		} else {
			rest = append(rest, s)
		}
	}
	for _, s := range rest {
		begin()
		mine := of[s.Cluster.ID]
		if slices.ContainsFunc(mine, func(p *opsProblem) bool { return p.Rule == "galera-down" || p.Rule == "no-primary" }) {
			brief := *s
			brief.Brief = true
			s = &brief
		}
		// With members serving and a problem that explains the others, it is past its start.
		if slices.ContainsFunc(mine, func(p *opsProblem) bool {
			return p.Rule == "group-down" || s.serving() > 0 && p.Rule != "starting" && !opsAccComing[p.Rule]
		}) {
			past := *s
			past.Started = true
			s = &past
		}
		// What keeps a member away follows the sentence that counts them.
		if i := slices.IndexFunc(mine, func(p *opsProblem) bool { return s.keptAwayBy(p) }); i > 0 {
			p := mine[i]
			mine = slices.Insert(slices.Delete(slices.Clone(mine), i, i+1), 0, p)
		}
		l := s.say(in.At, told)
		// A pause and a start are said by the sentence itself: it leads to the problem.
		if s.Refused != "" && !s.Paused {
			// Everything else that is wrong with a cluster without pods follows from that.
			for _, p := range mine {
				if len(mine) == 1 || strings.Contains(fmt.Sprintf("%s %s %s %v", p.Title, p.Clause, p.Detail, p.Steps), s.Refused) {
					for j := range l {
						l[j].Prob = p.ID
					}
					break
				}
			}
			var other []*opsProblem
			for _, p := range mine {
				if p.Stake == opsStakeDeadline || p.Obj != nil && p.Obj.Kind == "Node" {
					other = append(other, p)
				}
			}
			mine = other
		}
		for i, p := range mine {
			if p.Rule == "paused" && s.Paused || s.starting(in.At) && (p.Rule == "starting" || opsAccComing[p.Rule]) {
				for j := range l {
					l[j].Prob = p.ID
				}
				mine = append(append([]*opsProblem{}, mine[:i]...), mine[i+1:]...)
				break
			}
		}
		w.add(l...)
		w.text(".")
		tell(mine, "", false)
	}
	if len(fine) > 0 {
		begin()
		names := []string{}
		for _, s := range fine {
			names = append(names, s.Name)
		}
		same := opsAccSomeOf(names, 3) + plural(len(fine), " is", " are") + " serving on all "
		if len(fine) == 1 {
			w.add(fine[0].say(in.At, "")...)
		} else {
			w.text(same + "their members")
		}
		w.text(", with no problem found.")
	}
	if len(in.Serves) == 0 {
		w.text(map[bool]string{true: "This capture has an operator and no database cluster for it to run: either none was created, or the collector was not asked for its kind.",
			false: "This capture has neither a database cluster nor an operator."}[in.Operator])
	}
	if l := of[""]; len(l) > 0 {
		lead := ""
		if len(in.Serves) > 1 {
			lead = "Around the clusters, "
		}
		tell(l, lead, true)
	}
	if left > 0 {
		w.text(fmt.Sprintf(" %s more %s below.", opsAccUpper(opsCount(left)), plural(left, "problem is", "problems are")))
	}

	refused := slices.ContainsFunc(in.Serves, func(s *opsAccServe) bool { return s.Refused != "" && !s.Paused })
	switch {
	case refused:
	case len(loose) > 0:
		f := loose[0]
		s := " One critical finding is not part of any problem: "
		if len(loose) > 1 {
			s = " " + opsAccUpper(opsCount(len(loose))) + " critical findings are not part of any problem, the first: "
		}
		var names []string
		if f.Obj != nil {
			names = append(names, f.Obj.Name)
		}
		w.text(s + opsAccLower(strings.TrimRight(f.Title, "."), names...) + ".")
	case len(active) == 0 && len(aside) > 0:
		p := aside[0]
		who := ""
		if p.Aside.By != "" {
			who = " by " + p.Aside.By
		}
		if len(aside) == 1 {
			w.text(" Nothing else needs attention: the one problem found was set aside" + who + " (" + strings.TrimRight(p.Aside.Reason, ".") + ").")
		} else {
			w.text(" Nothing else needs attention: the " + opsCount(len(aside)) + " problems found were all set aside as expected.")
		}
	case len(active) == 0 && len(attention) > 0:
		var l []string
		for _, k := range attention {
			if k.Key == "certificates" && k.end > 0 {
				continue // told below, as a deadline
			}
			x := strings.ToLower(k.Label) + " (" + opsAccLower(k.Value)
			if k.Hint != "" {
				x += ": " + k.Hint
			}
			l = append(l, x+")")
		}
		if len(l) > 0 {
			w.text(" No problem was worked out, but these need a look: " + opsAccAnd(l) + ".")
		}
	case len(active) == 0 && len(in.Serves) > len(fine):
		w.text(" No problem was found in it.")
	}

	// The nearest deadline, when no problem speaks of it.
	for _, p := range append(append([]*opsProblem{}, active...), aside...) {
		if p.Stake == opsStakeDeadline {
			return
		}
	}
	for _, k := range attention {
		if k.Key != "certificates" || k.end == 0 || strings.Contains(strings.ToLower(told), "certificate") || strings.Contains(told, "TLS") {
			continue
		}
		if k.end <= in.At.UnixMilli() {
			w.text(" The certificate in " + k.what + " expired on " + opsAccDay(in.At, k.end) + ".")
		} else {
			w.text(" The nearest deadline is " + opsAccDay(in.At, k.end) + ", in " + opsSpan(k.end-in.At.UnixMilli()) + ", when the certificate in " + k.what + " expires.")
		}
	}
}

// opsAccHealthySentence says that all is well and what was looked at to say so.
func opsAccHealthySentence(in opsAccountIn) string {
	var names, says, blind []string
	for _, s := range in.Serves {
		names = append(names, s.Name)
	}
	if len(in.Serves) == 1 {
		says = append(says, "it serves on "+in.Serves[0].members())
	} else {
		says = append(says, "every member of each serves")
	}
	for _, k := range in.Checks {
		switch {
		case k.say != "":
			says = append(says, k.say)
		case k.Tone == "none" && k.blind != "":
			blind = append(blind, k.blind)
		}
	}
	s := opsAccSomeOf(names, 3) + plural(len(names), " is", " are") + " healthy: " + opsAccAnd(says)
	if len(blind) > 0 {
		s += "; " + opsAccAnd(blind)
	}
	return s + "."
}

func opsAccReadLine(in opsAccountIn, explained map[string]bool) (line string) {
	s := fmt.Sprintf("Read from %d %s.", in.Read, plural(in.Read, "file", "files"))
	total, by, set, notes := 0, 0, 0, 0
	asideOf := map[string]bool{}
	shown, nAside := 0, 0
	for _, p := range in.Probs {
		if p.Aside == nil {
			shown++
			continue
		}
		nAside++
		for _, id := range p.Explains {
			asideOf[id] = true
		}
	}
	for _, p := range in.Probs {
		if p.Aside == nil {
			for _, id := range p.Explains {
				delete(asideOf, id)
			}
		}
	}
	for _, f := range in.Finds {
		if f.Group == "collector" {
			continue // the coverage line tells those
		}
		total++
		switch {
		case f.Severity == "note" && !explained[f.ID]:
			total--
			notes++
		case asideOf[f.ID]:
			set++
		case explained[f.ID]:
			by++
		}
	}
	below := "the problem below"
	if shown > 1 {
		below = "the " + opsCount(shown) + " problems below"
	}
	them := "the one set aside"
	if nAside > 1 {
		them = "those set aside"
	}
	if notes > 0 {
		end := fmt.Sprintf(" %d %s below.", notes, plural(notes, "note is", "notes are"))
		defer func() { line += end }()
	}
	are := plural(total, "finding is", "findings are")
	switch {
	case total == 0:
		return s
	case by+set == 0 && shown > 0:
		return s + fmt.Sprintf(" %d other %s.", total, plural(total, "finding", "findings"))
	case by+set == 0 && total == 1:
		return s + " 1 finding, not part of a problem."
	case by+set == 0:
		return s + fmt.Sprintf(" %d %s, none of them part of a problem.", total, plural(total, "finding", "findings"))
	case by == 0 && total == 1:
		return s + " Its one finding is explained by " + them + "."
	case by == 0:
		return s + fmt.Sprintf(" %d of %d %s explained by %s.", set, total, are, them)
	case by == total && total == 1:
		s += " Its one finding is explained by " + below
	case by == total:
		s += fmt.Sprintf(" All %d findings are explained by %s", total, below)
	default:
		s += fmt.Sprintf(" %d of %d %s explained by %s", by, total, are, below)
	}
	if set > 0 {
		s += fmt.Sprintf(", %d by %s", set, them)
	}
	return s + "."
}

// ---------------------------------------------------------------- the headline

var opsAccOperatorNames = map[string]string{"pxc": "Percona Operator for MySQL (PXC)", "ps": "Percona Operator for MySQL (Percona Server)", "psmdb": "Percona Operator for MongoDB",
	"pg": "Percona Operator for PostgreSQL", "pgo": "Crunchy Postgres Operator", "cnpg": "CloudNativePG", "everest": "OpenEverest"}
var opsAccDBNames = map[string]string{"pxc": "PXC", "ps": "Percona Server for MySQL", "psmdb": "Percona Server for MongoDB", "pg": "PostgreSQL", "pgo": "PostgreSQL", "cnpg": "PostgreSQL"}

var opsAccVersionIn = regexp.MustCompile(`\d+(\.\d+)*(-\d[\d.]*)*`)

// opsAccVersionOf takes the version out of an image tag: "v1.34.1+k3s1" is 1.34.1.
func opsAccVersionOf(tag string) string {
	if m := opsReleaseTag.FindStringSubmatch(tag); m != nil {
		return m[1] // an operator's: Crunchy's ubi9-6.0.4-0 is 6.0.4
	}
	tag = opsAccBaseOS.ReplaceAllString(tag, "")
	return opsAccVersionIn.FindString(tag)
}

var opsAccBaseOS = regexp.MustCompile(`^(ubi|centos|el)\d+-`)

func opsAccHeadline(c *opsCase, pick string) string {
	var l []string
	add := func(s string) {
		for _, x := range l {
			if x == s {
				return
			}
		}
		l = append(l, s)
	}
	n := 0
	for _, cl := range c.Clusters() {
		if !opsIn(cl.ID, pick) || cl.Obj == nil {
			continue
		}
		n++
		if name := opsAccOperatorNames[cl.Engine]; name != "" {
			add(strings.TrimSpace(name + " " + opsAccVersionOf(cl.Version)))
		}
		if name := opsAccOperatorNames[cl.UnderEngine]; name != "" {
			add(strings.TrimSpace(name + " " + opsAccVersionOf(cl.UnderVersion)))
		}
		db := opsAccVersionOf(cl.DB)
		if db == "" && c.ByRef(cl.Obj) != nil { // the operator chose the image: what it wrote down
			o := c.ByRef(cl.Obj)
			db = firstNonEmpty(o.Str("status.mysql.version"), o.Str("status.mongoVersion"), o.Str("status.pxc.version"), o.Str("status.postgres.version"), o.Str("spec.postgresVersion"))
		}
		if name := opsAccDBNames[firstNonEmpty(cl.UnderEngine, cl.Engine)]; name != "" && db != "" {
			add(name + " " + db)
		}
	}
	if len(l) == 0 && c.M.Deployment != nil && c.M.Deployment.Operator != "" {
		add(strings.TrimSpace(firstNonEmpty(opsAccOperatorNames[c.M.Deployment.Operator], "Operator") + " " + opsAccVersionOf(c.M.Deployment.Version)))
	}
	if n > 1 {
		l = append([]string{fmt.Sprintf("%d clusters", n)}, l...)
	}
	if v := opsAccVersionOf(c.M.Kubernetes); v != "" {
		add("Kubernetes " + v)
	}
	return strings.Join(l, " · ")
}

func opsAccountOf(c *opsCase, pick string) opsAccount {
	probs := c.App.opsProblemsFor(c, pick)
	opsRank(probs)
	return opsAccWriteAccount(opsAccountIn{At: c.At, Serves: opsAccServes(c, pick), Probs: probs,
		Finds:  opsPicked(c.Findings(), pick, func(f *opsFinding) string { return f.Cluster }),
		Checks: opsAccChecksOf(c, pick), Read: opsCoverageOf(c).Read, Operator: len(opsAccOperatorDeps(c, "all")) > 0 || len(c.M.Operators) > 0,
		Headline: opsAccHeadline(c, pick)})
}

// ---------------------------------------------------------------- the seven checks

// opsAccCheck is a tile with what the healthy sentence says of it.
type opsAccCheck struct {
	opsTile
	say   string // "its 3 nodes are Ready"
	blind string // "nodes are not in the capture"
	end   int64  // certificates: the nearest end, ms
	what  string // and which one
}

func opsTilesOf(c *opsCase, pick string) (out []opsTile) {
	for _, k := range opsAccChecksOf(c, pick) {
		out = append(out, k.opsTile)
	}
	return out
}

func opsAccChecksOf(c *opsCase, pick string) []opsAccCheck {
	return opsMemo(c, "checks:"+pick, func() []opsAccCheck {
		return []opsAccCheck{opsAccNodesCheck(c), opsAccWorkloadsCheck(c, pick), opsAccPodsCheck(c, pick), opsAccDBCheck(c, pick),
			opsAccBackupsCheck(c, pick), opsAccCertsCheck(c, pick), opsAccOperatorCheck(c, pick)}
	})
}

func opsAccNewCheck(key, label, tab string) opsAccCheck {
	return opsAccCheck{opsTile: opsTile{Key: key, Label: label, Tab: tab, Tone: "none", Value: "Not in the capture"}}
}

func opsAccNodesCheck(c *opsCase) opsAccCheck {
	k := opsAccNewCheck("nodes", "Nodes", "objects")
	nodes := c.Kind("Node")
	if len(nodes) == 0 {
		k.Hint, k.blind = "the collector could not list them, or did not", "nodes are not in the capture"
		return k
	}
	var gone, tight []string
	for _, n := range nodes {
		name := n.Metadata.Name
		for _, cd := range opsList(n.Get("status.conditions")) {
			typ, st := opsText1(cd["type"]), opsText1(cd["status"])
			switch {
			case typ == "Ready" && st != "True":
				s := name + " not Ready"
				if at := opsMS(opsText1(cd["lastTransitionTime"])); at > 0 {
					s += " since " + opsAccWhen(c, at)
				}
				gone = append(gone, s)
			case strings.HasSuffix(typ, "Pressure") && st == "True":
				tight = append(tight, name+" under "+strings.ToLower(strings.TrimSuffix(typ, "Pressure"))+" pressure")
			}
		}
		if n.Str("spec.unschedulable") == "true" {
			tight = append(tight, name+" cordoned")
		}
	}
	n := len(nodes)
	switch {
	case len(gone) > 0:
		k.Tone, k.Value, k.Hint = "bad", fmt.Sprintf("%d of %d not Ready", len(gone), n), opsAccSomeOf(gone, 1)
	case len(tight) > 0:
		k.Tone, k.Value, k.Hint = "warn", fmt.Sprintf("%d Ready", n), opsAccSomeOf(tight, 1)
	default:
		k.Tone, k.Value, k.Hint = "good", fmt.Sprintf("%d Ready", n), "no pressure reported"
		k.say = "its " + map[bool]string{true: "one node is", false: opsCount(n) + " nodes are"}[n == 1] + " Ready and under no pressure"
	}
	return k
}

func opsAccWorkloadsCheck(c *opsCase, pick string) opsAccCheck {
	k := opsAccNewCheck("workloads", "Workloads", "objects")
	n, pods := 0, 0
	var short []string
	count := func(name string, want, ready int) {
		n++
		pods += want
		if ready < want {
			short = append(short, fmt.Sprintf("%s %d of %d", name, ready, want))
		}
	}
	for _, o := range c.Kind("StatefulSet", "Deployment", "DaemonSet") {
		if !opsIn(c.ClusterOf(o.Ref()), pick) {
			continue
		}
		want, ready := 0.0, 0.0
		if o.Kind == "DaemonSet" {
			want, _ = o.Num("status.desiredNumberScheduled")
			ready, _ = o.Num("status.numberReady")
		} else {
			var ok bool
			if want, ok = o.Num("spec.replicas"); !ok {
				want = 1
			}
			ready, _ = o.Num("status.readyReplicas")
		}
		count(o.Metadata.Name, int(want), int(ready))
	}
	for _, cl := range c.Clusters() { // CloudNativePG runs its instances without a StatefulSet
		if o := c.ByRef(cl.Obj); cl.Engine == "cnpg" && opsIn(cl.ID, pick) {
			want, _ := o.Num("spec.instances")
			ready, _ := o.Num("status.readyInstances")
			count(cl.Obj.Name, int(want), int(ready))
		}
	}
	var paused []string
	for _, s := range opsAccServes(c, pick) {
		if s.Refused != "" && !s.Paused && s.Want > 0 {
			count(s.Name, s.Want, 0) // its workload was never made
		}
		if s.Paused {
			paused = append(paused, s.Name)
		}
	}
	switch {
	case n == 0:
		k.blind = "no workload is in the capture"
	case len(short) > 0:
		k.Tone, k.Value, k.Hint = "bad", fmt.Sprintf("%d of %d short", len(short), n), opsAccSomeOf(short, 1)
	case len(paused) > 0:
		k.Tone, k.Value, k.Hint = "warn", "Paused", opsAccSomeOf(paused, 2)+" scaled to zero on purpose"
	default:
		k.Tone, k.Value, k.Hint = "good", "At full size", fmt.Sprintf("%d %s, %d pods", n, plural(n, "workload", "workloads"), pods)
		k.say = "every workload has the pods it asks for"
	}
	return k
}

// opsAccPodState reads one pod: tone, and a word for what is wrong.
func opsAccPodState(c *opsCase, o *opsObj) (tone, word string) {
	var p k8sPod
	if json.Unmarshal(o.Raw, &p) != nil {
		return "none", ""
	}
	reason, _ := podProblem(p)
	if reason == "" {
		return "good", ""
	}
	at := c.At.UnixMilli()
	began := max(o.Created(), opsMS(o.Str("status.startTime")))
	ready := k8sPodReady(o.k3dRawItem)
	for _, r := range o.Metadata.OwnerReferences {
		if r.Kind != "Job" || p.Status.Phase != "Failed" {
			continue
		}
		for _, other := range c.Kind("Pod") { // a Job that was tried again and worked
			for _, r2 := range other.Metadata.OwnerReferences {
				if r2.Kind == "Job" && r2.Name == r.Name && other.Metadata.Namespace == o.Metadata.Namespace && other.Str("status.phase") == "Succeeded" {
					return "good", "failed before its Job worked"
				}
			}
		}
		return "warn", "failed"
	}
	switch reason {
	case "OOMKilled", "Restarting", "Error":
		if !ready || p.Status.Phase != "Running" {
			if reason == "Restarting" {
				return "bad", "keeps restarting"
			}
			break
		}
		last := int64(0)
		for _, cs := range append(append([]k8sContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...) {
			for _, x := range opsList(o.Get("status.containerStatuses")) {
				if opsText1(x["name"]) == cs.Name {
					last = max(last, opsMS(opsText1(opsAt(x, "lastState.terminated.finishedAt"))))
				}
			}
		}
		// A restart while the pod came up, or days ago, is history: the pod is ready now.
		if reason != "OOMKilled" && last > 0 && (began > 0 && last-began < opCreationWindow.Milliseconds() || at-last > 24*time.Hour.Milliseconds()) {
			return "good", "restarted earlier"
		}
		return "warn", map[bool]string{true: "was killed for memory", false: "restarted"}[reason == "OOMKilled"]
	case "Pending", "ContainersNotReady", "ContainersNotInitialized", "NotReady", "Unready":
		if began > 0 && at-began < 5*time.Minute.Milliseconds() {
			return "warn", "starting"
		}
		if reason != "Pending" {
			reason = "not ready"
		}
	}
	return "bad", reason
}

// opsAccNoted are the pods whose trouble is history or minor: only notes speak of them.
func opsAccNoted(c *opsCase) map[string]bool {
	return opsMemo(c, "accnoted", func() map[string]bool {
		out, worse := map[string]bool{}, map[string]bool{}
		put := func(sev string, refs ...opsRef) {
			for _, r := range refs {
				if r.Kind == "Pod" {
					out[r.NS+"/"+r.Name] = true
					worse[r.NS+"/"+r.Name] = worse[r.NS+"/"+r.Name] || sev != "note"
				}
			}
		}
		explained := map[string]string{} // finding → the severity of its problem
		for _, p := range c.Problems() {
			put(p.Severity, p.Objs...)
			if p.Obj != nil {
				put(p.Severity, *p.Obj)
			}
			for _, id := range p.Explains {
				explained[id] = p.Severity
			}
		}
		for _, f := range c.Findings() {
			if f.Obj != nil {
				put(firstNonEmpty(explained[f.ID], f.Severity), *f.Obj)
			}
		}
		for k := range worse {
			if worse[k] {
				delete(out, k)
			}
		}
		return out
	})
}

func opsAccPodsCheck(c *opsCase, pick string) opsAccCheck {
	k := opsAccNewCheck("pods", "Pods", "objects")
	var bad, warn []string
	good, starting, before, retried, noted := 0, 0, 0, 0, 0
	told := opsAccNoted(c)
	for _, o := range c.Kind("Pod") {
		if !opsIn(c.ClusterOf(o.Ref()), pick) {
			continue
		}
		tone, word := opsAccPodState(c, o)
		noteOf := tone == "warn" && told[o.Metadata.Namespace+"/"+o.Metadata.Name]
		if noteOf {
			tone = "good" // a note says what there is to say about it
			noted++
		}
		switch tone {
		case "bad":
			bad = append(bad, o.Metadata.Name+" "+word)
		case "warn":
			if word == "starting" {
				starting++
			}
			warn = append(warn, o.Metadata.Name+" "+word)
		default:
			if good++; noteOf {
				break
			} else if word == "restarted earlier" {
				before++
			} else if word != "" {
				retried++
			}
		}
	}
	healthy := fmt.Sprintf("%d healthy", good)
	switch {
	case len(bad) > 0:
		k.Tone, k.Value, k.Hint = "bad", fmt.Sprintf("%d failing", len(bad)), opsAccSomeOf(bad, 1)+", "+healthy
	case len(warn) > 0 && starting == len(warn):
		k.Tone, k.Value, k.Hint = "warn", fmt.Sprintf("%d starting", starting), healthy
	case len(warn) > 0:
		k.Tone, k.Value, k.Hint = "warn", fmt.Sprintf("%d to look at", len(warn)), opsAccSomeOf(warn, 1)+", "+healthy
	case good > 0:
		k.Tone, k.Value, k.Hint = "good", "All healthy", fmt.Sprintf("%d %s", good, plural(good, "pod", "pods"))
		k.say = "no pod has restarted"
		if before > 0 {
			k.Hint += fmt.Sprintf(", %d restarted earlier", before)
			k.say = "every pod is ready"
		}
		if noted > 0 {
			k.Hint += fmt.Sprintf(", %d with a note", noted)
			k.say = "every pod it needs is ready"
		}
		if retried > 0 {
			k.Hint += fmt.Sprintf(", %d of Jobs that worked when tried again", retried)
		}
	default:
		k.blind = "no pod is in the capture"
	}
	return k
}

var opsAccToneRank = map[string]int{"bad": 3, "warn": 2, "good": 1}

// opsAccDBCheck is the engine's own view: what the pods say is in the other tiles.
// opsAccShort is the first statement of a sentence or more.
func opsAccShort(s string) string {
	for _, end := range []string{". ", "; "} {
		s, _, _ = strings.Cut(s, end)
	}
	return opsAccLower(strings.TrimRight(s, "."))
}

func opsAccDBCheck(c *opsCase, pick string) opsAccCheck {
	k := opsAccNewCheck("database", "Database", "database")
	var worst *opsDBView
	n := 0
	for _, v := range c.DB() {
		if v == nil || !opsIn(v.Cluster, pick) {
			continue
		}
		if n++; worst == nil || opsAccToneRank[v.Tone] > opsAccToneRank[worst.Tone] {
			worst = v
		}
	}
	if worst == nil || worst.Tone == "none" || worst.Tone == "" {
		k.Value = "Not read"
		k.Hint, k.blind = "no summary or log in the capture says it", "the database's own state is not in the capture"
		if worst != nil && worst.Note != "" {
			k.Hint = opsAccLower(strings.TrimRight(worst.Note, "."))
		}
		return k
	}
	good, all, primary := 0, 0, ""
	var off []string
	for _, m := range worst.Members {
		if r := strings.ToLower(m.Role); r == "mongos" || strings.Contains(r, "proxy") {
			continue
		}
		all++
		if m.Tone == "good" {
			good++
			if r := strings.ToLower(m.Role); strings.Contains(r, "primary") || strings.Contains(r, "leader") {
				primary = m.Name
			}
			continue
		}
		off = append(off, strings.TrimSpace(m.Name+" "+firstNonEmpty(m.State, "not known")))
	}
	k.Tone = worst.Tone
	switch {
	case all == 0:
		k.Value = map[string]string{"good": "Serving", "warn": "Needs a look", "bad": "Not serving"}[k.Tone]
	case good == 0 && k.Tone == "bad":
		k.Value = "Not serving"
	case worst.Engine == "pxc" && good > 0:
		k.Value = fmt.Sprintf("Primary, %d of %d", good, all)
	default:
		k.Value = fmt.Sprintf("%d of %d serving", good, all)
	}
	switch {
	case len(off) > 0:
		k.Hint = opsAccSomeOf(off, 1)
	case primary != "":
		k.Hint = primary + " leads"
	default:
		k.Hint = opsAccShort(worst.Lead)
	}
	if n > 1 && worst.Title != "" && k.Tone != "good" {
		k.Hint = worst.Title + ": " + k.Hint
	}
	if k.Tone == "good" {
		k.say = "the database itself agrees"
	}
	return k
}

// opsAccHasSchedule: backups are set to run by themselves.
func opsAccHasSchedule(c *opsCase, cl opsCluster) bool {
	o := c.ByRef(cl.Obj)
	for _, p := range []string{"spec.backup.schedule", "spec.backup.tasks", "spec.backup.schedules"} {
		for _, x := range opsList(o.Get(p)) {
			if e := opsText1(x["enabled"]); e != "false" {
				return true
			}
		}
	}
	for _, r := range opsList(o.Get("spec.backups.pgbackrest.repos")) {
		if m, _ := r["schedules"].(map[string]any); len(m) > 0 {
			return true
		}
	}
	for _, s := range c.Kind("ScheduledBackup") {
		if c.ClusterOf(s.Ref()) == cl.ID {
			return true
		}
	}
	return false
}

// opsAccRunsOf are a cluster's backup runs: the Backups part's, or the resources as the first parser read them.
func opsAccRunsOf(c *opsCase, cl opsCluster) (runs []opsBackupRun, newest *opsRestorePoint) {
	v := c.Backups()
	if v != nil {
		for i := range v.Newest {
			if v.Newest[i].Cluster == cl.ID {
				newest = &v.Newest[i]
			}
		}
		for _, r := range v.Runs {
			if r.Cluster == cl.ID && !r.Restore {
				runs = append(runs, r)
			}
		}
		if len(v.Runs) > 0 || newest != nil {
			return runs, newest
		}
	}
	for _, b := range c.M.Backups {
		ref := opsRef{Kind: b.Kind, NS: b.Namespace, Name: b.Name}
		if b.Restore || c.ClusterOf(&ref) != cl.ID {
			continue
		}
		r := opsBackupRun{Obj: ref, Cluster: cl.ID, Said: b.State, Start: opsMS(b.Started), End: opsMS(b.Completed), State: "unknown"}
		switch s := strings.ToLower(b.State); {
		case backupFailed(s):
			r.State = "failed"
		case s == "ready" || s == "succeeded" || s == "completed":
			r.State = "succeeded"
		case backupRunning(s):
			r.State = "running"
		}
		runs = append(runs, r)
	}
	return runs, nil
}

func opsAccBackupsCheck(c *opsCase, pick string) opsAccCheck {
	at := c.At.UnixMilli()
	one := func(cl opsCluster) opsAccCheck {
		k := opsAccNewCheck("backups", "Backups", "backups")
		runs, newest := opsAccRunsOf(c, cl)
		var good, lastEnd int64
		failed, running, held := false, false, ""
		for _, r := range runs {
			when := max(r.Start, r.End)
			switch r.State {
			case "unknown", "missed", "":
				if r.Said != "" && held == "" { // Suspended, Requested …
					held = r.Obj.Name + " is " + r.Said
				}
			case "running":
				running = true
			case "succeeded", "failed":
				if r.State == "succeeded" {
					good = max(good, when)
				}
				if when >= lastEnd {
					lastEnd, failed = when, r.State == "failed"
				}
			}
		}
		if newest != nil && newest.At > 0 {
			good = max(good, newest.At)
		}
		// What the Backups tab says when nothing can be restored, said here too.
		if newest != nil && newest.At == 0 && good == 0 {
			_, why, _ := strings.Cut(strings.TrimRight(newest.Text, "."), ": ")
			word := map[bool]string{true: "Held up"}[strings.Contains(why, "held up")]
			if word == "" && strings.Contains(why, "failed") {
				word = "Failing"
			}
			if newest.Tone == "none" {
				k.Value, k.Hint, k.blind = "Not known", why, "the list of backups is not in the capture"
				return k
			}
			if word != "" {
				k.Tone, k.Value, k.Hint = newest.Tone, word, why
				return k
			}
		}
		lastGood := "none has succeeded"
		if good > 0 {
			lastGood = "last good " + opsAccWhen(c, good)
		}
		switch {
		case failed:
			k.Tone, k.Value, k.Hint = "bad", "Failing", lastGood
		case good > 0:
			k.Tone, k.Value, k.Hint = "good", opsAccUpper(strings.Replace(opsSpan(at-good), "less than a minute", "under a minute", 1)+" old", "_"), lastGood
			k.say = "the newest backup is from " + opsAccWhen(c, good)
			if running {
				k.Hint += ", one running now"
			}
			if newest != nil && (newest.Tone == "bad" || newest.Tone == "warn") {
				if strings.HasPrefix(newest.Why, "No schedule ") && !strings.Contains(newest.Why, ". ") {
					// As with no backup at all: a setting to look at, not a fault.
					k.Hint += ", no schedule"
					k.say += ", with no schedule for the next"
				} else {
					k.Tone, k.say = newest.Tone, ""
					if newest.Why != "" {
						k.Hint = opsAccShort(newest.Why)
					}
				}
			} else if newest == nil && opsAccHasSchedule(c, cl) && at-good > 8*24*time.Hour.Milliseconds() {
				k.Tone, k.say = "warn", ""
			}
		case running:
			k.Tone, k.Value, k.Hint = "warn", "First one running", "none has succeeded yet"
		case held != "":
			k.Tone, k.Value, k.Hint = "warn", "None finished", held
		case opsAccHasSchedule(c, cl):
			began := opsAccServeOf(c, cl).Began
			k.Value, k.Hint, k.blind = "None yet", "a schedule is set", "no backup has run yet, though a schedule is set"
			if began > 0 && at-began > 25*time.Hour.Milliseconds() || newest != nil && newest.Tone == "bad" {
				k.Tone, k.Hint = "bad", "a schedule is set and nothing has run"
			}
		case cl.Obj != nil:
			k.Value, k.Hint, k.blind = "None set up", "no schedule and no backup in the capture", "no backup is set up"
		}
		return k
	}
	var worst *opsAccCheck
	n := 0
	for _, cl := range c.Clusters() {
		if !opsIn(cl.ID, pick) || cl.Obj == nil {
			continue
		}
		k := one(cl)
		n++
		if worst != nil && opsAccToneRank[worst.Tone] >= opsAccToneRank[k.Tone] {
			continue
		}
		if k.Tone != "good" && k.Hint != "" {
			k.what = cl.Obj.Name
		}
		worst = &k
	}
	if worst == nil {
		return opsAccNewCheck("backups", "Backups", "backups")
	}
	if n > 1 && worst.what != "" && worst.Tone != "none" {
		worst.Hint = worst.what + ": " + worst.Hint
	}
	if n > 1 && worst.say != "" {
		worst.say = "" // one cluster's newest backup says nothing of the others
	}
	return *worst
}

// opsAccNameCluster is the cluster a Secret's name belongs to: the longest cluster name it begins with.
func opsAccNameCluster(c *opsCase, ns, name string) string {
	id, best, n := "", "", 0
	for _, cl := range c.Clusters() {
		if cl.NS != ns {
			continue
		}
		n++
		if cl.Obj != nil && len(cl.Obj.Name) > len(best) && (name == cl.Obj.Name || strings.HasPrefix(name, cl.Obj.Name+"-")) {
			id, best = cl.ID, cl.Obj.Name
		}
	}
	if id == "" && n == 1 {
		return c.ClusterOf(&opsRef{Kind: "Secret", NS: ns, Name: name})
	}
	return id
}

func opsAccCertsOf(c *opsCase) (out []opsCertRow) {
	if v := c.Security(); v != nil && len(v.Certs) > 0 {
		return v.Certs
	}
	for _, x := range c.M.Certs {
		t, err := time.Parse("Jan _2 15:04:05 2006 MST", x.NotAfter)
		if err != nil {
			continue
		}
		cl := opsAccNameCluster(c, x.Namespace, x.Secret)
		r := opsCertRow{Secret: x.Secret, NS: x.Namespace, Entry: x.Entry, Subject: x.Subject, Issuer: x.Issuer, NotAfter: t.UnixMilli(), Cluster: cl, Tone: "good"}
		r.Days = int(t.Sub(c.At).Hours() / 24)
		soon := 30
		if k := c.Cluster(cl); k != nil && k.Engine == "cnpg" {
			soon = 7 // it renews its own a week before the end
		}
		switch {
		case !t.After(c.At):
			r.Tone = "bad"
		case r.Days <= soon:
			r.Tone = "warn"
		}
		out = append(out, r)
	}
	return out
}

func opsAccCertsCheck(c *opsCase, pick string) opsAccCheck {
	k := opsAccNewCheck("certificates", "Certificates", "security")
	var first *opsCertRow
	certs := opsAccCertsOf(c)
	n := 0
	for i := range certs {
		r := &certs[i]
		if r.NotAfter == 0 || isSystemNamespace(r.NS) || !opsIn(r.Cluster, pick) {
			continue
		}
		n++
		if first == nil || opsAccToneRank[r.Tone] > opsAccToneRank[first.Tone] || r.Tone == first.Tone && r.NotAfter < first.NotAfter {
			first = r
		}
	}
	if first == nil {
		k.Hint, k.blind = "TLS off, or not collected", "no certificate is in the capture"
		return k
	}
	k.Tone, k.end, k.what = first.Tone, first.NotAfter, first.Secret
	switch left := first.NotAfter - c.At.UnixMilli(); {
	case left > 100*365*24*time.Hour.Milliseconds():
		k.Value, k.Hint, k.say = "No end date", first.Secret+" is made to last until "+time.UnixMilli(first.NotAfter).UTC().Format("2006"), "its certificates have no real end date"
		k.end = 0
	case left <= 0:
		k.Value, k.Hint = "Expired", first.Secret+" on "+opsAccDay(c.At, first.NotAfter)
	default:
		k.Value, k.Hint = opsSpan(left), first.Secret+" ends first, "+opsAccDay(c.At, first.NotAfter)
		if k.Tone != "good" && first.Renewal != "" {
			k.Hint = opsAccLower(strings.TrimRight(first.Renewal, "."))
		}
		if k.Tone == "good" {
			k.say = "its certificates hold until " + opsAccDay(c.At, first.NotAfter)
			if n == 1 {
				k.say = "its certificate holds until " + opsAccDay(c.At, first.NotAfter)
			}
		}
	}
	return k
}

// opsAccOperatorDeps are the operators' Deployments: those that manage the picked cluster when that is known.
func opsAccOperatorDeps(c *opsCase, pick string) (out []*opsObj) {
	var all []*opsObj
	for _, d := range c.Kind("Deployment") {
		if !opsIsOperator(d) || strings.HasPrefix(d.Metadata.Name, "cert-manager") {
			continue
		}
		all = append(all, d)
		for _, o := range c.To(d, edgeManages) {
			if r := o.Ref(); c.ClusterOf(r) == pick {
				out = append(out, d)
				break
			}
		}
	}
	if len(out) == 0 {
		return all
	}
	return out
}

var opsAccLogTime = regexp.MustCompile(`\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(\.\d+)?Z?`)

func opsAccOperatorCheck(c *opsCase, pick string) opsAccCheck {
	k := opsAccNewCheck("operator", "Operator", "operator")
	deps := opsAccOperatorDeps(c, pick)
	mine := func(pod string) bool {
		for _, d := range deps {
			if strings.HasPrefix(pod, d.Metadata.Name+"-") {
				return true
			}
		}
		return len(deps) == 0
	}
	at := c.At.UnixMilli()
	const lately = int64(5 * time.Minute / time.Millisecond) // a retry comes back sooner than this
	for _, d := range deps {                                 // not running beats anything it wrote
		want, ok := d.Num("spec.replicas")
		ready, _ := d.Num("status.readyReplicas")
		switch {
		case ok && want == 0:
			k.Tone, k.Value, k.Hint = "bad", "Switched off", d.Metadata.Name+" is scaled to zero"
			return k
		case ready == 0:
			k.Tone, k.Value, k.Hint = "bad", "Not running", d.Metadata.Name+" has no ready pod"
			return k
		}
	}
	states := []string{}
	for _, cl := range c.Clusters() {
		if opsIn(cl.ID, pick) && cl.Obj != nil && !opsAccStateFine(cl.State) {
			said := "calls " + cl.Obj.Name + " " + cl.State
			if strings.Contains(cl.State, " ") {
				said = "says of " + cl.Obj.Name + ": " + opsAccLower(cl.State)
			}
			states = append(states, said)
		}
	}
	fine := func(hint string) {
		k.Tone, k.Value, k.Hint = "good", "Healthy", hint
		k.say = "the operator reports no error"
	}
	var worst *opsOperatorOne
	if v := c.OperatorView(); v != nil {
		for i := range v.Operators {
			o := &v.Operators[i]
			if o.Obj != nil && !mine(o.Obj.Name) {
				continue
			}
			if worst == nil || opsAccToneRank[o.Tone] > opsAccToneRank[worst.Tone] {
				worst = o
			}
		}
	}
	var last, first int64
	count := 0
	switch {
	case worst != nil:
		for _, g := range worst.Groups {
			if g.Level == "error" && opsIn(g.Cluster, pick) && g.Last > last {
				last, first, count = g.Last, g.First, g.Count
			}
		}
		k.Tone = worst.Tone
		if worst.Tone == "good" {
			fine("no error in its log")
			if last > 0 {
				k.Hint, k.say = "no error since "+opsAccWhen(c, last), "the operator has logged no error since "+opsAccWhen(c, last)
			}
		}
	default:
		found := false
		for _, o := range c.M.Operators {
			if !mine(o.Pod) {
				continue
			}
			found = true
			for _, g := range o.Groups {
				if g.Level != "error" {
					continue
				}
				if t, err := time.Parse(time.RFC3339Nano, strings.TrimSuffix(strings.Replace(opsAccLogTime.FindString(g.Last), " ", "T", 1), "Z")+"Z"); err == nil && t.UnixMilli() > last {
					last, count = t.UnixMilli(), g.Count
				}
			}
		}
		switch {
		case !found && len(deps) == 0:
			k.blind = "no operator is in the capture"
			return k
		case !found:
			k.Tone, k.Value, k.Hint, k.blind = "none", "Running", "its log is not in the capture", "the operator's log is not in the capture"
		case last == 0:
			fine("no error in its log")
		case at-last > lately || len(states) == 0:
			fine("no error since " + opsAccWhen(c, last))
			k.say = "the operator has logged no error since " + opsAccWhen(c, last)
		default:
			k.Tone = "warn"
		}
	}
	if k.Tone == "bad" || k.Tone == "warn" {
		switch {
		case last > 0 && at-last <= lately && count > 1:
			k.Value, k.Hint = "Retrying", "same error, last at "+opsAccWhen(c, last)
			if first > 0 && first < last {
				k.Hint = "same error since " + opsAccWhen(c, first)
			}
		case last > 0:
			k.Value, k.Hint = "Errors", "last at "+opsAccWhen(c, last)
		case worst != nil && worst.Restarts > 0 && k.Tone == "warn":
			k.Value, k.Hint = "Restarted", whyTimes(worst.Restarts)+", no error in its log"
		case worst != nil:
			k.Value, k.Hint = "Needs a look", opsAccShort(worst.Lead)
		}
	}
	if len(states) > 0 {
		if k.say = ""; k.Tone == "good" || k.Tone == "none" {
			k.Tone, k.Value, k.Hint = "warn", "Not done yet", opsAccSomeOf(states, 1)
		}
	}
	return k
}

// ---------------------------------------------------------------- the folds

func opsFoldsOf(c *opsCase, pick string) []opsFold {
	probs := c.App.opsProblemsFor(c, pick)
	finds := opsPicked(c.Findings(), pick, func(f *opsFinding) string { return f.Cluster })
	lints := opsPicked(c.Lints(), pick, func(l opsLint) string { return l.Cluster })
	out := opsAccListFolds(probs, finds, lints)
	if f := opsAccStartupFold(c, pick); f != nil {
		out = append(out, *f)
	}
	if f := opsAccHealthyFold(c, pick); f != nil {
		out = append(out, *f)
	}
	return out
}

// opsAccListFolds are what no problem explains, the settings worth a look, and what was set aside.
func opsAccListFolds(probs []*opsProblem, finds []*opsFinding, lints []opsLint) (out []opsFold) {
	explained := map[string]bool{}
	aside := opsFold{Key: "aside"}
	for _, p := range probs {
		for _, id := range p.Explains {
			explained[id] = true
		}
		if p.Aside != nil {
			who := p.Aside.By
			if t := opsMS(p.Aside.At); t > 0 {
				who = strings.TrimSpace(who + " " + time.UnixMilli(t).UTC().Format("2 Jan 2006"))
			}
			aside.IDs = append(aside.IDs, p.ID)
			line := strings.TrimRight(p.Title, ".") + ": " + p.Aside.Reason
			if who != "" {
				line += " (" + who + ")"
			}
			aside.Lines = append(aside.Lines, line)
		}
	}
	loose := opsFold{Key: "unexplained"}
	notes := 0
	rank := slices.Clone(finds)
	sort.SliceStable(rank, func(i, j int) bool { return opsSeverityRank[rank[i].Severity] < opsSeverityRank[rank[j].Severity] })
	for _, f := range rank {
		if explained[f.ID] || f.Group == "collector" || f.Group == "lint" && len(lints) > 0 {
			continue
		}
		if f.Severity == "note" {
			notes++
		}
		loose.IDs = append(loose.IDs, f.ID)
		loose.Lines = append(loose.Lines, strings.TrimRight(f.Title, "."))
	}
	lint := opsFold{Key: "lint"}
	for _, l := range lints {
		if l.Prob != "" {
			continue
		}
		lint.IDs = append(lint.IDs, l.ID)
		lint.Lines = append(lint.Lines, strings.TrimRight(l.Title, "."))
	}
	put := func(f opsFold, one, many string) {
		if n := len(f.Lines); n > 0 {
			f.Label = fmt.Sprintf("%d %s", n, plural(n, one, many))
			f.Text = opsAccDots(f.Lines, 4)
			out = append(out, f)
		}
	}
	put(loose, "finding not explained", "findings not explained")
	if n := len(loose.Lines) - notes; notes > 0 {
		out[0].Label = fmt.Sprintf("%d %s", notes, plural(notes, "note", "notes"))
		if n > 0 {
			out[0].Label = fmt.Sprintf("%d %s not explained, %d %s", n, plural(n, "finding", "findings"), notes, plural(notes, "note", "notes"))
		}
	}
	put(lint, "setting worth a look", "settings worth a look")
	put(aside, "problem set aside", "problems set aside")
	return out
}

// opsAccDots joins short lines on one, repeated ones once, and counts what is left out.
func opsAccDots(l []string, limit int) string {
	n, order := map[string]int{}, []string{}
	for _, x := range l {
		if n[x]++; n[x] == 1 {
			order = append(order, x)
		}
	}
	more := 0
	if len(order) > limit+1 {
		for _, x := range order[limit:] {
			more += n[x]
		}
		order = order[:limit]
	}
	for i, x := range order {
		if n[x] > 1 {
			order[i] = fmt.Sprintf("%s (%d times)", x, n[x])
		}
	}
	s := strings.Join(order, " · ")
	if more > 0 {
		s += fmt.Sprintf(" · %d more", more)
	}
	return s
}

// opsAccStartupFold is what a first start always logs, folded by opFoldCreation.
func opsAccStartupFold(c *opsCase, pick string) *opsFold {
	if c.M.Logs == nil || len(c.M.Logs.startup) == 0 {
		return nil
	}
	b := c.Logs()
	f := &opsFold{Key: "startup", Label: "Start-up, folded"}
	lines := map[int]bool{}
	for _, x := range c.M.Logs.startup {
		// A finding of another cluster's logs is told there.
		here := len(x.Sources) == 0
		for _, s := range x.Sources {
			if s < 0 || s >= len(b.Sources) {
				continue
			}
			p := strings.Split(c.LogFile(b.Sources[s].Name), "/")
			here = here || len(p) < 3 || opsIn(c.ClusterOf(&opsRef{Kind: "Pod", NS: p[0], Name: p[1]}), pick)
		}
		if !here {
			continue
		}
		for _, n := range x.Events {
			lines[n] = true
		}
		f.Lines = append(f.Lines, strings.TrimRight(x.Title, "."))
	}
	if len(f.Lines) == 0 {
		return nil
	}
	n, what := len(lines), "line"
	if n == 0 {
		n, what = len(f.Lines), "note"
	}
	from := "from the cluster's creation"
	if c.M.Logs.beganByLog {
		from = "from the first bootstrap"
	}
	f.Text = fmt.Sprintf("%d %s %s at %s %s as normal creation", n, plural(n, what, what+"s"), from, opsAccWhen(c, c.M.Logs.began.UnixMilli()), plural(n, "reads", "read"))
	return f
}

var opsAccEngineShort = map[string]string{"pxc": "PXC", "ps": "MySQL", "psmdb": "MongoDB", "pg": "PostgreSQL", "pgo": "PostgreSQL", "cnpg": "PostgreSQL", "everest": "Database"}

// opsAccHealthyFold says what is fine, in one line.
func opsAccHealthyFold(c *opsCase, pick string) *opsFold {
	var l []string
	serves := opsAccServes(c, pick)
	for _, s := range serves {
		in := ""
		if len(serves) > 1 {
			in = s.Name + " "
		}
		if s.Want > 0 && s.serving() >= s.Want && s.Lead == "" && !s.Paused {
			l = append(l, fmt.Sprintf("%s%s %d of %d", in, firstNonEmpty(opsAccEngineShort[firstNonEmpty(s.Cluster.UnderEngine, s.Cluster.Engine)], "database"), s.serving(), s.Want))
		}
		for _, f := range s.Fronts {
			if f.Ready >= f.Want {
				l = append(l, fmt.Sprintf("%s%s %d of %d", in, f.Name, f.Ready, f.Want))
			}
		}
	}
	// The PMM client, the images and the claims, over what is picked.
	members, pmm := 0, 0
	images := map[string]map[string]bool{}
	for _, o := range c.Kind("Pod") {
		id := c.ClusterOf(o.Ref())
		if id == "" || !opsIn(id, pick) {
			continue
		}
		p, ok := k8sDBPodOf(o.k3dRawItem)
		if !ok {
			continue
		}
		if opsAccIsMember(p.kind) {
			members++
			for _, cs := range opsList(o.Get("status.containerStatuses")) {
				if opsText1(cs["name"]) == "pmm-client" && opsText1(cs["ready"]) == "true" {
					pmm++
				}
			}
		}
		for _, ct := range opsList(o.Get("spec.containers")) {
			key := id + "/" + p.kind + p.proxy + "/" + opsText1(ct["name"])
			if images[key] == nil {
				images[key] = map[string]bool{}
			}
			images[key][opsText1(ct["image"])] = true
		}
	}
	if members > 0 && pmm == members {
		l = append(l, "PMM client on every database pod")
	}
	claims, bound := 0, 0
	for _, o := range c.Kind("PersistentVolumeClaim") {
		if opsIn(c.ClusterOf(o.Ref()), pick) {
			if claims++; o.Str("status.phase") == "Bound" {
				bound++
			}
		}
	}
	if claims > 0 && bound == claims {
		l = append(l, fmt.Sprintf("storage bound, %d %s", claims, plural(claims, "claim", "claims")))
	}
	same := len(images) > 0
	for _, v := range images {
		same = same && len(v) == 1
	}
	if same {
		l = append(l, "every member of a part on the same image")
	}
	for _, k := range opsAccChecksOf(c, pick) {
		if k.Tone != "good" {
			continue
		}
		switch k.Key {
		case "nodes":
			l = append(l, plural(len(c.Kind("Node")), "node Ready", "nodes Ready"))
		case "backups":
			l = append(l, "newest backup "+opsAccLower(k.Value))
		case "certificates":
			if k.end == 0 {
				l = append(l, "certificates without an end date")
			} else {
				l = append(l, "certificates good for "+k.Value)
			}
		case "operator":
			l = append(l, "operator without errors")
		}
	}
	if len(l) == 0 {
		return nil
	}
	return &opsFold{Key: "healthy", Label: "Healthy", Text: strings.Join(l, " · "), Lines: l}
}
