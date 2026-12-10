// Package valkey is Performance Sim's Valkey engine: a standalone server or a
// Valkey Cluster, whose shards are each a primary with replicas.
package valkey

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"perfsim/internal/core"
)

// Config is what DBCanvas resolved: every member, and the password of the
// "default" user.
type Config struct {
	Name     string         `json:"name"`
	Kind     string         `json:"kind"`
	Password string         `json:"password"`
	Members  []MemberConfig `json:"members"`
	// Sentinel mode: the monitored name and every Sentinel. The workload then
	// asks Sentinel for the primary, so it follows a failover.
	SentinelMaster string   `json:"sentinelMaster,omitempty"`
	Sentinels      []string `json:"sentinels,omitempty"`
}

type MemberConfig struct {
	ID   string `json:"id"`
	Host string `json:"host"`
	Port int    `json:"port"`
	Role string `json:"role"`
}

const ordersKeys = 100000

type Engine struct {
	cfg    Config
	writer redis.UniversalClient // the application's: a cluster client, or the one server
	mc     map[string]*redis.Client

	mu       sync.Mutex
	version  string
	topology string // standalone | cluster
	writerID string
	lag      map[string]float64
	// hbKeys is one heartbeat key per primary, each hashing to a slot that
	// primary owns, so every shard's replicas have a key of their own to measure.
	hbKeys    map[string]string // primary id -> key
	primaryOf map[string]string // replica id -> its primary's id
	debugOK   map[string]bool   // DEBUG allowed on this member (enable-debug-command)
}

func New(cfg Config) *Engine {
	e := &Engine{cfg: cfg, mc: map[string]*redis.Client{}, lag: map[string]float64{}, hbKeys: map[string]string{}, primaryOf: map[string]string{}, debugOK: map[string]bool{}}
	var addrs []string
	for _, m := range cfg.Members {
		addr := fmt.Sprintf("%s:%d", m.Host, m.Port)
		addrs = append(addrs, addr)
		// READONLY lets a cluster replica answer reads of its own copy of a key
		// rather than redirect them to its primary; outside cluster mode it is
		// refused, which is harmless.
		e.mc[m.ID] = redis.NewClient(&redis.Options{Addr: addr, Password: cfg.Password, PoolSize: 8,
			DialTimeout: 3 * time.Second, ReadTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second,
			OnConnect: func(ctx context.Context, cn *redis.Conn) error { cn.ReadOnly(ctx); return nil }})
	}
	opts := &redis.UniversalOptions{Addrs: addrs, Password: cfg.Password, PoolSize: 80,
		DialTimeout: 3 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second}
	if cfg.SentinelMaster != "" {
		opts.MasterName, opts.Addrs, opts.SentinelPassword = cfg.SentinelMaster, cfg.Sentinels, cfg.Password
	}
	e.writer = redis.NewUniversalClient(opts)
	return e
}

func (e *Engine) Close() {
	e.writer.Close()
	for _, c := range e.mc {
		c.Close()
	}
}

func (e *Engine) Init(ctx context.Context) error {
	info, err := e.writer.Info(ctx, "server").Result()
	if err != nil {
		return err
	}
	topo := "standalone"
	switch {
	case strings.Contains(info, "redis_mode:cluster") || strings.Contains(info, "server_mode:cluster"):
		topo = "cluster"
	case e.cfg.SentinelMaster != "":
		topo = "sentinel"
	case len(e.cfg.Members) > 1:
		topo = "replication"
	}
	e.mu.Lock()
	e.version, e.topology = field(info, "valkey_version", field(info, "redis_version", "")), topo
	e.mu.Unlock()
	for _, m := range e.cfg.Members {
		ok := e.mc[m.ID].Do(ctx, "DEBUG", "HELP").Err() == nil
		e.mu.Lock()
		e.debugOK[m.ID] = ok
		e.mu.Unlock()
	}
	e.Sample(ctx)
	e.replayUndo(ctx)
	return e.Heartbeat(ctx)
}

func (e *Engine) Info() core.TargetInfo {
	e.mu.Lock()
	defer e.mu.Unlock()
	return core.TargetInfo{Name: e.cfg.Name, Engine: "valkey", Flavor: "valkey", Version: e.version, Topology: e.topology, Writer: e.writerID,
		LagTitle: "Replication lag", LagSub: "how far each replica's copy of its shard's heartbeat key is behind its primary", Status: "Replication info"}
}

// Heartbeat writes the time on every primary's heartbeat key.
func (e *Engine) Heartbeat(ctx context.Context) error {
	e.mu.Lock()
	keys := make([]string, 0, len(e.hbKeys))
	for _, k := range e.hbKeys {
		keys = append(keys, k)
	}
	e.mu.Unlock()
	if len(keys) == 0 {
		keys = []string{"perfsim:hb"}
	}
	now := strconv.FormatInt(time.Now().UnixMicro(), 10)
	var first error
	for _, k := range keys {
		if err := e.writer.Set(ctx, k, now, 0).Err(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Exec is one operation of the steady workload.
func (e *Engine) Exec(ctx context.Context, op core.Op) error {
	key := func(k int) string { return "perfsim:o:" + strconv.Itoa(k) }
	switch op.Kind {
	case core.OpUpdate:
		return e.writer.HIncrBy(ctx, key(op.Key), "amount", 1).Err()
	case core.OpUpsert:
		return e.writer.HSet(ctx, key(op.Key), "customer", op.Customer, "amount", int(op.Amount*100), "status", "new").Err()
	case core.OpTxn:
		// MULTI/EXEC on one key's slot only: on a Valkey Cluster two random keys
		// are in different slots, so the transaction updates one key twice.
		k2 := op.Key2
		if e.topologyIs("cluster") {
			k2 = op.Key
		}
		_, err := e.writer.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.HIncrBy(ctx, key(op.Key), "amount", -1)
			p.HIncrBy(ctx, key(k2), "amount", 1)
			return nil
		})
		return err
	case core.OpRange:
		// A short scan of consecutive keys, pipelined: Valkey has no secondary
		// index, so a "range" is a handful of reads in one round trip.
		_, err := e.writer.Pipelined(ctx, func(p redis.Pipeliner) error {
			for i := 0; i < 20; i++ {
				p.HGetAll(ctx, key((op.Key+i-1)%core.WorkloadKeys+1))
			}
			return nil
		})
		if err == redis.Nil {
			return nil
		}
		return err
	}
	err := e.writer.HGetAll(ctx, key(op.Key)).Err()
	if err == redis.Nil {
		return nil
	}
	return err
}

func (e *Engine) topologyIs(t string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.topology == t
}

// Ping times a round trip to one member.
func (e *Engine) Ping(ctx context.Context, member string) error {
	c := e.mc[member]
	if c == nil {
		return fmt.Errorf("no member %s", member)
	}
	return c.Ping(ctx).Err()
}

// ErrorKind names a Valkey error from its prefix.
func (e *Engine) ErrorKind(err error) string {
	s := err.Error()
	switch {
	case strings.HasPrefix(s, "READONLY"), strings.HasPrefix(s, "MASTERDOWN"), strings.HasPrefix(s, "CLUSTERDOWN"), strings.HasPrefix(s, "LOADING"):
		return "readonly"
	case strings.HasPrefix(s, "MISCONF"), strings.HasPrefix(s, "OOM"):
		return "other"
	case strings.HasPrefix(s, "BUSY"):
		return "timeout"
	case strings.Contains(s, "max number of clients"):
		return "conns"
	}
	return ""
}

// --- saved state, in one hash ---

const stateKey = "perfsim:state"

func (e *Engine) Save(ctx context.Context, key string, v []byte) error {
	return e.writer.HSet(ctx, stateKey, key, string(v)).Err()
}

func (e *Engine) Load(ctx context.Context, prefix string) (map[string][]byte, error) {
	all, err := e.writer.HGetAll(ctx, stateKey).Result()
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for k, v := range all {
		if strings.HasPrefix(k, prefix) {
			out[k] = []byte(v)
		}
	}
	return out, nil
}

func (e *Engine) Delete(ctx context.Context, key string) error {
	return e.writer.HDel(ctx, stateKey, key).Err()
}

// Valkey needs no prepared tables: the stressors that want a big key build it.
func (e *Engine) Datasets(ctx context.Context) ([]core.Dataset, error) { return nil, nil }

func (e *Engine) Prepare(ctx context.Context, name string, bytes int64, pk bool, progress func(float64)) error {
	return fmt.Errorf("Valkey needs no prepared tables")
}

func (e *Engine) Drop(ctx context.Context, name string) error {
	return fmt.Errorf("Valkey has no prepared tables")
}

func (e *Engine) member(id string) *redis.Client { return e.mc[id] }

func (e *Engine) lagOf(id string) float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if v, ok := e.lag[id]; ok {
		return v
	}
	return -1
}

func (e *Engine) replicaIDs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for id := range e.primaryOf {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// memberByAddr maps "ip:port" or "host:port" from ROLE or CLUSTER output to a member id.
func (e *Engine) memberByAddr(ctx context.Context, addr string) string {
	host, port, _ := strings.Cut(addr, ":")
	for _, m := range e.cfg.Members {
		if (m.Host == host || strings.Split(m.Host, ".")[0] == strings.Split(host, ".")[0]) && strconv.Itoa(m.Port) == port {
			return m.ID
		}
	}
	return ""
}

// field reads "name:value" from INFO output.
func field(info, name, def string) string {
	for _, line := range strings.Split(info, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), name+":"); ok {
			return strings.TrimSpace(v)
		}
	}
	return def
}

// Probe connects to the first member and describes the server, for a
// connection test.
func (e *Engine) Probe(ctx context.Context) (string, error) {
	if len(e.cfg.Members) == 0 {
		return "", fmt.Errorf("no server to connect to")
	}
	info, err := e.mc[e.cfg.Members[0].ID].Info(ctx, "server", "replication").Result()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Valkey %s, %s", field(info, "valkey_version", field(info, "redis_version", "?")), field(info, "role", "?")), nil
}
