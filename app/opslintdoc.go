package main

import "strings"

// opslintdoc.go: where the documentation of each operator speaks of what a rule judges. Every address was
// taken from the projects' own documentation sources (2026-12-23). CloudNativePG and OpenEverest are linked
// at their sources, which keep their place.

const (
	docPXC   = "https://docs.percona.com/percona-operator-for-mysql/pxc/"
	docPS    = "https://docs.percona.com/percona-operator-for-mysql/ps/"
	docPSMDB = "https://docs.percona.com/percona-operator-for-mongodb/"
	docPG    = "https://docs.percona.com/percona-operator-for-postgresql/latest/"
	docCNPG  = "https://github.com/cloudnative-pg/cloudnative-pg/blob/main/docs/src/"
	docPGO   = "https://access.crunchydata.com/documentation/postgres-operator/v5/"
	docEV    = "https://github.com/openeverest/docs/blob/v1.18.0/docs/"
	docK8s   = "https://kubernetes.io/docs/"
)

var opsLintDocs = map[string]map[string]string{
	"upgrade-auto": {"pxc": docPXC + "operator.html#upgradeoptionsapply", "ps": docPS + "operator.html#upgradeoptionsapply", "psmdb": docPSMDB + "operator.html#upgradeoptionsapply"},
	"unsafe-flags": {"pxc": docPXC + "operator.html#operator-unsafeflags-section", "ps": docPS + "operator.html#operator-unsafeflags-section",
		"psmdb": docPSMDB + "operator.html#operator-unsafeflags-section", "everest": docEV + "crd/database_cluster_management.md"},
	"members": {"pxc": docPXC + "operator.html#unsafeflagspxcsize", "ps": docPS + "operator.html#mysqlsize", "psmdb": docPSMDB + "arbiter.html",
		"pg": docPG + "operator.html#instancesreplicas", "pgo": docPGO + "tutorials/day-two/high-availability/", "cnpg": docCNPG + "replication.md", "everest": docEV + "use/scaling.md"},
	"no-limits": {"pxc": docPXC + "operator.html#pxcresourceslimitsmemory", "ps": docPS + "operator.html#mysqlresourceslimitsmemory", "psmdb": docPSMDB + "operator.html#replsetsresourceslimitsmemory",
		"pg": docPG + "operator.html#instancesresourceslimitsmemory", "pgo": docPGO + "tutorials/cluster-management/resize-cluster/", "cnpg": docCNPG + "resource_management.md", "everest": docEV + "use/scaling.md#vertical-scaling"},
	"anti-affinity": {"pxc": docPXC + "constraints.html#affinity-and-anti-affinity", "ps": docPS + "constraints.html#affinity-and-anti-affinity", "psmdb": docPSMDB + "constraints.html#affinity-and-anti-affinity",
		"pg": docPG + "constraints.html#affinity-and-anti-affinity", "pgo": docPGO + "tutorials/day-two/high-availability/", "cnpg": docCNPG + "scheduling.md#pod-affinity-and-anti-affinity", "everest": docEV + "administer/default_policies.md"},
	"finalizer-deletes": {"pxc": docPXC + "operator.html#metadata-name", "ps": docPS + "operator.html#metadata-name", "psmdb": docPSMDB + "operator.html#metadata", "pg": docPG + "operator.html#finalizers-delete-pvc"},
	"paused": {"pxc": docPXC + "pause.html", "ps": docPS + "pause.html", "psmdb": docPSMDB + "pause.html", "pg": docPG + "pause.html",
		"cnpg": docCNPG + "declarative_hibernation.md", "pgo": docPGO + "tutorials/day-two/customize-cluster", "everest": docEV + "use/pause_resume.md"},
	"backup-storage": {"pxc": docPXC + "backups-storage.html", "ps": docPS + "backups-storage.html", "psmdb": docPSMDB + "backups-storage.html", "pg": docPG + "backups-storage.html",
		"pgo": docPGO + "tutorials/backups-disaster-recovery/backups", "cnpg": docCNPG + "backup.md", "everest": docEV + "backups_and_restore/createBackups/backup_storage/CreateStorage.md"},
	"pitr-storage": {"pxc": docPXC + "backups-pitr.html", "ps": docPS + "backups-pitr.html", "psmdb": docPSMDB + "backups-pitr.html", "everest": docEV + "backups_and_restore/createBackups/EnablePITR.md"},
	"tls-off":      {"pxc": docPXC + "operator.html#tlsenabled", "psmdb": docPSMDB + "operator.html#tlsmode"},
	"budget": {"pxc": docPXC + "constraints.html#pod-disruption-budgets", "ps": docPS + "constraints.html#pod-disruption-budgets", "psmdb": docPSMDB + "constraints.html#pod-disruption-budgets",
		"cnpg": docCNPG + "kubernetes_upgrade.md#pod-disruption-budgets", "": docK8s + "tasks/run-application/configure-pdb/"},
	"crversion": {"pxc": docPXC + "update-operator.html", "ps": docPS + "update-operator.html", "psmdb": docPSMDB + "update-crversion.html", "pg": docPG + "update-operator.html", "everest": docEV + "upgrade/upgrade_operators.md"},
	"storage-expand": {"pxc": docPXC + "scaling.html", "ps": docPS + "scaling.html", "psmdb": docPSMDB + "scaling.html", "pg": docPG + "scaling.html", "cnpg": docCNPG + "storage.md#volume-expansion",
		"everest": docEV + "use/manual_storage_scaling.md", "": docK8s + "concepts/storage/persistent-volumes/#expanding-persistent-volumes-claims"},
	"probes": {"pxc": docPXC + "operator.html#pxclivenessprobestimeoutseconds", "ps": docPS + "operator.html#mysqllivenessprobetimeoutseconds", "psmdb": docPSMDB + "operator.html#replsetslivenessprobetimeoutseconds",
		"cnpg": docCNPG + "instance_manager.md#liveness-probe"},
	"matrix": {"pxc": docPXC + "System-Requirements.html", "ps": docPS + "System-Requirements.html", "psmdb": docPSMDB + "System-Requirements.html", "pg": docPG + "System-Requirements.html",
		"cnpg": docCNPG + "supported_releases.md", "pgo": docPGO + "references/components/", "everest": docEV + "install/supported_operators_k8s.md"},
}

func opsLintDoc(topic, engine string) string {
	m := opsLintDocs[topic]
	return firstNonEmpty(m[engine], m[""])
}

// opsReleasePage is the source of a release's row that a person can read.
func (r *opsRelease) page() string {
	if len(r.Source) == 0 {
		return ""
	}
	s, ok := strings.CutPrefix(r.Source[0], "https://raw.githubusercontent.com/")
	if p := strings.SplitN(s, "/", 4); ok && len(p) == 4 {
		return "https://github.com/" + p[0] + "/" + p[1] + "/blob/" + p[2] + "/" + p[3]
	}
	return r.Source[0]
}
