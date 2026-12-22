// coreModel.js — the pure half of the Core dump page: what a reader's state says, which views a
// core has, the wait-for tree from the merged graph, time both ways. No React, no fetch, so the
// render checks (smoke/render.jsx) test it directly on the fixtures.

// The Sessions and Locks tabs' half (lock queues per object, the session page): coreSessions.js.
export * from './coreSessions.js'

// ---------------------------------------------------------------- envelopes and readers

// normEnvelope accepts the stored envelope as the contract writes it, or wrapped the way spec 14
// drew it ({state, tookMs, data}), and returns one shape.
export function normEnvelope(raw) {
  if (!raw || typeof raw !== 'object') return null
  const e = raw.sections ? raw : raw.envelope?.sections ? raw.envelope : raw.data?.sections ? { ...raw.data, ...pick(raw, ['notes', 'fields']) } : raw
  return {
    reader: e.reader || raw.reader || '',
    ok: e.ok !== false,
    tookMs: num(e.took_ms ?? e.tookMs ?? raw.tookMs),
    sections: Array.isArray(e.sections) ? e.sections : [],
    fields: e.fields || {},
    notes: e.notes || [],
    errors: e.errors || [],
    time: e.time || [],
    facts: e.facts || {},
  }
}

const pick = (o, keys) => Object.fromEntries(keys.filter((k) => o[k] !== undefined).map((k) => [k, o[k]]))
const num = (v) => (v === undefined || v === null || v === '' ? null : Number(v))

// mergeReaders joins the registry (what a reader is) with a core's states (how it went here).
// A reader the core's list does not name is left out: the server decides which apply.
export function mergeReaders(registry, states) {
  const reg = new Map((registry?.readers || registry || []).map((r) => [r.id, r]))
  const list = states?.readers || states || []
  return list.map((s) => {
    const r = reg.get(s.id) || {}
    return {
      ...r, ...s,
      title: s.title || r.title || s.id,
      engine: s.engine || r.engine || s.id.split('.')[0],
      view: s.view || r.view || 'overview',
      needs: s.needs || r.needs || 'none',
      cost: s.cost || r.cost || '',
      state: s.state || 'idle',
      tookMs: num(s.took_ms ?? s.tookMs),
      applies: s.applies !== false,
    }
  })
}

// READER_STATE: how a state is said. glyph and word both, never the colour alone.
export const READER_STATE = {
  done: { tone: 'success', glyph: '✓', word: 'read' },
  partial: { tone: 'warning', glyph: '◐', word: 'partial' },
  running: { tone: 'progress', glyph: '…', word: 'reading' },
  queued: { tone: 'muted', glyph: '·', word: 'queued' },
  idle: { tone: 'muted', glyph: '○', word: 'not run' },
  failed: { tone: 'danger', glyph: '✕', word: 'failed' },
  off: { tone: 'muted', glyph: '◇', word: 'needs types' },
  na: { tone: 'muted', glyph: '–', word: 'does not apply' },
}

// readerState is the one line a reader's row says: "read in 2.1 s", "reading… 40 %",
// "needs debug symbols", with the key into READER_STATE.
export function readerState(r) {
  if (!r) return { key: 'idle', ...READER_STATE.idle, text: 'not run' }
  if (!r.applies) return { key: 'na', ...READER_STATE.na, text: r.why || 'does not apply to this core' }
  const s = r.state
  if (s === 'done' && (r.partial || r.errors?.length)) return { key: 'partial', ...READER_STATE.partial, text: `partial${r.tookMs != null ? ` · ${secs(r.tookMs)}` : ''}${r.why ? ` · ${r.why}` : ''}` }
  if (s === 'done') return { key: 'done', ...READER_STATE.done, text: r.tookMs != null ? `read in ${secs(r.tookMs)}` : 'read' }
  if (s === 'running') return { key: 'running', ...READER_STATE.running, text: r.progress != null ? `reading… ${Math.round(r.progress)} %` : 'reading…' }
  if (s === 'queued') return { key: 'queued', ...READER_STATE.queued, text: 'queued' }
  // off: the reader needs types this build's symbols lack (MongoDB: Read with types)
  // once the reduced debug file is there (the reader carries its directory), Analyse again runs it
  if (s === 'off') {
    const mongo = r.engine === 'mongodb' || /mongo/i.test(r.id || '')
    return { key: 'off', ...READER_STATE.off, text: mongo ? (r.debugDir ? 'needs types: they are ready now, run it again' : 'needs types: use Read with types on the Cores list') : `needs types${r.why ? `: ${r.why}` : ''}` }
  }
  if (s === 'failed') return { key: 'failed', ...READER_STATE.failed, text: r.why ? `failed: ${r.why}` : 'failed' }
  return { key: 'idle', ...READER_STATE.idle, text: r.why || (r.cost === 'minutes' ? 'not run · takes minutes' : 'not run') }
}

export const secs = (ms) => (ms < 10000 ? `${(ms / 1000).toFixed(1)} s` : `${Math.round(ms / 1000)} s`)
export const busyReaders = (readers) => (readers || []).some((r) => r.state === 'queued' || r.state === 'running')

export const NEEDS_TEXT = { debuginfo: 'debug symbols', symbols: 'the symbol table', none: 'nothing beyond the core' }
export const COST_TEXT = { seconds: 'seconds', tens: 'tens of seconds', minutes: 'minutes' }

// ---------------------------------------------------------------- views

export const VIEWS = [
  { id: 'overview', label: 'Overview' },
  { id: 'waits', label: 'Waits' },
  { id: 'sessions', label: 'Sessions' },
  { id: 'locks', label: 'Locks' },
  { id: 'engine', label: 'Engine' },
  { id: 'cluster', label: 'Cluster' },
  { id: 'server', label: 'Server' },
  { id: 'stack', label: 'Stack' },
  { id: 'byhand', label: 'By hand' },
]

// viewsFor is the tab list for a core: Cluster only where a Galera reader applies.
export function viewsFor(readers) {
  const galera = (readers || []).some((r) => r.engine === 'galera' && r.applies)
  return VIEWS.filter((v) => v.id !== 'cluster' || galera)
}

// readersOfView: the readers whose sections render on one tab. Overview also carries the
// readers of the `time` view and those with none of the tabs.
export function readersOfView(readers, view) {
  const tabs = new Set(VIEWS.map((v) => v.id))
  return (readers || []).filter((r) => r.applies && (r.view === view ||
    (view === 'overview' && (r.view === 'time' || r.view === 'stack' || !tabs.has(r.view)))))
}

export const ENGINE_LABEL = {
  any: 'The process', mysql: 'InnoDB and the server', galera: 'Galera', postgres: 'PostgreSQL',
  mongodb: 'MongoDB', valkey: 'Valkey',
}

// groupByEngine keeps the order readers came in, one group per engine.
export function groupByEngine(readers) {
  const groups = new Map()
  for (const r of readers || []) {
    if (!groups.has(r.engine)) groups.set(r.engine, [])
    groups.get(r.engine).push(r)
  }
  return [...groups].map(([engine, list]) => ({ engine, label: ENGINE_LABEL[engine] || engine, readers: list }))
}

// ---------------------------------------------------------------- values with a mark

// cellOf reads a table cell or a kv value: a scalar, or {value, state, why}.
export function cellOf(v) {
  if (v && typeof v === 'object' && !Array.isArray(v) && ('value' in v || 'state' in v)) {
    return { value: v.value, state: v.state || 'read', why: v.why || '' }
  }
  return { value: v, state: 'read', why: '' }
}

export const MARK = {
  read: { word: 'read', glyph: '' },
  inferred: { word: 'inferred', glyph: '≈' },
  absent: { word: 'absent', glyph: '—' },
}

export function show(v) {
  if (v === null || v === undefined || v === '') return ''
  if (Array.isArray(v)) return v.map(show).join(', ')
  if (typeof v === 'object') return JSON.stringify(v)
  return String(v)
}

// sectionAsText is "copy as text": what a person pastes into a case.
export function sectionAsText(sec) {
  if (!sec) return ''
  // Reveal refs are the page's, not the text's (spec 12)
  if (JSON.stringify(sec).includes(', ref s')) sec = JSON.parse(JSON.stringify(sec).replace(/(\*{8} \(set, \d+ bytes), ref s\d+\)/g, '$1)'))
  const head = sec.title ? `${sec.title}\n` : ''
  if (sec.kind === 'text') return head + (sec.text || '')
  if (sec.kind === 'kv') {
    const w = Math.max(0, ...(sec.items || []).map((i) => (i.label || '').length))
    return head + (sec.items || []).map((i) => {
      const c = cellOf(i.value !== undefined ? { value: i.value, state: i.state, why: i.why } : i)
      return `${(i.label || '').padEnd(w)}  ${c.state === 'absent' ? `(absent${c.why ? `: ${c.why}` : ''})` : show(c.value)}${c.state === 'inferred' ? '  (inferred)' : ''}`
    }).join('\n')
  }
  if (sec.kind === 'table') {
    const cols = sec.columns || []
    const rows = (sec.rows || []).map((r) => cols.map((c) => { const x = cellOf(r[c.key]); return x.state === 'absent' ? '—' : show(x.value) }))
    const w = cols.map((c, i) => Math.max((c.label || c.key).length, ...rows.map((r) => r[i].length)))
    const line = (cells) => cells.map((s, i) => s.padEnd(w[i])).join('  ').trimEnd()
    return head + [line(cols.map((c) => c.label || c.key)), ...rows.map(line)].join('\n')
  }
  return head + JSON.stringify(sec, null, 2)
}

// ---------------------------------------------------------------- the wait graph

// collapseHolds turns "A waits for object X, H holds X" into "A waits for H" (the contract says
// Go does this; done again here so a graph that still has them draws the same).
export function collapseHolds(graph) {
  const edges = graph?.edges || []
  const holder = new Map()
  for (const e of edges) if (e.kind === 'holds') holder.set(e.to, e.from)
  const out = []
  for (const e of edges) {
    if (e.kind === 'holds') continue
    const h = holder.get(e.to)
    out.push(h && h !== e.from ? { ...e, to: h, object: e.object || labelOf(graph, e.to) } : e)
  }
  return out
}

const labelOf = (graph, id) => (graph?.nodes || []).find((n) => n.id === id)?.label || id

// Terminal kinds: what a root may wait on and still be a root (the disk, a peer, a client).
const TERMINAL = new Set(['file', 'disk', 'peer', 'client', 'object'])

// behindCounts: for each node, the distinct nodes waiting on it, directly or not.
export function behindCounts(nodes, edges) {
  const waiters = new Map()
  for (const e of edges) {
    if (!waiters.has(e.to)) waiters.set(e.to, [])
    waiters.get(e.to).push(e.from)
  }
  const out = new Map()
  for (const n of nodes) {
    const seen = new Set()
    const stack = [...(waiters.get(n.id) || [])]
    while (stack.length) {
      const id = stack.pop()
      if (seen.has(id) || id === n.id) continue
      seen.add(id)
      stack.push(...(waiters.get(id) || []))
    }
    out.set(n.id, seen.size)
  }
  return out
}

// waitTree builds the tree the Waits view and the Overview draw: one tree per root, roots
// widest first; under each node the nodes that wait on it. A row carries the edge that puts it
// there (its wait kind, on what, since when); a root carries its own wait on a terminal node
// (thread 37 → disk: pwrite64 on the redo log), or none ("running", or an idle holder).
// A node met twice (it waits on two things) is drawn under the first and marked `also` after.
export function waitTree(graph) {
  if (!graph) return { roots: [], kinds: [], cycles: [] }
  const nodes = graph.nodes || []
  const byId = new Map(nodes.map((n) => [n.id, n]))
  const edges = collapseHolds(graph)
  const behind = behindCounts(nodes, edges)
  for (const r of graph.roots || []) if (r.behind != null) behind.set(r.id, r.behind)
  const waitersOf = new Map()
  const outOf = new Map()
  for (const e of edges) {
    if (!waitersOf.has(e.to)) waitersOf.set(e.to, [])
    waitersOf.get(e.to).push(e)
    if (!outOf.has(e.from)) outOf.set(e.from, [])
    outOf.get(e.from).push(e)
  }
  let rootIds = (graph.roots || []).map((r) => r.id)
  if (rootIds.length === 0) {
    // No roots given: nodes others wait on that wait on nothing but terminal things.
    rootIds = nodes.filter((n) => (waitersOf.get(n.id) || []).length > 0 && !TERMINAL.has(n.kind) &&
      (outOf.get(n.id) || []).every((e) => TERMINAL.has(byId.get(e.to)?.kind))).map((n) => n.id)
  }
  rootIds.sort((a, b) => (behind.get(b) || 0) - (behind.get(a) || 0))

  const placed = new Set()
  const cycles = []
  const build = (id, edge, path) => {
    const node = byId.get(id) || { id, label: id, kind: 'object' }
    const own = edge || (outOf.get(id) || []).find((e) => TERMINAL.has(byId.get(e.to)?.kind)) || null
    const row = {
      key: path.concat(id).join('>'), id, node, edge: own,
      kind: own?.kind || ownState(node),
      object: own ? (own.object || labelOf(graph, own.to)) : '',
      since: own?.since_s ?? null,
      evidence: own?.evidence || '',
      behind: behind.get(id) || 0,
      also: placed.has(id),
      children: [],
    }
    if (path.includes(id)) { cycles.push(path.slice(path.indexOf(id)).concat(id)); row.cycle = true; return row }
    if (row.also) return row
    placed.add(id)
    const ws = (waitersOf.get(id) || []).slice().sort((a, b) => (behind.get(b.from) || 0) - (behind.get(a.from) || 0) || (b.since_s || 0) - (a.since_s || 0))
    row.children = ws.map((e) => build(e.from, e, path.concat(id)))
    return row
  }
  const roots = rootIds.map((id) => build(id, null, []))
  const kinds = [...new Set(edges.map((e) => e.kind))].filter(Boolean)
  return { roots, kinds, cycles: cycles.concat(graph.cycles || []) }
}

// ownState: what a node that waits on nothing is doing. The reader says so (state: running |
// idle); else a session state that begins "idle" (PostgreSQL's "idle in transaction") is idle,
// and a session with nothing said is taken as an idle holder, anything else as running.
export function ownState(node) {
  if (node?.state === 'running') return 'running'
  if (node?.state === 'idle') return 'idle holder'
  if (/^idle/i.test(node?.sub || '')) return 'idle holder'
  return node?.kind === 'session' ? 'idle holder' : 'running'
}

// flattenTree lists the rows to draw, depth first, honouring the collapsed set and the kind
// filter. With a filter, a row of another kind is kept only as the path to one that matches,
// and is marked `context` so the view can say so (dimmed, and the word "path").
// `text` filters by table or session the same way: a row matches when its who, what it does or
// the thing it waits on contains the text.
export function flattenTree(roots, { collapsed = new Set(), kind = 'all', text = '' } = {}) {
  const out = []
  const q = text.trim().toLowerCase()
  const self = (row) => (kind === 'all' || row.kind === kind) &&
    (!q || [row.node.label, row.node.sub, row.node.doing, row.object, row.id].some((v) => String(v || '').toLowerCase().includes(q)))
  const matches = (row) => self(row) || row.children.some(matches)
  const filtered = kind !== 'all' || !!q
  const walk = (row, depth, last) => {
    if (!matches(row)) return
    out.push({ ...row, depth, last, context: filtered && !self(row), open: !collapsed.has(row.key) })
    if (collapsed.has(row.key)) return
    const kids = row.children.filter(matches)
    kids.forEach((c, i) => walk(c, depth + 1, i === kids.length - 1))
  }
  roots.forEach((r) => walk(r, 0, true))
  return out
}

// rootLine is the sentence of spec 6.2 for one root.
export function rootLine(row, total) {
  const who = whoOf(row.node)
  const what = row.object
    ? `${row.edge?.kind === 'disk' || row.edge?.kind === 'syscall' ? 'in ' : 'waiting on '}${row.node.doing ? `${row.node.doing} = ` : ''}${row.object}`
    : row.kind === 'idle holder' ? `which is ${/^idle/i.test(row.node.sub || '') ? row.node.sub.split(' · ')[0] : 'idle'} and holds what they want`
      : row.node.doing ? `which is running ${row.node.doing.replace(/[;\s]+$/, '')}` : 'which is running'
  const since = row.since != null ? ` for ${row.since} s` : ''
  const of = total ? `${row.behind} of ${total}` : `${row.behind}`
  return `${of} wait behind ${who}, ${what}${since}.`
}

export function whoOf(node) {
  if (!node) return ''
  return node.sub ? `${node.label} (${node.sub})` : node.label
}

export const KIND_TONE = {
  disk: 'danger', syscall: 'danger', latch: 'warning', mutex: 'warning', rwlock: 'warning', condvar: 'warning',
  'group commit': 'info', 'commit order': 'info', replication: 'info', 'write concern': 'info',
  'row lock': 'success', 'metadata lock': 'primary', 'table lock': 'primary', 'user lock': 'primary', lock: 'primary', lwlock: 'warning',
  network: 'info', client: 'muted', 'flow control': 'info', cluster: 'info', 'idle holder': 'muted', running: 'muted',
}

// lwpThreads maps LWP → gdb thread number from the session's thread list
// ("Thread 0x7f… (LWP 9756)"), so a row that names an LWP opens its stack.
export function lwpThreads(threads) {
  const m = new Map()
  for (const t of threads || []) {
    const x = /LWP (\d+)/.exec(t.target || '')
    if (x) m.set(Number(x[1]), t.id)
  }
  return m
}

// nodeRef: what a wait-tree row can open. A thread → its stack; a session → the Sessions tab.
export function nodeRef(node) {
  if (!node) return null
  const lwp = node.lwp ?? (node.id?.startsWith('thread:') ? Number(node.id.slice(7)) : null)
  if (node.kind === 'session' || node.id?.startsWith('session:')) return { kind: 'session', id: node.id.split(':')[1], lwp }
  if (lwp) return { kind: 'thread', lwp }
  return null
}

// ---------------------------------------------------------------- time

const pad = (n) => String(n).padStart(2, '0')
export function clock(ts) {
  const d = ts instanceof Date ? ts : new Date(ts)
  if (Number.isNaN(d.getTime())) return ''
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

// coreNow: the moment "before the core" is counted back from — the newest thing the core
// recorded (now_lower), or when the file was written when that is all there is.
export const coreNow = (t) => (t?.now_lower || t?.now_upper ? new Date(t.now_lower || t.now_upper) : null)

// bothWays is spec 7's "10:04:49 · 947 s before the core".
export function bothWays(ts, now) {
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ''
  if (!now) return clock(d)
  const s = Math.round((now - d) / 1000)
  return s > 0 ? `${clock(d)} · ${s} s before the core` : s === 0 ? `${clock(d)} · at the core` : `${clock(d)} · ${-s} s after`
}

// sinceAt: the clock time a wait began, from its since_s and the core's now.
export const sinceAt = (since, now) => (since != null && now ? clock(new Date(now.getTime() - since * 1000)) : '')

// timeStrip: the verdict's time as an ordered list of marks for the strip, with where each sits
// (0..1) between the first and the last.
export function timeStrip(t) {
  if (!t) return { marks: [], span: null }
  const marks = []
  for (const e of t.events || []) marks.push({ ts: e.ts, label: e.label, evidence: e.evidence || '', kind: 'event' })
  for (const s of t.sources || []) {
    marks.push({ ts: s.ts, label: s.source, kind: s.bound || 'point', evidence: s.evidence || '', aside: !!s.set_aside })
  }
  if (t.now_upper && !marks.some((m) => m.ts === t.now_upper)) marks.push({ ts: t.now_upper, label: 'core written', kind: 'upper' })
  // One mark per instant and label: an event repeats its source, and several readers report the
  // same bound (B6, PXC 9: every event twice, one bound once per reader). A bound wins over an event.
  const seen = new Map()
  for (const m of marks) {
    const ms = new Date(m.ts).getTime()
    if (Number.isNaN(ms)) continue
    const k = `${ms}\u0000${m.label}`
    const cur = seen.get(k)
    if (!cur || (cur.kind === 'event' && m.kind !== 'event')) seen.set(k, { ...m, evidence: m.evidence || cur?.evidence || '' })
  }
  const ok = [...seen.values()].sort((a, b) => new Date(a.ts) - new Date(b.ts))
  if (ok.length === 0) return { marks: [], span: null }
  const a = new Date(ok[0].ts).getTime()
  const b = new Date(ok[ok.length - 1].ts).getTime()
  // Only the bound the range is drawn from is "the newest in the core" (or the upper one "at the
  // latest"): several lower bounds are each what one reader saw, not each the newest.
  const same = (x, y) => !!y && new Date(x).getTime() === new Date(y).getTime()
  return {
    marks: ok.map((m) => ({ ...m, at: b > a ? (new Date(m.ts).getTime() - a) / (b - a) : 0,
      newest: m.kind === 'lower' && same(m.ts, t.now_lower), latest: m.kind === 'upper' && same(m.ts, t.now_upper) })),
    span: { from: ok[0].ts, to: ok[ok.length - 1].ts },
  }
}

// ---------------------------------------------------------------- the verdict

export const CLASS_LABEL = {
  hang: 'hang', 'hang-abort': 'hang, then abort', snapshot: 'snapshot', killed: 'killed',
  'out-of-memory': 'out of memory', cluster: 'cluster', 'stack-exhaustion': 'stack exhausted',
  'null-deref': 'null pointer', 'heap-corruption': 'heap corruption', 'bad-pointer': 'bad pointer',
  assertion: 'assertion', exception: 'exception', signal: 'signal',
}
export const CLASS_TONE = {
  hang: 'warning', 'hang-abort': 'danger', snapshot: 'info', killed: 'warning', 'out-of-memory': 'danger',
  cluster: 'warning', 'stack-exhaustion': 'danger', 'null-deref': 'danger', 'heap-corruption': 'danger',
  'bad-pointer': 'danger', assertion: 'danger', exception: 'danger', signal: 'danger',
}
export const classLabel = (c) => CLASS_LABEL[c] || c || 'not read yet'

// ---------------------------------------------------------------- by hand

export const scriptFile = (rid) => `${String(rid).replace(/[^A-Za-z0-9]+/g, '_')}.py`

// gdbCommand: the one line that runs a reader against this core, for people (text mode).
// By hand, a reader needs what the app gives it: Valkey's type donor (DBC_TYPE_DONOR, built with
// valkey-type-donor.sh) and, for a MongoDB reader that needs types, the reduced debug file's
// directory as gdb's debug-file-directory.
// For a prepared core the reader carries the client's real paths (typeDonor, debugDir); else the
// place the preparation puts them, with what is not known yet in capitals.
export function gdbCommand(rid, { binary, core, text = true, engine, needs, typeDonor, debugDir } = {}) {
  const eng = engine || String(rid || '').split('.')[0]
  return [
    eng === 'valkey' ? `DBC_TYPE_DONOR=${typeDonor || '/var/cache/dbcanvas/valkey-donor/VERSION-ARCH/valkey-server'}` : null,
    `${eng === 'valkey' ? '  ' : ''}gdb -q -batch -nx`,
    eng === 'mongodb' && needs === 'debuginfo' ? `  -iex 'set debug-file-directory ${debugDir || '/var/cache/dbcanvas/mongodb-thin/BUILD_ID'}'` : null,
    "  -ex 'set pagination off'",
    text ? "  -ex 'py DBC_TEXT=1'" : null,
    `  -x ${scriptFile(rid)}`,
    `  ${binary || '/usr/sbin/mysqld'} ${core || 'core'}`,
  ].filter(Boolean).join(' \\\n')
}

// The kit's engines in the order the By hand tab lists them.
export const KIT_ENGINES = [
  { id: 'any', label: 'Any process' },
  { id: 'mysql', label: 'MySQL · Percona Server' },
  { id: 'galera', label: 'Galera · PXC' },
  { id: 'postgres', label: 'PostgreSQL' },
  { id: 'mongodb', label: 'MongoDB' },
  { id: 'valkey', label: 'Valkey' },
]

// ---------------------------------------------------------------- cluster (spec 9.5)

// CLUSTER_ORDER: the Cluster tab reads state and membership first, the error log's story last.
export const CLUSTER_ORDER = ['galera.state', 'galera.view', 'galera.gcomm', 'galera.flow', 'galera.monitors', 'galera.sessions', 'galera.errorlog']

// clusterSummary(envs) → { line, peers } from the Galera readers' facts: "non-Primary since
// 03:23:05.120, lost pxc-1 and pxc-2 (last Primary view 3: pxc-1, pxc-2, pxc-3)", and one entry
// per peer as this node saw it. envs: { rid: envelope }.
export function clusterSummary(envs) {
  const fact = (rid, k) => envs?.[rid]?.facts?.[k]
  const cl = fact('galera.view', 'cluster') || fact('galera.state', 'cluster')
  const ev = fact('galera.errorlog', 'cluster_events') || {}
  const fc = fact('galera.flow', 'flow_control')
  const peers = (fact('galera.gcomm', 'peers') || []).map((p) => {
    const flags = typeof p.flags === 'string' ? p.flags : (p.flags || []).join('; ')
    const bad = /partitioned|evicted|EVICTED|no link|failed|closed/i.test(`${flags} ${p.link}`)
    const slow = /DELAYED|suspect|reconnect/i.test(`${flags} ${p.link}`)
    return { ...p, flags, tone: p.self ? 'info' : bad ? 'danger' : slow ? 'warning' : 'success' }
  })
  if (!cl && !peers.length) return { line: '', peers }
  const and = (xs) => (xs.length <= 1 ? xs.join('') : `${xs.slice(0, -1).join(', ')} and ${xs[xs.length - 1]}`)
  let line = ''
  if (cl) {
    if (cl.primary === false) {
      line = `${cl.status || 'non-Primary'}${ev.non_primary_since ? ` since ${clock(ev.non_primary_since)}` : ''}`
      const lp = cl.last_primary
      if (lp?.members?.length) {
        const now = new Set(cl.members || [])
        const lost = lp.members.filter((m) => m && !now.has(m))
        if (lost.length) line += `, lost ${and(lost)}`
        line += ` (last Primary view ${lp.conf_id}: ${lp.members.join(', ')})`
      } else {
        const gone = peers.filter((p) => !p.self && p.tone === 'danger').map((p) => p.peer)
        if (gone.length) line += `, cut off from ${and(gone)}`
      }
    } else {
      line = `${cl.status || 'Primary'}, ${cl.size ?? (cl.members || []).length} member${(cl.size ?? (cl.members || []).length) === 1 ? '' : 's'}${cl.members?.length ? ` (${cl.members.join(', ')})` : ''}${cl.conf_id != null && cl.conf_id >= 0 ? `, view ${cl.conf_id}` : ''}`
    }
  }
  if (fc?.who === 'self') line += '; this node throttles the cluster (flow control)'
  else if (fc?.who === 'others') line += '; replication is paused by flow control from another member'
  return { line, peers }
}
