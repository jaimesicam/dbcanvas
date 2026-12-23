import { timeZoneMode, parts, toDate, fmtTime, fmtShort } from './time.js'

// k8sLogs.js: the pure half of Kubernetes States' logs and events: what a row prints, how rows
// merge into one order, how they are searched, which of fifty thousand are drawn, and how
// events fold. The rows come from app/k8slogs.go.

// ---------------------------------------------------------------- one row

export const LEVELS = [
  { id: 'all', label: 'All' },
  { id: 'warn', label: 'Warnings' },
  { id: 'error', label: 'Errors' },
]
// The word goes beside the colour, so the colour is never the only signal.
export const LEVEL_WORD = { error: 'Error', warn: 'Warning' }
export const LEVEL_TEXT = { error: 'text-danger', warn: 'text-warning', debug: 'text-muted' }

export const passesLevel = (level, want) => !want || want === 'all' || level === 'error' || (want === 'warn' && level === 'warn')

const quoted = (v) => (v === '' || (/\s/.test(v) && !/^[[{]/.test(v)) ? `"${v}"` : v)
const joined = new WeakMap()
// textOf is what a row prints: a structured line as its message and then its fields, unless the
// reader wants it as it was written.
export function textOf(row, json = true) {
  if (!row) return ''
  if (!json || !row.json) return row.text || ''
  let t = joined.get(row)
  if (t === undefined) {
    const { message, fields } = row.json
    t = [message, ...(fields || []).map((f) => `${f.k}=${quoted(String(f.v ?? ''))}`)].filter(Boolean).join('  ') || row.text || ''
    joined.set(row, t)
  }
  return t
}

// clockOf is a row's time to the millisecond. The zone is said once, above the rows.
export function clockOf(t) {
  const d = toDate(t)
  if (!d) return ''
  const p = parts(d, timeZoneMode())
  const two = (n) => String(n).padStart(2, '0')
  return `${two(p.h)}:${two(p.mi)}:${two(p.s)}.${String(d.getMilliseconds()).padStart(3, '0')}`
}

// spanText is a window of time: "13:02 to 13:19", with the day when it is not one day.
export function spanText(from, to) {
  if (!from || !to) return ''
  if (new Date(from).toDateString() !== new Date(to).toDateString()) return `${fmtShort(from)} to ${fmtShort(to)}`
  const seconds = to - from < 600000
  const a = fmtTime(from, { seconds })
  const b = fmtTime(to, { seconds })
  return a === b ? a : `${a.replace(/ UTC$/, '')} to ${b}`
}

export const plural = (n, one, many = `${one}s`) => `${Number(n || 0).toLocaleString('en-US')} ${n === 1 ? one : many}`

// ---------------------------------------------------------------- order

export const MAX_ROWS = 50000

// firstAt is the index of the first row at or after a moment (after it, with past).
const firstAt = (rows, t, past = false) => {
  let lo = 0
  let hi = rows.length
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (past ? rows[mid].t <= t : rows[mid].t < t) lo = mid + 1
    else hi = mid
  }
  return lo
}

// mergeRows adds rows to a list in time order. Rows of one instant keep the order they came in,
// and one that is there already (the seam of two pages) is not added twice. Only the stretch the
// new rows fall in is looked at, so a few lines a second cost little beside fifty thousand.
export function mergeRows(have, more) {
  if (!more?.length) return have
  const sorted = [...more].sort((a, b) => a.t - b.t)
  const from = firstAt(have, sorted[0].t)
  const to = firstAt(have, sorted[sorted.length - 1].t, true)
  const ids = new Set()
  for (let i = from; i < to; i++) ids.add(have[i].id)
  const add = []
  for (const r of sorted) if (!ids.has(r.id)) { ids.add(r.id); add.push(r) }
  if (!add.length) return have
  const mid = []
  let i = from
  for (const r of add) {
    while (i < to && have[i].t <= r.t) mid.push(have[i++])
    mid.push(r)
  }
  return have.slice(0, from).concat(mid, have.slice(i))
}

// capRows keeps a list within what one page holds, letting go at the end the reader is not at.
export function capRows(rows, keep = 'new', cap = MAX_ROWS) {
  if (rows.length <= cap) return rows
  return keep === 'new' ? rows.slice(rows.length - cap) : rows.slice(0, cap)
}

// ---------------------------------------------------------------- search

const escaped = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

// finder reads a search: plain words in any case, or /a regular expression/, as the server does.
// Null for an empty one; { bad: true } for an expression that does not parse.
export function finder(query) {
  const q = String(query || '').trim()
  if (!q) return null
  const re = q.length > 2 && q.startsWith('/') && q.endsWith('/') ? q.slice(1, -1) : null
  try {
    return { re: new RegExp(re ?? escaped(q), 'gi'), bad: false }
  } catch { return { re: null, bad: true } }
}

// cutMatches splits a text into pieces, the ones a search finds marked.
export function cutMatches(text, find) {
  const s = String(text ?? '')
  if (!find?.re) return [{ text: s, hit: false }]
  const out = []
  let at = 0
  for (const m of s.matchAll(find.re)) {
    if (!m[0]) continue
    if (m.index > at) out.push({ text: s.slice(at, m.index), hit: false })
    out.push({ text: m[0], hit: true })
    at = m.index + m[0].length
  }
  if (at < s.length || !out.length) out.push({ text: s.slice(at), hit: false })
  return out
}

// matchRows is the index of every row a search finds, in what it prints or in the line itself.
export function matchRows(rows, find, json = true) {
  const out = []
  if (!find?.re) return out
  const has = (s) => { find.re.lastIndex = 0; return find.re.test(s) }
  for (let i = 0; i < rows.length; i++) if (has(textOf(rows[i], json)) || (json && rows[i].json && has(rows[i].text || ''))) out.push(i)
  return out
}

// stepMatch is the match after (dir 1) or before (dir -1) a row; -1 when there is none that way.
export function stepMatch(matches, from, dir) {
  if (dir > 0) return matches.find((i) => i > from) ?? -1
  for (let k = matches.length - 1; k >= 0; k--) if (matches[k] < from) return matches[k]
  return -1
}

// ---------------------------------------------------------------- which rows to draw

export const LINE_H = 18
export const ROW_PAD = 5

// estimate is a row's height before it is drawn: its text over the columns there are for it.
export function estimate(text, cols, wrap) {
  if (!wrap || !(cols > 0)) return LINE_H + ROW_PAD
  const s = String(text || '')
  if (!s.includes('\n')) return Math.max(1, Math.ceil(s.length / cols)) * LINE_H + ROW_PAD
  return s.split('\n').reduce((n, l) => n + Math.max(1, Math.ceil(l.length / cols)), 0) * LINE_H + ROW_PAD
}

// tops is where each row starts, and at the end how tall they are together.
export function tops(heights) {
  const out = new Float64Array(heights.length + 1)
  for (let i = 0; i < heights.length; i++) out[i + 1] = out[i] + heights[i]
  return out
}

// rowAt is the row at a height: the last that starts at or above it.
export function rowAt(top, y) {
  let lo = 0
  let hi = Math.max(0, top.length - 2)
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1
    if (top[mid] <= y) lo = mid
    else hi = mid - 1
  }
  return lo
}

export function visibleRange(top, y, height, over = 10) {
  const n = top.length - 1
  if (n <= 0) return [0, 0]
  return [Math.max(0, rowAt(top, y) - over), Math.min(n, rowAt(top, y + height) + 1 + over)]
}

// nearestRow is the first row at or after a moment, or the last there is; -1 for none.
export const nearestRow = (rows, t) => Math.min(firstAt(rows, t), rows.length - 1)

// ---------------------------------------------------------------- sources

export const EVENTS = 'events'
export const CHANGES = 'changes'
const PREVIOUS = ':previous'
export const isPrevious = (key) => String(key).endsWith(PREVIOUS)
export const previousOf = (key) => (isPrevious(key) ? key : key + PREVIOUS)
export const currentOf = (key) => (isPrevious(key) ? key.slice(0, -PREVIOUS.length) : key)

// splitSource takes a key apart at its first two slashes: a capture's third part is a file, which
// has slashes of its own.
export function splitSource(key) {
  const s = currentOf(String(key))
  const a = s.indexOf('/')
  const b = s.indexOf('/', a + 1)
  if (a < 0 || b < 0) return { ns: '', pod: s, container: '', previous: isPrevious(key) }
  return { ns: s.slice(0, a), pod: s.slice(a + 1, b), container: s.slice(b + 1), previous: isPrevious(key) }
}

// Who wrote a line is one of the theme's five identity hues, one per pod; past five a pod is
// neutral, and its name, which is always printed, carries it.
const HUES = ['var(--node-1)', 'var(--node-3)', 'var(--node-5)', 'var(--node-2)', 'var(--node-4)']
export function sourceColours(keys) {
  const pods = new Map()
  const out = { [EVENTS]: 'var(--warning)', [CHANGES]: 'var(--fg)' }
  for (const k of keys) {
    const { ns, pod } = splitSource(k)
    const p = `${ns}/${pod}`
    if (!pods.has(p)) pods.set(p, pods.size)
    out[k] = HUES[pods.get(p)] || 'var(--muted)'
  }
  return out
}

// sourceNames is what each source is called here: the server's label, the namespace in front only
// when there are two of them.
export function sourceNames(keys, known = new Map()) {
  const spaces = new Set(keys.map((k) => splitSource(k).ns))
  const out = { [EVENTS]: 'Events', [CHANGES]: 'Board changes' }
  for (const k of keys) {
    const s = splitSource(k)
    const label = known.get(currentOf(k))?.label || (s.container ? `${s.pod} / ${s.container}` : s.pod)
    out[k] = `${spaces.size > 1 && s.ns ? `${s.ns} / ` : ''}${label}${s.previous ? ' (previous run)' : ''}`
  }
  return out
}

export const knownSources = (info) => new Map((info?.groups || []).flatMap((g) => g.sources || []).map((s) => [s.src, s]))

// mains is what one click on a group adds: the container worth reading of each pod.
export const mains = (group) => {
  const list = (group?.sources || []).filter((s) => s.main)
  return (list.length ? list : group?.sources || []).map((s) => s.src)
}

// offers is the groups worth a button of their own: related ones and the operator, while one of
// their pods is not in the stream yet.
export const offers = (info, keys, max = 3) => (info?.groups || [])
  .filter((g) => (g.related || g.operator) && mains(g).some((s) => !keys.includes(s))).slice(0, max)

// ---------------------------------------------------------------- by hand

const LABELS = ['app.kubernetes.io/instance', 'app.kubernetes.io/component', 'app.kubernetes.io/name', 'cnpg.io/cluster', 'postgres-operator.crunchydata.com/cluster', 'app', 'k8s-app', 'name']

// sharedLabels is the fewest labels that pick these pods and no others of the namespace.
export function sharedLabels(pods, all) {
  if (!pods.length) return null
  const keys = LABELS.filter((k) => pods[0].labels?.[k] && pods.every((p) => p.labels?.[k] === pods[0].labels[k]))
  const only = (ks) => all.filter((p) => ks.every((k) => p.labels?.[k] === pods[0].labels[k])).length === pods.length
  for (const k of keys) if (only([k])) return `${k}=${pods[0].labels[k]}`
  for (let i = 0; i < keys.length; i++) for (let j = i + 1; j < keys.length; j++) if (only([keys[i], keys[j]])) return [keys[i], keys[j]].map((k) => `${k}=${pods[0].labels[k]}`).join(',')
  return null
}

const arg = (s) => (/^[\w@%+=:,./-]+$/.test(s) ? s : `'${String(s).replace(/'/g, "'\\''")}'`)

// kubectlLines is how to read the same by hand: one line per container name when labels can pick
// the pods, else one per pod.
export function kubectlLines({ sources = [], objects = [], from, events = false, previous = true } = {}) {
  const since = from ? ` --since-time=${new Date(from).toISOString().replace(/\.\d+Z$/, 'Z')}` : ''
  const sets = new Map()
  for (const k of sources) {
    const s = splitSource(k)
    if (s.previous && !previous) continue
    const id = `${s.ns}\n${s.container}\n${s.previous}`
    if (!sets.has(id)) sets.set(id, { ...s, pods: [] })
    sets.get(id).pods.push(s.pod)
  }
  const out = []
  for (const s of sets.values()) {
    const tail = `${s.container ? ` -c ${arg(s.container)}` : ''}${s.previous ? ' --previous' : ''} --timestamps${since}`
    const here = objects.filter((o) => o.kind === 'Pod' && !o.gone && o.namespace === s.ns)
    const picked = here.filter((o) => s.pods.includes(o.name))
    const labels = s.pods.length > 1 && picked.length === s.pods.length ? sharedLabels(picked, here) : null
    if (labels) out.push(`kubectl -n ${arg(s.ns)} logs -l ${arg(labels)}${tail} --prefix --tail=-1${s.pods.length > 5 ? ` --max-log-requests=${s.pods.length}` : ''}`)
    else for (const p of s.pods) out.push(`kubectl -n ${arg(s.ns)} logs ${arg(p)}${tail}`)
  }
  if (events) for (const ns of new Set(sources.map((k) => splitSource(k).ns).filter(Boolean))) out.push(`kubectl -n ${arg(ns)} get events --sort-by=.lastTimestamp`)
  return out
}

// ---------------------------------------------------------------- events

const pluralKind = (kind) => (kind === 'Pod' || kind === 'Node' ? `${kind.toLowerCase()}s` : /(s|x|ch)$/.test(kind) ? `${kind}es` : /[^aeiou]y$/.test(kind) ? `${kind.slice(0, -1)}ies` : `${kind}s`)

// alike is an event's message without what differs between two objects of a workload.
const alike = (g) => String(g.message || '').split(g.name).join('*').replace(/\b[0-9a-f]{8,}\b/gi, '*').replace(/\d+/g, '#')

// foldEvents sorts the groups into warnings, warnings of a cluster coming up, and normal ones,
// and makes one row of what happened to several objects alike ("4 pods").
export function foldEvents(groups) {
  const out = { warnings: [], starting: [], normal: [] }
  const seen = new Map()
  for (const g of groups || []) {
    const list = g.startup ? out.starting : g.type === 'Warning' ? out.warnings : out.normal
    const id = [g.startup ? 's' : g.type, g.reason, g.kind, g.ns, alike(g)].join('\n')
    const was = seen.get(id)
    if (!was) {
      const row = { ...g, members: [g] }
      seen.set(id, row)
      list.push(row)
      continue
    }
    was.members.push(g)
    was.count += g.count || 0
    was.first = Math.min(was.first, g.first)
    was.last = Math.max(was.last, g.last)
    was.spread = was.spread || g.spread
    was.buckets = (was.buckets || []).map((n, i) => n + (g.buckets?.[i] || 0))
  }
  return out
}

export const whoOf = (row) => (row.members.length > 1 ? `${row.members.length} ${pluralKind(row.kind || 'object')}` : row.name || row.kind)
export const countOf = (rows) => rows.reduce((n, r) => n + (r.count || 0), 0)

// tidyRows is the rows as they are shown. While a container waits to start again, its log and that
// of its run before are the same one: each line is told once. A stretch that was not watched says
// its end in the reader's own time (`clock`).
export function tidyRows(rows, clock) {
  const prev = new Set()
  for (const r of rows) if (r.src?.endsWith(':previous')) prev.add(r.src)
  const twins = new Set()
  if (prev.size) for (const r of rows) if (prev.has(`${r.src}:previous`)) twins.add(`${r.src}\n${r.t}\n${r.text}`)
  const out = rows.filter((r) => !prev.has(r.src) || !twins.has(`${r.src.slice(0, -9)}\n${r.t}\n${r.text}`))
  return out.map((r) => (r.op === 'gap' && r.until ? { ...r, text: `Not watched until ${clock(r.until)}. What changed in between is not known.` } : r))
}
