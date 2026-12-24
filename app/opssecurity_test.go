package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// opsSecLab opens the captures in the lab directory, when this machine has it.
func opsSecLab(t testing.TB, each func(name string, c *opsCase)) {
	files, _ := filepath.Glob(opsLabPath("*.tar.gz"))
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := readOpArchive(data)
		if err != nil {
			t.Fatal(err)
		}
		c, err := opsOpen("dump:1", f, "")
		if err != nil {
			t.Fatal(err)
		}
		each(strings.TrimSuffix(filepath.Base(p), ".tar.gz"), c)
	}
}

// opsStatesFixture opens a moment kept for Kubernetes States (real clusters, of several nodes) as an
// archive of the collector's: the same objects, in YAML, a file a kind and namespace.
func opsStatesFixture(t testing.TB, name string) *opsCase {
	t.Helper()
	fh, err := os.Open("testdata/k8sstates/" + name + ".tgz")
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	gz, err := gzip.NewReader(fh)
	if err != nil {
		t.Fatal(err)
	}
	f, lists := opFiles{}, map[string][]any{}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err != nil {
			break
		}
		if h.Name != "objects.json" && h.Name != "events.json" {
			continue
		}
		var l struct{ Items []map[string]any }
		if err := json.NewDecoder(tr).Decode(&l); err != nil {
			t.Fatal(err)
		}
		for _, o := range l.Items {
			md, _ := o["metadata"].(map[string]any)
			ns, _ := md["namespace"].(string)
			file := strings.ToLower(fmt.Sprint(o["kind"])) + "s.yaml"
			if ns != "" {
				file = ns + "/" + file
			}
			lists[file] = append(lists[file], o)
		}
	}
	for file, l := range lists {
		b, err := yaml.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": l})
		if err != nil {
			t.Fatal(err)
		}
		f[file] = b
	}
	c, err := opsOpen("dump:1", f, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func opsSecShow(t testing.TB, name string, c *opsCase) {
	t0 := time.Now()
	v := c.Security()
	n := opsNodesViewOf(c, "all")
	t.Logf("==== %s at %s, in %s. %s: %s", name, c.At.UTC().Format(time.RFC3339), time.Since(t0), v.CertManager.State, v.CertManager.Text)
	for _, r := range v.Certs {
		t.Logf("  cert %-26s %-8s %-4s %-30s %s | %s | %s: %s %s", r.Secret, r.Entry, r.Tone, r.Left, r.Chain.State, r.Chain.Text, r.Renew, r.Renewal, r.NamesNote)
	}
	for _, r := range v.Secrets {
		var by []string
		for _, u := range r.UsedBy {
			by = append(by, u.Name)
		}
		t.Logf("  secret %-34s %-8s %-4s opt=%-5v %-18s %s %v (%s)", r.Name, r.State, r.Tone, r.Optional, r.Kind, r.Why, r.NoKeys, strings.Join(by, ", "))
	}
	for _, r := range v.RBAC {
		t.Logf("  rbac %s %s %s known=%v watches %v all=%v: %s", r.Operator, r.Release, r.Tone, r.Known, r.Watches, r.All, r.Say)
		for _, x := range r.Missing {
			t.Logf("    lacks %+v", x)
		}
		for _, x := range r.Wild {
			t.Logf("    wild %s %s", x.Rule, x.Text)
		}
		for _, x := range r.Denied {
			t.Logf("    denied %+v", x)
		}
	}
	for _, d := range v.Denied {
		t.Logf("  denied %+v", d)
	}
	for _, col := range n.Nodes {
		t.Logf("  node %q %s %s mem %d/%d/%d cpu %d/%d/%d nolimit %d others %d", col.Name, col.State, col.Note, col.MemAsk, col.MemLimit, col.MemHas, col.CPUAsk, col.CPULimit, col.CPUHas, col.NoLimit, col.Others)
		for _, p := range col.Pods {
			if !p.System {
				t.Logf("    %-46s %-4s %-44s role=%-8s part=%s", p.Obj.Name, p.Tone, p.State, p.Role, p.Part)
			}
		}
	}
	for _, x := range n.Notes {
		t.Logf("  note %s %s: %s", x.Kind, x.Tone, x.Text)
	}
}

func TestOpsSecurityShow(t *testing.T) {
	if dir := os.Getenv("OPS_JSON"); dir != "" { // what the page's smoke test is drawn from
		write := func(name string, v any) {
			b, _ := json.MarshalIndent(v, "", " ")
			os.WriteFile(filepath.Join(dir, name+".json"), b, 0o644)
		}
		write("nodes", opsNodesViewOf(opsStatesFixture(t, "pxc-drained"), "all"))
		opsSecLab(t, func(name string, c *opsCase) { write(name, c.Security()) })
		return
	}
	if os.Getenv("OPS_SHOW") == "" {
		t.Skip("prints what every capture reads as, with OPS_SHOW=1")
	}
	for _, name := range opsFixtures {
		opsSecShow(t, name, opsFixture(t, name))
	}
	for _, name := range []string{"pxc-broken", "pxc-drained", "pxc-notready", "events-mount-pull", "cnpg-ready", "kubeadm-notready-evicted", "pg-ready"} {
		opsSecShow(t, name, opsStatesFixture(t, name))
	}
	opsSecLab(t, func(name string, c *opsCase) { opsSecShow(t, name, c) })
}

// opsEdited opens a fixture after its files were changed: how a rule is shown a capture that it must
// fire on, made of a real one.
func opsEdited(t testing.TB, c *opsCase, edit func(f opFiles)) *opsCase {
	t.Helper()
	f := opFiles{}
	for k, v := range c.Files {
		f[k] = v
	}
	edit(f)
	n, err := opsOpen("dump:1", f, c.At.UTC().Format(time.RFC3339))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func opsSwap(t testing.TB, f opFiles, file, old, new string) {
	t.Helper()
	if !strings.Contains(string(f[file]), old) {
		t.Fatalf("%s has no %q", file, old)
	}
	f[file] = []byte(strings.ReplaceAll(string(f[file]), old, new))
}

func opsCertAt(t testing.TB, c *opsCase, secret, entry string) opsCertRow {
	t.Helper()
	for _, r := range c.Security().Certs {
		if r.Secret == secret && r.Entry == entry {
			return r
		}
	}
	t.Fatalf("no certificate %s %s", secret, entry)
	return opsCertRow{}
}

func opsSecretAt(t testing.TB, c *opsCase, name string) opsSecretRow {
	t.Helper()
	for _, r := range c.Security().Secrets {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no Secret %s", name)
	return opsSecretRow{}
}

const (
	opsPXCDump = "cluster-dump-pxc.tar.gz"
	opsPGDump  = "cluster-dump-pg.tar.gz"
	opsPGCert  = "default/k3d-pg-cluster-cert"
)

func TestOpsSecurityCertDays(t *testing.T) {
	c := opsFixture(t, opsPXCDump)
	r := opsCertAt(t, c, "k3d-00-ssl", "tls.crt")
	if r.Days != 89 || r.Tone != "good" || r.Renew != "none" || r.Maker != "operator" || !strings.Contains(r.Renewal, "does not renew") {
		t.Errorf("%+v", r)
	}
	if r.Cite == nil || r.Cite.Line != 72 || r.Cite.Excerpt[2].Mark != "Dec 20 23:16:57 2026 GMT" {
		t.Errorf("%+v", r.Cite)
	}
	// The same certificate twelve days before its end, and after it: the capture's time decides, not today's.
	for at, want := range map[string]struct {
		days int
		tone string
	}{"2026-12-08T12:00:00Z": {12, "warn"}, "2026-12-20T10:00:00Z": {0, "warn"}, "2026-12-21T10:00:00Z": {-1, "bad"}, "2026-12-25T10:00:00Z": {-5, "bad"}} {
		k := opsFixture(t, opsPXCDump)
		k.At, _ = time.Parse(time.RFC3339, at)
		if r := opsCertAt(t, k, "k3d-00-ssl", "tls.crt"); r.Days != want.days || r.Tone != want.tone {
			t.Errorf("%s: %d days, %s (%s)", at, r.Days, r.Tone, r.Left)
		}
	}
	// The year 9999 is more than a Duration holds.
	m := opsCertAt(t, opsFixture(t, "cluster-dump-psmdb.tar.gz"), "my-cluster-name-ssl", "tls.crt")
	if m.Days < 2900000 || m.Left != "no real end date" || m.Renew != "unneeded" || m.Tone != "good" {
		t.Errorf("%+v", m)
	}
}

// Both collectors: the entry's name on a line of its own, and "--- Decoded tls.crt ---".
func TestOpsSecurityCertHeadings(t *testing.T) {
	c := opsEdited(t, opsFixture(t, opsPGDump), func(f opFiles) {
		opsSwap(t, f, opsPGCert, "\ntls.crt\n", "\n\n--- Decoded tls.crt ---\n")
	})
	if r := opsCertAt(t, c, "k3d-pg-cluster-cert", "tls.crt"); r.Chain.State != "matches" || r.CA {
		t.Errorf("%+v", r)
	}
	if r := opsCertAt(t, c, "k3d-pg-cluster-cert", "ca.crt"); r.Chain.State != "root" || r.Renew != "with" || !r.CA {
		t.Errorf("%+v", r)
	}
	if l := opsParseCerts("a", "b", "a/b", "ca.crt\ntls.crt\n"); len(l) != 0 {
		t.Errorf("an empty file has no certificates: %d", len(l))
	}
}

func TestOpsSecurityChain(t *testing.T) {
	base := opsFixture(t, opsPGDump)
	ch := opsCertAt(t, base, "k3d-pg-cluster-cert", "tls.crt").Chain
	if ch.State != "matches" || ch.Trust != opsRecorded || ch.Tone != "good" || len(ch.Cites) != 2 || ch.Cites[0].Line == 0 {
		t.Errorf("%+v", ch)
	}
	id := ""
	for _, x := range opsCertsOf(base) {
		if x.ca && x.secret == "k3d-pg-cluster-cert" {
			id = x.ski
		}
	}
	if len(id) < 20 {
		t.Fatalf("no key id: %q", id)
	}
	other := strings.Repeat("AB:", strings.Count(id, ":")) + "AB"
	first := func(f opFiles, old, new string) { // the authority is the first of the file
		f[opsPGCert] = []byte(strings.Replace(string(f[opsPGCert]), old, new, 1))
	}
	// Another key under the same name: it must fire.
	if ch := opsCertAt(t, opsEdited(t, base, func(f opFiles) { first(f, id, other) }), "k3d-pg-cluster-cert", "tls.crt").Chain; ch.State != "mismatch" || ch.Tone != "bad" {
		t.Errorf("another key: %+v", ch)
	}
	// Another name.
	if ch := opsCertAt(t, opsEdited(t, base, func(f opFiles) { first(f, "Subject: CN = postgres-operator-ca", "Subject: CN = another") }), "k3d-pg-cluster-cert", "tls.crt").Chain; ch.State != "mismatch" {
		t.Errorf("another name: %+v", ch)
	}
	// The right authority in another Secret, and a wrong one beside it.
	ch = opsCertAt(t, opsEdited(t, base, func(f opFiles) {
		f["default/right"] = f[opsPGCert]
		first(f, id, other)
	}), "k3d-pg-cluster-cert", "tls.crt").Chain
	if ch.State != "mismatch" || !strings.Contains(ch.Text, "right, ca.crt did") {
		t.Errorf("elsewhere: %+v", ch)
	}
	// No authority at all.
	ch = opsCertAt(t, opsEdited(t, base, func(f opFiles) {
		s := string(f[opsPGCert])
		f[opsPGCert] = []byte(s[strings.Index(s, "\ntls.crt\n")+1:])
	}), "k3d-pg-cluster-cert", "tls.crt").Chain
	if ch.State != "absent" || ch.Trust != opsMissing {
		t.Errorf("absent: %+v", ch)
	}
	// PXC writes no id of the issuer's key: the name alone is no proof, and is said to be none.
	if ch := opsCertAt(t, opsFixture(t, opsPXCDump), "k3d-00-ssl", "tls.crt").Chain; ch.State != "names" || ch.Trust != opsInferred || ch.Tone != "good" {
		t.Errorf("names: %+v", ch)
	}
}

const opsCMObjects = `apiVersion: v1
kind: List
items:
- apiVersion: cert-manager.io/v1
  kind: Certificate
  metadata: {name: k3d-00-ssl, namespace: default}
  spec:
    secretName: k3d-00-ssl
    issuerRef: {name: k3d-00-pxc-issuer, kind: Issuer}
  status:
    renewalTime: "2026-11-20T00:00:00Z"
    conditions:
    - {type: Ready, status: "True"}
- apiVersion: cert-manager.io/v1
  kind: Issuer
  metadata: {name: k3d-00-pxc-issuer, namespace: default}
  spec: {ca: {secretName: k3d-00-ca-cert}}
  status:
    conditions:
    - {type: Ready, status: "True"}
`

func TestOpsSecurityRenewal(t *testing.T) {
	base := opsFixture(t, opsPXCDump)
	if v := base.Security().CertManager; v.State != "absent" {
		t.Errorf("%+v", v)
	}
	with := func(text string) *opsCase {
		return opsEdited(t, base, func(f opFiles) { f["default/certificates.yaml"] = []byte(text) })
	}
	c := with(opsCMObjects)
	r := opsCertAt(t, c, "k3d-00-ssl", "tls.crt")
	if r.Renew != "set" || r.Maker != "cert-manager" || r.RenewAt == 0 || r.Tone != "good" || r.RenewCite == nil || r.RenewCite.File != "default/certificates.yaml" || c.Security().CertManager.State != "installed" {
		t.Errorf("%+v", r)
	}
	if r := opsCertAt(t, c, "k3d-00-ssl-internal", "tls.crt"); r.Renew != "none" { // it has no Certificate object
		t.Errorf("%+v", r)
	}
	r = opsCertAt(t, with(strings.ReplaceAll(opsCMObjects, "{name: k3d-00-pxc-issuer, namespace: default}", "{name: another, namespace: default}")), "k3d-00-ssl", "tls.crt")
	if r.Renew != "none" || r.Tone != "warn" || !strings.Contains(r.Renewal, "is not in the cluster") {
		t.Errorf("no issuer: %+v", r)
	}
	r = opsCertAt(t, with(strings.Replace(opsCMObjects, `{type: Ready, status: "True"}`, `{type: Ready, status: "False", message: "Issuing certificate as Secret does not exist"}`, 1)), "k3d-00-ssl", "tls.crt")
	if r.Tone != "bad" || !strings.Contains(r.Renewal, "is not ready") {
		t.Errorf("not ready: %+v", r)
	}
	// Made by cert-manager, by its authority's name, and nothing left of it.
	r = opsCertAt(t, opsEdited(t, base, func(f opFiles) { opsSwap(t, f, "default/k3d-00-ssl", "O = Root CA", "CN = k3d-00-ca") }), "k3d-00-ssl", "tls.crt")
	if r.Renew != "none" || r.Maker != "cert-manager" || !strings.Contains(r.Renewal, "no longer in this cluster") {
		t.Errorf("left over: %+v", r)
	}
	r = opsCertAt(t, opsFixture(t, opsPGDump), "k3d-pg-cluster-cert", "tls.crt")
	if r.Renew != "set" || r.RenewAt <= r.NotBefore || r.RenewAt >= r.NotAfter {
		t.Errorf("PostgreSQL renews its own: %+v", r)
	}
}

func TestOpsSecurityNames(t *testing.T) {
	names := []string{"*.c1-pxc", "c1-pxc", "db.example.com"}
	for host, want := range map[string]bool{"c1-pxc": true, "c1-pxc-0.c1-pxc": true, "a.b.c1-pxc": false, "c1-haproxy": false, "DB.example.com": true} {
		if opsCovers(names, host) != want {
			t.Errorf("%s: %v", host, !want)
		}
	}
	c := opsFixture(t, opsPXCDump)
	if r := opsCertAt(t, c, "k3d-00-ssl", "tls.crt"); len(r.Uncovered) != 1 || r.Uncovered[0] != "k3d-00-haproxy" || len(r.Names) != 4 {
		t.Errorf("%+v", r)
	}
	if r := opsCertAt(t, opsFixture(t, opsPGDump), "k3d-pg-cluster-cert", "tls.crt"); len(r.Uncovered) != 0 {
		t.Errorf("%+v", r.Uncovered)
	}
}

func TestOpsSecuritySecretStates(t *testing.T) {
	c := opsFixture(t, opsPXCDump)
	if r := opsSecretAt(t, c, "k3d-00-backup-s3"); r.State != "present" || r.Kind != "backup storage" || len(r.UsedBy) != 4 || r.At == 0 || len(r.Cites) == 0 || r.Cites[0].Line == 0 {
		t.Errorf("%+v", r)
	}
	if r := opsSecretAt(t, c, "k3d-00-vault"); r.State != "unknown" || !r.Optional || r.Tone != "none" {
		t.Errorf("%+v", r)
	}
	p := opsStatesFixture(t, "pxc-broken") // a container waits for it, and so says an event
	if r := opsSecretAt(t, p, "not-there"); r.State != "absent" || r.Tone != "bad" || len(r.Cites) == 0 || r.Cites[0].Line == 0 {
		t.Errorf("%+v", r)
	}
	// Named by the custom resource alone: nobody knows.
	if r := opsSecretAt(t, p, "azure-secret"); r.State != "unknown" || r.Tone != "none" {
		t.Errorf("%+v", r)
	}
	// An event that did not find it, before the pod started and after.
	event := func(at string) *opsCase {
		return opsEdited(t, c, func(f opFiles) {
			f["default/events.yaml"] = []byte(`apiVersion: v1
kind: List
items:
- apiVersion: v1
  kind: Event
  metadata: {name: e1, namespace: default, uid: e1}
  type: Warning
  reason: FailedMount
  message: 'MountVolume.SetUp failed for volume "mysql-users-secret-file" : secret "internal-k3d-00" not found'
  count: 1
  firstTimestamp: "` + at + `"
  lastTimestamp: "` + at + `"
  involvedObject: {kind: Pod, name: k3d-00-pxc-0, namespace: default}
`)
		})
	}
	if r := opsSecretAt(t, event("2026-09-21T20:00:00Z"), "internal-k3d-00"); r.State != "present" || len(r.Cites) != 2 {
		t.Errorf("an old event: %+v", r)
	}
	if r := opsSecretAt(t, event("2026-09-21T23:39:30Z"), "internal-k3d-00"); r.State != "absent" {
		t.Errorf("a new event: %+v", r)
	}
}

// DBCanvas lists the names and keys of Secrets beside the capture; another collector may write them whole.
func TestOpsSecuritySecretListed(t *testing.T) {
	c := opsFixture(t, opsPXCDump)
	names := []string{"internal-k3d-00", "k3d-00-backup-s3", "k3d-00-secrets", "k3d-00-ssl", "k3d-00-ssl-internal"}
	x := opsEdited(t, c, func(f opFiles) {
		var l []string
		for _, n := range names {
			keys := `"tls.crt", "tls.key", "ca.crt"`
			if n == "k3d-00-backup-s3" {
				keys = `"AWS_ACCESS_KEY_ID"`
			}
			l = append(l, `{"ns": "default", "name": "`+n+`", "keys": [`+keys+`]}`)
		}
		f[opsExtraDir+"capture.json"] = []byte(`{"format": 1, "steps": [{"name": "secrets", "state": "done"}]}`)
		f[opsExtraDir+"secrets.json"] = []byte(`{"items": [` + strings.Join(l, ",\n") + `]}`)
	})
	if r := opsSecretAt(t, x, "k3d-00-vault"); r.State != "absent" || r.Tone != "none" {
		t.Errorf("optional and not listed: %+v", r)
	}
	if r := opsSecretAt(t, x, "k3d-00-backup-s3"); r.State != "present" || r.Tone != "bad" || strings.Join(r.NoKeys, ",") != "AWS_SECRET_ACCESS_KEY" {
		t.Errorf("a key is missing: %+v", r)
	}
	const value = "c3VwZXItc2VjcmV0LXZhbHVl"
	list := func(names ...string) *opsCase {
		return opsEdited(t, c, func(f opFiles) {
			s := "apiVersion: v1\nkind: List\nitems:\n"
			for _, n := range names {
				s += "- apiVersion: v1\n  kind: Secret\n  metadata: {name: " + n + ", namespace: default}\n  data:\n    password: " + value + "\n"
			}
			f["default/secrets.yaml"] = []byte(s)
		})
	}
	whole := list(names...)
	if r := opsSecretAt(t, whole, "k3d-00-vault"); r.State != "absent" {
		t.Errorf("a whole list: %+v", r)
	}
	if b, _ := json.Marshal(whole.Security()); strings.Contains(string(b), value) {
		t.Error("a Secret's value is shown")
	}
	if r := opsSecretAt(t, list("k3d-00-secrets"), "k3d-00-vault"); r.State != "unknown" { // running pods show that it is not whole
		t.Errorf("a list with gaps: %+v", r)
	}
}

func TestOpsSecurityNamedSecrets(t *testing.T) {
	var v any
	json.Unmarshal([]byte(`{"secrets": {"users": "c-users", "encryptionKey": "c-key"}, "secretsName": "c-secrets", "pmm": {"secret": "c-pmm"},
		"backup": {"storages": {"s3": {"s3": {"credentialsSecret": "c-s3", "bucket": "b"}}}, "barmanObjectStore": {"s3Credentials": {"accessKeyId": {"name": "c-barman", "key": "ID"}}}},
		"users": [{"name": "app", "passwordSecretRef": {"name": "c-app", "key": "pass"}}], "imagePullSecrets": [{"name": "c-reg"}],
		"certificates": {"serverCASecret": "c-ca"}, "sslSecretName": "Not A Name!", "customTLSSecret": {"name": "c-tls"}}`), &v)
	got := map[string]string{}
	for _, n := range opsNamedSecrets(v, "spec") {
		got[n.name] = n.path
	}
	for n, p := range map[string]string{"c-users": "spec.secrets.users", "c-key": "spec.secrets.encryptionKey", "c-secrets": "spec.secretsName", "c-pmm": "spec.pmm.secret",
		"c-s3": "spec.backup.storages.s3.s3.credentialsSecret", "c-barman": "spec.backup.barmanObjectStore.s3Credentials.accessKeyId.name", "c-app": "spec.users[0].passwordSecretRef.name",
		"c-reg": "spec.imagePullSecrets[0].name", "c-ca": "spec.certificates.serverCASecret", "c-tls": "spec.customTLSSecret.name"} {
		if got[n] != p {
			t.Errorf("%s at %q, want %q", n, got[n], p)
		}
	}
	if len(got) != 10 {
		t.Errorf("%v", got)
	}
}

// ---------------------------------------------------------------- RBAC

func opsRoleText(t testing.TB, c *opsCase, name string) []opsRBACRule {
	for _, o := range c.Kind("Role") {
		if o.Metadata.Name == name {
			return opsRulesOf(o)
		}
	}
	t.Fatalf("no Role %s", name)
	return nil
}

// The table is what the releases' own roles say, and every resource in it says what breaks without it.
func TestOpsSecurityRBACTable(t *testing.T) {
	tab := opsRBACTableOf()
	for _, x := range []struct{ file, op, rel, role string }{{opsPXCDump, "pxc", "1.20.0", "percona-xtradb-cluster-operator"},
		{"cluster-dump-psmdb.tar.gz", "psmdb", "1.23.0", "percona-server-mongodb-operator"}, {opsPGDump, "pg", "3.0.0", "percona-postgresql-operator"}} {
		a, _ := json.Marshal(tab.release(x.op, x.rel).Rules)
		b, _ := json.Marshal(opsRoleText(t, opsFixture(t, x.file), x.role))
		if string(a) != string(b) {
			t.Errorf("%s %s differs from the Role in %s", x.op, x.rel, x.file)
		}
	}
	seen := map[string]bool{}
	for _, r := range tab.Releases {
		if k := r.Operator + " " + r.Release; seen[k] || r.Source == "" || len(r.Rules) == 0 || !opsReleaseTag.MatchString(r.Release) {
			t.Errorf("%s: twice, or without a source, rules or a release number", k)
		} else {
			seen[k] = true
		}
		for _, rule := range r.Rules {
			for _, g := range rule.APIGroups {
				for _, res := range rule.Resources {
					if tab.breaks(r.Operator, g, res) == "" {
						t.Errorf("%s %s: nothing says what breaks without %s/%s", r.Operator, r.Release, g, res)
					}
				}
			}
		}
	}
}

func TestOpsSecurityRBACWrite(t *testing.T) {
	from := os.Getenv("OPS_RBAC_FROM")
	if from == "" {
		t.Skip("prints an entry for opsrbac.yaml from the capture named in OPS_RBAC_FROM")
	}
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	c, err := opsOpen("dump:1", f, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range opsOperatorDeps(c) {
		grants, _, _ := opsGrantsOf(c, d.o.Metadata.Namespace, d.saName)
		fmt.Printf("- operator: %s\n  release: %s\n  source: the Role in %s\n  rules:\n", d.op, d.tag, filepath.Base(from))
		for _, g := range grants {
			b, _ := json.Marshal(g.rule)
			fmt.Printf("  - %s\n", b)
		}
	}
}

func TestOpsSecurityRBAC(t *testing.T) {
	base := opsFixture(t, opsPXCDump)
	one := func(c *opsCase) opsRBACView {
		t.Helper()
		v := c.Security().RBAC
		if len(v) != 1 {
			t.Fatalf("%d operators", len(v))
		}
		return v[0]
	}
	for _, name := range opsFixtures { // each release has what it needs: nothing must fire
		if v := one(opsFixture(t, name)); !v.Known || v.Tone != "good" || len(v.Missing) > 0 {
			t.Errorf("%s: %+v", name, v)
		}
	}
	const roles, dep = "default/roles.yaml", "default/deployments.yaml"
	v := one(opsEdited(t, base, func(f opFiles) { opsSwap(t, f, roles, "- secrets\n", "- nothing\n") }))
	if v.Tone != "bad" || len(v.Missing) != 1 || v.Missing[0].Resource != "secrets" || len(v.Missing[0].Verbs) != 7 || !strings.Contains(v.Missing[0].Breaks, "passwords") || len(v.Missing[0].Cites) != 1 {
		t.Errorf("no Secrets: %+v", v)
	}
	v = one(opsEdited(t, base, func(f opFiles) { opsSwap(t, f, roles, "- cert-manager.io\n", "- nothing.io\n") }))
	if v.Tone != "good" || len(v.Missing) != 3 || v.Missing[0].Optional == "" {
		t.Errorf("what only some need is no fault: %+v", v)
	}
	v = one(opsEdited(t, base, func(f opFiles) {
		opsSwap(t, f, dep, "percona-xtradb-cluster-operator:1.20.0", "percona-xtradb-cluster-operator:1.99.0")
		opsSwap(t, f, roles, "- secrets\n", "- nothing\n")
	}))
	if v.Known || v.Tone != "none" || len(v.Missing) > 0 || !strings.Contains(v.Say, "no judgement") {
		t.Errorf("a release that is not in the table: %+v", v)
	}
	v = one(opsEdited(t, base, func(f opFiles) {
		for name := range f {
			if strings.HasSuffix(name, "rolebindings.yaml") {
				delete(f, name)
			}
		}
	}))
	if v.Known || v.Tone != "none" {
		t.Errorf("no bindings in the capture: %+v", v)
	}
	v = one(opsFixture(t, "cluster-dump.tar.gz")) // bound to cluster-admin in the namespace it watches
	if len(v.Wild) != 1 || !strings.Contains(v.Wild[0].Text, "like an administrator") || strings.Join(v.Watches, ",") != "demo-db" {
		t.Errorf("%+v", v)
	}
	if v = one(base); len(v.Wild) != 0 {
		t.Errorf("%+v", v.Wild)
	}
	log := ""
	for name := range base.Files {
		if strings.HasPrefix(name, "default/percona-xtradb-cluster-operator-") && strings.HasSuffix(name, "logs.txt") {
			log = name
		}
	}
	refuse := func(verb, res string) *opsCase {
		return opsEdited(t, base, func(f opFiles) {
			l := `2026-09-21T23:30:00.000Z	ERROR	Reconciler error	{"error": "get: ` + res + ` is forbidden: User \"system:serviceaccount:default:percona-xtradb-cluster-operator\" cannot ` + verb + ` resource \"` + res + `\" in API group \"\" in the namespace \"default\""}` + "\n"
			f[log] = append([]byte(strings.TrimSuffix(string(f[log]), "\n")+"\n"), []byte(l+l)...)
		})
	}
	v = one(refuse("list", "nodes"))
	if v.Tone != "bad" || len(v.Denied) != 1 || v.Denied[0].Count != 2 || v.Denied[0].Now != "no" || v.Denied[0].Cite.Line == 0 {
		t.Errorf("refused: %+v", v)
	}
	if v = one(refuse("list", "secrets")); v.Tone != "good" || v.Denied[0].Now != "yes" {
		t.Errorf("refused once, and allowed now: %+v", v)
	}
}

// ---------------------------------------------------------------- where everything runs

func opsNotesOf(v *opsNodesView, kind string) (out []opsNodeNote) {
	for _, n := range v.Notes {
		if n.Kind == kind {
			out = append(out, n)
		}
	}
	return out
}

func TestOpsSecurityNodes(t *testing.T) {
	c := opsStatesFixture(t, "pxc-drained")
	v := opsNodesViewOf(c, "all")
	if len(v.Nodes) != 4 || v.Nodes[0].State != "Cordoned" || v.Nodes[0].Short != "agent-0" || v.Nodes[0].MemHas == 0 || v.Nodes[1].MemAsk == 0 || v.Nodes[3].Name != "" || len(v.Nodes[3].Pods) != 5 {
		t.Fatalf("%+v", v.Nodes)
	}
	find := func(v *opsNodesView, name string) *opsNodePod {
		for i := range v.Nodes {
			for j := range v.Nodes[i].Pods {
				if v.Nodes[i].Pods[j].Obj.Name == name {
					return &v.Nodes[i].Pods[j]
				}
			}
		}
		t.Fatalf("no pod %s", name)
		return nil
	}
	for name, want := range map[string][3]string{"kpxc-pxc-0": {"good", "Ready", "writer"}, "kpxc-haproxy-0": {"good", "Ready", "proxy"}, "oom": {"bad", "OOMKilled (c), restarted 4 times", ""},
		"no-secret": {"bad", "Waits for Secret not-there", ""}, "too-big": {"bad", "No node: too little memory", ""}, "fails-wh4px": {"done", "Failed (Error)", ""}} {
		if p := find(v, name); p.Tone != want[0] || p.State != want[1] || p.Role != want[2] {
			t.Errorf("%s: %+v", name, p)
		}
	}
	if len(opsNotesOf(v, "node")) != 1 || len(opsNotesOf(v, "no-node")) != 5 || len(opsNotesOf(v, "together")) != 0 || len(opsNotesOf(v, "one-node")) != 0 {
		t.Errorf("%+v", v.Notes)
	}
	if n := opsNotesOf(v, "primary-proxy"); len(n) != 1 || n[0].Tone != "none" {
		t.Errorf("%+v", n)
	}
	// Everything of the database put on one node, and asked to be apart.
	const pods = "default/pods.yaml"
	one := opsEdited(t, c, func(f opFiles) {
		var l struct {
			Items []map[string]any `json:"items"`
		}
		if err := yaml.Unmarshal(f[pods], &l); err != nil {
			t.Fatal(err)
		}
		for _, o := range l.Items {
			name, _ := opsAt(o, "metadata.name").(string)
			if strings.HasPrefix(name, "kpxc-") {
				o["spec"].(map[string]any)["nodeName"] = "k3d-kpxc-s130-jaime-agent-1"
			}
		}
		f[pods], _ = yaml.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": l.Items})
	})
	v = opsNodesViewOf(one, "all")
	if n := opsNotesOf(v, "together"); len(n) != 2 || n[1].Text != "Every member of kpxc-pxc is on agent-1. Losing it takes them all." || len(n[1].Objs) != 3 {
		t.Errorf("%+v", n)
	}
	if n := opsNotesOf(v, "primary-proxy"); len(n) != 1 || n[0].Tone != "warn" || len(n[0].Objs) != 4 {
		t.Errorf("%+v", n)
	}
	// No node in the capture: the pods are still placed.
	blind := opsEdited(t, c, func(f opFiles) { delete(f, "nodes.yaml") })
	v = opsNodesViewOf(blind, "all")
	if len(v.Nodes) != 4 || v.Nodes[0].State != "Not in the capture" || len(opsNotesOf(v, "one-node")) != 0 || find(v, "too-big").State != "No node" {
		t.Errorf("%+v", v.Nodes)
	}
}

// A member that is ready to Kubernetes and serves nothing is not shown as well, nor as the writer.
func TestOpsSecurityNodesDatabaseWord(t *testing.T) {
	c := opsFixture(t, opsPXCDump)
	word := opsMember{Name: "k3d-00-pxc-0", State: "waits after a full crash", Tone: "bad"}
	opsMemo(c, "db", func() []*opsDBView {
		return []*opsDBView{{Cluster: "default/PerconaXtraDBCluster/k3d-00", Members: []opsMember{word, {Name: "k3d-00-pxc-1", State: "Synced", Tone: "good"}}}}
	})
	for _, p := range opsNodesViewOf(c, "all").Nodes[0].Pods {
		switch p.Obj.Name {
		case "k3d-00-pxc-0":
			if p.Tone != "bad" || p.Role != "member" || p.State != "Ready, database: waits after a full crash" {
				t.Errorf("%+v", p)
			}
		case "k3d-00-pxc-1":
			if p.Tone != "good" || p.State != "Ready" {
				t.Errorf("%+v", p)
			}
		}
	}
}

func TestOpsSecurityAntiAffinity(t *testing.T) {
	c := opsStatesFixture(t, "pxc-drained")
	const pods = "default/pods.yaml"
	set := func(apart string) *opsCase {
		return opsEdited(t, c, func(f opFiles) {
			var l struct {
				Items []map[string]any `json:"items"`
			}
			yaml.Unmarshal(f[pods], &l)
			for _, o := range l.Items {
				name, _ := opsAt(o, "metadata.name").(string)
				if strings.HasPrefix(name, "kpxc-haproxy-") {
					var a any
					json.Unmarshal([]byte(`{"podAntiAffinity": {"preferredDuringSchedulingIgnoredDuringExecution": [{"weight": 1, "podAffinityTerm": {"topologyKey": "`+apart+`",
						"labelSelector": {"matchLabels": {"app.kubernetes.io/component": "haproxy"}}}}]}}`), &a)
					o["spec"].(map[string]any)["affinity"] = a
				}
			}
			f[pods], _ = yaml.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": l.Items})
		})
	}
	n := opsNotesOf(opsNodesViewOf(set("kubernetes.io/hostname"), "all"), "anti-affinity") // haproxy-1 and -2 share agent-1
	if len(n) != 1 || len(n[0].Objs) != 2 || !strings.Contains(n[0].Text, "kpxc-haproxy-1 and kpxc-haproxy-2 ask to be kept apart and are both on agent-1") {
		t.Errorf("%+v", n)
	}
	if n := opsNotesOf(opsNodesViewOf(set("no.such/label"), "all"), "anti-affinity"); len(n) != 0 {
		t.Errorf("%+v", n)
	}
	if n := opsNotesOf(opsNodesViewOf(c, "all"), "anti-affinity"); len(n) != 0 {
		t.Errorf("%+v", n)
	}
}

// Every capture, healthy and broken: nothing null, every cite on a line, and the healthy ones quiet.
func TestOpsSecurityEveryCapture(t *testing.T) {
	check := func(name string, c *opsCase) {
		v, n := c.Security(), opsNodesViewOf(c, "all")
		b, _ := json.Marshal(map[string]any{"s": v, "n": n})
		if strings.Contains(string(b), ":null") {
			t.Errorf("%s: null in the answer", name)
		}
		for _, r := range v.Certs {
			for _, ct := range append(append([]opsCite{}, r.Chain.Cites...), *r.Cite) {
				if ct.Line == 0 || len(ct.Excerpt) == 0 {
					t.Errorf("%s: %s %s cites no line: %+v", name, r.Secret, r.Entry, ct)
				}
			}
		}
		for _, r := range v.Secrets {
			if r.State != "unknown" && len(r.Cites) == 0 {
				t.Errorf("%s: Secret %s is %s and shows nothing for it", name, r.Name, r.State)
			}
		}
		pods := 0
		for _, col := range n.Nodes {
			pods += len(col.Pods)
		}
		if pods == 0 || pods > len(c.Kind("Pod")) {
			t.Errorf("%s: %d pods in the columns of %d", name, pods, len(c.Kind("Pod")))
		}
		if strings.HasSuffix(name, "-healthy") {
			for _, r := range v.Certs {
				if r.Tone != "good" {
					t.Errorf("%s: %+v", name, r)
				}
			}
			for _, r := range v.Secrets {
				if r.Tone == "bad" || r.Tone == "warn" {
					t.Errorf("%s: %+v", name, r)
				}
			}
			for _, r := range v.RBAC {
				if !r.Known || r.Tone != "good" {
					t.Errorf("%s: %+v", name, r)
				}
			}
			for _, x := range n.Notes {
				if x.Tone != "none" {
					t.Errorf("%s: %+v", name, x)
				}
			}
		}
		if strings.HasPrefix(name, "ospxc-broken") {
			if r := opsSecretAt(t, c, "ospxc-backup-s3"); r.State != "absent" || r.Tone != "bad" {
				t.Errorf("%s: %+v", name, r)
			}
		}
	}
	for _, name := range opsFixtures {
		check(name, opsFixture(t, name))
	}
	opsSecLab(t, check)
}
