package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/bsontype"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// BSON-type generator ids (MongoDB only). The SQL generators (genEmail, genFirstName, …) are
// reused for string fields; these cover the types that have no SQL analogue.
const (
	genObjectID   = "objectid"
	genInt64      = "int64"      // BSON 64-bit int (long)
	genDouble     = "double"     // BSON double
	genDecimal128 = "decimal128" // BSON Decimal128
	genBSONDate   = "bson_date"  // BSON UTC datetime
	genBSONTS     = "bson_ts"    // BSON internal Timestamp
	genBinary     = "binary"     // BSON binary (generic)
	genBSONUUID   = "bson_uuid"  // BSON binary subtype 4 (UUID)
	genRegex      = "regex"      // BSON regular expression
	genJavaScript = "javascript" // BSON JavaScript code
	genMinKey     = "minkey"     // BSON MinKey
	genMaxKey     = "maxkey"     // BSON MaxKey
	genEmbedded   = "embedded"   // nested document (recurse into Fields)
	genArray      = "array"      // array of Elem
	genMongoNull  = genNull      // reuse
)

// mongoSampleSize bounds how many documents $sample reads to infer a collection's shape.
const mongoSampleSize = 200

// reUUID matches field names that suggest a binary field should hold a UUID (subtype 4).
var reUUID = mustRe(`(?i)(^|_)(uuid|guid|uid)($|_)`)

// Data Generator — MongoDB backend. Unlike the SQL engines (which run psql/mysql via `docker
// exec`), MongoDB is driven with the official Go driver over the *stack network*: we dial the
// node's IP directly — the same mechanism the query-run and benchmark tools use for
// Postgres/MySQL (dialNodeDSN, queryrun_run.go), through stackDial (nodedial.go). This gives
// us native BSON: the driver's primitive.*
// type as first-class Go values, so a generated document is just a bson.D — no Extended JSON
// text to quote or a shell to escape.
//
// directConnection=true: we can only reach the *one* node the user picked (Docker's embedded DNS
// does not resolve the Intranet's *.<domain> member hostnames, so driver auto-discovery of the
// rest of a replica set would fail). Writes therefore require that node to be a PRIMARY or a
// mongos router; a secondary is reported as such rather than hanging.

// mongoConnectTimeout bounds the initial handshake — a secondary or an unreachable node should
// fail fast, not stall the request.
const mongoConnectTimeout = 15 * time.Second

// mongoClientFor opens a *mongo.Client to the node behind c. The returned closer disconnects the client;
// callers must always invoke it.
func (a *App) mongoClientFor(ctx context.Context, c dbConn) (*mongo.Client, func(), error) {
	netName := networkName(c.StackID)
	eng := c.engine() // set by dbConnFor; the background gen job's ctx isn't engine-stamped
	// A Kubernetes endpoint carries its own address and has no container to resolve
	// one from. Joining the stack network above is still what makes it reachable:
	// MetalLB's pool is carved out of that same subnet.
	ip := c.Addr
	if ip == "" {
		var err error
		ip, err = eng.ContainerIP(ctx, c.ContainerID, netName)
		if err != nil || ip == "" {
			return nil, nil, fmt.Errorf("could not resolve node address on the stack network")
		}
	}
	// An All-in-One instance never listens on 27017, so the port travels with the
	// connection; 0 means a classic node and its default.
	port := c.Port
	if port == 0 {
		port = 27017
	}
	uri := fmt.Sprintf("mongodb://%s:%s@%s:%d/?authSource=admin&directConnection=true",
		url.QueryEscape(c.Super), url.QueryEscape(c.Password), ip, port)

	cctx, cancel := context.WithTimeout(ctx, mongoConnectTimeout)
	defer cancel()
	opts := options.Client().ApplyURI(uri)
	if nodeDialMode() == nodeDialTunnel {
		opts.SetDialer(a.stackNodeDial(c.StackID, c.ContainerID))
	}
	client, err := mongo.Connect(cctx, opts)
	if err != nil {
		return nil, nil, fmt.Errorf("connect: %v", err)
	}
	closer := func() { _ = client.Disconnect(context.Background()) }
	if err := client.Ping(cctx, nil); err != nil {
		closer()
		return nil, nil, fmt.Errorf("connect: %v", err)
	}
	return client, closer, nil
}

// -------------------------------------------------------------------- introspection

// mongoDatabases lists user databases (the admin/local/config system databases are hidden).
func (a *App) mongoDatabases(ctx context.Context, c dbConn) ([]string, error) {
	client, closer, err := a.mongoClientFor(ctx, c)
	if err != nil {
		return nil, err
	}
	defer closer()
	names, err := client.ListDatabaseNames(ctx,
		bson.M{"name": bson.M{"$nin": bson.A{"admin", "local", "config"}}})
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}

// mongoCollections lists a database's collections (skipping system.*) with estimated doc counts.
func (a *App) mongoCollections(ctx context.Context, c dbConn, db string) ([]dgTable, error) {
	client, closer, err := a.mongoClientFor(ctx, c)
	if err != nil {
		return nil, err
	}
	defer closer()
	d := client.Database(db)
	names, err := d.ListCollectionNames(ctx, bson.D{{Key: "type", Value: "collection"}})
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	tables := make([]dgTable, 0, len(names))
	for _, n := range names {
		if len(n) >= 7 && n[:7] == "system." {
			continue
		}
		est, _ := d.Collection(n).EstimatedDocumentCount(ctx)
		tables = append(tables, dgTable{Table: n, EstRows: est})
	}
	return tables, nil
}

// mongoCollectionMeta samples the collection and infers a field schema (BSON type per field,
// recursing into embedded documents and arrays), then assigns each field a generator + choices.
// An empty collection yields just an `_id` ObjectId — the user builds the rest of the schema.
func (a *App) mongoCollectionMeta(ctx context.Context, c dbConn, db, coll string) (dgTableMeta, error) {
	client, closer, err := a.mongoClientFor(ctx, c)
	if err != nil {
		return dgTableMeta{}, err
	}
	defer closer()

	cur, err := client.Database(db).Collection(coll).Aggregate(ctx,
		mongo.Pipeline{{{Key: "$sample", Value: bson.D{{Key: "size", Value: mongoSampleSize}}}}})
	if err != nil {
		return dgTableMeta{}, err
	}
	defer cur.Close(ctx)
	var docs []bson.Raw
	for cur.Next(ctx) {
		docs = append(docs, bson.Raw(append([]byte(nil), cur.Current...)))
	}
	if err := cur.Err(); err != nil {
		return dgTableMeta{}, err
	}

	cols := inferDocFields(docs, len(docs))
	// A validator's $jsonSchema describes the collection better than a sample does.
	if schema := mongoValidatorSchema(ctx, client.Database(db), coll); schema != nil {
		cols = mergeSchemaFields(jsonSchemaFields(schema), cols)
	}
	if len(cols) == 0 {
		cols = []dgColumn{{Name: "_id", UDT: "objectId", DataType: "objectId"}}
	}
	// Unique indexes: _id always, and every single-field unique index.
	uniq := map[string]bool{"_id": true}
	if specs, err := client.Database(db).Collection(coll).Indexes().ListSpecifications(ctx); err == nil {
		for _, sp := range specs {
			if sp.Unique == nil || !*sp.Unique {
				continue
			}
			var keys bson.D
			if bson.Unmarshal(sp.KeysDocument, &keys) == nil && len(keys) == 1 {
				uniq[keys[0].Key] = true
			}
		}
	}
	// References: a field named after another collection of the database.
	colls := map[string]bool{}
	if names, err := client.Database(db).ListCollectionNames(ctx, bson.D{}); err == nil {
		for _, n := range names {
			colls[n] = true
		}
	}
	for i := range cols {
		if uniq[cols[i].Name] {
			cols[i].IsUnique = true
			cols[i].IsPrimaryKey = cols[i].Name == "_id"
		}
		if cols[i].Note == "" {
			fillMongoGen(&cols[i])
		}
		if ref := mongoRefCollection(cols[i].Name, colls, coll); ref != "" && cols[i].UDT == "objectId" {
			cols[i].Generator = genMongoRef
			if cols[i].Suggest == nil {
				cols[i].Suggest = map[string]any{}
			}
			cols[i].Suggest["collection"] = ref
			cols[i].Note = "refers to " + ref
		}
	}
	return dgTableMeta{Database: db, Table: coll, Columns: cols}, nil
}

// inferDocFields infers the field schema shared across a set of sampled documents, preserving
// first-seen field order. sampleN is the document count (a field seen in fewer docs is nullable).
func inferDocFields(docs []bson.Raw, sampleN int) []dgColumn {
	var order []string
	seen := map[string]bool{}
	vals := map[string][]bson.RawValue{}
	for _, d := range docs {
		els, err := d.Elements()
		if err != nil {
			continue
		}
		for _, el := range els {
			k := el.Key()
			if !seen[k] {
				seen[k] = true
				order = append(order, k)
			}
			vals[k] = append(vals[k], el.Value())
		}
	}
	cols := make([]dgColumn, 0, len(order))
	for _, k := range order {
		cols = append(cols, inferFieldSchema(k, vals[k], sampleN))
	}
	return cols
}

// inferFieldSchema picks the dominant BSON type for one field (or array-element bag) and recurses
// into embedded documents and array elements.
func inferFieldSchema(name string, vals []bson.RawValue, sampleN int) dgColumn {
	typeCount := map[string]int{}
	var objDocs []bson.Raw
	var arrElems []bson.RawValue
	for _, rv := range vals {
		t := bsonTypeName(rv.Type)
		typeCount[t]++
		switch t {
		case "object":
			if d, ok := rv.DocumentOK(); ok {
				objDocs = append(objDocs, d)
			}
		case "array":
			if arr, ok := rv.ArrayOK(); ok {
				if els, err := arr.Elements(); err == nil {
					for _, e := range els {
						arrElems = append(arrElems, e.Value())
					}
				}
			}
		}
	}
	dom := dominantType(typeCount)
	col := dgColumn{
		Name: name, UDT: dom, DataType: dom,
		Nullable: len(vals) < sampleN || typeCount["null"] > 0,
	}
	switch dom {
	case "object":
		col.Fields = inferDocFields(objDocs, len(objDocs))
	case "array":
		e := inferFieldSchema("", arrElems, len(arrElems))
		col.Elem = &e
	}
	return col
}

// dominantType returns the most common non-null BSON type, falling back to "string".
func dominantType(counts map[string]int) string {
	best, bestN := "", -1
	for t, n := range counts {
		if t == "null" {
			continue
		}
		if n > bestN || (n == bestN && t < best) {
			best, bestN = t, n
		}
	}
	if best == "" {
		return "string"
	}
	return best
}

// bsonTypeName maps a BSON wire type to the string carried in dgColumn.UDT.
func bsonTypeName(t bsontype.Type) string {
	switch t {
	case bsontype.Double:
		return "double"
	case bsontype.String:
		return "string"
	case bsontype.EmbeddedDocument:
		return "object"
	case bsontype.Array:
		return "array"
	case bsontype.Binary:
		return "binData"
	case bsontype.ObjectID:
		return "objectId"
	case bsontype.Boolean:
		return "bool"
	case bsontype.DateTime:
		return "date"
	case bsontype.Null, bsontype.Undefined:
		return "null"
	case bsontype.Regex:
		return "regex"
	case bsontype.JavaScript, bsontype.CodeWithScope:
		return "javascript"
	case bsontype.Int32:
		return "int"
	case bsontype.Timestamp:
		return "timestamp"
	case bsontype.Int64:
		return "long"
	case bsontype.Decimal128:
		return "decimal"
	case bsontype.MinKey:
		return "minKey"
	case bsontype.MaxKey:
		return "maxKey"
	}
	return "string"
}

// -------------------------------------------------------------------- generator inference

// fillMongoGen assigns a field its inferred default generator and combobox choices, recursing
// into embedded documents and array elements.
func fillMongoGen(c *dgColumn) {
	c.Generator = mongoInferGenerator(*c)
	c.Generators = mongoGeneratorChoices(*c)
	for i := range c.Fields {
		fillMongoGen(&c.Fields[i])
	}
	if c.Elem != nil {
		fillMongoGen(c.Elem)
	}
}

// mongoBaseChoices are the options every field offers. genSkip omits the field entirely (there
// are no column defaults in MongoDB, so there is no genDefault).
var mongoBaseChoices = []string{genAuto, genSkip, genConstant, genMongoNull}

// stringGenByName maps a field name to a semantic string generator, by the SQL inferrer's
// text rules ("" = no match).
func stringGenByName(name string) string {
	g := inferGenerator(dgColumn{Name: name, UDT: "text", DataType: "text", Nullable: true}, dgTableMeta{})
	switch g {
	case genText, genBool, genEnum:
		return ""
	case genSentence, genParagraph:
		if !reProse.MatchString(name) {
			return ""
		}
	}
	return g
}

// mongoInferGenerator picks the best default generator for a field, given its BSON type and name.
func mongoInferGenerator(c dgColumn) string {
	if c.Name == "_id" && c.UDT == "objectId" {
		return genObjectID
	}
	switch c.UDT {
	case "objectId":
		return genObjectID
	case "string":
		if g := stringGenByName(c.Name); g != "" {
			return g
		}
		if reStatus.MatchString(c.Name) {
			return genEnum
		}
		return genText
	case "double":
		return genDouble
	case "int":
		if c.IsUnique {
			return genSeqInt
		}
		return genRandInt
	case "long":
		if c.IsUnique {
			return genSeqInt
		}
		return genInt64
	case "decimal":
		return genDecimal128
	case "bool":
		return genBool
	case "date":
		return genBSONDate
	case "timestamp":
		return genBSONTS
	case "binData":
		if reUUID.MatchString(c.Name) {
			return genBSONUUID
		}
		return genBinary
	case "regex":
		return genRegex
	case "javascript":
		return genJavaScript
	case "object":
		return genEmbedded
	case "array":
		return genArray
	case "minKey":
		return genMinKey
	case "maxKey":
		return genMaxKey
	}
	return genText
}

// mongoGeneratorChoices returns the combobox options for a field (most-relevant first).
func mongoGeneratorChoices(c dgColumn) []string {
	head := func(opts ...string) []string { return append(opts, mongoBaseChoices...) }
	switch c.UDT {
	case "objectId":
		return head(genObjectID, genMongoRef)
	case "string":
		return append(head(genText, genLorem, genMongoRef), mongoStringGens...)
	case "double":
		return head(genDouble, genDecimal128, genRandInt)
	case "int":
		return head(genRandInt, genSeqInt, genInt64, genMongoRef)
	case "long":
		return head(genInt64, genRandInt, genSeqInt, genMongoRef)
	case "decimal":
		return head(genDecimal128, genDouble)
	case "bool":
		return head(genBool)
	case "date":
		return head(genBSONDate)
	case "timestamp":
		return head(genBSONTS, genBSONDate)
	case "binData":
		return head(genBinary, genBSONUUID)
	case "regex":
		return head(genRegex)
	case "javascript":
		return head(genJavaScript, genText)
	case "object":
		return head(genEmbedded)
	case "array":
		return head(genArray)
	case "minKey":
		return head(genMinKey)
	case "maxKey":
		return head(genMaxKey)
	}
	return head(genText)
}

// mongoStringGens are the string generators a String field offers, shared with SQL text
// columns (the values come from the same code, so a name or a city reads the same on both).
var mongoStringGens = []string{genFirstName, genLastName, genFullName, genUsername, genEmail, genPhone,
	genStreet, genAddress, genCity, genRegion, genPostcode, genCountry, genCountryCode, genCompany, genJobTitle,
	genURL, genHostname, genIP, genIPv6, genMAC, genUuid, genULID, genSKU, genEAN13, genISBN, genCurrency, genGender,
	genColor, genProduct, genCategory, genSlug, genToken, genHexHash, genPwHash, genUserAgent, genHTTPMethod,
	genHTTPStatus, genMime, genTitle, genSentence, genParagraph, genPattern, genOneOf, genWeighted, genEnum, genTSDevice}

var mongoStringGenSet = func() map[string]bool {
	m := map[string]bool{genText: true, genLorem: true}
	for _, g := range mongoStringGens {
		m[g] = true
	}
	return m
}()

// knownMongoGens is every generator id a MongoDB field accepts.
var knownMongoGens = func() map[string]bool {
	m := map[string]bool{genAuto: true, genSkip: true, genConstant: true, genNull: true, genObjectID: true,
		genRandInt: true, genSeqInt: true, genInt64: true, genDouble: true, genDecimal128: true, genBool: true,
		genBSONDate: true, genBSONTS: true, genBinary: true, genBSONUUID: true, genRegex: true, genJavaScript: true,
		genEmbedded: true, genArray: true, genMinKey: true, genMaxKey: true, genMongoRef: true}
	for g := range mongoStringGenSet {
		m[g] = true
	}
	return m
}()

// -------------------------------------------------------------------- config resolution

// resolveMongoGens turns the client's authoritative field schema into top-level generators,
// recursively resolving embedded documents and array elements, and refuses a field whose
// generator or options cannot work. A skipped field is dropped.
func resolveMongoGens(cfg dgGenConfig) ([]colGen, error) {
	var out []colGen
	var errs []string
	for _, cc := range cfg.Columns {
		if cc.Skip || cc.Generator == genSkip {
			continue
		}
		if err := validateMongoField(cc, cc.Name); err != nil {
			errs = append(errs, err.Error())
			continue
		}
		out = append(out, colGen{col: mongoColOf(cc), gen: mongoGenOf(cc), opts: optsOr(cc.Options)})
	}
	if len(errs) > 0 {
		return nil, dgInputError{strings.Join(errs, "; ")}
	}
	return out, nil
}

// validateMongoField checks one field and everything nested in it.
func validateMongoField(cc dgColConfig, path string) error {
	if path == "" {
		path = "(element)"
	}
	if cc.Skip || cc.Generator == genSkip {
		return nil
	}
	gen := mongoGenOf(cc)
	if !knownMongoGens[gen] {
		return inputErr("field %s: unknown generator %q", path, gen)
	}
	g := colGen{col: dgColumn{Name: path, UDT: cc.UDT, Nullable: true, Generators: []string{gen}}, gen: gen, opts: optsOr(cc.Options)}
	ranges := map[string][2]float64{"nullPct": {0, 100}, "len": {0, 16 << 20}, "devices": {1, 1_000_000}, "truePct": {0, 100}}
	for k, rg := range ranges {
		f, ok, err := numOpt(g.opts, k)
		if err != nil {
			return inputErr("field %s: %v", path, err)
		}
		if ok && (f < rg[0] || f > rg[1]) {
			return inputErr("field %s: %s must be between %v and %v", path, k, rg[0], rg[1])
		}
	}
	lo, hasLo, err := numOpt(g.opts, "min")
	if err != nil {
		return inputErr("field %s: %v", path, err)
	}
	hi, hasHi, err := numOpt(g.opts, "max")
	if err != nil {
		return inputErr("field %s: %v", path, err)
	}
	if hasLo && hasHi && lo > hi {
		return inputErr("field %s: min (%v) is larger than max (%v)", path, lo, hi)
	}
	if cc.UDT == "int" && gen == genRandInt && ((hasLo && lo < math.MinInt32) || (hasHi && hi > math.MaxInt32)) {
		return inputErr("field %s is Int32, which holds %d to %d: use Int64 for a wider range", path, math.MinInt32, math.MaxInt32)
	}
	if gen == genMongoRef && strings.TrimSpace(g.optS("collection", "")) == "" {
		return inputErr("field %s: a reference names the collection it takes values from", path)
	}
	if gen == genConstant {
		if _, err := mongoConstant(cc.UDT, g.optS("value", "")); err != nil {
			return inputErr("field %s: %v", path, err)
		}
	}
	if gen == genPattern {
		if p := g.optS("pattern", ""); p != "" {
			if _, err := parsePattern(p); err != nil {
				return inputErr("field %s: %v", path, err)
			}
		}
	}
	for _, f := range cc.Fields {
		if err := validateMongoField(f, path+"."+f.Name); err != nil {
			return err
		}
	}
	if cc.Elem != nil {
		if err := validateMongoField(*cc.Elem, path+"[]"); err != nil {
			return err
		}
	}
	return nil
}

// mongoConstant parses a constant for a BSON type, so a number stays a number and a date a
// date: a constant never changes the field's type.
func mongoConstant(udt, v string) (any, error) {
	v = strings.TrimSpace(v)
	switch udt {
	case "int":
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("the constant %q is not an Int32", v)
		}
		return int32(n), nil
	case "long":
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("the constant %q is not an Int64", v)
		}
		return n, nil
	case "double":
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, fmt.Errorf("the constant %q is not a number", v)
		}
		return f, nil
	case "decimal":
		d, err := primitive.ParseDecimal128(v)
		if err != nil {
			return nil, fmt.Errorf("the constant %q is not a decimal", v)
		}
		return d, nil
	case "bool":
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("the constant %q is not true or false", v)
		}
		return b, nil
	case "date":
		t, ok := parseWhen(v, time.Now().UTC())
		if !ok {
			return nil, fmt.Errorf("the constant %q is not a date (use 2026-01-31 or 2026-01-31T10:00:00Z)", v)
		}
		return primitive.NewDateTimeFromTime(t), nil
	case "objectId":
		id, err := primitive.ObjectIDFromHex(v)
		if err != nil {
			return nil, fmt.Errorf("the constant %q is not a 24-character hex ObjectId", v)
		}
		return id, nil
	case "string", "":
		return v, nil
	}
	return nil, fmt.Errorf("a %s field cannot take a constant", udt)
}

// mongoColOf converts a client field config into a dgColumn (recursing into nested shapes),
// keeping each nested field's own options and skip.
func mongoColOf(cc dgColConfig) dgColumn {
	c := dgColumn{Name: cc.Name, UDT: cc.UDT, DataType: cc.UDT, Nullable: true, Generator: mongoGenOf(cc),
		Options: optsOr(cc.Options), Skip: cc.Skip || cc.Generator == genSkip}
	for _, f := range cc.Fields {
		c.Fields = append(c.Fields, mongoColOf(f))
	}
	if cc.Elem != nil {
		e := mongoColOf(*cc.Elem)
		c.Elem = &e
	}
	return c
}

func mongoGenOf(cc dgColConfig) string {
	if cc.Generator != "" && cc.Generator != genAuto {
		return cc.Generator
	}
	return mongoInferGenerator(dgColumn{Name: cc.Name, UDT: cc.UDT})
}

func optsOr(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// -------------------------------------------------------------------- document generation

// mongoDoc builds one document from the resolved top-level field generators.
func mongoDoc(gens []colGen, ctx *genCtx) bson.D {
	doc := make(bson.D, 0, len(gens))
	for _, g := range gens {
		v, include := mongoValue(g.col, g.gen, g.opts, ctx)
		if !include {
			continue
		}
		if s, isStr := v.(string); isStr && g.col.IsUnique && g.gen != genConstant && uniqueCapable(g.gen) {
			v = withToken(s, g.gen, uniqueToken(ctx.uniq, ctx.row), 0)
		}
		doc = append(doc, bson.E{Key: g.col.Name, Value: v})
	}
	return doc
}

// mongoValue produces one BSON value for a field as a native Go/driver value. The bool return
// is whether the field is included at all: genSkip omits the key entirely, whereas genNull
// includes it with a BSON null. Recurses into embedded documents and array elements, each
// with its own options.
func mongoValue(c dgColumn, gen string, opts map[string]any, ctx *genCtx) (any, bool) {
	r := ctx.rng
	if opts == nil {
		opts = c.Options
	}
	g := colGen{col: c, gen: gen, opts: optsOr(opts)}
	if gen == genSkip || c.Skip {
		return nil, false
	}
	if c.Nullable {
		if p := g.optF("nullPct", 0); p > 0 && r.Float64()*100 < p {
			return nil, true // BSON null
		}
	}
	if gen == genMongoRef {
		// The values were sampled before the job (mongoGensFor, mongoResolveRefs).
		if vals, ok := g.opts[mongoRefKey].([]any); ok && len(vals) > 0 {
			return vals[r.Intn(len(vals))], true
		}
		return nil, true
	}
	if gen == genAuto || gen == "" {
		gen = mongoInferGenerator(c)
		g.gen = gen
	}
	if mongoStringGenSet[gen] {
		// The same values as a SQL text column.
		sc := dgColumn{Name: c.Name, UDT: "text", DataType: "text", Enum: c.Enum}
		lit := colGen{col: sc, gen: gen, opts: g.opts}.valueRaw(ctx)
		if lit == "NULL" {
			return nil, true
		}
		if strings.HasPrefix(lit, "'") {
			return displayLit(lit), true
		}
		return lit, true
	}
	clamp32 := func(x int64) int64 { return minI(maxI(x, math.MinInt32), math.MaxInt32) }

	switch gen {
	case genMongoNull:
		return nil, true
	case genObjectID:
		return primitive.NewObjectIDFromTimestamp(randBetween(r, ctx.nowT().AddDate(-2, 0, 0), ctx.nowT())), true
	case genConstant:
		v, err := mongoConstant(c.UDT, g.optS("value", ""))
		if err != nil {
			return g.optS("value", ""), true
		}
		return v, true

	// numbers
	case genRandInt:
		if c.UDT == "long" {
			lo, hi := int64(g.optF("min", 0)), int64(g.optF("max", 1_000_000))
			return lo + r.Int63n(maxI(hi-lo+1, 1)), true
		}
		lo, hi := clamp32(int64(g.optF("min", 0))), clamp32(int64(g.optF("max", 1_000_000)))
		return int32(lo + r.Int63n(maxI(hi-lo+1, 1))), true
	case genSeqInt:
		start := c.SeqStart
		if g.hasOpt("start") || start == 0 {
			start = int64(g.optF("start", 1))
		}
		v := start + ctx.row
		if c.UDT == "long" || v > math.MaxInt32 {
			return v, true // past Int32's range the value is an Int64, never a wrapped negative
		}
		return int32(v), true
	case genInt64:
		lo, hi := int64(g.optF("min", 0)), int64(g.optF("max", 1_000_000_000))
		return lo + r.Int63n(maxI(hi-lo+1, 1)), true
	case genDouble:
		lo, hi := g.optF("min", 0), g.optF("max", 10000)
		return lo + r.Float64()*(hi-lo), true
	case genDecimal128:
		lo, hi := g.optF("min", 0), g.optF("max", 10000)
		d, err := primitive.ParseDecimal128(strconv.FormatFloat(lo+r.Float64()*(hi-lo), 'f', 2, 64))
		if err != nil {
			return primitive.NewDecimal128(0, 0), true
		}
		return d, true
	case genBool:
		return r.Float64()*100 < g.optF("truePct", 50), true

	// time
	case genBSONDate:
		from, to := g.timeWindow(ctx)
		return primitive.NewDateTimeFromTime(randBetween(r, from, to)), true
	case genBSONTS:
		from, to := g.timeWindow(ctx)
		return primitive.Timestamp{T: uint32(randBetween(r, from, to).Unix()), I: uint32(ctx.row)}, true

	// binary / special
	case genBinary:
		n := int(g.optF("len", 12))
		if n < 0 {
			n = 0
		}
		b := make([]byte, n)
		r.Read(b)
		return primitive.Binary{Subtype: 0x00, Data: b}, true
	case genBSONUUID:
		b := make([]byte, 16)
		r.Read(b)
		b[6] = (b[6] & 0x0f) | 0x40
		b[8] = (b[8] & 0x3f) | 0x80
		return primitive.Binary{Subtype: 0x04, Data: b}, true
	case genRegex:
		return primitive.Regex{Pattern: pick(r, words), Options: "i"}, true
	case genJavaScript:
		return primitive.JavaScript("function(){ return " + strconv.Itoa(r.Intn(1000)) + "; }"), true
	case genMinKey:
		return primitive.MinKey{}, true
	case genMaxKey:
		return primitive.MaxKey{}, true

	// nested
	case genEmbedded:
		sub := make(bson.D, 0, len(c.Fields))
		for _, f := range c.Fields {
			if v, inc := mongoValue(f, f.Generator, f.Options, ctx); inc {
				sub = append(sub, bson.E{Key: f.Name, Value: v})
			}
		}
		return sub, true
	case genArray:
		lo, hi := int(g.optF("minLen", 1)), int(g.optF("maxLen", 4))
		if n := int(g.optF("len", 0)); n > 0 {
			lo, hi = n, n
		}
		if hi < lo {
			hi = lo
		}
		n := lo + r.Intn(hi-lo+1)
		arr := make(bson.A, 0, n)
		for i := 0; i < n; i++ {
			if c.Elem == nil {
				arr = append(arr, pick(r, words))
				continue
			}
			if v, inc := mongoValue(*c.Elem, c.Elem.Generator, c.Elem.Options, ctx); inc {
				arr = append(arr, v)
			}
		}
		return arr, true
	}
	return pick(r, words), true
}

// handleMongoPreview renders a handful of sample documents as relaxed Extended JSON — the same
// shape the generator will insert, so the user sees BSON types (ObjectId, dates, Decimal128…)
// rendered the way mongosh would show them.
func (a *App) handleMongoPreview(w http.ResponseWriter, r *http.Request, c dbConn, cfg dgGenConfig) {
	gens, err := a.mongoGensFor(r.Context(), c, cfg)
	if err != nil {
		writeDGErr(w, err)
		return
	}
	seed := cfg.Seed
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	now, err := cfg.asOf()
	if err != nil {
		writeDGErr(w, err)
		return
	}
	p := &dgPlan{seed: seed, nonce: jobNonce(cfg.Seed, "preview"), now: now}
	gc := p.newCtx("mongodb", 0)
	docs := make([]json.RawMessage, 0, 5)
	for i := 0; i < 5; i++ {
		gc.beginRow(int64(i))
		b, err := bson.MarshalExtJSON(mongoDoc(gens, gc), false, false)
		if err != nil {
			continue
		}
		docs = append(docs, json.RawMessage(b))
	}
	writeJSON(w, http.StatusOK, map[string]any{"documents": docs})
}

// mongoGensFor resolves the request's fields: the client's schema when it sent one, else the
// sampled one. Unique indexes come from the collection either way, and a sequential unique
// field starts after the largest value already there.
func (a *App) mongoGensFor(ctx context.Context, c dbConn, cfg dgGenConfig) ([]colGen, error) {
	meta, err := a.mongoCollectionMeta(ctx, c, cfg.Database, cfg.Table)
	if err != nil {
		return nil, err
	}
	var gens []colGen
	if len(cfg.Columns) > 0 {
		if gens, err = resolveMongoGens(cfg); err != nil {
			return nil, err
		}
	} else {
		for _, col := range meta.Columns {
			if col.Name == "_id" {
				continue
			}
			gens = append(gens, colGen{col: col, gen: col.Generator, opts: map[string]any{}})
		}
	}
	uniq := map[string]bool{}
	for _, col := range meta.Columns {
		if col.IsUnique {
			uniq[col.Name] = true
		}
	}
	for i := range gens {
		g := &gens[i]
		g.col.IsUnique = uniq[g.col.Name]
		if g.gen == genSeqInt && !g.hasOpt("start") {
			g.col.SeqStart = a.mongoMaxInt(ctx, c, cfg.Database, cfg.Table, g.col.Name) + 1
		}
	}
	if err := a.mongoResolveRefs(ctx, c, cfg, gens); err != nil {
		return nil, err
	}
	return gens, nil
}

// mongoMaxInt is the largest numeric value of a field, 0 when there is none.
func (a *App) mongoMaxInt(ctx context.Context, c dbConn, db, coll, field string) int64 {
	client, closer, err := a.mongoClientFor(ctx, c)
	if err != nil {
		return 0
	}
	defer closer()
	var doc bson.M
	err = client.Database(db).Collection(coll).FindOne(ctx,
		bson.M{field: bson.M{"$type": "number"}},
		options.FindOne().SetSort(bson.D{{Key: field, Value: -1}}).SetProjection(bson.M{field: 1})).Decode(&doc)
	if err != nil {
		return 0
	}
	switch v := doc[field].(type) {
	case int32:
		return int64(v)
	case int64:
		return v
	case float64:
		return int64(v)
	}
	return 0
}

// -------------------------------------------------------------------- job runner

// startMongoJob validates the fields and starts a MongoDB generation job.
func (a *App) startMongoJob(w http.ResponseWriter, r *http.Request, st Stack, c dbConn, cfg dgGenConfig) {
	gens, err := a.mongoGensFor(r.Context(), c, cfg)
	if err != nil {
		writeDGErr(w, err)
		return
	}
	if len(gens) == 0 {
		writeErr(w, http.StatusBadRequest, "no fields to generate: add one, or untick skip")
		return
	}
	id := newJobID()
	j, ctx := a.newJob(id, st, r.PathValue("nid"), c.Engine, "table", cfg)
	j.Database, j.Table, j.Total, j.Seed = cfg.Database, cfg.Table, cfg.Rows, cfg.Seed
	j.Mode, j.TargetBytes = cfg.Mode, cfg.TargetBytes
	if cfg.openEnded() {
		j.Total = 0
	}
	go a.runGenMongoJob(ctx, c, cfg, gens, j)
	writeJSON(w, http.StatusOK, map[string]any{"jobId": j.ID})
}

// runGenMongoJob is the MongoDB analogue of runGenJob: workers build batches of documents and
// InsertMany them (unordered, so one bad document does not sink the batch). It shares one client
// (the driver pools connections and is goroutine-safe), and each batch's values depend only on
// the seed and the batch's first row.
func (a *App) runGenMongoJob(ctx context.Context, c dbConn, cfg dgGenConfig, gens []colGen, job *dgJob) {
	defer a.finishJob(job)
	defer func() {
		if rec := recover(); rec != nil {
			job.fail(fmt.Sprintf("internal error: %v", rec))
		}
	}()

	client, closer, err := a.mongoClientFor(ctx, c)
	if err != nil {
		job.fail(err.Error())
		return
	}
	defer closer()
	coll := client.Database(cfg.Database).Collection(cfg.Table)

	// Run modes (datagen_modes.go).
	meta := dgTableMeta{Database: cfg.Database, Table: cfg.Table}
	if cfg.Truncate {
		job.setPhase("emptying the collection")
		if err := a.truncateTable(ctx, c, cfg.Database, meta); err != nil {
			job.fail("emptying the collection failed, so nothing was written — " + err.Error())
			return
		}
		job.setPhase("")
	}
	if cfg.Mode == "size" {
		start, err := a.tableBytes(ctx, c, cfg.Database, meta)
		if err != nil {
			job.fail(err.Error())
			return
		}
		job.startSizeGate(sizeCalibRows(cfg.TargetBytes - start))
		sizeDone := make(chan struct{})
		go a.watchSize(ctx, c, cfg.Database, meta, job, start, sizeDone)
		defer func() { close(sizeDone); a.endSize(c, cfg.Database, meta, job) }()
	}
	limit := newDGRate(cfg.RateLimit)
	if cfg.RateLimit > 0 && int64(cfg.Batch) > max64(1, cfg.RateLimit/4) {
		cfg.Batch = int(max64(1, cfg.RateLimit/4))
	}

	seed := cfg.Seed
	nonceSeed := cfg.Seed
	if seed != 0 {
		// As for SQL (preparePlan): a seeded run into a collection that already has documents
		// mixes the count into the seed, so a second run does not repeat the unique values.
		if n, err := coll.EstimatedDocumentCount(ctx); err == nil && n > 0 {
			seed = mixSeed(cfg.Seed, n)
			nonceSeed = seed
		}
	}
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	now, _ := cfg.asOf()
	p := &dgPlan{seed: seed, nonce: jobNonce(nonceSeed, job.ID), now: now}
	var next int64
	var remMu sync.Mutex
	take := func() (int64, int64) {
		remMu.Lock()
		defer remMu.Unlock()
		if next >= cfg.Rows {
			return 0, 0
		}
		n := int64(cfg.Batch)
		if next+n > cfg.Rows {
			n = cfg.Rows - next
		}
		if n = job.takeCapped(next, n); n <= 0 {
			return 0, 0
		}
		start := next
		next += n
		return n, start
	}

	var wg sync.WaitGroup
	for wkr := 0; wkr < cfg.Threads; wkr++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					job.fail(fmt.Sprintf("internal error: %v", rec))
				}
			}()
			for {
				if ctx.Err() != nil {
					return
				}
				n, start := take()
				if n <= 0 {
					return
				}
				if !limit.wait(ctx, n) {
					return
				}
				gc := p.newCtx("mongodb", start)
				docs := make([]any, 0, n)
				for i := int64(0); i < n; i++ {
					gc.beginRow(start + i)
					docs = append(docs, mongoDoc(gens, gc))
				}
				res, err := coll.InsertMany(ctx, docs, options.InsertMany().SetOrdered(false))
				inserted := int64(0)
				if res != nil {
					inserted = int64(len(res.InsertedIDs))
				}
				if err != nil {
					if job.isStopped() || ctx.Err() != nil {
						atomic.AddInt64(&job.Inserted, inserted)
						return
					}
					// An unordered bulk write inserts what it can; count the rest as failed.
					var bwe mongo.BulkWriteException
					if errors.As(err, &bwe) {
						inserted = n - int64(len(bwe.WriteErrors))
					}
					atomic.AddInt64(&job.Inserted, inserted)
					job.addErr(n-inserted, mongoErrSummary(err), "")
					if cfg.StopOnError {
						job.fail(mongoErrSummary(err))
						return
					}
					continue
				}
				atomic.AddInt64(&job.Inserted, inserted)
			}
		}()
	}
	wg.Wait()
}

// mongoErrSummary is the first write error of a bulk write, without the rest of the list.
func mongoErrSummary(err error) string {
	var bwe mongo.BulkWriteException
	if errors.As(err, &bwe) && len(bwe.WriteErrors) > 0 {
		msg := bwe.WriteErrors[0].Message
		if n := len(bwe.WriteErrors); n > 1 {
			msg = fmt.Sprintf("%s (and %d more like it)", msg, n-1)
		}
		return msg
	}
	return err.Error()
}
