package clustercadet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The packs in the repository load with no errors, and the track's modules all resolve.
func TestRepositoryPacksLoad(t *testing.T) {
	set, errs := LoadDir("../../../clustercadet/packs")
	for _, err := range errs {
		t.Error(err)
	}
	if set == nil || len(set.Packs) < 3 {
		t.Fatalf("expected the foundations and cluster-operator packs, got %v", set)
	}
	cat, hash := set.Catalog()
	if hash == "" || len(cat.Tracks) < 2 {
		t.Fatalf("catalog: hash %q, %d tracks", hash, len(cat.Tracks))
	}
	// The lowest order is the track a new learner starts on.
	if first := cat.Tracks[0].(map[string]any)["order"].(int); first != 1 {
		t.Errorf("first track has order %d", first)
	}
	raw, _ := json.Marshal(cat)
	// The app never gets a script: no setup, check or reset text in the catalog.
	for _, p := range set.Packs {
		for _, l := range p.Labs {
			if l.Setup != "" && strings.Contains(string(raw), jsonEscape(l.Setup)) {
				t.Errorf("lab %s: its setup script is in the catalog", l.ID)
			}
		}
	}
	// Every lab renders on a three-node cluster with every seed it might get.
	c := Cluster{ControlPlane: "kube01", Workers: []string{"kube02", "kube03"}}
	for _, p := range set.Packs {
		for id, l := range p.Labs {
			for seed := int64(0); seed < 8; seed++ {
				inst, err := Draw(l, "cc0123456789", seed, c)
				if err != nil {
					t.Fatalf("%s: %v", id, err)
				}
				if _, err := SetupScript(l, inst); err != nil {
					t.Errorf("%s setup: %v", id, err)
				}
				scripts, names, err := CheckScripts(l, inst)
				if err != nil || len(names) != len(l.Checks) || len(scripts) == 0 {
					t.Errorf("%s checks: %v (%d names, %d scripts)", id, err, len(names), len(scripts))
				}
				if _, err := SolveScript(l, inst); err != nil {
					t.Errorf("%s solve: %v", id, err)
				}
				if _, err := ViewOf(l, inst); err != nil {
					t.Errorf("%s view: %v", id, err)
				}
				if s := ResetScript(l, inst); !strings.Contains(s, LabLabel+"='cc0123456789'") {
					t.Errorf("%s reset does not delete the instance's namespaces:\n%s", id, s)
				}
			}
		}
	}
}

func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return strings.Trim(string(b), `"`)
}

func writePack(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A pack with mistakes is refused with a reason for each, and the others still load.
func TestBadPackIsRefused(t *testing.T) {
	dir := t.TempDir()
	writePack(t, dir, map[string]string{
		"good/pack.yaml": "id: good\ntitle: Good\nversion: '1'\nengine: 1\nmodules:\n  - {code: M1, title: One, area: a, skills: [s]}\n",
		"good/skills/s.yaml": `id: s
module: M1
title: S
levels:
  basic:
    title: t
    card: [{text: hello, source: "https://kubernetes.io/docs/"}]
    labs: {gate: [l1]}
`,
		"good/labs/l1.yaml": `id: l1
skill: s
title: L
scope: namespace
target_time: 60
namespaces: ["{{ns}}"]
variables: {ns: [a, b]}
task: do it in {{ns}}
checks: [{name: x, exists: {kind: deploy, name: web, ns: "{{ns}}"}}]
solve: kubectl create deployment web --image=nginx -n {{ns}}
`,
		"bad/pack.yaml": "id: bad\ntitle: Bad\nversion: '1'\nengine: 9\nmodules:\n  - {code: M1, title: One, area: a, skills: [s]}\n",
		"bad/skills/s.yaml": `id: s
module: M1
title: S
levels:
  basic:
    title: t
    card: [{text: "` + strings.Repeat("word ", 70) + `", source: "http://insecure.example.com"}]
    labs: {gate: [l1]}
`,
		"bad/labs/l1.yaml": `id: l1
skill: s
title: L
scope: namespace
target_time: 60
task: uses {{nope}}
checks: [{name: x, exists: {kind: deploy, name: web}, absent: {kind: deploy, name: web}}]
`,
	})
	set, errs := LoadDir(dir)
	all := ""
	for _, e := range errs {
		all += e.Error() + "\n"
	}
	for _, want := range []string{"needs engine 9", "needs an https source", "has 70 words", "{{nope}}", "exactly one of", "names its namespaces"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing error %q in:\n%s", want, all)
		}
	}
	if len(set.Packs) != 1 || set.Packs[0].File.ID != "good" {
		t.Fatalf("the good pack should still load: %+v", set.Packs)
	}
}

func TestCheckScriptsAndParse(t *testing.T) {
	l := &LabFile{ID: "l", Checks: []Check{
		{Name: "exists", Exists: &ObjectRef{Kind: "deploy", Name: "{{app}}", NS: "{{ns}}"}},
		{Name: "on a worker", NodeCmd: &NodeCmdRef{On: "{{worker1}}", Run: "systemctl is-active kubelet"}},
		{Name: "file", File: &FileRef{Path: "/root/x"}},
	}, Variables: map[string][]string{"app": {"web"}, "ns": {"shop"}}}
	inst, err := Draw(l, "cc1", 1, Cluster{ControlPlane: "kube01", Workers: []string{"kube02"}})
	if err != nil {
		t.Fatal(err)
	}
	scripts, names, err := CheckScripts(l, inst)
	if err != nil {
		t.Fatal(err)
	}
	if len(scripts) != 2 || scripts[0].Node != "" || scripts[1].Node != "kube02" || len(names) != 3 {
		t.Fatalf("scripts by node: %+v", scripts)
	}
	if !strings.Contains(scripts[0].Script, "kubectl get 'deploy' 'web' -n 'shop'") {
		t.Fatalf("exists check:\n%s", scripts[0].Script)
	}
	res := make([]CheckResult, 3)
	ParseChecks("noise\nCCCHECK 0 0 \nCCCHECK 2 1 no file /root/x\n", res)
	if !res[0].OK || res[2].OK || res[2].Detail != "no file /root/x" {
		t.Fatalf("parsed: %+v", res)
	}
	// A value the cluster cannot fill in is left out of the draw.
	two := &LabFile{ID: "n", Variables: map[string][]string{"node": {"{{worker1}}", "{{worker2}}"}}}
	for seed := int64(0); seed < 10; seed++ {
		if in, err := Draw(two, "cc2", seed, Cluster{ControlPlane: "kube01", Workers: []string{"kube02"}}); err != nil || in.Vars["node"] != "kube02" {
			t.Fatalf("draw on two nodes: %v %v", in.Vars, err)
		}
	}
	// A built-in the cluster lacks is an error, not an empty string.
	if _, err := inst.Render("{{worker2}}"); err == nil {
		t.Fatal("worker2 on a two-node cluster should not render")
	}
}

func TestHealthSweepsOnlyInactiveLabs(t *testing.T) {
	s := HealthScript([]string{"cca", "ccb"})
	if !strings.Contains(s, "clustercadet.lab notin (cca,ccb)") {
		t.Fatalf("health script:\n%s", s)
	}
	for _, want := range []string{"tigera-operator|traefik|local-path-storage", "kubectl get apiservices", "is not available, so namespaces cannot be deleted", "-l apiserver=true", "tigera-operator delete pod"} {
		if !strings.Contains(s, want) {
			t.Fatalf("health script lacks %q:\n%s", want, s)
		}
	}
	if p := ParseHealth("PROBLEM node kube02 is NotReady\nother\n"); len(p) != 1 || p[0] != "node kube02 is NotReady" {
		t.Fatalf("problems: %v", p)
	}
}

func TestStoreSavesAtomicallyAndKeepsBackups(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	raw, rev, err := st.Load()
	if err != nil || string(raw) != "{}" || rev != 0 {
		t.Fatalf("fresh load: %s %d %v", raw, rev, err)
	}
	if err := st.Save(json.RawMessage(`{"rev":1}`), 1); err != nil {
		t.Fatal(err)
	}
	if err := st.Save(json.RawMessage(`{"rev":2}`), 2); err != nil {
		t.Fatal(err)
	}
	// An older revision never overwrites a newer one.
	st.Save(json.RawMessage(`{"rev":1}`), 1)
	st2, _ := NewStore(dir, "default")
	raw, rev, _ = st2.Load()
	if rev != 2 || !strings.Contains(string(raw), `"rev":2`) {
		t.Fatalf("reload: %s %d", raw, rev)
	}
	if fi, err := os.Stat(filepath.Join(dir, "clustercadet", "default", "progress.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("progress.json mode: %v %v", fi, err)
	}
	if err := st.Save(json.RawMessage(`[1]`), 3); err == nil {
		t.Fatal("a non-object must be refused")
	}
	n, err := st.AppendEvents([]json.RawMessage{json.RawMessage(`{"seq":5,"type":"card"}`), json.RawMessage(`{"seq":7}`)})
	if err != nil || n != 7 {
		t.Fatalf("events: %d %v", n, err)
	}
	b, _ := os.ReadFile(filepath.Join(st.Dir, "attempts.jsonl"))
	if strings.Count(string(b), "\n") != 2 {
		t.Fatalf("attempts.jsonl:\n%s", b)
	}
	// A broken file is moved aside, not overwritten.
	os.WriteFile(filepath.Join(st.Dir, "progress.json"), []byte("{broken"), 0o600)
	if _, _, err := st.Load(); err == nil {
		t.Fatal("a broken file should be reported")
	}
	if m, _ := filepath.Glob(filepath.Join(st.Dir, "progress.unreadable-*.json")); len(m) != 1 {
		t.Fatalf("the broken file should be kept: %v", m)
	}
}
