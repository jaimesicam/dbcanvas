package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/yaml"
)

// opsmake.go: "Make it happen" (spec section 12): a problem of a capture brought about on a copy of
// the cluster, step by step, and undone again.
//
// It breaks clusters on purpose, so the server is strict about which: only a K3D cluster of this
// DBCanvas whose deployment recorded that it was built as a copy (k3dConfig.CopyOf). The design is not
// enough: writing k3dCopyOf into the design of a cluster that already runs does not make it one.
//
// What an undo needs is kept in the cluster itself (ConfigMap dbcanvas-make, and for a Secret a
// Secret beside it), so a DBCanvas that was restarted can still put things back.

const (
	opsMakeMap     = "dbcanvas-make"
	opsMakeKept    = "dbcanvas-kept-"
	opsMakeBadTag  = "dbcanvas-no-such-tag"
	opsMakeTimeout = 30 * time.Minute
)

var opsMakePoll = 5 * time.Second // shorter in a test

// opsMakeRun is one run of a scenario: the cluster it acts on, and what it keeps for the undo.
type opsMakeRun struct {
	ctx  context.Context
	op   string // the operator's key
	cr   string
	ns   string
	cfg  k3dConfig
	keep map[string]string
	// the only ways out of here
	kube  func(args ...string) (string, error)
	apply func(manifest string) error
	node  func(name string, start bool) error                                 // the container of a k3s node
	sim   func(method, path string, body any) error                           // the copy's Performance Sim
	wait  func(max time.Duration, look func() (bool, string)) (string, error) // looks until it is so
}

type opsMakeStep struct {
	title string
	cmd   string
	do    func(r *opsMakeRun) (string, error)
}

type opsScenario struct {
	id, title string
	what      string // what is done, in a sentence or two
	shows     string // what to see on the copy
	undoes    string // what the undo does
	not       map[string]string
	steps     func(r *opsMakeRun) []opsMakeStep
	undo      func(r *opsMakeRun) []opsMakeStep
}

// ---------------------------------------------------------------- which scenario a problem has

// opsMakeRules are the problem rules that name no scenario of their own and have one all the same.
var opsMakeRules = map[string]string{
	"oom-setting": "oom", "storage-class-absent": "claim-pending", "crash-loop": "crash-loop", "crash-config": "crash-loop",
	"operator-off": "operator-down", "drain-blocked": "budget-blocked", "budget-never": "budget-blocked",
	"backup-failing": "backup-fail", "node-cordoned": "node-cordoned",
}

// opsMakeOf is the scenario of a problem: the one it names, else the one its rule has.
func opsMakeOf(p *opsProblem) string {
	if p == nil {
		return ""
	}
	if p.MakeIt != "" {
		return p.MakeIt
	}
	if id := opsMakeRules[p.Rule]; id != "" {
		return id
	}
	if opsScenarioOf(p.Rule) != nil || opsMakeCannot[p.Rule] != "" {
		return p.Rule
	}
	return ""
}

// opsMakeCannot are failures that are known and are not made here, with the reason.
var opsMakeCannot = map[string]string{
	"disk-full": "DBCanvas does not fill a disk on purpose: a K3D volume is a directory of this machine without a size of its own, so filling it would fill this machine's disk.",
}

func opsScenarioOf(id string) *opsScenario {
	for i := range opsScenarios {
		if opsScenarios[i].id == id {
			return &opsScenarios[i]
		}
	}
	return nil
}

// ---------------------------------------------------------------- the cluster, as the steps need it

// opsHolder is where the custom resource keeps the settings of the database's pods.
func opsHolder(op string) []string {
	switch op {
	case "pxc":
		return []string{"spec", "pxc"}
	case "ps":
		return []string{"spec", "mysql"}
	case "psmdb":
		return []string{"spec", "replsets", "0"}
	case "pg", "pgo":
		return []string{"spec", "instances", "0"}
	}
	return []string{"spec"}
}

func opsImagePath(op string) []string {
	switch op {
	case "pxc":
		return []string{"spec", "pxc", "image"}
	case "ps":
		return []string{"spec", "mysql", "image"}
	case "cnpg":
		return []string{"spec", "imageName"}
	}
	return []string{"spec", "image"}
}

var opsCpDBContainer = map[string]string{"pxc": "pxc", "ps": "mysql", "psmdb": "mongod", "pg": "database", "pgo": "database", "cnpg": "postgres"}

func (r *opsMakeRun) res() string { return opdDoCRs[r.op].Res }

func (r *opsMakeRun) k(args ...string) (string, error) {
	return r.kube(append([]string{"-n", r.ns}, args...)...)
}

func (r *opsMakeRun) get(kind, name string) (map[string]any, error) {
	out, err := r.k("get", kind, name, "-o", "json")
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal([]byte(out), &m)
}

func (r *opsMakeRun) pods() ([]map[string]any, error) {
	out, err := r.k("get", "pods", "-o", "json")
	if err != nil {
		return nil, err
	}
	var l struct{ Items []map[string]any }
	return l.Items, json.Unmarshal([]byte(out), &l)
}

func opsPodName(p map[string]any) string { return opsText1(opsAt(p, "metadata.name")) }

func opsPodReady(p map[string]any) bool {
	return opsText1(opsAt(p, "status.conditions[type=Ready].status")) == "True"
}

func opsPodLabels(p map[string]any) map[string]any {
	m, _ := opsAt(p, "metadata.labels").(map[string]any)
	return m
}

func opsPodPrimary(p map[string]any) bool {
	l := opsPodLabels(p)
	for _, k := range []string{"postgres-operator.crunchydata.com/role", "cnpg.io/instanceRole", "role"} {
		if v := opsText1(l[k]); v == "primary" || v == "master" {
			return true
		}
	}
	return opsText1(l["mysql.percona.com/primary"]) == "true"
}

func opsPodClaim(p map[string]any) string {
	for _, v := range opsList(opsAt(p, "spec.volumes")) {
		if s := opsText1(opsAt(v, "persistentVolumeClaim.claimName")); s != "" {
			return s
		}
	}
	return ""
}

// members are the cluster's database pods, the primary last.
func (r *opsMakeRun) members() ([]map[string]any, error) {
	all, err := r.pods()
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, p := range all {
		l := opsPodLabels(p)
		mine := false
		for _, k := range []string{"app.kubernetes.io/instance", "postgres-operator.crunchydata.com/cluster", "cnpg.io/cluster"} {
			mine = mine || opsText1(l[k]) == r.cr
		}
		if !mine || opsPodClaim(p) == "" || opsText1(l["postgres-operator.crunchydata.com/data"]) == "pgbackrest" ||
			opsText1(l["app.kubernetes.io/component"]) == "proxysql" || opsText1(opsAt(p, "metadata.deletionTimestamp")) != "" {
			continue
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := opsPodPrimary(out[i]), opsPodPrimary(out[j]); a != b {
			return b
		}
		return opsPodName(out[i]) > opsPodName(out[j])
	})
	return out, nil
}

// victim is the member a scenario acts on: not the primary where the labels tell, and only when others
// are left to serve.
func (r *opsMakeRun) victim() (map[string]any, error) {
	l, err := r.members()
	if err != nil {
		return nil, err
	}
	ready := 0
	var pick map[string]any
	for _, p := range l {
		if opsPodReady(p) {
			ready++
			if pick == nil {
				pick = p
			}
		}
	}
	switch {
	case len(l) == 0:
		return nil, errors.New("the copy has no database pod yet. Wait until it is ready")
	case ready < len(l):
		return nil, fmt.Errorf("only %d of %d database pods are ready. Wait until the copy is healthy, so that what happens next has one cause", ready, len(l))
	}
	return pick, nil
}

func (r *opsMakeRun) victimName() (string, error) {
	p, err := r.victim()
	if err != nil {
		return "", err
	}
	r.keep["pod"] = opsPodName(p)
	return r.keep["pod"], nil
}

func opsPointer(path []string) string {
	var b strings.Builder
	for _, p := range path {
		b.WriteString("/" + strings.ReplaceAll(strings.ReplaceAll(p, "~", "~0"), "/", "~1"))
	}
	return b.String()
}

func opsWalkPath(v any, path []string) any {
	for _, p := range path {
		switch x := v.(type) {
		case map[string]any:
			v = x[p]
		case []any:
			n, err := strconv.Atoi(p)
			if err != nil || n >= len(x) {
				return nil
			}
			v = x[n]
		default:
			return nil
		}
	}
	return v
}

// change writes one field of the custom resource and keeps what it was.
func (r *opsMakeRun) change(path []string, now func(was any) any) (any, error) {
	cr, err := r.get(r.res(), r.cr)
	if err != nil {
		return nil, err
	}
	was := opsWalkPath(cr, path)
	kept, _ := json.Marshal(was)
	var copied any
	json.Unmarshal(kept, &copied)
	v := now(copied)
	undo := map[string]any{"op": "add", "path": opsPointer(path), "value": was}
	if was == nil {
		undo = map[string]any{"op": "remove", "path": opsPointer(path)}
	}
	u, _ := json.Marshal([]any{undo})
	do, _ := json.Marshal([]any{map[string]any{"op": "add", "path": opsPointer(path), "value": v}})
	if _, err := r.k("patch", r.res(), r.cr, "--type=json", "-p", string(do)); err != nil {
		return nil, err
	}
	r.keep["patch"] = string(u)
	return v, nil
}

// putBack says that the field an undo takes away is gone already: an undo that is done a second time.
// The API server words its refusal in more than one way.
func (r *opsMakeRun) putBack() bool {
	var l []struct{ Op, Path string }
	if json.Unmarshal([]byte(r.keep["patch"]), &l) != nil || len(l) != 1 || l[0].Op != "remove" {
		return false
	}
	cr, err := r.get(r.res(), r.cr)
	if err != nil {
		return false
	}
	var path []string
	for _, s := range strings.Split(strings.TrimPrefix(l[0].Path, "/"), "/") {
		path = append(path, strings.NewReplacer("~1", "/", "~0", "~").Replace(s))
	}
	return opsWalkPath(cr, path) == nil
}

func opsStepRestore(what string) opsMakeStep {
	return opsMakeStep{title: "Put the custom resource back", cmd: "kubectl patch … (" + what + " as it was)", do: func(r *opsMakeRun) (string, error) {
		if r.keep["patch"] == "" {
			return "Nothing was changed.", nil
		}
		if _, err := r.k("patch", r.res(), r.cr, "--type=json", "-p", r.keep["patch"]); err != nil && !strings.Contains(err.Error(), "nonexistent") && !r.putBack() {
			return "", err
		}
		return "The custom resource says " + what + " as before.", nil
	}}
}

// opsStepUnstick deletes pods a StatefulSet does not replace by itself: one that never became ready is
// left at the revision it was made with.
var opsStepUnstick = opsMakeStep{title: "Delete the pods that are stuck on the old setting", cmd: "kubectl delete pod POD", do: func(r *opsMakeRun) (string, error) {
	l, err := r.members()
	if err != nil {
		return "", err
	}
	n := 0
	for _, p := range l {
		if !opsPodReady(p) {
			if _, err := r.k("delete", "pod", opsPodName(p), "--wait=false"); err != nil {
				return "", err
			}
			n++
		}
	}
	if n == 0 {
		return "None is stuck.", nil
	}
	return fmt.Sprintf("Deleted %d; Kubernetes makes them again.", n), nil
}}

var opsStepHealthy = opsMakeStep{title: "Wait until every member is ready", do: func(r *opsMakeRun) (string, error) {
	// Between two members of a rolling update all of them can be ready for a moment: the pods must be
	// those of the newest revision too, and it must hold.
	held := 0
	stuck := map[string]time.Time{}
	// An operator that waits for a pod of the old setting looks at the custom resource again only when it
	// gives up waiting: that alone can take a quarter of an hour.
	return r.wait(25*time.Minute, func() (bool, string) {
		l, err := r.members()
		if err != nil {
			return false, err.Error()
		}
		n := 0
		for _, p := range l {
			name := opsPodName(p)
			if opsPodReady(p) {
				n++
			}
			// A pod that was made again before the operator had changed the StatefulSet is stuck on the
			// old setting once more, and nothing replaces it.
			if opsPodReady(p) || opsUnscheduled(p) == "" && opsWaiting(p, "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "CreateContainerConfigError") == "" {
				delete(stuck, name)
			} else if t, ok := stuck[name]; !ok {
				stuck[name] = time.Now()
			} else if time.Since(t) > 45*time.Second {
				r.k("delete", "pod", name, "--wait=false")
				stuck[name] = time.Now().Add(time.Minute) // give the next one longer
			}
		}
		said := fmt.Sprintf("%d of %d database pods are ready.", n, len(l))
		if len(l) == 0 || n < len(l) {
			held = 0
			return false, said
		}
		if name := r.rolling(); name != "" {
			held = 0
			return false, said + " " + name + " is still being updated."
		}
		held++
		return held >= 4, said
	})
}}

// rolling names a StatefulSet of the copy whose pods are not all there, ready and of the newest revision; "" for none.
func (r *opsMakeRun) rolling() string {
	out, err := r.k("get", "statefulsets", "-o", `jsonpath={range .items[*]}{.metadata.name}{"|"}{.spec.replicas}{"|"}{.status.readyReplicas}{"|"}{.status.updatedReplicas}{"\n"}{end}`)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(l), "|")
		if len(f) != 4 || f[1] == "0" || !strings.HasPrefix(f[0], r.cr) {
			continue
		}
		if f[2] != f[1] || f[3] != "" && f[3] != f[1] {
			return f[0]
		}
	}
	return ""
}

// opsStepStopped waits until the member is seen failing.
func opsStepStopped(title string, look func(p map[string]any) string) opsMakeStep {
	return opsMakeStep{title: title, cmd: "kubectl get pods -w", do: func(r *opsMakeRun) (string, error) {
		return r.wait(12*time.Minute, func() (bool, string) {
			l, err := r.members()
			if err != nil {
				return false, err.Error()
			}
			for _, p := range l {
				if s := look(p); s != "" {
					return true, opsPodName(p) + ": " + s
				}
			}
			return false, "No pod shows it yet."
		})
	}}
}

func opsWaiting(p map[string]any, reasons ...string) string {
	for _, list := range []string{"status.initContainerStatuses", "status.containerStatuses"} {
		for _, s := range opsList(opsAt(p, list)) {
			w := opsText1(opsAt(s, "state.waiting.reason"))
			for _, x := range reasons {
				if w == x {
					return w
				}
			}
		}
	}
	return ""
}

func opsUnscheduled(p map[string]any) string {
	if opsText1(opsAt(p, "status.conditions[type=PodScheduled].status")) == "False" {
		return "Pending, " + opsCpShort(opsAt(p, "status.conditions[type=PodScheduled].message"))
	}
	return ""
}

func opsNotRunning(p map[string]any) string {
	if ph := opsText1(opsAt(p, "status.phase")); ph == "Pending" {
		return "Pending, not started"
	}
	return ""
}

// ---- the operator, out of the way and back

func (r *opsMakeRun) operator() (ns, name string) {
	switch r.op {
	case "pxc":
		return r.ns, "percona-xtradb-cluster-operator"
	case "ps":
		return r.ns, "percona-server-mysql-operator"
	case "psmdb":
		return r.ns, "percona-server-mongodb-operator"
	case "pg":
		return r.ns, "percona-postgresql-operator"
	case "pgo":
		return r.ns, pgoDeployment
	case "cnpg":
		return cnpgNamespace, cnpgOperatorDeployment
	}
	return r.ns, ""
}

func opsStepOperator(r *opsMakeRun, up bool) opsMakeStep {
	ns, name := r.operator()
	n, title, said := "0", "Stop the operator, which would put it right again", "The operator is stopped."
	if up {
		n, title, said = "1", "Start the operator", "The operator runs again."
	}
	return opsMakeStep{title: title, cmd: "kubectl -n " + ns + " scale deployment " + name + " --replicas=" + n, do: func(r *opsMakeRun) (string, error) {
		if _, err := r.kube("-n", ns, "scale", "deployment", name, "--replicas="+n); err != nil {
			return "", err
		}
		// cert-manager writes the certificates again by itself where it is installed.
		if out, err := r.kube("-n", "cert-manager", "get", "deployment", "cert-manager", "-o", "name", "--ignore-not-found"); err == nil && strings.TrimSpace(out) != "" {
			if _, err := r.kube("-n", "cert-manager", "scale", "deployment", "cert-manager", "--replicas="+n); err != nil {
				return "", err
			}
		}
		return said, nil
	}}
}

// ---- Secrets, kept as a Secret beside the one that is broken

func opsBareSecret(s map[string]any, name string) string {
	out := map[string]any{"apiVersion": "v1", "kind": "Secret", "type": s["type"], "data": s["data"],
		"metadata": map[string]any{"name": name, "labels": opsAt(s, "metadata.labels"), "annotations": opsAt(s, "metadata.annotations")}}
	b, _ := yaml.Marshal(out)
	return string(b)
}

func (r *opsMakeRun) keepSecret(name string) (map[string]any, error) {
	s, err := r.get("secret", name)
	if err != nil {
		return nil, err
	}
	kept := map[string]any{"type": "Opaque", "data": s["data"]} // a kept copy must not look like one the operator owns
	if err := r.apply(opsBareSecret(kept, opsMakeKept+name)); err != nil {
		return nil, err
	}
	r.keep["secrets"] = strings.TrimPrefix(r.keep["secrets"]+","+name, ",")
	r.keep["type:"+name] = opsText1(s["type"])
	return s, nil
}

var opsStepSecretsBack = opsMakeStep{title: "Put the Secret back", cmd: "kubectl apply -f - (the Secret kept as " + opsMakeKept + "NAME)", do: func(r *opsMakeRun) (string, error) {
	var names []string
	for _, n := range strings.Split(r.keep["secrets"], ",") {
		if n == "" {
			continue
		}
		s, err := r.get("secret", opsMakeKept+n)
		if err != nil {
			return "", err
		}
		s["type"] = firstNonEmpty(r.keep["type:"+n], "Opaque")
		if err := r.apply(opsBareSecret(map[string]any{"type": s["type"], "data": s["data"]}, n)); err != nil {
			return "", err
		}
		if _, err := r.k("delete", "secret", opsMakeKept+n, "--ignore-not-found"); err != nil {
			return "", err
		}
		names = append(names, n)
	}
	return "Back: " + strings.Join(names, ", ") + ".", nil
}}

// opsPodSecrets are the Secrets a pod cannot start without.
func opsPodSecrets(p map[string]any) (out []string) {
	add := func(name, optional any) {
		if n := opsText1(name); n != "" && opsText1(optional) != "true" {
			for _, x := range out {
				if x == n {
					return
				}
			}
			out = append(out, n)
		}
	}
	for _, v := range opsList(opsAt(p, "spec.volumes")) {
		add(opsAt(v, "secret.secretName"), opsAt(v, "secret.optional"))
		for _, s := range opsList(opsAt(v, "projected.sources")) {
			add(opsAt(s, "secret.name"), opsAt(s, "secret.optional"))
		}
	}
	return out
}

var opsStepDeletePod = opsMakeStep{title: "Delete one member's pod, so that it has to start again", cmd: "kubectl delete pod POD", do: func(r *opsMakeRun) (string, error) {
	if _, err := r.k("delete", "pod", r.keep["pod"], "--wait=false"); err != nil {
		return "", err
	}
	return r.keep["pod"] + " is deleted. Its data stays on its volume.", nil
}}

var opsStepPick = opsMakeStep{title: "Pick a member", cmd: "kubectl get pods", do: func(r *opsMakeRun) (string, error) {
	n, err := r.victimName()
	if err != nil {
		return "", err
	}
	return n, nil
}}

// ---- certificates

// opsExpired makes a server certificate that ended yesterday, for the names of the one in place, with
// an authority of its own added to the ones already trusted.
func opsExpired(old, trusted []byte, now time.Time) (crt, key, ca []byte, err error) {
	blk, _ := pem.Decode(old)
	if blk == nil {
		return nil, nil, nil, errors.New("the Secret holds no certificate")
	}
	was, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return nil, nil, nil, err
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	caT := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), Subject: was.Issuer, NotBefore: now.AddDate(-1, 0, 0), NotAfter: now.AddDate(1, 0, 0),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caT, caT, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, nil, err
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano() + 1), Subject: was.Subject, NotBefore: now.AddDate(0, 0, -91), NotAfter: now.AddDate(0, 0, -1),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames: was.DNSNames, IPAddresses: was.IPAddresses}
	caCert, _ := x509.ParseCertificate(caDER)
	der, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, nil, err
	}
	kb, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		return nil, nil, nil, err
	}
	enc := func(t string, b []byte) []byte { return pem.EncodeToMemory(&pem.Block{Type: t, Bytes: b}) }
	return enc("CERTIFICATE", der), enc("PRIVATE KEY", kb), append(enc("CERTIFICATE", caDER), trusted...), nil
}

func opsCertSecrets(op, cr string) []string {
	switch op {
	case "pg", "pgo":
		return []string{cr + "-cluster-cert"}
	case "cnpg":
		return []string{cr + "-server"}
	case "ps":
		return []string{cr + "-ssl"}
	}
	return []string{cr + "-ssl", cr + "-ssl-internal"}
}

// ---------------------------------------------------------------- the scenarios

func opsNotOn(why string, ops ...string) map[string]string {
	m := map[string]string{}
	for _, o := range ops {
		m[o] = why
	}
	return m
}

const opsEverestWrites = "On OpenEverest the database's custom resource is written by Everest, which would undo the change at once."

func opsCpMerge(ms ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

func opsCRCmd(r *opsMakeRun, path []string, v string) string {
	return "kubectl -n " + r.ns + " patch " + r.res() + " " + r.cr + ` --type=json -p '[{"op":"add","path":"` + opsPointer(path) + `","value":` + v + `}]'`
}

var opsScenarios = []opsScenario{
	{id: "oom", title: "A member is killed for memory",
		what:   "Gives the database's pods a memory limit where they have none, puts load on the cluster when the copy has a Performance Sim, and then fills the memory of one member up to its limit.",
		shows:  "The member's container ends with OOMKilled and exit code 137, and starts again.",
		undoes: "Takes the limit away again and stops the load.",
		not:    opsNotOn(opsEverestWrites, "everest"),
		steps: func(r *opsMakeRun) []opsMakeStep {
			at := append(opsHolder(r.op), "resources")
			return []opsMakeStep{
				{title: "Give the database's pods a memory limit of 1 GiB, unless they have one", cmd: opsCRCmd(r, at, `{"limits":{"memory":"1Gi"}, …}`), do: func(r *opsMakeRun) (string, error) {
					p, err := r.victim()
					if err != nil {
						return "", err
					}
					if l := opsText1(opsAt(p, "spec.containers[name="+opsCpDBContainer[r.op]+"].resources.limits.memory")); l != "" {
						return "They have a limit already: " + l + ".", nil
					}
					if _, err := r.change(at, func(was any) any {
						m, _ := was.(map[string]any)
						if m == nil {
							m = map[string]any{}
						}
						crMap(m, "limits")["memory"] = "1Gi"
						if v, ok := opsMemOf(opsAt(m, "requests.memory")); !ok || v > opsGi {
							crMap(m, "requests")["memory"] = "512Mi"
						}
						return m
					}); err != nil {
						return "", err
					}
					return r.wait(15*time.Minute, func() (bool, string) {
						l, err := r.members()
						n := 0
						for _, p := range l {
							if opsPodReady(p) && opsAt(p, "spec.containers[name="+opsCpDBContainer[r.op]+"].resources.limits.memory") != nil {
								n++
							}
						}
						return err == nil && len(l) > 0 && n == len(l), fmt.Sprintf("%d of %d pods run with the limit.", n, len(l))
					})
				}},
				{title: "Put load on the cluster", cmd: "Performance Sim: 16 threads", do: func(r *opsMakeRun) (string, error) {
					if r.sim == nil {
						return "Skipped: the copy has no Performance Sim that runs. The next step does not need it.", nil
					}
					if err := r.sim("POST", "/api/workload", map[string]any{"threads": 16}); err != nil {
						return "Skipped: " + err.Error() + ". The next step does not need it.", nil
					}
					r.keep["sim"] = "on"
					return "Performance Sim runs 16 threads.", nil
				}},
				opsStepPick,
				{title: "Fill the member's memory up to its limit", cmd: "kubectl -n " + r.ns + " exec POD -c " + opsCpDBContainer[r.op] + " -- sh -c 'tail /dev/zero'", do: func(r *opsMakeRun) (string, error) {
					// Never without a limit: it would be this machine's memory that fills.
					l, err := r.members()
					if err != nil {
						return "", err
					}
					ok, before := false, ""
					for _, p := range l {
						if opsPodName(p) == r.keep["pod"] {
							ok = opsAt(p, "spec.containers[name="+opsCpDBContainer[r.op]+"].resources.limits.memory") != nil
							before = opsText1(opsAt(p, "status.containerStatuses[name="+opsCpDBContainer[r.op]+"].restartCount"))
						}
					}
					if !ok {
						return "", errors.New("the member has no memory limit, so nothing would stop it from filling this machine's memory")
					}
					r.k("exec", r.keep["pod"], "-c", opsCpDBContainer[r.op], "--", "sh", "-c", "tail /dev/zero") // it is killed: that is the point
					return r.wait(3*time.Minute, func() (bool, string) {
						l, _ := r.members()
						for _, p := range l {
							if opsPodName(p) != r.keep["pod"] {
								continue
							}
							s := opsAt(p, "status.containerStatuses[name="+opsCpDBContainer[r.op]+"]")
							for _, at := range []string{"lastState.terminated.reason", "state.terminated.reason"} {
								if opsText1(opsAt(s, at)) == "OOMKilled" && (at[0] == 's' || opsText1(opsAt(s, "restartCount")) != before) {
									return true, r.keep["pod"] + " was OOMKilled; restarts: " + opsText1(opsAt(s, "restartCount")) + "."
								}
							}
						}
						return false, "Kubernetes has not reported a kill. The kernel may have ended only the process that filled the memory."
					})
				}},
			}
		},
		undo: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{
				{title: "Stop the load", cmd: "Performance Sim: stop everything", do: func(r *opsMakeRun) (string, error) {
					if r.keep["sim"] == "" || r.sim == nil {
						return "There is none.", nil
					}
					if err := r.sim("POST", "/api/workload", map[string]any{"threads": 0}); err != nil {
						return "", err
					}
					return "Stopped.", r.sim("POST", "/api/stop-all", map[string]any{})
				}},
				opsStepRestore("the pods' resources"), opsStepHealthy,
			}
		}},

	{id: "secret-absent", title: "A Secret a pod needs is gone",
		what:   "Stops the operator, which would make it again, deletes a Secret that one member mounts, and deletes the member's pod so that it has to start without it.",
		shows:  "The pod stays Pending with FailedMount: secret not found.",
		undoes: "Puts the Secret back from the copy kept in the cluster, and starts the operator.",
		not:    opsNotOn("OpenEverest's operators are installed by OLM, which starts a stopped operator again.", "everest"),
		steps: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{opsStepPick, opsStepOperator(r, false),
				{title: "Delete a Secret the member needs, and keep a copy of it", cmd: "kubectl -n " + r.ns + " delete secret NAME", do: func(r *opsMakeRun) (string, error) {
					p, err := r.get("pod", r.keep["pod"])
					if err != nil {
						return "", err
					}
					l := opsPodSecrets(p)
					if len(l) == 0 {
						return "", errors.New("the member mounts no Secret it cannot do without")
					}
					name := l[0]
					if _, err := r.keepSecret(name); err != nil {
						return "", err
					}
					if _, err := r.k("delete", "secret", name); err != nil {
						return "", err
					}
					return "Secret " + name + " is deleted, and kept as " + opsMakeKept + name + ".", nil
				}},
				opsStepDeletePod, opsStepStopped("See the member stay out", opsNotRunning)}
		},
		undo: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{opsStepSecretsBack, opsStepOperator(r, true), opsStepHealthy}
		}},

	{id: "cert-expired", title: "The TLS certificate has expired",
		what:   "Stops the operator (and cert-manager), puts a certificate that ended yesterday into the cluster's TLS Secrets, and deletes one member's pod so that it starts with it. The certificate is signed by an authority made for this, because the cluster's own signing key is not kept.",
		shows:  "The member cannot join the others, or its connections are refused for the certificate. Its log names the certificate.",
		undoes: "Puts the old certificates back, starts the operator, and restarts the member.",
		not:    opsNotOn("OpenEverest's operators are installed by OLM, which starts a stopped operator again.", "everest"),
		steps: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{opsStepPick, opsStepOperator(r, false),
				{title: "Replace the certificates with ones that ended yesterday", cmd: "kubectl -n " + r.ns + " apply -f - (Secrets " + strings.Join(opsCertSecrets(r.op, r.cr), ", ") + ")", do: func(r *opsMakeRun) (string, error) {
					var done []string
					for _, name := range opsCertSecrets(r.op, r.cr) {
						s, err := r.get("secret", name)
						if err != nil {
							if strings.Contains(err.Error(), "NotFound") || strings.Contains(err.Error(), "not found") {
								continue
							}
							return "", err
						}
						dec := func(k string) []byte {
							m, _ := s["data"].(map[string]any)
							b, _ := base64.StdEncoding.DecodeString(opsText1(m[k]))
							return b
						}
						crt, key, ca, err := opsExpired(dec("tls.crt"), dec("ca.crt"), time.Now())
						if err != nil {
							return "", fmt.Errorf("Secret %s: %w", name, err)
						}
						if _, err := r.keepSecret(name); err != nil {
							return "", err
						}
						data := s["data"].(map[string]any)
						for k, v := range map[string][]byte{"tls.crt": crt, "tls.key": key, "ca.crt": ca} {
							data[k] = base64.StdEncoding.EncodeToString(v)
						}
						if err := r.apply(opsBareSecret(s, name)); err != nil {
							return "", err
						}
						done = append(done, name)
					}
					if len(done) == 0 {
						return "", errors.New("the copy has no TLS Secret: TLS is off in its custom resource")
					}
					return "Replaced in " + strings.Join(done, " and ") + ".", nil
				}},
				opsStepDeletePod,
				{title: "See the member stay out", cmd: "kubectl get pods; kubectl logs POD", do: func(r *opsMakeRun) (string, error) {
					down, up := 0, 0
					return r.wait(5*time.Minute, func() (bool, string) {
						p, err := r.get("pod", r.keep["pod"])
						if err != nil || !opsPodReady(p) {
							down, up = down+1, 0
						} else {
							down, up = 0, up+1
						}
						if up >= 24 { // ready for two minutes: it stays so, and the certificate has expired all the same
							return true, r.keep["pod"] + " is ready: this operator's members do not check the date of a certificate among themselves. Clients that verify it do."
						}
						return down >= 24, map[bool]string{true: r.keep["pod"] + " has not become ready.", false: "Waiting to see whether " + r.keep["pod"] + " becomes ready."}[down > 0]
					})
				}},
			}
		},
		undo: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{opsStepSecretsBack, opsStepOperator(r, true), opsStepDeletePod, opsStepHealthy}
		}},

	{id: "claim-pending", title: "A volume claim that cannot bind",
		what:   "Stops the cluster's volume provisioner, and deletes one member's pod and its volume claim. The new claim finds nobody to make a volume.",
		shows:  "The claim is Pending, and so is its pod.",
		undoes: "Starts the provisioner. The member gets an empty volume and copies its data from the others.",
		steps: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{opsStepPick,
				{title: "Stop the volume provisioner", cmd: "kubectl -n kube-system scale deployment local-path-provisioner --replicas=0", do: func(r *opsMakeRun) (string, error) {
					l, err := r.members()
					if err != nil {
						return "", err
					}
					if len(l) < 3 {
						return "", fmt.Errorf("the copy has %d database pods. The member loses its data, so at least two others have to hold it", len(l))
					}
					if _, err := r.kube("-n", "kube-system", "scale", "deployment", "local-path-provisioner", "--replicas=0"); err != nil {
						return "", err
					}
					return "Nobody makes volumes now.", nil
				}},
				{title: "Delete the member's volume claim and its pod", cmd: "kubectl -n " + r.ns + " delete pvc CLAIM pod/POD", do: func(r *opsMakeRun) (string, error) {
					p, err := r.get("pod", r.keep["pod"])
					if err != nil {
						return "", err
					}
					claim := opsPodClaim(p)
					if _, err := r.k("delete", "pvc", claim, "--wait=false"); err != nil {
						return "", err
					}
					if _, err := r.k("delete", "pod", r.keep["pod"], "--wait=false"); err != nil {
						return "", err
					}
					return "Claim " + claim + " and its data are gone.", nil
				}},
				{title: "See the claim wait", cmd: "kubectl get pvc", do: func(r *opsMakeRun) (string, error) {
					return r.wait(10*time.Minute, func() (bool, string) {
						out, err := r.k("get", "pvc", "-o", `jsonpath={range .items[?(@.status.phase=="Pending")]}{.metadata.name}{" "}{end}`)
						if out = strings.TrimSpace(out); err == nil && out != "" {
							return true, "Pending: " + out + "."
						}
						return false, "No claim is Pending yet."
					})
				}}}
		},
		undo: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{{title: "Start the volume provisioner", cmd: "kubectl -n kube-system scale deployment local-path-provisioner --replicas=1", do: func(r *opsMakeRun) (string, error) {
				_, err := r.kube("-n", "kube-system", "scale", "deployment", "local-path-provisioner", "--replicas=1")
				return "It runs again.", err
			}}, opsStepHealthy}
		}},

	{id: "image-pull", title: "An image that cannot be pulled",
		what:   "Changes the database image in the custom resource to a tag that does not exist, as a mistyped upgrade does.",
		shows:  "The first member of the new revision stops at ImagePullBackOff, and the rollout stands still.",
		undoes: "Puts the image back and deletes the pod that is stuck.",
		not:    opsNotOn(opsEverestWrites, "everest"),
		steps: func(r *opsMakeRun) []opsMakeStep {
			at := opsImagePath(r.op)
			return []opsMakeStep{opsStepPick,
				{title: "Change the image to a tag that does not exist", cmd: opsCRCmd(r, at, `"REPOSITORY:`+opsMakeBadTag+`"`), do: func(r *opsMakeRun) (string, error) {
					p, err := r.get("pod", r.keep["pod"])
					if err != nil {
						return "", err
					}
					run := opsText1(opsAt(p, "spec.containers[name="+opsCpDBContainer[r.op]+"].image"))
					v, err := r.change(at, func(was any) any {
						repo, _ := splitImage(firstNonEmpty(opsText1(was), run))
						return repo + ":" + opsMakeBadTag
					})
					return "The image is " + opsText1(v) + ".", err
				}},
				opsStepStopped("See the pull fail", func(p map[string]any) string { return opsWaiting(p, "ImagePullBackOff", "ErrImagePull") })}
		},
		undo: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{opsStepRestore("the image"), opsStepUnstick, opsStepHealthy}
		}},

	{id: "unschedulable", title: "A pod that asks for more than any node has",
		what:   "Raises the memory the database's pods request to 2,000 GiB in the custom resource.",
		shows:  "The first member that restarts stays Pending: Insufficient memory.",
		undoes: "Puts the request back and deletes the pod that is stuck.",
		not:    opsNotOn(opsEverestWrites, "everest"),
		steps: func(r *opsMakeRun) []opsMakeStep {
			at := append(opsHolder(r.op), "resources")
			return []opsMakeStep{opsStepPick,
				{title: "Ask for 2,000 GiB of memory", cmd: opsCRCmd(r, at, `{"requests":{"memory":"2000Gi"}, …}`), do: func(r *opsMakeRun) (string, error) {
					_, err := r.change(at, func(was any) any {
						m, _ := was.(map[string]any)
						if m == nil {
							m = map[string]any{}
						}
						crMap(m, "requests")["memory"] = "2000Gi"
						if opsAt(m, "limits.memory") != nil {
							crMap(m, "limits")["memory"] = "2000Gi"
						}
						return m
					})
					return "The custom resource asks for 2000Gi.", err
				}},
				opsStepStopped("See a member stay Pending", opsUnscheduled)}
		},
		undo: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{opsStepRestore("the pods' resources"), opsStepUnstick, opsStepHealthy}
		}},

	{id: "crash-loop", title: "A member that crashes at every start",
		what:   "Adds an option the server does not know to the configuration in the custom resource.",
		shows:  "The first member that restarts ends at once, again and again: CrashLoopBackOff. Its log names the option.",
		undoes: "Takes the option out and deletes the pod that is stuck.",
		not:    opsCpMerge(opsNotOn(opsEverestWrites, "everest"), opsNotOn("Patroni and CloudNativePG refuse or ignore an option PostgreSQL does not know, so the server does not crash.", "pg", "pgo", "cnpg")),
		steps: func(r *opsMakeRun) []opsMakeStep {
			at := append(opsHolder(r.op), "configuration")
			return []opsMakeStep{opsStepPick,
				{title: "Add an unknown option to the configuration", cmd: opsCRCmd(r, at, `"… dbcanvas_no_such_option …"`), do: func(r *opsMakeRun) (string, error) {
					_, err := r.change(at, func(was any) any { return opsBadConfig(r.op, opsText1(was)) })
					return "The configuration has an option the server does not know.", err
				}},
				opsStepStopped("See a member crash", func(p map[string]any) string { return opsWaiting(p, "CrashLoopBackOff") })}
		},
		undo: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{opsStepRestore("the configuration"), opsStepUnstick, opsStepHealthy}
		}},

	{id: "galera-down", title: "Every member of the cluster goes down at once",
		what:   "Turns off automatic recovery and ends every database pod without a shutdown, as a power cut does.",
		shows:  "No member serves: each one waits for somebody to start the cluster, and its log says FULL_PXC_CLUSTER_CRASH. Kubernetes still calls the pods ready, and the proxies restart.",
		undoes: "Turns automatic recovery on again. The operator starts the member with the newest data first, and the others join it.",
		not:    opsNotOn("Only Percona XtraDB Cluster needs a member to start the cluster from.", "ps", "psmdb", "pg", "pgo", "cnpg", "everest"),
		steps: func(r *opsMakeRun) []opsMakeStep {
			at := []string{"spec", "pxc", "autoRecovery"}
			return []opsMakeStep{opsStepPick,
				{title: "Turn off automatic recovery", cmd: opsCRCmd(r, at, "false"), do: func(r *opsMakeRun) (string, error) {
					if _, err := r.change(at, func(any) any { return false }); err != nil {
						return "", err
					}
					// It reaches the pods as part of their StatefulSet: let that rollout finish.
					if _, err := r.wait(time.Minute, func() (bool, string) { p, err := r.victim(); return err != nil || p == nil, "" }); err != nil {
						return "The operator had nothing to restart for it.", nil
					}
					return opsStepHealthy.do(r)
				}},
				{title: "End every database pod at once", cmd: "kubectl -n " + r.ns + " delete pod --grace-period=0 --force PODS", do: func(r *opsMakeRun) (string, error) {
					l, err := r.members()
					if err != nil {
						return "", err
					}
					args := []string{"delete", "pod", "--grace-period=0", "--force"}
					for _, p := range l {
						args = append(args, opsPodName(p))
					}
					_, err = r.k(args...)
					return fmt.Sprintf("%d pods ended without a shutdown.", len(l)), err
				}},
				{title: "See the cluster stay down", cmd: "kubectl -n " + r.ns + " logs POD -c pxc | grep FULL_PXC_CLUSTER_CRASH", do: func(r *opsMakeRun) (string, error) {
					// The pods of a crashed cluster say they are ready: only their logs tell.
					return r.wait(8*time.Minute, func() (bool, string) {
						l, err := r.members()
						if err != nil {
							return false, err.Error()
						}
						n := 0
						for _, p := range l {
							if out, err := r.k("logs", opsPodName(p), "-c", "pxc", "--tail=400"); err == nil && strings.Contains(out, "FULL_PXC_CLUSTER_CRASH") {
								n++
							}
						}
						return n > 0 && n == len(l), fmt.Sprintf("%d of %d members report a full cluster crash.", n, len(l))
					})
				}}}
		},
		undo: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{opsStepRestore("automatic recovery"),
				{title: "Wait until the operator has recovered the cluster", cmd: "kubectl -n " + r.ns + " get pxc " + r.cr, do: func(r *opsMakeRun) (string, error) {
					up := 0
					return r.wait(20*time.Minute, func() (bool, string) {
						cr, err := r.get(r.res(), r.cr)
						st := opsText1(opsAt(cr, "status.state"))
						if err == nil && st == "ready" {
							up++
						} else {
							up = 0
						}
						return up >= 6, "The custom resource says " + orDefault(st, "nothing") + "."
					})
				}}}
		}},

	{id: "backup-fail", title: "A backup with the wrong credentials",
		what:   "Puts a wrong key into the Secret of the backup storage, and asks for a backup.",
		shows:  "The backup fails, and its log says that the store refused the key.",
		undoes: "Puts the key back and deletes the failed backup's object.",
		not: opsNotOn("DBCanvas takes backups on demand only with the four Percona operators.",
			"cnpg", "pgo", "everest"),
		steps: func(r *opsMakeRun) []opsMakeStep {
			sec := r.cr + "-backup-s3"
			if r.op == "pg" {
				sec = r.cr + "-pgbackrest-secrets"
			}
			k := k3dBackupKinds[r.op]
			return []opsMakeStep{
				{title: "Change the storage's key to a wrong one", cmd: "kubectl -n " + r.ns + " patch secret " + sec + " …", do: func(r *opsMakeRun) (string, error) {
					if r.cfg.BackupBucket == "" {
						return "", errors.New("the copy has no object store. Deploy it with Backups to SeaweedFS turned on")
					}
					s, err := r.keepSecret(sec)
					if err != nil {
						return "", err
					}
					data, _ := s["data"].(map[string]any)
					wrong := func(b string) string { return base64.StdEncoding.EncodeToString([]byte(b)) }
					if r.op == "pg" {
						b, _ := base64.StdEncoding.DecodeString(opsText1(data["s3.conf"]))
						data["s3.conf"] = wrong(regexp.MustCompile(`(?m)^(repo\d+-s3-key-secret=).*$`).ReplaceAllString(string(b), "${1}wrong-on-purpose"))
					} else {
						data["AWS_SECRET_ACCESS_KEY"] = wrong("wrong-on-purpose")
					}
					if err := r.apply(opsBareSecret(s, sec)); err != nil {
						return "", err
					}
					return "Secret " + sec + " holds a wrong key; the right one is kept in the cluster.", nil
				}},
				{title: "Give the pods time to see it", do: func(r *opsMakeRun) (string, error) {
					if r.op != "pg" && r.op != "psmdb" {
						return "Not needed: the backup's own pod reads it when it starts.", nil
					}
					until := time.Now().Add(18 * opsMakePoll)
					return r.wait(3*time.Minute, func() (bool, string) {
						return time.Now().After(until), "Kubernetes brings a changed Secret into a running pod within a minute or so."
					})
				}},
				{title: "Take a backup", cmd: "kubectl -n " + r.ns + " apply -f - (" + k.BackupKind + ")", do: func(r *opsMakeRun) (string, error) {
					name := k3dBackupObjectName(r.cr, "fails", time.Now())
					if err := r.apply(k3dBackupManifest(k, name, r.cr, firstNonEmpty(r.cfg.BackupStorage, crStorageName), false)); err != nil {
						return "", err
					}
					r.keep["backup"] = name
					return name, nil
				}},
				{title: "See it fail", cmd: "kubectl get " + k.BackupRes, do: func(r *opsMakeRun) (string, error) {
					return r.wait(15*time.Minute, func() (bool, string) {
						b, err := r.get(k.BackupRes, r.keep["backup"])
						if err != nil {
							return false, err.Error()
						}
						st := opsText1(opsAt(b, "status.state"))
						// The Job behind it tries again up to ten times, which takes hours; one failed run is a fault to read.
						r.keep["job"] = opsText1(opsAt(b, "status.jobName"))
						if pod, code := r.backupRunFailed(r.keep["backup"], r.keep["job"]); pod != "" {
							return true, "The backup is " + orDefault(st, "not started") + ", and " + pod + " ended with exit code " + code + ". Its Job tries again."
						}
						return regexp.MustCompile(`(?i)fail|error`).MatchString(st), "The backup is " + orDefault(st, "not started") + "."
					})
				}}}
		},
		undo: func(r *opsMakeRun) []opsMakeStep {
			k := k3dBackupKinds[r.op]
			return []opsMakeStep{opsStepSecretsBack, {title: "Delete the failed backup", cmd: "kubectl -n " + r.ns + " delete " + k.BackupRes + " NAME", do: func(r *opsMakeRun) (string, error) {
				if r.keep["backup"] == "" {
					return "There is none.", nil
				}
				_, err := r.k("delete", k.BackupRes, r.keep["backup"], "--wait=false", "--ignore-not-found")
				if err == nil { // its Job is not always taken with it, and goes on trying
					r.k("delete", "job", orDefault(r.keep["job"], "xb-"+r.keep["backup"]), "--wait=false", "--ignore-not-found")
				}
				return r.keep["backup"] + " is deleted.", err
			}}}
		}},

	{id: "node-cordoned", title: "A node is cordoned",
		what:   "Cordons the node one member runs on and deletes the member's pod. Its volume is on that node, so no other node will do.",
		shows:  "The node says SchedulingDisabled, and the member stays Pending.",
		undoes: "Uncordons the node.",
		steps: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{opsStepPick, opsStepCordon, opsStepDeletePod, opsStepStopped("See the member stay Pending", opsUnscheduled)}
		},
		undo: func(r *opsMakeRun) []opsMakeStep { return []opsMakeStep{opsStepUncordon, opsStepHealthy} }},

	{id: "node-lost", title: "A node is lost",
		what:   "Stops the container of a worker node, as when its machine is switched off.",
		shows:  "After about 40 seconds the node is NotReady; its pods are not ready, and after five minutes they are Terminating.",
		undoes: "Starts the node's container again.",
		steps: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{
				{title: "Stop a worker node", cmd: "docker stop NODE", do: func(r *opsMakeRun) (string, error) {
					if _, err := r.victim(); err != nil {
						return "", err
					}
					l, err := r.members()
					if err != nil {
						return "", err
					}
					for _, p := range l {
						if n := opsText1(opsAt(p, "spec.nodeName")); strings.Contains(n, "-agent-") {
							r.keep["node"] = n
							break
						}
					}
					if r.keep["node"] == "" {
						return "", errors.New("no member runs on a worker node. Deploy the copy with two or three nodes; the first one holds Kubernetes itself and is not stopped")
					}
					return "Node " + r.keep["node"] + " is stopped.", r.node(r.keep["node"], false)
				}},
				{title: "See the node go NotReady", cmd: "kubectl get nodes", do: func(r *opsMakeRun) (string, error) {
					return r.wait(4*time.Minute, func() (bool, string) {
						s, err := r.kube("get", "node", r.keep["node"], "-o", `jsonpath={.status.conditions[?(@.type=="Ready")].status}`)
						s = strings.TrimSpace(s)
						return err == nil && s != "True" && s != "", "Ready is " + orDefault(s, "not known") + "."
					})
				}}}
		},
		undo: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{{title: "Start the node", cmd: "docker start NODE", do: func(r *opsMakeRun) (string, error) {
				if r.keep["node"] == "" {
					return "None is stopped.", nil
				}
				return "Node " + r.keep["node"] + " is started.", r.node(r.keep["node"], true)
			}}, opsStepHealthy}
		}},

	{id: "budget-blocked", title: "A disruption budget that allows nothing",
		what:   "Makes a disruption budget that allows no pod to be moved, and tries to drain a node.",
		shows:  "The drain does not get past the database pods: their disruption budget is violated, or they have two budgets, which Kubernetes refuses as well.",
		undoes: "Deletes the budget and uncordons the node.",
		steps: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{opsStepPick,
				{title: "Make the budget", cmd: "kubectl -n " + r.ns + " apply -f - (PodDisruptionBudget dbcanvas-allows-nothing)", do: func(r *opsMakeRun) (string, error) {
					p, err := r.get("pod", r.keep["pod"])
					if err != nil {
						return "", err
					}
					sel := map[string]any{}
					for _, k := range []string{"app.kubernetes.io/instance", "app.kubernetes.io/component", "postgres-operator.crunchydata.com/cluster", "postgres-operator.crunchydata.com/data", "cnpg.io/cluster"} {
						if v := opsText1(opsPodLabels(p)[k]); v != "" {
							sel[k] = v
						}
					}
					b, _ := yaml.Marshal(map[string]any{"apiVersion": "policy/v1", "kind": "PodDisruptionBudget", "metadata": map[string]any{"name": "dbcanvas-allows-nothing"},
						"spec": map[string]any{"maxUnavailable": 0, "selector": map[string]any{"matchLabels": sel}}})
					return "No database pod may be moved now.", r.apply(string(b))
				}},
				opsStepCordon,
				{title: "Try to drain the node of the member", cmd: "kubectl drain NODE --ignore-daemonsets --delete-emptydir-data --pod-selector=… --timeout=20s", do: func(r *opsMakeRun) (string, error) {
					p, err := r.get("pod", r.keep["pod"])
					if err != nil {
						return "", err
					}
					sel := ""
					for _, k := range []string{"app.kubernetes.io/instance", "postgres-operator.crunchydata.com/cluster", "cnpg.io/cluster"} {
						if opsText1(opsPodLabels(p)[k]) == r.cr {
							sel = k + "=" + r.cr
						}
					}
					out, err := r.kube("drain", r.keep["cordon"], "--ignore-daemonsets", "--delete-emptydir-data", "--force", "--pod-selector="+sel, "--timeout=20s")
					if err == nil {
						return "", errors.New("the drain went through; the budget did not stop it")
					}
					if s := out + err.Error(); strings.Contains(s, "disruption budget") {
						return "Refused: it would violate the pod's disruption budget.", nil
					} else if strings.Contains(s, "more than one PodDisruptionBudget") {
						return "Refused: the operator has a budget for these pods too, and a pod with two of them can never be evicted.", nil
					}
					return "", err
				}}}
		},
		undo: func(r *opsMakeRun) []opsMakeStep {
			return []opsMakeStep{{title: "Delete the budget", cmd: "kubectl -n " + r.ns + " delete pdb dbcanvas-allows-nothing", do: func(r *opsMakeRun) (string, error) {
				_, err := r.k("delete", "pdb", "dbcanvas-allows-nothing", "--ignore-not-found")
				return "It is deleted.", err
			}}, opsStepUncordon, opsStepHealthy}
		}},

	{id: "operator-down", title: "The operator is not running",
		what:   "Scales the operator's Deployment to none.",
		shows:  "The databases go on, but nothing acts on a change of the custom resource, a backup or a failed member.",
		undoes: "Starts the operator.",
		not:    opsNotOn("OpenEverest's operators are installed by OLM, which starts a stopped operator again.", "everest"),
		steps: func(r *opsMakeRun) []opsMakeStep {
			s := opsStepOperator(r, false)
			s.title = "Stop the operator"
			return []opsMakeStep{s}
		},
		undo: func(r *opsMakeRun) []opsMakeStep { return []opsMakeStep{opsStepOperator(r, true)} }},
}

var opsStepCordon = opsMakeStep{title: "Cordon the member's node", cmd: "kubectl cordon NODE", do: func(r *opsMakeRun) (string, error) {
	p, err := r.get("pod", r.keep["pod"])
	if err != nil {
		return "", err
	}
	r.keep["cordon"] = opsText1(opsAt(p, "spec.nodeName"))
	_, err = r.kube("cordon", r.keep["cordon"])
	return r.keep["cordon"] + " takes no new pods.", err
}}

var opsStepUncordon = opsMakeStep{title: "Uncordon the node", cmd: "kubectl uncordon NODE", do: func(r *opsMakeRun) (string, error) {
	if r.keep["cordon"] == "" {
		return "None is cordoned.", nil
	}
	_, err := r.kube("uncordon", r.keep["cordon"])
	return r.keep["cordon"] + " takes pods again.", err
}}

// opsBadConfig is a configuration with an option the server does not know.
func opsBadConfig(op, was string) string {
	if op == "psmdb" {
		m := crYAMLMap(was)
		m["dbcanvasNoSuchOption"] = 1
		b, _ := yaml.Marshal(m)
		return string(b)
	}
	return strings.TrimRight(was, "\n") + "\n[mysqld]\ndbcanvas_no_such_option=1\n"
}

// ---------------------------------------------------------------- running one

type opsStepView struct {
	Title string `json:"title"`
	Cmd   string `json:"cmd,omitempty"`
	State string `json:"state,omitempty"` // "" | running | done | failed
	Said  string `json:"said,omitempty"`
}

type opsScenarioView struct {
	ID     string        `json:"id"`
	Title  string        `json:"title"`
	What   string        `json:"what"`
	Shows  string        `json:"shows"`
	Undoes string        `json:"undoes,omitempty"`
	Not    string        `json:"not,omitempty"`  // why it cannot be made here
	Made   string        `json:"made,omitempty"` // when it was made and not undone yet
	Steps  []opsStepView `json:"steps"`
	Undo   []opsStepView `json:"undo"`
}

func opsStepViews(l []opsMakeStep) []opsStepView {
	out := []opsStepView{}
	for _, s := range l {
		out = append(out, opsStepView{Title: s.title, Cmd: s.cmd})
	}
	return out
}

// notOn is why a scenario cannot be made on this copy, ” when it can.
func (s *opsScenario) notOn(r *opsMakeRun) string {
	if s.id == "node-lost" && r.cfg.Nodes == 1 {
		return "This copy has one node, which holds Kubernetes itself and is not stopped. Deploy the copy with two or three nodes for it."
	}
	return s.not[r.op]
}

func (s *opsScenario) view(r *opsMakeRun) opsScenarioView {
	v := opsScenarioView{ID: s.id, Title: s.title, What: s.what, Shows: s.shows, Undoes: s.undoes, Not: s.notOn(r), Steps: []opsStepView{}, Undo: []opsStepView{}}
	if v.Not == "" {
		v.Steps, v.Undo = opsStepViews(s.steps(r)), opsStepViews(s.undo(r))
	}
	return v
}

// opsMakeJob is a scenario being made or undone. One at a time on a cluster.
type opsMakeJob struct {
	ID     string        `json:"id"`
	Title  string        `json:"title"`
	Action string        `json:"action"` // do | undo
	Status string        `json:"status"` // running | done | failed
	Error  string        `json:"error,omitempty"`
	At     int64         `json:"at"`
	End    int64         `json:"end,omitempty"`
	Steps  []opsStepView `json:"steps"`
}

var opsMakeJobs = struct {
	sync.Mutex
	m map[string]*opsMakeJob
}{m: map[string]*opsMakeJob{}}

func (j *opsMakeJob) copy() *opsMakeJob {
	if j == nil {
		return nil
	}
	c := *j
	c.Steps = append([]opsStepView{}, j.Steps...)
	return &c
}

func opsMakeJobOf(key string) *opsMakeJob {
	opsMakeJobs.Lock()
	defer opsMakeJobs.Unlock()
	return opsMakeJobs.m[key].copy()
}

// opsMadeOne is what the cluster keeps about a scenario that was made.
type opsMadeOne struct {
	At   int64             `json:"at"`
	Keep map[string]string `json:"keep"`
}

func (r *opsMakeRun) made() (map[string]opsMadeOne, error) {
	out, err := r.k("get", "configmap", opsMakeMap, "-o", "json", "--ignore-not-found")
	if err != nil {
		return nil, err
	}
	m := map[string]opsMadeOne{}
	if strings.TrimSpace(out) == "" {
		return m, nil
	}
	var cm struct{ Data map[string]string }
	if err := json.Unmarshal([]byte(out), &cm); err != nil {
		return nil, err
	}
	for id, s := range cm.Data {
		var x opsMadeOne
		if json.Unmarshal([]byte(s), &x) == nil {
			m[id] = x
		}
	}
	return m, nil
}

func (r *opsMakeRun) saveMade(m map[string]opsMadeOne) error {
	data := map[string]string{}
	for id, x := range m {
		b, _ := json.Marshal(x)
		data[id] = string(b)
	}
	b, _ := yaml.Marshal(map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": opsMakeMap}, "data": data})
	return r.apply(string(b))
}

// run carries a scenario out, or undoes it, telling each step's state.
func (r *opsMakeRun) run(s *opsScenario, undo bool, tell func(i int, state, said string)) error {
	made, err := r.made()
	if err != nil {
		return err
	}
	was, is := made[s.id]
	steps := s.steps
	if undo {
		if !is {
			return errors.New("it was not made on this copy, or is undone already")
		}
		r.keep, steps = was.Keep, s.undo
	} else {
		if is {
			return errors.New("it is made already. Undo it first")
		}
		for id := range made {
			other := id
			if x := opsScenarioOf(id); x != nil {
				other = x.title
			}
			return fmt.Errorf("\"%s\" is still in effect on this copy. Undo it first, so that what happens next has one cause", other)
		}
		r.keep = map[string]string{}
	}
	if r.keep == nil {
		r.keep = map[string]string{}
	}
	at := time.Now().UnixMilli()
	for i, st := range steps(r) {
		tell(i, "running", "")
		said, err := st.do(r)
		if !undo {
			// After every step, so that a run that stops halfway can be undone too.
			made[s.id] = opsMadeOne{At: at, Keep: r.keep}
			if e := r.saveMade(made); e != nil && err == nil {
				err = fmt.Errorf("keep what the undo needs: %w", e)
			}
		}
		if err != nil {
			tell(i, "failed", err.Error())
			return fmt.Errorf("%s: %w", st.title, err)
		}
		tell(i, "done", said)
	}
	if undo {
		delete(made, s.id)
		return r.saveMade(made)
	}
	return nil
}

func opsMakeWait(ctx context.Context) func(time.Duration, func() (bool, string)) (string, error) {
	return func(max time.Duration, look func() (bool, string)) (string, error) {
		until, said := time.Now().Add(max), ""
		for {
			ok, s := look()
			if said = s; ok {
				return said, nil
			}
			if time.Now().After(until) {
				return "", fmt.Errorf("not seen after %d minutes. %s", int(max.Minutes()), said)
			}
			if !k3dSleep(ctx, opsMakePoll) {
				return "", errors.New("stopped")
			}
		}
	}
}

// ---------------------------------------------------------------- serving

// opsCopyAt is a stack that holds a copy.
type opsCopyAt struct {
	Stack  int64  `json:"stack"`
	Name   string `json:"name"`
	Frame  string `json:"frame"`
	Label  string `json:"label"`
	Of     string `json:"of"`
	Status string `json:"status"` // not deployed | deploying | running | failed
	Ready  bool   `json:"ready"`  // Make it happen can be used
	Why    string `json:"why,omitempty"`
}

func (a *App) opsCopyState(st Stack, doc designDoc, f designFrame) opsCopyAt {
	at := opsCopyAt{Stack: st.ID, Name: st.Name, Frame: f.ID, Label: f.Label, Of: f.K3DCopyOf, Status: "not deployed"}
	for _, n := range doc.Nodes {
		if n.FrameID != f.ID {
			continue
		}
		dep, err := a.store.GetDeployment(st.ID, n.ID)
		if err != nil {
			continue
		}
		switch dep.State {
		case DeployRunning:
			at.Status = "running"
		case DeployPending, DeployProvisioning:
			at.Status = "deploying"
		default:
			at.Status = "failed"
		}
		break
	}
	if cfg, _, ok := a.k3dServerConfig(st.ID, doc, f.ID); ok {
		at.Ready = cfg.CopyOf != ""
		if !at.Ready {
			at.Why = "This cluster was not deployed as a copy, so nothing is broken on it."
		}
	}
	return at
}

// opsCopiesOf are the stacks made from a cluster of a capture.
func (a *App) opsCopiesOf(c *opsCase, pick string) []opsCopyAt {
	out := []opsCopyAt{}
	cl := c.Cluster(pick)
	if cl == nil || a == nil {
		return out
	}
	of := c.opsCopyOrigin(cl)
	l, _ := a.store.ListStacks()
	for _, s := range l {
		if s.Labels[opsCopyLabel] == "" {
			continue
		}
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		doc := buildDoc(st)
		for _, f := range doc.Frames {
			if f.K3DCopyOf == of {
				out = append(out, a.opsCopyState(st, doc, f))
			}
		}
	}
	return out
}

// opsMakeTarget resolves the cluster of a request, and refuses every one that was not built as a copy.
func (a *App) opsMakeTarget(r *http.Request, stack int64, frame string) (Stack, designDoc, designFrame, *opsMakeRun, int, error) {
	st, err := a.store.GetStack(stack)
	if err != nil {
		return st, designDoc{}, designFrame{}, nil, http.StatusNotFound, errors.New("no such stack")
	}
	if l, tok := limitOf(r); l != nil && !l.allowsStack(tok, st) {
		return st, designDoc{}, designFrame{}, nil, http.StatusForbidden, fmt.Errorf("this token is limited to %s", l.describeStacks())
	}
	doc := buildDoc(st)
	var f designFrame
	for _, x := range doc.Frames {
		if x.ID == frame && x.Type == "k3d" {
			f = x
		}
	}
	if f.ID == "" {
		return st, doc, f, nil, http.StatusNotFound, errors.New("no such K3D cluster in this stack")
	}
	cfg, server, ok := a.k3dServerConfig(st.ID, doc, f.ID)
	if !ok {
		return st, doc, f, nil, http.StatusConflict, errors.New(st.Name + " is not running yet. Deploy it and wait until it is ready")
	}
	if cfg.CopyOf == "" {
		return st, doc, f, nil, http.StatusForbidden, errors.New("This cluster was not deployed as a copy of a capture. Make it happen works only on such a copy")
	}
	run := &opsMakeRun{op: cfg.Operator, cr: cfg.ClusterName, ns: cfg.Namespace, cfg: cfg, keep: map[string]string{}}
	run.on(a, r.Context(), st, doc, f, server)
	return st, doc, f, run, 0, nil
}

// on ties a run to its cluster. ctx is the request's while looking and the job's while working.
func (r *opsMakeRun) on(a *App, ctx context.Context, st Stack, doc designDoc, f designFrame, server string) {
	r.ctx = ctx
	r.kube = func(args ...string) (string, error) { return a.kubectl(ctx, server, args...) }
	r.apply = func(m string) error { return a.kubectlApply(ctx, server, r.ns, []byte(m)) }
	r.wait = opsMakeWait(ctx)
	r.node = func(name string, start bool) error {
		for _, n := range doc.Nodes {
			if n.FrameID != f.ID {
				continue
			}
			dep, err := a.store.GetDeployment(st.ID, n.ID)
			var cfg k3dConfig
			if err != nil || json.Unmarshal(dep.Config, &cfg) != nil || cfg.Container != name && dep.ContainerID != name || cfg.Role == "server" {
				continue
			}
			if start {
				return a.engCtx(ctx).ContainerStart(ctx, dep.ContainerID)
			}
			return a.engCtx(ctx).ContainerStop(ctx, dep.ContainerID)
		}
		// The recorded name can be missing on a cluster registered before its last step.
		id, ok, err := a.engCtx(ctx).ContainerByName(ctx, name)
		if err != nil || !ok || !strings.HasPrefix(name, k3dContainerPrefix+r.cfg.Cluster+"-agent-") {
			return fmt.Errorf("node %s is not a worker of this copy", name)
		}
		if start {
			return a.engCtx(ctx).ContainerStart(ctx, id)
		}
		return a.engCtx(ctx).ContainerStop(ctx, id)
	}
	for _, n := range doc.Nodes {
		if n.Type != "perfsim" {
			continue
		}
		if _, target, ok := perfSimLink(doc, n.ID); !ok || target != f.ID {
			continue
		}
		dep, err := a.store.GetDeployment(st.ID, n.ID)
		if err != nil || dep.State != DeployRunning || dep.ContainerID == "" {
			continue
		}
		r.sim = func(method, path string, body any) error {
			b, _ := json.Marshal(body)
			code, out, err := a.perfSimDo(ctx, st, dep, method, path, b, 30*time.Second)
			if err != nil {
				return err
			}
			if code >= 300 {
				return errors.New(lsAPIError(out))
			}
			return nil
		}
	}
}

// opsMakeView is GET /api/opsummary/make.
type opsMakeView struct {
	ID        string            `json:"id,omitempty"`  // the scenario of the problem asked about
	Why       string            `json:"why,omitempty"` // why there is none
	Copies    []opsCopyAt       `json:"copies"`
	Copy      *opsCopyAt        `json:"copy,omitempty"`
	Scenarios []opsScenarioView `json:"scenarios"`
	Job       *opsMakeJob       `json:"job,omitempty"`
}

func (a *App) handleOpsMake(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out := opsMakeView{Copies: []opsCopyAt{}, Scenarios: []opsScenarioView{}}
	if q.Get("src") != "" {
		c, ok := a.opsFor(w, r)
		if !ok {
			return
		}
		pick := c.opsPick(r)
		if id := q.Get("problem"); id != "" {
			p := a.opsProblemByID(c, id)
			if p == nil {
				writeErr(w, http.StatusNotFound, "that problem is not in this capture")
				return
			}
			if c.Cluster(p.Cluster) != nil {
				pick = p.Cluster
			}
			out.ID = opsMakeOf(p)
		}
		out.Copies = a.opsCopiesOf(c, pick)
		cl := c.Cluster(pick)
		s := opsScenarioOf(out.ID)
		switch {
		case q.Get("problem") == "":
		case opsMakeCannot[out.ID] != "":
			out.Why = opsMakeCannot[out.ID]
		case s == nil:
			out.Why = "DBCanvas has no way to make this problem happen."
		case cl == nil || cl.Obj == nil:
			out.Why = "The problem belongs to no cluster that can be copied."
		case s.not[cl.Engine] != "":
			out.Why = s.not[cl.Engine]
		}
		if out.Why == "" && s != nil && q.Get("stack") == "" {
			out.Scenarios = append(out.Scenarios, s.view(&opsMakeRun{op: cl.Engine, cr: opsCopyName(cl.Obj.Name), ns: cl.NS}))
		}
	} else if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if q.Get("stack") != "" {
		id, _ := strconv.ParseInt(q.Get("stack"), 10, 64)
		st, doc, f, run, code, err := a.opsMakeTarget(r, id, q.Get("frame"))
		if err != nil {
			writeErr(w, code, k8sUpper(err.Error())+".")
			return
		}
		at := a.opsCopyState(st, doc, f)
		out.Copy, out.Job = &at, opsMakeJobOf(fmt.Sprintf("%d/%s", st.ID, f.ID))
		made, err := run.made()
		if err != nil {
			writeErr(w, http.StatusBadGateway, "The copy did not answer: "+lastLines(err.Error(), 200))
			return
		}
		for i := range opsScenarios {
			v := opsScenarios[i].view(run)
			if m, ok := made[v.ID]; ok {
				v.Made = time.UnixMilli(m.At).UTC().Format(time.RFC3339)
			}
			out.Scenarios = append(out.Scenarios, v)
		}
	} else if q.Get("src") == "" {
		writeErr(w, http.StatusBadRequest, "say which copy: stack and frame, or src with a problem")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleOpsMakeDo(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var body struct {
		Stack   int64  `json:"stack"`
		Frame   string `json:"frame"`
		ID      string `json:"id"`
		Action  string `json:"action"`
		Confirm string `json:"confirm"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	s := opsScenarioOf(body.ID)
	if s == nil {
		writeErr(w, http.StatusBadRequest, "There is no such scenario: "+firstNonEmpty(opsMakeCannot[body.ID], body.ID))
		return
	}
	if body.Action != "do" && body.Action != "undo" {
		writeErr(w, http.StatusBadRequest, "action is do or undo")
		return
	}
	st, doc, f, run, code, err := a.opsMakeTarget(r, body.Stack, body.Frame)
	if err != nil {
		writeErr(w, code, k8sUpper(err.Error())+".")
		return
	}
	if body.Action == "do" && body.Confirm != st.Name {
		writeErr(w, http.StatusBadRequest, "This breaks the copy on purpose. Confirm it with the stack's name, "+st.Name+".")
		return
	}
	if why := s.notOn(run); why != "" && body.Action == "do" {
		writeErr(w, http.StatusConflict, why)
		return
	}
	_, server, _ := a.k3dServerConfig(st.ID, doc, f.ID)
	steps := s.steps(run)
	if body.Action == "undo" {
		steps = s.undo(run)
	}
	key := fmt.Sprintf("%d/%s", st.ID, f.ID)
	job := &opsMakeJob{ID: s.id, Title: s.title, Action: body.Action, Status: "running", At: time.Now().UnixMilli(), Steps: opsStepViews(steps)}
	opsMakeJobs.Lock()
	if old := opsMakeJobs.m[key]; old != nil && old.Status == "running" {
		opsMakeJobs.Unlock()
		writeErr(w, http.StatusConflict, "\""+old.Title+"\" is still at work on this copy. Wait until it is done.")
		return
	}
	opsMakeJobs.m[key] = job
	first := job.copy()
	opsMakeJobs.Unlock()
	log.Printf("opsummary make: %s %s on stack %d (%s), by %s", body.Action, s.id, st.ID, st.Name, u.Username)
	go func() {
		ctx, stop := context.WithTimeout(context.Background(), 2*opsMakeTimeout)
		defer stop()
		run.on(a, ctx, st, doc, f, server)
		err := run.run(s, body.Action == "undo", func(i int, state, said string) {
			opsMakeJobs.Lock()
			defer opsMakeJobs.Unlock()
			job.Steps[i].State, job.Steps[i].Said = state, k8sMaskText(lastLines(said, 400))
		})
		opsMakeJobs.Lock()
		defer opsMakeJobs.Unlock()
		job.Status, job.End = "done", time.Now().UnixMilli()
		if err != nil {
			job.Status, job.Error = "failed", k8sMaskText(lastLines(err.Error(), 400))
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"job": first})
}

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "GET", Path: "/api/opsummary/make", Group: gOpSum, Handler: m((*App).handleOpsMake),
			Summary: "What can be made to happen on a copy: ?src= and ?problem= for a problem's scenario and the copies there are, ?stack= and ?frame= for every scenario on one copy, with its steps, what is in effect, and the run in progress."},
		apiRoute{Method: "POST", Path: "/api/opsummary/make", Group: gOpSum, Handler: m((*App).handleOpsMakeDo),
			Summary: "Make a problem happen on a copy, or undo it: {\"stack\", \"frame\", \"id\", \"action\": \"do\" or \"undo\", \"confirm\": the stack's name}. Refused on any cluster that was not deployed as a copy."})
}

// backupRunFailed finds a pod of a backup of which a container has ended badly, and its exit code.
// The PostgreSQL operator names the Job by itself, and writes the name into the backup.
func (r *opsMakeRun) backupRunFailed(backup, job string) (pod, code string) {
	pods, err := r.pods()
	if err != nil || backup == "" {
		return "", ""
	}
	for _, p := range pods {
		ours := strings.Contains(opsPodName(p), backup)
		for _, v := range opsPodLabels(p) {
			ours = ours || opsText1(v) == backup || job != "" && opsText1(v) == job
		}
		if !ours {
			continue
		}
		l, _ := opsAt(p, "status.containerStatuses").([]any)
		for _, x := range l {
			for _, at := range []string{"state.terminated.exitCode", "lastState.terminated.exitCode"} {
				m, _ := x.(map[string]any)
				if c := opsText1(opsAt(m, at)); c != "" && c != "0" {
					return opsPodName(p), c
				}
			}
		}
	}
	return "", ""
}
