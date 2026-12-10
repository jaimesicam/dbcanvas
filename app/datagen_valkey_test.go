package main

import (
	"strings"
	"testing"
	"time"
)

func TestValkeyCommands(t *testing.T) {
	now := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	for _, typ := range []string{"string", "hash", "list", "set", "zset"} {
		cfg := dgValkeyConfig{KeyPattern: "lab:" + typ + ":{n}", Count: 10, Type: typ, TTLMin: 60, TTLMax: 120, MinLen: 2, MaxLen: 4}
		if err := cfg.validate(); err != nil {
			t.Fatal(err)
		}
		r := newRandSrc(1)
		cmds := cfg.valkeyCommands(r, 4, now)
		key := "lab:" + typ + ":5"
		switch typ {
		case "string":
			if len(cmds) != 1 || cmds[0][0] != "SET" || cmds[0][1] != key || cmds[0][3] != "EX" {
				t.Fatalf("%s: %v", typ, cmds)
			}
		default:
			last := cmds[len(cmds)-1]
			if cmds[0][0] != "DEL" || last[0] != "EXPIRE" || cmds[1][1] != key {
				t.Fatalf("%s: %v", typ, cmds)
			}
			if typ == "hash" && len(cmds[1]) != 2+2*5 {
				t.Fatalf("hash: %v", cmds[1])
			}
			if (typ == "list" || typ == "set") && (len(cmds[1]) < 4 || len(cmds[1]) > 6) {
				t.Fatalf("%s members: %v", typ, cmds[1])
			}
			if typ == "zset" && (len(cmds[1])-2)%2 != 0 {
				t.Fatalf("zset: %v", cmds[1])
			}
		}
	}
	bad := []dgValkeyConfig{{KeyPattern: "", Count: 1}, {KeyPattern: "k", Count: 0}, {KeyPattern: "k", Count: 1, Type: "stream"},
		{KeyPattern: "k", Count: 1, Value: "planet"}, {KeyPattern: "k", Count: 1, TTLMin: 10, TTLMax: 5}, {KeyPattern: "k", Count: 1, DB: 16}}
	for _, b := range bad {
		if err := b.validate(); err == nil {
			t.Errorf("accepted %+v", b)
		}
	}
	cfg := dgValkeyConfig{KeyPattern: "s:{uuid}:{word}:{int}", Count: 1, Type: "string", Value: "bytes", Size: 32}
	cfg.validate()
	c := cfg.valkeyCommands(newRandSrc(2), 0, now)[0]
	if strings.Contains(c[1], "{") || len(c[2]) != 32 {
		t.Fatalf("%v", c)
	}
	z := dgValkeyConfig{KeyPattern: "z:{n}", Count: 1, Type: "zset", MinLen: 80, MaxLen: 80}
	z.validate()
	zc := z.valkeyCommands(newRandSrc(9), 0, now)[1]
	members := map[string]bool{}
	for k := 3; k < len(zc); k += 2 {
		members[zc[k]] = true
	}
	if len(members) != 80 {
		t.Errorf("zset of 80 has %d distinct members", len(members))
	}
	h := dgValkeyConfig{KeyPattern: "u:{n}", Count: 1, Type: "hash", Fields: []dgValkeyField{{"name", "fullname"}, {"email", "email"}}}
	h.validate()
	hc := h.valkeyCommands(newRandSrc(5), 0, now)[1]
	first := strings.ToLower(strings.Fields(hc[3])[0])
	if !strings.HasPrefix(hc[5], strings.ReplaceAll(first, "'", "")) {
		t.Errorf("name %q and email %q are not one person", hc[3], hc[5])
	}
	if got := valkeyCommandText([]string{"SET", "k", "a b"}); got != `SET k "a b"` {
		t.Fatal(got)
	}
}
