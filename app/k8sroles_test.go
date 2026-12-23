package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func k8sRoleByPod(m *k8sMoment) map[string]k8sRole {
	out := map[string]k8sRole{}
	for _, r := range k8sRolesOf(m) {
		out[r.Pod] = r
	}
	return out
}

func TestK8sRolesFixtures(t *testing.T) {
	m, _ := k8sFixture(t, "cnpg-ready")
	r := k8sRoleByPod(m)
	if len(r) != 3 || r["kcnpg-1"].Role != "primary" || !r["kcnpg-1"].Writer || r["kcnpg-2"].Role != "replica" || r["kcnpg-2"].Writer {
		t.Errorf("cnpg: %+v", r)
	}
	k8sWant(t, "text", r["kcnpg-1"].Text, "Primary · 3 of 3 ready")
	k8sWant(t, "source", r["kcnpg-1"].Source, "label cnpg.io/instanceRole, and Service kcnpg-rw answers with it")

	m, _ = k8sFixture(t, "psmdb-ready")
	r = k8sRoleByPod(m)
	if len(r) != 3 || !r["kpsmdb-rs0-0"].Writer || r["kpsmdb-rs0-1"].Role != "secondary" {
		t.Errorf("psmdb: %+v", r)
	}
	k8sWant(t, "text", r["kpsmdb-rs0-0"].Text, "Primary · 3 of 3 ready")

	m, _ = k8sFixture(t, "pxc-drained")
	r = k8sRoleByPod(m)
	if len(r) != 6 || !r["kpxc-pxc-0"].Writer || r["kpxc-pxc-1"].Writer || r["kpxc-haproxy-0"].Text != "HAProxy · writes go to kpxc-pxc-0" {
		t.Errorf("pxc: %+v", r)
	}
	k8sWant(t, "text", r["kpxc-pxc-0"].Text, "Member · 2 of 3 ready")
	if _, ok := r["percona-xtradb-cluster-operator-5dfbf7b796-jtsn7"]; ok {
		t.Error("the operator has a database role")
	}
}

// Member 0 goes: HAProxy uses its backups from the highest number down.
func TestK8sRolesPXCWriterMoves(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	was := k8sRolesOf(s.m)
	s.ready("default", "kpxc-pxc-0", false)
	if r := k8sRoleByPod(s.m); !r["kpxc-pxc-1"].Writer { // pxc-2 is not ready in this fixture
		t.Errorf("%+v", r)
	}
	s.ready("default", "kpxc-pxc-2", true)
	if r := k8sRoleByPod(s.m); !r["kpxc-pxc-2"].Writer || r["kpxc-pxc-1"].Writer {
		t.Errorf("%+v", r)
	}
	ch := k8sRoleChanges(was, k8sRolesOf(s.m))
	uid := k8sUID(s.m.find("PerconaXtraDBCluster", "default", "kpxc"))
	if len(ch) != 1 || len(ch[uid]) != 1 || ch[uid][0] != (k8sChange{Key: "Writer", From: "kpxc-pxc-0", To: "kpxc-pxc-2"}) {
		t.Errorf("changes: %+v", ch)
	}
	// What HAProxy says of itself wins over its rule.
	hap := k8sUID(s.m.find("Pod", "default", "kpxc-haproxy-0"))
	s.m.DB = map[string]k8sDBReading{hap: {At: s.m.At, Role: "proxy", Facts: map[string]string{"writer": "kpxc-pxc-1"}}}
	s.wait(0)
	if r := k8sRoleByPod(s.m); !r["kpxc-pxc-1"].Writer || !strings.Contains(r["kpxc-pxc-1"].Source, "HAProxy says") {
		t.Errorf("%+v", r)
	}
}

func TestK8sRolesReadings(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	uid := k8sUID(s.m.find("Pod", "default", "kpxc-pxc-1"))
	was := k8sRolesOf(s.m)
	read := func(size string, at time.Time) {
		s.m.DB = map[string]k8sDBReading{uid: {At: at, Role: "member", Facts: map[string]string{"state": "Synced", "size": size}}}
		s.wait(0)
	}
	read("3", s.m.At)
	three := k8sRolesOf(s.m)
	k8sWant(t, "text", three[uid].Text, "Synced · cluster of 3")
	if len(k8sRoleChanges(was, three)) != 0 {
		t.Error("turning the readings on is not a change of the cluster")
	}
	read("2", s.m.At)
	cr := k8sUID(s.m.find("PerconaXtraDBCluster", "default", "kpxc"))
	if ch := k8sRoleChanges(three, k8sRolesOf(s.m))[cr]; len(ch) != 1 || ch[0].Key != "Cluster size" || ch[0].From != "3" || ch[0].To != "2" {
		t.Errorf("size: %+v", ch)
	}
	read("2", s.m.At.Add(-5*time.Minute))
	if r := k8sRolesOf(s.m)[uid]; r.At != "" {
		t.Error("a reading five minutes old still speaks")
	}
}

func k8sDumpMoment(t *testing.T, name string) *k8sMoment {
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(b)
	if err != nil {
		t.Fatal(err)
	}
	return k8sMomentOfArchive(f, "")
}

func TestK8sRolesCaptures(t *testing.T) {
	r := k8sRoleByPod(k8sDumpMoment(t, "cluster-dump-pxc.tar.gz"))
	k8sWant(t, "pxc", r["k3d-00-pxc-0"].Text+" ("+r["k3d-00-pxc-0"].Source+")", "Member · in the cluster's view (gvwstate.dat; the writer follows from HAProxy and its order: member 0 while it is ready, then the highest number)")
	if !r["k3d-00-pxc-0"].Writer {
		t.Errorf("%+v", r)
	}
	m := k8sDumpMoment(t, "cluster-dump-pg.tar.gz")
	r = k8sRoleByPod(m)
	primary, replicas := "", 0
	for _, x := range r {
		if x.Role == "primary" {
			primary = x.Pod
		} else if x.Role == "replica" {
			replicas++
		}
	}
	if primary == "" || replicas != 2 || !r[primary].Writer {
		t.Errorf("pg: %+v", r)
	}
	k8sWant(t, "pg_gather", r[primary].Text+" ("+r[primary].Source+")", "Primary · timeline 3 (pg_gather, in the capture)")
	// patronictl list, when the collector kept it, says more.
	m.roles = nil
	files := m.Files
	m.Files = func(name string) []byte {
		if strings.HasSuffix(name, "/patronictl-list.log") {
			return []byte("+ Cluster: k3d-pg-ha (7689) ---+-------------+--------------+-----------+----+-----------+\n" +
				"| Member                  | Host        | Role         | State     | TL | Lag in MB |\n" +
				"+-------------------------+-------------+--------------+-----------+----+-----------+\n" +
				"| k3d-pg-instance1-nj5s-0 | 10.0.0.1    | Replica      | streaming |  3 |        12 |\n" +
				"| " + primary + " | 10.0.0.2    | Leader       | running   |  3 |           |\n+---+\n")
		}
		return files(name)
	}
	r = k8sRoleByPod(m)
	k8sWant(t, "leader", r[primary].Text, "Primary · running")
	if primary != "k3d-pg-instance1-nj5s-0" {
		k8sWant(t, "replica", r["k3d-pg-instance1-nj5s-0"].Text, "Replica · streaming, 12 MB behind")
	}
}

func TestK8sDBReadings(t *testing.T) {
	ask := func(fixture string, answer map[string]string) (*k8sMoment, map[string]k8sDBReading, []string) {
		m, _ := k8sFixture(t, fixture)
		calls := make(chan string, 50)
		got := k8sAskDatabases(context.Background(), m, func(_ context.Context, args ...string) (string, error) {
			calls <- strings.Join(args, " ")
			if a, ok := answer[args[3]]; ok {
				return a, nil
			}
			return "", errors.New("kubectl exec …: the script\nERROR 1045 (28000): Access denied")
		})
		close(calls)
		var list []string
		for c := range calls {
			list = append(list, c)
		}
		return m, got, list
	}
	m, got, calls := ask("pxc-drained", map[string]string{
		"kpxc-pxc-0": "wsrep_cluster_size\t2\nwsrep_cluster_status\tPrimary\nwsrep_local_state_comment\tSynced\n",
		"kpxc-pxc-1": "wsrep_cluster_size\t1\nwsrep_cluster_status\tnon-Primary\nwsrep_local_state_comment\tInitialized\n",
		"kpxc-haproxy-0": "# pxname,svname,act,bck,status,\ngalera-nodes,kpxc-pxc-0,1,0,DOWN,\ngalera-nodes,kpxc-pxc-2,0,1,DOWN,\ngalera-nodes,kpxc-pxc-1,0,1,UP,\n" +
			"galera-replica-nodes,kpxc-pxc-0,1,0,UP,\n"})
	by := func(name string) k8sDBReading { return got[k8sUID(m.find("Pod", "default", name))] }
	if len(calls) != 6 || by("kpxc-pxc-0").Facts["size"] != "2" || by("kpxc-pxc-1").Facts["state"] != "Not in the cluster (non-Primary)" || by("kpxc-haproxy-0").Facts["writer"] != "kpxc-pxc-1" {
		t.Errorf("%d calls: %+v", len(calls), got)
	}
	k8sWant(t, "error", by("kpxc-pxc-2").Err, "ERROR 1045 (28000): Access denied")
	// The command names where the password is, never what it is.
	for _, c := range calls {
		if strings.Contains(c, " -p\"") || strings.Contains(c, "--password") {
			t.Errorf("a password on a command line: %s", c)
		}
	}

	m, got, _ = ask("psmdb-ready", map[string]string{
		"kpsmdb-rs0-0": `{"p":true,"s":false,"a":false,"n":3,"w":1000000}`,
		"kpsmdb-rs0-1": `{"p":false,"s":true,"a":false,"n":3,"w":960000}`})
	m.DB = got
	for uid, d := range got {
		d.At = m.At
		got[uid] = d
	}
	r := k8sRoleByPod(m)
	k8sWant(t, "primary", r["kpsmdb-rs0-0"].Text, "Primary · cluster of 3")
	k8sWant(t, "secondary", r["kpsmdb-rs0-1"].Text, "Secondary · cluster of 3 · 40 s behind")

	if d, err := k8sReadPG("t|3|0\n"); err != nil || d.Role != "replica" || d.Facts["lag"] != "3 s behind" {
		t.Errorf("pg: %+v %v", d, err)
	}
	if d, err := k8sReadMySQL("group\tONLINE\tSECONDARY\t3\nreadonly\t1\n"); err != nil || d.Role != "replica" || d.Facts["size"] != "3" {
		t.Errorf("group: %+v %v", d, err)
	}
	if d, err := k8sReadMySQL("readonly\t1\nSeconds_Behind_Source:NULL\n"); err != nil || d.Facts["lag"] != "replication stopped" {
		t.Errorf("async: %+v %v", d, err)
	}
	// Somebody else's cluster is never asked.
	if (&App{}).k8sReadDB(context.Background(), k8sWatchTarget{ID: "kc:1"}, m) != nil {
		t.Error("a cluster by kubeconfig was asked")
	}
}
