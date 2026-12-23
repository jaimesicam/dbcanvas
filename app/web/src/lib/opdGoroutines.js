// opdGoroutines.js: snapshots of the operator's goroutines, as the Operator debugger draws them. Pure
// functions, tested in smoke/opd-goroutines.jsx. The shapes are opdSnapshot, opdGoGroup, opdGo and
// opdWaitEdge (app/opdtypes.go). A goroutine is one line of work inside the operator.

import { shortFrameName } from './opdGo.js'
import { agoWords } from './opdValues.js'
import { q } from './k8sHandoff.js'

export const FULL_BAR = 60000 // a full bar is a minute of waiting

export const TONES = {
  danger: { word: 'stuck', dot: 'bg-danger', text: 'text-danger', icon: 'StatusCrit' },
  warn: { word: 'waits long', dot: 'bg-warning', text: 'text-warning', icon: 'StatusWarn' },
  ok: { word: 'as it should be', dot: 'bg-success', text: 'text-success', icon: 'StatusOk' },
  quiet: { word: 'idle', dot: 'bg-muted', text: 'text-muted', icon: 'Minus' },
}
export const toneOf = (t) => TONES[t] || TONES.quiet

// PURPOSES explains each group in a sentence, for somebody who does not know the operator's code.
export const PURPOSES = {
  worker: 'They run the passes: each takes one object from its controller\'s queue at a time.',
  cron: 'Work on a schedule: version checks, scheduled backups, timers.',
  watch: 'They wait for changes that the API server sends. Waiting is their work.',
  server: 'They answer requests for metrics, health and webhooks. Waiting is their work.',
  runtime: 'Go itself, client libraries and the debugger.',
  other: 'Everything else the operator started.',
}

const WAITS = {
  running: 'running', io: 'an answer over the network', exec: 'a command in a pod', mutex: 'a lock', chan: 'a message from another goroutine', sleep: 'a time to pass',
  select: 'one of several events', cond: 'a signal', syscall: 'the system', idle: 'work', gc: 'the memory cleaner',
}
export const waitWords = (w) => (w?.text ? w.text : WAITS[w?.kind] || '')

export const ownFrame = (row) => (row?.frames || []).find((f) => f.own) || null
export const fileOf = (path) => String(path || '').split('/').pop()

// doingOf is what a goroutine is in the middle of: the innermost function of the operator's own code,
// else the innermost that is not Go's own waiting.
export function doingOf(row) {
  const f = ownFrame(row) || (row?.frames || []).find((x) => !/^(runtime|sync|internal\/|reflect)[./]/.test(x.name)) || row?.frames?.[0]
  if (!f) return ''
  const short = shortFrameName(f.name)
  const bare = short.replace(/^[^.]+\.(?:\([^)]*\)\.)?/, '')
  return `${bare.length < 5 ? short : bare}, ${fileOf(f.file)}:${f.line}`
}

export const sinceWords = (ms) => (ms >= 0 ? agoWords(ms) : '')
export const barOf = (ms) => (ms > 0 ? Math.max(2, Math.min(100, (ms / FULL_BAR) * 100)) : 0)

const words = (r, g) => [r.name, r.object, waitWords(r.wait), r.wait?.kind, r.wait?.peer, r.wait?.pod, toneOf(r.tone).word, g.label, String(r.id), ...(r.frames || []).map((f) => `${f.name} ${f.file}`)].join(' ').toLowerCase()

// groupsFor is the groups to draw: { ...group, rows, open, hidden }. A search opens the folded ones it finds something in.
export function groupsFor(snap, { q: text = '', open = new Set(), closed = new Set() } = {}) {
  const s = text.trim().toLowerCase()
  const out = []
  for (const g of snap?.groups || []) {
    const rows = s ? (g.rows || []).filter((r) => s.split(/\s+/).every((w) => words(r, g).includes(w))) : g.rows || []
    if (s && !rows.length) continue
    const isOpen = s ? true : g.folded ? open.has(g.label) : !closed.has(g.label)
    out.push({ ...g, rows, open: isOpen, found: rows.reduce((n, r) => n + (r.count || 1), 0) })
  }
  return out
}

export const foldedCount = (snap) => (snap?.groups || []).filter((g) => g.folded).reduce((n, g) => n + (g.total || 0), 0)

// rowById finds the row a goroutine is in: rows of the same stack stand for several.
export function rowById(snap, id) {
  for (const g of snap?.groups || []) for (const r of g.rows || []) if (r.id === id || (r.ids || []).includes(id)) return { row: r, group: g }
  return null
}

const RANK = { danger: 0, warn: 1, ok: 2, quiet: 3 }
// firstRow is the row to open by itself: the one the verdict is about, which is the worst that waited longest. With nothing held up, a worker comes first.
export function firstRow(snap) {
  const rows = (snap?.groups || []).filter((g) => !g.folded).flatMap((g) => g.rows || [])
  return [...rows].sort((a, b) => (RANK[a.tone] ?? 3) - (RANK[b.tone] ?? 3) || ((RANK[a.tone] ?? 3) >= 2 ? (b.purpose === 'worker') - (a.purpose === 'worker') : 0) || (b.sinceMs || 0) - (a.sinceMs || 0))[0] || null
}

// stackText is a goroutine's stack as Go prints one, for a case note.
export function stackText(row) {
  if (!row) return ''
  const since = sinceWords(row.sinceMs)
  return [`goroutine ${row.id} [${[row.wait?.kind || 'waiting', since].filter(Boolean).join(', ')}]: ${row.name}${row.object ? ` ${row.object}` : ''}${row.count > 1 ? ` (${row.count} with this stack)` : ''}`,
    ...(row.frames || []).flatMap((f) => [f.name, `\t${f.file}:${f.line}`]), row.created ? `created by ${row.created}` : ''].filter(Boolean).join('\n')
}

// ---------------------------------------------------------------- who waits on whom

const nodeId = (g) => `g:${g}`

// waitGraph is the edges of a snapshot with what stands at their ends:
//   nodes [{ id, kind: go | lock | peer, title, sub, tone, go }], edges [{ from, to, text }]
// A goroutine that holds the lock another waits for is joined to it through the lock.
export function waitGraph(snap) {
  const nodes = new Map()
  const edges = new Map()
  const rep = (id) => rowById(snap, id)?.row?.id ?? id // several goroutines of one stack are one box
  const goNode = (gid) => {
    const id = nodeId(rep(gid))
    if (nodes.has(id)) return id
    const row = rowById(snap, gid)?.row
    nodes.set(id, { id, kind: 'go', go: row?.id ?? gid, title: row ? [row.name, row.count > 1 ? `×${row.count}` : ''].filter(Boolean).join(' ') : `Goroutine ${gid}`,
      sub: row ? [sinceWords(row.sinceMs), doingOf(row).split(',')[0] && `in ${doingOf(row).split(',')[0]}`].filter(Boolean).join(', ') : '', tone: row?.tone || 'quiet', object: row?.object || '' })
    return id
  }
  const link = (from, to, text) => { const k = `${from}>${to}`; if (from !== to && !edges.has(k)) edges.set(k, { from, to, text: text || '' }) }
  for (const e of snap?.edges || []) {
    const from = goNode(e.from)
    const row = rowById(snap, e.from)?.row
    if (e.to.startsWith('g:')) { link(from, goNode(Number(e.to.slice(2))), e.text); continue }
    const peer = e.to.startsWith('peer:')
    const what = e.to.slice(e.to.indexOf(':') + 1)
    if (!nodes.has(e.to)) {
      const since = sinceWords(row?.sinceMs ?? -1)
      nodes.set(e.to, peer
        ? { id: e.to, kind: 'peer', title: row?.wait?.pod ? row.wait.pod.split('/').pop() : what, sub: [since && `no answer for ${since}`, row?.wait?.pod ? what : ''].filter(Boolean).join(', '), tone: row?.tone || 'warn' }
        : { id: e.to, kind: 'lock', title: row?.wait?.lock && !/^0x/.test(row.wait.lock) ? `Lock ${row.wait.lock}` : 'A lock', sub: what, tone: 'quiet' })
    }
    link(from, e.to, e.text)
    if (!peer && row?.wait?.holder) link(e.to, goNode(row.wait.holder), 'held by')
  }
  return { nodes: [...nodes.values()], edges: [...edges.values()] }
}

export const BOX = { w: 240, h: 50, gapX: 40, gapY: 16, pad: 6 }

// layoutWaits places the graph left to right, each box one column after the last that waits for it.
// Boxes that wait for each other are a deadlock: { nodes, edges, width, height, cycles }.
export function layoutWaits({ nodes, edges }, box = BOX) {
  const next = new Map(nodes.map((n) => [n.id, []]))
  for (const e of edges) next.get(e.from)?.push(e.to)
  const cycles = []
  const back = new Set()
  const state = new Map()
  const path = []
  const visit = (id) => {
    state.set(id, 1); path.push(id)
    for (const to of next.get(id) || []) {
      if (state.get(to) === 1) { back.add(`${id}>${to}`); cycles.push(path.slice(path.indexOf(to))) } else if (!state.has(to)) visit(to)
    }
    path.pop(); state.set(id, 2)
  }
  const pointed = new Set(edges.map((e) => e.to))
  for (const n of [...nodes.filter((x) => !pointed.has(x.id)), ...nodes]) if (!state.has(n.id)) visit(n.id)
  const col = new Map(nodes.map((n) => [n.id, 0]))
  for (let i = 0; i < nodes.length; i++) {
    let moved = false
    for (const e of edges) if (!back.has(`${e.from}>${e.to}`) && col.get(e.to) < col.get(e.from) + 1) { col.set(e.to, col.get(e.from) + 1); moved = true }
    if (!moved) break
  }
  const depth = Math.max(0, ...col.values()) + 1
  const cols = Array.from({ length: nodes.length ? depth : 0 }, () => [])
  for (const n of nodes) cols[col.get(n.id)].push(n)
  const at = new Map()
  cols.forEach((list, c) => {
    // A box stands level with the ones that wait for it, as far as there is room.
    const want = (n) => { const ys = edges.filter((e) => e.to === n.id && at.has(e.from)).map((e) => at.get(e.from).y); return ys.length ? ys.reduce((a, b) => a + b, 0) / ys.length : null }
    let y = box.pad
    for (const [n, w] of list.map((n, i) => [n, want(n) ?? i * (box.h + box.gapY) + box.pad]).sort((a, b) => a[1] - b[1])) {
      const top = Math.max(y, w)
      at.set(n.id, { x: box.pad + c * (box.w + box.gapX), y: top })
      y = top + box.h + box.gapY
    }
  })
  const placed = nodes.map((n) => ({ ...n, ...at.get(n.id) }))
  return {
    nodes: placed, cycles,
    edges: edges.map((e) => {
      const a = at.get(e.from); const b = at.get(e.to)
      const loop = back.has(`${e.from}>${e.to}`)
      const [x1, y1, x2, y2] = loop ? [a.x + box.w / 2, a.y + box.h, b.x + box.w / 2, b.y + box.h] : [a.x + box.w, a.y + box.h / 2, b.x, b.y + box.h / 2]
      const mid = (x1 + x2) / 2
      return { ...e, loop, d: loop ? `M${x1} ${y1} C${x1} ${y1 + 26} ${x2} ${y2 + 26} ${x2} ${y2}` : `M${x1} ${y1} C${mid} ${y1} ${mid} ${y2} ${x2 - 1} ${y2}` }
    }),
    width: nodes.length ? cols.length * (box.w + box.gapX) - box.gapX + 2 * box.pad : 0,
    height: placed.reduce((m, n) => Math.max(m, n.y + box.h + box.pad), 0) + (cycles.length ? 24 : 0),
  }
}

// waitLines is the same graph in sentences, one per chain from who waits first to what is waited for last.
export function waitLines({ nodes, edges }) {
  const by = new Map(nodes.map((n) => [n.id, n]))
  const name = (n) => `${n.title}${n.sub ? ` (${n.sub})` : ''}`
  const pointed = new Set(edges.map((e) => e.to))
  const starts = nodes.filter((n) => !pointed.has(n.id))
  const out = []
  const walk = (id, text, seen) => {
    const to = edges.filter((e) => e.from === id)
    if (!to.length) { out.push(`${text}.`); return }
    for (const e of to) {
      const n = by.get(e.to)
      const how = by.get(id).kind === 'lock' ? ', held by ' : text.includes(' waits for ') ? ', which waits for ' : ' waits for '
      if (seen.has(e.to)) out.push(`${text}${how}${n.title} again: none of them can go on.`)
      else walk(e.to, `${text}${how}${name(n)}`, new Set([...seen, e.to]))
    }
  }
  for (const n of starts.length ? starts : nodes.slice(0, 1)) walk(n.id, name(n), new Set([n.id]))
  return out
}

// clip cuts a text to what fits in a box of the graph, about 6.2 px for a character at 12 px.
export const clip = (s, px, each = 6.2) => { const n = Math.floor(px / each); return String(s).length > n ? `${String(s).slice(0, Math.max(1, n - 1))}…` : String(s) }

// ---------------------------------------------------------------- two snapshots

const WAITS_BY_TRADE = new Set(['watch', 'server', 'runtime'])
// placeOf is where a goroutine is and what it waits for; line numbers of dependencies are left out.
const placeOf = (r) => { const f = ownFrame(r) || r.frames?.[0]; return f ? `${f.name}:${f.line}|${r.wait?.kind}|${r.wait?.peer || r.wait?.lock || ''}` : `|${r.wait?.kind}` }

// compareSnapshots says of the goroutines of b what they were doing in a:
//   stuck    at the same place with the same wait, and waiting is not their work
//   moved    still there, somewhere else
//   fresh    not there before
//   ended    gone since
//   resting  at the same place, as they should be: { n }
export function compareSnapshots(a, b) {
  const [first, then] = (a?.at || 0) <= (b?.at || 0) ? [a, b] : [b, a]
  const was = new Map()
  const each = (s, f) => { for (const g of s?.groups || []) for (const r of g.rows || []) for (const id of r.ids?.length ? r.ids : [r.id]) f(id, r, g) }
  each(first, (id, r, g) => was.set(id, { r, g }))
  const rows = { stuck: new Map(), moved: new Map(), fresh: new Map(), ended: new Map() }
  let resting = 0
  const add = (kind, id, r, g, more) => { const m = rows[kind]; const k = `${r.id}|${more?.was?.id ?? ''}`; const x = m.get(k); if (x) x.n++; else m.set(k, { id, row: r, group: g, n: 1, ...more }) }
  each(then, (id, r, g) => {
    const w = was.get(id)
    was.delete(id)
    if (!w) return add('fresh', id, r, g)
    // A worker at the same place in another pass came back there: it was not standing still.
    if (w.r.passStart > 0 && r.passStart > 0 && Math.abs(w.r.passStart - r.passStart) > 1000) return add('moved', id, r, g, { was: w.r, again: placeOf(w.r) === placeOf(r) })
    if (placeOf(w.r) !== placeOf(r)) return add('moved', id, r, g, { was: w.r })
    const rest = WAITS_BY_TRADE.has(g.purpose) || g.folded || ['idle', 'gc', 'running'].includes(r.wait?.kind) || (r.wait?.kind === 'sleep' && !(r.passStart > 0 && r.tone === 'warn')) || (!r.stuck && ['ok', 'quiet'].includes(r.tone) && r.wait?.kind !== 'mutex')
    if (rest) { resting++; return undefined }
    return add('stuck', id, r, g, { was: w.r })
  })
  for (const [id, w] of was) add('ended', id, w.r, w.g)
  const list = (k) => [...rows[k].values()].sort((x, y) => (y.row.sinceMs || 0) - (x.row.sinceMs || 0))
  // Only the work of the operator's own code is worth a line; the rest is counted.
  const own = (l) => l.filter((x) => !WAITS_BY_TRADE.has(x.group.purpose) && !x.group.folded)
  const total = (l) => l.reduce((n, x) => n + x.n, 0)
  const [moved, fresh, ended] = ['moved', 'fresh', 'ended'].map(list)
  return { first, then, gapMs: (then?.at || 0) - (first?.at || 0), stuck: list('stuck'), moved: own(moved), fresh: own(fresh), ended: own(ended), counts: { moved: total(moved), fresh: total(fresh), ended: total(ended) }, resting }
}

export function compareWords(c) {
  const gap = agoWords(c.gapMs)
  if (!c.stuck.length) return `Nothing is stuck between the two: in ${gap} everything that was at work moved on.`
  const x = c.stuck[0]
  const head = `${x.row.name}${x.row.object ? ` on ${x.row.object}` : ''} is stuck: ${gap} later it is still in ${doingOf(x.row)}, waiting for ${waitWords(x.row.wait) || 'the same thing'}.`
  return c.stuck.length > 1 ? `${head} ${c.stuck.length - 1} more ${c.stuck.length === 2 ? 'is' : 'are'} at the same place too.` : head
}

// ---------------------------------------------------------------- what to do next

// returnMarker stops one goroutine when the function it is in returns: the frame given, or the
// innermost of the operator's own.
export function returnMarker(row, frame = ownFrame(row)) {
  if (!row || !frame) return null
  const short = shortFrameName(frame.name)
  return { id: `fn:${frame.name}@return:g${row.id}`, kind: 'once', func: frame.name, return: true, cond: `runtime.curg.goid == ${row.id}`, label: `Goroutine ${row.id} returns from ${short}` }
}

export const podParts = (arg) => { const i = String(arg || '').indexOf('/'); return i < 0 ? { ns: '', name: String(arg || '') } : { ns: arg.slice(0, i), name: arg.slice(i + 1) } }

// nextSteps is the server's list with the two that always make sense, in the order they are drawn.
export function nextSteps(snap, row) {
  const list = [...(snap?.next || [])]
  if (snap && !list.some((n) => n.id === 'core')) list.push({ id: 'core', label: 'Take a core of the operator', text: 'An offline copy of its memory, to read later.' })
  if (row && ownFrame(row) && row.wait?.kind !== 'idle' && !list.some((n) => n.id === 'stop-on-return')) list.push({ id: 'stop-on-return', label: 'Stop it when it returns' })
  const order = ['packets', 'states', 'stop-on-return', 'core', 'log', 'kubectl']
  return list.sort((a, b) => order.indexOf(a.id) - order.indexOf(b.id))
}

const portOf = (t) => t?.hostPort || t?.nodePort || 30400

// byHandOf is the same snapshot with Delve's own client.
export function byHandOf(target, row) {
  const at = target?.hostPort ? `127.0.0.1:${target.hostPort}` : `NODE:${portOf(target)}`
  return [`dlv connect ${at}`, 'goroutines -with user -group userloc', ...(row ? [`goroutine ${row.id} bt 40`] : []), 'exit -c'].join('\n')
}

// coreSteps is how a core of a debug build's operator is taken: { title, text, note }. Delve holds the
// process and nothing else can attach to it, so Delve writes the core itself.
const OPERATORS = {
  pxc: ['percona-xtradb-cluster-operator', 'percona-xtradb-cluster-operator'], ps: ['percona-server-mysql-operator', 'manager'],
  psmdb: ['percona-server-mongodb-operator', 'percona-server-mongodb-operator'], pg: ['percona-postgresql-operator', 'operator'],
}
export function coreSteps(target) {
  const op = OPERATORS[target?.operator]
  if (!op) return []
  const [name, container] = op
  const pod = `kubectl exec -n ${q(target.namespace || 'default')} deploy/${name} -c ${container} --`
  const script = ['dump /tmp/operator.core', 'exit -c'].join('\\n')
  return [
    { title: 'Write the core inside the pod', text: `${pod} sh -c ${q(`printf '${script}\\n' > /tmp/core.dlv; echo y | /dbcanvas-debug/dlv connect 127.0.0.1:40000 --init /tmp/core.dlv`)}`,
      note: 'The operator is paused while its memory is copied, a second or a few. The y answers Delve when markers are set: they stay, and the operator runs on.' },
    { title: 'Bring the core here', text: `${pod} cat /tmp/operator.core > operator.core`, note: 'It holds what the operator had in memory, passwords too.' },
    { title: 'Bring the program it belongs to', text: `${pod} cat /dbcanvas-debug/${name} > ${name}` },
    { title: 'Read it', text: `dlv core ${name} operator.core`, note: 'The debugger of this page, on a copy: goroutines, stacks and values, and nothing is paused. Core dump reads it too (Upload a core, Any process) when it is from an amd64 node; on others only Delve can read the threads.' },
    { title: 'Free the space in the pod', text: `${pod} rm /tmp/operator.core /tmp/core.dlv` },
  ]
}
