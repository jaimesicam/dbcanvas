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

// The checks for MongoDB, each a database command as JSON. Those marked were run on a replica
// set of MongoDB 8.0; the balancer and chunks need a sharded cluster, which was not at hand.

func dexMG(text string) []dexCheckStmt {
	return []dexCheckStmt{{Text: text, Verified: []string{"MongoDB 8.0"}}}
}

const dexMGMaxCollections = 200

var dexChecksMongoDB = []dexCheck{
	{ID: "mongodb-running-now", Engine: dexMongoDB, Category: "Operations and locks", Title: "Operations running now", Answers: "What is the server working on, longest first?", DB: "admin",
		Stmts: dexMG(`{"aggregate": 1, "pipeline": [{"$currentOp": {"allUsers": true}}, {"$match": {"active": true, "op": {"$ne": "none"}, "ns": {"$nin": ["", "admin.$cmd.aggregate", "local.oplog.rs"]}}},
  {"$project": {"_id": 0, "opid": 1, "seconds": "$secs_running", "op": 1, "ns": 1, "planSummary": 1, "waitingForLock": 1, "numYields": 1, "client": 1, "appName": 1, "command": 1}}, {"$sort": {"seconds": -1}}, {"$limit": 100}], "cursor": {}}`),
		Cols: dexCheckCols("planSummary", "COLLSCAN reads the whole collection; IXSCAN uses the index named after it.", "waitingForLock", "true: it is held up by another operation."),
		Look: dexCheckLooks("seconds > 30", "Running for {seconds} s.", "waitingForLock = true", "Waiting for a lock.", "planSummary ~ COLLSCAN", "Reads all of {ns}: no index fits its filter.")},
	{ID: "mongodb-open-transactions", Engine: dexMongoDB, Category: "Operations and locks", Title: "Open transactions", Answers: "Which multi-document transactions are open, and for how long?", DB: "admin",
		Stmts: dexMG(`{"aggregate": 1, "pipeline": [{"$currentOp": {"allUsers": true, "idleSessions": true}}, {"$match": {"transaction.timeOpenMicros": {"$exists": true}}},
  {"$project": {"_id": 0, "seconds": {"$divide": ["$transaction.timeOpenMicros", 1000000]}, "idle_seconds": {"$divide": ["$transaction.timeInactiveMicros", 1000000]}, "active": 1, "client": 1, "appName": 1, "started": "$transaction.startWallClockTime"}}, {"$sort": {"seconds": -1}}], "cursor": {}}`),
		Cols: dexCheckCols("idle_seconds", "Time in which it ran nothing."),
		Look: dexCheckLooks("seconds > 10", "Open for {seconds} s. The server ends it at transactionLifetimeLimitSeconds (60 unless changed).")},
	{ID: "mongodb-connections", Engine: dexMongoDB, Category: "Operations and locks", Title: "Connections and queues", Answers: "How many clients are connected, and do operations queue?", DB: "admin",
		Stmts: dexMG(`{"serverStatus": 1}`), Fields: []string{"connected=connections.current", "available=connections.available", "active=connections.active", "readers_waiting=globalLock.currentQueue.readers", "writers_waiting=globalLock.currentQueue.writers", "uptime_seconds=uptime"},
		Cols: dexCheckCols("available", "How many more it would accept.", "readers_waiting", "Operations that wait for a lock."),
		Look: dexCheckLooks("available < 100", "Only {available} more connections fit.", "writers_waiting > 0", "{writers_waiting} writes are queued.")},
	{ID: "mongodb-cache", Engine: dexMongoDB, Category: "Memory", Title: "WiredTiger cache", Answers: "Does the data in use fit in the cache, and can writes keep up?", DB: "admin",
		Stmts: dexMG(`{"serverStatus": 1}`), Fields: []string{"used_bytes=wiredTiger.cache.bytes currently in the cache", "allowed_bytes=wiredTiger.cache.maximum bytes configured", "dirty_bytes=wiredTiger.cache.tracked dirty bytes in the cache",
			"pages_read=wiredTiger.cache.pages read into cache", "pages_written=wiredTiger.cache.pages written from cache", "evicted_by_clients=wiredTiger.cache.pages evicted by application threads"},
		Cols: dexCheckCols("dirty_bytes", "Changed and not yet written. Clients are made to help from 20 % of the cache.", "evicted_by_clients", "Pages an operation had to clear itself before it could go on."),
		Look: dexCheckLooks("evicted_by_clients > 0", "Operations had to clear {evicted_by_clients} pages themselves: the cache is under pressure, or was.")},
	{ID: "mongodb-replica-set", Engine: dexMongoDB, Category: "Replication and sharding", Title: "Replica set members", Answers: "Is every member up, and how far behind is each?", DB: "admin",
		Stmts: dexMG(`{"replSetGetStatus": 1}`), Path: "members", Fields: []string{"member=name", "state=stateStr", "health=health", "applied_at=optimeDate", "syncs_from=syncSourceHost", "ping_ms=pingMs", "uptime_seconds=uptime", "message=lastHeartbeatMessage"},
		Cols: dexCheckCols("applied_at", "The time of the newest change it has. The difference to the primary's is its lag."),
		Look: dexCheckLooks("health = 0", "{member} cannot be reached: {message}", "state = RECOVERING", "{member} is catching up and answers no reads.", "state = STARTUP2", "{member} is copying the data.")},
	{ID: "mongodb-oplog", Engine: dexMongoDB, Category: "Replication and sharding", Title: "Oplog window", Answers: "How long can a member be away and still catch up?", DB: "local", Run: dexMongoOplog,
		Stmts: dexMG(`{"find": "oplog.rs", "sort": {"$natural": 1}, "limit": 1, "projection": {"ts": 1}}`),
		Cols:  dexCheckCols("hours", "From the oldest change kept to the newest. A member away for longer has to copy everything again."),
		Look:  dexCheckLooks("hours < 24", "The oplog holds {hours} hours.")},
	{ID: "mongodb-flow", Engine: dexMongoDB, Category: "Replication and sharding", Title: "Flow control", Answers: "Is the primary slowing writes down for a member that lags?", DB: "admin",
		Stmts: dexMG(`{"serverStatus": 1}`), Fields: []string{"enabled=flowControl.enabled", "lagged_now=flowControl.isLagged", "times_lagged=flowControl.isLaggedCount", "target_rate=flowControl.targetRateLimit", "waited_microseconds=flowControl.timeAcquiringMicros"},
		Look: dexCheckLooks("lagged_now = true", "Writes are being slowed down: the majority is behind.")},
	{ID: "mongodb-balancer", Engine: dexMongoDB, Category: "Replication and sharding", Title: "Balancer", Answers: "Is the balancer on, and is it moving data?", DB: "admin",
		Stmts: []dexCheckStmt{{Text: `{"balancerStatus": 1}`}}, Fields: []string{"mode=mode", "running=inBalancerRound", "rounds=numBalancerRounds"}, Cols: dexCheckCols("mode", "full is on. Only a mongos can answer."),
		Look: dexCheckLooks("mode = off", "The balancer is off: data stays where it is.")},
	{ID: "mongodb-chunks", Engine: dexMongoDB, Category: "Replication and sharding", Title: "Chunks by shard", Answers: "How are the ranges spread over the shards?", DB: "config",
		Stmts: []dexCheckStmt{{Text: `{"aggregate": "chunks", "pipeline": [{"$group": {"_id": "$shard", "chunks": {"$sum": 1}, "jumbo": {"$sum": {"$cond": ["$jumbo", 1, 0]}}}}, {"$project": {"_id": 0, "shard": "$_id", "chunks": 1, "jumbo": 1}}, {"$sort": {"chunks": -1}}], "cursor": {}}`}},
		Cols:  dexCheckCols("chunks", "Ranges of the shard key. From 6.0 the balancer goes by data size, so equal counts are not the aim.", "jumbo", "Ranges too large to move."),
		Look:  dexCheckLooks("jumbo > 0", "{jumbo} chunks on {shard} cannot be moved: too many documents have the same shard key.")},
	{ID: "mongodb-collections", Engine: dexMongoDB, Category: "Collections and indexes", Title: "Collections by size", Answers: "What takes the space in this database?", Run: dexMongoCollections,
		Stmts: dexMG(`{"aggregate": "<each collection>", "pipeline": [{"$collStats": {"storageStats": {}}}], "cursor": {}}`),
		Cols:  dexCheckCols("data_mb", "Before compression.", "storage_mb", "On disk, compressed.", "reusable_mb", "Free room inside the file."),
		Look:  dexCheckLooks("average_kb > 1024", "Documents of {collection} average {average_kb} kB.")},
	{ID: "mongodb-index-use", Engine: dexMongoDB, Category: "Collections and indexes", Title: "Index use", Answers: "Which indexes has nothing used since the server started?", Run: dexMongoIndexUse,
		Stmts: dexMG(`{"aggregate": "<each collection>", "pipeline": [{"$indexStats": {}}], "cursor": {}}`),
		Cols:  dexCheckCols("uses", "On this member only, since it started or the index was made."),
		Look:  dexCheckLooks("uses = 0 and index_name != _id_", "{index_name} on {collection} has not been used since {since}."),
		Group: "Unused index", Why: "Every write keeps every index, and each takes room in the cache. The count is this member's only: look at the others before you act. A TTL or a unique index does its work without being counted.",
		Fix: func(r dexCheckRow) string {
			return fmt.Sprintf("db.getCollection(%q).hideIndex(%q)", r["collection"], r["index_name"])
		},
		FixNote: "Hiding it first shows what misses it, and unhideIndex brings it back at once. When nothing does, dropIndex."},
	{ID: "mongodb-large-documents", Engine: dexMongoDB, Category: "Collections and indexes", Title: "Largest documents, sampled", Answers: "Do documents get near the 16 MB limit?", Run: dexMongoLargeDocs,
		Stmts: dexMG(`{"aggregate": "<each collection>", "pipeline": [{"$sample": {"size": 500}}, {"$project": {"kb": {"$divide": [{"$bsonSize": "$$ROOT"}, 1024]}}}, {"$sort": {"kb": -1}}, {"$limit": 1}], "cursor": {}}`),
		Cols:  dexCheckCols("kb", "The largest of 500 documents picked at random. A larger one may exist."),
		Look:  dexCheckLooks("kb > 1024", "A document of {collection} takes {kb} kB."),
		Group: "Large document", Why: "A document is read, sent and written whole, and cannot pass 16 MB. The usual reason is an array that only grows.",
		Fix: func(r dexCheckRow) string {
			return fmt.Sprintf("db.getCollection(%q).find({ $expr: { $gt: [{ $bsonSize: \"$$ROOT\" }, 1048576] } }, { _id: 1 })", r["collection"])
		},
		FixNote: "This only lists them, and reads the whole collection. The change itself belongs in the application: move the growing part to documents of its own."},
	{ID: "mongodb-profiler", Engine: dexMongoDB, Category: "Collections and indexes", Title: "Slowest operations, from the profiler", Answers: "Which recorded operations took the most time?",
		Stmts: dexMG(`{"aggregate": "system.profile", "pipeline": [{"$match": {"op": {"$in": ["query", "command", "update", "remove", "insert", "getmore"]}}}, {"$group": {"_id": {"ns": "$ns", "op": "$op", "plan": "$planSummary"}, "runs": {"$sum": 1}, "total_ms": {"$sum": "$millis"}, "longest_ms": {"$max": "$millis"}, "examined": {"$sum": "$docsExamined"}, "returned": {"$sum": "$nreturned"}}},
  {"$project": {"_id": 0, "ns": "$_id.ns", "op": "$_id.op", "plan": "$_id.plan", "runs": 1, "total_ms": 1, "longest_ms": 1, "examined": 1, "returned": 1}}, {"$sort": {"total_ms": -1}}, {"$limit": 50}], "cursor": {}}`),
		Cols:  dexCheckCols("plan", "COLLSCAN reads the whole collection.", "runs", "Recorded ones. Nothing is recorded in a database whose profiler is off, which it is unless turned on."),
		Look:  dexCheckLooks("plan ~ COLLSCAN", "{runs} recorded runs read all of {ns}."),
		Group: "Reads without an index", Why: "The profiler recorded operations that read the whole collection, because no index fits their filter.",
		Fix: func(r dexCheckRow) string {
			return fmt.Sprintf("db.system.profile.find({ ns: %q, planSummary: /COLLSCAN/ }).sort({ millis: -1 }).limit(5)", r["ns"])
		},
		FixNote: "This shows the operations themselves. The fields they filter by, then the ones they sort by, are what the index needs."},
	{ID: "mongodb-start-options", Engine: dexMongoDB, Category: "Settings", Title: "Settings given at start", Answers: "What was set in the configuration file or on the command line?", DB: "admin",
		Stmts: dexMG(`{"getCmdLineOpts": 1}`), Fields: []string{"net=parsed.net", "storage=parsed.storage", "replication=parsed.replication", "sharding=parsed.sharding", "security=parsed.security", "operationProfiling=parsed.operationProfiling", "systemLog=parsed.systemLog", "setParameter=parsed.setParameter"},
		Cols: dexCheckCols("setParameter", "Server parameters set at start. What was changed since is not here.")},
}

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
		if r["type"] != "collection" || strings.HasPrefix(r["name"], "system.") {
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
