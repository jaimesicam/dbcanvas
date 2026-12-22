// Render checks for the Explorer's waiting panel, error help and Activity page.
import { renderToString } from 'react-dom/server'
import { WaitView, WaitSummary, HelpView, excerptAt, secs } from '../src/components/dbx/WaitPanel.jsx'
import { ActivityView, ActivityPane } from '../src/components/dbx/ActivityPane.jsx'
import { RunningPlan } from '../src/components/Activity.jsx'
import { canExplain, explainAsk, openable, runningPlan } from '../src/lib/dbxRunning.js'
import { tryQuestion } from '../src/components/dbx/measure/Try.jsx'

const text = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"')
const has = (html, ...want) => { for (const w of want) if (!html.includes(w)) throw new Error(`missing ${JSON.stringify(w)}`) }
const hasNot = (html, ...no) => { for (const w of no) if (html.includes(w)) throw new Error(`unexpected ${JSON.stringify(w)}`) }
const noop = () => {}

const tab = { session: { id: 'aa' }, sql: 'UPDATE t SET a = 1', connectionId: 'c1' }
const conn = { id: 'c1', stackId: 1, group: 'MySQL', engine: 'mysql', label: 'pxc-1' }
const view = {
  kind: 'row', sentence: 'Waiting for a row another session has locked.', state: 'updating', serverId: '42', elapsedMs: 6400, waitMs: 6000,
  thing: { text: 'a row in shop.orders', index: 'PRIMARY', data: '1', mode: 'X', held: 'X' },
  holder: { id: '7', user: 'app', host: '10.0.0.1:5', idle: true, idleS: 40, trxAgeS: 41, statement: 'UPDATE shop.orders SET b = 2', killable: true, owner: { tool: 'explorer', session: 'bb' }, rowsModified: 3 },
  timeout: { name: 'innodb_lock_wait_timeout', seconds: 50, leftMs: 44000 }, queries: ['SELECT * FROM sys.innodb_lock_waits'],
}
const wait = { totalMs: 6400, lockMs: 6200, sentence: 'About 6.2 s of 6.4 s was spent waiting for a row in shop.orders.', last: view }
const session = (id, more) => ({ id, user: 'app', host: 'h', command: 'Query', timeSec: 3, statement: `SELECT ${id}`, killable: true, ...more })
const act = {
  engine: 'mysql', atMs: 1, server: 'pxc-1:3306', canEnd: true, notes: [], ddl: [], queries: ['SHOW FULL PROCESSLIST'],
  held: [{ label: 'History list', value: '12', session: '7', note: 'Old row versions not yet cleared.' }],
  sessions: [session('7', { command: 'Sleep', trxAgeSec: 41, owner: { tool: 'explorer', session: 'aa' } }), session('42', { waiting: true, blockedBy: ['7'] }), session('1', { user: 'system user' })],
  waits: [{ waiter: '42', blocker: '7', kind: 'row', object: 'shop.orders' }],
}
const a = { kill: noop, explain: noop, open: noop, killable: true, explainable: true, busy: '', highlight: '', mark: () => null }

const op = { id: '101', command: 'command', db: 'shop.orders', timeSec: 4, statement: 'find orders {…}', planSummary: 'COLLSCAN', docsExamined: 5000, keysExamined: 0,
  commandDoc: '{"find":"orders","filter":{"z":1},"sort":{"z":1,"b":-1,"a":1},"limit":5}' }

export const checks = [
  ['a running MongoDB operation: its plan, its text, and what is explained', () => {
    const o = openable(op, 'mongodb')
    if (o.text !== 'db.orders.find({ z: 1 }).sort({ z: 1, b: -1, a: 1 }).limit(5)' || o.database !== 'shop') throw new Error(JSON.stringify(o))
    const u = openable({ ...op, commandDoc: '{"update":"orders","updates":[{"q":{"s":"x"},"u":{"$set":{"n":1}},"multi":true}]}' }, 'mongodb')
    if (!u.text.startsWith('db.runCommand({ update: "orders", updates: [{ q: { s: "x" }')) throw new Error(u.text)
    if (!openable({ ...op, commandDoc: '' }, 'mongodb').why || explainAsk(op, 'mongodb').statement !== op.commandDoc) throw new Error('the document is what counts')
    if (runningPlan(op) !== 'COLLSCAN, 0 keys and 5,000 documents read so far') throw new Error(runningPlan(op))
    const on = { explainable: true }
    if (!canExplain(on, op) || canExplain(on, { ...op, commandDoc: '{"insert":"orders"}' }) || canExplain({}, op)) throw new Error('canExplain')
    const mongo = { ...conn, engine: 'mongodb' }
    for (const v of ['sessions', 'blocking']) {
      const h = text(<ActivityView d={{ ...act, engine: 'mongodb', sessions: [op], waits: [{ waiter: '101', kind: 'lock', object: 'shop.orders' }] }} conn={mongo} view={v} setView={noop} a={{ ...a, noOpen: (s) => openable(s, 'mongodb').why }} setFrozen={noop} />)
      has(h, 'COLLSCAN, 0 keys and 5,000 documents read so far', 'EXPLAIN', '>open')
    }
    has(text(<RunningPlan s={op} text='{"queryPlanner":{"namespace":"shop.orders","winningPlan":{"stage":"SORT","inputStage":{"stage":"COLLSCAN","filter":{"z":1}}}}}' />), 'The server runs it with', 'SORT', 'COLLSCAN', 'if it started now')
    has(text(<RunningPlan s={op} text="that operation has ended" />), 'that operation has ended')
  }],
  ['a Valkey client: its command by name, or an own tab by its text', () => {
    const c = { id: '9', command: 'blocked', waiting: true, timeSec: 3, statement: 'blpop', nameOnly: true, db: '0' }
    const mine = { ...c, id: '8', statement: 'BLPOP jobs 0', nameOnly: false }
    if (!openable(c, 'valkey').why || openable(mine, 'valkey').text !== 'BLPOP jobs 0') throw new Error('openable')
    const waits = [{ waiter: '9', kind: 'key', waitSec: 3, object: 'a key another client has to write (BLPOP). The server does not tell which key' }, { waiter: '8', kind: 'key', waitSec: 3, object: 'jobs, which another client has to write (BLPOP)' }]
    const h = text(<ActivityView d={{ ...act, engine: 'valkey', sessions: [c, mine], waits }} conn={{ ...conn, engine: 'valkey' }} view="blocking" setView={noop} a={{ ...a, explainable: false, noOpen: (s) => openable(s, 'valkey').why }} setFrozen={noop} />)
    has(h, 'for jobs, which another client', 'The server does not tell which key', 'name only', 'not its arguments', 'open in a tab', 'Waiting for a key, as their command asks')
    hasNot(h, 'EXPLAIN', 'key lock')
  }],
  ['the question before a write is tried names its triggers', () => {
    const q = tryQuestion({ known: true, text: 'about 3 rows: the whole of t', triggers: 't has the trigger audit: what it does outside the database is not undone.' }, 'mysql')
    has(q, 'changes about 3 rows', 'stay locked', 'the trigger audit')
    hasNot(tryQuestion(null, 'postgres'), 'trigger', 'undefined')
    has(tryQuestion({ known: false, triggers: 'T.' }, 'mysql'), 'T.')
  }],
  ['a row wait draws you, the row and its holder', () => {
    const h = text(<WaitView d={{ view, server: 'pxc-1:3306' }} tab={tab} conn={conn} elapsed={6400} onCancel={noop} onEnd={noop} onActivity={noop} />)
    has(h, view.sentence, 'a row in shop.orders', 'another Explorer tab', 'innodb_lock_wait_timeout', '44 s', 'End the session that holds it', 'Open in Activity', 'Cancel my statement', 'Runs nothing for 40 s')
  }],
  ['a read-only connection cannot end the holder', () => {
    has(text(<WaitView d={{ view }} tab={tab} conn={{ ...conn, readOnly: true }} elapsed={1} onEnd={noop} />), 'This connection is read-only here.')
  }],
  ['no reading yet, and one that failed', () => {
    has(text(<WaitView d={null} tab={tab} conn={conn} elapsed={900} />), 'Running.', '0.9 s')
    has(text(<WaitView d={{ error: 'this statement could not be watched' }} tab={tab} conn={conn} elapsed={900} />), 'could not be watched')
  }],
  ['a holder the server does not name', () => {
    const h = text(<WaitView d={{ view: { ...view, holder: undefined, maybe: [view.holder] } }} tab={tab} conn={conn} elapsed={1} onEnd={noop} />)
    has(h, 'Not known.', 'have a transaction open')
    hasNot(h, 'End the session')
  }],
  ['the summary stays over the result', () => {
    has(text(<WaitSummary res={{ extra: { wait } }} tab={tab} />), wait.sentence, 'Session 7 held it.')
    if (renderToString(<WaitSummary res={{}} tab={tab} />)) throw new Error('a run that did not wait has a summary')
  }],
  ['a lock wait timeout says who held it', () => {
    has(text(<HelpView wait={wait} err={{ code: '1205' }} statement="" tab={tab} conn={conn} />), wait.sentence, 'UPDATE shop.orders SET b = 2')
  }],
  ['a deadlock is two statements', () => {
    const help = { title: 'The latest deadlock on this server', points: [], you: '42', deadlock: { at: '2026-01-01', raw: 'raw', txs: [{ n: 1, thread: '42', statement: 'UPDATE a', holds: 'x', waitsFor: 'y', victim: true }, { n: 2, thread: '7', statement: 'UPDATE b' }] } }
    has(text(<HelpView help={help} err={{ code: '1213' }} statement="" tab={tab} conn={conn} />), 'UPDATE a', 'UPDATE b', 'rolled back', '>you<')
  }],
  ['the row already there, and where writes go', () => {
    has(text(<HelpView help={{ points: [], rows: { title: 't with id = 1', columns: [{ name: 'id' }], rows: [[1]], sql: 'SELECT 1' } }} err={{ code: '1062' }} statement="" tab={tab} conn={conn} />), 't with id = 1', 'SELECT 1')
    has(text(<HelpView help={{ points: ['p'] }} err={{ code: '1290' }} statement="" tab={tab} conn={conn} openTab={noop} conns={[conn, { ...conn, id: 'c2', label: 'haproxy', preferred: true }]} />), 'Open this on haproxy')
  }],
  ['nothing known shows nothing', () => {
    if (renderToString(<HelpView err={{ code: '1' }} statement="" tab={tab} conn={conn} />)) throw new Error('an empty box')
  }],
  ['a position is a line and a place on it', () => {
    const e = excerptAt('SELECT 1,\n  \u{1F600} FORM t', 15)
    if (!e || e.line !== 2 || !e.after.startsWith('FORM')) throw new Error(JSON.stringify(e))
    if (excerptAt('a', 9)) throw new Error('past the end')
    if (secs(61000) !== '61 s' || secs(1234) !== '1.2 s') throw new Error('times')
  }],
  ['Activity: every view, own sessions, folded ones', () => {
    for (const v of ['blocking', 'trx', 'sessions', 'ddl']) {
      const h = text(<ActivityView d={act} conn={conn} view={v} setView={noop} a={{ ...a, mark: (s) => (s.owner ? 'MINE' : null) }} setFrozen={noop} onQuery={noop} />)
      has(h, 'answered by pxc-1:3306', 'Who blocks whom')
      if (v === 'blocking') has(h, 'Blocker #7', 'MINE')
      if (v === 'trx') has(h, 'History list', '1 of 1 open transactions')
      if (v === 'sessions') { has(h, '1 of the server', 'EXPLAIN'); hasNot(h, 'CPU / I/O') }
    }
  }],
  ['Activity: loading, failed, read-only, no connection', () => {
    has(text(<ActivityView d={null} conn={conn} view="blocking" setView={noop} a={a} setFrozen={noop} />), 'Asking pxc-1.')
    has(text(<ActivityView d={null} err="refused" conn={conn} view="blocking" setView={noop} a={a} setFrozen={noop} />), 'refused')
    has(text(<ActivityView d={{ ...act, canEnd: false }} conn={conn} view="blocking" setView={noop} a={{ ...a, killable: false }} setFrozen={noop} />), 'sessions cannot be ended')
    has(text(<ActivityPane conn={null} tab={tab} say={noop} />), 'Pick a connection')
  }],
]
