// InnoDB, every second, from counters the page did not read: redo against its limit, waits
// for a free page, I/O in flight, how far purge is behind, a large transaction passing, and
// a replica applying rows by scanning.
package main

import (
	"fmt"
	"math"
	"sort"
)

const (
	// vsRedoCritPct / vsRedoWarnPct: the checkpoint age as a share of InnoDB's own limit
	// (Innodb_checkpoint_max_age). Past the limit InnoDB makes writers wait for the flush.
	vsRedoCritPct  = 90.0
	vsRedoWarnPct  = 75.0
	vsRedoCritSecs = 3
	// vsWaitFreeWarn: threads that had to wait for a free buffer-pool page, per second.
	vsWaitFreeWarn = 10.0
	// vsPurgeLagWarn: transactions purge has not reached, when that is still growing.
	vsPurgeLagWarn = 100000.0
	// vsViewHeldSecs / vsViewHeldTrx: a read view open this long, this many transactions
	// behind, holds purge back.
	vsViewHeldSecs = 30
	vsViewHeldTrx  = 10000.0
	// vsLargeTrxBytes: bytes of binary log written, or received by a replica, in one second
	// that make a transaction "large".
	vsLargeTrxBytes = 32 << 20
	// vsApplyScanRatio: rows read for each row changed on a replica that takes no reads.
	vsApplyScanRatio = 200.0
)

// deriveInnodbMeasures builds the per-second InnoDB series and the events only they can see.
func deriveInnodbMeasures(m *vsModel, st *vsStatus) {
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

	// D4, D5: redo against its limit, every second.
	{
		age, limit := col("Innodb_checkpoint_age"), col("Innodb_checkpoint_max_age")
		basis := "the checkpoint age against InnoDB's own limit (Innodb_checkpoint_max_age), every second"
		if age == nil || limit == nil {
			// Without Percona's counters: redo in use against the redo log's capacity. The
			// limit proper is below the capacity, so this reads low near the top.
			age, limit = col("Innodb_redo_log_logical_size"), col("Innodb_redo_log_capacity_resized")
			basis = "redo in use (Innodb_redo_log_logical_size) against the redo log's capacity, every second; InnoDB's own limit is somewhat below the capacity"
		}
		s := &vsSeries{Metrics: []string{"pct", "age", "limit", "writtenPerSec", "etaSec"}, Unit: "%"}
		written := col("Innodb_os_log_written")
		for i := 0; i < n; i++ {
			a, okA := age.at(i)
			l, okL := limit.at(i)
			if !okA || !okL || l <= 0 {
				continue
			}
			v := map[string]float64{"pct": math.Round(a/l*1000) / 10, "age": a, "limit": l}
			if raw, _, dt, ok := st.Delta(written, i); ok {
				v["writtenPerSec"] = raw / dt
			}
			// Seconds until the limit at the pace of the last three seconds, while rising.
			if i >= 3 {
				if b, ok := age.at(i - 3); ok && st.T(i) > st.T(i-3) && !st.Restart(i) && !st.Restart(i-1) && !st.Restart(i-2) {
					if grow := (a - b) / float64(st.T(i)-st.T(i-3)); grow > 0 && a < l {
						v["etaSec"] = math.Round((l - a) / grow)
					}
				}
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		if len(s.Points) > 1 {
			m.Series["redo"] = s
			m.Available["redo"] = true
			m.RedoBasis = basis
		}
	}

	// D7, D8: buffer-pool pressure. A thread waiting for a free page is the pool being too
	// small for what is being read right now, stated by InnoDB rather than inferred from a
	// ratio; pages made young against not young says whether the reads are a working set
	// or a scan passing through.
	{
		s := &vsSeries{Metrics: []string{"waitFree", "madeYoung", "madeNotYoung"}, Unit: "/s",
			src: map[string]string{"waitFree": "Innodb_buffer_pool_wait_free", "madeYoung": "Innodb_buffer_pool_pages_made_young", "madeNotYoung": "Innodb_buffer_pool_pages_made_not_young"}}
		wf, my, mny := col("Innodb_buffer_pool_wait_free"), col("Innodb_buffer_pool_pages_made_young"), col("Innodb_buffer_pool_pages_made_not_young")
		for i := 1; i < n; i++ {
			raw, _, dt, ok := st.Delta(wf, i)
			if !ok {
				continue
			}
			v := map[string]float64{"waitFree": raw / dt}
			if y, _, _, ok := st.Delta(my, i); ok {
				v["madeYoung"] = y / dt
			}
			if y, _, _, ok := st.Delta(mny, i); ok {
				v["madeNotYoung"] = y / dt
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		put("bpPressure", s)
	}

	// N7: I/O InnoDB has asked for and is waiting on.
	{
		s := &vsSeries{Metrics: []string{"reads", "writes", "fsyncs", "logFsyncs"}, Unit: ""}
		cs := map[string]*vsStatCol{"reads": col("Innodb_data_pending_reads"), "writes": col("Innodb_data_pending_writes"),
			"fsyncs": col("Innodb_data_pending_fsyncs"), "logFsyncs": col("Innodb_os_log_pending_fsyncs")}
		for i := 0; i < n; i++ {
			v := map[string]float64{}
			for k, c := range cs {
				if x, ok := c.at(i); ok {
					v[k] = x
				}
			}
			if len(v) > 0 {
				s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
			}
		}
		if len(s.Points) > 1 {
			m.Series["ioPending"] = s
			m.Available["ioPending"] = true
		}
	}

	// D6: how far purge is behind, and how old the oldest read view is, in transactions.
	{
		s := &vsSeries{Metrics: []string{"trx", "snapshot"}, Unit: ""}
		mx, pg, ov := col("Innodb_max_trx_id"), col("Innodb_purge_trx_id"), col("Innodb_oldest_view_low_limit_trx_id")
		for i := 0; i < n; i++ {
			a, okA := mx.at(i)
			b, okB := pg.at(i)
			if !okA || !okB {
				continue
			}
			v := map[string]float64{"trx": math.Max(a-b, 0)}
			if o, ok := ov.at(i); ok && o > 0 { // 0: no read view is open
				v["snapshot"] = math.Max(a-o, 0)
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		if len(s.Points) > 1 {
			m.Series["purgeLag"] = s
			m.Available["purgeLag"] = true
		}
	}

	// D17: pages flushed per second; the share of innodb_io_capacity_max is added once the
	// variables are read (finishInnodbMeasures).
	{
		s := &vsSeries{Metrics: []string{"pages", "pctOfMax"}, Unit: "/s", src: map[string]string{"pages": "Innodb_buffer_pool_pages_flushed"}}
		fl := col("Innodb_buffer_pool_pages_flushed")
		for i := 1; i < n; i++ {
			if raw, _, dt, ok := st.Delta(fl, i); ok {
				s.Points = append(s.Points, vsPoint{T: st.T(i), V: map[string]float64{"pages": raw / dt}})
			}
		}
		put("flushing", s)
	}

	// D16: TLS handshakes that began and did not finish.
	{
		s := &vsSeries{Metrics: []string{"accepted", "failed"}, Unit: "/s"}
		acc, fin := col("Ssl_accepts"), col("Ssl_finished_accepts")
		for i := 1; i < n; i++ {
			a, _, dt, okA := st.Delta(acc, i)
			f, _, _, okF := st.Delta(fin, i)
			if !okA || !okF {
				continue
			}
			failed := math.Max(a-f, 0)
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: map[string]float64{"accepted": f / dt, "failed": failed / dt}})
			if failed > 0 {
				m.Events = append(m.Events, vsEvent{T: st.T(i), Sample: i + 1, Kind: "connections", Var: "Ssl_accepts",
					Title:  fmt.Sprintf("%.0f TLS handshake(s) failed", failed),
					Detail: "Ssl_accepts moved and Ssl_finished_accepts did not: a client began a TLS handshake and it did not complete (a protocol version or cipher the server refuses, a certificate the client rejects, or a port scanner). The error log has the reason at log_error_verbosity=3.",
					Level:  vsWarn, N: failed})
			}
		}
		if seriesMax(s, "failed") > 0 {
			m.Series["tls"] = s
			m.Available["tls"] = true
		}
	}

	// N9: a large transaction passed. On the source it is the binary log growing by tens of
	// megabytes in one second (with its cache spilling to disk); on a replica it is that
	// many bytes arriving in one second.
	{
		pos, spill := col("Binlog_snapshot_position"), col("Binlog_cache_disk_use")
		recv := col("Bytes_received")
		for i := 1; i < n; i++ {
			if raw, _, _, ok := st.Delta(pos, i); ok && raw >= vsLargeTrxBytes {
				detail := "The binary log grew by this much in one second: one transaction, written at its commit."
				if d, _, _, ok := st.Delta(spill, i); ok && d > 0 {
					detail += " Its changes outgrew binlog_cache_size and were staged on disk first (Binlog_cache_disk_use moved)."
				}
				detail += " Replicas receive and apply it as one unit; expect them to fall behind by about the time it took to run here."
				m.Events = append(m.Events, vsEvent{T: st.T(i), Sample: i + 1, Kind: "size", Var: "Binlog_snapshot_position",
					Title: fmt.Sprintf("Large transaction written: %s of binary log in one second", humanBytes(raw)), Detail: detail, Level: vsWarn, N: raw})
				continue
			}
			if raw, _, _, ok := st.Delta(recv, i); ok && raw >= vsLargeTrxBytes {
				m.Events = append(m.Events, vsEvent{T: st.T(i), Sample: i + 1, Kind: "size", Var: "Bytes_received",
					Title:  fmt.Sprintf("Large transaction received: %s in one second", humanBytes(raw)),
					Detail: "This server received this much in one second. On a replica that is one large transaction arriving from the source; it is applied as one unit and the replica lags until it is done.",
					Level:  vsWarn, N: raw})
			}
		}
	}
}

// vsRedoRead is the redo finding from the per-second series: the peak share of the limit,
// the seconds above each bound, and the level.
func vsRedoRead(m *vsModel) (level, headline string, ok bool) {
	s := m.Series["redo"]
	if s == nil {
		return "", "", false
	}
	peak, n90, n75, limit := 0.0, 0, 0, 0.0
	eta := 0.0 // D5: the fewest seconds to the limit at the pace of the moment, once half way there
	for _, p := range s.Points {
		pct := p.V["pct"]
		if e, ok := p.V["etaSec"]; ok && pct >= 50 && e > 0 && (eta == 0 || e < eta) {
			eta = e
		}
		if pct > peak {
			peak = pct
		}
		if l := p.V["limit"]; l > limit {
			limit = l
		}
		if pct >= vsRedoCritPct {
			n90++
		}
		if pct >= vsRedoWarnPct {
			n75++
		}
	}
	headline = fmt.Sprintf("checkpoint age peaked at %.1f%% of its limit (%s)", peak, humanBytes(limit))
	switch {
	case n90 >= vsRedoCritSecs:
		return vsCrit, headline + fmt.Sprintf("; %d of %d s above %.0f%%", n90, len(s.Points), vsRedoCritPct), true
	case n75 > 0:
		headline += fmt.Sprintf("; %d of %d s above %.0f%%", n75, len(s.Points), vsRedoWarnPct)
		if eta > 0 {
			headline += fmt.Sprintf("; at its fastest rise the limit was %.0f s away", eta)
		}
		return vsWarn, headline, true
	}
	if peak >= 50 && eta > 0 {
		headline += fmt.Sprintf("; at its fastest rise the limit was %.0f s away", eta)
	}
	return vsOK, headline, true
}

const vsRedoMeans = "How much redo has been written since the last checkpoint, against the point at which " +
	"InnoDB stops letting writers run ahead of the flush. Read every second from the status " +
	"counters: the two readings per iteration in SHOW ENGINE INNODB STATUS miss the peaks."

func vsRedoAction(level string) string {
	switch level {
	case vsCrit:
		return "The redo log was at its limit for seconds at a time: writers were waiting for pages to be " +
			"flushed so the checkpoint could move. Raise innodb_redo_log_capacity (it costs only disk " +
			"space); if the limit is still reached with a large redo log, the storage cannot flush as " +
			"fast as the workload writes."
	case vsWarn:
		return "The redo log came close to its limit. A longer burst of the same writes reaches it, and " +
			"writers then wait for the flush. Raising innodb_redo_log_capacity is cheap insurance."
	}
	return "Plenty of headroom for this write rate."
}

// adviseBufferPoolPressure is N6.
func adviseBufferPoolPressure(m *vsModel) *vsVerdict {
	s := m.Series["bpPressure"]
	if s == nil {
		return nil
	}
	// A counter that should stand still is judged by its mean (the total, per second) and by
	// how many seconds it moved in, not by a median.
	wf, peak := seriesMean(s, "waitFree"), seriesMax(s, "waitFree")
	frac, _ := vsPersistence(s, "waitFree", func(x float64) bool { return x > 0 })
	young, notYoung := seriesMedian(s, "madeYoung"), seriesMedian(s, "madeNotYoung")
	means := "Threads that needed a buffer-pool page and found none free, so they waited for one to be " +
		"flushed or evicted (Innodb_buffer_pool_wait_free). It is InnoDB saying the pool is too small " +
		"for what is being read at this moment, where the miss ratio only implies it."
	found := fmt.Sprintf("%s waits/s for a free page (peak %s)", compactNum(wf), compactNum(peak))
	if young+notYoung > 0 {
		found += fmt.Sprintf(" · pages kept %s/s, passed over %s/s", compactNum(young), compactNum(notYoung))
	}
	if wf >= vsWaitFreeWarn && frac >= 0.2 {
		todo := "Reads are waiting for pages to be freed: the pool is smaller than the data being read. " +
			"Raise innodb_buffer_pool_size if memory allows."
		if notYoung >= 20*math.Max(young, 1) {
			todo += " Most pages read were not kept (they were not read again soon): large scans are " +
				"passing through the pool, so the statements doing them are the first thing to fix."
		}
		return advice(vsWarn, means, found, todo)
	}
	return advice(vsOK, means, found, "No thread waited for a free page to speak of.")
}

// adviseIOPending is N7.
func adviseIOPending(m *vsModel) *vsVerdict {
	s := m.Series["ioPending"]
	if s == nil {
		return nil
	}
	peak, busy := 0.0, 0
	for _, p := range s.Points {
		sum := p.V["reads"] + p.V["writes"] + p.V["fsyncs"] + p.V["logFsyncs"]
		if sum > peak {
			peak = sum
		}
		if sum >= 4 {
			busy++
		}
	}
	means := "Reads, writes and fsyncs InnoDB has asked the operating system for and not yet got back, " +
		"at the instant of each sample. A device that keeps up shows 0 or 1."
	found := fmt.Sprintf("up to %.0f in flight; 4 or more in %d of %d samples", peak, busy, len(s.Points))
	if busy*5 >= len(s.Points) && peak >= 8 {
		return advice(vsInfo, means, found, "InnoDB had I/O queued on the device for a good part of the capture: the storage, not the server, is setting the pace. Read with the disk charts.")
	}
	return advice(vsOK, means, found, "InnoDB was not waiting on the device.")
}

// advisePurgeLag is N8.
func advisePurgeLag(m *vsModel) *vsVerdict {
	s := m.Series["purgeLag"]
	if s == nil || len(s.Points) < 4 {
		return nil
	}
	peak := seriesMax(s, "trx")
	q := len(s.Points) / 4
	head, tail := medianOf(s.Points[:q], "trx"), medianOf(s.Points[len(s.Points)-q:], "trx")
	means := "Transactions purge has not reached yet (Innodb_max_trx_id less Innodb_purge_trx_id), and how " +
		"far behind the oldest open read view is, every second. The history list length says the same " +
		"in undo records but is only seen twice per iteration."
	found := fmt.Sprintf("purge %s transactions behind at peak (%s at the start of the capture, %s at its end)", compactNum(peak), compactNum(head), compactNum(tail))
	// A read view that stays open: the snapshot's age grows by exactly what is committed.
	held, heldAge := 0, 0.0
	run := 0
	for i := 1; i < len(s.Points); i++ {
		a, okA := s.Points[i-1].V["snapshot"]
		b, okB := s.Points[i].V["snapshot"]
		if okA && okB && b >= a && b > 0 {
			if run++; run > held {
				held, heldAge = run, b
			}
		} else {
			run = 0
		}
	}
	if held >= vsViewHeldSecs && heldAge >= vsViewHeldTrx {
		return advice(vsWarn, means, found+fmt.Sprintf(" · a read view stayed open for at least %d s and is %s transactions old", held, compactNum(heldAge)),
			"A transaction is holding a snapshot open, and purge cannot pass it: undo grows and reads of "+
				"changed rows get slower until it ends. The transaction table below names the oldest one.")
	}
	if peak >= vsPurgeLagWarn && tail > head*1.2 {
		return advice(vsWarn, means, found,
			"Purge is falling further behind as the capture goes on, with no long read view holding it: "+
				"the write rate is above what purge clears. It catches up when the load eases; if it "+
				"does not, look at innodb_purge_threads and at the I/O it has to wait for.")
	}
	return advice(vsOK, means, found, "Purge is keeping up.")
}

// adviseApplyScan is N10: a replica that reads thousands of rows for every row it changes
// is finding each row by scanning, because the table has no key the applier can use.
func adviseApplyScan(m *vsModel) *vsVerdict {
	s := m.Series["rowsPerChange"]
	if s == nil || m.Capture == nil || m.Capture.Role != "replica" {
		return nil
	}
	var ratios []float64
	for _, p := range s.Points {
		if p.V["changed"] > 0 {
			ratios = append(ratios, p.V["ratio"])
		}
	}
	if len(ratios) < 10 {
		return nil
	}
	sort.Float64s(ratios)
	ratio := ratios[len(ratios)/2]
	// Reads that clients asked for are not the applier's.
	sel := 0.0
	if q := m.Series["qps"]; q != nil {
		sel = seriesMedian(q, "selectNet")
	}
	means := "Rows InnoDB read for each row it changed, on a replica. Applying a row event means finding " +
		"the row first: by its primary key that is one read, and without a usable key it is a scan of " +
		"the table for every row."
	found := fmt.Sprintf("%s rows read for every row changed, over %d s of applying", compactNum(ratio), len(ratios))
	if ratio < vsApplyScanRatio || sel >= 20 {
		return advice(vsOK, means, found, "The applier is finding its rows by key.")
	}
	lvl := vsWarn
	todo := "The table being changed has no primary key (or no key the applier can use), so every row " +
		"event scans for its row and the apply rate falls as the table is read again and again. Add " +
		"a primary key on the source; until then the replica cannot keep up with changes to that table."
	if lag := adviseReplicationLag(m); lag != nil && (lag.Level == vsWarn || lag.Level == vsCrit) {
		lvl = vsCrit
		todo = "This is why the replica is behind. " + todo
	}
	return advice(lvl, means, found, todo)
}

// finishInnodbMeasures adds what needs the server's variables: pages flushed as a share of
// innodb_io_capacity_max (D17).
func finishInnodbMeasures(m *vsModel) {
	s := m.Series["flushing"]
	max, ok := m.varNum("innodb_io_capacity_max")
	if s == nil || !ok || max <= 0 {
		return
	}
	for i := range s.Points {
		s.Points[i].V["pctOfMax"] = math.Round(s.Points[i].V["pages"]/max*1000) / 10
	}
}

// adviseFlushing is D17: flushing against its ceiling.
// vsFlushOverPct: flushing this far past innodb_io_capacity_max, in percent, is not paced
// flushing any more. The lab's lowest second while redo was full was 1,160%.
const vsFlushOverPct = 150.0

func adviseFlushing(m *vsModel) *vsVerdict {
	s := m.Series["flushing"]
	if s == nil {
		return nil
	}
	pages, peak := seriesMedian(s, "pages"), seriesMax(s, "pages")
	means := "Pages InnoDB wrote from the buffer pool to the data files each second. " +
		"innodb_io_capacity_max is the most it lets itself flush in a second while it paces the work; " +
		"when the redo log has no room left it stops pacing and flushes as fast as the storage takes."
	max, ok := m.varNum("innodb_io_capacity_max")
	if !ok || max <= 0 {
		return advice(vsInfo, means, fmt.Sprintf("%s pages/s flushed (peak %s)", compactNum(pages), compactNum(peak)), "innodb_io_capacity_max is not in this capture, so this cannot be put against its ceiling.")
	}
	// at: seconds at the ceiling (90% to 150% of it; paced flushing after a load read 124%
	// to 130% of the setting in the lab, for four seconds); over: seconds well past it. Lab
	// (Percona Server 9.7.4, innodb_io_capacity_max=100, an 8 MB redo log, four writers):
	// 4,000 to 6,500 pages a second, 40 to 65 times the ceiling, in every second the
	// checkpoint age stood at its limit. The ceiling does not hold when redo is full.
	at, over := 0, 0
	var overSum float64
	for _, p := range s.Points {
		switch pct := p.V["pctOfMax"]; {
		case pct >= vsFlushOverPct:
			over++
			overSum += p.V["pages"]
		case pct >= 90:
			at++
		}
	}
	found := fmt.Sprintf("%s pages/s flushed (peak %s, %.0f%% of innodb_io_capacity_max %s)", compactNum(pages), compactNum(peak), peak/max*100, compactNum(max))
	lvl, _, redoOK := vsRedoRead(m)
	pressed := redoOK && (lvl == vsWarn || lvl == vsCrit)
	// Pages flushed to free a page for a query (LRU flushing) are in the same counter and
	// are not bound by the ceiling either. Lab: a 256 MB redo log and a 128 MB buffer pool,
	// 6,800 pages a second against a ceiling of 400 with 20 waits a second for a free page.
	bp := ""
	if w := m.Series["bpPressure"]; w != nil && seriesMean(w, "waitFree") > 0 {
		bp = "; here queries also waited for free pages (the buffer pool finding), and pages flushed for them are not bound by the ceiling either"
	}
	switch {
	case over >= 5 && pressed:
		return advice(lvl, means, fmt.Sprintf("%s pages/s flushed in %d of %d s, %.0f times innodb_io_capacity_max (%s): InnoDB was flushing as fast as it could, not at the pace it was set",
			compactNum(overSum/float64(over)), over, len(s.Points), overSum/float64(over)/max, compactNum(max)),
			"Flushing passes its own ceiling when InnoDB stops pacing it: the redo log is at its limit (the redo finding) and it flushes to make room while writers wait"+bp+". "+
				"The ceiling is not what held it back, so raising it changes nothing here. Give the redo log room (innodb_redo_log_capacity), and set innodb_io_capacity to what the device sustains so that flushing starts before the log is full.")
	case at >= 5 && pressed:
		return advice(vsWarn, means, found+fmt.Sprintf("; at the ceiling in %d of %d s", at, len(s.Points)),
			"Flushing ran at its ceiling while the redo log was close to its limit: the setting, not the storage, was the brake. If the device has room (the disk charts), raise innodb_io_capacity_max.")
	}
	return advice(vsOK, means, found, "Flushing has headroom under its ceiling.")
}
