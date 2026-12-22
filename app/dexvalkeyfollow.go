package main

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// Database Explorer — a Valkey cluster as one thing. On the cluster's own connection a command for
// a key another shard owns is sent on to that shard, as valkey-cli -c does, and the result says
// which one answered. On one member's connection the redirect is shown as the error it is: that
// connection is for seeing what this member says.

// dexValkeyMax is how many redirects one command may take before it is an error.
const dexValkeyMax = 3

// dexVkAway is the shard a session's command was sent on to, and its connection's id there.
type dexVkAway struct{ addr, id string }

// dexVkAt is where a session's command is running: ad and id, or the shard it was sent on to.
func dexVkAt(s *dexSession, ad *dexValkeyAdapter, id string) (*dexValkeyAdapter, string) {
	own, ok := s.ad.(*dexValkeyAdapter)
	if !ok || own.pin == nil {
		return ad, id
	}
	at := own.pin.away.Load()
	if at == nil {
		return ad, id
	}
	n := *ad
	n.addr, n.cluster, n.pin = at.addr, false, nil
	return &n, at.id
}

// dexValkeyDo runs a command, following MOVED and ASK where the connection allows it. from is the
// address that answered, "" when it was the connection itself.
func dexValkeyDo(ctx context.Context, c *dexRESPConn, args []string) (r dexRESPValue, from string, err error) {
	r, err = c.do(ctx, args...)
	for i := 0; i < dexValkeyMax && err == nil && c.redial != nil && r.Kind == dexRESPError; i++ {
		// MOVED 15495 10.112.1.5:6379
		f := strings.Fields(r.Str)
		if len(f) != 3 || f[0] != "MOVED" && f[0] != "ASK" {
			return r, from, nil
		}
		n, derr := c.redial(ctx, f[2])
		if derr != nil {
			return r, from, fmt.Errorf("the key is on another shard (%s), which did not answer: %w", f[2], derr)
		}
		from = f[2]
		if strings.HasPrefix(c.tag, dexOwnTag+"-") { // a session's: what watches and ends it has to find it
			if v, err := n.do(ctx, "CLIENT", "ID"); err == nil && v.Kind != dexRESPError {
				c.away.Store(&dexVkAway{addr: f[2], id: v.text()})
			}
		}
		if f[0] == "ASK" {
			_, _ = n.do(ctx, "ASKING")
		}
		r, err = n.do(ctx, args...)
		c.away.Store(nil)
		n.Close()
	}
	return r, from, err
}

// ask is do, following the key to its shard on a cluster's connection.
func (r *dexRESPConn) ask(ctx context.Context, args ...string) (dexRESPValue, error) {
	v, _, err := dexValkeyDo(ctx, r, args)
	return v, err
}

// dexVKMasters reads the addresses of the shards that hold slots out of CLUSTER NODES, in the order
// of their ids, which does not change from one call to the next.
func dexVKMasters(nodes string) []string {
	lines := strings.Split(nodes, "\n")
	sort.Strings(lines)
	var out []string
	for _, ln := range lines {
		f := strings.Fields(ln)
		if len(f) < 9 {
			continue // a replica, or a shard without slots
		}
		flags := "," + f[2] + ","
		if !strings.Contains(flags, ",master,") || strings.Contains(flags, ",fail,") || strings.Contains(flags, ",noaddr,") {
			continue
		}
		addr, _, _ := strings.Cut(f[1], "@")
		out = append(out, addr)
	}
	return out
}

// dexVKEach runs fn on a connection to each shard of a cluster, or on c itself when the connection
// is one server. i is the shard's place, of n.
func dexVKEach(ctx context.Context, c *dexRESPConn, fn func(c *dexRESPConn, i, n int) error) error {
	var addrs []string
	if c.redial != nil {
		if r, err := c.do(ctx, "CLUSTER", "NODES"); err == nil && r.Kind != dexRESPError {
			addrs = dexVKMasters(r.text())
		}
	}
	if len(addrs) == 0 {
		return fn(c, 0, 1)
	}
	for i, addr := range addrs {
		n, err := c.redial(ctx, addr)
		if err != nil {
			return fmt.Errorf("the shard at %s did not answer: %w", addr, err)
		}
		err = fn(n, i, len(addrs))
		n.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
