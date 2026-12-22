// dbxNotebook.js — the Database Explorer's notebook: its API, how its cells run, and the one open
// notebook, kept outside the page so that a Run all goes on while you look at another page.
//
// A cell runs the way a tab does: on a session of its connection, one per connection for the whole
// notebook, so a transaction begun in one cell is still open in the next.
import { useSyncExternalStore } from 'react'
import { buildChartData, chartSpecFor, dbxApi, request } from './dbxApi.js'

const base = '/api/dbexplorer/notebooks'
export const notebookApi = {
  list: () => request('GET', base),
  get: (id) => request('GET', `${base}/${id}`),
  create: (nb) => request('POST', base, nb),
  save: (nb) => request('PUT', `${base}/${nb.id}`, nb),
  remove: (id) => request('DELETE', `${base}/${id}`),
  add: (id, cell) => request('POST', `${base}/${id}/cells`, cell),
  targets: (notebook, stackId) => request('POST', `${base}/targets`, { notebook, stackId }),
  runCheck: (p) => request('POST', '/api/dbexplorer/checks/run', p),
  queryRun: (id) => request('GET', `/api/queryrun/runs/${encodeURIComponent(id)}`),
  queryRuns: () => request('GET', '/api/queryrun/history'),
  async export(body) {
    const res = await fetch(`${base}/export`, {
      method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
    })
    const text = await res.text()
    if (!res.ok) {
      let msg = ''
      try { msg = JSON.parse(text).error } catch { /* not JSON */ }
      throw new Error(msg || `Request failed (${res.status})`)
    }
    return text
  },
}

export const MASK = '********'
export const KEPT_ROWS = 200

let seq = 0
export const newCell = (kind, patch = {}) => {
  seq += 1
  return { id: `c${Date.now().toString(36)}${seq}`, kind, ...patch }
}

export const connName = (c) => (c ? `${c.stackName} · ${c.label}` : '')
const isRunnable = (c) => c.kind === 'query' || c.kind === 'check' || c.kind === 'run'

// snapshot is a result as a notebook keeps it: who answered, when, and the first rows.
export function snapshot(res, conn, { database = '', version = '' } = {}) {
  return {
    at: new Date().toISOString().replace(/\.\d+Z$/, 'Z'),
    connection: connName(conn), product: (conn && conn.product) || '', version: version || (conn && conn.version) || '',
    server: (res.session && res.session.server) || '', database,
    durationMs: res.durationMs || (res.error && res.error.elapsedMs) || 0,
    sets: (res.sets || []).map(({ documents, ...s }) => ({
      ...s, rowCount: s.rowCount || (s.rows || []).length,
      ...(s.rows && s.rows.length > KEPT_ROWS ? { rows: s.rows.slice(0, KEPT_ROWS), truncated: true } : {}),
    })),
    warnings: res.warnings || [], ...(res.error ? { error: res.error } : {}),
  }
}

// mongoRequest reads a MongoDB cell: its request as JSON, or null for shell text.
export function mongoRequest(text) {
  if (!String(text || '').trim().startsWith('{')) return null
  try { return JSON.parse(text) } catch { return null }
}

const parsed = (s) => { try { return JSON.parse(s) } catch { return s } }

// tabCell is a query tab and its result as a cell, for "Add to notebook".
export function tabCell(tab, conn, res) {
  const engine = conn ? conn.engine : ''
  const plan = tab.view === 'explain'
  const ran = res && !res.error && (res.sets || []).length && res.sets.every((s) => s.statement) ? res.sets.map((s) => s.statement) : null
  let text = tab.sql || ''
  if (engine === 'valkey') text = tab.command
  else if (engine === 'mongodb') {
    // The shell text when the tab has one, else the form's request.
    const m = tab.mongo || {}
    text = tab.command || ''
    if (!text.trim()) {
      const q = { collection: m.collection, operation: m.operation }
      for (const k of m.operation === 'aggregate' ? ['pipeline'] : ['filter', 'projection', 'sort']) if ((m[k] || '').trim()) q[k] = parsed(m[k])
      if (Number(m.skip)) q.skip = Number(m.skip)
      text = JSON.stringify(q, null, 2)
    }
  } else if (ran) text = [...new Set(ran)].join(';\n') // what ran: the selection, when one was
  return newCell('query', {
    text, engine, connectionId: tab.connectionId, connection: connName(conn), database: tab.database || '', schema: tab.schema || '',
    limit: Number(tab.limit) || undefined, ...(plan ? { explain: true } : {}),
    ...(res ? { result: snapshot(res, conn, { database: tab.database }) } : {}),
  })
}

// cellRequest is what a query cell submits.
export function cellRequest(cell, connectionId) {
  const req = {
    connectionId, database: cell.database || '', schema: cell.schema || '', limit: Number(cell.limit) || 500,
    explain: !!cell.explain, queryId: `nb-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
  }
  const mongo = cell.engine === 'mongodb' ? mongoRequest(cell.text) : null
  if (mongo) req.mongo = mongo
  else if (cell.engine === 'valkey' || cell.engine === 'mongodb') req.command = cell.text
  else req.sql = cell.text
  return req
}

// chartOf draws a chart cell from the result it reads: the points are kept, so the picture stays
// as it was until its cell runs again.
export function chartOf(cell, cells) {
  const from = cells.find((c) => c.id === (cell.chart && cell.chart.from))
  const set = from && from.result && (from.result.sets || []).find((s) => s.columns && s.columns.length)
  if (!set) return { from: (cell.chart && cell.chart.from) || '', ...(cell.chart || {}), points: [], note: '' }
  const spec = chartSpecFor(set.columns, cell.chart && cell.chart.spec)
  const d = buildChartData(set.columns, set.rows || [], spec)
  return { from: from.id, spec, points: d.points.map((p) => ({ x: String(p.x), series: p.series || '', y: p.y })), note: d.warning || '' }
}

// runSummary is a Query Runner run as a cell keeps it, a line for each card.
export function runSummary(v) {
  return {
    scenario: v.scenario || '', outcome: v.outcome || v.status || v.phase || 'unknown', start: v.start || '', durationMs: v.nowMs || 0,
    cards: (v.cards || []).map((c) => ({
      label: c.label || c.id, server: [c.stackName, c.server].filter(Boolean).join(' · '), sql: c.sql || '', sessions: c.threads || 0,
      completed: (c.totals && c.totals.completed) || 0, failed: (c.totals && c.totals.failed) || 0,
      p50Ms: (c.totals && c.totals.p50Ms) || 0, p95Ms: (c.totals && c.totals.p95Ms) || 0,
      errors: Object.entries((c.totals && c.totals.errors) || {}).map(([k, n]) => `${k}: ${n}`).join(', '),
    })),
    expect: (v.expectations || []).map((e) => `${e.pass ? 'Passed' : 'Failed'}: ${e.line}${e.note ? ` (${e.note})` : ''}`),
  }
}

// ------------------------------------------------------------------ running

// Runner holds the notebook's sessions and runs cells on them. api is replaced in tests.
export class Runner {
  constructor(api = { ...dbxApi, ...notebookApi }) {
    this.api = api
    this.sessions = new Map() // connection (and database, on PostgreSQL) to its session, or {off: why}
    this.versions = new Map()
    this.queryId = ''
    this.stopped = false
  }

  async session(connectionId, engine, database) {
    const key = engine === 'postgres' ? `${connectionId}|${database || ''}` : connectionId
    let s = this.sessions.get(key)
    if (!s) {
      const d = await this.api.sessionOpen({ connectionId, database: database || '' })
      if (d.error) return { key, error: d.error }
      s = d.unavailable ? { off: d.unavailable } : d.session
      this.sessions.set(key, s)
    }
    return { key, session: s.off ? null : s }
  }

  // run returns {result} or {error} for a query or a check, {run} for a Query Runner run.
  async run(cell, conn) {
    if (cell.kind === 'run') {
      if (!cell.ref) return { error: 'Pick a run first.' }
      return { run: runSummary(await this.api.queryRun(cell.ref)) }
    }
    if (!conn) return { error: cell.connectionId ? `${cell.connection || 'This connection'} is not running. Pick another connection for this cell.` : 'Pick a connection for this cell.' }
    if (!this.versions.has(conn.id)) {
      const d = await this.api.connection(conn.id).catch(() => null)
      this.versions.set(conn.id, (d && d.connection && d.connection.version) || '')
    }
    const about = { database: cell.database, version: this.versions.get(conn.id) }
    if (cell.kind === 'check') {
      const d = await this.api.runCheck({ connectionId: conn.id, checkId: cell.ref, database: cell.database || '' })
      const res = d.result || {}
      return {
        text: d.statement || '',
        result: snapshot({ ...res, error: d.error || res.error, warnings: [d.reason, ...(d.notes || []).map((n) => `Row ${n.row + 1}: ${n.text}`)].filter(Boolean) }, conn, about),
      }
    }
    if (!String(cell.text || '').trim()) return { error: 'This cell is empty.' }
    if (cell.text.includes(MASK)) return { error: 'A password in this statement is masked. Write it again to run the cell.' }
    if (cell.engine === 'mongodb' && cell.text.trim().startsWith('{') && !mongoRequest(cell.text)) return { error: 'The request is not valid JSON.' }
    const { key, session, error } = await this.session(conn.id, conn.engine, cell.database)
    if (error) return { result: snapshot({ error }, conn, about) }
    const req = cellRequest(cell, conn.id)
    this.queryId = req.queryId
    if (session) req.sessionId = session.id
    try {
      const res = await this.api.query(req)
      if (res.sessionEnded) this.sessions.delete(key)
      else if (res.session) this.sessions.set(key, res.session)
      return { result: snapshot(res, conn, about) }
    } finally { this.queryId = '' }
  }

  stop() {
    this.stopped = true
    if (this.queryId) this.api.cancel(this.queryId).catch(() => {})
  }

  async close() {
    const list = [...this.sessions.values()]
    this.sessions.clear()
    await Promise.all(list.filter((s) => s.id).map((s) => this.api.sessionClose(s.id).catch(() => {})))
  }
}

const failed = (out) => out.error || (out.result && out.result.error)

// runAll runs the cells in order and stops at the first that fails. connFor gives a cell's
// connection; on(id, outcome) hears each start (null) and end. It returns the cell it stopped at.
export async function runAll(runner, cells, connFor, on) {
  runner.stopped = false
  for (const c of cells.filter(isRunnable)) {
    if (runner.stopped) return { stoppedAt: c.id, why: 'stopped' }
    on(c.id, null)
    let out
    try { out = await runner.run(c, connFor(c)) } catch (e) { out = { error: e.message } }
    on(c.id, out)
    if (failed(out)) return { stoppedAt: c.id, why: 'failed' }
  }
  return {}
}

// applyOutcome is the notebook after a cell ran. On another stack the result goes beside the kept
// one; charts of the cell are drawn again.
export function applyOutcome(cells, id, out, { other = false } = {}) {
  const next = cells.map((c) => {
    if (c.id !== id) return c
    if (out.run) return { ...c, run: out.run }
    if (!out.result) return c
    return other ? { ...c, other: out.result } : { ...c, result: out.result, ...(out.text ? { text: out.text } : {}) }
  })
  return other ? next : next.map((c) => (c.kind === 'chart' && c.chart && c.chart.from === id ? { ...c, chart: chartOf(c, next) } : c))
}

export function moveCell(cells, id, by) {
  const i = cells.findIndex((c) => c.id === id)
  const j = i + by
  if (i < 0 || j < 0 || j >= cells.length) return cells
  const next = [...cells]
  ;[next[i], next[j]] = [next[j], next[i]]
  return next
}

// ------------------------------------------------------------------ the open notebook

let state = { list: null, nb: null, busy: '', all: false, errors: {}, save: 'saved', message: '', held: [] }
const subs = new Set()
const set = (p) => { state = { ...state, ...p }; for (const f of subs) f() }
let runner = null
let timer = null
let saving = Promise.resolve()

export const useNotebook = () => useSyncExternalStore((f) => { subs.add(f); return () => subs.delete(f) }, () => state, () => state)

// save sends what is on screen, one save at a time: each carries the rev the last one gave.
function save() {
  clearTimeout(timer)
  timer = null
  const id = state.nb && state.nb.id
  saving = saving.then(async () => {
    if (!state.nb || state.nb.id !== id || state.save !== 'pending') return
    const sent = state.nb
    set({ save: 'saving' })
    try {
      const kept = await notebookApi.save(sent)
      if (!state.nb || state.nb.id !== id) return
      const changed = state.nb.cells !== sent.cells || state.nb.title !== sent.title
      set({ nb: { ...state.nb, rev: kept.rev, updatedAt: kept.updatedAt }, save: changed ? 'pending' : 'saved' })
      if (changed) later()
    } catch (e) {
      set({ save: e.status === 409 ? 'conflict' : 'error', message: e.message })
    }
  })
  return saving
}
function later() { clearTimeout(timer); timer = setTimeout(save, 700) }

async function list() {
  try { set({ list: await notebookApi.list() }) } catch (e) { set({ list: state.list || [], message: e.message }) }
}

const flush = () => (state.save === 'pending' ? save() : saving)

function held() { set({ held: runner ? [...runner.sessions.values()].filter((s) => s.id) : [] }) }

async function open(id) {
  if (state.all || state.busy) runner.stop()
  await flush()
  if (runner && !(state.nb && state.nb.id === id)) { runner.close(); runner = null }
  try {
    set({ nb: await notebookApi.get(id), errors: {}, save: 'saved', message: '' })
    held()
  } catch (e) { set({ nb: null, message: e.message }) }
}

export const notebook = {
  list, open, flush,
  // start reads the list and opens the notebook changed last, when none is open.
  async start() {
    await flush()
    await list()
    if (!state.nb) { const first = (state.list || []).find((n) => !n.problem); if (first) await open(first.id) }
  },
  async create(body) {
    await flush()
    const nb = await notebookApi.create(body)
    await list()
    await open(nb.id)
  },
  async remove() {
    const id = state.nb.id
    clearTimeout(timer)
    if (runner) { runner.stop(); runner.close(); runner = null }
    set({ nb: null, save: 'saved', held: [], busy: '', all: false })
    await notebookApi.remove(id)
    await list()
    const first = (state.list || []).find((n) => !n.problem)
    if (first) await open(first.id)
  },
  change(patch) {
    if (!state.nb) return
    set({ nb: { ...state.nb, ...(typeof patch === 'function' ? patch(state.nb) : patch) }, ...(state.save === 'conflict' ? {} : { save: 'pending' }) })
    if (state.save !== 'conflict') later()
  },
  // keepMine writes over what another window saved.
  async keepMine() {
    const there = await notebookApi.get(state.nb.id)
    set({ nb: { ...state.nb, rev: there.rev }, save: 'pending' })
    return save()
  },
  async run(ids, conns, { map = null } = {}) {
    if (state.busy || state.all || !state.nb) return {}
    const id = state.nb.id
    const own = map ? new Runner() : (runner = runner || new Runner()) // another stack gets sessions of its own
    const mine = runner
    if (map) runner = own
    const cells = state.nb.cells.filter((c) => !ids || ids.includes(c.id)).filter((c) => !map || c.kind !== 'run')
    set({ all: !ids, errors: {} })
    const end = await runAll(own, cells, (c) => conns.find((x) => x.id === (map ? (map[c.connectionId] || {}).id : c.connectionId)), (cid, out) => {
      if (!state.nb || state.nb.id !== id) return
      if (!out) { set({ busy: cid }); return }
      if (out.error) set({ errors: { ...state.errors, [cid]: out.error } })
      else notebook.change((nb) => ({ cells: applyOutcome(nb.cells, cid, out, { other: !!map }) }))
      set({ busy: '' })
    })
    if (map) { await own.close(); runner = mine }
    if (state.nb && state.nb.id === id) { set({ busy: '', all: false }); held() }
    return end
  },
  stop() { if (runner) runner.stop() },
  async closeSessions() { if (runner) await runner.close(); held() },
}

// addToNotebook puts a cell at the end of the open notebook, or of the one changed last, made when
// there is none. A cell from another page is {kind: 'kept', title, from, text?, engine?, result?}
// where result is {connection, sets: [{columns, rows}]} (snapshot() makes one). It returns
// {id, title}: the notebook it went to.
export async function addToNotebook(cell) {
  await flush()
  const to = await notebookApi.add(state.nb ? state.nb.id : 'latest', cell)
  if (state.nb && state.nb.id === to.id) await open(to.id)
  return to
}
