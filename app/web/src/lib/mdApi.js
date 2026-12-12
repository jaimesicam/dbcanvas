import { fmtTime, fmtDateTime } from './time.js'

// MongoDB Diagnosis API: workspaces of several processes' diagnostic data and logs.

async function toJSON(res) {
  const text = await res.text()
  let data = null
  try { data = text ? JSON.parse(text) : null } catch { /* not json */ }
  if (!res.ok) throw new Error(data?.error || text || `HTTP ${res.status}`)
  return data
}
const get = async (url) => toJSON(await fetch(url, { credentials: 'same-origin' }))
const post = async (url, body) => toJSON(await fetch(url, {
  method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
}))
const win = (w) => (w ? `from=${w.from}&to=${w.to}` : '')

export const mdApi = {
  targets: async () => { const t = await get('/api/ftdc/targets'); return Array.isArray(t) ? t : [] },
  list: async () => { const l = await get('/api/mongodiag'); return Array.isArray(l) ? l : [] },
  open: (stackId, nodeIds = [], logs = true) => post('/api/mongodiag/open', { stackId, nodeIds, logs }),
  get: (id) => get(`/api/mongodiag/${id}`),
  remove: async (id) => toJSON(await fetch(`/api/mongodiag/${id}`, { method: 'DELETE', credentials: 'same-origin' })),
  saveMark: (id, mark) => post(`/api/mongodiag/${id}/marks`, mark),
  deleteMark: async (id, mid) => toJSON(await fetch(`/api/mongodiag/${id}/marks/${mid}`, { method: 'DELETE', credentials: 'same-origin' })),
  reading: (id, w) => get(`/api/mongodiag/${id}/reading?${win(w)}`),
  series: (id, nodes, exprs, w, n) => post(`/api/mongodiag/${id}/series`, { nodes, exprs, from: w?.from || 0, to: w?.to || 0, n }),
  catalogue: (id, node, q, prefix, moving, limit = 300) =>
    get(`/api/mongodiag/${id}/catalogue?node=${node}&q=${encodeURIComponent(q || '')}&prefix=${encodeURIComponent(prefix || '')}&moving=${moving ? 1 : 0}&limit=${limit}`),
  explain: (id, node, w, base) => post(`/api/mongodiag/${id}/explain`, { node, from: w.from, to: w.to, baseFrom: base?.from || 0, baseTo: base?.to || 0 }),
  params: (id, node) => get(`/api/mongodiag/${id}/params?node=${node}`),
  statements: (id, w) => get(`/api/mongodiag/${id}/statements?${win(w)}`),
  links: (id, w) => get(`/api/mongodiag/${id}/links?${win(w)}`),
  profiling: (id) => get(`/api/mongodiag/${id}/profiling`),
  profileRead: (id, nodes) => post(`/api/mongodiag/${id}/profile/read`, { nodes }),
  capture: (id, body) => post(`/api/mongodiag/${id}/capture`, body),
  captureStop: (id) => post(`/api/mongodiag/${id}/capture/stop`, {}),
  logEvents: (bundle, { from, to, src, sev, q, limit = 400 }) => {
    const p = new URLSearchParams()
    if (from) p.set('fromTs', from)
    if (to) p.set('toTs', to)
    if (src != null && src >= 0) p.set('src', src)
    if (sev) p.set('sev', sev)
    if (q) p.set('q', q)
    p.set('limit', limit)
    return get(`/api/logsummary/bundles/${bundle}/events?${p}`)
  },
  // Files keep their relative paths in a field beside them: a browser strips directories
  // from the names it sends, and the directory is what says which process a file is from.
  upload: async (files, label) => {
    const fd = new FormData()
    const paths = []
    for (const f of files) {
      fd.append('files', f.file || f)
      paths.push(f.path || f.webkitRelativePath || f.name)
    }
    fd.append('paths', JSON.stringify(paths))
    if (label) fd.append('label', label)
    return toJSON(await fetch('/api/mongodiag/upload', { method: 'POST', body: fd, credentials: 'same-origin' }))
  },
}

// ---------------------------------------------------------------------------- formatting

// Times are written without the zone on every one of them; the page says once which zone
// it is in.
export const clock = (t) => fmtTime(t * 1000).replace(' UTC', '')
export const stamp = (t) => fmtDateTime(t * 1000).replace(' UTC', '')

// fill puts times into a sentence the server composed: it writes {{t:<epoch>}} where a
// time of day belongs, so that the sentence and the axis under it show the same clock.
export const fill = (s) => (s ? s.replace(/\{\{([td]):(\d+)\}\}/g, (_, k, v) => (k === 't' ? clock(Number(v)) : stamp(Number(v)))) : s)

export function dur(s) {
  if (s == null || Number.isNaN(s)) return '—'
  if (s < 1) return `${Math.round(s * 1000)} ms`
  if (s < 90) return `${Math.round(s)} s`
  if (s < 5400) return `${Math.round(s / 60)} min`
  if (s < 48 * 3600) return `${(s / 3600).toFixed(1)} h`
  return `${(s / 86400).toFixed(1)} days`
}

const trim = (n, d) => Number(n.toFixed(d)).toString()

// num words a value in its unit. A rate keeps its "/s"; micro- and milliseconds climb to
// seconds, bytes to GiB, so that an axis never reads "1.4e+06".
export function num(v, unit = '') {
  if (v == null || Number.isNaN(v)) return '—'
  let per = ''
  let u = unit
  if (u.endsWith('/s')) { per = '/s'; u = u.slice(0, -2) }
  const a = Math.abs(v)
  if (u === 'bytes' || u === 'KiB' || u === 'MiB') {
    const b = u === 'KiB' ? v * 1024 : u === 'MiB' ? v * 1048576 : v
    const ab = Math.abs(b)
    if (ab >= 1073741824) return `${trim(b / 1073741824, 2)} GiB${per}`
    if (ab >= 1048576) return `${trim(b / 1048576, 1)} MiB${per}`
    if (ab >= 1024) return `${trim(b / 1024, 1)} KiB${per}`
    return `${trim(b, 0)} B${per}`
  }
  if (u === 'µs' || u === 'ms') {
    const us = u === 'ms' ? v * 1000 : v
    // Microseconds of something per second is a share of a second.
    if (per) return `${trim(us / 1e6, us / 1e6 < 0.1 ? 3 : 2)} s/s`
    const au = Math.abs(us)
    if (au >= 1e6) return `${trim(us / 1e6, 2)} s`
    if (au >= 1000) return `${trim(us / 1000, au >= 1e4 ? 0 : 1)} ms`
    return `${trim(us, 0)} µs`
  }
  let s
  if (a >= 1e9) s = `${trim(v / 1e9, 2)}B`
  else if (a >= 1e6) s = `${trim(v / 1e6, 2)}M`
  else if (a >= 1e4) s = `${trim(v / 1e3, 1)}k`
  else if (a >= 100) s = trim(v, 0)
  else if (a >= 1) s = trim(v, 2)
  else if (a === 0) s = '0'
  else s = trim(v, 3)
  const tail = u === '%' ? '%' : u ? ` ${u}` : ''
  return `${s}${tail}${per}`
}

export const LEVEL_TONE = { crit: 'danger', warn: 'warning', info: 'muted' }
export const LEVEL_WORD = { crit: 'Critical', warn: 'Warning', info: 'Note' }

// Colours for overlaid processes: distinct in both themes, none of them a status colour.
export const NODE_COLORS = ['#7C6CF5', '#22B8CF', '#F59F00', '#E64980', '#37B24D', '#4C6EF5', '#F76707', '#AE3EC9',
  '#0CA678', '#D6336C', '#1098AD', '#E8590C', '#5F3DC4', '#74B816', '#C2255C', '#1971C2']
export const SERIES_COLORS = ['#7C6CF5', '#22B8CF', '#F59F00', '#E64980', '#37B24D', '#F76707', '#4C6EF5', '#AE3EC9']

export const STATE_COLOR = {
  PRIMARY: '#7C6CF5', SECONDARY: '#37B24D', STARTUP: '#F59F00', STARTUP2: '#F59F00', RECOVERING: '#F59F00',
  ROLLBACK: '#E03131', DOWN: '#E03131', UNKNOWN: '#868E96', ARBITER: '#22B8CF', REMOVED: '#868E96',
}

// ------------------------------------------------------------------------- chosen charts
//
// What is drawn without being asked for. Each is one or more expressions; `alt` lists
// older names for the same thing, tried in order. A chart whose metrics a capture does not
// carry is not drawn. `one` marks a chart with a single line, which can be overlaid across
// members.

const q = (s) => JSON.stringify(s)
const rate = (s) => `rate(${q(s)})`
const ss = 'serverStatus.'
const wt = 'serverStatus.wiredTiger.'
const sm = 'serverStatus.metrics.'
const sys = 'systemMetrics.'
const cacheMax = q(`${wt}cache.maximum bytes configured`)
const cpuAll = ['user_ms', 'system_ms', 'nice_ms', 'irq_ms', 'softirq_ms', 'steal_ms', 'idle_ms', 'iowait_ms'].map((k) => rate(`${sys}cpu.${k}`)).join(' + ')

export const CHARTS = [
  { group: 'Workload', id: 'ops', title: 'Operations', unit: '/s', why: 'What the clients asked for, by kind.',
    series: ['query', 'insert', 'update', 'delete', 'getmore', 'command'].map((k) => ({ label: k, expr: rate(`${ss}opcounters.${k}`) })) },
  { group: 'Workload', id: 'replops', title: 'Replicated operations', unit: '/s', why: 'What this member applied from the oplog. On a secondary this is its write load.',
    series: ['insert', 'update', 'delete'].map((k) => ({ label: k, expr: rate(`${ss}opcountersRepl.${k}`) })) },
  { group: 'Workload', id: 'lat', title: 'Latency, average', unit: 'ms', why: 'Time the server took per operation, as the server measured it. The tail is in the histograms.',
    series: ['reads', 'writes', 'commands'].map((k) => ({ label: k, expr: `${rate(`${ss}opLatencies.${k}.latency`)} / ${rate(`${ss}opLatencies.${k}.ops`)} / 1000` })) },
  { group: 'Workload', id: 'pread', title: 'Read latency, percentiles', unit: 'µs', why: 'From the server\'s own histogram, per interval: half of the reads were faster than p50, one in a hundred slower than p99. The buckets double, so each figure is the upper edge of its bucket.',
    series: [[50, 'p50'], [95, 'p95'], [99, 'p99'], [99.9, 'p99.9']].map(([p, l]) => ({ label: l, expr: `pctl("reads", ${p})` })) },
  { group: 'Workload', id: 'pwrite', title: 'Write latency, percentiles', unit: 'µs', why: 'The same for writes. The average hides the tail; the tail is what a client times out on.',
    series: [[50, 'p50'], [95, 'p95'], [99, 'p99'], [99.9, 'p99.9']].map(([p, l]) => ({ label: l, expr: `pctl("writes", ${p})` })) },
  { group: 'Workload', id: 'docs', title: 'Documents', unit: '/s', why: 'Examined against returned: far apart means statements that read much more than they give back.',
    series: [{ label: 'examined', expr: rate(`${sm}queryExecutor.scannedObjects`) }, { label: 'keys examined', expr: rate(`${sm}queryExecutor.scanned`) },
      { label: 'returned', expr: rate(`${sm}document.returned`) }, { label: 'inserted', expr: rate(`${sm}document.inserted`) },
      { label: 'updated', expr: rate(`${sm}document.updated`) }, { label: 'deleted', expr: rate(`${sm}document.deleted`) }] },
  { group: 'Workload', id: 'conns', title: 'Connections', why: 'Open connections, and how many of them are doing something.',
    series: [{ label: 'open', expr: q(`${ss}connections.current`) }, { label: 'active', expr: q(`${ss}connections.active`) }] },
  { group: 'Workload', id: 'newconns', title: 'New connections', unit: '/s', one: true, why: 'A healthy pool opens few. A burst is a storm.',
    series: [{ label: 'new /s', expr: rate(`${ss}connections.totalCreated`) }] },
  { group: 'Workload', id: 'errors', title: 'Failures', unit: '/s', why: 'Assertions the server raised and operations it killed.',
    series: [{ label: 'user assertions', expr: rate(`${ss}asserts.user`) }, { label: 'write conflicts', expr: rate(`${sm}operation.writeConflicts`) },
      { label: 'killed at maxTimeMS', expr: rate(`${sm}operation.killedDueToMaxTimeMSExpired`) }, { label: 'cursors timed out', expr: rate(`${sm}cursor.timedOut`) }] },

  { group: 'Admission', id: 'waiting', title: 'Operations waiting for a ticket', why: 'Time queued per second: how many operations were waiting on average.',
    series: [{ label: 'reads', expr: `${rate(`${ss}queues.execution.read.normalPriority.totalTimeQueuedMicros`)} / 1000000`, alt: [`${rate(`${ss}queues.execution.read.totalTimeQueuedMicros`)} / 1000000`, q(`${ss}globalLock.currentQueue.readers`)] },
      { label: 'writes', expr: `${rate(`${ss}queues.execution.write.normalPriority.totalTimeQueuedMicros`)} / 1000000`, alt: [`${rate(`${ss}queues.execution.write.totalTimeQueuedMicros`)} / 1000000`, q(`${ss}globalLock.currentQueue.writers`)] }] },
  { group: 'Admission', id: 'tickets', title: 'Tickets in use', why: 'Operations running inside the storage engine at once, against the pool the server sized.',
    series: [{ label: 'reads running', expr: q(`${ss}queues.execution.read.out`), alt: [q(`${wt}concurrentTransactions.read.out`)] },
      { label: 'writes running', expr: q(`${ss}queues.execution.write.out`), alt: [q(`${wt}concurrentTransactions.write.out`)] },
      { label: 'read pool', expr: q(`${ss}queues.execution.read.totalTickets`), alt: [q(`${wt}concurrentTransactions.read.totalTickets`)], dashed: true },
      { label: 'write pool', expr: q(`${ss}queues.execution.write.totalTickets`), alt: [q(`${wt}concurrentTransactions.write.totalTickets`)], dashed: true }] },
  { group: 'Admission', id: 'priority', title: 'Time executing, by priority', why: 'Seconds spent executing a second, as 8.x admission control counts it by class: how many operations were running in each at once. Deprioritized work is what the server holds back when it is busy; exempt work bypasses the tickets.',
    series: [
      { label: 'normal', expr: `(${rate(`${ss}queues.execution.read.normalPriority.totalTimeProcessingMicros`)} + ${rate(`${ss}queues.execution.write.normalPriority.totalTimeProcessingMicros`)}) / 1000000` },
      { label: 'deprioritized', expr: `(${rate(`${ss}queues.execution.read.deprioritizable.totalTimeProcessingMicros`)} + ${rate(`${ss}queues.execution.write.deprioritizable.totalTimeProcessingMicros`)}) / 1000000` },
      { label: 'exempt', expr: `(${rate(`${ss}queues.execution.read.exempt.totalTimeProcessingMicros`)} + ${rate(`${ss}queues.execution.write.exempt.totalTimeProcessingMicros`)}) / 1000000` },
      { label: 'held a ticket too long', expr: `(${rate(`${ss}queues.execution.read.normalPriority.totalAcquisitionDelinquencyMillis`)} + ${rate(`${ss}queues.execution.write.normalPriority.totalAcquisitionDelinquencyMillis`)}) / 1000`, dashed: true },
    ] },
  { group: 'Admission', id: 'active', title: 'Active clients', why: 'Clients with an operation in progress.',
    series: [{ label: 'readers', expr: q(`${ss}globalLock.activeClients.readers`) }, { label: 'writers', expr: q(`${ss}globalLock.activeClients.writers`) }] },

  { group: 'Replication', id: 'lagall', title: 'Lag of each member', unit: 's', members: 'lag', why: 'How far each member\'s last applied write is behind the furthest member\'s.' },
  { group: 'Replication', id: 'commit', title: 'Majority commit point behind', unit: 's', one: true, why: 'On the primary: how long a w:majority write waits.',
    series: [{ label: 'behind', expr: `(${q('replSetGetStatus.optimes.lastAppliedWallTime')} - ${q('replSetGetStatus.optimes.lastCommittedWallTime')}) / 1000` }] },
  { group: 'Replication', id: 'buffer', title: 'Apply buffer', unit: 'bytes', one: true, why: 'On a secondary: oplog fetched and not yet applied. Full means it cannot apply fast enough.',
    series: [{ label: 'buffered', expr: q(`${sm}repl.buffer.apply.sizeBytes`), alt: [q(`${sm}repl.buffer.sizeBytes`)] }] },
  { group: 'Replication', id: 'flow', title: 'Flow control', unit: 's/s', one: true, why: 'Seconds per second writers were held back so that the majority could keep up.',
    series: [{ label: 'waited', expr: `${rate(`${ss}flowControl.timeAcquiringMicros`)} / 1000000` }] },
  { group: 'Replication', id: 'oplograte', title: 'Oplog fetched', unit: 'bytes/s', one: true, why: 'Bytes of oplog this member received.',
    series: [{ label: 'bytes', expr: rate(`${sm}repl.network.bytes`) }] },

  { group: 'Cache', id: 'cachepct', title: 'Cache, % of its maximum', unit: '%', why: 'WiredTiger aims for 80% used and 5% dirty, and makes client threads evict at 95% used or 20% dirty.',
    series: [{ label: 'used', expr: `${q(`${wt}cache.bytes currently in the cache`)} / ${cacheMax} * 100` },
      { label: 'dirty', expr: `${q(`${wt}cache.tracked dirty bytes in the cache`)} / ${cacheMax} * 100` },
      { label: 'updates', expr: `${q(`${wt}cache.bytes allocated for updates`)} / ${cacheMax} * 100` }] },
  { group: 'Cache', id: 'cacheio', title: 'Pages in and out of the cache', unit: '/s', why: 'Reads from disk into the cache and writes out of it.',
    series: [{ label: 'read in', expr: rate(`${wt}cache.pages read into cache`) }, { label: 'written out', expr: rate(`${wt}cache.pages written from cache`) },
      { label: 'evicted, modified', expr: rate(`${wt}cache.modified pages evicted`) }, { label: 'evicted, unmodified', expr: rate(`${wt}cache.unmodified pages evicted`) }] },
  { group: 'Cache', id: 'cachecost', title: 'Client threads\' time on the cache', unit: 's/s', why: 'Seconds per second that threads serving clients spent evicting, or waiting for a page to be read from disk.',
    series: [{ label: 'evicting', expr: `${rate(`${wt}cache.application thread time evicting (usecs)`)} / 1000000` },
      { label: 'reading from disk', expr: `${rate(`${wt}cache.application threads page read from disk to cache time (usecs)`)} / 1000000` },
      { label: 'waiting for cache', expr: `${rate(`${wt}thread-yield.application thread time waiting for cache (usecs)`)} / 1000000` }] },
  { group: 'Cache', id: 'checkpoint', title: 'Checkpoint', unit: 'ms', one: true, why: 'How long the most recent checkpoint took. They start every 60 seconds.',
    series: [{ label: 'most recent', expr: q(`${wt}checkpoint.most recent time (msecs)`), alt: [q(`${wt}transaction.transaction checkpoint most recent time (msecs)`)] }] },

  { group: 'Storage', id: 'journal', title: 'Journal sync time', unit: 'ms', one: true, why: 'What one commit to the journal costs. It is the floor under a journaled write.',
    series: [{ label: 'per sync', expr: `${rate(`${wt}log.log sync time duration (usecs)`)} / ${rate(`${wt}log.log sync operations`)} / 1000` }] },
  { group: 'Storage', id: 'wtio', title: 'Engine I/O', unit: 'bytes/s', why: 'What WiredTiger read and wrote.',
    series: [{ label: 'read', expr: rate(`${wt}block-manager.bytes read`) }, { label: 'written', expr: rate(`${wt}block-manager.bytes written`) },
      { label: 'journal', expr: rate(`${wt}log.log bytes written`) }] },
  { group: 'Storage', id: 'disks', title: 'Disk, ms per request', unit: 'ms', disks: 'await', why: 'Service time of each device: what one read or write waited.' },
  { group: 'Storage', id: 'diskbusy', title: 'Disk busy', unit: '%', disks: 'util', why: 'Share of time each device had a request in flight.' },

  { group: 'Host', id: 'cpu', title: 'CPU', unit: '%', why: 'The whole host, all processors. I/O wait is idle time with work blocked on storage.',
    series: [{ label: 'user', expr: `${rate(`${sys}cpu.user_ms`)} / (${cpuAll}) * 100` }, { label: 'system', expr: `${rate(`${sys}cpu.system_ms`)} / (${cpuAll}) * 100` },
      { label: 'I/O wait', expr: `${rate(`${sys}cpu.iowait_ms`)} / (${cpuAll}) * 100` }, { label: 'steal', expr: `${rate(`${sys}cpu.steal_ms`)} / (${cpuAll}) * 100` }] },
  { group: 'Host', id: 'cpuown', title: 'Processors used by this process', one: true, why: 'CPU seconds per second of this mongod or mongos alone.',
    series: [{ label: 'cores', expr: `(${rate(`${ss}extra_info.user_time_us`)} + ${rate(`${ss}extra_info.system_time_us`)}) / 1000000` }] },
  { group: 'Host', id: 'mem', title: 'Host memory', unit: 'KiB', why: 'Available is what the kernel can still hand out without taking it from programs.',
    series: [{ label: 'available', expr: q(`${sys}memory.MemAvailable_kb`) }, { label: 'page cache', expr: q(`${sys}memory.Cached_kb`) }, { label: 'free', expr: q(`${sys}memory.MemFree_kb`) }] },
  { group: 'Host', id: 'rss', title: 'Memory of this process', unit: 'MiB', one: true, why: 'Resident memory of this mongod or mongos.',
    series: [{ label: 'resident', expr: q(`${ss}mem.resident`) }] },
  { group: 'Host', id: 'faults', title: 'Page faults and swap', unit: '/s', why: 'Major faults are pages read back from disk. Sustained, memory the host needs has been pushed out.',
    series: [{ label: 'major faults', expr: rate(`${sys}vmstat.pgmajfault`) }, { label: 'swapped out', expr: rate(`${sys}vmstat.pswpout`) }, { label: 'swapped in', expr: rate(`${sys}vmstat.pswpin`) }] },
  { group: 'Host', id: 'net', title: 'Network', unit: 'bytes/s', why: 'What this process sent and received.',
    series: [{ label: 'in', expr: rate(`${ss}network.bytesIn`) }, { label: 'out', expr: rate(`${ss}network.bytesOut`) }] },
  { group: 'Host', id: 'tcp', title: 'TCP trouble', unit: '/s', why: 'Segments sent again, and connections dropped at the door.',
    series: [{ label: 'retransmitted', expr: rate(`${sys}netstat.Tcp:RetransSegs`) }, { label: 'listen overflows', expr: rate(`${sys}netstat.TcpExt:ListenOverflows`) },
      { label: 'resets', expr: rate(`${sys}netstat.Tcp:EstabResets`) }] },

  { group: 'Sharding', id: 'targeting', title: 'Shards a find touched', unit: '/s', why: 'On a router: one shard is a targeted query, all shards is a broadcast.',
    series: [{ label: 'one shard', expr: rate('shardingStatistics.numHostsTargeted.find.oneShard') }, { label: 'many shards', expr: rate('shardingStatistics.numHostsTargeted.find.manyShards') },
      { label: 'all shards', expr: rate('shardingStatistics.numHostsTargeted.find.allShards') }, { label: 'unsharded', expr: rate('shardingStatistics.numHostsTargeted.find.unsharded') }] },
  { group: 'Sharding', id: 'stale', title: 'Stale routing', unit: '/s', one: true, why: 'Operations that arrived with an out-of-date view of where the data is.',
    series: [{ label: 'stale config errors', expr: rate('shardingStatistics.countStaleConfigErrors') }] },
  { group: 'Sharding', id: 'pool', title: 'Connections to shards', why: 'On a router or a shard: its pool of connections to the other members.',
    series: [{ label: 'in use', expr: q('connPoolStats.totalInUse') }, { label: 'available', expr: q('connPoolStats.totalAvailable') }, { label: 'refreshing', expr: q('connPoolStats.totalRefreshing') }] },
]

export const CHART_GROUPS = ['Workload', 'Admission', 'Replication', 'Cache', 'Storage', 'Host', 'Sharding']

// expand turns a chart definition into the expressions to ask for on one process.
export function expandChart(chart, node) {
  if (chart.members === 'lag') {
    return (node?.anatomy?.members || []).map((m) => ({ label: m.name || `member ${m.id}`, expr: `lag(${m.idx})`, unit: 's' }))
  }
  if (chart.disks) {
    return (node?.disks || []).map((d) => {
      const p = `${sys}disks.${d}.`
      return chart.disks === 'await'
        ? { label: d, expr: `(${rate(`${p}read_time_ms`)} + ${rate(`${p}write_time_ms`)}) / (${rate(`${p}reads`)} + ${rate(`${p}writes`)})`, unit: 'ms' }
        : { label: d, expr: `${rate(`${p}io_time_ms`)} / 10`, unit: '%' }
    })
  }
  return chart.series || []
}
