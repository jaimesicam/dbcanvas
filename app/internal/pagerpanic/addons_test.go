package pagerpanic

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseRequireNewValues(t *testing.T) {
	for r, kind := range map[string]string{"apparmor": "node", "seccomp": "node", "vm": "node", "addon:metrics-server": "addon"} {
		q, err := parseRequire(r)
		if err != nil || q.kind != kind {
			t.Errorf("%s: %+v, %v; want kind %s", r, q, err, kind)
		}
	}
	for _, r := range []string{"selinux", "addon:", "addon:Bad_Name", "VM"} {
		if _, err := parseRequire(r); err == nil {
			t.Errorf("%s was accepted", r)
		}
	}
}

// probedEnv is a cluster whose control plane and first worker are containers and whose
// second worker is a VM with AppArmor.
func probedEnv() Env {
	return Env{ControlPlane: "cp", Workers: []string{"w1", "w2"}, CNI: "calico", Version: "v1.37.0",
		Nodes: map[string]NodeFacts{
			"cp": {Runtime: RuntimeContainer, Seccomp: true},
			"w1": {Runtime: RuntimeContainer, Seccomp: true},
			"w2": {Runtime: RuntimeVM, AppArmor: true, Seccomp: true},
		},
		Addons: []string{"metrics-server"}}
}

func TestSupportsNodeFactsAndAddons(t *testing.T) {
	env := probedEnv()
	on := func(node string, reqs ...string) Task {
		return Task{Requires: reqs, Setup: []Step{{On: node, Run: "true"}}, Check: []Check{{Name: "c", Run: "true"}}}
	}
	cases := []struct {
		name string
		task Task
		ok   bool
		why  string
	}{
		{"apparmor on a worker, one has it", on("worker", "apparmor"), true, ""},
		{"vm on a worker, one is", on("worker", "vm"), true, ""},
		{"apparmor and vm on one worker", on("worker", "apparmor", "vm"), true, ""},
		{"apparmor on the control plane", on("control-plane", "apparmor"), false, "needs AppArmor on the control plane: run the Kubeadm nodes as VMs"},
		{"apparmor on every worker", on("workers", "apparmor"), false, "needs AppArmor on every worker"},
		{"seccomp on every node", on("all-nodes", "seccomp"), true, ""},
		{"vm on every node", on("all-nodes", "vm"), false, "needs every node to run as a VM"},
		{"apparmor on worker-1", on("worker-1", "apparmor"), false, "needs AppArmor on worker-1"},
		{"apparmor on worker-2", on("worker-2", "apparmor"), true, ""},
		{"an add-on that is ready", on("", "addon:metrics-server"), true, ""},
		{"an add-on that is not", on("", "addon:falco"), false, "needs the falco add-on"},
	}
	for _, c := range cases {
		ok, why := c.task.Supports(env)
		if ok != c.ok || (c.why != "" && !strings.Contains(why, c.why)) {
			t.Errorf("%s: %v %q, want %v %q", c.name, ok, why, c.ok, c.why)
		}
	}
	// A task whose kubectl runs on the control plane but whose pod goes to {{worker}} needs the
	// feature on that worker only.
	task := Task{Requires: []string{"apparmor"}, Setup: []Step{{Run: "kubectl run p --overrides='{\"spec\":{\"nodeName\":\"{{worker}}\"}}'"}},
		Check: []Check{{Name: "c", Run: "true"}}}
	if ok, why := task.Supports(env); !ok {
		t.Errorf("a task naming {{worker}} from the control plane: %s", why)
	}
	// Nodes not probed yet meet no node requirement.
	env.Nodes = nil
	if ok, why := on("worker", "seccomp").Supports(env); ok || !strings.Contains(why, "seccomp on a worker") {
		t.Errorf("unprobed nodes: %v %q", ok, why)
	}
}

func TestInstantiateDrawsAWorkerThatMeetsTheTask(t *testing.T) {
	env := probedEnv()
	task := Task{ID: "x", Requires: []string{"apparmor"}, Setup: []Step{{On: "worker", Run: "true"}}}
	for seed := int64(0); seed < 50; seed++ {
		inst, err := task.Instantiate(seed, env)
		if err != nil {
			t.Fatal(err)
		}
		if inst.Worker != "w2" || inst.Vars["worker"] != "w2" {
			t.Fatalf("seed %d drew %s, which has no AppArmor", seed, inst.Worker)
		}
		if inst.Vars["other_worker"] != "w1" {
			t.Fatalf("seed %d: other_worker %q", seed, inst.Vars["other_worker"])
		}
	}
	// Without node requirements the draw is the one it always was.
	plain := Task{ID: "x"}
	seen := map[string]bool{}
	for seed := int64(0); seed < 50; seed++ {
		inst, _ := plain.Instantiate(seed, env)
		seen[inst.Worker] = true
	}
	if !seen["w1"] || !seen["w2"] {
		t.Errorf("a task with no node requirement drew only %v", seen)
	}
}

// writeBank writes a bank and its add-on manifest into a new folder.
func writeBank(t *testing.T, extra string, manifest bool) string {
	t.Helper()
	dir := t.TempDir()
	if manifest {
		os.MkdirAll(filepath.Join(dir, "addons"), 0o755)
		os.WriteFile(filepath.Join(dir, "addons", "ms.yaml"), []byte("apiVersion: v1\nkind: Namespace\nmetadata: {name: x}\n"), 0o644)
	}
	bank := `bank: b
title: B
target: kubeadm
min_nodes: 1
stages: [{spawn_every: 60s, difficulty: [1]}]
categories: [{id: c, title: C}]
` + extra + `
tasks:
  - id: t
    title: T
    brief: b
    kind: incident
    category: c
    difficulty: 1
    time_limit: 60s
    requires: [addon:metrics-server]
    check: [{name: c, run: "true"}]
    solution: s
    cleanup: [{run: "true"}]
`
	f := filepath.Join(dir, "b.yaml")
	os.WriteFile(f, []byte(bank), 0o644)
	return f
}

const goodExtras = `addons:
  - name: metrics-server
    manifest: addons/ms.yaml
    images: [registry.k8s.io/metrics-server/metrics-server:v0.7.2]
    namespace: kube-system
    ready: kubectl top nodes
    requires: []
tools:
  - name: helm
    version: v3.16.4
    url: {amd64: "https://get.helm.sh/helm-v3.16.4-linux-amd64.tar.gz", arm64: "https://get.helm.sh/helm-v3.16.4-linux-arm64.tar.gz"}
    sha256: {amd64: fc307327959aa38ed8f9f7e66d45492bb022a66c3e5da6063958254b9767d179, arm64: d3f8f15b3d9ec8c8678fbf3280c3e5902efabe5912e2f9fcf29107efbc8ead69}
    path: linux-{{arch}}/helm
`

func TestAddonsAndToolsLoad(t *testing.T) {
	f := writeBank(t, goodExtras, true)
	data, _ := os.ReadFile(f)
	b, err := Parse(data, f)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := b.Addon("metrics-server")
	if !ok || !strings.Contains(string(a.Content()), "kind: Namespace") {
		t.Errorf("the manifest was not read relative to the bank: %q", a.Content())
	}
	if p := b.Tools[0].PathFor("arm64"); p != "linux-arm64/helm" {
		t.Errorf("path for arm64: %q", p)
	}
	if !strings.Contains(b.Tasks[0].Script("pp_tool helm", true), "helm/arm64) echo 'https://get.helm.sh/helm-v3.16.4-linux-arm64.tar.gz' 'd3f8f15b3d9ec8c8678fbf3280c3e5902efabe5912e2f9fcf29107efbc8ead69' 'linux-arm64/helm'") {
		t.Error("a task's script does not carry the bank's tools")
	}
}

func TestAddonsAndToolsValidation(t *testing.T) {
	for _, c := range []struct {
		name, extra string
		manifest    bool
		want        string
	}{
		{"missing manifest", goodExtras, false, "is not a file next to the bank"},
		{"unknown field", strings.Replace(goodExtras, "namespace:", "namespce:", 1), true, "namespce"},
		{"manifest outside", strings.Replace(goodExtras, "addons/ms.yaml", "../ms.yaml", 1), true, "inside the bank's folder"},
		{"bad requires", strings.Replace(goodExtras, "requires: []", "requires: [selinux]", 1), true, "unknown requirement"},
		{"requires an add-on the bank lacks", strings.Replace(goodExtras, "requires: []", "requires: [addon:falco]", 1), true, "no other add-on"},
		{"a task requires an add-on the bank lacks", strings.Replace(goodExtras, "name: metrics-server", "name: other", 1), true, "the bank has no add-on metrics-server"},
		{"no ready", strings.Replace(goodExtras, "ready: kubectl top nodes", "ready: ''", 1), true, "ready is missing"},
		{"no namespace", strings.Replace(goodExtras, "namespace: kube-system", "namespace: ''", 1), true, "namespace is missing"},
		{"short sha256", strings.Replace(goodExtras, "fc307327959aa38ed8f9f7e66d45492bb022a66c3e5da6063958254b9767d179", "fc30", 1), true, "sha256 amd64"},
		{"sha256 with no url", strings.Replace(goodExtras, "url: {amd64: \"https://get.helm.sh/helm-v3.16.4-linux-amd64.tar.gz\", ", "url: {", 1), true, "sha256 names amd64"},
		{"plain http", strings.Replace(goodExtras, "https://get.helm.sh/helm-v3.16.4-linux-amd64", "http://get.helm.sh/helm-v3.16.4-linux-amd64", 1), true, "not an https URL"},
		{"odd arch", strings.Replace(goodExtras, "arm64: \"https", "s390x: \"https", 1), true, "s390x"},
		{"path escapes", strings.Replace(goodExtras, "path: linux-{{arch}}/helm", "path: ../helm", 1), true, "not a relative path"},
		{"no version", strings.Replace(goodExtras, "version: v3.16.4", "version: ''", 1), true, "version is missing"},
	} {
		f := writeBank(t, c.extra, c.manifest)
		data, _ := os.ReadFile(f)
		_, err := Parse(data, f)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q", c.name, err, c.want)
		}
	}
}

func TestShippedAddonsAndTools(t *testing.T) {
	banks, _ := LoadDir("../../../pagerpanic/banks")
	b := banks["kubernetes"]
	if b == nil {
		t.Skip("no bank")
	}
	for _, name := range []string{"metrics-server", "ingress-nginx", "falco"} {
		a, ok := b.Addon(name)
		if !ok || len(a.Content()) == 0 {
			t.Errorf("add-on %s is missing or has an empty manifest", name)
		}
	}
	for _, name := range []string{"helm", "trivy"} {
		found := false
		for _, tl := range b.Tools {
			found = found || (tl.Name == name && len(tl.URL) == 2)
		}
		if !found {
			t.Errorf("tool %s is missing, or not for both amd64 and arm64", name)
		}
	}
	containers := Env{ControlPlane: "cp", Workers: []string{"w1", "w2"},
		Nodes: map[string]NodeFacts{"cp": {Runtime: RuntimeContainer}, "w1": {Runtime: RuntimeContainer}, "w2": {Runtime: RuntimeContainer}}}
	vms := Env{ControlPlane: "cp", Workers: []string{"w1", "w2"},
		Nodes: map[string]NodeFacts{"cp": {Runtime: RuntimeVM}, "w1": {Runtime: RuntimeVM}, "w2": {Runtime: RuntimeVM}}}
	for _, a := range b.Addons {
		for _, img := range a.Images {
			if !strings.Contains(strings.Join(b.PullImages(vms), " "), img) {
				t.Errorf("%s's image %s is not pulled", a.Name, img)
			}
		}
	}
	// An add-on the cluster cannot run adds no image of its own to the pull.
	extra := Bank{Addons: []Addon{{Name: "x", Images: []string{"only-on-vms:1"}, Requires: []string{"vm"}}}}
	if len(extra.PullImages(containers)) != 0 || len(extra.PullImages(vms)) != 1 {
		t.Errorf("pull on containers %v, on VMs %v", extra.PullImages(containers), extra.PullImages(vms))
	}
	for _, img := range b.Images {
		if strings.Count(strings.Join(b.PullImages(vms), "\n")+"\n", img+"\n") != 1 {
			t.Errorf("%s is not pulled exactly once", img)
		}
	}
}

func TestToolSpecText(t *testing.T) {
	spec := ToolSpec([]Tool{{Name: "trivy", URL: map[string]string{"amd64": "https://example.com/t-amd64.tar.gz"},
		SHA256: map[string]string{"amd64": strings.Repeat("a", 64)}, Path: "trivy"},
		{Name: "bare", URL: map[string]string{"arm64": "https://example.com/bare"}, SHA256: map[string]string{"arm64": strings.Repeat("b", 64)}}})
	for _, want := range []string{
		"pp_tool_spec() {",
		"trivy/amd64) echo 'https://example.com/t-amd64.tar.gz' '" + strings.Repeat("a", 64) + "' 'trivy' ;;",
		"bare/arm64) echo 'https://example.com/bare' '" + strings.Repeat("b", 64) + "' ;;",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("the spec lacks %q:\n%s", want, spec)
		}
	}
	if strings.Contains(spec, "trivy/arm64") {
		t.Error("the spec names an architecture the tool has no download for")
	}
	for _, s := range []string{Script("pp_tool x", true), scriptWith("pp_tool trivy", true, spec)} {
		if !strings.Contains(s, "pp_tool() {") || !strings.Contains(s, "sha256sum -c") || !strings.Contains(s, "/usr/local/bin") {
			t.Error("the prelude has no pp_tool that checks the download")
		}
		if out, err := exec.Command("bash", "-n", "-c", s).CombinedOutput(); err != nil {
			t.Errorf("the script does not parse: %v: %s", err, out)
		}
	}
}

// pp_tool downloads, checks, extracts and installs, once.
func TestPPToolInstalls(t *testing.T) {
	for _, bin := range []string{"bash", "curl", "sha256sum", "tar"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip("needs " + bin)
		}
	}
	dir := t.TempDir()
	archive := filepath.Join(dir, "tool.tar.gz")
	f, _ := os.Create(archive)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	body := []byte("#!/bin/sh\necho hello from the tool\n")
	tw.WriteHeader(&tar.Header{Name: "pkg-" + hostArch() + "/demo", Mode: 0o755, Size: int64(len(body)), ModTime: time.Now()})
	tw.Write(body)
	tw.Close()
	gz.Close()
	f.Close()
	raw, _ := os.ReadFile(archive)
	sum := sha256.Sum256(raw)
	good := Tool{Name: "demo", URL: map[string]string{hostArch(): "file://" + archive},
		SHA256: map[string]string{hostArch(): hex.EncodeToString(sum[:])}, Path: "pkg-{{arch}}/demo"}
	bin := filepath.Join(dir, "bin")
	run := func(tools []Tool, body string) (string, error) {
		cmd := exec.Command("bash", "-c", scriptWith(body, true, ToolSpec(tools)))
		cmd.Env = append(os.Environ(), "PP_TOOL_DIR="+bin)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	bad := good
	bad.SHA256 = map[string]string{hostArch(): strings.Repeat("0", 64)}
	if out, err := run([]Tool{bad}, "pp_tool demo"); err == nil || !strings.Contains(out, "does not match its sha256") {
		t.Fatalf("a download with the wrong checksum: %v: %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(bin, "demo")); err == nil {
		t.Fatal("a download with the wrong checksum was installed")
	}
	if out, err := run([]Tool{good}, "pp_tool demo\ndemo_out=$(\""+bin+"/demo\")\necho \"$demo_out\""); err != nil || !strings.Contains(out, "hello from the tool") {
		t.Fatalf("install: %v: %s", err, out)
	}
	// Installed, it is not fetched again: a spec that no longer works still succeeds.
	if out, err := run([]Tool{bad}, "pp_tool demo"); err != nil {
		t.Fatalf("a second pp_tool fetched again: %v: %s", err, out)
	}
	if out, err := run(nil, "pp_tool nope"); err == nil || !strings.Contains(out, "has no tool nope") {
		t.Errorf("an unknown tool: %v: %s", err, out)
	}
}

func hostArch() string {
	out, _ := exec.Command("uname", "-m").Output()
	switch strings.TrimSpace(string(out)) {
	case "aarch64", "arm64":
		return "arm64"
	}
	return "amd64"
}

func TestProbeScriptAndParse(t *testing.T) {
	f, ok := ParseProbe("noise\nPPPROBE apparmor=1 seccomp=0\n", RuntimeVM)
	if !ok || !f.AppArmor || f.Seccomp || f.Runtime != RuntimeVM {
		t.Errorf("parse: %+v %v", f, ok)
	}
	if _, ok := ParseProbe("bash: no such file", RuntimeContainer); ok {
		t.Error("output with no PPPROBE line parsed")
	}
	out, err := exec.Command("bash", "-c", Script(ProbeScript, false)).CombinedOutput()
	if err != nil {
		t.Fatalf("the probe fails here: %v: %s", err, out)
	}
	if _, ok := ParseProbe(string(out), RuntimeContainer); !ok {
		t.Errorf("the probe's own output does not parse: %s", out)
	}
	for _, want := range []string{"/sys/kernel/security/apparmor", "aa-status --enabled", "/sys/module/apparmor/parameters/enabled", "Seccomp:", "/proc/sys/kernel/seccomp/actions_avail"} {
		if !strings.Contains(ProbeScript, want) {
			t.Errorf("the probe does not look at %s", want)
		}
	}
}

func TestAddonScripts(t *testing.T) {
	a := Addon{Name: "metrics-server", Ready: "kubectl top nodes"}
	inst := a.InstallScript()
	for _, want := range []string{`f="/var/lib/pagerpanic/addons/metrics-server.yaml"`, `kubectl get -f "$f"`, `kubectl apply -f "$f"`, "jobs\\.batch", "PPADDON applied", "PPADDON present"} {
		if !strings.Contains(inst, want) {
			t.Errorf("the install script lacks %q:\n%s", want, inst)
		}
	}
	if out, err := exec.Command("bash", "-n", "-c", Script(inst, true)).CombinedOutput(); err != nil {
		t.Errorf("the install script does not parse: %v: %s", err, out)
	}
	dir := t.TempDir()
	flag := filepath.Join(dir, "ready")
	os.WriteFile(flag, nil, 0o644)
	run := func(ready string) (string, error) {
		out, err := exec.Command("bash", "-c", Script(Addon{Name: "x", Ready: ready}.ReadyScript(0), false)).CombinedOutput()
		return string(out), err
	}
	if out, err := run("test -f " + flag); err != nil {
		t.Errorf("a ready script that passes: %v: %s", err, out)
	}
	// Every line counts, not only the last.
	if out, err := run("echo first line failed >&2; false\ntrue"); err == nil || !strings.Contains(out, "first line failed") {
		t.Errorf("a ready script whose first line fails: %v: %s", err, out)
	}
	if out, err := run("false | true"); err == nil {
		t.Errorf("a failing pipe passed: %s", out)
	}
}
