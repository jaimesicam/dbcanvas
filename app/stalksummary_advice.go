package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Per-chart advisors.
//
// The Verdicts card at the top of the report answers "what is wrong with this
// server". It cannot answer the question a reader has while looking at any
// individual chart, which is "what am I looking at, is this number good, and
// what would I change". A correct line on a graph is not self-explanatory:
// nobody arrives knowing that a full buffer pool is normal, that a checkpoint
// age of 11 MB is either fine or nearly fatal depending on a setting three
// panels away, or that "disk reads" from InnoDB may never have touched a disk.
//
// So each chart gets an advisor: what the chart measures, what *this* capture's
// numbers say, and what to change if they say something bad. They share the
// vsVerdict shape and levels with the top-level rules, and they read the same
// already-parsed series — an advisor never re-derives anything.
//
// Every one of them returns nil when its data is absent, so a capture missing a
// file simply has no advice for it rather than advice built on zeroes.

// advisorRules maps a chart key to the rule explaining it. The key is what the
// frontend looks the advisor up by, next to the chart it belongs to.
var advisorRules = map[string]func(*vsModel) *vsVerdict{
	"cpu":                adviseCPU,
	"memory":             adviseMemory,
	"swap":               adviseSwap,
	"disk":               adviseDisk,
	"bufferPoolPages":    adviseBufferPoolPages,
	"bufferPoolReads":    adviseBufferPoolReads,
	"innodbIO":           adviseInnodbIO,
	"fsyncs":             adviseFsyncs,
	"handlerReadRndNext": adviseScans,
	"historyList":        adviseHistoryList,
	"checkpointAge":      adviseCheckpointAge,
	"rowLockWaits":       adviseRowLockWaits,
	"threads":            adviseThreads,
	"qps":                adviseQPS,
	"innodbRowOps":       adviseRowOps,
	"tmpDiskTables":      adviseTmpDiskTables,
	"slowQueries":        adviseSlowQueries,
	"abortedConns":       adviseAbortedConns,
	"networkThroughput":  adviseNetworkThroughput,
	"sockQueues":         adviseSockQueues,
	"replicationLag":     adviseReplicationLag,
	"galera":             adviseGalera,
	"innodbTrx":          adviseOldestTransaction,
	"tcp":                adviseTCPRetransmits,
	"errorLog":           adviseErrorLog,
	"tableCache":         adviseTableCache,
	"metadataLocks":      adviseMetadataLocks,
	"diskSpace":          adviseDiskSpace,
	"writeStall":         adviseWriteStall,
	"bufferPoolPressure": adviseBufferPoolPressure,
	"ioPending":          adviseIOPending,
	"purgeLag":           advisePurgeLag,
	"applyScan":          adviseApplyScan,
	"galeraConflicts":    adviseGaleraConflicts,
	"flushing":           adviseFlushing,
	"semiSync":           adviseSemiSync,
	"threadPool":         adviseThreadPool,
	"queryCache":         adviseQueryCache,
	"myRocks":            adviseMyRocks,
	"groupReplication":   adviseGroupReplication,
}

func computeAdvisors(m *vsModel) {
	m.Advisors = map[string]vsVerdict{}
	for key, rule := range advisorRules {
		if v := rule(m); v != nil {
			v.ID = key
			m.Advisors[key] = *v
		}
	}
}

// advice is the shared constructor: every advisor says what the chart measures
// before it says anything about this capture, because the explanation is half
// the point.
func advice(level, means, found, todo string) *vsVerdict {
	v := &vsVerdict{Level: level, Headline: found, Detail: means, Means: means, Action: todo}
	if todo != "" {
		v.Detail += " " + todo
	}
	return v
}

// ---- operating system ----

func adviseCPU(m *vsModel) *vsVerdict {
	if m.CPU == nil || m.CPU.Overall == nil {
		return nil
	}
	s := m.CPU.Overall
	usr, sys := seriesMedian(s, "usr"), seriesMedian(s, "sys")
	iowait, steal := seriesMedian(s, "iowait"), seriesMedian(s, "steal")
	busy := 100 - seriesMedian(s, "idle")
	means := "Where processor time went. `user` is query execution, `system` is kernel work " +
		"(I/O submission, network, context switching), `iowait` is time idle *because* it was " +
		"waiting for storage, and `steal` is time a hypervisor gave to somebody else."
	found := fmt.Sprintf("%.0f%% busy — user %.0f%%, system %.0f%%, iowait %.0f%%", busy, usr, sys, iowait)

	switch {
	case steal >= 5:
		return advice(vsWarn, means, found+fmt.Sprintf(", steal %.0f%%", steal),
			"Steal time means this guest is not getting the CPU it asked for; nothing tuned "+
				"inside the database will fix that. Take it up with the hypervisor or move the instance.")
	case iowait >= 20:
		return advice(vsWarn, means, found,
			"A fifth of the time is spent waiting on storage rather than working. Look at the "+
				"buffer pool and disk panels: the fix is almost always to ask the disks for less, "+
				"not to add CPU.")
	case busy >= 85:
		return advice(vsWarn, means, found,
			"Close to the ceiling, and with little iowait this is genuine work. Check the "+
				"statement table for queries examining far more rows than they return — that is "+
				"the usual source of CPU nobody meant to spend.")
	case sys > usr && sys >= 20:
		return advice(vsInfo, means, found,
			"More time in the kernel than in query execution, which usually means very many small "+
				"queries or connections rather than expensive ones. Connection pooling and batching "+
				"help here where query tuning will not.")
	}
	return advice(vsOK, means, found,
		"Comfortable, with little time lost to waiting. High CPU is not by itself a fault — "+
			"a busy server delivering throughput is what you want.")
}

func adviseMemory(m *vsModel) *vsVerdict {
	s := m.Series["memory"]
	if s == nil {
		return nil
	}
	used, cache := seriesMedian(s, "used"), seriesMedian(s, "cache")
	free := seriesMedian(s, "free")
	total := used + cache + seriesMedian(s, "buff") + free
	means := "How the machine's memory is spent. `cache` is the operating system's page cache, " +
		"which holds file data InnoDB has read — memory that is available to be reclaimed, and " +
		"also the reason a buffer pool miss may cost nothing."
	found := fmt.Sprintf("%.0f MB used, %.0f MB cache, %.0f MB free", used, cache, free)
	swapping := false
	if sw := m.Series["swap"]; sw != nil {
		swapping = seriesMax(sw, "in")+seriesMax(sw, "out") > 0
	}
	// Little free memory is the design of a dedicated server with a large pool and O_DIRECT;
	// it is only a finding when the machine is also swapping.
	if total > 0 && free/total < 0.02 && cache/total < 0.05 && swapping {
		return advice(vsWarn, means, found,
			"Very little free and very little reclaimable cache: this machine is genuinely out "+
				"of memory, and the next allocation is a swap or an OOM kill. Reduce "+
				"innodb_buffer_pool_size or move something off this host.")
	}
	return advice(vsOK, means, found,
		"There is memory to reclaim here. Note that a large page cache is what lets InnoDB "+
			"read misses cost far less than the buffer pool miss ratio suggests — see the "+
			"InnoDB vs device I/O panel.")
}

func adviseSwap(m *vsModel) *vsVerdict {
	s := m.Series["swap"]
	if s == nil {
		return nil
	}
	used := seriesMedian(s, "used")
	in, out := seriesMedian(s, "in"), seriesMedian(s, "out")
	means := "Swap in use, and pages moving to and from it. A database keeps its hot data in " +
		"memory on purpose; swapping that memory to disk defeats the entire design."
	found := fmt.Sprintf("%.0f MB in use, %.0f in / %.0f out", used, in, out)
	switch {
	case in > 0 || out > 0:
		return advice(vsCrit, means, found,
			"Pages are actively moving through swap while the database runs. This is the worst "+
				"thing on this page: latency will be wild and unpredictable. Cut "+
				"innodb_buffer_pool_size until it stops, and consider vm.swappiness=1.")
	case used > 0:
		return advice(vsInfo, means, found,
			"Something was swapped out earlier and has not come back. Not costing anything right "+
				"now, but it means memory was overcommitted at some point.")
	}
	return advice(vsOK, means, "none in use", "Nothing swapped, which is what you want.")
}

func adviseDisk(m *vsModel) *vsVerdict {
	if m.Disk == nil || m.Disk.Overall == nil {
		return nil
	}
	s := m.Disk.Overall
	util := seriesMedianSkipFirst(s, "util")
	rAwait, wAwait := seriesMedianSkipFirst(s, "rAwait"), seriesMedianSkipFirst(s, "wAwait")
	rkb, wkb := seriesMedianSkipFirst(s, "rKBs"), seriesMedianSkipFirst(s, "wKBs")
	means := "How hard the block devices were working. `util` is the share of time the device " +
		"had a request in flight, and `await` is how long each request took end to end. On SSDs " +
		"util saturates long before the device does, so latency is the more honest signal."
	found := fmt.Sprintf("util %.0f%% · read %.0f KB/s, write %.0f KB/s · await %.1f/%.1f ms",
		util, rkb, wkb, rAwait, wAwait)
	// Latency, judged against this device's own quiet seconds and required to persist;
	// %util alone is not a finding (a device serving requests in parallel reads 100% long
	// before it is full).
	quiet := vsQuietAwait(s)
	slowFrac, _ := vsPersistence(s, "rAwait", func(x float64) bool { return x >= 20 })
	slowFracW, _ := vsPersistence(s, "wAwait", func(x float64) bool { return x >= 20 })
	aw := math.Max(rAwait, wAwait)
	switch {
	case math.Max(slowFrac, slowFracW) >= 1.0/3:
		return advice(vsCrit, means, found,
			"Requests are taking tens of milliseconds for a third of the capture or more, which "+
				"is a device at or past its limit. Either reduce the I/O (a bigger buffer pool is "+
				"usually the cheapest way) or move to faster storage.")
	case aw >= 5 && quiet > 0 && aw >= 4*quiet:
		return advice(vsWarn, means, found+fmt.Sprintf(" · %.1f ms in its quiet seconds", quiet),
			"Requests take several times longer than this device does when it is quiet: it is "+
				"queueing. Look at what is writing (the InnoDB I/O and fsync panels) before "+
				"blaming the hardware.")
	case util >= 80:
		return advice(vsInfo, means, found,
			"Busy nearly all the time by %util, but latency stayed near its quiet level, so the "+
				"device still had capacity: %util cannot see requests served in parallel.")
	}
	return advice(vsOK, means, found, "Storage has headroom during this capture.")
}

func adviseNetworkThroughput(m *vsModel) *vsVerdict {
	s := m.Series["networkThroughput"]
	if s == nil {
		return nil
	}
	in, out := seriesMedian(s, "received"), seriesMedian(s, "sent")
	means := "Bytes MySQL received from and sent to clients. Sustained high `sent` with modest " +
		"query rates means large result sets."
	found := fmt.Sprintf("%s/s in, %s/s out", humanBytes(in), humanBytes(out))
	if out > 50<<20 {
		return advice(vsWarn, means, found,
			"Tens of megabytes a second going back to clients. Look for SELECTs without a LIMIT, "+
				"or applications fetching columns they discard — this is bandwidth and latency "+
				"nobody is using.")
	}
	return advice(vsOK, means, found, "Result sets are a reasonable size for this query rate.")
}

func adviseSockQueues(m *vsModel) *vsVerdict {
	s := m.Series["sockQueues"]
	if s == nil {
		return nil
	}
	recv, send := seriesMedian(s, "recvBacklog"), seriesMedian(s, "sendBacklog")
	means := "Sockets with data sitting in a kernel queue. A receive backlog means MySQL is not " +
		"reading requests fast enough; a send backlog means clients are not reading results fast enough."
	found := fmt.Sprintf("%.0f recv-Q, %.0f send-Q", recv, send)
	if recv+send >= 5 {
		return advice(vsWarn, means, found,
			"Sustained backlog on several sockets. If it is receive-side, the server is saturated; "+
				"if send-side, the bottleneck is the client or the network, not the database.")
	}
	return advice(vsOK, means, found, "Nothing is queueing in the kernel.")
}

// ---- InnoDB ----

func adviseBufferPoolPages(m *vsModel) *vsVerdict {
	s := m.Series["bufferPool"]
	if s == nil {
		return nil
	}
	free, total := seriesMedian(s, "freePages"), seriesMedian(s, "totalPages")
	dirty, data := seriesMedian(s, "dirtyPages"), seriesMedian(s, "dataPages")
	means := "How the buffer pool's pages are used. `free` are pages never yet allocated, " +
		"`data` hold table and index pages, `dirty` hold changes not yet written to disk. " +
		"A pool that has filled is normal and expected — it is what a cache is for."
	found := fmt.Sprintf("%.0f data, %.0f dirty, %.0f free of %.0f", data, dirty, free, total)
	dirtyPct := 0.0
	if data > 0 {
		dirtyPct = dirty / data * 100
	}
	switch {
	case total > 0 && free/total*100 >= bufferPoolRoomyPct:
		return advice(vsOK, means, found,
			fmt.Sprintf("%.0f%% of the pool has never been allocated, so it is larger than this "+
				"workload needs. There is nothing to gain by raising it.", free/total*100))
	case dirtyPct >= vsMaxDirtyPct(m):
		return advice(vsWarn, means, found+fmt.Sprintf(" · above innodb_max_dirty_pages_pct=%.0f", vsMaxDirtyPct(m)),
			"Most of what the pool holds is unwritten changes. If flushing cannot keep up, "+
				"InnoDB will start forcing it and write latency will spike — check "+
				"innodb_io_capacity and innodb_max_dirty_pages_pct.")
	}
	return advice(vsOK, means, found,
		"The pool is full, which is the normal steady state. Whether it is big *enough* is a "+
			"question the read-miss panel answers, not this one.")
}

func adviseBufferPoolReads(m *vsModel) *vsVerdict {
	s := m.Series["bufferPool"]
	if s == nil {
		return nil
	}
	req, miss := seriesMedian(s, "readReqPerSec"), seriesMedian(s, "diskReadPerSec")
	ratio := seriesMedian(s, "missRatioPct")
	means := "Logical reads against the pool, and how many of them did not find their page in " +
		"it. The second number is `Innodb_buffer_pool_reads`, which counts *misses* — despite " +
		"its reputation it does not tell you anything went to a disk."
	found := fmt.Sprintf("%s requests/s, %s misses/s (%.2f%%)", compactNum(req), compactNum(miss), ratio)
	switch {
	case ratio >= 5:
		return advice(vsCrit, means, found,
			"The working set is much larger than the pool. Raise innodb_buffer_pool_size if the "+
				"memory exists — but check the next panel first, because if the page cache is "+
				"absorbing these misses the win will be smaller than the ratio suggests.")
	case ratio >= 1:
		return advice(vsWarn, means, found,
			"A steady minority of reads misses. Worth raising innodb_buffer_pool_size if there "+
				"is spare memory; worth reducing rows examined either way.")
	}
	return advice(vsOK, means, found,
		"Essentially everything is served from memory. Buffer pool size is not limiting this "+
			"workload — and note that a ratio this low can also mean nothing is reading the "+
			"data at all.")
}

func adviseInnodbIO(m *vsModel) *vsVerdict {
	io := m.Series["innodbIO"]
	if io == nil {
		return nil
	}
	innodb := seriesMedian(io, "read") / (1 << 20)
	written := seriesMedian(io, "written") / (1 << 20)
	device := 0.0
	if m.Disk != nil && m.Disk.Overall != nil {
		device = seriesMedianSkipFirst(m.Disk.Overall, "rKBs") / 1024
	}
	means := "InnoDB's own I/O counters beside what the block devices actually served. These " +
		"two should agree; when they do not, the operating system's page cache is answering " +
		"reads that InnoDB believes it made to storage."
	found := fmt.Sprintf("InnoDB reads %.0f MiB/s, writes %.0f MiB/s · devices served %.0f MiB/s",
		innodb, written, device)
	method := m.vars["innodb_flush_method"]
	if innodb >= 1 && device < innodb*0.75 {
		todo := "Treat the buffer pool miss ratio as a sizing signal, not a cost: these misses " +
			"are being served from RAM. The same ratio on a machine with less free memory would " +
			"be far more expensive."
		if method != "" && !strings.EqualFold(method, "O_DIRECT") {
			todo += fmt.Sprintf(" innodb_flush_method=%s is what puts the page cache in the path; "+
				"under O_DIRECT these two numbers converge and the miss ratio starts costing "+
				"what it appears to.", method)
		}
		return advice(vsWarn, means, found, todo)
	}
	return advice(vsOK, means, found,
		"The counters agree, so buffer pool misses here really are disk I/O and the miss ratio "+
			"can be read at face value.")
}

func adviseFsyncs(m *vsModel) *vsVerdict {
	s := m.Series["fsyncs"]
	if s == nil {
		return nil
	}
	data, log := seriesMedian(s, "data"), seriesMedian(s, "log")
	means := "Durability calls per second. Every commit that must survive a power cut costs an " +
		"fsync, and how many depends on sync_binlog and innodb_flush_log_at_trx_commit."
	sb, hasSB := m.varNum("sync_binlog")
	ft, hasFT := m.varNum("innodb_flush_log_at_trx_commit")
	found := fmt.Sprintf("%s data fsyncs/s, %s log fsyncs/s", compactNum(data), compactNum(log))
	if hasSB && hasFT {
		found += fmt.Sprintf(" · sync_binlog=%.0f, innodb_flush_log_at_trx_commit=%.0f", sb, ft)
	}
	if data+log >= 300 {
		todo := "A high fsync rate is the price of per-commit durability. If this workload can " +
			"tolerate losing the last second of commits on a power cut — a test rig, a replica, " +
			"a rebuildable dataset — sync_binlog=0 and innodb_flush_log_at_trx_commit=2 will cut " +
			"it sharply. On anything holding data you cannot lose, leave both at 1 and buy the " +
			"throughput elsewhere. Batching commits reduces fsyncs without weakening durability at all."
		return advice(vsInfo, means, found, todo)
	}
	if hasSB && hasFT && sb == 0 && ft != 1 {
		return advice(vsWarn, means, found,
			"Both durability settings are relaxed, so a power cut or a crash of the host can "+
				"lose recent commits and leave the binlog behind the data. Correct for a lab, "+
				"wrong for anything you would miss.")
	}
	return advice(vsOK, means, found, "Durability is not costing much at this commit rate.")
}

func adviseScans(m *vsModel) *vsVerdict {
	s := m.Series["handlerReadRndNext"]
	if s == nil {
		return nil
	}
	rows := seriesMedian(s, "perSec")
	raw := rows
	if indexOf(s.Metrics, "net") >= 0 {
		rows = seriesMedian(s, "net") // the capture's own status listings are table scans too
	}
	means := "Rows read by walking a table in order rather than by looking them up — " +
		"`Handler_read_rnd_next`. It counts full *table* scans only, so an expensive full " +
		"*index* scan does not appear here at all."
	found := fmt.Sprintf("%s rows/s", compactNum(rows))
	if raw-rows >= 1 {
		found += fmt.Sprintf(" (%s/s counted, less the capture's own %s/s)", compactNum(raw), compactNum(raw-rows))
	}
	todo := "Cross-check against the statement table below, which is sorted by rows examined " +
		"and catches both kinds."
	if rows >= scanRowsPerSecWarn {
		return advice(vsWarn, means, found,
			"Tables are being walked repeatedly. Once the rows are cached this costs CPU rather "+
				"than I/O, so it hides behind a healthy buffer pool while still being the most "+
				"expensive thing the server does. "+todo)
	}
	return advice(vsOK, means, found, "Little unindexed scanning. "+todo)
}

func adviseHistoryList(m *vsModel) *vsVerdict {
	s := m.Series["historyList"]
	if s == nil {
		return nil
	}
	max := seriesMax(s, "value")
	slope := vsHistorySlope(s)
	means := "Old row versions InnoDB is keeping so that open transactions still see a " +
		"consistent snapshot. Purge removes them once no transaction needs them."
	found := fmt.Sprintf("peaked at %s undo records, %+.0f/s over the capture", compactNum(max), slope)
	// A large value that is not growing is a backlog from before the capture, being worked
	// off (or merely not yet purged); it is worth a note, not a warning about now.
	if slope <= 0 && max >= 1e6 {
		return advice(vsInfo, means, found,
			"Large but not growing during the capture: the backlog is from before it. If it "+
				"stays flat for hours, a transaction is still holding an old snapshot open.")
	}
	switch {
	case max >= 1e7:
		return advice(vsCrit, means, found,
			"Purge is badly behind, which usually means a very long-running transaction is "+
				"holding a snapshot open. Find it in the transaction table below and end it; "+
				"until then the undo log keeps growing and reads get slower.")
	case max >= 1e6:
		return advice(vsWarn, means, found,
			"Purge is falling behind. Look for long transactions — a session left idle inside "+
				"a transaction is the usual cause — or raise innodb_purge_threads.")
	}
	return advice(vsOK, means, found, "Purge is keeping up.")
}

func adviseCheckpointAge(m *vsModel) *vsVerdict {
	// Every second against InnoDB's own limit, when the status file has it (N1).
	if lvl, head, ok := vsRedoRead(m); ok {
		return advice(lvl, vsRedoMeans, head, vsRedoAction(lvl))
	}
	s := m.Series["checkpointAge"]
	if s == nil {
		return nil
	}
	age := seriesMax(s, "age")
	means := "How much redo has been written since the last checkpoint. What matters is not the " +
		"byte count but its share of the redo log, because that is what decides how close " +
		"InnoDB is to having to flush synchronously."
	capacity, ok := m.redoCapacityBytes()
	if !ok || capacity <= 0 {
		return advice(vsInfo, means, humanBytes(age)+" at peak",
			"The redo log size is not in this capture, so this cannot be judged. It is "+
				"innodb_redo_log_capacity on 8.0.30 and later.")
	}
	pct := age / capacity * 100
	found := fmt.Sprintf("%.1f%% of %s at peak", pct, humanBytes(capacity))
	switch {
	case pct >= 75:
		return advice(vsCrit, means, found,
			"Close to the point where InnoDB forces synchronous flushing and write throughput "+
				"collapses. Raise innodb_redo_log_capacity — it costs only disk space, and a "+
				"larger redo log lets writes be absorbed and flushed in a smoother pattern.")
	case pct >= 50:
		return advice(vsWarn, means, found,
			"Over half consumed at peak, which leaves little room for a burst. Raising "+
				"innodb_redo_log_capacity is cheap insurance.")
	}
	return advice(vsOK, means, found, "Plenty of headroom for this write rate.")
}

// vsMaxDirtyPct is innodb_max_dirty_pages_pct (90 by default since 8.0), the point past
// which InnoDB flushes aggressively — dirty pages are judged against it, not a fixed 70%.
func vsMaxDirtyPct(m *vsModel) float64 {
	if v, ok := m.varNum("innodb_max_dirty_pages_pct"); ok && v > 0 {
		return v
	}
	return 90
}

func adviseRowLockWaits(m *vsModel) *vsVerdict {
	s := m.Series["rowLockWaits"]
	if s == nil {
		return nil
	}
	waits := seriesMedian(s, "perSec")
	means := "How often a statement had to wait for a row lock another transaction held. " +
		"Sustained waits are the precursor to deadlocks and to unpredictable latency."
	found := fmt.Sprintf("%s waits/s", compactNum(waits))
	// How long a wait lasted during the capture, not since start-up (Innodb_row_lock_time_avg).
	if avg, peak := seriesMean(s, "avgWaitMs"), seriesMax(s, "avgWaitMs"); avg > 0 {
		found += fmt.Sprintf(" · a wait lasted %s ms on average in this capture, %s ms in its worst second", compactNum(avg), compactNum(peak))
	}
	if waits >= 1 {
		return advice(vsWarn, means, found,
			"Transactions are contending for the same rows. Shorten them — do the reads before "+
				"opening the transaction, commit as soon as the write is done — and make sure "+
				"the statements involved use an index, since a scan takes far more locks than "+
				"it needs.")
	}
	return advice(vsOK, means, found, "Almost no contention.")
}

func adviseThreads(m *vsModel) *vsVerdict {
	s := m.Series["threads"]
	if s == nil {
		return nil
	}
	running, connected := seriesMedian(s, "running"), seriesMedian(s, "connected")
	means := "`connected` is how many clients hold a connection; `running` is how many are " +
		"actually executing at this instant. Running is the one that reflects load."
	found := fmt.Sprintf("%.0f running of %.0f connected", running, connected)
	if m.Series["threadPool"] != nil {
		// Lab (Percona Server 9.7.4, pool-of-threads): `Threads_running` read 2 with one client
		// connected, so it is not a count of busy clients here.
		means += " With the thread pool on, a statement that cannot start waits in the pool's queue and is not " +
			"a running thread: read the thread pool panel for the queue."
	}
	// The ceiling first: refused connections are an outage for whoever was refused, and
	// they happen in bursts the median never sees.
	peak := seriesMax(s, "connected")
	maxConn, haveMax := m.varNum("max_connections")
	refused := 0.0
	if r := m.Series["connRefused"]; r != nil {
		for _, p := range r.Points {
			refused += p.V["perSec"]
		}
	}
	if refused >= 1 {
		f := fmt.Sprintf("%.0f connections refused (max_connections reached); peak %.0f connected", refused, peak)
		if haveMax {
			f += fmt.Sprintf(" of %.0f", maxConn)
		}
		// N14: the burst outran the thread cache too.
		for _, e := range m.Events {
			if e.Var == "Threads_cached" {
				f += fmt.Sprintf(" · the thread cache ran empty at %s (%.0f threads created in that second)", vsClockT(e.T), e.N)
				break
			}
		}
		return advice(vsCrit, means, f,
			"Clients were turned away with \"Too many connections\". Raising max_connections only "+
				"moves the ceiling: find what opened them all at once (the processlist shows who "+
				"and what they were waiting on) — a pool sized above the server's limit, a retry "+
				"storm after a slowdown, or sessions piling up behind a lock. Note the capture's "+
				"own collectors are refused too, so samples may be missing for the same seconds.")
	}
	if haveMax && maxConn > 0 && peak >= 0.9*maxConn {
		return advice(vsWarn, means, fmt.Sprintf("peak %.0f connected of max_connections %.0f", peak, maxConn),
			"Within a tenth of the connection limit at peak: the next burst is refused.")
	}
	if lvl, f, todo := vsThreadsRunning(m, running); lvl != "" {
		return advice(lvl, means, f+fmt.Sprintf(" · %.0f connected", connected), todo)
	}
	if connected > 0 && running/connected < 0.05 && connected >= 100 {
		return advice(vsInfo, means, found,
			"Many connections, almost none doing anything. Idle connections still cost memory "+
				"and a thread each — a pool would use far fewer.")
	}
	return advice(vsOK, means, found, "Concurrency is healthy.")
}

func adviseQPS(m *vsModel) *vsVerdict {
	s := m.Series["qps"]
	if s == nil {
		return nil
	}
	q := seriesMedian(s, "questions")
	sel, ins := seriesMedian(s, "select"), seriesMedian(s, "insert")
	upd, del := seriesMedian(s, "update"), seriesMedian(s, "delete")
	means := "Statements per second and their mix. This is the number to compare between two " +
		"captures — every other panel explains it, but this is what actually got delivered."
	found := fmt.Sprintf("%s queries/s — %s select, %s insert, %s update, %s delete",
		compactNum(q), compactNum(sel), compactNum(ins), compactNum(upd), compactNum(del))
	// Writes the three counters above do not see: INSERT ... SELECT, REPLACE, multi-table
	// UPDATE and DELETE, LOAD DATA. Judged by the mean, because they come in bursts.
	if other := seriesMean(s, "writeOther"); other >= 0.05 {
		found += fmt.Sprintf(", %s other writes (INSERT ... SELECT, REPLACE, multi-table, LOAD)", compactNum(other))
	}
	if net, own := vsNetQPS(m); own > 0 {
		found += fmt.Sprintf(" · %s/s net of the capture's own %s/s", compactNum(net), compactNum(own))
	}
	return advice(vsInfo, means, found,
		"On its own this is neither good nor bad. Pin this capture as a baseline and load "+
			"another to see whether a change actually helped.")
}

func adviseRowOps(m *vsModel) *vsVerdict {
	s := m.Series["innodbRowOps"]
	if s == nil {
		return nil
	}
	read := seriesMedian(s, "read")
	written := seriesMedian(s, "inserted") + seriesMedian(s, "updated") + seriesMedian(s, "deleted")
	means := "Rows InnoDB touched, as against statements executed. The ratio between rows read " +
		"and rows returned to clients is the single best measure of wasted work."
	found := fmt.Sprintf("%s rows read/s, %s rows written/s", compactNum(read), compactNum(written))
	if r := m.Series["myRocks"]; r != nil {
		// Lab: Innodb_rows_* stood still while a MyRocks table took 12,000 rows a second.
		found += fmt.Sprintf(" · MyRocks tables, not counted here: %s rows read/s, %s written/s",
			compactNum(seriesMedian(r, "read")), compactNum(seriesMedian(r, "inserted")+seriesMedian(r, "updated")+seriesMedian(r, "deleted")))
	}
	if q := m.Series["qps"]; q != nil {
		if qps := seriesMedian(q, "questions"); qps > 0 && read/qps > 1000 {
			return advice(vsWarn, means, found,
				fmt.Sprintf("That is about %s rows read for every statement, which means most "+
					"statements are examining far more than they can plausibly return. The "+
					"statement table below names the worst; the fix is nearly always an index.",
					compactNum(read/qps)))
		}
	}
	return advice(vsOK, means, found, "Rows touched are in proportion to the work requested.")
}

func adviseTmpDiskTables(m *vsModel) *vsVerdict {
	s := m.Series["tmpDiskTables"]
	if s == nil {
		return nil
	}
	total := seriesMedian(s, "perSec")
	own, how := vsOwnTmpDisk(m)
	n := math.Max(total-own, 0)
	if indexOf(s.Metrics, "net") >= 0 {
		// Counted sample by sample from the collectors' own statements.
		n = seriesMedian(s, "net")
		own, how = math.Max(total-n, 0), "counted from its own statements in each sample"
	}
	means := "Temporary tables that spilled to disk because they outgrew the in-memory limit. " +
		"Caused by sorts, GROUP BY, DISTINCT and UNION over more rows than will fit. " +
		"pt-stalk's own performance_schema and information_schema reads create about two a " +
		"second on any server, so that much is taken off before this is judged."
	found := fmt.Sprintf("%s/s", compactNum(total))
	if own > 0 {
		found = fmt.Sprintf("%s/s, of which ~%s/s is the capture's own (%s)", compactNum(total), compactNum(own), how)
	}
	if t := m.Series["tmpTables"]; t != nil {
		if hit := seriesMean(t, "hitMaxRam"); hit > 0 {
			found += fmt.Sprintf(" · %s/s more overflowed TempTable's memory into mapped files", compactNum(hit))
			n += hit
		}
	}
	if n >= 1 {
		return advice(vsWarn, means, found,
			"Queries are spilling to disk. Raising tmp_table_size and max_heap_table_size helps "+
				"if the spills are marginal, but the real fix is usually an index that lets the "+
				"sort or grouping be satisfied in order, or returning fewer rows.")
	}
	return advice(vsOK, means, found, "Nothing meaningful spilling to disk.")
}

// vsOwnTmpDisk is the capture's own rate of on-disk temporary tables. With windowed digests
// it is read from the capture's own statements; without, it is the rate measured on an
// idle PS 9.7 with pt-stalk 3.7 (2/s), which is what every quiet lab capture showed.
func vsOwnTmpDisk(m *vsModel) (float64, string) {
	if m.DigestsWindow == "capture" && m.Capture != nil && m.Capture.To > m.Capture.From {
		var own float64
		for _, d := range m.Digests {
			if d["own"] != "" {
				own += num(d["tmpDiskTables"])
			}
		}
		// The digest table is a top 30 by rows examined, so the capture's own small
		// statements are often below the cut; never take less than the measured rate.
		if r := own / float64(m.Capture.To-m.Capture.From); r > vsOwnTmpDiskMeasured {
			return r, "from its statements in the digest table"
		}
	}
	return vsOwnTmpDiskMeasured, "measured on an idle server"
}

const vsOwnTmpDiskMeasured = 2

func adviseSlowQueries(m *vsModel) *vsVerdict {
	s := m.Series["slowQueries"]
	if s == nil {
		return nil
	}
	n := seriesMedian(s, "perSec")
	threshold := ""
	if v, ok := m.varNum("long_query_time"); ok {
		// %g, not %.0f: long_query_time is a float and sub-second values are
		// common. Rounding 0.05 to "0" reads as "everything is logged", which is
		// a different server from the one being described. Caught on a live capture
		// running long_query_time=0.05.
		threshold = fmt.Sprintf(" (long_query_time=%gs)", v)
	}
	means := "Statements that ran longer than long_query_time. The threshold is a setting, so " +
		"zero here can mean a fast server or simply a generous limit."
	found := fmt.Sprintf("%s/s%s", compactNum(n), threshold)
	if n > 0 {
		return advice(vsWarn, means, found,
			"Queries are crossing the slow threshold. The slow log will name them; the statement "+
				"table below ranks them by rows examined, which is usually the same list.")
	}
	return advice(vsOK, means, found,
		"None logged. If that seems too good, check what long_query_time is set to.")
}

func adviseAbortedConns(m *vsModel) *vsVerdict {
	s := m.Series["abortedConns"]
	if s == nil {
		return nil
	}
	// Both should stand still; a median would read 0 for anything short of failing in most
	// seconds. The mean is the total over the capture, per second.
	clients, connects := seriesMean(s, "clients"), seriesMean(s, "connects")
	means := "`Aborted_connects` is connection attempts that never authenticated; " +
		"`Aborted_clients` is established connections that vanished without closing cleanly."
	found := fmt.Sprintf("%s clients/s, %s connects/s", compactNum(clients), compactNum(connects))
	// Split by cause. Refusals at max_connections are the threads panel's finding; what
	// remains with no Connection_errors_* behind it is a client that connected and left
	// without logging in — the signature of a TCP health check from a proxy or balancer,
	// which arrives at a steady rate and is not a fault.
	var causes []string
	other := 0.0
	if e := m.Series["connErrors"]; e != nil {
		for _, k := range []string{"accept", "internal", "peerAddress", "select"} {
			if r := seriesMean(e, k); r > 0 {
				causes = append(causes, fmt.Sprintf("%s %s/s", k, compactNum(r)))
				other += r
			}
		}
		// Refusals at max_connections are not in Aborted_connects (measured: it stayed at 1
		// while 599 connections were refused), so nothing is taken off for them.
		if r := seriesMean(e, "maxConnections"); r > 0 {
			found += fmt.Sprintf(" · separately, %s/s refused at max_connections (see threads)", compactNum(r))
		}
	}
	if len(causes) > 0 {
		found += " · " + strings.Join(causes, ", ")
	}
	// TLS handshakes that began and did not finish are failed connects with a cause.
	tlsFailed := 0.0
	if t := m.Series["tls"]; t != nil {
		for i := 1; i < len(t.Points); i++ {
			tlsFailed += t.Points[i].V["failed"] * math.Max(float64(t.Points[i].T-t.Points[i-1].T), 1)
		}
		if len(t.Points) > 0 {
			tlsFailed += t.Points[0].V["failed"]
		}
		if tlsFailed > 0 {
			found += fmt.Sprintf(" · %.0f TLS handshakes failed", tlsFailed)
		}
	}
	steady := false
	if connects >= 1 {
		if frac, _ := vsPersistence(s, "connects", func(x float64) bool { return x >= 1 }); frac >= 0.8 && other == 0 && connects <= 2 && m.Series["connErrors"] != nil {
			steady = true
		}
	}
	switch {
	case steady:
		return advice(vsInfo, means, found,
			"A steady trickle of connections that never log in, with no connection errors behind "+
				"them: usually a proxy's or load balancer's TCP health check. Check the error log "+
				"(with log_error_verbosity=3) for the host before treating it as a fault.")
	case connects >= 1:
		return advice(vsWarn, means, found,
			"Connections are failing before they authenticate — wrong credentials, a missing "+
				"grant or TLS trouble. The error log (log_error_verbosity=3) names the user and host.")
	case clients >= 1:
		return advice(vsInfo, means, found,
			"Clients are disappearing without closing. Usually an application not closing "+
				"connections, or a timeout (wait_timeout, or something in between) cutting them.")
	}
	return advice(vsOK, means, found, "Connections are clean.")
}

func adviseReplicationLag(m *vsModel) *vsVerdict {
	s := m.Series["replicationLag"]
	r := m.Replica
	if s == nil && r == nil {
		return nil
	}
	means := "How far behind the source this replica is, and whether it is replicating at all. " +
		"A stopped SQL thread reports its lag as NULL, so the lag line simply ends; the thread " +
		"state is what says the replica has stopped."
	// A stopped thread outranks any lag figure: the replica is not catching up at all.
	if r != nil && (r.SQLStopped > 0 || r.IOStopped > 0) {
		which, errno, msg := "SQL (apply)", r.SQLErrno, r.SQLError
		if r.SQLStopped == 0 {
			which, errno, msg = "I/O (receive)", r.IOErrno, r.IOError
		}
		stopped := r.SQLStopped
		if stopped < r.IOStopped {
			stopped = r.IOStopped
		}
		found := fmt.Sprintf("%s thread stopped in %d of %d samples", which, stopped, r.Samples)
		if errno != "" {
			found += " · error " + errno
		}
		act := "Replication has stopped, and every read served here is getting staler by the second. "
		switch errno {
		case "1062", "1032":
			act += "Error " + errno + " is a row the replica already has (1062) or is missing (1032): " +
				"something wrote to this replica directly. Find what (read_only / super_read_only " +
				"off, a client pointed at the wrong host), fix the row, and only then START REPLICA; " +
				"skipping the transaction leaves the data different from the source."
		case "":
			act += "No error number was reported: the thread may have been stopped by hand (STOP REPLICA)."
		default:
			act += "Last error: " + msg
		}
		if (errno == "1062" || errno == "1032") && msg != "" {
			act += " Server said: " + truncate(msg, 300)
		}
		return advice(vsCrit, means, found, act)
	}
	if s == nil {
		return advice(vsOK, means, "both threads running; no lag figure reported", "Replicating.")
	}
	max := seriesMax(s, "seconds")
	if r != nil && r.Delay > 0 {
		// A replica told to stay SOURCE_DELAY seconds behind is on time at that lag.
		means += fmt.Sprintf(" This replica is configured with SOURCE_DELAY=%.0f, which is subtracted.", r.Delay)
		ss := &vsSeries{Metrics: s.Metrics, Unit: s.Unit}
		for _, p := range s.Points {
			ss.Points = append(ss.Points, vsPoint{T: p.T, V: map[string]float64{"seconds": math.Max(p.V["seconds"]-r.Delay, 0)}})
		}
		s, max = ss, math.Max(max-r.Delay, 0)
	}
	// How many samples were at least 5 s behind: a single second of Seconds_Behind_Source
	// is the counter's own granularity (an event committed in the second the sample read
	// it), not lag — every quiet replica in the lab showed it.
	behind := 0
	for _, p := range s.Points {
		if p.V["seconds"] >= vsLagWarnSec {
			behind++
		}
	}
	found := fmt.Sprintf("%.0fs at peak", max)
	switch {
	case max >= 30 && behind >= 3:
		return advice(vsCrit, means, found,
			"Far enough behind to matter for reads and for failover. Usually a single-threaded "+
				"apply against a parallel-writing source, or one large transaction being applied: "+
				"raise replica_parallel_workers, check the replica is not short of I/O, and look "+
				"for a big transaction on the source.")
	case behind >= 3:
		return advice(vsWarn, means, found,
			"Measurable lag for several samples. Tolerable for many uses, but reads here are not current.")
	}
	return advice(vsOK, means, found, "Keeping up with the source (a second or two of Seconds_Behind_Source is the counter's resolution, not lag).")
}

// vsLagWarnSec: below this, Seconds_Behind_Source is noise. It is computed from the
// timestamp of the event being applied, to the second, so an idle replica applying a
// heartbeat-sized write reads 1 s routinely.
const vsLagWarnSec = 5

func adviseGalera(m *vsModel) *vsVerdict {
	s := m.Series["galera"]
	if s == nil {
		return nil
	}
	// The mean, not the median: flow control arrives in bursts, so a node paused
	// a third of the capture shows ~100% on a few samples and 0% on the rest.
	// The median of that is zero — which is how this advisor once reported
	// "keeping up with cluster writes" for a node paused 32.5% of the time.
	paused := seriesMean(s, "flowControlPausedPct")
	recv := seriesMax(s, "recvQueue")
	means := "Cluster replication health. `flow control paused` is the share of time this node " +
		"told the cluster to stop sending because it could not keep up — while paused, the " +
		"whole cluster's write throughput is limited by this node. Note it is reported per " +
		"node: a *writer* being paused means some other member is the slow one, and the queue " +
		"below will be flat here and deep on that member."
	found := fmt.Sprintf("%.1f%% paused, peak recv queue %.0f", paused, recv)
	// What this member's own counters say about its part: the queue against the bound at
	// which it asks for a pause, whether it sent flow control itself, whether it left
	// Synced, and how much of the cluster's writing is done here.
	desyncSecs, sent, queuePct, share := vsGaleraRead(m)
	limit := seriesMax(s, "recvQueueLimit")
	if limit > 0 {
		found += fmt.Sprintf(" (%.0f%% of its limit of %.0f)", queuePct, limit)
	}
	if desyncSecs > 0 {
		found += fmt.Sprintf(" · not Synced for %d s", desyncSecs)
	}
	if sent > 0 {
		found += fmt.Sprintf(" · this member sent flow control %.0f time(s)", sent)
	}
	if share > 0 {
		found += fmt.Sprintf(" · %.0f%% of the cluster's writes originate here", share)
	}
	who := "It is usually the slowest disk in the cluster, or a node doing less apply work in " +
		"parallel — check wsrep_slave_threads and the storage on this member."
	if sent == 0 && m.status.Has("wsrep_flow_control_sent") {
		who = "This member sent no flow control itself (wsrep_flow_control_sent did not move): another " +
			"member asked for the pauses. The slow member is the one whose wsrep_flow_control_sent moved."
	}
	switch {
	case paused >= 10:
		return advice(vsCrit, means, found,
			"The cluster was paused for a tenth of the time or more as seen from this node. "+who)
	case paused >= 1:
		return advice(vsWarn, means, found,
			"Some flow control. Worth watching if writes grow. "+who)
	}
	// A receive queue that only grows: this member stopped applying. Flow control may not
	// follow (a desynced member, or a cluster whose limit is not reached yet), so the queue is
	// the only sign — lab-spx: FLUSH TABLES WITH READ LOCK on one member, queue 0 → 277 in
	// 29 s at about 10 writes a second, flow control 0% throughout.
	// Against the member's own bound where it is known (a quarter of it), not a fixed 50.
	growMin := float64(vsRecvGrowMin)
	if limit > 0 {
		growMin = math.Max(limit/4, 16)
	}
	if grow, secs := vsQueueGrowth(s); grow >= growMin {
		if desyncSecs > 0 {
			return advice(vsWarn, means, found+fmt.Sprintf(" · grew by %.0f in %d s", grow, secs),
				"This member left Synced (desynced: a backup, FLUSH TABLES WITH READ LOCK, an RSU schema "+
					"change, or wsrep_desync) and stopped applying while still receiving. Desynced, it does "+
					"not pause the cluster, so the queue is the only sign; when it resyncs it has this much "+
					"to apply, and if that passes the limit the whole cluster pauses for it. The Events "+
					"card has the second it left and came back.")
		}
		return advice(vsWarn, means, found+fmt.Sprintf(" · grew by %.0f in %d s", grow, secs),
			"This member stopped applying the cluster's writes for those seconds while still "+
				"receiving them: something local held the applier — a global read lock (FLUSH TABLES "+
				"WITH READ LOCK, a backup), a long local transaction or DDL on the tables being "+
				"written. The metadata-lock and thread panels at those seconds say which. If it "+
				"outgrows gcs.fc_limit, the whole cluster pauses.")
	}
	return advice(vsOK, means, found, "The node is keeping up with cluster writes.")
}

// adviseOldestTransaction names the transaction that is holding things up.
//
// This is the advisor adviseHistoryList used to substitute for by telling the
// reader to "find it in the transaction table below" — an instruction to do by
// hand what the capture already contains. It reads two sources, in order of how
// much they can prove:
//
//   - LockWaits, from pt-stalk's INNODB_TRX join, when a lock wait was in
//     progress. This is the strong case: the blocker's thread, its statement,
//     how many transactions it is holding up, and idle_in_trx — seconds the
//     blocking session has been idle *inside* its transaction, which is the
//     "idle in transaction" signal by name.
//   - InnodbTrx otherwise, from SHOW ENGINE INNODB STATUS, which gives an age
//     and a query but cannot say whether anyone is blocked or whether the
//     session is idle or working.
//
// The distinction matters for what to tell someone. A transaction blocking
// others is an outage in progress; a long transaction blocking nobody is a purge
// problem that will surface later as history list growth.
func adviseOldestTransaction(m *vsModel) *vsVerdict {
	if len(m.LockWaits) > 0 {
		w := m.LockWaits[0]
		wait, idle, waiters := num(w["waitSeconds"]), num(w["idleInTrx"]), num(w["waiters"])
		means := "The transaction other transactions are waiting behind. `idle in trx` is how " +
			"long the blocking session sat idle *inside* its transaction — a session that ran " +
			"a statement, never committed, and went quiet."
		where := ""
		if t := w["table"]; t != "" {
			where = " on " + t
		}
		found := fmt.Sprintf("thread %s blocked %.0f transaction(s) for %.0fs%s",
			w["blockingThread"], waiters, wait, where)
		if idle > 0 {
			found += fmt.Sprintf(", idle in trx %.0fs", idle)
		}
		blocking := w["blockingQuery"]
		if blocking == "" {
			blocking = "(no statement — the session is idle, holding locks it already took)"
		}
		switch {
		case idle >= 60:
			return advice(vsCrit, means, found, fmt.Sprintf(
				"A session has been idle inside a transaction for %.0fs while holding locks. "+
					"This is almost always an application that opened a transaction and then "+
					"did something slow — or nothing — without committing. Find thread %s and "+
					"end it, then look for the missing COMMIT. Blocking statement: %s",
				idle, w["blockingThread"], blocking))
		case wait >= 30 || waiters >= 5:
			return advice(vsCrit, means, found, fmt.Sprintf(
				"Transactions have been queued behind this one long enough for users to notice. "+
					"Blocking statement: %s. Shorten it, or take its locks in the same order "+
					"everywhere so waiters do not pile up.", blocking))
		case wait >= 5:
			return advice(vsWarn, means, found, fmt.Sprintf(
				"Measurable lock waiting. Blocking statement: %s", blocking))
		}
		return advice(vsOK, means, found, "Brief waits only — normal for a busy server.")
	}

	// No lock wait. Prefer the INNODB_TRX census, whose age comes from an
	// absolute trx_started and so is not capped by the capture window; fall back
	// to the InnoDB status text only where the census is absent.
	var thread, q, isolation string
	var age, locks float64
	var trueAge bool
	switch {
	case len(m.TrxCensus) > 0:
		t := m.TrxCensus[0]
		thread, q, isolation = t["thread"], t["query"], t["isolation"]
		age, locks, trueAge = num(t["ageSec"]), num(t["rowsLocked"]), true
	case len(m.InnodbTrx) > 0:
		t := m.InnodbTrx[0]
		thread, q = t["thread"], t["query"]
		age, locks = num(t["active"]), num(t["rowLocks"])
	default:
		return nil
	}
	means := "The longest-running transaction open during the capture. Nothing was waiting on " +
		"it — that would appear as a lock wait instead."
	if trueAge {
		means += " The age is real: it comes from the transaction's own start time, so a " +
			"transaction older than the capture still reads its true age."
	} else {
		means += " The age is bounded by the capture window, so this says it ran for at least " +
			"this long, not that it started here."
	}
	found := fmt.Sprintf("thread %s open %s", thread, compactDurationSec(age))
	if locks > 0 {
		found += fmt.Sprintf(", %.0f row locks", locks)
	}
	if isolation != "" {
		found += ", " + isolation
	}
	if q == "" {
		q = "(no statement — idle inside the transaction)"
	}
	switch {
	case age >= 300:
		return advice(vsCrit, means, found, fmt.Sprintf(
			"Open for the whole capture and then some. Purge cannot remove any row version "+
				"newer than this transaction's snapshot, so undo keeps growing for as long as "+
				"it lives — check the history list above. Statement: %s", q))
	case age >= 60:
		return advice(vsWarn, means, found, fmt.Sprintf(
			"Long enough to hold back purge. Statement: %s", q))
	}
	return advice(vsOK, means, found, "No long-running transaction in this capture.")
}

// adviseTCPRetransmits reads the kernel's TCP counters, which is the only place
// in a capture that can see a bad network link.
//
// This exists because of a specific gap. §242 degraded a Galera member's link
// with tc and found that Galera reported nothing: flow control stayed at zero,
// because a slow link starves the receiver rather than flooding it, and the
// stall showed up as a sender-side queue instead. The database's own counters
// genuinely cannot distinguish "the network is dropping packets" from "the
// server is busy". Retransmits can, because the kernel counts them directly.
//
// Thresholds are set against what a healthy datacentre link looks like rather
// than the internet: well under 0.1% on a LAN, and anything approaching a
// percent is a fault somebody should be paged about.
func adviseTCPRetransmits(m *vsModel) *vsVerdict {
	if m.TCP == nil {
		return nil
	}
	sent, retrans := num(m.TCP["segmentsSent"]), num(m.TCP["segmentsRetransmitted"])
	pct := num(m.TCP["retransmitPct"])
	means := "TCP segments the kernel had to send again because they were not acknowledged — " +
		"packet loss, measured by the operating system rather than inferred. This is the one " +
		"signal that separates a bad network from a busy server: a database's own counters " +
		"cannot tell the two apart, and on a replicated cluster a lossy link shows up here " +
		"long before it shows up as replication lag."
	found := fmt.Sprintf("%s of %s segments retransmitted (%.3f%%)",
		compactNum(retrans), compactNum(sent), pct)
	if rst := num(m.TCP["resetsReceived"]); rst > 0 {
		found += fmt.Sprintf(", %.0f resets received", rst)
	}
	if sent == 0 {
		return advice(vsOK, means, "no TCP traffic recorded", "Nothing was sent during the capture.")
	}
	switch {
	case pct >= 1:
		return advice(vsCrit, means, found,
			"This is a faulty link, not a busy one. On a local network anything above a "+
				"fraction of a percent is a hardware, driver or saturation problem — check the "+
				"switch port, the NIC, and whether something else is filling the pipe. Cluster "+
				"members on a link this lossy will eventually be evicted; check the error log "+
				"panel for membership changes.")
	case pct >= 0.1:
		return advice(vsWarn, means, found,
			"Measurable loss for a local network. Worth investigating before it becomes a "+
				"replication problem — retransmits cost latency on every affected statement.")
	}
	return advice(vsOK, means, found, "Negligible loss; the network is not a factor here.")
}

// adviseErrorLog surfaces what the server itself said during the capture.
//
// The error log is the only source that reports cluster membership in words —
// a node being suspected, declared inactive, or evicted. Everything else in this
// report is a counter, and a counter cannot say "this member left".
func adviseErrorLog(m *vsModel) *vsVerdict {
	if len(m.ErrorLog) == 0 {
		return nil
	}
	c := func(k string) float64 { return num(m.ErrorLogCounts[k]) }
	means := "Lines the server wrote to its error log during the capture, filtered to the ones " +
		"that mean something — crashes, cluster membership changes, state transfers, aborted " +
		"connections and errors. Membership lines are the important ones on a cluster: they are " +
		"the only place an eviction is reported in words rather than as a counter that moved."
	var parts []string
	for _, k := range []string{"disk full", "restart", "shutdown", "crash", "membership", "state transfer", "error", "connections", "locking"} {
		if n := c(k); n > 0 {
			parts = append(parts, fmt.Sprintf("%.0f %s", n, k))
		}
	}
	found := strings.Join(parts, ", ")
	if found == "" {
		found = fmt.Sprintf("%d notable lines", len(m.ErrorLog))
	}
	switch {
	case c("disk full") > 0:
		return advice(vsCrit, means, found,
			"A filesystem the server writes to ran out of space: writes to it fail (InnoDB "+
				"errno 28, \"table is full\"), and if it holds the redo log, the binary log or "+
				"the temporary directory, the whole server stops writing. Free space or grow the "+
				"volume first; then find what filled it (the disk-space figures in this capture "+
				"say which filesystem).")
	case c("restart") > 0 && c("shutdown") == 0:
		return advice(vsCrit, means, found,
			"The server started again during the capture with no shutdown before it: it was "+
				"killed (kill -9, the OOM killer, a container or host restart) or it crashed "+
				"without writing anything. Check dmesg / the journal for an OOM kill, and the "+
				"supervisor's log; everything measured across the restart is two servers, not one.")
	case c("restart") > 0:
		return advice(vsWarn, means, found,
			"The server was shut down and started again during the capture. Counters reset at "+
				"the restart and caches start cold; the charts break there.")
	case c("crash") > 0:
		return advice(vsCrit, means, found,
			"The server logged a crash or an assertion failure. Everything else in this report "+
				"is secondary to that — read the lines below and the full error log before "+
				"drawing any conclusion from the graphs.")
	case c("membership") > 0:
		return advice(vsCrit, means, found,
			"Cluster membership changed during the capture: a member was suspected, evicted, or "+
				"the view was reformed. Check the TCP retransmit panel — a lossy link is the "+
				"usual cause, and it is invisible to the database's own replication counters.")
	case c("state transfer") > 0:
		return advice(vsWarn, means, found,
			"A state transfer ran during the capture. An SST is a full copy and is expensive "+
				"for both donor and joiner; frequent ones mean members keep falling too far "+
				"behind to catch up incrementally.")
	case c("error") > 0 || c("connections") > 0:
		return advice(vsWarn, means, found,
			"Errors were logged. The table below has them; anything repeating is worth chasing.")
	}
	return advice(vsOK, means, found, "Nothing alarming in the log for this window.")
}

// adviseTableCache reads the table-open cache, which §239 built a producer for
// (the extra-tables knob) and which had no advisor at all — the condition could
// not be created on demand, so nothing had ever been written to interpret it.
//
// Three counters matter and they are not equivalent. `Opened_tables` is the one
// people quote and the weakest: it is cumulative since startup, so a server that
// opened ten thousand tables an hour ago reads the same as one thrashing now —
// which is why this works from rates over the capture instead. `misses` is a
// table that had to be opened rather than reused. `overflows` is the honest
// signal: a table evicted *because the cache was full*, which is the condition
// itself rather than a proxy for it.
//
// The distinction that decides the advice: a server opening tables steadily with
// no overflows is simply touching many tables, and enlarging the cache changes
// nothing. Overflows mean the cache is too small for the working set of tables,
// and that is the one case where table_open_cache is the fix.
func adviseTableCache(m *vsModel) *vsVerdict {
	s := m.Series["tableCache"]
	if s == nil {
		return nil
	}
	opened := seriesMedian(s, "opened")
	misses := seriesMedian(s, "misses")
	// An overflow is a counter that should stand still: its median is 0 unless the cache
	// overflows in most seconds. The mean is its total over the capture, per second.
	overflows := seriesMean(s, "overflows")
	hits := seriesMedian(s, "hits")
	means := "Table handles being opened rather than reused. `overflows` is the one that " +
		"decides whether the cache is too small: it counts tables evicted because the cache " +
		"was full, as against simply being opened for the first time. A high open rate with no " +
		"overflows means the workload touches many tables, which a bigger cache does not fix."
	found := fmt.Sprintf("%s opens/s, %s misses/s, %s overflows/s",
		compactNum(opened), compactNum(misses), compactNum(overflows))
	if size, ok := m.varNum("table_open_cache"); ok {
		found += fmt.Sprintf(" · table_open_cache=%.0f", size)
	}
	hitPct := 0.0
	if hits+misses > 0 {
		hitPct = hits / (hits + misses) * 100
	}
	switch {
	case overflows >= 10:
		return advice(vsCrit, means, found, fmt.Sprintf(
			"Tables are being evicted from the cache and reopened continuously — the cache is "+
				"far too small for the number of tables this workload touches (hit rate %.1f%%). "+
				"Raise table_open_cache; each entry costs a file descriptor and a little memory, "+
				"so also check open_files_limit. If the table count is itself the problem — a "+
				"table per day or per customer — the schema is the real fix.", hitPct))
	case overflows >= 1:
		return advice(vsWarn, means, found,
			"Some eviction under cache pressure. Raising table_open_cache is cheap and worth "+
				"doing before it becomes the bottleneck.")
	case misses >= 50:
		return advice(vsInfo, means, found, fmt.Sprintf(
			"Tables are being opened steadily but nothing is being evicted (hit rate %.1f%%), so "+
				"the cache is large enough — this is a workload that touches many distinct "+
				"tables. Enlarging table_open_cache would not change anything.", hitPct))
	}
	return advice(vsOK, means, found, "The table cache is holding the working set.")
}

// adviseMetadataLocks reports DDL blocking, which no other panel in this report
// can see.
//
// The mechanism is worth stating because it surprises people: a metadata lock is
// taken by *any* statement touching a table and held for the life of the
// transaction, so a session that ran a single SELECT and then sat there without
// committing will block an ALTER TABLE indefinitely. Worse, the pending
// exclusive lock queues ahead of new readers, so every subsequent query on that
// table stops too. The result is a table that is completely unavailable while
// InnoDB is idle, row locks are zero, and every other chart looks healthy.
func adviseMetadataLocks(m *vsModel) *vsVerdict {
	if len(m.MetadataLocks) == 0 {
		return nil
	}
	var pending, granted int
	objects := map[string]bool{}
	waiters := map[string]bool{}
	holders := map[string]bool{}
	for _, r := range m.MetadataLocks {
		if r["status"] == "PENDING" {
			pending++
			objects[r["object"]] = true
			waiters[r["thread"]] = true
		} else {
			granted++
			holders[r["thread"]] = true
		}
	}
	means := "Metadata locks are taken by any statement that touches a table and held until the " +
		"transaction ends — not just by DDL. A session that ran one SELECT and never committed " +
		"will block an ALTER TABLE forever, and the pending exclusive lock then queues ahead of " +
		"new readers, so the whole table goes unavailable. None of it appears in row locks, " +
		"InnoDB status, or the transaction census."
	obj := ""
	for o := range objects {
		obj = o
		break
	}
	found := fmt.Sprintf("%d pending on %s, %d holder(s)", pending, obj, granted)
	if len(objects) > 1 {
		found = fmt.Sprintf("%d pending across %d tables, %d holder(s)", pending, len(objects), granted)
	}
	if pending == 0 {
		return advice(vsOK, means, found, "Nothing waiting on a metadata lock.")
	}
	return advice(vsCrit, means, found,
		"Something is waiting for a metadata lock, which means that table is effectively "+
			"frozen for everyone. The holders are in the table below — find the session that "+
			"has the table open in an uncommitted transaction and end it, then retry the DDL. "+
			"Use a short lock_wait_timeout on DDL so it fails fast instead of blocking the "+
			"table behind it, and check the open-transactions panel for the session at fault.")
}

// adviseDiskSpace reads pt-stalk's df samples: a filesystem at or near full, or one that
// filled during the capture.
func adviseDiskSpace(m *vsModel) *vsVerdict {
	if len(m.DiskSpace) == 0 {
		return nil
	}
	sort.SliceStable(m.DiskSpace, func(i, j int) bool { return m.DiskSpace[i].PeakPct > m.DiskSpace[j].PeakPct })
	x := m.DiskSpace[0]
	means := "How full each filesystem was, from df once a second. A database stops writing " +
		"the moment its data, redo, binary-log or temporary directory has no space left."
	found := fmt.Sprintf("%s (%s) %.0f%% used at peak", x.Mount, x.Device, x.PeakPct)
	if x.PeakPct-x.FromPct >= 5 {
		found = fmt.Sprintf("%s (%s) went from %.0f%% to %.0f%% during the capture", x.Mount, x.Device, x.FromPct, x.PeakPct)
	}
	switch {
	case x.PeakPct >= 99:
		return advice(vsCrit, means, found, "Full. Every write that lands there fails until space is freed; "+
			"check the error log for what the server did about it.")
	case x.PeakPct >= 95 || x.PeakPct-x.FromPct >= 20:
		return advice(vsWarn, means, found, "Nearly full, or filling fast: find what is writing there "+
			"(binary logs not being purged, a temporary table, a backup) before it is.")
	}
	return advice(vsInfo, means, found, "Over 90% used; worth watching.")
}

// adviseWriteStall finds seconds in which the server stopped committing the writes it was
// otherwise committing steadily: writes per second (Com_insert + Com_update + Com_delete)
// under half their median for two or more seconds in a row, with at least one second at
// nearly nothing. A rate panel's median never shows this — on lab-spx a TOI ALTER stopped
// every member's writes for about three seconds (15/s → 7, 0, 5) inside a 60 s capture
// whose medians read normal.
func adviseWriteStall(m *vsModel) *vsVerdict {
	s := m.Series["qps"]
	if s == nil || len(s.Points) < vsMinSamples {
		return nil
	}
	// Every statement that changes rows (D2), not only the three the chart draws.
	w := func(p vsPoint) float64 {
		if x, ok := p.V["write"]; ok {
			return x
		}
		return p.V["insert"] + p.V["update"] + p.V["delete"]
	}
	var xs []float64
	for _, p := range s.Points {
		xs = append(xs, w(p))
	}
	sorted := append([]float64{}, xs...)
	sort.Float64s(sorted)
	base := sorted[len(sorted)/2]
	if base < 3 {
		return nil // not writing steadily enough to see a stop
	}
	type run struct {
		from, to int
		floor    float64
	}
	var runs []run
	for i := 0; i < len(xs); {
		if xs[i] >= base/2 {
			i++
			continue
		}
		j := i
		floor := xs[i]
		for j < len(xs) && xs[j] < base/2 {
			if xs[j] < floor {
				floor = xs[j]
			}
			j++
		}
		// A dip, not a ramp: writing normally on both sides of it. A capture that starts
		// before the load does, or ends after it, is not a stall.
		before := i >= 2 && xs[i-1] >= base/2 && xs[i-2] >= base/2
		after := j+1 < len(xs) && xs[j] >= base/2 && xs[j+1] >= base/2
		if j-i >= 2 && floor <= base*0.1 && before && after {
			runs = append(runs, run{i, j - 1, floor})
		}
		i = j
	}
	if len(runs) == 0 {
		return nil
	}
	longest := runs[0]
	for _, r := range runs {
		if r.to-r.from > longest.to-longest.from {
			longest = r
		}
	}
	secs := s.Points[longest.to].T - s.Points[longest.from].T + 1
	at := time.Unix(s.Points[longest.from].T, 0).UTC().Format("15:04:05")
	means := "Writes committed per second, against their own median: a stop the medians on the other panels never show."
	found := fmt.Sprintf("writes fell from about %.0f/s to %.0f for %d s from %s", base, longest.floor, secs, at)
	if len(runs) > 1 {
		found += fmt.Sprintf(" (%d stops in the capture)", len(runs))
	}
	todo := "Something stopped the commit path for those seconds. Look at the thread states and the lock panels at that second, and the error log."
	// What the status file saw happen in those seconds, or just before them.
	near := vsEventsNear(m, s.Points[longest.from].T-3, s.Points[longest.to].T+1)
	if len(near) > 0 {
		found += " · in those seconds: " + strings.Join(near, "; ")
	}
	if m.Capture != nil && m.Capture.Role == "galera" {
		todo = "On a Galera member a stop like this is usually cluster-wide: a TOI schema change (ALTER, OPTIMIZE, CREATE INDEX), a very large write-set being certified and applied, or flow control from a member that cannot keep up. The same seconds on the other members, and their error logs, say which."
	}
	lvl := vsWarn
	if secs >= 5 {
		lvl = vsCrit
	}
	v := advice(lvl, means, found, todo)
	return v
}

// vsRecvGrowMin: a receive queue that grew by at least this much without falling back.
const vsRecvGrowMin = 50

// vsQueueGrowth is the largest rise of the receive queue over a run of samples in which it
// never fell, and the run's length in seconds.
func vsQueueGrowth(s *vsSeries) (float64, int) {
	best, bestSecs := 0.0, 0
	start := 0
	for i := 1; i <= len(s.Points); i++ {
		if i == len(s.Points) || s.Points[i].V["recvQueue"] < s.Points[i-1].V["recvQueue"] {
			if g := s.Points[i-1].V["recvQueue"] - s.Points[start].V["recvQueue"]; g > best {
				best, bestSecs = g, int(s.Points[i-1].T-s.Points[start].T)
			}
			start = i
		}
	}
	return best, bestSecs
}
