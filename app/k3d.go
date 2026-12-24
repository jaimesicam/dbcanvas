package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// k3d.go — the K3D cluster frame: a throwaway k3s cluster (1–3 nodes) created by k3d, used to run
// the Percona Kubernetes operators the way they are actually run in production.
//
// Where k3d runs. k3d is a Docker API *client*: it tells the daemon to create the k3s containers.
// DBCanvas already holds the daemon socket, so it runs the k3d binary itself — baked into the app
// image, or the host's binary in local dev (where k3d sits next to Docker). validateStack refuses
// the deploy when the binary is missing, rather than failing halfway through.
//
// The cluster is created **on the stack network** (--network dbcanvas-stack-<id>). That one flag is
// what makes the rest work: the k3s nodes get Intranet DNS names like any other node, pods can
// reach the PMM and SeaweedFS nodes by FQDN, and MetalLB can hand out LoadBalancer IPs from the
// stack subnet — reachable from every other container in the stack (e.g. the VNC desktop).
//
// k3s ships kubectl, so every kubectl call is an exec into the first node; nothing else needs a
// Kubernetes client. The operator source is unpacked into /root on that same node, which is where
// bundle.yaml and the (rewritten) cr.yaml are applied from.

const (
	// The k3s node containers k3d creates: k3d-<cluster>-server-0, -agent-0, …
	k3dContainerPrefix = "k3d-"
	// kubectl inside a k3s node reads the admin kubeconfig from here.
	k3dKubeconfig = "/etc/rancher/k3s/k3s.yaml"
	// Where the operator source is unpacked on the first node.
	k3dOperatorDir = "/root"
	// MetalLB is pinned: its manifest and CRDs must agree with the pool we apply below.
	metalLBVersion  = "v0.14.9"
	metalLBManifest = "https://raw.githubusercontent.com/metallb/metallb/" + metalLBVersion + "/config/manifests/metallb-native.yaml"
	// The operator source tarball (the git tag carries deploy/bundle.yaml + deploy/cr.yaml).
	operatorTarballFmt = "https://github.com/percona/%s/archive/refs/tags/v%s.tar.gz"
)

// k3dOperatorRepos maps a product to its GitHub repository — the tag's source tarball is where
// bundle.yaml, secrets.yaml and cr.yaml come from.
var k3dOperatorRepos = map[string]string{
	"pxc":   "percona-xtradb-cluster-operator",
	"ps":    "percona-server-mysql-operator",
	"psmdb": "percona-server-mongodb-operator",
	"pg":    "percona-postgresql-operator",
}

// k3dDeployableOperator is the subset DBCanvas can actually install — the four Percona
// operators plus the two community PostgreSQL ones, which are Helm-installed (see cnpg.go
// and k3dpgo.go) rather than unpacked from a release tarball, and OpenEverest, a platform
// that installs Percona operators of its own choosing underneath it (see k3deverest.go).
var k3dDeployableOperator = map[string]bool{
	"pxc": true, "ps": true, "psmdb": true, "pg": true, "cnpg": true, "pgo": true, "everest": true,
}

// k3dChartOperator maps an operator installed from a Helm chart to its key in the `charts:`
// catalog — which is where its version comes from, and is not the version of the operator the
// chart ships (the cloudnative-pg chart 0.29.0 carries operator 1.30.x; the pgo chart's version
// happens to equal its appVersion, but that is Crunchy's convention, not a rule).
var k3dChartOperator = map[string]string{"cnpg": cnpgChart, "pgo": pgoChart, "everest": everestChart}

// k3dOperatorLabel names an operator the way its own project does, for messages a user reads.
func k3dOperatorLabel(op string) string {
	switch op {
	case "pxc":
		return "the Percona Operator for MySQL (PXC)"
	case "ps":
		return "the Percona Operator for MySQL (Percona Server)"
	case "psmdb":
		return "the Percona Operator for MongoDB"
	case "pg":
		return "the Percona Operator for PostgreSQL"
	case "cnpg":
		return "CloudNativePG"
	case "pgo":
		return "Crunchy Postgres for Kubernetes"
	case "everest":
		return "OpenEverest"
	}
	return op
}

// k3dExposeTypes are the Kubernetes Service types a cr.yaml `expose` section accepts.
var k3dExposeTypes = map[string]string{
	"clusterip":    "ClusterIP",
	"nodeport":     "NodePort",
	"loadbalancer": "LoadBalancer",
}

// k3dConfig is the non-secret profile stored on every member node of a K3D frame, so any member's
// properties panel can describe the whole cluster.
type k3dConfig struct {
	// Repository is the FQDN of the Repository node the cluster pulls images through and takes
	// the operator source from ("" → Docker Hub and GitHub). repoStack/repoNode find it again at
	// install time; they are not persisted, and a cfg read back from JSON simply goes upstream.
	Repository   string `json:"repository,omitempty"`
	repoStack    int64
	repoNode     string
	Cluster      string `json:"cluster"`      // k3d cluster name (= frame label)
	Role         string `json:"role"`         // "server" | "agent"
	Hostname     string `json:"hostname"`     // DBCanvas hostname (also the DNS name)
	FQDN         string `json:"fqdn"`         //
	Nodes        int    `json:"nodes"`        // 1..3
	K3SVersion   string `json:"k3sVersion"`   // the rancher/k3s tag the cluster runs
	CPUs         int    `json:"cpus"`         // total CPUs for the cluster
	MemoryGB     int    `json:"memoryGb"`     // total memory for the cluster
	DiskLimit    string `json:"diskLimit"`    // per-node disk ceiling, e.g. "read 50 MB/s · write 20 MB/s" ("" = unlimited)
	MetalLBRange string `json:"metallbRange"` // the LoadBalancer address pool
	// Container is the node's container, k3d-<cluster>-server-0 / -agent-N. k3d names it, so it
	// is not the containerName every other node has (see deploymentContainerName).
	Container string `json:"container,omitempty"`
	// The cert-manager release installed on this cluster, or "" for none. Recorded rather than
	// derived from the frame's checkbox: the checkbox is what was asked for, this is what is
	// on the cluster — they differ when the install failed, and the panel should say which.
	CertManager string `json:"certManager"`
	// CertIssuer says which Issuer the operator was pointed at through tls.issuerConf, in words
	// ("" = the operator's own CA). See k3dissuer.go.
	CertIssuer string `json:"certIssuer,omitempty"`
	// TLSHosts are the cluster's LoadBalancer Services published in the stack DNS (Service name →
	// address), TLSHostList the same for the panel, and TLSHostsInCert whether cr.yaml got the
	// names into the certificates — false on a release without the field. See k3dtlshosts.go.
	TLSHosts       map[string]string `json:"tlsHosts,omitempty"`
	TLSHostList    []k3dTLSHost      `json:"tlsHostList,omitempty"`
	TLSHostsInCert bool              `json:"tlsHostsInCert,omitempty"`
	// CopyOf is the frame's K3DCopyOf as the cluster was built with it (opscopy.go, opsmake.go).
	CopyOf   string `json:"copyOf,omitempty"`
	Operator string `json:"operator"` // "" | "pxc" | "ps" | "psmdb" | "pg"
	// Storage is "ceph" when the cluster's volumes are RBD images on CephNodeID (ceph.go), whose
	// monitor Ceph CSI was given CephMonitor; "" is k3s's local-path.
	Storage     string `json:"storage,omitempty"`
	CephNodeID  string `json:"cephNodeId,omitempty"`
	CephMonitor string `json:"cephMonitor,omitempty"`
	OperatorVer string `json:"operatorVer"` //
	OperatorSrc string `json:"operatorSrc"` // /root/<repo>-<ver> on the first node
	Namespace   string `json:"namespace"`   //
	ClusterName string `json:"crName"`      // the database cluster's name inside cr.yaml
	// PXC / PS: the front end (they are mutually exclusive) and the Service type of each tier.
	// PXC's proxy is haproxy|proxysql; PS's is haproxy|router.
	Proxy       string `json:"proxy"`       //
	Expose      string `json:"expose"`      // the database Service type — kept for the card
	ExposePXC   string `json:"exposePxc"`   // ClusterIP | NodePort | LoadBalancer
	ExposeProxy string `json:"exposeProxy"` // the chosen proxy's Service type
	// PS: group replication, or async replication under Orchestrator.
	ClusterType string `json:"clusterType"`
	ExposeMySQL string `json:"exposeMysql"`
	// PSMDB: a plain replica set, or sharded (config servers + mongos routers).
	Sharding      bool   `json:"sharding"`
	ExposeReplset string `json:"exposeReplset"`
	ExposeMongos  string `json:"exposeMongos"` // sharded clusters only
	// PG: the primary Postgres Service and the pgBouncer pool in front of it.
	ExposePG        string `json:"exposePg"`
	ExposePGBouncer string `json:"exposePgbouncer"`
	// PG 3.1.0 and newer. Recorded rather than re-derived from the frame for the same reason
	// CertManager above is: these are what the cluster GOT, and on an operator too old for them
	// the frame's checkboxes and the cluster disagree. PGTDE is a sentence ("" = not encrypted)
	// because the interesting part is which key store, not merely that there is one.
	PGTDE             string `json:"pgTde"`
	PGLogicalReplicas int    `json:"pgLogicalReplicas"`
	PGLogCollector    bool   `json:"pgLogCollector"`
	// PGVector is spec.extensions.builtin.pgvector as applied (operator 2.6.0+) — false when the
	// frame asked for it on an operator too old to have it, for the reason PGTDE is recorded.
	PGVector bool `json:"pgVector,omitempty"`
	// PXC / PSMDB: data-at-rest encryption keyed to the stack's OpenBao node ("" = not
	// encrypted). A sentence for the same reason PGTDE is one — what a reader wants is which key
	// store holds the master key, not merely that encryption happened. See k3dvault.go.
	VaultEncryption string `json:"vaultEncryption"`
	// VectorSearch describes the PSMDB cluster's Percona Search for MongoDB (mongot) when the
	// frame turned it on — the server and mongot images it runs. Empty when off.
	VectorSearch string `json:"vectorSearch,omitempty"`
	// CloudNativePG (Operator=="cnpg"): the cluster's shape, how to reach it, and where the
	// generated application password lives. The password itself is deliberately not here —
	// k3dConfig is the non-secret profile.
	CNPGInstances int    `json:"cnpgInstances"`
	CNPGStorageGB int    `json:"cnpgStorageGb"`
	CNPGPGVersion string `json:"cnpgPgVersion"` // "" = the operator's default
	CNPGStatus    string `json:"cnpgStatus"`    // the Cluster's phase + ready/desired
	CNPGExpose    string `json:"cnpgExpose"`    // ClusterIP | LoadBalancer
	CNPGEndpoint  string `json:"cnpgEndpoint"`  // host:port to reach the primary
	CNPGAppSecret string `json:"cnpgAppSecret"` // Secret holding the app role's password
	CNPGAppUser   string `json:"cnpgAppUser"`
	CNPGAppDB     string `json:"cnpgAppDb"`
	// PgBouncer (a Pooler CR). Its Service is separate from the cluster's, so it has its own
	// expose setting and its own endpoint — the app role connects through it with the same
	// credentials as direct.
	CNPGPooler          bool   `json:"cnpgPooler"`
	CNPGPoolerInstances int    `json:"cnpgPoolerInstances"`
	CNPGPoolerMode      string `json:"cnpgPoolerMode"`   // session | transaction
	CNPGPoolerExpose    string `json:"cnpgPoolerExpose"` // ClusterIP | LoadBalancer
	CNPGPoolerEndpoint  string `json:"cnpgPoolerEndpoint"`
	// Crunchy PGO (Operator=="pgo"): the PostgresCluster's shape and how to reach it. The
	// Service types are ExposePG / ExposePGBouncer above — the same two tiers as Percona's PGO.
	PGOInstances int    `json:"pgoInstances"`
	PGOStorageGB int    `json:"pgoStorageGb"`
	PGOPGVersion string `json:"pgoPgVersion"` // the PostgreSQL major spec.postgresVersion pins
	PGOStatus    string `json:"pgoStatus"`    // instances ready/desired, plus pgBouncer's
	PGOEndpoint  string `json:"pgoEndpoint"`  // host:port for the primary ("" = in-cluster only)
	PGOAppSecret string `json:"pgoAppSecret"` // Secret holding the app user's password
	PGOAppUser   string `json:"pgoAppUser"`
	PGOAppDB     string `json:"pgoAppDb"`
	GrafanaURL   string `json:"grafanaUrl"`  // Grafana's LoadBalancer URL ("" = not installed)
	MonitoredBy  string `json:"monitoredBy"` // PMM FQDN, or Prometheus/Grafana ("" = none)
	// GrafanaUser is the admin login the chart was installed with; the password that goes
	// with it lives in k3dSecrets, not here. GrafanaService is the Service the URL above
	// resolves to ("<namespace>/<name>"), which is what makes the address checkable — it is
	// the one `kubectl get svc` a user otherwise has to work out for themselves.
	GrafanaUser    string `json:"grafanaUser"`
	GrafanaService string `json:"grafanaService"`
	PMMToken       string `json:"pmmToken"`   // "" | "expires <when>" — the service token's lifetime
	BackupRepo     string `json:"backupRepo"` // SeaweedFS S3 target ("" = none)
	// The object store the operator's backups actually go to, recorded field by field rather than
	// only as the sentence BackupRepo renders. The Backups tab (k3dbackup.go, k3dbucket.go) builds
	// real manifests and real `aws s3` command lines out of these, and re-deriving them would mean
	// resolving the SeaweedFS node again on every request — which fails once that node is stopped,
	// at exactly the moment someone is trying to look at what a backup left behind.
	BackupBucket   string `json:"backupBucket"`   // the S3 bucket
	BackupEndpoint string `json:"backupEndpoint"` // http(s)://<fqdn>:8333
	BackupRegion   string `json:"backupRegion"`   //
	BackupSecret   string `json:"backupSecret"`   // the k8s Secret holding the access keys
	// BackupStorage is what a backup's manifest must name: `storageName` for PXC/PS/PSMDB (an
	// entry in spec.backup.storages), `repoName` for PG (a pgBackRest repo). The two are
	// different fields on different CRDs, but they are the same answer to "where does this go".
	BackupStorage string `json:"backupStorage"`
	// PITR describes the binlog collector as it was actually applied ("" = off): enabled with
	// its bucket and upload interval, or deferred because this cluster is a replication replica
	// waiting to be seeded. The two are worth telling apart in the panel — "off" and "on in ten
	// minutes" are different answers to "is point-in-time recovery running".
	PITR  string `json:"pitr"`
	Image string `json:"image"` // the k3s image k3d used
	// Cross-cluster replication (PXC operator only — see k3drepl.go). ReplRole is what this
	// cluster is on the canvas's replication edge: "source", "replica", or "" for neither.
	ReplRole    string   `json:"replRole"`
	ReplChannel string   `json:"replChannel"` // the MySQL channel name, the same on both ends
	ReplPeer    string   `json:"replPeer"`    // the other cluster's CR name
	ReplSources []string `json:"replSources"` // replica only: the source addresses it dials
	// ReplSeededFrom is the S3 destination this cluster was restored from to seed it, and its
	// presence is what stops a redeploy restoring over the top of a working replica. Kept when a
	// link is removed — the data is still the source's, and that is worth being able to read.
	ReplSeededFrom string `json:"replSeededFrom"`
	// ReplSSL is how the replica's channel connects ("" = plaintext): over SSL, and whether it
	// verifies the source's certificate. Replica only. See k3dreplssl.go.
	ReplSSL string `json:"replSsl,omitempty"`
	// TLSCerts says where this cluster's certificates came from when a replication link over SSL
	// had DBCanvas make them ("" = the operator made its own), and TLSSANs what they name beyond
	// the operator's own in-cluster hosts.
	TLSCerts string   `json:"tlsCerts,omitempty"`
	TLSSANs  []string `json:"tlsSans,omitempty"`
	// ReplHosts are the stack DNS names published for a replication source's per-pod
	// LoadBalancer addresses (short name → address), which a replica verifying the source's
	// certificate dials instead of the bare addresses. Published by reconcileStackDNS.
	ReplHosts map[string]string `json:"replHosts,omitempty"`
	// A Percona PostgreSQL operator cluster built as a standby of another one (k3dpgstandby.go):
	// the source's cluster name and frame id, the host:port it streams from, and the source's
	// repository path when it reads that too.
	PGStandbyOf   string `json:"pgStandbyOf,omitempty"`
	PGStandbyOfID string `json:"pgStandbyOfId,omitempty"`
	PGStandbyHost string `json:"pgStandbyHost,omitempty"`
	PGStandbyRepo string `json:"pgStandbyRepo,omitempty"`
	// GrafanaDashboard names the dashboard provisioned into Grafana ("" = none). Grafana
	// with Prometheus wired up but no dashboard reads to a user as monitoring that does
	// not work, so whether one landed is worth reporting rather than leaving to be
	// discovered.
	GrafanaDashboard string `json:"grafanaDashboard"`
	// ManifestDir is where the applied manifests were archived on the first k3s node
	// ("" = not archived). CNPG only: the Percona operators leave their release source in
	// /root already.
	ManifestDir string `json:"manifestDir"`
	// The operator under Delve (frame.K3DDebug) — see k3ddebug.go. DebugStatus is "" when the
	// frame did not ask for it, "listening" when it is up, and carries the reason otherwise:
	// a debugger that could not be attached must not read as one that was.
	DebugPort     int    `json:"debugPort"`     // host port Delve is published on
	DebugNodePort int    `json:"debugNodePort"` // the NodePort behind it (in-stack access)
	DebugBuildDir string `json:"debugBuildDir"` // where the binary was compiled (launch.json substitutePath)
	// DebugGOARCH is what the debug binary was built for. It belongs in the panel because a
	// clone on Windows or macOS needs its language server pointed at linux/<arch> — the
	// operator is Linux-only code, and gopls otherwise reports the Linux-only syscalls it
	// cannot see as undefined errors all over a workspace that is perfectly fine.
	DebugGOARCH string `json:"debugGoarch"`
	DebugStatus string `json:"debugStatus"`
	opdConfig
	// OpenEverest (Operator=="everest"). Namespace above is its DB namespace; Everest itself
	// runs in everest-system. EverestOperators is what was asked for, EverestEngines what the
	// DatabaseEngine objects reported as landed ("pxc 1.20.0", or a state if it did not) — the
	// versions are the chart's catalog's, not DBCanvas's, so they are only knowable afterwards.
	EverestOperators []string `json:"everestOperators,omitempty"`
	EverestEngines   []string `json:"everestEngines,omitempty"`
	EverestURL       string   `json:"everestUrl,omitempty"`     // http://<MetalLB address>:8080, or "pending"
	EverestService   string   `json:"everestService,omitempty"` // everest-system/everest
	EverestUser      string   `json:"everestUser,omitempty"`    // the initial admin login
	// EverestHostPort is where the UI is published on the host (k3d's load balancer → the
	// everest-host NodePort), 0 = not published. Kept across redeploys, like a PMM node's.
	EverestHostPort int `json:"everestHostPort,omitempty"`
}

// k3dSecrets holds the credentials a K3D frame was provisioned with, kept out of k3dConfig
// because that is the non-secret profile the node panel renders in full. Written only on the
// final upsert, once provisioning knows what actually landed.
type k3dSecrets struct {
	// GrafanaPassword is the kube-prometheus-stack admin password (CNPG frames with
	// monitoring enabled). It comes from $GRAFANA_PASSWORD, so it is not generated and not
	// recoverable from the cluster in any friendlier form than reading the chart's Secret.
	GrafanaPassword string `json:"grafanaPassword,omitempty"`
	// EverestPassword is OpenEverest's initial admin password (server.initialAdminPassword),
	// from $EVEREST_PASSWORD. Changing it in Everest afterwards does not update this.
	EverestPassword string `json:"everestPassword,omitempty"`
}

// ---------------------------------------------------------------- the k3d binary

// runK3D executes k3d against the same Docker daemon DBCanvas uses. k3d wants a HOME for its
// config; it never needs one in our flow, so it gets a scratch dir.
func (a *App) runK3D(ctx context.Context, logln func(string), args ...string) (string, error) {
	bin, err := k3dBinary()
	if err != nil {
		return "", fmt.Errorf("k3d is not installed: %w", err)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	// k3d talks to the daemon through DOCKER_HOST (this host's socket), and bind-mounts
	// DOCKER_SOCK into its tools node, a path the daemon must have (daemonSocket).
	env := []string{}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "DOCKER_SOCK=") && !strings.HasPrefix(kv, "DOCKER_HOST=") {
			env = append(env, kv)
		}
	}
	cmd.Env = append(env,
		"DOCKER_HOST="+dockerHostURL(dockerSocket()),
		"DOCKER_SOCK="+daemonSocket(),
		"HOME=/tmp",
	)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	if logln != nil {
		for _, ln := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			if ln != "" {
				logln("k3d: " + ln)
			}
		}
	}
	if err != nil {
		return out.String(), fmt.Errorf("k3d %s: %w", strings.Join(args, " "), err)
	}
	return out.String(), nil
}

// k3dClusterName is the k3d cluster name for a frame: its label, sanitized, scoped by the stack.
// The scope is not cosmetic — every stack's first K3D frame is labelled "k3d-00" by default, and
// k3d cluster names are global to the Docker daemon, so without it two stacks would fight over one
// cluster (the second deploy dies with "a cluster with that name already exists"). For the same
// reason it carries the installation (instance.go) after the stack: two installations on one daemon
// both have a stack 1.
//
// It is the name a deploy creates. A cluster already running may have been created under the
// untagged name the "dbcanvas" installation used before; k3dDeployedCluster is the name to reach it by.
func k3dClusterName(stackID int64, frame designFrame) string {
	return sanitizeName(frame.Label) + k3dStackSuffix(stackID)
}

// k3dDeployedCluster is the name of the cluster a frame's server node runs in: the one its deploy
// recorded, which for a cluster created before names were tagged is not k3dClusterName's.
func k3dDeployedCluster(stackID int64, frame designFrame, server Deployment) string {
	var cfg k3dConfig
	if json.Unmarshal(server.Config, &cfg) == nil && cfg.Cluster != "" {
		return cfg.Cluster
	}
	return k3dClusterName(stackID, frame)
}

// k3dStackSuffix is how every cluster name of one stack of this installation ends.
func k3dStackSuffix(stackID int64) string {
	return fmt.Sprintf("-s%d-%s", stackID, instanceTag())
}

// k3dLegacyStackSuffix is how the legacy installation ended a stack's cluster names before they
// were tagged (see k3dLegacyNames).
func k3dLegacyStackSuffix(stackID int64) string { return fmt.Sprintf("-s%d", stackID) }

// k3dNodeContainer is the container k3d creates for the i-th member (0 = the server).
func k3dNodeContainer(cluster string, i int) string {
	if i == 0 {
		return fmt.Sprintf("%s%s-server-0", k3dContainerPrefix, cluster)
	}
	return fmt.Sprintf("%s%s-agent-%d", k3dContainerPrefix, cluster, i-1)
}

// k3dRoleSuffixes are the names k3d gives the containers of one cluster: the k3s nodes
// themselves, and the nginx load balancer it puts in front of the servers. The tools
// container is not here — it is a transient k3d helper, not part of the cluster.
var k3dRoleSuffixes = []string{"-server-", "-agent-", "-serverlb"}

// k3dStackIDFromContainer reads the stack out of a k3d container name, and reports
// whether the container is one of ours at all.
//
// It is the inverse of k3dClusterName + k3dNodeContainer, and it exists because those
// two are the ONLY place a stack's containers are named by somebody else: k3d creates
// them, so they are "k3d-<frame>-s<stackID>-server-0" rather than the "dbcanvas-<stackID>-…"
// every other node gets. Anything that wants to find a stack's containers by name has to
// ask both questions (see ListManaged and stackIDFromName).
//
// The "-s<digits>" scope is what makes this safe to match on. It is not decoration —
// k3dClusterName adds it because k3d cluster names are global to the daemon — and it is
// also the thing a k3d cluster somebody made by hand will not have, so their clusters
// stay out of a DBCanvas dashboard.
func k3dStackIDFromContainer(name string) (int64, bool) {
	if !strings.HasPrefix(name, k3dContainerPrefix) {
		return 0, false
	}
	rest := strings.TrimPrefix(name, k3dContainerPrefix)
	cluster := ""
	for _, suffix := range k3dRoleSuffixes {
		if i := strings.LastIndex(rest, suffix); i > 0 {
			cluster = rest[:i]
			break
		}
	}
	if cluster == "" {
		return 0, false
	}
	// The cluster name ends with the stack scope: <frame label>-s<stackID>-<instance tag>. A
	// cluster of another installation ends with a different tag, and is not ours — nor is an
	// untagged one, unless this is the installation that made those.
	if c, ok := strings.CutSuffix(cluster, "-"+instanceTag()); ok {
		cluster = c
	} else if !k3dLegacyNames() {
		return 0, false
	}
	i := strings.LastIndex(cluster, "-s")
	if i < 0 {
		return 0, false
	}
	id, err := strconv.ParseInt(cluster[i+2:], 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// ---------------------------------------------------------------- validation

// k3dFrameIssues validates a K3D frame: node count, namespace, operator selection, and the
// CPU/memory budget. The budget produces *warnings*, never errors — it is a judgement call about
// the host, and the operator explicitly asked for one.
func (a *App) k3dFrameIssues(ctx context.Context, f designFrame, members int, opCat OperatorCatalog) []issue {
	var out []issue
	name := f.Label
	if members < 1 || members > 3 {
		out = append(out, issue{Level: "error", Message: "K3D cluster " + name + " must have 1–3 nodes"})
	}
	if !k3dInstalled() {
		out = append(out, issue{Level: "error", Message: "K3D cluster " + name + " needs the k3d binary and none is available: K3D_BIN names a file that does not exist, or there is no k3d download for this platform. Put k3d on PATH or set K3D_BIN"})
	}
	if _, ok := loadK3SCatalog().resolveK3SVersion(f.K3DK3SVersion); !ok {
		out = append(out, issue{Level: "error", Message: "K3D cluster " + name + " requests an unknown Kubernetes version " + f.K3DK3SVersion + " — pick one from the list, or run `dbcanvas versions update` for a newer catalogue"})
	}
	if ns := strings.TrimSpace(f.K3DNamespace); ns != "" && !validNamespace(ns) {
		out = append(out, issue{Level: "error", Message: "K3D cluster " + name + " has an invalid namespace " + ns + " — use lowercase letters, digits and '-' (a DNS-1123 label)"})
	}
	if op := strings.TrimSpace(f.K3DOperator); op != "" {
		if !k3dDeployableOperator[op] {
			out = append(out, issue{Level: "error", Message: "K3D cluster " + name + ": unknown operator " + op})
		} else if chart, helmInstalled := k3dChartOperator[op]; helmInstalled {
			// A Helm-installed operator's version is a *chart* version, so it is checked
			// against the chart catalog rather than the Percona operator one. An empty version
			// means the chart repo's latest; a catalog with no charts (make versions never run)
			// accepts anything, since helm is the one that ultimately resolves it.
			if why, broken := everestBrokenVersions[strings.TrimSpace(f.K3DOperatorVer)]; op == "everest" && broken {
				out = append(out, issue{Level: "error", Message: "K3D cluster " + name + " pins OpenEverest " +
					strings.TrimSpace(f.K3DOperatorVer) + ", which cannot be used: " + why + " — pick another chart version"})
			} else if _, ok := loadChartCatalog().resolveChartVersion(chart, f.K3DOperatorVer); !ok {
				out = append(out, issue{Level: "error", Message: "K3D cluster " + name + " requests an unknown " + chart + " chart version — pick one from the list, or run `dbcanvas versions update` for a newer catalogue"})
			}
		} else if _, ok := opCat.resolveOperatorVersion(op, f.K3DOperatorVer); !ok {
			out = append(out, issue{Level: "error", Message: "K3D cluster " + name + " requests an unknown " + op + " operator version — pick one from the list, or run `dbcanvas versions update` for a newer catalogue"})
		}
	}

	// cert-manager's release is a chart version too, and checked the same way: an empty one is
	// the catalog's latest, and no catalog at all accepts anything (the deploy has a fallback).
	// Only worth saying when the frame actually installs it.
	if f.K3DCertManager {
		if _, ok := loadChartCatalog().resolveChartVersion(certManagerChart, f.K3DCertManagerVer); !ok {
			out = append(out, issue{Level: "error", Message: "K3D cluster " + name + " requests an unknown cert-manager version " + f.K3DCertManagerVer + " — pick one from the list, or run `dbcanvas versions update` for a newer catalogue"})
		}
	}

	// Debugging the operator is wired up per operator (k3dDebuggableOperator), and its host port
	// is fixed rather than auto-assigned — both are things a design can ask for and not get, so
	// both are said here rather than discovered in a deploy log. The port checks apply only when
	// the frame publishes one at all; the in-app debugger needs no host port.
	if f.K3DDebug {
		if op := strings.TrimSpace(f.K3DOperator); !k3dDebuggableOperator(op) {
			out = append(out, issue{Level: "warning", Message: "K3D cluster " + name + " asks to run its operator under Delve, which " +
				k3dOperatorLabel(op) + " does not support yet — the cluster deploys normally, without a debugger"})
		} else if k3dDebugPublishes(f) {
			if p := k3dDebugHostPort(f); p < 1024 {
				out = append(out, issue{Level: "error", Message: "K3D cluster " + name + ": the debugger's host port " + strconv.Itoa(p) +
					" is privileged — pick one above 1024"})
			} else if used, err := a.engCtx(ctx).ListPublishedPorts(ctx); err == nil {
				owner, taken := used[p]
				_, mine := k3dStackIDFromContainer(owner) // a cluster of this installation, not another's of the same label
				if taken && !(mine && strings.HasPrefix(owner, k3dContainerPrefix+sanitizeName(f.Label)+"-s")) {
					out = append(out, issue{Level: "warning", Message: "K3D cluster " + name + ": host port " + strconv.Itoa(p) +
						" (the debugger) is already published by " + owner + " — the deploy will fail unless it is gone by then"})
				}
			}
		}
	}

	// A design saved before the PMM picker was hidden for the community operators can still
	// carry a PMM node. It is ignored at deploy (see provisionK3DFrame), but silently ignoring
	// it would leave the user expecting monitoring that will never appear. Neither operator is
	// a Percona product and neither has a pmm-client sidecar to configure.
	if _, chartInstalled := k3dChartOperator[f.K3DOperator]; chartInstalled && f.K3DOperator != "everest" && f.PMMNodeID != "" {
		out = append(out, issue{Level: "warning", Message: "K3D cluster " + name + " has a PMM node selected, which " +
			k3dOperatorLabel(f.K3DOperator) + " cannot use — it is not a Percona product and ships no pmm-client. " +
			"Clear it; enable Prometheus/Grafana monitoring on the cluster instead"})
	}

	// Crunchy's exporter is not built for every PostgreSQL major, and the operator's refusal
	// is invisible: the sidecar still runs and still scrapes, it just has no role to log in
	// as and publishes nothing. Only an explicitly chosen version can land here — an unset
	// one is defaulted to a supported major (see pgoPGVersion).
	if is, ok := pgoExporterIssue(f, name); ok {
		out = append(out, is)
	}

	out = append(out, everestFrameIssues(f)...)
	out = append(out, k3dCRSpecIssues(f)...)

	// The CPU/memory budget is for the whole cluster, split across its nodes.
	cpus, memGB := k3dCPUs(f), k3dMemoryGB(f)
	if cpus < 4 || memGB < 6 {
		out = append(out, issue{Level: "warning", Message: fmt.Sprintf("K3D cluster %s is allotted %d CPU / %d GiB — a database cluster (3 pods plus a proxy or router) is unlikely to schedule below 4 CPU / 6 GiB", name, cpus, memGB)})
	}
	// An async PS cluster adds 3 Orchestrator pods on top of the database and the proxy.
	if f.K3DOperator == "ps" && psClusterType(f.K3DClusterType) == "async" && (cpus < 8 || memGB < 12) {
		out = append(out, issue{Level: "warning", Message: fmt.Sprintf("K3D cluster %s runs async replication — 9 pods (3 MySQL + 3 Orchestrator + 3 HAProxy) against %d CPU / %d GiB; below 8 CPU / 12 GiB, use group replication instead", name, cpus, memGB)})
	}
	// A sharded MongoDB cluster is 3 replica-set + 3 config-server + 3 mongos pods.
	if f.K3DOperator == "psmdb" && f.K3DSharding && (cpus < 8 || memGB < 12) {
		out = append(out, issue{Level: "warning", Message: fmt.Sprintf("K3D cluster %s is sharded — 9 MongoDB pods (replica set + config servers + mongos) against %d CPU / %d GiB; below 8 CPU / 12 GiB, deploy it as a replica set instead", name, cpus, memGB)})
	}
	if ncpu, memBytes := a.engCtx(ctx).HostResources(ctx); ncpu > 0 && memBytes > 0 {
		hostGB := int(memBytes / (1 << 30))
		if cpus*5 > ncpu*4 || memGB*5 > hostGB*4 { // > 80% of the host
			out = append(out, issue{Level: "warning", Message: fmt.Sprintf("K3D cluster %s is allotted %d CPU / %d GiB of this host's %d CPU / %d GiB — leaving under 20%% for the host and the rest of the stack", name, cpus, memGB, ncpu, hostGB)})
		}
	}
	return out
}

// k3dPGFeatureIssues validates the three cluster features the Percona Operator for PostgreSQL
// grew in 3.1.0: spec.logicalReplicas, spec.logcollector and spec.extensions.pg_tde.
//
// The version gate is an error rather than a warning because of *how* an older operator fails.
// Its CRD has no such field, so the API server rejects the entire custom resource with a strict
// decoding error and no cluster is created at all — the deploy does not come up with one feature
// missing, it comes up with nothing. Saying "that needs 3.1.0" on the canvas is the difference
// between a design somebody can fix and a deploy log reading `unknown field "spec.logicalReplicas"`.
//
// Like k3dBackupIssues this lives outside k3dFrameIssues because it needs the design: pg_tde has
// no local keyring, and the CRD refuses encryption without a vault, so TDE is only an option at
// all when the canvas carries an OpenBao node.
//
// `deployed` is whether this frame's members are all already running, and it decides ERROR vs
// WARNING for everything below. Every finding here is about what cr.yaml will say at deploy time,
// and a running frame is not deployed again (handleDeployStack skips a frame whose members are
// all up) — so for one of those an error would block the whole stack, including unrelated frames
// somebody is trying to add, over a cr.yaml nothing is going to re-apply. It would also be
// unactionable: a deployed frame's settings are locked in the designer. This matters because
// these rules can become true *after* a frame was built — the pg_tde/logical-replicas conflict
// below was added to a codebase that had already deployed clusters with both.
func k3dPGFeatureIssues(f designFrame, doc designDoc, opCat OperatorCatalog, deployed bool) []issue {
	if f.Type != "k3d" {
		return nil
	}
	lvl, tail := "error", ""
	if deployed {
		lvl, tail = "warning", " (this cluster is already running, so nothing here is re-applied — destroy the frame to change it)"
	}
	wanted := []string{}
	if pgLogicalReplicas(f) > 0 {
		wanted = append(wanted, "logical replicas")
	}
	// Only when it was explicitly turned OFF: the knob is a negative, so an untouched frame is
	// indistinguishable from one that never had the option — and "off" is what an operator below
	// 3.1.0 does anyway, which makes the default the one setting worth staying quiet about.
	if f.K3DPGNoLogCollector {
		wanted = append(wanted, "persistent logging")
	}
	if f.K3DPGTDE {
		wanted = append(wanted, "transparent data encryption")
	}
	if len(wanted) == 0 {
		return nil
	}
	name, asked := f.Label, strings.Join(wanted, ", ")

	// Wrong operator: the settings are simply not read. Worth saying — a frame switched from the
	// Percona operator to CloudNativePG or Crunchy keeps them, and silence would look like they
	// still apply.
	if f.K3DOperator != "pg" {
		return []issue{{Level: "warning", Message: "K3D cluster " + name + " has " + asked +
			" set, which only the Percona Operator for PostgreSQL has — this cluster runs " +
			orDefault(k3dOperatorLabel(f.K3DOperator), "no operator") + ", and the settings are ignored"}}
	}

	var out []issue
	ver, ok := opCat.resolveOperatorVersion("pg", f.K3DOperatorVer)
	switch {
	case !ok:
		// An unresolvable version is already an error of its own (k3dFrameIssues), so this only
		// adds what that one cannot know: these options are the reason it matters here.
		out = append(out, issue{Level: lvl, Message: "K3D cluster " + name + " asks for " + asked +
			", which needs a known operator version to check against " + pgFeatures310 + " — pick one from the list, or run `dbcanvas versions update` for a newer catalogue" + tail})
	case !pgHasClusterFeatures(ver):
		out = append(out, issue{Level: lvl, Message: "K3D cluster " + name + " asks for " + asked +
			", which the Percona Operator for PostgreSQL only has from " + pgFeatures310 + " — this frame pins " + ver +
			", whose CRD has no such field, so it would reject the whole cr.yaml and create no cluster at all. " +
			"Choose " + pgFeatures310 + " or newer, or turn the option off" + tail})
	}

	// pg_tde's key store. There is no local keyring to fall back on: the CRD carries a CEL rule
	// ("vault is required for enabling pg_tde") that refuses the custom resource outright.
	if f.K3DPGTDE {
		hasBao := false
		for _, n := range doc.Nodes {
			if n.Type == "openbao" && (f.OpenBaoNodeID == "" || n.ID == f.OpenBaoNodeID) {
				hasBao = true
				break
			}
		}
		if !hasBao {
			out = append(out, issue{Level: lvl, Message: "K3D cluster " + name +
				" has transparent data encryption on but no OpenBao node to keep the principal key in — pg_tde has no local keyring, " +
				"and the CRD refuses the cluster without a vault. Add an OpenBao node and select it" + tail})
		}
	}

	// Logical replicas and pg_tde do not compose in 3.1.0, and the way they fail is expensive to
	// discover: the CR is accepted, the cluster comes up healthy, and only the replicas break.
	//
	// The operator projects the pg_tde credentials (the `pg-tde` volume, mounted at /pgconf/tde)
	// into the instance pods and NOT into the logical-replica bootstrap Job. That job restores a
	// pg_tde-enabled data directory and then runs pg_createsubscriber, which starts the restored
	// standby — and the startup process dies on
	//
	//	FATAL: could not open file "/pgconf/tde/token" for "vault_token": No such file or directory
	//
	// after which the operator marks the replica `state: broken` / `reason: BootstrapFailed` and
	// nothing retries it. Observed on 3.1.0 with PostgreSQL 18.6; walEncryption is NOT the
	// trigger — the restored postgresql.conf had pg_tde.wal_encrypt = 'off' and it still failed,
	// because shared_preload_libraries carries pg_tde and its key provider config points at that
	// token path regardless.
	//
	// There is no way to fix this from the custom resource: a logicalReplicas entry has no
	// volumes/volumeMounts field to add the secret with (the CRD allows only affinity,
	// bootstrapMethod, dataVolumeClaimSpec, databases, expose, the probes, metadata, name,
	// priorityClassName, resources and tolerations), and both bootstrap methods go through
	// pg_createsubscriber. So the two options are genuinely exclusive, which is why this is an
	// error rather than a warning: a warning would let somebody deploy a cluster whose replicas
	// are already dead.
	if pgLogicalReplicas(f) > 0 && f.K3DPGTDE {
		msg := "K3D cluster " + name +
			" asks for logical replicas and transparent data encryption together, which the Percona Operator for PostgreSQL " +
			"cannot do yet: it does not mount the pg_tde credentials into the logical-replica bootstrap job, so the restored " +
			"replica fails to start (`could not open file \"/pgconf/tde/token\"`) and the operator marks it broken. " +
			"The cluster itself is fine — turn one of the two off"
		if deployed {
			msg = "K3D cluster " + name + "'s logical replicas are broken and cannot recover: the Percona Operator for " +
				"PostgreSQL does not mount the pg_tde credentials into the logical-replica bootstrap job, so the restored " +
				"replica failed to start (`could not open file \"/pgconf/tde/token\"`). The cluster itself is fine. " +
				"To fix it, destroy this frame and redeploy it with either logical replicas or encryption, not both"
		}
		out = append(out, issue{Level: lvl, Message: msg})
	}
	return out
}

// k3dBackupIssues warns when a frame's backup target cannot actually be used by the operator it
// runs. Today that is one case, and it is a quiet one: **pgBackRest speaks S3 only over TLS**, so the
// PostgreSQL operator cannot back up to a SeaweedFS node with plain HTTP. installPGOperator does the
// right thing — it keeps the operator's own PVC repo rather than configuring a repo that would fail
// every backup — but it says so only in the node's deploy log, which is not where anyone looks. The
// symptom is a bucket that stays empty forever.
//
// It is a warning, not an error: the cluster deploys, and it does back up — just to a volume inside
// the k3s cluster instead of to S3.
//
// The other three operators are fine on plain HTTP: xbcloud and PBM both do plaintext S3, and their
// storages already skip TLS verification.
//
// This lives outside k3dFrameIssues because it needs the design (to find the SeaweedFS node), which
// that function does not take.
func k3dBackupIssues(f designFrame, doc designDoc) []issue {
	// Point-in-time recovery is the PXC operator's binlog collector, and it uploads to S3 —
	// there is no PVC fallback for it, so without a store it is an option that would silently
	// do nothing. Checked for every frame, whether or not it is part of a replication link.
	var out []issue
	if f.K3DPITR {
		switch {
		case f.K3DOperator != "pxc":
			out = append(out, issue{Level: "warning", Message: "K3D cluster " + f.Label +
				" has point-in-time recovery on, but it is a " + orDefault(k3dOperatorLabel(f.K3DOperator), "bare Kubernetes") +
				" cluster — the binlog collector is a Percona XtraDB Cluster operator feature and the setting is ignored"})
		case f.SeaweedFSNodeID == "":
			out = append(out, issue{Level: "error", Message: "K3D cluster " + f.Label +
				" has point-in-time recovery on but no SeaweedFS backup store — the binlog collector uploads binary logs to S3, and there is nowhere to put them"})
		}
	}
	// Crunchy's operator is where Percona's was forked from and runs the same pgBackRest, so
	// the constraint and the fallback are identical — see installPGOOperator.
	if (f.K3DOperator != "pg" && f.K3DOperator != "pgo") || f.SeaweedFSNodeID == "" {
		return out
	}
	for _, n := range doc.Nodes {
		if n.ID != f.SeaweedFSNodeID || n.Type != "seaweedfs" {
			continue
		}
		if !n.TLS {
			return append(out, issue{Level: "warning", Message: "K3D cluster " + f.Label + " cannot back up to SeaweedFS node " + n.Label +
				": pgBackRest speaks S3 only over TLS, so the cluster will use the operator's own PVC repo instead and the bucket will stay empty — turn on S3 TLS for " + n.Label + " to back up to it"})
		}
		return out
	}
	return out // a SeaweedFS node that is not in the design is already reported elsewhere
}

// validNamespace enforces a DNS-1123 label (what Kubernetes accepts as a namespace).
func validNamespace(s string) bool {
	if len(s) == 0 || len(s) > 63 {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '-' && i != 0 && i != len(s)-1:
		default:
			return false
		}
	}
	return true
}

// Defaults for the frame's knobs, so an older design (or a hand-written one) still deploys.
func k3dCPUs(f designFrame) int {
	if f.K3DCPUs > 0 {
		return f.K3DCPUs
	}
	return 4
}
func k3dMemoryGB(f designFrame) int {
	if f.K3DMemoryGB > 0 {
		return f.K3DMemoryGB
	}
	return 8
}

// k3dDiskLimits returns the per-node disk rate limits in bytes/sec (0 = unlimited), clamped
// the same way applyVMSize clamps a plain node's. No default: a K3D frame designed before
// these fields existed stays unthrottled.
func k3dDiskLimits(f designFrame) (readBPS, writeBPS int64) {
	if f.K3DDiskReadMBps > 0 {
		readBPS = int64(clampInt(f.K3DDiskReadMBps, 1, 16384)) * (1 << 20)
	}
	if f.K3DDiskWriteMBps > 0 {
		writeBPS = int64(clampInt(f.K3DDiskWriteMBps, 1, 16384)) * (1 << 20)
	}
	return readBPS, writeBPS
}

// k3dDiskLimitLabel describes the per-node disk ceiling for the properties panel. Empty when
// the frame is unthrottled, so the card shows nothing rather than "unlimited · unlimited".
func k3dDiskLimitLabel(f designFrame) string {
	var parts []string
	if f.K3DDiskReadMBps > 0 {
		parts = append(parts, fmt.Sprintf("read %d MB/s", clampInt(f.K3DDiskReadMBps, 1, 16384)))
	}
	if f.K3DDiskWriteMBps > 0 {
		parts = append(parts, fmt.Sprintf("write %d MB/s", clampInt(f.K3DDiskWriteMBps, 1, 16384)))
	}
	if len(parts) == 0 {
		return ""
	}
	label := strings.Join(parts, " · ") + " per node"
	if p := strings.TrimSpace(f.K3DDevicePath); p != "" {
		label += " on " + p
	}
	return label
}

func k3dNamespace(f designFrame) string {
	if ns := strings.TrimSpace(f.K3DNamespace); ns != "" {
		return ns
	}
	return "default"
}

// k3dExposeOf normalizes one section's Service type, falling back to the frame's legacy
// single-value setting (designs saved before the per-section split) and then to ClusterIP.
func k3dExposeOf(want, fallback string) string {
	if t, ok := k3dExposeTypes[strings.ToLower(strings.TrimSpace(want))]; ok {
		return t
	}
	if t, ok := k3dExposeTypes[strings.ToLower(strings.TrimSpace(fallback))]; ok {
		return t
	}
	return "ClusterIP"
}

// k3dProxy is the front end in front of the database: HAProxy (cr.yaml's own default) or ProxySQL.
// They are mutually exclusive.
func k3dProxy(f designFrame) string {
	if strings.ToLower(strings.TrimSpace(f.K3DProxy)) == "proxysql" {
		return "proxysql"
	}
	return "haproxy"
}

// ---------------------------------------------------------------- provisioning

// provisionK3DFrame brings up a k3d cluster and (optionally) a Percona operator on it.
func (a *App) provisionK3DFrame(st Stack, frame designFrame, doc designDoc) {
	domain := envOr("DOMAIN", "example.net")
	hosts := stackHostnames(doc)

	var members []designNode
	for _, n := range doc.Nodes {
		if n.FrameID == frame.ID && n.Type == "k3d" {
			members = append(members, n)
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Label < members[j].Label })
	if len(members) == 0 {
		log.Printf("stack %d k3d %s: no members", st.ID, frame.Label)
		return
	}

	cluster := k3dClusterName(st.ID, frame)
	nodes := len(members)
	cpus, memGB := k3dCPUs(frame), k3dMemoryGB(frame)
	ns := k3dNamespace(frame)
	proxy := k3dProxy(frame)
	exposePXC := k3dExposeOf(frame.K3DExposePXC, frame.K3DExpose)
	exposeProxy := k3dExposeOf(frame.K3DExposeHAProxy, frame.K3DExpose)
	if proxy == "proxysql" {
		exposeProxy = k3dExposeOf(frame.K3DExposeProxySQL, frame.K3DExpose)
	}
	// The source end of a cross-cluster replication link has to be dialable from outside its own
	// Kubernetes cluster, and the only per-pod address the operator can give it is a Service. A
	// ClusterIP is reachable from inside this cluster and nowhere else, so the frame's own setting
	// is overridden rather than left to produce a link that cannot connect. Validation says so at
	// design time; this says so again in the log, on the node the user is watching.
	replRole, replChannel := k3dReplRole(doc, frame.ID)
	if replRole == "source" && !strings.EqualFold(exposePXC, "LoadBalancer") {
		exposePXC = "LoadBalancer"
	}

	// The Kubernetes the cluster runs. An unknown tag was already flagged by validation; fall back
	// to the catalog's latest rather than letting k3d pick its own (stale) default.
	k3sCat := loadK3SCatalog()
	k3sTag, ok := k3sCat.resolveK3SVersion(frame.K3DK3SVersion)
	if !ok {
		k3sTag = k3sCat.Latest
	}
	k3sImage := k3sCat.k3sImageRef(k3sTag)

	opCat := loadOperatorCatalog()
	operator := strings.TrimSpace(frame.K3DOperator)
	operatorVer := ""
	if chart, helmInstalled := k3dChartOperator[operator]; helmInstalled {
		// A chart-installed operator's version is a *chart* version, so it resolves against the
		// chart catalog, not the Percona operator one. Without this it would fall through to the
		// branch below, find no such product, and silently disable the operator.
		if v, ok := loadChartCatalog().resolveChartVersion(chart, frame.K3DOperatorVer); ok {
			operatorVer = v
		} else {
			operator = ""
		}
	} else if operator != "" {
		if v, ok := opCat.resolveOperatorVersion(operator, frame.K3DOperatorVer); ok {
			operatorVer = v
		} else {
			operator = "" // validation already flagged this; do not guess a version
		}
	}

	// PMM monitors the four Percona operators' clusters through a pmm-client sidecar the
	// operator's own CR configures. CloudNativePG is not a Percona product, has no such
	// sidecar, and nothing in installCNPGOperator consumes PMMNodeID — so a PMM node
	// selected against a CNPG frame is ignored here rather than recorded as monitoring
	// that does not exist. CNPG's monitoring is Prometheus/Grafana, which
	// installCNPGOperator sets MonitoredBy to when it lands.
	monitoredBy := ""
	if _, chartInstalled := k3dChartOperator[operator]; frame.PMMNodeID != "" && !chartInstalled {
		for _, m := range doc.Nodes {
			if m.ID == frame.PMMNodeID && m.Type == "pmm" {
				monitoredBy = fqdnOf(hosts[m.ID], domain)
			}
		}
	}
	backupRepo := ""
	if frame.SeaweedFSNodeID != "" {
		backupRepo = "SeaweedFS S3" // refined to name the bucket once the node is up (k3dBackupSecret)
	}

	// One Deployment row per member, up front: without these the canvas shows no cards.
	base := k3dConfig{
		Cluster: cluster, Nodes: nodes, CPUs: cpus, MemoryGB: memGB, K3SVersion: k3sTag,
		Operator: operator, OperatorVer: operatorVer, Namespace: ns,
		Proxy: proxy, Expose: exposePXC, ExposePXC: exposePXC, ExposeProxy: exposeProxy,
		Sharding:    frame.K3DSharding,
		MonitoredBy: monitoredBy, BackupRepo: backupRepo, ClusterName: k3dCRName(frame),
		DiskLimit: k3dDiskLimitLabel(frame),
		ReplRole:  replRole, ReplChannel: replChannel,
		CopyOf: strings.TrimSpace(frame.K3DCopyOf),
	}
	// A redeploy must not forget that this cluster has already been seeded — base is built from
	// the design, not from what is on disk, and without this the seed would run again and replace
	// a working replica's data.
	if replRole != "" {
		base.ReplSeededFrom = a.k3dReplSeededFrom(st, doc, frame)
	}
	if operator == "psmdb" {
		base.ExposeReplset = k3dExposeOf(frame.K3DExposeReplset, frame.K3DExpose)
		base.Expose = base.ExposeReplset // the card shows the database tier
		if frame.K3DSharding {
			base.ExposeMongos = k3dExposeOf(frame.K3DExposeMongos, frame.K3DExpose)
		}
	}
	if operator == "ps" {
		base.ClusterType = psClusterType(frame.K3DClusterType)
		base.Proxy = psProxy(frame.K3DProxy, base.ClusterType)
		base.ExposeMySQL = k3dExposeOf(frame.K3DExposeMySQL, frame.K3DExpose)
		base.Expose = base.ExposeMySQL
		if base.Proxy == "router" {
			base.ExposeProxy = k3dExposeOf(frame.K3DExposeRouter, frame.K3DExpose)
		}
	}
	if operator == "pg" {
		base.ExposePG = k3dExposeOf(frame.K3DExposePG, frame.K3DExpose)
		// The source of a standby link: a standby in another Kubernetes cluster dials its primary
		// Service, which a ClusterIP would not let it reach (k3dpgstandby.go).
		if k3dPGIsStandbySource(doc, frame.ID) {
			base.ExposePG = "LoadBalancer"
		}
		base.ExposePGBouncer = k3dExposeOf(frame.K3DExposePGBouncer, frame.K3DExpose)
		base.Expose = base.ExposePG
		// The 3.1.0 features, seeded from the design so the cards say something before the
		// operator is installed. installPGOperator overwrites them with what it actually applied
		// — including setting them back to zero on an operator too old to have them.
		if pgHasClusterFeatures(operatorVer) {
			base.PGLogicalReplicas = pgLogicalReplicas(frame)
			base.PGLogCollector = pgLogCollector(frame)
		}
	}
	if operator == "pgo" {
		base.ExposePG = k3dExposeOf(frame.K3DExposePG, frame.K3DExpose)
		base.ExposePGBouncer = k3dExposeOf(frame.K3DExposePGBouncer, frame.K3DExpose)
		base.Expose = base.ExposePG
		base.PGOInstances = pgoInstances(frame)
		base.PGOStorageGB = pgoStorageGB(frame)
		base.PGOPGVersion = pgoPGVersion(frame)
	}
	if operator == "everest" {
		// The frame's namespace is Everest's DB namespace, not where Everest itself runs.
		base.Namespace = everestDBNamespace(frame)
		base.EverestOperators = everestChosen(frame)
		// Read before the pending rows below overwrite the old config.
		base.EverestHostPort = a.everestPreviousHostPort(st.ID, members[0].ID)
	}
	if repo, ok := k3dOperatorRepos[operator]; ok && operator != "" {
		base.OperatorSrc = fmt.Sprintf("%s/%s-%s", k3dOperatorDir, repo, operatorVer)
	}
	if frame.RepositoryNodeID != "" {
		base.Repository = fqdnOf(hosts[frame.RepositoryNodeID], domain)
		base.repoStack, base.repoNode = st.ID, frame.RepositoryNodeID
	}
	for i, n := range members {
		cfg := base
		cfg.Role = "agent"
		if i == 0 {
			cfg.Role = "server"
		}
		cfg.Hostname = hosts[n.ID]
		cfg.FQDN = fqdnOf(hosts[n.ID], domain)
		cfgJSON, _ := json.Marshal(cfg)
		a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, State: DeployPending, Config: cfgJSON})
	}

	ctx, endScope := a.deployScope(st.ID, a.nodeEngine(st, frame.Type))
	go func() {
		defer endScope()
		progs := map[string]*pxcProg{}
		for _, n := range members {
			progs[n.ID] = a.pxcNewProg(st.ID, n.ID)
			a.store.SetDeploymentState(st.ID, n.ID, DeployProvisioning)
			progs[n.ID].phase("Waiting for Intranet to be ready", 5)
		}
		pr := progs[members[0].ID] // the server node carries the cluster-wide progress
		failAll := func(format string, args ...any) {
			for _, n := range members {
				progs[n.ID].fail(format, args...)
			}
		}

		_, intranetIP, werr := a.waitIntranet(ctx, st.ID, doc, deployTimeout())
		if werr != nil {
			failAll("%v", werr)
			return
		}

		// ---- pull the k3s image ourselves, for OUR platform, before k3d ever touches it ----
		// k3d does not have a --platform flag, and its own pull path (docker.ImagePull with empty
		// PullOptions, then ContainerCreate with a nil platform) never sends one either — see
		// https://github.com/k3d-io/k3d/discussions/1031. Left alone, the daemon resolves
		// rancher/k3s's multi-arch manifest against its OWN host architecture, which silently
		// ignores K8S_PLATFORM (e.g. an arm64 daemon creates arm64 k3s nodes even though this
		// K3D frame targets linux/amd64).
		//
		// Pre-pulling the exact repo:tag for k8sPlatform() is not enough on its own: under the
		// containerd image store, a tag can hold multiple platform variants at once, and k3d's
		// platform-blind ContainerCreate then resolves to the HOST's architecture regardless of
		// which variant we just pulled (verified live — see ImageRemove's doc comment in docker.go).
		// Removing the reference first guarantees only k8sPlatform()'s variant is cached, so k3d's
		// create has nothing left to be ambiguous about.
		pr.phase("Pulling the k3s image", 10)
		a.engCtx(ctx).ImageRemove(ctx, k3sImage)
		if err := a.engCtx(ctx).EnsureImage(ctx, k3sCat.Repository, k3sTag, k8sPlatform()); err != nil {
			failAll("pull k3s image %s: %v", k3sImage, err)
			return
		}
		pr.logln("k3s image " + k3sImage + " ready for " + k8sPlatform())

		// ---- a Repository node: containerd pulls through its registry ----
		// k3s reads registries.yaml only when it starts, so it is handed to k3d at create time;
		// k3d copies it into every node. The endpoint is the Repository's FQDN, which a k3s node
		// resolves through Docker's embedded DNS (it is a network alias), not the Intranet.
		var registryArgs []string
		if frame.RepositoryNodeID != "" {
			pr.phase("Waiting for the Repository", 12)
			rcfg, err := a.waitRepository(ctx, st.ID, frame.RepositoryNodeID)
			if err != nil {
				failAll("%v", err)
				return
			}
			f, err := os.CreateTemp("", "dbcanvas-registries-*.yaml")
			if err == nil {
				_, err = f.WriteString(repoRegistriesYAML(rcfg.FQDN, rcfg.Contents.Images))
				f.Close()
				defer os.Remove(f.Name())
			}
			if err != nil {
				failAll("write registries.yaml: %v", err)
				return
			}
			registryArgs = []string{"--registry-config", f.Name()}
			pr.logln("images pull through the Repository at " + rcfg.FQDN + ":5000 (registries.yaml; upstream for anything it does not hold)")
		}

		// ---- create the cluster on the stack network ----
		pr.phase("Creating k3d cluster", 15)
		// NOTE: k3d's --servers-memory/--agents-memory are deliberately NOT used. They work by
		// writing a fake /proc/meminfo under $HOME and bind-mounting that *host* path into the k3s
		// container — which breaks whenever k3d and the daemon do not share a filesystem (Docker
		// Desktop's VM on macOS): the daemon looks for the file on its own side, does not find
		// it, and the mount fails ("not a directory"). CPU and memory are both imposed with
		// ContainerUpdate below instead: a real cgroup limit, the same wherever the daemon runs.
		args := []string{
			"cluster", "create", cluster,
			// The Kubernetes version is always ours, never k3d's default — that one trails the
			// releases (5.8.3 still ships v1.31.5), and an API server too old for an operator's CRDs
			// makes the operator uninstallable: the ps-operator's clusterset CRD has a CEL rule that
			// needs the `format` library, and a 1.31 API server rejects the CRD outright.
			"--image", k3sImage,
			"--network", networkName(st.ID),
			"--servers", "1",
			"--agents", strconv.Itoa(nodes - 1),
			// servicelb (klipper) and MetalLB both hand out external IPs and fight over them;
			// MetalLB is the one we want. Traefik is not needed and just eats resources.
			"--k3s-arg", "--disable=servicelb@server:*",
			"--k3s-arg", "--disable=traefik@server:*",
			// Let the *daemon* pick the host port the API server is published on. Left to itself k3d
			// probes for a free port in its own network namespace — which, when DBCanvas runs in a
			// container, is not the host's: the port can be free in here and taken out there (another
			// cluster's serverlb, say), and the create then dies with "Bind for 127.0.0.1:xxxxx
			// failed: port is already allocated". Port 0 defers the choice to Docker, which knows.
			// Nothing uses this port anyway — kubectl runs inside the server node.
			"--api-port", "0.0.0.0:0",
			"--wait", "--timeout", "10m",
		}
		// The debugger's port is published here or not at all: k3d fixes a cluster's port
		// mappings at create time. See k3ddebug.go.
		if k3dDebugOn(frame) {
			args = append(args, k3dDebugCreateArgs(frame)...)
		}
		args = append(args, registryArgs...)
		// Volumes on a Ceph node: the k3s nodes need the host's /dev and kernel modules, and no
		// local-path provisioner — see ceph.go.
		if k3dOnCeph(frame) {
			args = append(args, k3dCephCreateArgs()...)
		}
		// A previous run (or a failed one) may have left the cluster behind, and k3d refuses to
		// create over it. Removing it first makes a redeploy idempotent — the same thing every
		// other provisioner does with "remove the container of this name before creating it".
		a.runK3D(ctx, nil, "cluster", "delete", cluster)
		// ...and any cluster of this stack no frame is named for any more: a renamed frame's
		// old cluster, still holding its host ports. Only this stack's, and never a sibling
		// frame's — every current frame's name is kept.
		for _, stale := range k3dStaleClusters(a.k3dStackClusters(ctx, st.ID), st.ID, doc) {
			if _, err := a.runK3D(ctx, nil, "cluster", "delete", stale); err == nil {
				pr.logln("deleted k3d cluster " + stale + ", left behind by a frame that has since been renamed or removed")
			}
		}
		// The debugger's host port is fixed (it goes in an IDE's launch.json), so a collision is
		// possible — and k3d's own failure for it lands halfway through creating the cluster.
		// Checked after the delete above, or a redeploy would collide with its own predecessor.
		if k3dDebugOn(frame) && k3dDebugPublishes(frame) {
			if used, err := a.engCtx(ctx).ListPublishedPorts(ctx); err == nil {
				if owner, taken := used[k3dDebugHostPort(frame)]; taken {
					failAll("host port %d (the debugger) is already published by %s — pick another on the frame",
						k3dDebugHostPort(frame), owner)
					return
				}
			}
		}
		// The Everest UI's host port, like the debugger's, can only be published at create.
		// Picked after the delete, so a redeploy keeps its own port.
		if operator == "everest" {
			if hp, err := a.everestPickHostPort(ctx, containerName(st.ID, frame.ID)+"#everest", base.EverestHostPort); err != nil {
				pr.logln("the Everest UI will not be published on the host: " + err.Error())
				base.EverestHostPort = 0
			} else {
				base.EverestHostPort = hp
				args = append(args, everestCreateArgs(hp)...)
			}
		}
		if _, err := a.runK3D(ctx, pr.logln, args...); err != nil {
			failAll("create k3d cluster: %v", err)
			return
		}

		// ---- adopt the containers k3d created, one per member card ----
		pr.phase("Registering nodes", 30)
		// The CPU/memory budget is for the whole cluster, so each node gets an equal share.
		nanoCPUs := int64(float64(cpus) / float64(nodes) * 1e9)
		memPerNode := int64(max(1, memGB/nodes)) << 30
		// Disk limits are per node, not a divided total — see the designFrame comment.
		diskReadBPS, diskWriteBPS := k3dDiskLimits(frame)
		nodeCIDs := make([]string, 0, nodes)
		serverID := ""
		for i, n := range members {
			cname := k3dNodeContainer(cluster, i)
			cid, ok, _ := a.engCtx(ctx).ContainerByName(ctx, cname)
			if !ok {
				failAll("k3d did not create the expected container %s", cname)
				return
			}
			if i == 0 {
				serverID = cid
			}
			// Impose this node's share of the cluster's CPU/memory budget as a cgroup limit.
			if err := a.engCtx(ctx).ContainerUpdate(ctx, cid, nanoCPUs, memPerNode); err != nil {
				progs[n.ID].logln("could not apply the CPU/memory limit: " + err.Error())
			}
			cfg := base
			cfg.Role = "agent"
			if i == 0 {
				cfg.Role = "server"
			}
			cfg.Container = cname
			cfg.Hostname = hosts[n.ID]
			cfg.FQDN = fqdnOf(hosts[n.ID], domain)
			cfg.Image = k3dNodeImage(ctx, a, cid)
			cfgJSON, _ := json.Marshal(cfg)
			a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: cid, State: DeployProvisioning, Config: cfgJSON})
			progs[n.ID].phase("Node up", 40)
			nodeCIDs = append(nodeCIDs, cid)
		}

		// ---- per-node disk rate limits ----
		// These cannot take the ContainerUpdate route above: the update endpoint accepts
		// BlkioDeviceRead/WriteBps and silently drops them, and k3d has no flag to pass them
		// through at create time. They are written straight into each node's cgroup instead —
		// see ApplyDiskLimits. The k3s image is reused for the helper, so nothing is pulled.
		if diskReadBPS > 0 || diskWriteBPS > 0 {
			pr.phase("Applying disk limits", 42)
			out, err := a.docker.ApplyDiskLimits(ctx, k3sImage, nodeCIDs, frame.K3DDevicePath, diskReadBPS, diskWriteBPS)
			if err != nil {
				// Not fatal — the cluster is up and usable, just not throttled. Said loudly
				// rather than leaving the design's limit looking as though it applied.
				pr.logln("per-node disk limit NOT applied: " + err.Error())
			} else {
				for _, line := range strings.Split(out, "\n") {
					if line = strings.TrimSpace(line); line != "" {
						pr.logln("io.max " + line)
					}
				}
			}
		}

		// The k3s nodes are on the stack network, so they get DNS names like every other node.
		a.reconcileStackDNS(ctx, st.ID)

		// ---- pods must resolve the stack's own names (pmm-01.example.net, seaweedfs-01…) ----
		pr.phase("Wiring cluster DNS to the Intranet", 45)
		if err := a.kubectlApply(ctx, serverID, "", corednsCustomConfigMap(domain, intranetIP)); err != nil {
			pr.logln("CoreDNS forward to the Intranet skipped: " + err.Error())
		} else if err := a.restartCoreDNS(ctx, serverID); err != nil {
			// Not fatal: in-cluster names still resolve, and a pod that needs a stack name may
			// still get one once kubelet happens to resync the volume. Said out loud because the
			// symptom lands far away — a database pod failing to reach the OpenBao node.
			pr.logln("CoreDNS restart failed, so *." + domain + " may not resolve from pods: " + err.Error())
		} else {
			pr.logln("CoreDNS forwards *." + domain + " to the Intranet DNS (" + intranetIP + ")")
		}

		// ---- MetalLB, so LoadBalancer services get an address on the stack network ----
		pr.phase("Installing MetalLB", 55)
		pool, perr := a.metalLBPool(ctx, st, doc, frame.ID)
		if perr != nil {
			pr.logln("MetalLB address pool skipped: " + perr.Error())
		} else if err := a.installMetalLB(ctx, serverID, pool, pr.logln); err != nil {
			pr.logln("MetalLB install failed (LoadBalancer services will stay pending): " + err.Error())
		} else {
			base.MetalLBRange = pool
			pr.logln("MetalLB pool " + pool + " — this cluster's own block of " +
				strconv.Itoa(k3dPoolSize) + " from the stack subnet")
		}

		// ---- cert-manager, if the canvas asked for it ----
		// Before the operator, and it waits: an operator that reconciles first finds no
		// cert-manager and self-signs the cluster's certificates, which installing it a minute
		// later does not undo. See k3dcertmanager.go.
		if frame.K3DCertManager {
			pr.phase("Installing cert-manager", 58)
			ver, err := a.installCertManager(ctx, serverID, frame.K3DCertManagerVer, pr.logln)
			if err != nil {
				// Not fatal — the cluster is up, and an operator with no cert-manager issues
				// its own certificates rather than failing. Said loudly, and left out of the
				// config, so the panel shows what is really there.
				pr.logln("cert-manager NOT installed: " + err.Error())
				pr.logln("the operator will generate self-signed certificates instead")
			} else {
				base.CertManager = ver
			}
		}

		// ---- Ceph CSI, before the operator asks for its first volume ----
		if k3dOnCeph(frame) {
			pr.phase("Waiting for the Ceph node", 59)
			ccfg, key, err := a.waitCephReady(ctx, st.ID, frame.CephNodeID, deployTimeout())
			if err != nil {
				failAll("volumes on Ceph: %v", err)
				return
			}
			pr.phase("Installing Ceph CSI", 61)
			if err := a.installCephCSI(ctx, serverID, ccfg, key, pr.logln); err != nil {
				failAll("install Ceph CSI: %v", err)
				return
			}
			base.Storage, base.CephNodeID, base.CephMonitor = "ceph", frame.CephNodeID, ccfg.Monitor
		}

		// ---- the operator ----
		switch operator {
		case "pxc":
			if err := a.installPXCOperator(ctx, st, frame, doc, serverID, &base, pr); err != nil {
				failAll("install the PXC operator: %v", err)
				return
			}
		case "psmdb":
			if err := a.installPSMDBOperator(ctx, st, frame, doc, serverID, &base, pr); err != nil {
				failAll("install the MongoDB operator: %v", err)
				return
			}
		case "ps":
			if err := a.installPSOperator(ctx, st, frame, doc, serverID, &base, pr); err != nil {
				failAll("install the MySQL (Percona Server) operator: %v", err)
				return
			}
		case "pg":
			if err := a.installPGOperator(ctx, st, frame, doc, serverID, &base, pr); err != nil {
				failAll("install the PostgreSQL operator: %v", err)
				return
			}
		case "cnpg":
			// Helm-installed rather than bundle.yaml-installed — see cnpg.go.
			if err := a.installCNPGOperator(ctx, st, frame, doc, serverID, &base, pr); err != nil {
				failAll("install the CloudNativePG operator: %v", err)
				return
			}
		case "pgo":
			// Also Helm-installed, from an OCI chart in Crunchy's registry — see k3dpgo.go.
			if err := a.installPGOOperator(ctx, st, frame, serverID, &base, pr); err != nil {
				failAll("install the Crunchy Postgres operator: %v", err)
				return
			}
		case "everest":
			// A platform rather than one operator: it installs the chosen Percona operators
			// itself, through OLM, and creates no database — see k3deverest.go.
			if err := a.installEverest(ctx, frame, serverID, &base, pr); err != nil {
				failAll("install OpenEverest: %v", err)
				return
			}
		}

		// ---- done: record the final config on every member ----
		// Grafana's admin password is the one credential this frame hands out, so it goes to
		// every member's Deployment alongside the config — the panel is opened on whichever
		// node the user clicked, not necessarily the server.
		var secJSON json.RawMessage
		var sec k3dSecrets
		if base.GrafanaURL != "" {
			sec.GrafanaPassword = grafanaAdminPassword()
		}
		if base.EverestUser != "" {
			sec.EverestPassword = everestAdminPassword()
		}
		if sec != (k3dSecrets{}) {
			secJSON, _ = json.Marshal(sec)
		}
		for i, n := range members {
			dep, _ := a.store.GetDeployment(st.ID, n.ID)
			cfg := base
			cfg.Role = "agent"
			if i == 0 {
				cfg.Role = "server"
			}
			cfg.Hostname = hosts[n.ID]
			cfg.FQDN = fqdnOf(hosts[n.ID], domain)
			cfg.Image = k3dNodeImage(ctx, a, dep.ContainerID)
			cfgJSON, _ := json.Marshal(cfg)
			progs[n.ID].p.Message = "provisioned"
			// Before the state: a member is never seen running and finished while its operator
			// has yet to build the database (k3dWaitClusterReady takes the marker over).
			if k3dCRStateOperator[base.Operator] {
				progs[n.ID].p.Configuring, progs[n.ID].p.ConfigPhase = true, k3dBuildPhase(base.Operator)
			}
			progs[n.ID].phase("Running", 100)
			a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: dep.ContainerID, State: DeployRunning, Config: cfgJSON, Secrets: secJSON})
		}
		a.reconcileStackDNS(ctx, st.ID)
		// The members now report running, and for a frame with an operator on it that is true
		// and incomplete: cr.yaml has been applied, and the operator has yet to create a single
		// database pod. Keep the cards spinning until the cluster it manages says it is ready.
		a.k3dWaitClusterReady(ctx, st, frame, members, base, serverID)
		// Host names for clients that verify them: the Services exist once the cluster is ready.
		a.k3dPublishTLSHosts(ctx, st, doc, frame, serverID, base, func(msg string) {
			if len(members) > 0 {
				a.replLogln(st.ID, members[0].ID, msg)
			}
		})
		// ClusterSync needs the target cluster ready before its custom resource is created.
		a.k3dStartClusterSync(ctx, st, frame, doc, serverID, base, func(msg string) {
			if len(members) > 0 {
				a.replLogln(st.ID, members[0].ID, msg)
			}
		})
		log.Printf("stack %d k3d %s: provisioned (%d node(s), operator %q)", st.ID, frame.Label, nodes, operator)
	}()
}

// destroyK3DClusters deletes every k3d cluster a stack owns. Called from teardownStack *before* it
// sweeps `dbcanvas-<id>-*` containers: k3d's containers (and volumes, and its serverlb) carry
// k3d's own names, so nothing else in the teardown would ever touch them.
func (a *App) destroyK3DClusters(ctx context.Context, stackID int64) {
	// Any debug session on this stack refers to source and a listener that are about to stop
	// existing; end it (which resumes the operator and clears its breakpoints) first.
	a.k3dDebugForget(stackID)
	st, err := a.store.GetStack(stackID)
	if err != nil {
		return
	}
	var doc designDoc
	if json.Unmarshal(st.Design, &doc) != nil {
		return
	}
	// The frames' current names, and every cluster k3d holds under this stack's suffix: a frame
	// that was renamed (or removed) since it deployed left a cluster under its OLD name, which
	// the design no longer mentions and which would otherwise outlive the stack.
	clusters := map[string]bool{}
	for _, f := range doc.Frames {
		if f.Type == "k3d" {
			clusters[k3dClusterName(stackID, f)] = true
		}
	}
	for _, c := range a.k3dStackClusters(ctx, stackID) {
		clusters[c] = true
	}
	for cluster := range clusters {
		if _, err := a.runK3D(ctx, nil, "cluster", "delete", cluster); err != nil {
			log.Printf("stack %d: k3d cluster delete %s: %v", stackID, cluster, err)
			continue
		}
		log.Printf("stack %d: k3d cluster %s deleted", stackID, cluster)
	}
}

// k3dStackClusters lists the k3d clusters that belong to a stack, by the "-s<id>" suffix
// k3dClusterName gives every one of them. Empty when k3d cannot be asked.
func (a *App) k3dStackClusters(ctx context.Context, stackID int64) []string {
	out, err := a.runK3D(ctx, nil, "cluster", "list", "-o", "json")
	if err != nil {
		return nil
	}
	var list []struct {
		Name string `json:"name"`
	}
	if json.Unmarshal([]byte(out), &list) != nil {
		return nil
	}
	names := make([]string, 0, len(list))
	for _, c := range list {
		names = append(names, c.Name)
	}
	return k3dClustersOfStack(names, stackID)
}

// k3dClustersOfStack keeps the names ending in this stack's suffix. "-s1" must not match
// "k3d-00-s15", which it does not: the suffix is compared whole — and nor does it match another
// installation's "k3d-00-s1-jane", whose suffix is not this installation's. The legacy
// installation's untagged clusters count too, so a redeploy or teardown still removes them.
func k3dClustersOfStack(names []string, stackID int64) []string {
	suffix, legacy := k3dStackSuffix(stackID), k3dLegacyStackSuffix(stackID)
	var out []string
	for _, n := range names {
		if strings.HasSuffix(n, suffix) || (k3dLegacyNames() && strings.HasSuffix(n, legacy)) {
			out = append(out, n)
		}
	}
	return out
}

// k3dStaleClusters is this stack's clusters that no K3D frame in the design is named for any
// more — what a frame rename leaves behind. Its load balancer keeps holding host ports (the
// API, the Everest UI) until it is deleted.
func k3dStaleClusters(existing []string, stackID int64, doc designDoc) []string {
	current := map[string]bool{}
	for _, f := range doc.Frames {
		if f.Type == "k3d" {
			current[k3dClusterName(stackID, f)] = true
		}
	}
	var out []string
	for _, c := range k3dClustersOfStack(existing, stackID) {
		if !current[c] {
			out = append(out, c)
		}
	}
	return out
}

// k3dNodeImage reports the k3s image a node container runs (for the properties panel).
func k3dNodeImage(ctx context.Context, a *App, containerID string) string {
	if containerID == "" {
		return ""
	}
	out, err := a.engCtx(ctx).Exec(ctx, containerID, []string{"sh", "-c", "echo $K3S_IMAGE"}, nil)
	if err == nil && strings.TrimSpace(out.Stdout) != "" {
		return strings.TrimSpace(out.Stdout)
	}
	return "rancher/k3s"
}

// ---------------------------------------------------------------- kubectl

// k8sKubeconfig is the KUBECONFIG kubectl runs with on a cluster's server node: k3s's admin
// kubeconfig on a K3D server, kubeadm's on a Kubeadm control plane. kubectl skips a file in the list
// that does not exist, so one value serves both, and on a k3s node it reads exactly what
// k3dKubeconfig alone did.
const k8sKubeconfig = k3dKubeconfig + ":" + kubeadmAdminConf

// kubectl runs kubectl inside a cluster's server node — a k3s server (the k3s image ships it) or a
// Kubeadm control plane — against the cluster's own admin kubeconfig. Nothing outside the cluster
// needs a Kubernetes client.
//
// Its error is what callers show and log, so it holds the command and kubectl's reason and nothing
// that was read or sent (k3dkubectl.go). The string beside a failure is that reason again, or the
// whole output for the few commands that say something of their own before they fail.
func (a *App) kubectl(ctx context.Context, serverID string, args ...string) (string, error) {
	res, err := a.engCtx(ctx).Exec(ctx, serverID, append([]string{"kubectl"}, args...), []string{"KUBECONFIG=" + k8sKubeconfig})
	if err != nil {
		return "", err
	}
	if res.Code != 0 {
		line, hidden := kubectlLine(args)
		why := kubectlReason(kubectlVerb(args), res, hidden...)
		out := why
		if kubectlTellsMore[kubectlVerb(args)] {
			out = res.Stdout + res.Stderr
		}
		return out, fmt.Errorf("kubectl %s: %s", line, why)
	}
	return res.Stdout, nil
}

// kubectlApply pipes a manifest to `kubectl apply -f -` (no temp files on the node). ns targets a
// namespace; pass "" for manifests that carry their own (MetalLB, the CoreDNS ConfigMap). The
// custom resource MUST be applied into the operator's namespace — applied without one it lands in
// `default`, where nothing watches it and the cluster is silently never created.
// kubectlApplyServerSide is kubectlApply using server-side apply, for manifests too large for
// the client-side kind. Client-side apply stores the whole manifest in the object's
// last-applied-configuration annotation, and annotations are capped at 256KiB in total;
// server-side apply records ownership in managedFields instead and has no such ceiling.
// --force-conflicts takes ownership of fields a previous client-side apply already claimed,
// which is what makes it idempotent across a redeploy.
func (a *App) kubectlApplyServerSide(ctx context.Context, serverID, ns string, manifest []byte) error {
	args := []string{"kubectl", "apply", "--server-side", "--force-conflicts", "-f", "-"}
	if ns != "" {
		args = append(args, "-n", ns)
	}
	res, err := a.engCtx(ctx).ExecInput(ctx, serverID, "", args,
		[]string{"KUBECONFIG=" + k3dKubeconfig}, manifest)
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return fmt.Errorf("kubectl apply --server-side: %s", kubectlReason("apply", res))
	}
	return nil
}

func (a *App) kubectlApply(ctx context.Context, serverID, ns string, manifest []byte) error {
	args := []string{"kubectl", "apply", "-f", "-"}
	if ns != "" {
		args = append(args, "-n", ns)
	}
	res, err := a.engCtx(ctx).ExecInput(ctx, serverID, "", args,
		[]string{"KUBECONFIG=" + k8sKubeconfig}, manifest)
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return fmt.Errorf("kubectl apply: %s", kubectlReason("apply", res))
	}
	return nil
}

// ---------------------------------------------------------------- CoreDNS + MetalLB

// restartCoreDNS rolls the CoreDNS deployment and waits for it, which is what actually makes a
// freshly-applied coredns-custom ConfigMap take effect.
//
// Applying the ConfigMap alone is NOT enough, despite reading like it should be. k3s' Corefile
// ends with a top-level `import /etc/coredns/custom/*.server`, and CoreDNS expands that glob when
// it parses the Corefile — at startup. The `reload` plugin then watches the Corefile's own
// content, which never changes. So on a cluster where the glob matched nothing at boot (every new
// one: the ConfigMap is created afterwards), the new file appears in the mounted volume and is
// never read. CoreDNS keeps logging `No files matching import glob pattern` and every name in the
// stack's domain stays NXDOMAIN.
//
// Observed on a live deploy: coredns-custom present and correct, the Intranet answering
// bao-01.example.net perfectly, and a pod getting NXDOMAIN ten minutes later. Restarting CoreDNS
// fixed it immediately. The symptom surfaces far from the cause — a database pod that cannot
// reach the OpenBao node fails with a storage-engine error, not a DNS one:
//
//	F STORAGE  Data-at-Rest Encryption Error  {"error":{"what":"Can't create encryption key
//	           database","reason":"Bad HTTP response from API server: Couldn't resolve host name"}}
//
// so the deploy is made deterministic here rather than left to chance.
func (a *App) restartCoreDNS(ctx context.Context, serverID string) error {
	if _, err := a.kubectl(ctx, serverID, "-n", "kube-system", "rollout", "restart", "deployment/coredns"); err != nil {
		return err
	}
	// Waited for, not fired and forgotten: everything after this point — MetalLB, the operator,
	// the cluster — resolves names through it.
	_, err := a.kubectl(ctx, serverID, "-n", "kube-system", "rollout", "status", "deployment/coredns", "--timeout=120s")
	return err
}

// corednsCustomConfigMap forwards the stack's domain to the Intranet DNS. k3s's CoreDNS imports
// /etc/coredns/custom/*.server — but only re-reads that glob at startup, so applying this
// ConfigMap must be followed by restartCoreDNS. The shipped Corefile is untouched.
func corednsCustomConfigMap(domain, intranetIP string) []byte {
	return []byte(fmt.Sprintf(`apiVersion: v1
kind: ConfigMap
metadata:
  name: coredns-custom
  namespace: kube-system
data:
  %s.server: |
    %s:53 {
      errors
      cache 30
      forward . %s
    }
`, domain, domain, intranetIP))
}

// k3dPoolSize is how many LoadBalancer addresses one K3D cluster gets.
//
// Every K3D cluster in a stack runs on the *same* Docker network — that is what lets a
// cluster reach the Intranet and the PMM/SeaweedFS nodes — so their MetalLB pools have to
// be disjoint. MetalLB here is L2: it answers ARP for the addresses it owns, and two
// speakers on one network answering for the same address is a coin toss that changes on
// every re-ARP. Before this, every cluster in a stack was handed the identical top-50
// range, so a second cluster was a collision waiting for its first LoadBalancer service.
//
// Eight is enough for what a frame exposes: a Percona cluster's per-pod services plus its
// proxy tier, or a PostgreSQL cluster's primary plus pgBouncer plus Grafana. A frame that
// exposes every tier of a sharded MongoDB cluster can run a pool dry, and MetalLB then
// leaves the extra services Pending — which is visible, unlike two clusters quietly
// claiming one address.
const k3dPoolSize = 8

// metalLBPool carves this cluster's LoadBalancer range out of the stack's Docker subnet.
// Docker's IPAM hands out addresses from the bottom, so the pools are taken from the top,
// one k3dPoolSize block per cluster, working downwards.
//
// Blocks are claimed rather than computed from the frame's position: a cluster that is
// already deployed has its range recorded on its members, and this skips any block that
// overlaps one. That keeps a running cluster's addresses stable no matter what else is
// added, removed or redeployed around it — including the wide 50-address ranges handed out
// before there were blocks at all, which is why the check is overlap and not equality.
func (a *App) metalLBPool(ctx context.Context, st Stack, doc designDoc, frameID string) (string, error) {
	cidr, err := a.engCtx(ctx).NetworkSubnet(ctx, networkName(st.ID))
	if err != nil || cidr == "" {
		return "", fmt.Errorf("could not read the stack subnet: %v", err)
	}
	taken, mine := a.k3dPoolClaims(st.ID, doc, frameID)
	return pickMetalLBBlock(cidr, taken, mine, k3dFrameIndex(doc, frameID))
}

// k3dFrameIndex is a frame's position among the stack's K3D frames, by sorted id.
//
// It is what keeps two clusters deploying *at the same time* apart. Frames provision
// concurrently, so when both reach MetalLB neither has recorded a range yet and the
// recorded claims below cannot separate them — a position each frame can compute for
// itself, without looking at what anyone else has written, can. Sorting by id rather than
// by canvas order or label makes it stable across edits to either.
func k3dFrameIndex(doc designDoc, frameID string) int {
	ids := []string{}
	for _, f := range doc.Frames {
		if f.Type == "k3d" {
			ids = append(ids, f.ID)
		}
	}
	sort.Strings(ids)
	for i, id := range ids {
		if id == frameID {
			return i
		}
	}
	return 0
}

// pickMetalLBBlock is metalLBPool without the Docker and database reads: given the stack
// subnet, the ranges other clusters hold, this cluster's own previous range and its
// position among the stack's K3D frames, it returns the range to advertise.
func pickMetalLBBlock(cidr string, taken [][2]uint32, mine string, index int) (string, error) {
	_, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", err
	}
	ip4 := ipnet.IP.To4()
	if ip4 == nil {
		return "", fmt.Errorf("stack subnet %s is not IPv4", cidr)
	}
	// Broadcast = network | ^mask.
	bcast := make(net.IP, 4)
	for i := 0; i < 4; i++ {
		bcast[i] = ip4[i] | ^ipnet.Mask[i]
	}
	// A redeploy keeps the range it already had, so addresses that were written down — or
	// that a kubeconfig, a bookmark or another node's config points at — do not move.
	// This also carries a cluster deployed before blocks existed, whose recorded range is
	// the old 50-address one: it is wider than it needs to be, but it is where that
	// cluster's services already live.
	if lo, hi, ok := parseRange(mine); ok && !overlapsAny(lo, hi, taken) {
		return mine, nil
	}
	top := ipToU32(bcast) - 2 // leave the broadcast and one address free
	floor := ipToU32(ip4) + 1 // and the network address itself
	// A stack network DBCanvas sized itself (a /24, subnets.go) gives containers the lower
	// half; the blocks stay in the upper one.
	if ones, _ := ipnet.Mask.Size(); ones == stackPrefix {
		floor = ipToU32(ip4) + uint32(1)<<(32-ones-1)
	}
	// block n counts down from the top of the subnet: 0 is the highest.
	block := func(n int) (uint32, uint32, bool) {
		if n < 0 || uint32(n)*k3dPoolSize > top-floor {
			return 0, 0, false
		}
		last := top - uint32(n)*k3dPoolSize
		if last < floor+k3dPoolSize {
			return 0, 0, false
		}
		return last - (k3dPoolSize - 1), last, true
	}
	pool := func(first, last uint32) string {
		return fmt.Sprintf("%s-%s", u32ToIP(first), u32ToIP(last))
	}
	// The frame's own position first. Two clusters deploying together each land on their
	// own block without either having to see the other's claim.
	if first, last, ok := block(index); ok && !overlapsAny(first, last, taken) {
		return pool(first, last), nil
	}
	// Otherwise the highest block nobody holds — a cluster added to a stack later, or one
	// whose position now maps onto a range somebody else already has.
	for n := 0; ; n++ {
		first, last, ok := block(n)
		if !ok {
			break
		}
		if !overlapsAny(first, last, taken) {
			return pool(first, last), nil
		}
	}
	return "", fmt.Errorf("no free LoadBalancer block left in %s — every %d-address block is claimed by another cluster in this stack", cidr, k3dPoolSize)
}

// k3dPoolClaims returns the address ranges other K3D clusters in this stack have already
// been given, and this frame's own range if it has one from an earlier deploy.
func (a *App) k3dPoolClaims(stackID int64, doc designDoc, frameID string) (taken [][2]uint32, mine string) {
	frameOf := map[string]string{}
	for _, n := range doc.Nodes {
		if n.Type == "k3d" {
			frameOf[n.ID] = n.FrameID
		}
	}
	deps, err := a.store.ListDeployments(stackID)
	if err != nil {
		return nil, ""
	}
	for _, d := range deps {
		fid, ok := frameOf[d.NodeID]
		if !ok || len(d.Config) == 0 {
			continue
		}
		var cfg k3dConfig
		if json.Unmarshal(d.Config, &cfg) != nil || cfg.MetalLBRange == "" {
			continue
		}
		if fid == frameID {
			mine = cfg.MetalLBRange
			continue
		}
		if lo, hi, ok := parseRange(cfg.MetalLBRange); ok {
			taken = append(taken, [2]uint32{lo, hi})
		}
	}
	return taken, mine
}

// parseRange reads a "first-last" MetalLB pool back into a pair of addresses.
func parseRange(pool string) (uint32, uint32, bool) {
	first, last, ok := strings.Cut(pool, "-")
	if !ok {
		return 0, 0, false
	}
	a, b := net.ParseIP(strings.TrimSpace(first)), net.ParseIP(strings.TrimSpace(last))
	if a.To4() == nil || b.To4() == nil {
		return 0, 0, false
	}
	return ipToU32(a), ipToU32(b), true
}

func overlapsAny(first, last uint32, taken [][2]uint32) bool {
	for _, t := range taken {
		if first <= t[1] && t[0] <= last {
			return true
		}
	}
	return false
}

func ipToU32(ip net.IP) uint32 {
	b := ip.To4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}
func u32ToIP(v uint32) net.IP {
	return net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

// installMetalLB applies the pinned MetalLB manifest, waits for its controller, then advertises an
// address pool from the stack subnet (L2 mode). servicelb was disabled at cluster creation, so
// MetalLB owns LoadBalancer services outright.
func (a *App) installMetalLB(ctx context.Context, serverID, pool string, logln func(string)) error {
	manifest, err := httpGetBytes(ctx, metalLBManifest)
	if err != nil {
		return fmt.Errorf("fetch the MetalLB manifest: %w", err)
	}
	if err := a.kubectlApply(ctx, serverID, "", manifest); err != nil {
		return err
	}
	if _, err := a.kubectl(ctx, serverID, "-n", "metallb-system", "wait", "--for=condition=Available",
		"deployment/controller", "--timeout=180s"); err != nil {
		return fmt.Errorf("MetalLB controller did not become ready: %w", err)
	}
	// The webhook needs a moment after Available before it accepts the CRs.
	poolYAML := []byte(fmt.Sprintf(`apiVersion: metallb.io/v1beta1
kind: IPAddressPool
metadata:
  name: dbcanvas
  namespace: metallb-system
spec:
  addresses:
    - %s
---
apiVersion: metallb.io/v1beta1
kind: L2Advertisement
metadata:
  name: dbcanvas
  namespace: metallb-system
spec:
  ipAddressPools:
    - dbcanvas
`, pool))
	var lastErr error
	for i := 0; i < 10; i++ {
		if lastErr = a.kubectlApply(ctx, serverID, "", poolYAML); lastErr == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return lastErr
}

// httpGetBytes fetches a URL (the MetalLB manifest, the operator source). The app does the
// fetching because the k3s image has neither curl nor git.
func httpGetBytes(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 3 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}

// ---------------------------------------------------------------- the PXC operator

// k3dCRName is the database cluster's name inside Kubernetes — and the stem of every resource the
// operator derives from it (<name>-pxc / <name>-rs0, <name>-secrets, …). It is the frame's label, NOT the k3d
// cluster name: that one is suffixed with the stack id because k3d names are global to the Docker
// daemon, but a custom resource lives inside its own Kubernetes cluster and never collides, so the
// suffix would only show up in every resource name for no reason.
func k3dCRName(frame designFrame) string {
	name := "cluster1"
	if l := sanitizeName(frame.Label); l != "" {
		name = l
	}
	if len(name) > 22 { // the operator appends suffixes to build resource names
		name = name[:22]
	}
	return strings.Trim(name, "-")
}

// k3dFetchOperator downloads an operator's source tarball for the selected version and unpacks it
// into /root on the first node — the k3s image has neither git nor curl, so the app does the
// fetching. Returns the tarball, which is also where cr.yaml and secrets.yaml are read from
// (readContainerFile needs bash; k3s is busybox).
func (a *App) k3dFetchOperator(ctx context.Context, serverID, repo string, cfg *k3dConfig, pr opdProg) ([]byte, error) {
	pr.phase("Fetching the operator source", 65)
	url := fmt.Sprintf(operatorTarballFmt, repo, cfg.OperatorVer)
	tgz, from := a.k3dOperatorFromRepository(ctx, cfg), ""
	if tgz != nil {
		from = " (from the Repository at " + cfg.Repository + ")"
	} else {
		var err error
		if tgz, err = httpGetBytes(ctx, url); err != nil {
			return nil, fmt.Errorf("download %s: %w", url, err)
		}
	}
	tarball, err := gunzip(tgz)
	if err != nil {
		return nil, fmt.Errorf("unpack the operator source: %w", err)
	}
	if _, err := a.engCtx(ctx).Exec(ctx, serverID, []string{"mkdir", "-p", k3dOperatorDir}, nil); err != nil {
		return nil, err
	}
	if err := a.engCtx(ctx).PutArchive(ctx, serverID, k3dOperatorDir, tarball); err != nil {
		return nil, fmt.Errorf("copy the operator source to %s: %w", k3dOperatorDir, err)
	}
	pr.logln("operator source in " + cfg.OperatorSrc + " (on the first node)" + from)
	return tarball, nil
}

// k3dOperatorFromRepository reads the operator's source tarball from the frame's Repository node,
// or returns nil when there is none or it does not carry this release — the caller then goes to
// GitHub. It is the same file GitHub serves (the Repository fetched it from there).
func (a *App) k3dOperatorFromRepository(ctx context.Context, cfg *k3dConfig) []byte {
	if cfg.repoNode == "" {
		return nil
	}
	rcfg, rdep, ok := a.repositoryFor(cfg.repoStack, cfg.repoNode)
	if !ok || !rcfg.carriesOperator(cfg.Operator, cfg.OperatorVer) {
		return nil
	}
	rc, err := a.docker.GetArchiveStream(ctx, rdep.ContainerID, fmt.Sprintf("%s/operators/%s/%s/source.tar.gz", repoWWW, cfg.Operator, cfg.OperatorVer))
	if err != nil {
		return nil
	}
	defer rc.Close()
	tarball, err := io.ReadAll(io.LimitReader(rc, 256<<20))
	if err != nil {
		return nil
	}
	tgz, err := tarFile(tarball, "source.tar.gz")
	if err != nil || len(tgz) == 0 {
		return nil
	}
	return tgz
}

// k3dApplyBundle creates the namespace and applies deploy/bundle.yaml (CRDs, RBAC and the operator
// itself), then waits for the operator Deployment. Nothing may be applied before it: the custom
// resource's CRD arrives with the bundle.
func (a *App) k3dApplyBundle(ctx context.Context, serverID, deployment string, cfg *k3dConfig, pr *pxcProg) error {
	pr.phase("Installing the operator", 75)
	ns := cfg.Namespace
	if _, err := a.kubectl(ctx, serverID, "create", "namespace", ns); err != nil && !strings.Contains(err.Error(), "already exists") {
		return err
	}
	if _, err := a.kubectl(ctx, serverID, "apply", "--server-side", "-n", ns, "-f", cfg.OperatorSrc+"/deploy/bundle.yaml"); err != nil {
		return err
	}
	if _, err := a.kubectl(ctx, serverID, "-n", ns, "wait", "--for=condition=Available",
		"deployment/"+deployment, "--timeout=300s"); err != nil {
		return fmt.Errorf("the operator did not become ready: %w", err)
	}
	return nil
}

// k3dPMMToken mints a PMM service token and patches it into the cluster's secret under tokenKey
// (PXC: `pmmservertoken`; PSMDB: `PMM_SERVER_TOKEN`). It returns the value for the CR's
// `pmm.serverHost` — "" when PMM is not usable, which leaves PMM disabled in the CR rather than
// starting sidecars that can only fail.
//
// This must run BEFORE cr.yaml: the operator reads the secret while creating the pods.
//
// The returned host carries the **port**. Both operators hand serverHost to the sidecars verbatim as
// PMM_AGENT_SERVER_ADDRESS, whose default port is 443 — but a DBCanvas PMM node serves HTTPS on
// 8443, so a bare hostname leaves every pmm-client retrying "connection refused".
func (a *App) k3dPMMToken(ctx context.Context, st Stack, frame designFrame, doc designDoc, serverID, secret, tokenKey string, cfg *k3dConfig, pr *pxcProg) string {
	if cfg.MonitoredBy == "" {
		return ""
	}
	_, pmmUser, pmmPass, ok := a.pmmServerFor(st, doc, frame.PMMNodeID)
	pmmID := a.containerOf(st.ID, frame.PMMNodeID)
	if !ok || pmmID == "" {
		pr.logln("PMM monitoring skipped: the PMM node is not running")
		return ""
	}
	ttl := certTTL(frame.K3DPMMTokenTTLValue, frame.K3DPMMTokenTTLUnit)
	token, err := a.pmmServiceToken(ctx, pmmID, pmmUser, pmmPass, "dbcanvas-"+cfg.ClusterName, ttl)
	if err != nil {
		pr.logln("PMM monitoring skipped: could not create a service token: " + err.Error())
		return ""
	}
	patch := fmt.Sprintf(`{"stringData":{%q:%q}}`, tokenKey, token)
	if _, err := a.kubectl(ctx, serverID, "-n", cfg.Namespace, "patch", "secret", secret, "--type=merge", "-p", patch); err != nil {
		pr.logln("PMM monitoring skipped: could not patch the service token into " + secret + ": " + err.Error())
		return ""
	}
	cfg.PMMToken = "expires " + time.Now().Add(ttl).UTC().Format(time.RFC3339)
	host := cfg.MonitoredBy + ":8443"
	pr.logln("PMM serverHost " + host + "; service token patched into " + secret + " as " + tokenKey +
		" (" + cfg.PMMToken + ")")
	return host
}

// k3dBackupSecret creates the S3 credentials secret the operators expect for a backup storage
// (both read AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY out of it), pointed at the stack's SeaweedFS
// node. Returns nil when there is no SeaweedFS node, or it is not usable — backups are then simply
// left as cr.yaml ships them.
func (a *App) k3dBackupSecret(ctx context.Context, st Stack, frame designFrame, serverID string, cfg *k3dConfig, pr *pxcProg) *crS3 {
	if frame.SeaweedFSNodeID == "" {
		return nil
	}
	sw, sec, err := a.waitSeaweedBucket(ctx, st.ID, frame.SeaweedFSNodeID, frame.SeaweedFSBucket, deployTimeout())
	if err != nil {
		pr.logln("backups skipped: " + err.Error())
		return nil
	}
	name := cfg.ClusterName + "-backup-s3"
	if _, err := a.kubectl(ctx, serverID, "-n", cfg.Namespace, "create", "secret", "generic", name,
		"--from-literal=AWS_ACCESS_KEY_ID="+seaweedAccessKeyOf(sw, sec),
		"--from-literal=AWS_SECRET_ACCESS_KEY="+sec.SecretKey); err != nil &&
		!strings.Contains(err.Error(), "already exists") {
		pr.logln("backup secret skipped: " + err.Error())
		return nil
	}
	pr.logln("backups → " + sw.InternalEndpoint + " (bucket " + sw.Bucket + ")")
	cfg.BackupRepo = "SeaweedFS S3 (" + sw.Bucket + ")"
	cfg.BackupBucket, cfg.BackupEndpoint, cfg.BackupRegion = sw.Bucket, sw.InternalEndpoint, sw.Region
	cfg.BackupSecret, cfg.BackupStorage = name, crStorageName
	return &crS3{
		Bucket:      sw.Bucket,
		Region:      sw.Region,
		EndpointURL: sw.InternalEndpoint,
		Secret:      name,
	}
}

// k3dWaitClusterReady holds a frame's members in the "configuring" state until the operator's
// custom resource reports ready — the window between `kubectl apply -f cr.yaml` returning and
// there being a database to connect to, which is minutes long and was indistinguishable from
// finished on the canvas.
//
// It reports readiness by clearing the marker and by nothing else: the node is already Running
// (the operator being installed is what that state means, and several things — the replication
// phase, the Stock Market Sim resolver — rendezvous on it), and a cluster that never becomes
// ready is not a failed *node*. What it leaves behind is a card that stops spinning, a log line,
// the operator's own state in the panel, and a warning on the server node, which the next deploy
// checks again (finishSetup).
//
// Chart-installed operators are skipped: CloudNativePG and Crunchy PGO have no `.status.state`
// under a short name matching their operator key, and installPGOOperator already waited for its
// cluster before recording anything.
func (a *App) k3dWaitClusterReady(ctx context.Context, st Stack, frame designFrame, members []designNode, cfg k3dConfig, serverID string) {
	if !k3dCRStateOperator[cfg.Operator] {
		return
	}
	phase := k3dBuildPhase(cfg.Operator)
	notReady := func(state string) {
		if len(members) > 0 && ctx.Err() == nil {
			a.editProgress(st.ID, members[0].ID, func(p *provProgress) {
				p.setWarning(provWarning{Kind: warnOperator, Text: cfg.ClusterName + " is not ready: the operator reports " + orDefault(state, "no state yet"), Fix: fixOperatorAgain})
			})
		}
	}
	for _, n := range members {
		a.editProgress(st.ID, n.ID, func(p *provProgress) { p.dropWarning(warnOperator) })
		a.setConfiguring(st.ID, n.ID, phase)
	}
	defer func() {
		for _, n := range members {
			a.clearConfiguringIf(st.ID, n.ID, phase)
		}
	}()

	say := func(msg string) {
		if len(members) > 0 {
			a.replLogln(st.ID, members[0].ID, msg)
		}
	}
	deadline := time.Now().Add(deployTimeout())
	last := ""
	for {
		state, ready := a.k3dCRState(ctx, serverID, cfg)
		if ready && state != "ready" {
			say(cfg.ClusterName + " is up — every replica set and every mongot reports ready — but the operator leaves it " +
				"\"initializing\": with spec.search on and the replica set exposed it cannot work out a connection host " +
				"(a known 1.23.x issue; see psmdbSearchStuckReady). The cluster and $vectorSearch work regardless")
			return
		}
		if ready {
			say(cfg.ClusterName + " reports ready — the cluster is up")
			return
		}
		if state == "error" {
			say(cfg.ClusterName + " reports state \"error\" — see the operator's log; the k3s nodes themselves are running")
			notReady(state)
			return
		}
		if state != "" && state != last {
			say(cfg.ClusterName + " is " + state)
			last = state
		}
		if time.Now().After(deadline) {
			say(cfg.ClusterName + " has not reported ready yet (last state " + orDefault(last, "unknown") + ") — DBCanvas has stopped waiting; the operator has not")
			notReady(last)
			return
		}
		if !k3dSleep(ctx, 10*time.Second) {
			return // the deploy was cancelled (a destroy) — the deferred clear still runs
		}
	}
}

// k3dBuildPhase is what a frame's members wait for while its operator builds the cluster.
func k3dBuildPhase(operator string) string {
	return k3dOperatorLabel(operator) + " is building the cluster"
}

// k3dCRStateOperator is the operators whose custom resource reports `.status.state` under a short
// name that is also their DBCanvas key, which is what makes k3dCRState a single call for all of
// them. The two Helm-installed community PostgreSQL operators are not among them.
var k3dCRStateOperator = map[string]bool{"pxc": true, "ps": true, "psmdb": true, "pg": true}

// k3dPITROptions builds the point-in-time-recovery half of the custom resource: the binlog
// collector, and the storage it uploads to. nil means "leave cr.yaml's pitr as shipped",
// which is disabled.
//
// Two things here are not simply the frame's settings read back:
//
//   - The binlogs get a storage (and a bucket) of their own whenever one was chosen, because
//     two clusters writing one binlog bucket interleave two streams and neither replays.
//     Backups do not have that problem and keep sharing.
//   - A cluster that is the REPLICA end of a replication link deploys with the collector
//     off, however the frame is set. Its data and its whole GTID history are about to be
//     replaced by a restore from the source; a collector running across that uploads binlogs
//     from two different histories into one stream, and the restore itself is documented as
//     requiring PITR off. It is turned on afterwards, once replication is actually running —
//     k3dReplEnablePITR. The frame's setting is not overridden, only deferred, and cfg.PITR
//     says which of the two it is so the panel does not have to guess.
func (a *App) k3dPITROptions(ctx context.Context, st Stack, frame designFrame, cfg *k3dConfig, s3 *crS3, pr *pxcProg) *crPITR {
	if frame.K3DOperator != "pxc" || !frame.K3DPITR {
		return nil
	}
	if s3 == nil {
		// No backup storage means no storages block was written, so there is nothing for the
		// collector to name. Validation says so at design time; this says so on the node.
		pr.logln("point-in-time recovery skipped: it uploads binary logs to S3, and this cluster has no SeaweedFS backup store")
		return nil
	}
	p := &crPITR{Enabled: true, Storage: crStorageName, Seconds: frame.K3DPITRSeconds}
	bucket := s3.Bucket
	if want := strings.TrimSpace(frame.K3DPITRBucket); want != "" {
		sw, _, err := a.waitSeaweedBucket(ctx, st.ID, frame.SeaweedFSNodeID, want, deployTimeout())
		switch {
		case err != nil:
			pr.logln("point-in-time recovery: could not resolve bucket " + want + " (" + err.Error() + ") — using the backup bucket " + s3.Bucket)
		case sw.Bucket != want:
			// pickSeaweedBucket falls back to the node's first bucket for a name it does not
			// have, which would silently put the binlogs in the backup bucket. Say so.
			pr.logln("point-in-time recovery: SeaweedFS node has no bucket " + want + " — using " + sw.Bucket)
			bucket = sw.Bucket
		default:
			bucket = sw.Bucket
		}
	}
	if bucket != s3.Bucket {
		binlog := *s3
		binlog.Bucket = bucket
		p.Storage, p.Binlog = crBinlogStorageName, &binlog
	}
	every := frame.K3DPITRSeconds
	if every <= 0 {
		every = crPITRDefaultSeconds
	}
	where := fmt.Sprintf("bucket %s, every %ds", bucket, every)
	if cfg.ReplRole == "replica" {
		p.Enabled = false
		cfg.PITR = "deferred until replication is established (" + where + ")"
		pr.logln("point-in-time recovery deferred: this cluster is a replication replica and is about to be " +
			"restored from the source — the binlog collector is enabled after the channel is running (" + where + ")")
		return p
	}
	cfg.PITR = "enabled (" + where + ")"
	pr.logln("point-in-time recovery enabled: binary logs uploaded to " + where)
	return p
}

// crPITRDefaultSeconds is cr.yaml's own `timeBetweenUploads`, used only to describe what was
// applied when the frame did not set one.
const crPITRDefaultSeconds = 60

// installPXCOperator unpacks the operator source into /root on the first node, applies the bundle
// into the chosen namespace, rewrites cr.yaml (§ crTransform) and applies it.
func (a *App) installPXCOperator(ctx context.Context, st Stack, frame designFrame, doc designDoc, serverID string, cfg *k3dConfig, pr *pxcProg) error {
	tarball, err := a.k3dFetchOperator(ctx, serverID, k3dOperatorRepos["pxc"], cfg, pr)
	if err != nil {
		return err
	}
	if err := a.k3dApplyBundle(ctx, serverID, "percona-xtradb-cluster-operator", cfg, pr); err != nil {
		return err
	}
	// The debugger goes on BEFORE cr.yaml: a breakpoint set while the deploy is still running
	// then catches the cluster's very first reconcile. Never fatal — see k3dInstallDebugger.
	if k3dDebugOn(frame) {
		a.k3dInstallDebugger(ctx, st, frame, "percona-xtradb-cluster-operator", tarball, serverID, cfg, pr)
	}
	ns := cfg.Namespace

	// ---- secrets.yaml, BEFORE cr.yaml ----
	// The cluster's users (root, monitor, replication, …) come from this secret. The operator reads
	// it while creating the cluster, so it has to exist first — applied afterwards it changes
	// nothing, and the operator will have generated its own random passwords instead.
	pr.phase("Applying secrets.yaml", 82)
	rawSecrets, err := tarFile(tarball, "deploy/secrets.yaml")
	if err != nil {
		return fmt.Errorf("read secrets.yaml from the operator source: %w", err)
	}
	newSecrets := secretsTransform(string(rawSecrets), cfg.ClusterName, k3dSecretsPasswords())
	if err := a.engCtx(ctx).CopyFile(ctx, serverID, cfg.OperatorSrc+"/deploy", "secrets.yaml", 0o600, []byte(newSecrets)); err != nil {
		pr.logln("could not write secrets.yaml back to the source tree: " + err.Error())
	}
	if err := a.kubectlApply(ctx, serverID, ns, []byte(newSecrets)); err != nil {
		return fmt.Errorf("apply secrets.yaml: %w", err)
	}
	pr.logln("secrets.yaml applied as " + cfg.ClusterName + "-secrets (the node passwords: dbcanvas passwords)")

	// ---- replication over SSL: certificates from the shared CA, BEFORE cr.yaml ----
	// Same reason as secrets.yaml: an operator that reconciles first finds no ssl Secrets and
	// makes its own, under a CA the other cluster does not trust. See k3dreplssl.go.
	// The frame's own certificate issuer goes first: replication's certificates come from it too.
	tlsIssuer, err := a.k3dProvisionIssuer(ctx, st, frame, doc, serverID, cfg, pr)
	if err != nil {
		return fmt.Errorf("certificate issuer: %w", err)
	}
	var tlsSANs []string
	if t := k3dReplTLSFor(doc, frame); t.On {
		if tlsIssuer, tlsSANs, err = a.k3dReplProvisionTLS(ctx, st, frame, doc, serverID, cfg, t, tlsIssuer, pr); err != nil {
			return fmt.Errorf("replication over SSL: %w", err)
		}
	}

	// ---- cr.yaml: rewrite before applying ----
	pr.phase("Applying cr.yaml", 88)
	// Read it out of the tarball, not off the node: the k3s image is busybox — it has no bash,
	// which readContainerFile needs.
	raw, err := tarFile(tarball, "deploy/cr.yaml")
	if err != nil {
		return fmt.Errorf("read cr.yaml from the operator source: %w", err)
	}
	opts := crOptions{
		Name:  cfg.ClusterName,
		Proxy: cfg.Proxy,
		// Each section gets its own Service type; only the chosen proxy's section is enabled, so
		// the other one's expose value is irrelevant (and left as cr.yaml ships it).
		ExposePXC: cfg.ExposePXC,
		TLSIssuer: tlsIssuer,
		TLSSANs:   tlsSANs,
	}
	// Host names for clients that verify them (k3dtlshosts.go), beside replication's.
	var hostSANs []string
	if k3dTLSHostsOn(frame) {
		hostSANs = k3dTLSHostSANs("pxc", cfg.ClusterName, envOr("DOMAIN", "example.net"), false)
		opts.TLSSANs = append(opts.TLSSANs, hostSANs...)
	}
	// The source end of a replication link declares its channel here; the replica's is patched in
	// after its seed restore, by reconcileK3DReplication. The per-pod LoadBalancer that goes with
	// it was forced in provisionK3DFrame — say so, because the frame's own setting was overridden.
	if cfg.ReplRole == "source" {
		opts.SourceChannel = cfg.ReplChannel
		pr.logln("replication source: channel " + cfg.ReplChannel +
			", database pods exposed per-pod on a LoadBalancer so the replica cluster can dial them")
	}
	if cfg.Proxy == "proxysql" {
		opts.ExposeProxySQL = cfg.ExposeProxy
	} else {
		opts.ExposeHAProxy = cfg.ExposeProxy
	}

	// Backups → the SeaweedFS node's S3 endpoint, with its credentials in a secret.
	if opts.S3 = a.k3dBackupSecret(ctx, st, frame, serverID, cfg, pr); opts.S3 != nil {
		// `forcePathStyle` (SeaweedFS does not do virtual-host bucket addressing) only exists in the
		// PXC operator's S3 schema from 1.20.0 — an older CRD rejects the WHOLE custom resource over
		// the unknown field, so the cluster is never created. The selected version's own cr.yaml is
		// the authority on what its schema accepts. Backups still work without it: xbcloud already
		// addresses path-style when it is given a custom endpoint (verified against 1.19.1).
		opts.S3.ForcePathStyle = strings.Contains(string(raw), "forcePathStyle")
		if !opts.S3.ForcePathStyle {
			pr.logln("operator " + cfg.OperatorVer + " has no forcePathStyle option (added in 1.20.0) — omitted; xbcloud addresses path-style against a custom endpoint anyway")
		}
	}
	// Point-in-time recovery rides on the same S3 credentials — after opts.S3, because the
	// binlog storage copies its endpoint, secret and forcePathStyle from it.
	opts.PITR = a.k3dPITROptions(ctx, st, frame, cfg, opts.S3, pr)
	// PMM 3's pmm-client sidecars authenticate with a service token, not a password.
	opts.PMMHost = a.k3dPMMToken(ctx, st, frame, doc, serverID, cfg.ClusterName+"-secrets", "pmmservertoken", cfg, pr)

	// Data-at-rest encryption. Fatal if it fails, unlike backups or PMM: those degrade to a
	// cluster with one feature missing, this one degrades to a cluster that reports itself
	// encrypted and is not — and InnoDB cannot be encrypted after the fact without rebuilding
	// the tablespaces.
	if k3dVaultOn(frame) {
		// Which server series this release runs decides the keyring config FORMAT, and the two
		// are not interchangeable — the wrong one crash-loops every database pod before the
		// cluster forms. Refuse rather than guess: a deploy that stops here is recoverable, a
		// cluster that never starts is a support case.
		major := crPXCImageMajor(string(raw))
		if major == "" {
			return fmt.Errorf("data-at-rest encryption: cannot tell which Percona XtraDB Cluster series "+
				"operator %s runs (no spec.pxc.image in its cr.yaml), and the keyring configuration format "+
				"depends on it — deploy without encryption, or use another operator version", cfg.OperatorVer)
		}
		v, verr := a.k3dProvisionVault(ctx, st, frame, serverID, major, cfg, pr)
		if verr != nil {
			return fmt.Errorf("data-at-rest encryption: %w", verr)
		}
		opts.VaultSecret = v.Secret
		cfg.VaultEncryption = v.Method + " → OpenBao " + v.VaultHost + " (KV v2 mount " + v.Mount + ")"
		pr.logln("encryption at rest: " + v.Method + " keyed to " + v.VaultHost + ", mount " + v.Mount +
			" (secret " + v.Secret + ")")
	}

	newCR := crTransform(string(raw), opts)
	// Releases before 1.15.0 ship `tls:` commented out, where crTransform has nowhere to put it.
	newCR = k3dCRIssuer(newCR, string(raw), tlsIssuer, opts.TLSSANs, cfg, pr.logln)
	if len(hostSANs) == 0 {
		cfg.TLSHostsInCert = false // the SANs were replication's, not host names
	}
	newCR = k3dStorageCR(newCR, frame, cfg.Operator, cfg.OperatorVer, pr.logln)
	crOut, err := k3dCRWithSpec([]byte(newCR), frame, pr.logln)
	if err != nil {
		return err
	}
	newCR = string(crOut)
	// Keep /root in sync with what was actually applied — the source is there to be read.
	if err := a.engCtx(ctx).CopyFile(ctx, serverID, cfg.OperatorSrc+"/deploy", "cr.yaml", 0o644, []byte(newCR)); err != nil {
		pr.logln("could not write the rewritten cr.yaml back to the source tree: " + err.Error())
	}
	if err := a.kubectlApplyCR(ctx, serverID, ns, frame, []byte(newCR), pr.logln); err != nil {
		return err
	}
	pr.logln(fmt.Sprintf("cr.yaml applied (affinity none, resources commented out, %s front end, pxc %s / %s %s)",
		cfg.Proxy, cfg.ExposePXC, cfg.Proxy, cfg.ExposeProxy))
	return nil
}

// pmmServiceTokenScript mints a PMM service token, printing just the token.
//
// PMM 3's pmm-client authenticates with a *service token*, not a password — the operator reads it
// from the cluster secret's `pmmservertoken` key. PMM is Grafana underneath, so the token comes
// from Grafana's API: the service-accounts endpoint (Grafana 11+), falling back to the older
// api-keys endpoint that Percona's own docs still use. Both honour secondsToLive, which is what
// gives the token its expiry. Run inside the PMM container, against its own loopback.
const pmmServiceTokenScript = `set -e
BASE="https://127.0.0.1:8443"
AUTH="-u $PMM_USER:$PMM_PASS"
key_of() { sed -n 's/.*"key":"\([^"]*\)".*/\1/p'; }

# Service accounts (Grafana 11+). An account of this name may already exist (a redeploy), in which
# case it is looked up rather than recreated — only the token is new.
SA=$(curl -sk $AUTH -X POST -H 'Content-Type: application/json' \
  -d "{\"name\":\"$NAME\",\"role\":\"Admin\",\"isDisabled\":false}" "$BASE/graph/api/serviceaccounts" 2>/dev/null || true)
ID=$(printf '%s' "$SA" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p' | head -1)
if [ -z "$ID" ]; then
  ID=$(curl -sk $AUTH "$BASE/graph/api/serviceaccounts/search?query=$NAME" 2>/dev/null \
    | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p' | head -1)
fi
if [ -n "$ID" ]; then
  KEY=$(curl -sk $AUTH -X POST -H 'Content-Type: application/json' \
    -d "{\"name\":\"$NAME-$STAMP\",\"secondsToLive\":$TTL}" "$BASE/graph/api/serviceaccounts/$ID/tokens" 2>/dev/null | key_of)
  if [ -n "$KEY" ]; then printf '%s' "$KEY"; exit 0; fi
fi

# Older api-keys endpoint (what the Percona docs show).
KEY=$(curl -sk $AUTH -X POST -H 'Content-Type: application/json' \
  -d "{\"name\":\"$NAME-$STAMP\",\"role\":\"Admin\",\"secondsToLive\":$TTL}" "$BASE/graph/api/auth/keys" 2>/dev/null | key_of)
[ -n "$KEY" ] || { echo "could not create a PMM service token" >&2; exit 1; }
printf '%s' "$KEY"`

// pmmServiceToken mints a service token on the PMM node and returns it.
func (a *App) pmmServiceToken(ctx context.Context, pmmContainerID, user, pass, name string, ttl time.Duration) (string, error) {
	out, err := a.execScript(ctx, pmmContainerID, pmmServiceTokenScript, []string{
		"PMM_USER=" + user,
		"PMM_PASS=" + pass,
		"NAME=" + name,
		"STAMP=" + strconv.FormatInt(time.Now().Unix(), 10),
		"TTL=" + strconv.Itoa(int(ttl.Seconds())),
	})
	token := strings.TrimSpace(out)
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", fmt.Errorf("PMM returned an empty service token")
	}
	return token, nil
}

// seaweedAccessKeyOf mirrors the other backup consumers: the config's access key, else the secret's.
func seaweedAccessKeyOf(sw seaweedConfig, sec seaweedSecrets) string {
	if sw.AccessKey != "" {
		return sw.AccessKey
	}
	return sec.AccessKey
}

func gunzip(b []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(io.LimitReader(zr, 256<<20))
}

// tarFile reads the file with the given suffix out of a tarball — e.g. "deploy/cr.yaml", which a
// GitHub source tarball nests under "<repo>-<version>/". Matching on the suffix means the pax
// header entry GitHub prepends, and the top directory's exact name, are both irrelevant.
//
// cr.yaml is taken from here rather than read back off the node: the k3s image is busybox, and
// readContainerFile needs bash.
func tarFile(tarball []byte, suffix string) ([]byte, error) {
	tr := tar.NewReader(bytes.NewReader(tarball))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, fmt.Errorf("%s not found in the operator source", suffix)
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if name := strings.TrimPrefix(h.Name, "./"); name == suffix || strings.HasSuffix(name, "/"+suffix) {
			return io.ReadAll(io.LimitReader(tr, 8<<20))
		}
	}
}
