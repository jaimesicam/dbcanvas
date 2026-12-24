package main

// cases.go — Case Analysis: every piece of evidence about one incident, on one board.
//
// A case holds evidence items (pt-stalk archives, error logs, cluster dumps, FTDC, packet
// captures, core dumps, pasted output, anything), the topology they belong to (frames — a
// Galera cluster, a replication set, a lone server — holding nodes), and what each item
// covers in time on a clock fixed to UTC. The readers stay what they are: a case refers to
// them, sends each item to its reader, and only adds what no single reader can — which node
// an item is about, when it was really taken, and which seconds two items cover together.
//
// This file is phases 1–3 of docs/case-analysis (cases, items, tagging and storage;
// identity and proposals; clocks, anchors and the coverage map). Reading across media,
// questions, predictions and the report come later.
//
// Storage follows kept pt-stalk captures: the case record in SQLite (one JSON body), the
// items as files under the data folder. A case is its creator's.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const casesSchema = `
CREATE TABLE IF NOT EXISTS cases (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  owner_id   INTEGER NOT NULL,
  title      TEXT NOT NULL,
  body       TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_cases_owner ON cases(owner_id, updated_at DESC);`

const (
	caseMaxItemBytes  = 128 << 20 // the readers' own limit
	caseMaxItems      = 200
	caseMaxTitle      = 200
	caseMaxExpand     = 60 // members taken from one outer archive
	caseRulesVersion  = "cases-1"
	caseAnchorTolSecs = 2
)

// Media, as the case names them. Each has a reader, or none yet ("unknown" is stored,
// tagged and shown; never rejected).
const (
	medPtStalk     = "pt-stalk"
	medMySQLLog    = "mysql-log"
	medPGLog       = "postgres-log"
	medMongoLog    = "mongod-log"
	medValkeyLog   = "valkey-log"
	medToolLog     = "tool-log"
	medPoolerLog   = "pooler-log"
	medK8sEvents   = "k8s-events"
	medOperatorLog = "operator-log"
	medSlowLog     = "slow-log"
	medFTDC        = "ftdc"
	medClusterDump = "cluster-dump"
	medK8sStates   = "k8s-states"
	medOperator    = "operator-pass"
	medOpSummary   = "operator-summary"
	medPackets     = "packets"
	medCore        = "core-dump"
	medPaste       = "paste"
	medUnknown     = "unknown"
)

// caseMediumInfo is what each medium can see and which page reads it.
var caseMediumInfo = map[string]struct{ Label, Reader, Sees, Blind string }{
	medPtStalk:     {"pt-stalk archive", "stalk-summary", "thread states, lock chains, every status counter per second, CPU, memory, disk, network, settings", "anything before or after the capture; other nodes"},
	medMySQLLog:    {"MySQL / PXC error log", "log-summary", "start, stop, crash, membership, state transfer, replication errors, redo warnings, disk full", "lock queues, TOI stalls, flow control, conflicts, lag"},
	medPGLog:       {"PostgreSQL log", "log-summary", "promotions, recovery, lock waits when enabled, checkpoints, refusals, WAL and slot failures", "lag; what logging settings switch off"},
	medMongoLog:    {"mongod / mongos log", "log-summary", "elections, rollbacks, slow operations, connections, index builds", "lag; failed routing"},
	medValkeyLog:   {"Valkey log", "log-summary", "role changes, failovers, forks", "evictions, refused clients, slow commands"},
	medToolLog:     {"Tool log", "log-summary", "each backup run, its result and why it failed", "the server's side"},
	medPoolerLog:   {"Pooler log", "log-summary", "what clients met: timeouts, refusals, shunned servers", "the servers' reasons"},
	medK8sEvents:   {"Kubernetes events", "log-summary", "what the cluster did to the pods", "inside the containers"},
	medOperatorLog: {"Operator log", "log-summary", "the operator's decisions", "the databases' view"},
	medSlowLog:     {"Slow log", "", "statements over the threshold, rows examined, lock time", "statements under it"},
	medFTDC:        {"MongoDB diagnostic.data", "ftdc-summary", "lag, cache, tickets, host metrics, per second", "statements; why"},
	medClusterDump: {"Cluster dump", "operator-summary", "pods, workloads, custom resources, events, operator decisions", "history beyond the logs it carries"},
	medK8sStates:   {"Kubernetes recording", "kubernetes-states", "every change of the cluster's objects, who made it, drains, backups, failovers", "inside the containers; what was not watched"},
	medOperator:    {"Operator pass", "operator-debugger", "what the operator read, decided and sent, and where it waited", "what happened outside that pass"},
	medOpSummary:   {"Operator Summary", "operator-summary", "what a capture of the cluster says: its problems from cause to consequence, and what happened when", "what the capture does not hold; each problem says so"},
	medPackets:     {"Packet capture", "packet-inspector", "statements and responses on the wire, retransmits, resets", "TLS payloads; the server's inside"},
	medCore:        {"Core dump", "core-dump", "every thread's stack at the crash", "anything before"},
	medPaste:       {"Pasted output", "", "exactly what was asked", "everything else"},
	medUnknown:     {"No reader yet", "", "", "stored and listed; no page reads it yet"},
}

// caseWholeCluster says whether a medium is about a cluster and not one node of it.
func caseWholeCluster(medium string) bool {
	return medium == medClusterDump || medium == medK8sStates || medium == medOperator || medium == medOpSummary
}

// ---- the model ----

type caseRecord struct {
	ID        int64       `json:"id"`
	Title     string      `json:"title"`
	Notes     string      `json:"notes,omitempty"`
	CreatedAt string      `json:"createdAt"`
	UpdatedAt string      `json:"updatedAt"`
	Frames    []caseFrame `json:"frames"`
	Nodes     []caseNode  `json:"nodes"`
	Items     []caseItem  `json:"items"`
	// Computed on every change and stored with the case.
	Anchors []caseAnchor `json:"anchors,omitempty"`
	Rules   string       `json:"rules"`
	// Size is the items' total bytes.
	Size int64 `json:"size"`
}

type caseFrame struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Kind   string   `json:"kind"` // galera | replication | group-replication | standalone | kubernetes | unknown
	Keys   []string `json:"keys,omitempty"`
	Manual bool     `json:"manual,omitempty"`
}

type caseNode struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	FrameID string   `json:"frameId"`
	Keys    []string `json:"keys,omitempty"` // identities: host:, uuid:, galera:, wsrep:
	Aliases []string `json:"aliases,omitempty"`
	Manual  bool     `json:"manual,omitempty"`
	// Why the node exists when nothing is tagged to it: "named in pxc-1's views".
	Why string `json:"why,omitempty"`
}

type caseWindow struct {
	From int64 `json:"from,omitempty"` // UTC seconds, after the item's clock offset
	To   int64 `json:"to,omitempty"`
}

// caseClock is an item's time base. Own times plus Offset are UTC.
type caseClock struct {
	Zone   string `json:"zone,omitempty"`   // what the item says: "Z", "+02:00", "CET", "" (none)
	Fixed  bool   `json:"fixed"`            // Offset is known
	Offset int64  `json:"offset,omitempty"` // seconds to add to the item's own times
	How    string `json:"how,omitempty"`    // how it was fixed
	Manual bool   `json:"manual,omitempty"`
}

// caseFacts is what an item says about itself, read once when it is added.
type caseFacts struct {
	Engine   string     `json:"engine,omitempty"`
	OwnFrom  int64      `json:"ownFrom,omitempty"` // the item's window on its own clock
	OwnTo    int64      `json:"ownTo,omitempty"`
	Zone     string     `json:"zone,omitempty"`
	ZoneOK   bool       `json:"zoneOk,omitempty"`
	ZoneHow  string     `json:"zoneHow,omitempty"`
	Name     string     `json:"name,omitempty"` // the best name for its node
	Keys     []string   `json:"keys,omitempty"` // its own node's identities
	Frame    []string   `json:"frame,omitempty"`
	Kind     string     `json:"kind,omitempty"` // frame kind it implies
	Members  []caseMemb `json:"members,omitempty"`
	Source   []string   `json:"source,omitempty"` // a replication source's identities
	Starts   []int64    `json:"starts,omitempty"` // server starts on its own clock (anchors)
	Lines    int        `json:"lines,omitempty"`
	Summary  string     `json:"summary,omitempty"`
	Problems []string   `json:"problems,omitempty"`
	// From a capture's status file (cases_status.go): its clock exactly, the data
	// directory's identity, where it sits in a Galera cluster's sequence, and notes on the
	// server's life.
	ClockOffset *int64   `json:"clockOffset,omitempty"`
	DataDir     string   `json:"dataDir,omitempty"`
	SeqFrom     int64    `json:"seqFrom,omitempty"`
	SeqTo       int64    `json:"seqTo,omitempty"`
	Notes       []string `json:"notes,omitempty"`
	// LogWrites: seconds (UTC) at which the capture saw the server's error log being
	// written (Error_log_latest_write): each is a line that log must have.
	LogWrites []int64 `json:"logWrites,omitempty"`
}

type caseMemb struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}

type caseItem struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Medium  string   `json:"medium"`
	Size    int64    `json:"size"`
	SHA256  string   `json:"sha256"`
	NodeID  string   `json:"nodeId,omitempty"`
	FrameID string   `json:"frameId,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	// Manual: the person tagged it; proposals leave it where it is.
	Manual   bool       `json:"manual,omitempty"`
	Excluded bool       `json:"excluded,omitempty"`
	AddedAt  string     `json:"addedAt"`
	AddedBy  string     `json:"addedBy,omitempty"`
	From     string     `json:"from,omitempty"` // the outer archive it came out of
	Window   caseWindow `json:"window"`
	Clock    caseClock  `json:"clock"`
	Facts    caseFacts  `json:"facts"`
	// Why it is on its node: "server_uuid 1e78… matches the pt-stalk capture of sps-1".
	Why string `json:"why,omitempty"`
	// Conflict: its own lines name a different node from the one it is tagged to.
	Conflict string `json:"conflict,omitempty"`
	// Link: where it came from in the app (a core's view), when a page sent it.
	Link *caseLink `json:"link,omitempty"`
	file string
}

type caseAnchor struct {
	Kind   string `json:"kind"` // server-start | same-lines | zone
	A      string `json:"a"`    // item ids
	B      string `json:"b,omitempty"`
	Offset int64  `json:"offset"` // seconds B's clock (or A's, when alone) needs
	Note   string `json:"note"`
	// Conflict: another anchor for the same item disagrees by more than 2 s.
	Conflict bool `json:"conflict,omitempty"`
}

// ---- storage ----

var caseLocks sync.Map // case id → *sync.Mutex: one change at a time per case

func caseLock(id int64) *sync.Mutex {
	l, _ := caseLocks.LoadOrStore(id, &sync.Mutex{})
	return l.(*sync.Mutex)
}

func casesDir() string {
	dir := filepath.Dir(envOr("DB_PATH", "dbcanvas.db"))
	if dir == "" || dir == "." {
		dir = "."
	}
	return filepath.Join(dir, "cases")
}

func caseItemPath(cid int64, iid string) string {
	return filepath.Join(casesDir(), strconv.FormatInt(cid, 10), iid)
}

func (s *Store) CaseList(owner int64) ([]caseRecord, error) {
	rows, err := s.db.Query(`SELECT id, body FROM cases WHERE owner_id = ? ORDER BY updated_at DESC`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []caseRecord
	for rows.Next() {
		var id int64
		var body string
		if err := rows.Scan(&id, &body); err != nil {
			return nil, err
		}
		var c caseRecord
		if json.Unmarshal([]byte(body), &c) == nil {
			c.ID = id
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

func (s *Store) CaseGet(owner, id int64) (caseRecord, error) {
	var body string
	err := s.db.QueryRow(`SELECT body FROM cases WHERE id = ? AND owner_id = ?`, id, owner).Scan(&body)
	if err != nil {
		return caseRecord{}, err
	}
	var c caseRecord
	if err := json.Unmarshal([]byte(body), &c); err != nil {
		return caseRecord{}, err
	}
	c.ID = id
	if c.Nodes == nil {
		c.Nodes = []caseNode{}
	}
	if c.Frames == nil {
		c.Frames = []caseFrame{}
	}
	return c, nil
}

func (s *Store) CaseCreate(owner int64, c caseRecord) (int64, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	c.CreatedAt, c.UpdatedAt, c.Rules = now, now, caseRulesVersion
	body, _ := json.Marshal(c)
	res, err := s.db.Exec(`INSERT INTO cases (owner_id, title, body, created_at, updated_at) VALUES (?,?,?,?,?)`,
		owner, c.Title, string(body), now, now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) CaseSave(owner int64, c *caseRecord) error {
	c.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	c.Rules = caseRulesVersion
	body, _ := json.Marshal(c)
	res, err := s.db.Exec(`UPDATE cases SET title = ?, body = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
		c.Title, string(body), c.UpdatedAt, c.ID, owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) CaseDelete(owner, id int64) error {
	res, err := s.db.Exec(`DELETE FROM cases WHERE id = ? AND owner_id = ?`, id, owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return os.RemoveAll(filepath.Join(casesDir(), strconv.FormatInt(id, 10)))
}

// ---- detection: what an item is ----

// caseDetect names an item's medium from its bytes. Archives are looked into: a pt-stalk
// archive, a diagnostic.data folder and a cluster dump are each one item; any other archive
// is opened and its members become items of their own (the expanded list is returned).
func caseDetect(name string, data []byte) (medium string, members []caseUpload) {
	switch {
	case len(data) >= 4 && (bytes.Equal(data[:4], []byte{0xd4, 0xc3, 0xb2, 0xa1}) || bytes.Equal(data[:4], []byte{0xa1, 0xb2, 0xc3, 0xd4}) ||
		bytes.Equal(data[:4], []byte{0x0a, 0x0d, 0x0d, 0x0a}) || bytes.Equal(data[:4], []byte{0x4d, 0x3c, 0xb2, 0xa1})):
		return medPackets, nil
	case len(data) >= 18 && bytes.Equal(data[:4], []byte{0x7f, 'E', 'L', 'F'}) && (data[16] == 4 || data[17] == 4):
		return medCore, nil
	case len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b:
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return medUnknown, nil
		}
		inner, _ := io.ReadAll(io.LimitReader(gz, caseMaxItemBytes*2))
		if caseIsTar(inner) {
			return caseDetectTar(name, inner)
		}
		m, _ := caseDetect(strings.TrimSuffix(name, ".gz"), inner)
		if m == medUnknown {
			return medUnknown, nil
		}
		// A gzipped log: kept as it came, read through the gzip.
		return m, nil
	case caseIsTar(data):
		return caseDetectTar(name, data)
	}
	return caseDetectText(name, data), nil
}

func caseIsTar(b []byte) bool { return len(b) > 262 && string(b[257:262]) == "ustar" }

type caseUpload struct {
	Name string
	Data []byte
	// Set by a page that sends what it read (the Core dump page, coreinvestigation.go): the
	// medium as it is (no detection), the facts it already knows, and the way back to it.
	Medium string
	Facts  *caseFacts
	Link   *caseLink
}

// caseLink is the way back from an item to the page it came from: a core's view, a moment in
// Kubernetes States, a pass in the Operator Debugger.
type caseLink struct {
	Kind   string `json:"kind"`             // core | k8s | operator | opsummary
	Href   string `json:"href,omitempty"`   // k8s, operator, opsummary: the page's address, "#diagnose/k8s?c=rec:5&at=…"
	Core   string `json:"core"`             // the core's id, <stackId>~<nodeId>~<core file>
	View   string `json:"view,omitempty"`   // overview | waits | sessions | … (the page's tabs)
	Reader string `json:"reader,omitempty"` // the reader a section came from
	// Section is the index of the one section sent (in the reader's envelope); absent: the whole
	// reader. The page scrolls to and lights that section. Old links carry neither, and open the view.
	Section *int   `json:"section,omitempty"`
	Root    string `json:"root,omitempty"`  // the wait-graph root a chain starts at
	Label   string `json:"label,omitempty"` // what the link says: "core.1234 on pxc-1, Overview"
}

func caseDetectTar(name string, data []byte) (string, []caseUpload) {
	tr := tar.NewReader(bytes.NewReader(data))
	var names []string
	var files []caseUpload
	for len(files) < caseMaxExpand*4 {
		h, err := tr.Next()
		if err != nil {
			break
		}
		names = append(names, h.Name)
		if h.Typeflag == tar.TypeReg && h.Size <= caseMaxItemBytes {
			b, _ := io.ReadAll(io.LimitReader(tr, caseMaxItemBytes))
			files = append(files, caseUpload{Name: h.Name, Data: b})
		}
	}
	all := strings.Join(names, "\n")
	switch {
	case strings.Contains(all, "-mysqladmin") || strings.Contains(all, "-innodbstatus1"):
		return medPtStalk, nil
	case strings.Contains(all, "diagnostic.data/") || regexp.MustCompile(`(^|/)metrics\.\d{4}-`).MatchString(all):
		return medFTDC, nil
	case strings.Contains(all, "cluster-dump") || (strings.Contains(all, "/events") && strings.Contains(all, "/pods")):
		return medClusterDump, nil
	}
	// Any other archive: its files are the items.
	var out []caseUpload
	for _, f := range files {
		if len(out) >= caseMaxExpand {
			break
		}
		if len(f.Data) == 0 || strings.HasPrefix(filepath.Base(f.Name), ".") {
			continue
		}
		out = append(out, caseUpload{Name: f.Name, Data: f.Data})
	}
	return "archive", out
}

var (
	caseSlowRe   = regexp.MustCompile(`(?m)^# Query_time: [\d.]+`)
	casePasteRes = []*regexp.Regexp{
		regexp.MustCompile(`INNODB MONITOR OUTPUT`),
		regexp.MustCompile(`(?m)^\s*(Replica|Slave)_IO_State:`),
		regexp.MustCompile(`(?m)^\s*"?(members|myState)"?\s*:`),
		regexp.MustCompile(`(?m)^\[mysqld\]`),
		regexp.MustCompile(`(?m)^\|\s*Variable_name\s*\|`),
	}
)

func caseDetectText(name string, data []byte) string {
	head := data
	if len(head) > 2<<20 {
		head = head[:2<<20]
	}
	s := string(head)
	if !caseLooksText(head) {
		return medUnknown
	}
	if caseSlowRe.MatchString(s) {
		return medSlowLog
	}
	// A log: one of Log Summary's engines must recognise several of its lines.
	n := 0
	for i, line := range strings.Split(s, "\n") {
		if i > 800 || n >= 3 {
			break
		}
		if lsMySQLHeader.MatchString(line) {
			n++
		} else if _, _, ok := pktClassifyPGLogLine(line); ok {
			n++
		} else if _, ok := pktClassifyMongoLogLine(line); ok {
			n++
		} else if _, ok := pktClassifyValkeyLogLine(line); ok {
			n++
		}
	}
	if n >= 2 || lsSniffK8sEvents(s) || lsSniffOperator(s) != "" {
		switch lsSniffEngine(s) {
		case pktEngineMySQL:
			return medMySQLLog
		case pktEnginePostgres:
			return medPGLog
		case pktEngineMongoDB:
			return medMongoLog
		case pktEngineValkey:
			return medValkeyLog
		case pktEngineXtrabackup, pktEnginePgBackRest:
			return medToolLog
		case pktEngineProxySQL, pktEnginePgBouncer:
			return medPoolerLog
		case pktEngineK8sEvents:
			return medK8sEvents
		case pktEngineOperator:
			return medOperatorLog
		}
		return medMySQLLog
	}
	for _, re := range casePasteRes {
		if re.MatchString(s) {
			return medPaste
		}
	}
	return medUnknown
}

func caseLooksText(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	n := len(b)
	if n > 4096 {
		n = 4096
	}
	bad := 0
	for _, c := range b[:n] {
		if c == 0 {
			return false
		}
		if c < 9 || (c > 13 && c < 32) {
			bad++
		}
	}
	return bad*100 < n
}

// ---- reading an item's facts ----

var (
	caseTSRe       = regexp.MustCompile(`^(\d{4}-\d\d-\d\d)[T ](\d\d:\d\d:\d\d)(\.\d+)?(Z|[+-]\d\d:?\d\d| [A-Z]{2,5}\b)?`)
	caseMongoTSRe  = regexp.MustCompile(`"\$date":"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?)(Z|[+-]\d\d:?\d\d)"`)
	caseMyUUIDRe   = regexp.MustCompile(`My UUID: ([0-9a-f]{8}-[0-9a-f-]{27})`)
	caseMemberRe   = regexp.MustCompile(`^\s*\d+: ([0-9a-f]{8}-[0-9a-f-]{27}), (\S+)\s*$`)
	caseGroupRe    = regexp.MustCompile(`group UUID = ([0-9a-f]{8}-[0-9a-f-]{27})`)
	caseSourceRe   = regexp.MustCompile(`connected to source '[^@']*@([^:']+):\d+' with server_uuid=([0-9a-f]{8}-[0-9a-f-]{27})`)
	caseStartRe    = regexp.MustCompile(`starting as process \d+|ready for connections`)
	caseBaseHostRe = regexp.MustCompile(`base_host = ([A-Za-z0-9.-]+);`)
	caseRSNameRe   = regexp.MustCompile(`"replSetName":"([^"]+)"`)
	caseHostPort   = regexp.MustCompile(`"(?:host|hostAndPort)":"([^":]+):\d+"`)
)

// caseFileNode is the node a file's name suggests ("pxc01.err" → pxc1), a weak identity
// used only when the item's own lines name nothing.
var caseFileNodeRe = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9]*?)[-_.]?0*(\d+)`)

func caseFileNode(name string) string {
	base := strings.ToLower(filepath.Base(name))
	base = strings.TrimPrefix(base, "ptstalk-")
	for _, mm := range caseFileNodeRe.FindAllStringSubmatch(base, -1) {
		// A rotated log ("error.log.1") or a date is not a host.
		if caseFileWords[mm[1]] {
			continue
		}
		return mm[0] // as written ("spx-1", "pxc01"); identity keys are normalised separately
	}
	return ""
}

// caseShort is a host's first DNS label, as written: the name a node is shown by.
func caseShort(h string) string {
	h = strings.TrimSpace(h)
	if caseIPRe.MatchString(h) {
		return h
	}
	if i := strings.IndexByte(h, '.'); i > 0 {
		return h[:i]
	}
	return h
}

var caseFileWords = map[string]bool{"log": true, "err": true, "error": true, "mysqld": true, "mysql": true, "slow": true,
	"general": true, "ptstalk": true, "file": true, "tar": true, "gz": true, "out": true, "txt": true, "mongod": true,
	"postgresql": true, "postgres": true, "valkey": true, "redis": true, "metrics": true, "core": true, "dump": true, "x": true}

// caseNorm makes host names comparable: lower case, the first DNS label, no punctuation,
// no leading zeros on the number ("pxc-01.example.net" and "pxc1" are one host).
func caseNorm(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if caseIPRe.MatchString(h) {
		return h
	}
	if i := strings.IndexByte(h, '.'); i > 0 {
		h = h[:i]
	}
	h = strings.NewReplacer("-", "", "_", "").Replace(h)
	if mm := caseTrailNumRe.FindStringSubmatch(h); mm != nil {
		return mm[1] + mm[2]
	}
	return h
}

var (
	caseIPRe       = regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+$`)
	caseTrailNumRe = regexp.MustCompile(`^([a-z][a-z0-9]*?)0*(\d+)$`)
)

func caseParseOwn(date, clock, frac string) int64 {
	t, err := time.Parse("2006-01-02 15:04:05", date+" "+clock)
	if err != nil {
		return 0
	}
	return t.Unix()
}

func caseZoneOffset(z string) (int64, bool) {
	z = strings.TrimSpace(z)
	switch z {
	case "Z", "UTC", "GMT":
		return 0, true
	}
	if len(z) >= 5 && (z[0] == '+' || z[0] == '-') {
		d := strings.ReplaceAll(z[1:], ":", "")
		if len(d) == 4 {
			h, _ := strconv.Atoi(d[:2])
			mi, _ := strconv.Atoi(d[2:])
			off := int64(h*3600 + mi*60)
			if z[0] == '+' {
				return -off, true // local = UTC + off, so UTC = local - off
			}
			return off, true
		}
	}
	return 0, false
}

// caseReadFacts reads the facts an item states about itself.
func caseReadFacts(it *caseItem, data []byte) {
	f := &it.Facts
	switch it.Medium {
	case medPtStalk:
		caseReadPtStalk(f, data)
	case medMySQLLog, medPGLog, medMongoLog, medValkeyLog, medToolLog, medPoolerLog, medSlowLog, medOperatorLog:
		if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
			if gz, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
				data, _ = io.ReadAll(io.LimitReader(gz, caseMaxItemBytes))
			}
		}
		caseReadLog(f, it.Medium, data)
	}
	if f.Name == "" {
		f.Name = caseFileNode(it.Name)
	}
}

func caseReadLog(f *caseFacts, medium string, data []byte) {
	var first, last int64
	zone := ""
	lines := strings.Split(string(data), "\n")
	f.Lines = len(lines)
	members := map[string]string{}
	var mine string
	for _, l := range lines {
		var t int64
		var z string
		if mm := caseTSRe.FindStringSubmatch(l); mm != nil {
			t, z = caseParseOwn(mm[1], mm[2], mm[3]), strings.TrimSpace(mm[4])
		} else if mm := caseMongoTSRe.FindStringSubmatch(l); mm != nil {
			if p, err := time.Parse("2006-01-02T15:04:05", mm[1][:19]); err == nil {
				t, z = p.Unix(), mm[2]
			}
		}
		if t > 0 {
			if first == 0 {
				first, zone = t, z
			}
			last = t
			if caseStartRe.MatchString(l) && strings.Contains(l, "starting as process") {
				f.Starts = append(f.Starts, t)
			}
		}
		if mm := caseMyUUIDRe.FindStringSubmatch(l); mm != nil {
			mine = mm[1]
		}
		if mm := caseBaseHostRe.FindStringSubmatch(l); mm != nil {
			f.Keys = caseAddKey(f.Keys, "host:"+caseNorm(mm[1]))
			if f.Name == "" {
				f.Name = caseShort(mm[1])
			}
		}
		if mm := caseMemberRe.FindStringSubmatch(l); mm != nil {
			members[mm[1]] = mm[2]
		}
		if mm := caseGroupRe.FindStringSubmatch(l); mm != nil {
			f.Frame = caseAddKey(f.Frame, "galera-group:"+mm[1])
			f.Kind = "galera"
		}
		if mm := caseSourceRe.FindStringSubmatch(l); mm != nil {
			f.Source = caseAddKey(f.Source, "host:"+caseNorm(mm[1]))
			f.Source = caseAddKey(f.Source, "uuid:"+mm[2])
			if f.Kind == "" {
				f.Kind = "replication"
			}
		}
		if mm := caseRSNameRe.FindStringSubmatch(l); mm != nil {
			f.Frame = caseAddKey(f.Frame, "rs:"+mm[1])
			f.Kind = "replica-set"
		}
	}
	f.OwnFrom, f.OwnTo = first, last
	f.Zone = zone
	if off, ok := caseZoneOffset(zone); ok {
		_ = off
		f.ZoneOK, f.ZoneHow = true, "its timestamps carry their zone ("+zone+")"
	}
	if mine != "" {
		f.Keys = caseAddKey(f.Keys, "galera:"+mine)
		if n := members[mine]; n != "" {
			f.Name = n
			f.Keys = caseAddKey(f.Keys, "host:"+caseNorm(n))
		}
	}
	for uuid, name := range members {
		f.Members = append(f.Members, caseMemb{Name: name, Key: "galera:" + uuid})
	}
	sort.Slice(f.Members, func(i, j int) bool { return f.Members[i].Name < f.Members[j].Name })
	if first > 0 {
		f.Summary = fmt.Sprintf("%d lines, %s to %s", len(lines), time.Unix(first, 0).UTC().Format("2006-01-02 15:04:05"), time.Unix(last, 0).UTC().Format("2006-01-02 15:04:05"))
	}
}

func caseReadPtStalk(f *caseFacts, data []byte) {
	m, err := parsePtStalk(data)
	if err != nil {
		f.Problems = append(f.Problems, "pt-stalk archive could not be read: "+err.Error())
		return
	}
	f.Engine = "mysql"
	if m.Capture != nil {
		f.OwnFrom, f.OwnTo = m.Capture.From, m.Capture.To
		if m.Capture.UptimeAtStart > 0 && m.Capture.From > 0 && len(m.Capture.Restarts) == 0 {
			f.Starts = append(f.Starts, m.Capture.From-int64(m.Capture.UptimeAtStart))
		}
		switch m.Capture.Role {
		case "galera":
			f.Kind = "galera"
		case "replica", "writer":
			f.Kind = "replication"
		}
	}
	host := m.Source.Host
	if h := m.vars["hostname"]; h != "" {
		host = h
	}
	if host != "" {
		f.Name = caseShort(host)
		f.Keys = caseAddKey(f.Keys, "host:"+caseNorm(host))
	}
	if v := m.vars["server_uuid"]; v != "" {
		f.Keys = caseAddKey(f.Keys, "uuid:"+v)
	}
	if v := m.vars["wsrep_node_name"]; v != "" && m.vars["wsrep_on"] == "ON" {
		f.Keys = caseAddKey(f.Keys, "host:"+caseNorm(v))
		f.Name = caseShort(v)
	}
	if v := m.vars["wsrep_cluster_name"]; v != "" && m.vars["wsrep_on"] == "ON" {
		f.Frame = caseAddKey(f.Frame, "galera-name:"+v)
	}
	if v := m.vars["system_time_zone"]; v != "" {
		f.Zone = v
		if _, ok := caseZoneOffset(v); ok {
			f.ZoneOK, f.ZoneHow = true, "system_time_zone="+v+" in its variables"
		}
	}
	// What the status file states: the clock, identities, the cluster's members.
	caseStatusFacts(f, m)
	if m.Replica != nil && m.Replica.Source != "" {
		f.Source = caseAddKey(f.Source, "host:"+caseNorm(m.Replica.Source))
		f.Kind = "replication"
	}
	if m.Capture != nil && m.Capture.From > 0 {
		f.Summary = fmt.Sprintf("%s, %d s, role %s", m.Capture.Mode, m.Capture.To-m.Capture.From, m.Capture.Role)
	}
}

// caseTarMember returns the first member whose name contains suffix, up to 8 MB.
func caseTarMember(data []byte, suffix string) ([]byte, bool) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return nil, false
		}
		if strings.Contains(h.Name, suffix) {
			b, _ := io.ReadAll(io.LimitReader(tr, 8<<20))
			return b, true
		}
	}
}

func caseAddKey(keys []string, k string) []string {
	for _, x := range keys {
		if x == k {
			return keys
		}
	}
	return append(keys, k)
}

// ---- proposals: topology from evidence ----

func caseSlug(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func caseShares(a, b []string) string {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return x
			}
		}
	}
	return ""
}

func caseKeyText(k string) string {
	kind, v, _ := strings.Cut(k, ":")
	if len(v) > 13 && strings.Count(v, "-") == 4 {
		v = v[:8] + "…"
	}
	switch kind {
	case "host":
		return "host name " + v
	case "uuid":
		return "server_uuid " + v
	case "galera":
		return "Galera member UUID " + v
	case "galera-group":
		return "Galera cluster UUID " + v
	case "galera-name":
		return "wsrep_cluster_name " + v
	case "rs":
		return "replica set " + v
	case "file":
		return "file name " + v
	}
	return k
}

// caseRebuild works out the topology, places the items, fixes the clocks and computes the
// windows. Manual tags and manual nodes are kept; everything else is proposed afresh, so the
// same evidence always gives the same board.
func caseRebuild(c *caseRecord) {
	// Keep the nodes and frames the person made; proposals are rebuilt.
	nodes, frames := []caseNode{}, []caseFrame{} // never null: evidence that names no node leaves both empty
	for _, n := range c.Nodes {
		if n.Manual {
			nodes = append(nodes, n)
		}
	}
	for _, fr := range c.Frames {
		if fr.Manual {
			frames = append(frames, fr)
		}
	}
	byID := func(id string) *caseNode {
		for i := range nodes {
			if nodes[i].ID == id {
				return &nodes[i]
			}
		}
		return nil
	}
	findNode := func(keys []string) (*caseNode, string) {
		for i := range nodes {
			if k := caseShares(nodes[i].Keys, keys); k != "" {
				return &nodes[i], k
			}
		}
		return nil, ""
	}
	newNode := func(name string, keys []string, why string) *caseNode {
		id := "n-" + caseSlug(name)
		if id == "n-" {
			id = "n-node"
		}
		for i := 2; byID(id) != nil; i++ {
			id = fmt.Sprintf("n-%s-%d", caseSlug(name), i)
		}
		nodes = append(nodes, caseNode{ID: id, Name: name, Keys: append([]string{}, keys...), Why: why})
		return &nodes[len(nodes)-1]
	}

	// Items in a stable order: the ones that say most about themselves first, so a log
	// that only has a file name joins a node a capture already named.
	order := make([]int, len(c.Items))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return len(c.Items[order[a]].Facts.Keys) > len(c.Items[order[b]].Facts.Keys)
	})
	for _, i := range order {
		it := &c.Items[i]
		it.Conflict = ""
		keys := append([]string{}, it.Facts.Keys...)
		weak := false
		if len(keys) == 0 && it.Facts.Name != "" && !caseWholeCluster(it.Medium) {
			keys = []string{"host:" + caseNorm(it.Facts.Name)}
			weak = true
		}
		if it.Manual {
			continue // placed below, once every proposed node exists
		}
		it.NodeID, it.Why = "", ""
		if caseWholeCluster(it.Medium) || len(keys) == 0 {
			continue // belongs to a frame or nowhere: the tray asks
		}
		n, k := findNode(keys)
		if n == nil {
			name := it.Facts.Name
			if name == "" {
				name = strings.TrimPrefix(keys[0], "host:")
			}
			why := "from its " + caseKeyText(keys[0])
			if weak {
				why = "from its file name only — check it"
			}
			n = newNode(name, keys, why)
			it.Why = why
		} else {
			it.Why = "its " + caseKeyText(k) + " matches " + n.Name
			if weak {
				it.Why = "its file name matches " + n.Name + " — nothing inside it names a node"
			}
		}
		for _, k := range keys {
			n.Keys = caseAddKey(n.Keys, k)
		}
		it.NodeID = n.ID
	}

	// Members a Galera log names become nodes, empty until something is tagged to them.
	for _, it := range c.Items {
		if it.Excluded {
			continue
		}
		for _, mb := range it.Facts.Members {
			if n, _ := findNode([]string{mb.Key, "host:" + caseNorm(mb.Name)}); n != nil {
				n.Keys = caseAddKey(caseAddKey(n.Keys, mb.Key), "host:"+caseNorm(mb.Name))
				continue
			}
			src := it.Name
			if sn := byID(it.NodeID); sn != nil {
				src = sn.Name
			}
			newNode(mb.Name, []string{mb.Key, "host:" + caseNorm(mb.Name)}, "named in "+src+"'s cluster views; no evidence from it yet")
		}
	}

	// Items the person placed: the tag stands, and the item's own identities are checked
	// against it — a log tagged pxc-2 whose views name it pxc-3 is flagged.
	for i := range c.Items {
		it := &c.Items[i]
		if !it.Manual {
			continue
		}
		n := byID(it.NodeID)
		if n == nil {
			it.NodeID = ""
			continue
		}
		var other *caseNode
		var k string
		for j := range nodes {
			if nodes[j].ID == n.ID {
				continue
			}
			if kk := caseShares(nodes[j].Keys, it.Facts.Keys); kk != "" && caseShares(n.Keys, []string{kk}) == "" {
				other, k = &nodes[j], kk
				break
			}
		}
		if other != nil {
			it.Conflict = fmt.Sprintf("tagged to %s, but its %s is %s's", n.Name, caseKeyText(k), other.Name)
			continue
		}
		for _, kk := range it.Facts.Keys {
			n.Keys = caseAddKey(n.Keys, kk)
		}
	}

	// Frames: a Galera cluster (by its UUID or name), a replication set (source and its
	// replicas), else each node alone. Nodes the person placed keep their frame.
	frameFor := func(keys []string, kind, name string) *caseFrame {
		for i := range frames {
			if caseShares(frames[i].Keys, keys) != "" {
				for _, k := range keys {
					frames[i].Keys = caseAddKey(frames[i].Keys, k)
				}
				return &frames[i]
			}
		}
		id := "f-" + caseSlug(name)
		for i := 2; ; i++ {
			dup := false
			for _, f := range frames {
				if f.ID == id {
					dup = true
				}
			}
			if !dup {
				break
			}
			id = fmt.Sprintf("f-%s-%d", caseSlug(name), i)
		}
		frames = append(frames, caseFrame{ID: id, Name: name, Kind: kind, Keys: append([]string{}, keys...)})
		return &frames[len(frames)-1]
	}
	for i := range nodes {
		if !nodes[i].Manual {
			nodes[i].FrameID = ""
		}
	}
	for _, it := range c.Items {
		n := byID(it.NodeID)
		if n == nil || it.Excluded {
			continue
		}
		if len(it.Facts.Frame) > 0 && n.FrameID != "" {
			for i := range frames {
				if frames[i].ID == n.FrameID {
					for _, k := range it.Facts.Frame {
						frames[i].Keys = caseAddKey(frames[i].Keys, k)
					}
				}
			}
		}
		if len(it.Facts.Frame) > 0 && n.FrameID == "" {
			name := "cluster"
			for _, k := range it.Facts.Frame {
				if strings.HasPrefix(k, "galera-name:") || strings.HasPrefix(k, "rs:") {
					_, name, _ = strings.Cut(k, ":")
				}
			}
			kind := it.Facts.Kind
			if kind == "" {
				kind = "galera"
			}
			fr := frameFor(it.Facts.Frame, kind, name)
			n.FrameID = fr.ID
			// The members it names belong to the same frame.
			for _, mb := range it.Facts.Members {
				if mn, _ := findNode([]string{mb.Key}); mn != nil && mn.FrameID == "" {
					mn.FrameID = fr.ID
				}
			}
		}
	}
	for _, it := range c.Items {
		n := byID(it.NodeID)
		if n == nil || it.Excluded || len(it.Facts.Source) == 0 {
			continue
		}
		src, _ := findNode(it.Facts.Source)
		if src == nil {
			src = newNode(strings.TrimPrefix(it.Facts.Source[0], "host:"), it.Facts.Source, "the replication source "+n.Name+" names; no evidence from it yet")
			n = byID(it.NodeID)
		}
		var fr *caseFrame
		if src.FrameID != "" {
			for i := range frames {
				if frames[i].ID == src.FrameID {
					fr = &frames[i]
				}
			}
		}
		if fr == nil {
			fr = frameFor([]string{"source:" + src.ID}, "replication", "replication from "+src.Name)
			src.FrameID = fr.ID
		}
		if n.FrameID == "" {
			n.FrameID = fr.ID
		}
	}
	for i := range nodes {
		if nodes[i].FrameID == "" {
			fr := frameFor([]string{"alone:" + nodes[i].ID}, "standalone", nodes[i].Name)
			nodes[i].FrameID = fr.ID
		}
	}
	// Frames left empty (a manual frame whose nodes moved) are kept only if manual.
	var keptFrames []caseFrame
	for _, fr := range frames {
		used := fr.Manual
		for _, n := range nodes {
			if n.FrameID == fr.ID {
				used = true
			}
		}
		if used {
			keptFrames = append(keptFrames, fr)
		}
	}
	sort.SliceStable(nodes, func(i, j int) bool {
		if nodes[i].FrameID != nodes[j].FrameID {
			return nodes[i].FrameID < nodes[j].FrameID
		}
		return nodes[i].Name < nodes[j].Name
	})
	c.Nodes, c.Frames = nodes, keptFrames
	for i := range c.Items {
		if n := byID(c.Items[i].NodeID); n != nil && !caseWholeCluster(c.Items[i].Medium) {
			c.Items[i].FrameID = n.FrameID
		}
	}
	caseClocks(c)
	c.Size = 0
	for _, it := range c.Items {
		c.Size += it.Size
	}
}

// ---- clocks and anchors ----

// caseClocks fixes each item's clock: from its own zone marker, from its variables, or from
// an anchor with another item of the same node — a server start seen as Uptime in a capture
// and as the start-up line in that node's log. Manual offsets stand. Anchors that disagree by
// more than two seconds are marked.
func caseClocks(c *caseRecord) {
	c.Anchors = nil
	for i := range c.Items {
		it := &c.Items[i]
		if it.Clock.Manual {
			it.Clock.Fixed = true
			continue
		}
		it.Clock = caseClock{Zone: it.Facts.Zone}
		if it.Facts.ZoneOK {
			off, _ := caseZoneOffset(it.Facts.Zone)
			if it.Facts.ClockOffset != nil { // stated by the capture itself, to the second
				off = *it.Facts.ClockOffset
			}
			it.Clock.Fixed, it.Clock.Offset, it.Clock.How = true, off, it.Facts.ZoneHow
		}
	}
	// Server-start anchors between items of one node: the capture's first sample minus its
	// Uptime is the start on the capture's clock; the log's "starting as process" line is the
	// same start on the log's clock (a second or so earlier — the server writes it before it
	// can answer).
	for i := range c.Items {
		a := &c.Items[i]
		if a.Excluded || len(a.Facts.Starts) == 0 || a.NodeID == "" {
			continue
		}
		for j := range c.Items {
			b := &c.Items[j]
			if i == j || b.Excluded || b.NodeID != a.NodeID || len(b.Facts.Starts) == 0 || a.Medium == b.Medium {
				continue
			}
			if a.Medium != medPtStalk || !b.Clock.Fixed {
				continue // anchor a capture to a log whose clock is fixed
			}
			start := a.Facts.Starts[0]
			// The log's start nearest the capture's, after the log's offset.
			best, bestD := int64(0), int64(1<<62)
			for _, s := range b.Facts.Starts {
				u := s + b.Clock.Offset
				if d := absI64(u - (start + a.Clock.Offset)); d < bestD {
					best, bestD = u, d
				}
			}
			if best == 0 {
				continue
			}
			off := best - start
			anc := caseAnchor{Kind: "server-start", A: b.ID, B: a.ID, Offset: off,
				Note: fmt.Sprintf("the server start in %s (Uptime %s) is the start-up line in %s", a.Name, "at the first sample", b.Name)}
			// Round to whole hours when within a minute of one: a zone, not drift.
			if r := (off + 1800) / 3600 * 3600; absI64(off-r) <= 60 {
				anc.Note += fmt.Sprintf("; %+d h is a time zone", r/3600)
				off = r
				anc.Offset = r
			}
			if a.Clock.Fixed && !a.Clock.Manual && absI64(a.Clock.Offset-off) > caseAnchorTolSecs {
				anc.Conflict = true
				anc.Note += fmt.Sprintf("; disagrees with %s (%+d s)", a.Clock.How, a.Clock.Offset)
			}
			c.Anchors = append(c.Anchors, anc)
			if !a.Clock.Manual && (!a.Clock.Fixed || !anc.Conflict) {
				a.Clock.Fixed, a.Clock.Offset = true, off
				a.Clock.How = "anchored to " + b.Name + " by the server start"
			}
		}
	}
	caseLogWriteAnchors(c)
	for i := range c.Items {
		it := &c.Items[i]
		it.Window = caseWindow{}
		if it.Facts.OwnFrom > 0 {
			it.Window = caseWindow{From: it.Facts.OwnFrom + it.Clock.Offset, To: it.Facts.OwnTo + it.Clock.Offset}
		}
	}
}

// ---- HTTP ----

func (a *App) caseOwner(w http.ResponseWriter, r *http.Request) (User, bool) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
	}
	return u, ok
}

func (a *App) caseLoad(w http.ResponseWriter, r *http.Request) (User, caseRecord, bool) {
	u, ok := a.caseOwner(w, r)
	if !ok {
		return u, caseRecord{}, false
	}
	id, err := strconv.ParseInt(r.PathValue("cid"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad investigation id")
		return u, caseRecord{}, false
	}
	c, err := a.store.CaseGet(u.ID, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no such investigation")
		return u, caseRecord{}, false
	}
	return u, c, true
}

type caseSummary struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
	Items     int    `json:"items"`
	Nodes     int    `json:"nodes"`
	Frames    int    `json:"frames"`
	Size      int64  `json:"size"`
}

func (a *App) handleCaseList(w http.ResponseWriter, r *http.Request) {
	u, ok := a.caseOwner(w, r)
	if !ok {
		return
	}
	cs, err := a.store.CaseList(u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := []caseSummary{}
	for _, c := range cs {
		out = append(out, caseSummary{ID: c.ID, Title: c.Title, UpdatedAt: c.UpdatedAt, Items: len(c.Items), Nodes: len(c.Nodes), Frames: len(c.Frames), Size: c.Size})
	}
	writeJSON(w, http.StatusOK, map[string]any{"cases": out, "media": caseMediumInfo})
}

func (a *App) handleCaseCreate(w http.ResponseWriter, r *http.Request) {
	u, ok := a.caseOwner(w, r)
	if !ok {
		return
	}
	var req struct {
		Title string `json:"title"`
		Notes string `json:"notes"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req)
	req.Title = strings.TrimSpace(req.Title)
	if req.Title == "" {
		req.Title = "Investigation of " + time.Now().UTC().Format("2006-01-02 15:04")
	}
	if len(req.Title) > caseMaxTitle {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("a title is at most %d characters", caseMaxTitle))
		return
	}
	c := caseRecord{Title: req.Title, Notes: req.Notes, Frames: []caseFrame{}, Nodes: []caseNode{}, Items: []caseItem{}}
	id, err := a.store.CaseCreate(u.ID, c)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	c, _ = a.store.CaseGet(u.ID, id)
	writeJSON(w, http.StatusCreated, c)
}

func (a *App) handleCaseGet(w http.ResponseWriter, r *http.Request) {
	_, c, ok := a.caseLoad(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (a *App) handleCaseUpdate(w http.ResponseWriter, r *http.Request) {
	u, c, ok := a.caseLoad(w, r)
	if !ok {
		return
	}
	mu := caseLock(c.ID)
	mu.Lock()
	defer mu.Unlock()
	c, _ = a.store.CaseGet(u.ID, c.ID)
	var req struct {
		Title *string `json:"title"`
		Notes *string `json:"notes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if t == "" || len(t) > caseMaxTitle {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("a title is 1 to %d characters", caseMaxTitle))
			return
		}
		c.Title = t
	}
	if req.Notes != nil {
		c.Notes = *req.Notes
	}
	if err := a.store.CaseSave(u.ID, &c); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (a *App) handleCaseDelete(w http.ResponseWriter, r *http.Request) {
	u, c, ok := a.caseLoad(w, r)
	if !ok {
		return
	}
	if err := a.store.CaseDelete(u.ID, c.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": c.ID})
}

// handleCaseItems adds evidence: files (multipart "files") or a paste ("paste" with an
// optional "name"). "node" tags every added item to that node at once; "tags" (comma
// separated) are free tags. An outer archive becomes its members. A file already in the case
// (same SHA-256) is not added twice.
func (a *App) handleCaseItems(w http.ResponseWriter, r *http.Request) {
	u, c, ok := a.caseLoad(w, r)
	if !ok {
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "could not read the upload: "+err.Error())
		return
	}
	var ups []caseUpload
	for _, fh := range r.MultipartForm.File["files"] {
		f, err := fh.Open()
		if err != nil {
			writeErr(w, http.StatusBadRequest, fh.Filename+": "+err.Error())
			return
		}
		data, _ := io.ReadAll(io.LimitReader(f, caseMaxItemBytes+1))
		f.Close()
		if len(data) > caseMaxItemBytes {
			writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("%s is larger than %d MB", fh.Filename, caseMaxItemBytes>>20))
			return
		}
		ups = append(ups, caseUpload{Name: fh.Filename, Data: data})
	}
	if p := r.FormValue("paste"); strings.TrimSpace(p) != "" {
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			name = "pasted " + time.Now().UTC().Format("15:04:05")
		}
		ups = append(ups, caseUpload{Name: name, Data: []byte(p)})
	}
	if len(ups) == 0 {
		writeErr(w, http.StatusBadRequest, "add at least one file or a paste")
		return
	}
	var tags []string
	for _, t := range strings.Split(r.FormValue("tags"), ",") {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
	}
	added, skipped, err := a.caseAdd(u, c.ID, ups, r.FormValue("node"), tags)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	c, _ = a.store.CaseGet(u.ID, c.ID)
	writeJSON(w, http.StatusOK, map[string]any{"case": c, "added": added, "skipped": skipped})
}

// caseAdd stores, detects and reads new items, then re-proposes the case.
func (a *App) caseAdd(u User, cid int64, ups []caseUpload, node string, tags []string) ([]string, []string, error) {
	mu := caseLock(cid)
	mu.Lock()
	defer mu.Unlock()
	c, err := a.store.CaseGet(u.ID, cid)
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	for _, it := range c.Items {
		seen[it.SHA256] = true
	}
	var added, skipped []string
	var queue []struct {
		up   caseUpload
		from string
	}
	for _, up := range ups {
		queue = append(queue, struct {
			up   caseUpload
			from string
		}{up, ""})
	}
	if err := os.MkdirAll(filepath.Join(casesDir(), strconv.FormatInt(cid, 10)), 0o700); err != nil {
		return nil, nil, err
	}
	for len(queue) > 0 {
		q := queue[0]
		queue = queue[1:]
		if len(c.Items) >= caseMaxItems {
			skipped = append(skipped, q.up.Name+" (an investigation holds at most "+strconv.Itoa(caseMaxItems)+" items)")
			continue
		}
		sum := sha256.Sum256(q.up.Data)
		h := hex.EncodeToString(sum[:])
		if seen[h] {
			skipped = append(skipped, q.up.Name+" (already in the investigation)")
			continue
		}
		medium, members := q.up.Medium, []caseUpload(nil)
		if medium == "" {
			medium, members = caseDetect(q.up.Name, q.up.Data)
		}
		if medium == "archive" {
			if len(members) == 0 {
				medium = medUnknown
			} else {
				for _, m := range members {
					queue = append(queue, struct {
						up   caseUpload
						from string
					}{m, filepath.Base(q.up.Name)})
				}
				continue
			}
		}
		seen[h] = true
		it := caseItem{ID: "i" + h[:12], Name: filepath.Base(q.up.Name), Medium: medium, Size: int64(len(q.up.Data)), SHA256: h,
			AddedAt: time.Now().UTC().Format(time.RFC3339), AddedBy: u.Username, From: q.from, Tags: tags}
		if node != "" {
			it.NodeID, it.Manual = node, true
		}
		if q.up.Facts != nil {
			it.Facts = *q.up.Facts
		}
		it.Link = q.up.Link
		caseReadFacts(&it, q.up.Data)
		if err := os.WriteFile(caseItemPath(cid, it.ID), q.up.Data, 0o600); err != nil {
			return added, skipped, err
		}
		c.Items = append(c.Items, it)
		added = append(added, it.ID)
	}
	caseRebuild(&c)
	return added, skipped, a.store.CaseSave(u.ID, &c)
}

// handleCaseTag retags an item: to a node (or "" for the tray, or "auto" to take the
// proposal again), free tags, excluded, a manual clock offset.
func (a *App) handleCaseTag(w http.ResponseWriter, r *http.Request) {
	u, c, ok := a.caseLoad(w, r)
	if !ok {
		return
	}
	var req struct {
		Node     *string   `json:"node"`
		Tags     *[]string `json:"tags"`
		Excluded *bool     `json:"excluded"`
		Offset   *int64    `json:"offset"`
		Auto     bool      `json:"autoClock"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	mu := caseLock(c.ID)
	mu.Lock()
	defer mu.Unlock()
	c, _ = a.store.CaseGet(u.ID, c.ID)
	iid := r.PathValue("iid")
	var it *caseItem
	for i := range c.Items {
		if c.Items[i].ID == iid {
			it = &c.Items[i]
		}
	}
	if it == nil {
		writeErr(w, http.StatusNotFound, "no such item in this investigation")
		return
	}
	if req.Node != nil {
		switch *req.Node {
		case "auto":
			it.Manual, it.NodeID = false, ""
		case "":
			it.Manual, it.NodeID = true, ""
		default:
			found := false
			for _, n := range c.Nodes {
				if n.ID == *req.Node {
					found = true
				}
			}
			if !found {
				writeErr(w, http.StatusBadRequest, "no such node in this investigation")
				return
			}
			it.Manual, it.NodeID = true, *req.Node
			// The node is now the person's: it stays even if no proposal would make it.
			for i := range c.Nodes {
				if c.Nodes[i].ID == *req.Node {
					c.Nodes[i].Manual = true
				}
			}
		}
	}
	if req.Tags != nil {
		it.Tags = nil
		for _, t := range *req.Tags {
			if t = strings.TrimSpace(t); t != "" && len(t) <= 60 {
				it.Tags = append(it.Tags, t)
			}
		}
	}
	if req.Excluded != nil {
		it.Excluded = *req.Excluded
	}
	if req.Offset != nil {
		it.Clock = caseClock{Zone: it.Facts.Zone, Fixed: true, Offset: *req.Offset, Manual: true, How: "set by hand"}
	}
	if req.Auto {
		it.Clock.Manual = false
	}
	caseRebuild(&c)
	if err := a.store.CaseSave(u.ID, &c); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (a *App) handleCaseItemDelete(w http.ResponseWriter, r *http.Request) {
	u, c, ok := a.caseLoad(w, r)
	if !ok {
		return
	}
	mu := caseLock(c.ID)
	mu.Lock()
	defer mu.Unlock()
	c, _ = a.store.CaseGet(u.ID, c.ID)
	iid := r.PathValue("iid")
	kept := c.Items[:0]
	found := false
	for _, it := range c.Items {
		if it.ID == iid {
			found = true
			continue
		}
		kept = append(kept, it)
	}
	if !found {
		writeErr(w, http.StatusNotFound, "no such item in this investigation")
		return
	}
	c.Items = kept
	_ = os.Remove(caseItemPath(c.ID, iid))
	caseRebuild(&c)
	if err := a.store.CaseSave(u.ID, &c); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (a *App) caseItemData(w http.ResponseWriter, r *http.Request) (caseRecord, caseItem, []byte, bool) {
	_, c, ok := a.caseLoad(w, r)
	if !ok {
		return c, caseItem{}, nil, false
	}
	iid := r.PathValue("iid")
	for _, it := range c.Items {
		if it.ID == iid {
			data, err := os.ReadFile(caseItemPath(c.ID, iid))
			if err != nil {
				writeErr(w, http.StatusNotFound, "the item's file is missing from storage")
				return c, it, nil, false
			}
			return c, it, data, true
		}
	}
	writeErr(w, http.StatusNotFound, "no such item in this investigation")
	return c, caseItem{}, nil, false
}

func (a *App) handleCaseItemRaw(w http.ResponseWriter, r *http.Request) {
	_, it, data, ok := a.caseItemData(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", it.Name))
	_, _ = w.Write(data)
}

// handleCaseItemStalk reads a pt-stalk item in Stalk Summary's reader.
func (a *App) handleCaseItemStalk(w http.ResponseWriter, r *http.Request) {
	_, it, data, ok := a.caseItemData(w, r)
	if !ok {
		return
	}
	if it.Medium != medPtStalk {
		writeErr(w, http.StatusBadRequest, "this item is not a pt-stalk archive")
		return
	}
	m, err := parsePtStalk(data)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, m)
}

// handleCaseLogs opens the case's logs in Log Summary as one bundle: each log under its
// node's name and with its clock offset, so the timeline is the case's.
func (a *App) handleCaseLogs(w http.ResponseWriter, r *http.Request) {
	_, c, ok := a.caseLoad(w, r)
	if !ok {
		return
	}
	var req struct {
		Items []string `json:"items"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req)
	want := map[string]bool{}
	for _, id := range req.Items {
		want[id] = true
	}
	nodeName := map[string]string{}
	for _, n := range c.Nodes {
		nodeName[n.ID] = n.Name
	}
	var inputs []lsInput
	for _, it := range c.Items {
		if it.Excluded || caseMediumInfo[it.Medium].Reader != "log-summary" || (len(want) > 0 && !want[it.ID]) {
			continue
		}
		data, err := os.ReadFile(caseItemPath(c.ID, it.ID))
		if err != nil {
			continue
		}
		if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
			if gz, err := gzip.NewReader(bytes.NewReader(data)); err == nil {
				data, _ = io.ReadAll(io.LimitReader(gz, caseMaxItemBytes))
			}
		}
		in := lsInput{Name: it.Name, Origin: "case", Data: data, Node: nodeName[it.NodeID]}
		// Log Summary fixes zones itself; a manual offset is the correction it cannot make.
		if it.Clock.Manual {
			in.Offset = float64(it.Clock.Offset)
		}
		inputs = append(inputs, in)
	}
	if len(inputs) == 0 {
		writeErr(w, http.StatusBadRequest, "this investigation has no logs Log Summary can read")
		return
	}
	if len(inputs) > lsMaxUploadFiles {
		inputs = inputs[:lsMaxUploadFiles]
	}
	writeJSON(w, http.StatusOK, lsNewBundle(c.Title, "upload", 0, "", inputs).public())
}

// handleCaseTopology adds, renames or merges nodes and frames by hand.
func (a *App) handleCaseTopology(w http.ResponseWriter, r *http.Request) {
	u, c, ok := a.caseLoad(w, r)
	if !ok {
		return
	}
	var req struct {
		Op    string `json:"op"` // add-node | rename-node | merge-nodes | move-node | add-frame | rename-frame | remove-node
		Node  string `json:"node"`
		Into  string `json:"into"`
		Frame string `json:"frame"`
		Name  string `json:"name"`
		Kind  string `json:"kind"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	mu := caseLock(c.ID)
	mu.Lock()
	defer mu.Unlock()
	c, _ = a.store.CaseGet(u.ID, c.ID)
	name := strings.TrimSpace(req.Name)
	nodeIdx := func(id string) int {
		for i, n := range c.Nodes {
			if n.ID == id {
				return i
			}
		}
		return -1
	}
	switch req.Op {
	case "add-node":
		if name == "" {
			writeErr(w, http.StatusBadRequest, "a node needs a name")
			return
		}
		id := "n-" + caseSlug(name)
		for i := 2; nodeIdx(id) >= 0; i++ {
			id = fmt.Sprintf("n-%s-%d", caseSlug(name), i)
		}
		c.Nodes = append(c.Nodes, caseNode{ID: id, Name: name, FrameID: req.Frame, Keys: []string{"host:" + caseNorm(name)}, Manual: true, Why: "added by hand"})
	case "add-frame":
		if name == "" {
			writeErr(w, http.StatusBadRequest, "a frame needs a name")
			return
		}
		kind := req.Kind
		if kind == "" {
			kind = "unknown"
		}
		c.Frames = append(c.Frames, caseFrame{ID: "f-" + caseSlug(name) + "-" + strconv.Itoa(len(c.Frames)+1), Name: name, Kind: kind, Manual: true})
	case "rename-node", "move-node":
		i := nodeIdx(req.Node)
		if i < 0 {
			writeErr(w, http.StatusBadRequest, "no such node")
			return
		}
		if req.Op == "rename-node" {
			if name == "" {
				writeErr(w, http.StatusBadRequest, "a node needs a name")
				return
			}
			c.Nodes[i].Aliases = caseAddKey(c.Nodes[i].Aliases, c.Nodes[i].Name)
			c.Nodes[i].Name = name
		} else {
			c.Nodes[i].FrameID = req.Frame
		}
		c.Nodes[i].Manual = true
	case "rename-frame":
		for i := range c.Frames {
			if c.Frames[i].ID == req.Frame {
				c.Frames[i].Name, c.Frames[i].Manual = name, true
			}
		}
	case "merge-nodes":
		i, j := nodeIdx(req.Node), nodeIdx(req.Into)
		if i < 0 || j < 0 || i == j {
			writeErr(w, http.StatusBadRequest, "merge needs two different nodes")
			return
		}
		for _, k := range c.Nodes[i].Keys {
			c.Nodes[j].Keys = caseAddKey(c.Nodes[j].Keys, k)
		}
		c.Nodes[j].Aliases = caseAddKey(c.Nodes[j].Aliases, c.Nodes[i].Name)
		c.Nodes[j].Manual = true
		for k := range c.Items {
			if c.Items[k].NodeID == c.Nodes[i].ID {
				c.Items[k].NodeID, c.Items[k].Manual = c.Nodes[j].ID, true
			}
		}
		c.Nodes = append(c.Nodes[:i], c.Nodes[i+1:]...)
	case "remove-node":
		i := nodeIdx(req.Node)
		if i < 0 {
			writeErr(w, http.StatusBadRequest, "no such node")
			return
		}
		for k := range c.Items {
			if c.Items[k].NodeID == c.Nodes[i].ID {
				c.Items[k].NodeID, c.Items[k].Manual = "", true
			}
		}
		c.Nodes = append(c.Nodes[:i], c.Nodes[i+1:]...)
	default:
		writeErr(w, http.StatusBadRequest, "unknown op")
		return
	}
	caseRebuild(&c)
	if err := a.store.CaseSave(u.ID, &c); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, c)
}

// ---- export and import: one archive, so a case can move between installations ----

// handleCaseExport writes the case as a .tar.gz: case.json (the record — topology, tags,
// offsets, notes) and items/<id> for every item's file, unredacted: it is the case itself,
// not a report.
func (a *App) handleCaseExport(w http.ResponseWriter, r *http.Request) {
	_, c, ok := a.caseLoad(w, r)
	if !ok {
		return
	}
	name := caseSlug(c.Title)
	if name == "" {
		name = "case"
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+".case.tar.gz"))
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	body, _ := json.MarshalIndent(c, "", " ")
	now := time.Now()
	_ = tw.WriteHeader(&tar.Header{Name: "case.json", Mode: 0o600, Size: int64(len(body)), ModTime: now, Typeflag: tar.TypeReg})
	_, _ = tw.Write(body)
	for _, it := range c.Items {
		data, err := os.ReadFile(caseItemPath(c.ID, it.ID))
		if err != nil {
			continue
		}
		_ = tw.WriteHeader(&tar.Header{Name: "items/" + it.ID, Mode: 0o600, Size: int64(len(data)), ModTime: now, Typeflag: tar.TypeReg})
		_, _ = tw.Write(data)
	}
	_ = tw.Close()
	_ = gz.Close()
}

// handleCaseImport makes a new case from an exported archive (multipart "file"). Items whose
// file is missing from the archive, or does not match its SHA-256, are left out and listed.
func (a *App) handleCaseImport(w http.ResponseWriter, r *http.Request) {
	u, ok := a.caseOwner(w, r)
	if !ok {
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "could not read the upload: "+err.Error())
		return
	}
	fh := r.MultipartForm.File["file"]
	if len(fh) == 0 {
		writeErr(w, http.StatusBadRequest, "choose an exported investigation (.case.tar.gz)")
		return
	}
	f, err := fh[0].Open()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	defer f.Close()
	gz, err := gzip.NewReader(io.LimitReader(f, 4<<30))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "not an exported investigation: "+err.Error())
		return
	}
	tr := tar.NewReader(gz)
	var c caseRecord
	files := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		data, _ := io.ReadAll(io.LimitReader(tr, caseMaxItemBytes))
		switch {
		case h.Name == "case.json":
			if err := json.Unmarshal(data, &c); err != nil {
				writeErr(w, http.StatusBadRequest, "case.json: "+err.Error())
				return
			}
		case strings.HasPrefix(h.Name, "items/"):
			files[strings.TrimPrefix(h.Name, "items/")] = data
		}
	}
	if c.Title == "" {
		writeErr(w, http.StatusBadRequest, "not an exported investigation: no case.json")
		return
	}
	var kept []caseItem
	var dropped []string
	for _, it := range c.Items {
		data, ok := files[it.ID]
		sum := sha256.Sum256(data)
		if !ok || hex.EncodeToString(sum[:]) != it.SHA256 || !regexp.MustCompile(`^i[0-9a-f]{12}$`).MatchString(it.ID) {
			dropped = append(dropped, it.Name)
			continue
		}
		kept = append(kept, it)
	}
	c.Items = kept
	c.Title = strings.TrimSpace(c.Title)
	if len(c.Title) > caseMaxTitle {
		c.Title = c.Title[:caseMaxTitle]
	}
	id, err := a.store.CaseCreate(u.ID, caseRecord{Title: c.Title, Frames: []caseFrame{}, Nodes: []caseNode{}, Items: []caseItem{}})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := os.MkdirAll(filepath.Join(casesDir(), strconv.FormatInt(id, 10)), 0o700); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, it := range c.Items {
		if err := os.WriteFile(caseItemPath(id, it.ID), files[it.ID], 0o600); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	c.ID = id
	caseRebuild(&c)
	if err := a.store.CaseSave(u.ID, &c); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"case": c, "dropped": dropped})
}
