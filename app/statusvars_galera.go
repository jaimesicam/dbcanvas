// Galera, from one member's status file: who writes, who conflicts, the write-set that
// stalls everybody, what the gcache can still give a joiner, and whether this member is the
// one pausing the cluster.
package main

import (
	"fmt"
	"math"
	"strings"
)

const (
	// vsLargeWriteSetBytes: a write-set this size is certified and applied as one unit on
	// every member; while it is, nothing behind it commits.
	vsLargeWriteSetBytes = 16 << 20
	// vsConflictMin / vsConflictSecs: conflicts are a finding at a sustained rate, not for
	// one unlucky transaction.
	vsConflictMin  = 5.0
	vsConflictSecs = 3
	// vsGcacheLossMin: write-sets of history the gcache lost in one step for it to be said.
	vsGcacheLossMin = 1000.0
)

// deriveGaleraMeasures builds the Galera series and the events only they can see.
func deriveGaleraMeasures(m *vsModel, st *vsStatus) {
	n := st.N()
	if n < 2 || !vsGaleraLoaded(st) {
		return
	}
	col := st.Col
	put := func(key string, s *vsSeries) {
		if len(s.Points) > 1 {
			m.Series[key] = s
			m.Available[key] = true
		}
	}
	rate := func(c *vsStatCol, i int) (perSec, raw float64, ok bool) {
		r, _, dt, ok := st.Delta(c, i)
		if !ok {
			return 0, 0, false
		}
		return r / dt, r, true
	}

	// D19: conflicts. A certification failure is this member's transaction losing to one
	// committed elsewhere first; a brute-force abort is a local transaction killed by an
	// applier that needed its locks.
	{
		s := &vsSeries{Metrics: []string{"certFailures", "bfAborts"}, Unit: "",
			src: map[string]string{"certFailures": "wsrep_local_cert_failures", "bfAborts": "wsrep_local_bf_aborts"}}
		cf, bf := col("wsrep_local_cert_failures"), col("wsrep_local_bf_aborts")
		for i := 1; i < n; i++ {
			_, a, okA := rate(cf, i)
			_, b, okB := rate(bf, i)
			if okA || okB {
				s.Points = append(s.Points, vsPoint{T: st.T(i), V: map[string]float64{"certFailures": a, "bfAborts": b}})
			}
		}
		put("galeraConflicts", s)
	}

	// D18: write-sets by direction and size; N3: the large one, with where it came from.
	{
		s := &vsSeries{Metrics: []string{"replicatedBytes", "receivedBytes", "replicated", "received", "replAvg", "recvAvg"}, Unit: "B/s"}
		rb, rc, rn, cn := col("wsrep_replicated_bytes"), col("wsrep_received_bytes"), col("wsrep_replicated"), col("wsrep_received")
		certIdx := col("wsrep_cert_index_size")
		for i := 1; i < n; i++ {
			v := map[string]float64{}
			if r, raw, ok := rate(rb, i); ok {
				v["replicatedBytes"] = r
				if x, cnt, ok := rate(rn, i); ok {
					v["replicated"] = x
					if cnt > 0 {
						v["replAvg"] = math.Round(raw / cnt)
					}
				}
				if raw >= vsLargeWriteSetBytes {
					detail := "This member originated it: the transaction ran here, and every member certifies and applies it as one unit. Writes on the whole cluster wait behind it."
					if a, b := certIdx.val(i-1), certIdx.val(i); b > a*2 && b-a > 1000 {
						detail += fmt.Sprintf(" The certification index grew from %s to %s entries.", compactNum(a), compactNum(b))
					}
					m.Events = append(m.Events, vsEvent{T: st.T(i), Sample: i + 1, Kind: "size", Var: "wsrep_replicated_bytes",
						Title: fmt.Sprintf("Large write-set originated here: %s", humanBytes(raw)), Detail: detail, Level: vsWarn, N: raw})
				}
			}
			if r, raw, ok := rate(rc, i); ok {
				v["receivedBytes"] = r
				if x, cnt, ok := rate(cn, i); ok {
					v["received"] = x
					if cnt > 0 {
						v["recvAvg"] = math.Round(raw / cnt)
					}
				}
				if raw >= vsLargeWriteSetBytes {
					m.Events = append(m.Events, vsEvent{T: st.T(i), Sample: i + 1, Kind: "size", Var: "wsrep_received_bytes",
						Title:  fmt.Sprintf("Large write-set received: %s", humanBytes(raw)),
						Detail: "Another member originated it. This member certifies and applies it as one unit; local commits wait behind it. The member whose wsrep_replicated_bytes moved in the same second is where the transaction ran.",
						Level:  vsWarn, N: raw})
				}
			}
			if len(v) > 0 {
				s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
			}
		}
		put("galeraWriteSets", s)
	}

	// D20: this member's share of the cluster's writes. wsrep_last_committed is the same
	// sequence on every member; wsrep_local_commits is what was committed by clients here.
	{
		s := &vsSeries{Metrics: []string{"localPct", "local", "cluster"}, Unit: "/s"}
		lc, all := col("wsrep_local_commits"), col("wsrep_last_committed")
		for i := 1; i < n; i++ {
			a, _, okA := rate(lc, i)
			b, _, okB := rate(all, i)
			if !okA || !okB {
				continue
			}
			v := map[string]float64{"local": a, "cluster": b}
			if b > 0 {
				v["localPct"] = math.Min(math.Round(a/b*1000)/10, 100)
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		put("galeraShare", s)
	}

	// D21: the receive queue against the bound at which this member asks for a pause.
	if g := m.Series["galera"]; g != nil {
		hi, q := col("wsrep_flow_control_interval_high"), col("wsrep_local_recv_queue")
		if hi != nil {
			vsAddMetric(g, "recvQueuePct", "recvQueueLimit")
			for i := 0; i < n; i++ {
				p := vsSeriesAt(g, st.T(i))
				h, okH := hi.at(i)
				x, okQ := q.at(i)
				if p != nil && okH && okQ && h > 0 {
					p.V["recvQueuePct"] = math.Round(x/h*1000) / 10
					p.V["recvQueueLimit"] = h
				}
			}
		}
	}

	// D22: how far back the gcache reaches (what an IST can still serve); N4: losing it.
	{
		s := &vsSeries{Metrics: []string{"writeSets"}, Unit: ""}
		last, down := col("wsrep_last_committed"), col("wsrep_local_cached_downto")
		prev, havePrev := 0.0, false
		for i := 0; i < n; i++ {
			a, okA := last.at(i)
			b, okB := down.at(i)
			if !okA || !okB {
				continue
			}
			reach := math.Max(a-b, 0)
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: map[string]float64{"writeSets": reach}})
			if havePrev && i > 0 && !st.Restart(i) && prev-reach >= vsGcacheLossMin && reach < prev/2 {
				m.Events = append(m.Events, vsEvent{T: st.T(i), Sample: i + 1, Kind: "galera", Var: "wsrep_local_cached_downto",
					Title:  fmt.Sprintf("gcache history lost: reach fell from %s write-sets to %s", compactNum(prev), compactNum(reach)),
					Detail: fmt.Sprintf("The write-set cache dropped its older entries to make room (a write-set larger than what was free). A member that has been down since before %s can no longer catch up by IST from this one and needs a full SST. gcache.size decides how much history is kept.", vsClockT(st.T(i))),
					N:      prev - reach})
			}
			prev, havePrev = reach, true
		}
		put("galeraReach", s)
	}

	// Group communication latency, from the text of five numbers.
	{
		s := &vsSeries{Metrics: []string{"avgMs", "maxMs"}, Unit: "ms"}
		for i := 0; i < n; i++ {
			if p, ok := st.Parts("wsrep_evs_repl_latency", i); ok && len(p) >= 3 {
				s.Points = append(s.Points, vsPoint{T: st.T(i), V: map[string]float64{"avgMs": math.Round(p[1]*1e5) / 100, "maxMs": math.Round(p[2]*1e5) / 100}})
			}
		}
		put("galeraLatency", s)
	}
}

// adviseGaleraConflicts is N2.
func adviseGaleraConflicts(m *vsModel) *vsVerdict {
	s := m.Series["galeraConflicts"]
	if s == nil {
		return nil
	}
	var cf, bf float64
	secs := 0
	for _, p := range s.Points {
		cf += p.V["certFailures"]
		bf += p.V["bfAborts"]
		if p.V["certFailures"]+p.V["bfAborts"] > 0 {
			secs++
		}
	}
	means := "Transactions on this member that lost to the cluster. A certification failure is a commit " +
		"refused because another member committed a change to the same rows first; a brute-force abort " +
		"is a local transaction killed because an applier needed its locks. Both reach the client as a " +
		"deadlock error (1213) and the statement has to be run again."
	found := fmt.Sprintf("%.0f certification failures and %.0f brute-force aborts in %d s", cf, bf, len(s.Points))
	if cf+bf >= vsConflictMin && secs >= vsConflictSecs {
		found += fmt.Sprintf(" (in %d of those seconds)", secs)
		return advice(vsWarn, means, found,
			"The same rows are being written on more than one member at once. Send the writes for those "+
				"tables to one member (or make the application retry on error 1213). A member that shows 0 "+
				"here while the others do not is not writing those rows.")
	}
	return advice(vsOK, means, found, "No conflicts to speak of between this member's writes and the cluster's.")
}

// vsGaleraRead reads what the member's own counters say about its part in the cluster, for
// the Galera advisor: desynced seconds, flow control sent, the queue against its limit, and
// its share of the writes.
func vsGaleraRead(m *vsModel) (desyncSecs int, sent float64, queuePct, sharePct float64) {
	st := m.status
	if st.N() < 2 {
		return
	}
	if c := st.Col("wsrep_local_state_comment"); c != nil {
		for i := 0; i < st.N(); i++ {
			if txt, ok := c.textAt(i); ok && txt != "Synced" && txt != "" {
				desyncSecs++
			}
		}
	}
	if c := st.Col("wsrep_flow_control_sent"); c != nil {
		for i := 1; i < st.N(); i++ {
			if raw, _, _, ok := st.Delta(c, i); ok {
				sent += raw
			}
		}
	}
	if g := m.Series["galera"]; g != nil {
		queuePct = seriesMax(g, "recvQueuePct")
	}
	if s := m.Series["galeraShare"]; s != nil {
		var a, b float64
		for _, p := range s.Points {
			a += p.V["local"]
			b += p.V["cluster"]
		}
		if b > 0 {
			sharePct = math.Round(a / b * 100)
		}
	}
	return
}

// vsEventsNear lists the titles of events between two times that can be a cause: marker
// statements, large transactions and write-sets, state changes.
func vsEventsNear(m *vsModel, from, to int64) []string {
	var out []string
	for _, e := range m.Events {
		if e.T < from || e.T > to {
			continue
		}
		switch e.Kind {
		case "marker", "size", "galera", "tables", "replication":
			if e.Var == "wsrep_flow_control_recv" {
				continue
			}
			out = append(out, fmt.Sprintf("%s at %s", strings.TrimSuffix(e.Title, "."), vsClockT(e.T)))
		}
	}
	return vsDedupe(out, 4)
}

// vsGaleraLoaded says whether the server is running Galera: the provider is loaded, or it
// has been in a cluster during the capture. The wsrep_* status variables existing does not
// say so (MariaDB lists them on a standalone server, wsrep_ready OFF, cluster size 0).
func vsGaleraLoaded(st *vsStatus) bool {
	size := st.Col("wsrep_cluster_size")
	if size == nil {
		return false
	}
	for i := 0; i < st.N(); i++ {
		if size.val(i) > 0 {
			return true
		}
		if txt, ok := st.Text("wsrep_provider_name", i); ok && txt != "" {
			return true
		}
	}
	return false
}
