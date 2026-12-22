package main

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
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
