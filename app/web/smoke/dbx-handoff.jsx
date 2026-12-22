// The session bar, the split and the hand-off between the Database Explorer and the Query Runner.
import { renderToString } from 'react-dom/server'
import { SessionBar, clock } from '../src/components/dbx/SessionBar.jsx'
import { SplitView } from '../src/components/dbx/SplitView.jsx'
import { LoopDialog, LoopHandoff } from '../src/components/dbx/LoopHandoff.jsx'
import {
  addCards, cardToTab, cardsPayload, connForRunner, fillParams, holderWaiter, joinSQL, loopReason, paramProblem, readCards, readTab,
  runnerNodeId, setupOf, splitCards, statementToTab, stepEnd, stepStart, tabCard, txControl, wrapBody,
} from '../src/lib/dbxLoop.js'
import { emptyScenario, newCard, validate } from '../src/components/queryrun/model.js'
import { Arrived } from '../src/pages/QueryRunner.jsx'

const same = (got, want, what) => { if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(`${what}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`) }
const has = (html, ...words) => { const t = html.replace(/<!-- -->/g, ''); for (const w of words) if (!t.includes(w)) throw new Error(`missing "${w}" in ${t.slice(0, 1500)}`) }

const conn = { id: '3~n~n1', stackId: 3, nodeId: 'n1', label: 'pxc-1', engine: 'mysql', kind: 'pxc', transport: 'network', user: 'admin' }
const conn2 = { ...conn, id: '3~n~n2', nodeId: 'n2', label: 'pxc-2' }
const ses = (o = {}) => ({ id: 's1', connectionId: conn.id, engine: 'mysql', serverId: '42', server: 'pxc-1:3306', user: 'admin', tx: { state: 'none' }, isolation: 'REPEATABLE READ', autocommit: 'on', changes: [], closesInMs: 900000, ...o })
const tab = (o = {}) => ({ key: 'q1', connectionId: conn.id, database: 'shop', sql: 'UPDATE t SET v = 1 WHERE id = 1', steps: [], ...o })
const bar = (t, c = conn) => renderToString(<SessionBar tab={t} conn={c} patch={() => {}} onRun={() => {}} say={() => {}} onSplit={() => {}} />)
const step = (at, ms, sql, code) => ({ id: `${at}`, at, ms, sql, error: code ? { code, message: code } : null })

export const checks = [
  ['session bar: who, transaction, changes', () => {
    has(bar(tab({ session: ses({ tx: { state: 'open', statements: 2, ageMs: 42000 }, changes: [{ kind: 'set', name: 'sql_mode', setup: "SET sql_mode=''" }, { kind: 'temp', name: 'tt', setup: 'CREATE TEMPORARY TABLE tt (id int)' }] }) })),
      'id 42', 'on pxc-1:3306', 'as admin', 'transaction open for 0:42, 2 statements', 'Commit', 'Roll back', 'repeatable read', 'autocommit', 'sql_mode', 'temporary table tt', 'Reset', 'Split')
    const failed = bar(tab({ session: ses({ engine: 'postgres', tx: { state: 'failed', ageMs: 1000 } }) }), { ...conn, engine: 'postgres' })
    has(failed, 'failed transaction', 'Roll back', 'pid 42')
    if (failed.includes('Commit<')) throw new Error('a failed transaction offers Commit')
    if (clock(3725000) !== '1:02:05') throw new Error(clock(3725000))
  }],
  ['session bar: idle warning, ended, none to hold', () => {
    has(bar(tab({ session: ses({ tx: { state: 'open', statements: 1, ageMs: 80000 }, closesInMs: 40000 }) })), 'Closes in 0:40 for being idle, and its transaction is rolled back.', 'Keep it open')
    has(bar(tab({ sessionEnded: 'this session has ended: it was idle for 15 minutes' })), 'The session ended:', 'it was idle for 15 minutes. The next run opens a new one.')
    has(bar(tab(), { ...conn, engine: 'clickhouse' }), 'No session.', 'each run is a request of its own')
    has(bar(tab()), 'No session yet')
    has(bar(tab({ offer: { setup: 'SET a=1;', note: 'N.', title: 'holder' } })), 'From the Query Runner', 'Nothing has run here', 'Run this setup first')
  }],
  ['loop: which servers, by the Query Runner\'s own id', () => {
    same(runnerNodeId(conn), 'n1', 'node')
    same(runnerNodeId({ id: '3~aio~n9~mysql84-1', nodeId: 'n9' }), 'n9#mysql84-1', 'All-in-One')
    same(runnerNodeId({ id: '3~k8s~f1~pxc-haproxy', nodeId: 'f1', kind: 'k8s-haproxy' }), 'k8s:f1/pxc-haproxy', 'Kubernetes')
    same(runnerNodeId({ id: '3~hap~n4~write', nodeId: 'n4', kind: 'haproxy-write' }), 'proxy:3~hap~n4~write', 'proxy')
    same(runnerNodeId({ id: '3~aio~n9~ha01.read', nodeId: 'n9', kind: 'haproxy-read' }), 'proxy:3~aio~n9~ha01.read', 'a proxy inside an All-in-One node')
    same(connForRunner([conn, conn2], { stackId: '3', nodeId: 'n2' }), conn2, 'back')
    if (loopReason(conn)) throw new Error(loopReason(conn))
    for (const c of [{ ...conn, engine: 'mongodb' }, { ...conn, engine: 'valkey' }, { ...conn, engine: 'clickhouse' }, { ...conn, engine: 'postgres', transport: 'exec' }, { ...conn, policy: 'pmm-internal' }]) if (!loopReason(c)) throw new Error(`offered on ${JSON.stringify(c)}`)
    has(renderToString(<LoopHandoff tab={tab()} conn={{ ...conn, engine: 'mongodb' }} />), 'Loop it in Query Runner', 'disabled', 'PostgreSQL only')
  }],
  ['loop: transactions', () => {
    same(txControl('BEGIN; UPDATE t SET a=1'), { any: true, endsFirst: false, open: true }, 'left open')
    same(txControl('START TRANSACTION; SELECT 1; ROLLBACK TO a; COMMIT;'), { any: true, endsFirst: false, open: false }, 'closed')
    same(txControl("CREATE PROCEDURE p() BEGIN SELECT 1; END").any, false, 'a routine')
    same(txControl('SELECT CASE WHEN 1 THEN 2 END').any, false, 'CASE')
    const open = ses({ tx: { state: 'open', statements: 1 } })
    same(wrapBody('SELECT 1', open).txn, { mode: 'iteration', isolation: 'repeatable read', end: 'rollback' }, 'open')
    same(wrapBody('SELECT 1', { ...open, txEnd: 'commit' }).txn.end, '', 'after a commit')
    same(wrapBody('SELECT 1', ses()).txn.mode, '', 'none')
    same(wrapBody('BEGIN; SELECT 1', ses()).sql, 'BEGIN; SELECT 1;\nROLLBACK;', 'its own, left open')
    same(joinSQL(['SELECT 1 -- x', 'SELECT 2;']), 'SELECT 1 -- x\n;\nSELECT 2;', 'comment')
  }],
  ['loop: a tab with its setup and parameters', () => {
    const t = tab({ params: { id: 7, name: "o'x" }, session: ses({ changes: [{ kind: 'use', name: 'other', setup: 'USE other' }, { kind: 'set', name: 'a', setup: 'SET a=1' }, { kind: 'temp', name: 'tt', setup: 'CREATE TEMPORARY TABLE tt (id int)' }] }) })
    same(setupOf(t).setupSQL, 'SET a=1;\nCREATE TEMPORARY TABLE tt (id int);', 'setup')
    same([setupOf(t).database, setupOf({ ...t, database: '' }).database], ['shop', 'other'], 'database')
    const { card } = tabCard(t, conn, 'SELECT * FROM t WHERE id = :id AND n = :name', { id: { kind: 'rand', a: '1', b: '9' } })
    same(card.sql, "SELECT * FROM t WHERE id = {{rand 1 9}} AND n = 'o''x'", 'body')
    same(fillParams('SELECT :a, :b', { a: 1, b: 2 }, { a: { kind: 'thread' }, b: { kind: 'iteration' } }), 'SELECT {{thread}}, {{iteration}}', 'placeholders')
    if (!paramProblem(['id'], {}) || !paramProblem(['id'], { id: 1 }, { id: { kind: 'rand', a: '9', b: '1' } }) || paramProblem(['id'], { id: 1 })) throw new Error('paramProblem')
    has(renderToString(<LoopDialog tab={t} conn={conn} sources={[{ id: 'all', label: 'The whole editor', text: 'SELECT :id' }]} onClose={() => {}} />),
      'Nothing starts', ':id', 'a random number', 'SELECT 7', 'SET a=1', 'their rows are not carried over', 'as admin')
  }],
  ['loop: two sessions, in the order they ran', () => {
    const a = tab({ session: ses({ changes: [{ kind: 'set', name: 'x', setup: 'SET x=1' }] }), steps: [step(500, 1, 'SELECT old'), step(1000, 5, 'SET x=1;'), step(2000, 5, 'BEGIN'), step(3000, 10, 'UPDATE t SET v=1'), step(33000, 5, 'ROLLBACK')] })
    const b = tab({ key: 'q2', connectionId: conn2.id, steps: [step(2500, 5, 'SELEC', '1064'), step(5000, 28010, 'UPDATE t SET v=2')] })
    const r = splitCards({ tab: a, conn }, { tab: b, conn: conn2 }, 900)
    same(r.cards.map((c) => [c.label, c.nodeId, c.count]), [['A', 'n1', 1], ['B', 'n2', 1]], 'cards')
    same(r.cards[0].setupSQL, 'SET x=1;', 'setup')
    same(r.cards[0].sql, 'BEGIN;\n-- @sleep 995ms\nUPDATE t SET v=1;\n-- @sleep 3990ms\nROLLBACK;', 'A')
    same(r.cards[1].sql, 'UPDATE t SET v=2;', 'B')
    same(r.cards[1].start.event, 'running', 'start')
    if (r.cards[1].start.minRunningMs < 2990 || r.cards[1].start.minRunningMs > 3010) throw new Error(`gap ${r.cards[1].start.minRunningMs}`)
    if (!r.notes.some((n) => n.includes('1 statement that failed'))) throw new Error(r.notes.join())
    // B first, and done before A began.
    const f = splitCards({ tab: tab({ steps: [step(5000, 1, 'SELECT 1')] }), conn }, { tab: tab({ steps: [step(1000, 1, 'SELECT 2')] }), conn: conn2 })
    same(f.cards.map((c) => [c.label, c.start]), [['B', { kind: '' }], ['A', { kind: 'card', card: 'b', event: 'finishes' }]], 'B leads')
    const html = renderToString(<SplitView a={{ ...a, splitAt: 900 }} b={{ ...b, running: true, runningSince: Date.now() }} connA={conn} connB={conn2} focus="q1" render={(t) => <p>{t.key}</p>} />)
    has(html, 'Session A', 'Session B', 'pxc-1 and pxc-2', 'What ran, in order', 'UPDATE t SET v=2', 'Close split', 'A statement that is still waiting goes too')
    if (html.includes('SELECT old')) throw new Error('a step from before the split is listed')
  }],
  ['loop: arriving in the Query Runner', () => {
    const targets = [{ stackId: 3, nodeId: 'n1', label: 'pxc-1' }, { stackId: 3, nodeId: 'proxy:3~hap~n4~write', label: 'ha', via: 'HAProxy' }]
    const pair = holderWaiter({ holder: { stackId: 3, nodeId: 'n1', sql: 'UPDATE t SET v=1' }, waiter: { stackId: 3, nodeId: 'proxy:3~hap~n4~write', sql: 'UPDATE t SET v=2' } })
    const h = readCards('qr-cards', JSON.stringify(cardsPayload(pair, ['n'])))
    const r = addCards({ ...emptyScenario(), cards: [newCard(1, { label: 'Holder', sql: 'SELECT 9', stackId: 3, nodeId: 'n1' })] }, h, targets)
    same(r.draft.cards.map((c) => c.label), ['Holder', 'holder 2', 'waiter'], 'labels')
    same(r.draft.cards[2].start.card, r.draft.cards[1].id, 'start follows the new id')
    same(r.proxies, ['waiter'], 'proxy')
    const bad = validate(r.draft).filter((p) => !p.warning)
    if (bad.length) throw new Error(JSON.stringify(bad))
    const old = readCards('qr-sql', JSON.stringify({ stackId: 3, nodeId: 'gone', sql: 'SELECT * FROM t' }))
    const o = addCards(null, old, targets)
    same([o.draft.cards.length, o.missing.length, o.draft.cards[0].threads], [1, 1, 4], 'qr-sql')
    if (readCards('qr-cards', '{') !== null || !readCards('qr-cards', '{"v":2}').unread) throw new Error('readCards')
    has(renderToString(<Arrived info={{ from: 'Database Explorer', notes: ['n'], labels: ['A', 'B'], proxies: ['B'], asked: 0 }} />), 'came from the Database Explorer', 'Nothing has started', 'through a proxy')
  }],
  ['back to the Explorer', () => {
    const card = newCard(1, { stackId: 3, nodeId: 'n1', database: 'shop', setupSQL: 'SET a={{thread}}', sql: 'UPDATE t SET v={{rand 5 9}}\n-- @sleep 2s', txn: { mode: 'iteration', isolation: 'serializable', end: 'rollback' } })
    const t = readTab(JSON.stringify(cardToTab(card)))
    same([t.setup, t.sql.split('\n')[0]], ['SET a=1', 'UPDATE t SET v=5'], 'card')
    has(t.note, 'serializable', 'rollback', 'first value', '@sleep')
    const s = statementToTab(card, { part: 'body', sql: '/* dbcanvas-qr-ab-c1 */ UPDATE t SET v=7', outcome: 'error', code: '1213', message: 'Deadlock found' })
    same(s.sql, 'UPDATE t SET v=7', 'statement')
    same([s.error.code, s.error.message], ['1213', 'Deadlock found'], 'its error')
    if (readTab('{"v":2,"nodeId":"x"}') || readTab('nope')) throw new Error('readTab')
  }],
  ['the record of a tab\'s steps', () => {
    let l = stepStart([], 'x', 'SELECT 1')
    if (l[0].ms !== null) throw new Error('a started step is not running')
    l = stepEnd(l, 'x', { sets: [{ rowCount: 2 }], error: { code: '1205', message: 'm' } })
    if (l[0].ms === null || l[0].rows !== 2 || l[0].error.code !== '1205') throw new Error(JSON.stringify(l))
  }],
]
