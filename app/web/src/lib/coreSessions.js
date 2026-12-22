// coreSessions.js — the pure half of the Sessions and Locks tabs (spec 9.3, 9.4): one queue per
// locked object built from the lock readers' envelopes (mysql.mdl, mysql.rowlocks,
// postgres.locks, mongodb.locks) and the wait graph; the session list, longest wait first; one
// session's page (what it does, holds, wants, and what was read from it). Re-exported by
// coreModel.js. No React, no fetch: smoke/render.jsx tests it on the fixtures.
//
// The readers' sections are found by title, and their columns by key, so a reader that adds a
// column changes nothing here; the mockup's shapes (coreFixtures.js) are read too.

import { cellOf, collapseHolds, behindCounts } from './coreModel.js'

// ---------------------------------------------------------------- reading envelopes

const val = (v) => cellOf(v).value
const str = (v) => { const x = val(v); return x === null || x === undefined ? '' : String(x) }
export const sectionOf = (env, re) => (env?.sections || []).find((s) => s.kind === 'table' && re.test(s.title || '')) || null
const rowsOf = (env, re) => sectionOf(env, re)?.rows || []
const kvOf = (env, re) => (env?.sections || []).find((s) => s.kind === 'kv' && re.test(s.title || ''))?.items || []
const numOf = (v) => {
  const x = val(v)
  if (typeof x === 'number') return x
  const m = /^-?[\d,]+(\.\d+)?/.exec(String(x ?? '').trim())
  return m ? Number(m[0].replace(/,/g, '')) : null
}
const tsMs = (v) => { const d = new Date(str(v)); return Number.isNaN(d.getTime()) || !/\d{4}-\d\d-\d\d/.test(str(v)) ? null : d.getTime() }
const pad = (n) => String(n).padStart(2, '0')
const hms = (ms) => { const d = new Date(ms); return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}` }
// atText: an ISO time as the clock; any other text as it is.
const atText = (v) => { const ms = tsMs(v); return ms != null ? hms(ms) : str(v) }
export const secText = (s) => (s == null ? '' : `${Math.round(s).toLocaleString('en-US')} s`)

// refOf: the wait graph's node id for a holder or waiter as the readers write it:
// "conn 97", "trx 48211 (conn 116)", "session 97" → session:97; a PostgreSQL pid → backend:N;
// "opid 5 conn12 …" → op:5; "… (lsid abcd…)" → session:lsid-abcd…; a Valkey client → client:N.
export function refOf(text, engine) {
  const t = String(text ?? '')
  let m
  if ((m = /\bopid (\d+)/.exec(t))) return `op:${m[1]}`
  if ((m = /\blsid ([0-9a-f-]{8,})/i.exec(t))) return `session:lsid-${m[1]}`
  if ((m = /\b(?:conn|session) (\d+)\b/.exec(t))) return `session:${m[1]}`
  if ((m = /\bpid (\d+)/.exec(t))) return `backend:${m[1]}`
  if ((m = /\bclient (\d+)/.exec(t))) return `client:${m[1]}`
  if (/^\d+$/.test(t.trim())) {
    const p = { postgres: 'backend', mongodb: 'op', valkey: 'client' }[engine] || 'session'
    return `${p}:${t.trim()}`
  }
  return ''
}

// whoText: how a ref is named on the page.
export function whoText(ref, fallback = '') {
  const [k, id] = String(ref || '').split(/:(.*)/s)
  if (!id) return fallback
  if (k === 'session') return id.startsWith('lsid-') ? `idle transaction lsid ${id.slice(5, 13)}` : `session ${id}`
  if (k === 'backend') return `pid ${id}`
  if (k === 'op') return `opid ${id}`
  if (k === 'client') return `client ${id}`
  return fallback || ref
}

// graphIndex: the graph's edges with "holds" collapsed, out and in by node, behind counts.
export function graphIndex(graph) {
  const nodes = graph?.nodes || []
  const edges = graph ? collapseHolds(graph) : []
  const out = new Map()
  const inn = new Map()
  for (const e of edges) {
    if (!out.has(e.from)) out.set(e.from, [])
    out.get(e.from).push(e)
    if (!inn.has(e.to)) inn.set(e.to, [])
    inn.get(e.to).push(e)
  }
  const behind = behindCounts(nodes, edges)
  for (const r of graph?.roots || []) if (r.behind != null) behind.set(r.id, r.behind)
  return { byId: new Map(nodes.map((n) => [n.id, n])), out, inn, behind, roots: new Set((graph?.roots || []).map((r) => r.id)) }
}
const waitedOf = (gi, ref, kinds) => {
  const es = (gi.out.get(ref) || []).filter((e) => e.since_s != null && (!kinds || kinds.includes(e.kind)))
  return es.length ? Math.max(...es.map((e) => e.since_s)) : null
}

// ---------------------------------------------------------------- locks, one queue per object

const LOCK_READERS = ['mysql.mdl', 'mysql.rowlocks', 'postgres.locks', 'mongodb.locks']
export const LOCK_READER_IDS = LOCK_READERS

// What a queue's kind is called, in the page's words.
export const LOCK_KIND_LABEL = {
  'metadata lock': 'Metadata lock', 'table lock': 'Table lock', 'user lock': 'User lock', 'row lock': 'Record lock',
  'innodb table lock': 'InnoDB table lock', relation: 'Relation', tuple: 'Tuple', 'transaction id': 'Transaction id',
  'virtual xid': 'Virtual transaction id', advisory: 'Advisory lock', page: 'Page', extend: 'Relation extension',
  object: 'Object', resource: 'Lock-manager resource',
}

const slug = (s) => String(s).replace(/[^A-Za-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 80)
export const queueDomId = (key) => `lockq-${slug(key)}`

function mdlKind(object, durations) {
  const ns = String(object).split(' ')[0]
  if (ns === 'USER_LEVEL_LOCK' || ns === 'LOCKING_SERVICE') return 'user lock'
  if (['TABLE', 'GLOBAL', 'COMMIT'].includes(ns) && durations.some((d) => /^EXPLICIT$/i.test(d))) return 'table lock'
  return 'metadata lock'
}

const PG_KIND = { relation: 'relation', tuple: 'tuple', transactionid: 'transaction id', virtualxid: 'virtual xid', advisory: 'advisory', page: 'page', extend: 'extend', object: 'object' }

// lockQueues(envs, graph, {now}) → { queues, readers, none, notListed }
//   envs: { rid: envelope }; a queue: { key, kind, object, rid, granted: [entry], waiting: [entry],
//   note: cell | null, waited }; an entry: { mode, who, ref, duration, since: cell, waited: cell,
//   pos, note }. Queues with waiters come first, the longest wait first; then the rest by name.
//   InnoDB record locks: every locked record (mysql.rowlocks' "Record locks held"), not only those
//   with a waiter. none: what to say when no lock reader has anything (Galera, Valkey).
//   notListed: [{ rid, count, text }] locks a reader counted but did not list (its cap).
export function lockQueues(envs, graph, { now = null, engine = '' } = {}) {
  const gi = graphIndex(graph)
  const qs = new Map()
  const Q = (rid, object, kind) => {
    const key = `${rid}|${object}`
    if (!qs.has(key)) qs.set(key, { key, rid, object, kind, granted: [], waiting: [], note: null })
    return qs.get(key)
  }
  const nowMs = now ? now.getTime() : null
  const waited = (ref, kinds, ts, fallbackS) => {
    const g = ref ? waitedOf(gi, ref, kinds) : null
    if (g != null) return { value: secText(g), state: 'read', why: '' }
    if (fallbackS != null) return { value: secText(fallbackS), state: 'read', why: '' }
    const ms = tsMs(ts)
    if (ms != null && nowMs != null) return { value: secText((nowMs - ms) / 1000), state: 'inferred', why: `counted back from the core's time to ${hms(ms)}` }
    if (str(ts)) return cellOf(ts)
    return { value: null, state: 'absent', why: 'the reader kept no start time for this wait' }
  }
  const sessTrx = mysqlTrxBySession(envs)
  const notListed = []

  // MySQL metadata locks: every ticket held, the queues with waiters in order, the waits.
  const mdl = envs['mysql.mdl']
  if (mdl) {
    const waits = new Map(rowsOf(mdl, /^Metadata lock waits/).map((r) => [str(r.session), r]))
    const grantedSince = (ref, row) => {
      if (row && row.since !== undefined) return cellOf(row.since)
      const t = sessTrx.get(ref)
      if (t && str(t.started)) return { value: atText(t.started), state: 'inferred', why: 'from the transaction start: a metadata lock ticket keeps no time of its own' }
      return { value: null, state: 'absent', why: 'a metadata lock ticket keeps no time of its own, and the session has no InnoDB transaction to date it by' }
    }
    const addGranted = (q, r, mode, who, duration) => {
      const ref = refOf(who, 'mysql')
      if (q.granted.some((g) => g.ref === ref && g.mode === mode && g.duration === duration)) return
      q.granted.push({ mode, who: whoText(ref, mysqlWho(who)), ref, duration, since: grantedSince(ref, r), note: str(r.fast_path) === 'yes' ? 'fast path' : '' })
    }
    for (const r of rowsOf(mdl, /^Tickets held/)) {
      addGranted(Q('mysql.mdl', [str(r.ns), str(r.object)].filter(Boolean).join(' '), ''), { fast_path: r.fast_path }, str(r.type), str(r.session), str(r.duration))
    }
    const queue = sectionOf(mdl, /in queue order|^Metadata locks$/)
    for (const r of queue?.rows || []) {
      const object = str(r.object)
      const q = Q('mysql.mdl', object, '')
      const pos = str(r.pos || r.status)
      const mode = str(r.type || r.mode)
      const who = str(r.session)
      if (/^granted/i.test(pos)) { addGranted(q, r, mode, who, str(r.duration)); continue }
      const ref = refOf(who, 'mysql')
      const w = waits.get(who) || waits.get(`conn ${who}`)
      q.waiting.push({
        mode, who: whoText(ref, mysqlWho(who)), ref, duration: str(r.duration), pos: q.waiting.length + 1,
        waited: waited(ref, ['metadata lock', 'table lock', 'user lock'], w?.since ?? r.since),
        note: w && str(w.blocked_by) && str(w.blocked_by) !== '?' ? `blocked by ${str(w.blocked_by)}` : '',
      })
    }
    for (const q of qs.values()) if (q.rid === 'mysql.mdl') q.kind = mdlKind(q.object, q.granted.map((g) => g.duration))
    // Tickets held lists objects as "<ns> <object>"; the queue table as mdl_obj_text: the same.
  }

  // InnoDB record and table locks.
  const rl = envs['mysql.rowlocks']
  if (rl) {
    const lockData = rl.fields?.lock_data
    const waits = new Map(rowsOf(rl, /^Row lock waits/).map((r) => [str(r.waiter), r]))
    const addRec = (r) => {
      const object = str(r.record)
      const q = Q('mysql.rowlocks', object, 'row lock')
      const st = str(r.status)
      const who = str(r.trx ? (r.session !== undefined ? `trx ${str(r.trx)} (conn ${str(r.session)})` : r.trx) : r.session)
      const ref = refOf(who, 'mysql')
      const trx = /trx (\S+)/.exec(who)?.[1] || ''
      const label = `${whoText(ref, who)}${trx && ref ? ` · trx ${trx}` : ''}`
      if (r.row !== undefined && !q.note) q.note = { label: 'Which row', ...cellOf(r.row) }
      if (/^granted$/i.test(st)) {
        const t = sessTrx.get(ref)
        q.granted.push({ mode: str(r.mode), who: label, ref, duration: 'transaction',
          since: t && str(t.started) ? { value: atText(t.started), state: 'inferred', why: 'from the transaction start: a record lock keeps no time of its own' } : { value: null, state: 'absent', why: 'a record lock keeps no time of its own' }, note: str(r.note) })
      } else {
        const w = waits.get(who)
        q.waiting.push({ mode: str(r.mode), who: label, ref, duration: 'transaction', pos: numOf(r.pos) ?? q.waiting.length + 1,
          waited: waited(ref, ['row lock'], w?.since), note: w && str(w.all_blockers) ? `blocked by ${str(w.all_blockers)}` : str(r.note) })
      }
    }
    // The records with a waiter, in queue order; then every other locked record (granted locks
    // nobody waits for), which the reader lists capped: rowlocks' record_locks fact counts the rest.
    const recQ = sectionOf(rl, /^Record lock queues|^Row locks$/)
    const queued = new Set()
    for (const r of recQ?.rows || []) { queued.add(str(r.record)); addRec(r) }
    for (const r of rowsOf(rl, /^Record locks held/)) if (!queued.has(str(r.record))) addRec(r)
    const rf = rl.facts?.record_locks
    if (rf && numOf(rf.not_listed) > 0) {
      notListed.push({ rid: 'mysql.rowlocks', count: numOf(rf.not_listed),
        text: `mysql.rowlocks lists the first ${Number(rf.listed).toLocaleString('en-US')} of ${Number(rf.records).toLocaleString('en-US')} locked records (records with a waiter first): ${Number(rf.not_listed).toLocaleString('en-US')} more are not listed here` })
    }
    for (const q of qs.values()) {
      if (q.rid === 'mysql.rowlocks' && !q.note && lockData) q.note = { label: 'Which row', value: null, state: lockData.state || 'absent', why: lockData.why || '' }
    }
    // Table locks (IX, IS, X, S, AUTO_INC) from each transaction's list, and table-lock waits.
    for (const t of rowsOf(rl, /^Transactions$/)) {
      const ref = refOf(str(t.session), 'mysql')
      for (const m of str(t.tables).matchAll(/([^,\s][^,]*?)\((\w+)\)/g)) {
        const q = Q('mysql.rowlocks', `TABLE ${m[1].trim()}`, 'innodb table lock')
        q.granted.push({ mode: m[2], who: `${whoText(ref, str(t.session))} · trx ${str(t.trx)}`, ref, duration: 'transaction',
          since: str(t.started) ? { value: atText(t.started), state: 'inferred', why: 'from the transaction start' } : { value: null, state: 'absent', why: '' }, note: '' })
      }
    }
    for (const w of waits.values()) {
      if (str(w.kind) !== 'TABLE') continue
      const ref = refOf(str(w.waiter), 'mysql')
      const q = Q('mysql.rowlocks', `TABLE ${str(w.table)}`, 'innodb table lock')
      q.waiting.push({ mode: str(w.wants), who: whoText(ref, str(w.waiter)), ref, duration: 'transaction', pos: q.waiting.length + 1,
        waited: waited(ref, ['table lock'], w.since), note: str(w.all_blockers) ? `blocked by ${str(w.all_blockers)}` : '' })
    }
  }

  // PostgreSQL: pg_locks grouped by lock tag, holders then the wait queue.
  const pg = envs['postgres.locks']
  if (pg) {
    const forS = new Map()
    for (const r of rowsOf(pg, /who blocks whom/)) if (numOf(r.for_s) != null) forS.set(str(r.waiter), numOf(r.for_s))
    const act = new Map(rowsOf(envs['postgres.activity'], /pg_stat_activity/).map((r) => [str(r.pid), r]))
    for (const r of rowsOf(pg, /\(pg_locks\)|^Instance: locks/)) {
      const object = str(r.lock)
      const q = Q('postgres.locks', object, PG_KIND[object.split(' ')[0]] || 'object')
      const pid = str(r.pid)
      const ref = `backend:${pid}`
      const granted = val(r.granted) === true || str(r.granted) === 'true'
      if (granted) {
        const a = act.get(pid)
        q.granted.push({ mode: str(r.mode), who: whoText(ref), ref, duration: object.startsWith('advisory') ? 'session or transaction' : 'transaction',
          since: a && str(a.xact_start) ? { value: atText(a.xact_start), state: 'inferred', why: 'from the backend\'s transaction start: a granted lock keeps no time' } : { value: null, state: 'absent', why: 'a granted heavyweight lock keeps no time of its own' },
          note: val(r.fastpath) === true ? 'fast path' : '' })
      } else {
        q.waiting.push({ mode: str(r.mode), who: whoText(ref), ref, duration: '', pos: numOf(r.queue) ?? q.waiting.length + 1,
          waited: waited(ref, ['lock'], r.waitstart, forS.get(pid)), note: '' })
      }
    }
  }

  // MongoDB: the lock manager's requests by resource.
  const mg = envs['mongodb.locks']
  if (mg) {
    const ops = new Map(rowsOf(envs['mongodb.ops'], /^Operations/).map((r) => [`op:${str(r.opid)}`, r]))
    for (const r of rowsOf(mg, /requests by resource/)) {
      const object = str(r.resource)
      const q = Q('mongodb.locks', object, 'resource')
      const holder = str(r.holder)
      const ref = refOf(holder, 'mongodb')
      const who = ref.startsWith('op:') ? holder.replace(/\s+ns=.*/, '') : holder
      if (/^granted$/i.test(str(r.state))) {
        q.granted.push({ mode: str(r.mode), who, ref, duration: '', since: { value: null, state: 'absent', why: 'a lock request keeps no grant time' }, note: '' })
      } else {
        const op = ops.get(ref)
        q.waiting.push({ mode: str(r.mode), who, ref, duration: '', pos: (numOf(r.position) ?? q.waiting.length) + 1,
          waited: (() => { const g = waitedOf(gi, ref); if (g != null) return { value: secText(g), state: 'read', why: '' }
            const s = op ? numOf(op.secs_running) : null
            return s != null ? { value: secText(s), state: 'inferred', why: 'the operation\'s running time: an upper bound of the wait' } : { value: null, state: 'absent', why: 'a lock request keeps no start time' } })(),
          note: str(r.state) && !/^waiting$/i.test(str(r.state)) ? str(r.state).toLowerCase() : '' })
      }
    }
  }

  const queues = [...qs.values()].filter((q) => q.granted.length || q.waiting.length)
  for (const q of queues) {
    q.waiting.sort((a, b) => (a.pos ?? 0) - (b.pos ?? 0))
    q.waited = Math.max(0, ...q.waiting.map((w) => numOf(w.waited?.value) || 0))
  }
  queues.sort((a, b) => (b.waiting.length > 0) - (a.waiting.length > 0) || b.waited - a.waited || b.waiting.length - a.waiting.length || a.object.localeCompare(b.object, undefined, { numeric: true }))
  const present = LOCK_READERS.filter((r) => envs[r])
  let none = ''
  if (!present.length) {
    none = engine === 'valkey' ? 'Valkey keeps no locks: one thread runs every command. A blocked client (BLPOP, WAIT, a MULTI queue) is on the Sessions tab.'
      : engine === 'galera' ? 'Galera keeps no lock queues of its own: a conflict is a certification failure or a brute-force abort, shown on the Cluster tab. The node\'s metadata and row locks come from the MySQL lock readers.'
        : 'No lock reader has run on this core yet.'
  } else if (!queues.length) none = 'No lock is held or wanted in what the lock readers read.'
  return { queues, readers: present, none, notListed }
}

const mysqlWho = (who) => (/^\d/.test(who) ? `sessions ${who}` : who)

// mysqlTrxBySession: mysql.rowlocks' transactions by session ref.
function mysqlTrxBySession(envs) {
  const m = new Map()
  for (const t of rowsOf(envs['mysql.rowlocks'], /^Transactions$/)) {
    const ref = refOf(str(t.session), 'mysql')
    if (ref && !m.has(ref)) m.set(ref, t)
  }
  return m
}

// ---------------------------------------------------------------- sessions

export const SESSION_READERS = ['mysql.sessions', 'postgres.activity', 'mongodb.ops', 'valkey.clients']

// sessionList(envs, graph) → sessions, longest wait first (a session's own wait in the graph,
// else how long it has been in its state). A session: { ref, id, engine, rid, who, state,
// statement: cell, forS, waitS, kind, row, lwp }.
export function sessionList(envs, graph, { now = null } = {}) {
  const gi = graphIndex(graph)
  const out = []
  const add = (s) => {
    const node = gi.byId.get(s.ref)
    const own = gi.out.get(s.ref) || []
    const waitS = waitedOf(gi, s.ref)
    const kind = own[0]?.kind || ((gi.inn.get(s.ref) || []).length ? (node?.state === 'running' || s.running ? 'running' : 'idle holder') : '')
    out.push({ ...s, lwp: s.lwp ?? node?.lwp ?? null, waitS, kind, behind: gi.behind.get(s.ref) || 0 })
  }
  for (const r of rowsOf(envs['mysql.sessions'], /^Sessions$/)) {
    const id = str(r.id)
    add({ ref: `session:${id}`, id, engine: 'mysql', rid: 'mysql.sessions', row: r,
      who: str(r.account || r.who), command: str(r.command),
      state: str(r.state) || (str(r.command) === 'Sleep' ? (val(r.in_trx) === true ? 'idle in transaction' : 'idle') : str(r.command)),
      statement: r.query !== undefined ? cellOf(r.query) : cellOf(r.statement), lwp: numOf(r.lwp),
      forS: numOf(r.time_s ?? r.time) ?? (now && tsMs(r.since) != null ? Math.round((now.getTime() - tsMs(r.since)) / 1000) : null) })
  }
  for (const r of rowsOf(envs['postgres.activity'], /pg_stat_activity/)) {
    const id = str(r.pid)
    const wait = str(r.wait_event_type) ? `${str(r.wait_event_type)}:${str(r.wait_event)}` : ''
    add({ ref: `backend:${id}`, id, engine: 'postgres', rid: 'postgres.activity', row: r,
      who: [str(r.application_name) || str(r.backend_type), str(r.client)].filter(Boolean).join(' · '),
      state: [str(r.state) || str(r.backend_type), wait].filter(Boolean).join(' · '), statement: cellOf(r.query), forS: numOf(r.state_for_s),
      lwp: val(r.cored) === true ? numOf(r.pid) : null, running: str(r.state) === 'active' })
  }
  for (const r of rowsOf(envs['mongodb.ops'], /^Operations/)) {
    const id = str(r.opid)
    add({ ref: `op:${id}`, id, engine: 'mongodb', rid: 'mongodb.ops', row: r,
      who: [str(r.desc), str(r.client), str(r.appName)].filter(Boolean).join(' · '),
      state: str(r.waiting_for_lock) ? `waiting for lock ${str(r.waiting_for_lock)}` : numOf(r.write_concern_wait_s) != null ? 'waiting for write concern' : 'running',
      statement: { value: [str(r.ns), str(r.command)].filter(Boolean).join(' ') || null, state: str(r.command) || str(r.ns) ? 'read' : 'absent', why: 'no command document' },
      forS: numOf(r.secs_running), running: true })
  }
  const vk = envs['valkey.clients']
  if (vk) {
    const det = new Map()
    for (const d of rowsOf(vk, /does not show/)) {
      const k = str(d.id)
      if (!det.has(k)) det.set(k, [])
      det.get(k).push(d)
    }
    for (const r of rowsOf(vk, /^Clients \(CLIENT LIST/)) {
      const id = str(r.id)
      const ds = det.get(id) || []
      const inflight = ds.find((d) => /^in-flight command/.test(str(d.what)))
      const blocked = ds.find((d) => str(d.what) === 'blocked')
      const exec = val(r.executing) === true
      add({ ref: `client:${id}`, id, engine: 'valkey', rid: 'valkey.clients', row: r, detail: ds,
        who: [str(r.name), str(r.addr), str(r.user)].filter(Boolean).join(' · '),
        state: exec ? 'executing' : blocked ? 'blocked' : str(r.multi) && numOf(r.multi) > 0 ? 'in MULTI' : 'idle',
        statement: inflight ? cellOf(str(inflight.detail)) : { value: str(r.cmd) && str(r.cmd) !== 'NULL' ? str(r.cmd) : null, state: str(r.cmd) && str(r.cmd) !== 'NULL' ? 'inferred' : 'absent', why: str(r.cmd) && str(r.cmd) !== 'NULL' ? 'the last command\'s name: its arguments are gone once it finished' : 'no command yet' },
        forS: numOf(r.idle), running: exec })
    }
  }
  const key = (s) => (s.waitS ?? s.forS ?? -1)
  return out.sort((a, b) => key(b) - key(a) || (b.behind - a.behind) || String(a.id).localeCompare(String(b.id), undefined, { numeric: true }))
}

// sessionStatement is a session's statement as lib/dbxOpen.js takes it. The MySQL reader keeps the
// first 1,000 characters; a MongoDB operation is its command document.
export function sessionStatement(s) {
  const r = s.row || {}
  const st = cellOf(s.statement)
  const guess = st.state === 'inferred' && s.engine !== 'valkey' // Valkey's is the command's name alone
  const text = s.engine === 'mongodb' ? str(r.command) : st.state === 'read' || guess ? String(st.value || '') : ''
  return { engine: s.engine, text, database: str(r.db), ns: str(r.ns), ...(s.engine === 'mysql' && text.length >= 1000 ? { cut: true } : {}), ...(guess ? { note: `It was worked out and not read from the core${st.why ? `: ${st.why}` : ''}.` } : {}) }
}

const KIND_WORD = {
  'metadata lock': 'a metadata lock', 'table lock': 'a table lock', 'user lock': 'a user lock', 'row lock': 'a row lock', lock: 'a lock',
  latch: 'a latch', mutex: 'a mutex', rwlock: 'a read-write lock', condvar: 'a condition', disk: 'the disk', syscall: 'a system call',
  'group commit': 'the group commit', 'commit order': 'the commit order', replication: 'replication', 'write concern': 'the write concern',
  network: 'the client', client: 'a client', 'flow control': 'flow control', cluster: 'the cluster', lwlock: 'an LWLock',
}

// sessionDetail(ref, envs, graph, {verdict, queues, now}) → the page of one session:
//   { ref, id, who, chip, lead, statement, statementNote, holds, wants, facts, lwp, engine }
//   holds/wants: [{ what, note, queueKey }]; facts: [{ label, value, state, why }].
export function sessionDetail(ref, envs, graph, { verdict = null, queues = null, now = null, list = null } = {}) {
  const all = list || sessionList(envs, graph, { now })
  const s = all.find((x) => x.ref === ref)
  if (!s) return null
  const gi = graphIndex(graph)
  const node = gi.byId.get(ref)
  const qs = queues || lockQueues(envs, graph, { now }).queues
  const name = whoText(ref)

  // Holds and wants: from the lock queues, then the graph's other waits.
  const holds = []
  const wants = []
  for (const q of qs) {
    const kind = LOCK_KIND_LABEL[q.kind] || q.kind
    for (const g of q.granted) {
      if (g.ref !== ref) continue
      const blocks = q.waiting.filter((w) => w.ref && w.ref !== ref).map((w) => w.who)
      holds.push({ what: `${kind} ${g.mode} on ${q.object.replace(/^TABLE /, '')}`, queueKey: q.key,
        note: [g.duration && `${g.duration.toLowerCase()} duration`, blocks.length ? `blocks ${blocks.length > 3 ? `${blocks.slice(0, 3).join(', ')} and ${blocks.length - 3} more` : blocks.join(', ')}` : ''].filter(Boolean).join(' · ') })
    }
    q.waiting.forEach((w, i) => {
      if (w.ref !== ref) return
      const ahead = q.granted.filter((g) => g.ref !== ref).map((g) => `${g.who} ${g.mode}`)
      wants.push({ what: `${kind} ${w.mode} on ${q.object.replace(/^TABLE /, '')}`, queueKey: q.key,
        note: [`position ${i + 1} in the queue`, ahead.length ? `granted: ${ahead.slice(0, 3).join(', ')}${ahead.length > 3 ? ` and ${ahead.length - 3} more` : ''}` : '', w.waited?.value ? `waiting ${w.waited.value}` : '', w.note].filter(Boolean).join(' · ') })
    })
  }
  const lockKinds = new Set(['metadata lock', 'table lock', 'user lock', 'row lock', 'lock'])
  const own = gi.out.get(ref) || []
  const fromQueues = wants.length
  for (const e of own) {
    if (lockKinds.has(e.kind) && fromQueues) continue
    const to = gi.byId.get(e.to)
    wants.push({ what: `${KIND_WORD[e.kind] ? KIND_WORD[e.kind].replace(/^(a|an|the) /, '') : e.kind}: ${e.object || to?.label || e.to}`,
      note: [to && to.kind !== 'object' && to.kind !== 'file' && to.kind !== 'disk' ? `held by ${to.label}` : '', e.since_s != null ? `for ${secText(e.since_s)}` : '', e.evidence ? `from ${e.evidence}` : ''].filter(Boolean).join(' · '), ref: to && /^(session|backend|op|client|thread):/.test(to.id) ? to.id : '' })
  }

  collapseRecordHolds(holds, qs, ref, envs)

  const facts = factsOf(s, envs, gi, now)
  for (const f of facts) if (f.hold) holds.push(f.hold)

  // The lead: what it waits for, who waits behind it, and the verdict's words about it.
  const parts = []
  const behind = gi.behind.get(ref) || 0
  const firstLock = wants.find((w) => w.queueKey)
  if (own.length) {
    const e = own[0]
    const to = gi.byId.get(e.to)
    const holder = to && /^(session|backend|op|client|thread):/.test(to.id) && !String(e.object || '').includes(to.label) ? to.label : ''
    parts.push(`Waits for ${KIND_WORD[e.kind] || e.kind}${e.object ? `: ${e.object}` : ''}${holder ? `, held by ${holder}` : ''}${e.since_s != null ? `, for ${secText(e.since_s)}` : ''}.`)
  } else if (firstLock) {
    parts.push(`Waits for ${firstLock.what}.`)
  } else if (s.kind === 'idle holder' || (!s.running && /^idle|sleep/i.test(`${s.state} ${s.command || ''}`))) {
    parts.push(`Not waiting for anything: ${s.state ? `${s.state}` : 'idle'}${s.forS != null ? ` for ${secText(s.forS)}` : ''}.`)
  } else if (s.state) {
    parts.push(`${s.state[0].toUpperCase()}${s.state.slice(1)}${s.forS != null ? ` for ${secText(s.forS)}` : ''}, waiting on nothing another session holds.`)
  }
  if (holds.length && !own.length) parts.push(`It holds ${holds.length === 1 ? holds[0].what : `${holds.length} locks or views (under Holds)`}.`)
  if (behind) parts.push(`${behind} ${behind === 1 ? 'session or thread waits' : 'sessions or threads wait'} behind it${gi.roots.has(ref) ? ': a root of the wait graph' : ''}.`)
  const said = verdictAbout(verdict, s)
  const lead = [...parts, ...said.map((t) => t.trim())].join(' ')

  // The statement and what it is.
  const r = s.row || {}
  let note = ''
  if (s.engine === 'mysql') note = str(r.since) ? (/sleep/i.test(str(r.command)) ? `Last statement, started ${atText(r.since)}; the session is idle.` : `Running since ${atText(r.since)}.`) : ''
  if (s.engine === 'postgres') note = str(r.query_start) ? `${str(r.state) === 'active' ? 'Running' : 'Last query'} since ${atText(r.query_start)}.` : ''
  if (s.engine === 'mongodb') note = numOf(r.secs_running) != null ? `Running for ${secText(numOf(r.secs_running))}${str(r.planSummary) ? ` · plan ${str(r.planSummary)}` : ''}.` : ''
  if (s.engine === 'valkey') note = s.statement.state === 'read' ? 'The command being run, with its arguments (secrets masked).' : ''

  return {
    ref, id: s.id, engine: s.engine, rid: s.rid, who: s.who, state: s.state, kind: s.kind,
    chip: s.kind || (s.running ? 'running' : 'idle'), name, lead, statement: s.statement, statementNote: note,
    holds, wants, facts: facts.filter((f) => f.label), lwp: s.lwp ?? node?.lwp ?? null, behind,
  }
}

// collapseRecordHolds: a transaction can hold thousands of record locks. The ones that block
// someone stay, and the first RECORD_HOLDS others; the rest become one line per index and mode.
// Locked records the reader counted but did not list (its cap) are said, from the transaction's
// own count. holds is changed in place.
export const RECORD_HOLDS = 20
const RECORD_KIND = LOCK_KIND_LABEL['row lock']
function collapseRecordHolds(holds, qs, ref, envs) {
  const byKey = new Map(qs.map((q) => [q.key, q]))
  const isRec = (h) => byKey.get(h.queueKey)?.kind === 'row lock'
  const rec = holds.filter(isRec)
  const blocking = rec.filter((h) => byKey.get(h.queueKey).waiting.some((w) => w.ref && w.ref !== ref))
  const quiet = rec.filter((h) => !blocking.includes(h))
  const rest = quiet.slice(RECORD_HOLDS)
  if (rest.length) {
    const groups = new Map()
    for (const h of rest) {
      const q = byKey.get(h.queueKey)
      const g = q.granted.find((x) => x.ref === ref)
      const where = q.object.replace(/\s+space \S+ page \S+ heap \S+$/, '')
      const k = `${where}|${g?.mode || ''}`
      if (!groups.has(k)) groups.set(k, { where, mode: g?.mode || '', n: 0, pages: new Set() })
      const e = groups.get(k)
      e.n++
      const m = /space (\S+) page (\S+)/.exec(q.object)
      if (m) e.pages.add(`${m[1]}:${m[2]}`)
    }
    const keep = new Set([...blocking, ...quiet.slice(0, RECORD_HOLDS)])
    const others = holds.filter((h) => !isRec(h) || keep.has(h))
    holds.length = 0
    holds.push(...others)
    for (const e of groups.values()) {
      holds.push({ what: `${RECORD_KIND} ${e.mode} on ${e.where}: ${e.n.toLocaleString('en-US')} more ${e.n === 1 ? 'record' : 'records'}`,
        note: `on ${e.pages.size.toLocaleString('en-US')} ${e.pages.size === 1 ? 'page' : 'pages'} · nobody waits for them · each is a queue in Locks` })
    }
  }
  // the transaction's own count against what the reader listed
  const rf = envs['mysql.rowlocks']?.facts?.record_locks
  if (rf && numOf(rf.not_listed) > 0) {
    const t = rowsOf(envs['mysql.rowlocks'], /^Transactions$/).find((x) => refOf(str(x.session), 'mysql') === ref)
    const n = t ? numOf(t.records) : null
    const listed = qs.filter((q) => q.kind === 'row lock' && (q.granted.some((g) => g.ref === ref) || q.waiting.some((w) => w.ref === ref))).length
    if (n != null && n > listed) {
      holds.push({ what: `${RECORD_KIND}s on ${(n - listed).toLocaleString('en-US')} more ${n - listed === 1 ? 'record' : 'records'}, not listed`,
        note: `the transaction locks ${n.toLocaleString('en-US')} records; mysql.rowlocks lists ${Number(rf.listed).toLocaleString('en-US')} records of the server (cap ${Number(rf.cap).toLocaleString('en-US')})` })
    }
  }
}

// verdictAbout: the verdict's sentences that name this session.
function verdictAbout(verdict, s) {
  const words = { mysql: [`session ${s.id}\\b`, `conn ${s.id}\\b`], postgres: [`pid ${s.id}\\b`, `backend ${s.id}\\b`], mongodb: [`opid ${s.id}\\b`], valkey: [`client ${s.id}\\b`] }[s.engine] || []
  if (!words.length) return []
  const re = new RegExp(`\\b(${words.join('|')})`, 'i')
  return (verdict?.paragraph || []).map((p) => (typeof p === 'string' ? p : p.text || '')).filter((t) => re.test(t))
}

const F = (label, value, state = 'read', why = '') => ({ label, value, state: value === null || value === undefined || value === '' ? (state === 'read' ? 'absent' : state) : state, why })
const absentRun = (rid) => ({ value: null, state: 'absent', why: `${rid} has not run on this core` })

// factsOf: "read from the session", per engine; each value marked read, inferred or absent.
function factsOf(s, envs, gi, now) {
  const r = s.row || {}
  const out = []
  const sameSession = (x) => str(x.session) === `conn ${s.id}` || str(x.session) === String(s.id)
  if (s.engine === 'mysql') {
    const rl = envs['mysql.rowlocks']
    const t = rl ? rowsOf(rl, /^Transactions$/).find((x) => refOf(str(x.session), 'mysql') === s.ref) : null
    if (t) {
      out.push(F('Transaction', [str(t.trx), str(t.started) && `started ${atText(t.started)}`, str(t.iso), numOf(t.rows_modified) != null && `${numOf(t.rows_modified)} rows modified`, str(t.state), str(t.xid) && `XA ${str(t.xid)}`].filter(Boolean).join(' · ')))
    } else if (r.trx !== undefined) {
      out.push({ label: 'Transaction', ...cellOf(r.trx) })
    } else if (rl) {
      out.push(F('Transaction', val(r.in_trx) === true ? 'in a transaction, no InnoDB transaction started' : 'none', 'read'))
    } else out.push({ label: 'Transaction', ...absentRun('mysql.rowlocks') })
    const views = rl ? rowsOf(rl, /^Read views/) : []
    const v = t ? views.find((x) => str(x.owner).includes(`trx ${str(t.trx)} `) || str(x.owner) === str(t.trx)) : null
    if (v) {
      const oldest = views[views.length - 1] === v
      out.push(F('Read view', `sees transactions below ${str(v.up_limit_id)}, none from ${str(v.low_limit_id)}${str(v.active_ids) ? ` · active at creation: ${str(v.active_ids)}` : ''}`))
      if (oldest) {
        const hl = kvOf(rl, /^InnoDB transactions/).find((i) => /History list/.test(i.label))
        out.push({ label: '', hold: { what: `read view, purge limit trx no ${str(v.low_limit_no)}`, note: `the oldest in the server${hl && hl.value !== '' ? ` · history list ${Number(hl.value).toLocaleString('en-US')} cannot be purged past it` : ''}` } })
      }
    } else out.push(rl ? F('Read view', 'none open', 'read') : { label: 'Read view', ...absentRun('mysql.rowlocks') })
    const conn = [str(r.conn), str(r.peer), r.fd !== undefined && str(r.fd) !== '' && `fd ${str(r.fd)}`, val(r.tls) === true ? 'TLS' : '', str(r.net) && `net ${str(r.net)}`, str(r.db) && `db ${str(r.db)}`].filter(Boolean).join(' · ')
    out.push(r.connection !== undefined ? { label: 'Connection', ...cellOf(r.connection) } : F('Connection', conn, 'read', 'the session has no connection: a background or system thread'))
    const se = envs['mysql.sessions']
    const hist = rowsOf(se, /^Statement history/).filter(sameSession)
    out.push(hist.length ? F('Last statements', hist.map((h) => `${str(h.sql) || str(h.class)}${str(h.errno) && str(h.errno) !== '0' ? ` (error ${str(h.errno)})` : ''}`).join(' → '), 'read')
      : F('Last statements', null, 'absent', 'no performance_schema statement history for this session (instrument off, or a background thread)'))
    out.push(str(r.settings) ? F('Changed variables', str(r.settings)) : F('Changed variables', `none changed from global${r.autocommit !== undefined ? ` · autocommit=${val(r.autocommit) ? 1 : 0}` : ''}`, r.settings === undefined && r.autocommit === undefined ? 'absent' : 'read', 'the session settings were not compared'))
    const ps = rowsOf(se, /^Prepared statements/).filter(sameSession)
    const tmp = rowsOf(se, /^Temporary tables/).filter(sameSession)
    const uv = rowsOf(se, /^User variables/).filter(sameSession)
    const ot = rowsOf(se, /^Open tables/).filter(sameSession)
    out.push(F('Prepared · temp tables', `${ps.length} prepared${ps.length ? ` (${ps.map((p) => str(p.name) || `#${str(p.id)}`).join(', ')})` : ''} · ${tmp.length} temporary${tmp.length ? ` (${tmp.map((x) => str(x.table)).join(', ')})` : ''}`))
    if (uv.length) out.push(F('User variables', uv.map((u) => `${str(u.name)}=${str(u.value)}`).join(', ')))
    if (ot.length) out.push(F('Open tables', ot.map((o) => `${str(o.table)}${str(o.lock) ? ` (${str(o.lock)})` : ''}`).join(', ')))
    if (r.examined !== undefined) out.push(F('Rows examined · sent', `${str(r.examined) || 0} · ${str(r.sent) || 0}`))
    if (str(r.lock_tables) && str(r.lock_tables) !== 'NONE') out.push(F('LOCK TABLES', str(r.lock_tables)))
    if (str(r.killed) && !/NOT_KILLED/.test(str(r.killed))) out.push(F('Killed', str(r.killed)))
  }
  if (s.engine === 'postgres') {
    out.push(F('Transaction', [r.backend_xid != null && str(r.backend_xid) && `xid ${str(r.backend_xid)}`, str(r.xact_start) && `started ${atText(r.xact_start)}`].filter(Boolean).join(' · ') || null, 'read', str(r.xact_start) ? '' : 'not in a transaction'))
    out.push(F('Snapshot (xmin)', str(r.backend_xmin) || null, 'read', 'no snapshot held'))
    const xm = rowsOf(envs['postgres.activity'], /pg_stat_activity/).map((x) => numOf(x.backend_xmin)).filter((x) => x != null)
    if (numOf(r.backend_xmin) != null && xm.length > 1 && numOf(r.backend_xmin) === Math.min(...xm)) {
      const tie = xm.filter((x) => x === numOf(r.backend_xmin)).length - 1
      out.push({ label: '', hold: { what: `snapshot xmin ${str(r.backend_xmin)}`, note: `the oldest in the instance${tie ? ` (as old as ${tie} other ${tie === 1 ? 'backend' : 'backends'})` : ''}: vacuum cannot remove rows deleted after it` } })
    }
    out.push(F('Connection', [str(r.client), str(r.application_name) && `application ${str(r.application_name)}`, str(r.backend_type)].filter(Boolean).join(' · ') || null, 'read', 'a background process: no client'))
    out.push(F('Database · user', [str(r.datid) && `db oid ${str(r.datid)}`, str(r.usesysid) && `user oid ${str(r.usesysid)}`].filter(Boolean).join(' · ') || null, 'read', 'not connected to a database'))
    out.push(F('Wait event', str(r.wait_event_type) ? `${str(r.wait_event_type)}:${str(r.wait_event)}` : 'none', 'read'))
    out.push(F('State since', str(r.state_change) ? `${atText(r.state_change)}${numOf(r.state_for_s) != null ? ` · ${secText(numOf(r.state_for_s))} before the core` : ''}` : null, 'read', 'not recorded'))
    out.push(F('Last statements', null, 'absent', 'PostgreSQL keeps only the current or last query of a backend'))
    out.push(F('Changed variables', null, 'absent', 'a backend\'s own settings are in its private memory: only the cored backend\'s are in this core'))
  }
  if (s.engine === 'mongodb') {
    out.push(F('Transaction', [str(r.lsid) && `lsid ${str(r.lsid)}`, str(r.txnNumber) && `txnNumber ${str(r.txnNumber)}`].filter(Boolean).join(' · ') || null, 'read', 'not in a multi-document transaction'))
    out.push(F('Connection', [str(r.desc), str(r.client), str(r.appName) && `app ${str(r.appName)}`, str(r.driver)].filter(Boolean).join(' · ') || null, 'read', 'an internal operation'))
    out.push(F('Namespace', str(r.ns) || null, 'read', 'none'))
    out.push(F('Plan · yields', [str(r.planSummary), str(r.numYields) && `${str(r.numYields)} yields`].filter(Boolean).join(' · ') || null, 'read', 'no plan yet'))
    if (numOf(r.write_concern_wait_s) != null) out.push(F('Write concern wait', secText(numOf(r.write_concern_wait_s)), 'inferred', 'the wait start against the newest operation start in the core'))
    if (numOf(r.killed)) out.push(F('Killed', `code ${str(r.killed)}`))
    out.push(F('Last statements', null, 'absent', 'MongoDB keeps only the running command of an operation'))
  }
  if (s.engine === 'valkey') {
    out.push(F('Connection', [str(r.addr), str(r.laddr) && `local ${str(r.laddr)}`, str(r.fd) && `fd ${str(r.fd)}`, str(r.lib_name) && `${str(r.lib_name)} ${str(r.lib_ver)}`.trim(), str(r.resp) && `RESP${str(r.resp)}`].filter(Boolean).join(' · ') || null, 'read', ''))
    out.push(F('User · db', `${str(r.user) || '?'} · db ${str(r.db) || 0}`))
    out.push(F('Flags', str(r.flags) || 'none'))
    out.push(F('Age · idle', `${secText(numOf(r.age))} · ${secText(numOf(r.idle))}`))
    out.push(F('Buffers', `query ${str(r.qbuf) || 0} B · reply ${str(r.obl) || 0} B + ${str(r.oll) || 0} blocks (${str(r.omem) || 0} B)`))
    out.push(F('Commands run', str(r.tot_cmds) || null, 'read', 'not counted in this version'))
    for (const d of s.detail || []) if (!/^in-flight command/.test(str(d.what))) out.push(F(str(d.what)[0].toUpperCase() + str(d.what).slice(1), str(d.detail)))
    out.push(F('Transaction', numOf(r.multi) > 0 ? `MULTI with ${str(r.multi)} queued` : 'none', 'read'))
  }
  return out
}

// queuesAsText: the Locks tab's "copy as text", one block per object.
export function queuesAsText(queues) {
  const c = (x) => (x?.state === 'absent' ? '—' : `${x?.value ?? ''}${x?.state === 'inferred' ? ' (inferred)' : ''}`)
  return (queues || []).map((q) => [
    `${LOCK_KIND_LABEL[q.kind] || q.kind}: ${q.object}`,
    ...q.granted.map((g) => `  granted  ${g.mode}  ${g.who}${g.duration ? `  ${g.duration.toLowerCase()}` : ''}  since ${c(g.since)}${g.note ? `  ${g.note}` : ''}`),
    ...q.waiting.map((w, i) => `  waiting  #${i + 1} ${w.mode}  ${w.who}  waited ${c(w.waited)}${w.note ? `  ${w.note}` : ''}`),
    ...(q.note ? [`  ${q.note.label}: ${c(q.note)}${q.note.state === 'absent' && q.note.why ? ` (${q.note.why})` : ''}`] : []),
  ].join('\n')).join('\n\n')
}
