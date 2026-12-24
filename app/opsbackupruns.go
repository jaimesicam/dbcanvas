package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// opsbackupruns.go: the backups and restores a capture holds, why one failed, and where they go.

// opsRunState reads an operator's word for how a run stands.
func opsRunState(word string) string {
	switch w := strings.ToLower(word); {
	case w == "walarchivingfailing": // CloudNativePG: the copy is made and waits for its WAL
		return opsRunRunning
	case w == "ready", strings.HasPrefix(w, "succe"), strings.HasPrefix(w, "complete"):
		return opsRunOK
	case w == "error", w == "rejected", strings.Contains(w, "fail"):
		return opsRunFailed
	case w == "deleting", w == "unknown":
		return opsRunUnknown
	}
	return opsRunRunning // starting, running, requested, waiting, suspended, or no word yet
}

func opsFirst(o *opsObj, paths ...string) string {
	for _, p := range paths {
		if s := o.Str(p); s != "" {
			return s
		}
	}
	return ""
}

func (b *opsBk) readRuns() {
	c := b.c
	for _, o := range c.Objs {
		kind := strings.ToLower(o.Kind)
		restore := strings.HasSuffix(kind, "restore")
		if len(k8sManagedGroups[k8sGroupOf(o.k3dRawItem)]) == 0 || !restore && !strings.HasSuffix(kind, "backup") || kind == "scheduledbackup" {
			continue
		}
		b.runs = append(b.runs, b.readRun(o, restore))
	}
	b.mergeEverest()
	b.readJobs()
	b.readCrunchy()
	b.readRecovered()
	for _, cl := range b.clusters {
		if cl.eng != "pg" && cl.eng != "pgo" {
			continue
		}
		var files []string
		for key := range b.podFile {
			if f := key + "/pgbackrest-info.log"; len(c.Files[f]) > 0 && strings.HasPrefix(key, cl.NS+"/") {
				if p := c.Obj("Pod", cl.NS, path.Base(key)); p != nil && (p.Metadata.Labels[opsCrunchy+"cluster"] == cl.Obj.Name || cl.db != nil && p.Metadata.Labels[opsCrunchy+"cluster"] == cl.db.Metadata.Name) {
					files = append(files, f)
				}
			}
		}
		sort.Strings(files)
		for _, f := range files {
			b.readBackrestInfo(cl, f)
		}
	}
	for _, r := range b.runs {
		if r.ID == "" {
			r.ID = strings.ToLower(r.Obj.Kind) + "/" + r.Obj.NS + "/" + r.Obj.Name
		}
		if r.cl != nil {
			r.Cluster = r.cl.ID
		} else if r.Cluster == "" {
			r.Cluster = c.ClusterOf(&r.Obj)
		}
	}
}

func (b *opsBk) readRun(o *opsObj, restore bool) *opsBkRun {
	c := b.c
	r := &opsBkRun{o: o}
	r.created, _ = b.born(o)
	r.Obj, r.Restore, r.Trust = *o.Ref(), restore, opsRecorded
	r.cl = b.clusterNamed(o.Metadata.Namespace, opsFirst(o, "spec.pxcCluster", "spec.clusterName", "spec.pgCluster", "spec.dbClusterName", "spec.cluster.name"), o)
	word := opsFirst(o, "status.state", "status.phase")
	r.Said, r.State = word, opsRunState(word)
	r.Start = opsBkTime(opsFirst(o, "status.start", "status.startedAt", "status.created", "status.reconciliationStartedAt"))
	if r.Start == 0 {
		r.Start = r.created
	}
	if r.State != opsRunRunning {
		r.End = opsBkTime(opsFirst(o, "status.completed", "status.stoppedAt", "status.completedAt", "status.reconciliationTerminatedAt", "status.lastTransition"))
	}
	r.Storage = opsFirst(o, "status.storageName", "spec.storageName", "spec.repoName", "spec.backupStorageName", "spec.pluginConfiguration.parameters.barmanObjectName")
	if r.Storage == "" && !restore && r.cl != nil && r.cl.eng == "cnpg" {
		r.Storage = opsCNPGStore(r.cl.o)
	}
	r.Dest = opsFirst(o, "status.destination", "status.destinationPath")
	r.Type = opsFirst(o, "status.backupType", "status.type", "spec.type", "status.method", "spec.method")
	r.Size = opsFirst(o, "status.size")
	r.Reach = opsBkTime(o.Str("status.latestRestorableTime"))
	r.jobName = opsFirst(o, "status.jobName", "metadata.annotations.pgv2.percona.com/pgbackrest-backup-job-name")
	if r.jobName == "" {
		r.jobName = o.Metadata.Annotations["pgv2.percona.com/pgbackrest-backup-job-name"]
	}
	for k, v := range o.Metadata.Labels {
		if k == "ancestor" || strings.HasSuffix(k, "/backup-ancestor") || strings.HasSuffix(k, "/scheduled-backup") {
			r.ancest = v
		}
	}
	for _, ow := range o.Metadata.OwnerReferences {
		if ow.Kind == "ScheduledBackup" {
			r.ancest = ow.Name
		}
	}
	if restore {
		r.From, r.To = opsRestoreFrom(o)
	} else if r.State == opsRunOK {
		r.Point = opsBkTime(o.Str("status.lastWriteAt"))
		if r.Point == 0 {
			r.Point = r.End
		}
	}
	at := "status.state"
	if o.Str(at) == "" {
		at = "status.phase"
	}
	what := map[bool]string{true: "The restore", false: "The backup"}[restore]
	if word == "" {
		r.Cites = append(r.Cites, c.Cite(o, "status", what+" has no state yet"))
	} else {
		r.Cites = append(r.Cites, c.Cite(o, at, what+" is "+word))
	}
	return r
}

var opsPGSet = regexp.MustCompile(`--set[= ](\S+)`)
var opsPGTarget = regexp.MustCompile(`--target[= ]"?([^"]+)"?`)

// opsRestoreFrom says which backup a restore reads and the moment it was asked for.
func opsRestoreFrom(o *opsObj) (from, to string) {
	from = opsFirst(o, "spec.backupName", "spec.dataSource.dbClusterBackupName", "spec.backupSource.destination", "spec.dataSource.backupSource.path", "spec.pitr.backupSource.destination")
	for _, p := range []string{"spec.pitr", "spec.dataSource.pitr"} {
		if o.Get(p) == nil {
			continue
		}
		switch t := strings.ToLower(o.Str(p + ".type")); {
		case o.Str(p+".date") != "":
			to = o.Str(p + ".date")
			if ms := opsBkTime(to); ms > 0 {
				to = opsBkSay(ms)
			}
		case o.Str(p+".gtid") != "":
			to = "transaction " + o.Str(p+".gtid")
			if t == "skip" {
				to = "the latest moment, without transaction " + o.Str(p+".gtid")
			}
		case t == "latest" || t == "":
			to = "the latest moment there is"
		default:
			to = t
		}
	}
	opts, _ := o.Get("spec.options").([]any)
	for _, x := range opts {
		s := opsText1(x)
		if m := opsPGSet.FindStringSubmatch(s); m != nil {
			from = m[1]
		}
		if m := opsPGTarget.FindStringSubmatch(s); m != nil {
			to = m[1]
			if ms := opsBkTime(to); ms > 0 {
				to = opsBkSay(ms)
			}
		}
		if strings.Contains(s, "--type=immediate") {
			to = "the end of the backup"
		}
	}
	if from == "" && o.Str("spec.repoName") != "" {
		from = "the newest backup of " + o.Str("spec.repoName")
	}
	return from, to
}

// mergeEverest puts Everest's backup and the operator's own beneath it together.
func (b *opsBk) mergeEverest() {
	top := map[string]*opsBkRun{}
	for _, r := range b.runs {
		if strings.HasPrefix(r.Obj.Kind, "DatabaseCluster") {
			top[fmt.Sprint(r.Restore, r.Obj.NS, "/", r.Obj.Name)] = r
		}
	}
	if len(top) == 0 {
		return
	}
	b.runs = slices.DeleteFunc(b.runs, func(r *opsBkRun) bool {
		if strings.HasPrefix(r.Obj.Kind, "DatabaseCluster") {
			return false
		}
		up := top[fmt.Sprint(r.Restore, r.Obj.NS, "/", r.Obj.Name)]
		for _, ow := range r.o.Metadata.OwnerReferences {
			if x := top[fmt.Sprint(r.Restore, r.Obj.NS, "/", ow.Name)]; up == nil && strings.HasPrefix(ow.Kind, "DatabaseCluster") {
				up = x
			}
		}
		if up == nil {
			return false
		}
		up.ancest = firstNonEmpty(up.ancest, r.ancest)
		up.Dest, up.Type, up.Size = firstNonEmpty(up.Dest, r.Dest), firstNonEmpty(up.Type, r.Type), firstNonEmpty(up.Size, r.Size)
		up.jobName = firstNonEmpty(up.jobName, r.jobName)
		up.Reach = max(up.Reach, r.Reach)
		if up.Said == "" {
			up.Said, up.State = r.Said, r.State
		}
		if up.End == 0 {
			up.End = r.End
		}
		if r.Point > 0 && up.State == opsRunOK {
			up.Point = r.Point
		}
		up.Cites = append(up.Cites, r.Cites...)
		up.o = r.o // the Job and the message are the operator's
		return true
	})
}

const opsCrunchy = "postgres-operator.crunchydata.com/"

// A CronJob nobody told DBCanvas about can still be somebody's backup.
var opsBackupWork = regexp.MustCompile(`(?i)backup|backrest|mysqldump|mydumper|pg_?dump|mongodump|xtrabackup|barman|restic|velero|\bpbm\b`)

func opsIsBackupCron(o *opsObj) bool {
	if o.Metadata.Labels[opsCrunchy+"pgbackrest-cronjob"] != "" || opsBackupWork.MatchString(o.Metadata.Name) {
		return true
	}
	for _, ct := range opsList(o.Get("spec.jobTemplate.spec.template.spec.containers")) {
		cmd, _ := json.Marshal([]any{ct["command"], ct["args"]})
		if opsBackupWork.MatchString(opsText1(ct["image"])) || opsBackupWork.Match(cmd) {
			return true
		}
	}
	return false
}

// readJobs adds the backups known only from a Job: Crunchy's, and other people's CronJobs. A Job of a
// backup that has its own resource is that backup's.
func (b *opsBk) readJobs() {
	c := b.c
	claimed := map[string]*opsBkRun{}
	for _, r := range b.runs {
		if r.jobName != "" {
			claimed[r.Obj.NS+"/"+r.jobName] = r
		}
	}
	for _, j := range c.Kind("Job") {
		if isSystemNamespace(j.Metadata.Namespace) {
			continue
		}
		var by *opsObj
		for _, ow := range j.Metadata.OwnerReferences {
			if cj := c.Obj("CronJob", j.Metadata.Namespace, ow.Name); ow.Kind == "CronJob" && cj != nil && opsIsBackupCron(cj) {
				by = cj
			}
		}
		cron := j.Metadata.Labels[opsCrunchy+"pgbackrest-cronjob"]
		kind := j.Metadata.Labels[opsCrunchy+"pgbackrest-backup"]
		if by == nil && cron == "" && kind == "" {
			continue
		}
		due := opsJobDue(j)
		if r := claimed[j.Metadata.Namespace+"/"+j.Metadata.Name]; r != nil {
			r.Job = j.Ref()
			if r.Due == 0 {
				r.Due = due
			}
			if by != nil {
				r.ancest = by.Metadata.Name
			}
			continue
		}
		r := &opsBkRun{o: j}
		r.created, _ = b.born(j)
		r.Obj, r.Job, r.Trust, r.Due = *j.Ref(), j.Ref(), opsRecorded, due
		r.cl = b.clusterNamed(j.Metadata.Namespace, j.Metadata.Labels[opsCrunchy+"cluster"], j)
		r.Storage = j.Metadata.Labels[opsCrunchy+"pgbackrest-repo"]
		r.Type = firstNonEmpty(cron, kind)
		r.Start = opsBkTime(j.Str("status.startTime"))
		if r.Start == 0 {
			r.Start = r.created
		}
		if by != nil {
			r.ancest = by.Metadata.Name
		}
		r.State, r.Said = opsRunRunning, "active"
		at := "status"
		for _, cd := range opsList(j.Get("status.conditions")) {
			if t := opsText1(cd["type"]); opsText1(cd["status"]) == "True" && (t == "Complete" || t == "Failed") {
				r.State, r.Said, at = opsRunState(t), t, "status.conditions[type="+t+"]"
				r.End = opsBkTime(opsText1(cd["lastTransitionTime"]))
			}
		}
		if e := opsBkTime(j.Str("status.completionTime")); e > 0 {
			r.End = e
		}
		if r.State == opsRunOK {
			r.Point = r.End
		}
		r.Cites = append(r.Cites, c.Cite(j, at, "The Job is "+r.Said))
		b.runs = append(b.runs, r)
	}
}

var opsJobMinute = regexp.MustCompile(`-(\d{8,9})$`)

// opsJobDue is the time a CronJob's Job stands for: written on it, and in minutes at the end of its name.
func opsJobDue(j *opsObj) int64 {
	if t := opsBkTime(j.Metadata.Annotations["batch.kubernetes.io/cronjob-scheduled-timestamp"]); t > 0 {
		return t
	}
	return opsDueOfName(j.Metadata.Name)
}

func opsDueOfName(name string) int64 {
	if m := opsJobMinute.FindStringSubmatch(name); m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		return n * 60000
	}
	return 0
}

// readCrunchy reads what the PostgresCluster remembers of backups and restores whose Jobs are gone.
func (b *opsBk) readCrunchy() {
	c := b.c
	for _, o := range c.Kind("PostgresCluster") {
		cl := b.clusterNamed(o.Metadata.Namespace, o.Metadata.Name, o)
		near := func(ms int64, restore bool) bool {
			return slices.ContainsFunc(b.runs, func(r *opsBkRun) bool {
				return r.Restore == restore && r.cl == cl && ms > 0 && (max(r.Start-ms, ms-r.Start) < 30000 || r.Due == ms)
			})
		}
		add := func(p, name string, m map[string]any, restore bool) {
			r := &opsBkRun{o: o, cl: cl}
			r.Start, r.End = opsBkTime(opsText1(m["startTime"])), opsBkTime(opsText1(m["completionTime"]))
			if r.Start == 0 || near(r.Start, restore) {
				return
			}
			num := func(k string) bool { v := opsText1(m[k]); return v != "" && v != "0" }
			r.Obj, r.Restore, r.Trust, r.created = *o.Ref(), restore, opsRecorded, r.Start
			r.ID = fmt.Sprintf("%s/%s/%s/%d", strings.ToLower(o.Kind), o.Metadata.Namespace, name, r.Start)
			r.State, r.Said = opsRunRunning, "active"
			switch {
			case num("succeeded"):
				r.State, r.Said, r.Point = opsRunOK, "succeeded", r.End
			case num("failed") && !num("active"):
				r.State, r.Said = opsRunFailed, "failed"
			case opsText1(m["finished"]) == "true":
				r.State, r.Said = opsRunUnknown, "finished"
			}
			r.Storage, r.Type, r.ancest = opsText1(m["repo"]), opsText1(m["type"]), opsText1(m["cronJobName"])
			r.Cites = append(r.Cites, c.Cite(o, p, "The cluster's status records it as "+r.Said))
			if restore {
				r.Point = 0
				r.From, r.To = opsRestoreFrom(o)
				if r.From == "" {
					r.From = opsFirst(o, "spec.backups.pgbackrest.restore.repoName")
				}
			}
			b.runs = append(b.runs, r)
		}
		for i, m := range opsList(o.Get("status.pgbackrest.scheduledBackups")) {
			add(fmt.Sprintf("status.pgbackrest.scheduledBackups[%d]", i), opsText1(m["cronJobName"]), m, false)
		}
		if m, ok := o.Get("status.pgbackrest.manualBackup").(map[string]any); ok {
			add("status.pgbackrest.manualBackup", opsText1(m["id"]), m, false)
		}
		if m, ok := o.Get("status.pgbackrest.restore").(map[string]any); ok {
			add("status.pgbackrest.restore", opsText1(m["id"]), m, true)
		}
	}
}

// readRecovered: CloudNativePG and Everest have no restore of an old cluster in place; a cluster is made
// from a backup.
func (b *opsBk) readRecovered() {
	for _, cl := range b.clusters {
		if cl.o == nil {
			continue
		}
		at, p := "spec.bootstrap.recovery", ""
		if cl.o.Get(at) == nil {
			if at = "spec.dataSource"; cl.Engine != "everest" || cl.o.Get(at) == nil {
				continue
			}
		}
		r := &opsBkRun{o: cl.o, cl: cl}
		r.created, _ = b.born(cl.o)
		r.Obj, r.Restore, r.Trust, r.Start = *cl.o.Ref(), true, opsInferred, r.created
		r.ID = "made/" + cl.ID
		r.From = opsFirst(cl.o, at+".backup.name", at+".source", at+".volumeSnapshots.storage.name", at+".dbClusterBackupName", at+".backupSource.path")
		for _, k := range []string{"targetTime", "targetXID", "targetLSN", "targetName", "backupID"} {
			if p = cl.o.Str(at + ".recoveryTarget." + k); p != "" {
				if r.To = strings.TrimPrefix(k, "target") + " " + p; k == "targetTime" {
					if r.To = p; opsBkTime(p) > 0 {
						r.To = opsBkSay(opsBkTime(p))
					}
				}
			}
		}
		if d := cl.o.Str(at + ".pitr.date"); d != "" {
			r.To = d
		}
		ready, _ := cl.o.Num("status.readyInstances")
		r.State, r.Said = opsRunRunning, cl.State
		if ready > 0 || opsRunState(cl.State) == opsRunOK {
			r.State = opsRunOK
			r.Reason = "The cluster was made from this backup, and it is up."
		} else if opsRunState(cl.State) == opsRunFailed {
			r.State = opsRunFailed
		}
		r.Cites = append(r.Cites, b.c.Cite(cl.o, at, "The cluster is made from a backup"))
		b.runs = append(b.runs, r)
	}
}

// ---------------------------------------------------------------- why one failed

var opsBkCauses = []struct {
	re  *regexp.Regexp
	say string
}{
	{regexp.MustCompile(`(?i)access denied for user`), "The database refused the backup's user"},
	{regexp.MustCompile(`(?i)NoSuchBucket|bucket does not exist|bucket .{0,80}not found|container does not exist|ContainerNotFound`), "The bucket does not exist"},
	{regexp.MustCompile(`InvalidAccessKeyId|(?i)access key id you provided does not exist`), "The storage does not know the access key"},
	{regexp.MustCompile(`SignatureDoesNotMatch|(?i)signature we calculated does not match`), "The storage refused the secret key"},
	{regexp.MustCompile(`AccessDenied|(?i)403 forbidden|status ?code: ?403|\(403\)|AuthorizationFailure|AuthenticationFailed`), "The storage refused access"},
	{regexp.MustCompile(`(?i)secrets? \\*"[^"]+\\*" not found`), "A Secret it needs does not exist"},
	{regexp.MustCompile(`(?i)no space left on device|disk is full|disk quota exceeded`), "The disk is full"},
	{regexp.MustCompile(`(?i)no such host|could(?: not|n't) resolve host|name or service not known|name resolution|unable to get address|could not translate host`), "A host's name could not be resolved"},
	{regexp.MustCompile(`(?i)x509:|certificate verify failed|ssl certificate problem|self[- ]signed certificate|certificate has expired|unable to get local issuer`), "The storage's certificate was not accepted"},
	{regexp.MustCompile(`(?i)connection refused`), "The connection was refused"},
	{regexp.MustCompile(`(?i)couldn't connect to server|failed to connect|(?:could not|unable to) connect to the endpoint`), "The storage could not be reached"},
	{regexp.MustCompile(`(?i)no route to host|network is unreachable`), "The network does not lead to the storage"},
	{regexp.MustCompile(`(?i)i/o timeout|timed out|deadline ?exceeded|timeout was reached|starting deadline`), "It took too long and was given up"},
	{regexp.MustCompile(`(?i)storage .{0,80}(doesn't exist|does not exist|not found|is not defined)|unknown storage`), "The storage it names is not defined"},
	{regexp.MustCompile(`(?i)out of memory|OOMKilled`), "It was killed for memory"},
}

var (
	opsBkUnreached = map[string]bool{"A host's name could not be resolved": true, "The connection was refused": true, "The storage could not be reached": true, "The network does not lead to the storage": true}
	opsBkAnswered  = map[string]bool{"The bucket does not exist": true, "The storage does not know the access key": true, "The storage refused the secret key": true, "The storage refused access": true}
)

func opsBkCause(s string) string {
	for _, c := range opsBkCauses {
		if c.re.MatchString(s) {
			return c.say
		}
	}
	return ""
}

var (
	opsBkBad   = regexp.MustCompile(`(?i)\b(error|fatal|panic|failed|failure|denied|refused|cannot|can't|unable|invalid|aborting)\b`)
	opsBkQuiet = regexp.MustCompile(`(?i)\b(no|0|without) errors?\b|error[_-]?log|on_error|failed[=:] ?0\b|level=(info|debug)[^"]*msg="[^"]*starts"`)
	opsBkMsg   = regexp.MustCompile(`\bmsg="((?:[^"\\]|\\.)*)"`)
	opsBkStamp = regexp.MustCompile(`^(?:\[?\d{4}[-/]\d\d[-/]\d\d[T ]\d\d:\d\d:\d\d[.,\d]*(?:Z|[+-]\d\d:?\d\d)?\]?|\d{6} \d\d:\d\d:\d\d|\d+)[\s:]+`)
)

// opsLogWhy finds the line of a job's log that says why it failed: the last one with a cause it knows, else
// the last one that reads as an error. want narrows it to lines with that text.
func opsLogWhy(data []byte, want string) (line int, text string) {
	lines := bytes.Split(bytes.TrimRight(data, "\n"), []byte("\n"))
	asked := 0 // the line of a cause that a storage's own answer goes before: it was reached
	for n := len(lines); n > 0 && n > len(lines)-5000 && (asked == 0 || n > asked-200); n-- {
		l := strings.TrimSpace(string(lines[n-1]))
		if l == "" || strings.HasPrefix(l, "+") || want != "" && !strings.Contains(l, want) || !opsBkBad.MatchString(l) && opsBkCause(l) == "" || opsBkQuiet.MatchString(l) {
			continue
		}
		if say := opsBkCause(l); say != "" {
			if !opsBkUnreached[say] {
				if asked > 0 && !opsBkAnswered[say] {
					continue
				}
				return n, l
			}
			if asked == 0 {
				asked, line, text = n, n, l
			}
			continue
		}
		if line == 0 {
			line, text = n, l
		}
	}
	return line, text
}

// opsWhyLine is a message of a log or a resource, masked and in one line.
func opsWhyLine(s string) string {
	s = strings.SplitN(strings.TrimSpace(s), "\n", 2)[0]
	if m := opsBkMsg.FindStringSubmatch(s); m != nil {
		s = strings.ReplaceAll(m[1], `\"`, `"`)
	}
	for i := 0; i < 3; i++ {
		s = opsBkStamp.ReplaceAllString(s, "")
	}
	s = strings.TrimPrefix(strings.TrimPrefix(strings.Join(strings.Fields(k8sMaskLine(s)), " "), "Error: "), "ERROR: ")
	if r := []rune(s); len(r) > 220 {
		s = string(r[:220]) + "…"
	}
	return s
}

func opsWhy(text string) string {
	if m := opsSecretGone.FindStringSubmatch(text); m != nil { // the mask would take the word before the name
		return "A Secret it needs does not exist: " + m[1]
	}
	if strings.Contains(strings.TrimSpace(text), "\n") { // a command with its output: the line that says why
		if _, l := opsLogWhy([]byte(text), ""); l != "" {
			text = l
		}
	}
	for _, c := range opsBkCauses {
		if at := c.re.FindString(text); at != "" {
			if len(text) > 600 {
				text = opsAround(text, at, 220)
			}
			if line := opsWhyLine(text); !strings.EqualFold(c.say, line) {
				return c.say + ": " + line
			}
			return c.say
		}
	}
	return opsWhyLine(text)
}

// What these say is only that it failed.
var opsBkGeneric = regexp.MustCompile(`(?i)backoff ?limit|^job (has )?failed|see (the )?logs|^(error|failed)$`)

func (b *opsBk) reasons(stores []opsBackupStorage) {
	for _, r := range b.runs {
		b.jobOf(r)
		if r.State == opsRunFailed || r.State == opsRunRunning && r.Reason == "" {
			b.reason(r)
		}
		if r.Restore {
			continue
		}
		known := false
		for _, s := range stores {
			if s.Cluster != r.Cluster {
				continue
			}
			known = true
			if s.Name == r.Storage {
				r.Secret, r.SecretHow, r.SecretWhy = s.Secret, s.SecretState, s.SecretWhy
				known = false
				break
			}
		}
		if known && r.Storage != "" && r.cl != nil {
			r.StorageBad = "The cluster no longer defines a storage of this name"
		}
	}
}

func (b *opsBk) jobOf(r *opsBkRun) {
	if r.Job != nil || r.o == nil {
		return
	}
	jobs := append(b.kids(r.o, "Job"), b.c.From(r.o, edgeMadeBy)...)
	if r.jobName != "" {
		jobs = append(jobs, b.c.Obj("Job", r.Obj.NS, r.jobName))
	}
	for _, j := range jobs {
		if j != nil && j.Kind == "Job" && !strings.HasPrefix(r.o.Kind, "Postgres") {
			r.Job = j.Ref()
		}
	}
}

// reason fills Reason and its citations: the log's line where it knows more than the resource does.
func (b *opsBk) reason(r *opsBkRun) {
	c := b.c
	failed := r.State == opsRunFailed
	said, saidCite := "", opsCite{}
	if r.o != nil && !k8sIsDatabaseKind(r.o.Kind) && r.o.Kind != "Job" {
		for _, p := range []string{"status.error", "status.stateDescription", "status.message", "status.comments"} {
			if s := r.o.Str(p); s != "" {
				said, saidCite = s, c.Cite(r.o, p, "What the operator says about it")
				break
			}
		}
	}
	log, logCite, again := "", opsCite{}, false
	pod, podCite := "", opsCite{}
	job := c.ByRef(r.Job)
	var pods []*opsObj
	if job != nil {
		pods = b.kids(job, "Pod")
		for _, p := range c.Kind("Pod") { // a Job that was made without owner references
			if p.Metadata.Namespace == job.Metadata.Namespace && p.Metadata.Labels["job-name"] == job.Metadata.Name && !slices.Contains(pods, p) {
				pods = append(pods, p)
			}
		}
	}
	sort.SliceStable(pods, func(i, j int) bool { return pods[i].Str("status.startTime") > pods[j].Str("status.startTime") })
	for i, p := range pods {
		if pod == "" {
			pod, podCite = b.podWhy(p)
		}
		for _, f := range b.podFile[p.Metadata.Namespace+"/"+p.Metadata.Name] {
			if n, l := opsLogWhy(c.Files[f], ""); n > 0 && (failed || opsBkCause(l) != "") && (log == "" || opsBkCause(log) == "" && opsBkCause(l) != "") {
				log, logCite, again = l, c.CiteLine(f, n, "", "The log of the backup's pod"), i > 0
			}
		}
	}
	if failed && log == "" && r.cl != nil && r.cl.eng == "psmdb" && r.o != nil { // Percona Backup for MongoDB runs beside every member, not in a Job
		if name := r.o.Str("status.pbmName"); name != "" {
			for key, files := range b.podFile {
				if !strings.HasPrefix(key, r.Obj.NS+"/") {
					continue
				}
				for _, f := range files {
					if n, l := opsLogWhy(c.Files[f], name); n > 0 && (log == "" || f < logCite.File) {
						log, logCite = l, c.CiteLine(f, n, "", "The log of the backup agent")
					}
				}
			}
		}
	}
	ev, evCite := "", opsCite{}
	if job != nil {
		since := ""
		if len(pods) > 0 && pods[0].Str("status.phase") != "Pending" {
			since = pods[0].Str("status.startTime") // what an earlier pod met is over
		}
		ev, evCite = b.eventWhy(job, since)
	}
	jobSaid, jobCite := "", opsCite{}
	if job != nil {
		for _, cd := range opsList(job.Get("status.conditions")) {
			if opsText1(cd["type"]) == "Failed" && opsText1(cd["status"]) == "True" {
				jobSaid = firstNonEmpty(opsText1(cd["message"]), opsText1(cd["reason"]))
				jobCite = c.Cite(job, "status.conditions[type=Failed].message", "Its Job gave up")
			}
		}
	}
	switch {
	case said != "" && !opsBkGeneric.MatchString(said) && (opsBkCause(said) != "" || opsBkCause(log) == ""):
		r.Reason = opsWhy(said)
	case strings.EqualFold(r.Said, "suspended"):
		r.Reason = "The operator holds it back until the cluster is ready."
		for _, l := range b.ops {
			if h, ok := l.held[r.Obj.NS+"/"+r.Obj.Name]; ok {
				if h.why != "" {
					r.Reason = "The operator holds it back until the cluster is ready; it was " + h.why + "."
				}
				r.Cites = append(r.Cites, c.CiteLine(l.file, h.line, "Suspending backup job", "The operator suspends the backup"))
			}
		}
		if log != "" {
			r.Reason += " An attempt before that had failed. " + opsWhy(log)
		} else if ev != "" {
			r.Reason += " Its pod could not start before that either. " + opsWhy(ev)
		}
	case log != "" && !failed && again:
		r.Reason = "An earlier attempt failed, and it is tried again. " + opsWhy(log)
	case log != "" && !failed:
		r.Reason = "It is not over, but its log shows trouble already. " + opsWhy(log)
	case log != "":
		r.Reason = opsWhy(log)
	case pod != "":
		r.Reason = opsWhy(pod)
	case ev != "" && (failed || opsBkCause(ev) != ""):
		r.Reason = opsWhy(ev)
	case said != "":
		r.Reason = opsWhy(said)
	case jobSaid != "":
		r.Reason = opsWhy(jobSaid)
	case failed:
		r.Reason = "The capture does not say why: "
		switch {
		case job == nil:
			r.Reason += "its Job is gone, and the resource has no message."
		case len(pods) == 0:
			r.Reason += "the pods of its Job are gone."
		default:
			r.Reason += "the log of its pod shows no error."
		}
	case r.Said == "" && r.created > 0 && c.At.UnixMilli()-r.created > 60000:
		r.Reason = "The operator has not begun it, " + opsBkSpan(c.At.UnixMilli()-r.created) + " after it was asked for."
	case strings.EqualFold(r.Said, "walArchivingFailing"):
		r.Reason = "The copy is made, but the WAL it needs is not archived."
	}
	for _, x := range []struct {
		s string
		c opsCite
	}{{said, saidCite}, {log, logCite}, {pod, podCite}, {ev, evCite}, {jobSaid, jobCite}} {
		if x.s != "" {
			r.Cites = append(r.Cites, x.c)
		}
	}
	if failed && r.End == 0 && job != nil {
		r.End = opsBkTime(job.Str("status.conditions[type=Failed].lastTransitionTime"))
	}
}

// eventWhy is the last warning about a Job or one of its pods: the pods are often gone, and their Events
// stay for an hour.
func (b *opsBk) eventWhy(job *opsObj, since string) (string, opsCite) {
	var last *k8sEvent
	for i := range b.c.Moment.Events {
		e := &b.c.Moment.Events[i]
		if e.Namespace != job.Metadata.Namespace || e.Type != "Warning" && e.Reason != "Failed" || opsMS(e.Last) < opsMS(since) {
			continue
		}
		if e.Kind == "Job" && e.Name == job.Metadata.Name || e.Kind == "Pod" && strings.HasPrefix(e.Name, job.Metadata.Name+"-") {
			// One with a cause is worth more than "Back-off restarting".
			if last == nil || opsBkCause(e.Message) != "" && opsBkCause(last.Message) == "" || e.Last > last.Last && (opsBkCause(e.Message) != "" || opsBkCause(last.Message) == "") {
				last = e
			}
		}
	}
	if last == nil {
		return "", opsCite{}
	}
	return last.Message, b.c.CiteEvent(*last, "The Event about "+last.Name)
}

// podWhy is what the pod of a backup says about itself when it could not run.
func (b *opsBk) podWhy(p *opsObj) (string, opsCite) {
	c := b.c
	if p.Str("status.reason") == "Evicted" {
		return firstNonEmpty(p.Str("status.message"), "The pod was evicted"), c.Cite(p, "status.reason", "Its pod was evicted")
	}
	for _, list := range []string{"status.initContainerStatuses", "status.containerStatuses"} {
		for i, st := range opsList(p.Get(list)) {
			at := fmt.Sprintf("%s[%d].", list, i)
			if w := opsText1(opsAt(st, "state.waiting.reason")); w != "" && w != "PodInitializing" && w != "ContainerCreating" {
				return firstNonEmpty(opsText1(opsAt(st, "state.waiting.message")), w), c.Cite(p, at+"state.waiting.reason", "Its pod waits: "+w)
			}
			for _, s := range []string{"state", "lastState"} {
				if opsText1(opsAt(st, s+".terminated.reason")) == "OOMKilled" {
					return "OOMKilled", c.Cite(p, at+s+".terminated.reason", "Its pod was killed for memory")
				}
			}
		}
	}
	if p.Str("status.conditions[type=PodScheduled].status") == "False" {
		return p.Str("status.conditions[type=PodScheduled].message"), c.Cite(p, "status.conditions[type=PodScheduled].message", "Its pod finds no node")
	}
	return "", opsCite{}
}

// ---------------------------------------------------------------- storages

// opsBackupStorage is a place backups go to.
type opsBackupStorage struct {
	Name        string    `json:"name"`
	Cluster     string    `json:"cluster,omitempty"`
	Type        string    `json:"type,omitempty"`  // s3, azure, gcs, filesystem
	Place       string    `json:"place,omitempty"` // bucket and endpoint, or the volume
	Defined     bool      `json:"defined"`         // false: something names it, and nothing defines it
	Secret      string    `json:"secret,omitempty"`
	SecretState string    `json:"secretState,omitempty"` // present | absent | unknown
	SecretWhy   string    `json:"secretWhy,omitempty"`
	UsedBy      []string  `json:"usedBy"` // schedules, point-in-time recovery
	OK          int       `json:"ok"`
	Failed      int       `json:"failed"`
	LastOK      int64     `json:"lastOk,omitempty"`
	LastFailed  int64     `json:"lastFailed,omitempty"`
	Tone        string    `json:"tone"`
	Obj         *opsRef   `json:"obj,omitempty"`
	Cites       []opsCite `json:"cites,omitempty"`
}

func opsBkPlace(m map[string]any) string {
	get := func(k ...string) string {
		for _, x := range k {
			if s := opsText1(m[x]); s != "" {
				return s
			}
		}
		return ""
	}
	p := get("bucket", "container", "containerName", "destinationPath")
	if x := get("prefix"); x != "" {
		p += "/" + strings.Trim(x, "/")
	}
	if e := get("endpointUrl", "endpointURL", "endpoint"); e != "" {
		p += " at " + e
	} else if e = get("region"); e != "" {
		p += " in " + e
	}
	return p
}

// opsBkSecretOf is the first Secret a storage's block names, whatever the operator calls the field.
func opsBkSecretOf(v any) string {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range []string{"credentialsSecret", "credentialsSecretName"} {
			if s := opsText1(x[k]); s != "" {
				return s
			}
		}
		for _, k := range []string{"accessKeyId", "applicationCredentials", "connectionString", "storageAccount", "secret"} {
			if m, ok := x[k].(map[string]any); ok && opsText1(m["name"]) != "" {
				return opsText1(m["name"])
			}
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if s := opsBkSecretOf(x[k]); s != "" {
				return s
			}
		}
	case []any:
		for _, e := range x {
			if s := opsBkSecretOf(e); s != "" {
				return s
			}
		}
	}
	return ""
}

func opsCNPGStore(o *opsObj) string {
	for _, pl := range opsList(o.Get("spec.plugins")) {
		if s := opsText1(opsAt(pl, "parameters.barmanObjectName")); s != "" {
			return s
		}
	}
	if o.Get("spec.backup.barmanObjectStore") != nil {
		return "barmanObjectStore"
	}
	return ""
}

func (b *opsBk) storages() (out []opsBackupStorage) {
	c := b.c
	for _, cl := range b.clusters {
		if cl.o == nil {
			continue
		}
		var l []opsBackupStorage
		add := func(o *opsObj, at, name, typ, place, secret string) {
			s := opsBackupStorage{Name: name, Cluster: cl.ID, Type: typ, Place: place, Secret: secret, Defined: true, Obj: o.Ref(), UsedBy: []string{}}
			s.Cites = append(s.Cites, c.Cite(o, at, "Where it is defined"))
			l = append(l, s)
		}
		src := cl.o
		if cl.Engine != "everest" && src.Get("spec.backup.storages") != nil {
			m, _ := src.Get("spec.backup.storages").(map[string]any)
			names := make([]string, 0, len(m))
			for n := range m {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				st, _ := m[n].(map[string]any)
				typ := opsText1(st["type"])
				in, _ := st[typ].(map[string]any)
				place := opsBkPlace(in)
				if typ == "filesystem" {
					place = opsText1(opsAt(st, "volume.persistentVolumeClaim.resources.requests.storage"))
					if place != "" {
						place = "a claim of " + place + " per backup"
					}
				}
				add(src, "spec.backup.storages."+n, n, typ, place, opsBkSecretOf(st))
			}
		}
		for i, rp := range opsList(src.Get("spec.backups.pgbackrest.repos")) {
			typ, place := "volume", "a claim of the repository host"
			for _, t := range []string{"s3", "gcs", "azure"} {
				if m, ok := rp[t].(map[string]any); ok {
					typ, place = t, opsBkPlace(m)
				}
			}
			secret := ""
			if typ != "volume" {
				secret = opsBkSecretOf(src.Get("spec.backups.pgbackrest.configuration"))
			}
			add(src, fmt.Sprintf("spec.backups.pgbackrest.repos[%d]", i), opsText1(rp["name"]), typ, place, secret)
		}
		if cl.eng == "cnpg" {
			if m, ok := src.Get("spec.backup.barmanObjectStore").(map[string]any); ok {
				add(src, "spec.backup.barmanObjectStore", "barmanObjectStore", opsCNPGType(m), opsBkPlace(m), opsBkSecretOf(m))
			} else if n := opsCNPGStore(src); n != "" {
				if o := c.Obj("ObjectStore", cl.NS, n); o != nil {
					m, _ := o.Get("spec.configuration").(map[string]any)
					add(o, "spec.configuration", n, opsCNPGType(m), opsBkPlace(m), opsBkSecretOf(m))
				}
			}
		}
		if cl.Engine == "everest" {
			for _, o := range c.Kind("BackupStorage") {
				if o.Metadata.Namespace == cl.NS {
					m, _ := o.Get("spec").(map[string]any)
					add(o, "spec", o.Metadata.Name, opsFirst(o, "spec.type"), opsBkPlace(m), opsBkSecretOf(m))
				}
			}
		}
		// What names a storage: schedules, point-in-time recovery, and the backups themselves.
		use := func(name, who string, o *opsObj, at string) {
			if name == "" {
				return
			}
			i := slices.IndexFunc(l, func(s opsBackupStorage) bool { return s.Name == name })
			if i < 0 {
				l = append(l, opsBackupStorage{Name: name, Cluster: cl.ID, UsedBy: []string{}, Obj: o.Ref(), Cites: []opsCite{c.Cite(o, at, "Named here, and defined nowhere in the capture")}})
				i = len(l) - 1
			}
			if !slices.Contains(l[i].UsedBy, who) {
				l[i].UsedBy = append(l[i].UsedBy, who)
			}
		}
		for _, s := range b.scheduleSpecs(cl) {
			use(s.Storage, s.Name, s.o, s.at)
		}
		if p := "spec.backup.pitr."; src.Str(p+"enabled") == "true" {
			use(opsFirst(src, p+"storageName", p+"backupStorageName"), "point-in-time recovery", src, p+"storageName")
			if m, ok := src.Get(p + "binlogServer.storage.s3").(map[string]any); ok {
				add(src, p+"binlogServer.storage.s3", "binlog server", "s3", opsBkPlace(m), opsBkSecretOf(m))
			}
		}
		for i := range l {
			s := &l[i]
			for _, r := range b.runs {
				if r.cl != cl || r.Storage != s.Name || r.Restore {
					continue
				}
				if r.State == opsRunOK {
					s.OK, s.LastOK = s.OK+1, max(s.LastOK, r.End, r.Start)
				} else if r.State == opsRunFailed {
					s.Failed, s.LastFailed = s.Failed+1, max(s.LastFailed, r.End, r.Start)
				}
			}
			if s.Secret != "" {
				var ct *opsCite
				s.SecretState, s.SecretWhy, ct = b.secret(cl.NS, s.Secret)
				if s.SecretState == "unknown" && s.OK > 0 {
					s.SecretState, s.SecretWhy = "present", "A backup went to this storage at "+opsBkSay(s.LastOK)+", so it was there then."
				}
				if ct != nil {
					s.Cites = append(s.Cites, *ct)
				}
			}
			switch {
			case !s.Defined && len(s.UsedBy) > 0, s.SecretState == "absent", s.Failed > 0 && s.LastFailed > s.LastOK:
				s.Tone = "bad"
			case s.OK > 0:
				s.Tone = "good"
			default:
				s.Tone = "none"
			}
		}
		out = append(out, l...)
	}
	return out
}

func opsCNPGType(m map[string]any) string {
	for k, t := range map[string]string{"azureCredentials": "azure", "googleCredentials": "gcs"} {
		if m[k] != nil {
			return t
		}
	}
	return "s3"
}

// A masked "failed to get secret: secrets" stands before the name in what was read through the mask.
var opsSecretGone = regexp.MustCompile(`(?i)(?:secrets?|\*{3,}) \\*"([^"\\]+)\\*" not found`)

// secret says whether a Secret is known to exist. The collector lists no Secrets, so most of this is what
// others say about it.
func (b *opsBk) secret(ns, name string) (state, why string, cite *opsCite) {
	c := b.c
	if o := c.Obj("Secret", ns, name); o != nil {
		ct := c.Cite(o, "metadata.name", "The Secret is in the capture")
		return "present", "It is in the capture.", &ct
	}
	if x := b.extra.Secret(ns, name); x != nil {
		ct := c.CiteText(opsExtraDir+"secrets.json", `"`+name+`"`, "The Secret was there when the capture was taken")
		return "present", "It was there when the capture was taken.", &ct
	}
	if b.extra.Read(opsStepSecrets, ns) {
		return "absent", "The capture lists the Secrets of " + ns + ", and it is not one of them.", &opsCite{Claim: "The list of Secrets, without " + name, File: opsExtraDir + "secrets.json"}
	}
	if _, ok := c.Files[ns+"/"+name]; ok {
		return "present", "Its certificate is in the capture.", &opsCite{Claim: "The Secret's certificate", File: ns + "/" + name}
	}
	for _, p := range c.Kind("Pod") {
		if p.Metadata.Namespace != ns {
			continue
		}
		if ct := opsPodUsesSecret(p, name); ct != "" {
			cite := c.Cite(p, "metadata.name", p.Metadata.Name+" started with the Secret "+name)
			return "present", "Container " + ct + " of " + p.Metadata.Name + " started with it.", &cite
		}
	}
	if b.missing == nil {
		b.findMissing()
	}
	if ct, ok := b.missing[ns+"/"+name]; ok {
		return "absent", "The capture says it was not found.", &ct
	}
	return "unknown", "The capture does not list Secrets, and nothing in it says whether this one exists.", nil
}

// opsPodUsesSecret names a container that has started and could not have without the Secret.
func opsPodUsesSecret(p *opsObj, name string) string {
	started := map[string]bool{}
	for _, list := range []string{"status.initContainerStatuses", "status.containerStatuses"} {
		for _, st := range opsList(p.Get(list)) {
			for _, s := range []string{"state.running", "state.terminated", "lastState.terminated"} {
				if opsAt(st, s) != nil {
					started[opsText1(st["name"])] = true
				}
			}
		}
	}
	vol := map[string]bool{}
	for _, v := range opsList(p.Get("spec.volumes")) {
		if opsText1(opsAt(v, "secret.secretName")) == name && opsText1(opsAt(v, "secret.optional")) != "true" {
			vol[opsText1(v["name"])] = true
		}
		for _, src := range opsList(opsAt(v, "projected.sources")) {
			if opsText1(opsAt(src, "secret.name")) == name && opsText1(opsAt(src, "secret.optional")) != "true" {
				vol[opsText1(v["name"])] = true
			}
		}
	}
	for _, list := range []string{"spec.initContainers", "spec.containers"} {
		for _, ct := range opsList(p.Get(list)) {
			n := opsText1(ct["name"])
			if !started[n] {
				continue
			}
			for _, e := range opsList(ct["env"]) {
				if opsText1(opsAt(e, "valueFrom.secretKeyRef.name")) == name && opsText1(opsAt(e, "valueFrom.secretKeyRef.optional")) != "true" {
					return n
				}
			}
			for _, e := range opsList(ct["envFrom"]) {
				if opsText1(opsAt(e, "secretRef.name")) == name && opsText1(opsAt(e, "secretRef.optional")) != "true" {
					return n
				}
			}
			for _, vm := range opsList(ct["volumeMounts"]) {
				if vol[opsText1(vm["name"])] {
					return n
				}
			}
		}
	}
	return ""
}

// findMissing collects every "secret … not found" of the capture: events, pods, resources, logs.
func (b *opsBk) findMissing() {
	c := b.c
	b.missing = map[string]opsCite{}
	names := make([]string, 0, len(c.Files))
	for f := range c.Files {
		names = append(names, f)
	}
	sort.Strings(names)
	for _, f := range names {
		if b := path.Base(f); !strings.Contains(f, "/") || strings.HasPrefix(f, "cluster-scope/") || strings.HasPrefix(f, opsExtraDir) || strings.Contains(f, "/var/") || b == "summary.txt" || b == "configmaps.yaml" {
			continue
		}
		ns := strings.SplitN(f, "/", 2)[0]
		data := c.Files[f]
		// The words "not found" are looked for first: the expression alone is slow on megabytes of log.
		for pos, found := 0, 0; found < 200; {
			i := bytes.Index(data[pos:], []byte(`" not found`))
			if i < 0 {
				break
			}
			lo, hi := max(pos, pos+i-300), pos+i+len(`" not found`)
			pos = hi
			m := opsSecretGone.FindSubmatchIndex(data[lo:hi])
			if m == nil {
				continue
			}
			for k := range m {
				m[k] += lo
			}
			found++
			key := string(data[m[2]:m[3]])
			n := bytes.Count(data[:m[0]], []byte("\n")) + 1
			full := []string{ns + "/" + key}
			if strings.HasSuffix(f, "/logs.txt") || strings.HasSuffix(f, ".log") { // an operator can watch other namespaces
				from, to := bytes.LastIndexByte(data[:m[0]], '\n')+1, len(data)
				if i := bytes.IndexByte(data[m[1]:], '\n'); i >= 0 {
					to = m[1] + i
				}
				for _, cl := range b.clusters {
					if cl.NS != ns && bytes.Contains(data[from:to], []byte(cl.NS)) {
						full = append(full, cl.NS+"/"+key)
					}
				}
			}
			for _, k := range full {
				if _, ok := b.missing[k]; !ok {
					b.missing[k] = c.CiteLine(f, n, key, "The Secret "+key+" was not found")
				}
			}
		}
	}
}
