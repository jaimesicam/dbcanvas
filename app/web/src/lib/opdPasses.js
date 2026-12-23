// opdPasses.js: the pure half of the Operator debugger's Passes tab. How passes fold, filter, wait
// behind "3 new passes" and share one time scale; what a step costs; what a step's marker does next;
// which log lines belong to which pass. The passes come from app/opdwatch.go and app/opdtrace.go
// (types in app/opdtypes.go).

export const plural = (n, one, many = `${one}s`) => `${Number(n || 0).toLocaleString('en-US')} ${n === 1 ? one : many}`
const list = (v) => (Array.isArray(v) ? v : [])

// ---------------------------------------------------------------- words

export const CLASSES = [
  { id: 'all', label: 'All' },
  { id: 'changes', label: 'Changes' },
  { id: 'errors', label: 'Errors' },
  { id: 'quiet', label: 'Quiet' },
]

// How a reason is known. The word is always printed beside it.
export const HOW = {
  traced: { word: 'traced', says: 'Read from the operator itself, by a marker, while this pass ran.' },
  read: { word: 'read', says: 'Read from the API server or the operator\'s log.' },
  inferred: { word: 'inferred', says: 'Worked out from what happened just before. It can be wrong: several changes can lead to one pass.' },
}
export const howOf = (how) => HOW[how] || HOW.inferred

export const TONES = {
  quiet: { word: 'Quiet', fill: 'var(--muted)' },
  ok: { word: 'Changed something', fill: 'var(--success)' },
  warn: { word: 'Worth a look', fill: 'var(--warning)' },
  danger: { word: 'Failed', fill: 'var(--danger)' },
  running: { word: 'Running now', fill: 'var(--primary)' },
}
// Only Trace sees a pass begin; one known from the log or the metrics is over, though not always timed.
export const isRunning = (p) => p.how === 'traced' && !(p.durMs >= 0)
export const toneOf = (p) => (isRunning(p) ? 'running' : TONES[p.tone] ? p.tone : p.class === 'errors' ? 'danger' : p.class === 'changes' ? 'ok' : 'quiet')

export const nameOf = (object = '') => object.slice(object.indexOf('/') + 1)
export const nsOf = (object = '') => (object.includes('/') ? object.slice(0, object.indexOf('/')) : '')
// "pxc-controller" is "pxc" in a narrow column; the whole name is on hover.
export const shortController = (name = '') => name.replace(/[-_.]?controller$/i, '') || name

// durText is a length of time in at most four figures: "0.4 ms", "310 ms", "2.31 s", "1 m 04 s".
export function durText(ms) {
  if (!(ms >= 0)) return ''
  if (ms < 1) return `${ms === 0 ? 0 : Math.max(0.1, Math.round(ms * 10) / 10)} ms`
  if (ms < 999.5) return `${ms < 10 ? Math.round(ms * 10) / 10 : Math.round(ms)} ms`
  if (ms < 59950) return `${(ms / 1000).toFixed(ms < 9995 ? 2 : 1)} s`
  const s = Math.round(ms / 1000)
  if (s < 3600) return `${Math.floor(s / 60)} m ${String(s % 60).padStart(2, '0')} s`
  return `${Math.floor(s / 3600)} h ${String(Math.floor(s / 60) % 60).padStart(2, '0')} m`
}

// ---------------------------------------------------------------- the time bar

const NICE = [100, 200, 500, 1000, 2000, 5000, 10000, 20000, 30000, 60000, 120000, 300000, 600000, 1800000, 3600000]
export const scaleText = (ms) => (ms < 1000 ? `${ms} ms` : ms < 60000 ? `${ms / 1000} s` : ms < 3600000 ? `${ms / 60000} min` : `${ms / 3600000} h`)

// scaleOf is what a full bar stands for: a round number that nineteen passes in twenty fit under,
// so that one wait of ten minutes does not flatten the rest. `was` is the scale on screen: it grows
// at once and shrinks only when the bars would all be stubs, or every new pass would redraw them all.
export function scaleOf(passes, was = 0) {
  const d = list(passes).map((p) => p.durMs).filter((v) => v > 0).sort((a, b) => a - b)
  if (!d.length) return was || 1000
  const top = d[Math.min(d.length - 1, Math.ceil(d.length * 0.95) - 1)]
  const want = NICE.find((n) => n >= top) || NICE[NICE.length - 1]
  return was > want && was <= want * 5 ? was : want
}

// barOf is one bar: its width in per cent, and whether the pass ran past the end of the scale.
export function barOf(ms, scale) {
  if (!(ms >= 0)) return { w: 0, over: false }
  return { w: Math.max(1.5, Math.min(100, (ms / scale) * 100)), over: ms > scale }
}

// ---------------------------------------------------------------- filters

export const countOf = (p) => Math.max(1, p.fold || 0)
export const classOf = (p) => (isRunning(p) && p.class !== 'errors' ? 'running' : p.class || (p.err ? 'errors' : p.writes > 0 ? 'changes' : 'quiet'))

const inScope = (p, f) => (!f.controller || p.controller === f.controller) && (!f.object || p.object === f.object) && (!f.error || errorKey(p.err) === f.error || list(f.ids).includes(p.id))
// A pass that still runs is in every list but Quiet: nobody knows yet what it will do.
const inClass = (p, c) => !c || c === 'all' || classOf(p) === c || (classOf(p) === 'running' && c === 'changes')
export const filterPasses = (passes, f = {}) => list(passes).filter((p) => inScope(p, f) && inClass(p, f.class))

// countsOf counts passes, not rows: a folded row is as many as it stands for.
export function countsOf(passes, f = {}) {
  const n = { all: 0, changes: 0, errors: 0, quiet: 0 }
  for (const p of list(passes)) {
    if (!inScope(p, f)) continue
    n.all += countOf(p)
    const c = classOf(p)
    if (c in n) n[c] += countOf(p)
  }
  return n
}

// choicesOf is what the two pick lists offer, with how many passes each has. The controllers the
// operator is known to have are listed though none of their passes was seen yet.
export function choicesOf(passes, controllers = [], controller = '') {
  const byC = new Map(list(controllers).map((c) => [c.name || c, 0]))
  const byO = new Map()
  for (const p of list(passes)) {
    byC.set(p.controller, (byC.get(p.controller) || 0) + countOf(p))
    if (!controller || p.controller === controller) byO.set(p.object, (byO.get(p.object) || 0) + countOf(p))
  }
  const rows = (m) => [...m].filter(([k]) => k).map(([id, n]) => ({ id, n })).sort((a, b) => b.n - a.n || a.id.localeCompare(b.id))
  return { controllers: rows(byC), objects: rows(byO) }
}

// errorKey is an error with its variable parts removed, the way the server groups them.
export const errorKey = (text) => String(text || '')
  .replace(/(current topology: )\{.*\}/, '$1{…}')
  .replace(/\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f-]{20,}\b/gi, '<id>')
  .replace(/\b\d{1,3}(\.\d{1,3}){3}(:\d+)?\b/g, '<address>')
  .replace(/"[^"]*"/g, '"…"')
  .replace(/\b0x[0-9a-f]+\b/gi, '<n>')
  .replace(/\d+/g, '<n>')
  .replace(/\s+/g, ' ').trim()

// ---------------------------------------------------------------- order and folding

const byTime = (a, b) => (b.start - a.start) || (a.id < b.id ? 1 : a.id > b.id ? -1 : 0)

const idsOf = (p) => { const ids = list(p.foldIds); return ids.includes(p.id) ? ids : [p.id, ...ids] }

// mergePasses puts lists of passes into one, newest first. The same pass twice is the later one
// given. A row the server folded stands only for the passes that are not in the list themselves, so
// that none is counted twice.
export function mergePasses(...lists) {
  const m = new Map()
  for (const l of lists) for (const p of list(l)) if (p?.id) m.set(p.fold > 1 ? `${p.id}+` : p.id, p)
  const seen = new Set([...m.values()].filter((p) => !(p.fold > 1)).map((p) => p.id))
  const out = []
  for (const p of [...m.values()].sort(byTime)) {
    if (!(p.fold > 1)) { out.push(p); continue }
    if (!list(p.foldIds).length) { if (!seen.has(p.id)) out.push(p); continue }
    // The server names at most a thousand; the rest is only counted.
    const uncounted = Math.max(0, p.fold - idsOf(p).length)
    const ids = idsOf(p).filter((id) => !seen.has(id))
    ids.forEach((id) => seen.add(id))
    if (ids.includes(p.id)) out.push({ ...p, fold: ids.length + uncounted, foldIds: ids })
    // Its newest pass is in the list by itself: the rest is a row of its own, further down.
    else if (ids.length) out.push({ ...p, id: ids[0], fold: ids.length + uncounted, foldIds: ids, start: p.foldFrom || p.start })
  }
  return out.sort(byTime)
}

const ROUTINE = new Set(['', 'resync', 'requeue', 'unknown', undefined])
const folds = (p) => classOf(p) === 'quiet' && !p.kept && !p.stopped && p.why?.kind !== 'forced' && !isRunning(p)
const foldKey = (p) => `${p.controller} ${p.object} ${ROUTINE.has(p.why?.kind) ? 'routine' : `${p.why.kind} ${p.why.text}`}`

// foldPasses makes the rows: quiet passes of one controller over one object are one row until
// something happened, to any object, so that the order of events is never lost in a fold. Rows are
// { key, pass, n, from, members }: pass is the newest, members are the ones this page has.
export function foldPasses(passes, { all = false, picked = [] } = {}) {
  const rows = []
  let open = new Map()
  for (const p of list(passes)) {
    if (!folds(p) || (all && !(p.fold > 1)) || picked.includes(p.id)) {
      if (!folds(p)) open = new Map()
      rows.push({ key: p.id, pass: p, n: countOf(p), from: p.foldFrom || p.start, members: [p] })
      continue
    }
    const k = foldKey(p)
    const row = open.get(k)
    if (!row || all) {
      const fresh = { key: '', pass: p, n: countOf(p), from: p.foldFrom || p.start, members: [p] }
      rows.push(fresh)
      if (!all) open.set(k, fresh)
      continue
    }
    row.n += countOf(p)
    row.from = Math.min(row.from, p.foldFrom || p.start)
    row.members.push(p)
  }
  // The oldest pass names the fold: it grows at the other end.
  for (const r of rows) if (!r.key) { const last = r.members[r.members.length - 1]; r.key = r.n > 1 ? `fold:${list(last.foldIds).slice(-1)[0] || last.id}` : last.id }
  return rows
}

export const foldedNote = (rows) => {
  const f = rows.filter((r) => r.n > 1)
  const n = f.reduce((s, r) => s + r.n, 0)
  return n ? `${plural(n, 'quiet pass', 'quiet passes')} folded into ${plural(f.length, 'row')}.` : ''
}

// idsMissing are the passes a fold stands for that this page does not have.
export function idsMissing(row) {
  const have = new Set(row.members.filter((p) => !(p.fold > 1)).map((p) => p.id))
  return row.members.flatMap((p) => list(p.foldIds)).filter((id) => !have.has(id))
}

// foldMembers are the single passes of a fold: its own, and of `more` the ones it stands for.
export function foldMembers(row, more = []) {
  const ids = new Set(row.members.flatMap((p) => [p.id, ...list(p.foldIds)]))
  const m = new Map()
  for (const p of [...list(more), ...row.members]) if (!(p.fold > 1) && ids.has(p.id)) m.set(p.id, p)
  // A server's fold is also its newest pass.
  for (const p of row.members) if (p.fold > 1 && !m.has(p.id) && p.start !== p.foldFrom) m.set(p.id, { ...p, fold: 0, foldIds: undefined })
  return [...m.values()].sort(byTime)
}

const spacing = (row) => (row.n > 1 && row.pass.start > row.from ? (row.pass.start - row.from) / (row.n - 1) : 0)
// whyText is why a row ran: a fold says how many times, and how far apart when the reason does not.
export function whyText(row) {
  const why = row.pass.why?.text || 'Not known'
  if (row.n < 2) return why
  const every = spacing(row)
  return `${why}${every && !/every|\d/.test(why) ? `, about every ${every < 59500 ? `${Math.max(0.1, Math.round(every / (every < 9500 ? 100 : 1000)) / (every < 9500 ? 10 : 1))} s` : durText(every)}` : ''} (×${row.n})`
}

export const didText = (p) => p.did || p.err || (isRunning(p) ? 'Running now' : classOf(p) === 'quiet' ? 'No change' : 'Not known')

// ---------------------------------------------------------------- live, without a jump

// holdList is the list while somebody reads it (the pointer is over it, or it is scrolled): the
// passes that were there, brought up to date where they stand, and the newer ones as `waiting`.
export function holdList(held, latest) {
  if (!held) return { passes: list(latest), waiting: [] }
  const now = new Map(list(latest).map((p) => [p.id, p]))
  const known = new Set(held.flatMap((p) => [p.id, ...list(p.foldIds)]))
  const passes = held.map((p) => { const n = now.get(p.id); return n && !(p.fold > 1) && !(n.fold > 1) ? n : p })
  const end = held.length ? held[held.length - 1] : null
  const last = end ? end.foldFrom || end.start : 0
  const waiting = []
  const old = []
  for (const p of list(latest)) {
    const ids = list(p.foldIds).length ? p.foldIds : [p.id]
    const n = ids.filter((id) => !known.has(id)).length
    if (!n || known.has(p.id)) continue
    if (p.start >= last) waiting.push(n === countOf(p) ? p : { ...p, fold: n > 1 ? n : 0 })
    else old.push(p) // older ones go under what is read: nothing moves
  }
  return { passes: old.length ? mergePasses(passes, old) : passes, waiting }
}

export const waitingCount = (waiting, f) => filterPasses(waiting, f).reduce((n, p) => n + countOf(p), 0)

// ---------------------------------------------------------------- compare

// pickPass adds or removes one of the two passes to compare; a third takes the older pick's place.
export function pickPass(picked, id) {
  if (picked.includes(id)) return picked.filter((x) => x !== id)
  return [...picked, id].slice(-2)
}

// whyNotCompare says why a pass cannot be the second one, "" when it can.
export function whyNotCompare(first, p) {
  if (!first || first.id === p.id) return ''
  if (isRunning(p)) return 'This pass has not ended yet'
  if (first.controller !== p.controller) return `Pick another pass of ${first.controller}: two controllers take different steps`
  if (first.object !== p.object) return `Pick another pass over ${nameOf(first.object)}`
  return ''
}
// The older one stands on the left.
export const orderPair = (a, b) => (a.start <= b.start ? [a, b] : [b, a])

// ---------------------------------------------------------------- the keyboard

// moveRow is the row after a key, as an index; -1 when the key does not move.
export function moveRow(key, at, n, page = 10) {
  if (!n) return -1
  const to = { ArrowDown: at + 1, j: at + 1, ArrowUp: at - 1, k: at - 1, Home: 0, End: n - 1, PageDown: at + page, PageUp: at - page }[key]
  return to === undefined ? -1 : Math.max(0, Math.min(n - 1, to))
}

export const KEYS = [
  { on: ['↑', '↓'], what: 'Move between passes' },
  { on: ['Enter'], what: 'Open the pass' },
  { on: ['→', '←'], what: 'Open or close a folded row' },
  { on: ['c'], what: 'Pick it to compare; pick two' },
  { on: ['n'], what: 'Show the new passes' },
  { on: ['Esc'], what: 'Drop the picks' },
]

// ---------------------------------------------------------------- tiles

const num = (...vs) => { for (const v of vs) if (typeof v === 'number' && Number.isFinite(v)) return v; return null }
const sec = (s) => (s < 60 ? `${s < 10 ? Math.round(s * 10) / 10 : Math.round(s)} s` : durText(s * 1000))

// tilesOf is the row of numbers above the list. What is not known says so and why, never 0.
export function tilesOf({ tiles, errors, passes, state, stats, metrics = true, now = Date.now() } = {}) {
  const t = tiles || {}
  const out = []
  const per = list(t.byController).filter((c) => c.perMin > 0)
  const rate = num(t.perMin)
  out.push({
    id: 'rate', label: 'Passes a minute',
    value: rate === null ? '?' : String(rate < 10 ? Math.round(rate * 10) / 10 : Math.round(rate)),
    hint: rate === null ? (metrics ? 'counting' : 'needs the operator\'s metrics') : per.length ? per.slice(0, 3).map((c) => `${Math.round(c.perMin * 10) / 10} ${shortController(c.controller)}`).join(' · ') + (per.length > 3 ? ` · ${per.length - 3} more` : '') : 'all controllers',
  })
  const recent = list(passes).filter((p) => p.class === 'errors' && p.start > now - 600e3)
  const errs = num(t.errors10m) ?? recent.length
  const common = t.commonest || [...list(errors)].filter((g) => !g.last || g.last > now - 600e3).sort((a, b) => (b.count || 0) - (a.count || 0))[0]?.text || recent[0]?.err || ''
  out.push({ id: 'errors', label: 'Errors, last 10 min', value: String(errs), tone: errs > 0 ? 'danger' : '', hint: errs > 0 ? common || 'open the errors for the messages' : 'none', filter: errs > 0 ? 'errors' : '' })
  const slow = t.slowStep?.name ? { name: t.slowStep.name, p95: t.slowStep.p95Ms } : slowest(stats)
  const p95 = num(t.passP95Ms)
  if (slow) out.push({ id: 'slow', label: 'Slowest step, p95', value: durText(slow.p95), hint: slow.name, title: 'Nineteen times in twenty the step took less than this. Times are of the debug build, which is slower than the release.' })
  else out.push({ id: 'slow', label: p95 === null ? 'Slowest step, p95' : 'A whole pass, p95', value: p95 === null ? '?' : durText(p95), hint: p95 !== null && t.passP95Of ? `${shortController(t.passP95Of)}; Trace times each step` : t.slowHint || 'Trace times each step', title: 'Nineteen times in twenty a pass took less than this. The steps inside a pass can only be timed with Trace.' })
  const queues = list(state?.queues)
  const depth = num(t.queue) ?? (queues.length ? queues.reduce((n, q) => n + (q.depth || 0), 0) : null)
  const longest = queues.reduce((m, q) => Math.max(m, q.waitingSec || 0), num(t.longestSec) || 0)
  const workers = num(t.workers)
  out.push({
    id: 'queue', label: 'Waiting in the queue', value: depth === null ? '?' : String(depth), tone: depth > 5 ? 'warn' : '',
    hint: depth === null ? 'needs the operator\'s metrics' : longest >= 5 ? `one pass has run for ${sec(longest)}` : workers !== null ? `${plural(workers, 'worker')} in all` : queues.length ? `${plural(queues.length, 'controller')}` : 'objects to look at',
  })
  const stopped = Math.max(num(state?.stoppedMs, t.stoppedMs) || 0, state?.status === 'stopped' && state.stop?.at ? now - state.stop.at : 0)
  out.push({ id: 'stopped', label: 'Stopped by a debugger', value: stopped >= 1000 ? sec(Math.floor(stopped / 1000)) : stopped > 0 ? durText(stopped) : '0 s', tone: state?.status === 'stopped' ? 'warn' : '', hint: state?.status === 'stopped' ? 'stopped now' : 'this session' })
  return out
}

// ---------------------------------------------------------------- what the steps cost

const quantile = (sorted, q) => sorted[Math.max(0, Math.min(sorted.length - 1, Math.ceil(sorted.length * q) - 1))]

// stepStats is each step's share of the pass and its p95, from traced passes read whole. A pass a
// stop happened in is left out: its times are the reader's, not the operator's.
export function stepStats(passes, controller = '') {
  const by = new Map()
  let n = 0
  for (const p of list(passes)) {
    if (!p?.steps?.length || p.stopped || !(p.durMs > 0) || (controller && p.controller !== controller)) continue
    n++
    const sum = new Map()
    for (const s of p.steps) {
      if (!(s.durUs >= 0)) continue
      const k = s.step || s.func
      const was = sum.get(k) || { us: 0, name: s.name, func: s.func, depth: s.depth || 0 }
      was.us += s.durUs
      sum.set(k, was)
    }
    for (const [k, v] of sum) {
      const row = by.get(k) || { id: k, name: v.name, func: v.func, depth: v.depth, ms: [], share: [] }
      row.ms.push(v.us / 1000)
      row.share.push(v.us / 1000 / p.durMs)
      by.set(k, row)
    }
  }
  const steps = new Map()
  for (const [k, r] of by) {
    r.ms.sort((a, b) => a - b); r.share.sort((a, b) => a - b)
    const stat = { id: k, name: r.name, func: r.func, depth: r.depth, n: r.ms.length, p95: quantile(r.ms, 0.95), median: quantile(r.ms, 0.5), share: Math.min(1, r.share.reduce((a, b) => a + b, 0) / n) }
    steps.set(k, stat)
    if (r.func && !steps.has(r.func)) steps.set(r.func, stat)
  }
  return { n, steps }
}
const slowest = (stats) => (stats?.n ? [...new Set(stats.steps.values())].sort((a, b) => b.p95 - a.p95 || a.depth - b.depth)[0] || null : null)
export const statOf = (stats, step) => stats?.steps?.get(step.id) || stats?.steps?.get(step.func) || null

// wantPasses are the traced passes whose steps should be read next, newest first, at most `max` held.
export const wantPasses = (passes, have, max = 24) => list(passes).filter((p) => p.how === 'traced' && p.durMs >= 0 && !p.stopped && !(p.fold > 1)).slice(0, max).filter((p) => !have.has(p.id)).map((p) => p.id)

// ---------------------------------------------------------------- the reconcile map

export const MARKS = {
  none: { word: 'Mark', sign: '', says: 'No marker' },
  trace: { word: 'Trace', sign: '◇', says: 'Records this step and lets the operator run on' },
  stop: { word: 'Stop', sign: '●', says: 'Stops the operator when a pass gets here' },
}
export const nextKind = (kind) => ({ none: 'trace', trace: 'stop', stop: 'none' }[kind] || 'none')

export const stepMarkerID = (step) => `fn:${step.func}`
export const markerOf = (markers, step) => {
  const at = list(markers).filter((m) => m.func === step.func && !m.return && !m.off)
  return at.find((m) => m.kind !== 'trace') || at.find((m) => !m.group || m.group === 'step') || null
}
export const kindOf = (marker) => (!marker ? 'none' : marker.kind === 'trace' ? 'trace' : 'stop')

// cycleMark is the command one press of a step's marker sends. A rule somebody wrote on the marker
// (a condition, an object) goes with it from trace to stop.
export function cycleMark(markers, step) {
  const m = markerOf(markers, step)
  const next = nextKind(kindOf(m))
  if (next === 'none') return { cmd: 'unmark', args: { ids: [m.id] }, next }
  const keep = m ? Object.fromEntries(['cond', 'hit', 'object', 'exprs'].filter((k) => m[k]?.length).map((k) => [k, m[k]])) : {}
  return { cmd: 'markers', args: { set: [{ ...keep, id: m?.id || stepMarkerID(step), kind: next, func: step.func, label: step.name, step: step.id }] }, next }
}

export const inside = (step, id) => !!id && (step.id === id || step.func === id || list(step.steps).some((s) => inside(s, id)))

// placesOf says of each step, while the operator is stopped in a pass of this controller, whether it
// is done, here or to come. A step before "here" that no marker saw is "passed": it may have been
// skipped, and the page says so.
export function placesOf(steps, card) {
  const out = new Map()
  if (!card) return out
  const ran = new Set(list(card.steps).filter((s) => s.durUs >= 0).flatMap((s) => [s.step, s.func]))
  const open = new Set(list(card.steps).filter((s) => !(s.durUs >= 0)).flatMap((s) => [s.step, s.func]))
  const here = card.here || ''
  const walk = (level, before) => {
    const at = level.findIndex((s) => inside(s, here) || (!here && (open.has(s.id) || open.has(s.func))))
    level.forEach((s, i) => {
      const seen = ran.has(s.id) || ran.has(s.func)
      const place = i === at ? 'here' : seen ? 'done' : at >= 0 ? (i < at ? 'passed' : 'next') : before
      out.set(s.id, place)
      walk(list(s.steps), place === 'here' ? 'next' : place === 'done' ? 'passed' : place)
    })
  }
  walk(list(steps), here ? 'next' : 'unknown')
  return out
}
export const PLACES = {
  here: { word: 'you are here', sign: '▶' },
  done: { word: 'done', sign: '✓' },
  passed: { word: 'passed or skipped', sign: '·' },
  next: { word: 'to come', sign: '○' },
  unknown: { word: '', sign: '' },
}

// The marker groups, with what each costs the operator.
export const GROUPS = [
  { id: 'step', label: 'Every step above', says: 'When each step begins and ends, for its share and its time.', cost: 'Low: two pauses for each step of a pass.' },
  { id: 'api', label: 'API writes', says: 'Every create, update, patch and delete, with what was sent.', cost: 'Low: a quiet pass writes little or nothing.' },
  { id: 'reads', label: 'API reads', says: 'Every get and list.', cost: 'High: one pass can read dozens of objects, and each read pauses it.' },
  { id: 'db', label: 'Database calls', says: 'The statements the operator sends to the databases, with passwords hidden.', cost: 'Medium: a few pauses for each pod it asks.' },
  { id: 'exec', label: 'Commands in pods', says: 'What it runs inside the pods, and how long that took.', cost: 'Low: few calls, and each takes far longer than the pause.' },
]

// budgetText is what the markers cost so far.
export function budgetText(trace) {
  if (!trace) return ''
  const pct = (v) => `${v < 0.1 && v > 0 ? 'under 0.1' : Math.round(v * 10) / 10} %`
  const hits = trace.hits || 0
  const limit = trace.budgetPct ? ` They are taken off if they pass ${pct(trace.budgetPct)} of the time.` : ''
  if (!hits) return `No marker was reached yet.${limit}`
  return `Paused the operator for ${durText((trace.pausedUs || 0) / 1000)} in all, over ${plural(hits, 'hit')}${trace.sharePct >= 0 ? `: ${pct(trace.sharePct)} of the last five minutes` : ''}.${limit}`
}

export const canStep = (target) => (target?.level || 'step') !== 'watch'

// ---------------------------------------------------------------- errors, loops

const text1 = (...vs) => vs.find((v) => typeof v === 'string' && v) || ''

export const errorRows = (errors) => list(errors).map((g, i) => ({
  ...g, key: text1(g.key, g.id) || String(i), text: text1(g.text, g.message, g.msg, g.sample), sample: text1(g.sample, g.raw, g.text, g.message), count: g.count || 1, first: g.first || 0, last: g.last || 0, step: text1(g.step), ids: list(g.passes || g.ids),
})).sort((a, b) => b.last - a.last || b.count - a.count)

// loopText is a loop in one sentence, the server's own when it wrote one.
export function loopText(l) {
  const n = l.count || l.passes || 0
  const who = list(l.managers).map((m) => (typeof m === 'string' ? m : m.name)).filter(Boolean)
  const what = nameOf(l.name || l.object || '') || 'An object'
  return {
    values: list(l.values),
    title: l.field || l.fields?.length ? 'Something else is fighting over' : 'The operator keeps changing the same thing',
    fields: l.field ? [l.field] : list(l.fields),
    text: l.text || `${l.kind ? `${l.kind} ` : ''}${what} has been changed on each of the last ${n} passes.`,
    who,
  }
}

// ---------------------------------------------------------------- the operator's log

export const LEVELS = [
  { id: 'all', label: 'All' },
  { id: 'info', label: 'Info and up' },
  { id: 'warn', label: 'Warnings and errors' },
  { id: 'error', label: 'Errors' },
]
const RANK = { debug: 0, info: 1, warn: 2, error: 3 }

export const lineKey = (l) => `${l.at} ${l.raw || l.msg}`

// linesOf filters the log. A pass is its reconcileID, or for operators that write none, the time
// and the object of a pass.
export function linesOf(lines, { level = 'all', reconcileID = '', pass = null, controller = '', text = '' } = {}) {
  const least = RANK[level] ?? 0
  const q = text.trim().toLowerCase()
  const id = reconcileID || pass?.reconcileID || ''
  return list(lines).filter((l) => (RANK[l.level] ?? 1) >= least
    && (!id || l.reconcileID === id)
    && (id || !pass || (l.at >= pass.start - 50 && (!(pass.durMs >= 0) || l.at <= pass.start + pass.durMs + 50) && (!l.object || !pass.object || l.object === pass.object)))
    && (!controller || !l.controller || l.controller === controller)
    && (!q || `${l.raw || ''} ${l.msg}`.toLowerCase().includes(q)))
}

// passesInLog are the passes that wrote something, newest first, for the pick list.
export function passesInLog(lines, max = 40) {
  const m = new Map()
  for (const l of list(lines)) {
    if (!l.reconcileID) continue
    const g = m.get(l.reconcileID) || { id: l.reconcileID, first: l.at, n: 0, controller: l.controller, object: l.object, errors: 0 }
    g.n++; g.first = Math.min(g.first, l.at); if (l.level === 'error') g.errors++
    m.set(l.reconcileID, g)
  }
  return [...m.values()].sort((a, b) => b.first - a.first).slice(0, max)
}
export const passOfLine = (passes, line) => list(passes).find((p) => line?.reconcileID && p.reconcileID === line.reconcileID) || null

// kvText is a line's own fields: the ones every line of a pass repeats are left out.
const COMMON = new Set(['controller', 'controllerKind', 'controllerGroup', 'namespace', 'name', 'reconcileID', 'error'])
// The error stands beside the message already.
export const kvText = (l) => list(l.kv).filter((f) => !COMMON.has(f.name) && !(l.err && f.value === l.err) && f.name !== l.kind && !/^\{"name(space)?":/.test(f.value)).map((f) => `${f.name}=${/\s/.test(f.value) ? `"${f.value}"` : f.value}`).join('  ')

// ---------------------------------------------------------------- the state of the page

// noticesOf says what stands between the reader and a full page, the worst first. `watch` is what
// the watcher says of its sources: { metrics, metricsWhy, log, logWhy, pod, podWhy }.
export function noticesOf({ state, passes, loading, error, watch } = {}) {
  const w = watch || {}
  const out = []
  const seen = !!list(passes).length
  if (error) out.push({ id: 'error', tone: 'danger', title: 'The passes could not be read', text: String(error) })
  if (/restart|pending|missing|gone|crash|notready|not ready/i.test(w.pod || '')) out.push({ id: 'pod', tone: 'warn', title: /missing|gone/i.test(w.pod) ? 'The operator has no pod' : /pending/i.test(w.pod) ? 'The operator\'s pod is not running yet' : 'The operator\'s pod is starting again', text: `${w.podWhy ? w.podWhy.replace(/\.?$/, '.') : 'Nothing reconciles until it is up.'} What was seen before stays below, and new passes appear by themselves.` })
  // Without a pod there is nothing to read either: said once.
  const podless = out.some((n) => n.id === 'pod')
  if (w.metrics === false && !w.starting && !podless) out.push({ id: 'metrics', tone: 'info', title: 'The operator\'s metrics cannot be read', text: `${w.metricsWhy ? `${w.metricsWhy.replace(/\.?$/, '.')} ` : ''}Quiet passes write nothing to the log, so they are missing here, and so are the rate and the queue. Passes that logged something are shown.` })
  if (w.log === false && !w.starting && !podless) out.push({ id: 'log', tone: 'info', title: 'The operator\'s log cannot be read', text: `${w.logWhy ? `${w.logWhy.replace(/\.?$/, '.')} ` : ''}What each pass did is not known, only that it ran.` })
  if (!seen && !error && !podless) {
    const halted = state?.status === 'stopped'
    out.push(loading || w.starting
      ? { id: 'loading', tone: 'empty', title: 'Reading the operator', text: 'Its metrics and its log are being read. This takes a few seconds.' }
      : { id: 'empty', tone: 'empty', title: 'No pass seen yet', text: halted ? 'The operator is stopped by the debugger, so no pass begins until it runs again.' : 'A pass is one run of the operator over one object. Most operators make one every few seconds. To have one now, use Make it reconcile, above.' })
  }
  return out
}

// ---------------------------------------------------------------- questions

export const questionsOf = (recipes) => list(recipes).map((r) => ({ id: r.id, q: text1(r.question, r.title, r.name, r.label), level: Array.isArray(r.level) ? r.level.join(' + ') : text1(r.level, r.mode), why: text1(r.why, r.off) })).filter((r) => r.id && r.q)
