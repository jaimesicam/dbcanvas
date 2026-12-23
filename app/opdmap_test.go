package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// opdMapRelease is the functions of one operator release that the map and the recipes name, read out
// of its source: testdata/opdmap/<operator>-<version>.tsv (function, file:line, parameters).
type opdMapRelease struct {
	op, ver string
	fns     map[string]*opdFunc
	args    map[string]string
}

func opdReleases(t *testing.T) (out []opdMapRelease) {
	files, _ := filepath.Glob("testdata/opdmap/*.tsv")
	if len(files) < 7 {
		t.Fatalf("only %d releases in testdata/opdmap", len(files))
	}
	for _, f := range files {
		op, ver, _ := strings.Cut(strings.TrimSuffix(filepath.Base(f), ".tsv"), "-")
		r := opdMapRelease{op, ver, map[string]*opdFunc{}, map[string]string{}}
		b, _ := os.ReadFile(f)
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			c := append(strings.Split(l, "\t"), "")
			file, line, _ := strings.Cut(c[1], ":")
			r.fns[c[0]] = &opdFunc{Spec: c[0], File: file, Line: len(line)}
			r.args[c[0]] = c[2]
		}
		out = append(out, r)
	}
	return out
}

// find is what the source index does with a path in front of the package.
func (r opdMapRelease) find(spec string) (*opdFunc, bool) {
	if strings.HasPrefix(spec, "github.com/percona/percona-postgresql-operator/") && !strings.Contains(spec, "/v"+r.ver[:1]+"/") {
		return nil, true
	}
	return r.fns[opdNoPath(spec)], true
}

func opdNoPath(spec string) string { return spec[strings.LastIndex(spec, "/")+1:] }

// The newest release of each operator is whole; an older one misses only what came after it.
var opdNotYet = map[string][]string{
	"ps-1.0.0":     {"passwordsPropagated?", "reconcileCustomUsers", "reconcileMySQLAutoConfig?", "reconcileMySQLConfig", "switchOverAndWait", "tryAcquireLease", "handleSuspend", "reconcilePITRJob", "CanBackup", "deletePodAndWait?"},
	"psmdb-1.22.0": {"reconcileExternalSnapshotRestore"},
	"pg-2.8.2":     {"reconcileLogicalReplicas"},
}

func TestOpdMapResolves(t *testing.T) {
	for _, r := range opdReleases(t) {
		missing := []string{}
		var walk func(steps []opdStep)
		ids := map[string]bool{}
		walk = func(steps []opdStep) {
			for _, s := range steps {
				if s.Name == "" || s.Func == "" || s.From != "curated" || (s.File == "") != (s.Why != "") {
					t.Errorf("%s-%s: %+v", r.op, r.ver, s)
				}
				if ids[s.ID] {
					t.Errorf("%s-%s: the id %s is there twice", r.op, r.ver, s.ID)
				}
				ids[s.ID] = true
				if s.Why != "" {
					missing = append(missing, s.Func[strings.LastIndex(s.Func, ".")+1:])
				}
				walk(s.Steps)
			}
		}
		list := opdControllersWith(r.op, r.ver, r.find, func(string) []opdStep { return nil })
		mains := 0
		for _, c := range list {
			ids = map[string]bool{}
			walk(c.Steps)
			if c.File == "" || c.Kind == "" {
				t.Errorf("%s-%s: controller %+v", r.op, r.ver, c)
			}
			if c.Main {
				mains++
			}
		}
		if mains != 1 {
			t.Errorf("%s-%s has %d main controllers", r.op, r.ver, mains)
		}
		for _, m := range missing {
			if !slices.ContainsFunc(opdNotYet[r.op+"-"+r.ver], func(x string) bool { return strings.TrimSuffix(x, "?") == m }) {
				t.Errorf("%s-%s has no %s", r.op, r.ver, m)
			}
		}
	}
	// A controller that came later is not in the map of an older release.
	for _, r := range opdReleases(t) {
		if r.op+"-"+r.ver == "ps-1.0.0" {
			for _, c := range opdControllersWith(r.op, r.ver, r.find, func(string) []opdStep { return nil }) {
				if c.Name == "psclusterset-controller" {
					t.Error("PS 1.0.0 has no ClusterSet")
				}
			}
		}
	}
	if n := len(opdControllersOf("cnpg", "", nil)); n != 5 {
		t.Errorf("CloudNativePG: %d controllers", n)
	}
	if len(opdControllersOf("crunchy", "", nil)) != len(opdControllersOf("pgo", "", nil)) {
		t.Error("crunchy is pgo")
	}
	if c := opdControllersOf("pxc", "", nil); c[0].Steps[0].Why != "" || c[0].Reconcile != "pxc.(*ReconcilePerconaXtraDBCluster).Reconcile" {
		t.Errorf("with no source nothing is called missing: %+v", c[0].Steps[0])
	}
}

func TestOpdMapDerived(t *testing.T) {
	const r = "pxc.(*ReconcilePerconaXtraDBCluster)."
	derive := func(spec string) []opdStep {
		if spec != r+"Reconcile" {
			return nil
		}
		return []opdStep{{ID: "deploy", Func: r + "deploy", From: "derived", Steps: []opdStep{{ID: "deploy/updatePod", Func: r + "updatePod", From: "derived"}, {ID: "deploy/reconcilePDB", Func: r + "reconcilePDB", From: "derived"}}},
			{ID: "deleteServices", Func: r + "deleteServices", From: "derived"}}
	}
	c := opdControllersWith("pxc", "1.20.0", func(string) (*opdFunc, bool) { return nil, false }, derive)[0]
	if last := c.Steps[len(c.Steps)-1]; last.Func != r+"deleteServices" || last.From != "derived" {
		t.Errorf("what nobody wrote down comes last: %+v", last)
	}
	i := slices.IndexFunc(c.Steps, func(s opdStep) bool { return s.ID == "deploy" })
	if k := c.Steps[i].Steps; len(k) != 1 || k[0].Func != r+"reconcilePDB" || k[0].From != "derived" {
		t.Errorf("beneath deploy: %+v", k)
	}
}

func TestOpdRecipesResolve(t *testing.T) {
	arg := regexp.MustCompile(`^\w+`)
	for _, r := range opdReleases(t) {
		list := opdRecipesFor(r.op, r.ver, r.find)
		if len(list) != 8 {
			t.Fatalf("%s-%s: %d recipes", r.op, r.ver, len(list))
		}
		for _, x := range list {
			if x.Question == "" || len(x.Expect) == 0 || len(x.Unusual) == 0 || x.Versions == "" || len(x.Checked.Versions) == 0 || x.Why != "" {
				t.Errorf("%s-%s: %+v", r.op, r.ver, x)
			}
			if (len(x.Markers) == 0) != strings.HasPrefix(x.Level, "watch") {
				t.Errorf("%s-%s %s: level %s with %d markers", r.op, r.ver, x.ID, x.Level, len(x.Markers))
			}
			stops := 0
			for _, m := range x.Markers {
				name := m.Func[strings.LastIndex(m.Func, ".")+1:]
				if m.Off {
					if !slices.ContainsFunc(opdNotYet[r.op+"-"+r.ver], func(n string) bool { return strings.TrimSuffix(n, "?") == name }) {
						t.Errorf("%s-%s %s: no %s", r.op, r.ver, x.ID, m.Func)
					}
					continue
				}
				if m.Kind == "stop" {
					stops++
				}
				if m.Return && len(m.Exprs) > 0 {
					t.Errorf("%s: reads arguments at a return", m.ID)
				}
				for _, e := range m.Exprs {
					root := arg.FindString(e)
					if !(root == "cr" && strings.HasPrefix(m.Func, "v2.(*PerconaPGCluster).")) && !regexp.MustCompile(`(^|[ ,])`+root+`\b`).MatchString(r.args[opdNoPath(m.Func)]) {
						t.Errorf("%s-%s %s: %s is not an argument of %s(%s)", r.op, r.ver, x.ID, e, m.Func, r.args[opdNoPath(m.Func)])
					}
					if regexp.MustCompile(`(?i)pass|secretdata|stm\b`).MatchString(e) {
						t.Errorf("%s reads a password: %s", m.ID, e)
					}
				}
			}
			if (stops > 0) != (x.Level == "step") {
				t.Errorf("%s-%s %s: %d stops on level %s", r.op, r.ver, x.ID, stops, x.Level)
			}
		}
	}
	if l := opdRecipesFor("cnpg", "", opdFindIn(nil)); len(l) != 2 || l[0].Level != "watch" {
		t.Errorf("CloudNativePG: %+v", l)
	}
	if l := opdRecipesFor("", "", opdFindIn(nil)); len(l) != 0 {
		t.Errorf("no operator: %d recipes", len(l))
	}
}

func TestOpdSkipDefaults(t *testing.T) {
	skips := func(fn string) bool { // as the session matches them
		short := fn[strings.LastIndex(fn, "/")+1:]
		for _, p := range opdSkipDefaults("pxc") {
			if q, ok := strings.CutSuffix(p, "*"); ok && (strings.HasPrefix(fn, q) || strings.HasPrefix(short, q)) || p == fn || p == short {
				return true
			}
		}
		return false
	}
	for _, f := range []string{"github.com/go-logr/logr.Logger.Info", "github.com/pkg/errors.Wrap", "context.WithTimeout", "sigs.k8s.io/controller-runtime/pkg/log.FromContext",
		"k8s.io/apimachinery/pkg/api/errors.IsNotFound", "github.com/percona/percona-xtradb-cluster-operator/pkg/apis/pxc/v1.(*PerconaXtraDBCluster).CompareVersionWith"} {
		if !skips(f) {
			t.Errorf("%s is not skipped", f)
		}
	}
	for _, f := range []string{"github.com/percona/percona-xtradb-cluster-operator/pkg/controller/pxc.(*ReconcilePerconaXtraDBCluster).deploy", "sigs.k8s.io/controller-runtime/pkg/client.(*client).Get",
		"github.com/percona/percona-xtradb-cluster-operator/pkg/pxc.GetPrimaryPod", "github.com/percona/percona-xtradb-cluster-operator/pkg/apis/pxc/v1.(*PerconaXtraDBCluster).CanBackup"} {
		if skips(f) {
			t.Errorf("%s is skipped", f)
		}
	}
}

func TestOpdMarkerSets(t *testing.T) {
	var pxc opdMapRelease
	for _, r := range opdReleases(t) {
		if r.op == "pxc" {
			pxc = r
		}
	}
	at := func(file string, line int) *opdFunc {
		if file == "pkg/controller/pxc/upgrade.go" && line > 192 && line < 303 {
			return &opdFunc{Spec: "pxc.(*ReconcilePerconaXtraDBCluster).smartUpdate"}
		}
		return nil
	}
	ms := []opdMarker{
		{ID: "x", Kind: "stop", Func: "pxc.(*ReconcilePerconaXtraDBCluster).smartUpdate", Cond: `cr.Name == "odpxc"`, Hit: "> 2", Object: "default/odpxc", Label: "Smart update", Hits: 7, Verified: true, By: "jaime"},
		{Kind: "trace", Func: "pxc.GetPrimaryPod", Return: true, Group: "recipe:smartupdate"},
		{Kind: "stop", File: "pkg/controller/pxc/upgrade.go", Line: 250},
		{Kind: "trace", Func: "sigs.k8s.io/controller-runtime/pkg/client.(*client).Get", Group: "api"},
	}
	text := opdMarkersYAML("pxc", "1.20.0", ms, at)
	for _, no := range []string{"jaime", "verified", "hits: 7", "client.(*client).Get"} {
		if strings.Contains(text, no) {
			t.Errorf("%s is in the set:\n%s", no, text)
		}
	}
	got, err := opdMarkersRead(text, "pxc", "1.20.1", pxc.find, at)
	if err != nil || got.Added != 3 || len(got.Skipped) != 0 || len(got.Warnings) != 0 {
		t.Fatalf("%v %+v\n%s", err, got, text)
	}
	if m := got.Markers[0]; m.Cond != ms[0].Cond || m.Hit != "> 2" || m.Object != "default/odpxc" || m.ID != "fn:"+m.Func {
		t.Errorf("%+v", m)
	}
	if m := got.Markers[1]; !m.Return || !strings.HasSuffix(m.ID, "@return") {
		t.Errorf("%+v", m)
	}
	if got, err := opdMarkersRead(text, "pxc", "1.21.0", pxc.find, func(string, int) *opdFunc { return nil }); err != nil || got.Added != 2 || len(got.Skipped) != 1 || len(got.Warnings) != 1 {
		t.Errorf("another release: %v %+v", err, got)
	}
	// Typed by hand: off is a word here, and what is wrong is said without the parser's own prefixes.
	if got, err := opdMarkersRead("kind: OperatorMarkers\noperator: pxc\nmarkers:\n- kind: stop\n  file: a.go\n  line: 3\n  off: true\n", "pxc", "", pxc.find, at); err != nil || len(got.Markers) != 1 || !got.Markers[0].Off {
		t.Errorf("a marker that is off: %+v %v", got, err)
	}
	if _, err := opdMarkersRead("kind: [", "pxc", "", pxc.find, at); err == nil || strings.Contains(err.Error(), "JSON") {
		t.Error("a broken file:", err)
	}
	if _, err := opdMarkersRead(text, "psmdb", "1.23.1", pxc.find, at); err == nil {
		t.Error("a set of another operator was taken")
	}
	for _, bad := range []string{"", "a: b", "- x", "kind: OperatorMarkers\nversions: about 1\n"} {
		if _, err := opdMarkersRead(bad, "pxc", "1.20.0", pxc.find, at); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}
