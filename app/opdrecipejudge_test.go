package main

import (
	"strings"
	"testing"
)

// The log lines are the ones the operators write (their sources, and the lab's logs).

func opdT(id string, start int64, durMs float64, more func(p *opdPass)) *opdPass {
	p := &opdPass{ID: id, How: "traced", Controller: "pxc-controller", Object: "default/odpxc", Start: start, DurMs: durMs}
	if more != nil {
		more(p)
	}
	return p
}

func opdRun1(fn, name string, dur int64, err string, kv ...string) opdStepRun {
	r := opdStepRun{Func: fn, Name: name, DurUS: dur, Err: err}
	for i := 0; i+1 < len(kv); i += 2 {
		r.Values = append(r.Values, opdNamed{Name: kv[i], Value: kv[i+1]})
	}
	return r
}

func opdL(at int64, msg string, kv ...string) opdLogLine {
	l := opdLogLine{At: at, Level: "info", Msg: msg}
	for i := 0; i+1 < len(kv); i += 2 {
		l.KV = append(l.KV, opdNamed{Name: kv[i], Value: kv[i+1]})
	}
	return l
}

func TestOpdRecipeJudge(t *testing.T) {
	const r = "github.com/percona/percona-xtradb-cluster-operator/pkg/controller/pxc.(*ReconcilePerconaXtraDBCluster)."
	sts := opdCall{ID: "c1", Group: "api", Verb: "Update", Kind: "StatefulSet", Name: "odpxc-pxc", Diff: []opdDiffLine{{"-", "resourceVersion: \"1\""}, {"-", "percona.com/configuration-hash: aa"}, {"+", "percona.com/configuration-hash: bb"}}}
	del := opdCall{ID: "c2", Group: "api", Verb: "Delete", Kind: "Pod", Name: "odpxc-pxc-2"}
	for _, x := range []struct {
		name, id string
		passes   []*opdPass
		snap     *opdSnapshot
		log      []opdLogLine
		tone     string
		has      []string
	}{
		{"nothing yet", "restarted", nil, nil, nil, "quiet", []string{"No pass"}},
		{"a write, then a pod", "restarted", []*opdPass{opdT("a", 10, 400, func(p *opdPass) { p.Why.Text = "ConfigMap odpxc-pxc changed"; p.Calls = []opdCall{sts, del} })}, nil, nil,
			"warn", []string{"StatefulSet odpxc-pxc", "configuration-hash: aa → percona.com/configuration-hash: bb", "because ConfigMap odpxc-pxc changed", "deleted odpxc-pxc-2"}},
		{"nothing written", "restarted", []*opdPass{opdT("a", 10, 400, func(p *opdPass) { c := sts; c.Noop = true; p.Calls = []opdCall{c} })}, nil, nil, "ok", []string{"no StatefulSet"}},
		{"a password", "restarted", []*opdPass{opdT("a", 10, 400, func(p *opdPass) { p.Steps = []opdStepRun{opdRun1("x.killContainer", "Restart one container", 5, "")} })}, nil, nil, "warn", []string{"password or a setting"}},

		{"an error", "initializing", []*opdPass{opdT("a", 10, 400, func(p *opdPass) { p.Err = "reconcile users: connect: connection refused" })}, nil, nil, "danger", []string{"connection refused"}},
		{"the log says", "initializing", []*opdPass{opdT("a", 10, 400, nil)}, nil, []opdLogLine{opdL(11, "Not all MySQL pods are ready", "ready", "2")}, "warn", []string{"Not all MySQL pods are ready"}},
		{"a worker waits", "initializing", nil, &opdSnapshot{Groups: []opdGoGroup{{Purpose: "worker", Rows: []opdGo{{Name: "pxc worker", Purpose: "worker", Object: "default/odpxc", SinceMs: 90000, Wait: opdWait{Kind: "io", Text: "an answer from MySQL on odpxc-pxc-1"}}}}}}, nil,
			"warn", []string{"an answer from MySQL on odpxc-pxc-1"}},
		{"all quiet", "initializing", []*opdPass{opdT("a", 10, 400, nil), opdT("b", 20, 400, nil)}, nil, nil, "quiet", []string{"2 passes", "names nothing"}},

		{"a backup holds it", "smartupdate", []*opdPass{opdT("a", 10, 400, nil)}, nil, []opdLogLine{opdL(11, "statefulSet was changed, run smart update"), opdL(12, "can't start/continue 'SmartUpdate': backup is running")}, "warn", []string{"backup is running"}},
		{"it waits now", "smartupdate", []*opdPass{opdT("a", 10, -1, func(p *opdPass) {
			p.Steps = []opdStepRun{opdRun1(r+"smartUpdate", "Smart update", -1, ""), opdRun1(r+"waitPXCSynced", "Wait for the node to be synced", -1, "", "host", `"odpxc-pxc-2.odpxc-pxc.default"`)}
		})}, nil, nil, "warn", []string{"Wait for the node to be synced: odpxc-pxc-2"}},
		{"done after a wait", "smartupdate", []*opdPass{opdT("a", 10, 400, nil)}, nil, []opdLogLine{opdL(11, "can't start/continue 'SmartUpdate': waiting for all replicas are ready"), opdL(50, "smart update finished for statefulset")}, "ok", []string{"to its end"}},
		{"nothing to restart", "smartupdate", []*opdPass{opdT("a", 10, 400, func(p *opdPass) { p.Steps = []opdStepRun{opdRun1(r+"smartUpdate", "Smart update", 9, "")} })}, nil, nil, "quiet", []string{"found nothing to restart"}},

		{"password applied", "password", []*opdPass{opdT("a", 10, 400, func(p *opdPass) {
			p.Steps = []opdStepRun{opdRun1("users.(*Manager).UpdateUserPass", "Change the password", 9, "", "user.Name", "monitor")}
			p.Calls = []opdCall{{ID: "s", Group: "api", Verb: "Update", Kind: "Secret", Name: "internal-odpxc"}}
		})}, nil, nil, "ok", []string{"own copy was brought up to date"}},
		{"password waits", "password", []*opdPass{opdT("a", 10, 400, nil)}, nil, []opdLogLine{opdL(12, "Waiting for smart update to finish")}, "warn", []string{"Waiting for smart update"}},
		{"another Secret", "password", []*opdPass{opdT("a", 10, 400, func(p *opdPass) { p.Steps = []opdStepRun{opdRun1(r+"reconcileUsers", "Users", 9, "")} })}, nil, nil, "warn", []string{"found no difference"}},

		{"lock", "backup", []*opdPass{opdT("a", 10, 400, nil)}, nil, []opdLogLine{opdL(12, "Another backup is holding the lock", "holder", "old-backup")}, "warn", []string{"holding the lock", "holder old-backup"}},
		{"job", "backup", []*opdPass{opdT("a", 10, 400, func(p *opdPass) {
			p.Calls = []opdCall{{ID: "j", Group: "api", Verb: "Create", Kind: "Job", Name: "xb-b1"}}
		})}, nil, nil, "ok", []string{"Job xb-b1"}},
		{"as far as", "backup", []*opdPass{opdT("a", 10, 400, func(p *opdPass) {
			p.Steps = []opdStepRun{opdRun1("v1.(*PerconaXtraDBCluster).CanBackup", "May it run now", 9, "")}
		})}, nil, nil, "warn", []string{`"May it run now"`}},

		{"a finalizer that fails", "deleting", []*opdPass{opdT("a", 10, 400, func(p *opdPass) {
			p.Steps = []opdStepRun{opdRun1(r+"deleteCerts", "Delete the certificates", 9, ""), opdRun1(r+"deleteStatefulSetPods", "Are the pods gone", 9, "waiting for pods to be deleted")}
		})}, nil, nil, "warn", []string{"Are the pods gone", "waiting for pods to be deleted"}},
		{"it failed, then it did not", "deleting", []*opdPass{opdT("a", 10, 400, func(p *opdPass) { p.Steps = []opdStepRun{opdRun1(r+"deletePXCPods", "Stop the pods in order", 9, "x")} }),
			opdT("b", 20, 400, func(p *opdPass) { p.Steps = []opdStepRun{opdRun1(r+"deletePXCPods", "Stop the pods in order", 9, "")} })}, nil, nil, "ok", []string{"ran"}},

		// PostgreSQL, as recorded on version 3.1.1 of its operator.
		{"PostgreSQL restarts in its pods", "restarted", []*opdPass{
			opdT("a", 10, 636, func(p *opdPass) {
				p.Calls = []opdCall{{ID: "u", Group: "api", Verb: "Update", Kind: "PostgresCluster", Name: "odpg", Before: "x", Diff: []opdDiffLine{{"+", "max_connections: 151"}}}}
			}),
			opdT("b", 20, 6329, func(p *opdPass) {
				p.Steps = []opdStepRun{opdRun1("patroni.Executor.RestartPendingMembers", "Restart PostgreSQL for a setting", 9, "", "role", `"replica"`)}
			}),
			opdT("c", 30, 3639, func(p *opdPass) {
				p.Steps = []opdStepRun{opdRun1("patroni.Executor.RestartPendingMembers", "Restart PostgreSQL for a setting", 9, "", "role", `"primary"`)}
			})}, nil, nil,
			"warn", []string{"inside the pods (replica, then primary)", "pods themselves stayed"}},
		{"PostgreSQL users written", "password", []*opdPass{opdT("a", 10, 400, func(p *opdPass) {
			p.Steps = []opdStepRun{opdRun1("postgres.WriteUsersInPostgreSQL", "Write the users", 9, "")}
			p.Calls = []opdCall{{ID: "e", Group: "exec", Verb: "Run", Name: "odpg-instance1-mzhc-0", Text: "bash -ceu -- databases=$(psql \"$@\")"}, {ID: "s", Group: "api", Verb: "Patch", Kind: "Secret", Name: "odpg-pguser-odpg", Before: "x", Diff: []opdDiffLine{{"+", "verifier: '***'"}}}}
		})}, nil, nil, "ok", []string{"with psql", "verifier"}},
		{"PostgreSQL users worked out only", "password", []*opdPass{opdT("a", 10, 400, func(p *opdPass) {
			p.Steps = []opdStepRun{opdRun1("postgres.WriteUsersInPostgreSQL", "Write the users", 9, "")}
		})}, nil, nil, "warn", []string{"wrote nothing in PostgreSQL"}},
		{"an applied Job, and its end", "backup", []*opdPass{opdT("a", 10, 400, func(p *opdPass) {
			p.Calls = []opdCall{{ID: "j", Group: "api", Verb: "Patch", Kind: "Job", Name: "odpg-backup-szs6", Sent: "kind: Job"}}
		})}, nil, []opdLogLine{opdL(11, "Waiting for crunchy reconciler to finish"), opdL(50, "Backup succeeded")}, "ok", []string{"Job odpg-backup-szs6", "Backup succeeded"}},
		{"a new StatefulSet", "scale", []*opdPass{opdT("a", 10, 40, func(p *opdPass) {
			p.Calls = []opdCall{{ID: "u", Group: "api", Verb: "Update", Kind: "PostgresCluster", Name: "odpg", Before: "x", Diff: []opdDiffLine{{"-", "replicas: 3"}, {"+", "replicas: 4"}}},
				{ID: "n", Group: "api", Verb: "Patch", Kind: "StatefulSet", Name: "odpg-instance1-b5mx", Before: "x", Sent: "x", Noop: true}, {ID: "w", Group: "api", Verb: "Patch", Kind: "StatefulSet", Name: "odpg-instance1-m8gp", Sent: "x"}}
		})}, nil, nil, "ok", []string{"Created StatefulSet odpg-instance1-m8gp"}},

		{"nobody deletes it", "deleting", []*opdPass{opdT("a", 10, 400, func(p *opdPass) {
			p.Steps = []opdStepRun{opdRun1("postgrescluster.(*Reconciler).handleDelete", "Stop the instances", 9, "")}
		})}, nil, nil, "quiet", []string{"is not being deleted"}},
		{"only its status", "fight", []*opdPass{opdT("a", 1, 9, func(p *opdPass) { p.Class, p.Did, p.Fold = "changes", "Updated the status of PerconaPGCluster odpg", 5 })}, nil, nil, "ok", []string{"No object"}},
		{"a fight", "fight", []*opdPass{opdT("a", 1, 9, func(p *opdPass) { p.Calls = []opdCall{sts} }), opdT("b", 2, 9, func(p *opdPass) { p.Calls = []opdCall{sts} }), opdT("c", 3, 9, func(p *opdPass) { p.Calls = []opdCall{sts} })}, nil, nil,
			"warn", []string{"same change to StatefulSet odpxc-pxc"}},
		{"seen by Watch", "fight", []*opdPass{opdT("a", 1, 9, func(p *opdPass) { p.Class, p.Did, p.Fold = "changes", "Updated Service odpxc-haproxy", 5 })}, nil, nil, "warn", []string{"Updated Service odpxc-haproxy"}},
		{"no fight", "fight", []*opdPass{opdT("a", 1, 9, nil)}, nil, nil, "ok", []string{"No object"}},

		{"refused", "scale", []*opdPass{opdT("a", 10, 40, func(p *opdPass) {
			p.Err = "wrong PXC options: PXC size must be an odd number. Set spec.unsafeFlags.pxcSize to true to disable this check"
		})}, nil, nil, "danger", []string{"refuses the size", "odd number"}},
		{"written", "scale", []*opdPass{opdT("a", 10, 40, func(p *opdPass) {
			p.Steps = []opdStepRun{opdRun1(r+"deploy", "Deploy", 9, "", "cr.Spec.PXC.Size", "5")}
			p.Calls = []opdCall{{ID: "w", Group: "api", Verb: "Update", Kind: "StatefulSet", Name: "odpxc-pxc", Diff: []opdDiffLine{{"-", "  replicas: 3"}, {"+", "  replicas: 5"}}}}
		})}, nil, nil, "ok", []string{"replicas: 3 → replicas: 5"}},
		{"taken, not written", "scale", []*opdPass{opdT("a", 10, 40, func(p *opdPass) {
			p.Steps = []opdStepRun{opdRun1(r+"deploy", "Deploy", 9, "", "cr.Spec.PXC.Size", "3")}
		})}, nil, nil, "warn", []string{"took the size 3"}},
	} {
		v := opdRecipeJudge(opdRecipe{ID: x.id}, x.passes, x.snap, x.log)
		if v.Tone != x.tone {
			t.Errorf("%s: tone %s, want %s: %s", x.name, v.Tone, x.tone, v.Says)
		}
		for _, h := range x.has {
			if !strings.Contains(v.Says, h) {
				all := v.Says
				for _, r := range v.Rows {
					all += "\n  " + r.Text
				}
				t.Errorf("%s: %q is missing in: %s", x.name, h, all)
			}
		}
		if v.Rows == nil {
			t.Errorf("%s: rows is null in JSON", x.name)
		}
	}
	// A password in an error does not come out.
	v := opdRecipeJudge(opdRecipe{ID: "password"}, []*opdPass{opdT("a", 1, 9, func(p *opdPass) { p.Err = "ALTER USER 'monitor'@'%' IDENTIFIED BY 'hunter2hunter2'" })}, nil, nil)
	if strings.Contains(string(mustJSON(v)), "hunter2") {
		t.Errorf("%+v", v)
	}
}

func TestOpdStillThere(t *testing.T) {
	obj := func(fin ...any) map[string]any {
		return map[string]any{"kind": "PerconaPGCluster", "metadata": map[string]any{"name": "oddel", "deletionTimestamp": "x", "finalizers": fin}}
	}
	for _, x := range []struct {
		o   map[string]any
		has []string
	}{
		{obj("od-test.example/hold"), []string{"oddel is still there.", "od-test.example/hold is not the operator's"}},
		{obj("percona.com/delete-backups", "internal.percona.com/stop-watchers"), []string{"held by percona.com/delete-backups, internal.percona.com/stop-watchers"}},
		{obj(), []string{"no finalizer left"}},
	} {
		v := opdVerdict{Tone: "ok", Says: "A finalizer was taken off."}
		opdStillThere(&v, []map[string]any{x.o})
		for _, h := range x.has {
			if v.Tone != "warn" || !strings.Contains(v.Says, h) {
				t.Errorf("%q is missing in %s: %s", h, v.Tone, v.Says)
			}
		}
	}
}

func TestOpdNotReady(t *testing.T) {
	f := &opdDoFacts{Name: "odpg", CR: map[string]any{"status": map[string]any{"state": "initializing"}}, Pods: []opdDoPod{{Name: "odpg-0", Ready: true}, {Name: "odpg-1"}}}
	v := opdVerdict{Tone: "quiet", Says: "3 passes ended without an error."}
	if opdNotReady(&v, f); v.Tone != "warn" || !strings.HasPrefix(v.Says, "Not ready now: odpg-1. ") || len(v.Rows) != 1 {
		t.Errorf("%+v", v)
	}
	f.Pods[1].Ready, f.CR["status"] = true, map[string]any{"state": "ready"}
	v = opdVerdict{Tone: "warn", Says: "The operator says what it waits for: x"}
	if opdNotReady(&v, f); v.Tone != "ok" || !strings.Contains(v.Says, `its state is "ready"`) || strings.Contains(v.Says, "waits") {
		t.Errorf("%+v", v)
	}
}

func TestOpdFoughtBy(t *testing.T) {
	v := opdVerdict{Tone: "warn", Says: "The operator makes the same change to Deployment odpg-pgbouncer in pass after pass."}
	e := func(by, name string, spec bool) k8sEntry {
		return k8sEntry{Op: jMod, Kind: "Deployment", Name: name, By: by, Spec: spec}
	}
	opdFoughtBy(&v, []k8sEntry{e("od-gitops", "odpg-pgbouncer", true), e("od-gitops", "odpg-pgbouncer", true), e("postgrescluster-controller", "odpg-pgbouncer", true), e("kube-controller-manager", "odpg-pgbouncer", false), e("somebody", "odpg", true)},
		map[string]string{"postgrescluster-controller": "pg"})
	if !strings.HasSuffix(v.Says, "It was also written by od-gitops.") || len(v.Rows) != 1 || v.Rows[0].Text != "od-gitops wrote it 2 times" || k8sMaskText(v.Says) != v.Says {
		t.Errorf("%+v", v)
	}
}
