package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// opsLabCases opens the real captures of the lab: OPS_LAB names the folder. They are not in the repository.
func opsEngLab(t *testing.T, name string) *opsCase {
	t.Helper()
	p := filepath.Join(os.Getenv("OPS_LAB"), name+".tar.gz")
	data, err := os.ReadFile(p)
	if err != nil || os.Getenv("OPS_LAB") == "" {
		t.Skip("no lab capture " + name)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	c, err := opsOpen("dump:1", f, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// opsEngFiles writes the objects of a moment the way the collector does.
func opsEngFiles(items []k3dRawItem) opFiles {
	by := map[string][]json.RawMessage{}
	for _, it := range items {
		dir := it.Metadata.Namespace
		if dir == "" {
			dir = "cluster-scope"
		}
		k := dir + "/" + strings.ToLower(it.Kind) + "s.yaml"
		by[k] = append(by[k], it.Raw)
	}
	f := opFiles{}
	for k, l := range by {
		f[k] = opsEngList(l)
	}
	return f
}

// opsEngList is a List as kubectl writes it in YAML.
func opsEngList(l []json.RawMessage) []byte {
	b, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": l})
	y, err := yaml.JSONToYAML(b)
	if err != nil {
		panic(err)
	}
	return y
}

func opsEngOpen(t *testing.T, f opFiles, at time.Time) *opsCase {
	t.Helper()
	when := ""
	if !at.IsZero() {
		when = at.UTC().Format(time.RFC3339)
	}
	c, err := opsOpen("dump:1", f, when)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// opsEngView reads the view of a capture's only cluster (or the one named) and checks what holds for all.
func opsEngView(t *testing.T, c *opsCase, name string) *opsDBView {
	t.Helper()
	for i := range c.clusters {
		cl := &c.clusters[i]
		if name != "" && (cl.Obj == nil || cl.Obj.Name != name) {
			continue
		}
		f := opsDBEngines[cl.Engine]
		if cl.Engine == "everest" {
			f = opsDBEverest
		}
		if f == nil {
			continue
		}
		t0 := time.Now()
		v := f(c, cl)
		if v != nil {
			opsDBLostNodes(c, cl, v)
		}
		if v == nil {
			t.Fatalf("%s: no view", cl.ID)
		}
		took := time.Since(t0)
		opsEngCheck(t, c, v)
		t.Logf("read in %s\n%s", took.Round(time.Millisecond), opsEngPrint(v))
		return v
	}
	t.Fatalf("no cluster %q in %+v", name, c.clusters)
	return nil
}

func opsEngPrint(v *opsDBView) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] %s: %s\n", v.Tone, v.Title, v.Lead)
	for _, g := range v.Groups {
		fmt.Fprintf(&b, "  group [%s] %s (%s): %s\n", g.Tone, g.Name, g.Kind, g.Text)
	}
	for _, m := range v.Members {
		fmt.Fprintf(&b, "  [%s] %s role=%q state=%q pod=%q v=%s pos=%s lag=%q group=%s\n      how: %s\n", m.Tone, m.Name, m.Role, m.State, m.Pod, m.Version, m.Pos, m.Lag, m.Group, m.How)
		for _, x := range m.Cells {
			fmt.Fprintf(&b, "      - %s: %s [%s] %s\n", x.Label, x.Value, x.Tone, x.Hint)
		}
		for _, x := range m.Cites {
			fmt.Fprintf(&b, "      @ %s:%d %s\n", x.File, x.Line, x.Claim)
		}
	}
	for _, x := range v.Facts {
		at := ""
		if x.Cite != nil {
			at = fmt.Sprintf("%s:%d", x.Cite.File, x.Cite.Line)
		}
		fmt.Fprintf(&b, "  fact [%s] %s: %s (%s) @ %s\n", x.Tone, x.Label, x.Value, x.Hint, at)
	}
	if r := v.Recover; r != nil {
		fmt.Fprintf(&b, "  recover needed=%v from=%s: %s\n", r.Needed, r.From, r.Why)
		for _, s := range r.Steps {
			fmt.Fprintf(&b, "    * %s | %s | %s\n", s.Title, s.Text, s.Cmd)
		}
	}
	fmt.Fprintf(&b, "  note: %s", v.Note)
	return b.String()
}

var opsEngClockless = regexp.MustCompile(`\d\d:\d\d:\d\d$`)

func opsEngCheck(t *testing.T, c *opsCase, v *opsDBView) {
	t.Helper()
	cite := func(what string, x opsCite) {
		if x.File == "" || x.Line == 0 || x.Claim == "" {
			t.Errorf("%s: a citation with no line: %+v", what, x)
			return
		}
		if i := slices.IndexFunc(x.Excerpt, func(l opsLine) bool { return l.N == x.Line }); i < 0 || !strings.Contains(x.Excerpt[i].Text, x.Excerpt[i].Mark) {
			t.Errorf("%s: the excerpt does not hold its mark: %+v", what, x)
		}
	}
	if v.Lead == "" || v.Tone == "" || v.Title == "" {
		t.Errorf("an empty head: %+v", v)
	}
	for _, m := range v.Members {
		if m.How == "" || m.State == "" || m.Tone == "" || m.Pod == "" {
			t.Errorf("%s says too little: %+v", m.Name, m)
		}
		if len(m.Cites) == 0 {
			t.Errorf("%s has no citation", m.Name)
		}
		for _, x := range m.Cites {
			cite(m.Name, x)
		}
		for _, x := range m.Cells {
			if x.Cite != nil {
				cite(m.Name+" "+x.Label, *x.Cite)
			}
		}
	}
	for _, x := range v.Facts {
		if x.Cite != nil {
			cite(x.Label, *x.Cite)
		}
		if opsEngClockless.MatchString(x.Value) {
			t.Errorf("%s: a time without its zone: %q", x.Label, x.Value)
		}
	}
}

func opsEngMemberOf(t *testing.T, v *opsDBView, name string) opsMember {
	t.Helper()
	for _, m := range v.Members {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("no member %s", name)
	return opsMember{}
}

func opsEngFactOf(v *opsDBView, label string) opsFact {
	for _, f := range v.Facts {
		if f.Label == label {
			return f
		}
	}
	return opsFact{}
}

// The primary the operator's status names has not started: it is not the primary now, and nobody is
// called one in its place.
func TestOpsDBOtherMongoFixture(t *testing.T) {
	c := opsFixture(t, "cluster-dump-psmdb.tar.gz")
	v := opsEngView(t, c, "")
	m := opsEngMemberOf(t, v, "my-cluster-name-rs0-2")
	if m.State == "PRIMARY" || m.Role == "primary" || opsEngCell(m, "Last known") != "PRIMARY" {
		t.Errorf("rs0-2 has not started: %+v", m)
	}
	if v.Tone != "bad" || !strings.Contains(v.Lead, "my-cluster-name-rs0-2") {
		t.Errorf("lead: %s %s", v.Tone, v.Lead)
	}
	if v.Recover == nil || v.Recover.Needed {
		t.Errorf("two of three members run, they can elect one: %+v", v.Recover)
	}
	// The report in rs0-1's folder is rs0-1's own, and gives its version.
	pod := c.Obj("Pod", "default", "my-cluster-name-rs0-1")
	if ver, ct, ok := opsRunMongo(c, pod); !ok || ver != "8.0.26-11" || !strings.HasSuffix(ct.File, "rs0-1/summary.txt") {
		t.Errorf("version %q %v %+v", ver, ok, ct)
	}
	if n, ct, ok := opsMemMongo(c, pod); !ok || n != 256<<20 || !strings.Contains(ct.Excerpt[2].Text, "wiredTigerCacheSizeGB=0.25") {
		t.Errorf("cache %d %v %+v", n, ok, ct)
	}
	if f := opsEngFactOf(v, "Last backup"); !strings.HasPrefix(f.Value, "backup2") {
		t.Errorf("last backup: %+v", f)
	}
	if _, _, ok := opsMemPG(c, pod); ok {
		t.Error("a mongod has no shared_buffers")
	}
	if _, _, ok := opsDataMongo(c, pod); ok {
		t.Error("nothing in the capture says how large the directory is")
	}
}

func TestOpsDBOtherPGFixture(t *testing.T) {
	c := opsFixture(t, "cluster-dump-pg.tar.gz")
	v := opsEngView(t, c, "")
	m := opsEngMemberOf(t, v, "k3d-pg-instance1-4l9g-0")
	if m.Role != "primary" || m.Tone != "good" || m.Version != "18.3" || opsEngCell(m, "Timeline") != "3" {
		t.Errorf("%+v", m)
	}
	r := opsEngMemberOf(t, v, "k3d-pg-instance1-nj5s-0")
	if r.Role != "replica" || r.State != "streaming" || r.Lag != "0 bytes" || opsEngCell(r, "Replication") != "async" {
		t.Errorf("%+v", r)
	}
	if v.Tone != "good" || v.Recover != nil || !strings.HasPrefix(v.Lead, "k3d-pg-instance1-4l9g-0 is the primary; 2 of 2") {
		t.Errorf("%s %s %+v", v.Tone, v.Lead, v.Recover)
	}
	pod := c.Obj("Pod", "default", "k3d-pg-instance1-4l9g-0")
	if n, ct, ok := opsMemPG(c, pod); !ok || n != 64<<20 || ct.Line != 11364 {
		t.Errorf("shared_buffers %d %v %+v", n, ok, ct)
	}
	if n, _, ok := opsDataPG(c, pod); !ok || n != 8050367+7692815+334993087+7976639 {
		t.Errorf("databases %d %v", n, ok)
	}
	if f := opsEngFactOf(v, "WAL archive"); f.Tone != "good" || !strings.Contains(f.Value, "19:02:10") {
		t.Errorf("%+v", f)
	}
	if f := opsEngFactOf(v, "PgBouncer"); f.Value != "3 of 3 ready" {
		t.Errorf("%+v", f)
	}
	// The same cluster with its leader dead: the annotation and the label still say primary.
	f := opFiles{}
	for k, b := range c.Files {
		f[k] = b
	}
	f["default/pods.yaml"] = opsEngStop(t, c.Files["default/pods.yaml"], "k3d-pg-instance1-4l9g-0", "database")
	v = opsEngView(t, opsEngOpen(t, f, time.Time{}), "")
	if m = opsEngMemberOf(t, v, "k3d-pg-instance1-4l9g-0"); m.Role == "primary" || m.State != "not running" || opsEngCell(m, "Last known") != "primary" {
		t.Errorf("%+v", m)
	}
	if v.Tone != "bad" || v.Recover == nil || !v.Recover.Needed || v.Recover.From != "k3d-pg-instance1-4l9g-0" {
		t.Errorf("%s %s %+v", v.Tone, v.Lead, v.Recover)
	}
}

// opsEngStop is pods.yaml with a container of one pod in CrashLoopBackOff.
func opsEngStop(t *testing.T, data []byte, pod string, containers ...string) []byte {
	t.Helper()
	var items []json.RawMessage
	for _, raw := range (opFiles{"p": data}).items("p") {
		var o map[string]any
		json.Unmarshal(raw, &o)
		if n := opsText1(opsAt(o, "metadata.name")); n == pod || pod == "*" {
			for _, cs := range opsList(opsAt(o, "status.containerStatuses")) {
				if slices.Contains(containers, opsText1(cs["name"])) {
					cs["ready"], cs["restartCount"] = false, 14
					cs["state"] = map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}
				}
			}
			for _, cd := range opsList(opsAt(o, "status.conditions")) {
				if cd["type"] == "Ready" {
					cd["status"] = "False"
				}
			}
		}
		b, _ := json.Marshal(o)
		items = append(items, b)
	}
	return opsEngList(items)
}

func TestOpsDBOtherMongoAllDown(t *testing.T) {
	c := opsFixture(t, "cluster-dump-psmdb.tar.gz")
	c.Files["default/pods.yaml"] = opsEngStop(t, c.Files["default/pods.yaml"], "*", "mongod")
	v := opsEngView(t, opsEngOpen(t, c.Files, time.Time{}), "")
	if v.Tone != "bad" || v.Recover == nil || !v.Recover.Needed || len(v.Recover.Steps) < 4 {
		t.Fatalf("%s %+v", v.Lead, v.Recover)
	}
	if !strings.Contains(v.Recover.Steps[len(v.Recover.Steps)-1].Cmd, "backupName: backup2") {
		t.Errorf("the restore names the newest backup: %+v", v.Recover.Steps)
	}
	for _, m := range v.Members {
		if m.Role == "primary" || m.Tone == "good" {
			t.Errorf("%+v", m)
		}
	}
}

// Ready to Kubernetes and not well to the database: its own later word wins over the operator's status.
func TestOpsDBOtherReadyNotServing(t *testing.T) {
	c := opsFixture(t, "cluster-dump-psmdb.tar.gz")
	f := "default/my-cluster-name-rs0-1/logs.txt"
	c.Files[f] = append(slices.Clone(c.Files[f]), []byte(`{"file":"/data/db/logs/mongod.log","log":"{\"t\":{\"$date\":\"2026-09-21T23:53:40.000+00:00\"},\"s\":\"I\",  \"c\":\"REPL\",     \"id\":21358,   \"ctx\":\"x\",\"msg\":\"Replica set state transition\",\"attr\":{\"newState\":\"RECOVERING\",\"oldState\":\"SECONDARY\"}}"}`+"\n")...)
	m := opsEngMemberOf(t, opsEngView(t, opsEngOpen(t, c.Files, c.At), ""), "my-cluster-name-rs0-1")
	if m.State != "RECOVERING" || m.Tone != "warn" || !strings.Contains(m.How, "The operator's status says SECONDARY") || m.At == 0 {
		t.Errorf("%+v", m)
	}
	c = opsFixture(t, "cluster-dump-pg.tar.gz")
	f = "default/pods.yaml"
	was := []byte(`"replication_state":"streaming","timeline":3}`)
	c.Files[f] = bytes.Replace(c.Files[f], was, []byte(`"replication_state":"streaming","timeline":2}`), 1)
	v := opsEngView(t, opsEngOpen(t, c.Files, c.At), "")
	if m = opsEngMemberOf(t, v, "k3d-pg-instance1-nj5s-0"); m.Tone != "bad" || opsEngCell(m, "Timeline") != "2" || v.Tone != "warn" || !strings.Contains(v.Lead, "1 of 2 replicas") {
		t.Errorf("%s %+v", v.Lead, m)
	}
}

// ---- recordings of real clusters, played to a moment

func opsEngMoments(t *testing.T, rec string, see func(at int64, c *opsCase)) {
	r := k8sReadRec(t, rec)
	// The first seconds bring the objects that were there already: their last moment is the start.
	var base *k8sMoment
	r.play(func(at int64, _, now *k8sMoment, _ []k8sEntry) {
		if at <= r.first+3 {
			base = now
			return
		}
		if base != nil {
			see(0, opsEngOpen(t, opsEngFiles(base.Items), base.At))
			base = nil
		}
		see(at-r.first, opsEngOpen(t, opsEngFiles(now.Items), now.At))
	})
}

func TestOpsDBOtherCNPGFailover(t *testing.T) {
	leads := []string{}
	var first, end *opsDBView
	changing := false
	opsEngMoments(t, "cnpg-failover", func(at int64, c *opsCase) {
		cl := &c.clusters[slices.IndexFunc(c.clusters, func(x opsCluster) bool { return x.Engine == "cnpg" })]
		v := opsDBPG(c, cl)
		opsEngCheck(t, c, v)
		if len(leads) == 0 || !strings.HasSuffix(leads[len(leads)-1], v.Tone+" "+v.Lead) {
			leads = append(leads, fmt.Sprintf("+%d %s %s", at, v.Tone, v.Lead))
		}
		changing = changing || opsEngFactOf(v, "Changing the primary").Value != ""
		if first == nil {
			first = v
		}
		end = v
	})
	t.Log(strings.Join(leads, "\n"))
	t.Log(opsEngPrint(end))
	if first.Tone != "good" || !strings.HasPrefix(first.Lead, "kcnpg-1 is the primary; 2 of 2") {
		t.Errorf("before: %s %s", first.Tone, first.Lead)
	}
	if !changing {
		t.Error("the change of primary was not seen")
	}
	if !strings.Contains(strings.Join(leads, "\n"), "kcnpg-1 is the primary, but its pod is not ready") {
		t.Error("the gap was not seen")
	}
	if end.Tone != "good" || strings.HasPrefix(end.Lead, "kcnpg-1 ") {
		t.Errorf("after: %s %s", end.Tone, end.Lead)
	}
}

func TestOpsDBOtherRecordings(t *testing.T) {
	for rec, want := range map[string]string{"psmdb-failover": "kpsmdb-rs0-1 is the primary, 2 of 3 members running; one more loss stops writes", "pg-ops": "nothing serves. A restore is running",
		"pgo-ops": "nothing serves. A restore is running", "cnpg-backup-restore": "kcnpg-restored runs: nothing serves"} {
		t.Run(rec, func(t *testing.T) {
			leads, last := []string{}, map[string]string{}
			var end []*opsDBView
			opsEngMoments(t, rec, func(at int64, c *opsCase) {
				end = nil
				for i := range c.clusters {
					cl := &c.clusters[i]
					f := opsDBEngines[cl.Engine]
					if f == nil {
						continue
					}
					v := f(c, cl)
					opsEngCheck(t, c, v)
					end = append(end, v)
					if s := v.Tone + " " + v.Title + ": " + v.Lead; s != last[v.Cluster] {
						last[v.Cluster] = s
						leads = append(leads, fmt.Sprintf("+%d %s", at, s))
					}
				}
			})
			t.Log(strings.Join(leads, "\n"))
			for _, v := range end {
				t.Log(opsEngPrint(v))
			}
			if all := strings.Join(leads, "\n"); !strings.HasPrefix(all, "+0 good") || !strings.Contains(all, want) {
				t.Errorf("it begins well and at some time says %q", want)
			}
		})
	}
}

// ---- OpenEverest: the DatabaseCluster above the operator's resource of a real capture

func TestOpsDBOtherEverest(t *testing.T) {
	for _, name := range []string{"pg", "psmdb"} {
		c := opsFixture(t, "cluster-dump-"+name+".tar.gz")
		cl := c.Clusters()[0]
		child := c.ByRef(cl.Obj)
		typ := map[string]string{"pg": "postgresql", "psmdb": "psmdb"}[name]
		c.Files["default/databaseclusters.everest.percona.com.yaml"] = []byte(`apiVersion: v1
items:
- apiVersion: everest.percona.com/v1alpha1
  kind: DatabaseCluster
  metadata:
    name: ` + child.Metadata.Name + `
    namespace: default
    uid: 11111111-2222-3333-4444-555555555555
    creationTimestamp: "2026-09-21T18:20:00Z"
  spec:
    engine:
      type: ` + typ + `
      version: "18.3"
      replicas: 3
    proxy:
      type: pgbouncer
      replicas: 3
  status:
    status: ready
    hostname: db.example.net
    ready: 6
    size: 6
kind: List
`)
		for f, b := range c.Files { // the operator's resource is owned by it
			if strings.HasPrefix(f, "default/percona") && strings.Contains(f, "clusters.") || strings.HasPrefix(f, "default/perconaservermongodbs.") {
				c.Files[f] = bytes.Replace(b, []byte("    generation: "), []byte("    ownerReferences:\n    - {apiVersion: everest.percona.com/v1alpha1, kind: DatabaseCluster, controller: true, name: "+child.Metadata.Name+", uid: 11111111-2222-3333-4444-555555555555}\n    generation: "), 1)
			}
		}
		c = opsEngOpen(t, c.Files, time.Time{})
		if len(c.Clusters()) != 1 || c.Clusters()[0].Engine != "everest" {
			t.Fatalf("%+v", c.Clusters())
		}
		v := opsEngView(t, c, "")
		if v.Engine != "everest" || len(v.Members) != 3 || v.Cluster != c.Clusters()[0].ID {
			t.Errorf("%s %d %s", v.Engine, len(v.Members), v.Cluster)
		}
		if differ := strings.Contains(v.Lead, "OpenEverest says ready while"); differ != (name == "psmdb") {
			t.Errorf("%s: %s", name, v.Lead)
		}
	}
}

// ---- a sharded cluster, from a real one's status and pods made over

func TestOpsDBOtherSharded(t *testing.T) {
	c := opsFixture(t, "cluster-dump-psmdb.tar.gz")
	cr := c.Kind("PerconaServerMongoDB")[0]
	var crs, pods []json.RawMessage
	b, _ := json.Marshal(cr.Doc)
	var doc map[string]any
	json.Unmarshal(b, &doc)
	opsAt(doc, "spec.sharding").(map[string]any)["enabled"] = true
	opsAt(doc, "spec.sharding.mongos").(map[string]any)["size"] = 2
	opsAt(doc, "status").(map[string]any)["replsets"] = map[string]any{}
	for _, set := range []string{"cfg", "rs0"} {
		ms := map[string]any{}
		for i := range 3 {
			st := "SECONDARY"
			if i == 1 {
				st = "PRIMARY"
			}
			ms[fmt.Sprintf("my-cluster-name-%s-%d", set, i)] = map[string]any{"stateStr": st}
		}
		opsAt(doc, "status.replsets").(map[string]any)[set] = map[string]any{"members": ms}
	}
	b, _ = json.Marshal(doc)
	crs = append(crs, b)
	src, _ := json.Marshal(c.Obj("Pod", "default", "my-cluster-name-rs0-1").Doc)
	for _, x := range []struct{ comp, set, name string }{{"cfg", "cfg", "cfg-0"}, {"cfg", "cfg", "cfg-1"}, {"cfg", "cfg", "cfg-2"}, {"mongod", "rs0", "rs0-0"}, {"mongod", "rs0", "rs0-1"}, {"mongod", "rs0", "rs0-2"}, {"mongos", "", "mongos-0"}, {"mongos", "", "mongos-1"}} {
		var p map[string]any
		json.Unmarshal(src, &p)
		md := p["metadata"].(map[string]any)
		md["name"], md["uid"] = "my-cluster-name-"+x.name, x.name
		l := md["labels"].(map[string]any)
		l["app.kubernetes.io/component"], l["app.kubernetes.io/replset"] = x.comp, x.set
		if x.comp == "mongos" {
			for _, cs := range opsList(opsAt(p, "status.containerStatuses")) {
				if cs["name"] == "mongod" {
					cs["name"] = "mongos"
				}
			}
		}
		j, _ := json.Marshal(p)
		pods = append(pods, j)
	}
	c = opsEngOpen(t, opFiles{"default/perconaservermongodbs.psmdb.percona.com.yaml": opsEngList(crs), "default/pods.yaml": opsEngList(pods)}, c.At)
	v := opsEngView(t, c, "")
	if len(v.Members) != 8 || len(v.Groups) != 3 || v.Groups[0].Kind != "config servers" || v.Groups[1].Kind != "shard" || v.Groups[2].Kind != "routers" {
		t.Fatalf("%+v", v.Groups)
	}
	if v.Recover != nil || !strings.Contains(v.Lead, "1 shard and the config servers") {
		t.Errorf("%s", v.Lead)
	}
	if _, _, ok := opsMemMongo(c, c.Obj("Pod", "default", "my-cluster-name-mongos-0")); ok {
		t.Error("a mongos has no cache")
	}
}

// ---- the readers

func TestOpsDBOtherPatroniList(t *testing.T) {
	// Patroni 4.1, from a real capture: two columns called Lag, and a member that never started.
	l, title := opsPatroniList("x", []byte(`+ Cluster: ospg-ha (7722506657716326508) -----------------+---------+-----------+----+-------------+-----+------------+-----+
|         Member        |               Host              |   Role  |   State   | TL | Receive LSN | Lag | Replay LSN | Lag |
+-----------------------+---------------------------------+---------+-----------+----+-------------+-----+------------+-----+
| ospg-fast-hq7h-0      |                                 | Replica |           |    |     unknown |     |    unknown |     |
| ospg-instance1-6x5d-0 | ospg-instance1-6x5d-0.ospg-pods | Replica | streaming |  1 |   0/B000000 |   2 |  0/A000000 |  16 |
| ospg-instance1-j9wd-0 | ospg-instance1-j9wd-0.ospg-pods | Leader  | running   |  1 |             |     |            |     |
`))
	if len(l) != 3 || title != "ospg-ha (7722506657716326508)" || l[1].RecvLag != "2" || l[1].Lag != "16" || l[1].Replay != "0/A000000" || l[2].Role != "Leader" || l[1].Line != 5 {
		t.Errorf("%q %+v", title, l)
	}
	l, _ = opsPatroniList("x", []byte("+ Cluster: k3d-pg-ha (7689) ---+\n| Member | Host | Role | State | TL | Lag in MB |\n| a-0 | a | Sync Standby | streaming | 3 | 7 |\n"))
	if len(l) != 1 || l[0].Lag != "7" || opsPatroniRole(l[0].Role) != "replica" {
		t.Errorf("%+v", l)
	}
}

func TestOpsDBOtherCopy(t *testing.T) {
	got := opsEngPGCopy([]byte("\\t\nCOPY pg_a (x, y ,z) FROM stdin;\n1\t\\N\ta\\tb\\\\c\n\\.\nCOPY pg_other FROM stdin;\nCOPY pg_a (x) FROM stdin;\n\\.\nCOPY pg_archiver_stat FROM stdin;\n5\tW\n\\.\n"), "pg_a", "pg_archiver_stat")
	a := got["pg_a"]
	if len(a) != 1 || a[0].Line != 3 || a[0].V["x"] != "1" || a[0].V["z"] != "a\tb\\c" {
		t.Errorf("%+v", a)
	}
	if _, ok := a[0].V["y"]; ok {
		t.Error("\\N is no value")
	}
	if r := got["pg_archiver_stat"]; len(r) != 1 || r[0].V["last_archived_wal"] != "W" {
		t.Errorf("%+v", r)
	}
}

func TestOpsDBOtherReason(t *testing.T) {
	in := "cmd: [/controller/manager backup manual-1]\nerror: command terminated with exit code 1\nstdErr: " + `{"level":"info","msg":"Error while requesting backup","statusCode":500,"body":"error while requesting backup: while getting secret cnpg-s3: secrets \"cnpg-s3\" not found\n"}` + "\nError: invalid status code: 500\n"
	if got := opsEngReason(in); got != `error while requesting backup: while getting secret cnpg-s3: secrets "cnpg-s3" not found` {
		t.Errorf("%q", got)
	}
	if got := opsEngReason("no such bucket\n"); got != "no such bucket" {
		t.Errorf("%q", got)
	}
}

func TestOpsDBOtherSizes(t *testing.T) {
	for _, x := range []struct {
		s, unit string
		want    int64
		ok      bool
	}{{"16384", "8kB", 128 << 20, true}, {"256MB", "8kB", 256 << 20, true}, {"1GB", "", 1 << 30, true}, {"16384", "", 128 << 20, true}, {"25%", "", 0, false}} {
		if n, ok := opsEngPGSize(x.s, x.unit); ok != x.ok || n != x.want {
			t.Errorf("%s %s: %d %v", x.s, x.unit, n, ok)
		}
	}
	for s, want := range map[string]float64{"about 3 MiB": 3, "16 MB": 16, "0 bytes": 0, "2 GiB": 2048} {
		if n, ok := opsLagMB(s); !ok || n != want {
			t.Errorf("%s: %v %v", s, n, ok)
		}
	}
	if _, ok := opsLagMB("3 s, at 14:35:09 UTC"); ok {
		t.Error("seconds are no MB")
	}
	for s, want := range map[string]string{"storage:\n  wiredTiger:\n    engineConfig:\n      cacheSizeGB: 0.93\n": "0.93", "storage.wiredTiger.engineConfig.cacheSizeGB: 2": "2"} {
		if m := opsMongoCacheConf.FindStringSubmatch(s); m == nil || m[1] != want {
			t.Errorf("%q: %v", s, m)
		}
	}
}

// ---- the lab's captures

func TestOpsDBOtherLab(t *testing.T) {
	if os.Getenv("OPS_LAB") == "" {
		t.Skip("OPS_LAB is not set")
	}
	l, _ := filepath.Glob(filepath.Join(os.Getenv("OPS_LAB"), "*.tar.gz"))
	for _, p := range l {
		name := strings.TrimSuffix(filepath.Base(p), ".tar.gz")
		t.Run(name, func(t *testing.T) {
			c := opsEngLab(t, name)
			if !slices.ContainsFunc(c.clusters, func(cl opsCluster) bool { return opsDBEngines[cl.Engine] != nil || cl.Engine == "everest" }) {
				t.Skip("another part's engine")
			}
			v := opsEngView(t, c, "")
			switch name {
			case "oscnpg-broken1":
				if m := opsEngMemberOf(t, v, "oscnpg-4"); m.State != "not started" || opsEngCell(m, "Last known") != "" || v.Tone != "warn" || !strings.Contains(v.Lead, "2 of 3 replicas") {
					t.Errorf("%s %+v", v.Lead, m)
				}
				if f := opsEngFactOf(v, "Last backup, failed"); !strings.Contains(f.Value, "15:23:27 UTC") || !strings.HasSuffix(f.Hint, `secrets "cnpg-s3" not found`) {
					t.Errorf("%+v", f)
				}
				if f := opsEngFactOf(v, "WAL archive"); f.Tone != "warn" || !strings.Contains(f.Hint, "cnpg-s3") {
					t.Errorf("%+v", f)
				}
			case "ospgo-broken1":
				if m := opsEngMemberOf(t, v, "ospgo-instance1-q52j-0"); m.Role != "primary" || !strings.HasPrefix(m.Version, "17.") || !strings.Contains(v.Lead, "0 of 1 replica") || v.Recover != nil {
					t.Errorf("%s %+v", v.Lead, m)
				}
				if f := opsEngFactOf(v, "PgBouncer"); f.Tone != "warn" || !strings.Contains(f.Hint, "ImagePullBackOff") {
					t.Errorf("%+v", f)
				}
			case "oscnpg-healthy", "ospgo-healthy", "ospg-healthy", "ospsmdb-healthy", "ospsmdb-fixed":
				if v.Tone != "good" || v.Recover != nil {
					t.Errorf("a healthy cluster: %s %s", v.Tone, v.Lead)
				}
			case "ospg-broken1", "ospg-broken2", "ospg-fixed", "ospg-state4": // its claim stays Pending all along
				if v.Tone != "warn" || opsEngMemberOf(t, v, "ospg-fast-hq7h-0").State != "not started" || !strings.Contains(v.Lead, "2 of 3 replicas") || v.Recover != nil {
					t.Errorf("%s %s", v.Tone, v.Lead)
				}
			case "ospsmdb-broken1", "ospsmdb-broken2", "ospsmdb-state4":
				lost := "ospsmdb-rs0-2"
				if name == "ospsmdb-state4" { // its node takes no pods
					lost = "ospsmdb-rs0-1"
				}
				if v.Tone != "warn" || opsEngMemberOf(t, v, lost).State != "not running" || !strings.Contains(v.Lead, "ospsmdb-rs0-0 is the primary, 2 of 3") || v.Recover != nil {
					t.Errorf("%s %s", v.Tone, v.Lead)
				}
			}
		})
	}
}
