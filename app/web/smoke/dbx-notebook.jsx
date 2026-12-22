// Render and logic checks for the Explorer's Notebook, History, kept tabs and result actions.
import { renderToString } from 'react-dom/server'
import { NotebookCell, KeptSet, RunTable } from '../src/components/dbx/NotebookCell.jsx'
import { setCellMode } from '../src/components/dbx/rowsMode.js'
import { NotebookPane, cellTab } from '../src/components/dbx/NotebookPane.jsx'
import { Compare, HistoryPane, Spark, entryTab, trendText } from '../src/components/dbx/HistoryPane.jsx'
import { ResultActions, targets } from '../src/components/dbx/ResultActions.jsx'
import { MASK, Runner, WatchLog, applyOutcome, cellRequest, chartOf, connIdOfRunner, moveCell, onStack, runAll, runCell, runCellOf, tabCell } from '../src/lib/dbxNotebook.js'
import { KeptTabs, tabToKeep, tabsFromKept } from '../src/lib/dbxTabs.js'
import { activityCell, checkCell, compareCell, costCell, dataGrid, memberGrid, pictureCell, planCell, planPair, repeatCell, runGrid, waitCell, watchCell } from '../src/lib/dbxKeep.js'
import { SaveDialog, SavedPanel, checkDraft, folders, savedDraft, savedTab } from '../src/components/dbx/SavedPanel.jsx'
import { KeepButton } from '../src/components/dbx/KeepButton.jsx'
import { WaitSummary } from '../src/components/dbx/WaitPanel.jsx'
import { changes } from '../src/components/dbx/NotebookPane.jsx'
import { runnerNodeId } from '../src/lib/dbxLoop.js'

const noop = () => {}
const must = (ok, what) => { if (!ok) throw new Error(what) }
const has = (html, ...want) => { for (const w of want) must(html.includes(w), `no ${w} in ${html.slice(0, 600)}`) }
const conn = { id: '1~n~a', stackId: 1, stackName: 'lab', nodeId: 'a', label: 'ps-1', engine: 'mysql', product: 'Percona Server', version: '8.4' }
const set = { kind: 'rows', columns: [{ name: 'k', semanticType: 'string' }, { name: 'n', semanticType: 'integer' }], rows: [['a', 1], ['b', null]], rowCount: 2, statement: 'select k, n from t' }

// server answers like the API, and remembers what it was asked.
const server = (answers = {}) => {
  const log = []
  let n = 0
  return {
    log, closed: [],
    connection: async () => ({ connection: { version: '8.4.3' } }),
    sessionOpen: async (p) => { n += 1; log.push(['open', p.connectionId]); return { session: { id: `s${n}`, connectionId: p.connectionId, tx: { state: 'none' } } } },
    sessionClose: async (id) => { log.push(['close', id]) },
    query: async (r) => { log.push([r.sessionId, r.sql || r.command || r.mongo]); return answers[r.sql] || { durationMs: 1, sets: [set], session: { id: r.sessionId, server: 'ps-1:3306', tx: { state: 'open' } } } },
    cancel: async () => {},
  }
}
const q = (id, text, p = {}) => ({ id, kind: 'query', text, engine: 'mysql', connectionId: conn.id, ...p })

export const checks = [
  ['dbx notebook: run all holds one session per connection and stops at the first failure', async () => {
    const api = server({ bad: { sets: [], error: { message: 'no such table' }, session: { id: 's1', tx: { state: 'open' } } } })
    const r = new Runner(api)
    let cells = [{ id: 'n', kind: 'note', text: 'x' }, q('1', 'begin'), q('2', 'select 1', { connectionId: '1~n~b' }), q('3', 'bad'), q('4', 'never')]
    const end = await runAll(r, cells, (c) => ({ ...conn, id: c.connectionId }), (id, out) => { if (out) cells = applyOutcome(cells, id, out) })
    must(end.stoppedAt === '3' && end.why === 'failed', JSON.stringify(end))
    must(JSON.stringify(api.log) === JSON.stringify([['open', '1~n~a'], ['s1', 'begin'], ['open', '1~n~b'], ['s2', 'select 1'], ['s1', 'bad']]), JSON.stringify(api.log))
    must(cells[1].result.server === 'ps-1:3306' && cells[1].result.version === '8.4.3' && cells[3].result.error && !cells[4].result, 'results')
    await r.close()
    must(api.log.length === 7, 'both sessions are closed')
  }],
  ['dbx notebook: a masked password, an empty cell and a connection that is gone do not run', async () => {
    const api = server()
    const r = new Runner(api)
    must((await r.run(q('1', `create user u identified by '${MASK}'`), conn)).error.includes('masked'), 'masked')
    must((await r.run(q('1', ' '), conn)).error.includes('empty'), 'empty')
    must((await r.run(q('1', 'select 1', { connection: 'lab · ps-9' }), undefined)).error.includes('ps-9 is not running'), 'gone')
    must((await r.run(q('1', '{bad', { engine: 'mongodb' }), conn)).error.includes('JSON'), 'json')
    must(!api.log.some((l) => l[0] !== 'open'), 'nothing was sent')
  }],
  ['dbx notebook: cells are requests, tabs are cells, and back', () => {
    must(cellRequest({ engine: 'valkey', text: 'GET a' }, 'c').command === 'GET a', 'valkey')
    must(cellRequest({ engine: 'mongodb', text: '{"collection":"o"}' }, 'c').mongo.collection === 'o', 'mongo')
    must(cellRequest({ engine: 'mongodb', text: 'db.o.find()' }, 'c').command === 'db.o.find()', 'shell')
    const tab = { connectionId: 'c', sql: 'select 1; select k, n from t', limit: 100, view: 'results', mongo: { collection: 'o', operation: 'find', filter: '{"a":1}' } }
    const c = tabCell(tab, conn, { durationMs: 2, sets: [set] })
    must(c.text === set.statement && c.result.sets[0].rows.length === 2, JSON.stringify(c))
    const m = tabCell({ ...tab, sql: '' }, { ...conn, engine: 'mongodb' }, null)
    must(cellTab(m).mongo.collection === 'o' && JSON.parse(cellTab(m).mongo.filter).a === 1, m.text)
  }],
  ['dbx notebook: a chart is drawn again when its cell runs, a result elsewhere goes beside', () => {
    const cells = [q('1', 'x'), { id: '2', kind: 'chart', chart: { from: '1' } }]
    const ran = applyOutcome(cells, '1', { result: { sets: [set] } })
    must(ran[1].chart.points.length === 2 && ran[1].chart.points[0].x === 'a', JSON.stringify(ran[1]))
    const there = applyOutcome(ran, '1', { result: { sets: [] } }, { other: true })
    must(there[0].result.sets.length === 1 && there[0].other && there[1].chart.points.length === 2, 'beside')
    must(chartOf({ chart: { from: 'gone' } }, cells).points.length === 0, 'gone')
    must(moveCell(cells, '2', -1)[0].id === '2' && moveCell(cells, '1', -1) === cells, 'move')
  }],
  ['dbx notebook: every kind of cell renders', () => {
    const all = [q('1', 'select 1', { result: { at: '2026-01-01T00:00:00Z', connection: 'lab · ps-1', product: 'Percona Server', version: '8.4.3', durationMs: 3, sets: [set], warnings: ['w1'] }, other: { connection: 'two · ps-1', durationMs: 1, error: { message: 'boom' } } }),
      { id: '2', kind: 'note', text: '# Title\n<script>x</script>' }, { id: '3', kind: 'chart', chart: { from: '1' } }, { id: '4', kind: 'check', ref: 'mysql.x', title: 'Locks', connectionId: 'gone', connection: 'old · ps-1' },
      { id: '5', kind: 'run', ref: '7', run: { id: '7', phase: 'finished', scenario: 'hot', outcome: 'done', durationMs: 5000, cards: [{ label: 'A', sessions: 4, completed: 9, p95Ms: 12, waits: 'A row lock on a.t' }], expect: ['Failed: A errors'] } },
      { id: '6', kind: 'kept', from: 'Activity', text: 'a waits for b' }]
    const html = all.map((c, i) => renderToString(<NotebookCell cell={c} index={i} cells={all} conns={[conn]} patch={noop} onRun={noop} onMove={noop} onDuplicate={noop} onDelete={noop} onOpenTab={noop} say={noop} />)).join('')
    has(html, 'Percona Server 8.4.3', '∅', 'w1', 'Run elsewhere', 'boom', '&lt;script&gt;', 'old · ps-1', '(not running)', 'hot', 'Failed: A errors', 'A row lock on a.t', 'Open its timeline', 'a waits for b', 'from ')
    has(renderToString(<KeptSet set={{ columns: [], affectedRows: 3 }} />), '3 rows changed')
    has(renderToString(<RunTable run={{ outcome: 'failed', cards: [] }} />), 'failed')
    has(renderToString(<NotebookPane conns={[conn]} say={noop} openTab={noop} />), 'Reading the notebooks')
  }],
  ['dbx notebook: each result has the switch, kept for the page and not in the notebook', () => {
    const cell = q('sw1', 'select 1', { result: { sets: [set, set] } })
    const draw = () => renderToString(<NotebookCell cell={cell} index={0} cells={[cell]} conns={[conn]} patch={noop} onRun={noop} onMove={noop} onDuplicate={noop} onDelete={noop} onOpenTab={noop} say={noop} />)
    const before = JSON.stringify(cell)
    must(draw().split('How to show the rows').length === 3, 'one for each result')
    must(!draw().includes('aria-label="Row 1"'), 'a table first')
    setCellMode('sw1/kept/0', 'records')
    const html = draw()
    must(html.split('aria-label="Row 1"').length === 2 && html.includes('<table'), 'records in the first alone')
    setCellMode('sw1/kept/0', 'transposed')
    has(draw(), 'Only what differs')
    must(JSON.stringify(cell) === before, 'the cell is as it was')
    must(!renderToString(<KeptSet set={{ columns: [{ name: 'a' }], rows: [] }} />).includes('How to show the rows'), 'no rows, no switch')
  }],
  ['dbx history: groups, trend, compare', () => {
    has(renderToString(<HistoryPane conns={[conn]} say={noop} openTab={noop} />), 'Reading the history', 'Group the same statement')
    has(renderToString(<Spark points={[{ ms: 840 }, { ms: 0.4 }]} />), 'from 840.0 ms to 0.40 ms')
    must(trendText([{ ms: 840 }, { ms: 0.4 }]) === '0.40 ms, was 840.0 ms' && trendText([{ ms: 10 }, { ms: 11 }]) === '', 'trend')
    const e = { id: 1, at: '2026-01-01T00:00:00Z', connection: 'lab · ps-1', engine: 'mysql', statement: 'select 1', durationMs: 840, success: true, rowCount: 1, digest: 'd', firstRow: [{ name: 'n', value: null }] }
    has(renderToString(<Compare a={{ ...e, id: 2, durationMs: 2 }} b={e} onClose={noop} />), 'times faster', 'First row: n', '∅')
    must(entryTab({ ...e, engine: 'valkey' }).command === 'select 1' && entryTab(e).title === 'ps-1', 'tab')
  }],
  ['dbx history: a measured run shows its cost', () => {
    const cost = (n) => ({ headline: `Read ${n} rows to return 1`, groups: [{ title: 'Rows', items: [{ label: 'read', value: n, unit: 'rows' }] }] })
    const e = { id: 1, at: '2026-01-01T00:00:00Z', connection: 'l', engine: 'mysql', statement: 's', durationMs: 1, success: true, digest: 'd', cost: cost(900) }
    has(renderToString(<Compare a={e} b={{ ...e, id: 2, cost: cost(3) }} onClose={noop} />), 'Read 900 rows', 'Rows: read', '3 rows')
  }],
  ['dbx notebook: parameters, a watch, a measured plan, and what does not apply', async () => {
    const asked = []
    let n = 0
    const api = { ...server(), sample: async (r) => { asked.push(r.sql); n += 1; return { at: n * 1000, result: { sets: [{ columns: [{ name: 'v' }, { name: 'n' }], rows: [['a', n * 10], ['b', '5']] }] }, session: { id: 's1', server: 'x' } } },
      measurePlan: async (r) => { asked.push([r.sql, r.confirm, r.explain]); return { result: { sets: [{ kind: 'explain', columns: [{ name: 'EXPLAIN' }], rows: [['-> Rows fetched  (actual time=1..1 rows=1 loops=1)']] }] } } },
      runCheck: async () => ({ reason: 'Not a Galera member.', result: { error: { message: 'x' } }, notes: [] }) }
    const r = new Runner(api)
    must((await r.run(q('1', 'select :a, :b', { params: { a: 1 } }), conn)).error === ':b has no value.', 'no value')
    await r.run(q('1', 'select :a', { params: { a: "x'y" } }), conn)
    must(api.log.some((l) => l[1] === "select 'x''y'"), JSON.stringify(api.log))
    const w = await r.run({ ...q('w', 'select v'), kind: 'watch', everyS: 1, forS: 2 }, conn)
    must(w.watch.readings >= 2 && w.watch.lines[0].row === 'a' && w.watch.lines[0].perS === 10 && w.watch.lines[1].row === 'b' && w.result.sets.length === 1, JSON.stringify(w.watch))
    const p = await r.run(q('p', 'select 1', { explain: true, measured: true }), conn)
    must(JSON.stringify(asked[asked.length - 1]) === '["select 1",true,false]' && p.result.sets[0].kind === 'explain', JSON.stringify(asked))
    const k = await r.run({ id: 'k', kind: 'check', ref: 'x' }, conn)
    must(!k.result.error && k.result.warnings[0] === 'Not a Galera member.', JSON.stringify(k))
    const done = applyOutcome([{ id: 'w', kind: 'watch' }], 'w', w)
    must(done[0].watch && applyOutcome([{ id: 'w', kind: 'watch' }], 'w', w, { other: true })[0].other.sets[0].rows.length === 2, 'beside')
    has(renderToString(<NotebookCell cell={done[0]} index={0} cells={done} conns={[]} patch={noop} say={noop} />), ' readings', '+10/s', 'no change')
  }],
  ['dbx notebook: a check that fails does not stop the rest, a run is started, waited for and stopped', async () => {
    const cells = [{ id: 'k', kind: 'check', ref: 'x' }, { id: 'r', kind: 'run', scenario: 'hot' }]
    let polls = 0
    const api = { ...server(), runCheck: async () => ({ error: { message: 'refused' } }), startRun: async (c) => { must(c.scenario === 'hot', 'cell'); return { runId: 'r9' } },
      runView: async () => { polls += 1; return { id: 'r9', phase: polls > 1 ? 'finished' : 'running', outcome: 'done', cards: [] } }, stopRun: async () => { throw new Error('not asked') } }
    const heard = []
    const seen = []
    const end = await runAll(new Runner(api), cells, () => conn, (id, out) => { if (out) heard.push([id, out]) }, (id) => seen.push(id))
    must(end.why === 'checks' && heard[1][1].ref === 'r9' && heard[1][1].run.outcome === 'done' && seen.join() === 'r', JSON.stringify([end, heard, seen]))
    // Stopped: the run is asked to stop, and its outcome is still kept.
    const r = new Runner({ ...api, runView: async () => ({ id: 'r9', phase: r.stopAsked ? 'finished' : 'running', outcome: 'stopped', cards: [] }), stopRun: async () => { r.stopAsked = true } })
    setTimeout(() => r.stop(), 50)
    const out = await r.run(cells[1])
    must(out.run.outcome === 'stopped' && out.error.includes('stopped'), JSON.stringify(out))
  }],
  ['dbx notebook: runs name the servers of their cards, and move with the notebook', () => {
    for (const c of [{ id: '3~n~x', nodeId: 'x' }, { id: '3~hap~h~write', nodeId: 'h', kind: 'haproxy-write' }, { id: '3~aio~a~pg1', nodeId: 'a' }, { id: '3~aio~a~px1.client', nodeId: 'a', kind: 'proxysql' }, { id: '3~k8s~f~svc', nodeId: 'f' }]) must(connIdOfRunner(3, runnerNodeId(c)) === c.id, c.id)
    const v = { id: '5', scenario: 'pair', scenarioSpec: { name: 'pair', cards: [{ id: 'a', sql: 'DELETE FROM t', stackId: 1, nodeId: 'a' }], expect: [{ card: 'a' }] }, cards: [{ id: 'a', stackName: 'lab', server: 'ps-1', engine: 'mysql' }] }
    const cell = runCellOf(v)
    must(cell.servers.a.connectionId === '1~n~a' && cell.servers.a.connection === 'lab · ps-1' && cell.spec.expect.length === 1 && cell.ref === '5', JSON.stringify(cell))
    must(changes(cell) && !changes(runCell({ cards: [{ id: 'x', sql: 'SELECT 1' }] })), 'asked about')
    must(changes({ kind: 'query', engine: 'mysql', explain: true, measured: true, text: 'update t set a=1' }) && !changes({ kind: 'query', engine: 'mysql', explain: true, text: 'delete from t' }) && changes({ kind: 'query', engine: 'mongodb', text: 'db.a.drop()' }), 'changes')
    const there = onStack(cell, { '1~n~a': { id: '2~n~z', stackName: 'two', label: 'ps-1' } })
    must(there.servers.a.connectionId === '2~n~z' && there.servers.a.connection === 'two · ps-1', JSON.stringify(there))
    must(onStack({ kind: 'check', engine: 'mysql' }, { ':mysql': { id: 'z' } }).connectionId === 'z', 'a cell without a connection')
  }],
  ['dbx keep: a cell from every page', () => {
    const members = [{ label: 'a', role: 'primary' }, { label: 'b' }, { label: 'c', error: { message: 'down' } }]
    const rows = [{ name: 'x', cells: ['1', '2', null], odd: [1], differs: true }, { name: 'same', cells: ['1', '1', null] }, { name: 'id', cells: ['1', '2', null], differs: true, expected: 'its own' }]
    const g = memberGrid({ conn, title: 'Settings', members, rows, first: 'Setting', notes: ['n'] })
    must(JSON.stringify(g.result.marks) === '[[0,2]]' && g.result.sets[0].rows.length === 2 && g.result.sets[0].rows[0][3] === 'not read' && g.result.warnings.some((w) => w.includes('c was not read')), JSON.stringify(g))
    const run = (label, r, error) => ({ id: label, label, result: error ? { error } : { sets: [{ columns: [{ name: 'k' }, { name: 'v' }], rows: r }] } })
    const rg = runGrid({ conn, sql: 'select', runs: [run('a', [['x', 1], ['y', 2]]), run('b', [['x', 3], ['y', 2]])] })
    must(rg.text === 'select' && rg.result.sets[0].rows.length === 2 && rg.result.marks.length === 2, JSON.stringify(rg))
    must(runGrid({ conn, runs: [{ id: 'a', label: 'a', result: { sets: [{ affectedRows: 3 }] } }] }).result.sets[0].rows[0][1] === '3 rows changed', 'no rows')
    const d = dataGrid({ conn, scope: { database: 'd', name: 't' }, d: { cluster: { members }, rows, key: ['id'], differ: 1, ranges: 2, read: 9, note: '' } })
    must(d.result.warnings[0].includes('1 of 2 ranges differ'), JSON.stringify(d))
    const c = checkCell({ conn, check: { id: 'mysql-x', title: 'X' }, out: { statement: 's', result: { sets: [set] }, notes: [{ row: 0, text: 'look' }] } })
    must(c.kind === 'check' && c.ref === 'mysql-x' && c.result.warnings[0] === 'Row 1: look', JSON.stringify(c))
    const act = { sessions: [{ id: '5', statement: 'UPDATE t' }, { id: '6', user: 'app', command: 'Sleep', timeSec: 9, trxAgeSec: 12, history: ['DELETE FROM t'] }], waits: [{ waiter: '5', blocker: '6', kind: 'row', object: 'a.t', waitSec: 3 }], ddl: [], held: [] }
    const lock = activityCell({ conn, d: act, view: 'blocking' })
    must(lock.locks[0].holder.statement === 'DELETE FROM t' && lock.locks[0].holder.idle && lock.locks[0].waitMs === 3000, JSON.stringify(lock))
    must(activityCell({ conn, d: act, view: 'trx' }).result.sets[0].rows.length === 1 && activityCell({ conn, d: act, view: 'sessions' }).result.sets[0].rows.length === 2 && activityCell({ conn, d: act, view: 'ddl' }).kind === 'kept', 'activity')
    const wait = waitCell({ conn, tab: { ranSql: 'UPDATE t' }, view: { kind: 'row', sentence: 'Waiting for a row.', serverId: '5', elapsedMs: 1, thing: { text: 'a row in a.t' }, holder: { id: '6', idle: true, statement: 'x' }, queries: ['q'] } })
    must(wait.locks[0].statement === 'UPDATE t' && !wait.locks[0].queries, JSON.stringify(wait))
    const plan = { kind: 'explain', statement: 'EXPLAIN FORMAT=TREE select 1', columns: [{ name: 'EXPLAIN' }], rows: [['-> Rows fetched before execution  (cost=0..0 rows=1) (actual time=1..1 rows=1 loops=1)']] }
    const pc = planCell({ conn, tab: { connectionId: conn.id, sql: 'select 1', explain: { sets: [plan] } } })
    must(pc.kind === 'query' && pc.explain && pc.measured && pc.text === 'select 1' && pc.result.sets.length === 1, JSON.stringify(pc))
    const pair = planPair({ conn, a: { label: 'one', text: 'x' }, b: { label: 'two', text: 'y' } })
    const cmp = compareCell({ conn, name: (s) => s.database, res: { left: { database: 'l' }, right: { database: 'r' }, notes: [], diffs: [{ kind: 'table', name: 't', state: 'differs', items: [{ kind: 'column', name: 'c', state: 'left', left: 'int' }] }, { kind: 'view', name: 'v', state: 'right', right: 'select' }] } })
    must(cmp.result.sets[0].rows.length === 2 && cmp.result.sets[0].rows[0][2] === 'column c: only on the left', JSON.stringify(cmp))
    const pic = pictureCell({ conn, cat: { database: 'shop' }, text: 'erDiagram', svg: '<svg xmlns="http://www.w3.org/2000/svg"><script>1</script></svg>' })
    const cost = costCell({ tab: { ranSql: 's' }, conn, amount: (i) => String(i.value), res: { durationMs: 2, extra: { cost: { headline: 'Read 9 rows', groups: [{ title: 'Rows', items: [{ label: 'read', value: 9 }] }], notes: ['page counts are server wide'] } } } })
    must(cost.title === 'Read 9 rows' && cost.result.sets[0].rows[0][2] === '9' && cost.result.warnings.length === 1, JSON.stringify(cost))
    const rep = repeatCell({ tab: { ranSql: 's' }, conn, fmt: (v) => `${v} ms`, r: { runs: 5, asked: 9, stopped: 'early', firstMs: 4, minMs: 1, medianMs: 2, p95Ms: 3, maxMs: 4 } })
    const log = new WatchLog()
    log.add({ columns: ['n'], rows: [[1]] }, -1, 0); log.add({ columns: ['n'], rows: [[5]] }, -1, 2000)
    const wc = watchCell({ conn, tab: {}, text: 'show status', every: 2, mins: 5, watch: log.result(2, 300) })
    must(wc.kind === 'watch' && wc.watch.lines[0].perS === 2 && wc.watch.lines[0].row === '', JSON.stringify(wc))
    const all = [g, rg, d, c, lock, wait, pc, pair, cmp, pic, cost, rep, wc]
    const page = all.map((x, i) => renderToString(<NotebookCell cell={x} index={i} cells={all} conns={[conn]} patch={noop} onRun={noop} onMove={noop} onDuplicate={noop} onDelete={noop} onOpenTab={noop} say={noop} />)).join('')
    has(page, 'bg-warning/15', 'Session 5', 'held by', 'DELETE FROM t', 'data:image/svg+xml', 'one', 'Read 9 rows', 'show status', 'Rows fetched before execution', '5 runs, one after another')
    must(!page.includes('<script>1'), 'a drawing is an image')
    has(renderToString(<KeepButton cell={noop} />), 'Add to notebook')
    has(renderToString(<WaitSummary conn={conn} tab={{}} res={{ extra: { wait: { sentence: 'Waited 2 s.', last: { serverId: '5', holder: { id: '6' } } } } }} />), 'Waited 2 s.', 'Keep or send')
  }],
  ['dbx saved: folders, parameters and the way to a check', () => {
    const items = [{ id: 1, name: 'b', folder: 'Shop/Orders', engine: 'mysql', statement: 'select :n\\G', params: { n: 5 }, description: 'Which wait?' }, { id: 2, name: 'a', engine: 'postgres', statement: 'select 1' }]
    must(folders(items).map(([f]) => f).join('|') === '|Shop/Orders' && folders(items, 'which').length === 1, 'folders')
    has(renderToString(<SavedPanel items={items} onOpen={noop} onDelete={noop} onEdit={noop} onPromote={noop} />), 'Shop / Orders', ':n = 5', 'Which wait?', 'Promote to a check')
    has(renderToString(<SavedPanel items={[]} />), 'Nothing saved')
    const d = checkDraft(items[0])
    must(d.statement === 'select 5' && d.answers === 'Which wait?' && d.title === 'b', JSON.stringify(d))
    const s = savedDraft({ title: 'Query 3', sql: 'select :a', params: { a: 1, old: 2 }, database: 'shop' }, conn)
    must(s.name === '' && JSON.stringify(s.params) === '{"a":1}' && s.engine === 'mysql', JSON.stringify(s))
    must(savedTab(items[0], conn).connectionId === conn.id && savedTab(items[1], conn).connectionId === '' && savedTab({ engine: 'valkey', statement: 'PING' }, null).command === 'PING', 'tab')
    has(renderToString(<SaveDialog query={s} saved={items} onSave={noop} onClose={noop} />), 'What it is for', 'Value of a', 'Give it a name.')
  }],
  ['dbx tabs: what is kept has no result, session or arming, and none can come back', () => {
    const t = { key: 'q2', title: 'ps-1', connectionId: 'c', sql: 'select 1', view: 'overview', armed: true, session: { id: 's' }, result: {}, limit: 100, params: { a: 1 }, paramTypes: { a: 'text' }, pinned: { set: { statement: 'select 9', rows: [['secret']] } } }
    const kept = tabToKeep(t)
    must(tabToKeep({ sql: '' }) === null && !/armed|session|"result"|secret/.test(JSON.stringify(kept)) && kept.pinned === 'select 9' && kept.paramTypes.a === 'text', JSON.stringify(kept))
    const back = tabsFromKept({ tabs: [{ ...kept, armed: true, session: { id: 's' }, options: { x: 1 } }] }, (p) => ({ armed: false, session: null, ...p }))
    must(back[0].armed === false && back[0].session === null && !back[0].options && back[0].view === 'results' && back[0].sql === 'select 1' && back[0].pinnedStatement === 'select 9', JSON.stringify(back))
    must(tabToKeep(back[0]).pinned === 'select 9' && tabsFromKept(null, noop).length === 0, 'again')
  }],
  ['dbx tabs: a window sends only what it changed, and a copy keeps both', () => {
    const tab = (key, sql) => ({ key, title: key, sql, view: 'results' })
    const k = new KeptTabs()
    k.read({ tabs: [{ id: 'a', rev: 2 }, { id: 'b', rev: 1 }] }, [tab('q1', 'one'), tab('q2', 'two')])
    let out = k.changes([tab('q1', 'one'), tab('q2', 'three'), tab('q3', 'new')], 'q3')
    must(out.tabs.length === 2 && out.tabs[0].id === 'b' && out.tabs[0].rev === 1 && out.tabs[1].rev === 0 && out.active === out.tabs[1].id && !out.closed.length, JSON.stringify(out))
    k.saved(out, { revs: { bb: 1, [out.tabs[1].id]: 1 }, copies: { b: 'bb' } })
    must(k.changes([tab('q1', 'one'), tab('q2', 'three'), tab('q3', 'new')], 'q3') === null, 'nothing changed')
    out = k.changes([tab('q2', 'four')], 'q2')
    must(out.tabs[0].id === 'bb' && out.tabs[0].rev === 1 && out.closed.length === 2 && out.closed[0] === 'a', JSON.stringify(out))
    // Not answered: the same is sent again.
    must(JSON.stringify(k.changes([tab('q2', 'four')], 'q2')) === JSON.stringify(out), 'again')
  }],
  ['dbx results: where a result can go', () => {
    const tab = { view: 'results', sql: 'x', object: { ref: { kind: 'table' } }, result: { error: { message: 'e' } } }
    has(renderToString(<ResultActions tab={tab} conn={conn} say={noop} />), 'Add to notebook', 'at this error', 'fill this table', 'PMM Query Analytics')
    must(!targets(tab, { ...conn, engine: 'valkey' }, null).some(([id]) => ['pmm', 'fill', 'board'].includes(id)), 'valkey')
    must(targets(tab, null, null).length === 0, 'none')
  }],
]
