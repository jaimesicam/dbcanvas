package main

// Database Explorer — Across members: is a MongoDB collection, or a Valkey key, the same.
//
// A collection is hashed by each server first (dbHash). Only when the hashes differ are its
// documents read, in ranges of _id, all at one cluster time: a replica set's members can each answer
// as of a time they have all reached, so writes that go on do not matter.

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

const dexDocChunk = 1000

// dexMongoAt is the last time a member's majority has, and its own last write.
func dexMongoAt(ctx context.Context, m *dexMongoAdapter) (majority, last primitive.Timestamp, err error) {
	var h struct {
		LastWrite struct {
			OpTime struct {
				TS primitive.Timestamp `bson:"ts"`
			} `bson:"opTime"`
			MajorityOpTime struct {
				TS primitive.Timestamp `bson:"ts"`
			} `bson:"majorityOpTime"`
		} `bson:"lastWrite"`
	}
	err = m.client.Database("admin").RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&h)
	return h.LastWrite.MajorityOpTime.TS, h.LastWrite.OpTime.TS, err
}

// dexMongoHash is the server's own hash of one collection, "" when it is not there.
func dexMongoHash(ctx context.Context, m *dexMongoAdapter, db, coll string) (string, error) {
	var out struct {
		Collections map[string]string `bson:"collections"`
	}
	err := m.client.Database(db).RunCommand(ctx, bson.D{{Key: "dbHash", Value: 1}, {Key: "collections", Value: bson.A{coll}}}).Decode(&out)
	return out.Collections[coll], err
}

// dexDocFind is the command that reads one range of _id. min and max follow the index, so they hold
// across values of different types, where $gt keeps to one.
func dexDocFind(coll string, lo, hi any, limit int64, at primitive.Timestamp) bson.D {
	cmd := bson.D{{Key: "find", Value: coll}, {Key: "hint", Value: bson.D{{Key: "_id", Value: 1}}}, {Key: "sort", Value: bson.D{{Key: "_id", Value: 1}}},
		{Key: "batchSize", Value: int32(dexDocChunk + 1)}, {Key: "comment", Value: dexOwnTag}}
	if lo != nil {
		cmd = append(cmd, bson.E{Key: "min", Value: bson.D{{Key: "_id", Value: lo}}})
	}
	if hi != nil {
		cmd = append(cmd, bson.E{Key: "max", Value: bson.D{{Key: "_id", Value: hi}}})
	}
	if limit > 0 {
		cmd = append(cmd, bson.E{Key: "limit", Value: limit})
	}
	if !at.IsZero() {
		cmd = append(cmd, bson.E{Key: "readConcern", Value: bson.D{{Key: "level", Value: "snapshot"}, {Key: "atClusterTime", Value: at}}})
	}
	return cmd
}

func dexDocRead(ctx context.Context, m *dexMongoAdapter, db string, cmd bson.D) ([]bson.Raw, error) {
	cur, err := m.client.Database(db).RunCommandCursor(ctx, cmd)
	if err != nil {
		return nil, dexMongoError(err, ctx)
	}
	defer cur.Close(ctx)
	var out []bson.Raw
	for cur.Next(ctx) {
		out = append(out, slices.Clone(cur.Current))
	}
	if err := cur.Err(); err != nil {
		return nil, dexMongoError(err, ctx)
	}
	return out, nil
}

// dexDocText is one field's value as the shell writes it.
func dexDocText(v bson.RawValue) string {
	s := v.String()
	if t, ok := v.StringValueOK(); ok {
		s = strconv.Quote(t)
	}
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

func dexDocID(d bson.Raw) string { return "_id = " + dexDocText(d.Lookup("_id")) }

// dexDocDiff lines up one range of documents. open is how many more may be opened to their fields.
func dexDocDiff(docs [][]bson.Raw, ok []bool, open int) []dexRow {
	facts := make([][]dexFact, len(docs))
	byID := make([]map[string]bson.Raw, len(docs))
	for i, ds := range docs {
		byID[i] = map[string]bson.Raw{}
		for _, d := range ds {
			id, sum := dexDocID(d), md5.Sum(d)
			byID[i][id] = d
			facts[i] = append(facts[i], dexFact{Name: id, Val: hex.EncodeToString(sum[:])})
		}
	}
	var out []dexRow
	for _, row := range dexLineUp(facts, ok) {
		if !row.Differs {
			continue
		}
		missing := false
		for i, cell := range row.Cells {
			missing = missing || ok[i] && cell == nil
		}
		dexLetters(&row, "has the document")
		if missing || open <= 0 {
			out = append(out, row)
			continue
		}
		open--
		fields := make([][]dexFact, len(docs))
		for i := range docs {
			es, _ := byID[i][row.Name].Elements()
			for _, e := range es {
				fields[i] = append(fields[i], dexFact{Name: row.Name, Sub: e.Key(), Val: dexDocText(e.Value())})
			}
		}
		n := len(out)
		for _, f := range dexLineUp(fields, ok) {
			if f.Differs {
				out = append(out, f)
			}
		}
		if len(out) == n {
			row.Sub = "the same fields, in another order or longer than is shown"
			out = append(out, row)
		}
	}
	return out
}

// dexCompareDocs compares one collection.
func (a *App) dexCompareDocs(ctx context.Context, c dexCluster, ref dexObjectRef, secs int) (dexSumResult, error) {
	t0 := time.Now()
	c.Members = slices.Clone(c.Members)
	out := dexSumResult{Cluster: c, Key: []string{"_id"}, Rows: []dexRow{}}
	ads, ok := make([]*dexMongoAdapter, len(c.Members)), make([]bool, len(c.Members))
	each := func(fn func(i int, m *dexMongoAdapter) error) {
		var wg sync.WaitGroup
		for i := range c.Members {
			if !ok[i] {
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := fn(i, ads[i]); err != nil {
					c.Members[i].Error = dexAsDexError(dexMongoDB, err)
					ok[i] = false
				}
			}()
		}
		wg.Wait()
	}
	taking := func() (n int) {
		for _, x := range ok {
			if x {
				n++
			}
		}
		return n
	}
	writer := make([]bool, len(c.Members))
	for i := range c.Members {
		ok[i] = true
	}
	each(func(i int, _ *dexMongoAdapter) error {
		t, err := a.dexResolve(ctx, c.Members[i].ID)
		if err != nil {
			return err
		}
		ad, err := a.dexOpen(ctx, t)
		if err != nil {
			return err
		}
		m, is := ad.(*dexMongoAdapter)
		if !is {
			ad.Close()
			return fmt.Errorf("this is not a MongoDB server")
		}
		ads[i] = m
		st, err := dexReadState(ctx, m, dexMongoDB)
		writer[i] = st.Writer
		return err
	})
	defer func() {
		for _, m := range ads {
			if m != nil {
				m.Close()
			}
		}
	}()
	read := func() []dexPosition {
		into := make([]dexPosition, len(c.Members))
		each(func(i int, m *dexMongoAdapter) (err error) {
			into[i], err = dexReadPosition(ctx, m, dexMongoDB, "", false)
			return err
		})
		return into
	}
	before := read()
	hashes := make([]*string, len(c.Members))
	each(func(i int, m *dexMongoAdapter) error {
		h, err := dexMongoHash(ctx, m, ref.Database, ref.Name)
		if err == nil && h != "" {
			hashes[i] = &h
		}
		return err
	})
	if taking() < 2 {
		out.Stopped = "Fewer than two members could be read."
		return out, nil
	}
	if !dexCellsDiffer(hashes, ok) {
		for i, h := range hashes {
			if ok[i] && h == nil {
				return out, fmt.Errorf("the collection %s is not on these members", ref.Name)
			}
		}
		out.Ranges, out.Whole = 1, true
		out.Note = "Compared by dbHash, each server's own hash of the whole collection."
		out.Ms = float64(time.Since(t0).Milliseconds())
		return out, nil
	}
	// The hashes differ, which a write in between is enough for. The documents decide, at one time.
	lead, at := -1, primitive.Timestamp{}
	times := make([]primitive.Timestamp, len(c.Members))
	each(func(i int, m *dexMongoAdapter) (err error) { times[i], _, err = dexMongoAt(ctx, m); return err })
	for i := range c.Members {
		if !ok[i] {
			continue
		}
		if at.IsZero() || times[i].Before(at) {
			at = times[i]
		}
		if lead < 0 || writer[i] && !writer[lead] {
			lead = i
		}
	}
	if lead < 0 {
		return out, fmt.Errorf("no member could be read")
	}
	if !at.IsZero() {
		if _, err := dexDocRead(ctx, ads[lead], ref.Database, dexDocFind(ref.Name, nil, nil, 1, at)); err != nil {
			at = primitive.Timestamp{} // before 5.0, or a server that keeps no history
		}
	}
	deadline := time.Now().Add(time.Duration(secs) * time.Second)
	var lo any
	for {
		switch {
		case taking() < 2:
			out.Stopped = "Fewer than two members could be read."
		case !ok[lead]:
			out.Stopped = c.Members[lead].Label + ", which names the ranges, could no longer be read."
		case ctx.Err() != nil:
			out.Stopped = "It was cancelled."
		case time.Now().After(deadline):
			out.Stopped = fmt.Sprintf("The time limit of %d s was reached.", secs)
		case out.Differ >= dexSumRanges:
			out.Stopped = fmt.Sprintf("%d ranges differ, which is enough to look at.", out.Differ)
		}
		if out.Stopped != "" {
			break
		}
		began := time.Now()
		edge, err := dexDocRead(ctx, ads[lead], ref.Database, dexDocFind(ref.Name, lo, nil, dexDocChunk+1, at))
		if err != nil {
			return out, err
		}
		var hi any
		if len(edge) > dexDocChunk {
			hi = edge[dexDocChunk].Lookup("_id")
			edge = edge[:dexDocChunk]
			out.UpTo = dexDocText(edge[dexDocChunk-1].Lookup("_id"))
		}
		docs := make([][]bson.Raw, len(c.Members))
		compare := func(again bool) []dexRow {
			each(func(i int, m *dexMongoAdapter) (err error) {
				if docs[i] = edge; i != lead || again {
					docs[i], err = dexDocRead(ctx, m, ref.Database, dexDocFind(ref.Name, lo, hi, 0, at))
				}
				return err
			})
			return dexDocDiff(docs, ok, dexSumOpenRows)
		}
		rows := compare(false)
		out.Ranges++
		out.Read += int64(len(edge))
		if at.IsZero() {
			for _, wait := range []time.Duration{300 * time.Millisecond, 1500 * time.Millisecond} {
				if len(rows) == 0 || ctx.Err() != nil {
					break
				}
				dexSleep(ctx, wait)
				if rows = compare(true); len(rows) == 0 {
					out.Settled++
				}
			}
		}
		if len(rows) > 0 {
			out.Differ++
			if room := dexSumRowsMax - len(out.Rows); len(rows) > room {
				rows, out.More = rows[:room], true
			}
			out.Rows = append(out.Rows, rows...)
		}
		if hi == nil {
			out.UpTo = ""
			break
		}
		lo = hi
		dexSleep(ctx, time.Since(began)/2)
	}
	if at.IsZero() {
		out.Note = dexSamePosition(before, read()).words()
	} else {
		out.Note = "Every member was read as of the same cluster time, " + time.Unix(int64(at.T), 0).UTC().Format("15:04:05") + " UTC, whatever was written meanwhile."
	}
	if out.Differ == 0 && out.Stopped == "" {
		out.Note += " The hashes of the whole collection differed, which a write between them explains."
	}
	out.Cluster = c
	out.Ms = float64(time.Since(t0).Milliseconds())
	return out, nil
}

// ---------------------------------------------------------------- a Valkey key

const dexKeyMost = 100000 // elements read for the content's hash

// dexKeyKinds are how each type is measured and read whole.
var dexKeyKinds = map[string]struct {
	size, unit string
	read       []string // the command, and what follows the key
}{
	"string": {"STRLEN", "bytes", []string{"GET"}},
	"hash":   {"HLEN", "fields", []string{"HGETALL"}},
	"set":    {"SCARD", "members", []string{"SMEMBERS"}},
	"zset":   {"ZCARD", "members", []string{"ZRANGE", "0", "-1", "WITHSCORES"}},
	"list":   {"LLEN", "elements", []string{"LRANGE", "0", "-1"}},
	"stream": {"XLEN", "entries", []string{"XRANGE", "-", "+"}},
}

// dexKeyFacts is what can be said of a key on one node. moved: another shard holds it.
func dexKeyFacts(ctx context.Context, c *dexRESPConn, key string) (facts []dexFact, moved bool, err error) {
	do := func(args ...string) (dexRESPValue, error) {
		v, err := c.do(ctx, args...)
		if err == nil && v.Kind == dexRESPError {
			moved = moved || strings.HasPrefix(v.Str, "MOVED ") || strings.HasPrefix(v.Str, "ASK ")
			err = dexValkeyError(v.Str, ctx)
		}
		return v, err
	}
	add := func(what, val string) { facts = append(facts, dexFact{Name: key, Sub: what, Val: val}) }
	t, err := do("TYPE", key)
	if err != nil || t.Str == "none" {
		return nil, moved, err
	}
	add("type", t.Str)
	if v, err := do("PEXPIRETIME", key); err == nil && v.Int > 0 {
		add("expires at", time.UnixMilli(v.Int).UTC().Format("2006-01-02 15:04:05.000")+" UTC")
	}
	read := []string{"DUMP", key} // a module's type
	if k, ok := dexKeyKinds[t.Str]; ok {
		v, err := do(k.size, key)
		if err != nil {
			return facts, moved, err
		}
		add(k.unit, strconv.FormatInt(v.Int, 10))
		if t.Str != "string" && v.Int > dexKeyMost || v.Int > 64<<20 {
			add("content", "too large to compare here")
			return facts, moved, nil
		}
		read = append([]string{k.read[0], key}, k.read[1:]...)
	}
	v, err := do(read...)
	if err != nil {
		return facts, moved, err
	}
	add("content", dexKeyHash(t.Str, v))
	return facts, moved, nil
}

func dexRESPFlat(v dexRESPValue) string {
	if len(v.Items) == 0 && len(v.Pairs) == 0 {
		t := v.text()
		return strconv.Itoa(len(t)) + ":" + t
	}
	var b strings.Builder
	for _, x := range v.Items {
		b.WriteString("[" + dexRESPFlat(x) + "]")
	}
	for _, p := range v.Pairs {
		b.WriteString("[" + dexRESPFlat(p.Key) + "=" + dexRESPFlat(p.Value) + "]")
	}
	return b.String()
}

// dexKeyHash hashes a key's elements. A hash and a set have no order of their own, so two members
// can give the same elements in another one.
func dexKeyHash(typ string, v dexRESPValue) string {
	parts := []string{}
	switch {
	case typ == "hash":
		for i := 0; i+1 < len(v.Items); i += 2 {
			parts = append(parts, dexRESPFlat(v.Items[i])+"="+dexRESPFlat(v.Items[i+1]))
		}
		for _, p := range v.Pairs {
			parts = append(parts, dexRESPFlat(p.Key)+"="+dexRESPFlat(p.Value))
		}
	case typ == "set":
		for _, x := range v.Items {
			parts = append(parts, dexRESPFlat(x))
		}
	default:
		parts = append(parts, dexRESPFlat(v))
	}
	sort.Strings(parts)
	sum := md5.Sum([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}

func (a *App) dexCompareKey(ctx context.Context, c dexCluster, db, key string) (dexTable, error) {
	n, _ := strconv.Atoi(db)
	type held struct {
		facts []dexFact
		moved bool
	}
	read := func() dexTable {
		fan := dexFan(ctx, a, c.Members, 20*time.Second, func(ctx context.Context, _ int, _ dexTarget, ad dexAdapter) (held, error) {
			v, ok := ad.(*dexValkeyAdapter)
			if !ok {
				return held{}, fmt.Errorf("this is not a Valkey server")
			}
			conn, derr := v.conn(ctx, n)
			if derr != nil {
				return held{}, derr
			}
			defer conn.Close()
			if c.Sharded {
				// A replica sends every read of its keys to its primary until it is told not to.
				_, _ = conn.do(ctx, "READONLY")
			}
			f, moved, err := dexKeyFacts(ctx, conn, key)
			if moved {
				return held{moved: true}, nil
			}
			return held{facts: f}, err
		})
		t := dexTable{Cluster: c, SpreadMs: dexSpread(fan)}
		t.Cluster.Members = []dexMember{}
		var facts [][]dexFact
		var ok []bool
		for i, f := range fan {
			if f.Val.moved {
				continue // another shard's key
			}
			m := c.Members[i]
			m.Error = f.Err
			t.Cluster.Members = append(t.Cluster.Members, m)
			facts, ok = append(facts, f.Val.facts), append(ok, f.Err == nil)
		}
		t.Rows = dexLineUp(facts, ok)
		return t
	}
	t := read()
	t.Note = "Read once."
	for try := 0; try < 2 && slices.ContainsFunc(t.Rows, func(r dexRow) bool { return r.Differs }); try++ {
		dexSleep(ctx, time.Duration(300+1200*try)*time.Millisecond)
		t = read()
		t.Note = "What differed at first was read again, so that a write on its way to a replica is not called a difference. Valkey has no way to read two nodes at one position."
	}
	for i := range t.Rows {
		if t.Rows[i].Sub == "content" {
			dexLetters(&t.Rows[i], "read")
		}
	}
	if len(t.Rows) == 0 {
		return t, fmt.Errorf("the key %s is on none of the members that could be read", key)
	}
	if c.Sharded {
		t.Note += " Only the nodes of the shard that holds the key are here."
	}
	return t, nil
}

// GET /api/dbexplorer/connections/{cid}/members/key?database=&name=
func (a *App) handleDexMembersKey(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a.dexMembersTable(w, r, 60, func(ctx context.Context, c dexCluster) (dexTable, error) {
		if c.Engine != dexValkey || q.Get("name") == "" {
			return dexTable{}, fmt.Errorf("name a key of a Valkey server")
		}
		return a.dexCompareKey(ctx, c, q.Get("database"), q.Get("name"))
	})
}
