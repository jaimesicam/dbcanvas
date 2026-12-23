package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

// opdrecipes.go: a recipe is a question with the markers that answer it, what sets it off, what to
// expect and what would be unusual. The same eight for each of the four Percona operators, with each
// one's own functions. opdrecipejudge.go reads what came of one.

type opdRecipeTrigger struct {
	Action string            `json:"action"` // "": something you do yourself, as Says tells
	Args   map[string]string `json:"args"`
	Says   string            `json:"says"`
}

type opdRecipeChecked struct {
	Operator string   `json:"-"`
	Versions []string `json:"-"`
}

// MarshalJSON: the page shows it as a line, and none when it is empty.
func (c opdRecipeChecked) MarshalJSON() ([]byte, error) {
	if len(c.Versions) == 0 {
		return opdDoJSON(""), nil
	}
	return opdDoJSON("version " + strings.Join(c.Versions, ", ")), nil
}

type opdRecipe struct {
	ID       string            `json:"id"`
	Question string            `json:"question"`
	Level    string            `json:"level"` // watch | watch + snapshot | trace | step
	Markers  []opdMarker       `json:"markers"`
	Groups   []string          `json:"groups"` // api | db | exec
	Trigger  *opdRecipeTrigger `json:"trigger"`
	Expect   []string          `json:"expect"`
	Unusual  []string          `json:"unusual"`
	Versions string            `json:"versions"` // the range it is meant for
	Checked  opdRecipeChecked  `json:"checked"`  // the releases every function of it was found in, live
	Reads    string            `json:"reads"`    // how the outcome is judged
	Says     string            `json:"says"`     // the same as Reads, for a list
	Why      string            `json:"why,omitempty"`
	operator string
}

// opdMark is a marker as written down: names as in opdStepDef, and what to read there.
type opdMark struct {
	Func  string
	Label string
	Exprs []string // only names of the function's own arguments, never one that holds a password
	Ret   bool     // at the returns
	Stop  bool
	Step  string
}

type opdRecipeDef struct {
	Marks   []opdMark
	Groups  []string
	Trigger *opdRecipeTrigger
	Expect  []string
	Unusual []string
}

func opdTrace(fn, label, step string, exprs ...string) opdMark {
	return opdMark{Func: fn, Label: label, Step: step, Exprs: exprs}
}
func opdBack(fn, label, step string) opdMark {
	return opdMark{Func: fn, Label: label, Step: step, Ret: true}
}
func opdHalt(fn, label, step string) opdMark {
	return opdMark{Func: fn, Label: label, Step: step, Stop: true}
}

// opdRecipeKinds are the questions, in the order they are offered, and how each is read.
var opdRecipeKinds = []struct{ ID, Question, Level, Reads string }{
	{"restarted", "Why did the operator restart my pods?", "trace", "Looks for the write to a StatefulSet whose diff changed the pods, then for the pods that were deleted after it."},
	{"initializing", "Why is the cluster stuck in initializing?", "watch + snapshot", "Looks for passes that end in an error or never end, for what the log waits for, and for a worker that waits in the snapshot."},
	{"smartupdate", "Why is smart update not moving on?", "trace", "Looks for the last thing smart update waited for: a backup, a pod that is not ready, or the database's answer."},
	{"password", "A password change is not applied", "trace", "Looks for the statements sent to the database after the Secret changed, and for the operator's own copy being written."},
	{"backup", "The backup stays in Starting", "step", "Looks for the check the backup stops at: the cluster's state, the lock, the storage, or the Job."},
	{"deleting", "Deleting the cluster hangs", "trace", "Looks for the finalizers that ran, and for the last one that did not finish."},
	{"fight", "The operator and something else fight over a field", "watch", "Looks for the same object being changed in pass after pass."},
	{"scale", "Scale up does nothing", "trace", "Looks for the size the operator took against the one that was asked for: a refusal, or the write to the StatefulSet."},
}

var opdRecipeRange = map[string]struct {
	Versions string
	Live     []string // where every function was looked up with the operator running
}{
	"pxc":   {"1.18.0 and newer", []string{"1.20.0"}},
	"ps":    {"1.0.0 and newer", []string{"1.3.0"}},
	"psmdb": {"1.22.0 and newer", []string{"1.23.1"}},
	"pg":    {"2.8.0 and newer", []string{"3.1.1"}},
}

var (
	opdFireForce  = &opdRecipeTrigger{"force", nil, "Force a pass, to see it now"}
	opdFireBackup = &opdRecipeTrigger{"backup", nil, "Take a backup"}
	opdFireDelete = &opdRecipeTrigger{"", nil, "Delete the cluster yourself, when you mean to: DBCanvas does not do that from here. For a cluster that hangs already, force a pass."}
)

func opdFireSize(part string) *opdRecipeTrigger {
	return &opdRecipeTrigger{"size", opdArgs("part", part), "Make the cluster larger"}
}

func opdFireConf(part, name, value string) *opdRecipeTrigger {
	says := "Change a setting, which restarts the pods"
	if part == "postgresql" {
		says = "Change a setting that PostgreSQL has to be restarted for"
	}
	return &opdRecipeTrigger{"config", opdArgs("part", part, "name", name, "value", value), says}
}

func opdFirePass(user string) *opdRecipeTrigger {
	return &opdRecipeTrigger{"password", opdArgs("user", user), "Change a system user's password"}
}

// opdArgs leaves out what is empty: the action's own default counts then.
func opdArgs(kv ...string) map[string]string {
	out := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			out[kv[i]] = kv[i+1]
		}
	}
	return out
}

func opdPGInstance(method string) string {
	const at = "/internal/controller/postgrescluster.Instance."
	return "github.com/percona/percona-postgresql-operator/v3" + at + method + "|github.com/percona/percona-postgresql-operator/v2" + at + method
}

var opdRecipeDefs = map[string]map[string]opdRecipeDef{
	"pxc": {
		"restarted": {[]opdMark{
			opdTrace("updatePod", "StatefulSet and its configuration", "pods"),
			opdBack("getConfigHash", "Hash of the configuration", "pods"),
			opdTrace("smartUpdate", "Smart update", "smart", "cr.Name"),
			opdBack("pxc.GetPrimaryPod", "Who is the primary", "smart"),
			opdTrace("applyNWait", "Restart one pod", "smart/apply", "pod.Name", "sfs.Status.UpdateRevision"),
		}, []string{"api"}, opdFireConf("pxc", "max_connections", "251"),
			[]string{"One write to a StatefulSet, whose diff names the field: an image, a hash in the annotations, a resource.", "Then smart update deletes the pods one by one, the primary last."},
			[]string{"A write whose diff changes nothing but a hash, with no change of yours before it.", "A pod that goes without a write: something else deleted it, not the operator."}},
		"initializing": {nil, nil, nil,
			[]string{"A line in the log that names the pod or the check it waits for, or a worker in the snapshot that waits for one pod."},
			[]string{"Passes that all end well and quickly while the state stays \"initializing\".", "No pass at all: the worker is stuck. Smart update waits up to two hours for one pod, inside the pass."}},
		"smartupdate": {[]opdMark{
			opdTrace("smartUpdate", "Smart update", "smart", "cr.Name", "cr.Status.HAProxy.Status", "cr.Status.ProxySQL.Status"),
			opdBack("isBackupRunning", "Does a backup run", "smart"),
			opdBack("pxc.GetPrimaryPod", "Who is the primary", "smart"),
			opdTrace("applyNWait", "Restart one pod", "smart/apply", "pod.Name"),
			opdTrace("waitPodRestart", "Wait for the pod", "smart/wait", "pod.Name", "updateRevision"),
			opdTrace("waitPXCSynced", "Wait for the node to be synced", "smart/sync", "host"),
			opdBack("queries.(*Database).WsrepLocalStateComment", "What the node answers", "smart/sync"),
			opdTrace("waitUntilOnline", "Wait for ProxySQL to use it", "smart", "pod.Name"),
		}, []string{"db"}, opdFireForce,
			[]string{"The pod it waits for by name, and the database's answers: Joiner, Joined, then Synced."},
			[]string{"\"backup is running\" with no backup you know of.", "Smart update is reached and does nothing: with a proxy that is not ready it returns without a word."}},
		"password": {[]opdMark{
			opdTrace("reconcileUsers", "Users", "users"),
			opdTrace("updateUsers", "The Secrets differ", "users/update"),
			opdTrace("users.(*Manager).UpdateUserPass", "Change the password", "users/update", "user.Name"),
			opdBack("isPassPropagated", "Do all pods use the new one", "users"),
			opdTrace("users.(*Manager).DiscardOldPassword", "Drop the old password", "users", "user.Name"),
		}, []string{"api", "db"}, opdFirePass("monitor"),
			[]string{"\"The Secrets differ\" is reached once, then one ALTER USER, then the operator's own copy of the Secret is written."},
			[]string{"\"The Secrets differ\" is never reached: another Secret was changed than the one spec.secretsName names.", "It is reached and no statement follows: the cluster is not ready, and the operator waits for that."}},
		"backup": {[]opdMark{
			opdHalt("pxcbackup.(*ReconcilePerconaXtraDBClusterBackup).Reconcile", "Backup pass", "finalizers"),
			opdBack("v1.(*PerconaXtraDBCluster).CanBackup", "May it run now", "allowed"),
			opdTrace("checkDeadlines", "Deadlines", "deadlines", "cr.Name"),
			opdTrace("k8s.AcquireLease", "The backup lock", "lock", "name", "holder"),
			opdTrace("createBackupJob", "Create the Job", "job", "cr.Name", "cr.Spec.StorageName"),
			opdTrace("setFailedStatus", "It failed", "status", "cr.Name"),
		}, []string{"api"}, opdFireBackup,
			[]string{"The pass goes through the cluster's state and the lock to the Job. With a Job there, look at its pod."},
			[]string{"\"Another backup is holding the lock\" when no other backup runs.", "The pass ends at \"May it run now\": the cluster is not ready."}},
		"deleting": {[]opdMark{
			opdTrace("deletePXCPods", "Stop the pods in order", "finalizers", "cr.Name"),
			opdBack("deleteStatefulSetPods", "Are the pods gone", "finalizers"),
			opdTrace("deleteStatefulSet", "Delete a StatefulSet", "finalizers/sts", "deletePVC", "deleteSecrets"),
			opdTrace("deletePVC", "Delete volumes", "finalizers/sts"),
			opdTrace("deleteCerts", "Delete the certificates", "finalizers/certs", "cr.Name"),
		}, []string{"api"}, opdFireDelete,
			[]string{"Each pass runs the finalizers that are left. \"waiting for pods to be deleted\" goes on until one pod is left."},
			[]string{"The same finalizer with the same error in every pass.", "No pass at all: the operator does not run, so nobody takes the finalizers off."}},
		"fight": opdFightDef,
		"scale": {[]opdMark{
			opdBack("v1.(*PerconaXtraDBCluster).checkSafeDefaults", "Is the size allowed", "defaults"),
			opdTrace("v1.setSafeDefaults", "Put the size right", "defaults", "spec.PXC.Size"),
			opdTrace("deploy", "Deploy", "deploy", "cr.Spec.PXC.Size", "cr.Spec.Pause"),
			opdTrace("updatePod", "StatefulSet and its configuration", "pods", "cr.Spec.PXC.Size"),
		}, []string{"api"}, opdFireSize("pxc"),
			[]string{"The size at \"Deploy\" is the one you asked for, and one write to the StatefulSet has it in its diff."},
			[]string{"The pass ends at \"Is the size allowed\": an even size, or one under 3 or over 5.", "The size is right and no write follows: volumes are being made larger, and the StatefulSet waits for that."}},
	},
	"ps": {
		"restarted": {[]opdMark{
			opdTrace("reconcileDatabase", "MySQL StatefulSet", "database", "cr.Name"),
			opdTrace("smartUpdate", "Smart update", "smart", "sts.Name"),
			opdBack("ps.stsChanged", "Do the pods differ", "smart"),
			opdBack("mysqlPrimaryPod|getPrimaryHost", "Who is the primary", "smart/primary"),
			opdTrace("ps.deletePodAndWait|ps.deletePod", "Restart one pod", "smart/apply", "pod.Name", "sts.Status.UpdateRevision"),
			opdTrace("k8s.RolloutRestart", "Restart for a password or a setting", "users", "key"),
		}, []string{"api"}, opdFireConf("mysql", "innodb_buffer_pool_instances", "2"),
			[]string{"One write to a StatefulSet, whose diff names the field: an image, a hash in the annotations, a resource.", "Then smart update deletes the pods one by one and moves the primary before its pod goes."},
			[]string{"\"Restart for a password or a setting\" without a change of yours before it.", "A pod that goes without a write: something else deleted it, not the operator."}},
		"initializing": {nil, nil, nil,
			[]string{"A line in the log that names what it waits for: \"Not all MySQL pods are ready\", \"Not all members are online\"."},
			[]string{"Passes that all end well while the state stays \"initializing\".", "A worker in the snapshot that waits for a command in a pod."}},
		"smartupdate": {[]opdMark{
			opdTrace("smartUpdate", "Smart update", "smart", "sts.Name", "sts.Status.ReadyReplicas", "cr.Spec.Pause"),
			opdBack("ps.stsChanged", "Do the pods differ", "smart"),
			opdBack("isBackupRunning", "Does a backup run", "smart"),
			opdBack("mysqlPrimaryPod|getPrimaryHost", "Who is the primary", "smart/primary"),
			opdTrace("switchOverAndWait", "Move the primary", "smart/switch", "primary.Name", "target.Name"),
			opdTrace("ps.deletePodAndWait|ps.deletePod", "Restart one pod", "smart/apply", "pod.Name"),
		}, []string{"exec"}, opdFireForce,
			[]string{"One pod for each pass, the primary last, with a line in the log when it waits: \"waiting for all replicas to be ready\"."},
			[]string{"\"backup is running\" with no backup you know of.", "\"no ready pod to identify the primary\" again and again."}},
		"password": {[]opdMark{
			opdTrace("reconcileUsers", "Users", "users", "cr.Name", "cr.Status.State"),
			opdBack("k8s.ObjectHash", "Hash of an object", "users"),
			opdTrace("db.(*UserManager).UpdateUserPasswords", "Change the passwords", "users"),
			opdBack("passwordsPropagated", "Do all pods use the new one", "users/propagated"),
			opdTrace("db.(*UserManager).DiscardOldPasswords", "Drop the old passwords", "users/discard"),
		}, []string{"api", "exec"}, opdFirePass("monitor"),
			[]string{"\"Change the passwords\" is reached once, the internal Secret is written, and later the old passwords are dropped."},
			[]string{"\"MySQL is not ready\" or \"Waiting for smart update to finish\" in the log: the change waits for that.", "\"User secret is invalid\": a password in the Secret is empty or too long."}},
		"backup": {[]opdMark{
			opdHalt("psbackup.(*PerconaServerMySQLBackupReconciler).Reconcile", "Backup pass", "finalizers"),
			opdBack("tryAcquireLease", "The backup lock", "lock"),
			opdBack("v1.(*PerconaServerMySQL).CanBackup", "May it run now", "job"),
			opdBack("getBackupSource", "Which pod to copy", "source"),
			opdTrace("validateStorage", "Check the storage", "storage", "storageName"),
			opdTrace("createBackupJob", "Create the Job", "job", "cr.Name", "backupSource"),
		}, []string{"api"}, opdFireBackup,
			[]string{"The pass goes through the lock, the pod to copy and the storage to the Job. With a Job there, look at its pod."},
			[]string{"It ends at \"Check the storage\" with an error: the bucket or the credentials.", "\"PerconaServerMySQL is not ready for backup\" while the cluster looks ready."}},
		"deleting": {[]opdMark{
			opdTrace("handleFinalizers|applyFinalizers", "Finalizers", "finalizers", "cr.Name"),
			opdBack("deleteMySQLPods", "Stop the pods in order", "finalizers/pods"),
			opdTrace("deleteMySQLPvc", "Delete the volumes", "finalizers", "cr.Name"),
			opdTrace("deleteCerts", "Delete the certificates", "finalizers", "cr.Name"),
		}, []string{"api", "exec"}, opdFireDelete,
			[]string{"Members leave the group one by one, the StatefulSet goes to one pod, and the finalizer is taken off."},
			[]string{"The same finalizer with the same error in every pass, such as a primary that cannot be moved.", "\"Cluster is a member of ClusterSet, cannot delete\"."}},
		"fight": opdFightDef,
		"scale": {[]opdMark{
			opdBack("v1.(*PerconaServerMySQL).CheckNSetDefaults", "Is the resource allowed", "defaults"),
			opdTrace("reconcileDatabase", "MySQL StatefulSet", "database", "cr.Spec.MySQL.Size", "cr.Spec.Pause"),
			opdTrace("k8s.EnsureObjectWithHash", "Write if it differs", "database"),
		}, []string{"api"}, opdFireSize("mysql"),
			[]string{"The size at \"MySQL StatefulSet\" is the one you asked for, and one write to the StatefulSet has it in its diff."},
			[]string{"The change is refused before a pass: Kubernetes itself checks the size with the rules of the resource.", "The size is right and no write follows: volumes are being made larger, and the StatefulSet waits for that."}},
	},
	"psmdb": {
		"restarted": {[]opdMark{
			opdTrace("reconcileStatefulSet", "Its StatefulSet", "replsets/sts", "rs.Name"),
			opdTrace("smartUpdate", "Smart update", "smart", "sfs.Name", "replset.Name"),
			opdBack("perconaservermongodb.isSfsChanged", "Do the pods differ", "smart"),
			opdBack("isPodPrimary", "Is this the primary", "smart/primary"),
			opdTrace("applyNWait", "Restart one pod", "smart/apply", "pod.Name", "updateRevision"),
			opdTrace("killContainer", "Restart one container", "users", "containerName"),
		}, []string{"api"}, opdFireConf("", "operationProfiling.slowOpThresholdMs", "201"),
			[]string{"One write to a StatefulSet, whose diff names the field: an image, a hash in the annotations, a resource.", "Then smart update deletes the secondaries, has the primary step down and deletes its pod last."},
			[]string{"\"Restart one container\": a password was changed, and only that container reads it again.", "A pod that goes without a write: something else deleted it, not the operator."}},
		"initializing": {nil, nil, nil,
			[]string{"A line in the log that names what it waits for, such as \"Waiting for the pods\", or a worker in the snapshot that waits for mongod."},
			[]string{"Passes that all end well while the state stays \"initializing\".", "A replica set without a primary: the operator can do little until one is elected."}},
		"smartupdate": {[]opdMark{
			opdTrace("smartUpdate", "Smart update", "smart", "sfs.Name", "sfs.Status.ReadyReplicas", "sfs.Status.Replicas"),
			opdBack("perconaservermongodb.isSfsChanged", "Do the pods differ", "smart"),
			opdBack("isBackupRunning", "Does a backup run", "smart"),
			opdBack("backup.HasActiveJobs", "Does PBM work on something", "smart"),
			opdBack("isPodPrimary", "Is this the primary", "smart/primary"),
			opdTrace("waitPodRestart", "Wait for the pod", "smart/wait", "pod.Name", "updateRevision"),
			opdTrace("mongo.(*mongoClient).StepDown", "The primary steps down", "smart", "seconds", "force"),
		}, []string{"db"}, opdFireForce,
			[]string{"The pod it waits for by name; the secondaries first, then the step down, then the old primary."},
			[]string{"\"waiting for active jobs to be finished\" with no backup you know of: PBM holds a lock.", "\"waiting for config RS update\" on a sharded cluster: the config servers come first."}},
		"password": {[]opdMark{
			opdTrace("reconcileUsers", "Users", "users", "cr.Name", "cr.Status.State"),
			opdBack("perconaservermongodb.sysUsersSecretDataChanged", "Do the Secrets differ", "users"),
			opdTrace("updateSysUsers", "Compare and change", "users/update", "cr.Name"),
			opdTrace("mongo.(*mongoClient).UpdateUserPass", "Change the password", "users/update", "db", "name"),
			opdTrace("killContainer", "Restart one container", "users", "containerName"),
		}, []string{"api", "db"}, opdFirePass("MONGODB_CLUSTER_MONITOR"),
			[]string{"\"Do the Secrets differ\" returns true once, the user is changed in every replica set, and the internal Secret is written."},
			[]string{"It returns true in every pass: the change fails each time, and the error says why.", "It never returns true: another Secret was changed than the one spec.secrets.users names."}},
		"backup": {[]opdMark{
			opdHalt("perconaservermongodbbackup.(*ReconcilePerconaServerMongoDBBackup).Reconcile", "Backup pass", "backup"),
			opdBack("v1.(*PerconaServerMongoDB).CanBackup", "May it run now", "allowed"),
			opdBack("backup.HasActiveJobs", "Does another one run", "jobs"),
			opdTrace("perconaservermongodbbackup.(*managedBackups).Start|perconaservermongodbbackup.(*Backup).Start", "Send the backup command", "start", "cr.Name", "cr.Spec.StorageName"),
			opdTrace("perconaservermongodbbackup.(*managedBackups).Status|perconaservermongodbbackup.(*Backup).Status", "Read how far it is", "follow", "cr.Name"),
		}, []string{"api", "db"}, opdFireBackup,
			[]string{"The pass goes through the cluster's state and other work of PBM to the command. After it, the state follows PBM's own record: requested, running, ready."},
			[]string{"\"Waiting to finish another backup/restore\" when none runs: PBM holds a lock.", "It stays \"requested\": the command was sent and no pbm-agent took it. Look at the backup-agent containers."}},
		"deleting": {[]opdMark{
			opdTrace("checkFinalizers", "Finalizers", "finalizers", "cr.Name", "cr.Status.State"),
			opdBack("deletePSMDBPods", "Stop the pods in order", "finalizers/pods"),
			opdTrace("deleteReplset", "Stop one replica set", "finalizers/pods", "rs.Name"),
			opdTrace("deletePvcFinalizer", "Delete the volumes", "finalizers/volumes", "cr.Name"),
			opdTrace("deleteAllPITRChunks", "Delete the point-in-time data", "finalizers", "cr.Name"),
		}, []string{"api"}, opdFireDelete,
			[]string{"The replica sets go down to one member and then to none; each finalizer is taken off when it is done."},
			[]string{"\"failed to run finalizer\" with the same error in every pass.", "The point-in-time data cannot be deleted: the storage does not answer."}},
		"fight": opdFightDef,
		"scale": {[]opdMark{
			opdBack("v1.(*ReplsetSpec).checkSafeDefaults", "Is the size allowed", "defaults"),
			opdTrace("reconcileReplset", "One replica set", "replsets/one", "replset.Name", "replset.Size"),
			opdTrace("updateConfigMembers", "Members of the replica set", "replsets/mongod", "rs.Name", "rs.Size"),
		}, []string{"api", "db"}, opdFireSize(""),
			[]string{"The size at \"One replica set\" is the one you asked for, one write to the StatefulSet has it in its diff, and the new member is added to the replica set."},
			[]string{"The pass ends at \"Is the size allowed\": an even size, or one under 3.", "The pod is there and is not a member: the replica set has no primary, or the pod does not answer."}},
	},
	"pg": {
		"restarted": {[]opdMark{
			opdTrace("reconcileInstance", "One instance", "instances/one", "spec.Name"),
			opdTrace("rolloutInstances", "Rolling restart", "smart", "cluster.Name"),
			opdTrace("rolloutInstance", "Restart one instance", "smart/apply", "instance.Name"),
			opdTrace("patroni.Executor.ChangePrimaryAndWait", "Move the primary", "smart/apply", "current", "next"),
			opdTrace("patroni.Executor.RestartPendingMembers", "Restart PostgreSQL for a setting", "restarts", "role", "scope"),
		}, []string{"api", "exec"}, opdFireConf("postgresql", "max_connections", "151"),
			[]string{"For a change of the pods: one write to each instance's StatefulSet whose diff names the field, then one instance after another, the primary last.", "For a setting that needs a restart: \"Restart PostgreSQL for a setting\", and the pods stay."},
			[]string{"An instance that goes without a write: something else deleted its pod, not the operator."}},
		"initializing": {nil, nil, nil,
			[]string{"A line in the log or an error that names what it waits for; on a new cluster often the first backup, which replicas are made from."},
			[]string{"The PostgresCluster passes end well and the state stays \"initializing\": compare the two objects, since one is copied from the other."}},
		"smartupdate": {[]opdMark{
			opdTrace("rolloutInstances", "Rolling restart", "smart", "cluster.Name"),
			opdBack(opdPGInstance("PodMatchesPodTemplate"), "Does the pod run what it should", "observe"),
			opdBack(opdPGInstance("IsAvailable"), "Is the instance available", "observe"),
			opdTrace("rolloutInstance", "Restart one instance", "smart/apply", "instance.Name"),
			opdTrace("patroni.Executor.ChangePrimaryAndWait", "Move the primary", "smart/apply", "current", "next"),
			opdTrace("patroni.Executor.SwitchoverAndWait", "Move the primary to any replica", "smart/apply", "target"),
		}, []string{"exec"}, opdFireForce,
			[]string{"One instance at a time. The next one is taken only when all the others are available."},
			[]string{"\"Does the pod run what it should\" is false and no instance is restarted: another one is not available, and at most one may be missing.", "The primary is not moved: Patroni finds no replica that is close enough."}},
		"password": {[]opdMark{
			opdTrace("reconcilePostgresUserSecrets", "Their Secrets", "users/secrets", "cluster.Name"),
			opdTrace("generatePostgresUserSecret", "One user's Secret", "users/secrets", "spec.Name"),
			opdTrace("reconcilePostgresUsersInPostgreSQL", "In PostgreSQL", "users/sql", "cluster.Name"),
			opdTrace("postgres.WriteUsersInPostgreSQL", "Write the users", "users/sql"),
			opdTrace("handleMonitorUserPassChange", "The monitor user's password", "pmm/user", "cr.Name"),
		}, []string{"api", "exec"}, opdFirePass(""),
			[]string{"The Secret is written again with a new verifier, then \"Write the users\" runs psql on the primary."},
			[]string{"\"In PostgreSQL\" is reached and \"Write the users\" is not: there is no instance that can be written, or nothing changed since the last time.", "The password changed and the verifier did not: PostgreSQL keeps the old password. Take the verifier out of the Secret."}},
		"backup": {[]opdMark{
			opdHalt("pgbackup.(*PGBackupReconciler).Reconcile", "Backup pass", "lock"),
			opdBack("handleLease|pgbackup.getBackupInProgress", "The backup lock", "lock"),
			opdTrace("pgbackup.failIfClusterIsNotReady", "Is the cluster ready", "ready", "pgBackup.Name"),
			opdTrace("pgbackup.startBackup", "Ask for the backup", "start", "pb.Name"),
			opdBack("pgbackup.findBackupJob", "Find the Job", "job"),
			opdTrace("reconcileManualBackup@postgrescluster.(*Reconciler)", "Make the Job", "pgbackrest/manual", "postgresCluster.Name"),
		}, []string{"api"}, opdFireBackup,
			[]string{"The backup controller marks the cluster, the PostgresCluster controller makes the Job, and the backup controller finds it."},
			[]string{"\"Waiting for backup to start\" again and again: the PostgresCluster controller did not make the Job. Its stanza may not be there yet.", "The lock is held by a backup that is gone."}},
		"deleting": {[]opdMark{
			opdTrace("runFinalizers", "Finalizers", "finalizers", "cr.Name"),
			opdTrace("deleteBackups", "Delete the backups", "finalizers", "cr.Name"),
			opdTrace("deletePVCAndSecrets", "Delete the volumes and Secrets", "finalizers", "cr.Name"),
			opdTrace("stopExternalWatchers", "Stop the watchers", "finalizers", "cr.Name"),
			opdTrace("handleDelete@postgrescluster.(*Reconciler)", "Stop the instances", "finalizers", "cluster.Name"),
			opdTrace("deleteInstances@postgrescluster.(*Reconciler)", "Stop them in order", "finalizers", "cluster.Name"),
		}, []string{"api"}, opdFireDelete,
			[]string{"The PostgresCluster goes first: its instances stop, the primary last. Then the finalizers of the PerconaPGCluster run."},
			[]string{"\"Delete the backups\" with the same error in every pass: the repository does not answer.", "The PostgresCluster is left with its finalizer: look at the pass of that controller, not of this one."}},
		"fight": opdFightDef,
		"scale": {[]opdMark{
			opdTrace("v2.(*PerconaPGCluster).ToCrunchy", "Write the PostgresCluster", "write", "cr.Name"),
			opdTrace("scaleUpInstances@postgrescluster.(*Reconciler)", "Add instances", "instances/up", "set.Name"),
			opdTrace("scaleDownInstances@postgrescluster.(*Reconciler)", "Take instances away", "instances/down", "cluster.Name"),
			opdTrace("reconcileInstance@postgrescluster.(*Reconciler)", "One instance", "instances/one", "spec.Name"),
		}, []string{"api"}, opdFireSize(""),
			[]string{"The PostgresCluster is written with the new number, \"One instance\" is reached as often as there should be instances, and a StatefulSet is created for the new one."},
			[]string{"The PostgresCluster is not written: the pass of the PerconaPGCluster fails before that.", "The StatefulSet is there and its pod waits: a replica is made from a backup, and there is none."}},
	},
}

var opdFightDef = opdRecipeDef{nil, nil, opdFireForce,
	[]string{"One object that is written in pass after pass, with the same field going back and forth. Its last change names who wrote it."},
	[]string{"The operator changes the object back each time and logs nothing: only the changes of the object show it.", "The other side is another operator, a GitOps tool or an autoscaler."}}

// opdRecipesFor are the recipes of an operator, with each function looked up in its source.
func opdRecipesFor(operator, version string, find opdFind) []opdRecipe {
	operator = opdOperatorKey(operator)
	defs := opdRecipeDefs[operator]
	out := []opdRecipe{}
	for _, k := range opdRecipeKinds {
		d, ok := defs[k.ID]
		if !ok && (k.ID == "fight" || k.ID == "initializing") && opdControllerDefs[operator] != nil {
			// Nothing to trace in these, so they are for every operator.
			d, ok = opdFightDef, true
			if k.ID == "initializing" {
				d = opdRecipeDef{Expect: []string{"A line in the log, or an error, that names what it waits for."}, Unusual: []string{"No pass at all, or passes that all end well while the state does not change."}}
			}
		}
		if !ok {
			continue
		}
		r := opdRecipe{ID: k.ID, Question: k.Question, Level: k.Level, Reads: k.Reads, Says: k.Reads, Markers: []opdMarker{}, Groups: opdAny(d.Groups), Trigger: d.Trigger, Expect: d.Expect, Unusual: d.Unusual, operator: operator,
			Versions: opdRecipeRange[operator].Versions, Checked: opdRecipeChecked{operator, opdRecipeRange[operator].Live}}
		if operator == "cnpg" || operator == "pgo" || operator == "everest" {
			r.Level, r.Versions = "watch", "any release" // there is no debugger to take a snapshot with
			r.Reads = strings.Replace(r.Reads, ", for what the log waits for, and for a worker that waits in the snapshot", " and for what the log waits for", 1)
			r.Says = r.Reads
		}
		missing := []string{}
		for _, m := range d.Marks {
			mk, why := opdMarkerFor(m, operator, k.ID, find)
			if why != "" {
				missing = append(missing, m.Label)
				mk.Off, mk.Message = true, why
			}
			r.Markers = append(r.Markers, mk)
		}
		if n := len(d.Marks); n > 0 && len(missing) == n {
			r.Why = "None of its functions is in release " + version + " of the operator."
		}
		out = append(out, r)
	}
	return out
}

func opdAny(l []string) []string {
	if l == nil {
		return []string{}
	}
	return l
}

// opdMarkerFor makes a marker of its description. A name without a package is a method of the
// recipe's controller: the backup's in "backup", the cluster's otherwise; "name@receiver" says another.
func opdMarkerFor(m opdMark, operator, recipe string, find opdFind) (opdMarker, string) {
	want := 0
	if recipe == "backup" {
		want = slices.IndexFunc(opdControllerDefs[operator], func(c opdControllerDef) bool { return c.Label == "Backup" })
	}
	names, recv := m.Func, ""
	if n, r, ok := strings.Cut(m.Func, "@"); ok {
		names, recv = n, r
	} else if defs := opdControllerDefs[operator]; want >= 0 && want < len(defs) {
		recv = defs[want].Recv
		if operator == "pg" && recipe != "deleting" && recipe != "backup" && !strings.HasPrefix(names, "handleMonitor") {
			recv = "postgrescluster.(*Reconciler)"
		}
	}
	spec, fn, known := opdMapPick(names, recv, find)
	mk := opdMarker{Kind: "trace", Func: spec, Return: m.Ret, Exprs: m.Exprs, Label: m.Label, Group: "recipe:" + recipe, Step: m.Step}
	if m.Stop {
		mk.Kind = "stop"
	}
	mk.ID = "fn:" + spec
	if m.Ret {
		mk.ID += "@return"
	}
	if fn != nil {
		mk.File, mk.Line = fn.File, fn.Line
	}
	if known && fn == nil {
		return mk, "This release of the operator has no function of this name."
	}
	return mk, ""
}

// ---------------------------------------------------------------- HTTP

func (a *App) handleOpdRecipes(w http.ResponseWriter, r *http.Request) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	t, ix, _ := a.opdMapSource(r, src)
	list := opdRecipesFor(t.Operator, t.OperatorVer, opdFindIn(ix))
	if id := r.URL.Query().Get("id"); id != "" { // how a run went: &since=<ms>&until=<ms>
		i := slices.IndexFunc(list, func(x opdRecipe) bool { return x.ID == id })
		if i < 0 {
			writeErr(w, http.StatusNotFound, "there is no recipe "+strconv.Quote(id))
			return
		}
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		until, _ := strconv.ParseInt(r.URL.Query().Get("until"), 10, 64)
		writeJSON(w, http.StatusOK, map[string]any{"recipe": list[i], "verdict": a.opdRecipeOutcome(r.Context(), src, list[i], since, until)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"operator": t.Operator, "version": t.OperatorVer, "recipes": list})
}

// opdRecipeOutcome gathers what a recipe that began at since left behind, and judges it. until is
// when it was over, or its trigger was undone; 0 is now.
func (a *App) opdRecipeOutcome(ctx context.Context, src *k8sSource, rec opdRecipe, since, until int64) opdVerdict {
	if until <= 0 {
		until = time.Now().UnixMilli()
	}
	passes := []*opdPass{}
	for _, p := range a.opdKeptPasses(src.ID) {
		if p.Start >= since && p.Start <= until {
			if full := a.opdKeptPass(src.ID, p.ID); full != nil {
				p = full
			}
			passes = append(passes, p)
		}
	}
	var lines []opdLogLine
	if wt, err := a.opdWatcherFor(src); err == nil && wt != nil {
		for _, p := range wt.between(since, until) { // the ones that were not traced
			if !slices.ContainsFunc(passes, func(x *opdPass) bool { return x.ID == p.ID }) {
				passes = append(passes, p)
			}
		}
		lines = wt.LogBetween(since, until, "", "")
	}
	snap := a.opdLastSnapshot(src)
	if snap != nil && (snap.At < since || snap.At > until) {
		snap = nil
	}
	v := opdRecipeJudge(rec, passes, snap, lines)
	if rec.ID == "fight" {
		if j, wt := src.Journal(), a.opdPeek(src).watcher; j != nil {
			own := map[string]string{}
			if wt != nil {
				wt.mu.Lock()
				maps.Copy(own, wt.book.managers)
				wt.mu.Unlock()
			}
			opdFoughtBy(&v, j.between(since, until), own)
		}
	}
	if rec.ID == "initializing" {
		if f, err := a.opdDoFactsOf(ctx, src, ""); err == nil {
			opdNotReady(&v, f)
		}
	}
	if rec.ID == "deleting" {
		if api, err := src.API(ctx); err == nil {
			opdStillThere(&v, opdDoDeleting(ctx, api, rec.operator))
		}
	}
	return v
}

// opdDoDeleting are the clusters that are being deleted now.
func opdDoDeleting(ctx context.Context, api opdDoReader, operator string) (out []map[string]any) {
	kinds := []string{operator}
	if operator == "pg" {
		kinds = append(kinds, "pgo") // the PostgresCluster under it, in a group of Percona's own
	}
	for _, k := range kinds {
		def := opdDoCRs[k]
		groups := []string{def.Group}
		if k == "pgo" {
			groups = append(groups, "upstream.pgv2.percona.com")
		}
		for _, g := range groups {
			for _, ver := range def.Versions {
				l, err := opdDoList(ctx, api, "/apis/"+g+"/"+ver+"/"+def.Plural)
				if err != nil {
					continue
				}
				for _, o := range l {
					if opdDoStr(o, "metadata", "deletionTimestamp") != "" {
						if opdDoStr(o, "kind") == "" { // a list may leave it out
							o["kind"] = def.Kind
						}
						out = append(out, o)
					}
				}
				break
			}
		}
	}
	return out
}

// between are the passes of a time that the watcher holds, in full.
func (w *opdWatcher) between(from, to int64) []*opdPass {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := []*opdPass{}
	for _, p := range w.book.passes {
		if p.Start >= from && p.Start <= to {
			out = append(out, w.book.full(p))
		}
	}
	return out
}

func (a *App) handleOpdRecipeRun(w http.ResponseWriter, r *http.Request) {
	var q struct {
		ID        string    `json:"id"`
		Args      opdDoArgs `json:"args"`
		NoTrigger bool      `json:"noTrigger"` // only set the markers
	}
	src, ok := a.opdPost(w, r, &q)
	if !ok {
		return
	}
	t, ix, _ := a.opdMapSource(r, src)
	list := opdRecipesFor(t.Operator, t.OperatorVer, opdFindIn(ix))
	i := slices.IndexFunc(list, func(x opdRecipe) bool { return x.ID == q.ID })
	if i < 0 {
		writeErr(w, http.StatusNotFound, "there is no recipe "+strconv.Quote(q.ID)+" for this operator")
		return
	}
	rec := list[i]
	if rec.Why != "" {
		writeErr(w, http.StatusConflict, rec.Why)
		return
	}
	_, who := a.auditWho(r)
	if err := a.opdPeek(src).heldFrom(opdWho(a, r)); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	ctx, at := r.Context(), time.Now().UnixMilli()
	level := strings.Fields(rec.Level)[0]
	fail := func(err error) { writeErr(w, http.StatusConflict, k8sMaskText(err.Error())) }
	if level != "watch" {
		if err := a.opdSetLevel(ctx, src, who, level); err != nil {
			fail(err)
			return
		}
		set := []opdMarker{}
		for _, m := range rec.Markers {
			if m.Off {
				continue
			}
			m.By = who
			set = append(set, m)
		}
		if err := a.opdSetMarkers(ctx, src, who, set); err != nil {
			fail(err)
			return
		}
		if len(rec.Groups) > 0 {
			g := map[string]bool{}
			for _, x := range rec.Groups {
				g[x] = true
			}
			if err := a.opdSetGroups(ctx, src, g); err != nil {
				fail(err)
				return
			}
		}
	}
	did := ""
	if rec.Trigger != nil && rec.Trigger.Action != "" && !q.NoTrigger {
		args := map[string]string{}
		for k, v := range rec.Trigger.Args {
			args[k] = v
		}
		for k, v := range q.Args {
			args[k] = v
		}
		var err error
		if did, err = a.opdDoRun(ctx, src, who, rec.Trigger.Action, args); err != nil {
			fail(fmt.Errorf("the markers are set, but the trigger was not run: %w", err))
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "recipe": rec, "did": did, "at": at, "level": level, "snapshot": strings.Contains(rec.Level, "snapshot")})
}

// ---------------------------------------------------------------- marker sets

const opdSetKind = "OperatorMarkers"

type opdMarkerSet struct {
	Kind     string          `json:"kind"`
	Operator string          `json:"operator"`
	Versions string          `json:"versions"` // ">=1.20.0 <1.21.0"
	Markers  []opdMarkerLine `json:"markers"`
}

// opdMarkerLine is a marker without what belongs to one session.
type opdMarkerLine struct {
	Kind   string   `json:"kind"`
	Label  string   `json:"label,omitempty"`
	Func   string   `json:"func,omitempty"`
	Return bool     `json:"return,omitempty"`
	File   string   `json:"file,omitempty"`
	Line   int      `json:"line,omitempty"`
	Code   string   `json:"code,omitempty"` // the function a line is in, to notice when it moved
	Watch  string   `json:"watch,omitempty"`
	When   string   `json:"when,omitempty"`
	Hits   string   `json:"hits,omitempty"`
	Object string   `json:"object,omitempty"`
	Read   []string `json:"read,omitempty"`
	Off    bool     `json:"off,omitempty"`
}

var opdOffKey = regexp.MustCompile(`(?m)^(\s*(?:-\s+)?)off:`)

var opdVer3 = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)`)

// opdVersionRange is the patch releases of one minor release: line numbers hold about that long.
func opdVersionRange(v string) string {
	m := opdVer3.FindStringSubmatch(v)
	if m == nil {
		return ""
	}
	minor, _ := strconv.Atoi(m[2])
	return fmt.Sprintf(">=%s.%s.0 <%s.%d.0", m[1], m[2], m[1], minor+1)
}

func opdInRange(v, rng string) (bool, error) {
	for _, c := range strings.Fields(rng) {
		i := strings.IndexFunc(c, func(r rune) bool { return r >= '0' && r <= '9' })
		if i < 0 {
			return false, fmt.Errorf("%q is not a range of versions", rng)
		}
		n := opdVersionCmp(v, c[i:])
		ok, known := map[string]bool{">=": n >= 0, ">": n > 0, "<=": n <= 0, "<": n < 0, "=": n == 0, "": n == 0}[c[:i]]
		if !known {
			return false, fmt.Errorf("%q is not a range of versions", rng)
		}
		if !ok {
			return false, nil
		}
	}
	return true, nil
}

// opdMarkersYAML writes a set down.
func opdMarkersYAML(operator, version string, ms []opdMarker, at func(file string, line int) *opdFunc) string {
	set := opdMarkerSet{Kind: opdSetKind, Operator: operator, Versions: opdVersionRange(version), Markers: []opdMarkerLine{}}
	for _, m := range ms {
		if m.Group != "" && !strings.HasPrefix(m.Group, "recipe:") {
			continue // the session's own: groups and steps are switched on, not kept
		}
		l := opdMarkerLine{Kind: m.Kind, Label: m.Label, Func: m.Func, Return: m.Return, Watch: m.Watch, When: m.Cond, Hits: m.Hit, Object: m.Object, Read: m.Exprs, Off: m.Off}
		if m.Func == "" && m.Watch == "" {
			l.File, l.Line = m.File, m.Line
			if fn := at(m.File, m.Line); fn != nil {
				l.Code = fn.Spec
			}
		}
		set.Markers = append(set.Markers, l)
	}
	b, _ := yaml.Marshal(set)
	head := "# Markers for the operator debugger of DBCanvas: " + operator + " " + version + "\n"
	return head + string(b)
}

type opdImport struct {
	Added    int             `json:"added"`
	Skipped  []opdImportSkip `json:"skipped"`
	Warnings []string        `json:"warnings"`
	Markers  []opdMarker     `json:"markers"`
}

type opdImportSkip struct {
	Func string `json:"func"`
	Why  string `json:"why"`
}

// opdMarkersRead reads a set for the operator at hand. What does not fit is left out and said.
func opdMarkersRead(text, operator, version string, find opdFind, at func(file string, line int) *opdFunc) (opdImport, error) {
	out := opdImport{Skipped: []opdImportSkip{}, Warnings: []string{}, Markers: []opdMarker{}}
	var set opdMarkerSet
	text = opdOffKey.ReplaceAllString(text, `$1"off":`) // YAML reads a bare off as false
	if err := yaml.UnmarshalStrict([]byte(text), &set); err != nil {
		why := err.Error()
		for _, p := range []string{"error unmarshaling JSON: ", "error converting YAML to JSON: ", "while decoding JSON: ", "json: ", "yaml: "} {
			why = strings.TrimPrefix(why, p)
		}
		return out, errors.New("this is not a set of markers: " + why)
	}
	if set.Kind != opdSetKind {
		return out, errors.New("this is not a set of markers: it has no kind: " + opdSetKind)
	}
	if set.Operator != "" && operator != "" && opdOperatorKey(set.Operator) != opdOperatorKey(operator) {
		return out, fmt.Errorf("these markers are for the operator %s, and this one is %s", set.Operator, operator)
	}
	other := false
	if set.Versions != "" && version != "" {
		in, err := opdInRange(version, set.Versions)
		if err != nil {
			return out, err
		}
		if other = !in; other {
			out.Warnings = append(out.Warnings, "These markers were made for "+set.Versions+", and this operator is "+version+". Lines may have moved.")
		}
	}
	for _, l := range set.Markers {
		name := orDefault(l.Func, orDefault(l.Watch, fmt.Sprintf("%s:%d", l.File, l.Line)))
		skip := func(why string) { out.Skipped = append(out.Skipped, opdImportSkip{name, why}) }
		if !slices.Contains([]string{"trace", "stop", "once"}, l.Kind) {
			skip(fmt.Sprintf("%q is not a kind of marker: trace, stop or once", l.Kind))
			continue
		}
		m := opdMarker{Kind: l.Kind, Label: l.Label, Func: l.Func, Return: l.Return, Watch: l.Watch, Cond: l.When, Hit: l.Hits, Object: l.Object, Exprs: l.Read, Off: l.Off}
		switch {
		case l.Watch != "":
			skip("a watched value exists only while the operator is stopped where it is")
			continue
		case l.Func != "":
			if fn, known := find(l.Func); known && fn == nil && !strings.Contains(l.Func, "/") {
				skip("this release has no function of this name")
				continue
			}
			m.ID = "fn:" + l.Func + map[bool]string{true: "@return"}[l.Return]
		case l.File != "" && l.Line > 0:
			m.File, m.Line, m.ID = l.File, l.Line, fmt.Sprintf("src:%s:%d", l.File, l.Line)
			if _, known := find("x.y"); known && l.Code != "" {
				if fn := at(l.File, l.Line); fn == nil || fn.Spec != l.Code {
					skip("this line is not in " + l.Code + " in this release")
					continue
				}
			}
		default:
			skip("it names no place")
			continue
		}
		out.Markers = append(out.Markers, m)
	}
	out.Added = len(out.Markers)
	return out, nil
}

func opdAtIn(ix *opdSourceIndex) func(string, int) *opdFunc {
	return func(file string, line int) *opdFunc {
		if ix == nil {
			return nil
		}
		return ix.FuncAt(file, line)
	}
}

func (a *App) handleOpdMarkersExport(w http.ResponseWriter, r *http.Request) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	t, ix, _ := a.opdMapSource(r, src)
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="markers-%s-%s.yaml"`, t.Operator, t.OperatorVer))
	w.Write([]byte(opdMarkersYAML(t.Operator, t.OperatorVer, a.opdMarkersOf(src), opdAtIn(ix))))
}

func (a *App) handleOpdMarkersImport(w http.ResponseWriter, r *http.Request) {
	var q struct {
		YAML string `json:"yaml"`
	}
	src, ok := a.opdPost(w, r, &q)
	if !ok {
		return
	}
	t, ix, _ := a.opdMapSource(r, src)
	got, err := opdMarkersRead(q.YAML, t.Operator, t.OperatorVer, opdFindIn(ix), opdAtIn(ix))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(got.Markers) > 0 {
		_, who := a.auditWho(r)
		for i := range got.Markers {
			got.Markers[i].By = who
		}
		if err := a.opdSetMarkers(r.Context(), src, who, got.Markers); err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, got)
}
