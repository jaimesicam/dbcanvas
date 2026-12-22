package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// The checks for MongoDB that take more than one command (dexchecks/mongodb.yaml, "read").

const dexMGMaxCollections = 200

// dexMongoCmd runs one command and reads its documents.
func dexMongoCmd(ctx context.Context, ad dexAdapter, db string, cmd bson.D, fields ...string) (dexResultSet, error) {
	js, err := bson.MarshalExtJSON(cmd, false, false)
	if err != nil {
		return dexResultSet{}, err
	}
	req := dexQueryRequest{Database: db}
	req.Mongo.Operation, req.Mongo.Filter = "command", json.RawMessage(js)
	set, err := dexCheckQuery(ctx, ad, req)
	if err != nil {
		return set, err
	}
	return dexCheckMongoSet(set, "", fields)
}

// dexMongoEach runs a pipeline on each collection of a database, with its name in the first column.
// A collection that refuses (a view, one just dropped) is left out.
func dexMongoEach(ctx context.Context, ad dexAdapter, database string, pipeline bson.A, fields ...string) (dexResultSet, error) {
	if database == "" || database == "admin" {
		return dexResultSet{}, fmt.Errorf("pick a database first: this check goes over its collections")
	}
	names := []string{"collection"}
	for _, f := range fields {
		n, _, _ := strings.Cut(f, "=")
		names = append(names, n)
	}
	out := dexTableSet(names...)
	list, err := dexMongoCmd(ctx, ad, database, bson.D{{Key: "listCollections", Value: 1}, {Key: "nameOnly", Value: true}, {Key: "cursor", Value: bson.D{{Key: "batchSize", Value: dexMGMaxCollections}}}}, "name=name", "type=type")
	if err != nil {
		return out, err
	}
	var last error
	ok := false
	for i := range list.Rows {
		r := dexCheckRowOf(list, i)
		if only, _ := ctx.Value(dexNoteOnly{}).(string); r["type"] != "collection" || strings.HasPrefix(r["name"], "system.") || only != "" && r["name"] != only {
			continue
		}
		set, err := dexMongoCmd(ctx, ad, database, bson.D{{Key: "aggregate", Value: r["name"]}, {Key: "pipeline", Value: pipeline}, {Key: "cursor", Value: bson.D{}}}, fields...)
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if err != nil {
			last = err
			continue
		}
		ok = true
		for j := range set.Rows {
			row := make([]any, len(names))
			row[0] = r["name"]
			for k, c := range set.Columns {
				for n := 1; n < len(names); n++ {
					if names[n] == c.Name {
						row[n] = set.Rows[j][k]
						out.Columns[n].SemanticType = c.SemanticType
					}
				}
			}
			out.Rows = append(out.Rows, row)
		}
	}
	if !ok && last != nil {
		return out, last
	}
	out.Truncated = len(list.Rows) >= dexMGMaxCollections
	out.RowCount = len(out.Rows)
	return out, nil
}

func dexMongoCollections(ctx context.Context, ad dexAdapter, database string) (dexResultSet, error) {
	mb := func(f string) bson.D {
		return bson.D{{Key: "$round", Value: bson.A{bson.D{{Key: "$divide", Value: bson.A{"$storageStats." + f, 1048576}}}, 1}}}
	}
	return dexMongoEach(ctx, ad, database, bson.A{
		bson.D{{Key: "$collStats", Value: bson.D{{Key: "storageStats", Value: bson.D{}}}}},
		bson.D{{Key: "$project", Value: bson.D{{Key: "documents", Value: "$storageStats.count"}, {Key: "data_mb", Value: mb("size")}, {Key: "storage_mb", Value: mb("storageSize")},
			{Key: "index_mb", Value: mb("totalIndexSize")}, {Key: "reusable_mb", Value: mb("freeStorageSize")},
			{Key: "average_kb", Value: bson.D{{Key: "$round", Value: bson.A{bson.D{{Key: "$divide", Value: bson.A{"$storageStats.avgObjSize", 1024}}}, 1}}}}}}},
	}, "documents=documents", "data_mb=data_mb", "storage_mb=storage_mb", "index_mb=index_mb", "reusable_mb=reusable_mb", "average_kb=average_kb")
}

func dexMongoIndexUse(ctx context.Context, ad dexAdapter, database string) (dexResultSet, error) {
	return dexMongoEach(ctx, ad, database, bson.A{bson.D{{Key: "$indexStats", Value: bson.D{}}}},
		"index_name=name", "key=key", "uses=accesses.ops", "since=accesses.since", "host=host")
}

func dexMongoLargeDocs(ctx context.Context, ad dexAdapter, database string) (dexResultSet, error) {
	return dexMongoEach(ctx, ad, database, bson.A{
		bson.D{{Key: "$sample", Value: bson.D{{Key: "size", Value: 500}}}},
		bson.D{{Key: "$project", Value: bson.D{{Key: "kb", Value: bson.D{{Key: "$round", Value: bson.A{bson.D{{Key: "$divide", Value: bson.A{bson.D{{Key: "$bsonSize", Value: "$$ROOT"}}, 1024}}}, 1}}}}}}},
		bson.D{{Key: "$sort", Value: bson.D{{Key: "kb", Value: -1}}}}, bson.D{{Key: "$limit", Value: 1}},
	}, "kb=kb", "id=_id")
}

func dexMongoOplog(ctx context.Context, ad dexAdapter, database string) (dexResultSet, error) {
	var at [2]primitive.Timestamp
	for i, dir := range []int{1, -1} {
		set, err := dexMongoCmd(ctx, ad, "local", bson.D{{Key: "find", Value: "oplog.rs"}, {Key: "sort", Value: bson.D{{Key: "$natural", Value: dir}}}, {Key: "limit", Value: 1}, {Key: "projection", Value: bson.D{{Key: "ts", Value: 1}, {Key: "_id", Value: 0}}}})
		if err != nil {
			return dexResultSet{}, err
		}
		if len(set.Documents) == 0 {
			return dexResultSet{}, fmt.Errorf("there is no oplog here: this server is not a member of a replica set")
		}
		var d struct {
			TS primitive.Timestamp `bson:"ts"`
		}
		if err := bson.UnmarshalExtJSON(set.Documents[0], false, &d); err != nil {
			return dexResultSet{}, err
		}
		at[i] = d.TS
	}
	out := dexTableSet("oldest:datetime", "newest:datetime", "hours:number")
	fmtTS := func(t primitive.Timestamp) string {
		return time.Unix(int64(t.T), 0).UTC().Format("2006-01-02 15:04:05")
	}
	out.Rows = [][]any{{fmtTS(at[0]), fmtTS(at[1]), float64(int64(at[1].T-at[0].T)*10/3600) / 10}}
	out.RowCount = 1
	return out, nil
}
