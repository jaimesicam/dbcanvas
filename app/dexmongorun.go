package main

// A running MongoDB operation: its command as one that can be explained or opened in a tab, and the
// plan the server says it uses.

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// mongoOrdered is the key under which mongoCurrentOp keeps an operation's command with its fields
// in the order they were sent. A map loses it, and the order of a sort is part of what it means.
const mongoOrdered = "$ordered"

// mongoOpsOf decodes the operations of a currentOp reply.
func mongoOpsOf(raw []bson.Raw) ([]bson.M, error) {
	out := make([]bson.M, 0, len(raw))
	for _, r := range raw {
		var op bson.M
		if err := bson.Unmarshal(r, &op); err != nil {
			return nil, err
		}
		// A getMore says nothing by itself: the command that opened its cursor does.
		for _, at := range [][]string{{"cursor", "originatingCommand"}, {"originatingCommand"}, {"command"}} {
			v, err := r.LookupErr(at...)
			if err != nil {
				continue
			}
			d, ok := v.DocumentOK()
			if !ok {
				continue
			}
			if _, more := r.Lookup("command", "getMore").Int64OK(); at[0] != "command" && !more {
				continue
			}
			var cmd bson.D
			if bson.Unmarshal(d, &cmd) == nil && len(cmd) > 0 {
				op[mongoOrdered] = cmd
				break
			}
		}
		out = append(out, op)
	}
	return out, nil
}

// mongoOpCommand is what an operation runs, as a command of its own, and its database: without what
// a driver adds to each, and with an update or a delete written whole, which the server lists one
// change at a time. nil when the server gives too little of it.
func mongoOpCommand(op bson.M) (cmd bson.D, db string) {
	sent, _ := op[mongoOrdered].(bson.D)
	ns, _ := op["ns"].(string)
	db, coll, _ := strings.Cut(ns, ".")
	if s, ok := dexShGet(sent, "$db").(string); ok && s != "" {
		db = s
	}
	if len(sent) == 0 || dexShGet(sent, "$truncated") != nil {
		return nil, db
	}
	kind, _ := op["op"].(string)
	pick := func(keys ...string) bson.D {
		d := bson.D{}
		for _, k := range keys {
			if v := dexShGet(sent, k); v != nil {
				d = append(d, bson.E{Key: k, Value: v})
			}
		}
		return d
	}
	if dexShGet(sent, "q") != nil && coll != "" {
		switch kind {
		case "update":
			return bson.D{{Key: "update", Value: coll}, {Key: "updates", Value: bson.A{pick("q", "u", "c", "multi", "upsert", "collation", "arrayFilters", "hint")}}}, db
		case "remove", "delete":
			d := pick("q", "limit", "collation", "hint")
			if dexShGet(d, "limit") == nil {
				d = append(d, bson.E{Key: "limit", Value: int32(0)})
			}
			return bson.D{{Key: "delete", Value: coll}, {Key: "deletes", Value: bson.A{d}}}, db
		}
	}
	for _, e := range sent {
		if !mongoNoise[e.Key] && !mongoInternal[e.Key] {
			cmd = append(cmd, e)
		}
	}
	return cmd, db
}

// mongoInternal is what a router or a member adds to a command it passes on.
var mongoInternal = map[string]bool{"shardVersion": true, "databaseVersion": true, "fromMongos": true, "fromRouter": true, "needsMerge": true,
	"runtimeConstants": true, "mayBypassWriteBlocking": true, "maxTimeMSOpOnly": true, "clientOperationKey": true, "$replData": true,
	"$oplogQueryData": true, "$queryOptions": true, "apiDeprecationErrors": true, "stmtId": true, "stmtIds": true}

// mongoOpText is that command as extended JSON, "" when there is none.
func mongoOpText(op bson.M) string {
	cmd, _ := mongoOpCommand(op)
	if len(cmd) == 0 {
		return ""
	}
	js, err := bson.MarshalExtJSON(cmd, false, false)
	if err != nil || len(js) > 64<<10 {
		return ""
	}
	return dexMaskText("", string(js))
}

// dexMongoRunning reads one operation again. currentOp cuts a command over 1 KB; asked as an
// aggregation it gives the whole.
func dexMongoRunning(ctx context.Context, client *mongo.Client, id string) (bson.M, error) {
	var opid any = id // a mongos names it shard:number
	if n, err := strconv.ParseInt(id, 10, 64); err == nil {
		opid = n
	}
	cur, err := client.Database("admin").Aggregate(ctx, bson.A{
		bson.D{{Key: "$currentOp", Value: bson.D{{Key: "allUsers", Value: true}}}},
		bson.D{{Key: "$match", Value: bson.D{{Key: "opid", Value: opid}}}}})
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	if !cur.Next(ctx) {
		if err := cur.Err(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("that operation has ended")
	}
	ops, err := mongoOpsOf([]bson.Raw{cur.Current})
	if err != nil {
		return nil, err
	}
	return ops[0], nil
}

// dexMongoExplainRunning asks for the plan of a running operation: text is its command as Activity
// gave it (actSession.Doc), database where it runs. The operation goes on as it was.
func dexMongoExplainRunning(ctx context.Context, m *dexMongoAdapter, id, text, database string) (string, error) {
	database, _, _ = strings.Cut(database, ".")
	var cmd bson.D
	if strings.HasPrefix(strings.TrimSpace(text), "{") {
		if err := bson.UnmarshalExtJSON([]byte(text), false, &cmd); err != nil {
			return "", fmt.Errorf("its command could not be read: %w", err)
		}
	}
	if len(cmd) == 0 || cmd[0].Key == "$truncated" {
		if !dexMongoOpID.MatchString(id) || strings.HasPrefix(id, "lsid:") {
			return "", fmt.Errorf("this session runs nothing now, so there is no plan to ask for")
		}
		op, err := dexMongoRunning(ctx, m.client, id)
		if err != nil {
			return "", err
		}
		if cmd, database = mongoOpCommand(op); len(cmd) == 0 {
			return "", fmt.Errorf("the server gives only a part of this command, so there is no plan to ask for")
		}
	}
	if database == "" {
		return "", fmt.Errorf("the server does not say which database this runs in")
	}
	name := cmd[0].Key
	if !dexShExplainable[name] {
		return "", fmt.Errorf("MongoDB has a plan for find, aggregate, count, distinct, update, delete and findAndModify. This is %s", name)
	}
	if name == "aggregate" && dexShGet(cmd, "cursor") == nil {
		cmd = append(cmd, bson.E{Key: "cursor", Value: bson.D{}})
	}
	set, derr := m.explainCommand(ctx, database, cmd, "queryPlanner")
	if derr != nil {
		return "", derr
	}
	return string(set.Payload), nil
}

// mongoOpFigures puts the plan the server uses for an operation, and what it has read by it, on its
// session.
func mongoOpFigures(x *actSession, op bson.M) {
	x.Plan, _ = op["planSummary"].(string)
	for k, to := range map[string]**int64{"keysExamined": &x.Keys, "docsExamined": &x.Docs} {
		if n, ok := dexMongoNumber(op[k]); ok {
			*to = &n
		}
	}
	x.Doc = mongoOpText(op)
}
