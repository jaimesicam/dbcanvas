// Statements that open in the Database Explorer from the other tools (lib/dbxOpen.js), the tab they
// make, and the Query Runner's own ways in.
import { renderToString } from 'react-dom/server'
import { asParams, connsFor, cutOf, evidenceTab, mongoStatement, shellValue, statementsIn } from '../src/lib/dbxOpen.js'
import { OpenInExplorer, StatementsHere } from '../src/components/dbx/OpenInExplorer.jsx'
import { applyParams, missingParams } from '../src/lib/dbxParams.js'
import { connForRunner, readTab, statementToTab, tabFrom } from '../src/lib/dbxLoop.js'
import { Offer, SessionBar, pickedServer } from '../src/components/dbx/SessionBar.jsx'
import { ownerText } from '../src/components/dbx/WaitPanel.jsx'
import { ActivityView } from '../src/components/dbx/ActivityPane.jsx'
import { DeadlockCard, Sessions } from '../src/components/Activity.jsx'
import { StatementTable, canPlan } from '../src/components/queryrun/Drawer.jsx'
import { WatchIn, watchChoices } from '../src/components/queryrun/WatchIn.jsx'
import { SortableTable } from '../src/pages/StalkSummary.jsx'
import { EventDetail, SlowDigest } from '../src/pages/LogSummary.jsx'
import { LineExplain } from '../src/pages/LogSummaryReading.jsx'
import { PacketDetails, packetSource } from '../src/pages/PacketInspector.jsx'
import { SampleBox, StatementNote } from '../src/pages/MongoDiag.jsx'
import { LockWaits } from '../src/pages/CoreDumpAnalyzer.jsx'
import { LockQueues, SessionsPage } from '../src/components/coredump/SessionsLocks.jsx'
import { evidenceSource } from '../src/pages/CaseAnalysis.jsx'
import { FIX_MYSQL_READERS, FIX_WAITS } from '../src/lib/coreFixtures.js'

const text = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const same = (a, b, what = '') => { const [x, y] = [JSON.stringify(a), JSON.stringify(b)]; if (x !== y) throw new Error(`${what} got ${x}, want ${y}`) }
const has = (html, ...want) => { for (const w of want) if (!html.includes(w)) throw new Error(`missing ${JSON.stringify(w)}`) }
const hasNot = (html, ...no) => { for (const w of no) if (html.includes(w)) throw new Error(`unexpected ${JSON.stringify(w)}`) }
const noop = () => {}
const BTN = 'Open in Explorer'

const conns = [
  { id: 'c~n~a', stackId: 1, nodeId: 'a', engine: 'mysql', label: 'ps-01', stackName: 'lab' },
  { id: 'c~n~b', stackId: 1, nodeId: 'b', engine: 'mysql', label: 'pxc · pxc-2', stackName: 'lab' },
  { id: 'c~n~p', stackId: 1, nodeId: 'p', engine: 'postgres', label: 'pg-01', stackName: 'lab' },
  { id: 'c~n~m', stackId: 1, nodeId: 'm', engine: 'mongodb', label: 'psm-01', stackName: 'lab' },
  { id: 'c~n~x', stackId: 1, nodeId: 'x', engine: 'postgres', label: 'pmm', policy: 'pmm-internal', stackName: 'lab' },
]
const card = { stackId: 1, nodeId: 'a', database: 'shop', sql: 'SELECT 1', label: 'reader' }

const PG_DEADLOCK = `2026-12-11 02:58:07.965 UTC [2784] ERROR:  deadlock detected
2026-12-11 02:58:07.965 UTC [2784] DETAIL:  Process 2784 waits for ShareLock on transaction 771; blocked by process 2790.
\tProcess 2790 waits for ShareLock on transaction 770; blocked by process 2784.
\tProcess 2784: UPDATE t SET a = 1
\t  WHERE id = 2;
\tProcess 2790: UPDATE t SET a = 2 WHERE id = 1;
2026-12-11 02:58:07.965 UTC [2784] HINT:  See server log for query details.
2026-12-11 02:58:07.965 UTC [2784] STATEMENT:  UPDATE t SET a = 1
\t  WHERE id = 2;`
const MY_DEADLOCK = `*** (1) TRANSACTION:
TRANSACTION 4123, ACTIVE 8 sec starting index read
mysql tables in use 1, locked 1
MySQL thread id 12, OS thread handle 1400, query id 88 10.0.0.4 app updating
UPDATE orders SET s = 'a'
WHERE id = 2

*** (1) HOLDS THE LOCK(S):
RECORD LOCKS space id 2
*** (2) TRANSACTION:
MySQL thread id 13, OS thread handle 1401, query id 89 10.0.0.4 app updating
UPDATE orders SET s = 'b' WHERE id = 1
*** (2) HOLDS THE LOCK(S):`

export const checks = [
  ['the Explorer\u2019s own mark on a statement does not come back with it', () => {
    const h = evidenceTab({ from: 'Packets', engine: 'mysql', text: 'SELECT 1\n/* dbcanvas-dex-3b394cfa8b048d55 */', stackId: 1, nodeId: 'a' })
    same(h.sql, 'SELECT 1')
  }],
  ['a statement goes to its server, and says what it lacks', () => {
    const h = evidenceTab({ from: 'Stalk Summary', engine: 'pxc', text: "/* dbcanvas-qr-1-a */ UPDATE t SET a = 1", stackId: 1, nodeId: 'a', name: 'ps-01', database: 'shop' })
    same([h.engine, h.sql, h.note, h.database], ['mysql', 'UPDATE t SET a = 1', '', 'shop'])
    has(evidenceTab({ engine: 'mysql', text: 'SELECT a FROM t WHERE …' }).note, 'The text is cut')
    has(evidenceTab({ engine: 'postgres', text: `SELECT '${'x'.repeat(1015)}'` }).note, 'may be cut')
    has(evidenceTab({ engine: 'mysql', text: "CREATE USER a IDENTIFIED BY '********'" }).note, 'masked')
    if (evidenceTab({ engine: 'proxysql', text: 'SELECT 1' }) || evidenceTab({ engine: 'mysql', text: '  ' })) throw new Error('not a statement of an engine here')
    same(cutOf('SELECT 1', 'mysql'), '')
  }],
  ['placeholders become parameters, with the values that were sent', () => {
    const p = asParams("SELECT * FROM `t` WHERE a = ? AND b = '?' AND c IN (...) -- ?", 'mysql')
    same(p.text, "SELECT * FROM `t` WHERE a = :p1 AND b = '?' AND c IN (:p902) -- ?")
    same(p.types, { p902: 'list' })
    const h = evidenceTab({ engine: 'postgres', text: 'SELECT $2::int, $1, $2, $3 WHERE j ? $4', params: [{ value: "it's", type: 'text' }, { value: '5', type: 'number' }, { type: 'null', value: null }, { value: null }] })
    same(h.sql, 'SELECT :p2::int, :p1, :p2, :p3 WHERE j ? :p4')
    same(applyParams(h.sql, h.values, { engine: 'postgres', types: h.types }), "SELECT 5::int, 'it''s', 5, NULL WHERE j ? :p4")
    same(missingParams(h.sql, h.values, h.types, 'postgres').length, 1)
    has(h.note, 'the ones it was sent with: :p2, :p1, :p3', 'does not have the value of :p4')
  }],
  ['a MongoDB command is shell text', () => {
    same(mongoStatement('{"find":"orders","filter":{"cust":{"$numberInt":"42"},"_id":{"$oid":"65a1b2c3d4e5f60718293a4b"}},"sort":{"at":-1},"limit":5,"lsid":{"id":1},"$db":"shop"}'),
      { text: 'db.orders.find({ cust: 42, _id: ObjectId("65a1b2c3d4e5f60718293a4b") }).sort({ at: -1 }).limit(5)', database: 'shop' })
    // A log's sample: keys in the alphabet's order, the collection in the namespace.
    same(mongoStatement('{"filter":{"n":1234567890123456789},"find":"my-orders"}', { op: 'find', ns: 'shop.my-orders' }).text, 'db.getCollection("my-orders").find({ n: NumberLong("1234567890123456789") })')
    same(mongoStatement('{"aggregate":"o","pipeline":[{"$match":{"a":1}}]}', { op: 'getMore:aggregate', ns: 'shop.o' }).text, 'db.o.aggregate([{ $match: { a: 1 } }])')
    same(mongoStatement('{"multi":true,"q":{"a":1},"u":{"$set":{"b":2}},"upsert":false}', { op: 'update', ns: 'shop.o' }).text, 'db.runCommand({ update: "o", updates: [{ q: { a: 1 }, u: { $set: { b: 2 } }, multi: true, upsert: false }] })')
    same(mongoStatement('{"q":{"a":1}}', { op: 'insert', ns: 'shop.o' }).text, '')
    same(shellValue({ $date: { $numberLong: '0' } }), 'ISODate("1970-01-01T00:00:00.000Z")')
    has(evidenceTab({ engine: 'mongodb', text: '{"find":"o","filter":{"a":"xx…', op: 'find', ns: 'shop.o' }).note, 'The text is cut')
  }],
  ['statements are found in logs, statuses and slow logs', () => {
    same(statementsIn(PG_DEADLOCK, 'postgres').map((s) => [s.where, s.text.replace(/\s+/g, ' ')]), [
      ['process 2784 of the deadlock', 'UPDATE t SET a = 1 WHERE id = 2'], ['process 2790 of the deadlock', 'UPDATE t SET a = 2 WHERE id = 1']])
    same(statementsIn(MY_DEADLOCK, 'mysql').map((s) => [s.where, s.text]), [['session 12', "UPDATE orders SET s = 'a'\nWHERE id = 2"], ['session 13', "UPDATE orders SET s = 'b' WHERE id = 1"]])
    // As an event carries it: its header is folded away and each line names its level.
    same(statementsIn('duplicate key value\nDETAIL: Key (id)=(1) already exists.\nSTATEMENT: INSERT INTO t VALUES (1)', 'postgres').map((s) => s.text), ['INSERT INTO t VALUES (1)'])
    same(statementsIn('duration: 2409.7 ms  execute S_1: select 1', 'postgres').map((s) => s.text), ['select 1'])
    same(statementsIn('STATEMENT:  START_REPLICATION SLOT "a" 0/3', 'postgres'), [])
    const repl = statementsIn("[Repl] Replica SQL: Error 'Table 'x' exists' on query. Default database: 'shop'. Query: 'CREATE TABLE x (a INT)', Error_code: MY-001050", 'mysql')
    same([repl[0].text, repl[0].database], ['CREATE TABLE x (a INT)', 'shop'])
    const slow = statementsIn('# Time: 2026\n# User@Host: a[a]\n# Query_time: 12.5  Lock_time: 0\nuse shop;\nSET timestamp=1;\nSELECT *\nFROM t;\n# Time: 2026\n# Query_time: 1.0  Lock_time: 0\nSET timestamp=2;\nDELETE FROM t;', 'mysql')
    same(slow.map((s) => [s.where, s.database, s.text]), [['12.5 s', 'shop', 'SELECT *\nFROM t'], ['1.0 s', 'shop', 'DELETE FROM t']])
    same(statementsIn('{"t":1,"msg":"Slow query","attr":{"type":"command","ns":"shop.o","command":{"find":"o","filter":{"a":1}}}}', 'mongodb').length, 1)
    same(statementsIn('Percona Server for MongoDB 8.0\n```js\ndb.o.find({})\n```\npg-1, PostgreSQL 16\n```sql\nSELECT 1;\n```').map((s) => [s.engine, s.text]), [['mongodb', 'db.o.find({})'], ['postgres', 'SELECT 1']])
    same(statementsIn('rows examined 9, rows sent 1, executions 4\nSELECT `a` FROM `t` WHERE `b` = ?').map((s) => s.engine), ['mysql'])
    same(statementsIn('mysqld: ready for connections.\nThe Info: is not here', 'mysql'), [])
  }],
  ['the button and the list of statements', () => {
    has(text(<OpenInExplorer from="Packets" engine="mysql" text="SELECT 1" />), BTN, 'It is not run there.')
    same(text(<OpenInExplorer from="Packets" engine="clickhouse" text="SELECT 1" />), '')
    const h = text(<StatementsHere from="Log Summary" engine="mysql" text={MY_DEADLOCK} />)
    has(h, 'session 12', 'session 13')
    same(h.split(BTN).length - 1 >= 2, true)
    same(text(<StatementsHere engine="mysql" text="nothing" />), '')
  }],
  ['the tab: on its server, or asking for one', () => {
    const raw = JSON.stringify(evidenceTab({ from: 'Packets', engine: 'mongodb', op: 'find', ns: 'shop.o', text: '{"find":"o"}', stackId: 1, nodeId: 'm', name: 'psm-01', title: 'Frame #4' }))
    const h = readTab(raw)
    const t = tabFrom(h, connForRunner(conns, h))
    same([t.connectionId, t.command, t.database, t.title, !!t.offer.pick, t.armed], ['c~n~m', 'db.o.find({})', 'shop', 'Frame #4', false, undefined])
    const gone = readTab(JSON.stringify(evidenceTab({ from: 'Stalk Summary', engine: 'mysql', text: 'SELECT 1', name: 'pxc-2' })))
    same(connForRunner(conns, gone), null)
    const lost = tabFrom(gone, null)
    same([lost.connectionId, lost.offer.pick], ['', true])
    same(connsFor(conns, gone).map((c) => c.id), ['c~n~b', 'c~n~a'])
    const html = text(<SessionBar tab={{ ...lost, steps: [] }} conn={null} conns={conns} patch={noop} onRun={noop} />)
    has(html, 'From Stalk Summary', 'pxc-2 is not among the running servers.', 'Pick a MySQL server', 'lab · ps-01', 'Nothing has run here.')
    hasNot(html, 'pg-01', 'psm-01')
    has(text(<Offer offer={{ ...lost.offer, engine: 'valkey' }} conns={conns} onPick={noop} />), 'No Valkey server is running here.')
    same(pickedServer({ ...t, sql: 'db.o.find({a: 1})' }, conns[3]).command, 'db.o.find({a: 1})')
    // A node that now runs another engine is not the server it was.
    same(connForRunner(conns, { stackId: 1, nodeId: 'p', engine: 'mysql' }), null)
    same(readTab('{"v":1,"sql":"SELECT 1"}'), null)
  }],
  ['a statement of a run: its plan, its error, its whole text', () => {
    const s = { sql: 'SELECT 1…', full: 'SELECT 1, 2 /* dbcanvas-qr-9-a */', outcome: 'ok', part: 'body' }
    const plan = tabFrom(statementToTab(card, s, { engine: 'mysql', plan: true }), conns[0])
    same([plan.sql, plan.view, plan.measure, plan.options.measure], ['SELECT 1, 2', 'explain', true, true])
    has(plan.offer.note, 'Measure is on')
    const bad = tabFrom(statementToTab(card, { ...s, outcome: 'error', code: '40P01', message: 'deadlock detected' }, { engine: 'postgres' }), conns[2])
    same([bad.result.error.code, bad.result.error.sqlState, bad.result.error.past, bad.ranSql], ['40P01', '40P01', true, 'SELECT 1, 2'])
    same(tabFrom(statementToTab(card, { ...s, outcome: 'cut', message: 'Query execution was interrupted', code: '1317' }, { engine: 'mysql' }), conns[0]).offer.outcome, 'cut')
    has(statementToTab(card, { sql: 'SELECT…', outcome: 'ok' }).note, 'the text is cut')
    const h = text(<StatementTable list={[{ ...s, session: 1, iteration: 1, start: 0, end: 5 }, { sql: 'COMMIT', outcome: 'ok', session: 1, iteration: 1, start: 0, end: 5 }]} onExplore={noop} />)
    same([h.split('>Plan and cost<').length - 1, h.split(`>${BTN}<`).length - 1], [1, 2])
    same([canPlan({ sql: '/* a */ (select 1)' }), canPlan({ sql: 'SET x = 1' })], [true, false])
  }],
  ['Watch offers Activity and Across members for each server', () => {
    const cards = [card, { ...card, label: 'b' }, { ...card, nodeId: 'b', label: 'c' }, { ...card, nodeId: 'z', skip: true }]
    same(watchChoices(cards, [{ stackId: 1, nodeId: 'a', label: 'ps-01' }]).map((g) => [g.page, g.servers.map((s) => s.label)]), [['activity', ['ps-01', 'c']], ['members', ['ps-01', 'c']]])
    has(text(<WatchIn cards={cards} targets={[]} onWatch={noop} />), 'Watch in Explorer', 'label="Activity"', 'label="Across members"')
    same(text(<WatchIn cards={[]} onWatch={noop} />), '')
  }],
  ['a run\'s sessions are named by their card', () => {
    same([ownerText({ tool: 'queryrun', card: 'holder' }), ownerText({ tool: 'queryrun', label: '9-a' })], ['Query Runner: holder', 'Query Runner'])
    const d = { sessions: [{ id: '5', user: 'app', host: 'h', command: 'Query', statement: 'SELECT 1', timeSec: 1, owner: { tool: 'queryrun', card: 'holder' } }], waits: [], notes: [], canEnd: true, atMs: 1 }
    has(text(<ActivityView d={d} conn={conns[0]} view="sessions" setView={noop} a={{ mark: (s) => ownerText(s.owner), busy: '', highlight: '' }} frozen setFrozen={noop} />), 'Query Runner: holder')
  }],
  ['the node Activity view has the button on sessions and deadlocks', () => {
    const source = { from: 'Activity', name: 'ps-01', stackId: 1, nodeId: 'a', engine: 'mysql' }
    has(text(<Sessions s={{ sessions: [{ id: '5', user: 'a', host: 'h', db: 'shop', command: 'Query', statement: 'SELECT 1', timeSec: 1 }] }} a={{ source, busy: '', highlight: '' }} />), BTN)
    has(text(<DeadlockCard source={source} it={{ title: 'x', deadlock: { engine: 'mysql', txs: [{ n: 1, statement: 'UPDATE t SET a = 1' }] } }} />), BTN)
  }],
  ['Stalk Summary opens the whole of a shortened statement', () => {
    const cols = [{ key: 'id', label: 'Id' }, { key: 'info', label: 'Query', wide: true, stmt: true }]
    const rows = [{ id: '7', db: 'shop', info: 'SELECT a…', infoFull: 'SELECT a, b' }, { id: '8', info: '' }]
    same(text(<SortableTable columns={cols} rows={rows} open={{ from: 'Stalk Summary', engine: 'mysql' }} />).split(`>${BTN}<`).length - 1, 1)
    hasNot(text(<SortableTable columns={cols} rows={rows} />), BTN)
  }],
  ['Log Summary: the slow digest, an event and a line', () => {
    const src = { idx: 0, node: 'psm-01', name: 'mongod.log', engine: 'mongodb', nodeId: 'm', mongo: { digest: [{ key: 'k', ns: 'shop.o', op: 'find', shape: '{}', sample: '{"filter":{"a":1},"find":"o"}', ops: 1, millis: 900, maxMs: 900, sampleMs: 900, hist: [], plans: [], docsExamined: 1, returned: 1, firstTs: 1, lastTs: 2, sampleTs: 1 }] } }
    has(text(<SlowDigest bundle={{ stackId: 1, sources: [src] }} defaultOpen="k" />), BTN)
    const pg = { idx: 0, node: 'pg-01', name: 'pg.log', engine: 'postgres', nodeId: 'p' }
    const e = { no: 1, src: 0, ts: 1, line: 3, sev: 'warn', class: 'conflict', label: 'Deadlock detected', message: 'deadlock detected', detail: PG_DEADLOCK.split('\n').slice(1).map((l) => l.replace(/^.*\] /, '')).join('\n') }
    has(text(<EventDetail e={e} bundle={{ stackId: 1, sources: [pg] }} id="b" first={0} />), 'Statements in this record', 'process 2790 of the deadlock', BTN)
    const lines = PG_DEADLOCK.split('\n')
    has(text(<LineExplain note={{ from: 1, to: lines.length, kind: 'event', sev: 'warn', label: 'Deadlock' }} bundle={{ stackId: 1, sources: [pg] }} src={0} lineText={(n) => lines[n - 1]} />), BTN)
  }],
  ['Packets: the statement goes to the server of its connection', () => {
    const d = { packet: { no: 9, ts: 1, proto: 'MySQL', stream: 0, payloadLen: 1, frameLen: 1, src: '10.0.0.9:4', dst: '10.0.0.2:3306', query: '-- execute prepared statement 1' }, stream: { server: '10.0.0.2:3306' },
      statement: { engine: 'mysql', text: 'SELECT ? + ?', params: [{ value: '2', type: 'number' }, { value: null }] }, hex: '', bytes: 0 }
    const cap = { source: 'node', stackId: 1, nodeId: 'proxy', label: 'proxysql', hosts: [{ ip: '10.0.0.2', name: 'ps-01', stackId: 1, nodeId: 'a' }] }
    const s = packetSource(d, cap)
    same([s.nodeId, s.name], ['a', 'ps-01'])
    const h = evidenceTab(s)
    same([h.sql, h.values], ['SELECT :p1 + :p2', { p1: '2' }])
    has(h.note, 'left out')
    same(packetSource(d, { source: 'node', stackId: 1, nodeId: 'a', label: 'ps-01', hosts: [] }).nodeId, 'a')
    same([!!packetSource(d, { source: 'upload', hosts: [{ ip: '10.0.0.2' }] }).nodeId, packetSource(d, { source: 'upload' }).name], [false, '10.0.0.2:3306'])
    has(text(<PacketDetails d={d} cap={cap} first={0} />), BTN)
    hasNot(text(<PacketDetails d={{ ...d, statement: null }} cap={cap} first={0} />), BTN)
  }],
  ['MongoDB Diagnosis: a finding\'s statement and a sample', () => {
    const open = { from: 'MongoDB Diagnosis', name: 'psm-01' }
    has(text(<StatementNote s={{ op: 'find', ns: 'shop.o', shape: '{filter: {a: ?}}', sample: '{"filter":{"a":1},"find":"o"}', source: 'log', sentence: 'x' }} open={open} />), BTN)
    hasNot(text(<StatementNote s={{ op: 'find', ns: 'shop.o', source: 'log', sentence: 'x' }} open={open} />), BTN)
    has(text(<SampleBox text={'{"filter":{"a":1},"find":"o"}'} open={{ ...open, op: 'find', ns: 'shop.o' }} />), BTN)
  }],
  ['Core dump: a session, the lock queues and the InnoDB waits', () => {
    const opens = { from: 'Core dump', name: 'ps-01' }
    has(text(<SessionsPage envs={FIX_MYSQL_READERS} graph={FIX_WAITS} selected="121" onSelect={noop} opens={opens} />), BTN)
    has(text(<LockQueues envs={FIX_MYSQL_READERS} graph={FIX_WAITS} opens={opens} />), BTN)
    hasNot(text(<LockQueues envs={FIX_MYSQL_READERS} graph={FIX_WAITS} />), BTN)
    has(text(<LockWaits opens={opens} sessions={[{ threadId: 4, query: 'UPDATE t SET a = 1' }]} innodb={{ transactions: [{ id: 1, threadId: 4, waiting: true, blockedByTrx: 2 }, { id: 2, threadId: 5 }] }} />), BTN)
  }],
  ['Investigations names the evidence\'s server', () => {
    const s = evidenceSource({ nodes: [{ id: 'n1', name: 'pxc-2' }] }, { nodeId: 'n1', medium: 'slow-log', name: 'slow.log' })
    same([s.name, s.engine, s.title], ['pxc-2', 'mysql', 'slow.log'])
    const h = evidenceTab({ ...s, text: 'SELECT 1' })
    same([h.nodeId, connsFor(conns, h)[0].id], ['', 'c~n~b'])
  }],
]
