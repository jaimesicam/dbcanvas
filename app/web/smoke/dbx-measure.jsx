// Render and logic checks for the measuring parts of the Database Explorer.
import { renderToString } from 'react-dom/server'
import { MeasureBar, CostView, PlanTools } from '../src/components/dbx/MeasureBar.jsx'
import { RepeatPanel, RepeatResult } from '../src/components/dbx/measure/Repeat.jsx'
import { WatchPanel, WatchTable } from '../src/components/dbx/measure/Watch.jsx'
import { TriedRows, TryPanel, holdingText } from '../src/components/dbx/measure/Try.jsx'
import { CompareView, KnewView } from '../src/components/dbx/measure/Plans.jsx'
import { ExplainView } from '../src/components/scratch/ExplainCard.jsx'
import { parseExplain } from '../src/lib/scratch/explain.js'
import { bareStatement, comparePlans, watchKey, watchStep, watchTable, writeVerb } from '../src/components/dbx/measure/lib.js'

const text = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/<[^>]+>/g, ' ').replace(/&#x27;/g, "'").replace(/\s+/g, ' ')
const has = (s, ...parts) => { for (const p of parts) if (!s.includes(p)) throw new Error(`missing "${p}" in: ${s.slice(0, 600)}`) }
const not = (s, p) => { if (s.includes(p)) throw new Error(`"${p}" should not be in: ${s.slice(0, 600)}`) }
const eq = (a, b) => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${JSON.stringify(a)} is not ${JSON.stringify(b)}`) }
const noop = () => {}
const conn = { id: 'c1', label: 'pxc-1', engine: 'mysql', stackId: 1, capabilities: {} }
const tab = (p) => ({ key: 'q1', connectionId: 'c1', database: 'shop', sql: 'SELECT 1', mongo: {}, options: {}, ...p })

const SCAN = '-> Filter: (orders.status = 5)  (cost=505 rows=500) (actual time=0.1..4.2 rows=5 loops=1)\n    -> Table scan on orders  (cost=505 rows=5000) (actual time=0.05..3.9 rows=5000 loops=1)\n'
const LOOK = '-> Index lookup on orders using idx_status (status=5)  (cost=1.75 rows=5) (actual time=0.03..0.04 rows=5 loops=1)\n'
const MARIA = JSON.stringify({ query_block: { select_id: 1, r_loops: 1, r_total_time_ms: 3.5, filesort: { sort_key: 't.b', r_loops: 1, r_output_rows: 40, temporary_table: { table: { table_name: 't', access_type: 'ALL', rows: 10, r_rows: 4000, r_loops: 1, filtered: 100, r_filtered: 1, attached_condition: 't.a = 2' } } } } })

export const checks = [
  ['measure: the bar per engine', () => {
    has(text(<MeasureBar tab={tab()} conn={conn} patch={noop} />), 'Measure', 'Repeat', 'Watch')
    not(text(<MeasureBar tab={tab({ command: 'INFO' })} conn={{ ...conn, engine: 'valkey' }} patch={noop} />), 'Measure')
    if (renderToString(<MeasureBar tab={tab()} conn={null} patch={noop} />)) throw new Error('nothing without a connection')
    has(text(<MeasureBar tab={tab({ sql: 'UPDATE t SET a = 1' })} conn={conn} patch={noop} />), 'Try it in a transaction')
    not(text(<MeasureBar tab={tab()} conn={conn} patch={noop} />), 'Try it')
    has(renderToString(<MeasureBar tab={tab({ sql: 'DELETE FROM t' })} conn={{ ...conn, readOnly: true }} patch={noop} />), 'This connection is read-only here.')
  }],
  ['measure: the cost view', () => {
    const cost = { headline: 'Read 855,214 rows to return 11.', groups: [{ title: 'Rows read', items: [{ label: 'by scanning', value: 855214, name: 'x', hot: true }, { label: 'write-ahead log', value: 2048, unit: 'bytes' }] }], notes: ['A note.'], queries: ['SHOW STATUS'] }
    has(text(<CostView res={{ extra: { cost } }} />), 'Read 855,214 rows to return 11.', '855,214', '2.0 KiB', 'A note.', 'SHOW STATUS;')
    has(text(<CostView res={{}} />), 'This run was not measured')
  }],
  ['measure: repeat', () => {
    const r = { runs: 5, asked: 20, firstMs: 90, minMs: 1, medianMs: 2.5, p95Ms: 4, maxMs: 4, timesMs: [90, 1, 2, 3, 4], stopped: 'after 60 seconds' }
    has(text(<RepeatResult r={r} />), 'first run 90.0 ms', 'median 2.5 ms', 'p95 4.0 ms', 'stopped after 60 seconds of 20')
    const one = text(<RepeatResult r={{ ...r, runs: 1, stopped: '' }} />)
    not(one, 'median'); has(one, '1 run.')
    has(text(<RepeatPanel tab={tab()} conn={conn} patch={noop} onLoop={noop} />), 'Loop it in Query Runner')
    not(text(<RepeatPanel tab={tab()} conn={conn} patch={noop} />), 'Loop it')
  }],
  ['measure: what a watched result changed, and how fast', () => {
    const status = (q, up) => ({ sets: [{ columns: [{ name: 'Variable_name' }, { name: 'Value' }], rows: [['Questions', q], ['Uptime', up], ['Name', 'x']] }] })
    let s = watchStep(null, watchTable(status('100', '5')), 1000)
    eq([s.key, s.rows.some((r) => r.changed)], [0, false])
    s = watchStep(s, watchTable(status('150', '5')), 3000)
    eq([s.rows[0].cells[1].rate, s.rows[0].changed, s.rows[1].changed, s.rows[1].cells[1].rate], [25, true, false, 0])
    has(text(<WatchTable state={s} />), 'Questions', '150', '+25/s', 'Uptime')
    not(text(<WatchTable state={s} onlyMoved />), 'Uptime')
    // rows are followed by their key when they change places
    const two = (rows) => ({ columns: ['id', 'name', 'n'], rows })
    let k = watchStep(null, two([[1, 'a', 5], [2, 'b', 5]]), 0)
    k = watchStep(k, two([[2, 'b', 5], [1, 'a', 9]]), 2000)
    eq(k.rows.map((r) => [r.id, r.changed]), [['b', false], ['a', true]])
    eq(watchKey({ columns: ['n'], rows: [[1], [1]] }), -1)
    eq(watchTable({ sets: [{ documents: [{ a: { b: 1, c: { $numberLong: '7' } }, d: [1] }] }] }).rows, [['a.b', 1], ['a.c', '7'], ['d', '[1]']])
    has(text(<WatchPanel tab={tab()} conn={conn} patch={noop} />), 'every', 'only what changed')
  }],
  ['measure: tried rows, before and after', () => {
    const tried = { statement: 'UPDATE t SET a = 2', affected: 40, durationMs: 1, sessionId: 's1', keyColumns: ['id'], columns: ['id', 'a', 'same'], rows: [{ key: [1], before: [1, 1, 'q'], after: [1, 2, 'q'] }], queries: ['SELECT 1'] }
    const open = { id: 's1', tx: { state: 'open' } }
    const out = text(<TryPanel tab={tab({ tried, session: open })} conn={conn} patch={noop} onRun={noop} />)
    has(out, 'Tried, and not kept yet', 'Commit', 'Roll back', '1 of the 40 rows')
    not(out, 'same')
    const ended = text(<TryPanel tab={tab({ tried, session: { ...open, tx: { state: 'none' } } })} conn={conn} patch={noop} onRun={noop} />)
    has(ended, 'This try has ended'); not(ended, 'Commit')
    has(text(<TriedRows tried={{ ...tried, rows: [{ key: [1], before: [1, 1, 'q'], after: null }, { key: [2], before: null, after: [2, 1, 'z'] }] }} />), 'gone', 'new', 'z')
    eq(holdingText({ rowsLocked: 1, tablesLocked: 1 }), 'Holding 1 row locked, locks on 1 table.')
  }],
  ['measure: which statements can be tried', () => {
    eq(['-- x\nupdate t set a=1', 'DELETE FROM t;', 'SELECT 1', 'DELETE FROM t; DELETE FROM u', '/* a */ INSERT INTO t VALUES (1)'].map(writeVerb), ['UPDATE', 'DELETE', '', '', 'INSERT'])
    eq(['EXPLAIN (ANALYZE, BUFFERS) SELECT 1', 'EXPLAIN ANALYZE FORMAT=TREE SELECT 1', 'ANALYZE FORMAT=JSON SELECT 1', 'SELECT 1'].map(bareStatement), ['SELECT 1', 'SELECT 1', 'SELECT 1', 'SELECT 1'])
  }],
  ['measure: two plans compared', () => {
    const c = comparePlans(SCAN, LOOK)
    eq(c.rows.map((r) => [r.a?.type || '', r.b?.type || '', r.diff.length > 0]), [['Filter', '', true], ['Table scan', 'Index lookup', true]])
    eq(c.rows[1].diff, ['how', 'index', 'expected rows', 'rows found'])
    eq(comparePlans(SCAN, SCAN).changed, 0)
    has(text(<CompareView a={{ label: 'before', text: SCAN }} b={{ label: 'after', text: LOOK }} />), '2 steps differ', 'using idx_status', 'no such step')
    has(text(<CompareView a={{ label: 'a', text: 'not a plan' }} b={{ label: 'b', text: LOOK }} />), 'cannot be read')
  }],
  ['measure: a step far from its estimate is marked, MariaDB included', () => {
    const p = parseExplain(MARIA)
    eq([p.format, p.nodes.map((n) => n.type)], ['MariaDB ANALYZE FORMAT=JSON', ['Query block', 'Sort (filesort)', 'Temporary table', 'Full table scan (ALL)']])
    has(text(<ExplainView res={p} />), '400× more than expected', 'actual 4,000', 'Execution time')
    not(text(<ExplainView res={parseExplain(LOOK)} />), 'than expected')
  }],
  ['measure: plan tools', () => {
    const explain = { sets: [{ kind: 'explain', rows: [[SCAN]], columns: [{ name: 'EXPLAIN' }], statement: 'EXPLAIN ANALYZE SELECT * FROM orders' }], warnings: ['Note 1003: /* select#1 */ select 1'] }
    const out = text(<PlanTools tab={tab({ explain, plans: [{ id: 'a', label: '1. x', text: LOOK }] })} conn={conn} patch={noop} onRun={noop} />)
    has(out, 'Measure again', 'Compare (1 kept)', 'Try an index', 'Rewritten statement and trace')
    has(text(<PlanTools tab={tab({ explain: { sets: [explain.sets[0], explain.sets[0]] } })} conn={conn} patch={noop} onRun={noop} />), 'Several plans are shown')
    not(text(<PlanTools tab={tab({ explain })} conn={{ ...conn, engine: 'mongodb' }} patch={noop} onRun={noop} />), 'Try an index')
    if (renderToString(<PlanTools tab={tab()} conn={conn} patch={noop} onRun={noop} />)) throw new Error('nothing without a plan')
    has(text(<KnewView d={{ tables: [{ schema: 's', table: 't', rows: 5000, known: true, gathered: '2026-12-22 10:00:00', changed: 12, indexes: [{ name: 'i', columns: ['a'], distinct: [500] }], columns: [{ name: 'a', distinct: -0.5, nullPct: 0, histogram: true }] }] }} />),
      'about 5,000 rows, statistics from 2026-12-22 10:00:00, 12 rows changed since', 'so a value finds about 10 rows', 'about 50% of rows distinct')
  }],
]
