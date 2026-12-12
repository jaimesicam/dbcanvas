package main

// Index advice, checked against the indexes the collection has now.
//
// An index read off a statement's shape is a suggestion; whether to create it depends on
// what is already there. An index that serves the filter may exist already (built after
// the runs, or not chosen by the planner), one may begin the same way and need only
// extending, and one may hold the field but not first, so that it cannot serve the
// statement. On a running node the collection's indexes are listed (read-only) and the
// advice says which.

import (
	"context"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/bson"
)

type msIndex struct {
	Name string
	Keys []string
	Spec string
}

var msIndexCache = struct {
	sync.Mutex
	m map[string]msIndexEntry
}{m: map[string]msIndexEntry{}}

type msIndexEntry struct {
	at  time.Time
	idx []msIndex
	err error
}

// msIndexes lists a collection's indexes on a node, kept for two minutes.
func (a *App) msIndexes(ctx context.Context, n *mdNode, ns string) ([]msIndex, error) {
	key := n.Key + "|" + ns
	msIndexCache.Lock()
	if e, ok := msIndexCache.m[key]; ok && time.Since(e.at) < 2*time.Minute {
		msIndexCache.Unlock()
		return e.idx, e.err
	}
	msIndexCache.Unlock()
	db, coll, ok := strings.Cut(ns, ".")
	if !ok || coll == "" || strings.HasPrefix(coll, "$") {
		return nil, nil
	}
	var out []msIndex
	cl, done, err := a.msClient(ctx, n)
	if err == nil {
		defer done()
		cur, lerr := cl.Database(db).Collection(coll).Indexes().List(ctx)
		if lerr != nil {
			err = lerr
		} else {
			for cur.Next(ctx) {
				var doc struct {
					Name string `bson:"name"`
					Key  bson.D `bson:"key"`
				}
				if cur.Decode(&doc) != nil {
					continue
				}
				ix := msIndex{Name: doc.Name}
				var parts []string
				for _, e := range doc.Key {
					ix.Keys = append(ix.Keys, e.Key)
					parts = append(parts, e.Key+": "+strings.Trim(strings.TrimSpace(bsonValueString(e.Value)), `"`))
				}
				ix.Spec = "{ " + strings.Join(parts, ", ") + " }"
				out = append(out, ix)
			}
			cur.Close(ctx)
		}
	}
	msIndexCache.Lock()
	msIndexCache.m[key] = msIndexEntry{at: time.Now(), idx: out, err: err}
	msIndexCache.Unlock()
	return out, err
}

func bsonValueString(v any) string {
	switch x := v.(type) {
	case int32, int64, float64, string:
		return strings.TrimSuffix(strings.TrimSuffix(strings.Trim(strings.TrimSpace(fmtAny(x)), " "), ".0"), " ")
	}
	return fmtAny(v)
}

func fmtAny(v any) string {
	b, err := bson.MarshalExtJSON(bson.M{"v": v}, false, false)
	if err != nil {
		return "?"
	}
	s := string(b)
	s = strings.TrimPrefix(s, `{"v":`)
	return strings.TrimSuffix(s, "}")
}

// msAdvisedFields reads the field names back out of an index spec "{ a: 1, b: 1 }".
func msAdvisedFields(spec string) []string {
	spec = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(spec), "{"), "}"))
	var out []string
	for _, p := range strings.Split(spec, ",") {
		if f, _, ok := strings.Cut(strings.TrimSpace(p), ":"); ok && f != "" {
			out = append(out, strings.TrimSpace(f))
		}
	}
	return out
}

// msIndexVerdict sets advised fields against the indexes a collection has.
func msIndexVerdict(advised []string, have []msIndex) string {
	if len(advised) == 0 {
		return ""
	}
	prefixOf := func(a, b []string) bool { // a is a prefix of b
		if len(a) > len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}
	for _, ix := range have {
		if prefixOf(advised, ix.Keys) {
			return "The collection has an index that serves it now: " + ix.Spec + " (" + ix.Name + "). The runs above did not use it: it was built after them, or the planner chose another plan; explain() on the statement says which."
		}
	}
	for _, ix := range have {
		if ix.Name != "_id_" && len(ix.Keys) > 0 && prefixOf(ix.Keys, advised) {
			return "The collection's " + ix.Spec + " (" + ix.Name + ") begins the same way: extending it to the fields above serves this statement and what it serves already, with one index instead of two."
		}
	}
	for _, ix := range have {
		for k, f := range ix.Keys {
			if k > 0 && f == advised[0] {
				return "The collection's " + ix.Spec + " (" + ix.Name + ") holds " + f + " but not first, so it cannot serve this filter: an index serves a filter from its first field on."
			}
		}
	}
	return ""
}

// msIndexNotes adds to statements and findings of a running stack what the collections'
// indexes say about the index advised. Nothing is changed on the nodes.
var msIndexNotesMu sync.Mutex

func (a *App) msIndexNotes(ws *mdWorkspace, nodes []msNode, rd *mdReading) {
	if ws.Source != "stack" {
		return
	}
	// The statements and readings are kept and shared between requests: one writer.
	msIndexNotesMu.Lock()
	defer msIndexNotesMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	byLabel := map[string]*mdNode{}
	byKey := map[string]*mdNode{}
	for i := range ws.Nodes {
		byLabel[ws.Nodes[i].Label] = &ws.Nodes[i]
		byKey[ws.Nodes[i].Key] = &ws.Nodes[i]
	}
	note := func(n *mdNode, ns, spec string) string {
		if n == nil || n.Kind == "mongos" || spec == "" {
			return ""
		}
		idx, err := a.msIndexes(ctx, n, ns)
		if err != nil {
			return ""
		}
		return msIndexVerdict(msAdvisedFields(spec), idx)
	}
	for i := range nodes {
		for k := range nodes[i].Stats.Digest {
			s := &nodes[i].Stats.Digest[k]
			if s.Index != "" {
				s.IndexNote = note(byKey[nodes[i].Key], s.NS, s.Index)
			}
		}
	}
	if rd != nil {
		for i := range rd.Findings {
			f := &rd.Findings[i]
			if f.Statement != nil && f.Statement.Index != "" && f.Statement.IndexNote == "" {
				f.Statement.IndexNote = note(byLabel[f.Node], f.Statement.NS, f.Statement.Index)
			}
		}
	}
}
