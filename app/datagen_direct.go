package main

// datagen_direct.go — the Data Generator over a dialled connection (F10, and the throughput
// item of section 3). Go drivers open through the stack's network, as the Database Explorer
// does (dbexplorer_open.go), with the account the Explorer uses. queryJSON and execSQL take
// that route when Direct is set:
//   - a proxy endpoint (ProxySQL, HAProxy, PgBouncer, MySQL Router) has no client of its own
//     and its whole point is to be dialled, so it is reached only this way, and the bulk
//     path (COPY, LOAD DATA), which needs the server's container, stays off;
//   - an ordinary MySQL or PostgreSQL node is dialled too (dgConnFor), with its own client in
//     its container kept as the fallback when it cannot be, and for the bulk path.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-sql-driver/mysql"
	"go.mongodb.org/mongo-driver/bson"
)

// dgDirect opens one pool per database, shared by every job on the endpoint.
type dgDirect struct {
	key  string // the Explorer connection id
	open func(db string) (*sql.DB, error)
}

var (
	dgDirectMu    sync.Mutex
	dgDirectPools = map[string]*sql.DB{}
)

func (d *dgDirect) pool(db string) (*sql.DB, error) {
	dgDirectMu.Lock()
	defer dgDirectMu.Unlock()
	k := d.key + "\x00" + db
	if p := dgDirectPools[k]; p != nil {
		return p, nil
	}
	p, err := d.open(db)
	if err != nil {
		return nil, err
	}
	p.SetMaxOpenConns(dgMaxThreads + 2)
	p.SetMaxIdleConns(4)
	p.SetConnMaxIdleTime(2 * time.Minute)
	dgDirectPools[k] = p
	return p, nil
}

// forget closes and drops the pool for db: the database was dropped, or its sessions ended.
func (d *dgDirect) forget(db string) {
	dgDirectMu.Lock()
	k := d.key + "\x00" + db
	p := dgDirectPools[k]
	delete(dgDirectPools, k)
	dgDirectMu.Unlock()
	if p != nil {
		p.Close()
	}
}

// sessionGone is an error from a pooled session the server ended while it sat idle:
// terminated by an administrator (a dropped database, pg_terminate_backend), a shutdown or a
// failover. The server says so before anything is read, so the statement never ran and is
// safe to try once more on a new session. Errors that could come after a statement ran (a
// reset or EOF mid-way) are not retried: a script could run twice. MySQL's driver checks a
// pooled session before using it, so it does not get here.
func sessionGone(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	for _, m := range []string{"SQLSTATE 57P01", "SQLSTATE 57P02", "SQLSTATE 57P03", "driver: bad connection"} {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

func (a *App) directQueryJSON(ctx context.Context, c dbConn, db, q string, out any) error {
	err := a.directQueryJSONOnce(ctx, c, db, q, out)
	if sessionGone(err) {
		c.Direct.forget(db)
		err = a.directQueryJSONOnce(ctx, c, db, q, out)
	}
	return err
}

func (a *App) directQueryJSONOnce(ctx context.Context, c dbConn, db, q string, out any) error {
	p, err := c.Direct.pool(db)
	if err != nil {
		return err
	}
	var s sql.NullString
	if err := p.QueryRowContext(ctx, q).Scan(&s); err != nil && err != sql.ErrNoRows {
		return err
	}
	txt := strings.TrimSpace(s.String)
	if !s.Valid || txt == "" {
		txt = "null"
	}
	return json.Unmarshal([]byte(txt), out)
}

// directExec runs a script on one pooled session. A script that fails part way has left its
// transaction open there (the ROLLBACK after the failing statement never ran), and the pool
// would hand that session to the next batch: so a failure ends the transaction first.
func (a *App) directExec(ctx context.Context, c dbConn, db, q string) error {
	err := a.directExecOnce(ctx, c, db, q)
	if sessionGone(err) {
		c.Direct.forget(db)
		err = a.directExecOnce(ctx, c, db, q)
	}
	return err
}

func (a *App) directExecOnce(ctx context.Context, c dbConn, db, q string) error {
	p, err := c.Direct.pool(db)
	if err != nil {
		return err
	}
	conn, err := p.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, q); err != nil {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn.ExecContext(rctx, "ROLLBACK")
		if c.Engine == dexMySQL {
			conn.ExecContext(rctx, "SET autocommit=1")
		}
		cancel()
	}
	return err
}

// proxyDBConn is a dbConn for a proxy endpoint ("proxy:" + the Explorer's connection id).
func (a *App) proxyDBConn(st Stack, target string) (dbConn, bool) {
	connID, ok := proxySplitTarget(target)
	if !ok {
		return dbConn{}, false
	}
	ctx := context.Background()
	t, err := a.dexResolve(ctx, connID)
	if err != nil || t.Conn.StackID != st.ID || !isProxyConnKind(t.Conn.Kind) || t.Conn.ReadOnly || t.Conn.Role == "replica" ||
		(t.Conn.Engine != dexMySQL && t.Conn.Engine != dexPostgres) {
		return dbConn{}, false
	}
	addr, err := a.dexNodeAddr(ctx, t)
	if err != nil {
		return dbConn{}, false
	}
	c := dbConn{ContainerID: t.ContainerID, Engine: t.Conn.Engine, StackID: st.ID, Super: t.User, Password: t.Pass}
	c.Direct = a.directFor(connID, st.ID, t.ContainerID, t.Conn.Engine, addr, t.User, t.Pass)
	return c, true
}

// directFor opens MySQL or PostgreSQL at addr over the stack network.
func (a *App) directFor(key string, stackID int64, containerID, engine, addr, user, pass string) *dgDirect {
	if engine == dexMySQL {
		return a.mysqlDirect(key, stackID, containerID, addr, user, pass)
	}
	return &dgDirect{key: key, open: func(db string) (*sql.DB, error) {
		if db == "" {
			db = "postgres"
		}
		// The simple protocol: a script of several statements is one Exec, and a
		// transaction-pooling PgBouncer has no prepared statements to lose.
		dsn := (&url.URL{Scheme: "postgres", User: url.UserPassword(user, pass), Host: addr, Path: "/" + db,
			RawQuery: "connect_timeout=15&sslmode=prefer&default_query_exec_mode=simple_protocol"}).String()
		return a.openStackDB(stackID, containerID, "pgx", dsn)
	}}
}

// dgConnFor is dbConnFor for the Data Generator: an ordinary MySQL or PostgreSQL node is
// dialled as well. Each batch through the node's client is a container exec — a process, a
// login and a parse of its whole input — where a dialled session takes the next statement
// at once; the client stays as the fallback (and for COPY and LOAD DATA, which read files
// in the server's container). Other uses of dbConnFor — role probes, cluster joins — keep
// the client.
func (a *App) dgConnFor(st Stack, target string) (dbConn, bool) {
	c, ok := a.dbConnFor(st, target)
	if !ok || c.Direct != nil || (c.Engine != dexMySQL && c.Engine != dexPostgres) || len(c.Prefix) > 0 {
		return c, ok
	}
	if _, inst := aioSplitTarget(target); inst != "" {
		return c, ok // an All-in-One instance: several servers in one container, reached by socket
	}
	dep, err := a.store.GetDeployment(st.ID, target)
	if err != nil || dep.State != DeployRunning {
		return c, ok
	}
	user, pass, cok := a.dexCredentials(c.Engine, dep)
	if !cok {
		return c, ok
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	addr, err := a.dexNodeAddr(ctx, dexTarget{Stack: st, ContainerID: c.ContainerID, Port: scDefaultPort(c.Engine),
		Conn: dexConnection{StackID: st.ID}})
	if err != nil {
		return c, ok
	}
	// Keyed by container as well, so a rebuilt node gets new pools.
	d := a.directFor(fmt.Sprintf("node:%d:%s:%s", st.ID, target, c.ContainerID), st.ID, c.ContainerID, c.Engine, addr, user, pass)
	p, err := d.pool("")
	if err != nil || p.PingContext(ctx) != nil {
		return c, ok
	}
	c.Direct, c.OwnClient = d, true
	return c, ok
}

// mysqlDirect opens MySQL over the stack network: a proxy endpoint, or an operator
// cluster's Service (k8sDBConn), which is where `kubectl exec` could not take MYSQL_PWD.
func (a *App) mysqlDirect(key string, stackID int64, containerID, addr, user, pass string) *dgDirect {
	return &dgDirect{key: key, open: func(db string) (*sql.DB, error) {
		cfg := mysql.NewConfig()
		cfg.User, cfg.Passwd, cfg.DBName = user, pass, db
		cfg.Net, cfg.Addr = a.mysqlStackNet(stackID, containerID), addr
		cfg.Timeout = 15 * time.Second
		cfg.AllowNativePasswords = true
		cfg.MultiStatements = true // scripts: DDL, the test insert's transaction
		cfg.TLSConfig = "preferred"
		return sql.Open("mysql", cfg.FormatDSN())
	}}
}

// ------------------------------------------------------------- live roles

// A cluster's primary is not a fact of its design: Patroni elects one, and it moves. So the
// connection list asks each PostgreSQL and MySQL node whether it takes writes, in parallel,
// briefly, and remembers the answers for a few seconds.
var (
	dgRoleMu    sync.Mutex
	dgRoleCache = map[int64]dgRoleEntry{}
)

type dgRoleEntry struct {
	at    time.Time
	roles map[string]string
}

// liveRoles is, for each listed node it could ask, "replica" when it refuses writes now and
// "" when it takes them. It overrides the role the stack's records give a member: those are
// written at deploy, before a Group Replication or Patroni cluster has picked its primary.
func (a *App) liveRoles(st Stack, conns []dgConnection) map[string]string {
	dgRoleMu.Lock()
	if e, ok := dgRoleCache[st.ID]; ok && time.Since(e.at) < 20*time.Second {
		dgRoleMu.Unlock()
		return e.roles
	}
	dgRoleMu.Unlock()
	roles := map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, c := range conns {
		if c.StackID != st.ID || c.Role == "proxy" || strings.Contains(c.NodeID, ":") || (c.Engine != dexPostgres && c.Engine != dexMySQL && c.Type != "psmrs") {
			continue
		}
		wg.Add(1)
		go func(c dgConnection) {
			defer wg.Done()
			dc, ok := a.dbConnFor(st, c.NodeID)
			if !ok {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			if ro, ok := a.probeReadOnly(ctx, c.Engine, dc); ok {
				mu.Lock()
				roles[c.NodeID] = map[bool]string{true: "replica", false: ""}[ro]
				mu.Unlock()
			}
		}(c)
	}
	wg.Wait()
	dgRoleMu.Lock()
	dgRoleCache[st.ID] = dgRoleEntry{at: time.Now(), roles: roles}
	dgRoleMu.Unlock()
	return roles
}

// probeReadOnly asks a node whether it refuses writes now: a PostgreSQL standby, a MySQL
// server with read_only or super_read_only (a replica, a Group Replication secondary), a
// MongoDB secondary. ok is false when it could not tell.
func (a *App) probeReadOnly(ctx context.Context, engine string, dc dbConn) (readOnly, ok bool) {
	if engine == dexMongoDB {
		client, closer, err := a.mongoClientFor(ctx, dc)
		if err != nil {
			return false, false
		}
		defer closer()
		var hello struct {
			Primary bool `bson:"isWritablePrimary"`
		}
		if client.Database("admin").RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&hello) != nil {
			return false, false
		}
		return !hello.Primary, true
	}
	var ro []any
	q := "SELECT json_build_array(pg_is_in_recovery())"
	if engine == dexMySQL {
		q = "SELECT JSON_ARRAY(@@global.read_only OR @@global.super_read_only)"
	}
	if err := a.queryJSON(ctx, dc, "", q, &ro); err != nil || len(ro) != 1 {
		return false, false
	}
	return ro[0] == true || ro[0] == float64(1), true
}

// refuseReadOnly is the error for a job aimed at a node that refuses writes now, naming
// the Group Replication primary when there is one; nil for a node that takes them (or
// cannot say). Proxies and operator databases route writes themselves and are not asked.
func (a *App) refuseReadOnly(st Stack, nid string, c dbConn) error {
	if strings.Contains(nid, ":") || (c.Engine != dexMySQL && c.Engine != dexPostgres && c.Engine != dexMongoDB) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	ro, ok := a.probeReadOnly(ctx, c.Engine, c)
	if !ok || !ro {
		return nil
	}
	label := nodeLabelIn(st, nid)
	hint := "pick the primary, or a proxy that sends writes to it"
	if c.Engine == dexMySQL {
		var p []any
		q := "SELECT COALESCE(JSON_ARRAYAGG(MEMBER_HOST), JSON_ARRAY()) FROM performance_schema.replication_group_members WHERE MEMBER_ROLE = 'PRIMARY'"
		if a.queryJSON(ctx, c, "", q, &p) == nil && len(p) == 1 {
			hint = fmt.Sprintf("its group's primary is %v", p[0])
		}
	}
	return inputErr("%s refuses writes right now (it is a replica): %s", label, hint)
}
