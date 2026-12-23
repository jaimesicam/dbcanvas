// opdMarkers.js: the marker of the Operator debugger. A marker is a place in the operator's code with
// a behaviour: stop halts the operator, once halts it one time and goes, trace reads and lets it run.
// The shape is opdMarker (app/opdtypes.go). Pure, but for the few lines at the end that keep the
// markers of an operator version in the browser.

export const KINDS = [
  { id: 'stop', label: 'Stop', what: 'The operator halts here and manages nothing until you continue.' },
  { id: 'trace', label: 'Trace', what: 'Reads the values below and lets it run: a pause of a few milliseconds.' },
  { id: 'once', label: 'Stop once', what: 'Halts the first time, then removes itself.' },
]

// Groups placed as a set, by a switch: they are listed as one row, and a click in the source never removes one.
export const GROUPS = {
  api: 'Writes to the Kubernetes API', reads: 'Reads from the Kubernetes API', db: 'Database calls', exec: 'Commands run in pods', step: 'Steps of the reconcile map',
}
export const inGroup = (m) => !!GROUPS[m.group]

// ---------------------------------------------------------------- where it is

export const srcId = (file, line) => `src:${file}:${line}`
export const fnId = (func, onReturn = false) => `fn:${func}${onReturn ? '@return' : ''}`
export const watchId = (expr) => `watch:${expr}`

export const fileOf = (m) => m.atFile || m.file || ''
export const lineOf = (m) => m.atLine || m.line || 0
export const baseName = (path) => String(path || '').split('/').pop()

// shortFunc is the last part of a function's name: (*Reconcile…).smartUpdate gives smartUpdate, and a
// closure keeps the function it is written in: smartUpdate.func1.
export function shortFunc(name) {
  let s = String(name || '')
  for (let guard = 0; guard < 8 && s.includes('['); guard++) {
    const next = s.replace(/\[[^[\]]*\]/g, '')
    if (next === s) break
    s = next
  }
  s = s.slice(s.lastIndexOf('/') + 1)
  const parts = s.split('.')
  let from = parts.length - 1
  while (from > 1 && /^(func\d+|\d+|gowrap\d+|deferwrap\d+)$/.test(parts[from])) from--
  return parts.slice(Math.max(from, 0)).join('.')
}

// placeOf is the marker's place, short: "upgrade.go:209", "smartUpdate".
export function placeOf(m) {
  if (m.watch) return m.watch
  if (m.func) return shortFunc(m.func)
  const f = m.file || m.atFile
  return f ? `${baseName(f)}:${m.line || m.atLine}` : m.label || m.id
}

export const markersAt = (markers, file) => {
  const by = new Map()
  for (const m of markers || []) {
    if (!file || fileOf(m) !== file || !lineOf(m)) continue
    const n = lineOf(m)
    const had = by.get(n)
    // One sign a line: a stop over a trace, one placed by hand over one of a set.
    if (!had || rank(m) > rank(had)) by.set(n, m)
  }
  return by
}
const rank = (m) => (m.off ? 0 : 4) + (m.kind === 'trace' ? 0 : 2) + (inGroup(m) ? 0 : 1)

// ---------------------------------------------------------------- is it armed

// armedAs says what became of a marker: armed, off (kept by the user), saved (nothing is attached), or
// unresolved (the debugger could not place it: message says why).
export function armedAs(m, attached) {
  if (m.off) return 'off'
  if (!attached) return 'saved'
  return m.verified ? 'armed' : 'unresolved'
}

export const kindWord = (m) => (m.watch ? 'stop on a change' : m.kind === 'trace' ? 'trace' : m.kind === 'once' ? 'stop once' : 'stop')

// ---------------------------------------------------------------- the hit count, in words

export const nth = (n) => {
  const t = n % 100
  if (t >= 11 && t <= 13) return `${n}th`
  return `${n}${{ 1: 'st', 2: 'nd', 3: 'rd' }[n % 10] || 'th'}`
}

export const HOW_OFTEN = [
  { id: 'every', label: 'Every time' },
  { id: 'only', label: 'Only the nth time' },
  { id: 'from', label: 'From the nth time on' },
  { id: 'each', label: 'Every nth time' },
  { id: 'first', label: 'The first n times' },
]

// parseHit reads Delve's hit condition ("== 3", "> 10", "% 5"); hitOf writes it.
export function parseHit(hit) {
  const m = /^\s*(==|!=|>=|<=|>|<|%)\s*(\d+)\s*$/.exec(hit || '')
  if (!m) return hit?.trim() ? { how: 'raw', raw: hit.trim() } : { how: 'every', n: 1 }
  const n = Number(m[2])
  return { '==': { how: 'only', n }, '>=': { how: 'from', n }, '>': { how: 'from', n: n + 1 }, '%': { how: 'each', n }, '<=': { how: 'first', n }, '<': { how: 'first', n: n - 1 } }[m[1]] || { how: 'raw', raw: hit.trim() }
}
export function hitOf({ how, n, raw }) {
  const k = Math.max(1, Math.floor(Number(n) || 1))
  return { every: '', only: `== ${k}`, from: k > 1 ? `>= ${k}` : '', each: k > 1 ? `% ${k}` : '', first: `<= ${k}`, raw: raw || '' }[how] ?? ''
}
export function hitWords(hit) {
  const { how, n, raw } = parseHit(hit)
  return { every: '', only: `only the ${nth(n || 0)} time`, from: `from the ${nth(n || 0)} time on`, each: `every ${nth(n || 0)} time`, first: n === 1 ? 'the first time' : `the first ${n} times`, raw: `on hit ${raw}` }[how]
}

// ---------------------------------------------------------------- the rule, in words

// ruleOf is the marker's rule as a sentence without its place: what it does, when, for what, how often.
export function ruleOf(m) {
  const parts = []
  if (m.watch) parts.push('stop when this value changes')
  else if (m.group === 'error') parts.push('stop when a pass returns an error')
  else if (m.group === 'panic') parts.push('stop when the operator panics')
  else {
    const say = [kindWord(m)]
    if (m.return) say.push('when it returns')
    if (m.cond) say.push(m.return ? `and ${m.cond}` : `when ${m.cond}`)
    parts.push(say.join(' '))
  }
  if (m.object) parts.push(`only for ${m.object}`)
  const often = hitWords(m.hit)
  if (often) parts.push(often)
  if (m.exprs?.length) parts.push(`read ${m.exprs.join(', ')}`)
  return parts.join(' · ')
}
export const hitsWords = (n) => (!n ? '' : n === 1 ? 'reached once' : `reached ${n} times`)

// condProblem is what is wrong with a condition, as far as can be told without the debugger, or ''.
export function condProblem(cond) {
  const s = String(cond || '')
  let quote = ''
  const open = []
  let bare = ''
  for (let i = 0; i < s.length; i++) {
    const c = s[i]
    if (quote) {
      if (c === '\\' && quote !== '`') i++
      else if (c === quote) quote = ''
      continue
    }
    if (c === '"' || c === '`' || c === "'") { quote = c; bare += ' '; continue }
    if ('([{'.includes(c)) open.push(c)
    if (')]}'.includes(c) && open.pop() !== { ')': '(', ']': '[', '}': '{' }[c]) return `There is a ${c} without its partner.`
    bare += c
  }
  if (quote) return 'A quote is not closed.'
  if (open.length) return `A ${open.pop()} is not closed.`
  if (/(^|[^=!<>:])=([^=]|$)/.test(bare)) return 'Compare with ==, one = would set the value.'
  if (/(&&|\|\||==|!=|<=|>=|[<>.])\s*$/.test(bare) && !/["'`]\s*$/.test(s)) return 'Something is missing at the end.'
  return ''
}

// ---------------------------------------------------------------- placing and changing

// toggleStop is what a click in the gutter does: a stop goes away, a trace becomes a stop and an
// empty line gets one. It answers { set } or { unmark }.
export function toggleStop(markers, file, line) {
  const here = (markers || []).filter((m) => !inGroup(m) && fileOf(m) === file && lineOf(m) === line)
  const stops = here.filter((m) => m.kind !== 'trace')
  if (stops.length) return { unmark: stops.map((m) => m.id) }
  if (here.length) return { set: [{ ...bare(here[0]), kind: 'stop' }] }
  return { set: [newAt(file, line)] }
}
export const newAt = (file, line, kind = 'stop') => ({ id: srcId(file, line), kind, file, line })

// bare is a marker without what the debugger says about it: what is sent, saved and exported.
export function bare(m) {
  const { verified, message, hits, atLine, atFile, by, ...rest } = m
  void verified; void message; void hits; void atLine; void atFile; void by
  return Object.fromEntries(Object.entries(rest).filter(([, v]) => v !== '' && v !== false && v != null && !(Array.isArray(v) && v.length === 0)))
}

// fold splits the list as the panel shows it: those placed one by one, and the sets.
export function foldMarkers(markers) {
  const own = [], sets = new Map()
  for (const m of markers || []) {
    if (!inGroup(m)) own.push(m)
    else sets.set(m.group, [...(sets.get(m.group) || []), m])
  }
  return { own, sets: [...sets].map(([id, list]) => ({ id, label: GROUPS[id], list })) }
}

// ---------------------------------------------------------------- kept in the browser

// An operator's markers are kept by operator and version: a line of 1.20.0 is another line in 1.19.
export const savedKey = (target) => (target ? `dbcanvas.opd.markers.${target.operator || 'operator'}@${target.operatorVer || ''}` : '')
export function loadSaved(target) {
  try { const l = JSON.parse(localStorage.getItem(savedKey(target)) || '[]'); return Array.isArray(l) ? l.filter((m) => m?.id && m.kind) : [] } catch { return [] }
}
// What an example names, in the operator that is looked at.
const EXAMPLES = {
  pxc: { value: 'cr.Status.PXC.Ready', size: 'cr.Spec.PXC.Size', pod: 'cluster1-pxc-2' },
  ps: { value: 'cr.Status.MySQL.Ready', size: 'cr.Spec.MySQL.Size', pod: 'cluster1-mysql-2' },
  psmdb: { value: 'cr.Status.Ready', size: 'cr.Spec.Pause', pod: 'cluster1-rs0-2' },
  pg: { value: 'cr.Status.State', size: 'cr.Spec.Pause', pod: 'cluster1-instance1-abcd-0' },
}
export const exampleOf = (operator) => EXAMPLES[operator] || EXAMPLES.pxc

export const worthSaving = (m) => !inGroup(m) && !m.watch && m.kind !== 'once' && !['error', 'panic'].includes(m.group) && !String(m.group || '').startsWith('recipe:')
export function saveMarkers(target, markers) {
  const list = (markers || []).filter(worthSaving).map(bare)
  try { if (target) localStorage.setItem(savedKey(target), JSON.stringify(list)) } catch { /* private window: this visit only */ }
  return list
}
