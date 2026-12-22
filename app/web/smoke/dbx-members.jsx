// Render checks for the Explorer's Across members page and the "who answered" line.
import { renderToString } from 'react-dom/server'
import { MembersPane, MemberChip } from '../src/components/dbx/MembersPane.jsx'
import { MemberGrid } from '../src/components/dbx/members/MemberGrid.jsx'
import { AskWrite, PlanOut, RunOut } from '../src/components/dbx/members/RunView.jsx'
import { DataResult, StateView } from '../src/components/dbx/members/CompareViews.jsx'
import { WhoAnswered } from '../src/components/dbx/members/WhoAnswered.jsx'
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
]
