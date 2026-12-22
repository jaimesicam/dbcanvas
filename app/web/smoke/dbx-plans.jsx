// Render and logic checks for what is behind a plan, hints, a kept index and the session bar.
import { renderToString } from 'react-dom/server'
import { BehindView, HintPanel, IndexPanel, KnewView, PlanTools, RejectedView } from '../src/components/dbx/measure/Plans.jsx'
import { holdingText } from '../src/components/dbx/measure/Try.jsx'
import { MeasureBar } from '../src/components/dbx/MeasureBar.jsx'
import { Account, SessionBar, chipText } from '../src/components/dbx/SessionBar.jsx'
import { WaitView } from '../src/components/dbx/WaitPanel.jsx'
import { RunAs } from '../src/components/dbx/AccessView.jsx'
import { ageText, bareStatement, cachedPlan, hasStatement, rejectedPlans, submission, writeOf } from '../src/components/dbx/measure/lib.js'
import { misfit, tabSession } from '../src/lib/dbxSession.js'
import { tabToKeep, tabsFromKept } from '../src/lib/dbxTabs.js'

const text = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/<[^>]+>/g, ' ').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/\s+/g, ' ')
const has = (s, ...parts) => { for (const p of parts) if (!s.includes(p)) throw new Error(`missing "${p}" in: ${s.slice(0, 900)}`) }
const not = (s, p) => { if (s.includes(p)) throw new Error(`"${p}" should not be in: ${s.slice(0, 900)}`) }
const eq = (a, b) => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${JSON.stringify(a)} is not ${JSON.stringify(b)}`) }
const noop = () => {}
const my = { id: 'c1', label: 'pxc-1', engine: 'mysql', stackId: 1, capabilities: {}, user: 'admin' }
const mg = { id: 'm1', label: 'rs0', engine: 'mongodb', stackId: 1, capabilities: {}, user: 'admin' }
const tab = (p) => ({ key: 'q1', connectionId: 'c1', database: 'shop', sql: 'SELECT 1', mongo: { collection: '' }, options: {}, ...p })
const ses = (p) => ({ id: 's1', connectionId: 'c1', engine: 'mysql', serverId: '42', server: 'pxc-1:3306', tx: { state: 'none' }, changes: [], closesInMs: 9e5, ...p })
const PLAN = JSON.stringify({ queryPlanner: { namespace: 'shop.orders', winningPlan: { stage: 'FETCH', inputStage: { stage: 'IXSCAN', indexName: 'status_1' } }, rejectedPlans: [{ stage: 'COLLSCAN' }, { queryPlan: { stage: 'FETCH', inputStage: { stage: 'IXSCAN', indexName: 'at_1' } } }] } })

export const checks = [
  ['plans: rejected plans and the cache entry', () => {
    eq(rejectedPlans(PLAN).length, 2)
    eq(rejectedPlans(JSON.stringify({ stages: [{ $cursor: { queryPlanner: { rejectedPlans: [{ stage: 'COLLSCAN' }] } } }] })).length, 1)
    eq(rejectedPlans('not json'), [])
    has(text(<RejectedView text={PLAN} />), 'The plan it took', 'Rejected, 1 of 2', 'Collection scan')
    has(text(<RejectedView text={JSON.stringify({ queryPlanner: { winningPlan: { stage: 'EOF' }, rejectedPlans: [] } })} />), 'MongoDB rejected no plan')
    const entry = { isActive: true, planCacheKey: 'ABC', works: 12, cachedPlan: { stage: 'COLLSCAN' } }
    eq(cachedPlan({ cachedPlan: { slots: 'x' } }), '')
    has(text(<BehindView d={{ cache: [entry], cacheNote: "The cache is this server's own." }} now={PLAN} />), 'Plan cache entry', 'in use', 'key ABC', '12 works', 'The plan cached')
  }],
  ['plans: rewritten statement, verbose plan and trace', () => {
    const h = text(<BehindView d={{ rewritten: '/* select#1 */ select 1', trace: '{"steps": []}' }} />)
    has(h, 'The statement as the server rewrote it', '/* select#1 */', 'Optimizer trace')
    has(text(<BehindView d={{ verbose: 'Output: id', rewrittenNote: 'PostgreSQL does not write it back.' }} />), 'Output: id', 'does not write it back')
  }],
  ['plans: hints per engine', () => {
    has(text(<HintPanel tab={tab()} conn={my} patch={noop} stmt="SELECT 1" initial={{ kinds: ['index', 'noindex', 'settings', 'text'], tables: [{ table: 'orders', indexes: ['by_status'] }] }} />), 'Use this index', 'Not this index', 'by_status', 'Compare')
    has(text(<HintPanel tab={tab()} conn={{ ...my, engine: 'postgres' }} patch={noop} stmt="SELECT 1" initial={{ kinds: ['settings'], tables: [], note: 'PostgreSQL has no hints of its own.' }} />), 'Optimizer settings', 'no hints of its own')
    has(text(<HintPanel tab={tab()} conn={mg} patch={noop} stmt="db.a.find()" initial={{ kinds: ['noindex', 'index'], tables: [{ table: 'a', indexes: ['_id_'] }] }} />), 'No index')
  }],
  ['plans: the tools of a MongoDB plan', () => {
    const h = text(<PlanTools tab={tab({ connectionId: 'm1', explain: { sets: [{ statement: 'db.orders.find()', payload: PLAN }], extra: { cost: { headline: 'Read 40 documents to return 2.', groups: [] } } } })} conn={mg} patch={noop} onRun={noop} />)
    has(h, 'Run and measure', 'Rejected plans (2)', 'Plan cache', 'Hint', 'Plan it on', 'Read 40 documents to return 2.')
    not(h, 'Try an index')
    has(text(<PlanTools tab={tab({ explain: { sets: [{ statement: 'SELECT 1', rows: [['-> Rows fetched before execution (cost=0 rows=1)']], columns: [{ name: 'EXPLAIN' }] }] } })} conn={my} patch={noop} onRun={noop} />), 'Rewritten statement and trace', 'Try an index')
    if (!text(<IndexPanel tab={tab()} conn={my} patch={noop} stmt="SELECT 1" />).includes('Reading the statement')) throw new Error('no loading state')
  }],
  ['plans: what the optimizer knew', () => {
    const h = text(<KnewView d={{ tables: [{ table: 'orders', rows: 5000, known: true, ageS: 7200, gathered: '2026-01-01', indexes: [{ name: 'by_status', columns: ['status'], distinct: [2], chosen: true }, { name: 'x', columns: ['a'], candidate: true }], columns: [{ name: 'customer_id', histogram: true, histType: 'equi-height', buckets: 20, sampledPct: 100 }], extended: ['CREATE STATISTICS s'] }] }} />)
    has(h, 'statistics from 2 hours ago', 'a value finds about 2,500 rows, 50% of the table', 'used', 'could be used', 'equi-height histogram of 20 buckets', 'CREATE STATISTICS s')
    eq([ageText(5), ageText(3600 * 50), ageText(null)], ['5 seconds ago', '2 days ago', ''])
  }],
  ['plans: a MongoDB tab sends what is typed', () => {
    eq(submission(tab({ command: 'db.a.find()', runAs: 'app' }), mg).command, 'db.a.find()')
    eq(submission(tab({ runAs: 'app' }), my).runAs, 'app')
    eq([hasStatement(tab({ command: 'db.a.find()' }), mg), hasStatement(tab({ command: '' }), mg)], [true, false])
    eq([writeOf(tab({ command: 'db.a.updateMany({}, {$set: {b: 1}})' }), mg), writeOf(tab({ command: 'db.a.find()' }), mg), writeOf(tab({ sql: 'DELETE FROM t' }), my)], ['updateMany', '', 'DELETE'])
    eq(bareStatement('db.a.find().explain("executionStats")'), 'db.a.find()')
    has(text(<MeasureBar tab={tab({ connectionId: 'm1', command: 'db.a.deleteOne({_id: 1})' })} conn={mg} patch={noop} />), 'Try it in a transaction')
  }],
  ['session: the account goes with the tab', async () => {
    const t = tab({ runAs: 'app', session: ses({ runAs: '' }) })
    eq(misfit(t.session, t), 'the tab changed account')
    eq(misfit(ses({ runAs: 'app' }), t), '')
    let opened = null
    const api = { sessionClose: async () => {}, sessionOpen: async (p) => { opened = p; return { unavailable: 'No connection can be held.' } } }
    const said = {}
    const d = await tabSession(t, (p) => Object.assign(said, p), api)
    eq([opened.runAs, d.error.display, said.sessionEnded], ['app', 'Not run as app: No connection can be held.', 'the tab changed account'])
    eq(await tabSession(tab(), noop, api), {})
    const kept = { tabs: [t].map(tabToKeep) }
    eq([kept.tabs[0].runAs, tabsFromKept(kept, (x) => x)[0].runAs], ['app', 'app'])
  }],
  ['session: the bar', () => {
    const bar = (s, conn = my, t = {}) => text(<SessionBar tab={tab({ connectionId: conn.id, session: ses({ connectionId: conn.id, engine: conn.engine, ...s }), ...t })} conn={conn} patch={noop} onRun={noop} />)
    has(bar({ standing: 'replica', standingNote: 'You are on a replica: what you read can be behind.', note: 'Through HAProxy, which put this session on pxc-2.' }), 'You are on a replica', 'Through HAProxy', 'as admin')
    has(bar({}, mg), 'Begin a transaction')
    const open = bar({ tx: { state: 'open', statements: 2, limitS: 60, ageMs: 1000 }, changes: [{ kind: 'doc', name: 'orders', count: 3 }] }, mg)
    has(open, 'Commit', 'Roll back', 'MongoDB ends it by itself after 1:00', 'orders: 3 documents changed'); not(open, 'Begin a')
    const failed = bar({ tx: { state: 'failed', ageMs: 1 } }, mg)
    has(failed, 'MongoDB has ended it', 'Roll back'); not(failed, 'Commit ')
    eq([chipText({ kind: 'lock', name: 'advisory', count: 1 }), chipText({ kind: 'listen', name: 'news' })], ['1 advisory lock', 'listens to news'])
    has(text(<Account tab={tab({ runAs: 'app' })} conn={my} initial={{ accounts: [{ name: 'admin', what: 'administration' }, { name: 'app', what: 'the application' }] }} />), 'as app', 'admin, administration')
    has(text(<Account tab={tab()} conn={my} initial={{ accounts: [], why: 'DBCanvas made only this account on this server.' }} />), 'made only this account')
    has(text(<RunAs held={[]} why="This is PMM's own database." conn={my} openTab={noop} />), 'not offered here', "PMM's own database")
  }],
  ['waits: the cluster, and what is held', () => {
    const v = { kind: 'cluster', sentence: 'Waiting: flow control has paused writes until a member that is behind catches up.', serverId: '9', waitMs: 3000, thing: { text: 'flow control' }, behind: { label: 'pxc-3', queue: 120, paused: 4 }, facts: [{ label: 'Paused by flow control', value: '3.1% of the time' }] }
    const h = text(<WaitView d={{ view: v }} tab={tab()} conn={my} elapsed={4000} />)
    has(h, 'waits for', 'Which member', 'pxc-3', '120 write sets', 'asked the others to pause 4 times', '3.1% of the time', 'waiting for 3.0 s'); not(h, 'End the session')
    has(text(<WaitView d={{ view: { ...v, behind: null } }} tab={tab()} conn={my} elapsed={1} />), 'No single member stands out.')
    eq(holdingText({ collections: 1, rowsChanged: 3, waiting: 1 }), 'Holding changes to 3 documents in 1 collection, 1 session is waiting for it.')
  }],
]
