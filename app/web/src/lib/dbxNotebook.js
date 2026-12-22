// dbxNotebook.js — the Database Explorer's notebook: its API, how its cells run, and the one open
// notebook, kept outside the page so that a Run all goes on while you look at another page.
//
// A cell runs the way a tab does: on a session of its connection, one per connection for the whole
// notebook, so a transaction begun in one cell is still open in the next.
import { useSyncExternalStore } from 'react'
import { watchKey, watchTable } from '../components/dbx/measure/lib.js'
import { buildChartData, cellNumber, cellText, chartSpecFor, dbxApi, request } from './dbxApi.js'
import { applyParams, missingParams, paramsIn } from './dbxParams.js'

const base = '/api/dbexplorer/notebooks'
export const notebookApi = {
  list: () => request('GET', base),
  get: (id) => request('GET', `${base}/${id}`),
  // since(id, rev) is the notebook when it was saved after that revision, else {same: true}.
  since: (id, rev) => request('GET', `${base}/${id}?since=${rev}`),
  create: (nb) => request('POST', base, nb),
  save: (nb) => request('PUT', `${base}/${nb.id}`, nb),
  remove: (id) => request('DELETE', `${base}/${id}`),
  add: (id, cell) => request('POST', `${base}/${id}/cells`, cell),
  targets: (notebook, stackId) => request('POST', `${base}/targets`, { notebook, stackId }),
  runCheck: (p) => request('POST', '/api/dbexplorer/checks/run', p),
  queryRun: (id) => request('GET', `/api/queryrun/runs/${encodeURIComponent(id)}`),
  queryRuns: () => request('GET', '/api/queryrun/history'),
  scenarios: () => request('GET', '/api/queryrun/scenarios'),
  stopRun: (id) => request('POST', `/api/queryrun/runs/${encodeURIComponent(id)}/stop`),
  // A Query Runner cell: started, and read as its outcome per card (app/dexnotebook_runs.go).
  startRun: (cell) => request('POST', `${base}/runs`, { cell }),
  runView: (id) => request('GET', `${base}/runs/${encodeURIComponent(id)}`),
  sample: (p) => request('POST', '/api/dbexplorer/sample', p),
  measurePlan: (p) => request('POST', '/api/dbexplorer/plan/measure', p),
  // The notebooks that ship: one is opened as a copy.
  builtins: () => request('GET', `${base}/builtin`),
  copyBuiltin: (p) => request('POST', `${base}/builtin`, p),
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
export const isRunnable = (c) => ['query', 'check', 'watch', 'run'].includes(c.kind)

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

// checkResult is a check's answer as a result. One that does not apply here, or was never tried on
// this version, says so and is not an error.
export function checkResult(d, conn, about) {
  const res = d.result || {}
  return snapshot({
    ...res, error: d.reason ? undefined : d.error || res.error,
    warnings: [d.reason, ...(d.notes || []).map((n) => `Row ${n.row + 1}: ${n.text}`)].filter(Boolean),
  }, conn, about)
}

// mongoRequest reads a MongoDB cell: its request as JSON, or null for shell text.
export function mongoRequest(text) {
  if (!String(text || '').trim().startsWith('{')) return null
  try { return JSON.parse(text) } catch { return null }
}

const pickNames = (from, names) => Object.fromEntries(names.filter((n) => (from || {})[n] !== undefined).map((n) => [n, from[n]]))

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
  // A statement with parameters is kept as it was typed, with their values beside it.
  const typed = tab.ran && tab.ran.text ? tab.ran.text : ''
  const names = paramsIn(typed || text || '', engine)
  if (names.length) text = typed || text
  return newCell('query', {
    text, engine, connectionId: tab.connectionId, connection: connName(conn), database: tab.database || '', schema: tab.schema || '',
    limit: Number(tab.limit) || undefined, ...(plan ? { explain: true } : {}),
    ...(names.length ? { params: pickNames(tab.params, names), paramTypes: pickNames(tab.paramTypes, names) } : {}),
    ...(res ? { result: snapshot(res, conn, { database: tab.database }) } : {}),
  })
}

// cellRequest is what a query cell submits.
export function cellRequest(cell, connectionId) {
  const req = {
    connectionId, database: cell.database || '', schema: cell.schema || '', limit: Number(cell.limit) || 500,
    explain: !!cell.explain, queryId: `nb-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
  }
  const text = applyParams(cell.text, cell.params || {}, { engine: cell.engine, types: cell.paramTypes })
  const mongo = cell.engine === 'mongodb' ? mongoRequest(text) : null
  if (mongo) req.mongo = mongo
  else if (cell.engine === 'valkey' || cell.engine === 'mongodb') req.command = text
  else req.sql = text
  return req
}

// noValue names the parameters of a cell's statement that have no value yet.
export const noValue = (cell) => (cell.engine ? missingParams(cell.text || '', cell.params, cell.paramTypes, cell.engine) : [])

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

// ------------------------------------------------------------------ watch

export const WATCH_EVERY = 2
export const WATCH_FOR = 60
const WATCH_LINES = 60
const WATCH_KEEP = 120

const thin = (v, n) => (v.length <= n ? v : Array.from({ length: n }, (_, i) => v[Math.floor((i * (v.length - 1)) / (n - 1))]))

// WatchLog gathers a watch's readings as a notebook keeps them: a line for each number, by its row
// and column. key is the column that names a row, -1 for its position (measure/lib.js watchKey).
export class WatchLog {
  constructor() { this.lines = new Map(); this.n = 0; this.first = 0; this.last = 0; this.names = '' }

  add({ columns, rows }, key, at) {
    const names = columns.join('\u0000')
    if (this.n && names !== this.names) return // another result: its numbers are not these
    this.names = names
    if (!this.n) this.first = at
    this.n += 1
    this.last = at
    rows.forEach((r, i) => {
      // One row (SHOW STATUS LIKE one name) is called by its own text.
      const row = key >= 0 ? cellText(r[key]) : rows.length > 1 ? `row ${i + 1}` : String(r.find((v) => typeof v === 'string' && v && cellNumber(v) === null) || '')
      r.forEach((v, c) => {
        const num = c === key ? null : cellNumber(v)
        if (num === null || !Number.isFinite(num)) return
        const id = `${row}\u0000${columns[c]}`
        if (!this.lines.has(id)) this.lines.set(id, { row, column: columns[c], values: [] })
        this.lines.get(id).values.push(num)
      })
    })
  }

  // result has the numbers that moved first.
  result(everyS, forS) {
    const tookS = (this.last - this.first) / 1000
    const all = [...this.lines.values()]
    const moved = (l) => l.values.some((v) => v !== l.values[0])
    const list = [...all.filter(moved), ...all.filter((l) => !moved(l))]
    return {
      everyS, forS, readings: this.n, tookS, more: Math.max(0, list.length - WATCH_LINES),
      lines: list.slice(0, WATCH_LINES).map((l) => ({
        row: l.row, column: l.column, first: l.values[0], last: l.values[l.values.length - 1],
        ...(tookS > 0 && l.values.length > 1 ? { perS: (l.values[l.values.length - 1] - l.values[0]) / tookS } : {}), values: thin(l.values, WATCH_KEEP),
      })),
    }
  }
}

// ------------------------------------------------------------------ Query Runner cells

// connIdOfRunner is the Explorer's id of a server the Query Runner names (lib/dbxLoop.js
// runnerNodeId, the other way).
export function connIdOfRunner(stackId, nodeId) {
  const id = String(nodeId || '')
  if (!id || !stackId) return ''
  if (id.startsWith('proxy:')) return id.slice(6)
  if (id.startsWith('k8s:')) { const i = id.indexOf('/'); return `${stackId}~k8s~${id.slice(4, i)}~${id.slice(i + 1)}` }
  const i = id.indexOf('#')
  return i < 0 ? `${stackId}~n~${id}` : `${stackId}~aio~${id.slice(0, i)}~${id.slice(i + 1)}`
}

// runCell is a Query Runner cell from cards: what a hand-off made, or a finished run's. name says
// where a card runs, {connection, engine}.
export function runCell({ name = '', cards, spec = {}, about = () => ({}), ref = '', run }) {
  return newCell('run', {
    title: name, ...(ref ? { ref } : {}), ...(run ? { run } : {}),
    spec: { ...spec, name: name || spec.name || 'From a notebook', cards },
    servers: Object.fromEntries(cards.filter((c) => c.nodeId && c.stackId).map((c) => [c.id, { connectionId: connIdOfRunner(c.stackId, c.nodeId), connection: '', engine: '', ...about(c) }])),
  })
}

// runCellOf is a run cell from a run as the Query Runner has it, so that it can run again.
export function runCellOf(v) {
  const spec = v.scenarioSpec || {}
  const seen = Object.fromEntries((v.cards || []).map((c) => [c.id, c]))
  const { name, cards = [], ...rest } = spec
  if (!cards.length) return newCell('run', { title: v.scenario || '', ref: v.id })
  return runCell({ name: v.scenario || name || '', cards, spec: rest, ref: v.id, about: (c) => {
    const s = seen[c.id] || {}
    return { connection: [s.stackName, s.server].filter(Boolean).join(' · '), engine: s.engine || '' }
  } })
}

// ------------------------------------------------------------------ results beside one another

const plain = (names, rows) => ({ kind: 'rows', columns: names.map((name) => ({ name, semanticType: 'string' })), rows, rowCount: rows.length })

// asResult is a watch's or a run's outcome as a result, for the place beside the kept one.
export function asResult(out, conn) {
  if (out.watch) {
    return { ...(out.result || {}), sets: [plain(['', 'Column', 'First', 'Last', 'Per second'], out.watch.lines.map((l) => [l.row || '', l.column, l.first, l.last, l.perS === undefined ? null : Math.round(l.perS * 100) / 100]))] }
  }
  if (out.run) {
    return {
      at: out.run.start || new Date().toISOString(), connection: connName(conn), durationMs: out.run.durationMs, warnings: out.run.expect || [],
      sets: [plain(['Card', 'Server', 'Sessions', 'Runs', 'Failed', 'p50 ms', 'p95 ms', 'Errors', 'Waited for'], (out.run.cards || []).map((c) => [c.label, c.server, c.sessions, c.completed, c.failed, c.p50Ms, c.p95Ms, c.errors || '', c.waits || '']))],
    }
  }
  return out.result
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

  // wait sleeps, and ends early when the runner is stopped.
  async wait(ms) {
    const until = Date.now() + ms
    while (!this.stopped && Date.now() < until) await new Promise((r) => { setTimeout(r, Math.min(200, Math.max(0, until - Date.now()))) })
  }

  // run returns {result} or {error}, with {watch} for a watch and {run, ref} for a Query Runner
  // run. progress(patch) hears of a watch or a run that is still going.
  async run(cell, conn, progress = () => {}) {
    if (cell.kind === 'run') return this.runCards(cell, progress)
    if (!conn) return { error: cell.connectionId ? `${cell.connection || 'This connection'} is not running. Pick another connection for this cell.` : 'Pick a connection for this cell.' }
    if (!this.versions.has(conn.id)) {
      const d = await this.api.connection(conn.id).catch(() => null)
      this.versions.set(conn.id, (d && d.connection && d.connection.version) || '')
    }
    const about = { database: cell.database, version: this.versions.get(conn.id) }
    if (cell.kind === 'check') {
      const d = await this.api.runCheck({ connectionId: conn.id, checkId: cell.ref, database: cell.database || '' })
      return { text: d.statement || '', result: checkResult(d, conn, about) }
    }
    if (!String(cell.text || '').trim()) return { error: 'This cell is empty.' }
    if (cell.text.includes(MASK) || Object.values(cell.params || {}).includes(MASK)) return { error: 'A password in this statement is masked. Write it again to run the cell.' }
    const no = noValue(cell)
    if (no.length) return { error: `${no.map((n) => `:${n}`).join(', ')} ${no.length === 1 ? 'has' : 'have'} no value.` }
    if (cell.engine === 'mongodb' && cell.text.trim().startsWith('{') && !cellRequest(cell, conn.id).mongo) return { error: 'The request is not valid JSON.' }
    const { key, session, error } = await this.session(conn.id, conn.engine, cell.database)
    if (error) return { result: snapshot({ error }, conn, about) }
    const req = cellRequest(cell, conn.id)
    this.queryId = req.queryId
    if (session) req.sessionId = session.id
    const back = (d) => {
      if (d.sessionEnded) this.sessions.delete(key)
      else if (d.session) this.sessions.set(key, d.session)
    }
    try {
      if (cell.kind === 'watch') return await this.watch(cell, conn, req, about, back, progress)
      if (cell.measured) {
        // Run all asked about cells that change something; this one is rolled back.
        const d = await this.api.measurePlan({ ...req, explain: false, confirm: true })
        back(d)
        return { result: snapshot({ ...(d.result || {}), ...(d.error ? { error: d.error } : {}), session: d.session }, conn, about) }
      }
      const res = await this.api.query(req)
      back(res)
      return { result: snapshot(res, conn, about) }
    } finally { this.queryId = '' }
  }

  async watch(cell, conn, req, about, back, progress) {
    const every = Math.min(300, Math.max(1, Number(cell.everyS) || WATCH_EVERY))
    const long = Math.min(1800, Math.max(1, Number(cell.forS) || WATCH_FOR))
    const log = new WatchLog()
    const until = Date.now() + long * 1000
    let key = null
    let last = null
    do {
      const d = await this.api.sample({ ...req, explain: false })
      back(d)
      const err = d.error || (d.result && d.result.error)
      if (err) return { result: snapshot({ error: err }, conn, about), ...(log.n ? { watch: log.result(every, long) } : {}) }
      const t = watchTable(d.result)
      if (key === null) key = watchKey(t)
      log.add(t, key, d.at)
      last = snapshot({ ...d.result, session: d.session }, conn, about)
      progress({ watch: log.result(every, long) })
      if (Date.now() + every * 1000 > until) break
      await this.wait(every * 1000)
    } while (!this.stopped)
    return { result: last, watch: log.result(every, long) }
  }

  async runCards(cell, progress) {
    let id = cell.ref
    if (cell.spec || cell.scenario) {
      id = (await this.api.startRun(cell)).runId
      this.runId = id
    }
    if (!id) return { error: 'Pick a scenario or a run first.' }
    try {
      for (let asked = false; ;) {
        const run = await this.api.runView(id)
        if (run.phase === 'finished' || !this.runId) {
          const bad = ['failed', 'stopped'].includes(run.outcome) && this.runId ? run.message || `The run ${run.outcome === 'failed' ? 'failed' : 'was stopped'}.` : ''
          return { run, ref: id, ...(bad ? { error: bad } : {}) }
        }
        progress({ run })
        if (this.stopped && !asked) { asked = true; await this.api.stopRun(id).catch(() => {}) }
        if (asked) await new Promise((r) => { setTimeout(r, 500) })
        else await this.wait(1000)
      }
    } finally { this.runId = '' }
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

// runAll runs the cells in order and stops at the first that fails; a check only reads, so the
// cells after one that failed still run. connFor gives a cell's connection; on(id, outcome) hears
// each start (null) and end, and progress(id, patch) what a long one has so far. It returns the
// cell it stopped at.
export async function runAll(runner, cells, connFor, on, progress = () => {}) {
  let bad = null
  runner.stopped = false
  for (const c of cells.filter(isRunnable)) {
    if (runner.stopped) return { stoppedAt: c.id, why: 'stopped' }
    on(c.id, null)
    let out
    try { out = await runner.run(c, connFor(c), (p) => progress(c.id, p)) } catch (e) { out = { error: e.message } }
    on(c.id, out)
    if (!failed(out)) continue
    if (c.kind !== 'check') return { stoppedAt: c.id, why: 'failed' }
    bad = bad || { why: 'checks' }
  }
  return bad || {}
}

// applyOutcome is the notebook after a cell ran. On another stack the result goes beside the kept
// one; charts of the cell are drawn again.
export function applyOutcome(cells, id, out, { other = false, conn = null } = {}) {
  const next = cells.map((c) => {
    if (c.id !== id) return c
    if (other) return out.result || out.watch || out.run ? { ...c, other: asResult(out, conn) } : c
    return {
      ...c, ...(out.run ? { run: out.run, ref: out.ref || c.ref } : {}), ...(out.watch ? { watch: out.watch } : {}),
      ...(out.result ? { result: out.result } : {}), ...(out.text ? { text: out.text } : {}),
    }
  })
  return other ? next : next.map((c) => (c.kind === 'chart' && c.chart && c.chart.from === id ? { ...c, chart: chartOf(c, next) } : c))
}

// onStack is a cell with its connections replaced by their stand-ins on another stack. A cell that
// names none (a check of a notebook that ships) takes its engine's.
export function onStack(cell, map) {
  const to = (id, engine) => map[id || `:${engine}`] || null
  const c = to(cell.connectionId, cell.engine)
  return {
    ...cell, connectionId: c ? c.id : '',
    ...(cell.servers ? { servers: Object.fromEntries(Object.entries(cell.servers).map(([k, s]) => { const t = to(s.connectionId, s.engine); return [k, { connectionId: t ? t.id : '', connection: connName(t), engine: s.engine }] })) } : {}),
  }
}

// toConnection sends every cell of a connection's engine there: {ids, map} for the cells that go, and
// skipped, how many of the others there are. A Query Runner cell goes when all its cards can.
export function toConnection(cells, conn) {
  const ids = []
  const map = {}
  let skipped = 0
  for (const c of cells.filter(isRunnable)) {
    const asks = [...(c.kind === 'run' && !c.connectionId ? [] : [c]), ...Object.values(c.servers || {})]
    if (!asks.length || asks.some((a) => a.engine !== conn.engine)) { skipped += 1; continue }
    ids.push(c.id)
    for (const a of asks) map[a.connectionId || `:${a.engine}`] = conn
  }
  return { ids, map, skipped }
}

export function moveCell(cells, id, by) {
  const i = cells.findIndex((c) => c.id === id)
  const j = i + by
  if (i < 0 || j < 0 || j >= cells.length) return cells
  const next = [...cells]
  ;[next[i], next[j]] = [next[j], next[i]]
  return next
}

// ------------------------------------------------------------------ two people on one notebook

const json = (v) => JSON.stringify(v)

// Base is the notebook as both sides last had it. The server writes a cell its own way, so a cell
// is unchanged here when it reads as it was sent or as it came back.
export class Base {
  constructor(kept, sent = kept) {
    this.title = [kept.title, sent.title]
    this.order = kept.cells.map((c) => c.id)
    this.cells = new Map(kept.cells.map((c, i) => [c.id, [json(c), json(sent.cells[i] || c)]]))
  }

  mine(c) { return !(this.cells.get(c.id) || []).includes(json(c)) }

  theirs(c) { return (this.cells.get(c.id) || [])[0] !== json(c) }
}

// mergeNotebook takes in what somebody else saved, cell by cell. A cell only one side changed is that
// side's; one both changed is kept as it is here, and named in both with what the other wrote.
export function mergeNotebook(base, mine, theirs) {
  const here = new Map(mine.cells.map((c) => [c.id, c]))
  const there = new Map(theirs.cells.map((c) => [c.id, c]))
  const both = []
  const out = new Map()
  for (const c of theirs.cells) {
    const m = here.get(c.id)
    if (!m) { if (!base.cells.has(c.id) || base.theirs(c)) out.set(c.id, c); continue } // deleted here, unless they went on with it
    if (!base.mine(m)) out.set(c.id, c)
    else {
      out.set(c.id, m)
      if (base.theirs(c) && json(c) !== json(m)) both.push({ id: c.id, theirs: c })
    }
  }
  for (const c of mine.cells) {
    if (there.has(c.id) || (base.cells.has(c.id) && !base.mine(c))) continue
    out.set(c.id, c)
    if (base.cells.has(c.id)) both.push({ id: c.id, theirs: null }) // they deleted it
  }
  // The order is theirs when they moved something, and else the one here. A cell the other side does
  // not have comes after the one it followed.
  const moved = json(theirs.cells.map((c) => c.id).filter((id) => base.cells.has(id))) !== json(base.order.filter((id) => there.has(id)))
  const [first, second] = moved ? [theirs.cells, mine.cells] : [mine.cells, theirs.cells]
  const order = first.map((c) => c.id).filter((id) => out.has(id))
  second.forEach((c, i) => {
    if (!out.has(c.id) || order.includes(c.id)) return
    const after = second.slice(0, i).reverse().find((x) => order.includes(x.id))
    order.splice(after ? order.indexOf(after.id) + 1 : 0, 0, c.id)
  })
  return { nb: { ...theirs, title: base.title.includes(mine.title) ? theirs.title : mine.title, cells: order.map((id) => out.get(id)) }, both }
}

// ------------------------------------------------------------------ the open notebook

// base is what was last read or saved, both the cells that two people changed, and watching a guest
// of a shared session who may only look: nothing of theirs is saved.
let state = { list: null, nb: null, base: null, both: [], watching: false, busy: '', all: false, errors: {}, live: {}, builtins: [], save: 'saved', message: '', held: [] }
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
    if (!state.nb || state.nb.id !== id || state.save !== 'pending' || state.watching) return
    const sent = state.nb
    set({ save: 'saving' })
    try {
      const kept = await notebookApi.save(sent)
      if (!state.nb || state.nb.id !== id) return
      const changed = state.nb.cells !== sent.cells || state.nb.title !== sent.title
      set({ nb: { ...state.nb, rev: kept.rev, updatedAt: kept.updatedAt }, base: new Base(kept, sent), save: changed ? 'pending' : 'saved' })
      if (changed) later()
    } catch (e) {
      if (e.status !== 409) { set({ save: e.status === 404 ? 'gone' : 'error', message: e.message }); return }
      try { takeIn(await notebookApi.get(id)) } catch (x) { set({ save: 'error', message: x.message }) }
    }
  })
  return saving
}

// takeIn merges what somebody else saved into what is on screen, and saves the outcome when it is
// not the same.
function takeIn(theirs) {
  if (!state.nb || state.nb.id !== theirs.id) return
  const { nb, both } = state.watching ? { nb: theirs, both: [] } : mergeNotebook(state.base, state.nb, theirs)
  const same = json(nb.cells) === json(theirs.cells) && nb.title === theirs.title
  const ids = new Set(both.map((b) => b.id))
  set({ nb, base: new Base(theirs), both: [...state.both.filter((b) => !ids.has(b.id)), ...both], save: same ? 'saved' : 'pending', message: '' })
  if (!same) later()
  if ((state.list || []).some((n) => n.id === nb.id && n.title !== nb.title)) list()
}

function later() { clearTimeout(timer); timer = setTimeout(save, 700) }

async function list() {
  if (!state.builtins.length) notebookApi.builtins().then((b) => set({ builtins: b || [] })).catch(() => {}) // the rest works without them
  try { set({ list: await notebookApi.list() }) } catch (e) { set({ list: state.list || [], message: e.message }) }
}

const flush = () => (state.save === 'pending' ? save() : saving)

function held() { set({ held: runner ? [...runner.sessions.values()].filter((s) => s.id) : [] }) }

async function open(id) {
  if (state.all || state.busy) runner.stop()
  await flush()
  if (runner && !(state.nb && state.nb.id === id)) { runner.close(); runner = null }
  try {
    const nb = await notebookApi.get(id)
    set({ nb, base: new Base(nb), both: [], errors: {}, save: 'saved', message: '' })
    held()
  } catch (e) { set({ nb: null, message: e.message }) }
}

export const notebook = {
  list, open, flush,
  now: () => state,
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
  // copyBuiltin opens a copy of a notebook that ships, on a connection when it is of its engine.
  async copyBuiltin(id, conn, database = '') {
    const b = state.builtins.find((n) => n.id === id)
    await flush()
    const mine = conn && b && b.cells.some((c) => c.engine === conn.engine)
    const nb = await notebookApi.copyBuiltin({ id, ...(mine ? { connectionId: conn.id, database } : {}) })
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
    if (!state.nb || state.watching) return
    set({ nb: { ...state.nb, ...(typeof patch === 'function' ? patch(state.nb) : patch) }, ...(state.save === 'gone' ? {} : { save: 'pending' }) })
    if (state.save !== 'gone') later()
  },
  // look asks whether somebody else saved the notebook since, and takes it in.
  async look() {
    const nb = state.nb
    if (!nb || !['saved', 'pending'].includes(state.save)) return
    let theirs
    try { theirs = await notebookApi.since(nb.id, nb.rev) } catch (e) { if (e.status === 404 && state.nb && state.nb.id === nb.id) set({ save: 'gone', message: e.message }); return }
    // A save of our own that ended meanwhile is newer than this answer.
    if (!theirs.same && state.nb && state.nb.id === nb.id && state.save !== 'saving' && theirs.rev > state.nb.rev) takeIn(theirs)
  },
  // settle ends what is said about a cell two people changed: with theirs, or as it is.
  settle(id, take) {
    const b = state.both.find((x) => x.id === id)
    set({ both: state.both.filter((x) => x.id !== id) })
    if (b && take) notebook.change((nb) => ({ cells: b.theirs ? nb.cells.map((c) => (c.id === id ? b.theirs : c)) : nb.cells.filter((c) => c.id !== id) }))
  },
  // watch says whether this browser may only look. What it had not saved by then is let go.
  watch(on) {
    if (on === state.watching) return
    const unsaved = state.save !== 'saved'
    clearTimeout(timer)
    set({ watching: on, both: [], ...(on ? { save: 'saved' } : {}) })
    if (on && unsaved && state.nb) open(state.nb.id)
  },
  // copy keeps a notebook somebody else deleted, as a new one.
  async copy() {
    const nb = state.nb
    set({ save: 'saved' })
    await notebook.create({ ...nb, id: '', rev: 0 })
  },
  async run(ids, conns, { map = null } = {}) {
    if (state.busy || state.all || !state.nb || state.watching) return {}
    const id = state.nb.id
    const own = map ? new Runner() : (runner = runner || new Runner()) // another stack gets sessions of its own
    const mine = runner
    if (map) runner = own
    const cells = state.nb.cells.filter((c) => !ids || ids.includes(c.id)).map((c) => (map ? onStack(c, map) : c))
    set({ all: !ids, errors: {}, live: {} })
    const connFor = (c) => conns.find((x) => x.id === c.connectionId)
    const end = await runAll(own, cells, connFor, (cid, out) => {
      if (!state.nb || state.nb.id !== id) return
      if (!out) { set({ busy: cid }); return }
      if (out.error) set({ errors: { ...state.errors, [cid]: out.error } })
      notebook.change((nb) => ({ cells: applyOutcome(nb.cells, cid, out, { other: !!map, conn: connFor(cells.find((c) => c.id === cid)) }) }))
      set({ busy: '', live: {} })
    }, (cid, patch) => { if (state.nb && state.nb.id === id) set({ live: { [cid]: patch } }) })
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
