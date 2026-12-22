package main

// Database Explorer — staged changes to Valkey keys: the commands they become, sent together as
// MULTI … EXEC. Valkey queues them and runs them with no other client in between, but it does not
// undo: a command that fails inside does not take the others back. So what can be known before is
// checked before, under WATCH: that each key is still there and of the same type, that the field,
// member or entry that is changed is still in it, and that a list element is still the one shown,
// since a list is changed by position.

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// dexVKStep is one staged change as commands. last ones are sent after every other change: taking
// an element out of a list moves the ones behind it.
type dexVKStep struct {
	key, typ    string
	cmds, last  [][]string
	index       int64
	was         string
	checkMember bool
	has         []string // asks for the element that is changed, which has to be there
	elem, makes string   // its name, and the one this change leaves behind
}

// dexVKSlot is the hash slot of a key: CRC16 of the key, or of what is between its first braces.
func dexVKSlot(key string) int {
	if i := strings.IndexByte(key, '{'); i >= 0 {
		if j := strings.IndexByte(key[i+1:], '}'); j > 0 {
			key = key[i+1 : i+1+j]
		}
	}
	var crc uint16
	for i := 0; i < len(key); i++ {
		crc ^= uint16(key[i]) << 8
		for b := 0; b < 8; b++ {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return int(crc % 16384)
}

// dexVKBuild writes one change as commands.
func dexVKBuild(key string, ch dexStageChange, mark string) (dexVKStep, string) {
	st := dexVKStep{key: key, typ: ch.KeyType, index: ch.Index, was: ch.Was}
	if ch.Key != "" {
		st.key = ch.Key
	}
	if st.key == "" {
		return st, "a key is required"
	}
	put := func(args ...string) (dexVKStep, string) { st.cmds = [][]string{args}; return st, "" }
	req := dexMutateRequest{Op: ch.Op, Key: st.key, KeyType: ch.KeyType, Field: ch.Field, Value: ch.Value, Member: ch.Member, Score: ch.Score, Index: ch.Index, TTL: ch.TTL}
	switch ch.KeyType {
	case "hash":
		st.has, st.elem, st.makes = []string{"HEXISTS", st.key, ch.Field}, ch.Field, ch.Field
	case "set":
		st.elem, st.makes = ch.Member, ch.Member
		if ch.Op == "update" {
			st.elem = ch.Was
		}
		st.has = []string{"SISMEMBER", st.key, st.elem}
	case "zset":
		st.has, st.elem, st.makes = []string{"ZSCORE", st.key, ch.Member}, ch.Member, ch.Member
	case "stream":
		st.has, st.elem = []string{"XRANGE", st.key, ch.Member, ch.Member}, ch.Member
	}
	if ch.Op != "update" && ch.Op != "delete" {
		st.has = nil
	}
	switch ch.Op + " " + ch.KeyType {
	case "update set":
		st.cmds = [][]string{{"SREM", st.key, ch.Was}, {"SADD", st.key, ch.Member}}
		return st, ""
	case "update list":
		st.checkMember = true
	case "delete list":
		st.checkMember = true
		st.cmds = [][]string{{"LSET", st.key, strconv.FormatInt(ch.Index, 10), mark}}
		st.last = [][]string{{"LREM", st.key, "1", mark}}
		return st, ""
	case "delete hash", "delete set", "delete zset":
		req.Op = "remove-field"
	case "delete stream":
		return put("XDEL", st.key, ch.Member)
	case "insert stream":
		if ch.Field == "" {
			return st, "a stream entry needs a field"
		}
		return put("XADD", st.key, "*", ch.Field, ch.Value)
	case "update stream":
		return st, "an entry of a stream cannot be changed: add a new one and delete this one"
	}
	switch ch.Op {
	case "ttl", "insert", "update":
	case "delete": // a string's one row is the key
	case "drop":
		return put("UNLINK", st.key)
	default:
		return st, "unsupported operation " + strconv.Quote(ch.Op)
	}
	args, why := dexVKArgs(req)
	if why != "" {
		return st, why
	}
	return put(args...)
}

const dexVKOnce = "Sent together as MULTI … EXEC, so no other client sees a part of them. Valkey does not undo: a command that fails inside does not take the others back."

func (a *App) dexStageValkey(ctx context.Context, s *dexSession, req dexStageRequest, out dexStageResult) dexStageResult {
	fail := func(i int, f string, args ...any) dexStageResult {
		out.Failed, out.Error = i, dexStageErr(dexValkey, "DBX_EDIT", fmt.Sprintf(f, args...))
		return out
	}
	v, ok := s.ad.(*dexValkeyAdapter)
	if !ok {
		return fail(0, "this session cannot be used for changes")
	}
	mark := "dbcanvas-deleted-" + randHex(8)
	type group struct {
		slot  int
		steps []int
	}
	var groups []*group
	steps := make([]dexVKStep, len(req.Changes))
	for i, ch := range req.Changes {
		st, why := dexVKBuild(req.Object, ch, mark)
		if why != "" {
			return fail(i+1, "%s", why)
		}
		steps[i] = st
		slot := 0
		if v.cluster {
			slot = dexVKSlot(st.key)
		}
		var g *group
		for _, x := range groups {
			if x.slot == slot {
				g = x
			}
		}
		if g == nil {
			g = &group{slot: slot}
			groups = append(groups, g)
		}
		g.steps = append(g.steps, i)
		var lines []string
		for _, c := range append(append([][]string{}, st.cmds...), st.last...) {
			lines = append(lines, dexValkeyPreview(c))
		}
		out.Statements = append(out.Statements, strings.Join(lines, "\n"))
	}
	open := s.info().Tx.State == "multi"
	out.How = dexVKOnce
	switch {
	case open:
		out.How = "They join the MULTI this tab has open, and run when you send EXEC."
	case len(groups) > 1:
		out.How = fmt.Sprintf("The keys are in %d hash slots, and a cluster has no transaction across slots: one MULTI … EXEC is sent for each, in this order. One that fails does not undo the ones before it.", len(groups))
	}
	if req.Preview {
		return out
	}
	db, _ := strconv.Atoi(req.Database)
	if open {
		if v.cluster && len(groups) > 1 {
			return fail(0, "the keys are in %d hash slots, and Valkey refuses an EXEC whose keys are in more than one. Send EXEC or DISCARD first, and the changes are applied on their own", len(groups))
		}
	}
	res := a.dexSessionHold(ctx, s, dexQueryRequest{Command: fmt.Sprintf("# %d staged changes to %s", len(req.Changes), req.Object)}, func(run context.Context, _ dexQueryRequest) (dexResult, error) {
		if now := s.info().Tx.State == "multi"; now != open {
			return dexResult{}, dexStageErr(dexValkey, "DBX_EDIT", "the MULTI of this tab was opened or ended meanwhile: review the changes again")
		}
		base, derr := v.conn(run, db)
		if derr != nil {
			return dexResult{}, derr
		}
		defer base.Close()
		if open { // the database is the connection's, and a SELECT may have been typed there
			s.mu.Lock()
			id, at := s.serverID, firstNonEmpty(s.vkDB, strconv.Itoa(v.pinDB))
			s.mu.Unlock()
			if r, err := base.do(run, "CLIENT", "LIST"); err == nil && r.Kind != dexRESPError {
				for _, m := range dexValkeyClients(r.text()) {
					if m["id"] == id && m["db"] != "" {
						at = m["db"]
					}
				}
			}
			if at != strconv.Itoa(db) {
				return dexResult{}, dexStageErr(dexValkey, "DBX_EDIT", fmt.Sprintf("the MULTI this tab has open is in database %s, and these changes are to database %d. Send EXEC or DISCARD first", at, db))
			}
		}
		for gi, g := range groups {
			c := base
			_, from, err := dexValkeyDo(run, base, []string{"TYPE", steps[g.steps[0]].key})
			if err != nil {
				return dexResult{}, dexValkeyError(err.Error(), run)
			}
			if from != "" && open {
				return dexResult{}, dexStageErr(dexValkey, "DBX_EDIT", "the key "+steps[g.steps[0]].key+" is on another shard ("+from+") than the one this tab has its MULTI on. Send EXEC or DISCARD first, and the changes are sent there")
			}
			if from != "" {
				if c, err = base.redial(run, from); err != nil {
					return dexResult{}, dexValkeyError(err.Error(), run)
				}
				defer c.Close()
			}
			send := c
			if open {
				send = v.pin
			}
			failed, at, derr := dexVKApply(run, c, send, steps, g.steps, open)
			out.AffectedRows += int64(len(g.steps) - len(failed))
			if derr != nil {
				out.Failed, out.Kept = at, int(out.AffectedRows)
				for i := range failed {
					out.Left = append(out.Left, i+1)
				}
				for _, later := range groups[gi+1:] {
					for _, i := range later.steps {
						out.Left = append(out.Left, i+1)
					}
				}
				sort.Ints(out.Left)
				return dexResult{}, derr
			}
		}
		var sent dexResult
		if open { // the session's bar counts what waits for its EXEC
			for _, text := range out.Statements {
				for _, line := range strings.Split(text, "\n") {
					sent.Sets = append(sent.Sets, dexResultSet{Statement: line})
				}
			}
		}
		return sent, nil
	})
	out.Error, out.DurationMs = res.Error, res.DurationMs
	out.Open = open && res.Error == nil
	return out
}

// dexVKApply checks and sends the changes of one slot. failed are the changes that did not take
// effect, at the first of them, from 1. c is where the checks are read, send where the commands go: the tab's own
// connection when it has a MULTI open, which would queue the checks as well.
func dexVKApply(ctx context.Context, c, send *dexRESPConn, steps []dexVKStep, which []int, queued bool) (failed map[int]bool, at int, derr *dexError) {
	all := map[int]bool{}
	for _, i := range which {
		all[i] = true
	}
	ask := func(c *dexRESPConn, args ...string) (dexRESPValue, *dexError) {
		r, err := c.do(ctx, args...)
		if err != nil {
			return r, dexValkeyError(err.Error(), ctx)
		}
		if r.Kind == dexRESPError {
			return r, dexValkeyError(r.Str, ctx)
		}
		return r, nil
	}
	watch, seen := []string{"WATCH"}, map[string]bool{}
	for _, i := range which {
		if k := steps[i].key; !seen[k] {
			seen[k] = true
			watch = append(watch, k)
		}
	}
	if _, derr = ask(c, watch...); derr != nil {
		return all, 0, derr
	}
	made := map[string]bool{} // elements an earlier change puts there
	for _, i := range which {
		st := steps[i]
		t, derr := ask(c, "TYPE", st.key)
		if derr != nil {
			return all, i + 1, derr
		}
		if typ := t.text(); typ == "none" {
			return all, i + 1, dexStageErr(dexValkey, "DBX_ROWS", "the key "+st.key+" is gone: it was deleted, or it expired")
		} else if st.typ != "" && typ != st.typ {
			return all, i + 1, dexStageErr(dexValkey, "DBX_ROWS", fmt.Sprintf("the key %s is now a %s, not a %s", st.key, typ, st.typ))
		}
		if st.checkMember {
			now, derr := ask(c, "LINDEX", st.key, strconv.FormatInt(st.index, 10))
			if derr != nil {
				return all, i + 1, derr
			}
			if now.Kind == dexRESPNull || now.text() != st.was {
				return all, i + 1, dexStageErr(dexValkey, "DBX_ROWS", fmt.Sprintf("element %d of the list is no longer the one shown: read the key again", st.index))
			}
		}
		if len(st.has) > 0 && !made[st.key+"\x00"+st.elem] {
			r, derr := ask(c, st.has...)
			if derr != nil {
				return all, i + 1, derr
			}
			if r.Kind == dexRESPNull || r.Kind == dexRESPInt && r.Int == 0 || r.Kind == dexRESPArray && len(r.Items) == 0 {
				return all, i + 1, dexStageErr(dexValkey, "DBX_ROWS", fmt.Sprintf("%s is no longer in the %s: read the key again", dexCut(st.elem, 80), st.typ))
			}
		}
		if st.makes != "" {
			made[st.key+"\x00"+st.makes] = true
		}
	}
	if !queued {
		if _, derr = ask(send, "MULTI"); derr != nil {
			return all, 0, derr
		}
	}
	var owner []int // the change each queued command belongs to
	for _, last := range []bool{false, true} {
		for _, i := range which {
			cmds := steps[i].cmds
			if last {
				cmds = steps[i].last
			}
			for _, cmd := range cmds {
				if _, derr = ask(send, cmd...); derr != nil {
					if !queued {
						_, _ = send.do(ctx, "DISCARD")
					} else {
						derr.Hint = strings.TrimSpace(derr.Hint + " Valkey refuses the EXEC of a MULTI in which a command was refused: send DISCARD, and begin again.")
					}
					return all, i + 1, derr
				}
				owner = append(owner, i)
			}
		}
	}
	if queued {
		return nil, 0, nil
	}
	r, derr := ask(send, "EXEC")
	if derr != nil {
		return all, 0, derr
	}
	if r.Kind == dexRESPNull {
		return all, 0, dexStageErr(dexValkey, "DBX_ROWS", "another client changed the key in between, so nothing was written: read it again")
	}
	failed = map[int]bool{}
	for k, it := range r.Items {
		if k < len(owner) && it.Kind == dexRESPError && !failed[owner[k]] {
			failed[owner[k]] = true
			if derr == nil {
				at, derr = owner[k]+1, dexValkeyError(it.Str, ctx)
			}
		}
	}
	return failed, at, derr
}
