package main

import (
	"encoding/json"
	"strings"
)

// The built-in deployment templates — the defaults every installation ships with,
// so the template picker is useful before anyone has saved one of their own.
//
// They are Go literals rather than seeded database rows for the same reason lab
// designs are: a row would have to be migrated, could be edited into something
// that no longer deploys, and would go stale against a schema that keeps growing.
// A literal is re-read from the binary on every start and covered by tests.
//
// Two rules every template here follows, both learned from the lab designs:
//
//   - No "arch". An installation builds images for one DOCKER_PLATFORM and the
//     server resolves it (archOr); a pinned amd64 is an image an arm64 install
//     never built.
//   - No pinned minor version. Majors ("8.0", "16") are the supported series and
//     are always in the catalog; a minor comes from whatever `make versions`
//     probed on this host, and pinning one ships a template that fails to deploy
//     on an installation that probed a different set. Every *Version field is
//     left "" — the catalog default.
//
// Each also carries the Intranet node, which every stack requires (it is the
// stack's DNS authority — see dns.go).

// builtinTemplateDefs pairs the metadata with its design. The order here is the
// order the picker shows them in: the starter first, then by engine family.
var builtinTemplateDefs = []struct {
	Slug        string
	Name        string
	Description string
	Category    string
	Design      json.RawMessage
}{
	{
		Slug:        "starter-percona-server",
		Name:        "Starter — Percona Server",
		Description: "One standalone Percona Server plus a desktop to reach it from. A PMM server monitors it. The place to start if you have not deployed a stack before.",
		Category:    "Getting started",
		Design:      tplStarterPSDesign,
	},
	{
		Slug:        "pxc-proxysql-perfsim",
		Name:        "PXC + ProxySQL + PerfSim",
		Description: "A 3-node Percona XtraDB Cluster behind a ProxySQL router, with the Performance Sim linked to the cluster to make it misbehave on purpose, and a PMM server monitoring the cluster and ProxySQL. The reference MySQL high-availability stack.",
		Category:    "MySQL",
		Design:      tplPXCProxySQLPerfSimDesign,
	},
	{
		Slug:        "ps-replication-orchestrator",
		Name:        "Percona Server replication + Orchestrator",
		Description: "Asynchronous replication with GTID — one primary, two replicas — with a Percona Orchestrator node discovering the topology and detecting failures, and a PMM server monitoring the replicas.",
		Category:    "MySQL",
		Design:      tplPSReplOrchestratorDesign,
	},
	{
		Slug:        "innodb-cluster",
		Name:        "InnoDB Cluster",
		Description: "Three Percona Server members in an InnoDB Cluster, each running MySQL Router. Group Replication underneath, with the router handling failover for clients, and a PMM server monitoring the members.",
		Category:    "MySQL",
		Design:      tplInnoDBClusterDesign,
	},
	{
		Slug:        "patroni-haproxy",
		Name:        "Patroni + HAProxy",
		Description: "A 3-node Patroni PostgreSQL cluster — the minimum for etcd quorum — fronted by HAProxy, which follows the leader through any switchover on its own health checks. A PMM server monitors the cluster and HAProxy.",
		Category:    "PostgreSQL",
		Design:      tplPatroniHAProxyDesign,
	},
	{
		Slug:        "pg-pgbackrest",
		Name:        "PostgreSQL + pgBackRest",
		Description: "A standalone PostgreSQL node backing up to S3 object storage with pgBackRest, against a SeaweedFS node with TLS on (pgBackRest's S3 client requires HTTPS), and a PMM server monitoring the node.",
		Category:    "PostgreSQL",
		Design:      tplPGBackRestDesign,
	},
	{
		Slug:        "psmdb-replica-set-pbm",
		Name:        "PSMDB replica set + PBM",
		Description: "A 3-member Percona Server for MongoDB replica set with Percona Backup for MongoDB wired to SeaweedFS S3 storage, configured at deploy, and a PMM server monitoring the members.",
		Category:    "MongoDB",
		Design:      tplPSMRSPBMDesign,
	},
	{
		Slug:        "psmdb-sharded",
		Name:        "PSMDB sharded cluster",
		Description: "A sharded Percona Server for MongoDB cluster in its minimum shape — one mongos, one config server, three single-member shards. Five nodes instead of the standard thirteen, with a PMM server monitoring them.",
		Category:    "MongoDB",
		Design:      tplPSMDBShardedDesign,
	},
	{
		Slug:        "valkey-cluster",
		Name:        "Valkey Cluster",
		Description: "A 3-node Valkey Cluster — the minimum for gossip-based quorum — with slots distributed across the members and a PMM server monitoring them.",
		Category:    "Valkey",
		Design:      tplValkeyClusterDesign,
	},
	{
		Slug:        "k3d-pxc-operator",
		Name:        "Kubernetes — Percona Operator for MySQL (PXC)",
		Description: "A single-node k3s cluster running the Percona Operator for MySQL (PXC), with HAProxy fronting the cluster and a LoadBalancer address on the host. The operator registers the database with a PMM server.",
		Category:    "Kubernetes",
		Design:      tplK3DPXCOperatorDesign,
	},
	{
		Slug:        "k3d-pxc-operator-debug",
		Name:        "Kubernetes — PXC operator, debuggable",
		Description: "The PXC operator template with the operator running under Delve, for the Operator Debugger: breakpoints, call stack and variables in the reconcile loop. The operator is rebuilt from its release's source with the optimiser off, which adds a few minutes to the deploy. The debugger's port is not published to the host; tick that on the cluster's settings if an external IDE should attach.",
		Category:    "Kubernetes",
		Design:      tplK3DPXCOperatorDebugDesign,
	},
	{
		Slug:        "k3d-pxc-replication",
		Name:        "Kubernetes — PXC operator, two clusters replicating",
		Description: "Two k3s clusters, each running the Percona Operator for MySQL (PXC), with a replication link between them. On deploy the second is restored from a backup of the first and then follows it read-only — Percona's \"restore to a new cluster\" and cross-site replication procedures, done for you. Both operators register their databases with a PMM server.",
		Category:    "Kubernetes",
		Design:      tplK3DPXCReplicationDesign,
	},
	{
		Slug:        "k3d-pg-operator",
		Name:        "Kubernetes — Percona Operator for PostgreSQL",
		Description: "A single-node k3s cluster running the Percona Operator for PostgreSQL, with pgBouncer pooling connections and a LoadBalancer address on the host. The operator registers the database with a PMM server.",
		Category:    "Kubernetes",
		Design:      tplK3DPGOperatorDesign,
	},
	{
		Slug:        "k3d-psmdb-operator",
		Name:        "Kubernetes — Percona Operator for MongoDB",
		Description: "A single-node k3s cluster running the Percona Operator for MongoDB with a 3-member replica set. The operator registers the database with a PMM server.",
		Category:    "Kubernetes",
		Design:      tplK3DPSMDBOperatorDesign,
	},
	{
		Slug:        "kubeadm-pager-panic",
		Name:        "Kubernetes (kubeadm) + Pager Panic",
		Description: "A 3-node Kubernetes cluster built with kubeadm — a control plane and two workers, Ready with Calico — and Pager Panic playing against it: on-call tickets to fix on the real nodes from a terminal.",
		Category:    "Kubernetes",
		Design:      tplKubeadmPagerPanicDesign,
	},
	{
		Slug:        "kubeadm-cluster-cadet",
		Name:        "Kubernetes (kubeadm) + Cluster Cadet",
		Description: "A 3-node Kubernetes cluster built with kubeadm — a control plane and two workers, Ready with Calico — and Cluster Cadet linked to it: learn cluster operations skill by skill, with concept cards, typed recall and labs on the real nodes. Progress is kept in DBCanvas's data folder, so the stack can be destroyed and deployed again at any time. The cluster starts one minor release behind the newest, so there is an upgrade to practise.",
		Category:    "Kubernetes",
		Design:      tplKubeadmClusterCadetDesign,
	},
	{
		Slug:        "kubeadm-cluster-cadet-vm",
		Name:        "Kubernetes (kubeadm, VM nodes) + Cluster Cadet",
		Description: "The Cluster Cadet template with its three kubeadm nodes run as virtual machines (Lima), each with its own kernel, systemd and AppArmor. Choose it for the labs that need a real kernel: Falco, AppArmor and gVisor in Cluster Guardian. Slower to deploy and heavier than container nodes; Lima (limactl) must be installed.",
		Category:    "Kubernetes",
		Design:      tplKubeadmClusterCadetVMDesign,
	},
	{
		Slug:        "kubeadm-cluster-cadet-cilium",
		Name:        "Kubernetes (kubeadm, Cilium) + Cluster Cadet",
		Description: "The Cluster Cadet template with Cilium as the pod network instead of Calico: eBPF networking, NetworkPolicy and CiliumNetworkPolicy, and transparent encryption to practise. Cluster Guardian's Cilium levels need it; the Calico-only levels show as needing Calico.",
		Category:    "Kubernetes",
		Design:      tplKubeadmClusterCadetCiliumDesign,
	},
	{
		Slug:        "aio-playground",
		Name:        "All-in-One playground",
		Description: "One container running a Percona Server, a PostgreSQL, a PSMDB and a Valkey instance side by side. The cheapest way to have four engines up at once, all four monitored by a PMM server.",
		Category:    "All in One",
		Design:      tplAIOPlaygroundDesign,
	},
}

// builtinTemplates materializes the definitions as StackTemplates. Rebuilt per
// call so a caller that mutates one (templateSummary, clearing Design for the
// list response) cannot affect the next.
func builtinTemplates() []StackTemplate {
	out := make([]StackTemplate, 0, len(builtinTemplateDefs))
	for _, d := range builtinTemplateDefs {
		out = append(out, StackTemplate{
			ID:          builtinPrefix + d.Slug,
			Name:        d.Name,
			Description: d.Description,
			Category:    d.Category,
			Builtin:     true,
			Design:      d.Design,
		})
	}
	return out
}

// findBuiltinTemplate resolves a "builtin:<slug>" id.
func findBuiltinTemplate(id string) (StackTemplate, bool) {
	for _, t := range builtinTemplates() {
		if t.ID == id {
			return t, true
		}
	}
	return StackTemplate{}, false
}

// --- the designs ---

var tplStarterPSDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-ps","type":"ps","label":"ps-01","os":"oraclelinux","osVersion":"9","psMajor":"8.0","psVersion":"","gtid":true,"pmmNodeId":"tpl-pmm","exportEnabled":false,"exportHostPort":0,"x":300,"y":40},
    {"id":"tpl-vnc","type":"vnc","label":"VNC","os":"ubuntu","osVersion":"24.04","x":40,"y":220}
  ],
  "frames": [],
  "edges": [],
  "view": {"x":0,"y":0,"z":1}
}`)

var tplPXCProxySQLPerfSimDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":220},
    {"id":"tpl-proxysql","type":"proxysql","label":"proxysql-01","os":"oraclelinux","osVersion":"9","proxysqlMajor":"2","proxysqlVersion":"","mode":"singlewrite","pmmNodeId":"tpl-pmm","exportEnabled":false,"exportHostPort":0,"x":300,"y":40},
    {"id":"tpl-pxc-1","type":"pxc","label":"pxc-1","role":"regular","frameId":"tpl-pxc","exportEnabled":false,"exportHostPort":0,"x":574,"y":66},
    {"id":"tpl-pxc-2","type":"pxc","label":"pxc-2","role":"regular","frameId":"tpl-pxc","exportEnabled":false,"exportHostPort":0,"x":702,"y":66},
    {"id":"tpl-pxc-3","type":"pxc","label":"pxc-3","role":"regular","frameId":"tpl-pxc","exportEnabled":false,"exportHostPort":0,"x":830,"y":66},
    {"id":"tpl-perfsim","type":"perfsim","label":"perfsim-01","psMode":"linked","x":700,"y":240}
  ],
  "frames": [
    {"id":"tpl-pxc","type":"pxc","label":"pxc-cluster-01","os":"oraclelinux","osVersion":"9","pxcMajor":"8.0","pxcVersion":"","gtid":true,"pmmNodeId":"tpl-pmm","rootPassword":"","useProxy":false,"generateCert":false,"certTtlValue":365,"certTtlUnit":"days","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [
    {"id":"tpl-edge-proxysql","from":{"node":"tpl-proxysql","port":"right"},"to":{"node":"tpl-pxc","port":"left"},"type":"directional"},
    {"id":"tpl-edge-perfsim","from":{"node":"tpl-pxc","port":"bottom"},"to":{"node":"tpl-perfsim","port":"top"},"type":"directional"}
  ],
  "view": {"x":0,"y":0,"z":1}
}`)

var tplPSReplOrchestratorDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-orch","type":"orchestrator","label":"orchestrator-01","os":"oraclelinux","osVersion":"9","orchestratorVersion":"","exportEnabled":false,"exportHostPort":0,"x":300,"y":40},
    {"id":"tpl-mysql-1","type":"mysql","label":"mysql-1","role":"primary","frameId":"tpl-mysql-repl","exportEnabled":false,"exportHostPort":0,"x":574,"y":66},
    {"id":"tpl-mysql-2","type":"mysql","label":"mysql-2","role":"secondary","frameId":"tpl-mysql-repl","exportEnabled":false,"exportHostPort":0,"x":702,"y":66},
    {"id":"tpl-mysql-3","type":"mysql","label":"mysql-3","role":"secondary","frameId":"tpl-mysql-repl","exportEnabled":false,"exportHostPort":0,"x":830,"y":66}
  ],
  "frames": [
    {"id":"tpl-mysql-repl","type":"mysql","label":"mysql-repl-01","os":"oraclelinux","osVersion":"9","psMajor":"8.0","psVersion":"","gtid":true,"replMode":"async","orchestratorNodeId":"tpl-orch","rootPassword":"","pmmNodeId":"tpl-pmm","useProxy":false,"generateCert":false,"certTtlValue":365,"certTtlUnit":"days","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [],
  "view": {"x":0,"y":0,"z":1}
}`)

var tplInnoDBClusterDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-innodb-1","type":"innodb","label":"innodb-1","frameId":"tpl-innodb","exportEnabled":false,"exportHostPort":0,"x":574,"y":66},
    {"id":"tpl-innodb-2","type":"innodb","label":"innodb-2","frameId":"tpl-innodb","exportEnabled":false,"exportHostPort":0,"x":702,"y":66},
    {"id":"tpl-innodb-3","type":"innodb","label":"innodb-3","frameId":"tpl-innodb","exportEnabled":false,"exportHostPort":0,"x":830,"y":66}
  ],
  "frames": [
    {"id":"tpl-innodb","type":"innodb","label":"innodb-cluster-01","os":"oraclelinux","osVersion":"9","pdpsRepo":"","replMode":"innodbcluster","mysqlRouter":true,"rootPassword":"","pmmNodeId":"tpl-pmm","useProxy":false,"generateCert":false,"certTtlValue":365,"certTtlUnit":"days","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [],
  "view": {"x":0,"y":0,"z":1}
}`)

var tplPatroniHAProxyDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-haproxy","type":"haproxy","label":"haproxy-01","os":"oraclelinux","osVersion":"9","pmmNodeId":"tpl-pmm","x":300,"y":40},
    {"id":"tpl-pg-1","type":"patroni","label":"patroni-1","frameId":"tpl-patroni","exportEnabled":false,"exportHostPort":0,"x":574,"y":66},
    {"id":"tpl-pg-2","type":"patroni","label":"patroni-2","frameId":"tpl-patroni","exportEnabled":false,"exportHostPort":0,"x":702,"y":66},
    {"id":"tpl-pg-3","type":"patroni","label":"patroni-3","frameId":"tpl-patroni","exportEnabled":false,"exportHostPort":0,"x":830,"y":66}
  ],
  "frames": [
    {"id":"tpl-patroni","type":"patroni","label":"patroni-cluster-01","os":"oraclelinux","osVersion":"9","pgMajor":"16","pgVersion":"","rootPassword":"","pmmNodeId":"tpl-pmm","useProxy":false,"generateCert":false,"certTtlValue":365,"certTtlUnit":"days","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [
    {"id":"tpl-edge-haproxy","from":{"node":"tpl-haproxy","port":"right"},"to":{"node":"tpl-patroni","port":"left"},"type":"directional"}
  ],
  "view": {"x":0,"y":0,"z":1}
}`)

// pgBackRest talks S3 over HTTPS only, so the SeaweedFS node must have TLS on and
// at least one bucket named up front — SeaweedFS nodes get no default bucket.
// See pgBackRestSeaweedIssues in pg.go, which refuses to deploy without both.
var tplPGBackRestDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-pg","type":"pg","label":"pg-01","os":"oraclelinux","osVersion":"9","pgMajor":"16","pgVersion":"","usePgBackRest":true,"pmmNodeId":"tpl-pmm","seaweedfsNodeId":"tpl-seaweed","seaweedfsBucket":"backups","exportEnabled":false,"exportHostPort":0,"x":300,"y":40},
    {"id":"tpl-seaweed","type":"seaweedfs","label":"seaweedfs-01","bucket":"backups","buckets":["backups"],"tls":true,"generateCert":true,"certTtlValue":365,"certTtlUnit":"days","x":300,"y":220}
  ],
  "frames": [],
  "edges": [],
  "view": {"x":0,"y":0,"z":1}
}`)

var tplPSMRSPBMDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-rs-1","type":"psmrs","label":"rs-1","frameId":"tpl-psmrs","exportEnabled":false,"exportHostPort":0,"x":574,"y":66},
    {"id":"tpl-rs-2","type":"psmrs","label":"rs-2","frameId":"tpl-psmrs","exportEnabled":false,"exportHostPort":0,"x":702,"y":66},
    {"id":"tpl-rs-3","type":"psmrs","label":"rs-3","frameId":"tpl-psmrs","exportEnabled":false,"exportHostPort":0,"x":830,"y":66},
    {"id":"tpl-seaweed","type":"seaweedfs","label":"seaweedfs-01","bucket":"backups","buckets":["backups"],"tls":false,"x":700,"y":220}
  ],
  "frames": [
    {"id":"tpl-psmrs","type":"psmrs","label":"psmrs-01","os":"oraclelinux","osVersion":"9","psmdbMajor":"8.0","psmdbVersion":"","rootPassword":"","pmmNodeId":"tpl-pmm","useProxy":false,"enablePBM":true,"seaweedfsNodeId":"tpl-seaweed","seaweedfsBucket":"backups","generateCert":false,"certTtlValue":365,"certTtlUnit":"days","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [],
  "view": {"x":0,"y":0,"z":1}
}`)

var tplPSMDBShardedDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-mongos","type":"psmdb","label":"mongos","frameId":"tpl-psmdb","role":"mongos","exportEnabled":false,"exportHostPort":0,"x":560,"y":20},
    {"id":"tpl-cfg1","type":"psmdb","label":"cfg1","frameId":"tpl-psmdb","role":"config","exportEnabled":false,"exportHostPort":0,"x":680,"y":20},
    {"id":"tpl-s0r1","type":"psmdb","label":"s0r1","frameId":"tpl-psmdb","role":"shard","shard":0,"exportEnabled":false,"exportHostPort":0,"x":560,"y":110},
    {"id":"tpl-s1r1","type":"psmdb","label":"s1r1","frameId":"tpl-psmdb","role":"shard","shard":1,"exportEnabled":false,"exportHostPort":0,"x":680,"y":110},
    {"id":"tpl-s2r1","type":"psmdb","label":"s2r1","frameId":"tpl-psmdb","role":"shard","shard":2,"exportEnabled":false,"exportHostPort":0,"x":800,"y":110}
  ],
  "frames": [
    {"id":"tpl-psmdb","type":"psmdb","label":"psmdb-sharded-01","os":"oraclelinux","osVersion":"9","psmdbMajor":"8.0","psmdbVersion":"","psmdbSetup":"minimum","rootPassword":"","pmmNodeId":"tpl-pmm","useProxy":false,"enablePBM":false,"seaweedfsNodeId":"","generateCert":false,"certTtlValue":365,"certTtlUnit":"days","x":540,"y":0,"w":300,"h":150}
  ],
  "edges": [],
  "view": {"x":0,"y":0,"z":1}
}`)

var tplValkeyClusterDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-vk-1","type":"valkeycluster","label":"valkey-1","frameId":"tpl-valkey","exportEnabled":false,"exportHostPort":0,"x":574,"y":66},
    {"id":"tpl-vk-2","type":"valkeycluster","label":"valkey-2","frameId":"tpl-valkey","exportEnabled":false,"exportHostPort":0,"x":702,"y":66},
    {"id":"tpl-vk-3","type":"valkeycluster","label":"valkey-3","frameId":"tpl-valkey","exportEnabled":false,"exportHostPort":0,"x":830,"y":66}
  ],
  "frames": [
    {"id":"tpl-valkey","type":"valkeycluster","label":"valkey-cluster-01","os":"oraclelinux","osVersion":"9","valkeyMajor":"9.1","valkeyVersion":"","rootPassword":"","pmmNodeId":"tpl-pmm","useProxy":false,"x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [],
  "view": {"x":0,"y":0,"z":1}
}`)

// The debuggable variant is the PXC operator template with Delve on. Debugging is a deploy-time
// decision (the operator is compiled from source, and k3d fixes a cluster's ports when it
// creates it), so a running cluster cannot be made debuggable: the template is how to get one
// without knowing which box to tick first.
var tplK3DPXCOperatorDebugDesign = json.RawMessage(strings.Replace(string(tplK3DPXCOperatorDesign),
	`"k3dDebug":false,"k3dDebugPort":40000,"k3dDebugNoPublish":false`,
	`"k3dDebug":true,"k3dDebugPort":40000,"k3dDebugNoPublish":true`, 1))

// A single k3s node is enough for an operator — k3dNodes is 1 by default and the
// operator's own CR asks for the database members. k3dOperatorVer is left "" so
// the catalog's current operator version is used.
var tplK3DPXCOperatorDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-k3s-1","type":"k3d","label":"k3s-1","frameId":"tpl-k3d","x":574,"y":66}
  ],
  "frames": [
    {"id":"tpl-k3d","type":"k3d","label":"k3d-01","k3dNodes":1,"k3dCpus":4,"k3dMemoryGb":8,"k3dK3sVersion":"",
     "k3dOperator":"pxc","k3dOperatorVer":"","k3dNamespace":"default",
     "k3dProxy":"haproxy","k3dExposePxc":"clusterip","k3dExposeHaproxy":"loadbalancer","k3dExposeProxysql":"loadbalancer",
     "k3dSharding":false,"k3dExposeReplset":"clusterip","k3dExposeMongos":"loadbalancer",
     "k3dExposePg":"clusterip","k3dExposePgbouncer":"loadbalancer",
     "k3dPgoInstances":2,"k3dPgoStorageGb":1,"k3dPgoVersion":"",
     "k3dClusterType":"group-replication","k3dExposeMysql":"clusterip","k3dExposeRouter":"loadbalancer",
     "k3dPmmTokenTtlValue":365,"k3dPmmTokenTtlUnit":"days",
     "k3dDebug":false,"k3dDebugPort":40000,"k3dDebugNoPublish":false,
     "pmmNodeId":"tpl-pmm","seaweedfsNodeId":"","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [],
  "view": {"x":0,"y":0,"z":1}
}`)

// The Percona Operator for PostgreSQL on the same single-node k3s cluster: the frame's pg fields
// apply (the primary on a ClusterIP Service, pgBouncer on a LoadBalancer), the rest are ignored.
var tplK3DPGOperatorDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-k3s-1","type":"k3d","label":"k3s-1","frameId":"tpl-k3d","x":574,"y":66}
  ],
  "frames": [
    {"id":"tpl-k3d","type":"k3d","label":"k3d-01","k3dNodes":1,"k3dCpus":4,"k3dMemoryGb":8,"k3dK3sVersion":"",
     "k3dOperator":"pg","k3dOperatorVer":"","k3dNamespace":"default",
     "k3dProxy":"haproxy","k3dExposePxc":"clusterip","k3dExposeHaproxy":"loadbalancer","k3dExposeProxysql":"loadbalancer",
     "k3dSharding":false,"k3dExposeReplset":"clusterip","k3dExposeMongos":"loadbalancer",
     "k3dExposePg":"clusterip","k3dExposePgbouncer":"loadbalancer",
     "k3dPgoInstances":2,"k3dPgoStorageGb":1,"k3dPgoVersion":"",
     "k3dClusterType":"group-replication","k3dExposeMysql":"clusterip","k3dExposeRouter":"loadbalancer",
     "k3dPmmTokenTtlValue":365,"k3dPmmTokenTtlUnit":"days",
     "k3dDebug":false,"k3dDebugPort":40000,"k3dDebugNoPublish":false,
     "pmmNodeId":"tpl-pmm","seaweedfsNodeId":"","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [],
  "view": {"x":0,"y":0,"z":1}
}`)

// The Percona Operator for MongoDB on the same single-node k3s cluster: an unsharded 3-member
// replica set (k3dSharding off), its members on ClusterIP Services.
var tplK3DPSMDBOperatorDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-k3s-1","type":"k3d","label":"k3s-1","frameId":"tpl-k3d","x":574,"y":66}
  ],
  "frames": [
    {"id":"tpl-k3d","type":"k3d","label":"k3d-01","k3dNodes":1,"k3dCpus":4,"k3dMemoryGb":8,"k3dK3sVersion":"",
     "k3dOperator":"psmdb","k3dOperatorVer":"","k3dNamespace":"default",
     "k3dProxy":"haproxy","k3dExposePxc":"clusterip","k3dExposeHaproxy":"loadbalancer","k3dExposeProxysql":"loadbalancer",
     "k3dSharding":false,"k3dExposeReplset":"clusterip","k3dExposeMongos":"loadbalancer",
     "k3dExposePg":"clusterip","k3dExposePgbouncer":"loadbalancer",
     "k3dPgoInstances":2,"k3dPgoStorageGb":1,"k3dPgoVersion":"",
     "k3dClusterType":"group-replication","k3dExposeMysql":"clusterip","k3dExposeRouter":"loadbalancer",
     "k3dPmmTokenTtlValue":365,"k3dPmmTokenTtlUnit":"days",
     "k3dDebug":false,"k3dDebugPort":40000,"k3dDebugNoPublish":false,
     "pmmNodeId":"tpl-pmm","seaweedfsNodeId":"","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [],
  "view": {"x":0,"y":0,"z":1}
}`)

// Two PXC-operator clusters and a replication link between them.
//
// The interesting parts are the edge (`"type":"async"`, drawn frame to frame — a Kubernetes
// cluster's identity on the canvas is its frame) and the shared SeaweedFS node with a bucket each:
// the seed is a backup written to cluster1's bucket and read back by cluster2, which can only
// reach it because both clusters' S3 credentials come from the same store. `k3dExposePxc` is left
// at clusterip on both — the deploy overrides the source's to LoadBalancer, because that is the
// only thing a replica in another cluster can dial, and says so in its log.
var tplK3DPXCReplicationDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-k3s-1","type":"k3d","label":"k3s-1","frameId":"tpl-k3d-1","x":354,"y":66},
    {"id":"tpl-k3s-2","type":"k3d","label":"k3s-2","frameId":"tpl-k3d-2","x":774,"y":66},
    {"id":"tpl-seaweed","type":"seaweedfs","label":"seaweedfs-01","bucket":"backup1","buckets":["backup1","backup2"],"tls":false,"x":560,"y":240}
  ],
  "frames": [
    {"id":"tpl-k3d-1","type":"k3d","label":"cluster1","k3dNodes":1,"k3dCpus":4,"k3dMemoryGb":8,"k3dK3sVersion":"",
     "k3dOperator":"pxc","k3dOperatorVer":"","k3dNamespace":"default",
     "k3dProxy":"haproxy","k3dExposePxc":"clusterip","k3dExposeHaproxy":"loadbalancer","k3dExposeProxysql":"loadbalancer",
     "k3dSharding":false,"k3dExposeReplset":"clusterip","k3dExposeMongos":"loadbalancer",
     "k3dExposePg":"clusterip","k3dExposePgbouncer":"loadbalancer",
     "k3dPgoInstances":2,"k3dPgoStorageGb":1,"k3dPgoVersion":"",
     "k3dClusterType":"group-replication","k3dExposeMysql":"clusterip","k3dExposeRouter":"loadbalancer",
     "k3dPmmTokenTtlValue":365,"k3dPmmTokenTtlUnit":"days",
     "k3dDebug":false,"k3dDebugPort":40000,"k3dDebugNoPublish":false,
     "pmmNodeId":"tpl-pmm","seaweedfsNodeId":"tpl-seaweed","seaweedfsBucket":"backup1","x":340,"y":20,"w":220,"h":138},
    {"id":"tpl-k3d-2","type":"k3d","label":"cluster2","k3dNodes":1,"k3dCpus":4,"k3dMemoryGb":8,"k3dK3sVersion":"",
     "k3dOperator":"pxc","k3dOperatorVer":"","k3dNamespace":"default",
     "k3dProxy":"haproxy","k3dExposePxc":"clusterip","k3dExposeHaproxy":"loadbalancer","k3dExposeProxysql":"loadbalancer",
     "k3dSharding":false,"k3dExposeReplset":"clusterip","k3dExposeMongos":"loadbalancer",
     "k3dExposePg":"clusterip","k3dExposePgbouncer":"loadbalancer",
     "k3dPgoInstances":2,"k3dPgoStorageGb":1,"k3dPgoVersion":"",
     "k3dClusterType":"group-replication","k3dExposeMysql":"clusterip","k3dExposeRouter":"loadbalancer",
     "k3dPmmTokenTtlValue":365,"k3dPmmTokenTtlUnit":"days",
     "k3dDebug":false,"k3dDebugPort":40000,"k3dDebugNoPublish":false,
     "pmmNodeId":"tpl-pmm","seaweedfsNodeId":"tpl-seaweed","seaweedfsBucket":"backup2","x":760,"y":20,"w":220,"h":138}
  ],
  "edges": [
    {"id":"tpl-repl","type":"async","from":{"node":"tpl-k3d-1","port":"right"},"to":{"node":"tpl-k3d-2","port":"left"}}
  ],
  "view": {"x":0,"y":0,"z":1}
}`)

// A Kubeadm cluster of three at the Ready stage with Cluster Cadet linked from the frame, the
// way the canvas draws it (kubeadm → clustercadet). The cluster is the app's alone: its labs
// change it.
var tplKubeadmClusterCadetDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-kube-1","type":"kubeadm","label":"kube01","frameId":"tpl-kubeadm","x":574,"y":66},
    {"id":"tpl-kube-2","type":"kubeadm","label":"kube02","frameId":"tpl-kubeadm","x":702,"y":66},
    {"id":"tpl-kube-3","type":"kubeadm","label":"kube03","frameId":"tpl-kubeadm","x":830,"y":66},
    {"id":"tpl-cadet","type":"clustercadet","label":"clustercadet-01","x":700,"y":240}
  ],
  "frames": [
    {"id":"tpl-kubeadm","type":"kubeadm","label":"kubeadm-01","kubeadmVersion":"previous","kubeadmStage":"","kubeadmCni":"","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [
    {"id":"tpl-cadet-edge","from":{"node":"tpl-kubeadm","port":"bottom"},"to":{"node":"tpl-cadet","port":"top"},"type":"directional"}
  ],
  "view": {"x":0,"y":0,"z":1}
}`)

// The Cluster Cadet design with every kubeadm member a Lima VM: a kernel of its own for Falco's
// eBPF probe, AppArmor and gVisor.
var tplKubeadmClusterCadetVMDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-kube-1","type":"kubeadm","label":"kube01","frameId":"tpl-kubeadm","runtime":"vm","x":574,"y":66},
    {"id":"tpl-kube-2","type":"kubeadm","label":"kube02","frameId":"tpl-kubeadm","runtime":"vm","x":702,"y":66},
    {"id":"tpl-kube-3","type":"kubeadm","label":"kube03","frameId":"tpl-kubeadm","runtime":"vm","x":830,"y":66},
    {"id":"tpl-cadet","type":"clustercadet","label":"clustercadet-01","x":700,"y":240}
  ],
  "frames": [
    {"id":"tpl-kubeadm","type":"kubeadm","label":"kubeadm-01","runtime":"vm","kubeadmVersion":"previous","kubeadmStage":"","kubeadmCni":"","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [
    {"id":"tpl-cadet-edge","from":{"node":"tpl-kubeadm","port":"bottom"},"to":{"node":"tpl-cadet","port":"top"},"type":"directional"}
  ],
  "view": {"x":0,"y":0,"z":1}
}`)

// The Cluster Cadet design with Cilium as the pod network.
var tplKubeadmClusterCadetCiliumDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-kube-1","type":"kubeadm","label":"kube01","frameId":"tpl-kubeadm","x":574,"y":66},
    {"id":"tpl-kube-2","type":"kubeadm","label":"kube02","frameId":"tpl-kubeadm","x":702,"y":66},
    {"id":"tpl-kube-3","type":"kubeadm","label":"kube03","frameId":"tpl-kubeadm","x":830,"y":66},
    {"id":"tpl-cadet","type":"clustercadet","label":"clustercadet-01","x":700,"y":240}
  ],
  "frames": [
    {"id":"tpl-kubeadm","type":"kubeadm","label":"kubeadm-01","kubeadmVersion":"previous","kubeadmStage":"","kubeadmCni":"cilium","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [
    {"id":"tpl-cadet-edge","from":{"node":"tpl-kubeadm","port":"bottom"},"to":{"node":"tpl-cadet","port":"top"},"type":"directional"}
  ],
  "view": {"x":0,"y":0,"z":1}
}`)

// Four engines in one container. Instance ids are node-local (aio.go), so they
// need no "tpl-" prefixing the way node ids do.
// A Kubeadm cluster of three — Pager Panic's minimum: a control plane and two workers — at the
// Ready stage, with the game's association line drawn from the frame, the way the canvas draws it
// (kubeadm → pagerpanic). The cluster is the game's alone: its tickets break things on purpose.
var tplKubeadmPagerPanicDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-kube-1","type":"kubeadm","label":"kube01","frameId":"tpl-kubeadm","x":574,"y":66},
    {"id":"tpl-kube-2","type":"kubeadm","label":"kube02","frameId":"tpl-kubeadm","x":702,"y":66},
    {"id":"tpl-kube-3","type":"kubeadm","label":"kube03","frameId":"tpl-kubeadm","x":830,"y":66},
    {"id":"tpl-pagerpanic","type":"pagerpanic","label":"pagerpanic-01","x":700,"y":240}
  ],
  "frames": [
    {"id":"tpl-kubeadm","type":"kubeadm","label":"kubeadm-01","kubeadmVersion":"","kubeadmStage":"","kubeadmCni":"","x":560,"y":20,"w":400,"h":138}
  ],
  "edges": [
    {"id":"tpl-pp-edge","from":{"node":"tpl-kubeadm","port":"bottom"},"to":{"node":"tpl-pagerpanic","port":"top"},"type":"directional"}
  ],
  "view": {"x":0,"y":0,"z":1}
}`)

var tplAIOPlaygroundDesign = json.RawMessage(`{
  "nodes": [
    {"id":"tpl-intranet","type":"intranet","label":"Intranet","x":40,"y":40},
    {"id":"tpl-pmm","type":"pmm","label":"pmm-01","version":"","generateCert":true,"x":40,"y":400},
    {"id":"tpl-aio","type":"aio","label":"aio-01","os":"oraclelinux","osVersion":"9","useProxy":false,
     "aioPsMajor":"8.0","aioPsVersion":"","aioPxcMajor":"8.0","aioPxcVersion":"",
     "aioPsmdbMajor":"8.0","aioValkeyMajor":"9.1","aioProxysqlMajor":"2",
     "aioInstances":[
       {"id":"inst-ps","kind":"ps","name":"ps01","members":1,"pmmNodeId":"tpl-pmm","rootPassword":"","exportEnabled":false,"exportHostPort":0,"certTtlValue":365,"certTtlUnit":"days"},
       {"id":"inst-pg","kind":"pg","name":"pg01","members":1,"pmmNodeId":"tpl-pmm","pgMajor":"16","pgVersion":"","rootPassword":"","exportEnabled":false,"exportHostPort":0,"certTtlValue":365,"certTtlUnit":"days"},
       {"id":"inst-psmdb","kind":"psmdb","name":"psmdb01","members":1,"pmmNodeId":"tpl-pmm","rootPassword":"","exportEnabled":false,"exportHostPort":0,"certTtlValue":365,"certTtlUnit":"days"},
       {"id":"inst-valkey","kind":"valkey","name":"valkey01","members":1,"pmmNodeId":"tpl-pmm","rootPassword":"","exportEnabled":false,"exportHostPort":0,"certTtlValue":365,"certTtlUnit":"days"}
     ],"x":300,"y":40}
  ],
  "frames": [],
  "edges": [],
  "view": {"x":0,"y":0,"z":1}
}`)
