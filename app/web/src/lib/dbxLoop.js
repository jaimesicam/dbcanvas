// The hand-off between the Database Explorer and the Query Runner, both ways: what a tab, a pair
// of sessions or a lock wait becomes as cards (`qr-cards`), and what a card or one of its
// statements becomes as a tab (`dex-open`). Only the rules are here; components/dbx/LoopHandoff.jsx
// and pages/QueryRunner.jsx draw them.
//
// qr-cards, version 1:
//   { v: 1, from, notes: [text], cards: [{ id, label, stackId, nodeId, database, setupSQL, sql,
//     teardownSQL, txn: {mode, isolation, end}, threads, count, timeLimitS,
//     start: {kind: 'card', card: <id in this payload>, event, minRunningMs}, gate, account }] }
//   account is a name DBCanvas holds a password for on that server, left out for the usual one.
// dex-open, version 1:
//   { v: 1, stackId, nodeId, database, sql, setup, note, title, page, runAs, from, name, engine, values,
//     types, explain, measure, error }
// nodeId is the Query Runner's id of a server in both. Neither ever starts anything. from to types:
// lib/dbxOpen.js; explain and measure open the tab ready for them; error is what the statement met
// in a run: {engine, code, message}.
import { delimiterAfter, splitStatements } from './dbxSplit.js'
import { applyParams, paramsIn } from './dbxParams.js'
import { untagged } from './dbxOpen.js'
import { proxyOf } from '../components/dbx/schema/connections.js'
import { labelFromSQL, newCard, emptyScenario, MAX_CARDS } from '../components/queryrun/model.js'

// ---- servers ----

// runnerNodeId is the Query Runner's id of the server a connection reaches. The Explorer's ids say
// what kind of endpoint they are (app/dbexplorer.go dexRef); the Query Runner names a canvas node by
// its own id and marks the others (proxyqrtarget.go, k8sqrtarget.go, aio_target.go).
export function runnerNodeId(conn) {
  const [, shape, target, extra] = String(conn?.id || '').split('~')
  if (shape === 'k8s') return `k8s:${target}/${extra}`
  if (['hap', 'pgb', 'psq', 'rtr'].includes(shape) || proxyOf(conn)) return `proxy:${conn.id}`
  if (shape === 'aio') return `${target}#${extra}`
  return String(conn?.nodeId || target || '')
}

// loopReason is why a connection's statements cannot go to the Query Runner, "" when they can.
export function loopReason(conn) {
  if (!conn) return 'Pick a connection first.'
  if (conn.policy === 'pmm-internal') return "PMM's internal databases are not offered in the Query Runner."
  if (!['mysql', 'postgres'].includes(conn.engine)) return 'The Query Runner runs MySQL, MariaDB and PostgreSQL only.'
  if (conn.transport === 'exec') return 'This endpoint has no address outside its cluster. Use Expose for tools on it first.'
  return ''
}

// connForRunner is the connection to a hand-off's server. The other tools name a canvas node by its
// own id, which a proxy on it has too; a node that now runs another engine is not the same server.
export function connForRunner(conns, h) {
  if (!h.nodeId) return null
  const mine = (conns || []).filter((c) => String(c.stackId) === String(h.stackId) && (!h.engine || c.engine === h.engine))
  return mine.find((c) => runnerNodeId(c) === String(h.nodeId)) || mine.find((c) => String(c.nodeId) === String(h.nodeId)) || null
}

// ---- the record of what ran ----

const STEPS_KEPT = 200

// A tab keeps what it ran, in order: { id, sql, at, ms, error, rows }; ms is null while it runs.
export const stepStart = (steps, id, sql) => [...(steps || []), { id, sql: String(sql || '').trim(), at: Date.now(), ms: null }].slice(-STEPS_KEPT)

export function stepEnd(steps, id, res) {
  const err = res && res.error
  const sets = (res && res.sets) || []
  return (steps || []).map((s) => (s.id === id ? {
    ...s, ms: Date.now() - s.at, error: err ? { code: String(err.code || ''), message: err.display || err.message || 'failed' } : null,
    who: (res && res.extra && res.extra.who) || null,
    rows: sets.reduce((a, x) => a + (x.rowCount || 0), 0), affected: sets.reduce((a, x) => a + (x.affectedRows || 0), 0),
  } : s))
}

// sharedLog is the two sessions' steps in the order they were started.
export const sharedLog = (a, b, since = 0) => [
  ...(a?.steps || []).map((s) => ({ ...s, side: 'A' })), ...(b?.steps || []).map((s) => ({ ...s, side: 'B' })),
].filter((s) => s.at >= since).sort((x, y) => x.at - y.at)

// ---- scripts ----

const bare = (s) => String(s || '').replace(/^(?:\s|--[^\n]*(?:\n|$)|\/\*[\s\S]*?\*\/)+/, '').replace(/[\s;]+$/, '')

// joinSQL ends every statement with a semicolon, on its own line where the statement's last line
// has a comment that would swallow it. A MySQL one written under a DELIMITER line ends by that
// delimiter, and the line is taken back.
export const joinSQL = (list, engine) => list.map((s) => String(s || '').trim()).filter(Boolean).map((s) => {
  const by = delimiterAfter(s, engine)
  if (by) return by === ';' ? `${s}\n;` : `${s}\n${by}\nDELIMITER ;`
  const t = s.replace(/;+\s*$/, '')
  return t && (/--/.test(t.slice(t.lastIndexOf('\n') + 1)) ? `${t}\n;` : `${t};`)
}).filter(Boolean).join('\n')

const ROUTINE = /\bCREATE\b[\s\S]*\b(PROCEDURE|FUNCTION|TRIGGER|EVENT)\b|^\s*DELIMITER\b|^\s*DO\s+\$/im

// txControl is what a script itself does about transactions: whether it opens or ends any, whether
// its first such statement ends one it did not open, and whether one is still open at its end.
export function txControl(sql, engine) {
  const out = { any: false, endsFirst: false, open: false }
  if (ROUTINE.test(sql || '')) return out
  for (const b of splitStatements(sql, engine)) {
    const s = bare(sql.slice(b.start, b.end)).toUpperCase()
    const begins = /^(BEGIN|START\s+TRANSACTION)\b/.test(s)
    const ends = /^(COMMIT|END|ROLLBACK)(\s+(WORK|TRANSACTION|AND\b.*))?$/.test(s)
    if (!begins && !ends) continue
    if (ends && !out.any) out.endsFirst = true
    out.any = true
    out.open = begins || (/AND\s+CHAIN$/.test(s) && !/NO\s+CHAIN$/.test(s))
  }
  return out
}

const NO_TXN = { mode: '', isolation: '', end: '' }
const ISOLATIONS = ['read uncommitted', 'read committed', 'repeatable read', 'serializable']
const isolationOf = (ses) => (ISOLATIONS.includes(String(ses?.isolation || '').toLowerCase()) ? ses.isolation.toLowerCase() : '')

// wrapBody settles who opens and ends the transaction of a Body: the script, where it does so
// itself, and otherwise the card, when a transaction was open in the tab.
export function wrapBody(sql, ses, engine) {
  const t = txControl(sql, engine)
  const open = !!ses && ['open', 'failed'].includes(ses.tx?.state)
  const notes = []
  if (!t.any) {
    if (!open) return { sql, txn: NO_TXN, notes }
    const end = ses.txEnd === 'commit' ? '' : 'rollback'
    return { sql, txn: { mode: 'iteration', isolation: isolationOf(ses), end }, notes }
  }
  let body = sql
  if (t.endsFirst) { body = `BEGIN;\n${body}`; notes.push('BEGIN was added: the script ends a transaction that was opened before it.') }
  if (t.open) { body = `${joinSQL([body])}\nROLLBACK;`; notes.push('ROLLBACK was added at the end, so that each run ends its transaction.') }
  return { sql: body, txn: NO_TXN, notes }
}

const WRITES = /^(INSERT|UPDATE|DELETE|REPLACE|MERGE|CREATE|ALTER|DROP|TRUNCATE|RENAME|CALL|DO|GRANT|REVOKE|LOAD|COPY|IMPORT|OPTIMIZE|REINDEX|VACUUM)\b/
const MONGO_WRITES = /\.(insert|update|delete|replace|remove|drop|create|rename|bulkWrite|findOneAnd|findAndModify)|\$(out|merge)\b/
const VALKEY_READS = /^(GET|MGET|TTL|PTTL|TYPE|EXISTS|STRLEN|[HLSZ]?SCAN|H(GET|MGET|GETALL|LEN|KEYS|VALS|EXISTS)|L(RANGE|LEN|INDEX)|S(MEMBERS|CARD|ISMEMBER)|Z(RANGE|CARD|SCORE|RANK)\w*|X(RANGE|LEN|INFO|READ)|INFO|PING|DBSIZE|TIME|MEMORY|OBJECT|CLIENT|SLOWLOG|LATENCY|COMMAND|CLUSTER)\b/i

// mayWrite says whether running a text again may write again.
export function mayWrite(sql, engine) {
  if (engine === 'mongodb') return MONGO_WRITES.test(sql || '')
  if (engine === 'valkey') return String(sql || '').split('\n').some((l) => l.trim() && !l.trim().startsWith('#') && !VALKEY_READS.test(l.trim()))
  return splitStatements(sql, engine).some((b) => {
    const s = bare(sql.slice(b.start, b.end)).toUpperCase()
    return WRITES.test(s) || (/^WITH\b/.test(s) && /\b(INSERT|UPDATE|DELETE|MERGE)\b/.test(s))
  })
}

// ---- a watched value as a run condition ----

const ident = (engine, n) => (engine === 'postgres' ? `"${String(n).replace(/"/g, '""')}"` : `\`${String(n).replace(/`/g, '``')}\``)
const text = (v) => `'${String(v).replace(/\\/g, '\\\\').replace(/'/g, "''")}'`
const SHOWN = /^SHOW\s+(?:(GLOBAL|SESSION|LOCAL)\s+)?(STATUS|VARIABLES)\b/i

// gateFrom is one value of a watched result as the SQL that returns it alone, which is what a card's
// run condition reads: { label, sql, value, note } or { why }. w is { sql, columns, key, rows, row,
// col }: key the column its rows are told apart by, -1 for none.
export function gateFrom(conn, w) {
  const stmt = bare(w.sql)
  const col = w.columns[w.col]
  const cell = w.row.cells[w.col]
  const show = stmt.match(SHOWN)
  if (show && conn.engine === 'mysql') {
    const maria = /mariadb/i.test(`${conn.product || ''} ${conn.kind || ''} ${conn.version || ''}`)
    const from = `${maria ? 'information_schema' : 'performance_schema'}.${maria ? `GLOBAL_${show[2].toUpperCase()}` : `global_${show[2].toLowerCase()}`}`
    return { label: w.row.id, value: cell.num, sql: `SELECT VARIABLE_VALUE FROM ${from} WHERE VARIABLE_NAME = ${text(w.row.id)}`,
      note: /GLOBAL/i.test(show[1] || '') ? '' : 'The condition reads the server\u2019s value, not one session\u2019s.' }
  }
  if (!/^(SELECT|WITH|TABLE|VALUES)\b/i.test(stmt) || splitStatements(stmt, conn.engine).length !== 1) return { why: 'Only a value of a SELECT, SHOW GLOBAL STATUS or SHOW GLOBAL VARIABLES can be a run condition.' }
  if (w.rows > 1 && w.key < 0) return { why: 'This row cannot be told apart from the others, so its value cannot be read alone.' }
  if (w.columns.filter((c) => c === col).length > 1) return { why: `Two columns are called ${col}. Give each its own name first.` }
  const q = (n) => ident(conn.engine, n)
  const one = w.rows === 1
  const label = one ? col : `${col} of ${w.row.id}`
  const sql = one && w.columns.length === 1 ? stmt : `SELECT ${q(col)} FROM (${stmt}${/--[^\n]*$/.test(stmt) ? '\n' : ''}) AS w${one ? '' : ` WHERE ${q(w.columns[w.key])} = ${text(w.row.id)}`}`
  return { label, value: cell.num, sql, note: conn.engine === 'mysql' ? 'Conditions are read with no database chosen: write tables as database.table.' : '' }
}

export const gateOf = (g, op, value) => ({ enabled: true, on: 'metric', condition: 'match', check: 'every', metric: { sql: g.sql, op, value: Number(value) } })

// setupOf is a session's changes as the script that makes them again, and the database it is in.
export function setupOf(tab) {
  const changes = (tab?.session && tab.session.connectionId === tab.connectionId && tab.session.changes) || []
  // The tab's own choice is applied before every run, so it wins over an earlier USE.
  const use = changes.find((c) => c.kind === 'use')
  const kept = changes.filter((c, i) => c.kind !== 'use' && c.setup && changes.findIndex((x) => x.setup === c.setup) === i)
  return {
    setupSQL: joinSQL(kept.map((c) => c.setup)),
    database: tab?.database || (use ? use.name : '') || (tab?.session && tab.session.engine === 'postgres' ? tab.session.database : '') || '',
    notes: kept.some((c) => c.kind === 'temp') ? ['Temporary tables are created empty: their rows are not carried over.'] : [],
  }
}

// ---- parameters ----

export const isInteger = (v) => /^-?\d{1,15}$/.test(String(v ?? '').trim())

// fillParams puts the parameters' values in a statement; one whose choice is a placeholder becomes
// {{rand a b}}, {{thread}} or {{iteration}}, which the Query Runner fills in on every run.
// Placeholders go in through a stand-in number, so that what is a parameter is decided in one place.
export function fillParams(sql, values, choices = {}, opts = {}) {
  const at = {}
  const vals = { ...values }
  Object.entries(choices).forEach(([name, c], i) => {
    if (!c || !c.kind) return
    const mark = String(730410000000 + i)
    at[mark] = c.kind === 'rand' ? `{{rand ${c.a} ${c.b}}}` : `{{${c.kind}}}`
    vals[name] = Number(mark)
  })
  let out = applyParams(sql, vals, { ...opts, types: Object.fromEntries(Object.entries(opts.types || {}).filter(([n]) => !choices[n]?.kind)) })
  for (const [mark, text] of Object.entries(at)) out = out.split(mark).join(text)
  return out
}

// paramProblem is why the parameters cannot be sent yet, "" when they can.
export function paramProblem(names, values, choices = {}) {
  for (const n of names) {
    const c = choices[n]
    if (c?.kind === 'rand') {
      if (!isInteger(c.a) || !isInteger(c.b) || Number(c.a) > Number(c.b)) return `:${n} needs two whole numbers, low then high.`
    } else if (!c?.kind && (values?.[n] === undefined || values[n] === '')) return `:${n} has no value.`
  }
  return ''
}

// ---- cards ----

// serverOf is a connection as a card names it, with the account a tab runs as when it is not the
// usual one. server and usual are for the reader only.
export const serverOf = (conn, tab) => ({ stackId: conn.stackId, nodeId: runnerNodeId(conn), server: conn.label, usual: conn.user || '', account: tab?.runAs && tab.runAs !== conn.user ? tab.runAs : '' })

// tabCard is one tab as a card.
export function tabCard(tab, conn, text, choices = {}) {
  const set = setupOf(tab)
  const sql = fillParams(text, tab.params, choices, { engine: conn.engine, types: tab.paramTypes })
  const body = wrapBody(sql, tab.session, conn?.engine)
  const notes = [...set.notes, ...body.notes]
  const n = tab.session?.tx?.statements || 0
  if (body.txn.mode && n) notes.push(`${n} ${n === 1 ? 'statement' : 'statements'} already ran in the open transaction. Only the Body shown here is sent.`)
  return {
    card: { ...serverOf(conn, tab), id: 'a', label: labelFromSQL(sql), database: set.database, setupSQL: set.setupSQL, sql: body.sql, teardownSQL: '', txn: body.txn, threads: 1, count: 100, timeLimitS: 60, start: { kind: '' } },
    notes,
  }
}

// A pause made by hand is reading time: longer ones are shortened, in both sessions alike, so the
// order they were run in holds.
const PAUSE_MAX = 2000
const HOLD_MS = 5000
// Errors that are what a lock test is about; a statement that failed for another reason is left out.
const KEEP_FAILED = ['1205', '1213', '3572', '1020', '40P01', '40001', '55P03', 'DBX_CANCELED', 'DBX_TIMEOUT']

// splitCards is Session A and Session B as two cards, from what each ran since the split opened.
// The pauses between steps become -- @sleep, and the later card starts after the earlier one.
export function splitCards(a, b, since = 0) {
  const notes = []
  let dropped = 0
  const side = (s, name) => {
    const setup = setupOf(s.tab)
    const made = new Set((s.tab.session?.changes || []).map((c) => bare(c.setup)))
    const steps = (s.tab.steps || []).filter((x) => x.at >= since && x.sql && !made.has(bare(x.sql)))
    const kept = steps.filter((x) => !x.error || KEEP_FAILED.includes(x.error.code))
    dropped += steps.length - kept.length
    return { ...s, name, setup, steps: kept }
  }
  const sides = [side(a, 'A'), side(b, 'B')]
  const waiting = sides.some((s) => s.steps.some((x) => x.ms === null))
  // One clock for both, with every stretch in which neither did anything new cut to PAUSE_MAX.
  const marks = [...new Set(sides.flatMap((s) => s.steps.flatMap((x) => [x.at, x.at + (x.ms ?? 0)])))].sort((x, y) => x - y)
  const clock = new Map()
  let t = 0
  let cut = false
  marks.forEach((m, i) => {
    const gap = i ? m - marks[i - 1] : 0
    if (gap > PAUSE_MAX) cut = true
    t += Math.min(gap, PAUSE_MAX)
    clock.set(m, t)
  })
  const script = (s) => {
    if (!s.steps.length) return (s.tab.sql || '').trim()
    const lines = []
    s.steps.forEach((x, i) => {
      if (i) {
        const p = s.steps[i - 1]
        const wait = clock.get(x.at) - clock.get(p.at + (p.ms ?? 0))
        if (wait >= 50) lines.push(`-- @sleep ${Math.round(wait)}ms`)
      }
      lines.push(joinSQL([x.sql], s.conn.engine))
    })
    // Made while the other session waits: what holds it up is kept for a while, then undone.
    if (waiting && !s.steps.some((x) => x.ms === null)) {
      const own = txControl(lines.join('\n')).open
      if (own || s.tab.session?.tx?.state === 'open') lines.push(`-- @sleep ${HOLD_MS / 1000}s`, ...(own ? ['ROLLBACK;'] : []))
    }
    return lines.join('\n')
  }
  const cards = sides.map((s, i) => {
    const typed = !s.steps.length
    const text = script(s)
    const body = wrapBody(typed ? fillParams(text, s.tab.params, {}, { engine: s.conn.engine, types: s.tab.paramTypes }) : text, typed ? s.tab.session : (s.tab.session?.tx?.state === 'open' && !txControl(text, s.conn.engine).any ? s.tab.session : null), s.conn.engine)
    for (const n of [...s.setup.notes, ...body.notes]) notes.push(`${s.name}: ${n}`)
    if (typed && text) notes.push(`${s.name}: nothing was run since the split opened, so its editor is sent.`)
    return { ...serverOf(s.conn, s.tab), id: s.name.toLowerCase(), label: s.name, database: s.setup.database, setupSQL: s.setup.setupSQL, sql: body.sql, teardownSQL: '', txn: body.txn, threads: 1, count: 1, timeLimitS: 60, start: { kind: '' }, i }
  })
  const first = (s) => (s.steps.length ? clock.get(s.steps[0].at) : null)
  const [fa, fb] = sides.map(first)
  if (fa != null && fb != null) {
    const lead = fb >= fa ? 0 : 1
    const L = sides[lead]
    const last = L.steps[L.steps.length - 1]
    const gap = Math.round(Math.abs(fb - fa))
    cards[1 - lead].start = !waiting && clock.get(last.at + (last.ms ?? 0)) <= Math.max(fa, fb)
      ? { kind: 'card', card: cards[lead].id, event: 'finishes' }
      : { kind: 'card', card: cards[lead].id, event: gap ? 'running' : 'starts', minRunningMs: gap }
    if (lead) cards.reverse()
  } else cards[1].start = { kind: 'card', card: 'a', event: 'starts' }
  for (const s of sides) if (s.steps.some((x) => x.ms === null)) notes.push(`${s.name} was still running its last statement when this was made. The other session keeps its transaction open for ${HOLD_MS / 1000} s, then rolls back.`)
  if (cut) notes.push('Pauses over 2 seconds were shortened to 2 seconds in both sessions. The order is kept.')
  if (dropped) notes.push(`${dropped} ${dropped === 1 ? 'statement' : 'statements'} that failed ${dropped === 1 ? 'was' : 'were'} left out.`)
  notes.push('Each session runs once, as it did by hand. With more runs, the order is only certain in the first.')
  return { cards: cards.map(({ i, ...c }) => c), notes }
}

// holderWaiter is a lock wait as two cards: the holder runs its statement in a transaction and
// keeps it open for holdMs, and the waiter starts once the holder has it.
export function holderWaiter({ holder, waiter, holdMs = 5000, isolation = '' }) {
  const secs = `${Math.max(1, Math.round(holdMs / 1000))}s`
  const txn = { mode: 'iteration', isolation: String(isolation).toLowerCase(), end: 'rollback' }
  return [
    { id: 'holder', label: 'holder', threads: 1, count: 1, timeLimitS: 60, txn, ...holder, sql: `${joinSQL([holder.sql])}\n-- @sleep ${secs}` },
    { id: 'waiter', label: 'waiter', threads: 1, count: 1, timeLimitS: 60, txn, start: { kind: 'card', card: 'holder', event: 'running', minRunningMs: 500 }, ...waiter },
  ]
}

const CARD_KEYS = ['id', 'label', 'stackId', 'nodeId', 'database', 'setupSQL', 'sql', 'teardownSQL', 'txn', 'threads', 'count', 'timeLimitS', 'start', 'gate', 'account']

// cardsPayload is what qr-cards carries.
export const cardsPayload = (cards, notes = [], from = 'Database Explorer') => ({
  v: 1, from, notes,
  cards: cards.map((c, i) => Object.fromEntries(CARD_KEYS.filter((k) => c[k] !== undefined && !(k === 'account' && !c[k])).map((k) => [k, c[k]]).concat(c.id ? [] : [['id', `c${i}`]]))),
})

// ---- arriving in the Query Runner ----

// readCards reads either hand-off into a payload; null when it is not one. qr-sql is the first
// version: one statement for one server.
export function readCards(key, raw) {
  let h = null
  try { h = JSON.parse(raw) } catch { return null }
  if (!h || typeof h !== 'object') return null
  if (key === 'qr-sql') {
    if (!h.sql && !h.nodeId) return null
    const sql = String(h.sql || '').trim() || 'SELECT 1'
    return { v: 1, from: '', notes: [], cards: [{ id: 'a', label: labelFromSQL(sql), sql, database: h.database || '', stackId: h.stackId, nodeId: h.nodeId, threads: 4, count: 0, timeLimitS: 30 }] }
  }
  if (Number(h.v) > 1) return { unread: true }
  return Array.isArray(h.cards) && h.cards.length ? h : null
}

// addCards puts a hand-off's cards in the draft: ids of its own are renamed, start rules follow, and
// a label already there gets a number. The first card of an untouched scenario is replaced.
export function addCards(draft, payload, targets) {
  const base = draft || emptyScenario()
  const first = base.cards[0]
  const untouched = base.cards.length === 1 && first.sql.trim() === 'SELECT 1' && !first.setupSQL && !first.teardownSQL
  const kept = untouched ? [] : base.cards
  const taken = new Set(kept.map((c) => (c.label || '').trim().toLowerCase()))
  const label = (want) => {
    const l = String(want || 'Query').trim().slice(0, 36)
    let out = l
    for (let n = 2; taken.has(out.toLowerCase()); n += 1) out = `${l} ${n}`
    taken.add(out.toLowerCase())
    return out
  }
  const missing = []
  const proxies = []
  const incoming = payload.cards.slice(0, Math.max(0, MAX_CARDS - kept.length))
  const ids = {}
  const cards = incoming.map((c, i) => {
    const t = (targets || []).find((x) => String(x.stackId) === String(c.stackId) && x.nodeId === c.nodeId)
    const d = newCard(kept.length + i + 1)
    ids[c.id] = d.id
    const name = label(c.label)
    if (!t) missing.push(name)
    else if (t.via) proxies.push(name)
    const own = Object.fromEntries(CARD_KEYS.filter((k) => c[k] !== undefined && k !== 'id').map((k) => [k, c[k]]))
    return { ...d, ...own, label: name, txn: { ...d.txn, ...c.txn }, start: { ...d.start, ...c.start }, gate: { ...d.gate, ...c.gate }, stackId: t ? t.stackId : 0, nodeId: t ? t.nodeId : '' }
  }).map((c) => (c.start.kind !== 'card' ? c : { ...c, start: ids[c.start.card] ? { ...c.start, card: ids[c.start.card] } : { kind: '' } }))
  return { draft: { ...base, cards: [...kept, ...cards] }, added: cards, missing, proxies, left: payload.cards.length - cards.length }
}

// ---- back to the Explorer ----

const FIRST = /\{\{\s*(?:(thread|iteration)|rand\s+(-?\d+)\s+(-?\d+))\s*\}\}/g

// cardToTab is a card as an Explorer tab: its Body with the first value of each placeholder, and
// its Setup to be offered before it.
export function cardToTab(card) {
  let filled = false
  const fill = (s) => String(s || '').replace(FIRST, (_m, _w, lo) => { filled = true; return lo ?? '1' })
  const sql = fill(card.sql)
  const setup = fill(card.setupSQL).trim()
  const notes = []
  if (card.txn?.mode === 'iteration') notes.push(`The card runs this in a transaction${card.txn.isolation ? ` (${card.txn.isolation})` : ''} that ends in a ${card.txn.end || 'commit'}. Run BEGIN first for the same here.`)
  if (/^\s*--\s*@sleep\b/m.test(sql)) notes.push('The -- @sleep lines are comments here.')
  if (filled) notes.push('Placeholders were given their first value.')
  return { v: 1, stackId: card.stackId, nodeId: card.nodeId, database: card.database || '', ...(card.account ? { runAs: card.account } : {}), sql, setup, title: card.label || '', note: notes.join(' ') }
}

// statementToTab is one statement of a run, with the values it ran with. One that failed or was cut
// brings its error, which the tab shows with what the Explorer knows about it. plan opens it for its
// plan and its cost.
export function statementToTab(card, s, { engine = '', plan = false } = {}) {
  const whole = String(s.full || s.sql || '')
  const t = cardToTab({ ...card, txn: null, sql: untagged(whole) })
  const bad = !!s.outcome && s.outcome !== 'ok'
  const notes = [
    !s.full && whole.endsWith('…') && 'The run did not keep the end of this statement: the text is cut.',
    bad && !s.message && `In the run it ended as ${s.outcome}${s.code ? ` ${s.code}` : ''}.`,
    card.txn?.mode === 'iteration' && 'It ran inside a transaction.',
    plan && 'Explain gives its plan. Run gives its cost: Measure is on.',
  ]
  return {
    ...t, engine, setup: s.part === 'setup' ? '' : t.setup, note: notes.filter(Boolean).join(' '),
    ...(plan ? { explain: true, measure: true } : {}),
    ...(bad && s.message && !plan ? { error: { engine, code: String(s.code || ''), message: s.message, outcome: s.outcome } } : {}),
  }
}

// readTab reads dex-open; null when it is not one. One without a server is still a statement: the
// tab asks which server to use.
export function readTab(raw) {
  try {
    const h = JSON.parse(raw)
    return h && Number(h.v || 1) === 1 && (h.nodeId || (h.sql && h.engine)) ? h : null
  } catch { return null }
}

// tabFrom is what a hand-off sets on the Explorer's tab: c is the connection to its server, or null.
export function tabFrom(h, c) {
  const engine = c ? c.engine : h.engine || ''
  const console = engine === 'mongodb' || engine === 'valkey'
  const err = h.error && {
    engine: h.error.engine || engine, code: h.error.code || '', message: h.error.message, display: h.error.message, past: true,
    ...(engine === 'postgres' ? { sqlState: h.error.code || '' } : {}),
  }
  return {
    connectionId: c ? c.id : '', database: h.database || '', title: h.title || (c ? c.label : h.from || 'From the Query Runner'),
    // Without a connection the text is in the SQL editor, which any engine can be read in.
    sql: h.sql || '', ...(console ? { command: h.sql || '' } : {}),
    params: h.values || {}, paramTypes: h.types || {}, ...(c && h.runAs ? { runAs: h.runAs } : {}),
    ...(h.explain ? { view: 'explain' } : {}),
    ...(h.measure ? { measure: true, options: { measure: true } } : {}),
    ...(err ? { result: { engine, error: err }, ranSql: h.sql, ran: { engine, text: h.sql, full: h.sql, at: 0, values: null } } : {}),
    offer: { setup: h.setup || '', note: h.note || '', title: h.title || '', from: h.from || '', name: h.name || '', engine: h.engine || '',
      ...(c ? {} : { pick: true }), ...(err ? { outcome: h.error.outcome || 'failed' } : {}) },
  }
}

export { paramsIn }
