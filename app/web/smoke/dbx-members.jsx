// Render checks for the Explorer's Across members page and the "who answered" line.
import { renderToString } from 'react-dom/server'
import { MembersPane, MemberChip } from '../src/components/dbx/MembersPane.jsx'
import { MemberGrid } from '../src/components/dbx/members/MemberGrid.jsx'
import { AskWrite, PlanOut, RunOut } from '../src/components/dbx/members/RunView.jsx'
import { DataResult, StateView } from '../src/components/dbx/members/CompareViews.jsx'
import { MemberChecks } from '../src/components/dbx/ChecksPane.jsx'
import { ActivityView } from '../src/components/dbx/ActivityPane.jsx'
import { TableMembersView } from '../src/components/dbx/members/TableMembers.jsx'
import { submissionFor, watchRuns } from '../src/components/dbx/members/across.js'
import { watchStep } from '../src/components/dbx/measure/lib.js'
import { connKind, proxyOf, roleText } from '../src/components/dbx/schema/connections.js'
import { WhoAnswered, WhoList } from '../src/components/dbx/members/WhoAnswered.jsx'
import { alignRuns, mergeRuns, oddCells, planGroups, whoText } from '../src/components/dbx/members/lib.js'

const ok = (c, m) => { if (!c) throw new Error(m) }
const html = (el) => renderToString(el).replace(/<!-- -->/g, '')
const col = (name, semanticType = 'string') => ({ name, semanticType })
const run = (label, columns, rows, error) => ({ id: label, label, atMs: 0, result: error ? { error } : { durationMs: 1, sets: [{ kind: 'rows', columns, rows }] } })
const vars = [col('Variable_name'), col('Value')]
const three = [
  run('a', vars, [['x', '1'], ['y', '1']]), run('b', vars, [['y', '1'], ['x', '2']]), run('c', vars, [['x', '1'], ['y', '1'], ['z', null]]),
]
const members = [{ id: 'a', label: 'pxc-1', role: 'primary', writer: true }, { id: 'b', label: 'pxc-2', role: 'replica', lag: '4 s behind', behind: true }]

export const checks = [
  ['rows are matched by their key and the odd cell marked', () => {
    const a = alignRuns(three)
    ok(a.how === 'key' && a.keys[0] === 'Variable_name', JSON.stringify(a))
    const x = a.rows.find((r) => r.name === 'x')
    ok(x.differs && x.odd.join() === '1', 'x')
    ok(!a.rows.find((r) => r.name === 'y').differs, 'y')
    const z = a.rows.find((r) => r.name === 'z')
    ok(z.cells[0] === undefined && z.cells[2] === null && z.odd.join() === '2', 'a NULL is not a missing row')
  }],
  ['one row per member becomes a row per column', () => {
    const a = alignRuns([run('a', [col('h'), col('n')], [['h1', 1]]), run('b', [col('h'), col('n')], [['h2', 1]]), run('c', [], null, { message: 'gone' })])
    ok(a.how === 'one' && a.rows.length === 2 && a.rows[0].name === 'h' && a.rows[0].odd.length === 2 && !a.rows[1].differs, JSON.stringify(a))
  }],
  ['rows with nothing to match on go by position', () => {
    const a = alignRuns([run('a', [col('v')], [['1'], ['1']]), run('b', [col('v')], [['1'], ['2']])])
    ok(a.how === 'position' && a.rows[1].differs, JSON.stringify(a))
  }],
  ['a member that failed is not a difference', () => ok(oddCells(['1', undefined], [true, false]).length === 0, 'odd')],
  ['merged results carry the member, and counts add up', () => {
    const m = mergeRuns([run('a', [col('reply', 'integer')], [[3]]), run('b', [col('reply', 'integer')], [[4]])])
    ok(m.total === 7 && m.columns[0].name === 'member' && m.rows[1][0] === 'b', JSON.stringify(m))
  }],
  ['plans are the same whatever they cost', () => {
    const p = (cost, node) => run('m' + cost, [col('p')], [[`{"Node": "${node}", "cost": "${cost}"}`]])
    ok(planGroups([p('1.5', 'Seq'), p('20', 'Seq'), p('3', 'Index')]).length === 2, 'groups')
    ok(html(<PlanOut runs={[p('1.5', 'Seq'), p('20', 'Seq')]} />).includes('same plan'), 'text')
  }],
  ['the run result renders in both shapes', () => {
    ok(html(<RunOut runs={three} />).includes('Rows matched by Variable_name'), 'side')
    ok(html(<RunOut runs={three} sharded />).includes('Merged'), 'merged')
    ok(html(<RunOut runs={[run('a', [], null, { display: 'ERROR 1' }), { id: 'b', label: 'b', result: { sets: [{ affectedRows: 2 }] } }]} />).includes('2 rows affected'), 'affected')
  }],
  ['a write names its member', () => {
    const h = html(<AskWrite asking={{ does: 'write', word: 'DELETE' }} cluster={{ members }} members={members} />)
    ok(h.includes('Run on pxc-1') && !h.includes('Run on all'), h)
    ok(html(<AskWrite asking={{ does: 'setting', word: 'SET' }} cluster={{ members }} members={members} />).includes('Run on all 2 ticked'), 'setting')
  }],
  ['expected differences are set aside', () => {
    const rows = [{ name: 'server_id', cells: ['1', '2'], odd: [0, 1], differs: true, expected: 'identifies the server' }]
    const h = html(<MemberGrid members={members} rows={rows} />)
    ok(h.includes('1 expected to differ') && !h.includes('server_id'), h)
  }],
  ['state, data and chips render', () => {
    ok(html(<StateView state={{ cluster: { members }, rows: [{ group: 'Server', name: 'version', cells: ['8', null], odd: [0, 1], differs: true }], readings: [{ member: 1, row: 'version', text: 'old', tone: 'warning' }], spreadMs: 2 }} />).includes('From version'), 'state')
    ok(html(<DataResult d={{ cluster: { members }, key: ['id'], ranges: 4, read: 4000, differ: 0, settled: 1, rows: [], note: 'Nothing was written.', ms: 12 }} />).includes('the same'), 'data')
    ok(html(<MemberChip m={members[1]} on />).includes('4 s behind'), 'chip')
    ok(html(<MembersPane conn={null} tab={{}} />).includes('Pick a connection'), 'empty')
    html(<MembersPane conn={{ id: '1~n~a', engine: 'mysql', label: 'a' }} tab={{ sql: '', mongo: {} }} />)
  }],
  ['a guess about who answered says so', () => {
    const who = { label: 'ps-2', role: 'replica', lag: '4 s behind', behind: true, guess: true, how: 'Asked again.' }
    ok(whoText(who) === 'Probably answered by ps-2 (replica, 4 s behind)', whoText(who))
    ok(html(<WhoAnswered who={who} />).includes('probably'), 'line')
    ok(html(<WhoAnswered />) === '', 'nothing')
  }],
  ['a watch has a line per member, matched by name between readings', () => {
    const at = (a, b) => watchRuns([run('a', vars, [['x', a], ['y', 1]]), run('b', vars, [['x', b], ['y', 1]]), run('c', [], null, { message: 'gone' })])
    const one = at(10, 5)
    ok(one.rows.map((r) => r[0]).join() === 'a,b,a,b' && one.columns.join() === 'member,Variable_name,Value', JSON.stringify(one))
    const two = watchStep(watchStep(null, one, 0), at(30, 5), 2000)
    ok(two.rows[0].cells[2].rate === 10 && two.rows[0].changed && !two.rows[1].changed, JSON.stringify(two.rows[0]))
    const single = watchRuns([run('a', [col('n')], [[1]]), run('b', [col('n')], [[2]])])
    ok(single.rows.length === 2 && single.keys[0] !== single.keys[1], JSON.stringify(single))
  }],
  ['a statement goes where its engine reads it, as the tab', () => {
    const t = { database: 'd', limit: 5, runAs: 'app' }
    ok(submissionFor({ id: 'c', engine: 'mongodb' }, t, 'db.x.find({})').command === 'db.x.find({})', 'mongo')
    const m = submissionFor({ id: 'c', engine: 'mysql' }, t, 'SELECT 1')
    ok(m.sql === 'SELECT 1' && m.runAs === 'app' && m.limit === 5, JSON.stringify(m))
  }],
  ['settings held against their files have a filter and a reading', () => {
    const rows = [{ name: 'max_connections', cells: ['100', '200'], odd: [0, 1], differs: true, reading: 'Refused after a failover.', notes: { 1: 'changed and not restarted: the file has 100' } }, { name: 'port', cells: ['1', '1'] }]
    const h = html(<MemberGrid members={members} rows={rows} noted="Not as in the file" />)
    ok(h.includes('Not as in the file 1') && h.includes('changed and not restarted') && h.includes('Refused after a failover.'), h)
  }],
  ['a table on every member says what is the same', () => {
    const cluster = { members }
    const p = { members, onRun() {}, onData() {} }
    ok(html(<TableMembersView {...p} out={{}} />).includes('Not read yet.'), 'empty')
    const h = html(<TableMembersView {...p} out={{ schema: { d: { cluster: { members: members.map(({ id, label }) => ({ id, label })) }, rows: [], same: 1, note: 'Not compared: the next AUTO_INCREMENT value.' } }, counts: { d: { cluster, note: 'Counted.', rows: [{ name: 't', cells: ['5', '6'], differs: true, odd: [0, 1] }] } }, data: { d: { cluster, differ: 0, ranges: 1, read: 5, rows: [], note: 'One position.', ms: 1 } } }} />)
    ok(h.includes('Not compared: the next') && h.includes('differs') && h.includes('One position.'), h)
    ok(html(<TableMembersView {...p} out={{ schema: { d: { cluster: { members: [members[0], { ...members[1], error: { message: 'refused' } }] }, rows: [], same: 0 } } }} />).includes('Fewer than two members'), 'one member read is not the same')
    ok(html(<TableMembersView {...p} out={{ schema: { d: { cluster: { members: members.map(({ id, label }) => ({ id, label })) }, rows: [], note: 'b: the definition could not be read.' } } }} />).includes('not fully read'), 'a definition that was refused is not the same')
    ok(html(<TableMembersView {...p} sharded out={{ schema: { error: 'refused' } }} />).includes('Each shard holds its own rows'), 'sharded')
    ok(html(<TableMembersView {...p} kv out={{ key: { busy: true } }} />).includes('Reading every member'), 'key')
  }],
  ['every member in one activity list, and why a check has no answer', () => {
    const d = { cluster: { name: 'pxc', members: [members[0], { ...members[1], error: { message: 'refused' } }] }, sessions: [{ id: 'pxc-1:7', member: 'pxc-1', memberSession: '7', user: 'u', command: 'Query', timeSec: 2, statement: 'x', killable: true }, { id: 'pxc-2:9', member: 'pxc-2', memberSession: '9', user: 'u', command: 'Query', timeSec: 2, state: 'wsrep', killable: true }], waits: [{ waiter: 'pxc-2:9', blocker: 'pxc-1:7', kind: 'cluster', object: 'flow control: pxc-1 has 12 write sets waiting' }], ddl: [], held: [], canEnd: true }
    const a = { kill() {}, explain() {}, killable: true, member: true, highlight: '', busy: '' }
    const h = html(<ActivityView d={d} conn={{ engine: 'mysql', label: 'x' }} view="blocking" setView={() => {}} a={a} setFrozen={() => {}} all choose={{ every: true, n: 2 }} />)
    ok(h.includes('all 2 members') && h.includes('for flow control: pxc-1') && !h.includes('cluster lock') && h.includes('pxc-2 could not be read'), h)
    ok(html(<ActivityView d={d} conn={{ engine: 'mysql' }} view="sessions" setView={() => {}} a={a} setFrozen={() => {}} all />).includes('MEMBER'), 'column')
    ok(html(<MemberChecks list={[{ id: '1', label: 'a', reason: 'Off.' }, { id: '2', label: 'b', rows: 1, notes: 1, verified: false, server: 'MySQL 9.9' }]} />).includes('Not verified on MySQL 9.9'), 'checks')
  }],
  ['the list of who answered, and what a config server and a Sentinel group are', () => {
    ok(html(<WhoList steps={[{ id: '1', at: 1, sql: 'SELECT 1', who: { label: 'ps-2', role: 'replica', hostgroup: '20', rule: '200' } }, { id: '2', at: 2, sql: 'x' }]} />).includes('hostgroup 20'), 'list')
    ok(html(<WhoList steps={[]} />) === '', 'none')
    ok(['proxysql', 'k8s-proxysql', 'k8s-pgbouncer-app', 'k8s-haproxy', 'haproxy-read', 'router-rw', 'k8s-router', 'k8s-primary', 'k8s-pod', 'psmdb'].map((kind) => proxyOf({ kind })).join() === 'proxysql,proxysql,pgbouncer,haproxy,haproxy,router,router,,,', 'proxies')
    ok(connKind({ kind: 'k8s-haproxy', id: '1~k8s~f~c-haproxy' }) === 'proxy' && roleText({ kind: 'k8s-haproxy', role: 'replica' }).text === 'reads' && roleText({ kind: 'k8s-proxysql', role: 'proxy' }).text === 'reads and writes', 'an operator’s proxies')
    ok(connKind({ kind: 'valkeysentinel', id: '1~vkc~f' }) === 'cluster' && roleText({ role: 'config', kind: 'psmdb', id: '1~n~x' }).text === 'config server', 'kinds')
  }],
]
