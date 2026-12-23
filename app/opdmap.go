package main

import (
	"net/http"
	"strings"
)

// opdmap.go: the reconcile map: every controller of an operator, by the name it has in the metrics
// and the log, with the steps of one pass in the order they run.
//
// The steps are written down by hand, from the sources of PXC 1.20.0, PS 1.0.0 and 1.3.0, PSMDB
// 1.22.0 and 1.23.1 and PG 2.8.2 and 3.1.1. A function that was renamed between releases has its
// names in order of age, the newest first, separated by "|"; the one the source has is taken. What
// the source calls beside them is added from the source and says so (From: derived).
//
// Delve finds a function by the end of its package's path, and refuses a name that fits two. PG has
// two packages named pgupgrade, so those stand with their folders; and a method of a value has a
// twin for the pointer, so those of postgrescluster.Instance stand with the whole path.

type opdStepDef struct {
	ID, Name string
	Func     string // without a package: a method of the controller
	Hint     string
	Kids     []opdStepDef
}

type opdControllerDef struct {
	Name, Label, Kind string
	Recv              string // pxc.(*ReconcilePerconaXtraDBCluster)
	Main              bool
	Steps             []opdStepDef
}

func opdS(id, name, fn, hint string, kids ...opdStepDef) opdStepDef {
	return opdStepDef{id, name, fn, hint, kids}
}

var opdControllerDefs = map[string][]opdControllerDef{
	"pxc": {
		{"pxc-controller", "Cluster", "PerconaXtraDBCluster", "pxc.(*ReconcilePerconaXtraDBCluster)", true, []opdStepDef{
			opdS("defaults", "Read and check the resource", "v1.(*PerconaXtraDBCluster).CheckNSetDefaults", "fills in what was left out and refuses what is not allowed, such as an even size",
				opdS("crversion", "Version of the resource", "setCRVersion", "writes crVersion when it is empty")),
			opdS("finalizers", "Finalizers", "deletePXCPods", "only while the cluster is being deleted: stops the pods in order",
				opdS("finalizers/sts", "Delete a StatefulSet", "deleteStatefulSet", "and its volumes and Secrets when the finalizers ask for it"),
				opdS("finalizers/certs", "Delete the certificates", "deleteCerts", "")),
			opdS("recovery", "Full crash recovery", "recoverFullClusterCrashIfNeeded", "when every node is down, starts the one with the newest data"),
			opdS("users", "Users", "reconcileUsers", "the system users' passwords and grants",
				opdS("users/secret", "The users' Secret", "reconcileUsersSecret", "makes the passwords that are missing"),
				opdS("users/update", "Compare and change", "updateUsers", "each user in turn: the Secret against the operator's own copy"),
				opdS("users/custom", "Your own users", "reconcileCustomUsers", "spec.users"),
				opdS("users/proxysql", "Users in ProxySQL", "resyncPXCUsersWithProxySQL", "")),
			opdS("version", "Version service", "ensurePXCVersion", "asks which images to run, when upgrades are on"),
			opdS("volumes", "Volumes", "reconcilePersistentVolumes", "makes the volumes larger when the size was raised",
				opdS("volumes/auto", "Storage autoscaling", "reconcileStorageAutoscaling", "")),
			opdS("tls", "Certificates", "reconcileSSL", "makes them when they are missing, by cert-manager or by itself",
				opdS("tls/rotate", "Change certificates in steps", "rotateSSLCertificates", "takes over a Secret named …-new without a stop")),
			opdS("deploy", "Deploy", "deploy", "the first StatefulSets and the disruption budgets"),
			opdS("pods", "StatefulSet and its configuration", "updatePod", "compares what should run with what runs, and writes the difference",
				opdS("pods/config", "Configuration", "reconcileConfigMaps", ""),
				opdS("smart", "Smart update", "smartUpdate", "the rolling restart: which pod goes next, and why",
					opdS("smart/apply", "Restart one pod", "applyNWait", "deletes the pod, then waits for it"),
					opdS("smart/wait", "Wait for the pod", "waitPodRestart", ""),
					opdS("smart/sync", "Wait for the node to be synced", "waitPXCSynced", "asks the database"))),
			opdS("services", "Services", "createOrUpdateService", "",
				opdS("services/pods", "One Service for each pod", "ensurePxcPodServices", "when the nodes are exposed")),
			opdS("haproxy", "HAProxy", "reconcileHAProxy", ""),
			opdS("replication", "Replication between clusters", "reconcileReplication", ""),
			opdS("backups", "Backup schedules", "reconcileBackups", "the cron jobs, old backups, and the binlog collector",
				opdS("backups/pitr", "Binlog collector", "reconcileBinlogCollector", "point-in-time recovery")),
			opdS("schedule", "Scheduled checks", "scheduleEnsurePXCVersion", ""),
			opdS("status", "Status", "updateStatus", "runs at the end of every pass, even one that failed",
				opdS("status/write", "Write the status", "writeStatus", "")),
		}},
		{"pxcbackup-controller", "Backup", "PerconaXtraDBClusterBackup", "pxcbackup.(*ReconcilePerconaXtraDBClusterBackup)", false, []opdStepDef{
			opdS("finalizers", "Finalizers", "tryRunBackupFinalizers", "deletes the backup's data when the object is deleted"),
			opdS("cluster", "Find the cluster", "getCluster", ""),
			opdS("deadlines", "Deadlines", "checkDeadlines", "gives up a backup that did not start in time"),
			opdS("allowed", "May it run now", "v1.(*PerconaXtraDBCluster).CanBackup", "the cluster must be ready"),
			opdS("lock", "The backup lock", "k8s.AcquireLease", "one backup at a time for a cluster"),
			opdS("job", "Create the Job", "createBackupJob", "checks the storage and makes the Job"),
			opdS("running", "Suspend or go on", "reconcileBackupJob", "a backup waits while the cluster is not healthy"),
			opdS("status", "Status from the Job", "updateJobStatus", ""),
		}},
		{"pxcrestore-controller", "Restore", "PerconaXtraDBClusterRestore", "pxcrestore.(*ReconcilePerconaXtraDBClusterRestore)", false, []opdStepDef{
			opdS("new", "Check and begin", "reconcileStateNew", "checks the backup and the storage"),
			opdS("stop", "Stop the cluster", "reconcileStateStopCluster", ""),
			opdS("restore", "Put the data back", "reconcileStateRestore", "waits for the restore Job"),
			opdS("pitr", "Point in time", "reconcileStatePITR", ""),
			opdS("prepare", "Prepare the cluster", "reconcileStatePrepareCluster", ""),
			opdS("start", "Start the cluster", "reconcileStateStartCluster", ""),
			opdS("finalizers", "Finalizers", "runJobFinalizers", ""),
		}},
	},
	"ps": {
		{"ps-controller", "Cluster", "PerconaServerMySQL", "ps.(*PerconaServerMySQLReconciler)", true, []opdStepDef{
			opdS("defaults", "Read and check the resource", "v1.(*PerconaServerMySQL).CheckNSetDefaults", "fills in what was left out and refuses what is not allowed",
				opdS("validate", "Check it against the cluster", "validate", "")),
			opdS("finalizers", "Finalizers", "handleFinalizers|applyFinalizers", "only while the cluster is being deleted",
				opdS("finalizers/pods", "Stop the pods in order", "deleteMySQLPods", "takes members out one by one and goes down to one pod")),
			opdS("recovery", "Full crash recovery", "reconcileFullClusterCrash", "when every node is down, starts group replication again"),
			opdS("version", "Versions", "reconcileVersions", "reads which MySQL runs, and asks the version service"),
			opdS("users", "Users", "reconcileUsers", "the system users' passwords",
				opdS("users/secret", "The users' Secret", "ensureUserSecrets", "makes the passwords that are missing"),
				opdS("users/propagated", "Do all pods use the new one", "passwordsPropagated", ""),
				opdS("users/discard", "Drop the old passwords", "discardOldPasswordsAfterNewPropagated", ""),
				opdS("users/custom", "Your own users", "reconcileCustomUsers", "spec.users")),
			opdS("tls", "Certificates", "ensureTLSSecret", "makes them when they are missing"),
			opdS("services", "Services", "reconcileServices", ""),
			opdS("volumes", "Volumes", "reconcilePersistentVolumes", "makes the volumes larger when the size was raised"),
			opdS("database", "MySQL StatefulSet", "reconcileDatabase", "its configuration, the StatefulSet and the rolling restart",
				opdS("database/auto", "Automatic configuration", "reconcileMySQLAutoConfig", "sizes the buffer pool and the connections"),
				opdS("database/config", "Apply settings", "reconcileMySQLConfig", "sets what MySQL can change while it runs"),
				opdS("smart", "Smart update", "smartUpdate", "the rolling restart: which pod goes next, and why",
					opdS("smart/primary", "Who is the primary", "mysqlPrimaryPod|getPrimaryHost", ""),
					opdS("smart/switch", "Move the primary", "switchOverAndWait", ""),
					opdS("smart/apply", "Restart one pod", "ps.deletePodAndWait|ps.deletePod", ""))),
			opdS("primary", "The primary's label", "reconcileGRMySQLPrimaryLabel", "the primary Service follows it"),
			opdS("orchestrator", "Orchestrator", "reconcileOrchestrator", "asynchronous replication only"),
			opdS("replication", "Replication", "reconcileReplication", "group replication or Orchestrator: who is primary, and what changed",
				opdS("replication/group", "Group replication", "reconcileGroupReplication", "")),
			opdS("haproxy", "HAProxy", "reconcileHAProxy", ""),
			opdS("router", "MySQL Router", "reconcileMySQLRouter", ""),
			opdS("binlog", "Binlog server", "reconcileBinlogServer", "point-in-time recovery"),
			opdS("backups", "Backup schedules", "reconcileScheduledBackup", ""),
			opdS("cleanup", "Take away what is not used", "cleanupOutdated", ""),
			opdS("status", "Status", "reconcileCRStatus", "runs at the end of every pass, even one that failed"),
		}},
		{"psbackup-controller", "Backup", "PerconaServerMySQLBackup", "psbackup.(*PerconaServerMySQLBackupReconciler)", false, []opdStepDef{
			opdS("finalizers", "Finalizers", "checkFinalizers", "deletes the backup's data when the object is deleted"),
			opdS("lock", "The backup lock", "tryAcquireLease", "one backup at a time for a cluster"),
			opdS("source", "Which pod to copy", "getBackupSource", "a replica when there is one"),
			opdS("storage", "Check the storage", "validateStorage", ""),
			opdS("job", "Create the Job", "createBackupJob", ""),
			opdS("suspend", "Suspend or go on", "handleSuspend", "a backup waits while the cluster is not healthy"),
			opdS("running", "Is it running", "isBackupJobRunning", ""),
			opdS("finish", "After it ended", "runPostFinishTasks", ""),
		}},
		{"psrestore-controller", "Restore", "PerconaServerMySQLRestore", "psrestore.(*PerconaServerMySQLRestoreReconciler)", false, []opdStepDef{
			opdS("validate", "Check the backup and the storage", "validate", ""),
			opdS("pause", "Stop the cluster", "pauseCluster", ""),
			opdS("restorer", "Prepare the Job", "getRestorer", ""),
			opdS("pitr", "Point in time", "reconcilePITRJob", ""),
			opdS("volumes", "Delete the other pods' volumes", "deletePVCs", "they copy the data from the first pod"),
			opdS("start", "Start the cluster", "unpauseCluster", ""),
		}},
		{"psclusterset-controller", "ClusterSet", "PerconaServerMySQLClusterSet", "psclusterset.(*PerconaServerMySQLClusterSetReconciler)", false, []opdStepDef{
			opdS("finalizers", "Finalizers", "reconcileFinalizers", ""),
			opdS("shell", "MySQL Shell pod", "reconcileMySQLShellRunner", ""),
			opdS("failover", "Forced failover", "reconcileForcedFailover", ""),
			opdS("bootstrap", "Start the ClusterSet", "bootstrapClusterSet", ""),
			opdS("replicas", "Replica clusters", "reconcileReplicas", ""),
			opdS("rejoin", "Rejoin", "reconcileRejoin", ""),
			opdS("switchover", "Switch over", "reconcileSwitchover", ""),
			opdS("status", "Status", "reconcileStatus", ""),
		}},
	},
	"psmdb": {
		{"psmdb-controller", "Cluster", "PerconaServerMongoDB", "perconaservermongodb.(*ReconcilePerconaServerMongoDB)", true, []opdStepDef{
			opdS("defaults", "Read and check the resource", "v1.(*PerconaServerMongoDB).CheckNSetDefaults", "fills in what was left out and refuses what is not allowed, such as an even size",
				opdS("crversion", "Version of the resource", "setCRVersion", "writes crVersion when it is empty")),
			opdS("finalizers", "Finalizers", "checkFinalizers", "only while the cluster is being deleted",
				opdS("finalizers/pods", "Stop the pods in order", "deletePSMDBPods", ""),
				opdS("finalizers/volumes", "Delete the volumes", "deletePvcFinalizer", "")),
			opdS("pause", "Pause", "reconcilePause", "waits for backups before it stops the pods"),
			opdS("downscale", "Go down one member at a time", "safeDownscale", ""),
			opdS("config", "Configuration", "reconcileMongodConfigMaps", "",
				opdS("config/mongos", "mongos configuration", "reconcileMongosConfigMaps", "")),
			opdS("users", "Users", "reconcileUsers", "the system users' passwords and roles",
				opdS("users/secret", "The users' Secret", "reconcileUsersSecret", "makes the passwords that are missing"),
				opdS("users/update", "Compare and change", "updateSysUsers", "each user in turn: the Secret against the operator's own copy"),
				opdS("users/custom", "Your own users", "reconcileCustomUsers", "spec.users and spec.roles")),
			opdS("version", "Version service", "ensureVersion", "asks which images to run, when upgrades are on"),
			opdS("tls", "Certificates", "reconcileSSL", "makes them when they are missing, by cert-manager or by itself"),
			opdS("keys", "Key file and encryption key", "ensureSecurityKeys|ensureSecurityKey", ""),
			opdS("backups", "Backup schedules", "reconcileBackups", ""),
			opdS("replsets", "Replica sets", "reconcileReplsets", "their Services, StatefulSets and state",
				opdS("replsets/one", "One replica set", "reconcileReplset", ""),
				opdS("replsets/sts", "Its StatefulSet", "reconcileStatefulSet", "compares what should run with what runs, and writes the difference"),
				opdS("smart", "Smart update", "smartUpdate", "the rolling restart: secondaries first, then a primary that stepped down",
					opdS("smart/primary", "Is this the primary", "isPodPrimary", "asks the member"),
					opdS("smart/apply", "Restart one pod", "applyNWait", "deletes the pod, then waits for it"),
					opdS("smart/wait", "Wait for the pod", "waitPodRestart", "")),
				opdS("replsets/mongod", "Talk to mongod", "reconcileCluster", "rs.status(), members added and removed")),
			opdS("mongos", "mongos and the config servers", "reconcileMongos", "sharded clusters only",
				opdS("mongos/smart", "Restart the mongos pods", "smartMongosUpdate", "")),
			opdS("fcv", "Feature compatibility version", "upgradeFCVIfNeeded", ""),
			opdS("orphans", "Volumes nobody uses", "deleteOrphanPVCs", ""),
			opdS("export", "Services for other clusters", "exportServices", ""),
			opdS("pbm", "Percona Backup for MongoDB", "reconcilePBM", "its configuration, storages and point-in-time recovery"),
			opdS("status", "Status", "updateStatus", "runs at the end of every pass, even one that failed",
				opdS("status/write", "Write the status", "writeStatus", "")),
		}},
		{"psmdbbackup-controller", "Backup", "PerconaServerMongoDBBackup", "perconaservermongodbbackup.(*ReconcilePerconaServerMongoDBBackup)", false, []opdStepDef{
			opdS("deadline", "Deadline", "perconaservermongodbbackup.checkStartingDeadline", "gives up a backup that did not start in time"),
			opdS("finalizers", "Finalizers", "checkFinalizers", "deletes the backup's data when the object is deleted"),
			opdS("backup", "Start it or follow it", "reconcile", "waits for other backups and restores, then asks PBM"),
			opdS("allowed", "May it run now", "v1.(*PerconaServerMongoDB).CanBackup", "the cluster must be ready"),
			opdS("jobs", "Does another one run", "backup.HasActiveJobs", ""),
			opdS("lock", "The backup lock", "tryAcquireLease|k8s.AcquireLease", ""),
			opdS("start", "Send the backup command", "perconaservermongodbbackup.(*managedBackups).Start|perconaservermongodbbackup.(*Backup).Start", "to the pbm-agents"),
			opdS("follow", "Read how far it is", "perconaservermongodbbackup.(*managedBackups).Status|perconaservermongodbbackup.(*Backup).Status", ""),
			opdS("status", "Status", "updateStatus", ""),
		}},
		{"psmdbrestore-controller", "Restore", "PerconaServerMongoDBRestore", "perconaservermongodbrestore.(*ReconcilePerconaServerMongoDBRestore)", false, []opdStepDef{
			opdS("validate", "Check the backup and the storage", "validate", ""),
			opdS("resync", "Read the storage again", "resyncStorage", "when PBM does not know the backup"),
			opdS("logical", "Logical restore", "reconcileLogicalRestore", ""),
			opdS("physical", "Physical restore", "reconcilePhysicalRestore", "the StatefulSets are changed for it and made again after"),
			opdS("snapshot", "Restore from volume snapshots", "reconcileExternalSnapshotRestore", ""),
			opdS("status", "Status", "updateStatus", ""),
		}},
		{"psmdbclustersync-controller", "Cluster sync", "PerconaServerMongoDBClusterSync", "perconaservermongodbclustersync.(*ReconcilePerconaServerMongoDBClusterSync)", false, []opdStepDef{
			opdS("deletion", "When it is deleted", "handleDeletion", ""),
			opdS("lock", "The lock", "acquireClusterSyncLease", ""),
			opdS("user", "The user on the target", "ensureSyncTargetUser", ""),
			opdS("deployment", "Its Deployment", "reconcileDeployment", ""),
			opdS("mode", "Start, pause or finish", "reconcileMode", ""),
		}},
	},
	"pg": {
		{"perconapgcluster", "Cluster", "PerconaPGCluster", "pgcluster.(*PGClusterReconciler)", true, []opdStepDef{
			opdS("defaults", "Read and check the resource", "v2.(*PerconaPGCluster).Default", "",
				opdS("crversion", "Version of the resource", "setCRVersion", "writes crVersion when it is empty")),
			opdS("finalizers", "Finalizers", "runFinalizers", "only while the cluster is being deleted"),
			opdS("patroni", "Patroni's version", "reconcilePatroniVersionCheckPod|reconcilePatroniVersion", "a short pod that reads it from the image"),
			opdS("tls", "Certificates", "reconcileTLS", "checks the ones you gave"),
			opdS("watchers", "Watchers", "reconcileExternalWatchers", "follows the newest transaction for point-in-time recovery"),
			opdS("version", "Version service", "reconcileVersion", ""),
			opdS("backups", "Backups", "reconcileBackups", "deletes the ones pgBackRest does not have any more"),
			opdS("bootstrap", "Restore while it is made", "createBootstrapRestoreObject", ""),
			opdS("pmm", "PMM", "reconcilePMM", "",
				opdS("pmm/user", "The monitor user's password", "handleMonitorUserPassChange", "")),
			opdS("extensions", "Your own extensions", "reconcileCustomExtensions", ""),
			opdS("schedules", "Backup schedules", "reconcileScheduledBackups", ""),
			opdS("write", "Write the PostgresCluster", "v2.(*PerconaPGCluster).ToCrunchy", "turns this object into the one the PostgresCluster controller works from"),
			opdS("logical", "Logical replicas", "reconcileLogicalReplicas", ""),
			opdS("status", "Status", "updateStatus", "copied from the PostgresCluster"),
		}},
		{"postgrescluster", "PostgresCluster", "PostgresCluster", "postgrescluster.(*Reconciler)", false, []opdStepDef{
			opdS("finalizers", "Finalizer", "handleDelete", "only while the cluster is being deleted: stops the instances, the primary last"),
			opdS("rootca", "Certificate authority", "reconcileRootCertificate", ""),
			opdS("volumes", "Volumes that are there", "observePersistentVolumeClaims", "",
				opdS("volumes/existing", "Take over existing volumes", "configureExistingPVCs", "")),
			opdS("observe", "Look at the instances", "observeInstances", "which pods there are, and whether they run what they should"),
			opdS("patroni", "Patroni", "reconcilePatroniStatus", "",
				opdS("patroni/switchover", "Switch over", "reconcilePatroniSwitchover", "when spec.patroni.switchover asks for it"),
				opdS("patroni/lease", "The leader's lease", "reconcilePatroniLeaderLease", "")),
			opdS("services", "Services", "reconcileClusterPrimaryService", "",
				opdS("services/replica", "For the replicas", "reconcileClusterReplicaService", ""),
				opdS("services/pods", "For the pods", "reconcileClusterPodService", "")),
			opdS("tls", "Certificates", "reconcileClusterCertificate", "",
				opdS("tls/replication", "Of the replication user", "reconcileReplicationSecret", "")),
			opdS("config", "PostgreSQL settings", "reconcilePatroniDynamicConfiguration", "given to Patroni while it runs",
				opdS("config/map", "The ConfigMap", "reconcileClusterConfigMap", "")),
			opdS("instances", "Instances", "reconcileInstanceSets", "one StatefulSet for each",
				opdS("instances/up", "Add instances", "scaleUpInstances", ""),
				opdS("instances/one", "One instance", "reconcileInstance", ""),
				opdS("instances/down", "Take instances away", "scaleDownInstances", "keeps the primary"),
				opdS("smart", "Rolling restart", "rolloutInstances", "which instance goes next: replicas first, one at a time",
					opdS("smart/apply", "Restart one instance", "rolloutInstance", "the primary hands over to a replica first"))),
			opdS("databases", "Databases and extensions", "reconcilePostgresDatabases", ""),
			opdS("users", "Users", "reconcilePostgresUsers", "their Secrets and their passwords in PostgreSQL",
				opdS("users/secrets", "Their Secrets", "reconcilePostgresUserSecrets", ""),
				opdS("users/sql", "In PostgreSQL", "reconcilePostgresUsersInPostgreSQL", "")),
			opdS("pgbackrest", "pgBackRest", "reconcilePGBackRest", "its host, its configuration and its jobs",
				opdS("pgbackrest/stanza", "Create the stanza", "reconcileStanzaCreate", ""),
				opdS("pgbackrest/first", "The first backup", "reconcileReplicaCreateBackup", "replicas are made from it"),
				opdS("pgbackrest/manual", "A backup asked for", "reconcileManualBackup", "")),
			opdS("pgbouncer", "PgBouncer", "reconcilePGBouncer", ""),
			opdS("monitor", "Monitoring", "reconcilePGMonitor", ""),
			opdS("initsql", "Your first SQL", "reconcileDatabaseInitSQL", ""),
			opdS("restarts", "Restarts Patroni asks for", "handlePatroniRestarts", "after a setting that needs one"),
		}},
		{"perconapgbackup", "Backup", "PerconaPGBackup", "pgbackup.(*PGBackupReconciler)", false, []opdStepDef{
			opdS("lock", "The backup lock", "handleLease|pgbackup.getBackupInProgress", "one backup at a time for a cluster"),
			opdS("ready", "Is the cluster ready", "pgbackup.failIfClusterIsNotReady", ""),
			opdS("start", "Ask for the backup", "pgbackup.startBackup", "annotates the cluster; the PostgresCluster controller makes the Job"),
			opdS("job", "Find the Job", "pgbackup.findBackupJob", ""),
			opdS("follow", "How the Job is doing", "pgbackup.checkBackupJob", ""),
			opdS("finalizers", "Finalizers", "pgbackup.runFinalizers", ""),
		}},
		{"perconapgrestore", "Restore", "PerconaPGRestore", "pgrestore.(*PGRestoreReconciler)", false, []opdStepDef{
			opdS("finalizers", "Finalizers", "pgrestore.runFinalizers", ""),
			opdS("start", "Ask for the restore", "utils.(*PGBackRestRestore).Start|pgrestore.startRestore", "changes the cluster's object; the PostgresCluster controller does the work"),
			opdS("mark", "Mark it as running", "pgrestore.ensureFinalizers", ""),
			opdS("follow", "How it is doing", "utils.(*PGBackRestRestore).ObserveStatus|pgrestore.checkRestoreJob", ""),
			opdS("end", "Take the request back", "utils.(*PGBackRestRestore).DisableRestore|pgrestore.disableRestore", "so that the cluster starts again"),
		}},
		{"perconapgupgrade", "Major upgrade", "PerconaPGUpgrade", "percona/controller/pgupgrade.(*PGUpgradeReconciler)", false, []opdStepDef{
			opdS("create", "Create the PGUpgrade", "createPGUpgrade", ""),
			opdS("pause", "Stop the cluster", "pauseCluster", ""),
			opdS("mark", "Allow the upgrade", "annotateCluster", ""),
			opdS("finish", "Put the new version in", "finalizeUpgrade", ""),
			opdS("start", "Start the cluster", "resumeCluster", ""),
		}},
		{"pgupgrade", "PGUpgrade", "PGUpgrade", "internal/controller/pgupgrade.(*PGUpgradeReconciler)", false, nil},
		{"pgadmin", "pgAdmin", "PGAdmin", "standalone_pgadmin.(*PGAdminReconciler)", false, []opdStepDef{
			opdS("config", "Configuration", "reconcilePGAdminConfigMap", ""),
			opdS("volume", "Volume", "reconcilePGAdminDataVolume", ""),
			opdS("service", "Service", "reconcilePGAdminService", ""),
			opdS("sts", "StatefulSet", "reconcilePGAdminStatefulSet", ""),
			opdS("users", "Users", "reconcilePGAdminUsers", ""),
		}},
	},
	// These run their release builds: the names are for Watch, there is no code to step through.
	"cnpg": {
		{"cluster", "Cluster", "Cluster", "", true, nil}, {"backup", "Backup", "Backup", "", false, nil}, {"scheduled-backup", "Scheduled backup", "ScheduledBackup", "", false, nil},
		{"pooler", "Pooler", "Pooler", "", false, nil}, {"plugin", "Plugin", "Service", "", false, nil},
	},
	"pgo": {
		{"postgrescluster", "Cluster", "PostgresCluster", "", true, nil}, {"pgupgrade", "Major upgrade", "PGUpgrade", "", false, nil},
		{"pgadmin", "pgAdmin", "PGAdmin", "", false, nil}, {"crunchybridgecluster", "Crunchy Bridge", "CrunchyBridgeCluster", "", false, nil},
	},
	"everest": {
		{"DatabaseCluster", "Cluster", "DatabaseCluster", "", true, nil}, {"DatabaseClusterBackup", "Backup", "DatabaseClusterBackup", "", false, nil},
		{"DatabaseClusterRestore", "Restore", "DatabaseClusterRestore", "", false, nil}, {"DatabaseEngine", "Engine", "DatabaseEngine", "", false, nil},
		{"BackupStorage", "Backup storage", "BackupStorage", "", false, nil}, {"MonitoringConfig", "Monitoring", "MonitoringConfig", "", false, nil},
	},
}

// opdFind looks a function up in the source. known is false when there is no source to look in.
type opdFind func(spec string) (fn *opdFunc, known bool)

func opdFindIn(ix *opdSourceIndex) opdFind {
	return func(spec string) (*opdFunc, bool) {
		if ix == nil {
			return nil, false
		}
		return ix.Func(spec), true
	}
}

// opdMapPick takes the first of the names the source has; the newest one when it has none or is not there.
func opdMapPick(names, recv string, find opdFind) (spec string, fn *opdFunc, known bool) {
	for i, n := range strings.Split(names, "|") {
		if !strings.Contains(n, ".") && recv != "" {
			n = recv + "." + n
		}
		if i == 0 {
			spec = n
		}
		if fn, known = find(n); fn != nil {
			return n, fn, true
		}
	}
	return spec, nil, known
}

// opdControllersOf is the reconcile map: curated steps first, derived ones from ix beneath and after them. ix may be nil.
func opdControllersOf(operator, version string, ix *opdSourceIndex) []opdController {
	derive := func(spec string) []opdStep { return nil }
	if ix != nil {
		derive = ix.StepsOf
	}
	return opdControllersWith(operator, version, opdFindIn(ix), derive)
}

func opdControllersWith(operator, version string, find opdFind, derive func(string) []opdStep) []opdController {
	out := []opdController{}
	for _, d := range opdControllerDefs[opdOperatorKey(operator)] {
		c := opdController{Name: d.Name, Label: d.Label, Kind: d.Kind, Main: d.Main, Steps: []opdStep{}}
		if d.Recv != "" {
			c.Reconcile = d.Recv + ".Reconcile"
			fn, known := find(c.Reconcile)
			if known && fn == nil {
				continue // this release does not have the controller
			}
			if fn != nil {
				c.File, c.Line = fn.File, fn.Line
			}
			seen := map[string]bool{c.Reconcile: true}
			for _, s := range d.Steps {
				c.Steps = append(c.Steps, opdStepOf(s, d.Recv, version, find, seen))
			}
			byFunc := map[string]opdStep{}
			more := derive(c.Reconcile)
			for _, s := range more {
				byFunc[s.Func] = s
			}
			opdDeepen(c.Steps, byFunc, seen)
			for _, s := range more {
				if !seen[s.Func] {
					s.Steps = opdNew(s.Steps, seen)
					c.Steps = append(c.Steps, s)
				}
			}
		}
		out = append(out, c)
	}
	return out
}

func opdStepOf(d opdStepDef, recv, version string, find opdFind, seen map[string]bool) opdStep {
	s := opdStep{ID: d.ID, Name: d.Name, Hint: d.Hint, From: "curated"}
	spec, fn, known := opdMapPick(d.Func, recv, find)
	s.Func = spec
	seen[spec] = true
	switch {
	case fn != nil:
		s.File, s.Line = fn.File, fn.Line
	case known:
		s.Why = strings.TrimSpace("The operator's release "+version) + " has no function of this name."
	}
	for _, k := range d.Kids {
		s.Steps = append(s.Steps, opdStepOf(k, recv, version, find, seen))
	}
	return s
}

// opdDeepen puts beneath each curated step what its function calls and nobody wrote down.
func opdDeepen(steps []opdStep, byFunc map[string]opdStep, seen map[string]bool) {
	for i := range steps {
		opdDeepen(steps[i].Steps, byFunc, seen)
		if d, ok := byFunc[steps[i].Func]; ok {
			steps[i].Steps = append(steps[i].Steps, opdNew(d.Steps, seen)...)
		}
	}
}

func opdNew(steps []opdStep, seen map[string]bool) []opdStep {
	out := []opdStep{}
	for _, s := range steps {
		if !seen[s.Func] {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ---------------------------------------------------------------- what Step into skips

// opdSkipCommon: a function by its name, or everything that begins with what stands before "*".
// Names are matched whole and without the folders of the package (logr.Logger.Info).
var opdSkipCommon = []string{
	"github.com/go-logr/*", "go.uber.org/zap*", "sigs.k8s.io/controller-runtime/pkg/log*", "log/slog.*", "logging.*",
	"github.com/pkg/errors.*", "errors.*", "fmt.*", "context.*", "runtime.*", "reflect.*", "strings.*", "strconv.*", "bytes.*", "sort.*", "slices.*", "maps.*", "sync.*", "sync/atomic.*", "time.*", "regexp.*",
	"encoding/json.*", "k8s.io/apimachinery/pkg/api/errors.*", "k8s.io/apimachinery/pkg/api/resource.*", "k8s.io/apimachinery/pkg/apis/meta/v1.*",
	"k8s.io/apimachinery/pkg/types.*", "k8s.io/apimachinery/pkg/labels.*", "k8s.io/utils/*", "go.opentelemetry.io/*",
}

var opdSkipMore = map[string][]string{
	"pxc":   {"naming.*", "v1.(*PerconaXtraDBCluster).CompareVersionWith", "v1.(*PerconaXtraDBCluster).Version", "v1.(*PerconaXtraDBClusterSpec).HAProxyEnabled", "v1.(*PerconaXtraDBClusterSpec).ProxySQLEnabled", "github.com/hashicorp/go-version.*"},
	"ps":    {"naming.*", "v1.(*PerconaServerMySQL).CompareVersion", "v1.(*PerconaServerMySQL).Version", "util.WrapWithDeepestStack", "github.com/hashicorp/go-version.*"},
	"psmdb": {"naming.*", "v1.(*PerconaServerMongoDB).CompareVersion", "v1.(*PerconaServerMongoDB).Version", "github.com/hashicorp/go-version.*"},
	"pg":    {"naming.*", "initialize.*", "v2.(*PerconaPGCluster).CompareVersion", "v1beta1.(*PostgresCluster).CompareVersion", "github.com/hashicorp/go-version.*"},
}

func opdSkipDefaults(operator string) []string {
	out := append([]string{}, opdSkipCommon...)
	return append(out, opdSkipMore[opdOperatorKey(operator)]...)
}

// ---------------------------------------------------------------- HTTP

// opdMapSource is what the map and the recipes are made for: the operator, its version and source.
func (a *App) opdMapSource(r *http.Request, src *k8sSource) (t k3dDebugTarget, ix *opdSourceIndex, note string) {
	t, note = src.debugTarget()
	if t.Operator == "" {
		t.Operator, t.Namespace = src.Operator, src.Namespace
	}
	if t.SrcDir != "" {
		ix, _ = a.opdSources(r.Context(), t)
	}
	return t, ix, note
}

func (a *App) handleOpdSourceMap(w http.ResponseWriter, r *http.Request) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	t, ix, note := a.opdMapSource(r, src)
	writeJSON(w, http.StatusOK, map[string]any{"operator": t.Operator, "version": t.OperatorVer, "resolved": ix != nil, "note": note, "controllers": opdControllersOf(t.Operator, t.OperatorVer, ix)})
}

// handleOpdSourceSkip lists what Step into skips on this operator until somebody changes it.
func (a *App) handleOpdSourceSkip(w http.ResponseWriter, r *http.Request) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	t, _, _ := a.opdMapSource(r, src)
	writeJSON(w, http.StatusOK, map[string]any{"patterns": opdSkipDefaults(t.Operator),
		"says": "A function by its name, or everything that begins with what stands before *."})
}
