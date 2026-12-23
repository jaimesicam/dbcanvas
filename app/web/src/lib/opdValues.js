// opdValues.js: the values of a stopped operator, as the Operator debugger draws them. Pure functions,
// tested in smoke/opd-values.jsx, and the small store of watched expressions. A value is an opdValue
// (app/opdtypes.go): { name, type, text, raw, reader, expr, ref, kids, more, edit, secret, changed, was, object, rows }.

// ---------------------------------------------------------------- what is on screen

export const DOTS = '••••••••'

// frameOf is the frame to show first: the innermost one of the operator's own code.
export function frameOf(stop) {
  const fr = stop?.frames || []
  return (fr.find((f) => f.own) || fr.find((f) => f.hasSource) || fr[0])?.i ?? 0
}

export const stampOf = (src, stop, frame) => (stop ? `${src || ''}|${stop.n}|${stop.at || 0}|${frame}` : '')

// readingOf says where the values on screen come from.
//   now     read at the stop that lasts: they can be opened further, edited and compared
//   earlier an earlier stop is on screen
//   ran     the operator runs again; what it held at its last stop is still shown
export function readingOf({ state, stop, last }) {
  const cur = state?.status === 'stopped' ? state.stop : null
  const shown = stop || cur || last || null
  if (!shown) return { kind: 'none', stop: null }
  if (cur && cur.n === shown.n) return { kind: 'now', stop: cur }
  return { kind: cur || stop ? 'earlier' : 'ran', stop: shown }
}

// kidsOf reads the answer of "children" and of anything else that holds a list of values.
export function kidsOf(r) {
  const list = Array.isArray(r) ? r : r?.kids || r?.children || r?.values || []
  return { list, more: Array.isArray(r) ? 0 : r?.more || 0 }
}

export const textOfReply = (r) => (typeof r === 'string' ? r : r?.text ?? r?.yaml ?? r?.value ?? '')

// addressOf is how a value is named to the server: by its reference while the stop lasts, else by its expression.
export const addressOf = (v, frame) => ({ ...(v?.ref ? { ref: v.ref } : {}), ...(v?.expr ? { expr: v.expr } : {}), frame })

// A masked value has a reference to reveal it by, and nothing to open.
export const hasKids = (v) => !!v && ((v.ref > 0 && !v.secret) || (v.kids || []).length > 0 || (v.rows || []).length > 0)

const keyOf = (parent, v, seen) => {
  const n = seen.get(v.name) || 0
  seen.set(v.name, n + 1)
  return `${parent}\n${v.name}${n ? `#${n}` : ''}`
}

// treeRows is the tree as a flat list, so that the arrow keys can walk it. roots: [{ id, label, values }],
// open: a set of keys, kids: Map key -> { list, more, loading, err }.
//   { type: 'group' | 'value' | 'table' | 'more' | 'note', key, depth, v, parent, container, path, open, can }
export function treeRows(roots, { open = new Set(), kids = new Map(), asGo = new Set() } = {}) {
  const out = []
  const walk = (values, parentKey, parent, depth, path) => {
    const seen = new Map()
    for (const v of values || []) {
      const key = keyOf(parentKey, v, seen)
      const can = hasKids(v)
      const isOpen = can && open.has(key)
      const at = v.expr || joinPath(path, v.name)
      out.push({ type: 'value', key, depth, v, parentKey: parent ? parentKey : '', container: parent?.ref || 0, path: at, open: isOpen, can })
      if (!isOpen) continue
      if (v.rows?.length && !asGo.has(key)) { out.push({ type: 'table', key: `${key}\n\ttable`, depth: depth + 1, v, parentKey: key }); continue }
      const got = kids.get(key)
      const list = got?.list || v.kids || []
      walk(list, key, v, depth + 1, at)
      const more = got ? got.more : list.length ? v.more || 0 : 0
      if (got?.loading && !list.length) out.push({ type: 'note', key: `${key}\n\tload`, depth: depth + 1, text: 'Reading…', parentKey: key })
      else if (got?.err) out.push({ type: 'note', key: `${key}\n\terr`, depth: depth + 1, text: got.err, bad: true, parentKey: key })
      else if (more > 0) out.push({ type: 'more', key: `${key}\n\tmore`, depth: depth + 1, n: more, from: list.length, v, of: key, parentKey: key, loading: !!got?.loading })
      else if (!list.length && got) out.push({ type: 'note', key: `${key}\n\tnone`, depth: depth + 1, text: 'Nothing in it.', parentKey: key })
      else if (!list.length) out.push({ type: 'note', key: `${key}\n\tunread`, depth: depth + 1, text: 'Not read.', wants: true, parentKey: key })
    }
  }
  for (const g of roots || []) {
    if (g.label) out.push({ type: 'group', key: `g:${g.id}`, depth: 0, label: g.label, n: (g.values || []).length })
    walk(g.values, `g:${g.id}`, null, 0, '')
  }
  return out
}

function joinPath(path, name) {
  if (!path) return name
  return /^\[/.test(name) ? `${path}${name}` : `${path}.${name}`
}

// toLoad is the open rows whose children nobody has asked for yet.
export const toLoad = (rows, kids, asGo = new Set()) => rows.filter((r) => r.type === 'value' && r.open && r.v.ref > 0 && !(r.v.rows?.length && !asGo.has(r.key)) && !kids.has(r.key) && !(r.v.kids || []).length)

// everyLoaded walks all that has been read, whether its parent is open or not.
export function everyLoaded(roots, kids = new Map()) {
  const all = new Set()
  const walk = (values, parentKey) => {
    const seen = new Map()
    for (const v of values || []) { const k = keyOf(parentKey, v, seen); all.add(k); walk(kids.get(k)?.list || v.kids, k) }
  }
  for (const g of roots || []) walk(g.values, `g:${g.id}`)
  return treeRows(roots, { open: all, kids, asGo: all }).filter((r) => r.type === 'value')
}

// changedRows is what differs from the previous stop, the innermost value that was read each time.
export function changedRows(roots, kids) {
  const all = everyLoaded(roots, kids)
  const within = new Set()
  for (const r of all) if (r.v.changed && r.parentKey) within.add(r.parentKey)
  return all.filter((r) => r.v.changed && !within.has(r.key))
}

// findLoaded searches what has been read, by name or by content. A masked value is found by its name only.
export function findLoaded(roots, kids, q) {
  const s = String(q || '').trim().toLowerCase()
  if (!s) return []
  return everyLoaded(roots, kids).filter((r) => r.path.toLowerCase().includes(s) || (!r.v.secret && `${r.v.text} ${r.v.raw || ''}`.toLowerCase().includes(s)))
}

// objectsOf is the Kubernetes objects among what was read, each once, in the order they are named.
export function objectsOf(roots, kids) {
  const out = []
  for (const { v, path } of everyLoaded(roots, kids)) {
    if (!v.object || v.nil) continue
    const same = out.find((o) => o.object.kind === v.object.kind && o.object.name === v.object.name && o.object.ns === v.object.ns && o.object.rv === v.object.rv)
    if (!same) out.push({ ...v, expr: v.expr || path })
  }
  return out
}

export const objectName = (o) => (o ? `${o.kind} ${o.ns ? `${o.ns}/` : ''}${o.name}` : '')

// ---------------------------------------------------------------- editing

const INTS = { int: 64, int8: 8, int16: 16, int32: 32, int64: 64, uint: 64, uint8: 8, uint16: 16, uint32: 32, uint64: 64, uintptr: 64, byte: 8, rune: 32 }
const NS = { ns: 1n, us: 1000n, µs: 1000n, ms: 1000000n, s: 1000000000n, m: 60000000000n, h: 3600000000000n }

// goKind is what a value can be set to: bool, int, float, string, duration, pointer or other.
export function goKind(v) {
  const t = String(v?.type || '')
  const was = String(v?.raw || v?.text || '')
  if (t === 'time.Duration' || v?.reader === 'duration') return 'duration'
  if (t.startsWith('*')) return 'pointer'
  if (t === 'bool') return 'bool'
  if (INTS[t]) return 'int'
  if (/^float(32|64)$/.test(t)) return 'float'
  if (t === 'string') return 'string'
  if (/^(\[|map\[|struct|interface|func|chan)/.test(t) || t === 'error') return 'other'
  if (/^["`]/.test(was)) return 'string' // a named string: v1.PodPhase
  if (/^(true|false)$/.test(was)) return 'bool'
  if (/^-?\d+$/.test(was)) return 'int'
  return 'other'
}

// draftOf is what the edit box starts with: a string without its quotes, everything else as Go has it.
export function draftOf(v) {
  if (goKind(v) === 'duration') return v.text || ''
  const s = String(v?.raw || v?.text || '')
  if (goKind(v) !== 'string') return s
  try { return /^"/.test(s) ? JSON.parse(s) : s } catch { return s.replace(/^"|"$/g, '') }
}

// goQuote is a string as Go writes it.
export const goQuote = (s) => JSON.stringify(String(s)).replace(/\u2028/g, '\\u2028').replace(/\u2029/g, '\\u2029').replace(/\\u00([01][0-9a-f])/g, '\\x$1')

// durationNs reads "1m30s" as nanoseconds, null when it is not a duration.
export function durationNs(text) {
  const s = String(text).trim()
  if (/^-?\d+$/.test(s)) return BigInt(s)
  const m = /^(-?)((?:\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h))+)$/.exec(s)
  if (!m) return null
  let sum = 0n
  for (const [, n, f = '', u] of m[2].matchAll(/(\d+)(?:\.(\d+))?(ns|us|µs|ms|s|m|h)/g)) sum += BigInt(n) * NS[u] + (f ? BigInt(f) * NS[u] / 10n ** BigInt(f.length) : 0n)
  return m[1] ? -sum : sum
}

// goLiteral is what is sent for what was typed, shown before it is written: { literal, says } or { error }.
export function goLiteral(v, typed) {
  const s = String(typed ?? '')
  const t = s.trim()
  const type = String(v?.type || '')
  switch (goKind(v)) {
    case 'string':
      if (/^"(?:[^"\\]|\\.)*"$/.test(t) && t.length > 1) return { literal: t, says: '' }
      return { literal: goQuote(s), says: s === '' ? 'An empty string.' : s !== t ? 'The spaces around it are kept.' : '' }
    case 'bool':
      return /^(true|false)$/.test(t) ? { literal: t, says: '' } : { error: 'It is true or false.' }
    case 'int': {
      if (!/^-?(\d+|0x[0-9a-fA-F]+)$/.test(t)) return { error: 'It is a whole number.' }
      const n = t.startsWith('-') ? -BigInt(t.slice(1)) : BigInt(t)
      const bits = BigInt(INTS[type] || 64)
      const un = /^(u|byte)/.test(type)
      const [lo, hi] = un ? [0n, 2n ** bits - 1n] : [-(2n ** (bits - 1n)), 2n ** (bits - 1n) - 1n]
      return n < lo || n > hi ? { error: `${type || 'It'} holds ${lo} to ${hi}.` } : { literal: t, says: '' }
    }
    case 'float':
      return /^-?(\d+(\.\d*)?|\.\d+)([eE][-+]?\d+)?$/.test(t) ? { literal: t, says: '' } : { error: 'It is a number.' }
    case 'duration': {
      const n = durationNs(t)
      return n === null ? { error: 'It is a time such as 5s, 1m30s or 250ms.' } : { literal: String(n), says: 'Go keeps a duration in nanoseconds.' }
    }
    case 'pointer':
      if (t === 'nil') return { literal: 'nil', says: 'It then points to nothing.' }
      return /^&?[A-Za-z_][\w.[\]"]*$/.test(t) ? { literal: t, says: 'Another value of the same type, by its name.' } : { error: 'It is nil, or the name of another value of the same type.' }
    default:
      return t === '' ? { error: 'Type a Go literal, or the name of another value of the same type.' } : { literal: t, says: '' }
  }
}

// What was written at the stop that lasts, for as long as it lasts: the values on every panel are read
// again after a change, and each says what it was. edits() is { turn, stop, list: [{ expr, was }] }.
let written = { turn: 0, stop: '', list: [] }
const editSubs = new Set()
const wrote = (next) => { written = { ...next, turn: written.turn + 1 }; for (const f of editSubs) f() }
export const edits = () => written
export const subscribeEdits = (f) => { editSubs.add(f); return () => editSubs.delete(f) }
export const noteEdit = (stop, expr, was) => wrote({ stop, list: [...(written.stop === stop ? written.list : []), { expr, was }] })
export const noteUndo = () => wrote({ ...written, list: written.list.slice(0, -1) })
// editOf is what the value named expr was before the first change of it, and whether an undo would touch it now.
export function editOf(e, stop, expr) {
  if (!expr || e.stop !== stop) return null
  const first = e.list.find((x) => x.expr === expr)
  return first ? { was: first.was, last: e.list[e.list.length - 1].expr === expr } : null
}

// ---------------------------------------------------------------- YAML

// yamlLines splits YAML for drawing: { n, indent, dash, key, value, kind } with kind key | text | comment.
export function yamlLines(text) {
  return String(text || '').replace(/\n$/, '').split('\n').map((raw, i) => {
    const m = /^(\s*)((?:- )*)(.*)$/.exec(raw)
    const rest = m[3]
    if (rest.startsWith('#')) return { n: i + 1, raw, indent: m[1], dash: m[2], key: '', value: rest, kind: 'comment' }
    const kv = /^("(?:[^"\\]|\\.)*"|'[^']*'|[^\s"'#:][^:]*?):(?:\s+(.*))?$/.exec(rest)
    return kv ? { n: i + 1, raw, indent: m[1], dash: m[2], key: kv[1], value: kv[2] || '', kind: 'key' } : { n: i + 1, raw, indent: m[1], dash: m[2], key: '', value: rest, kind: 'text' }
  })
}

// foldManaged takes managedFields out: { lines, hidden }. It is bookkeeping and often longer than the object.
export function foldManaged(lines) {
  const at = lines.findIndex((l) => l.key === 'managedFields')
  if (at < 0) return { lines, hidden: 0 }
  const depth = lines[at].indent.length
  let end = at + 1
  while (end < lines.length && (lines[end].indent.length > depth || (lines[end].indent.length === depth && lines[end].dash))) end++
  return { lines: [...lines.slice(0, at), ...lines.slice(end)], hidden: end - at }
}

// newLines is which lines (from 0) of now were not in was, in order: what to mark in the YAML of a value read again.
export function newLines(was, now) {
  const a = String(was || '').split('\n'); const b = String(now || '').split('\n')
  if (!was || was === now) return new Set()
  let s = 0
  while (s < a.length && s < b.length && a[s] === b[s]) s++
  let ea = a.length; let eb = b.length
  while (ea > s && eb > s && a[ea - 1] === b[eb - 1]) { ea--; eb-- }
  const n = ea - s; const m = eb - s
  const out = new Set()
  if (n * m > 4e6) { const have = new Set(a.slice(s, ea)); for (let j = s; j < eb; j++) if (!have.has(b[j])) out.add(j); return out }
  const L = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1))
  for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) L[i][j] = a[s + i] === b[s + j] ? L[i + 1][j + 1] + 1 : Math.max(L[i + 1][j], L[i][j + 1])
  let i = 0; let j = 0
  while (j < m) {
    if (i < n && a[s + i] === b[s + j]) { i++; j++ } else if (i < n && L[i + 1][j] >= L[i][j + 1]) i++
    else { out.add(s + j); j++ }
  }
  return out
}

// ---------------------------------------------------------------- against the cluster

// agoWords is a length of time in words: "4 s", "3 min", "2 h 5 min".
export function agoWords(ms) {
  if (!(ms >= 0)) return ''
  if (ms < 1000) return 'under a second'
  const s = Math.round(ms / 1000)
  if (s < 60) return `${s} s`
  const m = Math.floor(s / 60)
  if (m < 60) return s % 60 && m < 10 ? `${m} min ${s % 60} s` : `${m} min`
  const h = Math.floor(m / 60)
  if (h < 48) return m % 60 ? `${h} h ${m % 60} min` : `${h} h`
  return `${Math.floor(h / 24)} days`
}

// sideOf reads one side of a comparison, an object as YAML: { rv, ms } its version and how long ago it
// was last written, -1 when it does not say.
export function sideOf(yaml, now) {
  const s = String(yaml || '')
  const times = [...s.matchAll(/^\s+(?:- )?time: "?(\d{4}-\d\d-\d\dT[\d:.]+Z)"?$/gm)].map((m) => Date.parse(m[1])).filter((t) => t > 0)
  return { rv: /^ {2}resourceVersion: "?([^"\s]+)"?$/m.exec(s)?.[1] || '', ms: times.length ? Math.max(0, now - Math.max(...times)) : -1 }
}

// diffCount says how much differs: { minus, plus, same }.
export function diffCount(diff) {
  const minus = (diff || []).filter((l) => l.op === '-').length
  const plus = (diff || []).filter((l) => l.op === '+').length
  return { minus, plus, same: minus + plus === 0 }
}

// ---------------------------------------------------------------- watched expressions

const BUILTIN = new Set(['len', 'cap', 'min', 'max', 'real', 'imag', 'complex', 'string', 'bool', 'uintptr', 'float32', 'float64', 'byte', 'rune', ...Object.keys(INTS)])

// callIn is the function an expression would run inside the operator, '' when it only reads.
export function callIn(expr) {
  const s = String(expr || '').replace(/"(?:[^"\\]|\\.)*"|`[^`]*`/g, '""')
  for (const m of s.matchAll(/([A-Za-z_][\w.]*|[\])"])(\.[A-Za-z_]\w*)*\s*\(/g)) {
    const name = m[0].replace(/\s*\($/, '')
    if (/^[\])"]$/.test(name)) continue // (*T)(address) and []byte(x) convert
    if (BUILTIN.has(name) || /\]$/.test(s.slice(0, m.index))) continue
    return name.replace(/^[\])"]\.?/, '')
  }
  return ''
}

const KEY = (operator) => `dbcanvas.opdebug.watches.${operator || 'any'}`
const LIMIT = 40
const subs = new Set()
const cache = new Map()

// watchList is the expressions watched for one operator, kept in the browser.
export function watchList(operator) {
  if (cache.has(operator)) return cache.get(operator)
  let list = []
  try { const got = JSON.parse(localStorage.getItem(KEY(operator)) || '[]'); if (Array.isArray(got)) list = got.filter((x) => typeof x === 'string').slice(0, LIMIT) } catch { /* storage off, or somebody else's value */ }
  cache.set(operator, list)
  return list
}

function setWatches(operator, list) {
  cache.set(operator, list)
  try { localStorage.setItem(KEY(operator), JSON.stringify(list)) } catch { /* kept for this page only */ }
  for (const f of subs) f()
}

// addWatch returns false when the expression is there already or is empty.
export function addWatch(operator, expr) {
  const e = String(expr || '').trim()
  const list = watchList(operator)
  if (!e || list.includes(e)) return false
  setWatches(operator, [...list, e].slice(-LIMIT))
  return true
}
export const removeWatch = (operator, expr) => setWatches(operator, watchList(operator).filter((x) => x !== expr))
export const replaceWatch = (operator, was, expr) => setWatches(operator, [...new Set(watchList(operator).map((x) => (x === was ? String(expr).trim() : x)).filter(Boolean))])
export const subscribeWatches = (f) => { subs.add(f); return () => subs.delete(f) }

// watchMarker stops the operator when the value is written. It is looked up in the frame of now.
export const watchMarker = (expr, name, frame) => ({ id: `watch:${expr}`, kind: 'stop', watch: expr, frame, label: `${name || expr} changes` })
