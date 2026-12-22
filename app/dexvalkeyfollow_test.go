package main

import (
	"bufio"
	"context"
	"net"
	"strconv"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
)

// respServer answers every command with reply(command name).
func respServer(t *testing.T, reply func(string) string) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := &dexRESPConn{c: c, br: bufio.NewReader(c)}
				for {
					v, err := r.read(0)
					if err != nil {
						return
					}
					if _, err := c.Write([]byte(reply(strings.ToUpper(v.strs()[0])) + "\r\n")); err != nil {
						return
					}
				}
			}()
		}
	}()
	return l.Addr().String()
}

func TestDexValkeyFollow(t *testing.T) {
	asked := false
	owner := respServer(t, func(cmd string) string {
		asked = asked || cmd == "ASKING"
		return "+here"
	})
	for _, kind := range []string{"MOVED", "ASK"} {
		first := respServer(t, func(cmd string) string {
			if cmd == "GET" {
				return "-" + kind + " 15495 " + owner
			}
			return "+OK"
		})
		for _, cluster := range []bool{true, false} {
			v := &dexValkeyAdapter{addr: first, cluster: cluster}
			res, _ := v.Query(context.Background(), dexQueryRequest{Command: "GET a", Limit: 10})
			if cluster && (res.Error != nil || res.Sets[0].Message != "answered by "+owner) {
				t.Errorf("%s: %+v", kind, res)
			}
			if !cluster && (res.Error == nil || res.Error.Name != kind) {
				t.Errorf("%s on a member: %+v", kind, res)
			}
		}
	}
	if !asked {
		t.Error("ASK is followed with ASKING")
	}
}

// Completion on a cluster's own connection offers the keys of every shard; a member's, its own.
func TestDexValkeySuggestShards(t *testing.T) {
	bulk := func(s string) string { return "$" + strconv.Itoa(len(s)) + "\r\n" + s }
	shard := func(key, typ string, nodes *string) string {
		return respServer(t, func(cmd string) string {
			switch cmd {
			case "SCAN":
				return "*2\r\n" + bulk("0") + "\r\n*1\r\n" + bulk(key)
			case "TYPE":
				return "+" + typ
			case "CLUSTER":
				return bulk(*nodes)
			}
			return "+OK"
		})
	}
	nodes := ""
	one := shard("user:9", "hash", &nodes)
	two := shard("user:1", "string", &nodes)
	nodes = "a1 " + one + "@1 myself,master - 0 0 1 connected 0-8000\nb2 " + two + "@1 master - 0 0 2 connected 8001-16383"
	for _, cluster := range []bool{true, false} {
		got, cut, err := dexSuggest(context.Background(), &dexValkeyAdapter{addr: one, cluster: cluster}, dexValkey, dexSuggestAsk{What: "keys", Q: "user:"})
		names := ""
		for _, k := range got {
			names += k.Name + "=" + k.Detail + " "
		}
		want := "user:9=hash "
		if cluster {
			want = "user:1=string user:9=hash "
		}
		if err != nil || cut || names != want {
			t.Errorf("cluster %v: %q cut %v, %v", cluster, names, cut, err)
		}
	}
	// A shard that is down leaves the others' keys, and says there may be more.
	nodes = strings.Replace(nodes, two, "127.0.0.1:1", 1)
	got, cut, err := dexSuggest(context.Background(), &dexValkeyAdapter{addr: one, cluster: true}, dexValkey, dexSuggestAsk{What: "keys", Q: "user:"})
	if err != nil || !cut || len(got) != 1 {
		t.Errorf("%+v %v %v", got, cut, err)
	}
}

// A tab's command that another shard runs is watched and ended there.
func TestDexValkeyAway(t *testing.T) {
	bulk := func(s string) string { return "$" + strconv.Itoa(len(s)) + "\r\n" + s }
	running, unblocked := make(chan bool, 1), make(chan bool, 1)
	owner := respServer(t, func(cmd string) string {
		switch cmd {
		case "BLPOP":
			running <- true
			<-unblocked
			return "*-1"
		case "CLIENT": // ID, SETNAME, LIST and UNBLOCK alike: the list is read as text
			return bulk("id=7 name=dbcanvas-dex-abc cmd=blpop flags=b")
		}
		return "+OK"
	})
	first := respServer(t, func(cmd string) string {
		if cmd == "BLPOP" {
			return "-MOVED 1 " + owner
		}
		return "+OK"
	})
	ad := &dexValkeyAdapter{addr: first, cluster: true}
	c, derr := ad.conn(context.Background(), 0)
	if derr != nil {
		t.Fatal(derr)
	}
	c.name(context.Background(), dexOwnTag+"-abc")
	own := *ad
	own.pin = c
	s := &dexSession{ID: "abc", ad: &own}
	if at, id := dexVkAt(s, ad, "3"); at != ad || id != "3" {
		t.Error("before it runs", at.addr, id)
	}
	done := make(chan string)
	go func() {
		_, from, _ := dexValkeyDo(context.Background(), c, []string{"BLPOP", "jobs", "0"})
		done <- from
	}()
	<-running
	if at, id := dexVkAt(s, ad, "3"); at.addr != owner || !strings.HasPrefix(id, "id=7") || at.cluster {
		t.Error("while it runs", at.addr, id)
	}
	unblocked <- true
	if from := <-done; from != owner {
		t.Error(from)
	}
	if _, id := dexVkAt(s, ad, "3"); id != "3" {
		t.Error("after it ran", id)
	}
}

// The order of a sort is part of what a running statement means.
func TestMongoStatementOrder(t *testing.T) {
	sent := bson.D{{Key: "find", Value: "o"}, {Key: "sort", Value: bson.D{{Key: "status", Value: 1}, {Key: "_id", Value: -1}}}, {Key: "$db", Value: "d"}}
	m := bson.M{"find": "o", "sort": bson.M{"status": 1, "_id": -1}, "$db": "d"}
	if got := mongoStatement(m, sent); got != `find o {"sort":{"status":1,"_id":-1}}` {
		t.Error(got)
	}
	if got := mongoStatement(m, nil); got != `find o {"sort":{"_id":-1,"status":1}}` {
		t.Error(got)
	}
}
