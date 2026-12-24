import { MONTHS, parts } from './time.js'
import { clock, lasting, ticksOf } from './k8sTime.js'

// opsTime.js: what the Timeline of Operator Summary works out from GET /api/opsummary/timeline
// (app/opstypes.go: opsTimeline). Pure functions; times are milliseconds.
//
// A view is { from, to }: what the chart shows, inside the window that was loaded.

export const COL = 4 // px a column of marks takes
export const MIN_SPAN = 10e3

export const TONES = {
  good: { word: 'Healthy', fill: 'var(--success)' },
  warn: { word: 'Degraded', fill: 'var(--warning)' },
  bad: { word: 'Failed', fill: 'var(--danger)' },
  change: { word: 'Change', fill: 'var(--info)' },
  none: { word: 'Not recorded', fill: 'var(--muted)' },
}
const RANK = { bad: 4, change: 3, warn: 2, good: 1, none: 0 }
export const worse = (a, b) => ((RANK[b] ?? 0) > (RANK[a] ?? -1) ? b : a)

export const whenOf = (m) => m.then || m.at

export const wholeView = (tl) => ({ from: tl.start, to: Math.max(tl.window ? tl.end : tl.moments.at(-1)?.at || tl.end, tl.start + MIN_SPAN) })

// filterTime keeps the lanes and the moments that pass the page's chips.
export function filterTime(tl, matches) {
  const lanes = (tl.lanes || []).filter((l) => !l.obj || matches(l.obj))
  const here = new Set(lanes.map((l) => l.id))
  return { lanes, moments: (tl.moments || []).filter((m) => here.has(m.lane) && (!m.obj || matches(m.obj))) }
}

// byLane sorts the moments into their lanes once, so that a zoom asks nobody again.
export function byLane(moments) {
  const out = new Map()
  for (const m of moments) { const l = out.get(m.lane); if (l) l.push(m); else out.set(m.lane, [m]) }
  return out
}

const first = (list, t) => { let a = 0; let b = list.length; while (a < b) { const m = (a + b) >> 1; if (list[m].at < t) a = m + 1; else b = m } return a }

// columnsOf gathers a lane's moments into columns of COL pixels, however many there are: [{ i, n, tone }].
export function columnsOf(list, view, width) {
  const n = Math.max(1, Math.floor(width / COL))
  const w = (view.to - view.from) / n
  const cols = []
  for (let k = first(list, view.from); k < list.length && list[k].at <= view.to; k++) {
    const i = Math.min(n - 1, Math.floor((list[k].at - view.from) / w))
    const last = cols[cols.length - 1]
    if (last?.i === i) { last.n++; last.tone = worse(last.tone, list[k].tone) } else cols.push({ i, n: 1, tone: list[k].tone })
  }
  return cols
}

// spansOf is what repeated for a while (a back-off, one error again and again), as stretches in px.
export function spansOf(list, view, width) {
  const x = (t) => ((t - view.from) / (view.to - view.from)) * width
  const out = []
  for (const m of list) {
    if (!(m.end > m.at) || m.end < view.from || m.at > view.to || (m.tone !== 'bad' && m.tone !== 'warn')) continue
    const a = Math.max(0, x(m.at)); const z = Math.min(width, x(m.end))
    if (z - a < COL * 2) continue
    const last = out.find((s) => s.tone === m.tone && a <= s.z + 1 && z >= s.a)
    if (last) { last.a = Math.min(last.a, a); last.z = Math.max(last.z, z) } else out.push({ a, z, tone: m.tone })
  }
  return out
}

export function barsOf(bars, view, width) {
  const x = (t) => ((t - view.from) / (view.to - view.from)) * width
  return (bars || []).filter((b) => b.to > view.from && b.from < view.to).map((b) => {
    const a = Math.max(0, x(b.from))
    return { a, w: Math.max(2, Math.min(width, x(b.to)) - a), tone: b.tone, text: b.text }
  })
}

// isQuiet: nothing is marked on a lane in the view, and it stands no worse than well.
export function isQuiet(lane, list, view) {
  const k = first(list || [], view.from)
  if (list?.[k]?.at <= view.to) return false
  return !(lane.bars || []).some((b) => b.to > view.from && b.from < view.to && (b.tone === 'bad' || b.tone === 'warn' || b.tone === 'change'))
}

// nearest is the moment closest to t, of a lane's list, within `reach`; the worse of two as close.
export function nearest(list, t, reach) {
  let best = null
  for (let k = first(list || [], t - reach); k < (list?.length || 0) && list[k].at <= t + reach; k++) {
    const m = list[k]
    if (!best || (RANK[m.tone] ?? 0) > (RANK[best.tone] ?? 0) || (m.tone === best.tone && Math.abs(m.at - t) < Math.abs(best.at - t))) best = m
  }
  return best
}

export const barAt = (lane, t) => (lane?.bars || []).find((b) => t >= b.from && t <= b.to) || null

// step is the next moment after t (dir 1) or before it (-1); records of one second are one step.
export function step(list, t, dir) {
  const s = Math.floor(t / 1000) * 1000
  if (dir > 0) return list[first(list, s + 1000)]?.at ?? null
  const k = first(list, s) - 1
  return k >= 0 ? list[k].at : null
}

// zoom keeps `mid` where it is; null is the whole window.
export function zoom(view, whole, by, mid) {
  const all = whole.to - whole.from
  const long = Math.max(MIN_SPAN, (view.to - view.from) / by)
  if (long >= all) return null
  const at = mid === undefined || mid < view.from || mid > view.to ? (view.from + view.to) / 2 : mid
  return fit(at - ((at - view.from) / (view.to - view.from)) * long, long, whole)
}
export const pan = (view, whole, dir) => fit(view.from + dir * (view.to - view.from) * 0.5, view.to - view.from, whole)
export const fit = (from, long, whole) => {
  if (long >= whole.to - whole.from) return null
  const a = Math.min(Math.max(from, whole.from), whole.to - long)
  return { from: a, to: a + long }
}
// reveal moves a view so that it holds t.
export const reveal = (view, whole, t) => (!view || (t >= view.from && t <= view.to) ? view : fit(t - (view.to - view.from) / 2, view.to - view.from, whole))

// windowFor is the shortest window that holds a moment.
export const windowFor = (windows, t) => (windows.find((w) => t >= w.from) || windows.at(-1))?.id || 'all'

const pad = (n) => String(n).padStart(2, '0')
const dayOf = (ms) => { const p = parts(new Date(ms)); return `${p.d} ${MONTHS[p.mo]}` }

// timeLabel is a time beside others: its day only when it is not `day`'s, seconds when asked.
export const timeLabel = (ms, day, seconds = true) => `${day && dayOf(day) === dayOf(ms) ? '' : `${dayOf(ms)} `}${clock(ms, seconds)}`

export function ticks(view, width) {
  const long = view.to - view.from
  return ticksOf(view.from, view.to, Math.max(2, Math.floor(width / 100))).map((t) => {
    const p = parts(new Date(t))
    const midnight = p.h === 0 && p.mi === 0 && p.s === 0
    return { t, label: long > 36 * 3600e3 || midnight ? (midnight ? dayOf(t) : `${dayOf(t)} ${pad(p.h)}:00`) : clock(t, long < 5 * 60e3) }
  })
}

// headline says which stretch is on screen: "13:06 to 14:06, the last hour before the capture".
export function headline(view, tl, zoomed) {
  const day = tl.end
  const s = view.to - view.from < 10 * 60e3
  const a = `${timeLabel(view.from, day, s)} to ${timeLabel(view.to, day, s)}`
  if (zoomed || !tl.window) return `${a}, a stretch of ${lasting(view.to - view.from)}`
  return `${a}, ${{ '1h': 'the last hour before the capture', '24h': 'the last 24 hours before the capture', '7d': 'the last 7 days before the capture' }[tl.window] || 'since the cluster was created'}`
}

// keyOf is what a key does on the chart, null when it is not the chart's.
export function keyOf(e) {
  if (e.metaKey || e.ctrlKey || e.altKey) return null
  const by = { ArrowLeft: e.shiftKey ? 'earlier' : 'prev', ArrowRight: e.shiftKey ? 'later' : 'next', ArrowUp: 'laneUp', ArrowDown: 'laneDown', Home: 'first', End: 'last', '+': 'in', '=': 'in', '-': 'out', _: 'out', 0: 'whole' }
  return by[e.key] || null
}
