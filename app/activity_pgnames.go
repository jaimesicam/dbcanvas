package main

// The names of tables in the lock waits of a PostgreSQL server. A connection sees the catalogue of
// its own database alone, so a table of another one is a number to it (activityPGSQL writes it as
// {database/number}). The name is asked for in that database, once.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	pgNameFor = 5 * time.Minute // a number is given to another table only after a very long time
	pgNameMax = 5000
)

var pgRelRe = regexp.MustCompile(`\{([^{}/]+)/(\d+)\}`)

type pgRelName struct {
	name string // "" for an index, which a row wait has no use for
	at   time.Time
}

var pgRelNames = struct {
	sync.Mutex
	m map[string]pgRelName
}{m: map[string]pgRelName{}}

// pgNameRelations puts names in place of the numbers in a snapshot's waits. ask runs a statement
// that returns one JSON value in a database of the same server. server keys what is remembered,
// "" remembers nothing.
func pgNameRelations(s *actSnapshot, server string, ask func(db, q string) ([]byte, error)) {
	want := map[string]map[string]bool{}
	for _, w := range s.Waits {
		for _, m := range pgRelRe.FindAllStringSubmatch(w.Object, -1) {
			if want[m[1]] == nil {
				want[m[1]] = map[string]bool{}
			}
			want[m[1]][m[2]] = true
		}
	}
	if len(want) == 0 {
		return
	}
	names := map[string]pgRelName{}
	key := func(db, oid string) string { return server + " " + db + "/" + oid }
	for db, oids := range want {
		var miss []string
		pgRelNames.Lock()
		for oid := range oids {
			if n, ok := pgRelNames.m[key(db, oid)]; ok && server != "" && time.Since(n.at) < pgNameFor {
				names[db+"/"+oid] = n
			} else {
				miss = append(miss, oid)
			}
		}
		pgRelNames.Unlock()
		if len(miss) == 0 {
			continue
		}
		sort.Strings(miss)
		raw, err := ask(db, "SELECT coalesce(json_object_agg(c.oid, CASE WHEN c.relkind IN ('r', 'p', 'm', 'v', 'f') THEN CASE n.nspname WHEN 'public' THEN '' ELSE n.nspname || '.' END || c.relname ELSE '' END), '{}') FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.oid IN ("+strings.Join(miss, ", ")+")")
		got := map[string]string{}
		if err != nil || json.Unmarshal(raw, &got) != nil {
			continue
		}
		pgRelNames.Lock()
		if len(pgRelNames.m) > pgNameMax {
			clear(pgRelNames.m)
		}
		for oid, name := range got {
			n := pgRelName{name, time.Now()}
			names[db+"/"+oid] = n
			pgRelNames.m[key(db, oid)] = n
		}
		pgRelNames.Unlock()
	}
	for i := range s.Waits {
		s.Waits[i].Object = pgNamed(s.Waits[i].Object, names)
	}
}

// pgNamed writes one wait's object with the names that were found. A row wait lists every relation
// its session writes to, indexes among them, which are left out.
func pgNamed(obj string, names map[string]pgRelName) string {
	if !strings.Contains(obj, "{") {
		return obj
	}
	list, tail := obj, ""
	head := ""
	if rest, ok := strings.CutPrefix(obj, "a row in "); ok {
		head, list = "a row in ", rest
		if i := strings.LastIndex(rest, " (transaction "); i >= 0 {
			list, tail = rest[:i], rest[i:]
		}
	}
	var out, unknown []string
	for _, p := range strings.Split(list, ", ") {
		m := pgRelRe.FindStringSubmatch(p)
		if m == nil {
			out = append(out, p)
			continue
		}
		n, ok := names[m[1]+"/"+m[2]]
		switch {
		case !ok:
			unknown = append(unknown, fmt.Sprintf("table %s of database %s", m[2], m[1]))
		case n.name != "":
			out = append(out, n.name)
		case head == "":
			out = append(out, fmt.Sprintf("an index of database %s", m[1]))
		}
	}
	if len(out) == 0 {
		out = unknown
	}
	if len(out) == 0 {
		return strings.TrimPrefix(strings.TrimPrefix(tail, " ("), "transaction ")
	}
	sort.Strings(out)
	return head + strings.Join(out, ", ") + tail
}
