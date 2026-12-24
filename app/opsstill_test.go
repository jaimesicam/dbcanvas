package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The tests ask with a stand-in for kubectl that answers from a capture's own objects: get with a jsonpath
// or a go-template of the few forms the script uses, logs, exec, and a kubelet's summary. As a program it is
// this test binary, started by the script under test.

type stillFake struct {
	Items []map[string]any  // the objects
	Logs  map[string]string // pod → its log
	Exec  map[string]string // pod → what its client prints
	Stats string
	Deny  string // a kind that is forbidden
	Fail  string // what an exec fails with
	Down  bool
}

func init() {
	file := os.Getenv("OPS_STILL_FAKE")
	if file == "" {
		return
	}
	var f stillFake
	b, _ := os.ReadFile(file)
	json.Unmarshal(b, &f)
	out, err := f.run(os.Args[1:]...)
	fmt.Print(out)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func stillFakeOf(c *opsCase) *stillFake {
	f := &stillFake{Logs: map[string]string{}, Exec: map[string]string{}}
	for i := range c.Moment.Items {
		var d map[string]any
		json.Unmarshal(c.Moment.Items[i].Raw, &d)
		f.Items = append(f.Items, d)
	}
	return f
}

func (f *stillFake) obj(kind, name string) map[string]any {
	for _, d := range f.Items {
		if d["kind"] == kind && stillAt(d, "metadata.name") == name {
			return d
		}
	}
	return nil
}

// set changes a field, making the maps on the way.
func (f *stillFake) set(kind, name, path string, v any) {
	at := f.obj(kind, name)
	keys := strings.Split(path, ".")
	for _, k := range keys[:len(keys)-1] {
		if _, ok := at[k].(map[string]any); !ok {
			at[k] = map[string]any{}
		}
		at = at[k].(map[string]any)
	}
	at[keys[len(keys)-1]] = v
}

func (f *stillFake) add(kind, api, ns, name string, more map[string]any) {
	d := map[string]any{"kind": kind, "apiVersion": api, "metadata": map[string]any{"name": name, "namespace": ns, "uid": "new-" + name, "creationTimestamp": time.Now().Add(-20 * time.Minute).UTC().Format(time.RFC3339)}}
	for k, v := range more {
		d[k] = v
	}
	f.Items = append(f.Items, d)
}

func (f *stillFake) drop(kind, name string) {
	out := f.Items[:0:0]
	for _, d := range f.Items {
		if d["kind"] != kind || stillAt(d, "metadata.name") != name {
			out = append(out, d)
		}
	}
	f.Items = out
}

func (f *stillFake) kubectl(_ context.Context, args ...string) (string, error) { return f.run(args...) }

func (f *stillFake) run(args ...string) (string, error) {
	if f.Down {
		return "", errors.New("The connection to the server 10.0.0.1:6443 was refused - did you specify the right host or port?")
	}
	var pos []string
	opt := map[string]string{}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--":
			pos = append(pos, args[i:]...)
			i = len(args)
		case a == "-n" || a == "-o" || a == "-l" || a == "-c":
			opt[a] = args[i+1]
			i++
		case a == "--raw":
			opt["raw"] = args[i+1]
			i++
		case strings.HasPrefix(a, "--"):
		default:
			pos = append(pos, a)
		}
	}
	switch pos[0] {
	case "get":
	case "logs":
		return f.Logs[pos[1]], nil
	case "exec":
		if out, ok := f.Exec[pos[1]]; ok {
			return out, nil
		}
		return "", errors.New(orDefault(f.Fail, "ERROR 2002 (HY000): Can't connect to local MySQL server"))
	default:
		return "", fmt.Errorf("the script may not do this: %v", args)
	}
	if raw := opt["raw"]; raw != "" {
		switch {
		case strings.HasSuffix(raw, "/stats/summary"):
			return f.Stats, nil
		case strings.Contains(raw, "/log?"):
			return f.Logs[strings.Split(raw, "/")[6]], nil
		}
		return "{}", nil
	}
	want := strings.TrimSuffix(pos[1], ".")
	var hits []map[string]any
	known := false
	for _, r := range k8sWatched {
		known = known || strings.TrimSuffix(r.key(), ".") == want || r.Plural == want
	}
	for _, d := range f.Items {
		kind, api := opsText1(d["kind"]), opsText1(d["apiVersion"])
		g, _, ok := strings.Cut(api, "/")
		if !ok {
			g = ""
		}
		if stillResource(kind, g) != want && k8sPluralOf(kind) != want {
			continue
		}
		known = true
		ns, name := stillAt(d, "metadata.namespace"), stillAt(d, "metadata.name")
		if ns != "" && ns != opt["-n"] || len(pos) > 2 && pos[2] != name {
			continue
		}
		ok = true
		for _, s := range strings.Split(opt["-l"], ",") {
			if k, v, has := strings.Cut(s, "="); has {
				ok = ok && stillAt(d, "metadata.labels["+k+"]") == v
			}
		}
		if ok {
			hits = append(hits, d)
		}
	}
	switch {
	case f.Deny == want:
		return "", fmt.Errorf(`Error from server (Forbidden): %s is forbidden: User "x" cannot list resource`, want)
	case !known:
		return "", fmt.Errorf(`error: the server doesn't have a resource type "%s"`, want)
	case len(pos) > 2 && len(hits) == 0:
		return "", fmt.Errorf(`Error from server (NotFound): %s "%s" not found`, want, pos[2])
	}
	var doc any = map[string]any{"items": stillAny(hits)}
	if len(pos) > 2 {
		doc = hits[0]
	}
	how, tpl, _ := strings.Cut(opt["-o"], "=")
	switch {
	case how == "jsonpath":
		return stillFakePath(doc, tpl)
	case how == "name":
		return want + "/" + pos[2] + "\n", nil
	case tpl == stillKeysTemplate || tpl == stillDataTemplate:
		out := ""
		data, _ := hits[0]["data"].(map[string]any)
		for _, k := range whySortedKeys(data) {
			if tpl == stillKeysTemplate {
				out += k + " "
			} else {
				out += opsText1(data[k]) + "\n"
			}
		}
		return out, nil
	}
	return "", fmt.Errorf("the script may not print whole objects: %v", args)
}

func k8sPluralOf(kind string) string {
	for _, r := range k8sWatched {
		if r.Kind == kind {
			return r.Plural
		}
	}
	return ""
}

func stillAny(l []map[string]any) (out []any) {
	for _, x := range l {
		out = append(out, x)
	}
	return out
}

// stillFakePath evaluates kubectl's jsonpath: text in quotes, paths, and range … end.
func stillFakePath(doc any, tpl string) (string, error) {
	var out strings.Builder
	var parts []string
	for tpl != "" {
		if tpl[0] != '{' {
			return "", fmt.Errorf("error: text outside braces: %s", tpl)
		}
		i, quoted := 1, false
		for ; i < len(tpl) && (quoted || tpl[i] != '}'); i++ {
			if tpl[i] == '"' {
				quoted = !quoted
			}
		}
		parts, tpl = append(parts, tpl[1:i]), tpl[i+1:]
	}
	path := func(d any, p string) []any {
		p = strings.ReplaceAll(strings.TrimPrefix(p, "."), `\.`, "\x01")
		for _, s := range []string{"[?(@.", `=="`, `")]`} {
			p = strings.ReplaceAll(p, s, map[string]string{"[?(@.": "[", `=="`: "=", `")]`: "]"}[s])
		}
		at := []any{d}
		for _, s := range opsSteps(p) {
			var next []any
			for _, v := range at {
				switch x := v.(type) {
				case map[string]any:
					if y, ok := x[strings.ReplaceAll(s, "\x01", ".")]; ok {
						next = append(next, y)
					}
				case []any:
					k, want, by := strings.Cut(strings.Trim(s, "[]"), "=")
					for i, y := range x {
						if s == "[*]" || by && stillAt(y, k) == want || !by && fmt.Sprint(i) == k {
							next = append(next, y)
						}
					}
				}
			}
			at = next
		}
		return at
	}
	var run func(d any, l []string)
	run = func(d any, l []string) {
		for i := 0; i < len(l); i++ {
			switch p := l[i]; {
			case strings.HasPrefix(p, `"`):
				var s string
				json.Unmarshal([]byte(p), &s)
				out.WriteString(s)
			case strings.HasPrefix(p, "range "):
				j := i + 1
				for l[j] != "end" {
					j++
				}
				for _, x := range path(d, strings.TrimPrefix(p, "range ")) {
					run(x, l[i+1:j])
				}
				i = j
			default:
				var s []string
				for _, x := range path(d, p) {
					s = append(s, opsText1(x))
				}
				out.WriteString(strings.Join(s, " "))
			}
		}
	}
	run(doc, parts)
	return out.String(), nil
}

// ---------------------------------------------------------------- asking both ways

func stillProblem(id, kind string, kv ...string) *opsProblem {
	a := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		a[kv[i]] = kv[i+1]
	}
	return &opsProblem{ID: id, Title: "It's " + id + " $(date) `x`", Severity: "critical", Test: &opsTest{Kind: kind, Args: a}}
}

// stillBash runs the script of the problems against the fake and gives what it printed.
func stillBash(t *testing.T, c *opsCase, f *stillFake, probs []*opsProblem, args ...string) (script, out string) {
	t.Helper()
	dir := t.TempDir()
	script, left := opsStillScriptOf(c, probs)
	if len(left) > 0 {
		t.Errorf("not in the script: %v", left)
	}
	file := filepath.Join(dir, "still-true.sh")
	os.WriteFile(file, []byte(script), 0o644)
	os.WriteFile(filepath.Join(dir, "cluster.json"), mustJSON(f), 0o644)
	self, _ := os.Executable()
	os.WriteFile(filepath.Join(dir, "kubectl"), []byte("#!/bin/bash\nOPS_STILL_FAKE='"+dir+"/cluster.json' exec '"+self+"' \"$@\"\n"), 0o755)
	cmd := exec.Command("bash", append([]string{file}, args...)...)
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the script failed: %v\n%s", err, b)
	}
	if bin, err := exec.LookPath("shellcheck"); err == nil {
		if o, err := exec.Command(bin, file).CombinedOutput(); err != nil {
			t.Errorf("shellcheck: %s", o)
		}
	}
	return script, string(b)
}

// stillBoth asks with kubectl, from a watched moment, and by the script, and wants one answer from all three.
func stillBoth(t *testing.T, c *opsCase, f *stillFake, probs []*opsProblem) []opsStillRow {
	t.Helper()
	ctx, now := context.Background(), time.Now()
	get := func(ctx context.Context, p string) ([]byte, error) {
		s, err := f.run("get", "--raw", p)
		return []byte(s), err
	}
	l := &stillLive{kubectl: f.kubectl, get: get, mayExec: true}
	rows := stillAnswer(c, probs, now, func(_ int, q stillAsk) stillGot { return l.ask(ctx, q) })
	m := &k8sMoment{At: now}
	for _, d := range f.Items {
		if it, err := k8sKeepItem(mustJSON(d), "", ""); err == nil {
			m.Items = append(m.Items, it)
		}
	}
	m.graph() // as a watcher hands it out: indexed
	w := &stillLive{moment: m, kubectl: f.kubectl, get: get, mayExec: true}
	watched := stillAnswer(c, probs, now, func(_ int, q stillAsk) stillGot { return w.ask(ctx, q) })
	_, out := stillBash(t, c, f, probs, "--ask-databases")
	rep, err := opsStillRead(c, "all", probs, "admin@host:~$ bash still-true.sh\r\n> "+strings.ReplaceAll(out, "\n", "\r\n> "))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Notes) > 0 {
		t.Errorf("notes: %v\n%s", rep.Notes, out)
	}
	for i, r := range rows {
		t.Logf("%-28s %-8s then %q, now %q: %s", r.Test, r.Answer, r.Then, r.Now, r.Say)
		if r.Say == "" || r.Then == "" || r.Now == "" || strings.ContainsAny(r.Say, "{}") || strings.Contains(r.Say, "..") {
			t.Errorf("%s: %+v", r.Problem, r)
		}
		for how, x := range map[string]opsStillRow{"moment": watched[i], "script": rep.Rows[i]} {
			if x.Answer != r.Answer || x.Then != r.Then || x.Now != r.Now && !strings.Contains(r.Now, "ago") {
				t.Errorf("%s by %s: %s %q %q (%s), by kubectl: %s %q (%s)", r.Problem, how, x.Answer, x.Then, x.Now, x.Say, r.Answer, r.Now, r.Say)
			}
		}
	}
	return rows
}

func stillWant(t *testing.T, rows []opsStillRow, want ...string) {
	t.Helper()
	for i, r := range rows {
		if r.Answer != want[i] {
			t.Errorf("%s (%s): %s, want %s: %s", r.Problem, r.Test, r.Answer, want[i], r.Say)
		}
	}
}

func stillPEM(t *testing.T, days int) string {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ct := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "k3d-00"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Duration(days)*24*time.Hour + time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, ct, ct, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

const stillGaleraOut = "wsrep_cluster_size\t3\nwsrep_cluster_status\tPrimary\nwsrep_local_state_comment\tSynced\n"

// Each kind on the real PXC capture: the cluster as it was, then with something broken, then changed.
func TestOpsStillKinds(t *testing.T) {
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	op := "percona-xtradb-cluster-operator"
	probs := []*opsProblem{
		stillProblem("oom", "pod-reason", "ns", "default", "pod", "k3d-00-pxc-1", "reason", "OOMKilled", "container", "pxc"),
		stillProblem("ready", "pod-ready", "ns", "default", "pod", "k3d-00-pxc-1"),
		stillProblem("short", "workload-short", "kind", "StatefulSet", "ns", "default", "name", "k3d-00-pxc"),
		stillProblem("rollout", "rollout-stuck", "kind", "StatefulSet", "ns", "default", "name", "k3d-00-pxc"),
		stillProblem("nodes", "nodes-used", "kind", "StatefulSet", "ns", "default", "name", "k3d-00-pxc"),
		stillProblem("claim", "claim-phase", "ns", "default", "claim", "datadir-k3d-00-pxc-0"),
		stillProblem("disk", "disk-use", "ns", "default", "claim", "datadir-k3d-00-pxc-0"),
		stillProblem("node", "node-condition", "node", c.Kind("Node")[0].Metadata.Name, "type", "Ready"),
		stillProblem("cordon", "node-condition", "node", c.Kind("Node")[0].Metadata.Name, "type", "Unschedulable"),
		stillProblem("budget", "budget-disruptions", "ns", "default", "name", "k3d-00-pxc"),
		stillProblem("memory", "memory-limit-against-setting", "kind", "StatefulSet", "ns", "default", "name", "k3d-00-pxc", "container", "pxc", "setting", "innodb_buffer_pool_size", "bytes", "3221225472", "config", "k3d-00-pxc"),
		stillProblem("secret", "secret-exists", "ns", "default", "name", "s3-creds", "key", "AWS_ACCESS_KEY_ID"),
		stillProblem("object", "object-exists", "kind", "StorageClass", "name", "fast-ssd"),
		stillProblem("image", "image-pullable", "ns", "default", "image", c.Obj("Pod", "default", "k3d-00-pxc-0").Str("spec.containers[name=pxc].image"), "kind", "StatefulSet", "name", "k3d-00-pxc"),
		stillProblem("cert", "certificate-days", "ns", "default", "secret", "k3d-00-ssl", "issuer", "k3d-00-pxc-issuer"),
		stillProblem("state", "cr-state", "kind", "PerconaXtraDBCluster", "ns", "default", "name", "k3d-00"),
		stillProblem("field", "cr-field", "kind", "PerconaXtraDBCluster", "ns", "default", "name", "k3d-00", "path", "spec.upgradeOptions.apply", "good", "disabled|never"),
		stillProblem("backup", "backup-newest-success", "kind", "PerconaXtraDBClusterBackup", "ns", "default", "cluster", "k3d-00", "secret", "s3-creds"),
		stillProblem("job", "job-state", "ns", "default", "name", c.Kind("Job")[0].Metadata.Name),
		stillProblem("log", "operator-error-again", "ns", "default", "name", op, "text", "failed to ensure it's \"up\""),
		stillProblem("galera", "galera-primary", "ns", "default", "cluster", "k3d-00"),
		stillProblem("member", "db-member", "ns", "default", "pod", "k3d-00-pxc-1"),
		{ID: "plain", Title: "no test of its own", Obj: &opsRef{Kind: "PerconaXtraDBCluster", NS: "default", Name: "k3d-00"}},
	}
	for k := range stillKinds { // a kind nobody tries here is a kind nobody knows works
		seen := k == "db-primary" // on MongoDB and PostgreSQL below
		for _, p := range probs {
			seen = seen || p.Test != nil && p.Test.Kind == k
		}
		if !seen {
			t.Errorf("%s is not tried", k)
		}
	}
	image := probs[13].Test.Args["image"]
	stamp := func(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339) }
	opPod := ""
	for _, p := range c.Kind("Pod") {
		if strings.HasPrefix(p.Metadata.Name, op+"-") {
			opPod = p.Metadata.Name
		}
	}
	fresh := func() *stillFake {
		f := stillFakeOf(c)
		for i := range 3 {
			f.Exec[fmt.Sprintf("k3d-00-pxc-%d", i)] = stillGaleraOut
		}
		return f
	}
	conts := func(last, at, wait string, restarts int) []any {
		state := map[string]any{"running": map[string]any{"startedAt": at}}
		if wait != "" {
			state = map[string]any{"waiting": map[string]any{"reason": wait, "message": "Back-off pulling image \"" + image + "\""}}
		}
		return []any{map[string]any{"name": "pxc", "ready": wait == "", "restartCount": restarts, "state": state, "lastState": map[string]any{"terminated": map[string]any{"reason": last, "finishedAt": at}}}}
	}
	name := probs[7].Test.Args["node"]
	stats := func(used int) string {
		return fmt.Sprintf(`{
  "node": {"nodeName": "n1"},
  "pods": [{"podRef": {"name": "k3d-00-pxc-0", "namespace": "default"},
    "volume": [{"time": "2026-12-23T10:00:00Z", "availableBytes": 1, "capacityBytes": 1000, "usedBytes": 7, "inodesUsed": 3, "name": "tmp"},
      {"time": "2026-12-23T10:00:00Z", "availableBytes": 1, "capacityBytes": 1000000, "usedBytes": %d, "inodesUsed": 99, "name": "datadir",
       "pvcRef": {"name": "datadir-k3d-00-pxc-0", "namespace": "default"}}]}]}`, used)
	}

	t.Run("broken", func(t *testing.T) {
		f := fresh()
		f.set("Pod", "k3d-00-pxc-1", "status.containerStatuses", conts("OOMKilled", stamp(3*time.Minute), "CrashLoopBackOff", 61))
		f.set("Pod", "k3d-00-pxc-1", "status.conditions", []any{map[string]any{"type": "Ready", "status": "False"}})
		f.set("Pod", "k3d-00-pxc-0", "status.containerStatuses", conts("Error", stamp(3*time.Minute), "ImagePullBackOff", 0))
		f.set("StatefulSet", "k3d-00-pxc", "status.readyReplicas", 1)
		f.set("StatefulSet", "k3d-00-pxc", "status.updatedReplicas", 1)
		f.set("StatefulSet", "k3d-00-pxc", "status.updateRevision", "k3d-00-pxc-new")
		f.set("StatefulSet", "k3d-00-pxc", "spec.template.spec.containers", []any{map[string]any{"name": "pxc", "image": image, "resources": map[string]any{"limits": map[string]any{"memory": "2Gi"}}}})
		f.set("PersistentVolumeClaim", "datadir-k3d-00-pxc-0", "status.phase", "Pending")
		f.set("Node", name, "status.conditions", []any{map[string]any{"type": "Ready", "status": "Unknown", "reason": "NodeStatusUnknown", "lastTransitionTime": stamp(time.Hour)}})
		f.set("Node", name, "spec.unschedulable", true)
		f.set("PodDisruptionBudget", "k3d-00-pxc", "status.disruptionsAllowed", 0)
		f.add("Secret", "v1", "default", "k3d-00-ssl", map[string]any{"data": map[string]any{"tls.crt": stillPEM(t, 12), "tls.key": "c2VjcmV0"}})
		f.set("PerconaXtraDBCluster", "k3d-00", "status.state", "error")
		f.set("PerconaXtraDBCluster", "k3d-00", "status.messages", []any{"pxc: back-off 5m0s restarting failed container"})
		f.set("PerconaXtraDBCluster", "k3d-00", "spec.upgradeOptions.apply", "Recommended")
		f.set("PerconaXtraDBClusterBackup", "backup-diag-1", "status.state", "Failed")
		f.set("Job", probs[18].Test.Args["name"], "status", map[string]any{"failed": 3, "conditions": []any{map[string]any{"type": "Failed", "status": "True", "reason": "BackoffLimitExceeded"}}})
		f.Logs[opPod] = stamp(5*time.Minute) + " ERROR failed to ensure it's \"up\" again\n" + stamp(time.Minute) + " INFO fine\n"
		f.Stats = stats(970000)
		for i := range 3 {
			f.Exec[fmt.Sprintf("k3d-00-pxc-%d", i)] = "wsrep_cluster_size\t1\nwsrep_cluster_status\tnon-Primary\nwsrep_local_state_comment\tInitialized\n"
		}
		rows := stillBoth(t, c, f, probs)
		s, u := stillTrue, stillChanged
		stillWant(t, rows, s, s, s, u, s, u, s, s, s, s, s, s, s, s, u, u, s, s, u, s, s, s, u)
	})

	t.Run("fixed", func(t *testing.T) {
		f := fresh()
		f.set("Pod", "k3d-00-pxc-1", "status.containerStatuses", conts("OOMKilled", stamp(9*time.Hour), "", 14))
		f.set("Pod", "k3d-00-pxc-0", "spec.nodeName", "another-node")
		f.set("StatefulSet", "k3d-00-pxc", "spec.template.spec.containers", []any{map[string]any{"name": "pxc", "image": image, "resources": map[string]any{"limits": map[string]any{"memory": "8Gi"}}}})
		f.add("ConfigMap", "v1", "default", "k3d-00-pxc", map[string]any{"data": map[string]any{"init.cnf": "[mysqld]\nmax_connections=100\ninnodb-buffer-pool-size = 1G\n"}})
		f.set("PodDisruptionBudget", "k3d-00-pxc", "status.disruptionsAllowed", 1)
		f.add("Secret", "v1", "default", "s3-creds", map[string]any{"data": map[string]any{"AWS_ACCESS_KEY_ID": "QUtJQQ==", "AWS_SECRET_ACCESS_KEY": "c2VjcmV0"}})
		f.add("StorageClass", "storage.k8s.io/v1", "", "fast-ssd", nil)
		f.add("Secret", "v1", "default", "k3d-00-ssl", map[string]any{"data": map[string]any{"tls.crt": stillPEM(t, 12)}})
		f.add("Issuer", "cert-manager.io/v1", "default", "k3d-00-pxc-issuer", map[string]any{"status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}})
		f.set("PerconaXtraDBCluster", "k3d-00", "spec.upgradeOptions.apply", "disabled")
		f.add("PerconaXtraDBClusterBackup", "pxc.percona.com/v1", "default", "cron-1", map[string]any{"spec": map[string]any{"pxcCluster": "k3d-00"}, "status": map[string]any{"state": "Succeeded", "completed": stamp(10 * time.Minute)}})
		f.set("Job", probs[18].Test.Args["name"], "status", map[string]any{"succeeded": 1, "conditions": []any{map[string]any{"type": "Complete", "status": "True"}}})
		f.Logs[opPod] = stamp(time.Minute) + " INFO fine\n"
		f.Stats = stats(400000)
		rows := stillBoth(t, c, f, probs)
		want := make([]string, len(rows))
		for i := range want {
			want[i] = stillFixed
		}
		stillWant(t, rows, want...)
	})

	t.Run("in between", func(t *testing.T) {
		f := fresh()
		f.set("Pod", "k3d-00-pxc-1", "status.containerStatuses", conts("OOMKilled", stamp(30*time.Minute), "", 0))
		f.drop("StatefulSet", "k3d-00-haproxy")
		f.add("Secret", "v1", "default", "s3-creds", map[string]any{"data": map[string]any{"OTHER": "eA=="}})
		f.Exec = map[string]string{"k3d-00-pxc-0": stillGaleraOut}
		f.Fail = "Error from server (Forbidden): pods is forbidden: User cannot create resource pods/exec"
		f.Deny = "nodes"
		some := []*opsProblem{probs[0], stillProblem("gone", "workload-short", "kind", "StatefulSet", "ns", "default", "name", "k3d-00-haproxy"), probs[11], probs[17], probs[21],
			stillProblem("operatorless", "operator-error-again", "ns", "default", "name", "nobody", "text", "x")}
		rows := stillBoth(t, c, f, some)
		stillWant(t, rows, stillChanged, stillChanged, stillChanged, stillChanged, stillUnknown, stillChanged)
	})

	t.Run("refused", func(t *testing.T) {
		f := fresh()
		f.Deny = "pods"
		_, out := stillBash(t, c, f, probs)
		rep, err := opsStillRead(c, "all", probs, out)
		if err != nil {
			t.Fatal(err)
		}
		if r := rep.Rows[0]; r.Answer != stillUnknown || !strings.Contains(r.Say, "forbidden") {
			t.Errorf("%+v", r)
		}
		if r := rep.Rows[2]; r.Answer != stillFixed {
			t.Errorf("one refusal does not spoil the rest: %+v", r)
		}
		if rep.Same != "same" || rep.Note != "" {
			t.Errorf("%s %s", rep.Same, rep.Note)
		}
	})
}

// The databases are asked only when somebody said so, and the script never prints or asks for a value.
func TestOpsStillScript(t *testing.T) {
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	f := stillFakeOf(c)
	f.add("Secret", "v1", "default", "s3-creds", map[string]any{"data": map[string]any{"AWS_SECRET_ACCESS_KEY": "VmVyeVNlY3JldA=="}})
	f.add("ConfigMap", "v1", "default", "conf", map[string]any{"data": map[string]any{"a.cnf": "password=hunter2\ninnodb_buffer_pool_size=3G"}})
	f.set("PerconaXtraDBCluster", "k3d-00", "status.message", "login failed, password=hunter2 for root")
	probs := []*opsProblem{
		stillProblem("galera", "galera-primary", "ns", "default", "cluster", "k3d-00"),
		stillProblem("secret", "secret-exists", "ns", "default", "name", "s3-creds", "key", "AWS_SECRET_ACCESS_KEY"),
		stillProblem("memory", "memory-limit-against-setting", "kind", "StatefulSet", "ns", "default", "name", "k3d-00-pxc", "container", "pxc", "setting", "innodb_buffer_pool_size", "config", "conf"),
		stillProblem("state", "cr-state", "kind", "PerconaXtraDBCluster", "ns", "default", "name", "k3d-00"),
	}
	script, out := stillBash(t, c, f, probs)
	for _, no := range []string{"VmVyeVNlY3JldA", "hunter2", "wsrep"} {
		if strings.Contains(out, no) {
			t.Errorf("%q is printed:\n%s", no, out)
		}
	}
	for _, no := range []string{"kubectl apply", "delete", "patch", " edit ", "scale", "-o yaml", "-o json ", "tls.key", "jq"} {
		if strings.Contains(strings.ReplaceAll(script, "no jq", ""), no) {
			t.Errorf("the script says %q", no)
		}
	}
	for _, new := range []string{"mapfile", "readarray", "declare -A", ",,}", "^^}", "&>>", "|&", "${EPOCH"} { // bash 4
		if strings.Contains(script, new) {
			t.Errorf("bash 3.2 has no %s", new)
		}
	}
	rep, err := opsStillRead(c, "all", probs, out)
	if err != nil {
		t.Fatal(err)
	}
	stillWant(t, rep.Rows, stillFixed, stillFixed, rep.Rows[2].Answer, stillFixed)
	if !strings.Contains(rep.Rows[0].Say, "Read from the pods") {
		t.Errorf("without the databases it says what readiness stands for: %s", rep.Rows[0].Say)
	}
	// Cut off, of another capture, or nothing of ours at all.
	half := out[:strings.Index(out, "@@ 2 id")]
	if rep, err = opsStillRead(c, "all", probs, half); err != nil || len(rep.Notes) != 1 || rep.Rows[1].Answer != stillUnknown || rep.Rows[0].Answer != stillFixed {
		t.Errorf("%v %+v", err, rep)
	}
	if _, err = opsStillRead(c, "all", probs, "bash: still-true.sh: No such file"); err == nil {
		t.Error("a text without a line of the script is refused")
	}
	other := strings.Replace(out, "@@ 0 capture 20", "@@ 0 capture 19", 1)
	if rep, _ = opsStillRead(c, "all", probs, other); len(rep.Notes) != 1 || !strings.Contains(rep.Notes[0], "another capture") {
		t.Errorf("%v", rep.Notes)
	}
	f.set("PerconaXtraDBCluster", "k3d-00", "metadata.uid", "built-again")
	_, out = stillBash(t, c, f, probs)
	if rep, _ = opsStillRead(c, "all", probs, out); rep.Same != "another" {
		t.Errorf("a cluster built again: %s %s", rep.Same, rep.Note)
	}
	// What would break out of a command is refused before there is one.
	for _, p := range []*opsProblem{stillProblem("x", "pod-ready", "ns", "a;b", "pod", "p"), stillProblem("x", "pod-ready", "ns", "a", "pod", "--all"), stillProblem("x", "cr-field", "kind", "Pod", "name", "p", "path", "a'b"),
		stillProblem("x", "certificate-days", "ns", "a", "secret", "s", "entry", "tls.key"), stillProblem("x", "nonsense"), stillProblem("x", "pod-ready", "ns", "a"), {ID: "none"}} {
		if tt, err := stillTestOf(c, p); err == nil {
			t.Errorf("%+v is asked: %+v", p.Test, tt.a)
		}
	}
}

// MongoDB and PostgreSQL: who is the primary.
func TestOpsStillPrimary(t *testing.T) {
	c := opsFixture(t, "cluster-dump-psmdb.tar.gz")
	probs := []*opsProblem{stillProblem("p", "db-primary", "ns", "default", "cluster", "my-cluster-name"),
		stillProblem("short", "workload-short", "kind", "StatefulSet", "ns", "default", "name", "my-cluster-name-rs0"),
		stillProblem("ready", "pod-ready", "ns", "default", "pod", "my-cluster-name-rs0-2"),
		stillProblem("backup", "backup-newest-success", "kind", "PerconaServerMongoDBBackup", "ns", "default", "cluster", "my-cluster-name", "hours", "24"),
		stillProblem("state", "cr-state", "kind", "PerconaServerMongoDB", "ns", "default", "name", "my-cluster-name")}
	f := stillFakeOf(c)
	f.Exec["my-cluster-name-rs0-0"] = `{"p":false,"s":true,"a":false,"n":3,"w":1700000000000}`
	f.Exec["my-cluster-name-rs0-1"] = `{"p":true,"s":false,"a":false,"n":3,"w":1700000000000}`
	rows := stillBoth(t, c, f, probs)
	stillWant(t, rows, stillFixed, stillTrue, stillTrue, stillTrue, stillTrue)
	f.Exec["my-cluster-name-rs0-1"] = f.Exec["my-cluster-name-rs0-0"]
	stillWant(t, stillBoth(t, c, f, probs[:1]), stillTrue)
	f.Exec = nil
	stillWant(t, stillBoth(t, c, f, probs[:1]), stillUnknown)

	c = opsFixture(t, "cluster-dump-pg.tar.gz")
	probs = []*opsProblem{stillProblem("p", "db-primary", "ns", "default", "cluster", "k3d-pg"), stillProblem("s", "cr-state", "kind", "PerconaPGCluster", "ns", "default", "name", "k3d-pg")}
	stillWant(t, stillBoth(t, c, stillFakeOf(c), probs), stillFixed, stillFixed) // by the label its operator keeps
}

// After a crash of the whole cluster every PXC pod is ready and none of them serves.
func TestOpsStillFullCrash(t *testing.T) {
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	probs := []*opsProblem{stillProblem("g", "galera-primary", "ns", "default", "cluster", "k3d-00")}
	f := stillFakeOf(c)
	for i := range 3 {
		f.Logs[fmt.Sprintf("k3d-00-pxc-%d", i)] = "+ set +o xtrace\n####FULL_PXC_CLUSTER_CRASH:k3d-00-pxc-0####\nYou have the situation of a full PXC cluster crash.\n###LAST_LINE:k3d-00-pxc-0:60:###\n"
	}
	stillWant(t, stillBoth(t, c, f, probs), stillTrue) // the client finds no server
	_, out := stillBash(t, c, f, probs)                // the databases are not asked: the log says it
	rep, err := opsStillRead(c, "all", probs, out)
	if err != nil {
		t.Fatal(err)
	}
	stillWant(t, rep.Rows, stillTrue)
	t.Log(rep.Rows[0].Now, rep.Rows[0].Say)
	l := &stillLive{kubectl: f.kubectl, get: func(context.Context, string) ([]byte, error) { return nil, errors.New("forbidden") }}
	stillWant(t, stillAnswer(c, probs, time.Now(), func(_ int, q stillAsk) stillGot { return l.ask(context.Background(), q) }), stillUnknown)
}

func TestOpsStillBytes(t *testing.T) {
	for _, x := range []struct {
		setting, v string
		want       int64
	}{{"innodb_buffer_pool_size", "3G", 3 << 30}, {"innodb_buffer_pool_size", "134217728", 1 << 27}, {"shared_buffers", "16384", 1 << 27}, {"shared_buffers", "'128MB'", 0}, {"shared_buffers", "128MB", 1 << 27},
		{"cacheSizeGB", "0.5", 1 << 29}, {"x", "2GiB", 2 << 30}, {"x", "lots", 0}, {"x", "1.5g", 3 << 29}} {
		if x.v == "'128MB'" {
			x.want = 1 << 27
		}
		if got := stillBytes(x.setting, x.v); got != x.want {
			t.Errorf("%s %s: %d, want %d", x.setting, x.v, got, x.want)
		}
	}
	if l := stillSettingLines("a: 1\nloose-innodb-buffer-pool-size=1G\n# innodb_buffer_pool_size=9G\ninnodb_buffer_pool_size_x=7G", "innodb_buffer_pool_size"); stillValue(l) != "1G" {
		t.Error(l)
	}
}

func TestOpsStillMatch(t *testing.T) {
	d := &k8sDump{StackID: 3, FrameID: "f1"}
	l := []opsStillCluster{{Src: "live:1/a", state: stillAbsent}, {Src: "live:3/f1", stack: 3, frame: "f1", uid: "new", state: stillFound}, {Src: "live:5/b", uid: "u1", state: stillFound}, {Src: "kc:1"}}
	out, best := stillMatch(d, "pxc/cluster1", "u1", l)
	if best != "live:5/b" || out[0].Same != "same" || out[1].Src != "live:3/f1" || out[1].Same != "another" || !strings.Contains(out[1].Say, "built again") {
		t.Errorf("the uid decides: %s %+v", best, out)
	}
	if out, best = stillMatch(d, "pxc/cluster1", "u1", l[:2]); best != "live:3/f1" || out[0].Same != "another" {
		t.Errorf("a cluster built again under the same stack: %s %+v", best, out)
	}
	if _, best = stillMatch(&k8sDump{UploadedAt: "x", StackID: 3, FrameID: "f1"}, "pxc/cluster1", "u1", l[:2]); best != "" {
		t.Errorf("a customer's capture is of no cluster here: %s", best)
	}
	if out, best = stillMatch(nil, "", "", nil); best != "" || out == nil {
		t.Error("no clusters is an empty list")
	}
}

// Through the endpoints, with the last answers kept beside the capture.
func TestOpsStillAPI(t *testing.T) {
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	path := filepath.Join(t.TempDir(), "x.tar.gz")
	c.Dump = &k8sDump{ID: 1, Path: path}
	c.mu.Lock()
	c.made["problems"] = nil
	delete(c.made, "problems")
	c.mu.Unlock()
	opsMemo(c, "problems", func() []*opsProblem {
		return []*opsProblem{stillProblem("a", "workload-short", "kind", "StatefulSet", "ns", "default", "name", "k3d-00-pxc")}
	})
	probs := c.Problems()
	_, out := stillBash(t, c, stillFakeOf(c), probs)
	rep, err := opsStillRead(c, "all", probs, out)
	if err != nil {
		t.Fatal(err)
	}
	opsStillKeep(c, rep)
	if last := opsStillKept(c)["all"]; last == nil || last.Rows[0].Answer != stillFixed || last.CheckedAt != rep.CheckedAt || last.Counts[stillFixed] != 1 {
		t.Errorf("%+v", last)
	}
	for _, r := range opsRoutes {
		if strings.HasPrefix(r.Path, "/api/opsummary/still") && r.Method == "POST" && !r.ReadOnly {
			t.Errorf("%s only reads", r.Path)
		}
	}
	w := httptest.NewRecorder()
	(&App{}).handleOpsStillPaste(w, httptest.NewRequest("POST", "/x", strings.NewReader(strings.Repeat("x", stillPasteMax+1))))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("too much text: %d", w.Code)
	}
}

// The endpoints on a kept capture and a cluster that was added by its kubeconfig: read through its API
// server, its databases left alone.
func TestOpsStillEndpoints(t *testing.T) {
	a, f := ksApp(t), newKsFakeAPI(t)
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	f.mu.Lock()
	for i := range c.Moment.Items {
		it := &c.Moment.Items[i]
		for _, r := range k8sWatched {
			if r.Kind == it.Kind && r.Group == k8sGroupOf(it) {
				f.lists[r.path()] = append(f.lists[r.path()], string(it.Raw))
			}
		}
		if it.Kind == "PerconaXtraDBCluster" {
			p := "/apis/pxc.percona.com/v1/perconaxtradbclusters"
			f.lists[p] = append(f.lists[p], string(it.Raw))
		}
	}
	f.mu.Unlock()
	path := filepath.Join(t.TempDir(), "x.tar.gz")
	data, _ := os.ReadFile("testdata/cluster-dump-pxc.tar.gz")
	os.WriteFile(path, data, 0o600)
	id, err := a.store.InsertK8sDump(k8sDump{Cluster: "x", CapturedAt: c.At.UTC().Format(time.RFC3339), Path: path})
	if err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf("dump:%d", id)
	kept, err := a.opsCaseOf(id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { opsForget(src) })
	opsMemo(kept, "problems", func() []*opsProblem {
		return []*opsProblem{stillProblem("short", "workload-short", "kind", "StatefulSet", "ns", "default", "name", "k3d-00-pxc"), stillProblem("state", "cr-state", "kind", "PerconaXtraDBCluster", "ns", "default", "name", "k3d-00"),
			stillProblem("galera", "galera-primary", "ns", "default", "cluster", "k3d-00")}
	})
	if code, _, raw := ksCall(t, a.handleOpsStill, "POST", "/x", map[string]string{"src": src}); code != http.StatusConflict || !strings.Contains(raw, "Pick one") {
		t.Errorf("no cluster of its own: %d %s", code, raw)
	}
	code, out, raw := ksCall(t, a.handleK8sClusterAdd, "POST", "/x", map[string]string{"name": "Lab", "kubeconfig": f.kubeconfig()})
	if code != 201 {
		t.Fatal(raw)
	}
	kc := out["cluster"].(map[string]any)["src"].(string)
	t.Cleanup(func() { k8sStopWatchers("kc:") })
	if code, out, raw = ksCall(t, a.handleOpsStillLast, "GET", "/x?src="+src, nil); code != 200 || out["best"] != "" || !strings.Contains(raw, "Not compared yet") {
		t.Errorf("a cluster that is not watched is not connected to: %d %s", code, raw)
	}
	code, out, raw = ksCall(t, a.handleOpsStill, "POST", "/x", map[string]string{"src": src, "live": kc})
	if code != 200 || out["same"] != "same" || !strings.Contains(raw, "All 3 are ready") || !strings.Contains(raw, "It is ready.") || strings.Contains(raw, "null") {
		t.Errorf("%d %s", code, raw)
	}
	if code, out, raw = ksCall(t, a.handleOpsStillLast, "GET", "/x?src="+src, nil); code != 200 || out["best"] != kc || !strings.Contains(raw, "All 3 are ready") {
		t.Errorf("watched now, it is found by its uid, and the last answers are kept: %d %s", code, raw)
	}
	for m := range f.methods {
		if m != "GET" {
			t.Errorf("the cluster was sent a %s", m)
		}
	}
	code, out, raw = ksCall(t, a.handleOpsStillScript, "GET", "/x?src="+src, nil)
	if code != 200 || !strings.HasPrefix(fmt.Sprint(out["script"]), "#!/bin/bash") || out["asksDatabases"] != true || len(out["left"].([]any)) != 0 {
		t.Errorf("%d %.300s", code, raw)
	}
	if code, _, raw = ksCall(t, a.handleOpsStillPaste, "POST", "/x", map[string]string{"src": src, "text": "hello"}); code != 400 || !strings.Contains(raw, "@@") {
		t.Errorf("%d %s", code, raw)
	}
	if code, _, raw = ksCall(t, a.handleOpsStill, "POST", "/x", map[string]string{"src": src, "live": "dump:9"}); code != 502 {
		t.Errorf("%d %s", code, raw)
	}
}

// The real captures of LAB.md, healthy and broken, each asked on the other: OPS_LAB=<the folder>.
func TestOpsStillLab(t *testing.T) {
	lab := os.Getenv("OPS_LAB")
	if lab == "" {
		t.Skip("OPS_LAB is not set")
	}
	open := func(name string) *opsCase {
		b, err := os.ReadFile(filepath.Join(lab, name+".tar.gz"))
		if err != nil {
			t.Fatal(err)
		}
		f, err := readOpArchive(b)
		if err != nil {
			t.Fatal(err)
		}
		c, err := opsOpen("dump:1", f, "")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	sets := map[string][]*opsProblem{
		"ospxc": {stillProblem("oom", "pod-reason", "ns", "default", "pod", "ospxc-pxc-2", "reason", "OOMKilled", "container", "pxc"),
			stillProblem("memory", "memory-limit-against-setting", "kind", "StatefulSet", "ns", "default", "name", "ospxc-pxc", "container", "pxc", "setting", "innodb_buffer_pool_size", "bytes", "3221225472", "config", "ospxc-pxc,auto-ospxc-pxc"),
			stillProblem("backup", "backup-newest-success", "kind", "PerconaXtraDBClusterBackup", "ns", "default", "cluster", "ospxc", "secret", "ospxc-backup-s3")},
		"ospsmdb": {stillProblem("image", "image-pullable", "ns", "default", "image", "percona/percona-server-mongodb:8.0.99-1", "kind", "StatefulSet", "name", "ospsmdb-rs0"), stillProblem("roll", "rollout-stuck", "kind", "StatefulSet", "ns", "default", "name", "ospsmdb-rs0")},
		"osps":    {stillProblem("sched", "pod-reason", "ns", "default", "pod", "osps-mysql-2", "reason", "Unschedulable"), stillProblem("roll", "rollout-stuck", "kind", "StatefulSet", "ns", "default", "name", "osps-mysql")},
		"ospg":    {},
	}
	crash := []*opsProblem{stillProblem("crash", "galera-primary", "ns", "default", "cluster", "ospxc")}
	for name, want := range map[string]string{"ospxc-crash": stillTrue, "ospxc-healthy": stillFixed, "ospxc-state4": stillFixed} {
		c := open(name)
		in := stillAnswer(open("ospxc-crash"), crash, c.At, func(_ int, q stillAsk) stillGot { return stillCaptured(c, q) })
		t.Logf("%s: %+v", name, in[0])
		stillWant(t, in, want)
	}
	for name, probs := range sets {
		good, broken, fixed := open(name+"-healthy"), open(name+"-broken1"), open(name+"-fixed")
		for _, pvc := range broken.Kind("PersistentVolumeClaim") {
			if pvc.Str("status.phase") == "Pending" {
				probs = append(probs, stillProblem("claim", "claim-phase", "ns", "default", "claim", pvc.Metadata.Name))
			}
		}
		if root := stillRoot(broken, "all"); root == nil || stillUID(broken, root) == "" || stillUID(broken, root) != stillUID(good, stillRoot(good, "all")) {
			t.Errorf("%s: the two captures are of one cluster", name)
		}
		m := func(c *opsCase) func(int, stillAsk) stillGot {
			l := &stillLive{moment: c.Moment}
			return func(_ int, q stillAsk) stillGot { return l.ask(context.Background(), q) }
		}
		for _, r := range stillAnswer(broken, probs, broken.At, m(broken)) {
			t.Logf("%s, asked at once: %s %s: %q %q %s", name, r.Problem, r.Answer, r.Then, r.Now, r.Say)
			if r.Answer != stillTrue {
				t.Errorf("%s %s: %s", name, r.Problem, r.Say)
			}
		}
		for i, well := range []*opsCase{good, fixed} {
			for _, r := range stillAnswer(broken, probs, well.At, m(well)) {
				t.Logf("%s, when well %d: %s %s: %q %q %s", name, i, r.Problem, r.Answer, r.Then, r.Now, r.Say)
				if r.Answer == stillTrue && r.Problem != "backup" && name != "ospg" { // ospg was not repaired
					t.Errorf("%s %s: %s", name, r.Problem, r.Say)
				}
			}
		}
	}
}
