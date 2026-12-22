// The Database Explorer's hand-offs out: Packets, PMM, evidence, core, run conditions, accounts.
import { renderToString } from 'react-dom/server'
import { CaptureButton, CaptureView } from '../src/components/dbx/CaptureDialog.jsx'
import { SendEvidence } from '../src/components/dbx/Evidence.jsx'
import { Account, LoopDialog } from '../src/components/dbx/LoopHandoff.jsx'
import { WatchTable } from '../src/components/dbx/measure/Watch.jsx'
import { watchStep, watchTable } from '../src/components/dbx/measure/lib.js'
import { HelpView, WaitView } from '../src/components/dbx/WaitPanel.jsx'
import { ActivityView } from '../src/components/dbx/ActivityPane.jsx'
import { ResultActions, targets } from '../src/components/dbx/ResultActions.jsx'
import { AccountField } from '../src/components/queryrun/CardEditor.jsx'
import { cardToSpec, newCard, normalizeScenario, scenarioToFile, validate } from '../src/components/queryrun/model.js'
import { addCards, cardToTab, cardsPayload, gateFrom, gateOf, mayWrite, readCards, splitCards, tabCard } from '../src/lib/dbxLoop.js'
import { captureReason, errorCells, lastRunAt, takeCore } from '../src/lib/dbxOut.js'

const text = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&gt;/g, '>').replace(/&lt;/g, '<')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`) }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
const noop = () => {}

const conn = { id: '3~n~n1', stackId: 3, stackName: 'lab', nodeId: 'n1', label: 'pxc-1', engine: 'mysql', kind: 'pxc', transport: 'network', user: 'admin', product: 'Percona XtraDB Cluster' }
const tab = (o = {}) => ({ key: 'q1', title: 'Query 1', connectionId: conn.id, database: 'shop', sql: 'UPDATE t SET v = 1', steps: [], params: {}, ...o })
const view = { kind: 'row', sentence: 'Waiting for a row another session has locked.', serverId: '42', waitMs: 6000,
  thing: { text: 'a row in shop.t', index: 'PRIMARY', data: '1', mode: 'X', held: 'X' }, holder: { id: '7', user: 'app', idle: true, idleS: 40, trxAgeS: 41, statement: 'UPDATE shop.t SET b = 2', killable: true } }

export const checks = [
  ['capture: what is asked before it starts', () => {
    const plan = { one: true, encrypted: true, canPlain: true, taps: [{ nodeId: 'ha', label: 'haproxy-1', role: 'proxy', filter: 'port 5000' }, { nodeId: 'n1', label: 'pxc-1', role: 'server', filter: 'port 3306 and port 40000' }] }
    const draw = (p) => text(<CaptureView plan={plan} sql="UPDATE t SET v = 1" again plain setPlain={noop} setAgain={noop} onGo={noop} onClose={noop} {...p} />)
    has(draw(), 'haproxy-1', 'pxc-1', 'port 3306 and port 40000', 'Only this session’s connection', 'without encryption', 'its settings are made again', 'It writes.', 'Record and run once')
    not(draw(), 'It is running now')
    has(draw({ plain: false }), 'This connection is encrypted')
    has(draw({ plan: { ...plan, loses: 'its open transaction, which is rolled back' } }), 'loses its open transaction')
    has(draw({ running: true }), 'It is running now', 'Cancel it, then run it once')
    has(draw({ running: true, again: false }), 'Record the rest')
    not(draw({ running: true, again: false }), 'It writes.')
    has(draw({ plan: null }), 'Finding the path')
    has(draw({ plan: null, why: 'No node.' }), 'No node.')
    has(text(<CaptureButton conn={{ ...conn, transport: 'exec' }} sql="SELECT 1" />), 'disabled', 'nothing crosses the network')
    if (captureReason(conn) || !captureReason({ ...conn, id: '3~k8s~f~x' }) || !captureReason({ ...conn, engine: 'clickhouse' })) throw new Error('captureReason')
  }],
  ['capture: what may write', () => {
    for (const [s, e] of [['/* a */ INSERT INTO t VALUES (1)', 'mysql'], ['SELECT 1; DROP TABLE t', 'postgres'], ['WITH x AS (SELECT 1) DELETE FROM t', 'postgres'], ['db.a.insertOne({})', 'mongodb'], ['GET a\nDEL b', 'valkey']]) if (!mayWrite(s, e)) throw new Error(s)
    for (const [s, e] of [['SELECT 1', 'mysql'], ['SHOW STATUS', 'mysql'], ['db.a.find({})', 'mongodb'], ['# x\nHGETALL a', 'valkey']]) if (mayWrite(s, e)) throw new Error(s)
  }],
  ['watch: a value as a run condition', () => {
    const status = { columns: ['Variable_name', 'Value'], rows: [['Innodb_row_lock_current_waits', '0'], ['Threads_running', '3']], key: 0 }
    const st = watchStep(watchStep(null, { columns: status.columns, rows: status.rows }, 0), { columns: status.columns, rows: status.rows }, 1000)
    const g = gateFrom(conn, { sql: 'SHOW GLOBAL STATUS;', columns: st.columns, key: st.key, rows: 2, row: st.rows[0], col: 1 })
    same([g.label, g.value, g.sql], ['Innodb_row_lock_current_waits', 0, "SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME = 'Innodb_row_lock_current_waits'"], 'status')
    has(gateFrom({ ...conn, product: 'MariaDB' }, { sql: 'SHOW GLOBAL STATUS', columns: st.columns, key: 0, rows: 2, row: st.rows[1], col: 1 }).sql, 'information_schema.GLOBAL_STATUS')
    const one = { cells: [{ num: 5 }], id: '#0' }
    same(gateFrom(conn, { sql: 'SELECT count(*) FROM a.b', columns: ['count(*)'], key: -1, rows: 1, row: one, col: 0 }).sql, 'SELECT count(*) FROM a.b', 'one value')
    const pg = { ...conn, engine: 'postgres' }
    same(gateFrom(pg, { sql: 'SELECT datname, numbackends FROM pg_stat_database', columns: ['datname', 'numbackends'], key: 0, rows: 3, row: { id: "o'x", cells: [{}, { num: 2 }] }, col: 1 }).sql,
      `SELECT "numbackends" FROM (SELECT datname, numbackends FROM pg_stat_database) AS w WHERE "datname" = 'o''x'`, 'one row')
    if (!gateFrom(conn, { sql: 'SHOW ENGINE INNODB STATUS', columns: ['a'], key: -1, rows: 1, row: one, col: 0 }).why || !gateFrom(conn, { sql: 'SELECT a FROM t', columns: ['a'], key: -1, rows: 2, row: one, col: 0 }).why) throw new Error('no reason')
    has(text(<WatchTable state={st} onPick={noop} />), 'Use it as the run condition')
    not(text(<WatchTable state={st} />), 'Use it as the run condition')
    has(text(<LoopDialog tab={tab()} conn={conn} sources={[{ id: 'gate', label: 's', text: '' }]} gate={{ ...g, body: 'UPDATE t SET v = 2' }} onClose={noop} />), 'The statement to loop', 'Run only while', 'Innodb_row_lock_current_waits', 'UPDATE t SET v = 2')
    has(text(<LoopDialog tab={tab()} conn={conn} sources={[{ id: 'gate', label: 's', text: '' }]} gate={{ ...g, body: '' }} onClose={noop} />), 'Write the statement to loop.')
    // It arrives as the card's gate, and the Query Runner takes it.
    const { card } = tabCard(tab(), conn, 'UPDATE t SET v = 2')
    const r = addCards(null, readCards('qr-cards', JSON.stringify(cardsPayload([{ ...card, gate: gateOf(g, '>', '0') }]))), [{ stackId: 3, nodeId: 'n1' }])
    same(cardToSpec(r.draft.cards[0]).gate, { enabled: true, on: 'metric', condition: 'match', check: 'every', metric: { sql: g.sql, op: '>', value: 0 } }, 'gate')
    if (validate(r.draft).some((p) => !p.warning)) throw new Error(JSON.stringify(validate(r.draft)))
    same(watchTable({ sets: [{ columns: [{ name: 'a' }], rows: [[1]] }] }).columns, ['a'], 'watchTable')
  }],
  ['accounts: a tab\'s Run as goes to the card, by name', () => {
    const t = tab({ runAs: 'app' })
    const { card } = tabCard(t, conn, 'SELECT 1')
    const payload = cardsPayload([card])
    same(payload.cards[0].account, 'app', 'payload')
    same('usual' in payload.cards[0], false, 'nothing else about accounts')
    same('account' in cardsPayload([tabCard(tab(), conn, 'SELECT 1').card]).cards[0], false, 'the usual one is not named')
    const r = addCards(null, payload, [{ stackId: 3, nodeId: 'n1' }])
    same(cardToSpec(r.draft.cards[0]).account, 'app', 'spec')
    same(scenarioToFile(r.draft).cards[0].account, 'app', 'file')
    same('account' in scenarioToFile({ name: 'x', cards: [newCard(1)] }).cards[0], false, 'file without one')
    same(normalizeScenario(scenarioToFile(r.draft)).cards[0].account, 'app', 'and back')
    same(cardToTab(r.draft.cards[0]).runAs, 'app', 'to the Explorer')
    const held = [{ name: 'admin', what: 'administration', current: true }, { name: 'app', what: 'the application' }]
    has(text(<Account card={{ label: 'a', usual: 'admin', account: 'app' }} held={held} onChange={noop} />), 'app (the application)', 'admin (administration)')
    has(text(<Account card={{ label: 'a', usual: 'admin' }} onChange={noop} />), 'as admin')
    has(text(<AccountField card={{ account: '' }} held={held} onChange={noop} />), 'admin (the usual one)', 'app (the application)')
    has(text(<AccountField card={{ account: 'gone' }} held={held} onChange={noop} problems={[{ message: 'DBCanvas holds no password' }]} />), 'gone, not held', 'holds no password')
    same(text(<AccountField card={{ account: '' }} held={[]} onChange={noop} />), '', 'no choice')
    const html = text(<LoopDialog tab={t} conn={conn} sources={[{ id: 'all', label: 'x', text: 'SELECT 1' }]} onClose={noop} />)
    has(html, 'as app')
    not(html, 'cannot choose')
  }],
  ['split: sent while one session waits', () => {
    const step = (at, ms, sql) => ({ id: `${at}`, at, ms, sql, error: null })
    const a = tab({ steps: [step(1000, 5, 'BEGIN'), step(2000, 5, 'UPDATE t SET v=1')] })
    const b = tab({ key: 'q2', running: true, steps: [step(4000, null, 'UPDATE t SET v=2')] })
    const r = splitCards({ tab: a, conn }, { tab: b, conn }, 0)
    has(r.cards[0].sql, 'UPDATE t SET v=1;\n-- @sleep 5s\nROLLBACK;')
    same(r.cards[1].start.event, 'running', 'the waiter starts while the holder runs')
    has(r.notes.join(' '), 'B was still running')
  }],
  ['evidence: content of an error (smoke/dbx-notebook.jsx has the others)', () => {
    const flat = (cells) => JSON.stringify(cells)
    has(flat(errorCells({ err: { code: '1213', message: 'Deadlock' }, help: { title: 'T', points: ['P'], figures: [{ label: 'f', value: '1' }] }, statement: 'COMMIT', conn })), '**T**', 'P', 'COMMIT', '1213', 'Figures')
    same(errorCells({ err: { message: 'm' }, statement: 'COMMIT', conn, wait: { sentence: 'Waited.', last: view } }).pop().locks[0].serverId, '42', 'the wait behind an error')
    has(text(<SendEvidence title="A plan" cells={() => []} />), 'Notebook', 'Scratchboard', 'New investigation', 'Passwords are masked')
  }],
  ['panels: the ways on from a wait, an error and Activity', () => {
    const wait = text(<WaitView d={{ view }} tab={tab({ ranSql: 'UPDATE t SET v = 1' })} conn={conn} elapsed={6000} onEnd={noop} onActivity={noop} onLoop={noop} onCapture={noop} onCore={noop} />)
    has(wait, 'Capture in Packets', 'Take a core of the server', 'Keep or send', 'Reproduce in Query Runner')
    has(text(<WaitView d={{ view: { ...view, kind: 'running', sentence: 'Running.', holder: null } }} tab={tab()} conn={conn} elapsed={2000} onCapture={noop} />), 'Capture in Packets')
    const err = text(<HelpView err={{ code: '1021', message: 'Disk full' }} help={{ title: 'Disk space of pxc-1', points: [], figures: [{ label: 'Free on /', value: '1 KiB' }], page: 'node' }} tab={tab()} conn={conn} onLog={noop} onNode={noop} goPage={noop} />)
    has(err, 'Open its log at this time', 'Open the node', 'Free on /', 'Keep or send')
    has(text(<HelpView err={{ message: 'x' }} tab={tab()} conn={conn} onLog={noop} />), 'Open its log at this time')
    has(text(<ActivityView d={{ sessions: [], waits: [], atMs: 1 }} conn={conn} view="blocking" setView={noop} a={{}} onCore={noop} onLog={noop} />), 'Take a core', 'Log', 'Keep or send')
    has(text(<ActivityView d={{ sessions: [{ id: '1', statement: 'S1' }, { id: '2', statement: 'S2' }], waits: [{ waiter: '1', blocker: '2' }], atMs: 1 }} conn={conn} view="blocking" setView={noop} a={{ loop: (s) => (s.id === '1' ? noop : null) }} />), 'reproduce in Query Runner')
  }],
  ['results: where a statement and a table can go', () => {
    const ids = (t, c = conn, res = null) => targets(t, c, res).map(([id]) => id)
    same(ids(tab()), ['packets', 'logs', 'pmm', 'bench', 'core'], 'a tab')
    same(ids(tab({ object: { ref: { kind: 'table', name: 't' } } }), conn, {}), ['board', 'case', 'packets', 'logs', 'pmm', 'bench', 'fill', 'core'], 'a table')
    same(ids(tab(), { ...conn, id: '3~k8s~f~x' }), ['bench'], 'a pod')
    has(text(<ResultActions tab={tab({ result: { sets: [] } })} conn={conn} say={noop} onCapture={noop} />), 'Packets: capture this statement', 'Log Summary: its log at this time')
    same(lastRunAt({ steps: [{ at: 1000, ms: 50 }] }), 1050, 'the time of the error')
    same(lastRunAt({ steps: [] }, 7), 7, 'nothing ran')
  }],
  ['core: asked first, and by name for a cluster member', async () => {
    const asked = []
    const ask = { confirm: async (o) => { asked.push(['confirm', o.body]); return false }, prompt: async (o) => { asked.push(['prompt', o.placeholder]); return null } }
    same(await takeCore(ask, { label: 'ps-1' }), '', 'declined')
    same(await takeCore(ask, { label: 'pxc-1', cluster: true }), '', 'declined')
    same(await takeCore(ask, { label: 'aio', noCore: 'No.' }), 'No.', 'refused')
    same(asked.map((a) => a[0]), ['confirm', 'prompt'], 'asked')
    has(asked[0][1], 'paused', 'passwords')
  }],
]
