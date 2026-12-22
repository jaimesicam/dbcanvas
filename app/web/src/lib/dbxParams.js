// :name parameters in a statement. paramsIn finds them, applyParams writes their values in as
// literals, quoted by type. Nothing inside a string, a comment, a quoted name or a ::cast is one
// (lib/dbxTokens.js decides). In MongoDB's text one stands where a value does, after a : , [ or (,
// and in Valkey's it is a whole argument. The Query Runner hand-off uses the same two, and the
// notebook's command line does the same in app/dexparams.go: both run app/testdata/dexparams.json.
import { tokenize } from './dbxTokens.js'

const found = (sql, engine) => tokenize(sql || '', engine).filter((k) => k.t === 'param')
  .map((k) => ({ name: sql.slice(k.s + 1, k.e), s: k.s, e: k.e }))

// paramsIn is the names a statement asks for, once each, in the order they appear.
export function paramsIn(sql, engine) {
  return [...new Set(found(sql, engine).map((p) => p.name))]
}

export const PARAM_TYPES = [
  { id: 'text', label: 'Text' }, { id: 'number', label: 'Number' }, { id: 'bool', label: 'True or false' },
  { id: 'list', label: 'List' }, { id: 'null', label: 'NULL' },
]

// paramTypesFor leaves out what an engine has no way to write: Valkey has only text.
export const paramTypesFor = (engine) => (engine === 'valkey' ? PARAM_TYPES.filter((t) => !['bool', 'null'].includes(t.id)) : PARAM_TYPES)

const NUMBER = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/

// paramType is what a value is read as when nobody picked a type. 007 is text: a number would
// lose its zeros.
export function paramType(value) {
  if (value === null) return 'null'
  if (typeof value === 'boolean') return 'bool'
  return NUMBER.test(String(value ?? '').trim()) ? 'number' : 'text'
}

const ESCAPES = { '\\': '\\\\', '"': '\\"', '\n': '\\n', '\r': '\\r', '\t': '\\t' }

function quote(s, engine) {
  // In a Valkey command a backslash gives the character after it, and a line end is itself.
  if (engine === 'valkey') return `"${String(s).replace(/[\\"]/g, '\\$&')}"`
  // eslint-disable-next-line no-control-regex
  if (engine === 'mongodb') return `"${String(s).replace(/[\\"\u0000-\u001f]/g, (c) => ESCAPES[c] || `\\x${c.charCodeAt(0).toString(16).padStart(2, '0')}`)}"`
  const doubled = String(s).replace(/'/g, "''")
  // PostgreSQL reads a backslash as itself. The others escape with it, and doubling it there is
  // also what keeps a quote from being escaped by the value.
  return `'${engine === 'postgres' ? doubled : doubled.replace(/\\/g, '\\\\')}'`
}

// numberText is a number as the engine reads it. A plain one in MongoDB's text is a double, which
// has no room for a long id.
function numberText(t, engine) {
  if (engine !== 'mongodb' || !/^-?\d+$/.test(t)) return t
  const n = BigInt(t)
  return (n > 9007199254740991n || n < -9007199254740991n) && n < 2n ** 63n && n >= -(2n ** 63n) ? `NumberLong("${t}")` : t
}

// paramLiteral is a value as it is written in. bare: MongoDB's list goes in without its brackets,
// as it stands between two already.
export function paramLiteral(value, type, engine, bare = false) {
  const t = type || paramType(value)
  const text = String(value ?? '')
  const mongo = engine === 'mongodb'
  const valkey = engine === 'valkey'
  if (t === 'null') return valkey ? '""' : mongo ? 'null' : 'NULL'
  if (t === 'bool') { const on = /^(true|t|1|yes|on)$/i.test(text.trim()); return mongo || valkey ? String(on) : on ? 'TRUE' : 'FALSE' }
  if (t === 'number' && NUMBER.test(text.trim())) return numberText(text.trim(), engine)
  if (t === 'list') {
    const items = text.split(',').map((x) => x.trim()).filter(Boolean)
      .map((x) => (/^'.*'$|^".*"$/.test(x) ? quote(x.slice(1, -1), engine) : paramLiteral(x, '', engine)))
    if (mongo) return bare ? items.join(', ') : `[${items.join(', ')}]`
    if (valkey) return items.join(' ')
    return items.length ? items.join(', ') : 'NULL'
  }
  return quote(text, engine)
}

// fill does the work, and keeps where each piece came from so that an error's position in the text
// that ran can be shown in the text that was typed.
function fill(sql, values, { engine, types } = {}) {
  let out = ''
  let at = 0
  const pieces = []
  for (const p of found(sql, engine)) {
    const v = (values || {})[p.name]
    if (v === undefined && !((types || {})[p.name] === 'null')) continue
    out += sql.slice(at, p.s)
    let lit = paramLiteral(v, (types || {})[p.name], engine, /\[\s*$/.test(sql.slice(0, p.s)) && /^\s*\]/.test(sql.slice(p.e)))
    if (lit[0] === '-' && out.endsWith('-')) lit = ` ${lit}` // "--" would start a comment
    pieces.push({ from: out.length, to: out.length + lit.length, src: p.s, len: p.e - p.s })
    out += lit
    at = p.e
  }
  return { text: out + sql.slice(at), pieces }
}

// applyParams is the statement with its values in place. A parameter without a value stays.
export const applyParams = (sql, values, opts) => fill(sql || '', values, opts).text

// paramOffset turns an offset in applyParams' text back into one in the statement.
export function paramOffset(sql, values, opts, at) {
  let shift = 0
  for (const p of fill(sql || '', values, opts).pieces) {
    if (at < p.from) break
    if (at < p.to) return p.src
    shift = (p.src + p.len) - p.to
  }
  return at + shift
}

export const missingParams = (sql, values, types, engine) => paramsIn(sql, engine)
  .filter((n) => (values || {})[n] === undefined && (types || {})[n] !== 'null')
