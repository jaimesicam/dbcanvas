package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Data Generator — generates realistic test data for tables in databases provisioned by
// Database Stacks: PostgreSQL here, MySQL in datagen_mysql.go, MongoDB in datagen_mongo.go,
// and whole related schemas (scenarios) in datagen_scn*.go.
// All SQL runs via `docker exec psql` inside the node container, so it works whether or
// not the DB port is published to the host, and reuses the deployment's superuser creds.
//
// Flow: list connections → databases → tables → introspect columns (types, PK/FK,
// identity/generated, pgvector, TimescaleDB) → per-column generator template with smart
// inference → preview → generate (rows/batch/threads, FK-aware sampling) with progress.

// -------------------------------------------------------------------- exec helpers

// dbConn resolves a running DB node to its container, engine, and admin creds.
type dbConn struct {
	ContainerID string
	Engine      string // "postgres" | "mysql" | "mongodb"
	Super       string // admin user (postgres / root / admin)
	Password    string
	StackID     int64  // for joining the stack network (MongoDB driver dials the container IP)
	eng         Engine // the node's provisioning engine (Vagrant VM in a hybrid stack, else Docker)
	// Args are extra client arguments that select ONE server inside the container.
	// Empty for a classic node, where the client's defaults find the only server
	// there is. An All-in-One instance sets --socket/-h+-p and, for PostgreSQL, an
	// absolute client path, because the container holds several servers and the
	// defaults would reach the wrong one — or nothing at all.
	Args []string
	Bin  string // absolute client binary ("" = whatever is on PATH)
	// Prefix runs the client somewhere other than directly in ContainerID. A database
	// an operator deployed lives in a pod, so its prefix is `kubectl exec …` and
	// ContainerID is the k3s server container that has kubectl and the kubeconfig —
	// which is how the Data Generator reaches a cluster it did not create without
	// every query helper below having to know Kubernetes exists.
	Prefix []string
	// OwnClient: Direct is set, and the node's own client in ContainerID still works too,
	// so the bulk paths (COPY, LOAD DATA) that need the server's container stay on.
	OwnClient bool
	// Env is extra environment for every client invocation. A Kubernetes connection
	// needs KUBECONFIG, because its "client" is really kubectl and k3s keeps the
	// admin kubeconfig somewhere kubectl does not look by default.
	Env []string
	// ExecUser is the OS account the client runs as. PostgreSQL's local `peer` auth is
	// why a node's psql runs as `postgres`; inside a pod there is no such switch to
	// make (the container already is that user) and asking for one fails, so a
	// Kubernetes connection leaves it empty.
	ExecUser string
	// Port matters only for the network-dialed engine (MongoDB); the exec-based
	// ones select their server through Args. 0 = the engine's default.
	Port int
	// Direct, when set, reaches the database over a dialled connection instead of a
	// client in a container: a proxy endpoint (datagen_direct.go).
	Direct *dgDirect
	// Addr is the address to dial, set when there is no container to resolve one
	// from. A database an operator deployed is a pod behind a Service, and the
	// Service's own address — a MetalLB LoadBalancer IP, or a k3s node with a
	// NodePort — is on the stack's subnet already, so it is dialled as it stands.
	Addr string
}

// client returns the argv prefix for this connection's CLI.
func (c dbConn) client(name string) []string {
	bin := name
	if c.Bin != "" {
		bin = c.Bin + "/" + name
	}
	argv := append([]string{bin}, c.Args...)
	if len(c.Prefix) > 0 {
		return append(append([]string{}, c.Prefix...), argv...)
	}
	return argv
}

// pgExecUser is the account psql runs as. "postgres" on a node DBCanvas deployed,
// because the image's local rule is peer auth; empty inside a pod, where the
// container is already running as the right user and `su` is not available.
func (c dbConn) pgExecUser() string {
	if len(c.Prefix) > 0 {
		return ""
	}
	if c.ExecUser != "" {
		return c.ExecUser
	}
	return "postgres"
}

// engine returns the connection's provisioning engine. Set by dbConnFor for the
// exec-based (postgres/mysql) paths; the mongodb path dials over the network instead
// and never calls this.
func (c dbConn) engine() Engine { return c.eng }

// engineForType maps a design node type to a Data Generator engine ("" = unsupported).
func engineForType(t string) string {
	switch t {
	case "pg", "patroni", "repmgr", "pgstream", "spock":
		return "postgres"
	case "pxc", "ps", "mysql", "innodb",
		"mariadb", "mariadbrepl", "mariadbgalera",
		"mysqlce", "mysqlcerepl", "mysqlceinnodb":
		return "mysql"
	case "psm", "psmdb", "psmrs":
		return "mongodb"
	}
	return ""
}

func (a *App) dbConnFor(st Stack, target string) (dbConn, bool) {
	if _, ok := proxySplitTarget(target); ok {
		return a.proxyDBConn(st, target)
	}
	if _, ok := k8sSplitTarget(target); ok {
		return a.k8sDBConn(st, target)
	}
	nid, inst := aioSplitTarget(target)
	dep, err := a.store.GetDeployment(st.ID, nid)
	// Provisioning too: a member joining a running cluster is probed for its role while its
	// deploy finishes (join.go), and its container is already there to ask.
	if err != nil || dep.ContainerID == "" || (dep.State != DeployRunning && dep.State != DeployProvisioning) {
		return dbConn{}, false
	}
	if inst != "" {
		return a.aioDBConn(st, dep, inst)
	}
	typ := nodeTypeIn(st, nid)
	engine := engineForType(typ)
	if engine == "" {
		return dbConn{}, false
	}
	eng := a.nodeEngine(st, typ)
	dep = a.reconcileContainerID(withEngine(context.Background(), eng), st.ID, nid, dep)
	c := dbConn{ContainerID: dep.ContainerID, Engine: engine, StackID: st.ID, eng: eng}
	if engine == "mongodb" {
		var s mongoSecrets
		json.Unmarshal(dep.Secrets, &s)
		c.Super = s.AdminUser
		if c.Super == "" {
			c.Super = "admin"
		}
		c.Password = s.AdminPassword
	} else if engine == "postgres" {
		var s pgSecrets
		json.Unmarshal(dep.Secrets, &s)
		c.Super, c.Password = s.Super(), s.SuperPassword
	} else {
		var s pxcSecrets
		json.Unmarshal(dep.Secrets, &s)
		c.Super = s.RootUser
		if c.Super == "" {
			c.Super = "root"
		}
		c.Password = s.RootPassword
	}
	return c, true
}

// nodeTypeIn returns the design node type for nid in stack st.
func nodeTypeIn(st Stack, nid string) string {
	for _, n := range buildDoc(st).Nodes {
		if n.ID == nid {
			return n.Type
		}
	}
	return ""
}

// Super returns the superuser, defaulting to postgres.
func (s pgSecrets) Super() string {
	if s.SuperUser == "" {
		return "postgres"
	}
	return s.SuperUser
}

// queryJSON runs a query whose single-row single-column result is JSON and unmarshals it.
// PostgreSQL: psql runs as the postgres OS user (matching the image's local `peer` auth).
// MySQL: the mysql client authenticates as root via MYSQL_PWD (no password on argv).
func (a *App) queryJSON(ctx context.Context, c dbConn, db, sql string, out any) error {
	if c.Direct != nil {
		return a.directQueryJSON(ctx, c, db, sql, out)
	}
	var res ExecResult
	var err error
	if c.Engine == "mysql" {
		args := append(c.client("mysql"), "-u", c.Super, "-N", "--raw", "-B")
		if db != "" {
			args = append(args, "-D", db)
		}
		res, err = c.engine().ExecInput(ctx, c.ContainerID, "", args,
			append([]string{"MYSQL_PWD=" + c.Password}, c.Env...), []byte(sql))
	} else {
		res, err = c.engine().ExecAs(ctx, c.ContainerID, c.pgExecUser(),
			append(c.client("psql"), "-U", c.Super, "-d", db, "-tAqc", sql), c.Env)
	}
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return fmt.Errorf("%s", strings.TrimSpace(res.Stderr))
	}
	txt := strings.TrimSpace(res.Stdout)
	if txt == "" || txt == "NULL" {
		txt = "null"
	}
	return json.Unmarshal([]byte(txt), out)
}

// execSQL runs a statement (INSERT etc.). SQL is piped via stdin — not argv — so large
// multi-row INSERT batches can't hit the OS argument-length limit.
func (a *App) execSQL(ctx context.Context, c dbConn, db, sql string) error {
	if c.Direct != nil {
		return a.directExec(ctx, c, db, sql)
	}
	var res ExecResult
	var err error
	if c.Engine == "mysql" {
		res, err = c.engine().ExecInput(ctx, c.ContainerID, "",
			append(c.client("mysql"), "-u", c.Super, "-D", db),
			append([]string{"MYSQL_PWD=" + c.Password}, c.Env...), []byte(sql))
	} else {
		res, err = c.engine().ExecInput(ctx, c.ContainerID, c.pgExecUser(),
			append(c.client("psql"), "-v", "ON_ERROR_STOP=1", "-U", c.Super, "-d", db, "-q", "-f", "-"), c.Env, []byte(sql))
	}
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return fmt.Errorf("%s", strings.TrimSpace(res.Stderr))
	}
	return nil
}

// -------------------------------------------------------------------- HTTP: connections

type dgConnection struct {
	StackID   int64  `json:"stackId"`
	StackName string `json:"stackName"`
	NodeID    string `json:"nodeId"`
	Label     string `json:"label"`
	Engine    string `json:"engine"` // postgres | mysql | mongodb
	Type      string `json:"type"`   // the node type (pg, patroni, ps, pxc, psmrs, …)
	// Role is "replica" for a member that refuses writes (it is listed, marked, so the
	// picker can say why rather than let an insert fail), "proxy" for a proxy endpoint.
	Role string `json:"role,omitempty"`
	Via  string `json:"via,omitempty"` // a proxy: what it fronts ("Percona XtraDB Cluster")
}

// handleDataGenConnections lists running PostgreSQL nodes across the user's stacks.
func (a *App) handleDataGenConnections(w http.ResponseWriter, r *http.Request) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	stacks, _ := a.store.ListStacks()
	out := []dgConnection{}
	for _, s := range stacks {
		// ListStacks omits design_json; reload the full stack so buildDoc sees its nodes.
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		doc := buildDoc(st)
		// The Explorer's view of the stack: each member's role, and the proxy endpoints.
		dex := a.dexStackTargets(context.Background(), st)
		roles := map[string]string{}
		for _, t := range dex {
			if t.Conn.NodeID != "" && t.Conn.Role == "replica" {
				roles[t.Conn.NodeID] = "replica"
			}
		}
		for _, n := range doc.Nodes {
			// An All-in-One node offers one connection per database instance.
			if n.Type == "aio" {
				dep, err := a.store.GetDeployment(st.ID, n.ID)
				if err != nil || dep.State != DeployRunning {
					continue
				}
				for _, m := range aioTargetableInstances(dep) {
					eng := aioEngineForKind(m.Kind)
					// Same rule as below: a sharded cluster only accepts writes
					// through its router.
					if m.Kind == "psmdbsharded" && m.Role != "mongos" {
						continue
					}
					out = append(out, dgConnection{
						StackID: st.ID, StackName: st.Name,
						NodeID: aioJoinTarget(n.ID, m.Inst),
						Label:  aioTargetLabel(n.Label, m), Engine: eng, Type: m.Kind,
					})
				}
				continue
			}
			engine := engineForType(n.Type)
			if engine == "" {
				continue
			}
			// A sharded cluster (psmdb) only accepts writes through its mongos router; offering a
			// config/shard member would just fail with "not master". A plain replica set (psmrs)
			// or standalone is a valid target as-is (the picked node must be the primary).
			if n.Type == "psmdb" && n.Role != "mongos" {
				continue
			}
			if dep, err := a.store.GetDeployment(st.ID, n.ID); err != nil || dep.State != DeployRunning {
				continue
			}
			out = append(out, dgConnection{
				StackID: st.ID, StackName: st.Name, NodeID: n.ID,
				Label: n.Label, Engine: engine, Type: n.Type, Role: roles[n.ID],
			})
		}
		// The databases an operator deployed inside this stack's Kubernetes frames.
		out = append(out, a.k8sDataGenConnections(context.Background(), st)...)
		// Standalone Valkey nodes: keys rather than rows (datagen_valkey_run.go).
		out = append(out, a.valkeyConnections(context.Background(), st, dex)...)
		// Proxy endpoints that take writes, reached over a dialled connection (datagen_direct.go).
		for _, t := range dex {
			c := t.Conn
			if !isProxyConnKind(c.Kind) || c.ReadOnly || c.Role == "replica" || (c.Engine != dexMySQL && c.Engine != dexPostgres) {
				continue
			}
			out = append(out, dgConnection{
				StackID: st.ID, StackName: st.Name, NodeID: proxyTargetID(c.ID),
				Label: c.Label, Engine: c.Engine, Type: c.Kind, Role: "proxy", Via: c.Product,
			})
		}
		// Which members refuse writes right now (a Patroni leader moves).
		for id, role := range a.liveRoles(st, out) {
			for i := range out {
				if out[i].StackID == st.ID && out[i].NodeID == id {
					out[i].Role = role
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// loadDGNode resolves + authorizes a stack/node and returns a live dbConn.
func (a *App) loadDGNode(w http.ResponseWriter, r *http.Request) (dbConn, bool) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return dbConn{}, false
	}
	c, ok := a.dgConnFor(st, r.PathValue("nid"))
	if !ok {
		writeErr(w, http.StatusConflict, "node is not running, or is not a database the Data Generator can target")
		return dbConn{}, false
	}
	return c, true
}

// handleDataGenDatabases lists non-template databases.
func (a *App) handleDataGenDatabases(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadDGNode(w, r)
	if !ok {
		return
	}
	dbs, err := a.dgDatabases(r.Context(), c)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, dbs)
}

// dgDatabases lists a node's user databases.
func (a *App) dgDatabases(ctx context.Context, c dbConn) ([]string, error) {
	var dbs []string
	var err error
	switch c.Engine {
	case "mongodb":
		return a.mongoDatabases(ctx, c)
	case "mysql":
		err = a.queryJSON(ctx, c, "",
			`SELECT COALESCE(JSON_ARRAYAGG(schema_name),JSON_ARRAY()) FROM information_schema.schemata WHERE schema_name NOT IN ('mysql','information_schema','performance_schema','sys')`, &dbs)
	default:
		err = a.queryJSON(ctx, c, "postgres",
			`SELECT COALESCE(json_agg(datname ORDER BY datname),'[]') FROM pg_database WHERE datistemplate=false AND datallowconn`, &dbs)
	}
	if dbs == nil {
		dbs = []string{}
	}
	return dbs, err
}

type dgTable struct {
	Schema      string `json:"schema"`
	Table       string `json:"table"`
	EstRows     int64  `json:"estRows"`
	Exact       bool   `json:"exact,omitempty"`       // the count is exact, not an estimate
	Partitioned bool   `json:"partitioned,omitempty"` // a partitioned parent (its partitions are not listed)
}

// handleDataGenTables lists user tables (schema + row count) in a database. Partitions are
// left out: a partitioned table is filled through its parent.
func (a *App) handleDataGenTables(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadDGNode(w, r)
	if !ok {
		return
	}
	db, ok := dbParam(w, r, c)
	if !ok {
		return
	}
	all, err := a.dgTables(r.Context(), c, db)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// A scenario's marker table records how the data set was made; random rows in it
	// would make the data set unrecognisable, so it is not offered as a target.
	tables := make([]dgTable, 0, len(all))
	for _, t := range all {
		if t.Table != scnMarker {
			tables = append(tables, t)
		}
	}
	writeJSON(w, http.StatusOK, tables)
}

func (a *App) dgTables(ctx context.Context, c dbConn, db string) ([]dgTable, error) {
	if c.Engine == "mongodb" {
		return a.mongoCollections(ctx, c, db)
	}
	var tables []dgTable
	var q string
	if c.Engine == "mysql" {
		// information_schema caches table_rows for a day by default; read it fresh.
		q = fmt.Sprintf(`SET SESSION information_schema_stats_expiry=0;
		SELECT COALESCE(JSON_ARRAYAGG(JSON_OBJECT('schema',table_schema,'table',table_name,'estRows',IFNULL(table_rows,0))),JSON_ARRAY())
		  FROM information_schema.tables WHERE table_type='BASE TABLE' AND table_schema=%s`, sqlLitFor("mysql", db))
	} else {
		// reltuples is -1 until a table is analyzed and lags after a fill; a small table is
		// counted exactly instead.
		q = `SELECT COALESCE(json_agg(t ORDER BY t.schema, t.table),'[]') FROM (
		  SELECT n.nspname AS schema, c.relname AS table, c.relkind='p' AS partitioned,
		    (c.relpages < 2000 OR c.reltuples < 0) AS exact,
		    CASE WHEN c.relpages < 2000 OR c.reltuples < 0 THEN
		      (xpath('/row/n/text()', query_to_xml(format('SELECT count(*) AS n FROM %I.%I', n.nspname, c.relname), false, true, '')))[1]::text::bigint
		    ELSE c.reltuples::bigint END AS "estRows"
		  FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		  WHERE c.relkind IN ('r','p') AND NOT c.relispartition
		    AND n.nspname NOT IN ('pg_catalog','information_schema','_timescaledb_internal','_timescaledb_catalog','_timescaledb_config','timescaledb_information','timescaledb_experimental')
		    AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%') t`
	}
	if err := a.queryJSON(ctx, c, db, q, &tables); err != nil {
		return nil, err
	}
	if tables == nil {
		tables = []dgTable{}
	}
	sort.Slice(tables, func(i, j int) bool {
		if tables[i].Schema != tables[j].Schema {
			return tables[i].Schema < tables[j].Schema
		}
		return tables[i].Table < tables[j].Table
	})
	return tables, nil
}

// -------------------------------------------------------------------- columns + inference

// dgFK is one column's place in a foreign key. A composite key's columns share Constraint;
// Index is the column's position in it, so all of them take their values from one parent row.
type dgFK struct {
	Schema     string   `json:"schema"`
	Table      string   `json:"table"`
	Column     string   `json:"column"` // the referenced column this one matches
	Constraint string   `json:"constraint"`
	Columns    []string `json:"columns"`    // this table's columns in the key, in order
	RefColumns []string `json:"refColumns"` // the referenced columns, in the same order
	Index      int      `json:"index"`
	Self       bool     `json:"self,omitempty"` // references its own table
}

// dgPartBound is what a partitioned table's partitions accept for the partition key: the
// generator draws a partition, then a value inside it, so every row has a home.
type dgPartBound struct {
	TimeRanges [][2]time.Time `json:"timeRanges,omitempty"`
	IntRanges  [][2]int64     `json:"intRanges,omitempty"`
	Values     []string       `json:"values,omitempty"`
}

type dgColumn struct {
	Name         string   `json:"name"`
	DataType     string   `json:"dataType"` // formatted type e.g. varchar(50), numeric(10,2); a domain's own name
	UDT          string   `json:"udt"`      // underlying type name (int4, varchar, vector, timestamptz…); a domain's base type
	Nullable     bool     `json:"nullable"`
	Default      string   `json:"default"`
	IsIdentity   bool     `json:"isIdentity"`
	IsGenerated  bool     `json:"isGenerated"`
	IsPrimaryKey bool     `json:"isPrimaryKey"`
	IsUnique     bool     `json:"isUnique"` // unique on its own (a single-column unique index or primary key)
	CharLen      int      `json:"charLen"`
	NumPrecision int      `json:"numPrecision"`
	NumScale     int      `json:"numScale"`
	VectorDim    int      `json:"vectorDim"` // >0 for pgvector and MySQL VECTOR(N) columns
	FK           *dgFK    `json:"fk"`
	Enum         []string `json:"enum"` // enum labels when the type is an enum (or a MySQL SET's members)
	Generator    string   `json:"generator"`
	Generators   []string `json:"generators"` // choices offered in the combobox
	// Kind is the type family that decides the generators (see typeKind); "unsupported"
	// means no generator fits the type and the column must be left to the database or
	// given a constant.
	Kind      string       `json:"kind,omitempty"`
	Domain    string       `json:"domain,omitempty"` // the domain the column's type is, when it is one
	Check     *dgCheck     `json:"check,omitempty"`
	SRID      int          `json:"srid,omitempty"`
	Partition *dgPartBound `json:"partition,omitempty"`
	// MongoDB only. UDT carries the BSON type ("objectId","string","double","int","long",
	// "decimal","bool","date","timestamp","binData","regex","null","object","array",
	// "minKey","maxKey"). Nested shapes recurse through these:
	// Suggest is options the page starts the field's generator with (a reference's
	// collection, a JSON Schema's enum values or range); Note says where the field came from.
	Suggest map[string]any `json:"suggest,omitempty"`
	Note    string         `json:"note,omitempty"`
	Fields  []dgColumn     `json:"fields,omitempty"` // sub-fields when UDT=="object" (embedded document)
	Elem    *dgColumn      `json:"elem,omitempty"`   // element schema when UDT=="array"
	// Options and Skip carry a nested MongoDB field's settings through generation.
	Options  map[string]any `json:"-"`
	Skip     bool           `json:"-"`
	SeqStart int64          `json:"-"` // MongoDB: where a sequential field continues from
}

type dgTableMeta struct {
	Database     string     `json:"database"`
	Schema       string     `json:"schema"`
	Table        string     `json:"table"`
	IsHypertable bool       `json:"isHypertable"`
	TimeColumn   string     `json:"timeColumn"`
	Columns      []dgColumn `json:"columns"`
	// UniqueGroups are the multi-column unique keys (a composite primary key included);
	// single-column ones are the columns' IsUnique.
	UniqueGroups  [][]string `json:"uniqueGroups,omitempty"`
	Partitioned   bool       `json:"partitioned,omitempty"`
	StorageEngine string     `json:"storageEngine,omitempty"` // MySQL: InnoDB, MyISAM, …
	Warnings      []string   `json:"warnings,omitempty"`
	// Signature identifies the table's shape (datagen_templates.go): saved templates with
	// the same one are offered for it.
	Signature string `json:"signature,omitempty"`
}

// handleDataGenColumns introspects one table's columns + metadata and infers a generator.
func (a *App) handleDataGenColumns(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadDGNode(w, r)
	if !ok {
		return
	}
	db, ok := dbParam(w, r, c)
	if !ok {
		return
	}
	meta, err := a.tableMeta(r.Context(), c, db, r.URL.Query().Get("schema"), r.URL.Query().Get("table"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	meta.Signature = templateSignature(c.Engine, meta.Columns)
	writeJSON(w, http.StatusOK, meta)
}

// tableMeta introspects a table and fills each column's inferred generator + choices,
// dispatching to the engine-specific implementation.
func (a *App) tableMeta(ctx context.Context, c dbConn, db, schema, table string) (dgTableMeta, error) {
	if !nameOK(table) {
		return dgTableMeta{}, fmt.Errorf("a table name is required")
	}
	var meta dgTableMeta
	var err error
	switch c.Engine {
	case "mongodb":
		return a.mongoCollectionMeta(ctx, c, db, table)
	case "mysql":
		meta, err = a.myTableMeta(ctx, c, db, schema, table)
	default:
		if db == "" {
			db = "postgres"
		}
		meta, err = a.pgTableMeta(ctx, c, db, schema, table)
	}
	if err != nil {
		return meta, err
	}
	if len(meta.Columns) == 0 {
		return meta, fmt.Errorf("table %s.%s was not found, or has no columns", meta.Schema, table)
	}
	finishMeta(&meta)
	return meta, nil
}

// finishMeta fills each column's kind, inferred generator and choices, once the column
// metadata, keys and checks are all known.
func finishMeta(meta *dgTableMeta) {
	for i := range meta.Columns {
		col := &meta.Columns[i]
		col.Kind = colKind(*col)
		if len(col.Enum) > 0 {
			col.Kind = kText
		}
		col.Generator = inferGenerator(*col, *meta)
		col.Generators = generatorChoices(*col, *meta)
		if col.Kind == kUnsupported && !hasDBDefault(*col) {
			meta.Warnings = append(meta.Warnings, fmt.Sprintf(
				"%s is of type %s, which the generator cannot fill, and it is NOT NULL with no default: give it a Constant, or the insert fails",
				col.Name, col.DataType))
		}
		if col.Check != nil && !col.Check.Handled {
			meta.Warnings = append(meta.Warnings, fmt.Sprintf("%s has a CHECK constraint the generator cannot read (%s); the test insert shows whether the values pass",
				col.Name, col.Check.Expr))
		}
		if col.FK != nil && col.FK.Self && !col.Nullable {
			meta.Warnings = append(meta.Warnings, fmt.Sprintf("%s references its own table and is NOT NULL, so new rows can only point at rows that already exist", col.Name))
		}
	}
}

// pgTableMeta introspects a PostgreSQL table's columns, keys, checks, partitions and
// pgvector/TimescaleDB metadata.
func (a *App) pgTableMeta(ctx context.Context, c dbConn, db, schema, table string) (dgTableMeta, error) {
	if schema == "" {
		schema = "public"
	}
	meta := dgTableMeta{Database: db, Schema: schema, Table: table}
	rel := fmt.Sprintf(`(SELECT c.oid FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=%s AND c.relname=%s)`,
		sqlLit(schema), sqlLit(table))

	// Columns. The "true" type is a domain's base type; DataType keeps the domain's name.
	var cols []struct {
		dgColumn
		DomainChecks []string `json:"domainChecks"`
		IsDomain     bool     `json:"isDomain"`
	}
	colQ := fmt.Sprintf(`SELECT COALESCE(json_agg(x ORDER BY x.ord),'[]') FROM (
	  SELECT a.attnum AS ord, a.attname AS name,
	    format_type(tt.oid, information_schema._pg_truetypmod(a.*, t.*)) AS "dataType",
	    tt.typname AS udt,
	    t.typtype='d' AS "isDomain",
	    CASE WHEN t.typtype='d' THEN t.typname ELSE '' END AS domain,
	    NOT a.attnotnull AS nullable,
	    COALESCE(pg_get_expr(ad.adbin, ad.adrelid),'') AS default,
	    (a.attidentity <> '') AS "isIdentity",
	    (a.attgenerated <> '') AS "isGenerated",
	    COALESCE(information_schema._pg_char_max_length(tt.oid, information_schema._pg_truetypmod(a.*, t.*)),0) AS "charLen",
	    COALESCE(information_schema._pg_numeric_precision(tt.oid, information_schema._pg_truetypmod(a.*, t.*)),0) AS "numPrecision",
	    COALESCE(information_schema._pg_numeric_scale(tt.oid, information_schema._pg_truetypmod(a.*, t.*)),0) AS "numScale",
	    CASE WHEN tt.typname IN ('vector','halfvec','sparsevec')
	         THEN COALESCE(NULLIF(regexp_replace(format_type(a.atttypid,a.atttypmod),'[^0-9]','','g'),'')::int,0) ELSE 0 END AS "vectorDim",
	    CASE WHEN tt.typtype='e' THEN (SELECT json_agg(e.enumlabel ORDER BY e.enumsortorder) FROM pg_enum e WHERE e.enumtypid=tt.oid) ELSE NULL END AS enum,
	    CASE WHEN t.typtype='d' THEN (SELECT json_agg(pg_get_constraintdef(dc.oid)) FROM pg_constraint dc WHERE dc.contypid=t.oid) ELSE NULL END AS "domainChecks"
	  FROM pg_attribute a
	  JOIN pg_type t ON t.oid=a.atttypid
	  JOIN pg_type tt ON tt.oid=information_schema._pg_truetypid(a.*, t.*)
	  LEFT JOIN pg_attrdef ad ON ad.adrelid=a.attrelid AND ad.adnum=a.attnum
	  WHERE a.attrelid=%s AND a.attnum>0 AND NOT a.attisdropped) x`, rel)
	if err := a.queryJSON(ctx, c, db, colQ, &cols); err != nil {
		return meta, err
	}

	// Unique keys and the primary key, as column lists.
	var keys []struct {
		PK   bool     `json:"pk"`
		Cols []string `json:"cols"`
	}
	if err := a.queryJSON(ctx, c, db, fmt.Sprintf(`SELECT COALESCE(json_agg(json_build_object('pk', i.indisprimary,
	    'cols', (SELECT json_agg(a.attname ORDER BY k.ord) FROM unnest(i.indkey) WITH ORDINALITY k(attnum, ord)
	             JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=k.attnum))),'[]')
	  FROM pg_index i WHERE i.indrelid=%s AND (i.indisprimary OR i.indisunique) AND i.indpred IS NULL AND i.indexprs IS NULL`, rel), &keys); err != nil {
		return meta, fmt.Errorf("reading keys: %v", err)
	}

	// Foreign keys, one entry per constraint with its columns in order.
	var fkRows []struct {
		Name      string   `json:"name"`
		RefSchema string   `json:"refSchema"`
		RefTable  string   `json:"refTable"`
		Cols      []string `json:"cols"`
		RefCols   []string `json:"refCols"`
	}
	if err := a.queryJSON(ctx, c, db, fmt.Sprintf(`SELECT COALESCE(json_agg(json_build_object('name', con.conname,
	    'refSchema', rn.nspname, 'refTable', rc.relname,
	    'cols', (SELECT json_agg(a.attname ORDER BY k.ord) FROM unnest(con.conkey) WITH ORDINALITY k(attnum, ord)
	             JOIN pg_attribute a ON a.attrelid=con.conrelid AND a.attnum=k.attnum),
	    'refCols', (SELECT json_agg(a.attname ORDER BY k.ord) FROM unnest(con.confkey) WITH ORDINALITY k(attnum, ord)
	             JOIN pg_attribute a ON a.attrelid=con.confrelid AND a.attnum=k.attnum))),'[]')
	  FROM pg_constraint con JOIN pg_class rc ON rc.oid=con.confrelid JOIN pg_namespace rn ON rn.oid=rc.relnamespace
	  WHERE con.contype='f' AND con.conrelid=%s`, rel), &fkRows); err != nil {
		return meta, fmt.Errorf("reading foreign keys: %v", err)
	}

	// Table CHECK constraints.
	var checks []struct {
		Name string `json:"name"`
		Def  string `json:"def"`
	}
	if err := a.queryJSON(ctx, c, db, fmt.Sprintf(`SELECT COALESCE(json_agg(json_build_object('name', conname, 'def', pg_get_constraintdef(oid))),'[]')
	  FROM pg_constraint WHERE contype='c' AND conrelid=%s`, rel), &checks); err != nil {
		return meta, fmt.Errorf("reading CHECK constraints: %v", err)
	}

	// Partitioning: the key column and every leaf partition's bound.
	var part []struct {
		Strategy string   `json:"strategy"`
		Key      string   `json:"key"`
		Bounds   []string `json:"bounds"`
	}
	if err := a.queryJSON(ctx, c, db, fmt.Sprintf(`SELECT COALESCE(json_agg(json_build_object('strategy', pt.partstrat,
	    'key', (SELECT a.attname FROM pg_attribute a WHERE a.attrelid=pt.partrelid AND a.attnum=pt.partattrs[0]),
	    'bounds', (SELECT json_agg(pg_get_expr(pc.relpartbound, pc.oid)) FROM pg_inherits i JOIN pg_class pc ON pc.oid=i.inhrelid WHERE i.inhparent=pt.partrelid))),'[]')
	  FROM pg_partitioned_table pt WHERE pt.partrelid=%s`, rel), &part); err != nil {
		return meta, fmt.Errorf("reading partitions: %v", err)
	}

	// TimescaleDB hypertable, only where the extension is installed.
	var hasTS []string
	a.queryJSON(ctx, c, db, `SELECT COALESCE(json_agg(extname),'[]') FROM pg_extension WHERE extname='timescaledb'`, &hasTS)
	if len(hasTS) > 0 {
		var hyper []struct {
			TimeColumn string `json:"timeColumn"`
		}
		if err := a.queryJSON(ctx, c, db, fmt.Sprintf(`SELECT COALESCE(json_agg(h),'[]') FROM (
		  SELECT column_name AS "timeColumn" FROM timescaledb_information.dimensions
		  WHERE hypertable_schema=%s AND hypertable_name=%s AND dimension_type='Time' LIMIT 1) h`,
			sqlLit(schema), sqlLit(table)), &hyper); err == nil && len(hyper) == 1 {
			meta.IsHypertable = true
			meta.TimeColumn = hyper[0].TimeColumn
		}
	}

	meta.Columns = make([]dgColumn, len(cols))
	for i, x := range cols {
		col := x.dgColumn
		for _, dc := range x.DomainChecks {
			for _, ck := range parseChecks(col.Domain, dc) {
				col.Check = mergeCheck(col.Check, ck)
			}
		}
		meta.Columns[i] = col
	}
	applyKeys(&meta, keys2(keys))
	applyFKs(&meta, schema, table, fkRows2(fkRows))
	for _, ck := range checks {
		applyCheck(&meta, ck.Name, ck.Def)
	}
	if len(part) == 1 {
		meta.Partitioned = true
		applyPartition(&meta, part[0].Strategy, part[0].Key, part[0].Bounds)
	}
	return meta, nil
}

type dgKey struct {
	PK   bool
	Cols []string
}

type dgFKRow struct {
	Name, RefSchema, RefTable string
	Cols, RefCols             []string
}

func keys2[T any](in []T) []dgKey {
	var out []dgKey
	for _, k := range in {
		b, _ := json.Marshal(k)
		var x struct {
			PK   bool     `json:"pk"`
			Cols []string `json:"cols"`
		}
		json.Unmarshal(b, &x)
		out = append(out, dgKey{PK: x.PK, Cols: x.Cols})
	}
	return out
}

func fkRows2[T any](in []T) []dgFKRow {
	var out []dgFKRow
	for _, k := range in {
		b, _ := json.Marshal(k)
		var x struct {
			Name      string   `json:"name"`
			RefSchema string   `json:"refSchema"`
			RefTable  string   `json:"refTable"`
			Cols      []string `json:"cols"`
			RefCols   []string `json:"refCols"`
		}
		json.Unmarshal(b, &x)
		out = append(out, dgFKRow{Name: x.Name, RefSchema: x.RefSchema, RefTable: x.RefTable, Cols: x.Cols, RefCols: x.RefCols})
	}
	return out
}

// applyKeys marks primary-key members, columns unique on their own, and multi-column keys.
func applyKeys(meta *dgTableMeta, keys []dgKey) {
	idx := colIndex(meta)
	for _, k := range keys {
		if k.PK {
			for _, n := range k.Cols {
				if i, ok := idx[n]; ok {
					meta.Columns[i].IsPrimaryKey = true
				}
			}
		}
		if len(k.Cols) == 1 {
			if i, ok := idx[k.Cols[0]]; ok {
				meta.Columns[i].IsUnique = true
			}
		} else if len(k.Cols) > 1 {
			meta.UniqueGroups = append(meta.UniqueGroups, k.Cols)
		}
	}
}

// applyFKs attaches each foreign key to its columns.
func applyFKs(meta *dgTableMeta, schema, table string, fks []dgFKRow) {
	idx := colIndex(meta)
	for _, f := range fks {
		if len(f.Cols) == 0 || len(f.Cols) != len(f.RefCols) {
			continue
		}
		for pos, n := range f.Cols {
			i, ok := idx[n]
			if !ok {
				continue
			}
			meta.Columns[i].FK = &dgFK{Schema: f.RefSchema, Table: f.RefTable, Column: f.RefCols[pos],
				Constraint: f.Name, Columns: f.Cols, RefColumns: f.RefCols, Index: pos,
				Self: f.RefSchema == schema && f.RefTable == table}
		}
	}
}

// applyCheck attaches what a table CHECK constraint says to the columns it names.
func applyCheck(meta *dgTableMeta, name, def string) {
	idx := colIndexLower(meta)
	for col, ck := range parseChecks(name, def) {
		if i, ok := idx[col]; ok {
			meta.Columns[i].Check = mergeCheck(meta.Columns[i].Check, ck)
		}
	}
}

func colIndex(meta *dgTableMeta) map[string]int {
	m := map[string]int{}
	for i, c := range meta.Columns {
		m[c.Name] = i
	}
	return m
}

func colIndexLower(meta *dgTableMeta) map[string]int {
	m := map[string]int{}
	for i, c := range meta.Columns {
		m[strings.ToLower(c.Name)] = i
	}
	return m
}

var reBoundRange = mustRe(`(?i)FOR VALUES FROM \((.*)\) TO \((.*)\)`)
var reBoundIn = mustRe(`(?i)FOR VALUES IN \((.*)\)`)

// applyPartition reads a PostgreSQL partitioned table's bounds for its key column. A DEFAULT
// partition takes anything, so it leaves the key unconstrained.
func applyPartition(meta *dgTableMeta, strategy, key string, bounds []string) {
	idx := colIndex(meta)
	i, ok := idx[key]
	if !ok {
		return
	}
	pb := &dgPartBound{}
	parseT := func(s string) (time.Time, bool) {
		s = strings.Trim(strings.TrimSpace(s), "'")
		for _, l := range []string{"2006-01-02 15:04:05-07", "2006-01-02 15:04:05.999999-07", "2006-01-02 15:04:05", "2006-01-02"} {
			if t, err := time.Parse(l, s); err == nil {
				return t.UTC(), true
			}
		}
		return time.Time{}, false
	}
	for _, b := range bounds {
		if strings.EqualFold(strings.TrimSpace(b), "DEFAULT") {
			return
		}
		switch {
		case reBoundRange.MatchString(b):
			m := reBoundRange.FindStringSubmatch(b)
			lo, hi := strings.TrimSpace(m[1]), strings.TrimSpace(m[2])
			if tl, ok := parseT(lo); ok {
				th, ok2 := parseT(hi)
				if !ok2 {
					th = tl.AddDate(1, 0, 0)
				}
				pb.TimeRanges = append(pb.TimeRanges, [2]time.Time{tl, th})
			} else if il, err := strconv.ParseInt(strings.Trim(lo, "'"), 10, 64); err == nil {
				ih, err := strconv.ParseInt(strings.Trim(hi, "'"), 10, 64)
				if err != nil {
					ih = il + 1_000_000
				}
				pb.IntRanges = append(pb.IntRanges, [2]int64{il, ih})
			} else if strings.EqualFold(lo, "MINVALUE") {
				if th, ok := parseT(hi); ok {
					pb.TimeRanges = append(pb.TimeRanges, [2]time.Time{th.AddDate(-1, 0, 0), th})
				}
			}
		case reBoundIn.MatchString(b):
			pb.Values = append(pb.Values, quotedList(reBoundIn.FindStringSubmatch(b)[1])...)
		}
	}
	if len(pb.TimeRanges)+len(pb.IntRanges)+len(pb.Values) > 0 {
		meta.Columns[i].Partition = pb
	}
}

// nameOK accepts any identifier a server would: not empty, no NUL, of sensible length.
// Every name is quoted (qIdent) or passed as a literal (sqlLit) wherever it is used.
func nameOK(s string) bool { return s != "" && len(s) <= 128 && !strings.ContainsRune(s, 0) }

// dbParam returns the ?db= value. An empty one is the engine's default (postgres on
// PostgreSQL); a malformed one is refused, never replaced.
func dbParam(w http.ResponseWriter, r *http.Request, c dbConn) (string, bool) {
	db := r.URL.Query().Get("db")
	if db == "" {
		if c.Engine == "postgres" {
			return "postgres", true
		}
		writeErr(w, http.StatusBadRequest, "db is required")
		return "", false
	}
	if !nameOK(db) {
		writeErr(w, http.StatusBadRequest, "invalid database name")
		return "", false
	}
	return db, true
}

// sqlLit renders a PostgreSQL string literal (single-quote escaped). MySQL callers use
// sqlLitFor("mysql", …), which also escapes backslashes.
func sqlLit(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
