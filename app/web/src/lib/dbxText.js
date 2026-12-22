// Database Explorer — what a value looks like as text, and the forms a result is taken away in.
//
// Two rules. A value is written the way the engine's own client writes it (a DATETIME without a
// "T" and a "Z" it never had, a psql boolean as t, a float in the client's digits), because the
// text is compared with, and pasted beside, what that client printed. And the vertical forms are
// the clients' own, character for character: `mysql \G` and `psql \x` (checked against both in
// smoke/dbx-results.jsx).
import {
  cellNumber, cellText, isBigNum, isBinary, isNull, isNumericCol, toCSV, toJSON,
} from './dbxApi.js'
import { isRemoved, isWKT, sameValue } from './dbxEdit.js'
import { extOf, mongoLit, shapeMongo } from './dbxMongoShape.js'
import { splitStatements } from './dbxSplit.js'

// ------------------------------------------------------------------ values

const ISO = /^(\d{4,}-\d\d-\d\d)T(\d\d:\d\d:\d\d)(?:\.(\d+))?(Z|[+-]\d\d(?::\d\d)?)?$/
const pad = (n) => String(n).padStart(2, '0')

// hasZone: a column whose values are moments, so they can be shown in another zone. A MySQL
// DATETIME or a timestamp without time zone is only what was stored. A MySQL TIMESTAMP comes in the
// session's zone, which the server says beside it when it is known (col.zone).
export const hasZone = (col, engine) => /^timestamptz$|with time zone/i.test((col && col.databaseType) || '') || !!(col && col.zone)
  || (engine === 'mongodb' && !!col && col.semanticType === 'datetime')

// offsetAt is a zone's minutes ahead of UTC at a moment: "+05:30", or a name the browser knows.
function offsetAt(ms, zone) {
  const m = /^([+-])(\d\d):?(\d\d)$/.exec(zone)
  if (m) return (m[1] === '-' ? -1 : 1) * (Number(m[2]) * 60 + Number(m[3]))
  const p = Object.fromEntries(new Intl.DateTimeFormat('en-US', { timeZone: zone, hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric', second: 'numeric' })
    .formatToParts(new Date(ms)).map((x) => [x.type, Number(x.value)]))
  return Math.round((Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second) - Math.floor(ms / 1000) * 1000) / 60000)
}

// momentOf is the moment a wall time in a zone was, as ISO text in UTC. null when the zone is not
// one the browser knows.
export function momentOf(iso, zone) {
  try {
    const wall = Date.parse(iso)
    let t = wall - offsetAt(wall, zone) * 60000
    t = wall - offsetAt(t, zone) * 60000 // near a change of the clocks the first guess is off
    const frac = (/\.\d+/.exec(iso) || [''])[0]
    return Number.isFinite(t) ? new Date(t).toISOString().replace(/\.\d+Z$/, `${frac}Z`) : null
  } catch { return null }
}

function timeText(v, col, engine, zone) {
  if (v === '' && engine === 'mysql') return col.semanticType === 'date' ? '0000-00-00' : '0000-00-00 00:00:00'
  const m = ISO.exec(v)
  if (!m) return v
  if (col.semanticType === 'date') return m[1]
  let frac = m[3] || ''
  if (engine === 'mysql') frac = frac.padEnd(6, '0').slice(0, col.decimals || 0)
  else frac = frac.replace(/0+$/, '')
  const tail = frac ? `.${frac}` : ''
  // Without a zone asked for, or when the session's is the page's, as the server wrote it.
  if (col.zone && zone && !(zone === 'utc' && col.zone === '+00:00')) {
    const at = momentOf(v, col.zone)
    if (at) return timeText(at, { ...col, zone: '', databaseType: 'timestamptz' }, engine, zone)
  }
  if (!hasZone({ ...col, zone: '' })) return `${m[1]} ${m[2]}${tail}`
  if (zone === 'local') {
    const d = new Date(v)
    const off = -d.getTimezoneOffset()
    const a = Math.abs(off)
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}${tail}`
      + `${off < 0 ? '-' : '+'}${pad(Math.floor(a / 60))}${a % 60 ? `:${pad(a % 60)}` : ''}`
  }
  return `${m[1]} ${m[2]}${tail}${!m[4] || m[4] === 'Z' ? '+00' : m[4].replace(/:00$/, '')}`
}

// digitsOf is a number's shortest digits and where its decimal point goes: 1500 is ['15', 4].
function digitsOf(n) {
  const [m, e] = Math.abs(n).toExponential().split('e')
  return [m.replace('.', ''), Number(e) + 1]
}
const plainNumber = (d, point) => (point <= 0 ? `0.${'0'.repeat(-point)}${d}`
  : d.length <= point ? d + '0'.repeat(point - d.length) : `${d.slice(0, point)}.${d.slice(point)}`)

function floatText(n, col, engine) {
  if (!Number.isFinite(n) || n === 0 || (col && col.semanticType === 'integer')) return String(n)
  const [d, point] = digitsOf(n)
  const sign = n < 0 ? '-' : ''
  const mant = d.length > 1 ? `${d[0]}.${d.slice(1)}` : d
  const exp = point - 1
  if (engine === 'postgres') {
    const top = /^(float4|real)$/i.test((col && col.databaseType) || '') ? 6 : 15
    if (exp < -4 || exp >= top) return `${sign}${mant}e${exp < 0 ? '-' : '+'}${pad(Math.abs(exp))}`
  } else if (engine === 'mysql') {
    if (point < -14 || point > 15) return `${sign}${mant}e${exp}`
  } else return String(n)
  return sign + plainNumber(d, point)
}

const b64Hex = (b64) => {
  const s = atob(b64 || '')
  let out = ''
  for (let i = 0; i < s.length; i += 1) out += s.charCodeAt(i).toString(16).padStart(2, '0')
  return out
}

// clientText is a value as the engine's client prints it, whole. NULL is null: every form has its
// own way of writing it.
export function clientText(v, col, engine, zone) {
  if (isNull(v)) return null
  if (isWKT(v)) return `${v.srid ? `SRID=${v.srid};` : ''}${v.text}`
  if (isRemoved(v)) return 'field removed'
  if (engine === 'mongodb') {
    const x = extOf(v)
    if (x && typeof x.$date === 'string') return zone === 'local' ? timeText(x.$date.replace(/(:\d\d)Z$/, '$1.000Z'), { databaseType: 'timestamptz', semanticType: 'datetime' }, engine, zone) : x.$date
    if (x) return mongoLit(x)
  }
  if (isBinary(v)) return engine === 'postgres' ? `\\x${b64Hex(v.b64)}` : `0x${b64Hex(v.b64).toUpperCase()}`
  if (typeof v === 'boolean') return engine === 'postgres' ? (v ? 't' : 'f') : String(v)
  if (typeof v === 'number') return floatText(v, col, engine)
  if (typeof v === 'string' && col && (col.semanticType === 'datetime' || col.semanticType === 'date')) return timeText(v, col, engine, zone)
  return cellText(v)
}

// ------------------------------------------------------------------ the clients' vertical forms

const bytes = (s) => new TextEncoder().encode(s).length

// mysqlVertical is `mysql … \G`. The names are right-aligned by bytes, as printf does it.
export function mysqlVertical(columns, rows, engine = 'mysql', zone) {
  const w = Math.max(0, ...columns.map((c) => bytes(c.name)))
  const names = columns.map((c) => `${' '.repeat(w - bytes(c.name))}${c.name}: `)
  return rows.map((r, n) => `*************************** ${n + 1}. row ***************************\n${
    columns.map((c, i) => `${names[i]}${clientText(r[i], c, engine, zone) ?? 'NULL'}\n`).join('')}`).join('')
}

// width is how many columns of a terminal a string takes.
const WIDE = /[\u1100-\u115f\u2e80-\u303e\u3041-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe6f\uff00-\uff60\uffe0-\uffe6]|[\u{1f300}-\u{1f64f}\u{1f900}-\u{1f9ff}\u{20000}-\u{3fffd}]/u
const ZERO = /[\p{Mn}\p{Me}\u200b-\u200f]/u
const width = (s) => { let n = 0; for (const ch of s) n += ZERO.test(ch) ? 0 : WIDE.test(ch) ? 2 : 1; return n }

// psqlLines is a value as psql lays it out: its lines, tabs opened to eight, controls written out.
function psqlLines(s) {
  return s.split('\n').map((line) => {
    let out = ''
    let at = 0
    for (const ch of line) {
      const c = ch.codePointAt(0)
      let put = ch
      if (ch === '\t') put = ' '.repeat(8 - (at % 8))
      else if (ch === '\r') put = '\\r'
      else if (c < 0x20 || c === 0x7f) put = `\\x${c.toString(16).toUpperCase().padStart(2, '0')}`
      out += put
      at += width(put)
    }
    return out
  })
}

// psqlExpanded is `psql \x` (aligned, border 1), with psql's empty line after the last record.
export function psqlExpanded(columns, rows, zone) {
  const heads = columns.map((c) => psqlLines(c.name))
  const cells = rows.map((r) => columns.map((c, i) => psqlLines(clientText(r[i], c, 'postgres', zone) ?? '')))
  const hw = Math.max(0, ...heads.flat().map(width))
  let dw = 0
  for (const r of cells) for (const c of r) for (const l of c) dw = Math.max(dw, width(l))
  let out = ''
  cells.forEach((r, n) => {
    const rec = `[ RECORD ${n + 1} ]`
    let len = rec.length + 1
    let line = `-${rec}`
    for (; len < hw; len += 1) line += '-'
    len -= hw
    for (const ch of '-+-') { if (len <= 0) line += ch; len -= 1 }
    line += '-'.repeat(Math.max(0, dw - Math.max(0, len)))
    out += `${line}\n`
    r.forEach((c, i) => {
      for (let k = 0; k < Math.max(c.length, heads[i].length); k += 1) {
        const h = heads[i][k] ?? ''
        out += h + ' '.repeat(hw - width(h)) + (k < heads[i].length - 1 ? '+' : ' ') + '|'
        if (k < c.length) out += ` ${c[k]}${k < c.length - 1 ? `${' '.repeat(dw - width(c[k]))}+` : ''}`
        out += '\n'
      }
    })
  })
  return `${out}\n`
}

// ------------------------------------------------------------------ the other forms

export const quoteIdent = (engine, name) => (engine === 'mysql'
  ? `\`${String(name).replace(/`/g, '``')}\`` : `"${String(name).replace(/"/g, '""')}"`)

export function quoteText(engine, s) {
  const t = String(s).replace(/'/g, "''")
  return `'${engine === 'mysql' ? t.replace(/\\/g, '\\\\') : t}'`
}

// sqlLiteral is a cell as it would be typed in a statement.
export function sqlLiteral(v, col, engine) {
  if (isNull(v)) return 'NULL'
  const t = clientText(v, col, engine)
  if (isBinary(v)) return engine === 'postgres' ? `'${t}'::bytea` : (t === '0x' ? "''" : t)
  if (isBigNum(v)) return /^-?\d/.test(t) ? t : quoteText(engine, t)
  if (typeof v === 'number') return t
  if (typeof v === 'boolean') return String(v)
  if (isNumericCol(col) && /^-?\d+(\.\d+)?$/.test(t)) return t
  if (engine === 'mysql' && /^vector/i.test((col && col.databaseType) || '')) return `TO_VECTOR(${quoteText(engine, t)})`
  return quoteText(engine, t)
}

const plain = ({ columns, rows, engine, zone }) => rows.map((r) => columns.map((c, i) => clientText(r[i], c, engine, zone)))

export function toTSV(ctx) {
  const f = (s) => (isNull(s) ? '' : String(s).replace(/[\t\r\n]+/g, ' '))
  return [ctx.columns.map((c) => f(c.name)), ...plain(ctx).map((r) => r.map(f))].map((r) => r.join('\t')).join('\n')
}

export function toMarkdown(ctx) {
  const f = (s) => (isNull(s) ? 'NULL' : String(s).replace(/\\/g, '\\\\').replace(/\|/g, '\\|').replace(/\r?\n/g, '<br>'))
  const line = (r) => `| ${r.join(' | ')} |`
  return `${[line(ctx.columns.map((c) => f(c.name))), line(ctx.columns.map((c) => (isNumericCol(c) ? '---:' : '---'))),
    ...plain(ctx).map((r) => line(r.map(f)))].join('\n')}\n`
}

export function toInserts({ columns, rows, engine, table }) {
  if (!rows.length) return ''
  const head = `INSERT INTO ${quoteIdent(engine, table || 'table_name')} (${columns.map((c) => quoteIdent(engine, c.name)).join(', ')}) VALUES`
  return `${head}\n${rows.map((r) => `(${columns.map((c, i) => sqlLiteral(r[i], c, engine)).join(', ')})`).join(',\n')};\n`
}

// toInList is one column's distinct values. NULL is left out: IN never matches one.
export function toInList({ columns, rows, engine, at = 0 }) {
  const out = new Set(rows.filter((r) => !isNull(r[at])).map((r) => sqlLiteral(r[at], columns[at], engine)))
  return `(${[...out].join(', ')})`
}

export const toVertical = (ctx) => (ctx.engine === 'postgres'
  ? psqlExpanded(ctx.columns, ctx.rows, ctx.zone) : mysqlVertical(ctx.columns, ctx.rows, ctx.engine, ctx.engine === 'mysql' ? undefined : ctx.zone))

// jsonRows: numbers and booleans stay what they are, everything else is the client's text.
const jsonRows = (ctx) => ctx.rows.map((r) => ctx.columns.map((c, i) => (
  typeof r[i] === 'number' || typeof r[i] === 'boolean' || (typeof r[i] === 'object' && !isBinary(r[i]) && !isBigNum(r[i]))
    ? r[i] : clientText(r[i], c, ctx.engine, ctx.zone))))

// FORMATS are the ways out of a result: to the clipboard, and (ext) to a file.
export const FORMATS = [
  { id: 'vertical', label: 'Vertical text', ext: 'txt', make: toVertical },
  { id: 'csv', label: 'CSV', ext: 'csv', mime: 'text/csv', make: (c) => toCSV(c.columns, plain(c)) },
  { id: 'tsv', label: 'TSV, for a spreadsheet', make: toTSV },
  { id: 'json', label: 'JSON', ext: 'json', mime: 'application/json', make: (c) => toJSON(c.columns, jsonRows(c)) },
  { id: 'markdown', label: 'Markdown table', ext: 'md', make: toMarkdown },
  { id: 'insert', label: 'INSERT statements', ext: 'sql', sql: true, make: toInserts },
  { id: 'in', label: 'IN (…) list', sql: true, make: toInList },
]

// ------------------------------------------------------------------ \G, \gx, \x

// stripVertical takes the clients' own terminators off a script: \G and \g for the MySQL family,
// \gx, \g and \x for PostgreSQL. Each becomes a semicolon and spaces, so every character after it
// stays where it was and an error still points at the right one. vertical: one asked for records.
export function stripVertical(sql, engine) {
  if (!['mysql', 'postgres'].includes(engine) || !sql || !sql.includes('\\')) return { sql, vertical: false }
  let out = sql
  let vertical = false
  splitStatements(sql, engine, (i, own) => {
    out = `${out.slice(0, i)};${' '.repeat(own.length - 1)}${out.slice(i + own.length)}`
    if (own !== '\\g') vertical = true
  })
  return { sql: out, vertical }
}

// ------------------------------------------------------------------ browsing a table, on the server

export const FILTER_OPS = [
  { id: '=', label: '=' }, { id: '<>', label: '≠' }, { id: '<', label: '<' }, { id: '>', label: '>' },
  { id: 'like', label: 'contains' }, { id: 'null', label: 'is NULL' }, { id: 'notnull', label: 'is not NULL' },
]

const condition = (engine, w) => {
  if (w.op === 'any') return `(${w.names.map((name) => condition(engine, { name, op: 'like', text: w.text })).join(' OR ')})`
  const c = quoteIdent(engine, w.name)
  if (w.op === 'null') return `${c} IS NULL`
  if (w.op === 'notnull') return `${c} IS NOT NULL`
  if (w.op === 'like') {
    const t = quoteText(engine, `%${String(w.text).replace(/[\\%_]/g, '\\$&')}%`)
    return engine === 'postgres' ? `${c}::text ILIKE ${t}` : `${c} LIKE ${t}`
  }
  return `${c} ${w.op} ${w.lit ?? quoteText(engine, w.text)}`
}
// op any is the filter box on the server: the text in any of the columns named.
export const conditionText = (w) => (w.op === 'any' ? `any column contains ${w.text}` : `${w.name} ${w.op === 'null' ? 'is NULL' : w.op === 'notnull' ? 'is not NULL'
  : `${w.op === 'like' ? 'contains' : w.op} ${w.text ?? w.lit}`}`)

export const tableName = (engine, ref) => `${quoteIdent(engine, engine === 'mysql' ? ref.database : (ref.schema || 'public'))}.${quoteIdent(engine, ref.name)}`

// shapeSQL writes the statement of a shape: a table (or a statement, as a derived table), what it
// is narrowed to and how it is ordered. A shape is {ref | sql, where: [{name, op, text, lit}],
// order: [{name, dir}]}.
export function shapeSQL(engine, shape, { limit, offset } = {}) {
  if (shape.mongo) return shapeMongo(shape) // the page's limit is the server's to add
  const from = shape.ref ? tableName(engine, shape.ref) : `(\n${shape.sql.replace(/;\s*$/, '')}\n) AS dbx_rows`
  let q = `SELECT * FROM ${from}`
  if (shape.where && shape.where.length) q += `\nWHERE ${shape.where.map((w) => condition(engine, w)).join(' AND ')}`
  if (shape.order && shape.order.length) q += `\nORDER BY ${shape.order.map((o) => quoteIdent(engine, o.name) + (o.dir === 'desc' ? ' DESC' : '')).join(', ')}`
  if (limit) q += `\nLIMIT ${limit}`
  if (offset) q += ` OFFSET ${offset}`
  return q
}

// readsTable says a statement returns rows of one table as they are, every column, so that a row
// in the grid is a row of that table. Editing rests on it: the columns of a join can have the
// table's names and somebody else's values.
export function readsTable(stmt, ref, engine) {
  if (!ref || !stmt) return false
  const id = (n) => {
    const q = quoteIdent(engine, n).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
    return /^\w+$/.test(n) ? `(?:${q}|${n})` : q
  }
  const owner = engine === 'mysql' ? ref.database : (ref.schema || 'public')
  return new RegExp(`^\\s*SELECT\\s+\\*\\s+FROM\\s+(?:${id(owner)}\\s*\\.\\s*)?${id(ref.name)}\\s*(?:(?:WHERE|ORDER\\s+BY|LIMIT)\\b(?![\\s\\S]*\\bUNION\\b)[\\s\\S]*)?;?\\s*$`, 'i').test(stmt)
}

// ------------------------------------------------------------------ staged changes

// keyColumns are the columns that name a row, by the server's rule (dexIdentityKey): the primary
// key, or a unique index whose columns cannot be NULL.
export function keyColumns(detail) {
  if (!detail) return []
  if (detail.primaryKey && detail.primaryKey.length) return detail.primaryKey
  const nullable = new Map((detail.columns || []).map((c) => [c.name, c.nullable]))
  const ix = (detail.indexes || []).find((x) => x.unique && x.columns.length && x.columns.every((c) => nullable.get(c) === false))
  return ix ? ix.columns : []
}

// wire is a cell as a change carries it: text, which the server reads as the column's type with
// every digit kept, or the bytes of a binary value.
const wire = (v, col, engine) => (isBinary(v) ? v : clientText(v, col, engine))

export function rowIdentity(detail, columns, row, engine) {
  const keys = keyColumns(detail)
  if (!keys.length || !row) return null
  const out = {}
  for (const k of keys) {
    const at = columns.map((c, i) => (c.name === k ? i : -1)).filter((i) => i >= 0)
    if (at.length !== 1 || isNull(row[at[0]])) return null
    out[k] = wire(row[at[0]], columns[at[0]], engine)
  }
  return out
}
export const identityKey = (id) => (id ? JSON.stringify(id) : null)

// stageCell puts one cell's new text (null for NULL) in the list. Typing the old value back takes
// the change out, and a row with no changes left is not in the list.
export function stageCell(list, identity, name, text, was) {
  const key = identityKey(identity)
  const at = list.findIndex((x) => x.key === key)
  const cur = at >= 0 ? list[at] : { key, op: 'update', identity, values: {}, was: {} }
  if (cur.op === 'delete') return list
  const values = { ...cur.values, [name]: text }
  if (sameValue(text, was)) delete values[name]
  const next = { ...cur, values, was: { ...cur.was, [name]: was } }
  const rest = list.filter((_, i) => i !== at)
  if (!Object.keys(values).length) return rest
  return at < 0 ? [...list, next] : list.map((x, i) => (i === at ? next : x))
}
export function stageDelete(list, identity) {
  const key = identityKey(identity)
  const had = list.find((x) => x.key === key)
  const rest = list.filter((x) => x.key !== key)
  return had && had.op === 'delete' ? rest : [...rest, { key, op: 'delete', identity }]
}
let insertSeq = 0
export const stageInsert = (list, values) => { insertSeq += 1; return [...list, { key: `new-${insertSeq}`, op: 'insert', values }] }
export function stageCounts(list) {
  const n = { update: 0, insert: 0, delete: 0, ttl: 0, drop: 0 }
  for (const x of list) n[x.op] += 1
  return [n.update && `${n.update} edited`, n.insert && `${n.insert} new`, n.delete && `${n.delete} deleted`, n.ttl && 'the expiry', n.drop && 'the key deleted'].filter(Boolean).join(', ')
}

// pastedRows reads rows copied from a spreadsheet. A first line that names columns of the table
// says which is which; without one the values go to the table's columns in order. An empty cell is
// left out, so the column takes its default.
export function pastedRows(text, columns) {
  const lines = parseTSV(String(text || ''))
  if (!lines.length) return { rows: [], error: '' }
  const names = columns.map((c) => c.name)
  const low = new Map(names.map((n) => [n.toLowerCase(), n]))
  const head = lines[0].map((h) => low.get(h.trim().toLowerCase()))
  const named = head.every(Boolean) && new Set(head).size === head.length
  const cols = named ? head : names
  const body = named ? lines.slice(1) : lines
  const long = body.findIndex((r) => r.length > cols.length)
  if (long >= 0) return { rows: [], named, error: `Row ${long + 1} has ${body[long].length} values for ${cols.length} columns.` }
  const rows = body.map((r) => Object.fromEntries(r.map((v, i) => [cols[i], v === 'NULL' ? null : v]).filter(([, v]) => v !== '')))
    .filter((r) => Object.keys(r).length)
  return { rows, named, columns: cols, error: '' }
}
// A spreadsheet quotes a cell that holds a tab, a quote or a line break.
function parseTSV(s) {
  const out = []
  let row = []
  let cell = ''
  let q = false
  const t = s.replace(/\r\n?/g, '\n').replace(/\n+$/, '')
  if (!t) return out
  for (let i = 0; i < t.length; i += 1) {
    const c = t[i]
    if (q) {
      if (c === '"' && t[i + 1] === '"') { cell += '"'; i += 1 } else if (c === '"') q = false
      else cell += c
    } else if (c === '"' && cell === '') q = true
    else if (c === '\t') { row.push(cell); cell = '' } else if (c === '\n') { row.push(cell); out.push(row); row = []; cell = '' } else cell += c
  }
  row.push(cell)
  out.push(row)
  return out
}

// ------------------------------------------------------------------ reading: ranges, columns, two results

// rangeStats is what a spreadsheet says about a selection.
export function rangeStats(cells) {
  const nums = cells.map(({ v, col }) => (isNumericCol(col) ? cellNumber(v) : null)).filter((n) => n !== null)
  const sum = nums.reduce((a, b) => a + b, 0)
  return { count: cells.length, nulls: cells.filter((c) => isNull(c.v)).length, nums: nums.length, sum, avg: nums.length ? sum / nums.length : null }
}

// columnSummary reads one column of the rows fetched.
export function columnSummary(rows, at, col, engine) {
  const seen = new Map()
  let nulls = 0
  let min = null
  let max = null
  const num = isNumericCol(col)
  const nums = []
  for (const r of rows) {
    const v = r[at]
    if (isNull(v)) { nulls += 1; continue }
    const t = clientText(v, col, engine)
    seen.set(t, (seen.get(t) || 0) + 1)
    const k = num ? cellNumber(v) : t
    if (k === null) continue
    if (num) nums.push(k)
    if (min === null || k < min.k) min = { k, t }
    if (max === null || k > max.k) max = { k, t }
  }
  const bins = []
  if (nums.length && min.k < max.k) {
    const n = 16
    const w = (max.k - min.k) / n
    for (let i = 0; i < n; i += 1) bins.push({ from: min.k + i * w, n: 0 })
    for (const v of nums) bins[Math.min(n - 1, Math.floor((v - min.k) / w))].n += 1
  }
  const top = [...seen].sort((a, b) => b[1] - a[1]).slice(0, 5)
  return { rows: rows.length, nulls, distinct: seen.size, min: min && min.t, max: max && max.t, top, bins }
}

// compareResults sets two results side by side by key: rows only in one, and rows whose other
// columns differ. Columns are matched by name; one only in one result is named, not compared.
export function compareResults(a, b, keys, engine) {
  const at = (s, n) => s.columns.findIndex((c) => c.name === n)
  const shared = a.columns.map((c) => c.name).filter((n) => at(b, n) >= 0)
  const val = (s, r, n) => { const i = at(s, n); return clientText(r[i], s.columns[i], engine) }
  const index = (s) => {
    const m = new Map()
    let twice = 0
    for (const r of s.rows || []) {
      const k = JSON.stringify(keys.map((n) => val(s, r, n)))
      if (m.has(k)) twice += 1
      m.set(k, r)
    }
    return [m, twice]
  }
  const [ma, da] = index(a)
  const [mb, db] = index(b)
  const out = { onlyA: [], onlyB: [], changed: [], same: 0, twice: da + db,
    unshared: [...a.columns, ...b.columns].map((c) => c.name).filter((n) => !shared.includes(n)) }
  for (const [k, r] of ma) {
    const o = mb.get(k)
    if (!o) { out.onlyA.push(JSON.parse(k)); continue }
    const cells = shared.filter((n) => !keys.includes(n) && val(a, r, n) !== val(b, o, n)).map((n) => ({ name: n, a: val(a, r, n), b: val(b, o, n) }))
    if (cells.length) out.changed.push({ key: JSON.parse(k), cells })
    else out.same += 1
  }
  for (const k of mb.keys()) if (!ma.has(k)) out.onlyB.push(JSON.parse(k))
  return out
}

// ------------------------------------------------------------------ reading a number, a geometry

// unitHint is a size or a duration in words, beside the exact number, when the column's name says
// the unit. A name that does not say it gets none.
export function unitHint(col, v) {
  const n = isNumericCol(col) ? cellNumber(v) : null
  if (n === null || !col) return ''
  const name = col.name.toLowerCase()
  const a = Math.abs(n)
  if (/(^|_)bytes(_|$)|^(data|index|avg_row|max_data)_length$|^data_free$/.test(name)) {
    if (a < 1024) return ''
    const u = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB']
    const i = Math.min(5, Math.floor(Math.log2(a) / 10))
    return `${(n / 1024 ** i).toFixed(1)} ${u[i]}`
  }
  const m = /(?:_|^)(seconds|secs|sec|ms|msec|milliseconds|us|usec|microseconds|exec_time|plan_time)$/.exec(name)
  if (!m) return ''
  const s = /^(ms|msec|milliseconds|exec_time|plan_time)$/.test(m[1]) ? n / 1e3 : /^(us|usec|microseconds)$/.test(m[1]) ? n / 1e6 : n
  if (Math.abs(s) < 60) return m[1].startsWith('s') || Math.abs(s) < 1 ? '' : `${s.toFixed(1)} s`
  const t = Math.floor(Math.abs(s))
  const parts = [[Math.floor(t / 86400), 'd'], [Math.floor(t / 3600) % 24, 'h'], [Math.floor(t / 60) % 60, 'm'], [t % 60, 's']]
  const from = parts.findIndex(([x]) => x > 0)
  return (n < 0 ? '-' : '') + parts.slice(from, from + 2).filter(([x]) => x).map(([x, u]) => `${x}${u}`).join(' ')
}

export const isGeometry = (col) => /^(geometry|geography|point|linestring|polygon|multi.*|geometrycollection)$/i.test((col && col.databaseType) || '')

// readGeometry reads MySQL's stored form (an SRID, then WKB) or PostGIS's hex EWKB into its text
// and the lines to draw. null when it is neither.
export function readGeometry(v) {
  let hex = isBinary(v) ? b64Hex(v.b64) : typeof v === 'string' && /^[0-9a-f]{18,}$/i.test(v) ? v : ''
  if (!hex) return null
  let srid = 0
  const b = new Uint8Array(hex.match(/../g).map((h) => parseInt(h, 16)))
  const d = new DataView(b.buffer)
  let p = 0
  if (isBinary(v)) { if (b.length < 9) return null; srid = d.getUint32(0, true); p = 4 }
  const lines = []
  const NAMES = ['', 'POINT', 'LINESTRING', 'POLYGON', 'MULTIPOINT', 'MULTILINESTRING', 'MULTIPOLYGON', 'GEOMETRYCOLLECTION']
  const read = (inner) => {
    const le = d.getUint8(p) === 1
    let t = d.getUint32(p + 1, le)
    p += 5
    if (t & 0x20000000) { srid = d.getUint32(p, le); p += 4 }
    const dims = 2 + (t & 0x80000000 ? 1 : 0) + (t & 0x40000000 ? 1 : 0)
    t &= 0xff
    const u32 = () => { const n = d.getUint32(p, le); p += 4; if (n > b.length) throw new Error('length'); return n }
    const pt = () => { const c = []; for (let i = 0; i < dims; i += 1) { c.push(d.getFloat64(p, le)); p += 8 } return c }
    const seq = (kind) => { const l = Array.from({ length: u32() }, pt); lines.push({ kind, pts: l }); return `(${l.map((c) => c.join(' ')).join(', ')})` }
    const many = (f) => `(${Array.from({ length: u32() }, f).join(', ')})`
    let body
    if (t === 1) { const c = pt(); if (!Number.isNaN(c[0])) lines.push({ kind: 'point', pts: [c] }); body = Number.isNaN(c[0]) ? ' EMPTY' : `(${c.join(' ')})` } else if (t === 2) body = seq('line')
    else if (t === 3) body = many(() => seq('ring'))
    else if (t >= 4 && t <= 6) body = many(() => read(true))
    else if (t === 7) body = many(() => read(false))
    else throw new Error('type')
    return inner ? body : NAMES[t] + body
  }
  try { const text = read(false); return { text, srid, lines } } catch { return null }
}
