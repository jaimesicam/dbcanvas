// :name parameters in a statement. paramsIn finds them, applyParams writes their values in as
// literals, quoted by type. Nothing inside a string, a comment, a quoted name or a ::cast is one
// (lib/dbxTokens.js decides). The Query Runner hand-off uses the same two.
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

const NUMBER = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/

// paramType is what a value is read as when nobody picked a type. 007 is text: a number would
// lose its zeros.
export function paramType(value) {
  if (value === null) return 'null'
  if (typeof value === 'boolean') return 'bool'
  return NUMBER.test(String(value ?? '').trim()) ? 'number' : 'text'
}

function quote(s, engine) {
  const doubled = String(s).replace(/'/g, "''")
  // PostgreSQL reads a backslash as itself. The others escape with it, and doubling it there is
  // also what keeps a quote from being escaped by the value.
  return `'${engine === 'postgres' ? doubled : doubled.replace(/\\/g, '\\\\')}'`
}

export function paramLiteral(value, type, engine) {
  const t = type || paramType(value)
  const text = String(value ?? '')
  if (t === 'null') return 'NULL'
  if (t === 'bool') return /^(true|t|1|yes|on)$/i.test(text.trim()) ? 'TRUE' : 'FALSE'
  if (t === 'number' && NUMBER.test(text.trim())) return text.trim()
  if (t === 'list') {
    const items = text.split(',').map((x) => x.trim()).filter(Boolean)
      .map((x) => (/^'.*'$|^".*"$/.test(x) ? quote(x.slice(1, -1), engine) : paramLiteral(x, '', engine)))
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
    let lit = paramLiteral(v, (types || {})[p.name], engine)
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
