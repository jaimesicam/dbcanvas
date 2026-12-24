# Stalk Summary

Stalk Summary turns a **pt-stalk** archive from a MySQL-family server into timeline charts,
verdicts and configuration advice. It also compares captures, for example one taken before
a change and one taken after.

Open it from **Diagnose › Stalk Summary** on the rail, at
`#diagnose/pt-stalk`, or with **Investigate › pt-stalk** on a MySQL node.

![Stalk Summary: how the capture was taken, the verdicts and the events of a pt-stalk capture](screenshots/stalk-summary.png)

## Get a capture

- **From a node in a stack.** Open a MySQL-family node (Percona Server, PXC, MySQL, MariaDB),
  go to its **Diagnostics** tab and click **Start capture**. The capture runs `pt-summary`,
  `pt-mysql-summary` and about 90 seconds of `pt-stalk` sampling. When it finishes, click
  **Stalk Summary** to open it on this page, or **Download (.tar.gz)** to keep the file.
  Nodes that run as VMs work the same way.
- **From a node, on this page.** Choose the node under **…or use a node's collected
  capture**, then **Capture now** runs `pt-stalk` on it (two samples of 30 seconds, 30 seconds
  apart, about two minutes in all) and opens the result, and **Analyze the last capture** reads the node's most recent one.
- **Upload.** Drop a pt-stalk `.tar.gz` on the page, or click to choose one (up to 128 MB).
  Archives from any server work, and missing files are skipped instead of failing the
  read. Each file inside the archive is read up to 64 MB, except the per-second status
  file (`-mysqladmin`), which is read whole: every variable of every sample is kept.

Every finished capture from a node is kept under the time it was taken, in **Kept pt-stalk
captures**. Kept captures remain after the node or stack is deleted. Each one has **Open**,
**Download** and **Delete**.

## What it shows

- **Summary**: CPU, RAM, version, uptime, kernel, buffer pool size, `flush_method`, redo
  size, `sync_binlog` and `flush_log_at_trx_commit`, plus a flag if a deadlock was
  detected.
- **This capture**: how the capture was taken and what changes how its numbers should be
  read: restarts, gaps, two iterations that overlap (the repeated seconds are counted
  once), a reset of the status counters (`FLUSH STATUS`), a server still warming up, how
  many queries a second are the capture's own, and whether something else was polling the
  server. For a Galera member it also says when the member left its cluster inside the
  capture (and the last transaction it had committed), when it was the donor of a state
  transfer and of which kind (IST, or SST: a full copy), and when it was sampled while
  receiving an IST.
- **Events**: what was done to the server and what it did, with the second it happened:
  statements such as `ALTER TABLE`, `FLUSH` and `KILL`, Galera state changes and flow
  control, a member leaving, a donor's IST or SST, the write-set cache (gcache) losing its
  history, binary log rotations, refused connections, failed TLS handshakes, large
  transactions and write-sets with their size, lost audit events, requests starved in the
  thread pool, MyRocks write stalls. They are read from the status counters, so they are there even when no
  log is in the archive, and each is marked on the charts.
- **Verdicts**: conclusions drawn from the measurements, each with *What this measures* and
  *What to do*. Examples are buffer pool sizing, whether buffer pool misses reach the disk,
  redo log headroom, rows read without an index, and what the limiting resource is.
- **Configuration**: settings to change, each with **Now** and **Change to**.
- **Charts**:

  | Group | Charts |
  | --- | --- |
  | Operating system | CPU busy (overall and per CPU), Memory, Swap used |
  | Disk | Utilization, throughput, IOPS and latency (overall and per device) |
  | Network | MySQL network throughput, connection states, socket backlog, TCP retransmits |
  | MySQL / InnoDB | Buffer pool pages and reads, buffer pool pressure (waits for a free page), InnoDB I/O against device I/O, InnoDB I/O in flight, durability cost (fsyncs/s), rows scanned without index, history list length, purge lag, redo log against its limit (every second), InnoDB flushing against `innodb_io_capacity_max`, replication lag, rows read per row changed on a replica, row-lock waits, threads, query throughput (with or without the capture's own statements), row operations, temp tables on disk, slow queries, aborted connections, thread states |
  | Galera | Flow control and receive queue, conflicts, write-sets originated and received, gcache reach, who writes, group communication latency |
  | Replication | Semi-synchronous replication (commits acknowledged and not), Group Replication timings (a round of consensus, delivery to a majority) |
  | Plugins and other engines (when in use) | Thread pool (worker threads, queue, and how long a request waited to start), X Protocol statements and sessions, query cache, MyRocks rows and log syncs, audit events |

- **Status** (the second tab): every status variable of the capture in one table, with its
  class, start and end values, change, median and peak rate, a sparkline and a note on what
  it is for. Filter to the ones that moved, to events and markers, or to variables the
  catalogue does not have. Drag across the chart at the top to select a stretch of time,
  and the table is ordered by what was most different inside it. Click the dot beside a
  variable to pin it as a chart; pinned variables are also lanes at the top of the
  **Charts** tab, beside the other charts. With a baseline pinned, the table also shows the baseline
  and can be ordered by the difference. **Open these variables in Status**, under a
  finding's evidence, opens the tab at those variables and that second.
- **Tables** (click a column to sort): statements by rows examined, MySQL processlist
  (consolidated per thread and query), lock waits (who is blocking whom), metadata locks,
  open transactions, InnoDB transactions per session, sockets with a sustained backlog,
  notable error-log lines, and the latest detected deadlock.

**Open in Explorer** beside a statement opens it in a [Database Explorer](DATABASE_EXPLORER.md) tab on
the server it came from, without running it.

## Compare captures

- **Head to head.** In **Kept pt-stalk captures**, tick two or more captures and click
  **Compare N captures**. The first one ticked is the baseline. The result lists the
  settings that differ, every measurement side by side with its change, and verdicts such
  as *Did throughput change?*, *Did the buffer pool change help?* and *What got worse*.
  **Show every status variable, the newest capture against the baseline** opens the
  Status table for the two, ordered by what differs most.
- **Against a pinned capture.** With a capture open, click **Pin as baseline to compare**,
  then open another capture. The **Comparison** card shows settings that differ,
  measurements and verdicts that changed.

## Servers it reads

The rules and the catalogue of status variables are written for MySQL, Percona Server and
Percona XtraDB Cluster, 8.0 to 9.x (older names are read through aliases). A MariaDB
capture is read for what the two share; its own variables are kept, listed as not in the
catalogue and shown in the **Status** tab, and no rule judges them.

---

See also: [Log Summary](LOG_SUMMARY.md) · [MongoDB Diagnosis](FTDC_SUMMARY.md) · [Packets](PACKETS.md)
