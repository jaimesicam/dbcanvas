package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PS MongoDB Sharded Cluster frame (Type=="psmdb"): a fixed-topology Percona Server
// for MongoDB sharded cluster — 3 shards, each a 3-node replica set (9 mongod), a
// 3-node config-server replica set (3 mongod), and 1 mongos query router (the
// "mongosh" node). Internal auth is via a shared keyFile; an `admin` root user is
// created on the config replica set and used (through mongos) to add the shards.

const (
	mongoPort      = 27017
	mongoCfgRS     = "cfg"
	mongoKeyFile   = "/etc/mongo.keyFile"
	mongoDataDir   = "/var/lib/mongo"
	mongoLogDir    = "/var/log/mongo"
	mongoRunDir    = "/var/run/mongodb"
	mongodConf     = "/etc/mongod.conf"
	mongosConf     = "/etc/mongos.conf"
	mongosUnitPath = "/etc/systemd/system/mongos.service"
)

// mongoConfig is the per-node profile stored on each deployment.
type mongoConfig struct {
	// Distribution is whose build the node runs ("" Percona; see distribution.go).
	Distribution string `json:"distribution,omitempty"`
	Cluster      string `json:"cluster"`
	Image        string `json:"image"`
	OS           string `json:"os"`
	Arch         string `json:"arch"`
	Role         string `json:"role"`    // "shard" | "config" | "mongos"
	Shard        int    `json:"shard"`   // shard index for role=="shard"
	ReplSet      string `json:"replSet"` // replica-set name (cfg / rs0 / rs1 / ...)
	Hostname     string `json:"hostname"`
	FQDN         string `json:"fqdn"`
	PSMDBMajor   string `json:"psmdbMajor"`
	Version      string `json:"version"`
	MongosPort   int    `json:"mongosPort"` // host-published mongos port (mongos node, 0 if unpublished)
	ExportPort   int    `json:"exportPort"` // host-published 27017 for a member/standalone (0 if unpublished)
	ConfigDB     string `json:"configDB"`   // configDB connection string (mongos)
	GenerateCert bool   `json:"generateCert"`
	TLS          bool   `json:"tls,omitempty"` // net.tls enabled at deploy (preferTLS) with the GenerateCert cert
	UseProxy     bool   `json:"useProxy"`
	MonitoredBy  string `json:"monitoredBy"`
	Ports        []int  `json:"ports"`
	EnablePBM    bool   `json:"enablePBM"`  // Percona Backup for MongoDB → SeaweedFS S3
	BackupRepo   string `json:"backupRepo"` // e.g. "PBM → SeaweedFS S3 (bucket/prefix)" when enabled
	// Keycloak OIDC (the standalone psm node, and the members of a psmrs or psmdb frame).
	OIDCEnabled      bool   `json:"oidcEnabled"`
	OIDCIssuer       string `json:"oidcIssuer"`   // https://<keycloak-fqdn>:8443/realms/<realm>
	OIDCClientID     string `json:"oidcClientId"` // == audience
	OIDCRealm        string `json:"oidcRealm"`
	OIDCAuthClaim    string `json:"oidcAuthClaim"` // group claim (when useAuthorizationClaim)
	OIDCUseAuthClaim bool   `json:"oidcUseAuthClaim"`
	OIDCSampleUsers  string `json:"oidcSampleUsers"` // sample Keycloak users created (for the manager)
	// OIDCLoginFQDN is the host a Keycloak login connects to when it is not this node: the
	// mongos router, on a sharded cluster's members.
	OIDCLoginFQDN string `json:"oidcLoginFqdn,omitempty"`
	// Data-at-rest encryption keyed by an OpenBao node (the standalone psm node, and the mongod
	// members of a psmrs or psmdb frame; see dbvault.go).
	Vault vaultInfo `json:"vault"`
	// LDAP and Kerberos logins as deployed (dbauth.go, mongoclusterauth.go). Written with
	// persistDirAuth; carried here so a rewrite of this struct keeps it.
	DirAuth *dirAuthInfo `json:"dirAuth,omitempty"`
	// Vector search (psmrs / psmdb frames with VectorSearch on; see mongosearch.go).
	// SearchHost is the mongot this member's mongod forwards $search/$vectorSearch to
	// (host:27028); MongotHere is set on the member that runs it.
	VectorSearch bool   `json:"vectorSearch,omitempty"`
	SearchHost   string `json:"searchHost,omitempty"`
	MongotHere   bool   `json:"mongotHere,omitempty"`
	// BigHolePort is the host port the Big Hole FTDC viewer is published on (bighole.go);
	// 0 when it is not installed.
	BigHolePort int `json:"bigHolePort,omitempty"`
}

// mongoSecrets holds the cluster admin credentials and the shared internal-auth
// keyFile (same bytes on every member). KeyFile is never surfaced in the UI.
type mongoSecrets struct {
	AdminUser     string `json:"adminUser"`
	AdminPassword string `json:"adminPassword"`
	KeyFile       string `json:"keyFile"`
	PMMUser       string `json:"pmmUser"`     // MongoDB user PMM uses to scrape metrics
	PMMPassword   string `json:"pmmPassword"` // its password (stable across redeploys)
	PBMUser       string `json:"pbmUser"`     // MongoDB user Percona Backup for MongoDB uses
	PBMPassword   string `json:"pbmPassword"` // its password (stable across redeploys)
	// The two MClusterAdmin accounts, when the node/frame asked for them
	// (MCACredentials). Empty when it did not — nothing is created, so nothing is
	// stored. The passwords are the panel's, not generated here.
	MCAUser             string `json:"mcaUser"`
	MCAPassword         string `json:"mcaPassword"`
	MCAReadOnlyUser     string `json:"mcaReadonlyUser"`
	MCAReadOnlyPassword string `json:"mcaReadonlyPassword"`
	// Password for the sample Keycloak OIDC users created at deploy (lab convenience).
	OIDCSamplePassword string `json:"oidcSamplePassword"`
	// The searchCoordinator account mongot authenticates as (vector search only). Kept
	// across redeploys like the PBM password, since mongot's password file must match.
	SearchUser     string `json:"searchUser,omitempty"`
	SearchPassword string `json:"searchPassword,omitempty"`
}

// psmdbRepo maps a major series to its percona-release repository name.
func psmdbRepo(major string) string {
	switch strings.TrimSpace(major) {
	case "6.0", "6":
		return "psmdb-60"
	case "7.0", "7":
		return "psmdb-70"
	case "8.3":
		// The series Percona Search for MongoDB (mongot) needs — see mongosearch.go.
		// Without its own case it fell to the default and quietly installed 8.0.
		return "psmdb-83"
	default:
		return "psmdb-80"
	}
}

// shardRS returns the replica-set name for shard index i.
func shardRS(i int) string { return fmt.Sprintf("rs%d", i) }

// genKeyFile returns 756 random bytes, base64-encoded (a valid MongoDB keyFile).
func genKeyFile() string {
	b := make([]byte, 756)
	rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

// provisionMongoDBFrame brings up the whole sharded cluster: install + base config
// per member (parallel), initiate the config and shard replica sets, create the
// admin user, then start mongos and add the shards.
func (a *App) provisionMongoDBFrame(st Stack, frame designFrame, doc designDoc) {
	domain := envOr("DOMAIN", "example.net")
	hosts := stackHostnames(doc)

	// Partition members by role.
	var config []designNode
	shards := map[int][]designNode{}
	var mongos *designNode
	for _, n := range doc.Nodes {
		if n.FrameID != frame.ID || n.Type != "psmdb" {
			continue
		}
		switch n.Role {
		case "config":
			config = append(config, n)
		case "mongos":
			m := n
			mongos = &m
		default: // "shard"
			shards[n.Shard] = append(shards[n.Shard], n)
		}
	}
	byLabel := func(s []designNode) { sort.Slice(s, func(i, j int) bool { return s[i].Label < s[j].Label }) }
	byLabel(config)
	var shardIdx []int
	for i := range shards {
		byLabel(shards[i])
		shardIdx = append(shardIdx, i)
	}
	sort.Ints(shardIdx)
	if len(config) == 0 || mongos == nil || len(shardIdx) == 0 {
		log.Printf("stack %d psmdb %s: incomplete topology (config=%d shards=%d mongos=%v)", st.ID, frame.Label, len(config), len(shardIdx), mongos != nil)
		return
	}

	// All members, in a stable order (config, shards, mongos).
	var members []designNode
	members = append(members, config...)
	for _, i := range shardIdx {
		members = append(members, shards[i]...)
	}
	members = append(members, *mongos)

	// The admin password comes from the node passwords (re-read on every deploy). The internal
	// keyFile + PMM/PBM passwords are non-canvas secrets, still reused across
	// redeploys. The MClusterAdmin ones are neither: they are canvas fields on the
	// panel node, so they are re-read every time like the admin password.
	admin := envOr("MONGODB_ADMIN_PASSWORD", "admin_password")
	keyFile := ""
	pmmPass := ""
	pbmPass := ""
	searchPass := ""
	for _, n := range members {
		if dep, err := a.store.GetDeployment(st.ID, n.ID); err == nil && len(dep.Secrets) > 0 {
			var s mongoSecrets
			if json.Unmarshal(dep.Secrets, &s) == nil {
				if s.KeyFile != "" {
					keyFile = s.KeyFile
				}
				if s.PMMPassword != "" {
					pmmPass = s.PMMPassword
				}
				if s.PBMPassword != "" {
					pbmPass = s.PBMPassword
				}
				if s.SearchPassword != "" {
					searchPass = s.SearchPassword
				}
			}
		}
	}
	if keyFile == "" {
		keyFile = genKeyFile()
	}
	if pmmPass == "" {
		pmmPass = envOr("PMM_PASSWORD", "pmm_password")
	}
	if pbmPass == "" {
		pbmPass = genSecret("MongoPBM!")
	}
	sec := mongoSecrets{AdminUser: "admin", AdminPassword: admin, KeyFile: keyFile, PMMUser: "pmm", PMMPassword: pmmPass, PBMUser: "pbm", PBMPassword: pbmPass}
	if frame.VectorSearch {
		if searchPass == "" {
			searchPass = genSecret("Mongot")
		}
		sec.SearchUser, sec.SearchPassword = mongoSearchUser, searchPass
	}
	mcaAdminPW, mcaROPW := mcaPasswordsFor(doc, frame.ID)
	mcaSecretsFor(&sec, frame.MCACredentials, mcaAdminPW, mcaROPW)
	// Keycloak OIDC: the issuer as designed (confirmed against the running Keycloak below)
	// and the sample users' password, for the members' Keycloak SSO tab.
	oidcIssuer := mongoFrameOIDCIssuer(frame, doc, hosts, domain)
	oidcRealm, oidcClientID, oidcAuthClaim := mongoFrameOIDCDefaults(frame)
	if frame.EnableOIDC {
		sec.OIDCSamplePassword = keycloakUserPassword()
	}
	// Cluster members and the mongos router are told to advertise SCRAM-SHA-256 when
	// those accounts exist. A frame with directory logins renders its own block, which
	// names both SCRAM mechanisms and is used instead (paramsOf below).
	mcaParams := mongoMCASetParams(frame.MCACredentials, false, false)
	secJSON, _ := json.Marshal(sec)

	image := pxcImage(frame.OS, frame.OSVersion, frame.Arch)
	major := frame.PSMDBMajor
	if major == "" {
		major = "8.0"
	}
	pbmRepo := ""
	if frame.EnablePBM {
		pbmRepo = "PBM → SeaweedFS S3"
	}

	// configDB connection string for mongos: cfg/host1:27017,host2:27017,host3:27017
	var cfgHosts []string
	for _, n := range config {
		cfgHosts = append(cfgHosts, fmt.Sprintf("%s:%d", fqdnOf(hosts[n.ID], domain), mongoPort))
	}
	configDB := mongoCfgRS + "/" + strings.Join(cfgHosts, ",")

	monitoredBy := ""
	if frame.PMMNodeID != "" {
		for _, n := range doc.Nodes {
			if n.ID == frame.PMMNodeID {
				monitoredBy = fqdnOf(hosts[n.ID], domain)
			}
		}
	}

	// Vector search: one mongot per shard, on the shard's first member; each shard's
	// mongod points at its own, and mongos at shard 0's (the operator's choice — index
	// management through the router only has to reach *a* mongot, which forwards the
	// rest through mongod). The config servers hold no searchable data and get none.
	searchAddrOf := map[int]string{}
	if frame.VectorSearch {
		for _, i := range shardIdx {
			searchAddrOf[i] = fmt.Sprintf("%s:%d", fqdnOf(hosts[shards[i][0].ID], domain), mongotGRPCPort)
		}
	}
	// fa is the frame's logins, resolved once the Intranet is up (below); a
	// member's own block then replaces the SCRAM-only one, which it already includes.
	var fa *mongoFrameAuth
	paramsOf := func(n designNode) string {
		base := mcaParams
		if p := fa.setParams(n.ID); p != "" {
			base = p
		}
		if !frame.VectorSearch {
			return base
		}
		switch n.Role {
		case "config":
			return base
		case "mongos":
			return mergeSetParams(base, mongoSearchSetParams(searchAddrOf[shardIdx[0]]))
		default:
			return mergeSetParams(base, mongoSearchSetParams(searchAddrOf[n.Shard]))
		}
	}

	replSetOf := func(n designNode) string {
		switch n.Role {
		case "config":
			return mongoCfgRS
		case "mongos":
			return ""
		default:
			return shardRS(n.Shard)
		}
	}

	// Record every member as pending with its profile.
	for _, n := range members {
		host := hosts[n.ID]
		cfg := mongoConfig{
			Distribution: frame.Distribution, Cluster: frame.Label, Image: image, OS: frame.OS, Arch: archOr(frame.Arch),
			Role: n.Role, Shard: n.Shard, ReplSet: replSetOf(n), Hostname: host, FQDN: fqdnOf(host, domain),
			PSMDBMajor: major, Version: frame.PSMDBVersion, ConfigDB: configDB,
			GenerateCert: frame.GenerateCert, TLS: mongoTLSOn(frame), UseProxy: frame.UseProxy, MonitoredBy: monitoredBy,
			EnablePBM: frame.EnablePBM, BackupRepo: pbmRepo,
			Ports: []int{mongoPort},
		}
		if frame.EnableOIDC {
			cfg.OIDCEnabled, cfg.OIDCIssuer, cfg.OIDCClientID, cfg.OIDCRealm = true, oidcIssuer, oidcClientID, oidcRealm
			cfg.OIDCAuthClaim, cfg.OIDCUseAuthClaim, cfg.OIDCSampleUsers = oidcAuthClaim, frame.OIDCUseAuthClaim, mongoOIDCSampleUsers
			// Users are the cluster's, kept on the config replica set: log in through the router.
			cfg.OIDCLoginFQDN = fqdnOf(hosts[mongos.ID], domain)
		}
		if frame.VectorSearch && n.Role != "config" {
			cfg.VectorSearch = true
			if n.Role == "mongos" {
				cfg.SearchHost = searchAddrOf[shardIdx[0]]
			} else {
				cfg.SearchHost = searchAddrOf[n.Shard]
				if cfg.MongotHere = n.ID == shards[n.Shard][0].ID; cfg.MongotHere {
					cfg.Ports = append(cfg.Ports, mongotGRPCPort, mongotHealthPort, mongotMetricsPort)
				}
			}
		}
		cfgJSON, _ := json.Marshal(cfg)
		a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, State: DeployPending, Config: cfgJSON, Secrets: secJSON})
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
		failAll := func(format string, args ...any) {
			for _, n := range members {
				progs[n.ID].fail(format, args...)
			}
		}
		intranetID, intranetIP, werr := a.waitIntranet(ctx, st.ID, doc, deployTimeout())
		if werr != nil {
			failAll("%v", werr)
			return
		}

		// Logins: the directory, a keytab per member and the Keycloak issuer, before any
		// member starts.
		var aerr error
		if fa, aerr = a.resolveMongoFrameAuth(ctx, st, frame, doc, members, hosts, domain, progs[config[0].ID].logln); aerr != nil {
			failAll("authentication: %v", aerr)
			return
		}
		// Encryption at rest: a mount and a token per mongod member, before any starts.
		vaults, verr := a.prepareMongoFrameVault(ctx, st, frame, members, hosts, progs)
		if verr != nil {
			failAll("configure encryption at rest: %v", verr)
			return
		}

		// ---- Phase 1 (parallel): container + install + keyFile + config + start mongod ----
		var wg sync.WaitGroup
		var mu sync.Mutex
		failed := false
		for _, n := range members {
			wg.Add(1)
			go func(n designNode) {
				defer wg.Done()
				if err := a.mongoPrepareNode(ctx, st, frame, n, hosts[n.ID], image, major, replSetOf(n), configDB, intranetID, intranetIP, domain, paramsOf(n), sec, vaults[n.ID], fa.member(n.ID), progs[n.ID]); err != nil {
					mu.Lock()
					failed = true
					mu.Unlock()
				}
			}(n)
		}
		wg.Wait()
		if failed {
			return
		}
		a.reconcileStackDNS(ctx, st.ID)

		// ---- Phase 2: initiate replica sets (config first, then each shard) ----
		if err := a.mongoInitReplicaSet(ctx, st, mongoCfgRS, config, hosts, domain, "configsvr", progs); err != nil {
			return
		}
		// Create the admin user on the config RS primary (replicates within the RS;
		// reachable cluster-wide through mongos).
		if err := a.mongoCreateAdmin(ctx, st, config[0], sec, progs[config[0].ID]); err != nil {
			return
		}
		for _, i := range shardIdx {
			if err := a.mongoInitReplicaSet(ctx, st, shardRS(i), shards[i], hosts, domain, "shardsvr", progs); err != nil {
				return
			}
		}

		// ---- Phase 3: start mongos + add the shards ----
		mpr := progs[mongos.ID]
		mpr.phase("Starting mongos router", 80)
		mongosSec := ""
		if m := fa.member(mongos.ID); m != nil {
			mongosSec = m.Security
		}
		if err := a.mongoStartMongos(ctx, st, *mongos, configDB, paramsOf(*mongos), mongosSec, mongoTLSOn(frame), progs[mongos.ID]); err != nil {
			return
		}
		var shardSpecs []string
		for _, i := range shardIdx {
			var hs []string
			for _, n := range shards[i] {
				hs = append(hs, fmt.Sprintf("%s:%d", fqdnOf(hosts[n.ID], domain), mongoPort))
			}
			shardSpecs = append(shardSpecs, shardRS(i)+"/"+strings.Join(hs, ","))
		}
		if err := a.mongoAddShards(ctx, st, *mongos, sec, shardSpecs, progs[mongos.ID]); err != nil {
			return
		}

		// ---- MClusterAdmin: the accounts go on the config replica set AND on every
		// shard. mongos reads users from the config RS, which covers everything that
		// talks to the router — but the panel also connects straight to each shard
		// for its per-shard views, and a shard replica set keeps its own users.
		for _, h := range mcaShardedAccountHosts(config, shards, shardIdx) {
			a.mongoEnsureMCAUsers(ctx, st, h, sec, progs[h.ID])
		}

		// ---- The administrator on every shard too, for connections made straight to one (the
		// Database Explorer opens each member).
		for _, i := range shardIdx {
			a.perfSimShardAccounts(ctx, st, shards[i], major, sec.AdminUser, sec.AdminPassword, progs[shards[i][0].ID])
		}

		// ---- Keycloak OIDC: the roles (or sample users) where the cluster keeps its users,
		// and on each shard for connections made straight to it; then Keycloak itself.
		a.applyMongoFrameOIDC(ctx, st, fa, mcaShardedAccountHosts(config, shards, shardIdx), sec, domain, progs)

		// ---- Vector search: the mongot account where each mongot authenticates — every
		// shard's own replica set (it tails that shard's change stream) and the config
		// RS (its router connection logs in through mongos, which reads users from
		// there) — then one mongot per shard, in parallel since each is a 290 MB install.
		if frame.VectorSearch {
			for _, h := range mcaShardedAccountHosts(config, shards, shardIdx) {
				if err := a.mongoEnsureSearchUser(ctx, st, h, sec, progs[h.ID]); err != nil {
					failAll("vector search: %v", err)
					return
				}
			}
			router := []string{fmt.Sprintf("%s:%d", fqdnOf(hosts[mongos.ID], domain), mongoPort)}
			var swg sync.WaitGroup
			var smu sync.Mutex
			var serr error
			for _, i := range shardIdx {
				var rsHosts []string
				for _, n := range shards[i] {
					rsHosts = append(rsHosts, fmt.Sprintf("%s:%d", fqdnOf(hosts[n.ID], domain), mongoPort))
				}
				swg.Add(1)
				go func(h designNode, rsHosts []string) {
					defer swg.Done()
					if err := a.mongoSetupSearch(ctx, st, frame, h, rsHosts, router, sec, progs[h.ID]); err != nil {
						smu.Lock()
						serr = err
						smu.Unlock()
					}
				}(shards[i][0], rsHosts)
			}
			swg.Wait()
			if serr != nil {
				failAll("vector search: %v", serr)
				return
			}
			a.mongoProbeSearch(ctx, a.depContainer(st.ID, mongos.ID), sec, progs[mongos.ID].logln)
		}

		// ---- PMM: create the monitoring user + register each node (when a running
		// PMM node is selected). The pmm user goes on the config RS (admin auth) and
		// each shard RS (shards have no admin → created via the localhost exception).
		if pmmFQDN, pmmUser, pmmPass, ok := a.mongoWaitPMM(st, doc, frame.PMMNodeID, deployTimeout()); ok {
			a.mongoEnsurePMMUser(ctx, st, config[0], major, sec, progs[config[0].ID])
			for _, i := range shardIdx {
				a.mongoEnsurePMMUser(ctx, st, shards[i][0], major, sec, progs[shards[i][0].ID])
			}
			for _, n := range members {
				a.mongoRegisterPMM(ctx, st, n, frame.OS, pmmFQDN, pmmUser, pmmPass, frame.Label, sec, progs[n.ID])
			}
		}

		// ---- Percona Backup for MongoDB: configure pbm-agent on every mongod member
		// + register the SeaweedFS S3 store (best-effort; the cluster stays up if it
		// fails). The PBM user goes on the config RS (admin auth) + each shard RS
		// (localhost-exception path). Storage is set once, from a config server.
		if frame.EnablePBM {
			pr := progs[config[0].ID]
			pr.phase("Configuring Percona Backup for MongoDB", 96)
			if swCfg, swSec, err := a.waitSeaweedBucket(ctx, st.ID, frame.SeaweedFSNodeID, frame.SeaweedFSBucket, deployTimeout()); err != nil {
				pr.logln("PBM setup skipped: " + err.Error())
			} else {
				a.mongoEnsurePBMUser(ctx, st, config[0], sec, progs[config[0].ID])
				for _, i := range shardIdx {
					a.mongoEnsurePBMUser(ctx, st, shards[i][0], sec, progs[shards[i][0].ID])
				}
				for _, n := range config {
					a.mongoSetupPBMAgent(ctx, st, n, frame.OS, sec, progs[n.ID])
				}
				for _, i := range shardIdx {
					for _, n := range shards[i] {
						a.mongoSetupPBMAgent(ctx, st, n, frame.OS, sec, progs[n.ID])
					}
				}
				a.mongoConfigurePBMStorage(ctx, st, config[0], frame, swCfg, swSec, sec, progs[config[0].ID])
			}
		}

		// ---- Phase 4: finalize ----
		for _, n := range members {
			pr := progs[n.ID]
			if fa.dirOn() {
				// Accounts are created, and used, through the router: mongos keeps them on
				// the config replica set, which a direct connection to a shard does not read.
				router := fqdnOf(hosts[mongos.ID], domain)
				a.persistDirAuth(st, n.ID, fa.info(router, "mongos", router))
			}
			pr.phase("Running", 100)
			pr.p.Message = "provisioned"
			pr.save()
			a.store.SetDeploymentState(st.ID, n.ID, DeployRunning)
		}
		a.reconcileStackDNS(ctx, st.ID)
		log.Printf("stack %d psmdb %s: provisioned (%d members, %d shards)", st.ID, frame.Label, len(members), len(shardIdx))
	}()
}

// provisionMongoRSFrame brings up a single Percona Server for MongoDB replica set
// (Type=="psmrs"): N mongod members with a shared keyFile for internal auth, one
// rs.initiate over all members, and an `admin` (root) user created on the primary.
func (a *App) provisionMongoRSFrame(st Stack, frame designFrame, doc designDoc) {
	domain := envOr("DOMAIN", "example.net")
	hosts := stackHostnames(doc)

	var members []designNode
	for _, n := range doc.Nodes {
		if n.FrameID == frame.ID && n.Type == "psmrs" {
			m := n
			m.Role = "member"
			members = append(members, m)
		}
	}
	sort.Slice(members, func(i, j int) bool { return members[i].Label < members[j].Label })
	if len(members) == 0 {
		log.Printf("stack %d psmrs %s: no members", st.ID, frame.Label)
		return
	}

	rs := sanitizeName(frame.Label)
	if rs == "" {
		rs = "rs"
	}

	// The admin password comes from the node passwords (re-read on every deploy). The internal
	// keyFile + PMM/PBM passwords are non-canvas secrets, still reused across
	// redeploys. The MClusterAdmin ones are neither: they are canvas fields on the
	// panel node, so they are re-read every time like the admin password.
	admin := envOr("MONGODB_ADMIN_PASSWORD", "admin_password")
	keyFile := ""
	pmmPass := ""
	pbmPass := ""
	searchPass := ""
	for _, n := range members {
		if dep, err := a.store.GetDeployment(st.ID, n.ID); err == nil && len(dep.Secrets) > 0 {
			var s mongoSecrets
			if json.Unmarshal(dep.Secrets, &s) == nil {
				if s.KeyFile != "" {
					keyFile = s.KeyFile
				}
				if s.PMMPassword != "" {
					pmmPass = s.PMMPassword
				}
				if s.PBMPassword != "" {
					pbmPass = s.PBMPassword
				}
				if s.SearchPassword != "" {
					searchPass = s.SearchPassword
				}
			}
		}
	}
	if keyFile == "" {
		keyFile = genKeyFile()
	}
	if pmmPass == "" {
		pmmPass = envOr("PMM_PASSWORD", "pmm_password")
	}
	if pbmPass == "" {
		pbmPass = genSecret("MongoPBM!")
	}
	sec := mongoSecrets{AdminUser: "admin", AdminPassword: admin, KeyFile: keyFile, PMMUser: "pmm", PMMPassword: pmmPass, PBMUser: "pbm", PBMPassword: pbmPass}
	if frame.VectorSearch {
		if searchPass == "" {
			searchPass = genSecret("Mongot")
		}
		sec.SearchUser, sec.SearchPassword = mongoSearchUser, searchPass
	}
	mcaAdminPW, mcaROPW := mcaPasswordsFor(doc, frame.ID)
	mcaSecretsFor(&sec, frame.MCACredentials, mcaAdminPW, mcaROPW)
	// Keycloak OIDC: the issuer as designed (confirmed against the running Keycloak below)
	// and the sample users' password, for the members' Keycloak SSO tab.
	oidcIssuer := mongoFrameOIDCIssuer(frame, doc, hosts, domain)
	oidcRealm, oidcClientID, oidcAuthClaim := mongoFrameOIDCDefaults(frame)
	if frame.EnableOIDC {
		sec.OIDCSamplePassword = keycloakUserPassword()
	}
	// Cluster members and the mongos router are told to advertise SCRAM-SHA-256 when
	// those accounts exist. A frame with directory logins renders its own block, which
	// names both SCRAM mechanisms and is used instead (paramsOf below).
	mcaParams := mongoMCASetParams(frame.MCACredentials, false, false)
	secJSON, _ := json.Marshal(sec)

	image := pxcImage(frame.OS, frame.OSVersion, frame.Arch)
	major := frame.PSMDBMajor
	if major == "" {
		major = "8.0"
	}
	pbmRepo := ""
	if frame.EnablePBM {
		pbmRepo = "PBM → SeaweedFS S3"
	}
	monitoredBy := ""
	if frame.PMMNodeID != "" {
		for _, n := range doc.Nodes {
			if n.ID == frame.PMMNodeID {
				monitoredBy = fqdnOf(hosts[n.ID], domain)
			}
		}
	}

	// Vector search: one mongot, on the first member, which every member's mongod is
	// pointed at (mongosearch.go). The parameters go into mongod.conf now because
	// they are read only at startup.
	searchAddr := ""
	var rsHosts []string
	if frame.VectorSearch {
		searchAddr = fmt.Sprintf("%s:%d", fqdnOf(hosts[members[0].ID], domain), mongotGRPCPort)
		for _, n := range members {
			rsHosts = append(rsHosts, fmt.Sprintf("%s:%d", fqdnOf(hosts[n.ID], domain), mongoPort))
		}
	}
	// fa is the frame's logins, resolved once the Intranet is up (below); a
	// member's own block then replaces the SCRAM-only one, which it already includes.
	var fa *mongoFrameAuth
	paramsOf := func(n designNode) string {
		base := mcaParams
		if p := fa.setParams(n.ID); p != "" {
			base = p
		}
		if frame.VectorSearch {
			return mergeSetParams(base, mongoSearchSetParams(searchAddr))
		}
		return base
	}

	for i, n := range members {
		host := hosts[n.ID]
		cfg := mongoConfig{
			Distribution: frame.Distribution, Cluster: frame.Label, Image: image, OS: frame.OS, Arch: archOr(frame.Arch),
			Role: "member", ReplSet: rs, Hostname: host, FQDN: fqdnOf(host, domain),
			PSMDBMajor: major, Version: frame.PSMDBVersion,
			GenerateCert: frame.GenerateCert, TLS: mongoTLSOn(frame), UseProxy: frame.UseProxy, MonitoredBy: monitoredBy,
			EnablePBM: frame.EnablePBM, BackupRepo: pbmRepo,
			Ports:        []int{mongoPort},
			VectorSearch: frame.VectorSearch, SearchHost: searchAddr, MongotHere: frame.VectorSearch && i == 0,
		}
		if cfg.MongotHere {
			cfg.Ports = append(cfg.Ports, mongotGRPCPort, mongotHealthPort, mongotMetricsPort)
		}
		if frame.EnableOIDC {
			cfg.OIDCEnabled, cfg.OIDCIssuer, cfg.OIDCClientID, cfg.OIDCRealm = true, oidcIssuer, oidcClientID, oidcRealm
			cfg.OIDCAuthClaim, cfg.OIDCUseAuthClaim, cfg.OIDCSampleUsers = oidcAuthClaim, frame.OIDCUseAuthClaim, mongoOIDCSampleUsers
		}
		cfgJSON, _ := json.Marshal(cfg)
		a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, State: DeployPending, Config: cfgJSON, Secrets: secJSON})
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
		failAll := func(format string, args ...any) {
			for _, n := range members {
				progs[n.ID].fail(format, args...)
			}
		}
		intranetID, intranetIP, werr := a.waitIntranet(ctx, st.ID, doc, deployTimeout())
		if werr != nil {
			failAll("%v", werr)
			return
		}

		// Logins: the directory, a keytab per member and the Keycloak issuer, before any
		// member starts.
		var aerr error
		if fa, aerr = a.resolveMongoFrameAuth(ctx, st, frame, doc, members, hosts, domain, progs[members[0].ID].logln); aerr != nil {
			failAll("authentication: %v", aerr)
			return
		}
		// Encryption at rest: a mount and a token per member, before any starts.
		vaults, verr := a.prepareMongoFrameVault(ctx, st, frame, members, hosts, progs)
		if verr != nil {
			failAll("configure encryption at rest: %v", verr)
			return
		}

		// Phase 1 (parallel): container + install + keyFile + config + start mongod.
		var wg sync.WaitGroup
		var mu sync.Mutex
		failed := false
		for _, n := range members {
			wg.Add(1)
			go func(n designNode) {
				defer wg.Done()
				if err := a.mongoPrepareNode(ctx, st, frame, n, hosts[n.ID], image, major, rs, "", intranetID, intranetIP, domain, paramsOf(n), sec, vaults[n.ID], fa.member(n.ID), progs[n.ID]); err != nil {
					mu.Lock()
					failed = true
					mu.Unlock()
				}
			}(n)
		}
		wg.Wait()
		if failed {
			return
		}
		a.reconcileStackDNS(ctx, st.ID)

		// Phase 2: initiate the replica set + create the admin user on the primary.
		if err := a.mongoInitReplicaSet(ctx, st, rs, members, hosts, domain, "", progs); err != nil {
			return
		}
		if err := a.mongoCreateAdmin(ctx, st, members[0], sec, progs[members[0].ID]); err != nil {
			return
		}

		// MClusterAdmin: the panel's account on the primary, which replicates it to
		// the whole set like every other user.
		a.mongoEnsureMCAUsers(ctx, st, members[0], sec, progs[members[0].ID])

		// Keycloak OIDC: the roles (or sample users) on the primary, then Keycloak itself.
		a.applyMongoFrameOIDC(ctx, st, fa, members[:1], sec, domain, progs)

		// Vector search: the searchCoordinator account on the primary, then mongot on
		// the first member. Fatal, unlike PMM and PBM below: a stack designed for
		// $vectorSearch that comes up without it has not deployed what was asked for.
		if frame.VectorSearch {
			pr := progs[members[0].ID]
			if err := a.mongoEnsureSearchUser(ctx, st, members[0], sec, pr); err != nil {
				failAll("vector search: %v", err)
				return
			}
			if err := a.mongoSetupSearch(ctx, st, frame, members[0], rsHosts, nil, sec, pr); err != nil {
				failAll("vector search: %v", err)
				return
			}
			a.mongoProbeSearch(ctx, a.depContainer(st.ID, members[0].ID), sec, pr.logln)
		}

		// PMM: create the monitoring user on the primary (replicates to the set) and
		// register each member with --cluster=<replica-set name>.
		if pmmFQDN, pmmUser, pmmPass, ok := a.mongoWaitPMM(st, doc, frame.PMMNodeID, deployTimeout()); ok {
			a.mongoEnsurePMMUser(ctx, st, members[0], major, sec, progs[members[0].ID])
			for _, n := range members {
				a.mongoRegisterPMM(ctx, st, n, frame.OS, pmmFQDN, pmmUser, pmmPass, rs, sec, progs[n.ID])
			}
		}

		// PBM: configure pbm-agent on every member + register the SeaweedFS S3 store
		// (best-effort). The PBM user is created on the primary (replicates to the set).
		if frame.EnablePBM {
			pr := progs[members[0].ID]
			pr.phase("Configuring Percona Backup for MongoDB", 96)
			if swCfg, swSec, err := a.waitSeaweedBucket(ctx, st.ID, frame.SeaweedFSNodeID, frame.SeaweedFSBucket, deployTimeout()); err != nil {
				pr.logln("PBM setup skipped: " + err.Error())
			} else {
				a.mongoEnsurePBMUser(ctx, st, members[0], sec, progs[members[0].ID])
				for _, n := range members {
					a.mongoSetupPBMAgent(ctx, st, n, frame.OS, sec, progs[n.ID])
				}
				a.mongoConfigurePBMStorage(ctx, st, members[0], frame, swCfg, swSec, sec, progs[members[0].ID])
			}
		}

		for _, n := range members {
			pr := progs[n.ID]
			if fa.dirOn() {
				// Accounts are created on the primary and replicate to the set.
				a.persistDirAuth(st, n.ID, fa.info(fqdnOf(hosts[n.ID], domain), "replset", ""))
			}
			pr.phase("Running", 100)
			pr.p.Message = "provisioned"
			pr.save()
			a.store.SetDeploymentState(st.ID, n.ID, DeployRunning)
		}
		a.reconcileStackDNS(ctx, st.ID)
		log.Printf("stack %d psmrs %s: provisioned (%d members, rs=%s)", st.ID, frame.Label, len(members), rs)
	}()
}

// provisionMongoStandalone provisions a standalone Percona Server for MongoDB node
// (Type=="psm"): a single mongod with authorization enabled (no replica set, no
// keyFile) and an `admin` (root) user created via the localhost exception.
func (a *App) provisionMongoStandalone(st Stack, n designNode, doc designDoc) {
	domain := envOr("DOMAIN", "example.net")
	hosts := stackHostnames(doc)
	host := hosts[n.ID]
	if host == "" {
		host = sanitizeName(n.Label)
	}

	// Synthetic frame carrying the node's own image/options (mongoPrepareNode reads
	// frame.OS/UseProxy/PSMDBVersion).
	frame := designFrame{
		Type: "psm", Label: n.Label, Distribution: n.Distribution,
		OS: n.OS, OSVersion: n.OSVersion, Arch: n.Arch,
		PSMDBMajor: n.PSMDBMajor, PSMDBVersion: n.PSMDBVersion,
		UseProxy: n.UseProxy, RepositoryNodeID: n.RepositoryNodeID, GenerateCert: n.GenerateCert,
		CertTTLValue: n.CertTTLValue, CertTTLUnit: n.CertTTLUnit, PMMNodeID: n.PMMNodeID,
		BigHole: n.BigHole,
	}
	image := pxcImage(n.OS, n.OSVersion, n.Arch)
	major := n.PSMDBMajor
	if major == "" {
		major = "8.0"
	}

	// The admin password and the Keycloak sample-user password come from the node passwords (re-read on
	// every deploy); the internal PMM password is a non-canvas secret reused across redeploys.
	admin := envOr("MONGODB_ADMIN_PASSWORD", "admin_password")
	pmmPass := ""
	if dep, err := a.store.GetDeployment(st.ID, n.ID); err == nil && len(dep.Secrets) > 0 {
		var s mongoSecrets
		if json.Unmarshal(dep.Secrets, &s) == nil {
			if s.PMMPassword != "" {
				pmmPass = s.PMMPassword
			}
		}
	}
	if pmmPass == "" {
		pmmPass = envOr("PMM_PASSWORD", "pmm_password")
	}
	sec := mongoSecrets{AdminUser: "admin", AdminPassword: admin, PMMUser: "pmm", PMMPassword: pmmPass} // no keyFile → standalone
	mcaAdminPW, mcaROPW := mcaPasswordsFor(doc, n.ID)
	mcaSecretsFor(&sec, n.MCACredentials, mcaAdminPW, mcaROPW)

	monitoredBy := ""
	if n.PMMNodeID != "" {
		for _, m := range doc.Nodes {
			if m.ID == n.PMMNodeID && m.Type == "pmm" {
				monitoredBy = fqdnOf(hosts[m.ID], domain)
			}
		}
	}

	// Keycloak OIDC: build the issuer from the linked Keycloak node. MongoDB OIDC
	// requires an HTTPS issuer, so an SSL Keycloak gives https://<fqdn>:8443/realms/<realm>
	// (validation guarantees the linked Keycloak has SSL on). Keycloak's --hostname fixes
	// its token issuer to that exact string.
	realm, clientID, authClaim := mongoOIDCDefaults(n)
	oidcIssuer := ""
	sampleUsers := ""
	if n.EnableOIDC {
		kcHost, kcSSL := "", false
		for _, m := range doc.Nodes {
			if m.Type == "keycloak" && (m.ID == n.KeycloakNodeID || n.KeycloakNodeID == "") {
				kcHost = hosts[m.ID]
				kcSSL = m.GenerateCert
				break
			}
		}
		oidcIssuer = keycloakIssuer(fqdnOf(kcHost, domain), kcSSL) + "/realms/" + realm
		sampleUsers = mongoOIDCSampleUsers
		sec.OIDCSamplePassword = keycloakUserPassword()
	}

	cfg := mongoConfig{
		Distribution: n.Distribution, Cluster: "", Image: image, OS: n.OS, Arch: archOr(n.Arch), Role: "standalone",
		Hostname: host, FQDN: fqdnOf(host, domain), PSMDBMajor: major, Version: n.PSMDBVersion,
		GenerateCert: n.GenerateCert, TLS: mongoTLSOn(frame), UseProxy: n.UseProxy, MonitoredBy: monitoredBy,
		Ports:            []int{mongoPort},
		OIDCEnabled:      n.EnableOIDC,
		OIDCIssuer:       oidcIssuer,
		OIDCClientID:     clientID,
		OIDCRealm:        realm,
		OIDCAuthClaim:    authClaim,
		OIDCUseAuthClaim: n.OIDCUseAuthClaim,
		OIDCSampleUsers:  sampleUsers,
	}
	cfgJSON, _ := json.Marshal(cfg)
	secJSON, _ := json.Marshal(sec)
	a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, State: DeployPending, Config: cfgJSON, Secrets: secJSON})

	ctx, endScope := a.deployScope(st.ID, a.nodeEngine(st, n.Type))
	go func() {
		defer endScope()
		pr := a.pxcNewProg(st.ID, n.ID)
		a.store.SetDeploymentState(st.ID, n.ID, DeployProvisioning)
		pr.phase("Waiting for Intranet to be ready", 5)
		intranetID, intranetIP, werr := a.waitIntranet(ctx, st.ID, doc, deployTimeout())
		if werr != nil {
			pr.fail("%v", werr)
			return
		}

		// When OIDC is enabled, wait for Keycloak (with SSL) to be up, derive the HTTPS
		// issuer from its authoritative host, and render the mongod setParameter block.
		setParams := ""
		kcContainerID, kcAdminPW := "", ""
		if n.EnableOIDC {
			pr.phase("Waiting for Keycloak", 8)
			kcHost, kcSSL, kcID, kcPW, ok := a.waitKeycloak(ctx, st.ID, n.KeycloakNodeID, deployTimeout())
			if !ok {
				pr.fail("Keycloak node is not ready — cannot configure MONGODB-OIDC")
				return
			}
			oidcIssuer = keycloakIssuer(kcHost, kcSSL) + "/realms/" + realm
			kcContainerID, kcAdminPW = kcID, kcPW
			setParams = mongoOIDCSetParameter(oidcIssuer, clientID, authClaim, n.OIDCUseAuthClaim)
			// Persist the resolved issuer for the manager.
			cfg.OIDCIssuer = oidcIssuer
			cfgJSON, _ = json.Marshal(cfg)
			a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, State: DeployProvisioning, Config: cfgJSON, Secrets: secJSON})
		}

		// Data-at-rest encryption: mint this node's own mount + token on the linked OpenBao
		// node now — mongod writes its master key at the first start, so the token file and
		// the security.vault block have to be in place before mongoPrepareNode starts it.
		var mv *mongoVault
		if n.EnableVault {
			pr.phase("Preparing encryption keyring (OpenBao)", 10)
			v, info, err := a.prepareMongoVault(ctx, st, n, host, pr)
			if err != nil {
				pr.fail("configure encryption at rest: %v", err)
				return
			}
			mv = v
			cfg.Vault = info
			cfgJSON, _ = json.Marshal(cfg)
			a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, State: DeployProvisioning, Config: cfgJSON, Secrets: secJSON})
		}

		nn := n
		nn.Role = "standalone"
		if setParams == "" {
			// OIDC did not claim the block. LDAP/Kerberos writes its own at deploy
			// (dbauth.go) and that one already names both SCRAM mechanisms, so this
			// stays out of its way rather than producing a duplicate YAML key.
			setParams = mongoMCASetParams(n.MCACredentials, n.EnableOIDC, n.LdapAuth || n.KerberosAuth)
		}
		if err := a.mongoPrepareNode(ctx, st, frame, nn, host, image, major, "", "", intranetID, intranetIP, domain, setParams, sec, mv, nil, pr); err != nil {
			return
		}
		a.reconcileStackDNS(ctx, st.ID)

		// OIDC: mongod fetches the issuer's JWKS over HTTPS, so trust the Intranet CA
		// (then restart mongod so it picks the new trust up).
		if n.EnableOIDC {
			pr.phase("Trusting Intranet CA", 60)
			id := a.containerOf(st.ID, n.ID)
			if caCrt, e := a.readIntranetFile(ctx, intranetID, "/etc/pki/dbcanvas/ca.crt"); e == nil && len(caCrt) > 0 {
				if err := a.engCtx(ctx).CopyFile(ctx, id, "/etc/pki/ca-trust/source/anchors", "dbcanvas-ca.crt", 0o644, caCrt); err == nil {
					if err := a.runStep(ctx, id, mongoCATrustScript, nil, pr.logln); err != nil {
						pr.fail("trust Intranet CA: %v", err)
						return
					}
					pr.logln("Intranet CA trusted; mongod restarted")
				}
			}
		}

		if err := a.mongoCreateAdmin(ctx, st, n, sec, pr); err != nil {
			return
		}

		// Group-enumeration roles for Keycloak OIDC (useAuthorizationClaim=true): a
		// member of the Keycloak "developers"/"dbadmins" group maps to the matching
		// keycloak/<group> role. (When useAuthorizationClaim is off, users are created
		// in $external by name instead — see below.)
		if n.EnableOIDC && n.OIDCUseAuthClaim {
			pr.phase("Creating OIDC roles", 72)
			rdep, _ := a.store.GetDeployment(st.ID, n.ID)
			if err := a.runStep(ctx, rdep.ContainerID, mongoOIDCRolesScript,
				[]string{"ADMIN_USER=" + sec.AdminUser, "ADMIN_PW=" + sec.AdminPassword, "ROLES_JS=" + mongoOIDCRolesJS()}, pr.logln); err != nil {
				pr.logln("create OIDC roles failed: " + err.Error())
			} else {
				pr.logln("OIDC group roles created (keycloak/developers, keycloak/dbadmins)")
			}
		}

		// Programmatically configure Keycloak (realm, OIDC client with device+auth-code
		// flows, group/audience mappers, groups, sample users) via kcadm in the Keycloak
		// container — replacing the manual console steps.
		if n.EnableOIDC && kcContainerID != "" {
			pr.phase("Configuring Keycloak (kcadm)", 76)
			env := []string{
				"KC_ADMIN_PW=" + kcAdminPW,
				"REALM=" + realm,
				"CLIENT_ID=" + clientID,
				"AUTH_CLAIM=" + authClaim,
				"USE_CLAIM=" + strconv.FormatBool(n.OIDCUseAuthClaim),
				"DOMAIN=" + domain,
				"SAMPLE_PW=" + sec.OIDCSamplePassword,
			}
			if err := a.setUpMongoRealm(ctx, kcContainerID, env, pr.logln); err != nil {
				pr.signInSkipped(warnKeycloak, err, fixKeycloakRealm)
			} else {
				pr.logln("Keycloak realm/client/groups/users configured (realm " + realm + ")")
			}
		}

		// When authorizing by username ($external), create the matching MongoDB users for
		// the sample Keycloak users.
		if n.EnableOIDC && !n.OIDCUseAuthClaim {
			pr.phase("Creating $external users", 78)
			rdep, _ := a.store.GetDeployment(st.ID, n.ID)
			if err := a.runStep(ctx, rdep.ContainerID, mongoOIDCExternalUsersScript,
				[]string{"ADMIN_USER=" + sec.AdminUser, "ADMIN_PW=" + sec.AdminPassword, "USERS_JS=" + mongoOIDCExternalUsersJS(domain)}, pr.logln); err != nil {
				pr.logln("create $external users failed: " + err.Error())
			}
		}

		// MClusterAdmin: the panel's account on the standalone.
		a.mongoEnsureMCAUsers(ctx, st, nn, sec, pr)

		// PMM: create the monitoring user + register the standalone (no --cluster).
		if pmmFQDN, pmmUser, pmmPass, ok := a.mongoWaitPMM(st, doc, n.PMMNodeID, deployTimeout()); ok {
			a.mongoEnsurePMMUser(ctx, st, nn, major, sec, pr)
			a.mongoRegisterPMM(ctx, st, nn, frame.OS, pmmFQDN, pmmUser, pmmPass, "", sec, pr)
		}

		if n.LdapAuth || n.KerberosAuth {
			if err := a.applyDirectoryAuth(ctx, st, n, doc, a.containerOf(st.ID, n.ID), "psm", "", pr); err != nil {
				pr.signInSkipped(warnDirectory, err, fixDeployAgain)
			}
		}
		pr.phase("Running", 100)
		pr.p.Message = "provisioned"
		pr.save()
		a.store.SetDeploymentState(st.ID, n.ID, DeployRunning)
		a.reconcileStackDNS(ctx, st.ID)
		log.Printf("stack %d psm %s: provisioned (standalone)", st.ID, n.Label)
	}()
}

// mongoPrepareNode creates the container, installs Percona Server for MongoDB, writes
// the shared keyFile and the mongod/mongos config, and starts mongod (config/shard
// members; the mongos node is started later in Phase 3).
// vault (nil for none) wires data-at-rest encryption: its token file is staged and its
// security.vault block goes into mongod.conf *before* the first start — mongod establishes
// encryption only on an empty dbPath, so it cannot be turned on afterwards.
// auth (nil for none) is a cluster member's directory logins, staged the same way: the
// security.ldap block in the config and the Kerberos keytab in place before the first start
// (mongoclusterauth.go). A mongos node gets the keytab here and its config in Phase 3.
func (a *App) mongoPrepareNode(ctx context.Context, st Stack, frame designFrame, n designNode, host, image, major, replSet, configDB, intranetID, intranetIP, domain, setParams string, sec mongoSecrets, vault *mongoVault, auth *mongoMemberAuth, pr *pxcProg) error {
	if host == "" {
		host = sanitizeName(n.Label)
	}
	pr.phase("Creating container", 12)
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
		spec.PublishMap = []PortMap{{ContainerPort: mongoPort, HostPort: n.ExportHostPort}}
	}
	bigHole := bigHoleOn(frame.BigHole, n.Role)
	if bigHole {
		spec.PublishMap = append(spec.PublishMap, bigHolePortMap(a.bigHolePrevPort(st.ID, n.ID)))
	}
	id, err := a.engCtx(ctx).ContainerCreate(ctx, spec)
	if err != nil {
		return pr.fail("create container: %v", err)
	}
	if err := a.engCtx(ctx).ContainerStart(ctx, id); err != nil {
		return pr.fail("start container: %v", err)
	}
	a.pointResolverAtIntranet(ctx, id, intranetIP, domain)
	a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: id, State: DeployProvisioning, Config: a.depConfig(st.ID, n.ID), Secrets: a.depSecrets(st.ID, n.ID)})

	// Record the auto-assigned host port for an exported node so the manager can
	// show the connect string (mongos also keeps it under MongosPort).
	if n.ExportEnabled {
		if hp, e := a.engCtx(ctx).ContainerPort(ctx, id, fmt.Sprintf("%d/tcp", mongoPort)); e == nil {
			if p, e2 := strconv.Atoi(hp); e2 == nil {
				if dep, e3 := a.store.GetDeployment(st.ID, n.ID); e3 == nil {
					var cfg mongoConfig
					json.Unmarshal(dep.Config, &cfg)
					cfg.ExportPort = p
					if n.Role == "mongos" {
						cfg.MongosPort = p
					}
					cfgJSON, _ := json.Marshal(cfg)
					a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: id, State: DeployProvisioning, Config: cfgJSON, Secrets: dep.Secrets})
				}
			}
		}
	}

	pr.phase("Waiting for systemd", 22)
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
	}

	instScript, instEnv, what := mongoInstallStep(frame.Distribution, frame.OS, major, frame.PSMDBVersion, n.Role)
	pr.phase("Installing "+what, 40)
	if err := a.runStep(ctx, id, instScript, instEnv, pr.logln); err != nil {
		return pr.fail("install packages: %v", err)
	}
	pr.logln("installed " + what)
	a.ensureRsyslog(ctx, id, frame.OS, pr.logln)
	if bigHole {
		pr.phase("Installing Big Hole", 42)
		if p := a.installBigHole(ctx, id, frame.OS, pr.logln); p > 0 {
			a.setDeploymentConfigField(st.ID, n.ID, "bigHolePort", p)
		}
	}

	// Install pmm-client only when monitored by a PMM server (the frame carries the
	// association; a standalone node passes a synthetic frame with it set).
	if frame.PMMNodeID != "" {
		pmmInstall := pxcInstallPMMClientRHEL
		if debian {
			pmmInstall = pxcInstallPMMClientDebian
		}
		if err := a.runStep(ctx, id, pmmInstall, nil, pr.logln); err != nil {
			return pr.fail("install pmm-client: %v", err)
		}
		pr.logln("pmm-client installed")
	}

	// Install Percona Backup for MongoDB on every member of a sharded cluster /
	// replica set (not the standalone psm node) — always, so PBM backups can be
	// turned on later without a reinstall (same pattern as pmm-client).
	if frame.Type == "psmdb" || frame.Type == "psmrs" {
		pbmInstall := pbmInstallRHEL
		if debian {
			pbmInstall = pbmInstallDebian
		}
		if err := a.runStep(ctx, id, pbmInstall, nil, pr.logln); err != nil {
			return pr.fail("install percona-backup-mongodb: %v", err)
		}
		pr.logln("percona-backup-mongodb installed")
	}

	// Shared keyFile (same bytes everywhere) for internal cluster auth. Standalone
	// nodes have no keyFile (sec.KeyFile == "").
	if sec.KeyFile != "" {
		if err := a.engCtx(ctx).CopyFile(ctx, id, "/etc", "mongo.keyFile", 0o400, []byte(sec.KeyFile)); err != nil {
			return pr.fail("write keyFile: %v", err)
		}
	}

	// Per-node TLS material (CA-signed) when requested. Written to every node type
	// (config / shard / mongos / standalone). Fatal: the certificate turns TLS on in
	// mongod.conf, and mongod will not start on a certificateKeyFile that does not exist.
	if frame.GenerateCert {
		pr.phase("Issuing certificate", 52)
		if err := a.mongoApplyCert(ctx, id, intranetID, fqdnOf(host, domain), host, frame.CertTTLValue, frame.CertTTLUnit, pr.logln); err != nil && mongoTLSOn(frame) {
			return pr.fail("issue TLS certificate: %v", err)
		}
	}

	if n.Role == "mongos" {
		// mongos has no datadir/replset; its config + unit are written in Phase 3.
		// Just lay down the shared dirs/keyFile ownership now.
		if err := a.runStep(ctx, id, mongoPrepDirsScript, nil, pr.logln); err != nil {
			return pr.fail("prepare dirs: %v", err)
		}
		if err := a.mongoStageKerberos(ctx, id, "mongos", auth, pr); err != nil {
			return pr.fail("configure Kerberos: %v", err)
		}
		return nil
	}
	if err := a.mongoStageKerberos(ctx, id, "mongod", auth, pr); err != nil {
		return pr.fail("configure Kerberos: %v", err)
	}

	// Write mongod.conf and start mongod. Sharded members carry a clusterRole; a
	// plain replica-set member ("member") or standalone ("standalone") has none.
	clusterRole := ""
	switch n.Role {
	case "config":
		clusterRole = "configsvr"
	case "shard":
		clusterRole = "shardsvr"
	}
	// Encryption at rest: the token file must exist before mongod's first start, and mongod
	// refuses to read a token file anyone else can (0600, mongod-owned).
	vaultBlock := ""
	if vault != nil {
		if err := a.runStep(ctx, id, mongoVaultTokenScript, []string{"TOKEN=" + vault.Token}, pr.logln); err != nil {
			return pr.fail("stage vault token: %v", err)
		}
		vaultBlock = vault.Block
	}
	secBlock := vaultBlock
	if auth != nil {
		secBlock += auth.Security
	}
	conf := mongodConfYAML(replSet, clusterRole, sec.KeyFile != "", setParams, secBlock, mongoTLSOn(frame))
	if err := a.engCtx(ctx).CopyFile(ctx, id, "/etc", "mongod.conf", 0o644, []byte(conf)); err != nil {
		return pr.fail("write mongod.conf: %v", err)
	}
	pr.phase("Starting mongod", 55)
	if err := a.runStep(ctx, id, mongoStartMongodScript, nil, pr.logln); err != nil {
		return pr.fail("start mongod: %v", err)
	}
	return nil
}

// mongoCertDir is where a node's per-node TLS material lives when GenerateCert is on.
const mongoCertDir = "/etc/mongo/certs"

// mongoTLSOn reports whether a MongoDB frame (or a standalone's synthetic frame) turns
// TLS on at deploy: a node given an Intranet-CA certificate serves it, as every other
// engine's node does.
func mongoTLSOn(f designFrame) bool { return f.GenerateCert }

// mongoTLSYAML is the net.tls sub-block written into mongod.conf / mongos.conf when
// the node has a certificate (mongoTLSOn). preferTLS, not requireTLS: members and mongos talk TLS to each
// other (each presents its own CA-signed cert, which carries clientAuth), and a client
// that asks for TLS gets it — while the plaintext localhost connections every deploy
// step, PMM, PBM and mongot make keep working. requireTLS is one live setParameter
// away (tlsMode) once that is what the lab needs. allowConnectionsWithoutCertificates
// lets password users connect over TLS without an X.509 client certificate.
const mongoTLSYAML = `  tls:
    mode: preferTLS
    certificateKeyFile: ` + mongoCertDir + `/server.pem
    CAFile: ` + mongoCertDir + `/ca.crt
    allowConnectionsWithoutCertificates: true
`

// mongoApplyCert issues a per-node CA-signed certificate for a MongoDB node and writes
// it as a MongoDB-style PEM (certificate followed by its private key — the format
// mongod's certificateKeyFile wants) plus the CA cert, under mongoCertDir, owned by
// mongod. It never touches mongod.conf itself: TLS is wired at deploy by mongodConfYAML /
// mongosConfYAML (mongoTLSOn → mongoTLSYAML). Errors are logged and returned; the caller
// decides whether they are fatal.
func (a *App) mongoApplyCert(ctx context.Context, containerID, intranetID, fqdn, host string, ttlValue int, ttlUnit string, logln func(string)) error {
	if logln == nil {
		logln = func(string) {}
	}
	if err := a.waitIntranetCAReady(ctx, intranetID, 120*time.Second); err != nil {
		logln("per-node certificate skipped: " + err.Error())
		return err
	}
	caCrt, err := a.readIntranetFile(ctx, intranetID, "/etc/pki/dbcanvas/ca.crt")
	if err != nil {
		logln("per-node certificate skipped: read CA cert: " + err.Error())
		return err
	}
	caKey, err := a.readIntranetFile(ctx, intranetID, "/etc/pki/dbcanvas/ca.key")
	if err != nil {
		logln("per-node certificate skipped: read CA key: " + err.Error())
		return err
	}
	if err := a.engCtx(ctx).PutArchive(ctx, containerID, "/tmp", tarFiles(map[string]fileEntry{
		"dbca-ca.crt": {0o644, 0, caCrt},
		"dbca-ca.key": {0o644, 0, caKey},
	})); err != nil {
		logln("per-node certificate skipped: stage CA: " + err.Error())
		return err
	}
	if ttlValue <= 0 {
		ttlValue, ttlUnit = 365, "days"
	}
	switch ttlUnit {
	case "minutes", "hours", "days":
	default:
		ttlUnit = "days"
	}
	env := []string{
		"FQDN=" + fqdn, "HOST=" + host, "DIR=" + mongoCertDir,
		"VALUE=" + strconv.Itoa(ttlValue), "UNIT=" + ttlUnit,
	}
	if err := a.runStep(ctx, containerID, mongoCertScript, env, logln); err != nil {
		logln("per-node certificate FAILED: " + err.Error())
		return err
	}
	logln("per-node certificate written to " + mongoCertDir + "/server.pem")
	return nil
}

// mongoCertScript generates a CA-signed server certificate (CN=$FQDN, SAN the FQDN +
// short host, serverAuth+clientAuth) and writes $DIR/server.pem (cert then key), plus
// the CA at $DIR/ca.crt, owned by mongod. Uses the CA staged at /tmp by mongoApplyCert.
const mongoCertScript = `set -e
command -v openssl >/dev/null 2>&1 || { echo "openssl not installed in this image"; exit 1; }
CA=/tmp/dbca-ca.crt; CAKEY=/tmp/dbca-ca.key
[ -f "$CA" ] && [ -f "$CAKEY" ] || { echo "CA material missing"; exit 1; }
case "$UNIT" in
  minutes) SECS=$((VALUE*60));;
  hours)   SECS=$((VALUE*3600));;
  *)       SECS=$((VALUE*86400));;
esac
END=$(date -u -d "+$SECS seconds" +%Y%m%d%H%M%SZ)
install -d -m 0750 "$DIR"
openssl req -newkey rsa:2048 -nodes -keyout "$DIR/server-key.pem" -out /tmp/mongo.csr -subj "/O=DBCanvas/CN=$FQDN" >/dev/null 2>&1
cat >/tmp/mongo.ext <<EXT
basicConstraints=CA:FALSE
keyUsage=digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth,clientAuth
subjectAltName=DNS:$FQDN,DNS:$HOST
EXT
openssl x509 -req -in /tmp/mongo.csr -CA "$CA" -CAkey "$CAKEY" -CAcreateserial \
  -out "$DIR/server-cert.pem" -extfile /tmp/mongo.ext -not_after "$END" >/dev/null 2>&1
cat "$DIR/server-cert.pem" "$DIR/server-key.pem" > "$DIR/server.pem"
cp -f "$CA" "$DIR/ca.crt"
id mongod >/dev/null 2>&1 && chown -R mongod:mongod "$DIR" 2>/dev/null || true
chmod 640 "$DIR/server.pem" "$DIR/server-key.pem"; chmod 644 "$DIR/ca.crt" "$DIR/server-cert.pem"
rm -f /tmp/mongo.csr /tmp/mongo.ext /tmp/dbca-ca.crt /tmp/dbca-ca.key /tmp/dbca-ca.srl
openssl x509 -in "$DIR/server-cert.pem" -noout -enddate | sed 's/notAfter=//'`

// mongoInitReplicaSet runs rs.initiate on the first member of a replica set (via the
// localhost exception, before any user exists) and waits for a PRIMARY.
func (a *App) mongoInitReplicaSet(ctx context.Context, st Stack, rs string, ms []designNode, hosts map[string]string, domain, role string, progs map[string]*pxcProg) error {
	if len(ms) == 0 {
		return nil
	}
	first := ms[0]
	dep, _ := a.store.GetDeployment(st.ID, first.ID)
	pr := progs[first.ID]
	pr.phase("Initiating replica set "+rs, 65)
	var memberJSON []string
	// The first member gets priority 2: everything after the initiation (the admin user through
	// the localhost exception, the PMM and PBM users) runs on it and needs it to be the primary.
	// With equal priorities any member can win the first election — on a busy host another one
	// often does — and the wait below then waits for something that never happens.
	for i, n := range ms {
		prio := 1
		if i == 0 {
			prio = 2
		}
		memberJSON = append(memberJSON, fmt.Sprintf(`{_id:%d,host:"%s:%d",priority:%d}`, i, fqdnOf(hosts[n.ID], domain), mongoPort, prio))
	}
	cfg := fmt.Sprintf(`{_id:"%s",configsvr:%v,members:[%s]}`, rs, role == "configsvr", strings.Join(memberJSON, ","))
	if err := a.runStep(ctx, dep.ContainerID, mongoInitRSScript, []string{"RSCFG=" + cfg, "RS=" + rs}, pr.logln); err != nil {
		return pr.fail("initiate replica set %s: %v", rs, err)
	}
	pr.logln("replica set " + rs + " initiated (PRIMARY elected)")
	return nil
}

// mongoCreateAdmin creates the cluster admin (root) user on a replica-set primary via
// the localhost exception.
func (a *App) mongoCreateAdmin(ctx context.Context, st Stack, primary designNode, sec mongoSecrets, pr *pxcProg) error {
	dep, _ := a.store.GetDeployment(st.ID, primary.ID)
	pr.phase("Creating admin user", 70)
	if err := a.runStep(ctx, dep.ContainerID, mongoCreateAdminScript, []string{"ADMIN_USER=" + sec.AdminUser, "ADMIN_PW=" + sec.AdminPassword}, pr.logln); err != nil {
		return pr.fail("create admin user: %v", err)
	}
	pr.logln("admin user created on config replica set")
	return nil
}

// ------------------------------------------------------------------ PMM

// mongoWaitPMM resolves the selected PMM node, waiting (bounded) for it to finish
// provisioning — the PMM server is heavy and often comes up after the database
// nodes. Returns ok=false when no PMM node is selected or it never becomes ready.
func (a *App) mongoWaitPMM(st Stack, doc designDoc, pmmNodeID string, timeout time.Duration) (fqdn, user, pass string, ok bool) {
	if pmmNodeID == "" {
		return "", "", "", false
	}
	deadline := time.Now().Add(timeout)
	for {
		if f, u, p, k := a.pmmServerFor(st, doc, pmmNodeID); k {
			return f, u, p, true
		}
		if time.Now().After(deadline) {
			return "", "", "", false
		}
		time.Sleep(5 * time.Second)
	}
}

// mongoPMMRoles returns the JS roles array for the PMM monitoring user. Per the PMM3
// docs: pmmMonitor + read@local + clusterMonitor, plus directShardOperations on 8.0+.
func mongoPMMRoles(major string) string {
	roles := `[{db:"admin",role:"pmmMonitor"},{db:"local",role:"read"},{db:"admin",role:"clusterMonitor"}`
	if strings.HasPrefix(strings.TrimSpace(major), "8.") {
		roles += `,{db:"admin",role:"directShardOperations"}`
	}
	return roles + "]"
}

// mongoPMMUserJS builds the mongosh script that (idempotently) creates the pmmMonitor
// role and the PMM user with the given roles.
func mongoPMMUserJS(user, pass, rolesJS string) string {
	const priv = `[{resource:{db:"",collection:""},actions:["dbHash","find","listIndexes","listCollections","collStats","dbStats","indexStats"]},` +
		`{resource:{db:"",collection:"system.version"},actions:["find"]},` +
		`{resource:{db:"",collection:"system.profile"},actions:["dbStats","collStats","indexStats"]}]`
	return fmt.Sprintf(`var a=db.getSiblingDB("admin");
try{a.createRole({role:"pmmMonitor",privileges:%s,roles:[]})}catch(e){if(!/already exists/i.test(e.message))throw e}
try{a.createUser({user:%q,pwd:%q,roles:%s})}catch(e){if(/already exists/i.test(e.message)){a.updateUser(%q,{pwd:%q,roles:%s})}else throw e}`,
		priv, user, pass, rolesJS, user, pass, rolesJS)
}

// ---------------------------------------------------- MClusterAdmin (madmin)
//
// MClusterAdmin is a MongoDB administration panel that a stack can run as a node of
// its own (see mclusteradmin.go). It authenticates as an ordinary MongoDB user, so a
// MongoDB node or cluster can be asked at design time to create the two accounts it
// uses — that is the MCACredentials field.
//
// Both are created, not one: which of them you want is a property of the SESSION,
// not of the database. A panel started read-only connects as madmin-ro and one that
// is not connects as madmin, and having both there means changing your mind is a
// redeploy of the panel rather than of the database under it.
//
// The role lists are upstream's, not ours, and they are worth keeping verbatim: they
// are least-privilege sets worked out per dashboard, and they deliberately avoid root
// and clusterAdmin so the panel cannot drop a database. Each role is here because
// some panel feature does not work without it —
//
//	clusterMonitor        monitoring, RS and sharding status, getLog, config.*
//	clusterManager        balancer, default read/write concern, replSetReconfig
//	hostManager           killOp, setParameter (flow control)
//	dbAdminAnyDatabase    drop index, profile command, dbStats/collStats
//	readAnyDatabase       explain on user collections, find on any DB
//	userAdminAnyDatabase  user and role management
//	read on local         oplog.rs, for the Oplog Stats dashboard
//
// — and madmin-ro is the same list with everything that writes removed, which is why
// it pairs with the panel's own --view-only flag: MongoDB refuses the write anyway,
// and the flag stops the panel offering a button that cannot work.
//
// Source: github.com/PrzemekMalkowski/mclusteradmin (README, "Required MongoDB
// privileges"), at the version mcaVersion pins (mclusteradmin.go).
const (
	mcaAdminUser    = "madmin"
	mcaReadOnlyUser = "madmin-ro"
)

// mcaDefaultPasswords are what the accounts get when the stack has no MClusterAdmin
// node to take them from, or its fields are left empty. Fixed and documented rather
// than generated, for the same reason MONGODB_ADMIN_PASSWORD is: this is a lab, the
// password has to be typeable into a panel by hand, and a per-deploy random one that
// nothing displays is a credential nobody can use.
func mcaDefaultPasswords() (admin, readOnly string) {
	return envOr("MCLUSTERADMIN_PASSWORD", "madmin_password"),
		envOr("MCLUSTERADMIN_RO_PASSWORD", "madmin_ro_password")
}

// mcaPasswordsFor resolves the two passwords a MongoDB should create its panel
// accounts with, from the stack's MClusterAdmin node.
//
// The stack's ONLY panel. There is no association line to ask (the panel takes
// none — the URI is typed into its own UI), so two panels with different passwords
// is genuinely ambiguous: it takes the documented defaults rather than picking one
// of them, and the panel whose fields say otherwise reports that the password did
// not work — a better failure than a database quietly trusting the wrong one.
func mcaPasswordsFor(doc designDoc, _ string) (admin, readOnly string) {
	admin, readOnly = mcaDefaultPasswords()

	var panels []designNode
	for _, n := range doc.Nodes {
		if n.Type == "mclusteradmin" {
			panels = append(panels, n)
		}
	}
	if len(panels) == 0 {
		return admin, readOnly
	}
	pick := designNode{}
	if len(panels) == 1 {
		pick = panels[0]
	}
	if pick.MCAAdminPassword != "" {
		admin = pick.MCAAdminPassword
	}
	if pick.MCAReadOnlyPassword != "" {
		readOnly = pick.MCAReadOnlyPassword
	}
	return admin, readOnly
}

// mcaRolesJS is the role array for one of the two accounts, as mongosh JavaScript.
func mcaRolesJS(readOnly bool) string {
	if readOnly {
		return `[{role:"clusterMonitor",db:"admin"},{role:"readAnyDatabase",db:"admin"},{role:"read",db:"local"}]`
	}
	return `[{role:"clusterMonitor",db:"admin"},{role:"clusterManager",db:"admin"},` +
		`{role:"hostManager",db:"admin"},{role:"dbAdminAnyDatabase",db:"admin"},` +
		`{role:"readAnyDatabase",db:"admin"},{role:"userAdminAnyDatabase",db:"admin"},` +
		`{role:"read",db:"local"}]`
}

// mcaUserJS creates one account, or updates it in place when it is already there — a
// redeploy must not fail on its own previous run, and a password changed on the
// canvas has to reach the database.
//
// mechanisms is pinned to SCRAM-SHA-256 rather than left to the server's default of
// storing both SCRAM-SHA-1 and SCRAM-SHA-256 credentials. Two reasons: it is what the
// panel negotiates, so this is the credential that actually gets used; and an account
// that exists with only the other mechanism's credentials fails authentication with a
// message about SCRAM-SHA-256 that looks like a password problem and is not.
//
// Specifying mechanisms on updateUser requires the password to be set in the same
// command unless the new set is a subset of the old — which it is here, because the
// password is always supplied.
func mcaUserJS(user, pass, rolesJS string) string {
	return fmt.Sprintf(`var a=db.getSiblingDB("admin");
try{a.createUser({user:%q,pwd:%q,roles:%s,mechanisms:["SCRAM-SHA-256"]})}catch(e){if(/already exists/i.test(e.message)){a.updateUser(%q,{pwd:%q,roles:%s,mechanisms:["SCRAM-SHA-256"]})}else throw e}`,
		user, pass, rolesJS, user, pass, rolesJS)
}

// mcaUsersJS is both accounts in one mongosh run — one exec instead of two, and they
// are created together or not at all.
func mcaUsersJS(adminPW, readOnlyPW string) string {
	return mcaUserJS(mcaAdminUser, adminPW, mcaRolesJS(false)) + "\n" +
		mcaUserJS(mcaReadOnlyUser, readOnlyPW, mcaRolesJS(true))
}

// mcaSecretsFor records the accounts a MongoDB is about to create, so the panel node
// can build a connection string from them and the database's own panel can show
// them. Nothing is recorded when the box is not ticked: an empty MCAUser is what
// every reader treats as "this database has no panel accounts".
func mcaSecretsFor(sec *mongoSecrets, on bool, adminPW, readOnlyPW string) {
	if !on {
		return
	}
	sec.MCAUser, sec.MCAPassword = mcaAdminUser, adminPW
	sec.MCAReadOnlyUser, sec.MCAReadOnlyPassword = mcaReadOnlyUser, readOnlyPW
}

// mongoSCRAMSetParameter is a mongod.conf/mongos.conf setParameter block that names
// the SCRAM mechanisms explicitly.
//
// It is written when a MongoDB is asked for the MClusterAdmin accounts, and it is
// the half of that feature that actually makes the panel able to log in. The
// accounts are created with SCRAM-SHA-256 credentials, and a server whose
// authenticationMechanisms do not include SCRAM-SHA-256 then refuses them with an
// error that names the mechanism and reads like a wrong password. Naming both
// mechanisms rather than only SCRAM-SHA-256 keeps every account that already exists
// working — admin, PMM and PBM are created without a mechanisms list, so they carry
// credentials for both.
//
// mongod.conf can hold only ONE setParameter block, so this is used only where
// nothing else renders one: OIDC's own block (mongoOIDCSetParameter) already lists
// both SCRAM mechanisms, and the LDAP/Kerberos path appends its own at deploy time
// (dbauth.go) which also lists them. The callers check for those; a second
// setParameter key would be a duplicate YAML key and mongod would not start.
func mongoSCRAMSetParameter() string {
	return "setParameter:\n  authenticationMechanisms: SCRAM-SHA-1,SCRAM-SHA-256\n"
}

// mongoMCASetParams returns that block when this MongoDB is creating the panel
// accounts and nothing else is already rendering a setParameter block for it.
func mongoMCASetParams(on, oidc, dirAuth bool) string {
	if !on || oidc || dirAuth {
		return ""
	}
	return mongoSCRAMSetParameter()
}

// mcaShardedAccountHosts lists the members a sharded cluster's MClusterAdmin
// accounts have to be created on: the config replica set's primary, AND the primary
// of every shard.
//
// The config RS alone is not enough, which is what made a sharded cluster refuse the
// panel while a replica set accepted it. Two different things are true at once:
//
//   - Cluster-wide authentication goes through mongos, which reads users from the
//     config replica set. That is why mongoCreateAdmin puts the admin user there and
//     nowhere else, and it is enough for anything that talks to mongos.
//   - A shard replica set is also a replica set, with its own user database. The
//     panel connects DIRECTLY to shards for the per-shard views — replica-set status,
//     oplog, current ops, the cross-shard user sync — and prompts for credentials
//     when it does. An account that exists only on the config RS is not there, and
//     "could not log in to rs0" is exactly what you get.
//
// The shard primaries are also where mongoEnsurePMMUser and mongoEnsurePBMUser
// already put their own accounts, for the same reason, through the same script and
// its localhost-exception path — a shard that has no users yet gets an admin user
// created first, so this leaves each shard reachable as admin too.
func mcaShardedAccountHosts(config []designNode, shards map[int][]designNode, shardIdx []int) []designNode {
	if len(config) == 0 {
		return nil
	}
	hosts := []designNode{config[0]}
	for _, i := range shardIdx {
		if len(shards[i]) > 0 {
			hosts = append(hosts, shards[i][0])
		}
	}
	return hosts
}

// mongoEnsureMCAUsers creates/updates both MClusterAdmin accounts on one member that
// holds a user database: a standalone, a replica-set primary, a sharded cluster's
// config replica-set primary, or a shard's primary. Called once per such member —
// see mcaShardedAccountHosts for why a sharded cluster has several.
//
// Best-effort by design: it runs after the cluster is up, and a panel account that
// could not be created is a reason to say so in the log, not to fail a deployment
// that is otherwise serving.
func (a *App) mongoEnsureMCAUsers(ctx context.Context, st Stack, node designNode, sec mongoSecrets, pr *pxcProg) {
	if sec.MCAUser == "" {
		return
	}
	dep, err := a.store.GetDeployment(st.ID, node.ID)
	if err != nil || dep.ContainerID == "" {
		return
	}
	js := mcaUsersJS(sec.MCAPassword, sec.MCAReadOnlyPassword)
	env := []string{"ADMIN_USER=" + sec.AdminUser, "ADMIN_PW=" + sec.AdminPassword, "USER_JS=" + js}
	if err := a.runStep(ctx, dep.ContainerID, mongoAdminEvalScript, env, pr.logln); err != nil {
		pr.logln("MClusterAdmin users not created: " + err.Error())
		return
	}
	pr.logln("MClusterAdmin users ready: " + sec.MCAUser + " (full) and " + sec.MCAReadOnlyUser + " (read-only), SCRAM-SHA-256")
}

// mongoEnsurePMMUser creates/updates the PMM monitoring user on a replica-set primary
// (or standalone). It authenticates as admin when those creds work, otherwise falls
// back to the localhost exception (used by sharded shards, which have no admin user).
func (a *App) mongoEnsurePMMUser(ctx context.Context, st Stack, node designNode, major string, sec mongoSecrets, pr *pxcProg) error {
	dep, err := a.store.GetDeployment(st.ID, node.ID)
	if err != nil || dep.ContainerID == "" {
		return nil
	}
	js := mongoPMMUserJS(sec.PMMUser, sec.PMMPassword, mongoPMMRoles(major))
	env := []string{"ADMIN_USER=" + sec.AdminUser, "ADMIN_PW=" + sec.AdminPassword, "USER_JS=" + js}
	if err := a.runStep(ctx, dep.ContainerID, mongoAdminEvalScript, env, pr.logln); err != nil {
		return pr.fail("create PMM user: %v", err)
	}
	pr.logln("PMM monitoring user ready")
	return nil
}

// mongoRegisterPMM points the node's pmm-client at the PMM server and registers its
// mongodb service (with --cluster for replica-set / sharded members). Best-effort:
// failures are logged but do not fail the deployment.
func (a *App) mongoRegisterPMM(ctx context.Context, st Stack, node designNode, os, pmmFQDN, pmmUser, pmmPass, cluster string, sec mongoSecrets, pr *pxcProg) {
	if pmmFQDN == "" {
		return
	}
	dep, err := a.store.GetDeployment(st.ID, node.ID)
	if err != nil || dep.ContainerID == "" {
		return
	}
	if pmmUser == "" {
		pmmUser = "admin"
	}
	if pmmPass == "" {
		pmmPass = "admin"
	}
	script := mongoPMMAddRHEL
	if isDebianOS(os) {
		script = mongoPMMAddDebian
	}
	env := []string{
		"PMM_FQDN=" + pmmFQDN, "PMM_USER=" + pmmUser, "PMM_PASS=" + pmmPass, "PMM_URL=" + pmmServerURL(pmmFQDN, pmmUser, pmmPass),
		"PMM_DB_USER=" + sec.PMMUser, "PMM_DB_PW=" + sec.PMMPassword,
		"NODE=" + node.Label, "CLUSTER=" + cluster,
	}
	if _, err := a.engCtx(ctx).Exec(ctx, dep.ContainerID, []string{"bash", "-c", script}, env); err != nil {
		pr.logln("PMM registration skipped: " + err.Error())
	} else {
		pr.logln("registered with PMM at " + pmmFQDN)
	}
}

// mongoStartMongos writes mongos.conf + the mongos systemd unit and starts it. tls
// turns on net.tls with the certificate mongoPrepareNode issued on this node.
// security is the rendered security.ldap sub-block, "" for none.
func (a *App) mongoStartMongos(ctx context.Context, st Stack, mongos designNode, configDB, setParams, security string, tls bool, pr *pxcProg) error {
	dep, _ := a.store.GetDeployment(st.ID, mongos.ID)
	if err := a.engCtx(ctx).CopyFile(ctx, dep.ContainerID, "/etc", "mongos.conf", 0o644, []byte(mongosConfYAML(configDB, setParams, security, tls))); err != nil {
		return pr.fail("write mongos.conf: %v", err)
	}
	if err := a.engCtx(ctx).CopyFile(ctx, dep.ContainerID, "/etc/systemd/system", "mongos.service", 0o644, []byte(mongosUnit)); err != nil {
		return pr.fail("write mongos unit: %v", err)
	}
	if err := a.runStep(ctx, dep.ContainerID, mongoStartMongosScript, nil, pr.logln); err != nil {
		return pr.fail("start mongos: %v", err)
	}
	pr.logln("mongos router running on 27017")
	return nil
}

// mongoAddShards authenticates to mongos as admin and adds each shard replica set.
func (a *App) mongoAddShards(ctx context.Context, st Stack, mongos designNode, sec mongoSecrets, shardSpecs []string, pr *pxcProg) error {
	dep, _ := a.store.GetDeployment(st.ID, mongos.ID)
	pr.phase("Adding shards", 88)
	env := []string{"ADMIN_USER=" + sec.AdminUser, "ADMIN_PW=" + sec.AdminPassword, "SHARDS=" + strings.Join(shardSpecs, " ")}
	if err := a.runStep(ctx, dep.ContainerID, mongoAddShardsScript, env, pr.logln); err != nil {
		return pr.fail("add shards: %v", err)
	}
	pr.logln("shards added: " + strings.Join(shardSpecs, " "))
	return nil
}

// ------------------------------------------------------------------ config

// mongodConfYAML renders mongod.conf. replSet=="" → standalone (no replication
// block); clusterRole=="" → no sharding block; useKeyFile=false → authorization
// only (no keyFile, for a standalone with no internal cluster auth). setParams, when
// non-empty, is an already-rendered "setParameter:" block (e.g. MONGODB-OIDC). vault,
// when non-empty, is the rendered security.vault sub-block (dbvault.go) and must go
// *inside* the security block — mongod reads encryption settings only at first start.
// tls adds net.tls (mongoTLSYAML).
func mongodConfYAML(replSet, clusterRole string, useKeyFile bool, setParams, vault string, tls bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "storage:\n  dbPath: %s\n", mongoDataDir)
	fmt.Fprintf(&b, "systemLog:\n  destination: file\n  path: %s/mongod.log\n  logAppend: true\n", mongoLogDir)
	fmt.Fprintf(&b, "net:\n  port: %d\n  bindIpAll: true\n", mongoPort)
	if tls {
		b.WriteString(mongoTLSYAML)
	}
	fmt.Fprintf(&b, "processManagement:\n  fork: false\n  pidFilePath: %s/mongod.pid\n", mongoRunDir)
	if useKeyFile {
		fmt.Fprintf(&b, "security:\n  keyFile: %s\n  authorization: enabled\n", mongoKeyFile)
	} else {
		fmt.Fprintf(&b, "security:\n  authorization: enabled\n")
	}
	if vault != "" {
		b.WriteString(vault)
	}
	if replSet != "" {
		fmt.Fprintf(&b, "replication:\n  replSetName: %s\n", replSet)
	}
	if clusterRole != "" {
		fmt.Fprintf(&b, "sharding:\n  clusterRole: %s\n", clusterRole)
	}
	if setParams != "" {
		b.WriteString(setParams)
	}
	return b.String()
}

// mongoOIDCSampleUsers names the Keycloak users keycloakSetupScript creates, for the manager.
const mongoOIDCSampleUsers = "alice (dbadmins), bob (developers)"

// setUpMongoRealm runs keycloakSetupScript in the Keycloak container.
func (a *App) setUpMongoRealm(ctx context.Context, kcContainerID string, env []string, logln func(string)) error {
	defer lockKeycloak(kcContainerID)()
	return a.runStep(ctx, kcContainerID, keycloakSetupScript, env, logln)
}

// mongoOIDCDefaults fills the OIDC fields of a psm node with the documented defaults. A design
// without a realm keeps "mongodb"; new ones name "dbcanvas", the realm of the other engines, so
// that one Keycloak user signs in to all of them.
func mongoOIDCDefaults(n designNode) (realm, clientID, authClaim string) {
	realm = strings.TrimSpace(n.OIDCRealm)
	if realm == "" {
		realm = "mongodb"
	}
	clientID = strings.TrimSpace(n.OIDCClientID)
	if clientID == "" {
		clientID = "mongodb-client"
	}
	authClaim = strings.TrimSpace(n.OIDCAuthClaim)
	if authClaim == "" {
		authClaim = "MyClaim"
	}
	return
}

// mongoOIDCIssues validates a PSMDB node's Keycloak-SSO selection: a linked SSL-enabled
// Keycloak (MONGODB-OIDC requires an HTTPS issuer), and no directory authentication
// alongside it. LDAP and Kerberos share one `# dbcanvas-dirauth` setParameter block
// (authenticationMechanisms PLAIN and/or GSSAPI) and so can be enabled together, but OIDC
// renders a setParameter block of its own (mongoOIDCSetParameter) — mongod.conf cannot carry
// two, so OIDC excludes both.
func mongoOIDCIssues(n designNode, keycloakIDs, keycloakSSL map[string]bool) []issue {
	if !n.EnableOIDC {
		return nil
	}
	if !keycloakIDs[n.KeycloakNodeID] {
		return []issue{{Level: "error", Message: "PSMDB node " + n.Label + " has Keycloak OIDC enabled but is not linked to a Keycloak node — add a Keycloak node and select it"}}
	}
	if !keycloakSSL[n.KeycloakNodeID] {
		return []issue{{Level: "error", Message: "PSMDB node " + n.Label + " uses Keycloak OIDC, which requires an HTTPS issuer — enable \"Use Intranet CA SSL\" on the Keycloak node"}}
	}
	if n.LdapAuth && n.KerberosAuth {
		return []issue{{Level: "error", Message: "PSMDB node " + n.Label + " has LDAP, Kerberos and Keycloak OIDC enabled — MongoDB cannot combine Keycloak OIDC with directory authentication (each needs its own mongod.conf setParameter block); turn off Keycloak SSO, or turn off both LDAP and Kerberos"}}
	}
	if n.LdapAuth {
		return []issue{{Level: "error", Message: "PSMDB node " + n.Label + " has both LDAP and Keycloak OIDC enabled — MongoDB cannot use both (each needs its own mongod.conf setParameter block); turn one off"}}
	}
	if n.KerberosAuth {
		return []issue{{Level: "error", Message: "PSMDB node " + n.Label + " has both Kerberos and Keycloak OIDC enabled — MongoDB cannot use both (each needs its own mongod.conf setParameter block); turn one off"}}
	}
	return nil
}

// mongoOIDCSetParameter renders the mongod.conf setParameter block enabling
// MONGODB-OIDC against the given Keycloak identity provider. The audience equals the
// clientId (per the Keycloak→PSMDB mapping); authNamePrefix is fixed to "keycloak"
// (the keycloak/<group> roles below depend on it). SCRAM mechanisms are kept so the
// admin/PMM/PBM users still authenticate.
func mongoOIDCSetParameter(issuer, clientID, authClaim string, useAuthClaim bool) string {
	m := map[string]any{
		"issuer":                issuer,
		"audience":              clientID,
		"authNamePrefix":        "keycloak",
		"clientId":              clientID,
		"useAuthorizationClaim": useAuthClaim,
		"supportsHumanFlows":    true,
	}
	if useAuthClaim {
		m["authorizationClaim"] = authClaim
	} else {
		// Authorizing by user name: name the user by the token's email claim, which is
		// what the $external users are called (mongoOIDCExternalUsersJS). The default,
		// `sub`, is Keycloak's internal user id.
		m["principalName"] = "email"
	}
	prov, _ := json.Marshal(m)
	var b strings.Builder
	b.WriteString("setParameter:\n")
	b.WriteString("  authenticationMechanisms: SCRAM-SHA-1,SCRAM-SHA-256,MONGODB-OIDC\n")
	fmt.Fprintf(&b, "  oidcIdentityProviders: '[ %s ]'\n", string(prov))
	return b.String()
}

// mongoOIDCRolesJS returns the mongosh script that (idempotently) creates the group
// roles used for Keycloak group enumeration (useAuthorizationClaim=true): the
// keycloak/developers role grants readWriteAnyDatabase and keycloak/dbadmins grants
// root, matching the documented setup.
func mongoOIDCRolesJS() string {
	return `var a=db.getSiblingDB("admin");
try{a.createRole({role:"keycloak/developers",privileges:[],roles:["readWriteAnyDatabase"]})}catch(e){if(!/already exists/i.test(e.message))throw e}
try{a.createRole({role:"keycloak/dbadmins",privileges:[],roles:["root"]})}catch(e){if(!/already exists/i.test(e.message))throw e}`
}

// mongoOIDCExternalUsersJS returns the mongosh script that (idempotently) creates the
// $external MongoDB users matching the sample Keycloak users, for the username path
// (useAuthorizationClaim=false). The username is <authNamePrefix>/<email>.
//
// The users are granted the keycloak/<group> roles, so those are created first: with
// the group claim off nothing else has created them, and createUser refuses a role
// that does not exist.
func mongoOIDCExternalUsersJS(domain string) string {
	return mongoOIDCRolesJS() + fmt.Sprintf(`
var e=db.getSiblingDB("$external");
function mk(u,r){try{e.createUser({user:u,roles:[{role:r,db:"admin"}]})}catch(x){if(!/already exists/i.test(x.message))throw x}}
mk("keycloak/alice@%s","keycloak/dbadmins");
mk("keycloak/bob@%s","keycloak/developers");`, domain, domain)
}

// setParams is the same already-rendered setParameter block mongodConfYAML takes.
// A sharded cluster is administered through mongos, so the mechanism has to be
// advertised here as well as on the shards behind it — a router that will not
// negotiate SCRAM-SHA-256 refuses the panel no matter what the config servers say.
// security, when non-empty, is rendered lines for inside the security block (security.ldap;
// mongoclusterauth.go) — the router authenticates directory users itself.
func mongosConfYAML(configDB, setParams, security string, tls bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "systemLog:\n  destination: file\n  path: %s/mongos.log\n  logAppend: true\n", mongoLogDir)
	fmt.Fprintf(&b, "net:\n  port: %d\n  bindIpAll: true\n", mongoPort)
	if tls {
		b.WriteString(mongoTLSYAML)
	}
	fmt.Fprintf(&b, "processManagement:\n  fork: false\n  pidFilePath: %s/mongos.pid\n", mongoRunDir)
	fmt.Fprintf(&b, "security:\n  keyFile: %s\n", mongoKeyFile)
	b.WriteString(security)
	fmt.Fprintf(&b, "sharding:\n  configDB: %s\n", configDB)
	if setParams != "" {
		b.WriteString(setParams)
	}
	return b.String()
}

// ------------------------------------------------------------------ scripts

const mongoInstallRHEL = pinInstallRHEL + `set -e
percona-release enable -y "$PSMDB_REPO" >/dev/null 2>&1 || percona-release enable "$PSMDB_REPO" >/dev/null 2>&1 || percona-release setup -y "$PSMDB_REPO" >/dev/null 2>&1
pin_install $PKGS`

const mongoInstallDebian = pinInstallDebian + `set -e
export DEBIAN_FRONTEND=noninteractive
percona-release enable -y "$PSMDB_REPO" >/dev/null 2>&1 || percona-release enable "$PSMDB_REPO" >/dev/null 2>&1 || percona-release setup -y "$PSMDB_REPO" >/dev/null 2>&1
apt-get update -qq >/dev/null
pin_install $PKGS`

// mongoPrepDirsScript ensures the runtime/log dirs exist and own the keyFile (mongos
// node, which has no mongod package post-install to create them).
const mongoPrepDirsScript = `set -e
id mongod >/dev/null 2>&1 || useradd -r -s /sbin/nologin mongod 2>/dev/null || true
install -d -o mongod -g mongod /var/log/mongo /var/run/mongodb 2>/dev/null || true
chown mongod:mongod /etc/mongo.keyFile 2>/dev/null || true`

// mongoStartMongodScript fixes keyFile ownership, ensures dirs, starts mongod and
// waits until it answers a ping (still in STARTUP / pre-initiate is fine).
const mongoStartMongodScript = `set -e
chown mongod:mongod /etc/mongo.keyFile 2>/dev/null || true
install -d -o mongod -g mongod /var/lib/mongo /var/log/mongo /var/run/mongodb 2>/dev/null || true
# Percona MongoDB 6.0/7.0 ship a Type=forking mongod unit; because we run mongod
# with fork:false (foreground), the forking start job never sees the process
# daemonize and systemctl start times out even though mongod is serving. Force
# Type=simple (as PSMDB 8.0 already ships) so systemd tracks the foreground
# process directly. Harmless where the unit is already Type=simple.
mkdir -p /etc/systemd/system/mongod.service.d
cat > /etc/systemd/system/mongod.service.d/10-dbcanvas-nofork.conf <<'DROPIN'
[Service]
Type=simple
PIDFile=
RuntimeDirectory=mongodb
RuntimeDirectoryMode=0755
DROPIN
systemctl daemon-reload 2>/dev/null || true
systemctl reset-failed mongod 2>/dev/null || true
systemctl enable --now mongod >/dev/null 2>&1 || systemctl restart mongod
OK=0
for i in $(seq 1 30); do
  mongosh --quiet --port 27017 --eval 'db.adminCommand({ping:1})' >/dev/null 2>&1 && { OK=1; break; }
  sleep 2
done
[ "$OK" = 1 ] || { echo "mongod did not become reachable:"; tail -20 /var/log/mongo/mongod.log 2>/dev/null; exit 1; }`

// mongoInitRSScript runs rs.initiate (idempotent: a re-run finds it already
// initiated) and waits for a PRIMARY.
const mongoInitRSScript = `set -e
mongosh --quiet --port 27017 --eval 'try { rs.initiate('"$RSCFG"') } catch (e) { if (!/already initialized/i.test(e.message)) throw e }'
OK=0
for i in $(seq 1 60); do
  S=$(mongosh --quiet --port 27017 --eval 'try{rs.status().myState}catch(e){-1}' 2>/dev/null)
  [ "$S" = "1" ] && { OK=1; break; }
  sleep 2
done
[ "$OK" = 1 ] || { echo "replica set $RS has no PRIMARY:"; mongosh --quiet --port 27017 --eval 'try{rs.status()}catch(e){print(e)}' 2>/dev/null | head -40; exit 1; }`

// mongoCreateAdminScript creates the root admin user via the localhost exception
// (idempotent: tolerates an already-existing user).
const mongoCreateAdminScript = `set -e
mongosh --quiet --port 27017 --eval 'db.getSiblingDB("admin").createUser({user:"'"$ADMIN_USER"'",pwd:"'"$ADMIN_PW"'",roles:[{role:"root",db:"admin"}]})' 2>&1 | grep -viE 'already exists' || true
mongosh --quiet --port 27017 -u "$ADMIN_USER" -p "$ADMIN_PW" --authenticationDatabase admin --eval 'db.adminCommand({ping:1})' >/dev/null`

// mongoOIDCRolesScript creates the Keycloak group-enumeration roles (ROLES_JS) as the
// admin user. Idempotent (the JS swallows "already exists").
const mongoOIDCRolesScript = `set -e
mongosh --quiet --port 27017 -u "$ADMIN_USER" -p "$ADMIN_PW" --authenticationDatabase admin --eval "$ROLES_JS"`

// mongoOIDCExternalUsersScript creates the sample $external users (USERS_JS) as admin.
const mongoOIDCExternalUsersScript = `set -e
mongosh --quiet --port 27017 -u "$ADMIN_USER" -p "$ADMIN_PW" --authenticationDatabase admin --eval "$USERS_JS"`

// mongoCATrustScript adds the staged Intranet CA to the system trust store (so mongod
// can validate the Keycloak HTTPS issuer's certificate when it fetches the JWKS) and
// restarts mongod so it picks up the new trust, waiting for it to answer a ping again.
const mongoCATrustScript = `set -e
update-ca-trust extract 2>/dev/null || update-ca-trust 2>/dev/null || true
systemctl restart mongod
OK=0
for i in $(seq 1 30); do
  mongosh --quiet --port 27017 --eval 'db.adminCommand({ping:1})' >/dev/null 2>&1 && { OK=1; break; }
  sleep 2
done
[ "$OK" = 1 ] || { echo "mongod did not come back after CA trust:"; tail -20 /var/log/mongo/mongod.log 2>/dev/null; exit 1; }`

// keycloakSetupScript runs inside the Keycloak container and (idempotently) creates the
// realm, the OIDC client (standard + device-auth flows), the group-membership +
// audience protocol mappers, the dbadmins/developers groups, and two sample users
// joined to those groups. Replaces the manual console walkthrough. Env: KC_ADMIN_PW,
// REALM, CLIENT_ID, AUTH_CLAIM, USE_CLAIM, DOMAIN, SAMPLE_PW.
const keycloakSetupScript = "set -e\n" + keycloakLogin + `# Realm
$KC get "realms/$REALM" >/dev/null 2>&1 || $KC create realms -s realm="$REALM" -s enabled=true -s sslRequired=external >/dev/null
# Public OIDC client with standard + device-authorization-grant flows.
CID=$($KC get clients -r "$REALM" -q clientId="$CLIENT_ID" --fields id --format csv --noquotes 2>/dev/null | tail -n1)
if [ -z "$CID" ]; then
  cat > /tmp/dbc-client.json <<JSON
{"clientId":"$CLIENT_ID","protocol":"openid-connect","enabled":true,"publicClient":true,"standardFlowEnabled":true,"directAccessGrantsEnabled":false,"attributes":{"oauth2.device.authorization.grant.enabled":"true"},"redirectUris":["http://localhost:27097/redirect"]}
JSON
  $KC create clients -r "$REALM" -f /tmp/dbc-client.json >/dev/null
  CID=$($KC get clients -r "$REALM" -q clientId="$CLIENT_ID" --fields id --format csv --noquotes | tail -n1)
fi
# Audience mapper (always) + group-membership mapper (when authorizing by group claim).
$KC get "clients/$CID/protocol-mappers/models" -r "$REALM" --fields name --format csv --noquotes 2>/dev/null | grep -q '^"\?mongodb-audience' || \
  $KC create "clients/$CID/protocol-mappers/models" -r "$REALM" -s name=mongodb-audience -s protocol=openid-connect -s protocolMapper=oidc-audience-mapper -s 'config."included.client.audience"='"$CLIENT_ID" -s 'config."access.token.claim"=true' >/dev/null
if [ "$USE_CLAIM" = "true" ]; then
  $KC get "clients/$CID/protocol-mappers/models" -r "$REALM" --fields name --format csv --noquotes 2>/dev/null | grep -q 'group-membership-mapper' || \
    $KC create "clients/$CID/protocol-mappers/models" -r "$REALM" -s name=group-membership-mapper -s protocol=openid-connect -s protocolMapper=oidc-group-membership-mapper -s 'config."claim.name"='"$AUTH_CLAIM" -s 'config."full.path"=false' -s 'config."access.token.claim"=true' -s 'config."id.token.claim"=true' >/dev/null
  for g in dbadmins developers; do
    $KC get groups -r "$REALM" --fields name --format csv --noquotes 2>/dev/null | grep -q "\"\?$g\"\?" || $KC create groups -r "$REALM" -s name="$g" >/dev/null
  done
fi
# Sample users joined to their groups.
mkuser() {
  U=$1; FN=$2; LN=$3; GRP=$4
  $KC create users -r "$REALM" -s username="$U" -s enabled=true -s email="$U@$DOMAIN" -s emailVerified=true -s firstName="$FN" -s lastName="$LN" >/dev/null 2>&1 || true
  UID1=$($KC get users -r "$REALM" -q username="$U" --fields id --format csv --noquotes | tail -n1)
  [ -n "$UID1" ] || return 0
  $KC set-password -r "$REALM" --userid "$UID1" --new-password "$SAMPLE_PW" --temporary=false >/dev/null 2>&1 || true
  if [ "$USE_CLAIM" = "true" ]; then
    GID=$($KC get groups -r "$REALM" --fields id,name --format csv --noquotes | grep ",\?$GRP\"\?$" | head -n1 | cut -d, -f1 | tr -d '"')
    [ -n "$GID" ] && $KC update "users/$UID1/groups/$GID" -r "$REALM" -n >/dev/null 2>&1 || true
  fi
}
mkuser alice Alice Admin dbadmins
mkuser bob Bob Developer developers
echo "keycloak realm '$REALM' configured (client $CLIENT_ID, users alice/bob)"`

// mongoStartMongosScript starts the mongos router and waits until it answers a ping.
const mongoStartMongosScript = `set -e
chown mongod:mongod /etc/mongo.keyFile 2>/dev/null || true
install -d -o mongod -g mongod /var/log/mongo /var/run/mongodb 2>/dev/null || true
systemctl daemon-reload
systemctl reset-failed mongos 2>/dev/null || true
systemctl enable --now mongos >/dev/null 2>&1 || systemctl restart mongos
OK=0
for i in $(seq 1 30); do
  mongosh --quiet --port 27017 --eval 'db.adminCommand({ping:1})' >/dev/null 2>&1 && { OK=1; break; }
  sleep 2
done
[ "$OK" = 1 ] || { echo "mongos did not become reachable:"; tail -20 /var/log/mongo/mongos.log 2>/dev/null; journalctl -u mongos --no-pager -n 20 2>/dev/null; exit 1; }`

// mongoAddShardsScript adds each shard (idempotent: an already-added shard is
// reported and ignored).
const mongoAddShardsScript = `set -e
for s in $SHARDS; do
  mongosh --quiet --port 27017 -u "$ADMIN_USER" -p "$ADMIN_PW" --authenticationDatabase admin --eval 'sh.addShard("'"$s"'")' 2>&1 | grep -viE 'already a member|already exists' || true
done
mongosh --quiet --port 27017 -u "$ADMIN_USER" -p "$ADMIN_PW" --authenticationDatabase admin --eval 'sh.status()' >/dev/null`

// mongoPMMUserScript creates the PMM role + user, authenticated as the cluster admin.
// When admin auth fails (a sharded shard has no admin user), it first creates the
// admin via the localhost exception — which only permits creating the first user, not
// roles — then authenticates to create the pmmMonitor role + PMM user. PMM_JS carries
// the role/user creation JS (built in Go). Run on a replica-set PRIMARY.
// mongoAdminEvalScript runs $USER_JS as the admin user. When those credentials do
// not work yet it first creates the admin user through the localhost exception —
// that is the sharded case, where a shard's own replica set has no admin user of
// its own and only the config RS does. Shared by the PMM and MClusterAdmin user
// steps, which differ only in the JavaScript they hand it.
const mongoAdminEvalScript = `set -e
if ! mongosh --quiet --port 27017 -u "$ADMIN_USER" -p "$ADMIN_PW" --authenticationDatabase admin --eval 'db.adminCommand({ping:1})' >/dev/null 2>&1; then
  mongosh --quiet --port 27017 --eval 'db.getSiblingDB("admin").createUser({user:"'"$ADMIN_USER"'",pwd:"'"$ADMIN_PW"'",roles:[{role:"root",db:"admin"}]})' 2>&1 | grep -viE 'already exists' || true
fi
mongosh --quiet --port 27017 -u "$ADMIN_USER" -p "$ADMIN_PW" --authenticationDatabase admin --eval "$USER_JS"`

// mongoPMMAdd{RHEL,Debian} point pmm-client at the PMM server and register this
// node's mongodb service (idempotent: a prior service of the same name is removed
// first). pmm-admin config talks to the local pmm-agent, so it is enabled first.
const mongoPMMAddRHEL = `set -e
command -v pmm-admin >/dev/null 2>&1 || { percona-release setup -y pmm3-client >/dev/null 2>&1; dnf -y -q install pmm-client >/dev/null; }
systemctl enable --now pmm-agent >/dev/null 2>&1 || true
pmm-admin config --force --server-insecure-tls --server-url="$PMM_URL" >/dev/null
systemctl enable --now pmm-agent >/dev/null 2>&1 || true
pmm-admin remove mongodb "$NODE" >/dev/null 2>&1 || true
CL=""; [ -n "$CLUSTER" ] && CL="--cluster=$CLUSTER"
pmm-admin add mongodb --username="$PMM_DB_USER" --password="$PMM_DB_PW" --host=127.0.0.1 --port=27017 $CL --enable-all-collectors "$NODE"`

const mongoPMMAddDebian = `set -e
export DEBIAN_FRONTEND=noninteractive
command -v pmm-admin >/dev/null 2>&1 || { percona-release setup -y pmm3-client >/dev/null 2>&1; apt-get update -qq >/dev/null; apt-get install -y -qq pmm-client >/dev/null; }
systemctl enable --now pmm-agent >/dev/null 2>&1 || true
pmm-admin config --force --server-insecure-tls --server-url="$PMM_URL" >/dev/null
systemctl enable --now pmm-agent >/dev/null 2>&1 || true
pmm-admin remove mongodb "$NODE" >/dev/null 2>&1 || true
CL=""; [ -n "$CLUSTER" ] && CL="--cluster=$CLUSTER"
pmm-admin add mongodb --username="$PMM_DB_USER" --password="$PMM_DB_PW" --host=127.0.0.1 --port=27017 $CL --enable-all-collectors "$NODE"`

const mongosUnit = `[Unit]
Description=Percona Server for MongoDB mongos router
After=network-online.target
Wants=network-online.target

[Service]
User=mongod
Group=mongod
ExecStart=/usr/bin/mongos --config /etc/mongos.conf
PIDFile=/var/run/mongodb/mongos.pid
RuntimeDirectory=mongodb
RuntimeDirectoryMode=0755
LimitNOFILE=64000
TimeoutStartSec=90
Restart=on-failure

[Install]
WantedBy=multi-user.target
`
