package main

// What DBCanvas itself sends to look at a server, told apart from what a person runs.
//
// The Query Runner and the Database Explorer both watch servers, and both can be open on the same
// one. A statement either of them sends to look must not open a gate, count as load or stand among
// the top statements. A statement a person runs does all of that, whether it was typed in an
// Explorer tab (dbcanvas-dex-<session>) or looped by a card (dbcanvas-qr-<run>-<card>): it takes
// locks and time as an application's would, and a gate that waits for one is a way to put the two
// tools together. So the line is not between DBCanvas and the rest but between looking and running,
// and it is drawn here once, for the gates, the evidence and the checks.

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
)

// dexObserverTags matches the tag of a statement that only looks, in Go, in MySQL's and MariaDB's
// REGEXP, in PostgreSQL's ~ and in MongoDB's $regex. "dbcanvas-dex" alone and "dbcanvas-dex measure"
// are the Explorer's own reads; with an id after it, it is a tab's.
const dexObserverTags = `dbcanvas-(qr-(evidence|poll-)|dex( |$|-watch|-check|-suggest))`

var dexObserverRe = regexp.MustCompile(dexObserverTags)

// dexObserves says that a statement is one of the tools' own reads.
func dexObserves(stmt string) bool { return dexObserverRe.MatchString(stmt) }

// dexOwn tags a read of the Explorer's own.
func dexOwn(stmt string) string { return dexTagged(stmt, dexOwnTag) }

// dexTaggedFirst puts the tag before the statement. The servers keep the first 1,024 bytes of a
// long one, so a tag after it is lost from what another session sees.
func dexTaggedFirst(stmt, tag string) string { return "/* " + tag + " */ " + stmt }

// dexTaggedLook tags a read of the tools' own for an engine. PostgreSQL has it at both ends: its
// activity view cuts the end of a long statement, and from 18 its statistics leave out a comment
// that stands before one.
func dexTaggedLook(engine, stmt, tag string) string {
	if engine == dexPostgres {
		stmt = dexTagged(strings.TrimRight(stmt, "; \t\n"), tag)
	}
	return dexTaggedFirst(stmt, tag)
}

// dexNotObserver is the condition that leaves the tools' reads out, on a column that has the text.
func dexNotObserver(engine, column string) string {
	op := "NOT REGEXP"
	if engine == dexPostgres {
		op = "!~"
	}
	return "COALESCE(" + column + ", '') " + op + " '" + dexObserverTags + "'"
}

// dexNotObserverPG is the same for pg_stat_activity, where the text is a session's last statement
// as well. A tab's transaction stays open after the Explorer has read its state, so what is idle in
// a transaction is always a person's.
var dexNotObserverPG = "(state LIKE 'idle in transaction%' OR " + dexNotObserver(dexPostgres, "query") + ")"

// dexNotObserverDigest leaves the tools' reads out of the statement digests. A digest has no
// comments. MySQL 8.0 keeps one text of each beside it, with its comment unless it was cut; MySQL
// 5.7 and MariaDB keep none, so there it goes by what the tools send: reads of the server's own
// tables, over a connection with no database.
func dexNotObserverDigest(sample bool) string {
	byText := "NOT (COALESCE(SCHEMA_NAME, '') IN ('', 'information_schema', 'performance_schema') AND DIGEST_TEXT REGEXP 'performance_schema|information_schema')"
	if !sample {
		return byText
	}
	return dexNotObserver(dexMySQL, "QUERY_SAMPLE_TEXT") + "\n        AND (LENGTH(COALESCE(QUERY_SAMPLE_TEXT, '')) < 1000 OR " + byText + ")"
}

var dexObserverSlot = regexp.MustCompile(`\{not_tools:([\w.]+)\}`)

// dexObserverText fills a check's {not_tools:column} and {not_tools_digest}, and in MongoDB
// "{not_tools}".
func dexObserverText(text string, s dexCheckServer) string {
	if !strings.Contains(text, "{not_tools") {
		return text
	}
	if s.Engine == dexMongoDB { // the value a field may not have
		return strings.ReplaceAll(text, `"{not_tools}"`, `{"$not": {"$regex": "`+dexObserverTags+`"}}`)
	}
	sample := s.Flavor != "mariadb" && (s.Major == 0 || s.Major >= 8)
	text = strings.ReplaceAll(text, "{not_tools_digest}", dexNotObserverDigest(sample))
	return dexObserverSlot.ReplaceAllStringFunc(text, func(m string) string {
		col := dexObserverSlot.FindStringSubmatch(m)[1]
		if s.Engine == dexPostgres && col == "query" {
			return dexNotObserverPG // pg_stat_activity
		}
		return dexNotObserver(s.Engine, col)
	})
}

// ---------------------------------------------------------------- the counters

// A server counts the Explorer's reads in Questions, Com_select and xact_commit like any other.
// While a run's evidence is collected they are counted here too, by server, so that the evidence
// takes them out of its figures. With no run going nothing is counted and nothing is asked.
var dexObsSent = struct {
	watching atomic.Int32 // the runs that collect evidence now
	sync.Mutex
	where map[any]string // a connection's server, asked once
	n     map[string]*dexObsCount
}{where: map[any]string{}, n: map[string]*dexObsCount{}}

type dexObsCount struct{ all, selects int64 }

func dexObsWatch(on bool) {
	if on {
		dexObsSent.watching.Add(1)
		return
	}
	if dexObsSent.watching.Add(-1) == 0 {
		dexObsSent.Lock()
		dexObsSent.where, dexObsSent.n = map[any]string{}, map[string]*dexObsCount{}
		dexObsSent.Unlock()
	}
}

// dexObsNote counts one statement sent on conn, when it is a read of our own. server asks conn who
// it is, in the words of dexServerOf.
func dexObsNote(ctx context.Context, conn any, stmt string, server func(context.Context) string) {
	if dexObsSent.watching.Load() == 0 || !dexObserves(stmt) {
		return
	}
	var c dexObsCount
	dexObsSent.Lock()
	at, known := dexObsSent.where[conn]
	dexObsSent.Unlock()
	if !known {
		at = server(ctx)
		c.all, c.selects = 1, 1
	}
	c.all++
	if strings.EqualFold(dexFirstWord(dexStripLeadingComments(stmt)), "SELECT") {
		c.selects++
	}
	dexObsSent.Lock()
	defer dexObsSent.Unlock()
	dexObsSent.where[conn] = at
	if at == "" {
		return
	}
	n := dexObsSent.n[at]
	if n == nil {
		n = &dexObsCount{}
		dexObsSent.n[at] = n
	}
	n.all, n.selects = n.all+c.all, n.selects+c.selects
}

// dexObsTake is what was counted on a server since the last call. Two runs on one server share it:
// each takes its own second's part.
func dexObsTake(server string) (all, selects int64) {
	dexObsSent.Lock()
	defer dexObsSent.Unlock()
	if n := dexObsSent.n[server]; n != nil {
		all, selects = n.all, n.selects
		*n = dexObsCount{}
	}
	return all, selects
}
