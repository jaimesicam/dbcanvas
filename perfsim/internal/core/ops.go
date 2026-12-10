package core

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
)

// OpKind is one kind of operation of the steady workload. Every engine runs the
// same five against its own table (collection, key space) of WorkloadKeys rows.
type OpKind int

const (
	OpPoint  OpKind = iota // read one row by key
	OpRange                // read up to 20 rows of one customer, through an index
	OpUpdate               // update one row by key
	OpUpsert               // insert or replace one row by key
	OpTxn                  // a transaction: lock two rows, update both, commit
)

var opNames = [...]string{"point", "range", "update", "upsert", "txn"}

func (k OpKind) String() string { return opNames[k] }

// Class is how latency is split on the dashboard: reads, writes, transactions.
func (k OpKind) Class() string {
	switch k {
	case OpPoint, OpRange:
		return "read"
	case OpTxn:
		return "txn"
	}
	return "write"
}

// Write reports whether the operation changes data.
func (k OpKind) Write() bool { return k != OpPoint && k != OpRange }

// Op is one operation the workload asks an engine to run.
type Op struct {
	Kind     OpKind
	Key      int // 1..WorkloadKeys
	Key2     int // the second row of a transaction
	Customer int // 0..9999, for range reads and upserts
	Amount   float64
}

// Profile is a named mix of operations.
type Profile struct {
	Name    string         `json:"name"`
	Title   string         `json:"title"`
	Desc    string         `json:"desc"`
	Weights map[OpKind]int `json:"-"`
	Mix     map[string]int `json:"mix"`
}

// Profiles are the built-in mixes. "probe" is the sim's original workload; the
// ycsb-* ones are YCSB's core workloads A, B, C and E on one table, so a result
// can be set beside a published one.
var Profiles = []Profile{
	{Name: "probe", Title: "Probe (70% reads)", Desc: "Point reads, a few index range reads, updates and upserts, each its own statement. Light, and what earlier runs used.",
		Weights: map[OpKind]int{OpPoint: 63, OpRange: 7, OpUpdate: 15, OpUpsert: 15}},
	{Name: "oltp", Title: "OLTP transactions", Desc: "Short transactions that lock two rows and update both, between point and range reads. Lock waits and deadlocks appear here first.",
		Weights: map[OpKind]int{OpTxn: 35, OpPoint: 50, OpRange: 10, OpUpsert: 5}},
	{Name: "ycsb-a", Title: "Update-heavy (YCSB A)", Desc: "50% reads, 50% updates.",
		Weights: map[OpKind]int{OpPoint: 50, OpUpdate: 50}},
	{Name: "ycsb-b", Title: "Read-mostly (YCSB B)", Desc: "95% reads, 5% updates.",
		Weights: map[OpKind]int{OpPoint: 95, OpUpdate: 5}},
	{Name: "ycsb-c", Title: "Read-only (YCSB C)", Desc: "Point reads only. Safe on any server.",
		Weights: map[OpKind]int{OpPoint: 100}},
	{Name: "ycsb-e", Title: "Short ranges (YCSB E)", Desc: "95% index range reads, 5% upserts.",
		Weights: map[OpKind]int{OpRange: 95, OpUpsert: 5}},
	{Name: "write-only", Title: "Write-only", Desc: "Updates and upserts only.",
		Weights: map[OpKind]int{OpUpdate: 50, OpUpsert: 50}},
}

func init() {
	for i := range Profiles {
		Profiles[i].Mix = map[string]int{}
		for k, w := range Profiles[i].Weights {
			Profiles[i].Mix[k.String()] = w
		}
	}
}

func profileByName(name string) (Profile, error) {
	if name == "" {
		name = "probe"
	}
	for _, p := range Profiles {
		if p.Name == name {
			return p, nil
		}
	}
	names := make([]string, len(Profiles))
	for i, p := range Profiles {
		names[i] = p.Name
	}
	return Profile{}, fmt.Errorf("unknown profile %q (%s)", name, strings.Join(names, ", "))
}

// mixer picks operation kinds by weight.
type mixer struct {
	kinds []OpKind
	cum   []int
	total int
}

func newMixer(p Profile) mixer {
	m := mixer{}
	keys := make([]int, 0, len(p.Weights))
	for k := range p.Weights {
		keys = append(keys, int(k))
	}
	sort.Ints(keys)
	for _, k := range keys {
		w := p.Weights[OpKind(k)]
		if w <= 0 {
			continue
		}
		m.total += w
		m.kinds = append(m.kinds, OpKind(k))
		m.cum = append(m.cum, m.total)
	}
	return m
}

func (m mixer) pick(r *rand.Rand) OpKind {
	x := r.IntN(m.total)
	for i, c := range m.cum {
		if x < c {
			return m.kinds[i]
		}
	}
	return m.kinds[len(m.kinds)-1]
}

// ErrorKinds names the kinds of error the workload counts separately. An
// application handles each differently, and a stressor shows up as one of them:
// a lock held too long as lockwait, a connection storm as conns, a failover as
// readonly or connection.
var ErrorKinds = []string{"timeout", "lockwait", "deadlock", "serialization", "conns", "connection", "readonly", "other"}

// ErrorKinder lets an engine name an error's kind from its driver's error
// codes; core falls back to the message.
type ErrorKinder interface {
	ErrorKind(err error) string
}

// ClassifyError names the kind of a workload error from its message. The words
// are the servers' and drivers' own (MySQL, PostgreSQL, MongoDB, Valkey).
func ClassifyError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	s := strings.ToLower(err.Error())
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(s, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("deadlock"):
		return "deadlock"
	case has("lock wait timeout", "lock timeout", "lock_timeout", "canceling statement due to lock", "could not obtain lock"):
		return "lockwait"
	case has("could not serialize", "serialization failure", "writeconflict", "write conflict", "transienttransactionerror"):
		return "serialization"
	case has("too many connections", "too many clients", "max number of clients", "connection limit", "remaining connection slots"):
		return "conns"
	case has("read-only", "read only", "readonly", "not master", "notwritableprimary", "not primary", "recovery is in progress",
		"cannot execute insert in a read-only", "wsrep has not yet prepared"):
		return "readonly"
	case has("timeout", "timed out", "i/o timeout", "statement timeout", "canceling statement due to statement timeout"):
		return "timeout"
	case has("connection refused", "connection reset", "broken pipe", "bad connection", "eof", "no route", "server has gone away",
		"lost connection", "terminating connection", "connection closed", "server selection", "use of closed", "no such host"):
		return "connection"
	}
	return "other"
}

// retryable reports whether an application with retries would try again.
func retryable(kind string) bool {
	switch kind {
	case "deadlock", "serialization", "lockwait", "connection", "conns", "readonly", "timeout":
		return true
	}
	return false
}
