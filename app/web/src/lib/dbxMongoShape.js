// Database Explorer — a MongoDB statement narrowed and ordered by the server: the find or the
// aggregate as typed, with conditions and a sort added to its text, so what runs can be read.
import { isBigNum, isNull, isNumericCol } from './dbxApi.js'

const NAME = /^[A-Za-z_$][\w$]*$/
const q = JSON.stringify
const key = (name) => (NAME.test(name) ? name : q(name))

// spans reads the arguments of the call whose bracket opens at `open`: where each begins and ends,
// and where the call closes. Strings, regular expressions and comments are stepped over.
function spans(s, open) {
  const args = []
  let depth = 0
  let from = open + 1
  let last = '('
  for (let i = open; i < s.length; i += 1) {
    const c = s[i]
    if (c === '"' || c === "'" || c === '`') {
      for (i += 1; i < s.length && s[i] !== c; i += 1) if (s[i] === '\\') i += 1
      last = c
      continue
    }
    if (c === '/' && (s[i + 1] === '/' || s[i + 1] === '*')) {
      const end = s[i + 1] === '/' ? s.indexOf('\n', i) : s.indexOf('*/', i + 2) + 1
      if (end <= 0) return null
      i = end
      continue
    }
    if (c === '/' && '(,:[{'.includes(last)) {
      let set = false
      for (i += 1; i < s.length && (s[i] !== '/' || set); i += 1) { if (s[i] === '\\') i += 1; else if (s[i] === '[') set = true; else if (s[i] === ']') set = false }
      last = '/'
      continue
    }
    if ('([{'.includes(c)) depth += 1
    if (')]}'.includes(c)) {
      depth -= 1
      if (!depth) { if (s.slice(from, i).trim()) args.push([from, i]); return { args, close: i } }
    }
    if (c === ',' && depth === 1) { args.push([from, i]); from = i + 1 }
    if (!/\s/.test(c)) last = c
  }
  return null
}

// readCall splits db.<collection>.find(…) or .aggregate(…) into its parts, with getSiblingDB before it
// or not. null: something else.
export function readCall(text) {
  const t = String(text || '').trim().replace(/;\s*$/, '')
  const m = /^db\s*(?:\.\s*getSiblingDB\(\s*(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')\s*\)\s*)?\.\s*(?:getCollection\(\s*("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')\s*\)|([\w$-]+(?:\s*\.\s*[\w$-]+)*?))\s*\.\s*(find|aggregate)\s*\(/.exec(t)
  if (!m) return null
  const sp = spans(t, m[0].length - 1)
  if (!sp) return null
  const args = sp.args.map(([a, b]) => t.slice(a, b).trim())
  let coll = m[2] ? m[2].replace(/\s/g, '') : ''
  if (m[1]) { try { coll = m[1][0] === '"' ? JSON.parse(m[1]) : m[1].slice(1, -1).replace(/\\(.)/g, '$1') } catch { return null } }
  return { coll, op: m[3], head: t.slice(0, m[0].length), args, tail: t.slice(sp.close + 1).trim() }
}

const empty = (doc) => !doc || /^\{\s*\}$/.test(doc)

// stagesOf is an aggregate's pipeline as the text between its brackets. null: it is not an array.
const stagesOf = (c) => (c.args.length && /^\[[\s\S]*\]$/.test(c.args[0]) ? c.args[0].slice(1, -1).trim().replace(/,\s*$/, '') : c.args.length ? null : '')

export const mongoShapeable = (text) => {
  const c = readCall(text)
  return !!c && (c.op === 'find' ? !/\.\s*(explain|count)\b/.test(c.tail) : stagesOf(c) !== null && !/\$(out|merge)\b/.test(c.args[0] || '') && !c.tail)
}

// condition is one filter: {name, op, lit} where lit is shell text.
function condition(w) {
  if (w.op === 'any') {
    const re = q(String(w.text).replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
    // $regex reads text. A number, a date or an id is made text first.
    return `{ $or: [${w.names.map((n) => (w.plain && w.plain.includes(n)
      ? `{ $expr: { $regexMatch: { input: { $convert: { input: ${q(`$${n}`)}, to: "string", onError: "", onNull: "" } }, regex: ${re}, options: "i" } } }`
      : `{ ${key(n)}: { $regex: ${re}, $options: "i" } }`)).join(', ')}] }`
  }
  const k = key(w.name)
  const lit = w.lit ?? q(w.text ?? '')
  if (w.op === 'null') return `{ ${k}: null }`
  if (w.op === 'notnull') return `{ ${k}: { $ne: null } }`
  if (w.op === 'like') return `{ ${k}: { $regex: ${q(String(w.text ?? '').replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))}, $options: "i" } }`
  const op = { '<>': '$ne', '<': '$lt', '>': '$gt' }[w.op]
  return op ? `{ ${k}: { ${op}: ${lit} } }` : `{ ${k}: ${lit} }`
}

const match = (list) => (list.length === 1 ? list[0] : `{ $and: [${list.join(', ')}] }`)
const sorted = (order) => `{ ${order.map((o) => `${key(o.name)}: ${o.dir === 'desc' ? -1 : 1}`).join(', ')} }`

// shapeMongo writes a shape {mongo: base text, where, order} as a statement.
export function shapeMongo(shape) {
  const c = readCall(shape.mongo)
  const where = (shape.where || []).map(condition)
  const order = shape.order || []
  if (!c || (!where.length && !order.length)) return shape.mongo
  if (c.op === 'find') {
    const args = c.args.length ? [...c.args] : ['{}']
    if (where.length) args[0] = match([...(empty(args[0]) ? [] : [args[0]]), ...where])
    // The last sort of a chain is the one that holds.
    return `${c.head}${args.join(', ')})${c.tail}${order.length ? `.sort(${sorted(order)})` : ''}`
  }
  const stages = [stagesOf(c), where.length && `{ $match: ${match(where)} }`, order.length && `{ $sort: ${sorted(order)} }`].filter(Boolean)
  return `${c.head}[${stages.join(', ')}]${c.args.slice(1).map((a) => `, ${a}`).join('')})`
}

// mongoSummary counts one field over everything a shape reads: rows, filled, lowest, highest and
// how many different values.
export function mongoSummary(shape, name) {
  const c = readCall(shape.mongo)
  const where = (shape.where || []).map(condition)
  const f = q(`$${name}`)
  const facet = `{ $facet: { all: [{ $group: { _id: null, n: { $sum: 1 }, filled: { $sum: { $cond: [{ $gt: [${f}, null] }, 1, 0] } }, lowest: { $min: ${f} }, highest: { $max: ${f} } } }], values: [{ $match: { ${key(name)}: { $ne: null } } }, { $group: { _id: ${f} } }, { $count: "n" }] } }`
  const first = c.op === 'find' ? (() => { const l = [...(empty(c.args[0]) ? [] : [c.args[0]]), ...where]; return l.length ? `{ $match: ${match(l)} }` : '' })()
    : [stagesOf(c), where.length && `{ $match: ${match(where)} }`].filter(Boolean).join(', ')
  return `${c.head.replace(/find\s*\($/, 'aggregate(')}[${[first, facet].filter(Boolean).join(', ')}])`
}

// extOf is a cell that holds one Extended JSON value, such as {"$oid": "…"}, as the object.
export function extOf(v) {
  if (v && typeof v === 'object' && !v.__dbx) return Object.keys(v).length === 1 && Object.keys(v)[0].startsWith('$') ? v : null
  if (typeof v !== 'string' || !/^\{\s*"\$/.test(v)) return null
  try { const o = JSON.parse(v); return Object.keys(o).length === 1 ? o : null } catch { return null }
}

// mongoLit is a value as shell text.
export function mongoLit(v) {
  if (isNull(v)) return 'null'
  if (isBigNum(v)) return `NumberLong("${v.text}")`
  const x = extOf(v)
  if (x) {
    const [k, a] = Object.entries(x)[0]
    if (k === '$oid') return `ObjectId("${a}")`
    if (k === '$date' && typeof a === 'string') return `ISODate("${a}")`
    if (k === '$numberLong') return `NumberLong("${a}")`
    if (k === '$numberDecimal') return `NumberDecimal("${a}")`
    return JSON.stringify(x) // the server reads Extended JSON's markers too
  }
  return JSON.stringify(v)
}

// typedLit is what a value typed beside a column means: as the column's values are.
export function typedLit(text, col, sample) {
  const t = String(text).trim()
  if (isNumericCol(col) && /^-?\d+(\.\d+)?(e[+-]?\d+)?$/i.test(t)) return t
  if (col && col.semanticType === 'boolean' && /^(true|false)$/i.test(t)) return t.toLowerCase()
  if (col && col.semanticType === 'datetime' && /^\d{4}-\d\d/.test(t)) return `ISODate(${q(t)})`
  const x = extOf(sample)
  if (x && x.$oid && /^[0-9a-f]{24}$/i.test(t)) return `ObjectId(${q(t)})`
  return q(String(text))
}

// mergeDocs puts a page of documents behind the ones shown. Each page has the columns of its own
// documents, so a field first met later gets a column, empty above.
export function mergeDocs(a, b) {
  const columns = [...a.columns]
  const at = b.columns.map((c) => {
    const i = columns.findIndex((x) => x.name === c.name)
    if (i >= 0) return i
    columns.push(c)
    return columns.length - 1
  })
  const grow = (r) => (r.length === columns.length ? r : [...r, ...new Array(columns.length - r.length).fill(null)])
  return {
    columns,
    rows: [...a.rows.map(grow), ...b.rows.map((r) => { const out = new Array(columns.length).fill(null); r.forEach((v, i) => { out[at[i]] = v }); return out })],
    documents: [...(a.documents || []), ...(b.documents || [])],
  }
}

// flatDocs lays documents out as rows with a column for each field path, for reading them field by
// field. An array stays one value: element 3 of one document says nothing about element 3 of another.
export function flatDocs(docs) {
  const names = []
  const seen = new Map()
  const flat = docs.map((d) => {
    const out = new Map()
    const walk = (v, path) => {
      if (v && typeof v === 'object' && !Array.isArray(v) && Object.keys(v).length && !extOf(v)) { for (const [k, x] of Object.entries(v)) walk(x, path ? `${path}.${k}` : k); return }
      out.set(path, v)
      if (!seen.has(path)) { seen.set(path, true); names.push(path) }
    }
    walk(d, '')
    return out
  })
  const cell = (v) => (v && typeof v === 'object' ? JSON.stringify(v) : v)
  return {
    columns: names.map((name) => ({ name, semanticType: flat.some((f) => Array.isArray(f.get(name))) ? 'array' : flat.some((f) => { const x = extOf(f.get(name)); return x && x.$date }) ? 'datetime' : 'unknown' })),
    rows: flat.map((f) => names.map((n) => (f.has(n) ? cell(f.get(n)) : undefined))),
  }
}
