// A statement another tool holds, as a Database Explorer tab: Log Summary, Stalk Summary, Core dump,
// Packets, MongoDB Diagnosis, a node's Activity and Investigations all come through here, so that
// the same thing is said about each. components/dbx/OpenInExplorer.jsx is the button; the payload is
// dex-open, version 1 (lib/dbxLoop.js), with
//   { from, name, engine, values, types }
// where from names the tool, name the server as that tool knew it, engine what the statement is for,
// and values the ones of its :name parameters. Without stackId and nodeId, or when that server is not
// running, the tab asks which server to use. Nothing here runs a statement.
import { tokenize } from './dbxTokens.js'
import { mongoText } from './dbxMongo.js'

export const OPENS = ['mysql', 'postgres', 'mongodb', 'valkey']
export const PRODUCT = { mysql: 'MySQL', postgres: 'PostgreSQL', mongodb: 'MongoDB', valkey: 'Valkey' }

// familyOf is the Explorer's word for an engine or a product of one.
export function familyOf(engine) {
  const e = String(engine || '').toLowerCase()
  if (OPENS.includes(e)) return e
  if (/^(pxc|ps|mariadb|innodb|galera|percona server)/.test(e)) return 'mysql'
  if (/^(pg|patroni|repmgr|spock)/.test(e)) return 'postgres'
  if (/^(psm|mongo)/.test(e)) return 'mongodb'
  return /^(valkey|redis)/.test(e) ? 'valkey' : ''
}

// untagged takes out the comment that DBCanvas puts on its own statements, which another tool sees
// as part of them.
export const untagged = (text) => String(text || '').replace(/\s*\/\*\s*dbcanvas-[\w-]+\s*\*\/\s*/g, ' ').trim()

// ---- what a statement lacks ----

const CUT = /(?:…|\.\.\.)\s*$/
const MASKED = /\*{6,}|<masked>|<redacted>/i
const bytes = (s) => (typeof TextEncoder === 'undefined' ? s.length : new TextEncoder().encode(s).length)

// cutOf says whether a text stops before its end. Servers keep 1,024 bytes of a statement unless
// told otherwise (track_activity_query_size, performance_schema_max_sql_text_length), and say so
// with dots or not at all; a node's Activity reads 4,000 characters of one, and 1,500 of a digest.
export function cutOf(text, engine) {
  const t = String(text || '').trim()
  if (CUT.test(t)) return 'sure'
  const n = bytes(t)
  return ['mysql', 'postgres'].includes(engine) && (n === 1023 || n === 1024 || t.length === 1500 || t.length === 4000) ? 'maybe' : ''
}

// asParams makes the placeholders of a prepared or normalized statement (?, $1, and the (...) a
// digest shortens a list to) into the Explorer's :name parameters, which ask for a value.
export function asParams(text, engine, list = []) {
  if (engine !== 'mysql' && engine !== 'postgres') return { text, names: [], values: {}, types: {} }
  const toks = tokenize(text, engine)
  const taken = new Set(toks.filter((k) => k.t === 'param').map((k) => text.slice(k.s + 1, k.e)))
  const values = {}
  const types = {}
  const names = []
  const bySlot = {}
  let out = ''
  let at = 0
  let seen = 0
  const put = (k, end, slot, isList) => {
    let name = bySlot[slot]
    if (!name) {
      for (let n = slot; !name || taken.has(name); n += 100) name = `p${n}`
      bySlot[slot] = name
      names.push(name)
      const v = list[slot - 1]
      if (isList) types[name] = 'list'
      else if (v && v.type === 'null') { values[name] = null; types[name] = 'null' } else if (v && v.value != null) { values[name] = v.value; types[name] = v.type === 'number' ? 'number' : 'text' }
    }
    out += `${text.slice(at, k.s)}:${name}`
    at = end
  }
  toks.forEach((k, i) => {
    const t = text.slice(k.s, k.e)
    if (engine === 'mysql' && k.t === 'op' && t === '?') { seen += 1; put(k, k.e, seen) }
    else if (engine === 'postgres' && k.t === 'word' && /^\$\d{1,5}$/.test(t)) put(k, k.e, Number(t.slice(1)))
    else if (t === '.' && text.slice(k.s, k.s + 3) === '...' && text[k.s - 1] === '(' && text[k.s + 3] === ')' && toks[i - 1] && toks[i - 1].e === k.s) { seen += 1; put(k, k.s + 3, 900 + seen, true) }
  })
  return { text: out + text.slice(at), names, values, types }
}

// ---- MongoDB ----

// What a driver or a member adds to a command, and what only says how it was answered.
const DRIVER = new Set(['$db', 'lsid', '$clusterTime', '$configTime', '$topologyTime', 'txnNumber', 'autocommit', 'startTransaction', '$readPreference',
  '$audit', '$client', '$replData', '$oplogQueryData', 'apiVersion', 'apiStrict', 'apiDeprecationErrors', 'shardVersion', 'databaseVersion',
  'mayBypassWriteBlocking', 'maxTimeMSOpOnly', 'clientOperationKey', 'cursor', 'batchSize', 'singleBatch', 'fromMongos', 'fromRouter', 'needsMerge'])

// readJSON keeps whole numbers a browser would round: they become NumberLong again.
function readJSON(text) {
  return JSON.parse(text.replace(/"(?:[^"\\]|\\.)*"|(?<![\d.])-?\d{16,}(?![\d.eE])/g, (m) => (m[0] === '"' ? m : `{"$numberLong":"${m}"}`)))
}

const KEY = /^[A-Za-z_$][\w$]*$/

// shellValue writes a value of extended JSON as the shell does.
export function shellValue(v) {
  if (Array.isArray(v)) return `[${v.map(shellValue).join(', ')}]`
  if (!v || typeof v !== 'object') return JSON.stringify(v)
  const ks = Object.keys(v)
  const one = ks.length === 1 ? v[ks[0]] : undefined
  switch (one === undefined ? '' : ks[0]) {
    case '$oid': return `ObjectId(${JSON.stringify(one)})`
    case '$numberInt': case '$numberDouble': return /^-?[\d.eE+-]+$/.test(one) ? String(one) : JSON.stringify(v)
    case '$numberLong': return Number.isSafeInteger(Number(one)) ? String(one) : `NumberLong(${JSON.stringify(String(one))})`
    case '$numberDecimal': return `NumberDecimal(${JSON.stringify(String(one))})`
    case '$date': {
      const ms = one && typeof one === 'object' ? Number(one.$numberLong) : null
      if (ms !== null && !(Math.abs(ms) < 8.64e15)) return JSON.stringify(v)
      return `ISODate(${JSON.stringify(ms === null ? one : new Date(ms).toISOString())})`
    }
    default:
  }
  // The other $ forms ($binary, $timestamp) are read as they are, with their keys quoted.
  return ks.length ? `{ ${ks.map((k) => `${KEY.test(k) ? k : JSON.stringify(k)}: ${shellValue(v[k])}`).join(', ')} }` : '{}'
}

// mongoStatement is a command document as shell text. A log's sample has lost the order of its keys
// and the collection's place, so op and ns say what it is; a command as sent names both itself.
export function mongoStatement(json, { op = '', ns = '', database = '' } = {}) {
  const dot = ns.indexOf('.')
  const db = database || (dot > 0 ? ns.slice(0, dot) : '')
  let c
  try { c = readJSON(json) } catch { return { text: String(json || '').trim(), database: db, broken: true } }
  if (!c || typeof c !== 'object') return { text: '', database: db }
  // A getMore is recorded with the command that opened its cursor.
  const name = (op.startsWith('getMore:') ? op.slice(8) : op) || Object.keys(c)[0] || ''
  const own = typeof c[name] === 'string' && name !== 'key' ? c[name] : ''
  const coll = own || (dot > 0 ? ns.slice(dot + 1) : '')
  const rest = Object.fromEntries(Object.entries(c).filter(([k]) => k !== name && !DRIVER.has(k)))
  const out = { text: '', database: db || c.$db || '' }
  const arg = (k) => (rest[k] === undefined ? '' : shellValue(rest[k]))
  const only = (...ks) => Object.keys(rest).every((k) => ks.includes(k) || ['comment', 'maxTimeMS', 'readConcern'].includes(k))
  if (name === 'getMore') return out
  if (name === 'find' && coll && only('filter', 'projection', 'sort', 'skip', 'limit')) {
    out.text = mongoText({ collection: coll, filter: arg('filter'), projection: arg('projection'), sort: arg('sort'), skip: rest.skip })
    const n = Number(rest.limit && rest.limit.$numberInt ? rest.limit.$numberInt : rest.limit)
    if (n > 0) out.text += `.limit(${n})`
  } else if (name === 'aggregate' && coll && rest.pipeline && only('pipeline')) out.text = mongoText({ operation: 'aggregate', collection: coll, pipeline: arg('pipeline') })
  else if (name === 'count' && coll && only('query')) out.text = mongoText({ operation: 'count', collection: coll, filter: arg('query') })
  else if (name === 'distinct' && coll && only('key', 'query')) out.text = mongoText({ operation: 'distinct', collection: coll, field: rest.key, filter: arg('query') })
  else {
    // The log writes one update or delete of a batch by itself, as {q, u}.
    let cmd = { [name]: coll || c[name] || 1, ...rest }
    if (name === 'update' && rest.q) { const { q, u, multi, upsert, ...x } = rest; cmd = { update: coll, updates: [Object.fromEntries(Object.entries({ q, u, multi, upsert }).filter(([, y]) => y !== undefined))], ...x } }
    if ((name === 'remove' || name === 'delete') && rest.q) { const { q, limit, ...x } = rest; cmd = { delete: coll, deletes: [{ q, limit: limit ?? 0 }], ...x } }
    if (name === 'insert' && !rest.documents) return out // the log leaves the documents out
    out.text = `db.runCommand(${shellValue(cmd)})`
  }
  return out
}

// ---- the payload ----

const list = (names) => names.map((n) => `:${n}`).join(', ')

// evidenceTab is the statement as dex-open, or null when there is none to open. e:
//   from, engine, text, database, stackId, nodeId, name, title, note
//   params   the values it was sent with, in order: [{value, type}]
//   cut, masked, binary   what the source already knows is missing
export function evidenceTab(e) {
  const engine = familyOf(e.engine)
  let text = String(e.text || '').trim()
  let database = e.database || ''
  if (!engine || !text) return null
  if (engine !== 'mongodb' && !/[A-Za-z]/.test(text)) return null
  text = untagged(text)
  let cut = e.cut ? 'sure' : cutOf(text, engine)
  const masked = e.masked || MASKED.test(text)
  if (engine === 'mongodb' && (e.op || text.startsWith('{'))) {
    const m = mongoStatement(text, { op: e.op || '', ns: e.ns || '', database })
    text = m.text
    database = m.database
    if (m.broken) cut = cut || 'sure'
  }
  if (!text) return null
  const p = asParams(text, engine, e.params)
  const without = p.names.filter((n) => p.values[n] === undefined && p.types[n] !== 'null')
  const notes = [
    e.note,
    cut === 'sure' && 'The text is cut: its end is not in the source, so complete it before you run it.',
    cut === 'maybe' && 'The text may be cut: it is exactly as long as what is kept of a long statement.',
    masked && 'A password in it is masked. Type the value before you run it.',
    e.binary && 'It holds bytes that are not text, shown as \uFFFD.',
    p.names.length > without.length && `Its values are the ones it was sent with: ${list(p.names.filter((n) => !without.includes(n)).slice(0, 8))}.`,
    without.length > 0 && `The source does not have the ${without.length === 1 ? 'value' : 'values'} of ${list(without.slice(0, 8))}${without.length > 8 ? ' and more' : ''}. A run asks for ${without.length === 1 ? 'it' : 'them'}.`,
  ].filter(Boolean)
  return {
    v: 1, from: e.from || '', name: e.name || '', engine, stackId: e.stackId || 0, nodeId: e.nodeId || '', database,
    sql: p.text, setup: '', title: e.title || '', note: notes.join(' '),
    ...(p.names.length ? { values: p.values, types: p.types } : {}),
  }
}

// connsFor is the servers a statement could be opened on when its own is not there: those of its
// engine, the ones whose name is the source's first.
export function connsFor(conns, h) {
  const name = String(h?.name || '').toLowerCase()
  const like = (c) => (name && [c.label, String(c.label || '').split(' · ').pop()].some((l) => String(l || '').toLowerCase() === name) ? 0 : 1)
  return (conns || []).filter((c) => c.engine === h?.engine && c.policy !== 'pmm-internal').map((c, i) => [like(c), i, c])
    .sort((a, b) => a[0] - b[0] || a[1] - b[1]).map((x) => x[2])
}

// ---- statements inside a text ----

const END = /^(?:\*\*\*|---|RECORD LOCKS|TABLE LOCK|TRANSACTION |WE ROLL BACK|# (?:Time|User@Host|Query_time)|\d{4}-\d\d-\d\d[T ]\d\d:|\/usr\/|Tcp port|(?:DETAIL|HINT|CONTEXT|STATEMENT|LOCATION|QUERY): )/
const VERB = /^\s*(?:\/\*[\s\S]*?\*\/\s*)*\(?\s*(?:SELECT|INSERT|UPDATE|DELETE|REPLACE|WITH|MERGE|CALL|DO|LOAD|COPY|ALTER|CREATE|DROP|TRUNCATE|RENAME|ANALYZE|OPTIMIZE|VACUUM|REINDEX|CLUSTER|REFRESH|LOCK|SET|SHOW|GRANT|REVOKE|EXPLAIN|TABLE|VALUES|BEGIN|START\s+TRANSACTION|COMMIT|ROLLBACK|PREPARE|EXECUTE|HANDLER|FLUSH|KILL|USE|FETCH|DECLARE|CLOSE|SAVEPOINT|RELEASE|XA)\b/i

// rows takes a statement from line i on, up to where the text around it goes on.
function rows(lines, i) {
  const out = []
  for (let j = i; j < lines.length && out.length < 400; j += 1) {
    if (j > i && (END.test(lines[j]) || !lines[j].trim())) break
    out.push(lines[j])
  }
  return out.join('\n').trim()
}

// statementsIn finds the statements a piece of a log, a status or a capture holds: PostgreSQL's
// STATEMENT and slow-statement lines and its deadlock detail, InnoDB's transactions, the slow log,
// what a MySQL error names, a digest line of a pt-stalk reading, and MongoDB's log lines. Each is
// { text, engine, where, database, op, ns }.
export function statementsIn(source, engine = '') {
  const text = String(source || '').replace(/\r\n/g, '\n')
  const lines = text.split('\n')
  const eng = familyOf(engine)
  const out = []
  const seen = new Set()
  const add = (s) => {
    const t = String(s.text || '').trim().replace(/;\s*$/, '')
    if (!t || (['mysql', 'postgres'].includes(s.engine) && !VERB.test(t)) || /^(?:START_REPLICATION|IDENTIFY_SYSTEM)\b/i.test(t)) return
    if (!seen.has(t)) out.push({ where: '', database: '', ...s, text: t })
    seen.add(t)
  }
  let use = ''
  let product = '' // the engine a note named last, for the code blocks of an exported query
  let fenced = 0
  lines.forEach((line, i) => {
    if (i < fenced) return
    const f = /^(`{3,})(sql|js|javascript)?\s*$/.exec(line)
    if (f) {
      let j = i + 1
      while (j < lines.length && lines[j].trim() !== f[1]) j += 1
      fenced = j + 1
      if (product && f[2]) add({ engine: product, text: lines.slice(i + 1, j).join('\n'), where: 'a query' })
      return
    }
    // "Percona Server for MongoDB" is not MySQL.
    if (/\bPostgreSQL\b/.test(line)) product = 'postgres'
    else if (/\bMongoDB\b/.test(line)) product = 'mongodb'
    else if (/\b(?:MySQL|MariaDB|Percona Server|XtraDB)\b/.test(line)) product = 'mysql'
    if (line.includes('"msg":"Slow query"') || (eng === 'mongodb' && /^\s*\{.*"attr":/.test(line))) {
      try {
        const a = JSON.parse(line.slice(line.indexOf('{'))).attr || {}
        if (a.command) add({ engine: 'mongodb', text: JSON.stringify(a.originatingCommand || a.command), ns: a.ns || '', where: 'the slow operation', op: ['update', 'remove', 'insert'].includes(a.type) ? a.type : '' })
      } catch { /* a line cut short */ }
      return
    }
    let m
    if (eng !== 'mysql') {
      if ((m = /(?:^|\s)STATEMENT:\s+(.*)$/.exec(line))) add({ engine: 'postgres', where: 'the statement', text: rows([m[1], ...lines.slice(i + 1, i + 400)], 0) })
      if ((m = /duration: [\d.]+ ms\s+(?:statement|(?:parse|bind|execute) [^:]*): (.*)$/.exec(line))) add({ engine: 'postgres', where: 'the slow statement', text: rows([m[1], ...lines.slice(i + 1, i + 400)], 0) })
      if ((m = /(?:^|\s)Process (\d+): (.*)$/.exec(line))) add({ engine: 'postgres', where: `process ${m[1]} of the deadlock`, text: untilProcess(lines, i, m[2]) })
    }
    if (eng === 'postgres') return
    if ((m = /^MySQL thread id (\d+),.*query id \d+/.exec(line)) && lines[i + 1] !== undefined && !END.test(lines[i + 1])) add({ engine: 'mysql', where: `session ${m[1]}`, text: rows(lines, i + 1) })
    if (/\bDefault database: '/.test(line) && (m = /\bDefault database: '([^']*)'\. (?:Failing statement|Query|Statement): '([\s\S]*)$/.exec(lines.slice(i, i + 200).join('\n')))) {
      const body = m[2].split(/'(?:, Error_code|\s*(?:\n|$))/)[0]
      add({ engine: 'mysql', where: 'the statement that failed', database: m[1], text: body })
    }
    if ((m = /^\s*(?:Info|trx_query|blocking_query|waiting_query): (.+)$/i.exec(line)) && !/^NULL$/i.test(m[1].trim())) add({ engine: 'mysql', where: 'the session', text: m[1] })
    if ((m = /^use ([^;]+);$/i.exec(line))) use = m[1].replace(/`/g, '')
    if (/^# Query_time:/.test(line)) {
      let j = i + 1
      while (j < lines.length && (lines[j].startsWith('#') || /^(?:use [^;]+;|SET timestamp=\d+;)$/i.test(lines[j]))) {
        if ((m = /^use ([^;]+);$/i.exec(lines[j]))) use = m[1].replace(/`/g, '')
        j += 1
      }
      if (j < lines.length) add({ engine: 'mysql', where: `${/Query_time: ([\d.]+)/.exec(line)?.[1] || '?'} s`, database: use, text: rows(lines, j) })
    }
    if ((m = /^rows examined .*, executions /.exec(line)) && lines[i + 1]) add({ engine: 'mysql', where: 'the statement', text: lines.slice(i + 1).join('\n') })
  })
  return out
}

// A deadlock's statements stand one after another: each runs to the next Process line.
function untilProcess(lines, i, first) {
  const out = [first]
  for (let j = i + 1; j < lines.length && !/(?:^|\s)Process \d+(?::| waits )/.test(lines[j]) && !END.test(lines[j]); j += 1) out.push(lines[j])
  return out.join('\n')
}
