// What a case takes from a capture's status file: its clock, the node's and the cluster's
// identities, the events that can be causes, and what two captures of the same system say
// about each other in the same second.
package main

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// caseStatusFacts adds to an item's facts what its capture's status file states.
func caseStatusFacts(f *caseFacts, m *vsModel) {
	st := m.status
	if st.N() == 0 {
		return
	}
	last := st.N() - 1
	text := func(name string) string {
		v, _ := st.Text(name, last)
		return v
	}
	// The capture's clock, exactly: no log and no time-zone name needed.
	if m.Capture != nil && m.Capture.ClockOffset != nil {
		off := *m.Capture.ClockOffset
		f.ClockOffset, f.ZoneOK, f.ZoneHow = &off, true, m.Capture.ClockHow
		f.Zone = caseZoneName(off)
	}
	// Identities. The redo log's UUID belongs to the data directory: the same host with
	// another one is a node that was rebuilt or restored.
	if v := text("wsrep_gcomm_uuid"); len(v) == 36 {
		f.Keys = caseAddKey(f.Keys, "galera:"+v)
	}
	for _, name := range []string{"wsrep_local_state_uuid", "wsrep_cluster_state_uuid"} {
		if v := text(name); len(v) == 36 {
			f.Frame = caseAddKey(f.Frame, "galera-group:"+v)
		}
	}
	if v, ok := st.Num("Innodb_redo_log_uuid", last); ok && v > 0 {
		f.DataDir = strconv.FormatFloat(v, 'f', 0, 64)
	}
	// The cluster as this member sees it. Members are named only when this member can be
	// found among them, so that addresses and host names do not become two sets of nodes.
	if addrs := st.List("wsrep_incoming_addresses", last); len(addrs) > 0 {
		own := caseNorm(caseHostOf(m.vars["wsrep_node_address"]))
		var membs []caseMemb
		mine := false
		for _, a := range addrs {
			h := caseHostOf(a)
			if h == "" || h == "AUTO" {
				continue
			}
			if caseNorm(h) == own || "host:"+caseNorm(h) == firstKey(f.Keys, "host:") {
				mine = true
				continue
			}
			membs = append(membs, caseMemb{Name: caseShort(h), Key: "host:" + caseNorm(h)})
		}
		if mine {
			f.Members = append(f.Members, membs...)
		}
		f.Notes = append(f.Notes, fmt.Sprintf("cluster of %.0f as this member sees it: %s", st.Val("wsrep_cluster_size", last), strings.Join(addrs, ", ")))
	}
	// The error log's writes the capture saw: Error_log_latest_write is the time of the log's
	// last line, in UTC microseconds, at each sample.
	if c := st.Col("Error_log_latest_write"); c != nil && !c.Constant() {
		for i := 1; i < st.N() && len(f.LogWrites) < 40; i++ {
			a, okA := c.at(i - 1)
			b, okB := c.at(i)
			if okA && okB && b > a {
				f.LogWrites = append(f.LogWrites, int64(b/1e6))
			}
		}
	}
	// Where the capture sits in the cluster's sequence of transactions.
	if a, ok := st.Num("wsrep_last_committed", 0); ok {
		b, _ := st.Num("wsrep_last_committed", last)
		f.SeqFrom, f.SeqTo = int64(a), int64(b)
	}
	// The server's life.
	if m.Capture != nil && m.Capture.UptimeAtStart > 0 {
		f.Notes = append(f.Notes, fmt.Sprintf("the server had been up %s at the first sample", vsDur(m.Capture.UptimeAtStart)))
	}
	if s := m.Capture; s != nil && s.States != nil && s.States.PoolLoadDone != "" {
		f.Notes = append(f.Notes, "buffer pool load completed at "+s.States.PoolLoadDone+" (server time)")
	}
	if v := text("Ssl_server_not_before"); v != "" {
		if t, err := time.Parse("Jan _2 15:04:05 2006 MST", v); err == nil {
			f.Notes = append(f.Notes, "server certificate valid from "+t.UTC().Format("2006-01-02 15:04:05")+" UTC (when auto-generated, that is when the instance was initialised)")
		}
	}
	if s := m.Series["galeraShare"]; s != nil {
		var a, b float64
		for _, p := range s.Points {
			a += p.V["local"]
			b += p.V["cluster"]
		}
		if b > 0 {
			f.Notes = append(f.Notes, fmt.Sprintf("%.0f%% of the cluster's writes originate on this member", a/b*100))
		}
	}
}

func firstKey(keys []string, prefix string) string {
	for _, k := range keys {
		if strings.HasPrefix(k, prefix) {
			return k
		}
	}
	return ""
}

// caseHostOf strips a port from an address.
func caseHostOf(addr string) string {
	addr = strings.TrimSpace(addr)
	if i := strings.LastIndexByte(addr, ':'); i > 0 && !strings.Contains(addr[i+1:], ".") && strings.Count(addr, ":") == 1 {
		return addr[:i]
	}
	return addr
}

// caseZoneName writes an offset (seconds to add to local time to get UTC) as the zone it is.
func caseZoneName(off int64) string {
	if off == 0 {
		return "UTC"
	}
	sign, d := "+", -off
	if d < 0 {
		sign, d = "-", -d
	}
	return fmt.Sprintf("%s%02d:%02d", sign, d/3600, d%3600/60)
}

// caseCapture is a capture as read for the case: the item and its model.
type caseCapture struct {
	it caseItem
	m  *vsModel
}

// caseEventTopic files an event under the question it bears on.
func caseEventTopic(e vsEvent) string {
	switch {
	case e.Kind == "clock":
		return "restart"
	case e.Kind == "galera" && (strings.Contains(e.Title, "view changed") || strings.Contains(e.Title, "status") ||
		strings.Contains(e.Title, "left the cluster") || strings.HasPrefix(e.Title, "Donor of") || strings.HasPrefix(e.Title, "Receiving an IST") || strings.HasPrefix(e.Title, "gcache history lost")):
		return "membership"
	case e.Var == "Connection_errors_max_connections":
		return "refused"
	}
	return "action"
}

// caseEventReadings turns a capture's events into readings of kind "event": the things
// that were done to the server, which a finding on this node or on another in its frame may
// have as its cause.
func caseEventReadings(cp caseCapture) []caseReading {
	off := cp.it.Clock.Offset
	var out []caseReading
	for i, e := range cp.m.Events {
		if e.Kind == "errorlog" || e.Kind == "clock" || (e.Kind == "connections" && e.Level == "") || e.Var == "wsrep_flow_control_recv" {
			continue
		}
		if len(out) >= 30 {
			break
		}
		lvl := e.Level
		if lvl == "" {
			lvl = vsInfo
		}
		r := caseReading{ID: fmt.Sprintf("%s:event:%d", cp.it.ID, i), Kind: "event", Level: lvl, Topic: caseEventTopic(e), Node: cp.it.NodeID,
			Media: []string{cp.it.Medium}, Items: []string{cp.it.ID}, Title: e.Title, Text: e.Detail, At: e.T + off, Confidence: "measured",
			Cites: []caseCite{{Item: cp.it.ID, File: "mysqladmin", T: e.T + off, Sample: e.Sample, What: e.Var + " moved"}}}
		if e.To > 0 {
			r.Until = e.To + off
		}
		if !cp.it.Clock.Fixed {
			r.Confidence += ", clock not fixed"
		}
		out = append(out, r)
	}
	return out
}

// caseCompareCaptures reads what two captures say about each other: members of one Galera
// cluster in the same second (who is behind, in transactions), a source and its replica in
// the same second (how far the receiver and the applier are behind, in bytes), and a node
// whose data directory changed between two captures.
func caseCompareCaptures(c *caseRecord, caps []caseCapture) []caseReading {
	var out []caseReading
	frameOf, nameOf := map[string]string{}, map[string]string{}
	for _, n := range c.Nodes {
		frameOf[n.ID], nameOf[n.ID] = n.FrameID, n.Name
	}
	utc := func(cp caseCapture, t int64) int64 { return t + cp.it.Clock.Offset }
	clockT := func(t int64) string { return time.Unix(t, 0).UTC().Format("15:04:05") }
	for i := 0; i < len(caps); i++ {
		for j := i + 1; j < len(caps); j++ {
			a, b := caps[i], caps[j]
			if a.it.NodeID == "" || b.it.NodeID == "" {
				continue
			}
			// The same node twice: a Galera member that left and came back (by IST or by
			// SST, and why); otherwise, was its data directory the same one?
			if a.it.NodeID == b.it.NodeID {
				if r := caseRejoinReading(caps, a, b, nameOf, frameOf); r != nil {
					out = append(out, *r)
					continue
				}
				if x, y := a.it.Facts.DataDir, b.it.Facts.DataDir; x != "" && y != "" && x != y {
					out = append(out, caseReading{ID: "datadir:" + a.it.ID + "+" + b.it.ID, Kind: "joined", Relation: "orders", Level: vsWarn, Topic: "membership",
						Node: a.it.NodeID, Nodes: []string{a.it.NodeID}, Media: []string{medPtStalk}, Items: []string{a.it.ID, b.it.ID},
						Title: "The node's data directory is not the same one in both captures",
						Text: fmt.Sprintf("%s has redo log UUID %s in %s and %s in %s: between the two, the data directory was initialised again (the node was rebuilt, restored or re-synced by SST) or its redo log was re-created.",
							nameOf[a.it.NodeID], x, a.it.Name, y, b.it.Name),
						At: maxI64(a.it.Window.From, b.it.Window.From), Confidence: "measured"})
				}
				continue
			}
			if frameOf[a.it.NodeID] == "" || frameOf[a.it.NodeID] != frameOf[b.it.NodeID] || !a.it.Clock.Fixed || !b.it.Clock.Fixed {
				continue
			}
			// Two members of one Galera cluster: wsrep_last_committed is the same sequence on
			// every member, so in the same second the difference is how far one is behind.
			if ca, cb := a.m.status.Col("wsrep_last_committed"), b.m.status.Col("wsrep_last_committed"); ca != nil && cb != nil {
				bt := map[int64]float64{}
				for k := 0; k < b.m.status.N(); k++ {
					if v, ok := cb.at(k); ok {
						bt[utc(b, b.m.status.T(k))] = v
					}
				}
				worst, at, n := 0.0, int64(0), 0
				for k := 0; k < a.m.status.N(); k++ {
					va, ok := ca.at(k)
					vb, ok2 := bt[utc(a, a.m.status.T(k))]
					if !ok || !ok2 {
						continue
					}
					n++
					if d := va - vb; absF(d) > absF(worst) {
						worst, at = d, utc(a, a.m.status.T(k))
					}
				}
				switch {
				case n >= 5 && absF(worst) >= 20:
					behind, ahead := b, a
					if worst < 0 {
						behind, ahead = a, b
					}
					out = append(out, caseReading{ID: "seq:" + a.it.ID + "+" + b.it.ID, Kind: "joined", Relation: "orders", Level: vsWarn, Topic: "stall",
						Nodes: []string{behind.it.NodeID, ahead.it.NodeID}, Media: []string{medPtStalk}, Items: []string{a.it.ID, b.it.ID},
						Title: fmt.Sprintf("%s was %.0f transactions behind %s", nameOf[behind.it.NodeID], absF(worst), nameOf[ahead.it.NodeID]),
						Text: fmt.Sprintf("At %s UTC %s had committed %.0f fewer of the cluster's transactions than %s (wsrep_last_committed in the same second, over %d seconds both captures cover). It had received them and not applied them.",
							clockT(at), nameOf[behind.it.NodeID], absF(worst), nameOf[ahead.it.NodeID], n),
						At: at, Confidence: "measured",
						Cites: []caseCite{{Item: behind.it.ID, File: "mysqladmin", T: at, What: "wsrep_last_committed"}, {Item: ahead.it.ID, File: "mysqladmin", T: at, What: "wsrep_last_committed"}}})
				case n == 0 && a.it.Facts.SeqTo > 0 && b.it.Facts.SeqFrom > 0:
					// No second in common: the sequence still orders them.
					first, second := a, b
					if a.it.Facts.SeqFrom > b.it.Facts.SeqFrom {
						first, second = b, a
					}
					if gap := second.it.Facts.SeqFrom - first.it.Facts.SeqTo; gap > 0 {
						out = append(out, caseReading{ID: "seqorder:" + a.it.ID + "+" + b.it.ID, Kind: "joined", Relation: "orders", Level: vsInfo, Topic: "meta",
							Nodes: []string{first.it.NodeID, second.it.NodeID}, Media: []string{medPtStalk}, Items: []string{first.it.ID, second.it.ID},
							Title: fmt.Sprintf("%s was taken %d cluster transactions after %s", second.it.Name, gap, first.it.Name),
							Text:  "The two captures share no second, but wsrep_last_committed is one sequence for the whole cluster: it orders them whatever their clocks say.",
							At:    second.it.Window.From, Confidence: "measured"})
					}
				}
			}
			// A source and its replica: the source's binary log position against where the
			// replica's receiver and applier were, in the same second.
			for _, pair := range [][2]caseCapture{{a, b}, {b, a}} {
				src, rep := pair[0], pair[1]
				if rep.m.Replica == nil || len(rep.m.Replica.pos) == 0 || caseShares(rep.it.Facts.Source, src.it.Facts.Keys) == "" {
					continue
				}
				file, pos := src.m.status.Col("Binlog_snapshot_file"), src.m.status.Col("Binlog_snapshot_position")
				if file == nil || pos == nil {
					continue
				}
				var worstRecv, worstExec float64
				var at int64
				var where string
				n := 0
				for _, p := range rep.m.Replica.pos {
					t := utc(rep, p.T)
					k := sort.Search(src.m.status.N(), func(k int) bool { return utc(src, src.m.status.T(k)) >= t })
					if k >= src.m.status.N() || absI64(utc(src, src.m.status.T(k))-t) > 1 {
						continue
					}
					sf, _ := file.textAt(k)
					sp, _ := pos.at(k)
					if sf == "" || sf != p.ReadFile || sf != p.ExecFile {
						continue // across a rotation the positions are in different files
					}
					n++
					if d := sp - p.ExecPos; d > worstExec {
						worstExec, worstRecv, at = d, sp-p.ReadPos, t
						where = fmt.Sprintf("%s: source at %.0f, received to %.0f, applied to %.0f", sf, sp, p.ReadPos, p.ExecPos)
					}
				}
				if n > 0 && worstExec >= 1<<20 {
					out = append(out, caseReading{ID: "bytes:" + src.it.ID + "+" + rep.it.ID, Kind: "joined", Relation: "orders", Level: vsWarn, Topic: "replica",
						Nodes: []string{rep.it.NodeID, src.it.NodeID}, Media: []string{medPtStalk}, Items: []string{src.it.ID, rep.it.ID},
						Title: fmt.Sprintf("%s was %s of binary log behind %s", nameOf[rep.it.NodeID], humanBytes(worstExec), nameOf[src.it.NodeID]),
						Text: fmt.Sprintf("At %s UTC, in %s. Not yet received: %s; received and not yet applied: %s. Seconds_Behind_Source says how old the event being applied is; this is how much work is waiting.",
							clockT(at), where, humanBytes(maxF(worstRecv, 0)), humanBytes(maxF(worstExec-maxF(worstRecv, 0), 0))),
						At: at, Confidence: "measured",
						Cites: []caseCite{{Item: src.it.ID, File: "mysqladmin", T: at, What: "Binlog_snapshot_position"}, {Item: rep.it.ID, File: "replica-status", T: at, What: "Read_Source_Log_Pos, Exec_Source_Log_Pos"}}})
				}
			}
		}
	}
	return out
}

func absF(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

func maxI64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// caseStatusGaps are the gaps only a status file can state: the error log wrote during a
// capture and no log from that node covers the second; a statement was run and nothing in
// the case has its text.
func caseStatusGaps(c *caseRecord, caps []caseCapture) []caseGap {
	var gaps []caseGap
	nameOf := map[string]string{}
	for _, n := range c.Nodes {
		nameOf[n.ID] = n.Name
	}
	covered := func(node string, t int64, media func(string) bool) bool {
		for _, it := range c.Items {
			if it.Excluded || it.NodeID != node || !media(it.Medium) {
				continue
			}
			if it.Window.From == 0 || (it.Window.From-2 <= t && t <= it.Window.To+2) {
				return true
			}
		}
		return false
	}
	isLog := func(m string) bool { return m == medMySQLLog }
	isText := func(m string) bool { return m == medSlowLog || caseMediumInfo[m].Reader == "packets" }
	clockT := func(t int64) string { return time.Unix(t, 0).UTC().Format("2006-01-02 15:04:05") }
	for _, cp := range caps {
		node := cp.it.NodeID
		who := nameOf[node]
		if who == "" {
			who = cp.it.Name
		}
		var logN float64
		var logAt int64
		markers := map[string]int64{}
		for _, e := range cp.m.Events {
			t := e.T + cp.it.Clock.Offset
			switch e.Kind {
			case "errorlog":
				if !covered(node, t, isLog) {
					if logAt == 0 {
						logAt = t
					}
					logN += e.N
				}
			case "marker":
				if _, seen := markers[vsMarkTitle(e.Var)]; !seen && !covered(node, t, isText) {
					markers[vsMarkTitle(e.Var)] = t
				}
			}
		}
		if logN > 0 {
			gaps = append(gaps, caseGap{Node: node, Kind: "medium", Weight: 3,
				Text:    fmt.Sprintf("The error log of %s wrote %.0f event(s) during %s, the first at %s UTC, and no log from that node in the investigation covers that second.", who, logN, cp.it.Name, clockT(logAt)),
				Collect: "that node's error log around that second (SELECT @@log_error)"})
		}
		if len(markers) > 0 {
			var names []string
			first := int64(1 << 62)
			for name, t := range markers {
				names = append(names, name)
				if t < first {
					first = t
				}
			}
			sort.Strings(names)
			gaps = append(gaps, caseGap{Node: node, Kind: "medium", Weight: 2,
				Text:    fmt.Sprintf("%s ran on %s (first at %s UTC) and nothing in the investigation has the statement's text: which table, by whom.", strings.Join(names, ", "), who, clockT(first)),
				Collect: "the general, audit or slow log for that second, or the binary log (mysqlbinlog --start-datetime) for a DDL"})
		}
	}
	return gaps
}

// caseLogWriteAnchors checks each capture against its node's error log by the writes the
// capture saw: Error_log_latest_write gives, to the microsecond and in UTC, the time of a
// line the log must have. Lines found in the same second tie the two together exactly;
// none found, in a log that covers those seconds, means the log is another server's or its
// clock is not what it says.
func caseLogWriteAnchors(c *caseRecord) {
	for i := range c.Items {
		a := &c.Items[i]
		if a.Excluded || a.Medium != medPtStalk || len(a.Facts.LogWrites) == 0 || a.NodeID == "" {
			continue
		}
		for j := range c.Items {
			b := &c.Items[j]
			if b.Excluded || b.Medium != medMySQLLog || b.NodeID != a.NodeID || !b.Clock.Fixed || b.Facts.OwnFrom == 0 {
				continue
			}
			var data []byte
			found, inside := 0, 0
			for _, w := range a.Facts.LogWrites {
				own := w - b.Clock.Offset // the write on the log's own clock
				if own < b.Facts.OwnFrom-1 || own > b.Facts.OwnTo+1 {
					continue
				}
				inside++
				if data == nil {
					data = caseItemBytes(c.ID, *b)
				}
				for _, d := range []int64{0, -1, 1} {
					t := time.Unix(own+d, 0).UTC()
					if bytes.Contains(data, []byte(t.Format("2006-01-02T15:04:05"))) || bytes.Contains(data, []byte(t.Format("2006-01-02 15:04:05"))) {
						found++
						break
					}
				}
			}
			if inside == 0 {
				continue
			}
			anc := caseAnchor{Kind: "log-write", A: b.ID, B: a.ID, Offset: a.Clock.Offset,
				Note: fmt.Sprintf("%d of the %d error-log writes %s saw (Error_log_latest_write) are lines of %s in the same second", found, inside, a.Name, b.Name)}
			if found == 0 {
				anc.Conflict = true
				anc.Note += ": the log is another server's, or one of the two clocks is not what it says"
			}
			c.Anchors = append(c.Anchors, anc)
		}
	}
}
