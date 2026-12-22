// Render checks for the Explorer's Checks page, schema notes and accounts.
import { renderToString } from 'react-dom/server'
import { ChecksPane, CheckForm, CheckView, findChecks, looksFrom, tabFor, withNotes } from '../src/components/dbx/ChecksPane.jsx'
import { NoteGroups, SchemaNotes } from '../src/components/dbx/SchemaNotes.jsx'
import { AccessView, Accounts, Matrix, RunAs, canSentence } from '../src/components/dbx/AccessView.jsx'

const has = (html, ...want) => { for (const w of want) if (!html.includes(w)) throw new Error(`missing ${w} in ${html.slice(0, 900)}`) }
const not = (html, w) => { if (html.includes(w)) throw new Error(`should not have ${w}`) }
const eq = (a, b) => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${JSON.stringify(a)} is not ${JSON.stringify(b)}`) }
const noop = () => {}
const conn = { id: '1~n~x', engine: 'mysql', label: 'pxc-1' }
const tab = { connectionId: conn.id, database: 'shop', schema: '', sql: '' }
const check = {
  id: 'mysql-long', engine: 'mysql', category: 'Sessions', title: 'Long transactions', answers: 'Which are open the longest?', statement: 'SELECT 1',
  columns: [{ name: 'seconds', means: 'How long.' }], look: [{ when: 'seconds > 60', note: 'Open for {seconds} s.' }], verified: ['MySQL 8.0'], here: false, scoped: true,
}
const result = { statement: 'SELECT 1', verified: true, notes: [{ row: 1, text: 'Open for 90 s.' }], result: { durationMs: 2, limit: 500, sets: [{ rowCount: 2, columns: [{ name: 'seconds', semanticType: 'integer' }], rows: [[1], [90]] }] } }
const can = (c, why, part) => ({ can: c, why, part })
const matrix = { actions: [{ id: 'SELECT', label: 'Read rows' }], statements: ['SELECT 1'], rows: [{ account: 'app@%', login: true, can: { SELECT: can(true, 'granted', 'a') }, note: '' }, { account: 'ro', login: false, can: { SELECT: can(false, 'No grant') } }] }

export const checks = [
  ['checks: the page before its list arrives, with and without a connection', () => {
    has(renderToString(<ChecksPane conn={conn} tab={tab} openTab={noop} say={noop} />), 'Loading', 'Pick a check')
    has(renderToString(<ChecksPane conn={null} tab={tab} openTab={noop} say={noop} />), 'Pick a connection to run a check')
  }],
  ['checks: search takes every word and keeps the categories', () => {
    eq(findChecks([check, { ...check, id: 'b', category: 'B', title: 'Redo log' }], 'long sessions').map((g) => g.items.map((c) => c.id)), [['mysql-long']])
    eq(findChecks([check], 'nothing'), [])
  }],
  ['checks: a result has its notes beside the rows', () => {
    eq(withNotes(result.result.sets[0], result.notes).rows, [[null, 1], ['Open for 90 s.', 90]])
    const html = renderToString(<CheckView check={check} conn={conn} tab={tab} out={result} server={{ label: 'MySQL 8.4' }} onRun={noop} openTab={noop} />)
    has(html, 'Worth a look', 'Open for 90 s.', 'worth a look.', 'Not verified on <!-- -->MySQL 8.4', 'Only ')
  }],
  ['checks: one with no answer here says why and cannot be run', () => {
    has(renderToString(<CheckView check={{ ...check, why: 'This server is not a Galera cluster member.' }} conn={conn} tab={tab} onRun={noop} openTab={noop} />), 'title="This server is not a Galera cluster member."', 'disabled')
    has(renderToString(<CheckView check={check} conn={conn} tab={tab} out={{ notes: [], reason: 'Not verified here: …', result: { error: { display: 'ERROR 1054' } } }} onRun={noop} openTab={noop} />), 'Not verified here', 'ERROR 1054')
  }],
  ['checks: the statement goes into the field its engine reads', () => {
    eq(tabFor('valkey', 'c', '', 't', 'INFO').command, 'INFO')
    eq(tabFor('mongodb', 'c', 'admin', 't', '{}').mongo.operation, 'command')
    eq(tabFor('postgres', 'c', 'd', 't', 'SELECT 1').sql, 'SELECT 1')
  }],
  ['checks: rules as typed', () => {
    eq(looksFrom('n > 1 and s = x: {n} of them\n\nm = 2'), [{ when: 'n > 1 and s = x', note: '{n} of them' }, { when: 'm = 2', note: 'Worth a look.' }])
    has(renderToString(<CheckForm draft={{ engine: 'mongodb', title: '', statement: '' }} onCancel={noop} onSaved={noop} />), 'It needs a title and a statement', 'serverStatus')
  }],
  ['schema notes: found, not found and not looked at', () => {
    has(renderToString(<SchemaNotes conn={conn} tab={tab} openTab={noop} openObject={noop} say={noop} />), 'Look it over', 'shop')
    const g = (p) => ({ id: p.title, why: 'Because.', statement: 'SELECT 1', notes: [], count: 0, ...p })
    const html = renderToString(<NoteGroups engine="mysql" conn={conn} openTab={noop} openObject={noop} say={noop}
      groups={[g({ title: 'No primary key', count: 1, notes: [{ text: 'shop.t has none.', fix: 'ALTER TABLE t', object: { name: 't' } }] }), g({ title: 'Bloat' }), g({ title: 'Unused index', skipped: 'The performance schema is off.' })]} />)
    has(html, 'shop.t has none.', 'Open, not run', 'Looked for and not found: ', 'bloat', 'The performance schema is off.')
  }],
  ['access: accounts, run as, and who can do what', () => {
    has(renderToString(<AccessView conn={conn} tab={tab} openTab={noop} />), 'Loading')
    const data = { accounts: [{ name: 'app', host: '%', login: true, noPassword: true, roles: [] }], statements: ['SELECT 1'], held: [{ name: 'admin', what: 'administration', current: true }, { name: 'app', what: 'the application' }] }
    has(renderToString(<Accounts data={data} conn={conn} tab={tab} openTab={noop} />), 'app@%', 'no password', 'Run as another account')
    eq(renderToString(<RunAs held={[data.held[0]]} conn={conn} tab={tab} openTab={noop} />), '')
    has(renderToString(<Matrix matrix={matrix} on="shop.t" />), 'In part: app@%, read rows on shop.t', '>part<', '>no<')
    not(canSentence(matrix, 'ro', 'SELECT', 'shop.t').title, 'Yes')
  }],
]
