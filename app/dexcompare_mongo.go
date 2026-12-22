package main

// Schema compare, MongoDB: collections and views with their options, and indexes. Fields are not
// compared: they are only what a sample happened to hold.

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
)

func dexMongoJSON(v any) string {
	b, err := bson.MarshalExtJSON(v, false, false)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func dexMongoRead(ctx context.Context, ad dexAdapter, s *dexCmpSide) error {
	m, ok := ad.(*dexMongoAdapter)
	if !ok {
		return fmt.Errorf("this connection cannot be compared")
	}
	db := m.client.Database(s.Database)
	filter := bson.D{}
	if s.only != "" {
		filter = bson.D{{Key: "name", Value: s.only}}
	}
	cur, err := db.ListCollections(ctx, filter)
	if err != nil {
		return dexMongoError(err, ctx)
	}
	defer cur.Close(ctx)
	for cur.Next(ctx) {
		var spec struct {
			Name    string `bson:"name"`
			Type    string `bson:"type"`
			Options bson.D `bson:"options"`
		}
		if err := cur.Decode(&spec); err != nil {
			return err
		}
		if strings.HasPrefix(spec.Name, "system.") {
			continue
		}
		if len(s.objs) >= s.most() {
			return fmt.Errorf("%s has more collections than the %d that are compared", s.Database, s.most())
		}
		def := "db.createCollection(" + strconv.Quote(spec.Name)
		if len(spec.Options) > 0 {
			def += ", " + dexMongoJSON(spec.Options)
		}
		def += ")"
		o := dexCmpObj{Kind: "collection", Name: spec.Name, Base: spec.Name, Def: def}
		if spec.Type == "view" {
			o.Kind, o.Norm = "view", def
			s.objs = append(s.objs, o)
			continue
		}
		for _, e := range spec.Options {
			d := dexMongoJSON(bson.D{e})
			o.Items = append(o.Items, dexCmpItem{Kind: "option", Name: e.Key, Def: d, Norm: d})
		}
		ix, err := db.Collection(spec.Name).Indexes().List(ctx)
		if err != nil {
			s.notes = append(s.notes, "On "+s.Connection+", the indexes of "+spec.Name+" could not be read: "+dexMongoError(err, ctx).Error())
			s.skip("index", spec.Name)
			s.objs = append(s.objs, o)
			continue
		}
		for ix.Next(ctx) {
			var raw bson.D
			if ix.Decode(&raw) != nil {
				continue
			}
			var key any
			name := ""
			opts := bson.D{}
			for _, e := range raw {
				switch e.Key {
				case "key":
					key = e.Value
				case "v", "ns":
				case "name":
					name, _ = e.Value.(string)
					opts = append(opts, e)
				default:
					opts = append(opts, e)
				}
			}
			if name == "_id_" {
				continue
			}
			bare := bson.D{}
			for _, e := range opts {
				if e.Key != "name" {
					bare = append(bare, e)
				}
			}
			d := dexMongoJSON(key) + ", " + dexMongoJSON(opts)
			o.Items = append(o.Items, dexCmpItem{Kind: "index", Name: name, Def: d, Norm: d,
				Parts: map[string]string{"body": dexMongoJSON(key) + dexMongoJSON(bare)}})
		}
		ix.Close(ctx)
		s.objs = append(s.objs, o)
	}
	s.notes = append(s.notes, "Fields are not compared, because MongoDB declares none. Sharding is not compared.")
	return cur.Err()
}

func dexMongoScript(from, to *dexCmpSide) []dexCmpStmt {
	out := []dexCmpStmt{{Object: to.Database, SQL: "use " + to.Database}}
	add := func(obj, sql, loses string) { out = append(out, dexCmpStmt{obj, sql + ";", loses}) }
	coll := func(n string) string { return "db.getCollection(" + strconv.Quote(n) + ")" }
	var views []*dexCmpObj
	for i := range from.objs {
		o := &from.objs[i]
		p := to.find(o.Kind, o.Name)
		if o.Kind == "view" {
			if p == nil || p.Norm != o.Norm {
				views = append(views, o)
				if p != nil {
					add(o.Name, coll(o.Name)+".drop()", "")
				}
			}
			continue
		}
		if p == nil {
			add(o.Name, o.Def, "")
			for _, it := range o.Items {
				if it.Kind == "index" {
					add(o.Name, coll(o.Name)+".createIndex("+it.Def+")", "")
				}
			}
			continue
		}
		for _, d := range dexCmpItems(o.Items, p.Items) {
			if d.State == dexCmpRenamed {
				continue
			}
			if d.Kind == "index" {
				if d.Right != "" {
					add(o.Name, coll(o.Name)+".dropIndex("+strconv.Quote(d.Name)+")", "")
				}
				if d.Left != "" {
					add(o.Name, coll(o.Name)+".createIndex("+d.Left+")", "")
				}
				continue
			}
			mod := ""
			switch d.Name {
			case "validator", "validationLevel", "validationAction", "expireAfterSeconds", "changeStreamPreAndPostImages":
				mod = strings.TrimSuffix(strings.TrimPrefix(d.Left, "{"), "}")
				if d.Left == "" {
					mod = map[string]string{"validator": `"validator": {}`, "validationLevel": `"validationLevel": "strict"`, "validationAction": `"validationAction": "error"`,
						"expireAfterSeconds": `"expireAfterSeconds": "off"`, "changeStreamPreAndPostImages": `"changeStreamPreAndPostImages": {"enabled": false}`}[d.Name]
				}
			}
			if mod == "" {
				out = append(out, dexCmpStmt{Object: o.Name, SQL: "// " + o.Name + ": " + d.Name + " is fixed when a collection is created."})
				continue
			}
			add(o.Name, "db.runCommand({ \"collMod\": "+strconv.Quote(o.Name)+", "+mod+" })", "")
		}
	}
	for _, v := range dexCmpViewOrder(views) {
		add(v.Name, v.Def, "")
	}
	for i := range to.objs {
		o := &to.objs[i]
		if from.find(o.Kind, o.Name) == nil {
			loses := ""
			if o.Kind == "collection" {
				loses = "the collection and its documents"
			}
			add(o.Name, coll(o.Name)+".drop()", loses)
		}
	}
	if len(out) == 1 {
		return nil
	}
	return out
}
