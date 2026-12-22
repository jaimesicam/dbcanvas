// Database Explorer — editing a value that is not text: bytes, bits and shapes. A changed one is
// staged in the form the server reads (dexDecodeValue in dbexplorer_edit.go): {__dbx: 'binary'} and
// {__dbx: 'wkt'}.
import { isBinary, isNull } from './dbxApi.js'

export const FILE_MAX = 8 << 20 // a file larger than this does not belong in a cell

export const isWKT = (v) => !!v && typeof v === 'object' && v.__dbx === 'wkt'
export const REMOVED = { __dbx: 'removed' } // a MongoDB field that is to go
export const isRemoved = (v) => !!v && typeof v === 'object' && v.__dbx === 'removed'

export function bytesOf(v) {
  const s = atob((v && v.b64) || '')
  return Uint8Array.from(s, (c) => c.charCodeAt(0))
}
const hexOf = (bytes) => Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')

// binaryOf is bytes as a cell holds them.
export function binaryOf(bytes) {
  let s = ''
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000))
  return { __dbx: 'binary', b64: btoa(s), len: bytes.length, hex: hexOf(bytes.subarray(0, 32)) }
}

// sameValue compares two staged values: text, NULL, bytes or a shape.
export function sameValue(a, b) {
  if (isBinary(a) && isBinary(b)) return a.b64 === b.b64
  if (a && b && typeof a === 'object' && typeof b === 'object') return JSON.stringify(a) === JSON.stringify(b)
  return a === b
}

// editKind is how a cell is edited, from its column's type and what it holds now.
export function editKind(type, engine, value) {
  const t = String(type || '').trim().toLowerCase()
  if (engine === 'mysql' && /^(geometry|point|linestring|polygon|multi\w+|geom(etry)?collection)\b/.test(t)) return 'wkt'
  if (engine === 'postgres' && /^(\w+\.)?"?(geometry|geography)\b/.test(t)) return 'wkt'
  if (engine === 'mysql' && /^bit\b/.test(t)) return 'bits'
  if (/^(\w*blob|(var)?binary|bytea)\b/.test(t) || isBinary(value)) return 'hex'
  return 'text'
}

// parseHex reads bytes typed as hex, with or without 0x or \x and spaces.
export function parseHex(text) {
  const t = String(text).replace(/\s+/g, '').replace(/^(0x|\\x)/i, '')
  const at = t.search(/[^0-9a-f]/i)
  if (at >= 0) return { error: `"${t[at]}" is not a hexadecimal digit.` }
  if (t.length % 2) return { error: 'Two digits make a byte, and one is missing.' }
  return { value: binaryOf(Uint8Array.from(t.match(/../g) || [], (h) => parseInt(h, 16))) }
}
export const hexText = (v) => (isBinary(v) ? (hexOf(bytesOf(v)).match(/.{1,32}/g) || []).join('\n') : '')

const bitWidth = (type) => Number((/\((\d+)\)/.exec(type || '') || [])[1]) || 1
export function bitsText(v, type) {
  if (!isBinary(v)) return ''
  return Array.from(bytesOf(v), (b) => b.toString(2).padStart(8, '0')).join('').slice(-bitWidth(type)).padStart(bitWidth(type), '0')
}
// parseBits reads the digits of a BIT(n) value, the last one the lowest.
export function parseBits(text, type) {
  const t = String(text).replace(/\s+/g, '').replace(/^b?'?([^']*)'?$/i, '$1')
  const n = bitWidth(type)
  if (!/^[01]+$/.test(t)) return { error: 'Type the bits as 0 and 1.' }
  if (t.replace(/^0+/, '').length > n) return { error: `The column holds ${n} ${n === 1 ? 'bit' : 'bits'}.` }
  const p = t.replace(/^0+/, '').padStart(Math.ceil(n / 8) * 8, '0')
  return { value: binaryOf(Uint8Array.from(p.match(/.{8}/g), (b) => parseInt(b, 2))) }
}

// parseWKT checks a shape's text far enough to catch a slip: the server reads it for good.
export function parseWKT(text, srid) {
  const t = String(text).trim().replace(/^SRID=\d+;/i, '')
  if (!/^(POINT|LINESTRING|POLYGON|MULTIPOINT|MULTILINESTRING|MULTIPOLYGON|GEOMETRYCOLLECTION)\s*(Z|M|ZM)?\s*(\(|EMPTY\b)/i.test(t)) return { error: 'Write the shape as text, such as POINT(1 2) or POLYGON((0 0, 1 0, 1 1, 0 0)).' }
  let open = 0
  for (const c of t) { if (c === '(') open += 1; if (c === ')') open -= 1; if (open < 0) break }
  if (open !== 0) return { error: 'The brackets do not match.' }
  const n = String(srid ?? '').trim()
  if (n && !/^\d+$/.test(n)) return { error: 'An SRID is a number, such as 4326.' }
  return { value: { __dbx: 'wkt', text: t, srid: Number(n) || 0 } }
}

// ------------------------------------------------------------------ Valkey keys

// A staged change of a key has the shape of any other: identity names the element, values holds
// what is new. valkeyChange is what is sent for it (dexvkstage.go).
export const keyType = (detail) => (((detail && detail.props) || []).find((p) => p.label === 'Type') || {}).value || ''

// The columns of each type that can be changed in place, and those that name an element.
export const KEY_EDIT = {
  string: { edit: ['value'], id: [], add: [] },
  hash: { edit: ['value'], id: ['field'], add: ['field', 'value'] },
  list: { edit: ['value'], id: ['index', 'value'], add: ['value'] },
  set: { edit: ['member'], id: ['member'], add: ['member'] },
  zset: { edit: ['score'], id: ['member'], add: ['member', 'score'] },
  stream: { edit: [], id: ['id'], add: ['field', 'value'] },
}
const s = (v) => (isNull(v) ? '' : String(v))

export function valkeyChange(type, x) {
  const id = x.identity || {}
  const v = x.values || {}
  const c = { op: x.op, keyType: type }
  if (x.op === 'ttl') return { ...c, ttl: x.ttl }
  if (x.op === 'drop') return c
  if (x.op === 'insert') return { ...c, field: s(v.field), value: s(v.value), member: s(v.member), score: s(v.score) }
  switch (type) {
    case 'hash': return { ...c, field: s(id.field), value: s(v.value) }
    case 'list': return { ...c, index: Number(id.index), was: s(id.value), value: s(v.value) }
    case 'set': return { ...c, member: x.op === 'delete' ? s(id.member) : s(v.member), was: s(id.member) }
    case 'zset': return { ...c, member: s(id.member), score: s(v.score) }
    case 'stream': return { ...c, member: s(id.id) }
    default: return { ...c, value: s(v.value) }
  }
}

// mongoChange is what is sent for a staged change of a document (dexdoc.go).
export function mongoChange(x) {
  if (x.op === 'insert') return { op: 'insert', text: x.text }
  if (x.op === 'delete') return { op: 'delete', identity: x.identity }
  if (x.text !== undefined) return { op: 'update', identity: x.identity, text: x.text, was: x.wasText }
  const values = {}
  const unset = []
  for (const [k, v] of Object.entries(x.values)) { if (isRemoved(v)) unset.push(k); else values[k] = v }
  return { op: 'update', identity: x.identity, values, unset }
}
