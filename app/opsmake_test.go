package main

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// opsFakeKube is a cluster of three members that does what a scenario needs to see.
type opsFakeKube struct {
	objs map[string]map[string]any // kind/name
	log  []string
	hook func(args []string)
}

func opsFakePod(cr string, i int) map[string]any {
	name := fmt.Sprintf("%s-pxc-%d", cr, i)
	var p map[string]any
	json.Unmarshal([]byte(`{"metadata":{"name":"`+name+`","labels":{"app.kubernetes.io/instance":"`+cr+`","app.kubernetes.io/component":"pxc"}},
	"spec":{"nodeName":"k3d-x-agent-0","containers":[{"name":"pxc","image":"percona/pxc:8.4","resources":{}}],"volumes":[{"name":"datadir","persistentVolumeClaim":{"claimName":"datadir-`+name+`"}},
	{"name":"o","secret":{"secretName":"maybe","optional":true}},{"name":"u","secret":{"secretName":"internal-`+cr+`"}}]},
	"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}],"containerStatuses":[{"name":"pxc","restartCount":0}]}}`), &p)
	return p
}

func opsNewFake() *opsFakeKube {
	k := &opsFakeKube{objs: map[string]map[string]any{}}
	for i := 0; i < 3; i++ {
		p := opsFakePod("c1", i)
		k.objs["pod/"+opsPodName(p)] = p
	}
	k.objs["pxc/c1"] = map[string]any{"spec": map[string]any{"pxc": map[string]any{"image": "percona/pxc:8.4", "resources": map[string]any{"requests": map[string]any{"cpu": "1"}}}}}
	k.objs["secret/internal-c1"] = map[string]any{"type": "Opaque", "data": map[string]any{"root": "cm9vdA=="}}
	return k
}

func (k *opsFakeKube) run(args ...string) (string, error) {
	k.log = append(k.log, strings.Join(args, " "))
	if len(args) > 2 && args[0] == "-n" {
		args = args[2:]
	}
	if k.hook != nil {
		k.hook(args)
	}
	switch args[0] {
	case "get":
		if args[1] == "pods" {
			var l []map[string]any
			for i := 0; i < 3; i++ {
				if p := k.objs[fmt.Sprintf("pod/c1-pxc-%d", i)]; p != nil {
					l = append(l, p)
				}
			}
			b, _ := json.Marshal(map[string]any{"items": l})
			return string(b), nil
		}
		o := k.objs[args[1]+"/"+args[2]]
		if o == nil {
			if strings.Contains(strings.Join(args, " "), "ignore-not-found") {
				return "", nil
			}
			return "", errors.New("Error from server (NotFound): " + args[2] + " not found")
		}
		b, _ := json.Marshal(o)
		return string(b), nil
	case "patch":
		var ops []struct {
			Op, Path string
			Value    any
		}
		if err := json.Unmarshal([]byte(args[len(args)-1]), &ops); err != nil {
			return "", err
		}
		for _, op := range ops {
			keys := strings.Split(strings.TrimPrefix(op.Path, "/"), "/")
			at := opsWalkPath(k.objs[args[1]+"/"+args[2]], keys[:len(keys)-1]).(map[string]any)
			if op.Op == "remove" {
				delete(at, keys[len(keys)-1])
			} else {
				at[keys[len(keys)-1]] = op.Value
			}
		}
	case "delete":
		if args[1] == "secret" {
			delete(k.objs, "secret/"+args[2])
		}
	}
	return "", nil
}

func (k *opsFakeKube) apply(m string) error {
	var o map[string]any
	if err := yaml.Unmarshal([]byte(m), &o); err != nil {
		return err
	}
	k.objs[strings.ToLower(opsText1(o["kind"]))+"/"+opsText1(opsAt(o, "metadata.name"))] = o
	return nil
}

func opsFakeRun(k *opsFakeKube) *opsMakeRun {
	return &opsMakeRun{ctx: nil, op: "pxc", cr: "c1", ns: "db", keep: map[string]string{}, kube: k.run, apply: k.apply,
		wait: func(_ time.Duration, look func() (bool, string)) (string, error) {
			for i := 0; i < 40; i++ {
				if ok, s := look(); ok {
					return s, nil
				}
			}
			_, s := look()
			return "", errors.New(s)
		}}
}

func opsMust(t *testing.T, r *opsMakeRun, id string, undo bool) {
	t.Helper()
	if err := r.run(opsScenarioOf(id), undo, func(int, string, string) {}); err != nil {
		t.Fatalf("%s undo=%v: %v", id, undo, err)
	}
}

func TestOpsMakeImageAndBack(t *testing.T) {
	k := opsNewFake()
	r := opsFakeRun(k)
	img := func() string { return opsText1(opsAt(k.objs["pxc/c1"], "spec.pxc.image")) }
	k.hook = func(a []string) {
		st := map[string]any{"name": "pxc"}
		if strings.Contains(img(), opsMakeBadTag) {
			st["state"] = map[string]any{"waiting": map[string]any{"reason": "ImagePullBackOff"}}
		}
		k.objs["pod/c1-pxc-2"]["status"].(map[string]any)["containerStatuses"] = []any{st}
	}
	opsMust(t, r, "image-pull", false)
	if img() != "percona/pxc:"+opsMakeBadTag {
		t.Errorf("image %s", img())
	}
	if err := r.run(opsScenarioOf("unschedulable"), false, func(int, string, string) {}); err == nil || !strings.Contains(err.Error(), "still in effect") {
		t.Errorf("a second scenario on top of the first: %v", err)
	}
	// A DBCanvas that was restarted has only what the cluster keeps.
	opsMust(t, opsFakeRun(k), "image-pull", true)
	if img() != "percona/pxc:8.4" {
		t.Errorf("not put back: %s", img())
	}
	if err := opsFakeRun(k).run(opsScenarioOf("image-pull"), true, func(int, string, string) {}); err == nil {
		t.Error("undone twice")
	}
}

func TestOpsMakeSecretAndBack(t *testing.T) {
	k := opsNewFake()
	k.hook = func(a []string) {
		ph, ready := "Running", "True"
		if k.objs["secret/internal-c1"] == nil {
			ph, ready = "Pending", "False"
		}
		st := k.objs["pod/c1-pxc-2"]["status"].(map[string]any)
		st["phase"], st["conditions"] = ph, []any{map[string]any{"type": "Ready", "status": ready}}
	}
	opsMust(t, opsFakeRun(k), "secret-absent", false)
	if k.objs["secret/internal-c1"] != nil || k.objs["secret/"+opsMakeKept+"internal-c1"] == nil {
		t.Error("the Secret is not gone, or not kept")
	}
	if cm, _ := json.Marshal(k.objs["configmap/"+opsMakeMap]); strings.Contains(string(cm), "cm9vdA") {
		t.Error("a Secret's value is in a ConfigMap")
	}
	opsMust(t, opsFakeRun(k), "secret-absent", true)
	if opsText1(opsAt(k.objs["secret/internal-c1"], "data.root")) != "cm9vdA==" || k.objs["secret/"+opsMakeKept+"internal-c1"] != nil {
		t.Errorf("the Secret is not back: %v", k.objs["secret/internal-c1"])
	}
}

// Memory is never filled in a container without a limit, and never while a member is down.
func TestOpsMakeOOMNeedsALimit(t *testing.T) {
	k := opsNewFake()
	err := opsFakeRun(k).run(opsScenarioOf("oom"), false, func(int, string, string) {}) // the fake never rolls the limit out
	if err == nil {
		t.Error("went on without a limit")
	}
	for _, l := range k.log {
		if strings.Contains(l, "/dev/zero") {
			t.Error("filled the memory without a limit")
		}
	}
	k = opsNewFake()
	k.objs["pod/c1-pxc-0"]["status"].(map[string]any)["conditions"] = []any{}
	if err := opsFakeRun(k).run(opsScenarioOf("node-cordoned"), false, func(int, string, string) {}); err == nil || !strings.Contains(err.Error(), "2 of 3") {
		t.Errorf("acts on a cluster that is not healthy: %v", err)
	}
}

func TestOpsMakeExpired(t *testing.T) {
	now := time.Now()
	first, _, _, err := opsExpired([]byte(opsAnyCert(t)), nil, now)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := pem.Decode(first)
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil || !c.NotAfter.Before(now) || len(c.DNSNames) == 0 {
		t.Errorf("%v %v %v", err, c.NotAfter, c.DNSNames)
	}
}

func opsAnyCert(t *testing.T) string {
	t.Helper()
	srv := httptest.NewTLSServer(nil)
	defer srv.Close()
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
}

func TestOpsMakeEveryScenarioIsWhole(t *testing.T) {
	_ = base64.StdEncoding
	for i := range opsScenarios {
		s := &opsScenarios[i]
		for op := range opdDoCRs {
			v := s.view(&opsMakeRun{op: op, cr: "c", ns: "n"})
			if v.Not == "" && (len(v.Steps) == 0 || len(v.Undo) == 0 || v.Undoes == "" || v.Shows == "") {
				t.Errorf("%s on %s: %+v", s.id, op, v)
			}
		}
	}
	for _, id := range []string{"oom", "secret-absent", "image-pull", "claim-pending", "cert-expired", "node-lost", "unschedulable", "crash-loop", "galera-down", "backup-fail", "disk-full"} {
		if opsScenarioOf(id) == nil && opsMakeCannot[id] == "" {
			t.Errorf("problem names %s, and nothing here answers", id)
		}
	}
}

// Only a cluster whose deployment recorded that it is a copy is ever touched.
func TestOpsMakeOnlyOnACopy(t *testing.T) {
	app := newTestApp(t)
	st, err := app.store.CreateStack("mine", "8h", nil, json.RawMessage(`{"nodes":[{"id":"n","type":"k3d","label":"n","frameId":"f"}],"frames":[{"id":"f","type":"k3d","label":"c1","k3dOperator":"pxc","k3dCopyOf":"written in later"}],"edges":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	put := func(copyOf string) {
		cfg, _ := json.Marshal(k3dConfig{Role: "server", Operator: "pxc", ClusterName: "c1", Namespace: "db", CopyOf: copyOf})
		app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n", ContainerID: "x", State: DeployRunning, Config: cfg})
	}
	put("")
	req := httptest.NewRequest("GET", "/", nil)
	if _, _, _, _, code, err := app.opsMakeTarget(req, st.ID, "f"); err == nil || code != 403 {
		t.Errorf("a cluster that is no copy: %d %v", code, err)
	}
	put("shop/orders in capture 3")
	if _, _, _, r, code, err := app.opsMakeTarget(req, st.ID, "f"); err != nil || r.cr != "c1" {
		t.Errorf("a copy: %d %v", code, err)
	}
}
