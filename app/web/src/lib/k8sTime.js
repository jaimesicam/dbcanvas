import { inZone, parts, timeZoneMode } from './time.js'
import { mergeBoard } from './k8sBoard.js'
import { HIGHLIGHT_MS, objKey } from './k8sStates.js'

// k8sTime.js: time on the Kubernetes States page, away from the drawing.
//
//   mergeEntries, stepsOf, advance     the journal kept in step, and the replay clock over it
//   momentState, relight               a board as it was, with what had just changed lit
//   columnsOf, gapsOf, ticksOf         the recorder strip
//   entryText, whoText, foldText       a change in words
//   filterEntries, entriesCSV          the change journal
//   lookedAt, lookedNow                when each cluster was last looked at
//
// A journal entry is app/k8sjournal.go's k8sEntry: { seq, t, op, uid, kind, ns, name, changes, … }.
// Times are milliseconds. Everything but the last pair is a pure function of its arguments.

// ---------------------------------------------------------------- entries

// momentOf is the moment an entry is about. A bookmark or a note on an earlier moment is written
// later than what it marks.
export const momentOf = (e) => ((e.op === 'bookmark' || e.op === 'note' || e.op === 'mark') && e.until ? e.until : e.t)

export const isChange = (e) => e.op === 'add' || e.op === 'mod' || e.op === 'del'

export const ENTRIES_MAX = 20000

// mergeEntries adds entries to the list, oldest first, each once. What was there when the
// recording began is not a change and is left out.
export function mergeEntries(list, more, { from = 0, max = ENTRIES_MAX } = {}) {
  const fresh = (more || []).filter((e) => e && e.op !== 'base' && !(e.op === 'event' && e.quiet && from > 0 && e.t === from))
  let out = list || []
  if (fresh.length) {
    const last = out.length ? out[out.length - 1].seq : -Infinity
    let ordered = true
    for (let i = 0, p = last; i < fresh.length; i++) { if (fresh[i].seq <= p) { ordered = false; break } p = fresh[i].seq }
    if (ordered) out = [...out, ...fresh]
    else {
      const by = new Map(out.map((e) => [e.seq, e]))
      for (const e of fresh) by.set(e.seq, e)
      out = [...by.values()].sort((a, b) => a.seq - b.seq)
    }
  }
  // The recording forgets its oldest part; so does the page.
  let cut = Math.max(0, out.length - max)
  while (cut < out.length && out[cut].t < from) cut++
  return cut ? out.slice(cut) : out
}

export const dropEntries = (list, seqs) => {
  const gone = new Set(seqs || [])
  return gone.size ? list.filter((e) => !gone.has(e.seq)) : list
}

// lowerBound is the index of the first entry at or after t.
export function lowerBound(entries, t, of = (e) => e.t) {
  let a = 0
  let b = entries.length
  while (a < b) { const m = (a + b) >> 1; if (of(entries[m]) < t) a = m + 1; else b = m }
  return a
}

// ---------------------------------------------------------------- replay

export const SPEEDS = [1, 2, 4, 8, 16, 32]
const TOGETHER = 250 // changes this close are one step: they arrived as one update

// stepsOf is the moments a replay stops at: each change that is not a quiet one, those that came
// together as one, at the last of them.
export function stepsOf(entries) {
  const out = []
  let began = 0
  for (const e of entries || []) {
    if (e.quiet || !isChange(e)) continue
    if (out.length && e.t - began <= TOGETHER) out[out.length - 1] = e.t
    else { out.push(e.t); began = e.t }
  }
  return out
}

// stepFrom is the step before or after a moment (null: now), or null when there is none.
export function stepFrom(steps, at, dir) {
  if (!steps.length) return null
  const t = at ?? Infinity
  const i = lowerBound(steps, t, (x) => x)
  if (dir < 0) return i > 0 ? steps[i - 1] : null
  const j = steps[i] === t ? i + 1 : i
  return j < steps.length ? steps[j] : null
}

export const LONGEST_WAIT = 2000 // a quiet stretch is never waited out for longer than this

// advance moves the replay clock by `dt` of real time at a speed. It answers where the clock is
// now, the last step passed on the way (null for none) and whether the end was reached.
export function advance(clock, dt, speed, steps, end) {
  const next = stepFrom(steps, clock, 1)
  let to = clock + dt * speed
  // Hours in which nothing happened are skipped, up to just before the next change.
  const rest = (next ?? end) - clock
  if (rest > LONGEST_WAIT * speed) to = Math.max(to, (next ?? end) - LONGEST_WAIT * speed)
  if (to >= end) return { clock: end, at: stepFrom(steps, end + 1, -1), done: true }
  const last = stepFrom(steps, to + 1, -1)
  return { clock: to, at: last !== null && last > clock ? last : null, done: false }
}

// ---------------------------------------------------------------- a moment

export const TOMB_MS = 2 * 60 * 1000 // how long a replayed board keeps an object that was deleted

// goneBefore is what was deleted shortly before a moment and did not come back.
export function goneBefore(entries, at, ms = TOMB_MS) {
  const out = new Map()
  for (let i = lowerBound(entries, at - ms); i < entries.length && entries[i].t <= at; i++) {
    const e = entries[i]
    if (e.op === 'del') out.set(e.uid, e)
    else if (e.op === 'add') out.delete(e.uid)
  }
  return [...out.values()]
}

// momentState is lib/k8sBoard.js's state for a board of the past. What changed just before the
// moment is lit and what was deleted stays as it last was, both read from the journal, so the
// board at a moment looks the same however it was reached.
//   card(uid, before)   the object and its relations on an earlier board, or null
//   dismissed           uids of deleted objects the reader put away
export function momentState(board, entries, at, { card, dismissed } = {}) {
  const lit = new Map()
  for (let i = lowerBound(entries, at - HIGHLIGHT_MS); i < entries.length && entries[i].t <= at; i++) {
    const e = entries[i]
    if (!isChange(e) || e.quiet) continue
    const l = lit.get(e.uid) || { changed: {}, firstSeen: 0, updatedAt: 0, toneChangedAt: 0 }
    l.updatedAt = e.t
    if (e.op === 'add') l.firstSeen = e.t
    if (e.op === 'mod' && e.wasTone && e.wasTone !== e.tone) { l.toneChangedAt = e.t; l.prevTone = e.wasTone }
    for (const c of e.changes || []) l.changed[c.key] = { at: e.t, from: c.from || null }
    lit.set(e.uid, l)
  }
  const here = new Set((board?.objects || []).map(objKey))
  const tombs = []
  const edges = [...(board?.edges || [])]
  for (const e of goneBefore(entries, at)) {
    if (here.has(e.uid) || dismissed?.has(e.uid)) continue
    const was = card?.(e.uid, e.t)
    tombs.push({ uid: e.uid, kind: e.kind, namespace: e.ns || '', name: e.name, summary: '', props: [], ...(was?.obj || {}), goneAt: e.t })
    here.add(e.uid)
    if (was) edges.push(...was.edges)
  }
  const kept = tombs.length ? edges.filter((e) => here.has(e.from) && here.has(e.to)) : board?.edges || []
  const state = mergeBoard(null, { ...(board || {}), objects: [...(board?.objects || []), ...tombs], edges: kept }, at)
  const objects = state.objects.map((o) => (o.goneAt
    ? { ...o, gone: o.goneAt, tone: 'gone', updatedAt: o.goneAt }
    : lit.has(o.key) ? { ...o, ...lit.get(o.key) } : o))
  const byKey = new Map(objects.map((o) => [o.key, o]))
  return { ...state, objects, byKey, board: { ...state.board, objects } }
}

// relight makes what changed since a time look as if it changed now: a tab that was in the
// background shows what it missed.
export function relight(state, since, now) {
  let any = false
  const objects = state.objects.map((o) => {
    if (o.gone || o.updatedAt <= since) return o
    any = true
    const changed = {}
    for (const [k, c] of Object.entries(o.changed || {})) changed[k] = c.at > since ? { ...c, at: now } : c
    return { ...o, changed, firstSeen: o.firstSeen > since ? now : o.firstSeen }
  })
  if (!any) return state
  return { ...state, objects, byKey: new Map(objects.map((o) => [o.key, o])), board: state.board && { ...state.board, objects } }
}

// stampGone gives a deleted object the time the journal says it went.
export function stampGone(state, entries) {
  const at = new Map((entries || []).filter((e) => e.op === 'del').map((e) => [e.uid, e.t]))
  if (![...at.keys()].some((k) => state.byKey.get(k)?.gone)) return state
  const objects = state.objects.map((o) => (o.gone && at.has(o.key) ? { ...o, gone: at.get(o.key) } : o))
  return { ...state, objects, byKey: new Map(objects.map((o) => [o.key, o])), board: state.board && { ...state.board, objects } }
}

// ---------------------------------------------------------------- two moments

const ALWAYS = 8.64e15 // the last moment there is: what a comparison lights does not fade

// compareState is one board of two (GET compare): the second as it is, with what is different lit,
// what it was before, and what only the first had as deleted objects.
export function compareState(r, boardA, boardB) {
  const list = r?.objects || []
  const ref = (o) => `${o.kind}/${o.namespace || ''}/${o.name}`
  const merged = new Map(list.map((o) => [ref(o), o.uid]))
  // The first board's relations, for the objects only it had, by the uids of the merged one.
  const uidOf = new Map((boardA?.objects || []).map((o) => [o.uid, merged.get(ref(o))]))
  const gone = new Set(list.filter((o) => o.state === 'gone').map((o) => o.uid))
  const old = (boardA?.edges || []).map((e) => ({ ...e, from: uidOf.get(e.from), to: uidOf.get(e.to) })).filter((e) => e.from && e.to && (gone.has(e.from) || gone.has(e.to)))
  const state = mergeBoard(null, { ...(boardB || {}), objects: list, edges: [...(boardB?.edges || []), ...old] })
  const at = r?.b?.at || 1
  // Between two moments of one recording it is known when each went.
  const went = new Map((r?.sameSource && r.between ? r.between : []).filter((e) => e.op === 'del').map((e) => [e.uid, e.t]))
  const objects = state.objects.map((o) => {
    if (o.state === 'gone') return { ...o, gone: went.get(o.uid) || at, tone: 'gone' }
    if (o.state === 'added') return { ...o, firstSeen: ALWAYS }
    if (o.state !== 'changed') return o
    return { ...o, prevTone: o.wasTone, changed: Object.fromEntries((o.changes || []).map((c) => [c.key, { at: ALWAYS, from: c.from || null }])) }
  })
  return { ...state, objects, byKey: new Map(objects.map((o) => [o.key, o])), board: { ...state.board, objects } }
}

// ---------------------------------------------------------------- the strip

// markTone is a change's colour on the strip. '' is one that says nothing about health.
export function markTone(e) {
  if (e.op === 'event') return e.event?.type === 'Warning' ? 'warn' : ''
  if (e.op === 'del') return 'gone'
  if (e.tone === 'bad' || e.tone === 'warn') return e.tone
  if (e.op === 'add') return 'new'
  return e.tone === 'ok' && (e.wasTone === 'bad' || e.wasTone === 'warn') ? 'ok' : ''
}
const MARK_RANK = ['', 'gone', 'new', 'ok', 'warn', 'bad']
export const worseMark = (a, b) => (MARK_RANK.indexOf(b) > MARK_RANK.indexOf(a) ? b : a)

// columnsOf gathers the entries of a window into `n` columns, however many there are:
// [{ i, n, tall, low, quiet }]. tall is the tone of what appeared or went, low of what changed;
// null when the column has none of it.
export function columnsOf(entries, from, to, n) {
  const cols = new Map()
  if (!(to > from) || n < 1) return []
  const w = (to - from) / n
  for (let k = lowerBound(entries, from); k < entries.length && entries[k].t <= to; k++) {
    const e = entries[k]
    if (!isChange(e) && e.op !== 'event') continue
    const i = Math.min(n - 1, Math.floor((e.t - from) / w))
    let c = cols.get(i)
    if (!c) { c = { i, n: 0, tall: null, low: null, quiet: 0 }; cols.set(i, c) }
    if (e.quiet) { c.quiet++; continue }
    c.n++
    const tone = markTone(e)
    if (e.op === 'add' || e.op === 'del') c.tall = c.tall === null ? tone : worseMark(c.tall, tone)
    else c.low = c.low === null ? tone : worseMark(c.low, tone)
  }
  return [...cols.values()].sort((a, b) => a.i - b.i)
}

// summaryColumns is the same from the server's own count (GET summary), for the part of a
// recording that is longer than the page's list.
export function summaryColumns(summary, from, to, n, before) {
  const out = new Map()
  const w = (to - from) / n
  for (const b of summary?.buckets || []) {
    const t = b.t + (summary.bucketMs || 0) / 2
    if (t < from || t >= Math.min(to, before) || !(b.add || b.mod || b.del || b.events)) continue
    const i = Math.min(n - 1, Math.floor((t - from) / w))
    const c = out.get(i) || { i, n: 0, tall: null, low: null, quiet: 0 }
    c.n += (b.add || 0) + (b.mod || 0) + (b.del || 0) + (b.events || 0)
    if (b.add || b.del) c.tall = worseMark(c.tall ?? '', b.worst || (b.add ? 'new' : 'gone'))
    if (b.mod || b.events) c.low = worseMark(c.low ?? '', b.worst || '')
    out.set(i, c)
  }
  return [...out.values()]
}

// gapsOf is when the cluster was not watched, overlapping ones joined. `lost` is when watching
// stopped, if it is stopped now.
export function gapsOf(entries, { lost = 0, now = 0, more = [] } = {}) {
  const all = [...more.map((g) => [g.from, g.to])]
  for (const e of entries || []) if (e.op === 'gap' && e.until > e.t) all.push([e.t, e.until])
  if (lost && now > lost) all.push([lost, now])
  all.sort((a, b) => a[0] - b[0])
  const out = []
  for (const [a, b] of all) {
    const p = out[out.length - 1]
    if (p && a <= p.to) p.to = Math.max(p.to, b)
    else out.push({ from: a, to: b })
  }
  return out
}

const TICKS = [1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 10800, 21600, 43200, 86400].map((s) => s * 1000)

// ticksOf is the times written under the strip, on round minutes or hours of the shown zone.
export function ticksOf(from, to, most = 8) {
  if (!(to > from)) return []
  const step = TICKS.find((s) => (to - from) / s <= most) || 86400e3 * Math.ceil((to - from) / 86400e3 / most)
  const off = timeZoneMode() === 'utc' ? 0 : -new Date(from).getTimezoneOffset() * 60e3
  const out = []
  for (let t = Math.ceil((from + off) / step) * step - off; t <= to; t += step) out.push(t)
  return out
}

// ---------------------------------------------------------------- words

const pad = (n) => String(n).padStart(2, '0')

// clock is a time of day in the zone the account chose, without saying which: for places where
// zoneText stands beside it.
export function clock(ms, seconds = true) {
  if (!ms) return ''
  const p = parts(new Date(ms))
  return `${pad(p.h)}:${pad(p.mi)}${seconds ? `:${pad(p.s)}` : ''}`
}
export const zoneText = () => (timeZoneMode() === 'utc' ? 'UTC' : 'your local time')

export const count = (n, one, many = `${one}s`) => `${n.toLocaleString('en-US')} ${n === 1 ? one : many}`

// lasting is a length of time with its second unit: "9 s", "18 min 5 s", "1 h 12 min", "2 d 3 h".
export function lasting(ms) {
  const s = Math.max(0, Math.round(ms / 1000))
  const two = (a, u, b, v) => (b ? `${a} ${u} ${b} ${v}` : `${a} ${u}`)
  if (s < 60) return `${s} s`
  if (s < 3600) return two(Math.floor(s / 60), 'min', s % 60, 's')
  if (s < 86400) return two(Math.floor(s / 3600), 'h', Math.floor((s % 3600) / 60), 'min')
  return two(Math.floor(s / 86400), 'd', Math.floor((s % 86400) / 3600), 'h')
}

export function sizeText(n) {
  if (!(n > 0)) return '0 MB'
  if (n < 1024 * 1024) return `${Math.max(1, Math.round(n / 1024))} KB`
  const mb = n / 1024 / 1024
  return `${mb < 10 ? mb.toFixed(1) : Math.round(mb)} MB`
}

const clip = (s, n = 80) => (s.length > n ? `${s.slice(0, n - 1)}…` : s)

// changeText is one value that changed: "Ready 3/3 → 2/3".
export function changeText(c, zone = inZone) {
  const from = clip(zone(String(c.from ?? '')))
  const to = clip(zone(String(c.to ?? '')))
  if (!from && !to) return c.key
  if (!from) return `${c.key}: ${to}`
  if (!to) return `${c.key}: ${from} → none`
  return `${c.key} ${from} → ${to}`
}

const TONE_WORD = { bad: 'broken', warn: 'changing', ok: 'healthy', done: 'finished' }

// entryText is an entry in one line, without the object it is about.
export function entryText(e, cap = 3, zone = inZone) {
  switch (e.op) {
    case 'add': return e.tone === 'bad' || e.tone === 'warn' ? `created, ${TONE_WORD[e.tone]}` : 'created'
    case 'del': return e.wasTone ? `deleted, was ${TONE_WORD[e.wasTone] || e.wasTone}` : 'deleted'
    case 'event': return `${e.event?.reason || 'event'}: ${e.event?.message || ''}${e.event?.count > 1 ? ` (${e.event.count} times)` : ''}`
    case 'gap': return `not watched for ${lasting(e.until - e.t)}`
    case 'mod': {
      const list = (e.changes || []).map((c) => changeText(c, zone))
      const more = list.length - cap
      return list.length ? list.slice(0, cap).join('; ') + (more > 0 ? `; and ${more} more` : '') : 'changed'
    }
    default: return e.text || e.op
  }
}

const WHO = {
  'kube-controller-manager': 'Kubernetes controllers', 'kube-scheduler': 'scheduler', 'default-scheduler': 'scheduler', kubelet: 'kubelet',
  k3s: 'Kubernetes', 'k3s-supervisor': 'Kubernetes', 'kube-apiserver': 'API server', 'statefulset-controller': 'StatefulSet controller',
  'deployment-controller': 'Deployment controller', 'replicaset-controller': 'ReplicaSet controller', 'job-controller': 'Job controller',
  'cronjob-controller': 'CronJob controller', 'daemonset-controller': 'DaemonSet controller', 'node-controller': 'node controller', disruption: 'disruption controller',
}

// whoText is who made a change, in words where the name is Kubernetes' own.
export function whoText(e) {
  if (e.op === 'bookmark' || e.op === 'note') return e.by || ''
  if (e.byText) return e.byText
  const by = e.by || e.event?.source || ''
  if (!by) return ''
  if (WHO[by]) return WHO[by]
  return by.startsWith('kubectl-') ? `kubectl ${by.slice(8)}` : by
}

// foldText says what the quiet entries of a list were: "34 scheduling retries and 3 status updates".
export function foldText(entries) {
  let sched = 0
  let events = 0
  let other = 0
  for (const e of entries || []) {
    if (!e.quiet) continue
    if (e.op !== 'event') other++
    else if (e.event?.reason === 'FailedScheduling') sched++
    else events++
  }
  const parts = []
  if (sched) parts.push(count(sched, 'scheduling retry', 'scheduling retries'))
  if (events) parts.push(count(events, 'repeated event'))
  if (other) parts.push(count(other, 'status update'))
  return { n: sched + events + other, text: parts.length > 1 ? `${parts.slice(0, -1).join(', ')} and ${parts.at(-1)}` : parts[0] || '' }
}

// watchText is the state of watching, in words, for the page's header.
export function watchText({ status, updatedAt, recording } = {}, now = Date.now()) {
  const s = status?.state
  if (!s) return ''
  const ago = updatedAt ? `updated ${lasting(Math.floor(Math.max(0, now - updatedAt) / 1000) * 1000)} ago` : ''
  const parts = []
  if (s === 'watching') parts.push('watching', ago)
  else if (s === 'sampling') parts.push('read every 5 s', ago)
  else parts.push(status.retryAt > now ? `reconnecting in ${lasting(status.retryAt - now)}` : 'reconnecting', updatedAt ? `last ${ago}` : '')
  if (recording?.keep) parts.push(`recording until ${clock(recording.keepUntil, false)}`)
  else if (recording?.limitMs && s !== 'reconnecting') parts.push(`recording ${lasting(recording.limitMs)}`)
  return parts.filter(Boolean).join(' · ')
}

// ---------------------------------------------------------------- the journal

export const WORKLOAD_KINDS = new Set(['StatefulSet', 'Deployment', 'DaemonSet', 'ReplicaSet', 'Job', 'CronJob'])

export const PRESETS = [
  ['all', 'All', () => true],
  ['pods', 'Pods', (e) => e.kind === 'Pod'],
  ['workloads', 'Workloads', (e) => WORKLOAD_KINDS.has(e.kind)],
  ['deleted', 'Deleted', (e) => e.op === 'del'],
  ['asked', 'Settings', (e) => !!e.spec],
  ['events', 'Events', (e) => e.op === 'event'],
  ['marks', 'Bookmarks and notes', (e) => e.op === 'bookmark' || e.op === 'note' || e.op === 'mark'],
]

export const NO_FILTER = { preset: 'all', kind: '', tone: '', uid: '', text: '', quiet: false }

const searchText = (e) => [e.kind, e.ns, e.name, entryText(e, 99), whoText(e), e.by].filter(Boolean).join('\n').toLowerCase()

// filterEntries is the rows of the journal: { rows, folded, total }. folded holds the quiet ones
// that pass every other filter; with f.quiet they are among the rows. A gap always stays, since
// what is around it cannot be read without it.
export function filterEntries(entries, f = NO_FILTER) {
  const preset = (PRESETS.find((p) => p[0] === f.preset) || PRESETS[0])[2]
  const words = String(f.text || '').toLowerCase().split(/\s+/).filter(Boolean)
  const rows = []
  const folded = []
  let total = 0
  for (const e of entries || []) {
    if (e.op === 'base') continue
    if (e.op === 'gap') { rows.push(e); continue }
    total++
    if (!preset(e)) continue
    if (f.kind && e.kind !== f.kind) continue
    if (f.uid && e.uid !== f.uid) continue
    if (f.tone && (f.tone === 'gone' ? e.op !== 'del' : (e.op === 'event' ? markTone(e) : e.op === 'del' ? '' : e.tone) !== f.tone)) continue
    if (words.length) { const s = searchText(e); if (!words.every((w) => s.includes(w))) continue }
    if (e.quiet && !f.quiet) folded.push(e)
    else rows.push(e)
  }
  // A bookmark stands at the moment it names, not at the one it was written.
  if (rows.some((e) => momentOf(e) !== e.t)) rows.sort((a, b) => momentOf(a) - momentOf(b) || a.seq - b.seq)
  return { rows, folded, total }
}

export const kindsIn = (entries) => [...new Set((entries || []).map((e) => e.kind).filter(Boolean))].sort()

const cell = (v) => {
  let s = v === null || v === undefined ? '' : String(v)
  if (/^[=+\-@\t\r]/.test(s)) s = `'${s}` // a spreadsheet would run it
  return /[",\n\r]/.test(s) ? `"${s.replaceAll('"', '""')}"` : s
}

export function entriesCSV(rows) {
  const line = (e) => [new Date(momentOf(e)).toISOString(), e.op === 'event' ? 'event' : e.op, e.kind, e.ns, e.name, entryText(e, 99, (t) => t), e.wasTone, e.tone, e.by || e.event?.source]
  return [['time', 'what', 'kind', 'namespace', 'name', 'change', 'was', 'is', 'changed by'], ...rows.map(line)]
    .map((l) => l.map(cell).join(',')).join('\r\n') + '\r\n'
}

// ---------------------------------------------------------------- last looked at

const LOOKED = 'dbcanvas.k8s.looked'
const LOOKED_MAX = 50
const here = new Map() // for a browser that keeps nothing

function readLooked() {
  try {
    const v = JSON.parse(localStorage.getItem(LOOKED) || '{}')
    return v && typeof v === 'object' && !Array.isArray(v) ? v : {}
  } catch { return {} }
}
export function lookedAt(src) {
  const n = Number(here.get(src) || readLooked()[src])
  return Number.isFinite(n) && n > 0 ? n : 0
}
export function lookedNow(src, now = Date.now()) {
  if (!src) return
  here.set(src, now)
  try {
    const all = Object.entries({ ...readLooked(), [src]: now }).sort((a, b) => b[1] - a[1]).slice(0, LOOKED_MAX)
    localStorage.setItem(LOOKED, JSON.stringify(Object.fromEntries(all)))
  } catch { /* storage off or full */ }
}
