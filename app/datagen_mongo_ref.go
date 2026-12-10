package main

// datagen_mongo_ref.go — two MongoDB additions (F9). References: a field that takes its value
// from another collection of the same database (its _id by default), sampled before the job
// the way the SQL generator samples a foreign key's parents; a field named like customer_id or
// customerId holding ObjectIds gets it suggested when the collection exists. JSON Schema: a
// collection with a $jsonSchema validator is described by it — field order, types, required
// fields, enums, ranges and patterns — before anything is sampled, so the generated documents
// are ones the validator accepts.

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

const genMongoRef = "mongo_ref"

// mongoRefValues samples up to n values of field from a collection.
func mongoRefValues(ctx context.Context, db *mongo.Database, coll, field string, n int) ([]any, error) {
	if field == "" {
		field = "_id"
	}
	cur, err := db.Collection(coll).Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.D{{Key: field, Value: bson.D{{Key: "$exists", Value: true}}}}}},
		{{Key: "$sample", Value: bson.D{{Key: "size", Value: n}}}},
		{{Key: "$project", Value: bson.D{{Key: "v", Value: "$" + field}}}},
	})
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []any
	for cur.Next(ctx) {
		var d struct {
			V any `bson:"v"`
		}
		if err := cur.Decode(&d); err == nil && d.V != nil {
			out = append(out, d.V)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s has no documents with %s to refer to", coll, field)
	}
	return out, cur.Err()
}

var reRefName = regexp.MustCompile(`^(.+?)(?:_id|Id|ID)$`)

// mongoRefCollection is the collection a field's name points to (customer_id → customers), "" if none.
func mongoRefCollection(field string, colls map[string]bool, self string) string {
	m := reRefName.FindStringSubmatch(field)
	if m == nil {
		return ""
	}
	base := strings.ToLower(m[1])
	for _, c := range []string{base, base + "s", base + "es", strings.TrimSuffix(base, "y") + "ies"} {
		if colls[c] && c != self {
			return c
		}
	}
	return ""
}

// jsonSchemaFields describes a collection from its $jsonSchema validator.
func jsonSchemaFields(schema bson.D) []dgColumn {
	props, required := bson.D{}, map[string]bool{}
	for _, e := range schema {
		switch e.Key {
		case "properties":
			props, _ = e.Value.(bson.D)
		case "required":
			if a, ok := e.Value.(bson.A); ok {
				for _, v := range a {
					required[fmt.Sprint(v)] = true
				}
			}
		}
	}
	var out []dgColumn
	for _, p := range props {
		spec, ok := p.Value.(bson.D)
		if !ok {
			continue
		}
		c := jsonSchemaField(p.Key, spec)
		c.Nullable = c.Nullable || !required[p.Key]
		out = append(out, c)
	}
	return out
}

var jsonBSONTypes = map[string]string{"string": "string", "int": "int", "long": "long", "double": "double", "decimal": "decimal",
	"number": "double", "bool": "bool", "date": "date", "timestamp": "timestamp", "objectId": "objectId", "object": "object",
	"array": "array", "binData": "binData", "regex": "regex", "null": "null"}

func jsonSchemaField(name string, spec bson.D) dgColumn {
	c := dgColumn{Name: name, UDT: "string", Suggest: map[string]any{}}
	get := func(k string) any {
		for _, e := range spec {
			if e.Key == k {
				return e.Value
			}
		}
		return nil
	}
	var types []string
	switch t := get("bsonType").(type) {
	case string:
		types = []string{t}
	case bson.A:
		for _, x := range t {
			types = append(types, fmt.Sprint(x))
		}
	}
	if len(types) == 0 {
		if t, ok := get("type").(string); ok {
			types = []string{map[string]string{"integer": "long", "number": "double", "boolean": "bool"}[t]}
			if types[0] == "" {
				types[0] = t
			}
		}
	}
	for _, t := range types {
		if t == "null" {
			c.Nullable = true
		} else if u, ok := jsonBSONTypes[t]; ok {
			c.UDT = u
		}
	}
	c.DataType = c.UDT
	if e, ok := get("enum").(bson.A); ok && len(e) > 0 {
		var vals []string
		for _, v := range e {
			if v != nil {
				vals = append(vals, fmt.Sprint(v))
			}
		}
		c.Enum = vals
		if c.UDT == "string" {
			c.Suggest["values"] = strings.Join(vals, ", ")
		}
	}
	for _, k := range []string{"minimum", "maximum"} {
		if v := get(k); v != nil {
			c.Suggest[map[string]string{"minimum": "min", "maximum": "max"}[k]] = v
		}
	}
	if p, ok := get("pattern").(string); ok && c.UDT == "string" {
		c.Suggest["pattern"] = strings.TrimSuffix(strings.TrimPrefix(p, "^"), "$")
	}
	if n, ok := get("maxLength").(int32); ok {
		c.CharLen = int(n)
	}
	switch c.UDT {
	case "object":
		if sub, ok := get("properties").(bson.D); ok {
			c.Fields = jsonSchemaFields(append(bson.D{{Key: "properties", Value: sub}}, bson.E{Key: "required", Value: get("required")}))
		}
	case "array":
		if items, ok := get("items").(bson.D); ok {
			e := jsonSchemaField(name, items)
			c.Elem = &e
		}
		for _, k := range []string{"minItems", "maxItems"} {
			if v := get(k); v != nil {
				c.Suggest[map[string]string{"minItems": "minLen", "maxItems": "maxLen"}[k]] = v
			}
		}
	}
	fillMongoGen(&c)
	switch {
	case len(c.Enum) > 0 && c.UDT == "string":
		c.Generator = genOneOf
	case c.Suggest["pattern"] != nil:
		c.Generator = genPattern
	}
	if len(c.Suggest) == 0 {
		c.Suggest = nil
	}
	c.Note = "from the collection's JSON Schema"
	return c
}

// mongoValidatorSchema is a collection's $jsonSchema, when it has one.
func mongoValidatorSchema(ctx context.Context, db *mongo.Database, coll string) bson.D {
	cur, err := db.ListCollections(ctx, bson.D{{Key: "name", Value: coll}})
	if err != nil {
		return nil
	}
	defer cur.Close(ctx)
	for cur.Next(ctx) {
		var spec struct {
			Options struct {
				Validator bson.D `bson:"validator"`
			} `bson:"options"`
		}
		if cur.Decode(&spec) != nil {
			return nil
		}
		for _, e := range spec.Options.Validator {
			if e.Key == "$jsonSchema" {
				d, _ := e.Value.(bson.D)
				return d
			}
		}
	}
	return nil
}

// mergeSchemaFields puts the schema's fields first, then sampled fields it does not name.
func mergeSchemaFields(schema, sampled []dgColumn) []dgColumn {
	have := map[string]bool{}
	for _, c := range schema {
		have[c.Name] = true
	}
	out := append([]dgColumn{}, schema...)
	for _, c := range sampled {
		if !have[c.Name] {
			out = append(out, c)
		}
	}
	return out
}

// mongoRefKey is where a reference's sampled values ride in its options.
const mongoRefKey = "\x00refValues"

// mongoResolveRefs samples the values of every top-level reference field.
func (a *App) mongoResolveRefs(ctx context.Context, c dbConn, cfg dgGenConfig, gens []colGen) error {
	var refs []*colGen
	for i := range gens {
		if gens[i].gen == genMongoRef {
			refs = append(refs, &gens[i])
		}
	}
	if len(refs) == 0 {
		return nil
	}
	client, closer, err := a.mongoClientFor(ctx, c)
	if err != nil {
		return err
	}
	defer closer()
	n := cfg.FKSampleSize
	if n <= 0 {
		n = 500
	}
	for _, g := range refs {
		coll := strings.TrimSpace(g.optS("collection", ""))
		vals, err := mongoRefValues(ctx, client.Database(cfg.Database), coll, strings.TrimSpace(g.optS("field", "_id")), n)
		if err != nil {
			return inputErr("field %s: %v", g.col.Name, err)
		}
		if g.opts == nil {
			g.opts = map[string]any{}
		}
		g.opts[mongoRefKey] = vals
	}
	return nil
}
