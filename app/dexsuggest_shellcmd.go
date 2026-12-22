package main

// Database Explorer — MongoDB shell text, run.
//
// Each statement becomes one database command, the one mongosh would send, so what is typed is
// what runs and nothing depends on a driver helper's own defaults. dexShCommand is that
// translation and touches no server; dexMongoAdapter.shell runs the result.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// What a command's reply is shown as.
const (
	dexShDocs   = "docs"   // a cursor's documents
	dexShCount  = "count"  // a cursor of one {n}, or a reply's n
	dexShValues = "values" // the array in the reply's field Field
	dexShNames  = "names"  // a cursor's name fields
	dexShField  = "field"  // the document in the reply's field Field (findAndModify)
	dexShWrite  = "write"  // a write's counts
	dexShReply  = "reply"  // the whole reply
	dexShUse    = "use"    // no command: later statements run in DB
)

type dexShOp struct {
	DB      string // "" is the current database
	Cmd     bson.D
	Shows   string
	Field   string
	Note    string // said beside a write's counts: the _id it was given
	Writes  bool
	Explain string // the verbosity; "" runs it
	Limit   int    // documents to show; the command asks for one more, to know there is one
}

func (o dexShOp) cursor() bool {
	return o.Shows == dexShDocs || o.Shows == dexShNames || o.Shows == dexShCount && o.Cmd[0].Key == "aggregate"
}

// dexShBad stops a translation: At is the byte the message is about.
func dexShBad(at int, f string, a ...any) *dexShErr {
	return &dexShErr{At: at, Msg: fmt.Sprintf(f, a...)}
}

// dexShCall gives a step's arguments by position and shape.
type dexShCall struct {
	dexShStep
	err *dexShErr
}

func (c *dexShCall) has(i int) bool { return i < len(c.Args) && c.Args[i] != nil }

func (c *dexShCall) bad(f string, a ...any) {
	if c.err == nil {
		c.err = dexShBad(c.At, f, a...)
	}
}

func (c *dexShCall) doc(i int, what string, required bool) bson.D {
	if !c.has(i) {
		if required {
			c.bad("%s needs %s", c.Name, what)
		}
		return bson.D{}
	}
	d, ok := c.Args[i].(bson.D)
	if !ok {
		c.bad("%s in %s is a document: {…}", what, c.Name)
	}
	return d
}

func (c *dexShCall) str(i int, what string) string {
	s, ok := "", false
	if i < len(c.Args) {
		s, ok = c.Args[i].(string)
	}
	if !ok || s == "" {
		c.bad("%s needs %s in quotes", c.Name, what)
	}
	return s
}

func (c *dexShCall) num(i int) int64 {
	if i < len(c.Args) {
		if n, ok := dexMongoNumber(c.Args[i]); ok {
			return n
		}
	}
	c.bad("%s needs a number", c.Name)
	return 0
}

func dexShGet(d bson.D, key string) any {
	for _, e := range d {
		if e.Key == key {
			return e.Value
		}
	}
	return nil
}

func dexShSet(d bson.D, key string, v any) bson.D {
	for i := range d {
		if d[i].Key == key {
			d[i].Value = v
			return d
		}
	}
	return append(d, bson.E{Key: key, Value: v})
}

func dexShTrue(v any) bool {
	b, _ := v.(bool)
	n, isNum := dexMongoNumber(v)
	return b || isNum && n != 0
}

// dexShPipeline is an aggregation's stages: an array, or one stage per argument.
func (c *dexShCall) pipeline() (bson.A, bson.D) {
	if len(c.Args) == 0 {
		return bson.A{}, nil
	}
	if a, ok := c.Args[0].(bson.A); ok {
		for _, s := range a {
			if d, ok := s.(bson.D); !ok || len(d) != 1 {
				c.bad("each stage of a pipeline is a document with one $operator: {$match: {…}}")
				return nil, nil
			}
		}
		return a, c.doc(1, "the options", false)
	}
	out := bson.A{}
	for i := range c.Args {
		out = append(out, c.doc(i, "a stage", true))
	}
	return out, nil
}

// dexShWritesTo is the last stage of a pipeline that writes: $out or $merge.
func dexShWritesTo(p bson.A) string {
	if len(p) > 0 {
		if d, ok := p[len(p)-1].(bson.D); ok && len(d) == 1 && (d[0].Key == "$out" || d[0].Key == "$merge") {
			return d[0].Key
		}
	}
	return ""
}

// dexShMethods are calls whose parentheses are easily forgotten; without them they read as part of
// a collection's name.
var dexShMethods = map[string]bool{"find": true, "findOne": true, "aggregate": true, "countDocuments": true, "distinct": true,
	"getIndexes": true, "stats": true, "drop": true, "getCollectionNames": true, "serverStatus": true, "dropDatabase": true}

// dexShCommand translates one statement. limit is the row ceiling of the submission.
func dexShCommand(st dexShStmt, limit int) (dexShOp, *dexShErr) {
	switch st.Root {
	case "use":
		return dexShOp{DB: st.Word, Shows: dexShUse}, nil
	case "show":
		switch st.Word {
		case "dbs", "databases":
			return dexShOp{DB: "admin", Cmd: bson.D{{Key: "listDatabases", Value: 1}}, Shows: dexShField, Field: "databases"}, nil
		case "collections", "tables":
			return dexShOp{Cmd: bson.D{{Key: "listCollections", Value: 1}, {Key: "nameOnly", Value: true}}, Shows: dexShNames}, nil
		}
		return dexShOp{}, dexShBad(st.Offset, "show takes dbs or collections here")
	case "rs":
		if len(st.Steps) == 1 && st.Steps[0].Called {
			if c := map[string]string{"status": "replSetGetStatus", "conf": "replSetGetConfig", "config": "replSetGetConfig", "hello": "hello"}[st.Steps[0].Name]; c != "" {
				return dexShOp{DB: "admin", Cmd: bson.D{{Key: c, Value: 1}}, Shows: dexShReply}, nil
			}
		}
		return dexShOp{}, dexShBad(st.Offset, "rs.status(), rs.conf() and rs.hello() are the rs calls read here")
	}

	op := dexShOp{}
	steps := st.Steps
	for len(steps) > 0 && steps[0].Called && (steps[0].Name == "getSiblingDB" || steps[0].Name == "getSisterDB") {
		c := dexShCall{dexShStep: steps[0]}
		op.DB = c.str(0, "a database name")
		if c.err != nil {
			return op, c.err
		}
		steps = steps[1:]
	}
	if len(steps) == 0 {
		return op, dexShBad(st.Offset, "say what to do with the database, for example db.orders.find({})")
	}
	// A name with dots (system.profile) arrives as one step a part.
	coll := ""
	if steps[0].Called && steps[0].Name == "getCollection" {
		c := dexShCall{dexShStep: steps[0]}
		coll = c.str(0, "a collection name")
		if c.err != nil {
			return op, c.err
		}
		steps = steps[1:]
	} else {
		var parts []string
		for len(steps) > 0 && !steps[0].Called {
			parts = append(parts, steps[0].Name)
			steps = steps[1:]
		}
		coll = strings.Join(parts, ".")
	}
	if last := st.Steps[len(st.Steps)-1]; len(steps) == 0 && !last.Called && dexShMethods[last.Name] {
		return op, dexShBad(last.At, "%s needs parentheses: .%s()", last.Name, last.Name)
	}
	if len(steps) == 0 {
		return op, dexShBad(st.Offset, "say what to do with %s, for example db.%s.find({})", coll, coll)
	}
	// db.c.explain("executionStats").find(…) is the same as putting it at the end.
	if steps[0].Name == "explain" && steps[0].Called && coll != "" {
		c := dexShCall{dexShStep: steps[0]}
		op.Explain = c.verbosity()
		steps = steps[1:]
		if c.err != nil {
			return op, c.err
		}
		if len(steps) == 0 {
			return op, dexShBad(c.At, "say what to explain: db.%s.explain().find({})", coll)
		}
	}
	for _, s := range steps {
		if !s.Called {
			return op, dexShBad(s.At, "%s needs parentheses: .%s()", s.Name, s.Name)
		}
	}
	c := &dexShCall{dexShStep: steps[0]}
	rest := steps[1:]
	if coll == "" {
		dexShDatabase(&op, c, limit)
	} else {
		dexShCollection(&op, c, coll, limit)
	}
	if c.err != nil {
		return op, c.err
	}
	if err := dexShChain(&op, rest, coll, limit); err != nil {
		return op, err
	}
	return op, nil
}

func (c *dexShCall) verbosity() string {
	if !c.has(0) {
		return "queryPlanner"
	}
	v, _ := c.Args[0].(string)
	if v != "queryPlanner" && v != "executionStats" && v != "allPlansExecution" {
		c.bad(`explain takes "queryPlanner", "executionStats" or "allPlansExecution"`)
	}
	return v
}

// dexShCap lowers a find's or an aggregate's limit to one more than the ceiling.
func dexShCap(want int64, limit int) (int64, int) {
	if want < 0 {
		want = -want
	}
	if want == 0 || want > int64(limit) {
		return int64(limit) + 1, limit
	}
	return want, int(want)
}

func dexShCollection(op *dexShOp, c *dexShCall, coll string, limit int) {
	one := func(key string, v any) bson.D { return bson.D{{Key: key, Value: v}} }
	switch c.Name {
	case "find", "findOne":
		cmd := one("find", coll)
		cmd = append(cmd, bson.E{Key: "filter", Value: c.doc(0, "the filter", false)})
		if p := c.doc(1, "the projection", false); len(p) > 0 {
			cmd = append(cmd, bson.E{Key: "projection", Value: p})
		}
		cmd = append(cmd, c.doc(2, "the options", false)...)
		op.Shows = dexShDocs
		n, _ := dexMongoNumber(dexShGet(cmd, "limit"))
		if c.Name == "findOne" {
			n = 1
		}
		n, op.Limit = dexShCap(n, limit)
		op.Cmd = dexShSet(cmd, "limit", n)
	case "aggregate":
		dexShAggregate(op, c, coll, limit)
	case "countDocuments", "count":
		p := bson.A{one("$match", c.doc(0, "the filter", false))}
		opt := c.doc(1, "the options", false)
		cmd := one("aggregate", coll)
		for _, e := range opt {
			switch e.Key {
			case "skip", "limit":
				p = append(p, one("$"+e.Key, e.Value))
			default:
				cmd = append(cmd, e)
			}
		}
		p = append(p, one("$group", bson.D{{Key: "_id", Value: 1}, {Key: "n", Value: one("$sum", 1)}}))
		op.Cmd, op.Shows, op.Limit = append(cmd, bson.E{Key: "pipeline", Value: p}, bson.E{Key: "cursor", Value: bson.D{}}), dexShCount, 1
	case "estimatedDocumentCount":
		op.Cmd, op.Shows = one("count", coll), dexShCount
	case "distinct":
		op.Cmd = append(one("distinct", coll), bson.E{Key: "key", Value: c.str(0, "a field name")}, bson.E{Key: "query", Value: c.doc(1, "the filter", false)})
		op.Cmd = append(op.Cmd, c.doc(2, "the options", false)...)
		op.Shows, op.Field, op.Limit = dexShValues, "values", limit
	case "insertOne", "insertMany", "insert":
		var docs bson.A
		if a, ok := c.arg(0).(bson.A); ok && c.Name != "insertOne" {
			docs = a
		} else if c.Name == "insertMany" {
			c.bad("insertMany needs an array of documents: [{…}, {…}]")
		} else {
			docs = bson.A{c.doc(0, "a document", true)}
		}
		// mongosh gives a document its _id before sending it, which is how it can say which.
		for i, v := range docs {
			d, ok := v.(bson.D)
			if !ok {
				c.bad("%s takes documents: {…}", c.Name)
				return
			}
			id := dexShGet(d, "_id")
			if id == nil {
				id = primitive.NewObjectID()
				d = append(bson.D{{Key: "_id", Value: id}}, d...)
				docs[i] = d
			}
			if len(docs) == 1 {
				op.Note = "_id " + dexMongoExt(id)
			}
		}
		if len(docs) == 0 && c.err == nil {
			c.bad("%s needs a document", c.Name)
		}
		op.write(append(one("insert", coll), bson.E{Key: "documents", Value: docs}), c.doc(1, "the options", false))
	case "updateOne", "updateMany", "replaceOne", "update":
		var u any = c.arg(1)
		opt := c.doc(2, "the options", false)
		replace := c.Name == "replaceOne"
		switch x := u.(type) {
		case bson.D:
			ops := len(x) > 0 && strings.HasPrefix(x[0].Key, "$")
			if replace && ops {
				c.bad("replaceOne takes a whole document, not operators like %s: use updateOne", x[0].Key)
			} else if !replace && !ops && c.Name != "update" {
				c.bad("%s needs an operator such as {$set: {…}}: to replace the document use replaceOne", c.Name)
			}
		case bson.A:
			if replace {
				c.bad("replaceOne takes a document: {…}")
			}
		default:
			c.bad("%s needs a filter and the change: (filter, {$set: {…}})", c.Name)
		}
		upd := bson.D{{Key: "q", Value: c.doc(0, "the filter", true)}, {Key: "u", Value: u}}
		if c.Name == "updateMany" {
			upd = append(upd, bson.E{Key: "multi", Value: true})
		}
		upd, opt = dexShMove(upd, opt, "upsert", "multi", "arrayFilters", "collation", "hint")
		op.write(append(one("update", coll), bson.E{Key: "updates", Value: bson.A{upd}}), opt)
	case "deleteOne", "deleteMany", "remove":
		lim := 0
		if c.Name == "deleteOne" {
			lim = 1
		}
		var opt bson.D
		if j, ok := c.arg(1).(bool); ok && c.Name == "remove" {
			if j {
				lim = 1
			}
		} else {
			opt = c.doc(1, "the options", false)
			if dexShTrue(dexShGet(opt, "justOne")) {
				lim = 1
			}
			_, opt = dexShMove(nil, opt, "justOne")
		}
		// No filter at all would empty the collection: mongosh asks for {} to say so, and so does this.
		del := bson.D{{Key: "q", Value: c.doc(0, "a filter ({} is every document)", true)}, {Key: "limit", Value: int32(lim)}}
		del, opt = dexShMove(del, opt, "collation", "hint")
		op.write(append(one("delete", coll), bson.E{Key: "deletes", Value: bson.A{del}}), opt)
	case "findOneAndUpdate", "findOneAndReplace", "findOneAndDelete", "findAndModify":
		cmd := one("findAndModify", coll)
		if c.Name == "findAndModify" {
			cmd = append(cmd, c.doc(0, "a document", true)...)
		} else {
			cmd = append(cmd, bson.E{Key: "query", Value: c.doc(0, "the filter", true)})
			oi := 1
			if c.Name == "findOneAndDelete" {
				cmd = append(cmd, bson.E{Key: "remove", Value: true})
			} else {
				if !c.has(1) {
					c.bad("%s needs a filter and the change", c.Name)
				}
				cmd, oi = append(cmd, bson.E{Key: "update", Value: c.arg(1)}), 2
			}
			for _, e := range c.doc(oi, "the options", false) {
				switch e.Key {
				case "returnDocument":
					cmd = append(cmd, bson.E{Key: "new", Value: e.Value == "after"})
				case "returnNewDocument":
					cmd = append(cmd, bson.E{Key: "new", Value: e.Value})
				case "projection":
					cmd = append(cmd, bson.E{Key: "fields", Value: e.Value})
				default:
					cmd = append(cmd, e)
				}
			}
		}
		op.Cmd, op.Shows, op.Field, op.Writes = cmd, dexShField, "value", true
	case "getIndexes":
		op.Cmd, op.Shows, op.Limit = one("listIndexes", coll), dexShDocs, limit
	case "createIndex":
		op.other(append(one("createIndexes", coll), bson.E{Key: "indexes", Value: bson.A{c.index(0, c.doc(1, "the options", false))}}))
	case "createIndexes":
		list, ok := c.arg(0).(bson.A)
		if !ok {
			c.bad("createIndexes needs an array of keys: [{a: 1}, {b: -1}]")
			return
		}
		out := bson.A{}
		for _, k := range list {
			ic := &dexShCall{dexShStep: dexShStep{Name: c.Name, At: c.At, Args: []any{k}}}
			out = append(out, ic.index(0, append(bson.D{}, c.doc(1, "the options", false)...)))
			if ic.err != nil {
				c.err = ic.err
			}
		}
		op.other(append(one("createIndexes", coll), bson.E{Key: "indexes", Value: out}))
	case "dropIndex", "dropIndexes":
		var ix any = "*"
		if c.has(0) {
			ix = c.Args[0]
		} else if c.Name == "dropIndex" {
			c.bad("dropIndex needs the index's name or its key")
		}
		op.other(append(one("dropIndexes", coll), bson.E{Key: "index", Value: ix}))
	case "hideIndex", "unhideIndex":
		ix := bson.D{{Key: "name", Value: c.arg(0)}}
		if _, ok := c.arg(0).(bson.D); ok {
			ix[0].Key = "keyPattern"
		} else {
			c.str(0, "the index's name")
		}
		op.other(append(one("collMod", coll), bson.E{Key: "index", Value: append(ix, bson.E{Key: "hidden", Value: c.Name == "hideIndex"})}))
	case "drop":
		op.other(one("drop", coll))
	case "stats", "dataSize", "storageSize", "totalIndexSize":
		op.Cmd, op.Shows = one("collStats", coll), dexShReply
	case "validate":
		op.Cmd, op.Shows = append(one("validate", coll), c.doc(0, "the options", false)...), dexShReply
	default:
		c.bad("%s is not read here. On a collection: find, findOne, aggregate, countDocuments, distinct, insertOne, insertMany, updateOne, updateMany, replaceOne, deleteOne, deleteMany, findOneAndUpdate, getIndexes, createIndex, dropIndex, stats, drop. Anything else: db.runCommand({…})", c.Name)
	}
}

func (c *dexShCall) arg(i int) any {
	if i < len(c.Args) {
		return c.Args[i]
	}
	return nil
}

// index is one createIndexes entry, named the way the shell names it when no name is given.
func (c *dexShCall) index(i int, opt bson.D) bson.D {
	key := c.doc(i, "the index's keys", true)
	if len(key) == 0 {
		c.bad("%s needs the index's keys: {field: 1}", c.Name)
	}
	if dexShGet(opt, "name") == nil {
		var parts []string
		for _, e := range key {
			parts = append(parts, fmt.Sprintf("%s_%v", e.Key, e.Value))
		}
		opt = append(opt, bson.E{Key: "name", Value: strings.Join(parts, "_")})
	}
	return append(bson.D{{Key: "key", Value: key}}, opt...)
}

func (o *dexShOp) write(cmd, opt bson.D) {
	o.Cmd, o.Shows, o.Writes = append(cmd, opt...), dexShWrite, true
}

func (o *dexShOp) other(cmd bson.D) { o.Cmd, o.Shows, o.Writes = cmd, dexShReply, true }

// dexShMove takes the named options out of opt and puts them in to.
func dexShMove(to, opt bson.D, names ...string) (bson.D, bson.D) {
	rest := bson.D{}
	for _, e := range opt {
		moved := false
		for _, n := range names {
			if e.Key == n {
				to, moved = dexShSet(to, e.Key, e.Value), true
			}
		}
		if !moved {
			rest = append(rest, e)
		}
	}
	return to, rest
}

func dexShAggregate(op *dexShOp, c *dexShCall, target any, limit int) {
	p, opt := c.pipeline()
	op.Shows, op.Limit = dexShDocs, limit
	op.Writes = dexShWritesTo(p) != ""
	if !op.Writes && c.err == nil {
		// The ceiling is a $limit stage on the end, so a pipeline that limits itself is untouched
		// and one that does not cannot return a million groups.
		p = append(p[:len(p):len(p)], bson.D{{Key: "$limit", Value: int64(limit) + 1}})
	}
	op.Cmd = bson.D{{Key: "aggregate", Value: target}, {Key: "pipeline", Value: p}, {Key: "cursor", Value: bson.D{}}}
	for _, e := range opt {
		if e.Key == "explain" {
			if dexShTrue(e.Value) {
				op.Explain = "queryPlanner"
			}
			continue
		}
		if e.Key != "batchSize" {
			op.Cmd = dexShSet(op.Cmd, e.Key, e.Value)
		}
	}
	if dexShGet(op.Cmd, "allowDiskUse") == nil {
		op.Cmd = append(op.Cmd, bson.E{Key: "allowDiskUse", Value: true})
	}
}

func dexShDatabase(op *dexShOp, c *dexShCall, limit int) {
	reply := func(db string, cmd bson.D) { op.Cmd, op.Shows = cmd, dexShReply; dexShOnDB(op, db) }
	switch c.Name {
	case "runCommand", "adminCommand":
		cmd := bson.D{}
		if s, ok := c.arg(0).(string); ok {
			cmd = bson.D{{Key: s, Value: 1}}
		} else {
			cmd = c.doc(0, "a command", true)
		}
		if len(cmd) == 0 {
			c.bad("%s needs a command: {ping: 1}", c.Name)
			return
		}
		reply("", cmd)
		if c.Name == "adminCommand" {
			op.DB = "admin"
		}
		op.Writes = !dexShReads[strings.ToLower(cmd[0].Key)]
		if p, ok := dexShGet(cmd, "pipeline").(bson.A); ok && dexShWritesTo(p) != "" {
			op.Writes = true
		}
	case "aggregate":
		dexShAggregate(op, c, 1, limit)
	case "getCollectionNames":
		op.Cmd, op.Shows, op.Limit = bson.D{{Key: "listCollections", Value: 1}, {Key: "nameOnly", Value: true}}, dexShNames, limit
	case "getCollectionInfos":
		op.Cmd, op.Shows, op.Limit = bson.D{{Key: "listCollections", Value: 1}, {Key: "filter", Value: c.doc(0, "the filter", false)}}, dexShDocs, limit
	case "createCollection":
		op.other(append(bson.D{{Key: "create", Value: c.str(0, "a collection name")}}, c.doc(1, "the options", false)...))
	case "createView":
		p := c.arg(2)
		if p == nil {
			p = bson.A{}
		}
		op.other(bson.D{{Key: "create", Value: c.str(0, "a view name")}, {Key: "viewOn", Value: c.str(1, "the collection it reads")}, {Key: "pipeline", Value: p}})
	case "dropDatabase":
		op.other(bson.D{{Key: "dropDatabase", Value: 1}})
	case "stats":
		reply("", bson.D{{Key: "dbStats", Value: 1}})
	case "serverStatus":
		reply("", append(bson.D{{Key: "serverStatus", Value: 1}}, c.doc(0, "the sections", false)...))
	case "hello", "isMaster":
		reply("", bson.D{{Key: "hello", Value: 1}})
	case "version", "serverBuildInfo":
		reply("admin", bson.D{{Key: "buildInfo", Value: 1}})
	case "hostInfo":
		reply("admin", bson.D{{Key: "hostInfo", Value: 1}})
	case "currentOp":
		reply("admin", append(bson.D{{Key: "currentOp", Value: 1}}, c.doc(0, "the filter", false)...))
	case "killOp":
		op.other(bson.D{{Key: "killOp", Value: 1}, {Key: "op", Value: c.arg(0)}})
		op.DB = "admin"
	case "getProfilingStatus":
		reply("", bson.D{{Key: "profile", Value: -1}})
	case "setProfilingLevel":
		cmd := bson.D{{Key: "profile", Value: c.num(0)}}
		if d, ok := c.arg(1).(bson.D); ok {
			cmd = append(cmd, d...)
		} else if c.has(1) {
			cmd = append(cmd, bson.E{Key: "slowms", Value: c.num(1)})
		}
		op.other(cmd)
	default:
		c.bad("db.%s() is not read here. On the database: runCommand, adminCommand, getCollectionNames, createCollection, aggregate, stats, serverStatus, hello, currentOp, dropDatabase. A collection comes first otherwise: db.orders.%s(…)", c.Name, c.Name)
	}
}

func dexShOnDB(op *dexShOp, db string) {
	if db != "" {
		op.DB = db
	}
}

// dexShReads are the commands that change nothing, in lower case: what a read-only connection may
// run with runCommand. A command not listed counts as a write.
var dexShReads = map[string]bool{"find": true, "aggregate": true, "count": true, "distinct": true, "explain": true, "getmore": true,
	"ping": true, "hello": true, "ismaster": true, "buildinfo": true, "serverstatus": true, "dbstats": true, "collstats": true,
	"datasize": true, "listdatabases": true, "listcollections": true, "listindexes": true, "listcommands": true, "listshards": true,
	"replsetgetstatus": true, "replsetgetconfig": true, "currentop": true, "getparameter": true, "getcmdlineopts": true, "getlog": true,
	"hostinfo": true, "connectionstatus": true, "features": true, "top": true, "validate": true, "whatsmyuri": true,
	"connpoolstats": true, "lockinfo": true, "getdefaultrwconcern": true, "balancerstatus": true, "getshardmap": true, "analyzeshardkey": true}

// dexShChain applies what follows a find or an aggregate: .sort(…).limit(…).explain().
func dexShChain(op *dexShOp, steps []dexShStep, coll string, limit int) *dexShErr {
	head := ""
	if len(op.Cmd) > 0 {
		head = op.Cmd[0].Key
	}
	for _, s := range steps {
		c := &dexShCall{dexShStep: s}
		isFind := head == "find" && op.Shows == dexShDocs
		switch s.Name {
		case "toArray", "pretty", "hasNext", "next", "batchSize", "maxAwaitTimeMS", "readPref", "readConcern", "noCursorTimeout":
			if s.Name == "next" {
				op.Limit = 1
			}
			continue // how a client reads the cursor, not what the server is asked
		case "explain":
			op.Explain = c.verbosity()
			if c.err != nil {
				return c.err
			}
			continue
		case "forEach", "map":
			return dexShBad(s.At, dexShOnly)
		case "maxTimeMS", "comment", "hint", "collation":
			if head != "find" && head != "aggregate" {
				return dexShBad(s.At, "%s follows find or aggregate", s.Name)
			}
			if !c.has(0) {
				return dexShBad(s.At, "%s needs a value", s.Name)
			}
			op.Cmd = dexShSet(op.Cmd, s.Name, c.Args[0])
			continue
		}
		if !isFind {
			return dexShBad(s.At, "%s does not follow this call", s.Name)
		}
		switch s.Name {
		case "sort":
			op.Cmd = dexShSet(op.Cmd, "sort", c.doc(0, "the sort", true))
		case "projection", "project":
			op.Cmd = dexShSet(op.Cmd, "projection", c.doc(0, "the projection", true))
		case "min", "max":
			op.Cmd = dexShSet(op.Cmd, s.Name, c.doc(0, "the bound", true))
		case "skip":
			op.Cmd = dexShSet(op.Cmd, "skip", c.num(0))
		case "limit":
			n := int64(0)
			n, op.Limit = dexShCap(c.num(0), limit)
			op.Cmd = dexShSet(op.Cmd, "limit", n)
		case "allowDiskUse":
			op.Cmd = dexShSet(op.Cmd, "allowDiskUse", true)
		case "returnKey", "showRecordId":
			op.Cmd = dexShSet(op.Cmd, s.Name, true)
		case "count", "size", "itcount":
			f, _ := dexShGet(op.Cmd, "filter").(bson.D)
			cc := &dexShCall{dexShStep: dexShStep{Name: "countDocuments", At: s.At, Args: []any{f}}}
			dexShCollection(op, cc, coll, limit)
			head = "aggregate"
		default:
			return dexShBad(s.At, "%s is not read here after find: sort, limit, skip, projection, hint, collation, maxTimeMS, count and explain are", s.Name)
		}
		if c.err != nil {
			return c.err
		}
	}
	return nil
}

// dexShExplainable are the commands the server has a plan for.
var dexShExplainable = map[string]bool{"find": true, "aggregate": true, "count": true, "distinct": true, "update": true, "delete": true, "findAndModify": true}

// ---------------------------------------------------------------- running it

// shell runs every statement of req.Command in order and stops at the first that fails.
func (m *dexMongoAdapter) shell(ctx context.Context, req dexQueryRequest, limit int) ([]dexResultSet, *dexError) {
	stmts, err := dexShParse(req.Command)
	if err != nil {
		return nil, dexShError(req.Command, err.(*dexShErr))
	}
	if len(stmts) == 0 {
		return nil, &dexError{Engine: dexMongoDB, Message: "nothing to run", Display: "nothing to run"}
	}
	// All of it is read before any of it runs: a typing mistake on the last line does not leave
	// the first half done.
	ops := make([]dexShOp, len(stmts))
	for i, st := range stmts {
		op, serr := dexShCommand(st, limit)
		if serr == nil && req.Explain && (op.Explain == "" || req.Verbosity != "") {
			op.Explain = cmp.Or(req.Verbosity, "queryPlanner")
		}
		if serr == nil && op.Explain != "" && (len(op.Cmd) == 0 || !dexShExplainable[op.Cmd[0].Key]) {
			serr = dexShBad(st.Offset, "this has no plan to explain")
		}
		if serr == nil && op.Explain != "" && m.inTx {
			serr = dexShBad(st.Offset, "MongoDB takes no explain inside a transaction: commit it or roll it back first")
		}
		if serr == nil && op.Writes && !m.caps.EditableRows {
			serr = dexShBad(st.Offset, "this connection is read-only")
		}
		if serr != nil {
			return nil, dexShError(req.Command, serr)
		}
		ops[i] = op
	}
	db := strings.TrimSpace(req.Database)
	var sets []dexResultSet
	for i, op := range ops {
		st := stmts[i]
		if op.Shows == dexShUse {
			db = op.DB
			sets = append(sets, dexResultSet{Kind: dexSetAffected, Statement: st.Text, Message: "The statements after this one run in " + db + ". The tab stays in the database picked above."})
			continue
		}
		in := op.DB
		if in == "" {
			in = db
		}
		if in == "" {
			return sets, dexShError(req.Command, dexShBad(st.Offset, "a database is required: pick one above, or start with use <name>"))
		}
		set, derr := m.shellRun(ctx, in, op)
		if derr != nil {
			derr.Position = dexTextPos(req.Command, st.Offset)
			return sets, derr
		}
		set.Statement = st.Text
		sets = append(sets, set)
	}
	return sets, nil
}

func dexShError(src string, e *dexShErr) *dexError {
	return &dexError{Engine: dexMongoDB, Name: "NotRead", Message: e.Msg, Display: e.Msg, Position: dexTextPos(src, e.At),
		Detail: "Nothing was run."}
}

func (m *dexMongoAdapter) shellRun(ctx context.Context, dbName string, op dexShOp) (dexResultSet, *dexError) {
	db := m.client.Database(dbName)
	if op.Explain != "" {
		return m.explainCommand(ctx, dbName, op.Cmd, op.Explain)
	}
	opt := options.RunCmd()
	if !op.Writes && db.ReadPreference() != nil {
		opt.SetReadPreference(db.ReadPreference())
	}
	if op.cursor() {
		cur, err := db.RunCommandCursor(ctx, op.Cmd, opt)
		if err != nil {
			return dexResultSet{}, dexMongoError(err, ctx)
		}
		defer cur.Close(ctx)
		limit := op.Limit
		if limit <= 0 {
			limit = dexMaxLimit
		}
		set, derr := dexMongoCursorSet(ctx, cur, limit)
		if derr != nil {
			return set, derr
		}
		switch op.Shows {
		case dexShCount:
			n := any(int64(0))
			if len(set.Rows) > 0 && len(set.Rows[0]) == 2 {
				n = set.Rows[0][1]
			}
			return dexShCountSet(n), nil
		case dexShNames:
			return dexShNameSet(set), nil
		}
		return set, nil
	}
	var out bson.D
	if err := db.RunCommand(ctx, op.Cmd, opt).Decode(&out); err != nil {
		return dexResultSet{}, dexMongoError(err, ctx)
	}
	return dexShReplySet(op, out)
}

func dexShCountSet(n any) dexResultSet {
	return dexResultSet{Kind: dexSetRows, Columns: []dexColumn{{Name: "count", SemanticType: dexSemInteger}}, Rows: [][]any{{n}}, RowCount: 1}
}

func dexShNameSet(set dexResultSet) dexResultSet {
	out := dexResultSet{Kind: dexSetRows, Columns: []dexColumn{{Name: "name", SemanticType: dexSemString}}, Rows: [][]any{}, Truncated: set.Truncated}
	for i, c := range set.Columns {
		if c.Name == "name" {
			for _, r := range set.Rows {
				out.Rows = append(out.Rows, []any{r[i]})
			}
		}
	}
	out.RowCount = len(out.Rows)
	return out
}

// dexShReplySet is a command's reply as a result.
func dexShReplySet(op dexShOp, out bson.D) (dexResultSet, *dexError) {
	switch op.Shows {
	case dexShCount:
		n, _ := dexMongoNumber(dexShGet(out, "n"))
		return dexShCountSet(n), nil
	case dexShValues:
		vals, _ := dexShGet(out, op.Field).(bson.A)
		set := dexResultSet{Kind: dexSetRows, Columns: []dexColumn{{Name: "value", SemanticType: dexSemUnknown}}, Rows: [][]any{}}
		for i, v := range vals {
			if op.Limit > 0 && i >= op.Limit {
				set.Truncated = true
				break
			}
			cell, sem := dexMongoCell(v)
			set.Columns[0].SemanticType = sem
			set.Rows = append(set.Rows, []any{cell})
		}
		set.RowCount = len(set.Rows)
		return set, nil
	case dexShField:
		var docs []bson.D
		switch v := dexShGet(out, op.Field).(type) {
		case bson.D:
			docs = append(docs, v)
		case bson.A:
			for _, x := range v {
				if d, ok := x.(bson.D); ok {
					docs = append(docs, d)
				}
			}
		}
		if docs == nil {
			return dexResultSet{Kind: dexSetAffected, Message: "No document matched."}, nil
		}
		return dexMongoDocsSet(docs, len(docs))
	case dexShWrite:
		if we, ok := dexShGet(out, "writeErrors").(bson.A); ok && len(we) > 0 {
			d, _ := we[0].(bson.D)
			msg := dexStr(dexShGet(d, "errmsg"))
			return dexResultSet{}, &dexError{Engine: dexMongoDB, Name: "WriteError", Code: dexMongoScalar(dexShGet(d, "code")), Message: msg, Display: "WriteError: " + msg, KeyValue: dexKeyValueOf(d)}
		}
		n, _ := dexMongoNumber(dexShGet(out, "n"))
		set := dexResultSet{Kind: dexSetAffected, AffectedRows: n}
		switch op.Cmd[0].Key {
		case "insert":
			set.Message = strings.TrimSpace(fmt.Sprintf("%d inserted. %s", n, op.Note))
		case "delete":
			set.Message = fmt.Sprintf("%d deleted.", n)
		default:
			mod, _ := dexMongoNumber(dexShGet(out, "nModified"))
			set.Message = fmt.Sprintf("%d matched, %d modified.", n, mod)
			if up, ok := dexShGet(out, "upserted").(bson.A); ok && len(up) > 0 {
				d, _ := up[0].(bson.D)
				set.Message = "Nothing matched, so a document was inserted: _id " + dexMongoExt(dexShGet(d, "_id")) + "."
			}
			set.AffectedRows = mod
			if strings.HasPrefix(set.Message, "Nothing") {
				set.AffectedRows = 1
			}
		}
		return set, nil
	}
	kept := bson.D{}
	for _, e := range out {
		if e.Key != "$clusterTime" { // signing material on every reply of a replica set
			kept = append(kept, e)
		}
	}
	return dexMongoDocsSet([]bson.D{kept}, 1)
}

// ---------------------------------------------------------------- a pipeline, stage by stage

// dexShStage is what a pipeline has after one more of its stages.
type dexShStage struct {
	Name      string            `json:"name"`
	Text      string            `json:"text"`
	Count     *int64            `json:"count,omitempty"`
	Documents []json.RawMessage `json:"documents"`
	Ms        float64           `json:"ms"`
	Note      string            `json:"note,omitempty"`
	Error     *dexError         `json:"error,omitempty"`
}

const dexShMaxStages = 30

// dexShPrefixes are the pipelines that show each stage: the stages up to it, with a count and a
// sample in one pass. note is why the rest is not run: a stage that writes, or one that only works
// at the end of a stream.
func dexShPrefixes(p bson.A, sample int) (runs []bson.A, note string) {
	for i, s := range p {
		d, _ := s.(bson.D)
		name := ""
		if len(d) == 1 {
			name = d[0].Key
		}
		switch {
		case name == "$out" || name == "$merge":
			return runs, name + " writes its input to a collection, so it is not run here."
		case name == "$changeStream":
			return runs, "$changeStream has no end, so it is not run here."
		case i >= dexShMaxStages:
			return runs, fmt.Sprintf("Only the first %d stages are run here.", dexShMaxStages)
		}
		runs = append(runs, append(append(bson.A{}, p[:i+1]...), bson.D{{Key: "$limit", Value: int64(sample)}}))
	}
	return runs, ""
}

// pipelineStages runs an aggregation's stages one more at a time. Each step runs every stage
// before it again, twice (the count and the sample), so it costs more than the pipeline does.
func (m *dexMongoAdapter) pipelineStages(ctx context.Context, database, text string, sample int) ([]dexShStage, *dexError) {
	stmts, err := dexShParse(text)
	if err != nil {
		return nil, dexShError(text, err.(*dexShErr))
	}
	if len(stmts) != 1 {
		return nil, dexShError(text, dexShBad(0, "the stage view takes one aggregate statement"))
	}
	op, serr := dexShCommand(stmts[0], dexMaxLimit)
	if serr != nil {
		return nil, dexShError(text, serr)
	}
	if len(op.Cmd) == 0 || op.Cmd[0].Key != "aggregate" || op.Shows != dexShDocs {
		return nil, dexShError(text, dexShBad(stmts[0].Offset, "the stage view takes an aggregate: db.orders.aggregate([…])"))
	}
	p, _ := dexShGet(op.Cmd, "pipeline").(bson.A)
	if !op.Writes {
		p = p[:len(p)-1] // the row ceiling
	}
	if op.DB != "" {
		database = op.DB
	}
	if database == "" {
		return nil, &dexError{Engine: dexMongoDB, Message: "a database is required", Display: "a database is required"}
	}
	runs, note := dexShPrefixes(p, sample)
	out := []dexShStage{}
	for i, s := range p {
		d := s.(bson.D)
		st := dexShStage{Name: d[0].Key, Text: dexMongoExt(d), Documents: []json.RawMessage{}}
		if i >= len(runs) {
			st.Note = note
			out = append(out, st)
			break
		}
		start := time.Now()
		cmd := append(bson.D{}, op.Cmd...)
		get := func(pl bson.A) ([]bson.D, error) {
			cur, err := m.client.Database(database).RunCommandCursor(ctx, dexShSet(cmd, "pipeline", pl), dexShReadOpt(m.client.Database(database)))
			if err != nil {
				return nil, err
			}
			var docs []bson.D
			err = cur.All(ctx, &docs)
			return docs, err
		}
		docs, err := get(runs[i])
		var n []bson.D
		if err == nil {
			n, err = get(append(append(bson.A{}, p[:i+1]...), bson.D{{Key: "$count", Value: "n"}}))
		}
		st.Ms = float64(time.Since(start).Microseconds()) / 1000
		if err != nil {
			st.Error = dexMongoError(err, ctx)
			return append(out, st), nil
		}
		count := int64(0)
		if len(n) > 0 {
			count, _ = dexMongoNumber(dexShGet(n[0], "n"))
		}
		st.Count = &count
		for _, d := range docs {
			if js, err := bson.MarshalExtJSON(d, false, false); err == nil {
				st.Documents = append(st.Documents, js)
			}
		}
		out = append(out, st)
	}
	return out, nil
}

func dexShReadOpt(db *mongo.Database) *options.RunCmdOptions {
	opt := options.RunCmd()
	if db.ReadPreference() != nil {
		opt.SetReadPreference(db.ReadPreference())
	}
	return opt
}
