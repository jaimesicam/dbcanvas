// Render and logic checks for the Explorer's Notebook, History, kept tabs and result actions.
import { renderToString } from 'react-dom/server'
import { NotebookCell, KeptSet, RunTable } from '../src/components/dbx/NotebookCell.jsx'
import { NotebookPane, cellTab } from '../src/components/dbx/NotebookPane.jsx'
import { Compare, HistoryPane, Spark, entryTab, trendText } from '../src/components/dbx/HistoryPane.jsx'
import { ResultActions, targets } from '../src/components/dbx/ResultActions.jsx'
import { MASK, Runner, applyOutcome, cellRequest, chartOf, moveCell, runAll, runSummary, tabCell } from '../src/lib/dbxNotebook.js'
import { tabsFromKept, tabsToKeep } from '../src/lib/dbxTabs.js'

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
      { id: '5', kind: 'run', ref: '7', run: runSummary({ scenario: 'hot', outcome: 'done', nowMs: 5000, cards: [{ label: 'A', threads: 4, totals: { completed: 9, p95Ms: 12 } }], expectations: [{ line: 'A errors', pass: false }] }) },
      { id: '6', kind: 'kept', from: 'Activity', text: 'a waits for b' }]
    const html = all.map((c, i) => renderToString(<NotebookCell cell={c} index={i} cells={all} conns={[conn]} patch={noop} onRun={noop} onMove={noop} onDuplicate={noop} onDelete={noop} onOpenTab={noop} say={noop} />)).join('')
    has(html, 'Percona Server 8.4.3', '∅', 'w1', 'On the other stack', 'boom', '&lt;script&gt;', 'old · ps-1', '(not running)', 'hot', 'Failed: A errors', 'a waits for b', 'from ')
    has(renderToString(<KeptSet set={{ columns: [], affectedRows: 3 }} />), '3 rows changed')
    has(renderToString(<RunTable run={{ outcome: 'failed', cards: [] }} />), 'failed')
    has(renderToString(<NotebookPane conns={[conn]} say={noop} openTab={noop} />), 'Reading the notebooks')
  }],
  ['dbx history: groups, trend, compare', () => {
    has(renderToString(<HistoryPane conns={[conn]} say={noop} openTab={noop} />), 'Reading the history', 'Group the same statement')
    has(renderToString(<Spark points={[{ ms: 840 }, { ms: 0.4 }]} />), 'from 840.0 ms to 0.40 ms')
    must(trendText([{ ms: 840 }, { ms: 0.4 }]) === '0.40 ms, was 840.0 ms' && trendText([{ ms: 10 }, { ms: 11 }]) === '', 'trend')
    const e = { id: 1, at: '2026-01-01T00:00:00Z', connection: 'lab · ps-1', engine: 'mysql', statement: 'select 1', durationMs: 840, success: true, rowCount: 1, digest: 'd', firstRow: [{ name: 'n', value: null }] }
    has(renderToString(<Compare a={{ ...e, id: 2, durationMs: 2 }} b={e} onClose={noop} />), 'times faster', 'First row: n', '∅')
    must(entryTab({ ...e, engine: 'valkey' }).command === 'select 1' && entryTab(e).title === 'ps-1', 'tab')
  }],
  ['dbx tabs: what is kept has no result, session or arming, and none can come back', () => {
    const tabs = [{ key: 'q1', sql: '' }, { key: 'q2', title: 'ps-1', connectionId: 'c', sql: 'select 1', view: 'overview', armed: true, session: { id: 's' }, result: {}, limit: 100 }]
    const kept = tabsToKeep(tabs, 'q2')
    must(kept.tabs.length === 1 && kept.active === 0 && !/armed|session|"result"/.test(JSON.stringify(kept)), JSON.stringify(kept))
    const back = tabsFromKept({ tabs: [{ ...kept.tabs[0], armed: true, session: { id: 's' }, options: { x: 1 } }] }, (p) => ({ armed: false, session: null, ...p }))
    must(back[0].armed === false && back[0].session === null && !back[0].options && back[0].view === 'results' && back[0].sql === 'select 1', JSON.stringify(back))
    must(tabsFromKept(null, noop).length === 0, 'none')
  }],
  ['dbx results: where a result can go', () => {
    const tab = { view: 'results', sql: 'x', object: { ref: { kind: 'table' } }, result: { error: { message: 'e' } } }
    has(renderToString(<ResultActions tab={tab} conn={conn} say={noop} />), 'Add to notebook', 'around this error', 'fill a table', 'PMM Query Analytics')
    must(!targets(tab, { ...conn, engine: 'valkey' }, null).some(([id]) => ['pmm', 'fill', 'board'].includes(id)), 'valkey')
    must(targets(tab, null, null).length === 0, 'none')
  }],
]
