package main

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
)

// opsapi.go: the Overview, put together from the parts. Each tab's own endpoint is in its part's file,
// and in opsRoutes there.

// opsPicked filters the problems and findings to a cluster.
func opsPicked[T any](l []T, pick string, of func(T) string) []T {
	out := []T{}
	for _, x := range l {
		if opsIn(of(x), pick) {
			out = append(out, x)
		}
	}
	return out
}

// Problems with their marks, for one cluster: what every surface shows. A problem that was set aside
// keeps its place in the list with Aside filled.
func (a *App) opsProblemsFor(c *opsCase, pick string) []*opsProblem {
	marks := map[string]*opsMark{}
	if a != nil {
		for _, m := range a.opsMarks(c) {
			marks[m.Sig] = &m
		}
	}
	out := []*opsProblem{}
	for _, p := range c.Problems() {
		if !opsIn(p.Cluster, pick) {
			continue
		}
		q := *p
		q.Aside = marks[p.Sig]
		out = append(out, &q)
	}
	return out
}

var opsSeverityRank = map[string]int{"critical": 0, "warning": 1, "note": 2}
var opsStakeRank = map[string]int{opsStakeData: 0, opsStakeDown: 1, opsStakeRedundancy: 2, opsStakeDeadline: 3, opsStakeHygiene: 4}

// opsRank orders problems: still happening, then what is at stake, then how bad, then age.
// opsStakeOrder puts what takes a member of the database down before backups that cannot be made: the
// data is there while a member holds it. Data that is damaged, or half restored, stays first.
func opsStakeOrder(p *opsProblem) int {
	if p.Stake == opsStakeData && p.backups {
		return 2*opsStakeRank[opsStakeRedundancy] + 1
	}
	if p.Stake == opsStakeRedundancy && p.Severity != "critical" { // a warning does not stand above what is critical
		return 2 * opsStakeRank[opsStakeDeadline]
	}
	return 2 * opsStakeRank[p.Stake]
}

func opsRank(l []*opsProblem) {
	sort.SliceStable(l, func(i, j int) bool {
		a, b := l[i], l[j]
		switch {
		case a.Now != b.Now:
			return a.Now
		case opsStakeOrder(a) != opsStakeOrder(b):
			return opsStakeOrder(a) < opsStakeOrder(b)
		case opsSeverityRank[a.Severity] != opsSeverityRank[b.Severity]:
			return opsSeverityRank[a.Severity] < opsSeverityRank[b.Severity]
		case a.Stake == opsStakeDown && a.held != b.held: // what holds more members down is why nobody serves
			return a.held > b.held
		case (a.Since == 0) != (b.Since == 0):
			return a.Since != 0
		}
		return a.Since < b.Since
	})
}

func (a *App) opsReport(c *opsCase, pick string) *opsReport {
	r := &opsReport{Src: c.Src, Dump: c.Dump, CapturedAt: c.At.UnixMilli(), Clusters: c.Clusters(), Cluster: pick, Name: c.M.Source}
	if c.Dump != nil {
		r.Name = c.Dump.label()
		if c.Dump.Note != "" {
			r.Name = c.Dump.Note
		}
	}
	r.Problems = a.opsProblemsFor(c, pick)
	if a != nil {
		a.opsSeenIn(c, r.Problems)
		r.Aside = a.opsMarks(c)
	}
	opsKnownIn(c, r.Problems)
	r.Findings = opsPicked(c.Findings(), pick, func(f *opsFinding) string { return f.Cluster })
	r.Account, r.Tiles, r.Folds = opsAccountOf(c, pick), opsTilesOf(c, pick), opsFoldsOf(c, pick)
	r.Coverage, r.Missing = opsCoverageOf(c), c.Missing()
	r.Nodes, r.NodesNote = opsNodesOf(c, pick)
	for _, v := range c.DB() {
		if opsIn(v.Cluster, pick) {
			r.DB = v
			break
		}
	}
	lints := opsPicked(c.Lints(), pick, func(l opsLint) string { return l.Cluster })
	r.Counts = map[string]int{"lint": len(lints), "objects": len(c.Objs), "files": len(c.Files), "certs": len(c.Security().Certs), "runs": len(c.Backups().Runs)}
	// Nothing is null in the answer.
	r.Clusters, r.Tiles, r.Folds, r.Nodes, r.Missing = opsSome(r.Clusters), opsSome(r.Tiles), opsSome(r.Folds), opsSome(r.Nodes), opsSome(r.Missing)
	return r
}

func opsSome[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}

func (a *App) handleOpsRead(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	rep := a.opsReport(c, c.opsPick(r))
	rep.HasLogs = len(c.M.logInputs) > 0
	writeJSON(w, http.StatusOK, rep)
}

// handleOpsLogs gives the capture's logs to Log Summary and answers with their id there. Only on asking:
// each bundle is one more in the list of that page.
func (a *App) handleOpsLogs(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	id := c.logBundle()
	if id == "" {
		writeErr(w, http.StatusNotFound, "there are no logs in this capture that Log Summary can read")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

// logBundle registers the capture's logs with Log Summary, once, and gives their id there.
func (c *opsCase) logBundle() string {
	return opsMemo(c, "logbundle", func() string {
		if len(c.M.logInputs) == 0 {
			return ""
		}
		origin, stack, name := "upload", int64(0), c.Src
		if c.Dump != nil {
			name, stack = c.Dump.label(), c.Dump.StackID
			if c.Dump.UploadedAt == "" {
				origin = "node"
			}
		}
		return lsNewBundle("Operator Summary · "+name, origin, stack, "", c.M.logInputs).ID
	})
}

// opsProblem is one problem by its id, with its marks: ?problem=.
func (a *App) opsProblemByID(c *opsCase, id string) *opsProblem {
	l := a.opsProblemsFor(c, "all")
	if i := slices.IndexFunc(l, func(p *opsProblem) bool { return p.ID == id }); i >= 0 {
		return l[i]
	}
	return nil
}

func (a *App) handleOpsProblem(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	p := a.opsProblemByID(c, r.URL.Query().Get("id"))
	if p == nil {
		writeErr(w, http.StatusNotFound, "that problem is not in this capture")
		return
	}
	a.opsSeenIn(c, []*opsProblem{p})
	opsKnownIn(c, []*opsProblem{p})
	writeJSON(w, http.StatusOK, map[string]any{"problem": p, "findings": opsPicked(c.Findings(), "all", func(f *opsFinding) string { return "" })})
}

// opsRoutes are the endpoints of every part, for api_routes.go. A part appends its own from its file:
//
//	func init() { opsRoutes = append(opsRoutes, apiRoute{Method: "GET", Path: "/api/opsummary/files", …}) }
var opsRoutes = []apiRoute{
	{Method: "GET", Path: "/api/opsummary/read", Group: gOpSum, Handler: m((*App).handleOpsRead),
		Summary: "What a kept capture says: the account, the seven checks, the problems with their evidence, and what the capture cannot tell. ?src=dump:<id>, ?cluster=."},
	{Method: "GET", Path: "/api/opsummary/problem", Group: gOpSum, Handler: m((*App).handleOpsProblem),
		Summary: "One problem of a capture, with its steps, evidence, other readings and what to do: ?src=, ?id=."},
	{Method: "GET", Path: "/api/opsummary/logs", Group: gOpSum, Handler: m((*App).handleOpsLogs),
		Summary: "Give the logs of a capture to Log Summary: ?src=. Answers with the bundle's id there, the same one on every call."},
}

var _ = fmt.Sprint
