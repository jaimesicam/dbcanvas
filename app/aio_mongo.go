package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// aio_mongo.go — MongoDB instances inside an All-in-One node.
//
// Kinds: psmdb (standalone), psmrs (replica set), psmdbsharded (config RS +
// shard RS's + a mongos router).
//
// MongoDB is the cheapest family to co-tenant and the clearest illustration of
// the difference between the two kinds of packaging constraint this node type
// has to live with:
//
//   - Percona's PSMDB packages are UNVERSIONED (percona-server-mongodb-server,
//     -mongos, -tools, percona-mongodb-mongosh) and the major is chosen purely by
//     repo (psmdb-60/70/80), with binaries at /usr/bin/mongod. So one PSMDB
//     version per container — a shared *version*.
//   - But that costs nothing in capability. One install of -server plus -mongos
//     yields every topology at once, as many as you like, because they are all
//     just mongod/mongos processes with different config files. Unlike the MySQL
//     flavor conflict, there is nothing to forbid here.
//
// The classic path installs -server OR -mongos (mongodb.go:846/848) because each
// node is single-purpose; an All-in-One node installs both.
//
// Also unlike the classic path: PSMDB 6.0/7.0 ship a Type=forking mongod unit
// that misbehaves against the code's fork:false (mongodb.go:1332). Instances here
// run dbcanvas-authored Type=simple units, so that quirk does not arise.

// aioPSMDBMajor is the node-level PSMDB series. One install serves every MongoDB
// instance, so this is a node choice, not a per-instance one.
func aioPSMDBMajor(n designNode) string {
	m := strings.TrimSpace(n.AIOPSMDBMajor)
	if m == "" {
		return "8.0"
	}
	return m
}

// aioMongoDist is the MongoDB distribution a node installs: one install serves every
// MongoDB instance in the container, and percona-server-mongodb-server and
// mongodb-org-server both own /usr/bin/mongod, so they cannot both be there. The
// first MongoDB instance decides; aioMongoDistConflict reports a mix.
func aioMongoDist(n designNode) string {
	for _, in := range n.AIOInstances {
		if aioFamilyOf(in.Kind) == famMongo {
			return strings.TrimSpace(in.Distribution)
		}
	}
	return distPercona
}

// aioMongoDistConflict returns the MongoDB instance names per distribution when the
// node has more than one, and nil when it is installable.
func aioMongoDistConflict(n designNode) map[string][]string {
	by := map[string][]string{}
	for _, in := range n.AIOInstances {
		if aioFamilyOf(in.Kind) == famMongo {
			d := strings.TrimSpace(in.Distribution)
			by[d] = append(by[d], in.Name)
		}
	}
	if len(by) < 2 {
		return nil
	}
	return by
}

// aioMongoMajorVersion is the series and minor the node's MongoDB install takes, from
// the pair that belongs to its distribution.
func aioMongoMajorVersion(n designNode) (major, version string) {
	if isMongoCommunity(aioMongoDist(n)) {
		return mdbMajorOf(n.AIOMDBMajor), n.AIOMDBVersion
	}
	return aioPSMDBMajor(n), n.AIOPSMDBVersion
}

// aioProvisionMongo installs the MongoDB package set once, then brings up every
// MongoDB instance and initiates any replica sets / sharded clusters.
func (a *App) aioProvisionMongo(ctx context.Context, st Stack, n designNode, doc designDoc, id string, cfg aioConfig, fresh map[string]bool, sec aioSecrets, pr *pxcProg, base, span int) error {
	major, version := aioMongoMajorVersion(n)
	dist := aioMongoDist(n)
	instScript, env, what := mongoInstallStep(dist, n.OS, major, version, "")
	pr.phase("Installing "+what, base)

	// Both -server and -mongos: an All-in-One node may need mongod and a router
	// in the same container, which no single-purpose node ever does.
	if isMongoCommunity(dist) {
		env = replaceEnv(env, "PKGS", "mongodb-org-server mongodb-org-mongos")
	} else {
		env = replaceEnv(env, "PKGS", "percona-server-mongodb-server percona-server-mongodb-mongos "+
			"percona-server-mongodb-tools percona-mongodb-mongosh")
	}
	if err := a.runStep(ctx, id, instScript, env, pr.logln); err != nil {
		return fmt.Errorf("install %s: %w", what, err)
	}
	pr.logln(what + " installed (mongod + mongos)")
	if err := a.runStep(ctx, id, aioMaskVendorUnits, []string{"UNITS=mongod mongos"}, pr.logln); err != nil {
		return fmt.Errorf("mask vendor mongod unit: %w", err)
	}
	pr.logln("vendor mongod unit masked — instances own their ports")

	// One keyFile for the whole node: every replica set and shard in this
	// container shares an internal-auth secret, exactly as a classic multi-node
	// cluster does across its members.
	if err := a.runStep(ctx, id, aioMongoKeyFileScript, nil, pr.logln); err != nil {
		return fmt.Errorf("create mongo keyFile: %w", err)
	}

	declBy := map[string]aioInstance{}
	for _, in := range n.AIOInstances {
		if aioFamilyOf(in.Kind) == famMongo {
			declBy[aioSanitizeInst(in.Name)] = in
		}
	}
	members := aioMembersOfFamily(cfg, famMongo)
	prepare := func(only func(aioInstanceRuntime) bool) error {
		for i, m := range members {
			if !fresh[m.Inst] || !only(m) {
				continue
			}
			key := m.Group
			if key == "" {
				key = m.Inst
			}
			in, ok := declBy[key]
			if !ok {
				continue
			}
			pr.phase(fmt.Sprintf("Preparing MongoDB instance %s (%d/%d)", m.Inst, i+1, len(members)), base+span/3)
			if err := a.aioMongoPrepare(ctx, id, in, m, cfg, sec, pr); err != nil {
				return err
			}
		}
		return nil
	}

	// Everything EXCEPT the routers first. A mongos refuses to come up until it
	// can reach its config replica set, so starting it before the config servers
	// exist just fails ("Connection refused" against the configDB) — the routers
	// are started further down, after the config RS has been initiated.
	if err := prepare(func(m aioInstanceRuntime) bool { return m.Role != "mongos" }); err != nil {
		return err
	}

	// Initiate replica sets / assemble the sharded cluster, then create the admin
	// user. Order matters: the localhost exception that lets us create the first
	// user only applies before any user exists, and on a replica set it must run
	// against the PRIMARY.
	for _, in := range n.AIOInstances {
		key := aioSanitizeInst(in.Name)
		if !slices.ContainsFunc(members, func(m aioInstanceRuntime) bool {
			return fresh[m.Inst] && firstNonEmpty(m.Group, m.Inst) == key
		}) {
			continue // already up, with its admin
		}
		switch in.Kind {
		case "psmdb":
			if err := a.aioMongoStandaloneAdmin(ctx, id, in, cfg, sec, pr, base+(span*2)/3); err != nil {
				return err
			}
		case "psmrs":
			if err := a.aioMongoInitRS(ctx, id, in, cfg, sec, pr, base+(span*2)/3); err != nil {
				return err
			}
		case "psmdbsharded":
			startRouters := func() error {
				return prepare(func(m aioInstanceRuntime) bool {
					return m.Role == "mongos" && m.Group == aioSanitizeInst(in.Name)
				})
			}
			if err := a.aioMongoInitSharded(ctx, id, in, cfg, sec, pr, base+(span*2)/3, startRouters); err != nil {
				return err
			}
		}
	}
	return nil
}

// aioMongoShards is how many shards a sharded instance always has — three, the
// same fixed count the dedicated PSMDB Sharded frame builds. The member count
// chooses how many members each replica set has, not how many shards there are.
const aioMongoShards = 3

// aioMongoShardedTopo splits a sharded instance's member count into its parts:
// one mongos, a config replica set, and aioMongoShards shard replica sets.
//
// The two counts are exactly the dedicated frame's two setups (psmdbMembers in
// StackDesigner.jsx, provisionMongoDBFrame in mongodb.go), so a sharded All-in-One
// instance is the same cluster that frame builds, folded into one container:
//
//	 5 → 1 mongos + 1 config server    + 3 × 1-member shard RS   ("minimum")
//	13 → 1 mongos + 3-member config RS + 3 × 3-member shard RS    ("standard")
//
// Nothing in between is offered: the counts that would fit there describe a
// cluster with a lopsided number of shards or a config RS that cannot hold an
// election, which is not a topology anyone learns anything from. An earlier
// version accepted 5..13 and spent every extra member on one more single-member
// shard, which is how a 13-member cluster ended up with one config server.
func aioMongoShardedTopo(total int) (configs, shards, rsSize int) {
	if total >= 13 {
		return 3, aioMongoShards, 3
	}
	return 1, aioMongoShards, 1
}

// aioMongoRSName is the replica-set name a member belongs to. Shard members get
// one RS per shard; the sharded cluster's config servers get their own.
func aioMongoRSName(in aioInstance, m aioInstanceRuntime, cfg aioConfig) string {
	group := aioSanitizeInst(in.Name)
	switch in.Kind {
	case "psmrs":
		return group
	case "psmdbsharded":
		switch m.Role {
		case "config":
			return group + "-cfg"
		case "shard":
			return fmt.Sprintf("%s-shard%d", group, aioMongoShardIndex(m, cfg))
		}
	}
	return ""
}

// aioMongoShardIndex is a shard member's shard number, derived from its position
// among the instance's shard members: they are laid out shard by shard, so the
// first rsSize of them belong to shard 0, the next rsSize to shard 1, and so on.
// Keeping it positional means the planner and the initiator agree without storing
// it. rsSize comes from the members present rather than from the declared count,
// so a config written by an older planner still reads correctly.
func aioMongoShardIndex(m aioInstanceRuntime, cfg aioConfig) int {
	pos, n := -1, 0
	for _, x := range cfg.Instances {
		if x.Group != m.Group || x.Role != "shard" {
			continue
		}
		if x.Inst == m.Inst {
			pos = n
		}
		n++
	}
	if pos < 0 {
		return 0
	}
	rsSize := n / aioMongoShards
	if rsSize < 1 {
		rsSize = 1 // fewer shard members than shards: one member each
	}
	if i := pos / rsSize; i < aioMongoShards {
		return i
	}
	return aioMongoShards - 1
}

// aioMongoShardGroups collects a sharded instance's shard members by shard index,
// keeping member order — so element 0 of each group is that shard's PRIMARY, the
// member rs.initiate lists first and elects. Anything shard-local (initiating the
// set, creating a shard-local user) has to run there.
func aioMongoShardGroups(group string, cfg aioConfig) map[int][]aioInstanceRuntime {
	out := map[int][]aioInstanceRuntime{}
	for _, m := range cfg.Instances {
		if m.Group != group || m.Role != "shard" {
			continue
		}
		i := aioMongoShardIndex(m, cfg)
		out[i] = append(out[i], m)
	}
	return out
}

// aioMongoPrepare writes one member's config and unit and starts it.
func (a *App) aioMongoPrepare(ctx context.Context, id string, in aioInstance, m aioInstanceRuntime, cfg aioConfig, sec aioSecrets, pr *pxcProg) error {
	l := aioLayout(m.Inst, m.Kind, m.Ports)
	if err := a.runStep(ctx, id, l.mkdirScript(), nil, pr.logln); err != nil {
		return fmt.Errorf("%s: create directories: %w", m.Inst, err)
	}

	isMongos := m.Role == "mongos"
	conf := aioMongodConf(l, m, in, cfg)
	name := "mongod.conf"
	if isMongos {
		name = "mongos.conf"
		l.ConfPath = l.ConfDir + "/mongos.conf"
	}
	if err := a.engCtx(ctx).CopyFile(ctx, id, l.ConfDir, name, 0o644, []byte(conf)); err != nil {
		return fmt.Errorf("%s: write %s: %w", m.Inst, name, err)
	}

	bin := "/usr/bin/mongod"
	if isMongos {
		bin = "/usr/bin/mongos"
	}
	spec := aioUnitSpec{
		Description: fmt.Sprintf("dbcanvas All-in-One %s instance %s (port %d)", m.Kind, m.Inst, m.Ports.Client),
		ExecStart:   fmt.Sprintf("%s --config %s", bin, l.ConfPath),
		Type:        "simple", // the config sets fork:false, so systemd tracks the process directly
		TimeoutSec:  180,
		EnvFile:     aioMongoEnvFile(l, m, sec),
	}
	if err := a.aioWriteUnit(ctx, id, l, spec); err != nil {
		return err
	}
	if err := a.runStep(ctx, id, aioStartUnitScript, []string{"UNIT=" + l.Unit, "LOGERR=" + l.LogErr}, pr.logln); err != nil {
		return fmt.Errorf("%s: start: %w", m.Inst, err)
	}
	if err := a.runStep(ctx, id, aioMongoWaitScript, []string{
		fmt.Sprintf("PORT=%d", m.Ports.Client), "LOGERR=" + l.LogErr,
	}, pr.logln); err != nil {
		return fmt.Errorf("%s: did not become reachable: %w", m.Inst, err)
	}
	pr.logln(fmt.Sprintf("%s running on port %d (%s)", m.Inst, m.Ports.Client, m.Role))
	return nil
}

// aioMongoEnvFile is an instance's env file. The admin's password is in it for `aioctl connect`:
// access control is on, and mongosh has no option file to take a password from. Quoted, because both
// a shell and systemd read the file.
func aioMongoEnvFile(l instLayout, m aioInstanceRuntime, sec aioSecrets) string {
	user, pw, _ := sec.mongoAdmin()
	return fmt.Sprintf("AIO_INST=%s\nAIO_KIND=%s\nAIO_PORT=%d\nAIO_DATADIR=%s\nAIO_CNF=%s\nAIO_MONGO_USER=%s\nAIO_MONGO_PW=%s\n",
		m.Inst, m.Kind, m.Ports.Client, l.DataDir, l.ConfPath, shellQuote(user), shellQuote(pw))
}

// aioMongodConf renders one member's mongod.conf (or mongos.conf for a router).
func aioMongodConf(l instLayout, m aioInstanceRuntime, in aioInstance, cfg aioConfig) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# dbcanvas All-in-One — instance %s (%s/%s). Generated.\n", m.Inst, m.Kind, m.Role)

	if m.Role == "mongos" {
		// A router has no dbPath; it points at the config replica set instead.
		fmt.Fprintf(&b, "systemLog:\n  destination: file\n  path: %s\n  logAppend: true\n", l.LogErr)
		fmt.Fprintf(&b, "net:\n  port: %d\n  bindIpAll: true\n", m.Ports.Client)
		fmt.Fprintf(&b, "processManagement:\n  fork: false\n  pidFilePath: %s/mongos.pid\n", l.RunDir)
		fmt.Fprintf(&b, "security:\n  keyFile: %s\n", mongoKeyFile)
		fmt.Fprintf(&b, "sharding:\n  configDB: %s\n", aioMongoConfigDB(m, cfg, in))
		return b.String()
	}

	fmt.Fprintf(&b, "storage:\n  dbPath: %s\n", l.DataDir)
	fmt.Fprintf(&b, "systemLog:\n  destination: file\n  path: %s\n  logAppend: true\n", l.LogErr)
	fmt.Fprintf(&b, "net:\n  port: %d\n  bindIpAll: true\n", m.Ports.Client)
	fmt.Fprintf(&b, "processManagement:\n  fork: false\n  pidFilePath: %s/mongod.pid\n", l.RunDir)
	// A standalone needs no internal cluster auth; everything else does.
	if in.Kind == "psmdb" {
		b.WriteString("security:\n  authorization: enabled\n")
	} else {
		fmt.Fprintf(&b, "security:\n  keyFile: %s\n  authorization: enabled\n", mongoKeyFile)
	}
	if rs := aioMongoRSName(in, m, cfg); rs != "" {
		fmt.Fprintf(&b, "replication:\n  replSetName: %s\n", rs)
	}
	switch m.Role {
	case "config":
		b.WriteString("sharding:\n  clusterRole: configsvr\n")
	case "shard":
		b.WriteString("sharding:\n  clusterRole: shardsvr\n")
	}
	return b.String()
}

// aioMongoConfigDB is the mongos --configdb value: the config replica set and
// every one of its members as host:port. All in this container, so the host is
// constant and the port is what distinguishes them.
func aioMongoConfigDB(mongos aioInstanceRuntime, cfg aioConfig, in aioInstance) string {
	var hosts []string
	for _, x := range cfg.Instances {
		if x.Group == mongos.Group && x.Role == "config" {
			hosts = append(hosts, fmt.Sprintf("127.0.0.1:%d", x.Ports.Client))
		}
	}
	return aioSanitizeInst(in.Name) + "-cfg/" + strings.Join(hosts, ",")
}

// aioMongoRSConfig renders the rs.initiate document for a set of members.
func aioMongoRSConfig(rs string, members []aioInstanceRuntime, configsvr bool) string {
	var parts []string
	for i, m := range members {
		parts = append(parts, fmt.Sprintf(`{_id:%d,host:"127.0.0.1:%d"}`, i, m.Ports.Client))
	}
	cfgsvr := ""
	if configsvr {
		cfgsvr = ",configsvr:true"
	}
	return fmt.Sprintf(`{_id:"%s"%s,members:[%s]}`, rs, cfgsvr, strings.Join(parts, ","))
}

// aioMongoStandaloneAdmin creates the root user on a standalone instance.
func (a *App) aioMongoStandaloneAdmin(ctx context.Context, id string, in aioInstance, cfg aioConfig, sec aioSecrets, pr *pxcProg, pct int) error {
	inst := aioSanitizeInst(in.Name)
	var m aioInstanceRuntime
	for _, x := range cfg.Instances {
		if x.Inst == inst {
			m = x
		}
	}
	if m.Inst == "" {
		return nil
	}
	pr.phase("Creating MongoDB admin user on "+inst, pct)
	return a.aioMongoCreateAdmin(ctx, id, m.Ports.Client, sec, pr)
}

// aioMongoAdminPassword is the admin password a new All-in-One node gives its MongoDB
// instances: MONGODB_ADMIN_PASSWORD, as on every other MongoDB node.
func aioMongoAdminPassword() string { return envOr("MONGODB_ADMIN_PASSWORD", "admin_password") }

// aioMongoCreateAdmin creates the root admin user via the localhost exception.
func (a *App) aioMongoCreateAdmin(ctx context.Context, id string, port int, sec aioSecrets, pr *pxcProg) error {
	user, pw, _ := sec.mongoAdmin()
	if err := a.runStep(ctx, id, aioMongoCreateAdminScript, []string{
		fmt.Sprintf("PORT=%d", port), "ADMIN_USER=" + user, "ADMIN_PW=" + pw,
	}, pr.logln); err != nil {
		return fmt.Errorf("create admin user on port %d: %w", port, err)
	}
	pr.logln(fmt.Sprintf("admin user created on port %d", port))
	return nil
}

// aioMongoInitRS initiates a plain replica set and creates its admin user.
func (a *App) aioMongoInitRS(ctx context.Context, id string, in aioInstance, cfg aioConfig, sec aioSecrets, pr *pxcProg, pct int) error {
	group := aioSanitizeInst(in.Name)
	var members []aioInstanceRuntime
	for _, m := range cfg.Instances {
		if m.Group == group && m.Kind == "psmrs" {
			members = append(members, m)
		}
	}
	if len(members) == 0 {
		return nil
	}
	pr.phase("Initiating replica set "+in.Name, pct)
	if err := a.aioMongoRunInit(ctx, id, group, members, false, pr); err != nil {
		return err
	}
	// The admin user must be created on the PRIMARY, which rs.initiate makes the
	// first member.
	return a.aioMongoCreateAdmin(ctx, id, members[0].Ports.Client, sec, pr)
}

// aioMongoRunInit runs rs.initiate on the first member and waits for a PRIMARY.
func (a *App) aioMongoRunInit(ctx context.Context, id, rs string, members []aioInstanceRuntime, configsvr bool, pr *pxcProg) error {
	if err := a.runStep(ctx, id, aioMongoInitRSScript, []string{
		fmt.Sprintf("PORT=%d", members[0].Ports.Client),
		"RS=" + rs,
		"RSCFG=" + aioMongoRSConfig(rs, members, configsvr),
	}, pr.logln); err != nil {
		return fmt.Errorf("initiate replica set %s: %w", rs, err)
	}
	pr.logln(fmt.Sprintf("replica set %s initiated (%d member(s), PRIMARY on 127.0.0.1:%d)",
		rs, len(members), members[0].Ports.Client))
	return nil
}

// aioMongoInitSharded assembles a sharded cluster: initiate the config replica
// set, initiate each shard's replica set, create the admin user through mongos,
// then add every shard.
func (a *App) aioMongoInitSharded(ctx context.Context, id string, in aioInstance, cfg aioConfig, sec aioSecrets, pr *pxcProg, pct int, startRouters func() error) error {
	group := aioSanitizeInst(in.Name)
	var mongos, config []aioInstanceRuntime
	for _, m := range cfg.Instances {
		if m.Group != group {
			continue
		}
		switch m.Role {
		case "mongos":
			mongos = append(mongos, m)
		case "config":
			config = append(config, m)
		}
	}
	shards := aioMongoShardGroups(group, cfg)
	if len(mongos) == 0 || len(config) == 0 {
		return fmt.Errorf("sharded cluster %s needs a mongos and at least one config server", in.Name)
	}

	pr.phase("Initiating config replica set for "+in.Name, pct)
	if err := a.aioMongoRunInit(ctx, id, group+"-cfg", config, true, pr); err != nil {
		return err
	}
	for i := 0; i < len(shards); i++ {
		if err := a.aioMongoRunInit(ctx, id, fmt.Sprintf("%s-shard%d", group, i), shards[i], false, pr); err != nil {
			return err
		}
	}

	// Only now can the routers start: their configDB is live and initiated.
	if err := startRouters(); err != nil {
		return err
	}

	// The admin user is created through mongos, which stores it in the CONFIG
	// servers — so it authenticates on the router and on every config member.
	if err := a.aioMongoCreateAdmin(ctx, id, mongos[0].Ports.Client, sec, pr); err != nil {
		return err
	}

	user, pw, _ := sec.mongoAdmin()
	var specs []string
	for i := 0; i < len(shards); i++ {
		var hosts []string
		for _, m := range shards[i] {
			hosts = append(hosts, fmt.Sprintf("127.0.0.1:%d", m.Ports.Client))
		}
		specs = append(specs, fmt.Sprintf("%s-shard%d/%s", group, i, strings.Join(hosts, ",")))
	}
	if err := a.runStep(ctx, id, aioMongoAddShardsScript, []string{
		fmt.Sprintf("PORT=%d", mongos[0].Ports.Client),
		"ADMIN_USER=" + user, "ADMIN_PW=" + pw,
		"SHARDS=" + strings.Join(specs, " "),
	}, pr.logln); err != nil {
		return fmt.Errorf("add shards to %s: %w", in.Name, err)
	}
	// A shard does NOT inherit the cluster's users: those live in the config
	// servers, and a shard keeps its own local user store — which is empty. Every
	// connection that dials a shard member directly authenticates as admin (PMM's
	// exporter, `aioctl connect`, the Data Generator, the manager's Connect tab),
	// so all of them got
	//
	//	(AuthenticationFailed) Authentication failed.
	//
	// Create the admin on each shard's PRIMARY, where the localhost exception
	// still applies because the shard has no users, and let it replicate to that
	// shard's secondaries. The classic frame does the same thing, later, when it
	// creates the PMM user (mongoPMMUserScript).
	for i := 0; i < len(shards); i++ {
		if err := a.aioMongoCreateAdmin(ctx, id, shards[i][0].Ports.Client, sec, pr); err != nil {
			return fmt.Errorf("shard %d of %s: %w", i, in.Name, err)
		}
	}

	pr.logln(fmt.Sprintf("sharded cluster %s assembled (%d shard(s), mongos on 127.0.0.1:%d)",
		in.Name, len(shards), mongos[0].Ports.Client))
	return nil
}

// ------------------------------------------------------------------ scripts

// aioMongoKeyFileScript creates the shared internal-auth keyFile once. Every
// replica set and shard in this container uses it, as a classic multi-node
// cluster does across its members.
const aioMongoKeyFileScript = `set -e
if [ ! -s ` + mongoKeyFile + ` ]; then
  openssl rand -base64 756 > ` + mongoKeyFile + `
fi
id mongod >/dev/null 2>&1 || useradd -r -s /sbin/nologin mongod 2>/dev/null || true
chown mongod:mongod ` + mongoKeyFile + `
chmod 400 ` + mongoKeyFile + `
exit 0`

// aioMongoWaitScript waits until an instance answers a ping on its own port.
const aioMongoWaitScript = `set -e
OK=0
for i in $(seq 1 60); do
  mongosh --quiet --port "$PORT" --eval 'db.adminCommand({ping:1})' >/dev/null 2>&1 && { OK=1; break; }
  sleep 2
done
if [ "$OK" != 1 ]; then
  echo "mongod/mongos on port $PORT did not become reachable:"
  tail -20 "$LOGERR" 2>/dev/null
  exit 1
fi
exit 0`

// aioMongoInitRSScript runs rs.initiate on $PORT and waits for a PRIMARY.
// Idempotent: a re-run finds the set already initiated.
const aioMongoInitRSScript = `set -e
mongosh --quiet --port "$PORT" --eval 'try { rs.initiate('"$RSCFG"') } catch (e) { if (!/already initialized/i.test(e.message)) throw e }'
OK=0
for i in $(seq 1 60); do
  S=$(mongosh --quiet --port "$PORT" --eval 'try{rs.status().myState}catch(e){-1}' 2>/dev/null)
  [ "$S" = "1" ] && { OK=1; break; }
  sleep 2
done
if [ "$OK" != 1 ]; then
  echo "replica set $RS has no PRIMARY:"
  mongosh --quiet --port "$PORT" --eval 'try{rs.status()}catch(e){print(e)}' 2>/dev/null | head -30
  exit 1
fi
exit 0`

// aioMongoCreateAdminScript creates the root admin user via the localhost
// exception, then proves it can authenticate.
//
// It asks whether the credentials already work BEFORE trying to create anything,
// for two reasons. A redeploy would otherwise log
// "Command createUser requires authentication" from every instance — the
// exception closes as soon as the first user exists, so the unauthenticated
// create is refused with a message that reads like a failure and is not the
// "already exists" this used to filter. And it makes the step safe to run against
// a replica-set SECONDARY, which has the user replicated but cannot accept a
// write: no write is attempted when auth already works.
const aioMongoCreateAdminScript = `set -e
if mongosh --quiet --port "$PORT" -u "$ADMIN_USER" -p "$ADMIN_PW" --authenticationDatabase admin --eval 'db.adminCommand({ping:1})' >/dev/null 2>&1; then
  exit 0
fi
mongosh --quiet --port "$PORT" --eval 'db.getSiblingDB("admin").createUser({user:"'"$ADMIN_USER"'",pwd:"'"$ADMIN_PW"'",roles:[{role:"root",db:"admin"}]})' 2>&1 | grep -viE 'already exists' || true
mongosh --quiet --port "$PORT" -u "$ADMIN_USER" -p "$ADMIN_PW" --authenticationDatabase admin --eval 'db.adminCommand({ping:1})' >/dev/null
exit 0`

// aioMongoAddShardsScript registers every shard with the cluster through mongos.
const aioMongoAddShardsScript = `set -e
for s in $SHARDS; do
  mongosh --quiet --port "$PORT" -u "$ADMIN_USER" -p "$ADMIN_PW" --authenticationDatabase admin \
    --eval 'sh.addShard("'"$s"'")' 2>&1 | grep -viE 'already a member|already exists' || true
done
mongosh --quiet --port "$PORT" -u "$ADMIN_USER" -p "$ADMIN_PW" --authenticationDatabase admin \
  --eval 'sh.status()' >/dev/null
exit 0`
