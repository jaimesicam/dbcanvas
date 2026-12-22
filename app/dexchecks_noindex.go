package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// The check for collections without the index their queries use.
//
// No one place in MongoDB lists them. The profiler records whole operations but is off unless
// turned on, $queryStats keeps shapes with counters but only where it is enabled, and the log holds
// the slow ones. So each is asked, the richest first, and a shape already found is not listed
// again. What always is there is a count of collection scans ($collStats), which says that one
// reads without an index and not which query.

// dexMGScan is one query shape that read a whole collection.
type dexMGScan struct {
	coll                     string
	eq, sort, rng            []string // fields compared for equality, ordered by, and compared otherwise
	runs, examined, returned int64
	source                   string
}

func (s dexMGScan) key() string {
	return s.coll + "\x00" + strings.Join(s.eq, ",") + "\x00" + strings.Join(s.sort, ",") + "\x00" + strings.Join(s.rng, ",")
}

// index is the index that would serve it: equality, then the order, then ranges.
func (s dexMGScan) index() bson.D {
	out := bson.D{}
	seen := map[string]bool{}
	add := func(f string, dir int) {
		if !seen[f] {
			seen[f] = true
			out = append(out, bson.E{Key: f, Value: dir})
		}
	}
	for _, f := range s.eq {
		add(f, 1)
	}
	for _, f := range s.sort {
		if n, ok := strings.CutPrefix(f, "-"); ok {
			add(n, -1)
		} else {
			add(f, 1)
		}
	}
	for _, f := range s.rng {
		add(f, 1)
	}
	return out
}

// dexMGFilter sorts a filter's fields into equality and the rest. The branches of an $or need an
// index each, so none is suggested for them.
func dexMGFilter(f bson.D, s *dexMGScan) {
	for _, e := range f {
		if e.Key == "$and" {
			if a, ok := e.Value.(bson.A); ok {
				for _, x := range a {
					if d, ok := x.(bson.D); ok {
						dexMGFilter(d, s)
					}
				}
			}
			continue
		}
		if strings.HasPrefix(e.Key, "$") {
			continue
		}
		eq := true
		if d, ok := e.Value.(bson.D); ok && len(d) > 0 && strings.HasPrefix(d[0].Key, "$") {
			for _, op := range d {
				eq = eq && (op.Key == "$eq" || op.Key == "$in")
			}
		}
		if eq {
			s.eq = append(s.eq, e.Key)
		} else {
			s.rng = append(s.rng, e.Key)
		}
	}
	sort.Strings(s.eq)
	sort.Strings(s.rng)
}

func dexMGSort(d bson.D, s *dexMGScan) {
	for _, e := range d {
		n, ok := dexMongoNumber(e.Value)
		if !ok || strings.HasPrefix(e.Key, "$") {
			return // $natural, a text score
		}
		if n < 0 {
			s.sort = append(s.sort, "-"+e.Key)
		} else {
			s.sort = append(s.sort, e.Key)
		}
	}
}

// dexMGShape reads what a command filters and orders by. ok is false when it does neither: such a
// read is of everything, and no index makes it less.
func dexMGShape(cmd bson.D) (s dexMGScan, ok bool) {
	doc := func(k string) bson.D { d, _ := dexShGet(cmd, k).(bson.D); return d }
	if p, isPipe := dexShGet(cmd, "pipeline").(bson.A); isPipe {
		for _, st := range p {
			d, _ := st.(bson.D)
			if len(d) != 1 {
				break
			}
			v, _ := d[0].Value.(bson.D)
			if d[0].Key == "$match" && len(s.sort) == 0 {
				dexMGFilter(v, &s)
			} else if d[0].Key == "$sort" && len(s.sort) == 0 {
				dexMGSort(v, &s)
			} else {
				break
			}
		}
	} else {
		dexMGFilter(append(append(append(bson.D{}, doc("filter")...), doc("q")...), doc("query")...), &s)
		dexMGSort(doc("sort"), &s)
	}
	return s, len(s.eq)+len(s.sort)+len(s.rng) > 0
}

func dexMGOwn(cmd bson.D) bool {
	c, _ := dexShGet(cmd, "comment").(string)
	return dexObserves(c)
}

func dexMGDocs(ctx context.Context, cur *mongo.Cursor, err error, fn func(bson.D)) error {
	if err != nil {
		return err
	}
	defer cur.Close(ctx)
	for cur.Next(ctx) {
		var d bson.D
		if cur.Decode(&d) == nil {
			fn(d)
		}
	}
	return cur.Err()
}

func dexMGInt(v any) int64 { n, _ := dexMongoNumber(v); return n }

func dexMGSub(d bson.D, path ...string) any {
	var v any = d
	for _, k := range path {
		x, _ := v.(bson.D)
		v = dexShGet(x, k)
	}
	return v
}

// dexMGFromStats reads one $queryStats document: docsExamined without keysExamined is a scan.
func dexMGFromStats(d bson.D, database string) (dexMGScan, bool) {
	shape, _ := dexMGSub(d, "key", "queryShape").(bson.D)
	if db, _ := dexMGSub(shape, "cmdNs", "db").(string); db != database {
		return dexMGScan{}, false
	}
	docs, keys := dexMGInt(dexMGSub(d, "metrics", "docsExamined", "sum")), dexMGInt(dexMGSub(d, "metrics", "keysExamined", "sum"))
	s, ok := dexMGShape(shape)
	if !ok || docs == 0 || keys > 0 {
		return s, false
	}
	s.coll, _ = dexMGSub(shape, "cmdNs", "coll").(string)
	s.runs, s.examined = dexMGInt(dexMGSub(d, "metrics", "execCount")), docs
	s.returned = dexMGInt(dexMGSub(d, "metrics", "docsReturned", "sum"))
	s.source = "query statistics"
	return s, s.coll != ""
}

// dexMGFromOp reads one recorded operation: a document of system.profile, or a slow query's "attr"
// in the log, which name the same things alike.
func dexMGFromOp(d bson.D, database, source string) (dexMGScan, bool) {
	plan, _ := dexShGet(d, "planSummary").(string)
	ns, _ := dexShGet(d, "ns").(string)
	coll, ok := strings.CutPrefix(ns, database+".")
	cmd, _ := dexShGet(d, "command").(bson.D)
	if orig, isMore := dexShGet(d, "originatingCommand").(bson.D); isMore {
		cmd = orig
	}
	if !ok || !strings.Contains(plan, "COLLSCAN") || strings.HasPrefix(coll, "system.") || strings.HasPrefix(coll, "$cmd") || dexMGOwn(cmd) {
		return dexMGScan{}, false
	}
	s, ok := dexMGShape(cmd)
	s.coll, s.source, s.runs = coll, source, 1
	s.examined, s.returned = dexMGInt(dexShGet(d, "docsExamined")), dexMGInt(dexShGet(d, "nreturned"))
	return s, ok
}

// dexMGServes says an index already there would serve the shape: it starts with the same fields.
func dexMGServes(have, want bson.D) bool {
	if len(have) < len(want) {
		return false
	}
	names := map[string]bool{}
	for _, e := range have[:len(want)] {
		names[e.Key] = true
	}
	for _, e := range want {
		if !names[e.Key] {
			return false
		}
	}
	return true
}

func dexMongoNoIndex(ctx context.Context, ad dexAdapter, database string) (dexResultSet, error) {
	out := dexTableSet("collection", "finding", "fix", "scans:integer", "examined:integer", "returned:integer", "documents:integer", "indexes", "seen_in")
	m, ok := ad.(*dexMongoAdapter)
	if !ok || database == "" || database == "admin" {
		return out, fmt.Errorf("pick a database first: this check goes over its collections")
	}
	db := m.client.Database(database)
	found := map[string]*dexMGScan{}
	var order []string
	add := func(s dexMGScan) {
		k := s.key()
		if f := found[k]; f == nil {
			found[k] = &s
			order = append(order, k)
		} else if f.source == s.source {
			f.runs, f.examined, f.returned = f.runs+s.runs, f.examined+s.examined, f.returned+s.returned
		}
	}
	// A source that is off, or that the account may not read, is not an error: the next is asked.
	cur, err := db.Collection("system.profile").Find(ctx, bson.D{{Key: "planSummary", Value: bson.D{{Key: "$regex", Value: "COLLSCAN"}}}},
		options.Find().SetSort(bson.D{{Key: "$natural", Value: -1}}).SetLimit(1000).SetComment("dbcanvas-dex"))
	_ = dexMGDocs(ctx, cur, err, func(d bson.D) {
		if s, ok := dexMGFromOp(d, database, "profiler"); ok {
			add(s)
		}
	})
	cur, err = m.client.Database("admin").Aggregate(ctx, bson.A{bson.D{{Key: "$queryStats", Value: bson.D{}}}})
	_ = dexMGDocs(ctx, cur, err, func(d bson.D) {
		if s, ok := dexMGFromStats(d, database); ok {
			add(s)
		}
	})
	var lines struct {
		Log []string `bson:"log"`
	}
	if m.client.Database("admin").RunCommand(ctx, bson.D{{Key: "getLog", Value: "global"}}).Decode(&lines) == nil {
		for _, ln := range lines.Log {
			var l struct {
				Msg  string `bson:"msg"`
				Attr bson.D `bson:"attr"`
			}
			if strings.Contains(ln, "COLLSCAN") && bson.UnmarshalExtJSON([]byte(ln), false, &l) == nil && l.Msg == "Slow query" {
				if s, ok := dexMGFromOp(l.Attr, database, "log"); ok {
					add(s)
				}
			}
		}
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}

	colls, err := db.ListCollectionNames(ctx, bson.D{{Key: "type", Value: "collection"}})
	if err != nil {
		return out, dexMongoError(err, ctx)
	}
	sort.Strings(colls)
	if len(colls) > dexMGMaxCollections {
		colls, out.Truncated = colls[:dexMGMaxCollections], true
	}
	only, _ := ctx.Value(dexNoteOnly{}).(string)
	for _, c := range colls {
		if strings.HasPrefix(c, "system.") || only != "" && c != only {
			continue
		}
		var docs, scans int64
		cur, err := db.Collection(c).Aggregate(ctx, bson.A{bson.D{{Key: "$collStats", Value: bson.D{{Key: "count", Value: bson.D{}}, {Key: "queryExecStats", Value: bson.D{}}}}}})
		_ = dexMGDocs(ctx, cur, err, func(d bson.D) {
			docs += dexMGInt(dexShGet(d, "count"))
			scans += dexMGInt(dexMGSub(d, "queryExecStats", "collectionScans", "total"))
		})
		var names []string
		var have []bson.D
		cur, err = db.Collection(c).Aggregate(ctx, bson.A{bson.D{{Key: "$indexStats", Value: bson.D{}}}})
		_ = dexMGDocs(ctx, cur, err, func(d bson.D) {
			key, _ := dexShGet(d, "key").(bson.D)
			have = append(have, key)
			names = append(names, fmt.Sprintf("%v (used %d times)", dexShGet(d, "name"), dexMGInt(dexMGSub(d, "accesses", "ops"))))
		})
		sort.Strings(names)
		named := false
		for _, k := range order {
			s := found[k]
			if s.coll != c {
				continue
			}
			want := s.index()
			served := false
			for _, h := range have {
				served = served || dexMGServes(h, want)
			}
			named = true
			if served {
				continue // made since
			}
			text := dexDocShell(want)
			finding := fmt.Sprintf("Queries that filter or order %s by %s read all of it. Seen %d times in the %s.", c, strings.Join(dexMGKeys(want), ", "), s.runs, s.source)
			out.Rows = append(out.Rows, []any{c, finding, fmt.Sprintf("db.getCollection(%q).createIndex(%s)", c, text), s.runs, s.examined, s.returned, docs, strings.Join(names, ", "), s.source})
		}
		if !named && scans > 0 {
			out.Rows = append(out.Rows, []any{c, fmt.Sprintf("%s was read whole %d times since the server started. Which queries did it is not recorded.", c, scans),
				"db.setProfilingLevel(1, { slowms: 20 })", scans, nil, nil, docs, strings.Join(names, ", "), "counter"})
		}
	}
	out.RowCount = len(out.Rows)
	return out, nil
}

func dexMGKeys(d bson.D) []string {
	var out []string
	for _, e := range d {
		out = append(out, e.Key)
	}
	return out
}
