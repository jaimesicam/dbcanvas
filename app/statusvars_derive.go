// What the status table is turned into before a rule reads it: the capture's own load, taken
// off sample by sample, and the measures that need more than one variable.
package main

import (
	"math"
	"sort"
)

// ---- the capture's own load ----
//
// pt-stalk asks the server for its status, process list, transactions, locks and InnoDB
// state once a second, and every one of those statements is counted like any other. The
// collectors count themselves: Com_show_processlist moves once per round of collectors, and
// Com_show_engine_status in the seconds SHOW ENGINE INNODB STATUS also ran. What a round
// costs was measured on idle Percona Server 9.7 with pt-stalk 3.7 (lab q-idle, 2026-12-11:
// the same figures on a source and on both replicas, second after second).

// vsOwnRound is what one round of pt-stalk's collectors adds to each counter.
var vsOwnRound = map[string]float64{
	"Questions": 70, "Queries": 70, "Com_select": 33,
	"Created_tmp_tables": 9, "Created_tmp_disk_tables": 2,
	"Select_scan": 16, "Select_full_join": 4, "Sort_scan": 5,
	"Connections": 17, "Bytes_received": 8263,
	"Handler_external_lock": 44, "Table_open_cache_hits": 21,
}

// vsOwnInnodbStatus is what the second in which SHOW ENGINE INNODB STATUS also ran adds on top.
var vsOwnInnodbStatus = map[string]float64{
	"Questions": 22, "Queries": 22, "Com_select": 11,
	"Created_tmp_tables": 3, "Created_tmp_disk_tables": 1,
	"Select_scan": 5, "Connections": 2, "Bytes_sent": 9700, "Bytes_received": 2270,
	"Handler_read_rnd_next": 16, "Handler_write": 12,
}

// vsOwnStatusOnly is what one SHOW GLOBAL STATUS alone adds, for a capture that is only a
// mysqladmin loop (no process-list collector to count rounds by). Not measured in the lab:
// the statement fills one temporary table with a row per variable and reads it back.
var vsOwnStatusOnly = map[string]float64{"Questions": 1, "Queries": 1, "Created_tmp_tables": 1, "Select_scan": 1}

// vsOwn is the capture's own load, per pair of samples.
type vsOwn struct {
	rounds []float64 // rounds of collectors between sample i-1 and sample i
	innodb []float64 // of those, how many also ran SHOW ENGINE INNODB STATUS
	status []float64 // lone SHOW GLOBAL STATUS calls, when rounds cannot be counted
	nVars  float64
	// scale: per counter, what a round costs on this server as a share of the measured
	// round, never more than 1 (see roundScale).
	scale map[string]float64
	// How: how the rounds were counted, for the reader.
	How string
	// Other: statements of the collectors' kinds per second beyond what the capture
	// explains — another monitor polling the server.
	Other float64
}

// Own counts the collectors' rounds in every pair of samples (once; kept on the table).
func (s *vsStatus) Own() *vsOwn {
	if s.own != nil {
		return s.own
	}
	o := &vsOwn{rounds: make([]float64, s.N()), innodb: make([]float64, s.N()), status: make([]float64, s.N()), nVars: float64(len(s.names)), scale: map[string]float64{}}
	s.own = o
	pl, es, ss := s.Col("Com_show_processlist"), s.Col("Com_show_engine_status"), s.Col("Com_show_status")
	var extra, secs float64
	for i := 1; i < s.N(); i++ {
		if s.restart[i] || s.reset[i] {
			continue
		}
		dt := math.Max(float64(s.t[i]-s.t[i-1]), 1)
		d := func(c *vsStatCol) float64 {
			a, okA := c.at(i - 1)
			b, okB := c.at(i)
			if !okA || !okB || b < a {
				return 0
			}
			return b - a
		}
		switch {
		case pl != nil:
			// One process-list statement per round, and no more rounds than seconds: a
			// second process list in the same second is somebody else's.
			r := d(pl)
			o.rounds[i] = math.Min(r, dt)
			o.innodb[i] = math.Min(d(es), o.rounds[i])
			extra += r - o.rounds[i]
			extra += math.Max(d(ss)-o.rounds[i]-o.innodb[i], 0)
		case ss != nil:
			o.status[i] = math.Min(d(ss), dt)
			extra += d(ss) - o.status[i]
		}
		if dt <= 5 {
			secs += dt
		}
	}
	switch {
	case pl != nil:
		o.How = "counted in each sample from the collectors' own statements (Com_show_processlist, Com_show_engine_status), at the cost of a round measured on an idle server"
	case ss != nil:
		o.How = "counted in each sample from Com_show_status: this capture is a status loop with no process-list collector; the cost of one call is estimated, not measured"
	default:
		o.How = "not known: the status file has neither Com_show_processlist nor Com_show_status"
	}
	if secs > 0 {
		o.Other = extra / secs
	}
	return o
}

// OwnOf is what the capture itself added to a counter between sample i-1 and sample i: the
// rounds of collectors in that pair at what a round costs on this server.
func (s *vsStatus) OwnOf(name string, i int) float64 {
	o := s.Own()
	if i <= 0 || i >= len(o.rounds) {
		return 0
	}
	if o.rounds[i] == 0 && o.status[i] == 0 {
		return 0
	}
	return s.ownMeasured(name, i) * s.roundScale(name)
}

// ownMeasured is the pair's rounds at the cost of a round as measured on Percona Server 9.7.
func (s *vsStatus) ownMeasured(name string, i int) float64 {
	o := s.own
	r, e, st := o.rounds[i], o.innodb[i], o.status[i]
	// The status listing is one temporary-table row per variable, written and read back
	// twice; its size on the wire follows the number of variables too.
	switch name {
	case "Handler_write":
		return r*(o.nVars+7) + e*vsOwnInnodbStatus[name] + st*o.nVars
	case "Handler_read_rnd_next":
		return r*(2*o.nVars+116) + e*vsOwnInnodbStatus[name] + st*(o.nVars+1)
	case "Bytes_sent":
		return r*(33000+57*o.nVars) + e*vsOwnInnodbStatus[name] + st*57*o.nVars
	}
	return r*vsOwnRound[name] + e*vsOwnInnodbStatus[name] + st*vsOwnStatusOnly[name]
}

// roundScale fits the measured round to this server. The cost of a round was measured on
// Percona Server 9.7 with pt-stalk 3.7; other servers ask less for the same collectors
// (Percona Server 8.4.13: 69 statements where 9.7 asks 70; MySQL Community 8.0.46: 52;
// MariaDB 13.2: 17, most of the collectors' queries failing there). Whatever the server, the
// capture's share of a counter cannot be more than the counter's typical second: it is the
// measured cost or the median of the seconds that held one whole round, whichever is less.
// On a busy server that median is far above the measured cost and changes nothing; on an
// idle one it is the cost itself. In between, on a server whose round is cheaper than the
// measured one, the share is overstated by at most the difference (18 statements a second
// on MySQL 8.0.46).
func (s *vsStatus) roundScale(name string) float64 {
	o := s.Own()
	if v, ok := o.scale[name]; ok {
		return v
	}
	scale := 1.0
	if c := s.Col(name); c != nil && !c.constant {
		var ds []float64
		for i := 1; i < s.n; i++ {
			// Whole rounds only, without the heavier InnoDB-status second.
			if o.rounds[i] != 1 || o.innodb[i] != 0 || s.restart[i] || s.reset[i] {
				continue
			}
			a, okA := c.at(i - 1)
			b, okB := c.at(i)
			if okA && okB && b >= a {
				ds = append(ds, b-a)
			}
		}
		if cost := s.ownMeasuredRound(name); len(ds) >= 5 && cost > 0 {
			sort.Float64s(ds)
			// The row and byte counters' cost is a formula in the number of variables, right
			// to a few rows on 9.7 and 32 rows short on Percona Server 8.0.46 (1,230 where
			// the formula says 1,198). Within 5% above it the typical second is taken as
			// the cost itself; the findings on these counters start in the thousands.
			limit := cost
			if name == "Handler_write" || name == "Handler_read_rnd_next" || name == "Bytes_sent" {
				limit = cost * 1.05
			}
			if typical := ds[len(ds)/2]; typical < limit {
				scale = typical / cost
			}
		}
	}
	o.scale[name] = scale
	return scale
}

// ownMeasuredRound is the measured cost of one whole round.
func (s *vsStatus) ownMeasuredRound(name string) float64 {
	switch name {
	case "Handler_write":
		return s.own.nVars + 7
	case "Handler_read_rnd_next":
		return 2*s.own.nVars + 116
	case "Bytes_sent":
		return 33000 + 57*s.own.nVars
	}
	return vsOwnRound[name]
}

// vsOwnCounted says whether the capture's own load is known for a counter.
func vsOwnCounted(name string) bool {
	switch name {
	case "Handler_write", "Handler_read_rnd_next", "Bytes_sent":
		return true
	}
	_, a := vsOwnRound[name]
	_, b := vsOwnInnodbStatus[name]
	return a || b
}

// Delta is a counter's rise between sample i-1 and sample i: raw, and net of the capture's
// own load. ok is false when the pair may not be differenced, the variable is missing, or
// it fell.
func (s *vsStatus) Delta(c *vsStatCol, i int) (raw, net, dt float64, ok bool) {
	dt, pair := s.Pair(i)
	if !pair {
		return 0, 0, 0, false
	}
	s.noteRate(c)
	a, okA := c.at(i - 1)
	b, okB := c.at(i)
	if !okA || !okB || b < a {
		return 0, 0, dt, false
	}
	raw = b - a
	return raw, math.Max(raw-s.OwnOf(c.Name, i), 0), dt, true
}

// ---- derived measures ----

// vsWriteStatements are the statement counters that change rows (measure D2). The page
// used to add three of them; INSERT ... SELECT alone was 16 statements and 326,000 rows a
// second in the lab's disk-full scenario and counted as no write at all.
var vsWriteStatements = []string{
	"Com_insert", "Com_update", "Com_delete", "Com_replace", "Com_insert_select",
	"Com_replace_select", "Com_update_multi", "Com_delete_multi", "Com_load",
}

// vsHandlerReads are the row reads by access path (measure D13).
var vsHandlerReads = map[string]string{
	"key": "Handler_read_key", "next": "Handler_read_next", "prev": "Handler_read_prev",
	"first": "Handler_read_first", "last": "Handler_read_last",
	"rnd": "Handler_read_rnd", "rndNext": "Handler_read_rnd_next",
}

// vsSeriesAt finds the point of a series taken at time t (points are in time order).
func vsSeriesAt(s *vsSeries, t int64) *vsPoint {
	k := sort.Search(len(s.Points), func(k int) bool { return s.Points[k].T >= t })
	if k < len(s.Points) && s.Points[k].T == t {
		return &s.Points[k]
	}
	return nil
}

// vsAddMetric declares a metric on a series once.
func vsAddMetric(s *vsSeries, names ...string) {
	for _, n := range names {
		if indexOf(s.Metrics, n) < 0 {
			s.Metrics = append(s.Metrics, n)
		}
	}
}

// deriveStatusMeasures adds, to the series the charts already have and as series of their
// own, the figures net of the capture and the measures of section 5 (D1 to D3, D9 to D14).
func deriveStatusMeasures(m *vsModel, st *vsStatus) {
	n := st.N()
	if n < 2 {
		return
	}
	put := func(key string, s *vsSeries) {
		if hasData(s) {
			m.Series[key] = s
			m.Available[key] = true
		}
	}
	col := st.Col
	// rate of one counter per pair, raw and net.
	type cell struct{ raw, net float64 }
	rates := func(c *vsStatCol) []*cell {
		out := make([]*cell, n)
		if c == nil {
			return out
		}
		for i := 1; i < n; i++ {
			if raw, net, dt, ok := st.Delta(c, i); ok {
				out[i] = &cell{raw / dt, net / dt}
			}
		}
		return out
	}

	// Statement mix, net of the capture, and every write statement (D2).
	if qps := m.Series["qps"]; qps != nil {
		q, sel := rates(col("Questions")), rates(col("Com_select"))
		var wr [][]*cell
		for _, name := range vsWriteStatements {
			wr = append(wr, rates(col(name)))
		}
		vsAddMetric(qps, "questionsNet", "selectNet", "write", "writeOther")
		for i := 1; i < n; i++ {
			p := vsSeriesAt(qps, st.T(i))
			if p == nil {
				continue
			}
			if q[i] != nil {
				p.V["questionsNet"] = q[i].net
			}
			if sel[i] != nil {
				p.V["selectNet"] = sel[i].net
			}
			var all, other float64
			seen := false
			for k, w := range wr {
				if w[i] == nil {
					continue
				}
				seen = true
				all += w[i].raw
				if k >= 3 {
					other += w[i].raw
				}
			}
			if seen {
				p.V["write"], p.V["writeOther"] = all, other
				// The capture never writes. Where its share was fitted from seconds that
				// held a steady load of somebody else's (Percona Server 8.0.46 lab: a round
				// costs 52, one writer made every second read 67, and the fit took all 67),
				// the statements left over cannot be fewer than the writes counted.
				if net, ok := p.V["questionsNet"]; ok && net < all {
					p.V["questionsNet"] = all
				}
			}
		}
	}

	// The capture's own statements per second, for the chart's caption and the capture bar.
	{
		s := &vsSeries{Metrics: []string{"questions"}, Unit: "/s"}
		for i := 1; i < n; i++ {
			if dt, ok := st.Pair(i); ok {
				s.Points = append(s.Points, vsPoint{T: st.T(i), V: map[string]float64{"questions": st.OwnOf("Questions", i) / dt}})
			}
		}
		put("ownLoad", s)
	}

	// Table scans and temporary tables, net of the capture.
	for key, name := range map[string]string{"handlerReadRndNext": "Handler_read_rnd_next", "tmpDiskTables": "Created_tmp_disk_tables"} {
		if s := m.Series[key]; s != nil {
			r := rates(col(name))
			vsAddMetric(s, "net")
			for i := 1; i < n; i++ {
				if p := vsSeriesAt(s, st.T(i)); p != nil && r[i] != nil {
					p.V["net"] = r[i].net
				}
			}
		}
	}

	// D11: temporary tables and how many of them spilled. Both ways of spilling count: a
	// table converted to an on-disk one, and TempTable overflowing its RAM into mapped
	// files (which Created_tmp_disk_tables does not see).
	{
		s := &vsSeries{Metrics: []string{"created", "disk", "hitMaxRam", "spillPct"}, Unit: "/s",
			src: map[string]string{"created": "Created_tmp_tables", "disk": "Created_tmp_disk_tables", "hitMaxRam": "TempTable_count_hit_max_ram"}}
		cr, dk, hm := rates(col("Created_tmp_tables")), rates(col("Created_tmp_disk_tables")), rates(col("TempTable_count_hit_max_ram"))
		for i := 1; i < n; i++ {
			if cr[i] == nil {
				continue
			}
			v := map[string]float64{"created": cr[i].net}
			spill := 0.0
			if dk[i] != nil {
				v["disk"] = dk[i].net
				spill += dk[i].net
			}
			if hm[i] != nil {
				v["hitMaxRam"] = hm[i].raw
				spill += hm[i].raw
			}
			if cr[i].net > 0 {
				v["spillPct"] = math.Min(math.Round(spill/cr[i].net*1000)/10, 100)
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		put("tmpTables", s)
	}

	// D1: write transactions per second. The binary log's transaction cache is used once
	// per write transaction; without the binary log, two-phase prepares (two per
	// transaction with it on, measured) or the transaction id.
	{
		s := &vsSeries{Metrics: []string{"perSec"}, Unit: "/s"}
		src, div := col("Binlog_cache_use"), 1.0
		if c := src; c == nil || c.Constant() {
			switch {
			case col("Handler_prepare") != nil && !col("Handler_prepare").Constant():
				src, div = col("Handler_prepare"), 2
			case col("Innodb_max_trx_id") != nil:
				src = col("Innodb_max_trx_id")
			}
		}
		r := rates(src)
		for i := 1; i < n; i++ {
			if r[i] != nil {
				s.Points = append(s.Points, vsPoint{T: st.T(i), V: map[string]float64{"perSec": r[i].raw / div}})
			}
		}
		put("writeTrx", s)
	}

	// D3: rows read per row changed.
	{
		s := &vsSeries{Metrics: []string{"ratio", "read", "changed"}, Unit: ""}
		rd := rates(col("Innodb_rows_read"))
		ch := [][]*cell{rates(col("Innodb_rows_inserted")), rates(col("Innodb_rows_updated")), rates(col("Innodb_rows_deleted"))}
		for i := 1; i < n; i++ {
			if rd[i] == nil {
				continue
			}
			changed := 0.0
			for _, c := range ch {
				if c[i] != nil {
					changed += c[i].raw
				}
			}
			v := map[string]float64{"read": rd[i].raw, "changed": changed}
			if changed > 0 {
				v["ratio"] = math.Round(rd[i].raw/changed*10) / 10
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		put("rowsPerChange", s)
	}

	// D9: the average row-lock wait inside each second (Innodb_row_lock_time_avg is since
	// start-up and says nothing about now).
	if s := m.Series["rowLockWaits"]; s != nil {
		w, tm := col("Innodb_row_lock_waits"), col("Innodb_row_lock_time")
		vsAddMetric(s, "avgWaitMs")
		for i := 1; i < n; i++ {
			p := vsSeriesAt(s, st.T(i))
			dw, _, _, okW := st.Delta(w, i)
			dtm, _, _, okT := st.Delta(tm, i)
			if p != nil && okW && okT && dw > 0 {
				p.V["avgWaitMs"] = math.Round(dtm/dw*10) / 10
			}
		}
	}

	// D10: connection churn.
	{
		s := &vsSeries{Metrics: []string{"connections", "threadsCreated", "threadsCached"}, Unit: "/s"}
		cn, tc, cached := rates(col("Connections")), rates(col("Threads_created")), col("Threads_cached")
		for i := 1; i < n; i++ {
			if cn[i] == nil {
				continue
			}
			v := map[string]float64{"connections": cn[i].net}
			if tc[i] != nil {
				v["threadsCreated"] = tc[i].raw
			}
			if x, ok := cached.at(i); ok {
				v["threadsCached"] = x
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		put("connChurn", s)
	}

	// D12: binary log bytes per second. The position starts again at a rotation; Delta
	// leaves a fall out.
	{
		s := &vsSeries{Metrics: []string{"perSec"}, Unit: "B/s"}
		r := rates(col("Binlog_snapshot_position"))
		for i := 1; i < n; i++ {
			if r[i] != nil {
				s.Points = append(s.Points, vsPoint{T: st.T(i), V: map[string]float64{"perSec": r[i].raw}})
			}
		}
		put("binlogBytes", s)
	}

	// D13: rows read by access path, and the share that went through an index lookup.
	{
		metrics := []string{"keyPct", "key", "next", "prev", "first", "last", "rnd", "rndNext"}
		s := &vsSeries{Metrics: metrics, Unit: "/s"}
		rs := map[string][]*cell{}
		for k, name := range vsHandlerReads {
			rs[k] = rates(col(name))
		}
		for i := 1; i < n; i++ {
			v := map[string]float64{}
			all := 0.0
			for k, r := range rs {
				if r[i] != nil {
					v[k] = r[i].net
					all += r[i].net
				}
			}
			if len(v) == 0 {
				continue
			}
			if all > 0 {
				v["keyPct"] = math.Round((v["key"]+v["next"]+v["prev"])/all*1000) / 10
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		put("readPaths", s)
	}

	// D14: statements run inside stored programs (Queries counts them, Questions does not).
	{
		s := &vsSeries{Metrics: []string{"perSec"}, Unit: "/s"}
		qr, qn := col("Queries"), col("Questions")
		for i := 1; i < n; i++ {
			a, _, dt, okA := st.Delta(qr, i)
			b, _, _, okB := st.Delta(qn, i)
			if okA && okB {
				s.Points = append(s.Points, vsPoint{T: st.T(i), V: map[string]float64{"perSec": math.Max(a-b, 0) / dt}})
			}
		}
		put("storedStmts", s)
	}
}
