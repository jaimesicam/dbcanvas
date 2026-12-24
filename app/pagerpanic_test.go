package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"dbcanvas/internal/pagerpanic"
)

// The facts of the last systems check reach the Env every sync judges the bank against,
// for the hosts the cluster still has.
func TestPPFactsApply(t *testing.T) {
	f := &ppFacts{Nodes: map[string]pagerpanic.NodeFacts{
		"cp": {Runtime: "vm", AppArmor: true}, "w1": {Runtime: "vm"}, "gone": {Runtime: "vm"},
	}, Addons: []string{"metrics-server"}}
	env := pagerpanic.Env{ControlPlane: "cp", Workers: []string{"w1", "w2"}}
	f.apply(&env)
	if len(env.Nodes) != 2 || !env.Nodes["cp"].AppArmor || env.Nodes["w1"].Runtime != "vm" {
		t.Errorf("nodes %+v", env.Nodes)
	}
	if _, ok := env.Nodes["gone"]; ok {
		t.Error("a host the cluster no longer has kept its facts")
	}
	if !env.HasAddon("metrics-server") {
		t.Error("the ready add-ons were not applied")
	}
	var none *ppFacts
	none.apply(&env) // a game that never ran a systems check
}

func TestPPNodeRuntime(t *testing.T) {
	if r := ppNodeRuntime(pagerPanicNode{id: limaPrefix + "abc"}); r != pagerpanic.RuntimeVM {
		t.Errorf("a Lima node is %q", r)
	}
	if r := ppNodeRuntime(pagerPanicNode{id: "3f2a9c"}); r != pagerpanic.RuntimeContainer {
		t.Errorf("a container is %q", r)
	}
}

// The leftovers check does not warn about the namespaces of the bank's add-ons.
func TestPPOwnNamespaces(t *testing.T) {
	bank := &pagerpanic.Bank{Addons: []pagerpanic.Addon{{Name: "ingress-nginx", Namespace: "ingress-nginx"}, {Name: "falco", Namespace: "falco"}}}
	cmd := exec.Command("grep", "-v", "-E", "^("+ppOwnNamespaces(bank)+")")
	cmd.Stdin = strings.NewReader("default\nkube-system\ningress-nginx\nfalco\nfalcon\narcade-x\nshop\n")
	out, _ := cmd.Output()
	if got := strings.Fields(string(out)); strings.Join(got, ",") != "falcon,shop" {
		t.Errorf("namespaces warned about: %v", got)
	}
}

// ppFakePull runs the pull script against a crictl made of shell, whose pull runs body with
// the image as $2 and the content store as $C.
func ppFakePull(t *testing.T, body, quiet string) (out, errOut string, code int) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	content := filepath.Join(dir, "root", "io.containerd.content.v1.content")
	if err := os.MkdirAll(content, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := "#!/bin/bash\nC='" + content + "'\ncase $1 in inspecti) [ -e \"$C/../${2//\\//_}\" ];; pull) " + body + "\n: > \"$C/../${2//\\//_}\";; esac\n"
	for name, text := range map[string]string{"crictl": fake, "systemctl": "#!/bin/bash\necho 0\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env := append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	env = append(env, ppPullEnv([]string{"busybox:1.36", "ghcr.io/a/b:1"})...)
	env = append(env, "STATE="+filepath.Join(dir, "state"), "ROOT="+filepath.Join(dir, "root"), "TICK=1", "QUIET="+quiet)
	cmd := exec.Command("bash", "-c", ppPullScript)
	cmd.Env = env
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatal(err)
		}
	}
	return o.String(), e.String(), cmd.ProcessState.ExitCode()
}

// A pull goes on as long as data arrives, stops when none does, and says which it was.
func TestPPPullScript(t *testing.T) {
	t.Parallel()
	// Five seconds of slow download, with a limit of three without data.
	slow := `for i in 1 2 3 4 5; do head -c 200000 /dev/urandom >> "$C/ingest"; sleep 1; done`
	if out, errOut, code := ppFakePull(t, slow, "3"); code != 0 {
		t.Errorf("a slow pull ended with %d: %s%s", code, out, errOut)
	}
	out, errOut, code := ppFakePull(t, `[ "$2" = ghcr.io/a/b:1 ] && exec sleep 60`, "2")
	if code != ppPullStalled {
		t.Fatalf("a pull without data ended with %d: %s%s", code, out, errOut)
	}
	msg := ppPullFailure("node-2", out, errOut, code, nil, 2)
	for _, want := range []string{"node-2 stopped at image 2 of 2, ghcr.io/a/b:1", "no data arrived for 4 minutes", "check again", "crictl pull ghcr.io/a/b:1"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q does not say %q", msg, want)
		}
	}
	out, errOut, code = ppFakePull(t, `echo "FATA pulling image: no space left on device" >&2; exit 1`, "9")
	if msg := ppPullFailure("node-1", out, errOut, code, nil, 2); code != 1 || !strings.Contains(msg, "image 1 of 2, busybox:1.36: FATA pulling image: no space left on device") {
		t.Errorf("a failed pull (%d) says %q", code, msg)
	}
	if msg := ppPullFailure("node-1", "", "", -1, errors.New("no such container"), 2); !strings.Contains(msg, "no such container") {
		t.Errorf("a failed exec says %q", msg)
	}
}

func TestPPPullAt(t *testing.T) {
	at, mb, ok := ppPullAt("5\tdocker.io/library/nginx:1.27\t831488\n", 17)
	if !ok || at != "image 5 of 17, nginx:1.27" || mb != "812 MB downloaded" {
		t.Errorf("%q %q %v", at, mb, ok)
	}
	if _, _, ok := ppPullAt("", 17); ok {
		t.Error("an empty state is read as progress")
	}
}
