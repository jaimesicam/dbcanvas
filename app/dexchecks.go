package main

// Database Explorer — Checks: a catalogue of read-only questions to ask a server.
//
// A check is a statement with what a person needs beside it: the question it answers, what each
// column means, when a value is worth a look, and the versions it has been run on. The built-in
// ones are in dexchecks/<engine>.yaml; a person's own are YAML files in <data>/checks.
//
// "Verified" is only ever a version somebody ran the statement on (the live tests do, for the
// servers they have). A check that fails on a version outside that list is reported as not
// verified here, never as a finding: catalogues of diagnostic queries rot, and a wrong answer
// reads the same as a right one.
//
// A look is a rule that turns a row into a note beside it: "seconds > 60", or several joined by
// " and ". The value is always shown; the note says why it may matter.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
	"sigs.k8s.io/yaml"
)

// dexCheckTag marks the checks' own statements, so a check can leave them out of what it lists.
const dexCheckTag = "dbcanvas-dex-check"

type dexCheckCol struct {
	Name  string `json:"name"`
	Means string `json:"means"`
}

// dexCheckLook is one rule. When is a list of "column op value" joined by " and "; empty is every
// row. {column} in Note is replaced by the row's value.
type dexCheckLook struct {
	When string `json:"when"`
	Note string `json:"note"`
}

// dexCheckStmt is the statement for one range of versions. The first that fits the server is used.
type dexCheckStmt struct {
	Flavor   string   // "" any; mysql (and Percona Server, PXC), mariadb
	Min, Max string   // from Min up to, not including, Max
	Text     string   // SQL, a Valkey command, or a MongoDB command as JSON
	Verified []string // "MySQL 8.0"
}

type dexCheck struct {
	ID       string
	Engine   string
	Category string
	Title    string
	Answers  string
	Stmts    []dexCheckStmt
	Cols     []dexCheckCol
	Look     []dexCheckLook
	Galera   bool   // only a Galera member has an answer
	Needs    string // why a server that no statement fits has none
	DB       string // the database to run in; "" is the tab's
	Own      bool
	Problem  string // an own check's file that cannot be used
	Refusals []dexCheckRefusal

	// Shape turns a reply that is not a table into one (dexCheckShapes). Path and Fields do it for
	// MongoDB: the array to unwind, and "column=dotted.path".
	Shape  string
	Path   string
	Fields []string
	// Run replaces the statement for a check that takes several (sampling keys, every collection).
	Run func(ctx context.Context, ad dexAdapter, database string) (dexResultSet, error)

	// Why and Fix make a check a schema note as well (dexnotes.go): why the shape matters, and the
	// statement that would change it, built from a row. Nothing here ever runs a Fix.
	Why     string
	Fix     func(r dexCheckRow) string
	FixNote string
	Group   string // the note's heading
}

// dexCheckRefusal is an error that means the question does not apply here, not that something is
// wrong: Says is in the server's message.
type dexCheckRefusal struct {
	Says  string `json:"says"`
	Means string `json:"means"`
}

type dexCheckRow map[string]string

// ---------------------------------------------------------------- the server

// dexCheckServer is what decides which statement fits: the flavour and the version.
type dexCheckServer struct {
	Engine string `json:"engine"`
	Flavor string `json:"flavor"`
	Major  int    `json:"major"`
	Minor  int    `json:"minor"`
	Galera bool   `json:"galera,omitempty"`
	NoPS   bool   `json:"noPerformanceSchema,omitempty"`
	Label  string `json:"label"` // "MySQL 8.0", as Verified names it
	Banner string `json:"banner"`
}

var dexVersionRe = regexp.MustCompile(`(\d+)\.(\d+)`)

func dexCheckServerOf(engine, banner string) dexCheckServer {
	s := dexCheckServer{Engine: engine, Flavor: engine, Banner: banner}
	v := banner
	if strings.Contains(strings.ToLower(banner), "mariadb") {
		s.Flavor = "mariadb"
		v = strings.TrimPrefix(v, "5.5.5-") // what a MariaDB says first to old clients
	}
	name := map[string]string{"mysql": "MySQL", "mariadb": "MariaDB", "postgres": "PostgreSQL", "mongodb": "MongoDB", "valkey": "Valkey", "redis": "Redis"}
	if engine == dexValkey && strings.HasPrefix(strings.ToLower(banner), "redis") {
		s.Flavor = "redis"
	}
	if m := dexVersionRe.FindStringSubmatch(v); m != nil {
		s.Major, _ = strconv.Atoi(m[1])
		s.Minor, _ = strconv.Atoi(m[2])
	}
	s.Label = name[s.Flavor]
	switch {
	case s.Major == 0:
	case engine == dexPostgres:
		s.Label += " " + strconv.Itoa(s.Major)
	default:
		s.Label += fmt.Sprintf(" %d.%d", s.Major, s.Minor)
	}
	return s
}

// dexCheckAsk reads the version, and whether this is a Galera member.
func dexCheckAsk(ctx context.Context, ad dexAdapter, engine string) (dexCheckServer, error) {
	if engine == dexValkey {
		// Valkey still reports redis_version (for old clients) before its own.
		set, err := dexCheckQuery(ctx, ad, dexQueryRequest{Command: "INFO server"})
		if err != nil {
			return dexCheckServer{}, err
		}
		kv := map[string]string{}
		for _, r := range set.Rows {
			kv[dexStr(r[1])] = dexStr(r[2])
		}
		if v := kv["valkey_version"]; v != "" {
			return dexCheckServerOf(engine, "Valkey "+v), nil
		}
		return dexCheckServerOf(engine, "Redis "+kv["redis_version"]), nil
	}
	v, err := ad.Version(ctx)
	if err != nil {
		return dexCheckServer{}, err
	}
	s := dexCheckServerOf(engine, v)
	if engine == dexMySQL {
		if set, err := dexCheckQuery(ctx, ad, dexQueryRequest{SQL: "SHOW GLOBAL VARIABLES WHERE Variable_name IN ('wsrep_on', 'performance_schema')"}); err == nil {
			for _, r := range set.Rows {
				switch strings.ToLower(dexStr(r[0])) {
				case "wsrep_on":
					s.Galera = strings.EqualFold(dexStr(r[1]), "ON")
				case "performance_schema":
					s.NoPS = strings.EqualFold(dexStr(r[1]), "OFF")
				}
			}
		}
	}
	return s, nil
}

// dexCheckQuery is one statement on an adapter, with an error in one place.
func dexCheckQuery(ctx context.Context, ad dexAdapter, req dexQueryRequest) (dexResultSet, error) {
	req.Tag = dexCheckTag
	res, err := ad.Query(ctx, req)
	if err != nil {
		return dexResultSet{}, err
	}
	if res.Error != nil {
		return dexResultSet{}, res.Error
	}
	if len(res.Sets) == 0 {
		return dexResultSet{Kind: dexSetRows, Rows: [][]any{}}, nil
	}
	return res.Sets[len(res.Sets)-1], nil
}

// dexNeedsPS: the performance schema's own counters. Its views of settings, status and the error log
// answer with it off as well.
var dexNeedsPS = regexp.MustCompile(`performance_schema\.(events_|table_io|file_summary|memory_summary|metadata_locks|threads)`)

func dexVersionLess(major, minor int, than string) bool {
	m := strings.SplitN(than, ".", 2)
	a, _ := strconv.Atoi(m[0])
	b := 0
	if len(m) > 1 {
		b, _ = strconv.Atoi(m[1])
	}
	return major < a || major == a && minor < b
}

// stmt is the statement for a server, or why there is none.
func (c *dexCheck) stmt(s dexCheckServer) (dexCheckStmt, string) {
	if c.Problem != "" {
		return dexCheckStmt{}, c.Problem
	}
	if c.Engine != s.Engine {
		return dexCheckStmt{}, "This check is for another kind of database."
	}
	if c.Galera && !s.Galera {
		return dexCheckStmt{}, "This server is not a Galera cluster member."
	}
	for _, st := range c.Stmts {
		if st.Flavor != "" && st.Flavor != s.Flavor {
			continue
		}
		if s.Major > 0 && (st.Min != "" && dexVersionLess(s.Major, s.Minor, st.Min) || st.Max != "" && !dexVersionLess(s.Major, s.Minor, st.Max)) {
			continue
		}
		// An empty table would read as "nothing wrong".
		if s.NoPS && dexNeedsPS.MatchString(st.Text) {
			return dexCheckStmt{}, "The performance schema is off on this server, so it has not counted this. It takes performance_schema=ON in the configuration file, and a restart."
		}
		return st, ""
	}
	if c.Needs != "" {
		return dexCheckStmt{}, c.Needs
	}
	return dexCheckStmt{}, "There is no statement for " + s.Label + " in the catalogue."
}

func dexVerified(st dexCheckStmt, s dexCheckServer) bool {
	for _, v := range st.Verified {
		if v == s.Label {
			return true
		}
	}
	return false
}

// dexCheckText fills the statement's placeholders. {db} is the condition on a database (MySQL) or
// schema (PostgreSQL) name: one of them, or every one that is not the server's own. {status} and
// {variables} are where a MySQL or a MariaDB keeps its global status and variables.
// {not_tools:column} and {not_tools_digest} leave DBCanvas's own reads out (dexobserve.go).
func dexCheckText(text string, s dexCheckServer, scope string) string {
	text = dexObserverText(text, s)
	if s.Engine == dexMongoDB {
		return text
	}
	cond := "NOT IN ('mysql', 'sys', 'information_schema', 'performance_schema')"
	if s.Engine == dexPostgres {
		cond = "!~ '^(pg_|information_schema$)'"
	}
	if scope != "" {
		cond = "= " + dexQuoteLiteral(s.Engine, scope)
	}
	from := "performance_schema"
	if s.Flavor == "mariadb" {
		from = "information_schema"
	}
	return strings.NewReplacer("{db}", cond, "{status}", from+".global_status", "{variables}", from+".global_variables").Replace(text)
}

// ---------------------------------------------------------------- running one

type dexCheckNote struct {
	Row  int    `json:"row"`
	Text string `json:"text"`
	Fix  string `json:"fix,omitempty"`
}

type dexCheckResult struct {
	Server    dexCheckServer `json:"server"`
	Statement string         `json:"statement"`
	Verified  bool           `json:"verified"`
	Result    dexResult      `json:"result"`
	Notes     []dexCheckNote `json:"notes"`
	Reason    string         `json:"reason,omitempty"` // why it has no answer, or how to read a failure
}

// dexRunCheck runs one check. scope narrows a statement that names databases to one.
func dexRunCheck(ctx context.Context, ad dexAdapter, s dexCheckServer, c *dexCheck, database, scope string) dexCheckResult {
	out := dexCheckResult{Server: s, Notes: []dexCheckNote{}}
	out.Result = dexResult{Engine: s.Engine, Limit: dexDefaultLimit}
	st, why := c.stmt(s)
	if why != "" {
		out.Reason = why
		return out
	}
	out.Statement, out.Verified = dexCheckText(st.Text, s, scope), dexVerified(st, s)
	db := database
	if c.DB != "" {
		db = c.DB
	}
	var set dexResultSet
	var err error
	if c.Run != nil {
		set, err = c.Run(ctx, ad, db)
	} else {
		set, out.Result.DurationMs, err = dexCheckExec(ctx, ad, s, c, out.Statement, db)
	}
	if errors.Is(err, errDexCheckSilent) {
		out.Reason = "This server does not report it. If it is a mongos, ask a member of a shard: a router keeps no data of its own."
		return out
	}
	if why := dexCheckWhy(""); errors.As(err, &why) {
		out.Reason = string(why)
		return out
	}
	if err != nil {
		e := dexAsDexError(s.Engine, err)
		out.Result.Error = e
		if !out.Verified && !strings.HasPrefix(e.Code, "DBX_") {
			out.Reason = "Not verified here: this check has not been run on " + s.Label + " before, and the server refused it. That says nothing about the server."
		}
		for _, no := range c.Refusals {
			if strings.Contains(e.Message, no.Says) {
				out.Result.Error, out.Reason = nil, no.Means
			}
		}
		if s.Engine == dexMySQL && e.Code == "1235" {
			out.Reason = "This server does not have it: " + e.Message + "."
		}
		if why := dexPGNoExtension(e); why != "" {
			out.Reason = why
		}
		return out
	}
	dexCheckMask(&set)
	set.Statement = out.Statement
	out.Result.Sets = []dexResultSet{set}
	out.Notes = dexCheckNotes(c, set)
	return out
}

func dexCheckExec(ctx context.Context, ad dexAdapter, s dexCheckServer, c *dexCheck, text, db string) (dexResultSet, float64, error) {
	req := dexQueryRequest{Database: db, Limit: dexDefaultLimit, Tag: dexCheckTag}
	switch s.Engine {
	case dexMongoDB:
		if req.Database == "" {
			req.Database = "admin"
		}
		req.Mongo.Operation, req.Mongo.Filter = "command", json.RawMessage(text)
	case dexValkey:
		req.Command = text
	default:
		// A statement of the catalogue names the databases it reads, so the connection's own will do;
		// PostgreSQL's catalogue is per database, and an own check may rely on the tab's.
		req.SQL = text
		if s.Engine == dexMySQL && !c.Own {
			req.Database = ""
		}
	}
	res, err := ad.Query(ctx, req)
	if err != nil {
		return dexResultSet{}, res.DurationMs, err
	}
	if res.Error != nil {
		return dexResultSet{}, res.DurationMs, res.Error
	}
	set := dexResultSet{Kind: dexSetRows, Rows: [][]any{}}
	if len(res.Sets) > 0 {
		set = res.Sets[len(res.Sets)-1]
	}
	if s.Engine == dexMongoDB {
		set, err = dexCheckMongoSet(set, c.Path, c.Fields)
	} else if f := dexCheckShapes[c.Shape]; f != nil {
		set, err = f(set)
	}
	set.RowCount = len(set.Rows)
	return set, res.DurationMs, err
}

// dexCheckMongoSet reads the part of a command's reply a check is about. Without a path, a cursor's
// first batch is it.
var errDexCheckSilent = errors.New("the reply has none of what this check reads")

func dexCheckMongoSet(set dexResultSet, path string, fields []string) (dexResultSet, error) {
	if len(set.Documents) == 0 {
		return set, nil
	}
	var doc bson.D
	if err := bson.UnmarshalExtJSON(set.Documents[0], false, &doc); err != nil {
		return set, err
	}
	if path == "" {
		if _, ok := dexBSONAt(doc, "cursor.firstBatch").(bson.A); ok {
			path = "cursor.firstBatch"
		}
	}
	docs := []bson.D{doc}
	if path != "" {
		docs = nil
		list, _ := dexBSONAt(doc, path).(bson.A)
		for _, v := range list {
			if d, ok := v.(bson.D); ok {
				docs = append(docs, d)
			}
		}
	}
	if had := len(docs) > 0; len(fields) > 0 {
		for i, d := range docs {
			row := bson.D{}
			for _, f := range fields {
				name, p, _ := strings.Cut(f, "=")
				if v := dexBSONAt(d, p); v != nil {
					row = append(row, bson.E{Key: name, Value: v})
				}
			}
			docs[i] = row
		}
		// A mongos has no storage engine or oplog, and answers without them.
		if docs = slices.DeleteFunc(docs, func(d bson.D) bool { return len(d) == 0 }); had && len(docs) == 0 {
			return set, errDexCheckSilent
		}
	}
	out, derr := dexMongoDocsSet(docs, dexDefaultLimit)
	if derr != nil {
		return out, derr
	}
	return out, nil
}

func dexBSONAt(v any, path string) any {
	for _, k := range strings.Split(path, ".") {
		d, ok := v.(bson.D)
		if !ok {
			return nil
		}
		v = nil
		for _, e := range d {
			if e.Key == k {
				v = e.Value
				break
			}
		}
	}
	return v
}

// ---------------------------------------------------------------- looks

var dexLookRe = regexp.MustCompile(`^\s*(.+?)\s*(>=|<=|!=|=|>|<|~)\s*(.*?)\s*$`)

type dexLookCond struct{ col, op, val string }

func dexLookParse(when string) ([]dexLookCond, error) {
	if strings.TrimSpace(when) == "" {
		return nil, nil
	}
	var out []dexLookCond
	for _, p := range strings.Split(when, " and ") {
		m := dexLookRe.FindStringSubmatch(p)
		if m == nil {
			return nil, fmt.Errorf("%q is not a rule: write a column, one of > < >= <= = != ~ (contains), and a value", strings.TrimSpace(p))
		}
		out = append(out, dexLookCond{strings.ToLower(m[1]), m[2], m[3]})
	}
	return out, nil
}

// holds compares as numbers when both sides are, as text otherwise. A value that is missing never
// holds a comparison by size: no answer is not a small one.
func (c dexLookCond) holds(r dexCheckRow) bool {
	v, ok := r[c.col]
	if !ok {
		return false
	}
	a, e1 := strconv.ParseFloat(strings.TrimSpace(v), 64)
	b, e2 := strconv.ParseFloat(c.val, 64)
	num := e1 == nil && e2 == nil
	switch c.op {
	case "=":
		return num && a == b || !num && strings.EqualFold(v, c.val)
	case "!=":
		return num && a != b || !num && !strings.EqualFold(v, c.val)
	case "~":
		return strings.Contains(strings.ToLower(v), strings.ToLower(c.val))
	case ">":
		return num && a > b
	case ">=":
		return num && a >= b
	case "<":
		return num && a < b
	case "<=":
		return num && a <= b
	}
	return false
}

func dexCheckRowOf(set dexResultSet, i int) dexCheckRow {
	r := dexCheckRow{}
	for j, col := range set.Columns {
		if j < len(set.Rows[i]) {
			r[strings.ToLower(col.Name)] = dexCheckCell(set.Rows[i][j])
		}
	}
	return r
}

// dexCheckCell is dexStr, for bytes that are text (MySQL's JSON and binary-collated names).
func dexCheckCell(v any) string {
	if b, ok := v.(dexBinary); ok {
		return b.Hex
	}
	return dexStr(v)
}

func dexCheckNotes(c *dexCheck, set dexResultSet) []dexCheckNote {
	out := []dexCheckNote{}
	type rule struct {
		conds []dexLookCond
		note  string
	}
	var rules []rule
	for _, l := range c.Look {
		if conds, err := dexLookParse(l.When); err == nil {
			rules = append(rules, rule{conds, l.Note})
		}
	}
	for i := range set.Rows {
		row := dexCheckRowOf(set, i)
	next:
		for _, ru := range rules {
			for _, cd := range ru.conds {
				if !cd.holds(row) {
					continue next
				}
			}
			n := dexCheckNote{Row: i, Text: dexFillRow(ru.note, row)}
			if c.Fix != nil {
				n.Fix = c.Fix(row)
			}
			out = append(out, n)
		}
	}
	return out
}

var dexFillRe = regexp.MustCompile(`\{([a-zA-Z0-9_ ]+)\}`)

func dexFillRow(s string, r dexCheckRow) string {
	return dexFillRe.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := r[strings.ToLower(m[1:len(m)-1])]; ok {
			return v
		}
		return m
	})
}

// ---------------------------------------------------------------- secrets

var (
	dexSecretName = regexp.MustCompile(`(?i)(pass|passwd|password|passphrase|masterauth|requirepass|secret|sst_auth|passwordauth|key-file-pass|key_file_pass)$`)
)

// dexCheckMask masks a result: text in every cell, and the value beside a setting whose name says
// it is a secret.
func dexCheckMask(set *dexResultSet) {
	set.Payload = nil // the raw reply repeats the cells, unmasked
	name := -1
	for i, c := range set.Columns {
		switch strings.ToLower(c.Name) {
		case "name", "variable_name", "setting_name", "key", "field":
			if name < 0 {
				name = i
			}
		}
	}
	for _, r := range set.Rows {
		secret := name >= 0 && name < len(r) && dexSecretName.MatchString(dexStr(r[name]))
		for i, v := range r {
			s, ok := v.(string)
			if !ok || s == "" {
				continue
			}
			if secret && i != name && strings.Contains(strings.ToLower(set.Columns[i].Name), "value") {
				r[i] = "****"
				continue
			}
			r[i] = dexMaskText("", s)
		}
	}
	for i, d := range set.Documents {
		if m := dexMaskText("", string(d)); m != string(d) && json.Valid([]byte(m)) {
			set.Documents[i] = json.RawMessage(m)
		}
	}
}

// ---------------------------------------------------------------- own checks

// dexOwnCheck is a person's own check, as its file in <data>/checks holds it.
type dexOwnCheck struct {
	Title     string         `json:"title"`
	Engine    string         `json:"engine"`
	Answers   string         `json:"answers,omitempty"`
	Category  string         `json:"category,omitempty"`
	Database  string         `json:"database,omitempty"`
	Statement string         `json:"statement"`
	Columns   []dexCheckCol  `json:"columns,omitempty"`
	Look      []dexCheckLook `json:"look,omitempty"`
	Verified  []string       `json:"verified,omitempty"`
}

var dexOwnCheckRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func dexOwnCheckDir() (string, error) {
	dir, err := dataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "checks"), nil
}

func dexParseOwnCheck(b []byte) (dexOwnCheck, error) {
	var o dexOwnCheck
	if err := yaml.UnmarshalStrict(b, &o); err != nil {
		return o, err
	}
	return o, dexOwnCheckProblem(o)
}

func dexOwnCheckProblem(o dexOwnCheck) error {
	switch {
	case strings.TrimSpace(o.Title) == "":
		return fmt.Errorf("a check needs a title")
	case strings.TrimSpace(o.Statement) == "":
		return fmt.Errorf("a check needs a statement")
	case o.Engine != dexMySQL && o.Engine != dexPostgres && o.Engine != dexMongoDB && o.Engine != dexValkey:
		return fmt.Errorf("the engine is one of mysql, postgres, mongodb, valkey")
	case len(o.Statement) > dexMaxStatement:
		return fmt.Errorf("the statement is too long")
	}
	for _, l := range o.Look {
		if _, err := dexLookParse(l.When); err != nil {
			return err
		}
	}
	return dexCheckReads(o.Engine, o.Statement)
}

// dexCheckReads refuses a statement that is not only a read. A check runs on one click, with
// nothing asked first, so it may not change anything.
func dexCheckReads(engine, text string) error {
	switch engine {
	case dexMySQL, dexPostgres:
		stmts := dexSplitFor(engine, text)
		if len(stmts) != 1 {
			return fmt.Errorf("a check is one statement")
		}
		up := strings.ToUpper(stmts[0].Text)
		if !dexReadVerbs[stmts[0].Verb] {
			return fmt.Errorf("a check only reads: %s is not allowed in one", stmts[0].Verb)
		}
		for _, w := range []string{"INTO", "PG_TERMINATE_BACKEND", "PG_CANCEL_BACKEND"} {
			if stmts[0].Verb != "SHOW" && dexHasWord(up, w) {
				return fmt.Errorf("a check only reads: %s is not allowed in one", w)
			}
		}
		if strings.HasPrefix(stmts[0].Verb, "EXPLAIN") || stmts[0].Verb == "DESC" || stmts[0].Verb == "DESCRIBE" {
			if dexHasWord(up, "ANALYZE") {
				return fmt.Errorf("a check only reads: EXPLAIN ANALYZE runs the statement it explains")
			}
		}
	case dexMongoDB:
		var d bson.D
		if err := bson.UnmarshalExtJSON([]byte(text), false, &d); err != nil || len(d) == 0 {
			return fmt.Errorf("the statement is a MongoDB command as a JSON document, such as {\"serverStatus\": 1}")
		}
		if !dexCheckMgReads[d[0].Key] {
			return fmt.Errorf("a check only reads: the command %s is not allowed in one", d[0].Key)
		}
		if strings.Contains(text, `"$out"`) || strings.Contains(text, `"$merge"`) {
			return fmt.Errorf("a check only reads: $out and $merge write")
		}
	case dexValkey:
		args, err := dexSplitCommand(text)
		if err != nil || len(args) == 0 {
			return fmt.Errorf("the statement is one Valkey command")
		}
		subs, ok := dexCheckVkReads[strings.ToUpper(args[0])]
		if ok && subs != "" {
			ok = len(args) > 1 && dexHasWord(subs, strings.ToUpper(args[1]))
		}
		if !ok {
			return fmt.Errorf("a check only reads: %s is not allowed in one", strings.ToUpper(strings.Join(args[:min(2, len(args))], " ")))
		}
	}
	return nil
}

var dexCheckMgReads = map[string]bool{"aggregate": true, "find": true, "count": true, "distinct": true,
	"serverStatus": true, "dbStats": true, "collStats": true, "currentOp": true, "replSetGetStatus": true,
	"replSetGetConfig": true, "listIndexes": true, "listCollections": true, "listDatabases": true, "hostInfo": true,
	"buildInfo": true, "getParameter": true, "getCmdLineOpts": true, "connPoolStats": true, "top": true,
	"balancerStatus": true, "listShards": true, "hello": true, "ping": true}

// dexCheckVkReads are the commands a check may use, with the subcommands of those that have both
// kinds. ACL GETUSER and ACL LIST are not here: they return password hashes.
var dexCheckVkReads = map[string]string{"INFO": "", "DBSIZE": "", "ROLE": "", "SCAN": "", "TYPE": "", "TTL": "",
	"PTTL": "", "GET": "", "HGETALL": "", "HLEN": "", "LLEN": "", "SCARD": "", "ZCARD": "", "XLEN": "", "LRANGE": "",
	"ZRANGE": "", "STRLEN": "", "EXISTS": "", "TIME": "", "LASTSAVE": "", "CONFIG": "GET", "SLOWLOG": "GET LEN",
	"LATENCY": "LATEST HISTORY DOCTOR HISTOGRAM", "MEMORY": "STATS USAGE DOCTOR", "CLIENT": "LIST INFO",
	"CLUSTER": "INFO NODES SHARDS SLOTS", "ACL": "USERS WHOAMI CAT", "OBJECT": "ENCODING FREQ IDLETIME REFCOUNT",
	"PUBSUB": "CHANNELS NUMSUB NUMPAT", "XINFO": "STREAM GROUPS CONSUMERS", "COMMANDLOG": "GET LEN"}

func (o dexOwnCheck) check(stem string) dexCheck {
	return dexCheck{ID: "own:" + stem, Own: true, Engine: o.Engine, Category: o.Category, Title: o.Title,
		Answers: o.Answers, DB: o.Database, Cols: o.Columns, Look: o.Look,
		Stmts: []dexCheckStmt{{Text: strings.TrimSpace(o.Statement), Verified: o.Verified}}}
}

func dexOwnChecks() []dexCheck {
	dir, err := dexOwnCheckDir()
	if err != nil {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.yaml"))
	sort.Strings(files)
	var out []dexCheck
	for _, f := range files {
		stem := strings.TrimSuffix(filepath.Base(f), ".yaml")
		if !dexOwnCheckRe.MatchString(stem) {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		o, err := dexParseOwnCheck(b)
		c := o.check(stem)
		if err != nil {
			c.Problem = "This check's file cannot be used: " + err.Error()
			if c.Title == "" {
				c.Title = stem
			}
		}
		out = append(out, c)
	}
	return out
}

func dexCheckByID(id string) (dexCheck, bool) {
	list := dexCheckCatalog()
	if strings.HasPrefix(id, "own:") {
		list = dexOwnChecks()
	}
	for _, c := range list {
		if c.ID == id {
			return c, true
		}
	}
	return dexCheck{}, false
}

// ---------------------------------------------------------------- HTTP

// dexCheckInfo is a check as the page lists it, with the statement for the server in hand.
type dexCheckInfo struct {
	ID        string         `json:"id"`
	Engine    string         `json:"engine"`
	Category  string         `json:"category"`
	Title     string         `json:"title"`
	Answers   string         `json:"answers"`
	Statement string         `json:"statement"`
	Database  string         `json:"database,omitempty"`
	Scoped    bool           `json:"scoped,omitempty"` // can be narrowed to one database or schema
	Several   bool           `json:"several,omitempty"`
	Columns   []dexCheckCol  `json:"columns"`
	Look      []dexCheckLook `json:"look"`
	Verified  []string       `json:"verified"` // the versions any of its statements was run on
	Here      bool           `json:"here"`     // … and this server's is one of them
	Why       string         `json:"why,omitempty"`
	Own       bool           `json:"own,omitempty"`
}

func (c *dexCheck) info(s *dexCheckServer) dexCheckInfo {
	in := dexCheckInfo{ID: c.ID, Engine: c.Engine, Category: c.Category, Title: c.Title, Answers: c.Answers,
		Database: c.DB, Columns: c.Cols, Look: c.Look, Own: c.Own, Verified: []string{}, Several: c.Run != nil, Why: c.Problem}
	if in.Columns == nil {
		in.Columns = []dexCheckCol{}
	}
	if in.Look == nil {
		in.Look = []dexCheckLook{}
	}
	if in.Category == "" {
		in.Category = "Your own"
	}
	seen := map[string]bool{}
	for _, st := range c.Stmts {
		for _, v := range st.Verified {
			if !seen[v] {
				seen[v] = true
				in.Verified = append(in.Verified, v)
			}
		}
	}
	srv := dexCheckServer{Engine: c.Engine, Flavor: c.Engine}
	st := dexCheckStmt{}
	if len(c.Stmts) > 0 {
		st = c.Stmts[0]
	}
	if s != nil && c.Problem == "" {
		srv = *s
		st, in.Why = c.stmt(srv)
		in.Here = dexVerified(st, srv)
	}
	in.Statement = dexCheckText(st.Text, srv, "")
	in.Scoped = strings.Contains(st.Text, "{db}")
	return in
}

func dexCheckRoutes() []apiRoute {
	return []apiRoute{
		{Method: "GET", Path: "/api/dbexplorer/checks", Group: gExplorer, Handler: m((*App).handleDexChecks),
			Summary: "The catalogue of checks: read-only diagnostic statements with what each answers and how to read it. With ?connectionId= only that server's engine, with the statement for its version."},
		{Method: "POST", Path: "/api/dbexplorer/checks/run", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexCheckRun),
			Summary: "Run one check on a server: {\"connectionId\", \"checkId\", \"database\", \"scope\"}. Returns the result with notes beside the rows worth a look."},
		{Method: "POST", Path: "/api/dbexplorer/checks", Group: gExplorer, Handler: m((*App).handleDexCheckSave),
			Summary: "Save a check of your own as a YAML file in the data folder's checks folder. Its statement may only read."},
		{Method: "DELETE", Path: "/api/dbexplorer/checks/{check}", Group: gExplorer, Handler: m((*App).handleDexCheckDelete),
			Summary: "Delete a check of your own."},
	}
}

func (a *App) handleDexChecks(w http.ResponseWriter, r *http.Request) {
	list := func(s *dexCheckServer, engine string) []dexCheckInfo {
		out := []dexCheckInfo{}
		for _, c := range append(dexCheckCatalog(), dexOwnChecks()...) {
			// An own check whose file does not parse may not say its engine: shown everywhere.
			if engine == "" || c.Engine == engine || c.Engine == "" && c.Problem != "" {
				out = append(out, c.info(s))
			}
		}
		return out
	}
	id := r.URL.Query().Get("connectionId")
	if id == "" {
		if _, ok := a.currentUser(r); !ok {
			writeErr(w, http.StatusUnauthorized, "authentication required")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"checks": list(nil, "")})
		return
	}
	a.dexWithConn(w, r, id, 30, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		s, err := dexCheckAsk(ctx, ad, t.Conn.Engine)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"server": s, "checks": list(&s, t.Conn.Engine)})
	})
}

func (a *App) handleDexCheckRun(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ConnectionID string `json:"connectionId"`
		CheckID      string `json:"checkId"`
		Database     string `json:"database"`
		Scope        string `json:"scope"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	c, ok := dexCheckByID(in.CheckID)
	if !ok {
		writeErr(w, http.StatusNotFound, "there is no such check")
		return
	}
	a.dexWithConn(w, r, in.ConnectionID, 60, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		s, err := dexCheckAsk(ctx, ad, t.Conn.Engine)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
			return
		}
		writeJSON(w, http.StatusOK, dexRunCheck(a.dexCheckOn(ctx, t), ad, s, &c, in.Database, in.Scope))
	})
}

func (a *App) handleDexCheckSave(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var in struct {
		dexOwnCheck
		ID string `json:"id"` // an own check to replace
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	in.Title, in.Statement = strings.TrimSpace(in.Title), strings.TrimSpace(in.Statement)
	if in.Engine == dexMongoDB && !strings.HasPrefix(in.Statement, "{") {
		text, db, err := dexNbCheckText(in.Statement)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "a check takes one database command, and this could not be read as one: "+err.Error())
			return
		}
		in.Statement, in.Database = text, firstNonEmpty(in.Database, db)
	}
	if err := dexOwnCheckProblem(in.dexOwnCheck); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	dir, err := dexOwnCheckDir()
	if err == nil {
		err = os.MkdirAll(dir, 0o700)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not make the checks folder")
		return
	}
	stem := strings.TrimPrefix(in.ID, "own:")
	if stem != "" && !dexOwnCheckRe.MatchString(stem) {
		writeErr(w, http.StatusBadRequest, "invalid check id")
		return
	}
	if stem == "" {
		stem = dexCheckStem(in.Title)
		for n := 2; ; n++ {
			if _, err := os.Stat(filepath.Join(dir, stem+".yaml")); os.IsNotExist(err) {
				break
			}
			stem = fmt.Sprintf("%s-%d", dexCheckStem(in.Title), n)
		}
	}
	b, err := yaml.Marshal(in.dexOwnCheck)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, stem+".yaml"), b, 0o600)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not write the check's file")
		return
	}
	c := in.check(stem)
	writeJSON(w, http.StatusOK, c.info(nil))
}

func dexCheckStem(title string) string {
	s := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(s) > 50 {
		s = strings.TrimRight(s[:50], "-")
	}
	if s == "" {
		s = "check"
	}
	return s
}

func (a *App) handleDexCheckDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	stem := strings.TrimPrefix(r.PathValue("check"), "own:")
	dir, err := dexOwnCheckDir()
	if err != nil || !dexOwnCheckRe.MatchString(stem) {
		writeErr(w, http.StatusBadRequest, "only a check of your own can be deleted")
		return
	}
	if err := os.Remove(filepath.Join(dir, stem+".yaml")); err != nil && !os.IsNotExist(err) {
		writeErr(w, http.StatusInternalServerError, "could not delete the check's file")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
