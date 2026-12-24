package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func opsBkAt(t *testing.T, s string) time.Time {
	t.Helper()
	x, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func TestOpsBackupCron(t *testing.T) {
	manila, _ := time.LoadLocation("Asia/Manila")
	berlin, _ := time.LoadLocation("Europe/Berlin")
	for _, x := range []struct {
		expr     string
		loc      *time.Location
		sec      bool
		from, to string
		want     string // the times, day-hour:minute, in UTC
		say      string
	}{
		{"0 0 * * *", nil, false, "2026-12-20T00:00:00Z", "2026-12-23T00:00:00Z", "21-00:00 22-00:00 23-00:00", "every day at 00:00"},
		{"*/20 1-2 * * *", nil, false, "2026-12-20T00:00:00Z", "2026-12-20T23:00:00Z", "20-01:00 20-01:20 20-01:40 20-02:00 20-02:20 20-02:40", ""},
		{"30 6,18 * * mon-fri", nil, false, "2026-12-18T12:00:00Z", "2026-12-21T12:00:00Z", "18-18:30 21-06:30", "every Monday, Tuesday, Wednesday, Thursday and Friday at 06:30 and 18:30"},
		{"0 0 13 * FRI", nil, false, "2026-02-01T00:00:00Z", "2026-02-21T00:00:00Z", "06-00:00 13-00:00 20-00:00", ""}, // either day is enough
		{"0 0 */2 * 1", nil, false, "2026-12-01T00:00:00Z", "2026-12-08T00:00:00Z", "03-00:00 05-00:00 07-00:00", ""},  // a stepped star is a day that was given
		{"0 0 */2 * 1", nil, true, "2026-12-01T00:00:00Z", "2026-12-01T02:00:00Z", "", ""},
		{"@daily", manila, false, "2026-12-20T00:00:00Z", "2026-12-21T23:00:00Z", "20-16:00 21-16:00", "every day at 00:00"},
		{"CRON_TZ=Asia/Manila 0 6 * * *", nil, false, "2026-12-20T00:00:00Z", "2026-12-21T00:00:00Z", "20-22:00", "every day at 06:00"},
		{"30 2 * * *", berlin, false, "2026-03-28T00:00:00Z", "2026-03-30T12:00:00Z", "28-01:30 30-00:30", "every day at 02:30"}, // 29 March has no 02:30
		{"0 0 0 * * *", nil, true, "2026-12-20T00:00:00Z", "2026-12-21T12:00:00Z", "21-00:00", "every day at 00:00"},
		{"0 0 * * *", nil, true, "2026-12-20T00:00:00Z", "2026-12-20T02:30:00Z", "20-01:00 20-02:00", "every hour at minute 0"}, // the trap: five fields, read with seconds
		{"15 10 1 jan ?", nil, false, "2026-01-01T00:00:00Z", "2027-01-01T00:00:00Z", "01-10:15", ""},
		{"0 0 30 2 *", nil, false, "2026-01-01T00:00:00Z", "2027-01-01T00:00:00Z", "", ""},
		{"*/5 * * * *", nil, false, "2026-12-20T00:00:00Z", "2026-12-20T00:11:00Z", "20-00:05 20-00:10", "every 5 minutes"},
	} {
		c, err := opsParseCron(x.expr, x.loc, x.sec)
		if err != nil {
			t.Errorf("%s: %v", x.expr, err)
			continue
		}
		l, _ := c.between(opsBkAt(t, x.from), opsBkAt(t, x.to), 100)
		if x.expr == "0 0 */2 * 1" && x.sec {
			l = nil // second 0, minute 0, every second hour, on the first: only that it reads
		}
		var got []string
		for _, ms := range l {
			got = append(got, time.UnixMilli(ms).UTC().Format("02-15:04"))
		}
		if strings.Join(got, " ") != x.want {
			t.Errorf("%s: %v, want %s", x.expr, got, x.want)
		}
		if x.say != "" && c.say() != x.say {
			t.Errorf("%s says %q, want %q", x.expr, c.say(), x.say)
		}
		if len(l) > 0 && c.next(time.UnixMilli(l[0]-1)) != l[0] {
			t.Errorf("%s: next is not the first of them", x.expr)
		}
	}
	for expr, why := range map[string]string{"0 0 * * 7": "Sunday is 0", "0 0 * *": "4 fields", "60 * * * *": "60 is not a minute", "0 5-2 * * *": "backwards", "": "empty",
		"@sometimes": "not a schedule", "*/0 * * * *": "step", "0 0 * foo *": "not a month", "CRON_TZ=Mars/Base 0 0 * * *": "time zone"} {
		if _, err := opsParseCron(expr, nil, false); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%q: %v, want %q", expr, err, why)
		}
	}
	c, _ := opsParseCron("0 0 30 2 *", nil, false)
	if c.next(opsBkAt(t, "2026-01-01T00:00:00Z")) != 0 {
		t.Error("30 February came")
	}
	c, _ = opsParseCron("* * * * *", nil, false)
	if l, cut := c.between(opsBkAt(t, "2026-01-01T00:00:00Z"), opsBkAt(t, "2026-12-01T00:00:00Z"), 5000); len(l) != 5000 || !cut || l[4999] != opsBkAt(t, "2026-12-01T00:00:00Z").UnixMilli() {
		t.Errorf("%d times, cut %v", len(l), cut)
	}
}

func TestOpsBackupMatch(t *testing.T) {
	const day = int64(86400000)
	due := []int64{1 * day, 2 * day, 3 * day, 4 * day, 5 * day}
	run := func(id string, at int64, st string) opsSlotRun { return opsSlotRun{id: id, at: at + 1000, state: st} }
	states := func(l []opsSlot) string {
		var s []string
		for _, x := range l {
			s = append(s, x.State)
		}
		return strings.Join(s, " ")
	}
	now := 5*day + day/2
	for _, x := range []struct {
		what string
		runs []opsSlotRun
		r    opsSlotRule
		want string
	}{
		{"one in the middle is missed", []opsSlotRun{run("a", day, "succeeded"), run("b", 2*day, "succeeded"), run("d", 4*day, "failed"), run("e", 5*day, "running")}, opsSlotRule{now: now, sure: true}, "succeeded succeeded missed failed running"},
		{"older than what is kept is not known", []opsSlotRun{run("d", 4*day, "succeeded"), run("e", 5*day, "succeeded")}, opsSlotRule{now: now, sure: true, keep: 2}, "unknown unknown unknown succeeded succeeded"},
		{"a failed one is kept longer, and proves nothing about its neighbours", []opsSlotRun{run("a", day, "failed"), run("d", 4*day, "succeeded"), run("e", 5*day, "succeeded")}, opsSlotRule{now: now, sure: true, keep: 2}, "failed unknown unknown succeeded succeeded"},
		{"fewer than are kept: nothing was removed", []opsSlotRun{run("d", 4*day, "succeeded"), run("e", 5*day, "succeeded")}, opsSlotRule{now: now, sure: true, keep: 5}, "missed missed missed succeeded succeeded"},
		{"a changed resource: the schedule may be younger", []opsSlotRun{run("c", 3*day, "succeeded"), run("e", 5*day, "succeeded")}, opsSlotRule{now: now}, "unknown unknown succeeded missed succeeded"},
		{"none at all, and never changed", nil, opsSlotRule{now: now, sure: true}, "missed missed missed missed missed"},
		{"none at all, and changed", nil, opsSlotRule{now: now}, "unknown unknown unknown unknown unknown"},
		{"changed, and known since when", nil, opsSlotRule{now: now, since: 3*day + 5}, "unknown unknown unknown missed missed"},
		{"Jobs are cut", []opsSlotRun{run("d", 4*day, "succeeded")}, opsSlotRule{now: now, sure: true, jobsOnly: true, lastDue: 5 * day, lastOK: 5*day + 9}, "unknown unknown unknown succeeded succeeded"},
		{"due a moment ago", []opsSlotRun{run("d", 4*day, "succeeded")}, opsSlotRule{now: 5*day + 1000, sure: true, keep: 1}, "unknown unknown unknown succeeded unknown"},
		{"the list is not there", nil, opsSlotRule{now: now, sure: true, noList: "x"}, "unknown unknown unknown unknown unknown"},
		{"suspended since who knows", []opsSlotRun{run("c", 3*day, "succeeded")}, opsSlotRule{now: now, sure: true, suspended: "It is suspended"}, "missed missed succeeded unknown unknown"},
	} {
		if got := states(opsMatchSlots(due, x.runs, x.r)); got != x.want {
			t.Errorf("%s: %s, want %s", x.what, got, x.want)
		}
	}
	l := opsMatchSlots(due, []opsSlotRun{run("x", day/2, "succeeded"), {id: "y", at: 3*day + 5*3600000, state: "succeeded"}}, opsSlotRule{now: now, sure: true, operatorOff: [][2]int64{{4*day - 5, 4*day + 5}}})
	if !l[0].Extra || !strings.Contains(l[3].Why, "5 hours after") || !strings.Contains(l[4].Why, "the operator was not running") || strings.Contains(l[5].Why, "operator") {
		t.Errorf("%+v", l)
	}
}

func opsShowBackups(t *testing.T, v *opsBackupView) {
	t.Helper()
	t.Logf("LEAD [%s] %s", v.Tone, v.Lead)
	for _, n := range v.Newest {
		t.Logf("  NEWEST %s [%s, %s] %s | why: %s | cite %+v", n.Cluster, n.Tone, n.Trust, n.Text, n.Why, n.Cite)
	}
	for _, p := range v.PITR {
		t.Logf("  PITR %v %s [%s %s] %s | %s", p.Enabled, p.Of, p.Tone, p.Trust, p.Text, p.Working)
		for _, g := range p.Gaps {
			t.Logf("     GAP %s .. %s %s [%s]", opsBkSayOr(g.From, "?"), opsBkSayOr(g.To, "open"), g.Text, g.Trust)
		}
	}
	for _, s := range v.Schedules {
		t.Logf("  SCHED %s %q (%s, %s: %s) storage=%s keep=%q [%s] %s | from %s: %s | next %s", s.Name, s.Expr, s.Words, s.Zone, s.ZoneHow, s.Storage, s.Keep, s.Tone, s.Lead, opsBkSayOr(s.From, "-"), s.FromWhy, opsBkSayOr(s.Next, "-"))
		for i, x := range s.slots {
			if i < 3 || i > len(s.slots)-3 {
				t.Logf("     %s %s %s %s", opsBkSay(x.At), x.State, x.Run, x.Why)
			}
		}
	}
	for i, r := range v.Runs {
		if i > 25 {
			break
		}
		t.Logf("  RUN %s %s [%s/%s] %s..%s sched=%q storage=%s from=%q to=%q type=%s | %s | %s %s %s %s", r.Obj.Kind, r.Obj.Name, r.State, r.Said, opsBkSayOr(r.Start, "-"), opsBkSayOr(r.End, "-"), r.Schedule, r.Storage, r.From, r.To, r.Type, r.Reason, r.Secret, r.SecretHow, r.SecretWhy, r.StorageBad)
	}
	for _, s := range v.Storages {
		t.Logf("  STORE %s %s %q defined=%v used=%v secret=%s %s (%s) ok=%d failed=%d [%s]", s.Name, s.Type, s.Place, s.Defined, s.UsedBy, s.Secret, s.SecretState, s.SecretWhy, s.OK, s.Failed, s.Tone)
	}
}

// What every capture must keep: no null, every claim with a place that exists.
func opsCheckBackups(t *testing.T, name string, c *opsCase) *opsBackupView {
	t.Helper()
	t0 := time.Now()
	v := c.Backups()
	if d := time.Since(t0); d > 20*time.Second {
		t.Errorf("%s took %s", name, d)
	}
	js, _ := json.Marshal(v)
	if strings.Contains(string(js), ":null,") || strings.Contains(string(js), ":null}") {
		t.Errorf("%s: null in the answer: %s", name, js[:min(len(js), 3000)])
	}
	ids := map[string]bool{}
	for _, r := range v.Runs {
		if ids[r.ID] {
			t.Errorf("%s: %s twice", name, r.ID)
		}
		ids[r.ID] = true
		for _, ct := range r.Cites {
			if ct.File == "" || ct.Line == 0 && !strings.Contains(ct.Claim, "certificate") {
				t.Errorf("%s: %s cites nothing: %+v", name, r.ID, ct)
			}
		}
	}
	for _, s := range v.Schedules {
		for _, x := range s.slots {
			if x.Run != "" && !ids[x.Run] {
				t.Errorf("%s: a slot of %s names %q", name, s.Name, x.Run)
			}
		}
	}
	if dir := os.Getenv("OPS_BACKUP_JSON"); dir != "" { // web/smoke/ops-backup-data.json is made from these
		os.WriteFile(dir+"/"+strings.ReplaceAll(name, " ", "-")+".json", js, 0o644)
	}
	if os.Getenv("OPS_SHOW") != "" {
		t.Logf("################ %s at %s, clusters %d, in %s", name, c.At, len(c.Clusters()), time.Since(t0))
		opsShowBackups(t, v)
	}
	return v
}

func TestOpsBackupFixtures(t *testing.T) {
	for _, name := range opsFixtures {
		c := opsFixture(t, name)
		v := opsCheckBackups(t, name, c)
		all, _ := json.Marshal(v)
		want := func(l ...string) {
			t.Helper()
			for _, w := range l {
				if !strings.Contains(string(all), w) {
					t.Errorf("%s does not say %q", name, w)
				}
			}
		}
		switch name {
		case "cluster-dump-pxc.tar.gz":
			want("the first backup is still running", "they need a finished backup to start from", "Container pitr of k3d-00-pitr-869657868b-rlmr7 started with it")
			if n := v.Newest[0]; n.At != 0 || n.PITR != 0 {
				t.Errorf("a running backup restores nothing: %+v", n)
			}
		case "cluster-dump-psmdb.tar.gz":
			want("the backup agent asks for a new backup before it goes on", "No schedule takes backups")
			if n := v.Newest[0]; n.At != opsBkAt(t, "2026-09-21T23:00:22Z").UnixMilli() || n.Trust != opsRecorded || n.Backup != "backup2" || n.Tone != "warn" || n.Cite.Path != "status.latestRestorableTime" {
				t.Errorf("%+v", n)
			}
			if g := v.PITR[0].Gaps; len(g) != 2 || g[0].To != opsBkAt(t, "2026-09-21T22:56:14Z").UnixMilli() || g[1].To != 0 || g[1].Trust != opsRecorded || g[1].From != opsBkAt(t, "2026-09-21T23:00:10Z").UnixMilli() {
				t.Errorf("%+v", g)
			}
			var r []string
			for _, x := range v.Runs {
				if x.Restore {
					r = append(r, x.Obj.Name+" from "+x.From+" to "+x.To+" "+x.State)
				}
			}
			if s := strings.Join(r, ", "); s != "restore3 from backup1 to  succeeded, restore2 from backup2 to 2026-09-21 22:56:50 UTC succeeded, restore1 from backup1 to  succeeded" {
				t.Error(s)
			}
		case "cluster-dump-pg.tar.gz":
			if n := v.Newest[0]; n.At != opsBkAt(t, "2026-09-21T18:59:00.618Z").UnixMilli() || n.Trust != opsRecorded {
				t.Errorf("%+v", n)
			}
			want("20260921-182501F", "the end of the backup", "It has not been due yet", "every Saturday at 00:00")
		}
	}
}

func opsBkLab(t *testing.T, name string) *opsCase {
	t.Helper()
	data, err := os.ReadFile(opsLabPath(name + ".tar.gz"))
	if err != nil {
		t.Skip("the lab's captures are not here")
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

func TestOpsBackupLab(t *testing.T) {
	l, err := os.ReadDir(opsLabPath(""))
	if err != nil {
		t.Skip("the lab's captures are not here")
	}
	for _, e := range l {
		name, ok := strings.CutSuffix(e.Name(), ".tar.gz")
		if !ok {
			continue
		}
		v := opsCheckBackups(t, name, opsBkLab(t, name))
		for _, r := range v.Runs {
			if strings.HasSuffix(name, "-healthy") && (r.State == opsRunFailed || r.State == opsRunMissed) {
				t.Errorf("%s: a healthy cluster with %+v", name, r)
			}
		}
		if name == "ospxc-broken1" {
			s := v.Schedules[0]
			if s.Name != "every-3-min" || s.Tone != "bad" || !strings.Contains(s.Lead, "has not taken this schedule up") || s.Counts.Missed != 0 {
				t.Errorf("%+v", s)
			}
			r := v.Runs[0]
			if r.SecretHow != "absent" || r.StorageBad != "" || !strings.Contains(r.Reason, "does not exist: ospxc-backup-s3") || !strings.Contains(r.Reason, "until the cluster is ready") || r.Start != opsBkAt(t, "2026-12-23T14:40:35Z").UnixMilli()+58 {
				t.Errorf("%+v", r)
			}
		}
		if name == "ospxc-fixed" { // the schedule was taken up at 14:59:19, after the repair; its first run is under way
			s := v.Schedules[0]
			if opsBkStates(s) != "23 running" || s.FromWhy != "the operator took the schedule up then" || s.slots[0].At != opsBkAt(t, "2026-12-23T15:00:00Z").UnixMilli() {
				t.Errorf("%+v", s)
			}
			for _, r := range v.Runs {
				if r.Obj.Name == "before-upgrade" && (r.SecretHow != "present" || !strings.Contains(r.Reason, "A host's name could not be resolved: ")) {
					t.Errorf("%+v", r)
				}
			}
		}
		if name == "oscnpg-broken1" {
			r := v.Runs[0]
			if r.State != opsRunFailed || r.Reason != "A Secret it needs does not exist: cnpg-s3" || r.SecretHow != "absent" || r.Start != opsBkAt(t, "2026-12-23T15:23:27Z").UnixMilli() || v.Newest[0].Tone != "bad" || !strings.HasPrefix(v.PITR[0].Working, "Not certain") {
				t.Errorf("%+v %+v %+v", r, v.Newest[0], v.PITR[0])
			}
		}
		if name == "ospgo-broken1" && (len(v.Runs) != 1 || v.Runs[0].State != opsRunOK || v.Newest[0].At < opsBkAt(t, "2026-12-23T15:30:27Z").UnixMilli()) {
			t.Errorf("%+v %+v", v.Runs, v.Newest[0])
		}
		if name == "ospxc-crash" { // its schedule was taken out of the resource: the runs keep its name
			for _, r := range v.Runs {
				if strings.HasPrefix(r.Obj.Name, "cron-") && (r.Schedule != "every-3-min" || !r.Removed) || r.Said == "Suspended" && !strings.HasPrefix(r.Reason, "The operator holds it back") {
					t.Errorf("%+v", r)
				}
			}
		}
		if name == "ospxc-state4" && (v.Newest[0].At == 0 || v.Schedules[0].Counts.OK < 2) {
			t.Errorf("%+v %+v", v.Newest[0], v.Schedules[0].Counts)
		}
		if name == "ospg-healthy" && (v.Newest[0].Tone != "good" || v.Newest[0].Trust != opsInferred) {
			t.Errorf("%+v", v.Newest[0])
		}
	}
}

// opsBkMade opens a capture written by hand: "<ns>/<file>" → its text. For what no real one shows yet.
func opsBkMade(t *testing.T, at string, files map[string]string) *opsCase {
	t.Helper()
	f := opFiles{}
	for k, v := range files {
		if strings.HasSuffix(k, ".yaml") {
			var b strings.Builder
			b.WriteString("apiVersion: v1\nitems:\n")
			for _, doc := range strings.Split(strings.TrimSpace(v), "\n---\n") {
				for i, l := range strings.Split(doc, "\n") {
					b.WriteString(map[bool]string{true: "- ", false: "  "}[i == 0] + l + "\n")
				}
			}
			v = b.String() + "kind: List\n"
		}
		f[k] = []byte(v)
	}
	c, err := opsOpen("dump:1", f, at)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func opsBkStates(s opsBackupSchedule) string {
	var l []string
	for _, x := range s.slots {
		l = append(l, time.UnixMilli(x.At).UTC().Format("02")+" "+x.State)
	}
	return strings.Join(l, ", ")
}

func TestOpsBackupPXCSchedule(t *testing.T) {
	bk := func(day int, state, more string) string {
		return fmt.Sprintf(`apiVersion: pxc.percona.com/v1
kind: PerconaXtraDBClusterBackup
metadata:
  creationTimestamp: "2026-12-%02dT00:00:12Z"
  labels: {percona.com/backup-ancestor: daily, percona.com/backup-type: cron}
  name: cron-c1-minio-202612%02d000012-1a2b3
  namespace: db
spec: {pxcCluster: c1, storageName: minio}
status: {state: %s%s}`, day, day, state, more)
	}
	ok := func(day int) string {
		return bk(day, "Succeeded", fmt.Sprintf(`, completed: "2026-12-%02dT00:05:00Z", latestRestorableTime: "2026-12-%02dT09:00:00Z"`, day, day))
	}
	files := map[string]string{
		"db/perconaxtradbclusters.pxc.percona.com.yaml": `apiVersion: pxc.percona.com/v1
kind: PerconaXtraDBCluster
metadata: {name: c1, namespace: db, creationTimestamp: "2026-12-10T10:00:00Z", generation: 1}
spec:
  backup:
    pitr: {enabled: true, storageName: gone}
    schedule:
    - {name: daily, schedule: "0 0 * * *", storageName: minio, retention: {type: count, count: 3}}
    - {name: sunday, schedule: "0 3 * * 7", storageName: minio, keep: 3}
    storages:
      minio: {type: s3, s3: {bucket: b, credentialsSecret: s3-keys, endpointUrl: "https://minio:9000"}}
status: {state: ready}`,
		"db/perconaxtradbclusterbackups.pxc.percona.com.yaml": strings.Join([]string{ok(15), ok(17), ok(18), bk(12, "Failed", ""), bk(20, "Failed", `, error: "job has reached the specified backoff limit"`)}, "\n---\n"),
		"db/jobs.yaml": `apiVersion: batch/v1
kind: Job
metadata:
  creationTimestamp: "2026-12-20T00:00:13Z"
  name: xb-cron-20
  namespace: db
  ownerReferences: [{kind: PerconaXtraDBClusterBackup, name: cron-c1-minio-20261220000012-1a2b3, controller: true}]
status: {conditions: [{type: Failed, status: "True", reason: BackoffLimitExceeded, message: "Job has reached the specified backoff limit", lastTransitionTime: "2026-12-20T00:09:00Z"}]}`,
		"db/pods.yaml": `apiVersion: v1
kind: Pod
metadata:
  creationTimestamp: "2026-12-20T00:00:13Z"
  name: xb-cron-20-abcde
  namespace: db
  ownerReferences: [{kind: Job, name: xb-cron-20, controller: true}]
spec: {containers: [{name: xtrabackup}]}
status: {phase: Failed}`,
		"db/xb-cron-20-abcde/xtrabackup.log": "+ xbcloud put --password=hunter2\n2026-12-20 00:00:40 INFO: starting\n261220 00:08:59 xbcloud: error: S3 error: AccessDenied password=hunter2\n261220 00:08:59 xbcloud: upload failed\n",
	}
	c := opsBkMade(t, "2026-12-21T12:00:00Z", files)
	v := opsCheckBackups(t, "made pxc", c)
	s := v.Schedules[0]
	// 11 and 12: 12 failed and stays; three successes are kept, so before the 15th nothing is known. 16 and 19 are missed.
	if got := opsBkStates(s); got != "11 unknown, 12 failed, 13 unknown, 14 unknown, 15 succeeded, 16 missed, 17 succeeded, 18 succeeded, 19 missed, 20 failed, 21 missed" {
		t.Error(got)
	}
	if s.Tone != "bad" || s.Counts != (opsCounts{Due: 11, OK: 3, Failed: 2, Missed: 3, Unknown: 3}) || len(s.Days) != 12 || s.Days[0].State != "none" || s.Days[2].State != opsRunFailed || s.Next != opsBkAt(t, "2026-12-22T00:00:00Z").UnixMilli() {
		t.Errorf("%+v", s)
	}
	if s = v.Schedules[1]; !strings.Contains(s.Error, "Sunday is 0") || s.Tone != "bad" {
		t.Errorf("%+v", s)
	}
	n := v.Newest[0]
	if n.At != opsBkAt(t, "2026-12-18T09:00:00Z").UnixMilli() || n.Tone != "warn" || !strings.Contains(n.Why, "did not run") || !strings.Contains(n.Why, "3 days old") {
		t.Errorf("%+v", n)
	}
	var r opsBackupRun
	for _, x := range v.Runs {
		if strings.HasPrefix(x.Obj.Name, "cron-c1-minio-20261220") {
			r = x
		}
	}
	if !strings.HasPrefix(r.Reason, "The storage refused access: xbcloud: error: S3 error: AccessDenied") || strings.Contains(r.Reason, "hunter2") || r.Schedule != "daily" || r.Due != opsBkAt(t, "2026-12-20T00:00:00Z").UnixMilli() || r.End != opsBkAt(t, "2026-12-20T00:09:00Z").UnixMilli() {
		t.Errorf("%+v", r)
	}
	for _, x := range v.Storages {
		if x.Name == "gone" && (x.Defined || x.Tone != "bad") || x.Name == "minio" && (x.OK != 3 || x.Failed != 2 || x.Tone != "bad") {
			t.Errorf("%+v", x)
		}
	}
	js, _ := json.Marshal(v)
	if strings.Contains(string(js), "hunter2") {
		t.Error("a password leaves")
	}
}

func TestOpsBackupCNPG(t *testing.T) {
	bk := func(day int, phase, more string) string {
		return fmt.Sprintf(`apiVersion: postgresql.cnpg.io/v1
kind: Backup
metadata: {name: nightly-202612%02d000000, namespace: db, creationTimestamp: "2026-12-%02dT00:00:00Z", labels: {cnpg.io/scheduled-backup: nightly, cnpg.io/cluster: pg1}}
spec: {method: plugin, cluster: {name: pg1}, pluginConfiguration: {name: barman-cloud.cloudnative-pg.io}}
status: {phase: %s, startedAt: "2026-12-%02dT00:00:02Z"%s}`, day, day, phase, day, more)
	}
	c := opsBkMade(t, "2026-12-21T12:00:00Z", map[string]string{
		"db/clusters.postgresql.cnpg.io.yaml": `apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata: {name: pg1, namespace: db, creationTimestamp: "2026-12-18T10:00:00Z", generation: 1}
spec: {instances: 3, plugins: [{name: barman-cloud.cloudnative-pg.io, isWALArchiver: true, parameters: {barmanObjectName: store}}], bootstrap: {recovery: {source: old, recoveryTarget: {targetTime: "2026-12-18 08:00:00+00"}}}}
status:
  phase: Cluster in healthy state
  readyInstances: 3
  conditions: [{type: ContinuousArchiving, status: "False", message: "unexpected failure invoking barman-cloud-wal-archive: exit status 1", lastTransitionTime: "2026-12-21T03:00:00Z"}]`,
		"db/scheduledbackups.postgresql.cnpg.io.yaml": `apiVersion: postgresql.cnpg.io/v1
kind: ScheduledBackup
metadata: {name: nightly, namespace: db, creationTimestamp: "2026-12-18T10:05:00Z", generation: 1}
spec: {schedule: "0 0 0 * * *", method: plugin, cluster: {name: pg1}}
status: {lastScheduleTime: "2026-12-21T00:00:00Z", nextScheduleTime: "2026-12-22T00:00:00Z"}`,
		"db/objectstores.barmancloud.cnpg.io.yaml": `apiVersion: barmancloud.cnpg.io/v1
kind: ObjectStore
metadata: {name: store, namespace: db}
spec: {retentionPolicy: 30d, configuration: {destinationPath: "s3://pg/", endpointURL: "http://s3:8333", s3Credentials: {accessKeyId: {name: s3-keys, key: A}, secretAccessKey: {name: s3-keys, key: B}}}}
status: {serverRecoveryWindow: {pg1: {firstRecoverabilityPoint: "2026-12-19T00:01:00Z"}}}`,
		"db/backups.postgresql.cnpg.io.yaml": strings.Join([]string{bk(19, "completed", `, stoppedAt: "2026-12-19T00:01:00Z"`), bk(20, "completed", `, stoppedAt: "2026-12-20T00:01:00Z"`), bk(21, "failed", `, error: "rpc error: dial tcp: lookup s3 on 10.43.0.10:53: no such host"`)}, "\n---\n"),
		"db/pods.yaml": `apiVersion: v1
kind: Pod
metadata: {name: pg1-1, namespace: db, labels: {cnpg.io/cluster: pg1}}
spec: {containers: [{name: postgres}]}
status: {phase: Running}`,
		"db/pg1-1/postgres.log": `{"level":"info","ts":"2026-12-21T02:55:00.5Z","logger":"wal-archive","msg":"Archived WAL file","walName":"pg_wal/0001"}` + "\n",
	})
	v := opsCheckBackups(t, "made cnpg", c)
	if got := opsBkStates(v.Schedules[0]); got != "19 succeeded, 20 succeeded, 21 failed" {
		t.Error(got)
	}
	if s := v.Schedules[0]; s.Words != "every day at 00:00" || s.Keep != "restorable for the last 30 days" || s.Storage != "store" || s.Tone != "bad" {
		t.Errorf("%+v", s)
	}
	n, p := v.Newest[0], v.PITR[0]
	if n.At != opsBkAt(t, "2026-12-21T02:55:00.5Z").UnixMilli() || n.Trust != opsInferred || n.Tone != "warn" || n.Backup != "nightly-20261220000000" {
		t.Errorf("%+v", n)
	}
	if len(p.Gaps) != 1 || p.Gaps[0].From != opsBkAt(t, "2026-12-21T03:00:00Z").UnixMilli() || p.From != opsBkAt(t, "2026-12-19T00:01:00Z").UnixMilli() {
		t.Errorf("%+v", p)
	}
	seen := 0
	for _, r := range v.Runs {
		if r.State == opsRunFailed && strings.HasPrefix(r.Reason, "A host's name could not be resolved: rpc error") && r.Secret == "s3-keys" {
			seen++
		}
		if r.Restore && r.From == "old" && r.To == "2026-12-18 08:00:00 UTC" && r.State == opsRunOK {
			seen++
		}
	}
	if seen != 2 {
		t.Errorf("%+v", v.Runs)
	}
}

func TestOpsBackupCrunchy(t *testing.T) {
	due := opsBkAt(t, "2026-12-21T01:00:00Z").Unix() / 60
	job := func(ago int64, cond string) string {
		return fmt.Sprintf(`apiVersion: batch/v1
kind: Job
metadata: {name: hippo-repo1-full-%d, namespace: db, creationTimestamp: "2026-12-21T01:00:00Z", labels: {postgres-operator.crunchydata.com/cluster: hippo, postgres-operator.crunchydata.com/pgbackrest-cronjob: full, postgres-operator.crunchydata.com/pgbackrest-repo: repo1}, ownerReferences: [{kind: CronJob, name: hippo-repo1-full}]}
status: {startTime: "%s", conditions: [{type: %s, status: "True", lastTransitionTime: "%s"}]}`, due-ago*1440, time.Unix((due-ago*1440)*60+2, 0).UTC().Format(time.RFC3339), cond, time.Unix((due-ago*1440)*60+90, 0).UTC().Format(time.RFC3339))
	}
	c := opsBkMade(t, "2026-12-21T12:00:00Z", map[string]string{
		"db/postgresclusters.postgres-operator.crunchydata.com.yaml": `apiVersion: postgres-operator.crunchydata.com/v1beta1
kind: PostgresCluster
metadata: {name: hippo, namespace: db, creationTimestamp: "2026-12-15T10:00:00Z", generation: 4}
spec: {backups: {pgbackrest: {repos: [{name: repo1, schedules: {full: "0 1 * * *"}, volume: {}}]}}}
status: {pgbackrest: {restore: {id: again, finished: true, succeeded: 1, startTime: "2026-12-20T10:00:00Z", completionTime: "2026-12-20T10:05:00Z"}}}`,
		"db/cronjobs.yaml": `apiVersion: batch/v1
kind: CronJob
metadata: {name: hippo-repo1-full, namespace: db, creationTimestamp: "2026-12-15T10:00:00Z", generation: 1, labels: {postgres-operator.crunchydata.com/cluster: hippo, postgres-operator.crunchydata.com/pgbackrest-cronjob: full}}
spec: {schedule: "0 1 * * *"}
status: {lastScheduleTime: "2026-12-21T01:00:00Z", lastSuccessfulTime: "2026-12-20T01:01:30Z"}
---
apiVersion: batch/v1
kind: CronJob
metadata: {name: dump-to-nas, namespace: db, creationTimestamp: "2026-12-20T00:00:00Z", generation: 1}
spec: {schedule: "0 6 * * *", timeZone: Asia/Manila, suspend: true, jobTemplate: {spec: {template: {spec: {containers: [{name: x, image: postgres, command: [sh, -c, "pg_dump -Fc"]}]}}}}}
---
apiVersion: batch/v1
kind: CronJob
metadata: {name: sweep, namespace: db, creationTimestamp: "2026-12-20T00:00:00Z"}
spec: {schedule: "0 6 * * *", jobTemplate: {spec: {template: {spec: {containers: [{name: x, image: busybox, command: [rm]}]}}}}}`,
		"db/jobs.yaml": strings.Join([]string{job(0, "Failed"), job(1, "Complete"), job(3, "Complete")}, "\n---\n"),
	})
	v := opsCheckBackups(t, "made crunchy", c)
	if got := opsBkStates(v.Schedules[0]); got != "16 unknown, 17 unknown, 18 succeeded, 19 missed, 20 succeeded, 21 failed" {
		t.Error(got)
	}
	if len(v.Schedules) != 2 || v.Schedules[1].Name != "dump-to-nas" || v.Schedules[1].Zone != "Asia/Manila" || v.Schedules[1].Suspended == "" {
		t.Errorf("%+v", v.Schedules)
	}
	if n := v.Newest[0]; n.At != opsBkAt(t, "2026-12-20T01:01:30Z").UnixMilli() || n.Tone != "warn" {
		t.Errorf("%+v", n)
	}
	if !v.Runs[1].Restore || v.Runs[1].State != opsRunOK {
		t.Errorf("%+v", v.Runs)
	}
}

func TestOpsBackupEverest(t *testing.T) {
	c := opsBkMade(t, "2026-12-21T12:00:00Z", map[string]string{
		"db/databaseclusters.everest.percona.com.yaml": `apiVersion: everest.percona.com/v1alpha1
kind: DatabaseCluster
metadata: {name: shop, namespace: db, uid: u1, creationTimestamp: "2026-12-19T10:00:00Z", generation: 1}
spec: {engine: {type: pxc}, backup: {pitr: {enabled: true, backupStorageName: s3a}, schedules: [{enabled: true, name: nightly, schedule: "0 2 * * *", backupStorageName: s3a, retentionCopies: 7}]}}
status: {status: ready}`,
		"db/perconaxtradbclusters.pxc.percona.com.yaml": `apiVersion: pxc.percona.com/v1
kind: PerconaXtraDBCluster
metadata: {name: shop, namespace: db, uid: u2, creationTimestamp: "2026-12-19T10:00:05Z", ownerReferences: [{kind: DatabaseCluster, name: shop, uid: u1, controller: true}]}
spec: {backup: {pitr: {enabled: true, storageName: s3a}, storages: {s3a: {type: s3}}}}
status: {state: ready}`,
		"db/backupstorages.everest.percona.com.yaml": `apiVersion: everest.percona.com/v1alpha1
kind: BackupStorage
metadata: {name: s3a, namespace: db}
spec: {type: s3, bucket: shop, endpointURL: "https://s3", credentialsSecretName: s3a-keys}`,
		"db/databaseclusterbackups.everest.percona.com.yaml": `apiVersion: everest.percona.com/v1alpha1
kind: DatabaseClusterBackup
metadata: {name: cron-shop-1, namespace: db, creationTimestamp: "2026-12-20T02:00:04Z"}
spec: {dbClusterName: shop, backupStorageName: s3a}
status: {state: Succeeded, created: "2026-12-20T02:00:03Z", completed: "2026-12-20T02:04:00Z", latestRestorableTime: "2026-12-21T11:58:00Z", gaps: true}`,
		"db/perconaxtradbclusterbackups.pxc.percona.com.yaml": `apiVersion: pxc.percona.com/v1
kind: PerconaXtraDBClusterBackup
metadata: {name: cron-shop-1, namespace: db, creationTimestamp: "2026-12-20T02:00:03Z", labels: {percona.com/backup-ancestor: nightly}}
spec: {pxcCluster: shop, storageName: s3a}
status: {state: Succeeded, completed: "2026-12-20T02:04:00Z", destination: "s3://shop/x"}`,
		"db/databaseclusterrestores.everest.percona.com.yaml": `apiVersion: everest.percona.com/v1alpha1
kind: DatabaseClusterRestore
metadata: {name: back, namespace: db, creationTimestamp: "2026-12-19T12:00:00Z"}
spec: {dbClusterName: shop, dataSource: {dbClusterBackupName: older, pitr: {type: date, date: "2026-12-19T11:00:00Z"}}}
status: {state: Failed, message: "backup older not found"}`,
	})
	v := opsCheckBackups(t, "made everest", c)
	if got := opsBkStates(v.Schedules[0]); got != "20 succeeded, 21 missed" {
		t.Error(got)
	}
	n := v.Newest[0]
	if len(v.Newest) != 1 || n.At != opsBkAt(t, "2026-12-21T11:58:00Z").UnixMilli() || n.Tone != "warn" || len(v.PITR[0].Gaps) != 1 || !strings.Contains(v.PITR[0].Gaps[0].Text, "Everest records a gap") {
		t.Errorf("%+v %+v", v.Newest, v.PITR)
	}
	var said []string
	for _, r := range v.Runs {
		said = append(said, r.Obj.Kind+" "+r.State+" "+r.From+" "+r.To+" "+r.Reason+" "+r.Dest)
	}
	if s := strings.Join(said, "; "); len(v.Runs) != 3 || !strings.Contains(s, "DatabaseClusterRestore failed older 2026-12-19 11:00:00 UTC backup older not found") || !strings.Contains(s, "DatabaseClusterBackup succeeded") || !strings.Contains(s, "s3://shop/x") {
		t.Error(s)
	}
	if len(v.Storages) != 1 || v.Storages[0].Secret != "s3a-keys" || v.Storages[0].Place != "shop at https://s3" {
		t.Errorf("%+v", v.Storages)
	}
}

func TestOpsBackupPSGapsAndSecret(t *testing.T) {
	c := opsBkMade(t, "2026-12-21T12:00:00Z", map[string]string{
		"db/perconaservermysqls.ps.percona.com.yaml": `apiVersion: ps.percona.com/v1
kind: PerconaServerMySQL
metadata: {name: ps1, namespace: db, creationTimestamp: "2026-12-19T10:00:00Z", generation: 1}
spec: {backup: {enabled: true, pitr: {enabled: true, binlogServer: {storage: {s3: {bucket: logs, credentialsSecret: k1}}}}, schedule: [{name: d, schedule: "0 0 * * *", keep: 5, storageName: s}], storages: {s: {type: s3, s3: {bucket: b, credentialsSecret: k2}}}}}
status: {state: ready}`,
		"db/perconaservermysqlbackups.ps.percona.com.yaml": `apiVersion: ps.percona.com/v1
kind: PerconaServerMySQLBackup
metadata: {name: cron-ps1-s-20261220000000-aa, namespace: db, creationTimestamp: "2026-12-20T00:00:00Z", labels: {percona.com/backup-ancestor: d}}
spec: {clusterName: ps1, storageName: s}
status: {state: Error, stateDescription: "failed to get secret: secrets \"k2\" not found"}
---
apiVersion: ps.percona.com/v1
kind: PerconaServerMySQLBackup
metadata: {name: cron-ps1-s-20261221000000-bb, namespace: db, creationTimestamp: "2026-12-21T00:00:00Z", labels: {percona.com/backup-ancestor: d}}
spec: {clusterName: ps1, storageName: s}
status: {state: Succeeded, completed: "2026-12-21T00:03:00Z"}`,
		"db/pods.yaml": `apiVersion: v1
kind: Pod
metadata: {name: ps1-binlog-server-0, namespace: db, labels: {app.kubernetes.io/component: binlog-server, app.kubernetes.io/instance: ps1}}
spec: {containers: [{name: b}]}
status: {phase: Pending, conditions: [{type: Ready, status: "False"}], containerStatuses: [{name: b, state: {waiting: {reason: CreateContainerConfigError, message: "secret \"k1\" not found"}}}]}`,
		"db/ps1-binlog-server-0/b.log": "2026/12/20 10:00:00 WARNING: Gap detected in the binary logs\n2026/12/21 10:00:00 WARNING: Gap detected in the binary logs\n",
	})
	v := opsCheckBackups(t, "made ps", c)
	if got := opsBkStates(v.Schedules[0]); got != "20 failed, 21 succeeded" {
		t.Error(got)
	}
	p := v.PITR[0]
	if len(p.Gaps) != 2 || p.Gaps[0].To == 0 || p.Gaps[1].To != 0 || !strings.Contains(p.Working, "does not exist: k1") || p.Tone != "warn" {
		t.Errorf("%+v", p)
	}
	for _, s := range v.Storages {
		if s.Secret == "k1" && s.SecretState != "absent" {
			t.Errorf("%+v", s)
		}
	}
	for _, r := range v.Runs {
		if r.State == opsRunFailed && r.Reason != "A Secret it needs does not exist: k2" {
			t.Error(r.Reason)
		}
	}
}
