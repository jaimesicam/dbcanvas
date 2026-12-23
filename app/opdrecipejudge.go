package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// opdrecipejudge.go reads what came of a recipe against what it expects. It says what was seen, and
// where the evidence ends it says that.

type opdVerdict struct {
	Tone string          `json:"tone"` // ok: as expected | warn: the reason was seen | danger: an error | quiet: not enough seen
	Says string          `json:"says"`
	Rows []opdVerdictRow `json:"rows"`
}

type opdVerdictRow struct {
	Tone string `json:"tone"`
	Text string `json:"text"`
	Pass string `json:"pass,omitempty"`
	Call string `json:"call,omitempty"`
	At   int64  `json:"at,omitempty"`
}

// opdRecipeSeen is the evidence in one place, oldest first.
type opdRecipeSeen struct {
	passes []*opdPass
	snap   *opdSnapshot
	log    []opdLogLine
	rows   []opdVerdictRow
}

func (s *opdRecipeSeen) row(tone, text string, p *opdPass, call string) {
	if slices.ContainsFunc(s.rows, func(r opdVerdictRow) bool { return r.Text == text }) || len(s.rows) >= 40 {
		return
	}
	r := opdVerdictRow{Tone: tone, Text: text, Call: call}
	if p != nil {
		r.Pass, r.At = p.ID, p.Start
	}
	s.rows = append(s.rows, r)
}

// opdRecipeJudge is the verdict on a recipe's run: the passes since it began, the snapshot when one was taken, the log.
func opdRecipeJudge(rec opdRecipe, passes []*opdPass, snapshot *opdSnapshot, log []opdLogLine) opdVerdict {
	s := &opdRecipeSeen{snap: snapshot, passes: slices.Clone(passes), log: slices.Clone(log)}
	s.passes = slices.DeleteFunc(s.passes, func(p *opdPass) bool { return p == nil })
	slices.SortStableFunc(s.passes, func(a, b *opdPass) int { return int(max(min(a.Start-b.Start, 1), -1)) })
	for _, p := range s.passes {
		s.log = append(s.log, p.Log...)
	}
	slices.SortStableFunc(s.log, func(a, b opdLogLine) int { return int(max(min(a.At-b.At, 1), -1)) })
	s.log = slices.CompactFunc(s.log, func(a, b opdLogLine) bool { return a.At == b.At && a.Msg == b.Msg && a.Raw == b.Raw })
	judge := map[string]func(*opdRecipeSeen) (string, string){"restarted": opdJudgeRestarted, "initializing": opdJudgeInitializing, "smartupdate": opdJudgeSmart, "password": opdJudgePassword,
		"backup": opdJudgeBackup, "deleting": opdJudgeDeleting, "fight": opdJudgeFight, "scale": opdJudgeScale}[rec.ID]
	v := opdVerdict{Tone: "quiet", Says: "No pass was seen since the recipe began.", Rows: []opdVerdictRow{}}
	if judge == nil || (len(s.passes) == 0 && len(s.log) == 0 && snapshot == nil) {
		return v
	}
	v.Tone, v.Says = judge(s)
	v.Says = k8sMaskText(v.Says)
	if s.rows != nil {
		v.Rows = s.rows
	}
	for i := range v.Rows {
		v.Rows[i].Text = k8sMaskText(v.Rows[i].Text)
	}
	return v
}

// ---------------------------------------------------------------- the evidence

type opdSeenCall struct {
	p *opdPass
	c *opdCall
}

func (s *opdRecipeSeen) calls(ok func(c *opdCall) bool) (out []opdSeenCall) {
	for _, p := range s.passes {
		for i := range p.Calls {
			if ok(&p.Calls[i]) {
				out = append(out, opdSeenCall{p, &p.Calls[i]})
			}
		}
	}
	return out
}

// opdNewObject: the write made the object. An operator that applies its objects (PostgreSQL's) has no
// Create: its Patch of something that was not there is one.
func opdNewObject(c *opdCall) bool {
	return c.Group == "api" && c.Err == "" && !c.Noop && (c.Verb == "Create" || (c.Verb == "Patch" && c.Before == "" && len(c.Diff) == 0 && c.Sent != ""))
}

func opdWrites(c *opdCall, kinds ...string) bool {
	return c.Group == "api" && c.Err == "" && !c.Noop && (c.Verb == "Create" || c.Verb == "Update" || c.Verb == "Patch") && slices.Contains(kinds, c.Kind)
}

// marks are the times a marker was reached, by the end of its function's name.
func (s *opdRecipeSeen) marks(fns ...string) (out []opdStepRun, in []*opdPass) {
	for _, p := range s.passes {
		for _, r := range p.Steps {
			for _, f := range fns {
				if r.Func == f || strings.HasSuffix(r.Func, "."+f) {
					out, in = append(out, r), append(in, p)
					break
				}
			}
		}
	}
	return out, in
}

func opdValueOf(r opdStepRun, name string) string {
	for _, v := range r.Values {
		if v.Name == name || strings.HasSuffix(v.Name, "."+name) {
			return strings.Trim(v.Value, `"`)
		}
	}
	return ""
}

func (s *opdRecipeSeen) says(re *regexp.Regexp) (l *opdLogLine) {
	for i := range s.log {
		if re.MatchString(s.log[i].Msg) || re.MatchString(s.log[i].Err) {
			l = &s.log[i]
		}
	}
	return l
}

func opdLineText(l *opdLogLine) string {
	t := l.Msg
	for _, kv := range l.KV {
		if slices.Contains([]string{"pod", "reason", "holder", "user", "backup", "job", "sts", "sfs", "statefulset", "finalizer", "state", "status", "error", "err"}, kv.Name) && kv.Value != "" {
			t += ", " + kv.Name + " " + kv.Value
		}
	}
	if l.Err != "" {
		t += ": " + l.Err
	}
	return t
}

// lastErr is the error the newest pass that ended has, nil when it ended well.
func (s *opdRecipeSeen) lastErr() *opdPass {
	for _, p := range slices.Backward(s.passes) {
		if p.DurMs >= 0 {
			if p.Err != "" {
				return p
			}
			return nil
		}
	}
	return nil
}

func (s *opdRecipeSeen) stuckPass() *opdPass {
	for _, p := range slices.Backward(s.passes) {
		if p.DurMs < 0 {
			return p
		}
	}
	return nil
}

// field is what a diff changed, as one line, the lines about versions of the object left out.
func opdDiffSays(d []opdDiffLine) string {
	was, now := []string{}, []string{}
	for _, l := range d {
		t := strings.TrimSpace(l.Text)
		if t == "" || strings.HasPrefix(t, "resourceVersion:") || strings.HasPrefix(t, "generation:") {
			continue
		}
		// A label often stands on the object and on its pod template: once is enough.
		switch {
		case l.Op == "-" && !slices.Contains(was, t):
			was = append(was, t)
		case l.Op == "+" && !slices.Contains(now, t):
			now = append(now, t)
		}
	}
	cut := func(l []string) string {
		s := strings.Join(l[:min(len(l), 3)], "; ")
		if len(l) > 3 {
			s += fmt.Sprintf(" and %d more", len(l)-3)
		}
		return s
	}
	switch {
	case len(was) == 0 && len(now) == 0:
		return ""
	case len(was) == 0:
		return "new: " + cut(now)
	case len(now) == 0:
		return "gone: " + cut(was)
	}
	return cut(was) + " → " + cut(now)
}

func (x opdSeenCall) text() string {
	verb := map[string]string{"Create": "Created", "Update": "Changed", "Patch": "Changed", "Delete": "Deleted"}[x.c.Verb]
	if opdNewObject(x.c) {
		verb = "Created"
	}
	t := orDefault(verb, x.c.Verb) + " " + strings.TrimSpace(x.c.Kind+" "+x.c.Name)
	if d := opdDiffSays(x.c.Diff); d != "" && x.c.Verb != "Create" {
		t += " (" + d + ")"
	}
	return t
}

func opdDeletesPod(c *opdCall) bool {
	return c.Group == "api" && c.Verb == "Delete" && c.Kind == "Pod" && c.Err == ""
}

// ---------------------------------------------------------------- the eight

func opdJudgeRestarted(s *opdRecipeSeen) (tone, says string) {
	writes := s.calls(func(c *opdCall) bool { return opdWrites(c, "StatefulSet", "Deployment") && !opdNewObject(c) })
	gone := s.calls(opdDeletesPod)
	var cause *opdSeenCall
	for i := range writes {
		w := writes[i]
		s.row("warn", w.text(), w.p, w.c.ID)
		if cause == nil || (len(gone) > 0 && w.p.Start <= gone[0].p.Start) {
			cause = &w
		}
	}
	names := []string{}
	for _, g := range gone {
		s.row("warn", g.text(), g.p, g.c.ID)
		if !slices.Contains(names, g.c.Name) {
			names = append(names, g.c.Name)
		}
	}
	for _, l := range s.log { // its marker may have been taken out by then
		if strings.HasPrefix(l.Msg, "Rolling out instance") {
			for _, kv := range l.KV {
				if kv.Name == "pod" && !slices.Contains(names, kv.Value) {
					names = append(names, kv.Value)
				}
			}
		}
	}
	if runs, in := s.marks("RolloutRestart", "killContainer"); len(runs) > 0 {
		s.row("warn", runs[0].Name+" was reached "+opdTimes(len(runs)), in[0], "")
		if cause == nil {
			return "warn", "A password or a setting made it: the operator restarts what reads that as it starts."
		}
	}
	if cause != nil {
		t := "The operator wrote " + cause.c.Kind + " " + cause.c.Name
		if d := opdDiffSays(cause.c.Diff); d != "" {
			t += " (" + d + ")"
			same := 0
			for _, w := range writes {
				if w.p == cause.p && w.c.Name != cause.c.Name && opdDiffSays(w.c.Diff) == d {
					same++
				}
			}
			if same > 0 {
				t += fmt.Sprintf(" and %d more with the same change", same)
			}
		}
		if cause.p.Why.Text != "" {
			t += ", in a pass that came because " + opdLower(cause.p.Why.Text)
		}
		for _, c := range cause.p.Chain {
			if c.Call == "" || c.Call == cause.c.ID { // not every object the same pass wrote
				s.row("quiet", c.Label, cause.p, c.Call)
			}
		}
		if len(names) > 0 {
			return "warn", t + ". Then it deleted " + strings.Join(names, ", ") + "."
		}
		return "warn", t + ". No pod was deleted yet."
	}
	// PostgreSQL: a setting that needs a restart restarts the program and leaves the pods.
	if runs, in := s.marks("RestartPendingMembers"); len(runs) > 0 && len(names) == 0 {
		for _, w := range s.calls(func(c *opdCall) bool { return opdWrites(c, "PostgresCluster") && len(c.Diff) > 0 }) {
			s.row("warn", w.text(), w.p, w.c.ID)
		}
		roles := []string{}
		for i, r := range runs {
			role := orDefault(opdValueOf(r, "role"), "every member")
			s.row(map[bool]string{true: "danger", false: "warn"}[r.Err != ""], strings.TrimSpace(r.Name+", "+role+" "+r.Err), in[i], "")
			if !slices.Contains(roles, role) {
				roles = append(roles, role)
			}
		}
		return "warn", "The operator had Patroni restart PostgreSQL inside the pods (" + strings.Join(roles, ", then ") + "), because a setting was changed that needs it. The pods themselves stayed."
	}
	if len(names) > 0 {
		return "warn", "The operator deleted " + strings.Join(names, ", ") + ". The write that made it do so was before this recipe began: a restart that had begun goes on from pass to pass."
	}
	if p := s.lastErr(); p != nil {
		return "danger", "The last pass failed before it came to the pods: " + p.Err
	}
	return "ok", "The operator wrote no StatefulSet and deleted no pod in these passes."
}

func opdTimes(n int) string {
	if n == 1 {
		return "once"
	}
	return fmt.Sprintf("%d times", n)
}

func opdLower(s string) string {
	if len(s) > 1 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'a' && s[1] <= 'z' && strings.Contains(s, " ") && !regexp.MustCompile(`^\w*[a-z][A-Z]`).MatchString(s) && !regexp.MustCompile(`^(Secret|Pod|Service|Job|Lease)\b`).MatchString(s) {
		return strings.ToLower(s[:1]) + s[1:]
	}
	return s
}

var (
	opdWaitLine   = regexp.MustCompile(`(?i)^(can't start|waiting|wait for|wait until|not all |.*is not ready|.*are not ready|cluster is not ready|pod is waiting|pod is not running|.*in progress|.*is holding the lock)`)
	opdSmartWait  = regexp.MustCompile(`(?i)can't start(/continue)? 'SmartUpdate'|waiting for config RS|waiting for all replicas|pod is waiting|pod is not running|not present in hostgroup|waiting for pod to be present`)
	opdSmartDone  = regexp.MustCompile(`(?i)^smart update finished`)
	opdSmartBegin = regexp.MustCompile(`(?i)statefulset (was|is) changed|apply changes to|rolling out instance`)
	opdUserWait   = regexp.MustCompile(`(?i)MySQL is not ready|Waiting for mysql pods rollout|Waiting for smart update to finish|User secret is invalid|Waiting for passwords|not propagated`)
	opdUserDone   = regexp.MustCompile(`(?i)Password updated|User password updated|Internal secrets? updated|Updated internal secret|Discarded old user passwords|Old password discarded`)
	opdBackWait   = regexp.MustCompile(`(?i)holding the lock|not ready for backup|Waiting to finish another|Waiting for backup to start|Can't start backup|deadlin|didn't start|crunchy reconciler`)
	opdBackDone   = regexp.MustCompile(`(?i)^backup (succeeded|completed|finished)`)
	opdGoneWait   = regexp.MustCompile(`(?i)finalizer|waiting for pods to be deleted|waiting for termination|cannot delete|deleting rs pods|Deleting MySQL pods`)
)

func (s *opdRecipeSeen) snapRows() (stuck *opdGo) {
	if s.snap == nil {
		return nil
	}
	for _, g := range s.snap.Groups {
		for i := range g.Rows {
			x := &g.Rows[i]
			if x.Purpose != "worker" || x.Wait.Kind == "idle" {
				continue
			}
			t := x.Name
			if x.Object != "" {
				t += " on " + x.Object
			}
			if x.Wait.Kind == "running" {
				s.row("ok", t+" is working", nil, "")
				continue
			}
			t += " waits for " + orDefault(x.Wait.Text, x.Wait.Kind)
			if x.SinceMs > 1000 {
				t += fmt.Sprintf(", for %d s", x.SinceMs/1000)
			}
			s.row(orDefault(x.Tone, "warn"), t, nil, "")
			if stuck == nil || x.SinceMs > stuck.SinceMs {
				stuck = x
			}
		}
	}
	return stuck
}

func opdJudgeInitializing(s *opdRecipeSeen) (tone, says string) {
	stuck := s.snapRows()
	if p := s.lastErr(); p != nil {
		s.row("danger", p.Err, p, "")
		return "danger", "The passes end in an error, so the state cannot move on: " + p.Err
	}
	if stuck != nil && stuck.SinceMs > 10000 {
		return "warn", "A worker waits inside its pass for " + orDefault(stuck.Wait.Text, stuck.Wait.Kind) + ". The pass goes on when that comes."
	}
	if l := s.says(opdWaitLine); l != nil {
		s.row("warn", opdLineText(l), nil, "")
		return "warn", "The operator says what it waits for: " + opdLineText(l)
	}
	if p := s.stuckPass(); p != nil {
		return "warn", "A pass over " + p.Object + " began and has not ended. A snapshot shows what it waits for."
	}
	if len(s.passes) > 0 {
		return "quiet", fmt.Sprintf("%s ended without an error, and the log names nothing it waits for. The status follows the pods: see which of them is not ready.", opdPassesN(len(s.passes)))
	}
	if s.snap != nil {
		return "quiet", "No pass came. The snapshot: " + strings.TrimSuffix(orDefault(s.snap.Verdict, "the operator is idle"), ".") + "."
	}
	return "quiet", "Nothing was seen that says what it waits for."
}

func opdPassesN(n int) string {
	if n == 1 {
		return "1 pass"
	}
	return fmt.Sprintf("%d passes", n)
}

func opdJudgeSmart(s *opdRecipeSeen) (tone, says string) {
	begun, _ := s.marks("smartUpdate", "rolloutInstances")
	waits, in := s.marks("waitPodRestart", "waitPXCSynced", "waitUntilOnline", "waitHostgroups", "deletePodAndWait", "rolloutInstance", "switchOverAndWait")
	last := ""
	for i, w := range waits {
		who := orDefault(opdValueOf(w, "pod.Name"), orDefault(opdValueOf(w, "host"), orDefault(opdValueOf(w, "instance.Name"), opdValueOf(w, "target.Name"))))
		last = w.Name + strings.TrimRight(": "+who, ": ")
		if w.DurUS < 0 {
			s.row("warn", last+", still waiting", in[i], "")
		} else {
			s.row("ok", last, in[i], "")
		}
	}
	answers, ain := s.marks("WsrepLocalStateComment")
	for i, x := range answers {
		if len(x.Values) > 0 {
			s.row("quiet", "The node answered "+strings.Trim(x.Values[0].Value, `"`), ain[i], "")
		}
	}
	if p := s.lastErr(); p != nil {
		s.row("danger", p.Err, p, "")
		return "danger", "The pass that restarts the pods fails: " + p.Err
	}
	wait, done := s.says(opdSmartWait), s.says(opdSmartDone)
	if wait != nil && (done == nil || wait.At > done.At) {
		s.row("warn", opdLineText(wait), nil, "")
		return "warn", "Smart update holds: " + opdLineText(wait)
	}
	if n := len(waits); n > 0 && waits[n-1].DurUS < 0 {
		return "warn", "It waits now. " + last + "."
	}
	if done != nil {
		return "ok", "Smart update ran to its end."
	}
	if s.says(opdSmartBegin) != nil || len(waits) > 0 {
		return "ok", "Smart update moves on: " + orDefault(last, "a pod was restarted") + "."
	}
	if len(begun) > 0 {
		return "quiet", "Smart update was reached " + opdTimes(len(begun)) + " and found nothing to restart: the pods run what they should, or a proxy is not ready yet."
	}
	return "quiet", "Smart update was not reached in " + opdPassesN(len(s.passes)) + ": something earlier in the pass ends it."
}

func opdJudgePassword(s *opdRecipeSeen) (tone, says string) {
	sent, in := s.marks("UpdateUserPass", "UpdateUserPasswords", "UpdateUserPassWithoutDP")
	// PostgreSQL: each pass works out what it would write, and runs psql only when that is new.
	pg := false
	runs, rin := s.marks("WriteUsersInPostgreSQL")
	for i, x := range runs {
		if slices.ContainsFunc(rin[i].Calls, func(c opdCall) bool { return c.Group == "exec" && strings.Contains(c.Text, "psql") }) {
			sent, in, pg = append(sent, x), append(in, rin[i]), true
		}
	}
	for i, x := range sent {
		who := orDefault(opdValueOf(x, "user.Name"), opdValueOf(x, "name"))
		s.row(map[bool]string{true: "danger", false: "ok"}[x.Err != ""], strings.TrimRight(x.Name+": "+who, ": ")+strings.TrimRight(" "+x.Err, " "), in[i], "")
	}
	copies := s.calls(func(c *opdCall) bool { return opdWrites(c, "Secret") })
	for _, c := range copies {
		s.row("ok", c.text(), c.p, c.c.ID)
	}
	if p := s.lastErr(); p != nil {
		s.row("danger", p.Err, p, "")
		return "danger", "The pass fails, so the password is not changed everywhere: " + p.Err
	}
	wait, done := s.says(opdUserWait), s.says(opdUserDone)
	if wait != nil && (done == nil || wait.At > done.At) {
		s.row("warn", opdLineText(wait), nil, "")
		return "warn", "The change waits: " + opdLineText(wait)
	}
	switch {
	case pg && len(copies) > 0:
		return "ok", "The users were written in PostgreSQL with psql, and the Secret has a verifier made from the new password."
	case pg:
		return "ok", "The users were written in PostgreSQL with psql."
	case len(runs) > 0:
		return "warn", "The operator worked out the users and wrote nothing in PostgreSQL: what it would write is what it wrote last time."
	case len(sent) > 0 && len(copies) > 0:
		return "ok", "The password was changed in the database, and the operator's own copy was brought up to date."
	case len(sent) > 0:
		return "ok", "The password was sent to the database. The operator's own copy follows when every pod uses it."
	case done != nil:
		return "ok", "The log says it was done: " + opdLineText(done)
	}
	if n, _ := s.marks("updateUsers", "updateSysUsers"); len(n) > 0 {
		return "warn", "The operator saw that the Secrets differ, and sent nothing to the database: it does so when the cluster is ready."
	}
	if n, _ := s.marks("reconcileUsers", "reconcilePostgresUserSecrets"); len(n) > 0 {
		return "warn", "The operator looked at the users and found no difference: the Secret that was changed is not the one it reads, or the change came before."
	}
	return "quiet", "The users' step was not reached in " + opdPassesN(len(s.passes)) + "."
}

func opdJudgeBackup(s *opdRecipeSeen) (tone, says string) {
	jobs := s.calls(func(c *opdCall) bool {
		return c.Kind == "Job" && (opdNewObject(c) || (c.Group == "api" && c.Verb == "Create"))
	})
	for _, j := range jobs {
		s.row(map[bool]string{true: "danger", false: "ok"}[j.c.Err != ""], strings.TrimSpace(j.text()+" "+j.c.Err), j.p, j.c.ID)
	}
	if p := s.lastErr(); p != nil && strings.Contains(strings.ToLower(p.Controller), "backup") {
		s.row("danger", p.Err, p, "")
		return "danger", "The backup's pass fails: " + p.Err
	}
	if l, done := s.says(opdBackWait), s.says(opdBackDone); l != nil && len(jobs) == 0 && (done == nil || l.At > done.At) {
		s.row("warn", opdLineText(l), nil, "")
		return "warn", "The backup waits: " + opdLineText(l)
	}
	sent, in := s.marks("(*managedBackups).Start", "(*Backup).Start", "startBackup")
	made := ""
	if len(jobs) > 0 {
		made = "The Job " + jobs[len(jobs)-1].c.Name + " was created. "
	}
	if l := s.says(opdBackDone); l != nil {
		s.row("ok", opdLineText(l), nil, "")
		return "ok", made + "The backup ran to its end: " + opdLineText(l) + "."
	}
	if made != "" {
		return "ok", made + "From here on it is up to its pod: look at its events and its log."
	}
	if len(sent) > 0 {
		s.row("ok", sent[0].Name, in[0], "")
		return "ok", "The operator asked for the backup. Whether it runs is up to the program that takes it: look at the pbm-agent or the Job."
	}
	chain := []string{}
	for _, f := range []string{"tryAcquireLease", "handleLease", "getBackupInProgress", "CanBackup", "HasActiveJobs", "AcquireLease", "getBackupSource", "validateStorage", "failIfClusterIsNotReady", "createBackupJob"} {
		if r, rin := s.marks(f); len(r) > 0 {
			chain = append(chain, r[0].Name)
			s.row(map[bool]string{true: "danger", false: "quiet"}[r[0].Err != ""], strings.TrimSpace(r[0].Name+" "+r[0].Err), rin[0], "")
		}
	}
	if len(chain) > 0 {
		return "warn", "The pass came as far as \"" + chain[len(chain)-1] + "\" and made no Job."
	}
	return "quiet", "No pass of the backup controller was seen."
}

func opdJudgeDeleting(s *opdRecipeSeen) (tone, says string) {
	all, ain := s.marks("deletePXCPods", "deleteStatefulSetPods", "deleteStatefulSet", "deletePVC", "deleteCerts", "handleFinalizers", "applyFinalizers", "deleteMySQLPods", "deleteMySQLPvc",
		"checkFinalizers", "deletePSMDBPods", "deleteReplset", "deletePvcFinalizer", "deleteAllPITRChunks", "runFinalizers", "deleteBackups", "deletePVCAndSecrets", "stopExternalWatchers", "handleDelete", "deleteInstances")
	// These two are gone through in every pass, also of a cluster that nobody deletes.
	var runs []opdStepRun
	var in []*opdPass
	if slices.ContainsFunc(all, func(r opdStepRun) bool {
		return r.Err != "" || !(strings.HasSuffix(r.Func, ".handleDelete") || strings.HasSuffix(r.Func, ".deleteStatefulSet"))
	}) {
		runs, in = all, ain
	}
	var bad *opdStepRun
	for i := range runs {
		r := runs[i]
		s.row(map[bool]string{true: "warn", false: "ok"}[r.Err != ""], strings.TrimSpace(r.Name+" "+r.Err), in[i], "")
		if r.Err != "" {
			bad = &runs[i]
		} else if bad != nil && bad.Func == r.Func {
			bad = nil // it failed, and then it did not
		}
	}
	off := s.calls(func(c *opdCall) bool {
		return opdWrites(c, "PerconaXtraDBCluster", "PerconaServerMySQL", "PerconaServerMongoDB", "PerconaPGCluster", "PostgresCluster") &&
			slices.ContainsFunc(c.Diff, func(d opdDiffLine) bool { return d.Op == "-" && strings.Contains(d.Text, "percona.com/") })
	})
	for _, c := range off {
		s.row("ok", c.text(), c.p, c.c.ID)
	}
	if bad != nil {
		return "warn", "\"" + bad.Name + "\" does not finish: " + bad.Err
	}
	if p := s.lastErr(); p != nil {
		s.row("danger", p.Err, p, "")
		return "danger", "The pass that deletes fails: " + p.Err
	}
	if l := s.says(opdGoneWait); l != nil && len(off) == 0 {
		s.row("warn", opdLineText(l), nil, "")
		return "warn", "The operator is at it: " + opdLineText(l)
	}
	if len(off) > 0 {
		return "ok", "A finalizer was taken off. When none is left, Kubernetes deletes the object."
	}
	if len(runs) > 0 {
		return "ok", "The finalizers ran and none of them reported an error."
	}
	return "quiet", "No finalizer ran in " + opdPassesN(len(s.passes)) + ": the cluster is not being deleted."
}

// opdFoughtBy names who else wrote the object of a fight; own are the operator's own names as a writer.
func opdFoughtBy(v *opdVerdict, changes []k8sEntry, own map[string]string) {
	if v.Tone != "warn" {
		return
	}
	n := map[string]int{}
	for _, e := range changes {
		by := opdwManager(e.By)
		if e.Op == jMod && e.Spec && by != "" && own[by] == "" && strings.Contains(v.Says+" ", e.Kind+" "+e.Name+" ") {
			n[by]++
		}
	}
	for _, by := range opdwByCount(n) {
		v.Rows = append(v.Rows, opdVerdictRow{Tone: "warn", Text: by + " wrote it " + opdTimes(n[by])})
	}
	if len(n) > 0 {
		v.Says += " It was also written by " + strings.Join(opdwByCount(n), ", ") + "."
	} else {
		v.Says += " Who that is was not seen: the changes of the object in Kubernetes States may tell."
	}
}

// opdNotReady adds the pods that keep the state from being ready now.
func opdNotReady(v *opdVerdict, f *opdDoFacts) {
	state := orDefault(opdDoStr(f.CR, "status", "state"), opdDoStr(f.CR, "status", "phase"))
	names := []string{}
	for _, p := range f.Pods {
		if !p.Ready {
			names = append(names, p.Name)
		}
	}
	text := ""
	switch {
	case len(names) > 0:
		text = "Not ready now: " + strings.Join(names, ", ") + ". Its events and its log say why."
		if len(names) > 1 {
			text = "Not ready now: " + strings.Join(names, ", ") + ". Their events and logs say why."
		}
		if v.Tone == "quiet" || v.Tone == "ok" {
			v.Tone = "warn"
		}
	case state != "":
		text = "Every pod of " + f.Name + " is ready now, and its state is \"" + state + "\"."
		if state == "ready" {
			v.Tone, v.Says = "ok", ""
		}
	default:
		return
	}
	v.Rows = append(v.Rows, opdVerdictRow{Tone: v.Tone, Text: text})
	v.Says = strings.TrimSpace(text + " " + v.Says)
}

// opdStillThere adds what a cluster that is being deleted still waits for: its finalizers.
func opdStillThere(v *opdVerdict, objs []map[string]any) {
	for _, o := range objs {
		what := opdDoStr(o, "kind") + " " + opdDoStr(o, "metadata", "name")
		own, other := []string{}, []string{}
		for _, f := range opdArr(o, "metadata", "finalizers") {
			name, _ := f.(string)
			host, _, _ := strings.Cut(name, "/")
			if strings.HasSuffix(host, "percona.com") || strings.HasSuffix(host, "crunchydata.com") || strings.HasPrefix(name, "delete-") {
				own = append(own, name)
			} else {
				other = append(other, name)
			}
		}
		says := what + " is still there"
		switch {
		case len(own) > 0:
			says += ", held by " + strings.Join(own, ", ") + ": the operator takes each off when it is done with it."
		case len(other) > 0:
			says += "."
		default:
			says += ", with no finalizer left: Kubernetes is about to remove it."
		}
		if len(other) > 0 {
			says += " " + strings.Join(other, ", ") + " is not the operator's: whoever set it has to take it off."
		}
		v.Rows = append(v.Rows, opdVerdictRow{Tone: "warn", Text: says})
		if v.Tone != "danger" {
			v.Tone = "warn"
		}
		v.Says = says + " " + v.Says
	}
}

func opdJudgeFight(s *opdRecipeSeen) (tone, says string) {
	type obj struct {
		name   string
		n      int
		passes map[string]bool
		fields map[string]int
		last   opdSeenCall
	}
	by := map[string]*obj{}
	for _, w := range s.calls(func(c *opdCall) bool { return c.Kind != "Event" && c.Kind != "Lease" && opdWrites(c, c.Kind) }) {
		k := w.c.Kind + " " + w.c.Name
		o := by[k]
		if o == nil {
			o = &obj{name: k, passes: map[string]bool{}, fields: map[string]int{}}
			by[k] = o
		}
		o.n++
		o.passes[w.p.ID] = true
		o.last = w
		for _, d := range w.c.Diff {
			if d.Op == "+" || d.Op == "-" {
				o.fields[d.Op+strings.TrimSpace(d.Text)]++
			}
		}
	}
	var worst *obj
	for _, k := range sortedKeysOf(by) {
		o := by[k]
		if len(o.passes) < 3 {
			continue
		}
		s.row("warn", o.last.text()+", in "+opdPassesN(len(o.passes)), o.last.p, o.last.c.ID)
		if worst == nil || len(o.passes) > len(worst.passes) {
			worst = o
		}
	}
	if worst != nil {
		same := false
		for _, n := range worst.fields {
			same = same || n >= 3
		}
		if same {
			return "warn", "The operator makes the same change to " + worst.name + " in pass after pass. Something else changes it back in between."
		}
		return "warn", "The operator writes " + worst.name + " in " + opdPassesN(len(worst.passes)) + ", with a different change each time."
	}
	// Without traced passes, only the same outcome again and again can be seen.
	did := map[string]int{}
	for _, p := range s.passes {
		if p.Class == "changes" && p.Did != "" && !strings.HasPrefix(p.Did, "Updated the status of") { // the status follows the pods
			did[p.Did] += max(p.Fold, 1)
		}
	}
	for _, d := range sortedKeysOf(did) {
		if did[d] >= 3 {
			s.row("warn", fmt.Sprintf("%s, %s", d, opdTimes(did[d])), nil, "")
			return "warn", "The passes do the same again and again: " + d + "."
		}
	}
	return "ok", "No object was changed over and over in " + opdPassesN(len(s.passes)) + "."
}

var opdSizeErr = regexp.MustCompile(`(?i)\bsize\b.*(must|should|requires|allowed|at least|at most|odd)|unsafeFlags`)

func opdJudgeScale(s *opdRecipeSeen) (tone, says string) {
	sizes, in := s.marks("deploy", "reconcileDatabase", "reconcileReplset", "setSafeDefaults", "updateConfigMembers")
	took := ""
	for i, r := range sizes {
		for _, n := range []string{"cr.Spec.PXC.Size", "cr.Spec.MySQL.Size", "replset.Size", "rs.Size", "spec.PXC.Size"} {
			if v := opdValueOf(r, n); v != "" {
				took = v
				s.row("quiet", r.Name+": size "+v, in[i], "")
			}
		}
	}
	if p := s.lastErr(); p != nil {
		s.row("danger", p.Err, p, "")
		if opdSizeErr.MatchString(p.Err) {
			return "danger", "The operator refuses the size, and changes nothing until it is put right: " + p.Err
		}
		return "danger", "The pass fails before the size is used: " + p.Err
	}
	writes := s.calls(func(c *opdCall) bool {
		return opdWrites(c, "StatefulSet", "Deployment", "PostgresCluster") && (opdNewObject(c) || slices.ContainsFunc(c.Diff, func(d opdDiffLine) bool { return strings.Contains(d.Text, "replicas:") && d.Op != " " }))
	})
	for _, w := range writes {
		s.row("ok", w.text(), w.p, w.c.ID)
	}
	if made := slices.IndexFunc(writes, func(w opdSeenCall) bool { return w.c.Kind == "StatefulSet" && opdNewObject(w.c) }); made >= 0 {
		return "ok", writes[made].text() + " for the new pod. The pod is up to Kubernetes now: whether it finds a node and a volume."
	}
	if len(writes) > 0 {
		return "ok", writes[len(writes)-1].text() + ". The new pod is up to Kubernetes now: whether it finds a node and a volume."
	}
	if l := s.says(regexp.MustCompile(`(?i)PVC resize|resize in progress`)); l != nil {
		s.row("warn", opdLineText(l), nil, "")
		return "warn", "The volumes are being made larger, and the StatefulSet waits for that: " + opdLineText(l)
	}
	if took != "" {
		return "warn", "The operator took the size " + took + " and wrote no StatefulSet: it has that size already. Check that the size was changed in the object it reads."
	}
	return "quiet", "The size was not reached in " + opdPassesN(len(s.passes)) + "."
}
