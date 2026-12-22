package main

import (
	"context"
	"fmt"
	"strings"
)

// Database Explorer — a Valkey cluster as one thing. On the cluster's own connection a command for
// a key another shard owns is sent on to that shard, as valkey-cli -c does, and the result says
// which one answered. On one member's connection the redirect is shown as the error it is: that
// connection is for seeing what this member says.

// dexValkeyMax is how many redirects one command may take before it is an error.
const dexValkeyMax = 3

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
		if f[0] == "ASK" {
			_, _ = n.do(ctx, "ASKING")
		}
		r, err = n.do(ctx, args...)
		n.Close()
	}
	return r, from, err
}
