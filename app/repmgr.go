package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// repmgr PostgreSQL cluster frame (Type=="repmgr"). A repmgr cluster is a group of
// PostgreSQL nodes (Percona Distribution for PostgreSQL) on the systemd OS images,
// using **streaming replication managed by repmgr**: one node is the primary, the
// rest are standbys cloned from it, and `repmgrd` on every node provides automatic
// failover. It mirrors the Patroni frame's options (catalog OS/version/arch,
// superuser password, PMM, Squid proxy, Intranet-CA TLS) but uses repmgr instead of
// Patroni/etcd. Backups go to a SeaweedFS S3 node with **either engine** — pgBackRest,
// as the standalone and Patroni clusters use, or **Barman cloud** (barman-cloud-backup /
// -wal-archive), which is the one that works against a plain-HTTP store. See
// repmgrpgbackrest.go for the choice and what differs between them. Quorum-style
// guidance: 3–7 nodes. Each node exposes PostgreSQL on 5432 (publishable to the host).

// barmanSeaweedIssues validates the SeaweedFS node backing Barman for a repmgr frame
// (identified by `who`): it must be selected and present in the design. Unlike pgBackRest,
// Barman cloud works over plain HTTP, so S3 TLS is **not** required — and when it is on, the
// certificates are staged for boto3 (see barmanAWSConfig), so that works too.
func barmanSeaweedIssues(who, seaweedNodeID string, doc designDoc) []issue {
	if seaweedNodeID == "" {
		return []issue{{Level: "error", Message: who + " has Barman backups enabled but no SeaweedFS node selected"}}
	}
	for _, n := range doc.Nodes {
		if n.ID == seaweedNodeID && n.Type == "seaweedfs" {
			return nil
		}
	}
	return []issue{{Level: "error", Message: who + ": the selected Barman SeaweedFS node is not in the design"}}
}

// repmgrConfig is the non-secret profile shown for a deployed repmgr node.
type repmgrConfig struct {
	Cluster   string `json:"cluster"`
	Image     string `json:"image"`
	OS        string `json:"os"`
	Hostname  string `json:"hostname"`
	FQDN      string `json:"fqdn"`
	PGMajor   string `json:"pgMajor"`
	PGVersion string `json:"pgVersion"`
	Role      string `json:"role"`   // primary | standby (initial; repmgr may fail over)
	NodeID    int    `json:"nodeId"` // repmgr node_id
	UseBarman bool   `json:"useBarman"`
	// BackupEngine is which tool backs this cluster up ("barman" | "pgbackrest" | ""). The
	// panel needs it to pick which set of commands to show: the two share a bucket and a
	// Backup now button and share nothing else.
	BackupEngine string `json:"backupEngine,omitempty"`
	// BackupStanza is the pgBackRest stanza every one of its commands takes (pgBackRest only —
	// Barman's equivalent is BackupServer below).
	BackupStanza string `json:"backupStanza,omitempty"`
	BackupRepo   string `json:"backupRepo"` // e.g. "Barman → SeaweedFS S3 (bucket/prefix)" when enabled
	// The resolved Barman destination, so the panel can name the bucket this cluster
	// actually backs up to (the frame picks one of the SeaweedFS node's buckets) and
	// print barman-cloud commands that run as they stand.
	BackupBucket   string `json:"backupBucket,omitempty"`
	BackupEndpoint string `json:"backupEndpoint,omitempty"` // http(s)://<fqdn>:8333
	BackupS3URL    string `json:"backupS3Url,omitempty"`    // s3://<bucket>/barman/<server>
	BackupServer   string `json:"backupServer,omitempty"`   // barman-cloud server (stanza) name
	BackupCABundle string `json:"backupCaBundle,omitempty"` // ca_bundle for a TLS endpoint
	// The systemd unit and data directory this member's PostgreSQL uses — a restore has
	// to name both exactly, and both depend on the OS and major.
	Service      string `json:"service,omitempty"`
	DataDir      string `json:"dataDir,omitempty"`
	GenerateCert bool   `json:"generateCert"`
	UseProxy     bool   `json:"useProxy"`
	MonitoredBy  string `json:"monitoredBy"`
	// QuerySource is "pgstatements" when pg_stat_statements is enabled cluster-wide,
	// empty otherwise. See pgquerysource.go.
	QuerySource string `json:"querySource,omitempty"`
	// PGVector is where pgvector came from (PGDG's package) when the cluster has it; empty
	// otherwise. See pgvector.go.
	PGVector   string `json:"pgVector,omitempty"`
	Ports      []int  `json:"ports"`
	ExportPort int    `json:"exportPort"`
	// What the repmgr tab builds its commands out of. Every one of these is knowable from the
	// OS and major, and every one of them is something a person otherwise has to look up before
	// they can type a single repmgr command: the config file is per-major and not where the
	// documentation says, and the binary is not on postgres's PATH on the EL images.
	RepmgrConf string `json:"repmgrConf,omitempty"` // /etc/repmgr/<major>/repmgr.conf
	RepmgrBin  string `json:"repmgrBin,omitempty"`  // <pg_bindir>/repmgr
	// Peers are the cluster's other members, so the panel can print a switchover naming a real
	// node instead of a placeholder. Node name and FQDN because repmgr wants the first and ssh
	// the second.
	Peers []repmgrPeer `json:"peers,omitempty"`
}

// repmgrPeer is one other member of the same cluster, as the panel needs to name it.
type repmgrPeer struct {
	NodeName string `json:"nodeName"`
	FQDN     string `json:"fqdn"`
	NodeID   int    `json:"nodeId"`
	Role     string `json:"role"` // the role at deploy time; repmgr may have changed it since
}

// repmgrPeersOf is every member of the cluster except the one at index `self`, in member order,
// as the panel needs to name them. Node names follow the same rule the cluster was built with —
// node_id is the 1-based member index, node_name is the hostname — so this stays consistent with
// what repmgr.conf says without reading it back off the node.
//
// The roles are the ones the cluster was *deployed* with. repmgrd may have failed over since,
// and the panel says so rather than implying these are live: the command that answers "who is
// primary now" is `repmgr cluster show`, which is the first thing the tab offers.
func repmgrPeersOf(members []designNode, hosts map[string]string, domain string, self int) []repmgrPeer {
	var out []repmgrPeer
	for i, n := range members {
		if i == self {
			continue
		}
		role := "standby"
		if i == 0 {
			role = "primary"
		}
		out = append(out, repmgrPeer{
			NodeName: hosts[n.ID], FQDN: fqdnOf(hosts[n.ID], domain),
			NodeID: i + 1, Role: role,
		})
	}
	return out
}

// pgHome is the postgres OS user's home directory (where barman-cloud reads AWS
// credentials from ~/.aws). EL packages use /var/lib/pgsql; Debian /var/lib/postgresql.
func pgHome(os string) string {
	if isDebianOS(os) {
		return "/var/lib/postgresql"
	}
	return "/var/lib/pgsql"
}

// repmgrAllPackages returns the PostgreSQL server + repmgr package set for the
// OS/major. repmgr is NOT in the Percona repo, so the repmgr frame installs both
// PostgreSQL and repmgr from the PGDG repo. PGDG PostgreSQL uses the same on-disk
// layout as Percona PostgreSQL (/usr/pgsql-NN/bin, /var/lib/pgsql/NN/data,
// postgresql-NN.service), so the existing pg.go path helpers still apply.
//
//   - EL:     postgresqlNN-server + postgresqlNN-contrib + repmgr_NN   (from pgdg-redhat-repo)
//   - Debian: postgresql-NN + postgresql-NN-repmgr                     (from apt.postgresql.org)
func repmgrAllPackages(os, major string) []string {
	major = ppgMajorOf(major)
	if isDebianOS(os) {
		return []string{"postgresql-" + major, "postgresql-" + major + "-repmgr"}
	}
	return []string{"postgresql" + major + "-server", "postgresql" + major + "-contrib", "repmgr_" + major}
}

// repmgrMaxMajor is the newest PostgreSQL major PGDG builds repmgr for. PGDG publishes
// PostgreSQL 19 but no repmgr_19 / postgresql-19-repmgr (checked on the EL and apt
// repositories, 2026-11-20), so a repmgr cluster on 19 would fail inside the package
// install. Raise it once those packages appear.
const repmgrMaxMajor = 18

// repmgrMajorSupported reports whether PGDG ships repmgr for major ("" is the default series).
func repmgrMajorSupported(major string) bool {
	m, err := strconv.Atoi(ppgMajorOf(major))
	return err != nil || m <= repmgrMaxMajor
}

// repmgrMajorIssues refuses a repmgr cluster frame, or an All-in-One repmgr instance, on a
// PostgreSQL major repmgr is not packaged for.
func repmgrMajorIssues(doc designDoc) []issue {
	var out []issue
	why := func(major string) string {
		return "PostgreSQL " + ppgMajorOf(major) + ", and PGDG publishes repmgr up to PostgreSQL " +
			strconv.Itoa(repmgrMaxMajor) + " only — choose " + strconv.Itoa(repmgrMaxMajor) + " or earlier"
	}
	for _, f := range doc.Frames {
		if f.Type == "repmgr" && !repmgrMajorSupported(f.PGMajor) {
			out = append(out, issue{Level: "error", Message: "repmgr cluster " + f.Label + " uses " + why(f.PGMajor)})
		}
	}
	for _, n := range doc.Nodes {
		for _, in := range n.AIOInstances {
			if in.Kind == "repmgr" && !repmgrMajorSupported(in.PGMajor) {
				out = append(out, issue{Level: "error", Message: "All-in-One node " + n.Label + ": repmgr instance " + in.Name + " uses " + why(in.PGMajor)})
			}
		}
	}
	return out
}

// barmanServer is the Barman/cloud server (stanza) name for a cluster.
func barmanServer(label string) string {
	s := sanitizeName(strings.TrimSpace(label))
	if s == "" {
		s = "repmgr"
	}
	return s
}

// barmanS3URL / barmanEndpoint build the destination URL + endpoint for the
// barman-cloud-* commands from the SeaweedFS node's config.
func barmanS3URL(label string, sw seaweedConfig) string {
	bucket := sw.Bucket
	if bucket == "" {
		bucket = "backups"
	}
	return fmt.Sprintf("s3://%s/barman/%s", bucket, barmanServer(label))
}

func barmanEndpoint(sw seaweedConfig) string {
	if sw.InternalEndpoint != "" {
		return sw.InternalEndpoint
	}
	return fmt.Sprintf("http://%s:%d", sw.FQDN, seaweedS3Port)
}

func barmanRepoLabel(label string, sw seaweedConfig) string {
	return fmt.Sprintf("Barman → SeaweedFS S3 (%s)", strings.TrimPrefix(barmanS3URL(label, sw), "s3://"))
}

// barmanArchiveCommand is the postgresql.conf archive_command that ships WAL to the
// SeaweedFS S3 store via barman-cloud-wal-archive.
func barmanArchiveCommand(label string, sw seaweedConfig) string {
	return fmt.Sprintf("barman-cloud-wal-archive --cloud-provider aws-s3 --endpoint-url %s %s %s %%p",
		barmanEndpoint(sw), barmanS3URL(label, sw), barmanServer(label))
}

// repmgrRecordBackupTarget writes the resolved Barman destination into every member's config.
func (a *App) repmgrRecordBackupTarget(st Stack, members []designNode, frame designFrame, sw seaweedConfig) {
	// pgBackRest's destination is the repository, not a URL its commands take: every one of
	// them names the stanza and reads the endpoint out of /etc/pgbackrest/pgbackrest.conf. So
	// the bucket is recorded (the panel names where the objects land) and the barman-shaped
	// fields are left empty rather than filled with values no pgbackrest command would accept.
	if repmgrBackupEngine(frame) == "pgbackrest" {
		kv := map[string]any{
			"backupRepo":   fmt.Sprintf("pgBackRest → SeaweedFS S3 (%s/pgbackrest)", sw.Bucket),
			"backupBucket": sw.Bucket,
			"backupStanza": repmgrStanza(frame.Label),
		}
		for _, n := range members {
			a.persistConfigKeys(st, n.ID, kv)
		}
		return
	}
	kv := map[string]any{
		"backupRepo":     barmanRepoLabel(frame.Label, sw),
		"backupBucket":   sw.Bucket,
		"backupEndpoint": barmanEndpoint(sw),
		"backupS3Url":    barmanS3URL(frame.Label, sw),
		"backupServer":   barmanServer(frame.Label),
	}
	if sw.TLS {
		kv["backupCaBundle"] = barmanCABundlePath(frame.OS)
	}
	for _, n := range members {
		a.persistConfigKeys(st, n.ID, kv)
	}
}

// --- frame orchestration ---

// provisionRepmgrFrame brings up a repmgr PostgreSQL cluster: it records each member,
// creates every container + installs PostgreSQL + repmgr (+ Barman cloud), initialises
// the primary, clones + registers each standby, starts repmgrd everywhere, optionally
// runs the initial Barman backup, and registers PMM.
func (a *App) provisionRepmgrFrame(st Stack, frame designFrame, doc designDoc) {
	domain := envOr("DOMAIN", "example.net")
	hosts := stackHostnames(doc)

	var members []designNode
	for _, n := range doc.Nodes {
		if n.FrameID == frame.ID && n.Type == "repmgr" {
			members = append(members, n)
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Label < members[j].Label })
	if len(members) == 0 {
		return
	}

	// Cluster-wide credentials come from the node passwords (re-read on every deploy). repmgr uses a
	// role named `repmgr` for both streaming replication and its metadata.
	sec := pgFamilySecrets()
	sec.ReplUser = "repmgr"
	secJSON, _ := json.Marshal(sec)

	image := pxcImage(frame.OS, frame.OSVersion, frame.Arch)
	major := ppgMajorOf(frame.PGMajor)

	monitoredBy := ""
	if frame.PMMNodeID != "" {
		for _, n := range doc.Nodes {
			if n.ID == frame.PMMNodeID && n.Type == "pmm" {
				monitoredBy = fqdnOf(hosts[n.ID], domain)
			}
		}
	}
	backupRepo, backupEngine := "", repmgrBackupEngine(frame)
	switch backupEngine {
	case "barman":
		backupRepo = "Barman → SeaweedFS S3"
	case "pgbackrest":
		backupRepo = "pgBackRest → SeaweedFS S3"
	}

	pgVector := ""
	if frame.PGVector {
		pgVector = pgVectorSource(frame.Type, frame.OS, major)
	}
	// node_id is the 1-based member index (stable while labels are stable). Member 0
	// is the initial primary.
	for i, n := range members {
		host := hosts[n.ID]
		role := "standby"
		if i == 0 {
			role = "primary"
		}
		cfg := repmgrConfig{
			Cluster: frame.Label, Image: image, OS: frame.OS,
			Hostname: host, FQDN: fqdnOf(host, domain),
			PGMajor: major, PGVersion: frame.PGVersion, Role: role, NodeID: i + 1,
			UseBarman: frame.UseBarman, BackupRepo: backupRepo,
			BackupEngine: backupEngine, BackupStanza: repmgrStanza(frame.Label),
			Service: pgServiceName(frame.OS, major), DataDir: pgDataDir(frame.OS, major),
			GenerateCert: frame.GenerateCert, UseProxy: frame.UseProxy, MonitoredBy: monitoredBy,
			QuerySource: pgQuerySourceFor(frame.Type, frame.PGQuerySource, frame.PMMNodeID),
			PGVector:    pgVector,
			Ports:       []int{patroniPGPort},
			RepmgrConf:  pgRepmgrConfPath(major),
			RepmgrBin:   pgBinDir(frame.OS, major) + "/repmgr",
			Peers:       repmgrPeersOf(members, hosts, domain, i),
		}
		cfgJSON, _ := json.Marshal(cfg)
		a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, State: DeployPending, Config: cfgJSON, Secrets: secJSON})
	}

	ctx, endScope := a.deployScope(st.ID, a.nodeEngine(st, frame.Type))
	go func() {
		defer endScope()
		for _, n := range members {
			a.store.SetDeploymentState(st.ID, n.ID, DeployProvisioning)
			a.pxcNewProg(st.ID, n.ID).phase("Waiting for Intranet to be ready", 5)
		}
		intranetID, intranetIP, err := a.waitIntranet(ctx, st.ID, doc, deployTimeout())
		if err != nil {
			for _, n := range members {
				a.pxcNewProg(st.ID, n.ID).fail("%v", err)
			}
			return
		}

		// Either backup engine needs the SeaweedFS node up so its S3 config/secret are readable.
		var swCfg seaweedConfig
		var swSec seaweedSecrets
		if repmgrUsesBackups(frame) {
			store := "Barman store"
			if backupEngine == "pgbackrest" {
				store = "pgBackRest repository"
			}
			for _, n := range members {
				a.pxcNewProg(st.ID, n.ID).phase("Waiting for SeaweedFS ("+store+")", 8)
			}
			c, s, werr := a.waitSeaweedBucket(ctx, st.ID, frame.SeaweedFSNodeID, frame.SeaweedFSBucket, deployTimeout())
			if werr != nil {
				for _, n := range members {
					a.pxcNewProg(st.ID, n.ID).fail("%v", werr)
				}
				return
			}
			swCfg, swSec = c, s
			// The bucket is a frame setting (one of the SeaweedFS node's), and until it is
			// resolved the members' config can only say "SeaweedFS S3". Record the real
			// destination now: the panel names it, and builds its commands from it.
			a.repmgrRecordBackupTarget(st, members, frame, swCfg)
		}

		// ---- Phase 1 (parallel): container + install + repmgr.conf (+ barman creds) ----
		var wg sync.WaitGroup
		failed := make(map[string]bool)
		var mu sync.Mutex
		for i, n := range members {
			wg.Add(1)
			go func(i int, n designNode) {
				defer wg.Done()
				if err := a.repmgrPrepareNode(ctx, st, frame, n, i+1, image, intranetIP, domain, sec, swCfg, swSec); err != nil {
					mu.Lock()
					failed[n.ID] = true
					mu.Unlock()
				}
			}(i, n)
		}
		wg.Wait()
		if len(failed) > 0 {
			return
		}
		a.reconcileStackDNS(ctx, st.ID)

		// ---- Phase 1.5: SSH between members, for `repmgr standby switchover` ----
		// After DNS, because the verification dials a member by its FQDN; before the primary is
		// initialised, so a node that fails here is reported alongside the rest of its setup
		// rather than after the cluster looks finished. Never fatal — see repmgrWireSSH.
		fqdns := make(map[string]string, len(members))
		for _, n := range members {
			fqdns[n.ID] = fqdnOf(hosts[n.ID], domain)
		}
		a.repmgrWireSSH(ctx, st, frame, members, fqdns, major)

		// ---- Phase 2: initialise + register the primary (member 0) ----
		primary := members[0]
		ppr := a.pxcNewProg(st.ID, primary.ID)
		ppr.phase("Initialising primary PostgreSQL", 55)
		if err := a.repmgrSetupPrimary(ctx, st, frame, primary, major, sec, swCfg, ppr); err != nil {
			return
		}

		// ---- Phase 3: clone + register each standby (sequential — needs the primary up) ----
		primaryFQDN := fqdnOf(hosts[primary.ID], domain)
		for _, n := range members[1:] {
			spr := a.pxcNewProg(st.ID, n.ID)
			spr.phase("Cloning standby from primary", 60)
			if err := a.repmgrSetupStandby(ctx, st, frame, n, major, primaryFQDN, sec, swCfg, spr); err != nil {
				return
			}
		}

		// ---- Phase 4: enable + start repmgrd on every node (automatic failover) ----
		for _, n := range members {
			pr := a.pxcNewProg(st.ID, n.ID)
			pr.phase("Starting repmgrd", 82)
			dep, _ := a.store.GetDeployment(st.ID, n.ID)
			if err := a.runStep(ctx, dep.ContainerID, repmgrdStartScript, []string{"MAJOR=" + major, "CONF=" + pgRepmgrConfPath(major)}, pr.logln); err != nil {
				pr.logln("repmgrd start failed (failover disabled): " + err.Error())
			}
		}

		// ---- Phase 5: initial backup on the primary (best-effort, either engine) ----
		// pgBackRest needs its stanza created before anything can be pushed to the repository,
		// and the primary is where that happens: the stanza records the primary's own data
		// directory and PostgreSQL has to be running for stanza-create to read it.
		if repmgrBackupEngine(frame) == "pgbackrest" {
			pr := a.pxcNewProg(st.ID, primary.ID)
			pr.phase("Creating pgBackRest stanza + initial backup", 90)
			dep, _ := a.store.GetDeployment(st.ID, primary.ID)
			env := []string{"STANZA=" + repmgrStanza(frame.Label)}
			if err := a.runStep(ctx, dep.ContainerID, patroniBackupScript, env, pr.logln); err != nil {
				// Non-fatal, like Barman's below: the cluster is up and replicating, and a
				// failed first backup is recoverable with the Backup now button.
				pr.logln("initial pgBackRest backup failed: " + err.Error())
			} else {
				pr.logln("pgBackRest stanza created + initial full backup taken")
			}
		}
		if frame.UseBarman && repmgrBackupEngine(frame) == "barman" {
			pr := a.pxcNewProg(st.ID, primary.ID)
			pr.phase("Taking initial Barman backup", 90)
			dep, _ := a.store.GetDeployment(st.ID, primary.ID)
			env := barmanBackupEnv(frame.Label, swCfg)
			if err := a.runStep(ctx, dep.ContainerID, barmanBackupScript, env, pr.logln); err != nil {
				pr.logln("initial Barman backup failed: " + err.Error())
			} else {
				pr.logln("initial Barman backup taken")
			}
		}

		// ---- Phase 6: PMM + finalize ----
		for _, n := range members {
			pr := a.pxcNewProg(st.ID, n.ID)
			if frame.PMMNodeID != "" {
				pr.phase("Registering with PMM", 95)
				a.patroniRegisterPMM(ctx, st, n, frame, doc, sec, pr) // generic postgres PMM register
			}
			dep, _ := a.store.GetDeployment(st.ID, n.ID)
			a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: dep.ContainerID, State: DeployRunning, Config: dep.Config, Secrets: secJSON})
			pr.phase("Running", 100)
			pr.p.Message = "provisioned"
			pr.save()
		}
		a.reconcileStackDNS(ctx, st.ID)
		_ = intranetID
		log.Printf("stack %d repmgr %s: provisioned (%d node(s), primary %s)", st.ID, frame.Label, len(members), primary.Label)
	}()
}

// repmgrPrepareNode creates the container, installs PostgreSQL + repmgr (+ Barman
// cloud + pmm-client), stages optional barman AWS credentials, and writes repmgr.conf.
func (a *App) repmgrPrepareNode(ctx context.Context, st Stack, frame designFrame, n designNode, nodeID int, image, intranetIP, domain string, sec pgSecrets, swCfg seaweedConfig, swSec seaweedSecrets) error {
	pr := a.pxcNewProg(st.ID, n.ID)
	host := stackHostnames(buildDoc(st))[n.ID] // resolved below if empty
	if host == "" {
		host = sanitizeName(n.Label)
	}
	fqdn := fqdnOf(host, domain)
	major := ppgMajorOf(frame.PGMajor)

	pr.phase("Creating container", 15)
	name := containerName(st.ID, n.ID)
	if cid, ok, _ := a.engCtx(ctx).ContainerByName(ctx, name); ok {
		a.engCtx(ctx).ContainerRemove(ctx, cid)
	}
	spec := ContainerSpec{
		Name: name, Image: image, Hostname: host, Privileged: true,
		Network: networkName(st.ID), Aliases: []string{host},
		DNS: []string{intranetIP}, DNSSearch: []string{domain},
	}
	applyVMSize(&spec, n.limits())
	if n.ExportEnabled {
		spec.PublishMap = []PortMap{{ContainerPort: patroniPGPort, HostPort: n.ExportHostPort}}
	}
	id, err := a.engCtx(ctx).ContainerCreate(ctx, spec)
	if err != nil {
		return pr.fail("create container: %v", err)
	}
	if err := a.engCtx(ctx).ContainerStart(ctx, id); err != nil {
		return pr.fail("start container: %v", err)
	}
	a.pointResolverAtIntranet(ctx, id, intranetIP, domain)

	var cfg repmgrConfig
	if dep, e := a.store.GetDeployment(st.ID, n.ID); e == nil {
		json.Unmarshal(dep.Config, &cfg)
	}
	if n.ExportEnabled {
		if hp, e := a.engCtx(ctx).ContainerPort(ctx, id, fmt.Sprintf("%d/tcp", patroniPGPort)); e == nil {
			if p, e2 := strconv.Atoi(hp); e2 == nil {
				cfg.ExportPort = p
			}
		}
	}
	secJSON, _ := json.Marshal(sec)
	cfgJSON, _ := json.Marshal(cfg)
	a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: id, State: DeployProvisioning, Config: cfgJSON, Secrets: secJSON})

	pr.phase("Waiting for systemd", 25)
	if err := a.engCtx(ctx).WaitSystemd(ctx, id, 90*time.Second); err != nil {
		return pr.fail("systemd did not start: %v", err)
	}
	a.trustIntranetCA(ctx, st, id, frame.OS, pr.logln)
	a.ensureDNFIPv4(ctx, id, frame.OS, pr.logln)
	if err := a.useRepository(ctx, st, id, frame.RepositoryNodeID, pr.logln); err != nil {
		return pr.fail("%v", err)
	}

	debian := isDebianOS(frame.OS)
	if frame.UseProxy {
		proxyScript := pkgProxyRHEL
		if debian {
			proxyScript = pkgProxyDebian
		}
		if err := a.runStep(ctx, id, proxyScript, []string{"PROXY=http://intranet." + domain + ":3128"}, pr.logln); err != nil {
			return pr.fail("configure package proxy: %v", err)
		}
		pr.logln("package egress via Intranet proxy")
	}

	pr.phase("Installing PostgreSQL + repmgr (PGDG)", 35)
	pkgs := repmgrAllPackages(frame.OS, major)
	instScript := repmgrInstallRHEL
	env := []string{"PKGS=" + strings.Join(pkgs, " "), "VER=" + frame.PGVersion}
	if debian {
		instScript = repmgrInstallDebian
	} else {
		// EPEL provides dependencies (e.g. libs) for the PGDG packages on Oracle Linux.
		env = append(env, "WITH_EPEL=1", "EPELPKG="+epelPackage(frame.OSVersion))
	}
	if err := a.runStep(ctx, id, instScript, env, pr.logln); err != nil {
		return pr.fail("install PostgreSQL/repmgr: %v", err)
	}
	pr.logln("PostgreSQL " + major + " + repmgr installed (PGDG)")
	a.ensureRsyslog(ctx, id, frame.OS, pr.logln)

	// Install pmm-client only when the cluster is monitored by a PMM server.
	if frame.PMMNodeID != "" {
		pr.phase("Installing PMM client", 42)
		pmmScript := pxcInstallPMMClientRHEL
		if debian {
			pmmScript = pxcInstallPMMClientDebian
		}
		if err := a.runStep(ctx, id, pmmScript, nil, pr.logln); err != nil {
			pr.logln("pmm-client install skipped: " + err.Error())
		} else {
			pr.logln("pmm-client installed")
		}
	}

	// pgvector — PGDG's package, since this is PGDG's PostgreSQL (the repository is already
	// configured by the install above). On every node rather than only the primary: a standby
	// is cloned from the primary's data directory, which carries the catalog entry but not the
	// library, and any of them may be promoted. Fatal for the standalone node's reason.
	if frame.PGVector {
		pr.phase("Installing pgvector", 44)
		if err := a.installPGVector(ctx, id, frame.OS, major, "pgdg", pr.logln); err != nil {
			return pr.fail("%v", err)
		}
	}

	// pgBackRest (when chosen) — installed on every node, like Barman below and for the same
	// reason: after a failover whichever member is primary has to archive WAL, and every member
	// has to be able to restore. The config is written here too, before PostgreSQL starts, so
	// the first archive-push the primary attempts already has a repository to push to.
	if repmgrBackupEngine(frame) == "pgbackrest" {
		pr.phase("Installing pgBackRest", 46)
		pbrScript := repmgrPgBackRestInstallRHEL
		if debian {
			pbrScript = repmgrPgBackRestInstallDebian
		}
		if err := a.runStep(ctx, id, pbrScript, []string{"VER=" + frame.PGVersion}, pr.logln); err != nil {
			return pr.fail("install pgbackrest: %v", err)
		}
		if err := a.runStep(ctx, id, patroniPgBackRestDirsScript, nil, pr.logln); err != nil {
			return pr.fail("prepare pgbackrest dirs: %v", err)
		}
		// The same generator Patroni and standalone PostgreSQL use: to pgBackRest a repmgr
		// member is one PostgreSQL with one data directory and one stanza, which is exactly
		// what that config describes.
		conf := patroniPgBackRestConf(frame.Label, frame.OS, major, swCfg, swSec, false)
		if err := a.engCtx(ctx).CopyFile(ctx, id, "/etc/pgbackrest", "pgbackrest.conf", 0o644, []byte(conf)); err != nil {
			return pr.fail("write pgbackrest.conf: %v", err)
		}
		pr.logln("pgbackrest.conf written (stanza " + repmgrStanza(frame.Label) + ", repo " + swCfg.Bucket + "/pgbackrest)")
	}

	// Barman cloud utilities + AWS credentials (when enabled) — installed on every
	// node so any node can archive WAL after a failover.
	if frame.UseBarman {
		pr.phase("Installing Barman cloud", 46)
		barmanScript := barmanInstallRHEL
		if debian {
			barmanScript = barmanInstallDebian
		}
		if err := a.runStep(ctx, id, barmanScript, []string{"VER=" + frame.PGVersion}, pr.logln); err != nil {
			return pr.fail("install barman-cloud: %v", err)
		}
		ak := swCfg.AccessKey
		if ak == "" {
			ak = swSec.AccessKey
		}
		region := swCfg.Region
		if region == "" {
			region = seaweedRegion
		}
		home := pgHome(frame.OS)
		// The Docker archive endpoint extracts only into an existing directory (a
		// missing path 404s), so ~/.aws must exist before the credentials/config copies.
		if err := a.runStep(ctx, id, `install -d -m 700 "$HOME/.aws"`, []string{"HOME=" + home}, pr.logln); err != nil {
			return pr.fail("create ~/.aws: %v", err)
		}
		if err := a.engCtx(ctx).CopyFile(ctx, id, home+"/.aws", "credentials", 0o600, []byte(barmanAWSCredentials(ak, swSec.SecretKey))); err != nil {
			return pr.fail("write AWS credentials: %v", err)
		}
		// A TLS endpoint needs its certificates staged before the config that points at
		// them; botocore reads the path at call time, so an absent file is an SSL error
		// on the first WAL segment rather than at deploy.
		caBundle := ""
		if swCfg.TLS {
			bundle := a.seaweedTLSBundle(ctx, st, frame.SeaweedFSNodeID)
			if len(bundle) == 0 {
				pr.logln("warning: the SeaweedFS S3 certificate could not be read — barman-cloud will not trust " + barmanEndpoint(swCfg))
			} else {
				dir, name := splitPath(barmanCABundlePath(frame.OS))
				if err := a.engCtx(ctx).CopyFile(ctx, id, dir, name, 0o644, bundle); err != nil {
					return pr.fail("write S3 CA bundle: %v", err)
				}
				caBundle = barmanCABundlePath(frame.OS)
			}
		}
		if err := a.engCtx(ctx).CopyFile(ctx, id, home+"/.aws", "config", 0o600, []byte(barmanAWSConfig(region, caBundle))); err != nil {
			return pr.fail("write AWS config: %v", err)
		}
		if err := a.runStep(ctx, id, barmanChownScript, []string{"HOME=" + home}, pr.logln); err != nil {
			return pr.fail("fix AWS credential ownership: %v", err)
		}
		pr.logln("Barman cloud installed (S3 → SeaweedFS)")
	}

	// Write repmgr.conf into the canonical PGDG location (per node; node_id +
	// conninfo to itself) — the same file the packaged repmgr service unit reads.
	// The package ships the dir, but create it defensively (CopyFile needs it).
	confDir := pgRepmgrConfDir(major)
	if err := a.runStep(ctx, id, `install -d -m 755 -o postgres -g postgres "$DIR"`, []string{"DIR=" + confDir}, pr.logln); err != nil {
		return pr.fail("create repmgr conf dir: %v", err)
	}
	if err := a.engCtx(ctx).CopyFile(ctx, id, confDir, "repmgr.conf", 0o644, []byte(repmgrConf(nodeID, host, fqdn, frame, sec))); err != nil {
		return pr.fail("write repmgr.conf: %v", err)
	}
	// .pgpass so repmgr can authenticate to peers without prompting.
	home := pgHome(frame.OS)
	if err := a.engCtx(ctx).CopyFile(ctx, id, home, ".pgpass", 0o600, []byte(fmt.Sprintf("*:*:*:%s:%s\n", sec.ReplUser, sec.ReplPassword))); err != nil {
		return pr.fail("write .pgpass: %v", err)
	}
	if err := a.runStep(ctx, id, repmgrConfChownScript, []string{"HOME=" + home, "CONF=" + pgRepmgrConfPath(major)}, pr.logln); err != nil {
		return pr.fail("fix repmgr file ownership: %v", err)
	}
	return nil
}

// repmgrSetupPrimary initialises the primary's data dir, configures postgresql.conf
// + pg_hba (incl. replication + repmgr + optional Barman archiving + TLS), starts
// PostgreSQL, creates the repmgr role + database + superuser password, and runs
// `repmgr primary register`.
func (a *App) repmgrSetupPrimary(ctx context.Context, st Stack, frame designFrame, n designNode, major string, sec pgSecrets, swCfg seaweedConfig, pr *pxcProg) error {
	dep, _ := a.store.GetDeployment(st.ID, n.ID)
	id := dep.ContainerID
	debian := isDebianOS(frame.OS)
	dataDir := pgDataDir(frame.OS, major)
	confDir := pgConfDir(frame.OS, major)
	service := pgServiceName(frame.OS, major)
	domain := envOr("DOMAIN", "example.net")
	fqdn := fqdnOf(stackHostnames(buildDoc(st))[n.ID], domain)
	if fqdn == "." || strings.HasPrefix(fqdn, ".") {
		fqdn = fqdnOf(sanitizeName(n.Label), domain)
	}

	initEnv := []string{"MAJOR=" + major, "BINDIR=" + pgBinDir(frame.OS, major), "DATADIR=" + dataDir}
	if debian {
		initEnv = append(initEnv, "DEBIAN=1")
	}
	if err := a.runStep(ctx, id, pgInitScript, initEnv, pr.logln); err != nil {
		return pr.fail("initdb: %v", err)
	}
	if frame.GenerateCert {
		pr.phase("Issuing certificate", 56)
		if err := a.pgApplyCert(ctx, id, a.intranetContainerID(ctx, st), fqdn, dataDir, frame.CertTTLValue, frame.CertTTLUnit, pr.logln); err != nil {
			return pr.fail("%v", err)
		}
	}
	confEnv := repmgrConfEnv(frame, confDir, dataDir, sec, swCfg)
	if err := a.runStep(ctx, id, repmgrConfigurePrimaryScript, confEnv, pr.logln); err != nil {
		return pr.fail("configure primary: %v", err)
	}
	if err := a.runStep(ctx, id, pgStartScript, []string{"SERVICE=" + service}, pr.logln); err != nil {
		return pr.fail("start PostgreSQL: %v", err)
	}
	// Set the superuser password, then create the repmgr role + database.
	if err := a.runStep(ctx, id, pgSetPasswordScript, []string{"SUPERPW=" + sec.SuperPassword}, pr.logln); err != nil {
		return pr.fail("set superuser password: %v", err)
	}
	if err := a.runStep(ctx, id, repmgrCreateRoleScript, []string{"REPLUSER=" + sec.ReplUser, "REPLPW=" + sec.ReplPassword}, pr.logln); err != nil {
		return pr.fail("create repmgr role/db: %v", err)
	}
	// Before the standbys clone, so they arrive with the extension already in place.
	if err := a.enablePGQueryExtension(ctx, id, pgQuerySourceFor(frame.Type, frame.PGQuerySource, frame.PMMNodeID), "", pr.logln); err != nil {
		return pr.fail("%v", err)
	}
	// pgvector likewise, and fatal here (unlike Patroni's leader): the standbys have not been
	// cloned yet, so failing now stops the cluster before it exists rather than after.
	if frame.PGVector {
		pr.phase("Enabling pgvector", 58)
		if err := a.enablePGVector(ctx, id, "", pr.logln); err != nil {
			return pr.fail("%v", err)
		}
	}
	if err := a.runStep(ctx, id, repmgrPrimaryRegisterScript, []string{"BINDIR=" + pgBinDir(frame.OS, major), "CONF=" + pgRepmgrConfPath(major)}, pr.logln); err != nil {
		return pr.fail("repmgr primary register: %v", err)
	}
	pr.logln("primary registered with repmgr (node " + strconv.Itoa(1) + ")")
	return nil
}

// repmgrConfEnv is the configuration every member runs with — listen_addresses, replication,
// pg_hba, the repmgr preload, archiving, TLS — for repmgrConfigurePrimaryScript.
//
// On EL the configuration lives in the data directory, so `repmgr standby clone` copies the
// primary's and the standbys inherit it: archive_command too, so a member promoted by a
// switchover or a failover is already archiving. On Debian/Ubuntu it lives in
// /etc/postgresql/MAJOR/main, which a clone does not touch — the standbys kept the package's
// defaults (listen_addresses = localhost, no repmgr preload, no pg_hba lines), so nothing could
// reach them, `standby register` failed, and repmgrd could never fail over. repmgrSetupStandby
// applies the same environment there.
func repmgrConfEnv(frame designFrame, confDir, dataDir string, sec pgSecrets, swCfg seaweedConfig) []string {
	env := []string{"CONFDIR=" + confDir, "DATADIR=" + dataDir, "REPLUSER=" + sec.ReplUser}
	if repmgrBackupEngine(frame) == "pgbackrest" {
		env = append(env, "ARCHIVE_CMD="+repmgrPgBackRestArchiveCommand(frame.Label))
	} else if frame.UseBarman {
		env = append(env, "ARCHIVE_CMD="+barmanArchiveCommand(frame.Label, swCfg))
	}
	if frame.GenerateCert {
		env = append(env, "TLS=1")
	}
	env = append(env, "HBALINES="+strings.Join(pgHostAuthLines(frame.PGHostAuth), "\n"))
	// repmgr's own library and, when chosen, pg_stat_statements: one preload line with both.
	qs := pgQuerySourceFor(frame.Type, frame.PGQuerySource, frame.PMMNodeID)
	return append(env, "PRELOAD="+pgPreloadValue([]string{"repmgr"}, qs),
		"QSCONF="+strings.Join(pgQueryConfLines(qs), "\n"))
}

// repmgrSetupStandby clones the standby from the primary, starts PostgreSQL, and runs
// `repmgr standby register`. TLS (if enabled) is re-issued for this node after clone.
func (a *App) repmgrSetupStandby(ctx context.Context, st Stack, frame designFrame, n designNode, major, primaryFQDN string, sec pgSecrets, swCfg seaweedConfig, pr *pxcProg) error {
	dep, _ := a.store.GetDeployment(st.ID, n.ID)
	id := dep.ContainerID
	dataDir := pgDataDir(frame.OS, major)
	service := pgServiceName(frame.OS, major)
	domain := envOr("DOMAIN", "example.net")
	fqdn := fqdnOf(stackHostnames(buildDoc(st))[n.ID], domain)
	if fqdn == "." || strings.HasPrefix(fqdn, ".") {
		fqdn = fqdnOf(sanitizeName(n.Label), domain)
	}

	env := []string{
		"BINDIR=" + pgBinDir(frame.OS, major), "DATADIR=" + dataDir,
		"PRIMARY=" + primaryFQDN, "REPLUSER=" + sec.ReplUser,
		"CONF=" + pgRepmgrConfPath(major),
	}
	if err := a.runStep(ctx, id, repmgrStandbyCloneScript, env, pr.logln); err != nil {
		return pr.fail("repmgr standby clone: %v", err)
	}
	if frame.GenerateCert {
		if err := a.pgApplyCert(ctx, id, a.intranetContainerID(ctx, st), fqdn, dataDir, frame.CertTTLValue, frame.CertTTLUnit, pr.logln); err != nil {
			return pr.fail("%v", err)
		}
	}
	// Debian keeps the configuration outside the data directory the clone just replaced — see
	// repmgrConfEnv. Same settings as the primary, before the standby first starts.
	if isDebianOS(frame.OS) {
		if err := a.runStep(ctx, id, repmgrConfigurePrimaryScript, repmgrConfEnv(frame, pgConfDir(frame.OS, major), dataDir, sec, swCfg), pr.logln); err != nil {
			return pr.fail("configure standby: %v", err)
		}
	}
	pr.phase("Starting standby PostgreSQL", 70)
	if err := a.runStep(ctx, id, pgStartScript, []string{"SERVICE=" + service}, pr.logln); err != nil {
		return pr.fail("start PostgreSQL: %v", err)
	}
	if err := a.runStep(ctx, id, repmgrStandbyRegisterScript, []string{"BINDIR=" + pgBinDir(frame.OS, major), "CONF=" + pgRepmgrConfPath(major)}, pr.logln); err != nil {
		return pr.fail("repmgr standby register: %v", err)
	}
	pr.logln("standby cloned + registered with repmgr")
	return nil
}

// intranetContainerID returns the running Intranet node's container id (for CA reads).
func (a *App) intranetContainerID(ctx context.Context, st Stack) string {
	var doc designDoc
	json.Unmarshal(st.Design, &doc)
	for _, n := range doc.Nodes {
		if n.Type == "intranet" {
			if dep, err := a.store.GetDeployment(st.ID, n.ID); err == nil {
				return dep.ContainerID
			}
		}
	}
	return ""
}

// buildDoc parses the stack design (helper for hostname lookups).
func buildDoc(st Stack) designDoc {
	var doc designDoc
	json.Unmarshal(st.Design, &doc)
	return doc
}

// repmgrPrimaryContainer returns the container id of the current primary (the member
// not in recovery), or "" if none — used for on-demand backups (post-failover safe).
func (a *App) repmgrPrimaryContainer(ctx context.Context, st Stack, frame designFrame, doc designDoc) string {
	for _, n := range doc.Nodes {
		if n.FrameID != frame.ID || n.Type != "repmgr" {
			continue
		}
		dep, err := a.store.GetDeployment(st.ID, n.ID)
		if err != nil || dep.ContainerID == "" || dep.State != DeployRunning {
			continue
		}
		if res, err := a.engCtx(ctx).Exec(ctx, dep.ContainerID, []string{"bash", "-c", repmgrIsPrimaryScript}, nil); err == nil {
			if strings.TrimSpace(res.Stdout) == "primary" {
				return dep.ContainerID
			}
		}
	}
	return ""
}

// handleRepmgrBackup runs an on-demand backup on the current primary of a repmgr frame, with
// whichever engine it was deployed with, or of a streaming replication frame (pgBackRest, its
// only engine). Owner-scoped.
func (a *App) handleRepmgrBackup(w http.ResponseWriter, r *http.Request) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	fid := r.PathValue("fid")
	var doc designDoc
	if json.Unmarshal(st.Design, &doc) != nil {
		writeErr(w, http.StatusInternalServerError, "invalid stack design")
		return
	}
	var frame designFrame
	found := false
	for _, f := range doc.Frames {
		if f.ID == fid && (f.Type == "repmgr" || f.Type == "pgstream") {
			frame, found = f, true
			break
		}
	}
	if !found {
		writeErr(w, http.StatusNotFound, "repmgr or streaming replication cluster not found")
		return
	}
	engine := repmgrBackupEngine(frame)
	if frame.Type == "pgstream" && engine != "pgbackrest" {
		engine = "" // Barman is not something this frame installs, whatever the design says
	}
	if engine == "" {
		writeErr(w, http.StatusBadRequest, "backups are not enabled for this cluster")
		return
	}
	ctx := r.Context()
	cid := a.repmgrPrimaryContainer(ctx, st, frame, doc)
	if frame.Type == "pgstream" {
		cid = a.pgStreamPrimaryContainer(ctx, st, frame, doc)
	}
	if cid == "" {
		writeErr(w, http.StatusConflict, "no running primary found for this cluster")
		return
	}
	// pgBackRest reads the repository out of /etc/pgbackrest/pgbackrest.conf, written at
	// deploy, so the command needs nothing but the stanza — and no SeaweedFS round trip to
	// build it. stanza-create runs first and is a no-op when it already exists, which covers
	// the cluster whose initial backup failed and is being retried from the button.
	if engine == "pgbackrest" {
		env := []string{"STANZA=" + repmgrStanza(frame.Label)}
		if res, err := a.engCtx(ctx).Exec(ctx, cid, []string{"bash", "-c", patroniBackupNowScript}, env); err != nil {
			writeErr(w, http.StatusInternalServerError, "pgBackRest backup failed: "+err.Error())
			return
		} else if res.Code != 0 {
			writeErr(w, http.StatusInternalServerError, "pgBackRest backup failed: "+lastLines(res.Stderr+res.Stdout, 300))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "engine": "pgbackrest"})
		return
	}
	// The SeaweedFS config (bucket/endpoint) is needed to build the backup command.
	swCfg, _, err := a.waitSeaweedBucket(ctx, st.ID, frame.SeaweedFSNodeID, frame.SeaweedFSBucket, 30*time.Second)
	if err != nil {
		writeErr(w, http.StatusConflict, "SeaweedFS backup node is not available")
		return
	}
	// Repair the TLS material before backing up. A cluster deployed before barman-cloud was
	// given a ca_bundle has none, and its WAL archiving is failing for the same reason this
	// backup would — so this is not just about the command below: it puts every member right
	// without a redeploy. Idempotent, and a no-op on a plain-HTTP store.
	a.repmgrEnsureBarmanTLS(ctx, st, frame, doc, swCfg)

	if res, err := a.engCtx(ctx).Exec(ctx, cid, []string{"bash", "-c", barmanBackupScript}, barmanBackupEnv(frame.Label, swCfg)); err != nil {
		writeErr(w, http.StatusInternalServerError, "Barman backup failed: "+err.Error())
		return
	} else if res.Code != 0 {
		writeErr(w, http.StatusInternalServerError, "Barman backup failed: "+lastLines(res.Stderr+res.Stdout, 300))
		return
	}
	a.notifyStack(st.ID, "backup.done", "success", "Backup completed", frame.Label+": Barman cloud backup finished.", "")
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

// repmgrEnsureBarmanTLS stages the S3 CA bundle and rewrites ~postgres/.aws/config on every
// running member of a repmgr frame, so an existing cluster picks up the TLS fix on its next
// backup instead of needing to be rebuilt. Best-effort throughout: this runs on the way to
// doing something else, and the something else reports its own failure.
func (a *App) repmgrEnsureBarmanTLS(ctx context.Context, st Stack, frame designFrame, doc designDoc, sw seaweedConfig) {
	if !sw.TLS {
		return
	}
	bundle := a.seaweedTLSBundle(ctx, st, frame.SeaweedFSNodeID)
	if len(bundle) == 0 {
		return
	}
	region := sw.Region
	if region == "" {
		region = seaweedRegion
	}
	dir, name := splitPath(barmanCABundlePath(frame.OS))
	for _, n := range doc.Nodes {
		if n.FrameID != frame.ID || n.Type != "repmgr" {
			continue
		}
		dep, err := a.store.GetDeployment(st.ID, n.ID)
		if err != nil || dep.ContainerID == "" || dep.State != DeployRunning {
			continue
		}
		if err := a.engCtx(ctx).CopyFile(ctx, dep.ContainerID, dir, name, 0o644, bundle); err != nil {
			continue
		}
		a.engCtx(ctx).CopyFile(ctx, dep.ContainerID, pgHome(frame.OS)+"/.aws", "config", 0o600,
			[]byte(barmanAWSConfig(region, barmanCABundlePath(frame.OS))))
		a.engCtx(ctx).Exec(ctx, dep.ContainerID, []string{"bash", "-c", barmanChownScript}, []string{"HOME=" + pgHome(frame.OS)})
	}
}

// barmanBackupEnv builds the env for the barman-cloud-backup command.
func barmanBackupEnv(label string, sw seaweedConfig) []string {
	return []string{
		"ENDPOINT=" + barmanEndpoint(sw),
		"S3URL=" + barmanS3URL(label, sw),
		"SERVER=" + barmanServer(label),
	}
}

// --------------------------------------------------------------- config files

// pgRepmgrConfDir / pgRepmgrConfPath return the canonical, PGDG-packaged repmgr
// config location: a single per-major file (`/etc/repmgr/<major>/repmgr.conf`) on
// both EL (`repmgr_NN`) and Debian (`postgresql-NN-repmgr`). The packaged service
// unit already reads exactly this path, so we write only here — never the ad-hoc
// `/etc/repmgr.conf`, which left the config split across two places.
func pgRepmgrConfDir(major string) string  { return "/etc/repmgr/" + ppgMajorOf(major) }
func pgRepmgrConfPath(major string) string { return pgRepmgrConfDir(major) + "/repmgr.conf" }

// repmgrConf renders the per-node repmgr config (written to pgRepmgrConfPath).
func repmgrConf(nodeID int, host, fqdn string, frame designFrame, sec pgSecrets) string {
	major := ppgMajorOf(frame.PGMajor)
	bindir := pgBinDir(frame.OS, major)
	conf := pgRepmgrConfPath(major)
	var b strings.Builder
	fmt.Fprintf(&b, "node_id=%d\n", nodeID)
	fmt.Fprintf(&b, "node_name='%s'\n", host)
	fmt.Fprintf(&b, "conninfo='host=%s user=%s dbname=repmgr password=%s connect_timeout=2'\n", fqdn, sec.ReplUser, sec.ReplPassword)
	fmt.Fprintf(&b, "data_directory='%s'\n", pgDataDir(frame.OS, major))
	fmt.Fprintf(&b, "pg_bindir='%s'\n", bindir)
	fmt.Fprintf(&b, "failover='automatic'\n")
	fmt.Fprintf(&b, "promote_command='%s/repmgr standby promote -f %s --log-to-file'\n", bindir, conf)
	fmt.Fprintf(&b, "follow_command='%s/repmgr standby follow -f %s --log-to-file --upstream-node-id=%%n'\n", bindir, conf)
	fmt.Fprintf(&b, "reconnect_attempts=6\n")
	fmt.Fprintf(&b, "reconnect_interval=10\n")
	fmt.Fprintf(&b, "monitoring_history=yes\n")
	// Switchover's two halves. ssh_options is what repmgr appends to the `ssh -o Batchmode=yes
	// … /bin/true` probe it runs before doing anything, and the service_* commands are what it
	// runs in place of its built-in pg_ctl — locally, and on the other node over that same SSH
	// connection. Both are set whatever the cluster size, so a node added to a one-node frame
	// later needs no config change; repmgrssh.go is what makes them usable.
	//
	// pg_ctl is the wrong tool here and silently so: PostgreSQL is a systemd unit on these
	// images, so a `pg_ctl stop` during switchover is undone by systemd restarting the service
	// underneath repmgr, and the demotion appears to hang rather than to fail.
	fmt.Fprintf(&b, "ssh_options='%s'\n", repmgrSSHOptions)
	unit := pgServiceName(frame.OS, major)
	for _, sc := range []struct{ key, verb string }{
		{"service_start_command", "start"},
		{"service_stop_command", "stop"},
		{"service_restart_command", "restart"},
		{"service_reload_command", "reload"},
	} {
		fmt.Fprintf(&b, "%s='sudo /usr/bin/systemctl %s %s'\n", sc.key, sc.verb, unit)
	}
	return b.String()
}

func barmanAWSCredentials(ak, sk string) string {
	return fmt.Sprintf("[default]\naws_access_key_id = %s\naws_secret_access_key = %s\n", ak, sk)
}

// barmanAWSConfig forces path-style S3 addressing (SeaweedFS requires it) and, for a TLS
// endpoint, points botocore at the certificates that validate it.
//
// `ca_bundle` is the whole fix for "SSL validation failed … CERTIFICATE_VERIFY_FAILED" on a
// SeaweedFS node with TLS on. barman-cloud is boto3, and **botocore never reads the system
// trust store** — it verifies against certifi's own bundle — so putting the Intranet CA in
// /etc/pki (which trustIntranetCA does, and which is why psql, curl and pgBackRest are all
// happy) does nothing for it. The bundle this points at carries both certificates a DBCanvas
// SeaweedFS can present: the Intranet CA, for a node with "Use Intranet CA SSL" on, and the
// node's own self-signed S3 certificate, for one without — where there is no CA to trust and
// the leaf has to be the anchor itself.
func barmanAWSConfig(region, caBundle string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[default]\nregion = %s\n", region)
	if caBundle != "" {
		fmt.Fprintf(&b, "ca_bundle = %s\n", caBundle)
	}
	fmt.Fprintf(&b, "s3 =\n    addressing_style = path\n")
	return b.String()
}

// barmanCABundlePath is where that bundle is staged — next to the AWS credentials, because it
// is read by the same postgres user at the same moments (a base backup, and every WAL segment
// the archive_command ships).
func barmanCABundlePath(nodeOS string) string { return pgHome(nodeOS) + "/.aws/dbcanvas-s3-ca.crt" }

// ------------------------------------------------------------------ scripts

// repmgrInstall{RHEL,Debian} install PostgreSQL + repmgr from the PGDG repo. repmgr
// is not packaged in the Percona repo, so the whole repmgr frame uses PGDG (its
// PostgreSQL layout matches Percona's, so the pg.go path helpers still apply).
const repmgrInstallRHEL = pinInstallRHEL + `set -e
dnf -y -q install which >/dev/null 2>&1 || true
if [ -n "$WITH_EPEL" ]; then
  dnf -y -q install "$EPELPKG" >/dev/null 2>&1 || dnf -y -q install epel-release >/dev/null 2>&1 || true
fi
elver=$(rpm -E %rhel)
arch=$(uname -m)
dnf -y -q install "https://download.postgresql.org/pub/repos/yum/reporpms/EL-${elver}-${arch}/pgdg-redhat-repo-latest.noarch.rpm" >/dev/null
# Since pgdg-redhat-repo 42.0-69 the EL9/EL10 repo file builds its URLs as
# rhel-$releasever_major.$releasever_minor. dnf 4.14+ fills those in itself from the release
# package's system-release(releasever_minor) provide and ignores /etc/dnf/vars — and Oracle
# Linux's oraclelinux-release has no such provide, so there the minor is empty, every PGDG URL is
# rhel-9.-x86_64 (or rhel-10.-), a 404, and the install dies on repo metadata. PGDG's own fallback
# only covers older dnf, which has no detect_releasevers and does read /etc/dnf/vars. So when dnf
# detects no minor, the repo file is pointed at the OS's own minor tree (rhel-9.8), which carries
# every release of each major; the major-version tree (rhel-9) now holds only the newest build of
# each, and is the fallback when PGDG publishes no tree for this minor yet or cannot be reached.
# EL8 keeps an older repo file on rhel-$releasever and is untouched.
if /usr/libexec/platform-python -c 'import sys, dnf.rpm; sys.exit(0 if dnf.rpm.detect_releasevers("/")[2] is None else 1)' 2>/dev/null \
   && [ -f /etc/yum.repos.d/pgdg-redhat-all.repo ]; then
  pgdgtree=$(rpm -E %rhel)
  pgdgos=$(. /etc/os-release 2>/dev/null; echo "$VERSION_ID")
  case "$pgdgos" in *.*)
    curl -fsI "https://download.postgresql.org/pub/repos/yum/common/redhat/rhel-${pgdgos}-$(uname -m)/repodata/repomd.xml" >/dev/null 2>&1 && pgdgtree=$pgdgos ;;
  esac
  sed -i "s/\$releasever_major\.\$releasever_minor/${pgdgtree}/g" /etc/yum.repos.d/pgdg-redhat-all.repo
fi
# The OS-bundled postgresql module masks the PGDG packages; disable it first.
dnf -qy module disable postgresql >/dev/null 2>&1 || true
pin_install $PKGS`

const repmgrInstallDebian = pinInstallDebian + `set -e
export DEBIAN_FRONTEND=noninteractive
apt-get install -y -qq curl ca-certificates gnupg lsb-release >/dev/null 2>&1 || { apt-get update -qq >/dev/null; apt-get install -y -qq curl ca-certificates gnupg lsb-release >/dev/null; }
install -d /usr/share/postgresql-common/pgdg
curl -fsSL https://www.postgresql.org/media/keys/ACCC4CF8.asc -o /usr/share/postgresql-common/pgdg/apt.postgresql.org.asc
codename=$(. /etc/os-release; echo "${VERSION_CODENAME}")
echo "deb [signed-by=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc] https://apt.postgresql.org/pub/repos/apt ${codename}-pgdg main" > /etc/apt/sources.list.d/pgdg.list
apt-get update -qq >/dev/null
pin_install $PKGS`

// barmanInstall{RHEL,Debian} install the barman-cloud utilities from the PGDG /
// apt.postgresql.org repos (already added for repmgr), plus boto3 for the aws-s3
// provider. Package naming differs by repo: PGDG's EL/yum repo ships the barman-cloud-*
// binaries in **barman-cli** (there is no barman-cli-cloud there), whereas
// apt.postgresql.org splits them into **barman-cli-cloud**. Debian falls back to barman-cli.
//
// boto3 must be importable by the *interpreter barman-cloud-backup actually runs under*,
// not the system python3. On EL9 PGDG builds barman for python3.12 (system python3 is
// 3.9) and there is no python3.12-boto3 RPM — so a `dnf install python3-boto3` lands in
// 3.9 and `barman-cloud-backup` then dies with "No module named 'botocore'". We derive
// the interpreter from the script shebang, pip-install boto3 into it (python3.12-pip is
// in AppStream), and verify against that interpreter. (Installing only boto3 into the
// otherwise-empty 3.12 site avoids the ResolutionImpossible that the full barman[cloud]
// pip route hit against 3.9's dnf-managed barman.)
const barmanInstallRHEL = pinInstallRHEL + `set -e
# pin_install, so barman's dependencies cannot pull this node's PostgreSQL up a minor.
pin_install barman-cli >/dev/null
BCB="$(command -v barman-cloud-backup)" || { echo "barman-cloud-backup not on PATH after install"; exit 1; }
PYINT="$(head -1 "$BCB" | sed 's|^#!||; s| .*||')"
[ -x "$PYINT" ] || PYINT=/usr/bin/python3
PYVER="$(basename "$PYINT")"
if ! "$PYINT" -c 'import botocore' >/dev/null 2>&1; then
  dnf -y -q install "${PYVER}-pip" >/dev/null 2>&1 || true
  "$PYINT" -m pip install --quiet --upgrade boto3 >/dev/null 2>&1 || dnf -y -q install python3-boto3 >/dev/null 2>&1 || true
fi
"$PYINT" -c 'import boto3, botocore' >/dev/null 2>&1 || { echo "boto3/botocore not importable under $PYINT (barman-cloud needs it for the aws-s3 provider)"; exit 1; }`

const barmanInstallDebian = pinInstallDebian + `set -e
export DEBIAN_FRONTEND=noninteractive
pin_install barman-cli-cloud python3-boto3 >/dev/null 2>&1 || { apt-get update -qq >/dev/null; pin_install barman-cli-cloud python3-boto3 >/dev/null 2>&1 || pin_install barman-cli python3-boto3 >/dev/null; }
BCB="$(command -v barman-cloud-backup)" || { echo "barman-cloud-backup not on PATH after install"; exit 1; }
# Verify boto3 against the interpreter barman actually uses (its shebang), not whichever
# python3 happens to be first on PATH.
PYINT="$(head -1 "$BCB" | sed 's|^#!||; s| .*||')"
[ -x "$PYINT" ] || PYINT=/usr/bin/python3
"$PYINT" -c 'import boto3, botocore' >/dev/null 2>&1 || { echo "boto3/botocore not importable under $PYINT (barman-cloud needs it for the aws-s3 provider)"; exit 1; }`

// barmanChownScript fixes ownership of the staged AWS credentials (postgres reads them).
const barmanChownScript = `set -e
chown -R postgres:postgres "$HOME/.aws"
chmod 700 "$HOME/.aws"; chmod 600 "$HOME/.aws/"* 2>/dev/null || true`

// repmgrConfChownScript makes repmgr.conf + .pgpass readable by postgres.
const repmgrConfChownScript = `set -e
chown postgres:postgres "$CONF" 2>/dev/null || true
chown postgres:postgres "$HOME/.pgpass" 2>/dev/null || true
chmod 600 "$HOME/.pgpass" 2>/dev/null || true`

// repmgrConfigurePrimaryScript appends the replication/repmgr settings (and optional
// Barman archiving + TLS) to the primary's postgresql.conf and pg_hba.conf.
const repmgrConfigurePrimaryScript = `set -e
CONF="$CONFDIR/postgresql.conf"
HBA="$CONFDIR/pg_hba.conf"
[ -f "$CONF" ] || { echo "postgresql.conf not found at $CONF"; exit 1; }
{
  echo ""
  echo "# --- dbcanvas repmgr ---"
  echo "listen_addresses = '*'"
  echo "port = 5432"
  echo "password_encryption = scram-sha-256"
  echo "wal_level = replica"
  echo "max_wal_senders = 10"
  echo "max_replication_slots = 10"
  echo "wal_keep_size = 512MB"
  echo "hot_standby = on"
  # pg_rewind needs this (or data checksums) to rewind a former primary so it can rejoin after a
  # switchover or failover. On Debian the package creates the cluster without checksums, so
  # without it every diverged member needed a full re-clone: "pg_rewind cannot be used".
  echo "wal_log_hints = on"
  echo "shared_preload_libraries = '${PRELOAD:-repmgr}'"
} >> "$CONF"
# pg_stat_statements settings, when it is enabled (its library is in PRELOAD above).
[ -z "$QSCONF" ] || printf '%s\n' "$QSCONF" >> "$CONF"
if [ -n "$ARCHIVE_CMD" ]; then
  echo "archive_mode = on" >> "$CONF"
  echo "archive_command = '$ARCHIVE_CMD'" >> "$CONF"
fi
if [ -n "$TLS" ]; then
  {
    echo "ssl = on"
    echo "ssl_cert_file = '$DATADIR/server.crt'"
    echo "ssl_key_file = '$DATADIR/server.key'"
    echo "ssl_ca_file = '$DATADIR/ca.crt'"
  } >> "$CONF"
fi
grep -q "dbcanvas-repmgr" "$HBA" 2>/dev/null || {
  {
    echo "# dbcanvas-repmgr"
    echo "local replication $REPLUSER trust"
    echo "host replication $REPLUSER 0.0.0.0/0 scram-sha-256"
    echo "host replication $REPLUSER ::/0 scram-sha-256"
    echo "local repmgr $REPLUSER trust"
    echo "host repmgr $REPLUSER 0.0.0.0/0 scram-sha-256"
    # repmgr's own replication and metadata connections keep their password rules
    # above; only the client rule is the operator's to choose.
    printf '%s\n' "$HBALINES"
  } >> "$HBA"
}
chown -R postgres:postgres "$CONFDIR" 2>/dev/null || true`

// repmgrCreateRoleScript creates the repmgr superuser/replication role + database.
const repmgrCreateRoleScript = `set -e
printf '%s\n' "CREATE ROLE \"$REPLUSER\" WITH LOGIN SUPERUSER REPLICATION PASSWORD :'pw';" \
  | runuser -u postgres -- psql -v ON_ERROR_STOP=0 -v pw="$REPLPW" 2>&1 | grep -viE 'already exists' || true
printf '%s\n' "ALTER ROLE \"$REPLUSER\" WITH PASSWORD :'pw';" \
  | runuser -u postgres -- psql -v ON_ERROR_STOP=1 -v pw="$REPLPW"
runuser -u postgres -- psql -v ON_ERROR_STOP=0 -c "CREATE DATABASE repmgr OWNER \"$REPLUSER\";" 2>&1 | grep -viE 'already exists' || true
runuser -u postgres -- psql -v ON_ERROR_STOP=1 -c "ALTER ROLE \"$REPLUSER\" SET search_path TO repmgr, public;"`

// repmgrPrimaryRegisterScript registers the primary with repmgr (idempotent via -F).
const repmgrPrimaryRegisterScript = `set -eo pipefail
runuser -u postgres -- "$BINDIR/repmgr" -f "$CONF" primary register -F 2>&1 | tail -20`

// The three repmgr steps below end in "| tail" to keep the log short, so they run with pipefail:
// without it the step's status was tail's, and a standby that failed to register (or to clone)
// was reported as done — on Ubuntu every standby was, while repmgr knew of none of them.

// repmgrStandbyCloneScript clones the standby from the primary then prepares to start.
const repmgrStandbyCloneScript = `set -eo pipefail
install -d -m 700 -o postgres -g postgres "$DATADIR"
find "$DATADIR" -mindepth 1 -delete 2>/dev/null || true
runuser -u postgres -- "$BINDIR/repmgr" -h "$PRIMARY" -U "$REPLUSER" -d repmgr -f "$CONF" standby clone --fast-checkpoint -F 2>&1 | tail -30`

// repmgrStandbyRegisterScript registers the standby after it is streaming.
const repmgrStandbyRegisterScript = `set -eo pipefail
runuser -u postgres -- "$BINDIR/repmgr" -f "$CONF" standby register -F 2>&1 | tail -20`

// repmgrdStartScript enables + starts repmgrd (automatic failover) via the
// PGDG-packaged service unit, so it is boot-persistent alongside PostgreSQL.
//
// We deliberately do NOT hand-roll a unit: repmgrd forks to daemonize, so a
// naive Type=simple unit's ExecStart exits 0 immediately and systemd marks the
// service dead (failover silently off). The packaged unit is Type=forking with a
// pidfile and already reads $CONF (/etc/repmgr/<major>/repmgr.conf): on EL it is
// `repmgr-<major>.service`; on Debian it is `repmgrd`, driven by /etc/default/repmgrd — an
// /etc/init.d script there, not a native unit, which systemd wraps as repmgrd.service (Ubuntu
// 24.04). We enable whichever exists, and start it as a separate step.
const repmgrdStartScript = `set -e
# Remove any stale hand-rolled unit from an older build (Debian's packaged unit
# lives under /lib, so this only clears our old override).
rm -f /etc/systemd/system/repmgrd.service 2>/dev/null || true
if [ -f /etc/default/repmgrd ]; then
  # Debian: the packaged repmgrd.service is gated on this file.
  if grep -q '^#*REPMGRD_ENABLED=' /etc/default/repmgrd; then
    sed -i 's|^#*REPMGRD_ENABLED=.*|REPMGRD_ENABLED=yes|' /etc/default/repmgrd
  else
    echo 'REPMGRD_ENABLED=yes' >> /etc/default/repmgrd
  fi
  if grep -q '^#*REPMGRD_CONF=' /etc/default/repmgrd; then
    sed -i "s|^#*REPMGRD_CONF=.*|REPMGRD_CONF=\"$CONF\"|" /etc/default/repmgrd
  else
    echo "REPMGRD_CONF=\"$CONF\"" >> /etc/default/repmgrd
  fi
fi
if systemctl list-unit-files | grep -q "^repmgr-${MAJOR}\.service"; then
  SVC="repmgr-${MAJOR}"
elif systemctl list-unit-files | grep -q "^repmgrd\.service"; then
  SVC="repmgrd"
else
  echo "no packaged repmgr service unit found"; exit 1
fi
systemctl daemon-reload
systemctl reset-failed "$SVC" 2>/dev/null || true
# enable and start separately: on Debian/Ubuntu repmgrd is a SysV init script that systemd wraps,
# and for those "enable --now" registers the script, exits 0 — and starts nothing.
systemctl enable "$SVC" >/dev/null 2>&1 || true
systemctl start "$SVC"
sleep 3
systemctl is-active --quiet "$SVC" || { echo "$SVC failed to start:"; journalctl -u "$SVC" --no-pager 2>/dev/null | tail -20; exit 1; }
echo "$SVC enabled + running (boot-persistent)"`

// repmgrIsPrimaryScript prints "primary" when this node's PostgreSQL is not in recovery.
const repmgrIsPrimaryScript = `R=$(runuser -u postgres -- psql -tAc 'SELECT pg_is_in_recovery()' 2>/dev/null)
[ "$R" = "f" ] && echo primary || true`

// barmanBackupScript runs a barman-cloud base backup to the SeaweedFS S3 store as
// the postgres user (AWS creds come from ~postgres/.aws).
const barmanBackupScript = `set -e
runuser -u postgres -- barman-cloud-backup --cloud-provider aws-s3 --endpoint-url "$ENDPOINT" "$S3URL" "$SERVER"`
