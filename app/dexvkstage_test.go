package main

import (
	"context"
	"strings"
	"testing"
)

func TestDexVKSlotAndMasters(t *testing.T) {
	for k, want := range map[string]int{"123456789": 12739, "foo": 12182, "{user1000}.following": 3443, "{user1000}.followers": 3443, "foo{}{bar}": 8363} {
		if got := dexVKSlot(k); got != want {
			t.Errorf("%s: %d, want %d", k, got, want)
		}
	}
	nodes := "b1 10.0.0.2:6379@16379,host-2 master - 0 1 2 connected 5461-10922\n" +
		"a1 10.0.0.1:6379@16379 myself,master - 0 0 1 connected 0-5460\n" +
		"c1 10.0.0.3:6379@16379 slave a1 0 1 1 connected\n" +
		"d1 10.0.0.4:6379@16379 master,fail - 0 1 1 connected 10923-16383\n" +
		"e1 10.0.0.5:6379@16379 master - 0 1 1 connected\n"
	if got := strings.Join(dexVKMasters(nodes), " "); got != "10.0.0.1:6379 10.0.0.2:6379" {
		t.Error(got)
	}
	n := map[int]int64{0: 1}
	dexVKKeyspace("# Keyspace\r\ndb0:keys=12,expires=0\r\ndb3:keys=2,expires=1\r\n", n)
	if n[0] != 13 || n[3] != 2 {
		t.Error(n)
	}
}

func TestDexVKStageLive(t *testing.T) {
	a, tg := dexLive(t, dexValkey)
	ctx := context.Background()
	s := dexLiveSession(t, a, tg, "0")
	run := func(cmd string) string {
		t.Helper()
		r := a.dexSessionQuery(ctx, s, dexQueryRequest{Command: cmd, Database: "0", Limit: 100})
		if r.Error != nil {
			t.Fatalf("%s: %v", cmd, r.Error)
		}
		var out []string
		for _, row := range r.Sets[len(r.Sets)-1].Rows {
			for _, v := range row {
				out = append(out, dexStr(v))
			}
		}
		return strings.Join(out, " ")
	}
	keys := "resstage:h resstage:l resstage:z resstage:s resstage:t resstage:x"
	run("DEL " + keys)
	defer run("DEL " + keys)
	run("HSET resstage:h a 1 b 2\nRPUSH resstage:l x y x z\nZADD resstage:z 1 m 2 n\nSADD resstage:s p q\nSET resstage:t old EX 1000\nXADD resstage:x 1-1 f v")
	st := func(key string, ch ...dexStageChange) dexStageResult {
		return a.dexStage(ctx, s, dexStageRequest{SessionID: s.ID, Database: "0", Object: key, Changes: ch})
	}
	ok := func(r dexStageResult) {
		t.Helper()
		if r.Error != nil || !r.Applied {
			t.Fatalf("%+v %v", r, r.Error)
		}
	}
	ok(st("resstage:h", dexStageChange{Op: "update", KeyType: "hash", Field: "a", Value: "it's"}, dexStageChange{Op: "delete", KeyType: "hash", Field: "b"}, dexStageChange{Op: "insert", KeyType: "hash", Field: "c", Value: "3"}))
	if got := run("HGETALL resstage:h"); got != "a it's c 3" {
		t.Fatal(got)
	}
	// Two elements of a list by their places as shown, one of two equal ones.
	ok(st("resstage:l", dexStageChange{Op: "delete", KeyType: "list", Index: 0, Was: "x"}, dexStageChange{Op: "delete", KeyType: "list", Index: 1, Was: "y"}, dexStageChange{Op: "update", KeyType: "list", Index: 3, Was: "z", Value: "Z"}))
	if got := run("LRANGE resstage:l 0 -1"); got != "0 x 1 Z" {
		t.Fatal(got)
	}
	if r := st("resstage:l", dexStageChange{Op: "update", KeyType: "list", Index: 0, Was: "other", Value: "q"}); r.Error == nil || r.Applied || r.Failed != 1 {
		t.Fatalf("an element that moved: %+v", r)
	}
	ok(st("resstage:z", dexStageChange{Op: "update", KeyType: "zset", Member: "m", Score: "9"}, dexStageChange{Op: "delete", KeyType: "zset", Member: "n"}))
	if got := run("ZRANGE resstage:z 0 -1 WITHSCORES"); !strings.Contains(got, "m") || !strings.Contains(got, "9") || strings.Contains(got, "n") {
		t.Fatal(got)
	}
	ok(st("resstage:s", dexStageChange{Op: "update", KeyType: "set", Was: "p", Member: "P"}, dexStageChange{Op: "insert", KeyType: "set", Member: "r"}))
	if got := run("SCARD resstage:s"); got != "3" {
		t.Fatal(got)
	}
	ok(st("resstage:t", dexStageChange{Op: "update", KeyType: "string", Value: "new"}))
	if got := run("TTL resstage:t"); got == "-1" || run("GET resstage:t") != "new" {
		t.Fatalf("the expiry was lost: %s", got)
	}
	ok(st("resstage:t", dexStageChange{Op: "ttl", KeyType: "string", TTL: -1}))
	if got := run("TTL resstage:t"); got != "-1" {
		t.Fatal(got)
	}
	ok(st("resstage:x", dexStageChange{Op: "insert", KeyType: "stream", Field: "g", Value: "w"}, dexStageChange{Op: "delete", KeyType: "stream", Member: "1-1"}))
	if got := run("XLEN resstage:x"); got != "1" {
		t.Fatal(got)
	}
	// Another type now: nothing is sent.
	if r := st("resstage:h", dexStageChange{Op: "insert", KeyType: "list", Value: "v"}); r.Error == nil || r.Applied {
		t.Fatalf("a wrong type: %+v", r)
	}
	// Inside the tab's own MULTI they wait for its EXEC.
	run("MULTI")
	r := st("resstage:h", dexStageChange{Op: "update", KeyType: "hash", Field: "a", Value: "later"})
	if !r.Applied || !r.Open || s.info().Tx.State != "multi" || s.info().Tx.Statements != 1 {
		t.Fatalf("in MULTI: %+v %v", r, r.Error)
	}
	run("EXEC")
	if got := run("HGET resstage:h a"); got != "later" {
		t.Fatal(got)
	}
	ok(st("resstage:t", dexStageChange{Op: "drop", KeyType: "string"}))
	if got := run("EXISTS resstage:t"); got != "0" {
		t.Fatal(got)
	}
	if r := st("resstage:t", dexStageChange{Op: "update", KeyType: "string", Value: "x"}); r.Error == nil {
		t.Fatal("a key that is gone was made again")
	}
	// What was changed or deleted by another client since it was read is not made again, unless a
	// change before it makes it.
	for _, ch := range []dexStageChange{{Op: "update", KeyType: "hash", Field: "gone", Value: "x"}, {Op: "delete", KeyType: "hash", Field: "gone"}, {Op: "update", KeyType: "set", Was: "gone", Member: "x"},
		{Op: "delete", KeyType: "zset", Member: "gone"}, {Op: "update", KeyType: "zset", Member: "gone", Score: "1"}, {Op: "delete", KeyType: "stream", Member: "9-9"}} {
		key := map[string]string{"hash": "resstage:h", "set": "resstage:s", "zset": "resstage:z", "stream": "resstage:x"}[ch.KeyType]
		if r := st(key, ch); r.Error == nil || r.Applied || r.Failed != 1 || !strings.Contains(r.Error.Message, "is no longer in the") {
			t.Fatalf("%+v: %+v %v", ch, r, r.Error)
		}
	}
	ok(st("resstage:h", dexStageChange{Op: "insert", KeyType: "hash", Field: "new", Value: "1"}, dexStageChange{Op: "update", KeyType: "hash", Field: "new", Value: "2"}))
	if got := run("HGET resstage:h new"); got != "2" {
		t.Fatal(got)
	}
	// The ones that failed inside the EXEC are named, not just the first of them.
	r = st("resstage:h", dexStageChange{Op: "update", KeyType: "hash", Field: "a", Value: "kept"}, dexStageChange{Op: "update", Key: "resstage:z", KeyType: "zset", Member: "m", Score: "x"}, dexStageChange{Op: "insert", Key: "resstage:z", KeyType: "zset", Member: "n", Score: "y"})
	if r.Error == nil || r.Kept != 1 || r.Failed != 2 || len(r.Left) != 2 || r.Left[0] != 2 || r.Left[1] != 3 || run("HGET resstage:h a") != "kept" {
		t.Fatalf("%+v %v", r, r.Error)
	}
	// A MULTI that is open in another database would take them there.
	run("SELECT 1\nMULTI")
	if r := st("resstage:h", dexStageChange{Op: "update", KeyType: "hash", Field: "a", Value: "lost"}); r.Error == nil || !strings.Contains(r.Error.Message, "is in database 1") {
		t.Fatalf("%+v", r)
	}
	run("DISCARD\nSELECT 0")
	if v := dexValkeyPreview([]string{"SET", "k", "a\nb"}); v != `SET k "a\nb"` {
		t.Error(v)
	}
	p := a.dexStage(ctx, s, dexStageRequest{SessionID: s.ID, Database: "0", Object: "resstage:l", Preview: true, Changes: []dexStageChange{{Op: "delete", KeyType: "list", Index: 0, Was: "x"}}})
	if p.Error != nil || !strings.Contains(p.Statements[0], "LSET resstage:l 0") || !strings.Contains(p.Statements[0], "LREM") || p.How != dexVKOnce {
		t.Fatalf("%+v", p)
	}
}
