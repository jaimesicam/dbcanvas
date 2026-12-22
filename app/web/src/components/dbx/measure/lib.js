// The requests and the plain logic of measuring: which rows of a watched result changed and how
// fast, and which steps of two plans differ. No React here, so it can be checked off-browser.

import { request, cellNumber, cellText, isNull, splitStatements } from '../../../lib/dbxApi.js'
import { parseExplain } from '../../../lib/scratch/explain.js'
import { mongoText } from '../../../lib/dbxMongo.js'
import { mongoStatements } from '../../../lib/dbxTokens.js'
import { applyParams, missingParams } from '../../../lib/dbxParams.js'
import { tabSession } from '../../../lib/dbxSession.js'

const post = (path) => (body) => request('POST', `/api/dbexplorer/${path}`, body)
export const measureApi = {
  repeat: post('repeat'),
  sample: post('sample'),
  touch: post('touch'),
  tryIt: post('try'),
  measurePlan: post('plan/measure'),
  knew: post('plan/knew'),
  indexSuggest: post('index/suggest'),
  indexTry: post('index/try'),
  indexKeep: post('index/keep'),
  indexDrop: post('index/drop'),
  behind: post('plan/behind'),
  hint: post('plan/hint'),
  tx: (id, action) => request('POST', `/api/dbexplorer/sessions/${id}/tx`, { action }),
  holding: (id) => request('GET', `/api/dbexplorer/sessions/${id}/holding`),
}

// textOf is what the tab would run: MongoDB's shell text, or what its builder writes.
const textOf = (tab, conn) => (conn?.engine === 'mongodb' ? (tab.command || '').trim() || (tab.mongo?.collection ? mongoText(tab.mongo) : '')
  : conn?.engine === 'valkey' ? tab.command : tab.sql) || ''

// submission is the tab's statement as a request, the same shape the page's own Run sends.
export function submission(tab, conn, sql) {
  const req = {
    connectionId: tab.connectionId, database: tab.database, schema: tab.schema, limit: Number(tab.limit) || 500,
    allowWrites: !!(tab.armed && conn && conn.unlockable), ...(tab.runAs ? { runAs: tab.runAs } : {}),
  }
  req[conn?.engine === 'mongodb' || conn?.engine === 'valkey' ? 'command' : 'sql'] = applyParams(sql || textOf(tab, conn), tab.params, { engine: conn?.engine, types: tab.paramTypes })
  return req
}

// hasStatement: there is something to run in this tab.
export const hasStatement = (tab, conn) => !!textOf(tab, conn).trim()

// sessionOf returns the id of the tab's held connection, opening one when it has none, as the
// page's Run does. "" where none can be held: the call then uses a connection of its own.
export async function sessionOf(tab, conn, patch) {
  const d = await tabSession({ ...tab, armed: !!(tab.armed && conn?.unlockable) }, patch)
  if (d.error) throw new Error(d.error.display || d.error.message)
  return d.session ? d.session.id : ''
}

// hasNoValue names the :name parameters that were given none yet, null when all have one.
export function hasNoValue(tab, conn, sql) {
  const none = missingParams(sql || textOf(tab, conn), tab.params, tab.paramTypes, conn?.engine)
  return none.length ? none : null
}

// call sends one of the requests above for a tab: on its session, as a run the bar's Cancel can
// end, and with the session's new state put back on the tab. It throws the database's message.
export async function call(fn, { tab, conn, patch, sql, extra, quiet }) {
  const queryId = `m-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
  const none = hasNoValue(tab, conn, sql)
  if (none) throw new Error(`Give ${none.map((n) => `:${n}`).join(', ')} a value first, under Parameters.`)
  if (!quiet) patch({ running: true, runningSince: Date.now(), runningSql: sql || textOf(tab, conn), queryId, sessionEnded: '' })
  try {
    const sessionId = await sessionOf(tab, conn, patch)
    const d = await fn({ ...submission(tab, conn, sql), ...(sessionId ? { sessionId } : {}), queryId, ...extra })
    if (d.session || d.sessionEnded) patch(d.sessionEnded ? { session: null, sessionEnded: d.session?.closed || d.error?.message || 'it ended' } : { session: d.session })
    if (d.error) throw Object.assign(new Error(d.error.display || d.error.message), { code: d.error.code, data: d })
    return d
  } finally {
    if (!quiet) patch({ running: false, queryId: '' })
  }
}

// writeVerb is the verb of a statement that Try it takes, or "". One statement only.
export function writeVerb(sql, engine) {
  const text = String(sql || '')
  if (splitStatements(text, engine).length !== 1) return ''
  const m = /^(?:\s|--[^\n]*(?:\n|$)|\/\*[\s\S]*?\*\/)*(INSERT|UPDATE|DELETE|REPLACE)\b/i.exec(text)
  return m ? m[1].toUpperCase() : ''
}

const MONGO_WRITE = /\.\s*(insertOne|insertMany|updateOne|updateMany|replaceOne|deleteOne|deleteMany|findOneAndUpdate|findOneAndReplace|findOneAndDelete|insert|update|remove)\s*\(/

// writeOf is writeVerb for any engine that has a transaction to try a write in.
export function writeOf(tab, conn) {
  if (conn?.engine === 'mysql' || conn?.engine === 'postgres') return writeVerb(tab.sql, conn.engine)
  if (conn?.engine !== 'mongodb') return ''
  const text = textOf(tab, conn)
  if (mongoStatements(text).length !== 1) return ''
  const m = MONGO_WRITE.exec(text)
  return m ? m[1] : ''
}

// ------------------------------------------------------------------ watch

export const WATCH_KEEP = 60 // samples kept per cell

const flat = (v, path, out) => {
  if (v && typeof v === 'object' && !Array.isArray(v)) {
    const k = Object.keys(v)
    if (k.length === 1 && k[0].startsWith('$')) out.push([path, v[k[0]]]) // {"$numberLong": "5"}
    else for (const x of k) flat(v[x], path ? `${path}.${x}` : x, out)
  } else out.push([path, Array.isArray(v) ? JSON.stringify(v) : v])
}

// watchTable shapes a result for watching. One document (serverStatus) becomes a line per field.
export function watchTable(res) {
  const set = (res?.sets || []).find((s) => (s.columns || []).length || (s.documents || []).length)
  if (!set) return { columns: [], rows: [] }
  if ((set.documents || []).length === 1) {
    const rows = []
    flat(set.documents[0], '', rows)
    return { columns: ['field', 'value'], rows }
  }
  return { columns: (set.columns || []).map((c) => c.name), rows: set.rows || [] }
}

// watchKey picks what a row is told apart by from one reading to the next: the first column whose
// values are all different, text before numbers since a number is what moves. -1 is the position.
export function watchKey({ columns, rows }) {
  if (rows.length < 2) return -1
  const unique = (i) => new Set(rows.map((r) => cellText(r[i]))).size === rows.length
  const text = (i) => rows.some((r) => !isNull(r[i]) && cellNumber(r[i]) === null)
  const at = columns.map((_, i) => i).filter(unique)
  const byText = at.find(text)
  return byText !== undefined ? byText : at.length ? at[0] : -1
}

// watchStep folds one more reading into the state: { columns, key, rows: [{ id, cells: [{ value,
// num, rate, hist, changed }], changed, moved }], at, n }. rate is per second, null when unknown.
export function watchStep(prev, table, at) {
  const same = prev && prev.columns.join('\u0000') === table.columns.join('\u0000')
  const key = table.keys ? -1 : same ? prev.key : watchKey(table) // keys: the caller knows what a row is
  const old = new Map(same ? prev.rows.map((r) => [r.id, r]) : [])
  const secs = same ? (at - prev.at) / 1000 : 0
  const rows = table.rows.map((r, i) => {
    const id = table.keys ? table.keys[i] : key < 0 ? `#${i}` : cellText(r[key])
    const was = old.get(id)
    const cells = r.map((v, c) => {
      const num = c === key ? null : cellNumber(v)
      const w = was?.cells[c]
      const changed = !!w && cellText(w.value) !== cellText(v)
      return {
        value: v, num, changed, moved: changed || !!w?.moved,
        rate: w && num !== null && w.num !== null && secs > 0 ? (num - w.num) / secs : null,
        hist: num === null ? [] : [...(w?.hist || []), num].slice(-WATCH_KEEP),
      }
    })
    const changed = cells.some((c) => c.changed) || (!!same && !was)
    return { id, cells, changed, moved: changed || !!was?.moved }
  })
  return { columns: table.columns, key, rows, at, n: (same ? prev.n : 0) + 1 }
}

export function fmtRate(v) {
  if (v === null || v === undefined) return ''
  const a = Math.abs(v)
  const s = a >= 100 || Number.isInteger(v) ? Math.round(v).toLocaleString('en-US') : v.toFixed(a >= 1 ? 1 : 2)
  return `${v > 0 ? '+' : ''}${s}/s`
}

// ------------------------------------------------------------------ plans

// planOf is a plan result set as the text the plan reader takes.
export function planOf(set) {
  if (!set) return ''
  if (set.payload) return typeof set.payload === 'string' ? set.payload : JSON.stringify(set.payload)
  const rows = set.rows || []
  if (rows.length === 1 && rows[0].length === 1) return String(rows[0][0] ?? '')
  if ((set.columns || []).length === 1) return rows.map((r) => String(r[0] ?? '')).join('\n')
  const line = (r) => `| ${r.map((v) => (v == null ? 'NULL' : String(v).replace(/\|/g, '/'))).join(' | ')} |`
  return [line((set.columns || []).map((c) => c.name)), ...rows.map(line)].join('\n')
}

// bareStatement is the statement a plan is of, without the EXPLAIN in front of it.
export const bareStatement = (s) => String(s || '').trim().replace(/\.explain\(\s*(?:"\w*"|'\w*')?\s*\)\s*;?$/, '').replace(/^(EXPLAIN|ANALYZE)\b\s*(\([^)]*\)\s*)?((ANALYZE|VERBOSE|FORMAT\s*=\s*\w+)\s+)*/i, '')

export const planMeasured = (parsed) => !!parsed && !parsed.error && parsed.nodes.some((n) => n.rowsAct !== null || n.neverExecuted)

const OFF = 10
const far = (a, b) => a !== null && b !== null && Math.max(a, b) >= 100 && Math.max(a, b) / Math.max(1, Math.min(a, b)) >= OFF

// differences says how two steps that stand for the same thing differ.
function differences(a, b) {
  const out = []
  if (a.type !== b.type) out.push('how')
  if ((a.index || '') !== (b.index || '')) out.push('index')
  if (far(a.rowsEst, b.rowsEst)) out.push('expected rows')
  if (far(a.rowsAct, b.rowsAct)) out.push('rows found')
  return out
}

// comparePlans lines two plans up. Steps are paired by the table they read, or by what they do when
// they read none, in the order they come: { rows: [{ a, b, diff: [] }], changed } or { error }.
export function comparePlans(aText, bText) {
  const A = parseExplain(aText)
  const B = parseExplain(bText)
  if (A.error || B.error) return { error: `One of the plans cannot be read: ${A.error || B.error}`, A, B }
  // A query block is a frame of one format and says nothing about the steps.
  const steps = (p) => p.nodes.filter((n) => n.type !== 'Query block' || p.nodes.length === 1)
  const a = steps(A)
  const b = steps(B)
  const key = (n) => (n.relation ? `@${n.relation.replace(/["`]/g, '').split('.').pop()}` : n.type.toLowerCase())
  const lcs = Array.from({ length: a.length + 1 }, () => new Array(b.length + 1).fill(0))
  for (let i = a.length - 1; i >= 0; i -= 1) {
    for (let j = b.length - 1; j >= 0; j -= 1) {
      lcs[i][j] = key(a[i]) === key(b[j]) ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1])
    }
  }
  const rows = []
  let i = 0
  let j = 0
  while (i < a.length || j < b.length) {
    if (i < a.length && j < b.length && key(a[i]) === key(b[j])) {
      rows.push({ a: a[i], b: b[j], diff: differences(a[i], b[j]) })
      i += 1; j += 1
    } else if (j >= b.length || (i < a.length && lcs[i + 1][j] >= lcs[i][j + 1])) {
      rows.push({ a: a[i], b: null, diff: ['only here'] }); i += 1
    } else {
      rows.push({ a: null, b: b[j], diff: ['only here'] }); j += 1
    }
  }
  return { rows, changed: rows.filter((r) => r.diff.length).length, A, B }
}

// rejectedPlans are the plans MongoDB weighed and did not take, each as a plan the reader takes.
// A pipeline has them under its $cursor, a sharded one under each shard.
export function rejectedPlans(text) {
  let doc
  try { doc = JSON.parse(text) } catch { return [] }
  const out = []
  const walk = (v) => {
    if (!v || typeof v !== 'object') return
    if (Array.isArray(v.rejectedPlans)) {
      for (const p of v.rejectedPlans) out.push(JSON.stringify({ queryPlanner: { namespace: v.namespace, winningPlan: p.queryPlan || p } }))
    }
    for (const [k, x] of Object.entries(v)) if (k !== 'rejectedPlans' && k !== 'winningPlan') walk(x)
    const shards = v.winningPlan?.shards
    if (Array.isArray(shards)) shards.forEach(walk)
  }
  walk(doc)
  return out
}

// cachedPlan is a plan cache entry's plan in the same form, or '' where it is kept in a form that
// has no steps to show (the slot-based one without its query plan).
export function cachedPlan(entry) {
  const p = entry?.cachedPlan?.queryPlan || entry?.cachedPlan
  return p && p.stage ? JSON.stringify({ queryPlanner: { winningPlan: p } }) : ''
}

export function ageText(s) {
  if (s === null || s === undefined || s < 0) return ''
  const [n, unit] = s < 90 ? [s, 'second'] : s < 5400 ? [s / 60, 'minute'] : s < 129600 ? [s / 3600, 'hour'] : [s / 86400, 'day']
  const r = Math.round(n)
  return `${r} ${unit}${r === 1 ? '' : 's'} ago`
}
