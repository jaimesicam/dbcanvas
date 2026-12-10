package main

// datagen_valkey_run.go — the Valkey job: the commands datagen_valkey.go makes, pipelined to
// a standalone Valkey node over the stack network with the Explorer's RESP client
// (dbexplorer_valkey.go), one connection per worker. A Valkey cluster is not a target: its
// keys hash to slots on other nodes, and a plain connection would be redirected.

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type dgValkeyTarget struct {
	addr, pass string
	dial       dialFunc
}

// valkeyTarget resolves a standalone Valkey node of the stack, as the Explorer reaches it.
func (a *App) valkeyTarget(ctx context.Context, st Stack, nid string) (dgValkeyTarget, bool) {
	for _, t := range a.dexStackTargets(ctx, st) {
		if t.Conn.NodeID != nid || t.Conn.Engine != dexValkey || t.Conn.Kind != "valkey" {
			continue
		}
		addr, err := a.dexNodeAddr(ctx, t)
		if err != nil {
			return dgValkeyTarget{}, false
		}
		return dgValkeyTarget{addr: addr, pass: t.Pass, dial: a.stackNodeDial(st.ID, t.ContainerID)}, true
	}
	return dgValkeyTarget{}, false
}

// valkeyConnections are the stack's standalone Valkey nodes, for the connection picker.
func (a *App) valkeyConnections(ctx context.Context, st Stack, dex []dexTarget) []dgConnection {
	var out []dgConnection
	for _, t := range dex {
		if t.Conn.Engine == dexValkey && t.Conn.Kind == "valkey" && t.Conn.NodeID != "" {
			out = append(out, dgConnection{StackID: st.ID, StackName: st.Name, NodeID: t.Conn.NodeID,
				Label: t.Conn.Label, Engine: dexValkey, Type: t.Conn.Kind})
		}
	}
	return out
}

// pipeline sends commands and reads one reply each; it returns how many were errors and
// the first error's text.
func (r *dexRESPConn) pipeline(ctx context.Context, cmds [][]string) (int, string, error) {
	r.c.SetDeadline(time.Now().Add(2 * time.Minute))
	w := bufio.NewWriterSize(r.c, 256<<10)
	for _, c := range cmds {
		fmt.Fprintf(w, "*%d\r\n", len(c))
		for _, a := range c {
			fmt.Fprintf(w, "$%d\r\n%s\r\n", len(a), a)
		}
	}
	if err := w.Flush(); err != nil {
		return 0, "", err
	}
	bad, first := 0, ""
	for range cmds {
		v, err := r.read(0)
		if err != nil {
			return bad, first, err
		}
		if v.Kind == dexRESPError {
			if bad == 0 {
				first = v.Str
			}
			bad++
		}
	}
	return bad, first, nil
}

func (a *App) loadValkeyNode(w http.ResponseWriter, r *http.Request) (Stack, dgValkeyTarget, dgValkeyConfig, bool) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return st, dgValkeyTarget{}, dgValkeyConfig{}, false
	}
	t, ok := a.valkeyTarget(r.Context(), st, r.PathValue("nid"))
	if !ok {
		writeErr(w, http.StatusConflict, "node is not a running standalone Valkey node")
		return st, t, dgValkeyConfig{}, false
	}
	var cfg dgValkeyConfig
	if err := decode(r, &cfg); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return st, t, cfg, false
	}
	if err := cfg.validate(); err != nil {
		writeDGErr(w, err)
		return st, t, cfg, false
	}
	return st, t, cfg, true
}

// handleValkeyPreview shows the first keys' commands, and how many keys the database holds.
func (a *App) handleValkeyPreview(w http.ResponseWriter, r *http.Request) {
	_, t, cfg, ok := a.loadValkeyNode(w, r)
	if !ok {
		return
	}
	var cmds []string
	for i := int64(0); i < min64(5, cfg.Count); i++ {
		// As the job draws them: each key from its own seed (with seed 0, a random one).
		for _, c := range cfg.valkeyCommands(newRandSrc(mixSeed(cfg.Seed, i)), i, time.Now().UTC()) {
			cmds = append(cmds, valkeyCommandText(c))
		}
	}
	out := map[string]any{"commands": cmds}
	if c, err := dexRESPDial(r.Context(), t.dial, t.addr, t.pass, cfg.DB); err == nil {
		if v, err := c.do(r.Context(), "DBSIZE"); err == nil && v.Kind == dexRESPInt {
			out["keysNow"] = v.Int
		}
		c.Close()
	} else {
		out["warning"] = "could not reach the node: " + err.Error()
	}
	writeJSON(w, http.StatusOK, out)
}

// handleValkeyGenerate starts a Valkey job.
func (a *App) handleValkeyGenerate(w http.ResponseWriter, r *http.Request) {
	st, t, cfg, ok := a.loadValkeyNode(w, r)
	if !ok {
		return
	}
	if cfg.Seed == 0 {
		cfg.Seed = time.Now().UnixNano() & (1<<53 - 1)
	}
	j, ctx := a.newJob(newJobID(), st, r.PathValue("nid"), dexValkey, "valkey", cfg)
	j.Database, j.Table, j.Total, j.Seed = "db"+strconv.Itoa(cfg.DB), cfg.KeyPattern, cfg.Count, cfg.Seed
	go a.runValkeyJob(ctx, t, cfg, j)
	writeJSON(w, http.StatusOK, map[string]any{"jobId": j.ID})
}

func (a *App) runValkeyJob(ctx context.Context, t dgValkeyTarget, cfg dgValkeyConfig, job *dgJob) {
	defer a.finishJob(job)
	defer func() {
		if rec := recover(); rec != nil {
			job.fail(fmt.Sprintf("internal error: %v", rec))
		}
	}()
	job.setPhase("writing keys")
	var next int64
	var mu sync.Mutex
	take := func() (int64, int64) {
		mu.Lock()
		defer mu.Unlock()
		if next >= cfg.Count {
			return 0, 0
		}
		n := min64(int64(cfg.Batch), cfg.Count-next)
		start := next
		next += n
		return start, n
	}
	now := time.Now().UTC()
	var wg sync.WaitGroup
	for k := 0; k < cfg.Threads; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := dexRESPDial(ctx, t.dial, t.addr, t.pass, cfg.DB)
			if err != nil {
				job.fail("connecting: " + err.Error())
				return
			}
			defer conn.Close()
			for ctx.Err() == nil && !job.isStopped() {
				start, n := take()
				if n == 0 {
					return
				}
				var cmds [][]string
				for i := start; i < start+n; i++ {
					// Each key from its own seed: the same seed gives the same keys.
					cmds = append(cmds, cfg.valkeyCommands(newRandSrc(mixSeed(cfg.Seed, i)), i, now)...)
				}
				bad, first, err := conn.pipeline(ctx, cmds)
				if err != nil {
					if ctx.Err() == nil {
						job.fail("writing: " + err.Error())
					}
					return
				}
				if bad > 0 {
					job.addErr(int64(bad), strings.TrimSpace(first), "")
				}
				atomic.AddInt64(&job.Inserted, n)
			}
		}()
	}
	wg.Wait()
	job.setPhase("")
}
