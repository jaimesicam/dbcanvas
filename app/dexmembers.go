package main

// Database Explorer — Across members: the cluster a connection belongs to, and one statement on
// every member of it.
//
// Which servers are "the members" is read from the stack's design (a frame is a cluster), never
// from what the browser sends: a request names one connection, and member ids it asks for have to
// be in that connection's cluster. Each member is an ordinary connection, resolved again
// (dexResolve) when it is opened, so a node that has gone stops being a member.
//
// A statement runs as a read unless the request says otherwise: SQL sessions are put in a
// read-only transaction mode, so a function that writes is refused by the server too. A write runs
// on the one member the request names. Only a server setting, which no cluster replicates, may be
// changed on every member at once.
//
// The parts: dexmembers_state.go (role, lag, cluster state), dexmembers_compare.go (settings,
// accounts, schema, row counts), dexmembers_data.go (is the data the same).

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	dexFanAtOnce   = 8
	dexFanReadTime = 10 * time.Second // role, lag and state: a member that takes longer is reported
	dexOwnTag      = "dbcanvas-dex"
)

func dexMembersRoutes() []apiRoute {
	const base = "/api/dbexplorer/connections/{cid}/members"
	return []apiRoute{
		{Method: "GET", Path: base, Group: gExplorer, Handler: dexShown(m((*App).handleDexMembers)),
			Summary: "The members of the cluster a connection belongs to, each with the role and lag its server reports, and the cluster's state as one row per value. brief=1 lists them without asking the servers."},
		{Method: "POST", Path: "/api/dbexplorer/members/run", Group: gExplorer, Handler: m((*App).handleDexMembersRun),
			Summary: "Run one statement on every member of a connection's cluster, at the same time: a query submission plus {\"members\"}. A write needs {\"writes\": true, \"writer\"} and runs on that member only; a server setting may take {\"each\": true}."},
		{Method: "GET", Path: base + "/settings", Group: gExplorer, Handler: dexShown(m((*App).handleDexMembersSettings)),
			Summary: "Every server setting, one row per name and one value per member, saying which differ and which are expected to."},
		{Method: "GET", Path: base + "/users", Group: gExplorer, Handler: dexShown(m((*App).handleDexMembersUsers)),
			Summary: "The accounts and privileges of each member side by side. Passwords are compared, never returned. The note says which grants or passwords were not read."},
		{Method: "GET", Path: base + "/proxyusers", Group: gExplorer, Handler: dexShown(m((*App).handleDexMembersProxyUsers)),
			Summary: "The users of the ProxySQL or PgBouncer in front of a cluster, an operator's pods included, against the servers' accounts: missing, locked, or with another password. Passwords are compared, never returned."},
		{Method: "GET", Path: base + "/schema", Group: gExplorer, Handler: dexShown(m((*App).handleDexMembersSchema)),
			Summary: "What differs between the members' definitions in one database, or in one table with name (and schema on PostgreSQL): tables with everything on them, views, routines and the rest, as the comparison of two schemas reads them. The note names what is not compared."},
		{Method: "GET", Path: base + "/counts", Group: gExplorer, Handler: dexShown(m((*App).handleDexMembersCounts)),
			Summary: "The row count of every table in a database on each member: the server's estimate, or counted with exact=1."},
		{Method: "GET", Path: base + "/data", Group: gExplorer, Handler: dexShown(m((*App).handleDexMembersData)),
			Summary: "Compare one table's rows between members by checksums over ranges of its primary key, and name the rows that differ. Reads the whole table on every member."},
		{Method: "GET", Path: base + "/key", Group: gExplorer, Handler: dexShown(m((*App).handleDexMembersKey)),
			Summary: "One Valkey key on every member that holds it: its type, expiry, size and whether the content is the same."},
		{Method: "GET", Path: base + "/activity", Group: gExplorer, Handler: m((*App).handleDexMembersActivity),
			Summary: "What every member is doing now, in one list: sessions, who blocks whom (across members on Galera, where it can be known), open transactions and schema changes, each with its member."},
		{Method: "POST", Path: "/api/dbexplorer/members/check", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexMembersCheck),
			Summary: "Run one check on every member of a connection's cluster: {\"connectionId\", \"checkId\", \"database\", \"scope\", \"members\"}. One result with a member column, the notes beside its rows, and why a member has no answer."},
		{Method: "GET", Path: base + "/keys", Group: gExplorer, Handler: dexShown(m((*App).handleDexMembersKeys)),
			Summary: "Keys matching a pattern across every shard of a Valkey cluster, each with the member that holds it."},
	}
}

// dexMember is one server of a cluster.
type dexMember struct {
	ID     string `json:"id"`
	NodeID string `json:"nodeId"`
	Label  string `json:"label"`
	Host   string `json:"host"`
	// Set is the replica set or shard a member belongs to, where a cluster has several.
	Set string `json:"set,omitempty"`
	// Router is a mongos: it holds no data of its own.
	Router bool `json:"router,omitempty"`
	// Config is a config server: it holds the cluster's metadata, not the user's data.
	Config bool `json:"config,omitempty"`
	// Proxy is a proxy's column, beside the servers' (dexmembers_proxy.go).
	Proxy bool `json:"proxy,omitempty"`
	// Hidden: the tree has no connection for it, so no tab can be opened on it.
	Hidden bool `json:"hidden,omitempty"`
	// Linked says how a member of another cluster is joined to this one by a replication line.
	Linked string `json:"linked,omitempty"`
	// What the server says, "" where it was not asked or did not answer.
	Role   string    `json:"role,omitempty"`
	Writer bool      `json:"writer,omitempty"`
	Lag    string    `json:"lag,omitempty"`
	Behind bool      `json:"behind,omitempty"`
	Error  *dexError `json:"error,omitempty"`
}

type dexAbsent struct {
	Label string `json:"label"`
	Why   string `json:"why"`
}

type dexCluster struct {
	Name    string      `json:"name"`
	Kind    string      `json:"kind"`
	Product string      `json:"product"`
	Engine  string      `json:"engine"`
	Members []dexMember `json:"members"`
	Absent  []dexAbsent `json:"absent,omitempty"`
	// Linked are the members of other clusters that replication lines join to this one. They take
	// part only when they are asked for by id.
	Linked []dexMember `json:"linked,omitempty"`
	// Sharded: members hold different rows, so results are worth merging and data is not compared
	// between them.
	Sharded bool `json:"sharded,omitempty"`
	// MultiWriter: every member takes writes (Galera, Spock).
	MultiWriter bool `json:"multiWriter,omitempty"`
	// Mixed: members of more than one cluster were asked for, so what counts within one cluster (a
	// Galera sequence number, one primary) says nothing here.
	Mixed bool `json:"mixed,omitempty"`
	// Why there is nothing to run across, "" when there is.
	Why string `json:"why,omitempty"`
	// Proxies is how many proxies with users of their own stand in front of it.
	Proxies int `json:"proxies,omitempty"`

	design string       // the frame, or the node that stands alone, it was read from
	pods   *k8sEndpoint // an operator's cluster: where its pods are
}

// dexClusterOf finds the cluster t belongs to. It reads the design only.
func (a *App) dexClusterOf(ctx context.Context, t dexTarget) dexCluster {
	c := dexCluster{Engine: t.Conn.Engine, Product: t.Conn.Product, Members: []dexMember{}}
	ref, err := dexParseID(t.Conn.ID)
	if err != nil {
		c.Why = "This connection is not part of a cluster."
		return c
	}
	doc := buildDoc(t.Stack)
	frame, alone := designFrame{}, ""
	switch ref.Shape {
	case dexShapeNode:
		for _, n := range doc.Nodes {
			if n.ID == ref.Target {
				frame, alone = frameByID(doc, n.FrameID), n.ID
			}
		}
	case dexShapeRouter, dexShapeReplSet, dexShapeVKC:
		frame = frameByID(doc, ref.Target)
	case dexShapeHAProxy:
		if f, _, ok := haproxyBackend(doc, ref.Target); ok {
			frame = f
		}
	case dexShapeProxySQL:
		if f, _, ok := backendFrameForProxySQL(doc, ref.Target); ok {
			frame = f
		} else if kind, f, n, ok := proxysqlPGBackend(doc, ref.Target); ok {
			if frame = f; kind == "pg" {
				alone = n.ID
			}
		}
	case dexShapePgBounce:
		if kind, f, n, ok := pgBouncerBackend(doc, ref.Target); ok {
			if frame = f; kind == "pg" {
				alone = n.ID
			}
		}
	case dexShapeAIO:
		return a.dexAIOCluster(ctx, t, ref, c)
	case dexShapeK8s:
		return a.dexPodCluster(ctx, t, c)
	default:
		c.Why = "This connection is not part of a cluster."
		return c
	}
	c.Name, c.Kind = frame.Label, frame.Type
	in, linked := map[string]designNode{}, map[string]string{}
	c.design = firstNonEmpty(frame.ID, alone)
	c.Proxies = len(a.dexProxiesOf(ctx, t.Stack, c))
	joined := dexLinks(doc, c.design)
	for _, n := range doc.Nodes {
		how := joined[firstNonEmpty(n.FrameID, n.ID)]
		switch {
		case frame.ID != "" && n.FrameID == frame.ID || frame.ID == "" && n.ID == alone:
			in[n.ID] = n
		case how != "" && frame.ID == "" && n.FrameID == "":
			// A source and its replicas drawn as nodes of their own are one group.
			in[n.ID], c.Kind = n, "replication"
		case how != "":
			linked[n.ID] = how
		}
	}
	c.Sharded = frame.Type == "psmdb" || frame.Type == "valkeycluster" && frame.ValkeyMode != "sentinel"
	c.MultiWriter = frame.Type == "pxc" || frame.Type == "mariadbgalera" || frame.Type == "spock"
	have := map[string]bool{}
	for _, m := range append(a.dexStackTargets(ctx, t.Stack), a.dexConfigTargets(t.Stack)...) {
		r, err := dexParseID(m.Conn.ID)
		if err != nil || r.Shape != dexShapeNode || m.Conn.Engine != c.Engine {
			continue
		}
		mem := dexMember{ID: m.Conn.ID, NodeID: r.Target, Label: m.Conn.Label, Host: m.Conn.Host, Router: m.Conn.Role == "router",
			Config: m.Conn.Role == "config"}
		if how := linked[r.Target]; how != "" {
			mem.Linked = how
			c.Linked = append(c.Linked, mem)
			continue
		}
		n, ok := in[r.Target]
		if !ok {
			continue
		}
		have[n.ID] = true
		c.Product, mem.Label = m.Conn.Product, n.Label
		if c.Sharded {
			mem.Set = m.ReplicaSet
		}
		c.Members = append(c.Members, mem)
	}
	for _, n := range doc.Nodes {
		if _, ok := in[n.ID]; !ok || have[n.ID] {
			continue
		}
		why := "not running"
		if n.Role == "arbitrator" {
			why = "an arbitrator, which holds no data"
		}
		c.Absent = append(c.Absent, dexAbsent{Label: n.Label, Why: why})
	}
	c.explain()
	return c
}

func (c *dexCluster) explain() {
	if len(c.Members) == 0 {
		c.Why = "No member of this cluster is running."
	} else if len(c.Members) == 1 && len(c.Absent) == 0 && len(c.Linked) == 0 {
		c.Why = "This server stands alone: it is not a member of a cluster in this stack."
	}
}

// dexAIOCluster is a cluster inside one All-in-One node: the instances declared as one group.
func (a *App) dexAIOCluster(ctx context.Context, t dexTarget, ref dexRef, c dexCluster) dexCluster {
	dep, err := a.store.GetDeployment(t.Stack.ID, ref.Target)
	if err != nil {
		c.Why = "This connection is not part of a cluster."
		return c
	}
	inst, _ := dexAIOInst(t)
	own, ok := aioFindInstance(dep, inst)
	if ok && t.proxy() != "" { // the cluster is what the proxy is in front of
		var cfg aioConfig
		_ = json.Unmarshal(dep.Config, &cfg)
		n := nodeByID(buildDoc(t.Stack), ref.Target)
		if decl := dexAIODecl(n, own); decl != nil {
			var behind []aioInstanceRuntime
			if _, behind, ok = aioProxyBackend(n, cfg, *decl); ok {
				own = behind[0]
			}
		}
	}
	if !ok || own.Group == "" {
		c.Name = firstNonEmpty(own.Inst, ref.Extra)
		c.Why = "This server stands alone: it is not a member of a cluster in this stack."
		return c
	}
	c.Name, c.Kind = own.Group, own.Kind
	c.design = aioJoinTarget(ref.Target, own.Group)
	c.Proxies = len(a.dexProxiesOf(ctx, t.Stack, c))
	c.Sharded = own.Kind == "psmdbsharded"
	for _, m := range aioRuntimeInstances(dep) {
		if !m.Ready || m.Group != own.Group || aioEngineForKind(m.Kind) != c.Engine {
			continue
		}
		c.Members = append(c.Members, dexMember{
			ID:     dexRef{StackID: t.Stack.ID, Shape: dexShapeAIO, Target: ref.Target, Extra: m.Inst}.String(),
			NodeID: ref.Target, Label: m.Inst, Host: m.FQDN, Router: m.Role == "mongos",
			Config: m.Role == "config",
		})
	}
	c.explain()
	return c
}

// pick narrows a cluster to the ids asked for. An id that is not a member is an error: the
// request may only reach what its connection's cluster holds.
func (c *dexCluster) pick(ids []string) error {
	if c.Why != "" && len(c.Members) == 0 {
		return fmt.Errorf("%s", c.Why)
	}
	if len(ids) == 0 {
		return nil
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var out []dexMember
	for _, m := range append(slices.Clone(c.Members), c.Linked...) {
		if want[m.ID] {
			out = append(out, m)
			delete(want, m.ID)
			c.Mixed = c.Mixed || m.Linked != ""
		}
	}
	if len(want) > 0 {
		return fmt.Errorf("a member that was asked for is not in this cluster, or is not running")
	}
	c.Members = out
	return nil
}

// ---------------------------------------------------------------- the fan

// dexFanned is one member's part of a read across the cluster. AtMs is when its read began,
// counted from the first one's, so the page can say how far apart the reads were.
type dexFanned[T any] struct {
	Val  T
	Err  *dexError
	AtMs float64
	Ms   float64
}

// dexFan opens every member and runs fn on each, a few at a time, each with its own time limit.
// What goes wrong on one member is that member's result.
func dexFan[T any](ctx context.Context, a *App, ms []dexMember, limit time.Duration, fn func(ctx context.Context, i int, t dexTarget, ad dexAdapter) (T, error)) []dexFanned[T] {
	out := make([]dexFanned[T], len(ms))
	sem := make(chan struct{}, dexFanAtOnce)
	t0 := time.Now()
	var wg sync.WaitGroup
	for i := range ms {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r := &out[i]
			mctx, cancel := context.WithTimeout(ctx, limit)
			defer cancel()
			engine := ""
			err := func() error {
				t, err := a.dexResolve(mctx, ms[i].ID)
				if err != nil {
					return err
				}
				engine = t.Conn.Engine
				ad, err := a.dexOpen(mctx, t)
				if err != nil {
					return err
				}
				defer ad.Close()
				mctx := dexAskedOn(mctx, ms[i].ID)
				at := time.Now()
				r.AtMs = float64(at.Sub(t0).Microseconds()) / 1000
				r.Val, err = fn(mctx, i, t, ad)
				r.Ms = float64(time.Since(at).Microseconds()) / 1000
				return err
			}()
			if err != nil {
				r.Err = dexAsDexError(engine, err)
			}
		}(i)
	}
	wg.Wait()
	return out
}

// dexSpread is how far apart the members' reads began, in milliseconds.
func dexSpread[T any](rs []dexFanned[T]) float64 {
	lo, hi, any := 0.0, 0.0, false
	for _, r := range rs {
		if r.Err != nil {
			continue
		}
		if !any || r.AtMs < lo {
			lo = r.AtMs
		}
		if !any || r.AtMs > hi {
			hi = r.AtMs
		}
		any = true
	}
	return hi - lo
}

// dexReadText runs one of the Explorer's own statements and returns its cells as text; a NULL is nil.
func dexReadText(ctx context.Context, ad dexAdapter, database, sql string) (cols []string, rows [][]*string, err error) {
	res, err := ad.Query(ctx, dexQueryRequest{SQL: sql, Command: sql, Database: database, Limit: dexMaxLimit, Tag: dexOwnTag})
	if err != nil {
		return nil, nil, err
	}
	if res.Error != nil {
		return nil, nil, res.Error
	}
	if len(res.Sets) == 0 {
		return nil, nil, nil
	}
	set := res.Sets[len(res.Sets)-1]
	for _, c := range set.Columns {
		cols = append(cols, c.Name)
	}
	for _, r := range set.Rows {
		row := make([]*string, len(r))
		for i, v := range r {
			if v != nil {
				s := dexStr(v)
				if b, ok := v.(dexBinary); ok {
					// Whole, not the grid's preview: these are compared.
					raw, _ := base64.StdEncoding.DecodeString(b.Base64)
					s = "0x" + hex.EncodeToString(raw)
				}
				row[i] = &s
			}
		}
		rows = append(rows, row)
	}
	return cols, rows, nil
}

func dexText(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// dexAskMongo runs a database command and returns its reply.
func dexAskMongo(ctx context.Context, ad dexAdapter, database, cmd string) (map[string]any, error) {
	req := dexQueryRequest{Database: database, Limit: 1}
	req.Mongo.Operation, req.Mongo.Filter = "command", json.RawMessage(cmd)
	res, err := ad.Query(ctx, req)
	if err != nil {
		return nil, err
	}
	if res.Error != nil {
		return nil, res.Error
	}
	if len(res.Sets) == 0 || len(res.Sets[0].Documents) == 0 {
		return nil, fmt.Errorf("the server returned nothing")
	}
	var out map[string]any
	err = json.Unmarshal(res.Sets[0].Documents[0], &out)
	return out, err
}

// ---------------------------------------------------------------- what a statement does

// The kinds of statement, by what running it on every member would mean.
const (
	dexDoesRead    = "read"
	dexDoesSetting = "setting" // changes the server it runs on, and is not replicated
	dexDoesWrite   = "write"
)

var (
	dexReIntoFile = regexp.MustCompile(`(?i)\bINTO\s+(OUTFILE|DUMPFILE)\b`)
	// Database commands that only read. Anything else counts as a write, whatever it does.
	dexMongoReads = map[string]bool{"ping": true, "hello": true, "ismaster": true, "buildinfo": true, "serverstatus": true,
		"replsetgetstatus": true, "replsetgetconfig": true, "getparameter": true, "getcmdlineopts": true, "dbstats": true,
		"collstats": true, "count": true, "distinct": true, "find": true, "listcollections": true, "listindexes": true,
		"listdatabases": true, "currentop": true, "explain": true, "hostinfo": true, "connectionstatus": true, "dbhash": true,
		"top": true, "getlog": true, "shardingstate": true, "usersinfo": true, "rolesinfo": true, "connpoolstats": true,
		"listcommands": true, "listshards": true, "getshardmap": true, "balancerstatus": true, "datasize": true}
	dexValkeyReads = map[string]bool{"PING": true, "ECHO": true, "TIME": true, "INFO": true, "DBSIZE": true, "ROLE": true,
		"LASTSAVE": true, "SCAN": true, "HSCAN": true, "SSCAN": true, "ZSCAN": true, "TYPE": true, "TTL": true, "PTTL": true,
		"EXPIRETIME": true, "PEXPIRETIME": true, "EXISTS": true, "GET": true, "MGET": true, "STRLEN": true, "GETRANGE": true,
		"SUBSTR": true, "GETBIT": true, "BITCOUNT": true, "BITPOS": true, "BITFIELD_RO": true, "LCS": true, "HGET": true, "HMGET": true, "HGETALL": true,
		"HKEYS": true, "HVALS": true, "HLEN": true, "HEXISTS": true, "HSTRLEN": true, "HRANDFIELD": true, "LRANGE": true,
		"LLEN": true, "LINDEX": true, "LPOS": true, "SMEMBERS": true, "SCARD": true, "SISMEMBER": true, "SMISMEMBER": true,
		"SRANDMEMBER": true, "SINTER": true, "SUNION": true, "SDIFF": true, "SINTERCARD": true, "ZRANGE": true, "ZREVRANGE": true,
		"ZRANGEBYSCORE": true, "ZREVRANGEBYSCORE": true, "ZRANGEBYLEX": true, "ZCARD": true, "ZCOUNT": true, "ZLEXCOUNT": true,
		"ZSCORE": true, "ZMSCORE": true, "ZRANK": true, "ZREVRANK": true, "ZRANDMEMBER": true, "XLEN": true, "XRANGE": true,
		"XREVRANGE": true, "XINFO": true, "XPENDING": true, "GEOPOS": true, "GEODIST": true, "GEOHASH": true, "GEOSEARCH": true,
		"RANDOMKEY": true, "DUMP": true, "SORT_RO": true, "COMMAND": true, "LOLWUT": true, "READONLY": true,
		"CONFIG GET": true, "CLUSTER INFO": true, "CLUSTER NODES": true, "CLUSTER SHARDS": true, "CLUSTER SLOTS": true,
		"CLUSTER MYID": true, "CLUSTER MYSHARDID": true, "CLUSTER LINKS": true, "CLUSTER REPLICAS": true, "CLUSTER KEYSLOT": true,
		"CLUSTER COUNTKEYSINSLOT": true, "CLUSTER GETKEYSINSLOT": true, "CLUSTER SLOT-STATS": true,
		"CLIENT LIST": true, "CLIENT INFO": true, "CLIENT ID": true, "CLIENT GETNAME": true, "MEMORY USAGE": true,
		"MEMORY STATS": true, "MEMORY DOCTOR": true, "OBJECT ENCODING": true, "OBJECT FREQ": true, "OBJECT IDLETIME": true,
		"OBJECT REFCOUNT": true, "SLOWLOG GET": true, "SLOWLOG LEN": true, "COMMANDLOG GET": true, "COMMANDLOG LEN": true, "LATENCY LATEST": true, "LATENCY HISTORY": true,
		"LATENCY DOCTOR": true, "LATENCY HISTOGRAM": true, "ACL LIST": true, "ACL USERS": true, "ACL WHOAMI": true,
		"ACL GETUSER": true, "ACL CAT": true, "ACL LOG": true, "MODULE LIST": true, "FUNCTION LIST": true, "FUNCTION STATS": true}
)

// dexDoes says what a submission does, and the word that decided it.
func dexDoes(engine string, req dexQueryRequest) (kind, word string) {
	kind = dexDoesRead
	worst := func(k, w string) {
		if kind == dexDoesRead || kind == dexDoesSetting && k == dexDoesWrite {
			kind, word = k, w
		}
	}
	switch engine {
	case dexMongoDB:
		if strings.TrimSpace(req.Command) != "" {
			return dexShDoes(req.Command)
		}
		switch op := req.Mongo.Operation; op {
		case "", "find", "count", "indexes", "stats":
		case "aggregate":
			for _, stage := range []string{`$out`, `$merge`} {
				if strings.Contains(string(req.Mongo.Pipeline), `"`+stage+`"`) || strings.Contains(string(req.Mongo.Pipeline), `\"`+stage) {
					worst(dexDoesWrite, stage)
				}
			}
		case "command":
			cmd, derr := dexMongoParse(req.Mongo.Filter, "the command")
			if derr != nil || len(cmd) == 0 {
				return dexDoesRead, "" // it fails on the server's side of the parse, unrun
			}
			name := strings.ToLower(cmd[0].Key)
			switch {
			case name == "setparameter":
				worst(dexDoesSetting, cmd[0].Key)
			case name == "aggregate":
				for _, e := range cmd {
					if e.Key == "pipeline" && (strings.Contains(fmt.Sprint(e.Value), "$out") || strings.Contains(fmt.Sprint(e.Value), "$merge")) {
						worst(dexDoesWrite, "$out or $merge")
					}
				}
			case !dexMongoReads[name]:
				worst(dexDoesWrite, cmd[0].Key)
			}
		default:
			worst(dexDoesWrite, op)
		}
	case dexValkey:
		if req.Mongo.Collection != "" && strings.TrimSpace(req.Command) == "" {
			return kind, ""
		}
		// Line by line: a command written over several lines then counts as a write, which asks
		// once too often rather than once too seldom.
		for _, line := range strings.Split(req.Command, "\n") {
			f := strings.Fields(strings.ToUpper(line))
			if len(f) == 0 {
				continue
			}
			two := f[0]
			if len(f) > 1 {
				two += " " + f[1]
			}
			switch {
			case dexValkeyReads[f[0]] || dexValkeyReads[two]:
			case two == "CONFIG SET" || two == "CONFIG REWRITE" || two == "CONFIG RESETSTAT" || two == "SLOWLOG RESET":
				worst(dexDoesSetting, two)
			default:
				worst(dexDoesWrite, f[0])
			}
		}
	default:
		for _, st := range dexSplitFor(engine, req.SQL) {
			verb := st.Verb
			up := strings.ToUpper(strings.TrimSpace(dexStripLeadingComments(st.Text)))
			switch {
			case dexReadVerbs[verb]:
				if dexReIntoFile.MatchString(st.Text) {
					worst(dexDoesWrite, "INTO OUTFILE")
				}
			case engine == dexMySQL && verb == "CHECKSUM":
			case verb == "SET" || strings.HasPrefix(up, "ALTER SYSTEM") || strings.HasPrefix(up, "RESET PERSIST"):
				worst(dexDoesSetting, verb)
			default:
				worst(dexDoesWrite, verb)
			}
		}
	}
	return kind, word
}

// dexShDoes is dexDoes for MongoDB shell text. A command that is not known to read counts as a write.
func dexShDoes(text string) (kind, word string) {
	stmts, err := dexShParse(text)
	if err != nil {
		return dexDoesRead, "" // all of it is read before any of it runs, so nothing will
	}
	kind = dexDoesRead
	for _, st := range stmts {
		op, serr := dexShCommand(st, dexMaxLimit)
		if serr != nil {
			return dexDoesRead, ""
		}
		if op.Explain != "" || len(op.Cmd) == 0 {
			continue
		}
		name := op.Cmd[0].Key
		switch low := strings.ToLower(name); {
		case low == "setparameter":
			if kind == dexDoesRead {
				kind, word = dexDoesSetting, name
			}
		case low == "aggregate":
			if t := fmt.Sprint(op.Cmd); op.Writes || strings.Contains(t, "$out") || strings.Contains(t, "$merge") {
				return dexDoesWrite, "$out or $merge"
			}
		case op.Writes || !dexMongoReads[low]:
			return dexDoesWrite, name
		}
	}
	return kind, word
}

// ---------------------------------------------------------------- running

type dexMembersRunRequest struct {
	dexQueryRequest
	Members []string `json:"members"`
	// Writes allows a statement that changes something, on Writer only, or on every member with
	// Each, which is taken for server settings alone.
	Writes bool   `json:"writes"`
	Writer string `json:"writer"`
	Each   bool   `json:"each"`
	// RunAs is another account DBCanvas holds on the members, as a tab's.
	RunAs string `json:"runAs"`
	// Watch is one reading of many: it reads, and leaves no line in the history.
	Watch bool `json:"watch"`
}

type dexMemberRun struct {
	ID     string    `json:"id"`
	Label  string    `json:"label"`
	Set    string    `json:"set,omitempty"`
	AtMs   float64   `json:"atMs"`
	Result dexResult `json:"result"`
}

func (a *App) handleDexMembersRun(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req dexMembersRunRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Limit, req.TimeoutS, req.SessionID = dexClampLimit(req.Limit), dexClampTimeout(req.TimeoutS), ""
	stmt := dexStatementOf(req.dexQueryRequest)
	if stmt == "" {
		writeErr(w, http.StatusBadRequest, "nothing to run")
		return
	}
	// Opening the members is counted too, so the whole is allowed a little more than one statement.
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(req.TimeoutS+30)*time.Second)
	defer cancel()
	runID := dexSafeID(req.QueryID)
	dexRegisterRun(runID, cancel)
	defer dexUnregisterRun(runID)
	t, err := a.dexResolve(ctx, req.ConnectionID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	c := a.dexClusterOf(ctx, t)
	does, word := dexDoes(t.Conn.Engine, req.dexQueryRequest)
	readOnly := does == dexDoesRead
	if req.Explain && t.Conn.Engine != dexValkey && does == dexDoesWrite {
		// A plan is asked for without running the statement. PostgreSQL's read-only mode still holds,
		// so an EXPLAIN ANALYZE in the text is refused; MySQL's refuses even the plan of a write, and
		// has no way to measure one.
		does, readOnly = dexDoesRead, t.Conn.Engine != dexMySQL
	}
	if does != dexDoesRead {
		switch {
		case !req.Writes:
			writeJSON(w, http.StatusOK, map[string]any{"confirm": does, "word": word})
			return
		case req.Each && does != dexDoesSetting:
			writeErr(w, http.StatusBadRequest, "only a server setting can be changed on every member at once: name the member to write on")
			return
		case !req.Each && req.Writer == "":
			writeErr(w, http.StatusBadRequest, "name the member to write on")
			return
		case !req.Each:
			req.Members = []string{req.Writer}
		}
	}
	if req.Watch && !readOnly {
		writeErr(w, http.StatusBadRequest, "only a statement that reads can be watched")
		return
	}
	if err := c.pick(req.Members); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	fan := dexFan(ctx, a, c.Members, time.Duration(req.TimeoutS+15)*time.Second, func(ctx context.Context, i int, t dexTarget, ad dexAdapter) (dexResult, error) {
		if req.RunAs != "" {
			as, err := a.dexRunAs(ctx, t, req.RunAs)
			if err != nil {
				return dexResult{}, err
			}
			own, err := a.dexOpen(ctx, as)
			if err != nil {
				return dexResult{}, err
			}
			defer own.Close()
			t, ad = as, own
		}
		return a.dexRunOnMember(ctx, t, ad, req.dexQueryRequest, readOnly)
	})
	out := make([]dexMemberRun, len(fan))
	first := -1.0
	for _, f := range fan {
		if f.Err == nil && (first < 0 || f.AtMs < first) {
			first = f.AtMs
		}
	}
	sum := dexResult{}
	for i, f := range fan {
		m := c.Members[i]
		out[i] = dexMemberRun{ID: m.ID, Label: m.Label, Set: m.Set, AtMs: math.Max(0, f.AtMs-math.Max(0, first)), Result: f.Val}
		if f.Err != nil {
			out[i].Result = dexResult{Engine: c.Engine, Error: f.Err}
		}
		sum.Sets = append(sum.Sets, out[i].Result.Sets...)
		sum.DurationMs = math.Max(sum.DurationMs, out[i].Result.DurationMs)
		if e := out[i].Result.Error; e != nil && sum.Error == nil {
			sum.Error = &dexError{Message: m.Label + ": " + e.Message, Display: m.Label + ": " + cmp.Or(e.Display, e.Message)}
		}
	}
	if req.Watch {
		writeJSON(w, http.StatusOK, map[string]any{"members": out, "does": does, "sharded": c.Sharded, "at": time.Now().UnixMilli()})
		return
	}
	// One line in the history, not one per member.
	where := fmt.Sprintf("%d members", len(c.Members))
	if len(c.Members) == 1 {
		where = c.Members[0].Label
	}
	t.Conn.Label = cmp.Or(c.Name, t.Conn.Label) + " · " + where
	a.dexRecordHistory(t, req.dexQueryRequest, sum, stmt)
	writeJSON(w, http.StatusOK, map[string]any{"members": out, "does": does, "sharded": c.Sharded})
}

// dexRunOnMember runs a submission on a connection of its own, with the settings a tab's session
// has (dexSession.pin) and its way of ending a statement on the server.
func (a *App) dexRunOnMember(ctx context.Context, t dexTarget, ad dexAdapter, req dexQueryRequest, read bool) (dexResult, error) {
	if t.Conn.ReadOnly && !read {
		return dexResult{}, fmt.Errorf("this connection is read-only")
	}
	s, err := dexHeld(ctx, t, ad, req.Database, read)
	if err != nil {
		return dexResult{}, err
	}
	defer s.end("the run ended")
	qctx, cancel := context.WithTimeout(ctx, time.Duration(req.TimeoutS)*time.Second)
	defer cancel()
	res := a.dexSessionQuery(qctx, s, req)
	res.Limit = req.Limit
	return res, nil
}

// dexHeld pins ad's connection, read-only when asked, without listing it among the tabs' sessions.
// The caller ends it, which closes ad.
func dexHeld(ctx context.Context, t dexTarget, ad dexAdapter, database string, read bool) (*dexSession, error) {
	s := &dexSession{ID: randHex(8), Target: t, Engine: t.Conn.Engine, DB: database, ad: ad,
		created: time.Now(), last: time.Now(), tx: dexTxState{State: "none"}}
	if err := s.pin(ctx, database); err != nil {
		return nil, err
	}
	s.readServer(ctx)
	if c := s.sqlConn(); c != nil && read {
		q := "SET SESSION TRANSACTION READ ONLY"
		if s.Engine == dexPostgres {
			q = "SET SESSION CHARACTERISTICS AS TRANSACTION READ ONLY"
		}
		if _, err := c.ExecContext(ctx, q); err != nil {
			s.end("it could not be made read-only")
			return nil, fmt.Errorf("the connection could not be made read-only, so nothing was run: %w", err)
		}
	}
	return s, nil
}

// ---------------------------------------------------------------- the shared preamble

// dexMembersOf resolves a request's connection and narrows its cluster to ?ids=. It has answered
// when ok is false.
func (a *App) dexMembersOf(w http.ResponseWriter, r *http.Request, ctx context.Context) (c dexCluster, ok bool) {
	if _, in := a.currentUser(r); !in {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return c, false
	}
	t, err := a.dexResolve(ctx, r.PathValue("cid"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return c, false
	}
	c = a.dexClusterOf(ctx, t)
	var ids []string
	if v := r.URL.Query().Get("ids"); v != "" {
		ids = strings.Split(v, ",")
	}
	if len(c.Members) == 0 {
		return c, true
	}
	if err := c.pick(ids); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return c, false
	}
	return c, true
}
