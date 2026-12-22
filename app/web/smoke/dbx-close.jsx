// Checks for what closed the last gaps of the Explorer: parameters outside SQL, a comparison's
// script in the editor, and the rest of the spec's small promises.
import { renderToString } from 'react-dom/server'
import { ParamsForm } from '../src/components/dbx/ParamsForm.jsx'
import { CompareResult, scriptTab, scriptText } from '../src/components/dbx/schema/Compare.jsx'
import { splitStatements } from '../src/lib/dbxSplit.js'
import { NotebookCell } from '../src/components/dbx/NotebookCell.jsx'
import { Base, cellRequest, mergeNotebook, noValue, notebook, onStack, tabCell, toConnection } from '../src/lib/dbxNotebook.js'
import { submissionFor } from '../src/components/dbx/members/across.js'
import { hasNoValue, submission } from '../src/components/dbx/measure/lib.js'
import { savedDraft, checkDraft } from '../src/components/dbx/SavedPanel.jsx'
import { DbxGrid } from '../src/components/DbxGrid.jsx'
import { ResultSet, anyColumn, shapeOf, whyNotServer } from '../src/components/dbx/ResultSet.jsx'
import { shapeSQL } from '../src/lib/dbxText.js'
import { shapeMongo } from '../src/lib/dbxMongoShape.js'
import { docsOf } from '../src/components/dbx/Staging.jsx'
import { RunningPanel, RunningStrip } from '../src/components/dbx/RunningPanel.jsx'
import { ResultBody } from '../src/pages/DatabaseExplorer.jsx'
import { KeptTabs, tabsFromKept } from '../src/lib/dbxTabs.js'
import { Queries, QueriesHere, queryTab } from '../src/components/dbx/Queries.jsx'
import { DataResult } from '../src/components/dbx/members/CompareViews.jsx'
import { ReferencesDialog } from '../src/components/dbx/ResultSet.jsx'
import { PictureView } from '../src/components/dbx/schema/Picture.jsx'
import { ConnectionTree, askedFor, whyNotRun } from '../src/pages/DatabaseExplorer.jsx'
import { readLayout } from '../src/components/dbx/schema/useLayout.js'
import { MemberGrid } from '../src/components/dbx/members/MemberGrid.jsx'
import { RunOut } from '../src/components/dbx/members/RunView.jsx'
import { CheckView } from '../src/components/dbx/ChecksPane.jsx'
import { readModes, setRowsMode } from '../src/components/dbx/rowsMode.js'
import { setZone, zoneName } from '../src/components/dbx/CellParts.jsx'

const noop = () => {}
const html = (el) => renderToString(el).replace(/<!-- -->/g, '')
const ok = (c, m) => { if (!c) throw new Error(m) }
const has = (h, ...w) => { for (const x of w) ok(h.includes(x), `missing: ${x}\n${h.slice(0, 1200)}`) }
const hasNot = (h, ...w) => { for (const x of w) ok(!h.includes(x), `should not have: ${x}`) }
const eq = (a, b, m = '') => ok(JSON.stringify(a) === JSON.stringify(b), `${m} ${JSON.stringify(a)}\nwanted ${JSON.stringify(b)}`)

export const checks = [
  ['a find in another database sorts on the server, and its documents are not edited in this one', () => {
    const set = (statement) => ({ statement, documents: [{ _id: 1 }] })
    const text = 'db.getSiblingDB("lab").orders.find({})'
    const m = shapeMongo({ mongo: text, where: [], order: [{ name: 'at', dir: 'desc' }] })
    if (!String(m).startsWith('db.getSiblingDB("lab").orders.find(')) throw new Error(m)
    if (docsOf(set(text), 'mongodb') !== '' || docsOf(set('db.orders.find({})'), 'mongodb') !== 'orders') throw new Error('edited in the wrong database')
  }],
  ['close: :name in MongoDB and Valkey has the same form', () => {
    const mongo = { connectionId: 'c', command: 'db.o.find({a: :id})', params: { id: '5' } }
    has(html(<ParamsForm tab={mongo} conn={{ engine: 'mongodb' }} patch={noop} onRun={noop} />), ':id', 'Goes in as 5', 'NULL')
    const h = html(<ParamsForm tab={{ connectionId: 'c', command: 'GET :key', params: { key: 'a b' } }} conn={{ engine: 'valkey' }} patch={noop} onRun={noop} />)
    has(h, ':key', 'Goes in as &quot;a b&quot;', 'List')
    hasNot(h, '>NULL<', 'True or false')
    ok(html(<ParamsForm tab={{ command: 'GET user:1' }} conn={{ engine: 'valkey' }} patch={noop} onRun={noop} />) === '', 'user:1 is a key')
  }],
  ['close: parameters go everywhere a statement goes', () => {
    const conn = { id: 'c', engine: 'mongodb', stackName: 's', label: 'm' }
    const tab = { connectionId: 'c', command: 'db.o.find({a: :id})', params: { id: 'x' }, title: 't', ran: { text: 'db.o.find({a: :id})' } }
    eq(submission(tab, conn).command, 'db.o.find({a: "x"})', 'measure')
    eq(submissionFor(conn, tab, tab.command).command, 'db.o.find({a: "x"})', 'members')
    eq(hasNoValue({ ...tab, params: {} }, conn), ['id'])
    const c = tabCell(tab, conn, null)
    eq([c.text, c.params], [tab.command, { id: 'x' }], 'notebook')
    eq(cellRequest(c, 'c').command, 'db.o.find({a: "x"})')
    eq(cellRequest({ engine: 'mongodb', text: '{"collection": "o", "filter": {"a": :id}}', params: { id: 1 } }, 'c').mongo, { collection: 'o', filter: { a: 1 } })
    eq(noValue({ engine: 'valkey', text: 'GET :k' }), ['k'])
    const d = savedDraft({ command: 'GET :k', params: { k: 'v' } }, { engine: 'valkey' })
    eq([d.params, checkDraft(d).statement], [{ k: 'v' }, 'GET "v"'], 'saved')
  }],
  ['close: a comparison opens its script in the editor, DELIMITER and all', () => {
    const side = (connection) => ({ connection, database: 'd', schema: '', version: '8.0', engine: 'mysql' })
    const res = {
      left: side('a'), right: side('b'), same: {}, notes: [], diffs: [{ kind: 'procedure', name: 'p', state: 'left', left: 'x' }], toLeft: [],
      toRight: [{ object: 'p', sql: 'DROP PROCEDURE IF EXISTS `p`;\nDELIMITER ;;\nCREATE PROCEDURE `p`() BEGIN SELECT 1; SELECT 2; END ;;\nDELIMITER ;' }, { object: 't', sql: 'ALTER TABLE `t` ADD `c` int;' }],
    }
    const text = scriptText(res, 'toRight', 'mysql')
    const got = splitStatements(text, 'mysql').map((b) => text.slice(b.code, b.stop).trim())
    eq(got, ['DROP PROCEDURE IF EXISTS `p`', 'CREATE PROCEDURE `p`() BEGIN SELECT 1; SELECT 2; END', 'ALTER TABLE `t` ADD `c` int'])
    eq(scriptTab({ connectionId: 'b', database: 'd' }, text, 'mysql').sql, text)
    ok(scriptTab({ connectionId: 'b', database: 'd' }, text, 'mongodb').command === text, 'MongoDB')
    has(html(<CompareResult res={res} onOpen={noop} view="toRight" />), 'Open in the editor')
    hasNot(html(<CompareResult res={res} onOpen={noop} view="toRight" />), 'does not know')
  }],
  ['close: a run with no session says that it runs, and shows no old result', () => {
    const conn = { id: 'c', engine: 'clickhouse', capabilities: { queryCancel: true } }
    const old = { sets: [{ statement: 'x', columns: [{ name: 'old_column' }], rows: [[1]] }] }
    const tab = { connectionId: 'c', running: true, queryId: 'q', runningSince: Date.now() - 61000, runningSql: 'SELECT sleep(3)', result: old, view: 'results' }
    const h = html(<ResultBody tab={tab} conn={conn} res={old} sets={old.sets} primary={old.sets[0]} onCancel={noop} />)
    has(h, 'Running.', '61 s', 'SELECT sleep(3)', 'cannot be shown here', 'over HTTP', '>Cancel<')
    hasNot(h, 'old_column')
    has(html(<ResultBody tab={{ ...tab, view: 'cost' }} conn={conn} res={old} sets={old.sets} onCancel={noop} />), 'Running.')
    const k8s = { id: 'k', engine: 'postgres', transport: 'exec', capabilities: { queryCancel: false } }
    has(html(<RunningPanel tab={tab} conn={k8s} onCancel={noop} />), 'inside the container', 'Stop waiting for it', 'no way to cancel')
    has(html(<RunningPanel tab={tab} conn={{ engine: 'mysql' }} onCancel={noop} />), 'Opening the connection')
    has(html(<ResultBody tab={{ ...tab, view: 'explain', explain: { sets: [{ statement: 'EXPLAIN SELECT 1', columns: [{ name: 'QUERY PLAN' }], rows: [['Result (cost=0..1 rows=1 width=4)']] }] } }} conn={k8s} onCancel={noop} />), 'the last one asked for')
    has(html(<RunningStrip since={Date.now()} />), 'last run')
  }],
  ['close: one choice for the sort and the filter, here or on the server', () => {
    const columns = [{ name: 'id', databaseType: 'INT', semanticType: 'integer' }, { name: 'note', databaseType: 'TEXT', semanticType: 'string' }]
    const conn = { id: 'c', engine: 'mysql', capabilities: {} }
    const result = (statement, cols = columns) => ({ sets: [{ statement, columns: cols, rows: [[1, 'a']] }] })
    const draw = (tab, res, only = true) => html(<ResultSet tab={{ connectionId: 'c', rowsView: 'grid', ...tab }} conn={conn} set={res.sets[0]} index={0} only={only} res={res} patch={noop} onRun={noop} say={noop} />)
    const sel = result('SELECT id, note FROM t')
    has(draw({}, sel), 'The rows here', 'On the server', 'Click to sort the rows here.', 'Filter the rows here')
    const on = draw({ rowsOn: 'server' }, sel)
    has(on, 'Click to sort on the server', 'Filter on the server')
    hasNot(on, 'placeholder="Filter the rows here"')
    has(draw({ rowsOn: 'server' }, result('SHOW TABLES')), 'only a SELECT can be', 'placeholder="Filter the rows here"')
    has(draw({ rowsOn: 'server' }, sel, false), 'several statements')
    const why = (stmt, engine = 'mysql', cols = columns) => { const set = { statement: stmt, columns: cols }; return whyNotServer(set, engine, shapeOf({}, set, engine, null), true) }
    has(why('select a.id, b.ID', 'mysql', [{ name: 'id' }, { name: 'ID' }]), 'Two columns are called id')
    has(why('WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x', 'postgres'), 'changes data')
    eq([why('select 1'), why('db.o.find({})', 'mongodb')], ['', ''])
    has(why('GET a', 'valkey'), 'Valkey'); has(why('SELECT 1', 'clickhouse'), 'ClickHouse'); has(why('db.o.countDocuments({})', 'mongodb'), 'find')
    // The filter is one condition over the columns that read as text, and the server's order is marked.
    const w = anyColumn({ columns: [...columns, { name: 'b', databaseType: 'BLOB', semanticType: 'binary' }] }, 'mysql', "5%'")
    eq(shapeSQL('mysql', { sql: 'SELECT 1', where: [w], order: [] }).split('WHERE ')[1], "(`id` LIKE '%5\\\\%''%' OR `note` LIKE '%5\\\\%''%')")
    const shape = { sql: 'SELECT id, note FROM t', where: [w], order: [{ name: 'note', dir: 'desc' }] }
    const shaped = draw({ rowsOn: 'server', shape: { sql: 'Q', shape } }, result('Q'))
    has(shaped, 'any column contains 5%', 'Sorted descending by the server', 'value="5%&#x27;"')
    // An ObjectId is a json column, and $regex never matches one: it is made text like a number.
    eq(anyColumn({ columns: [{ name: '_id', semanticType: 'json' }, { name: 's', semanticType: 'string' }, { name: 'tags', semanticType: 'array' }] }, 'mongodb', '1').plain, ['_id'])
    const m = shapeMongo({ mongo: 'db.o.find({a: 1})', where: [{ op: 'any', text: 'x.', names: ['n', 's'], plain: ['n'] }], order: [] })
    eq(m, 'db.o.find({ $and: [{a: 1}, { $or: [{ $expr: { $regexMatch: { input: { $convert: { input: "$n", to: "string", onError: "", onNull: "" } }, regex: "x\\\\.", options: "i" } } }, { s: { $regex: "x\\\\.", $options: "i" } }] }] })')
  }],
  ['close: Grid, Records and Transposed on every result, and the choice is kept', () => {
    eq(readModes('{"members":"records","x":"nonsense"}'), { members: 'records' }); eq(readModes('nope'), {})
    const members = [{ id: 'a', label: 'pxc-1' }, { id: 'b', label: 'pxc-2' }]
    const rows = [{ name: 'TTL', cells: ['5', '6'], differs: true, odd: [1] }]
    const run = (label) => ({ id: label, label, atMs: 0, result: { durationMs: 1, sets: [{ kind: 'rows', columns: [{ name: 'id' }, { name: 'v' }], rows: [[1, label]] }] } })
    const check = { id: 'x', title: 't', engine: 'mysql', statement: 'SELECT 1', columns: [], look: [], verified: [] }
    const grid = () => html(<MemberGrid members={members} rows={rows} all />)
    has(grid(), 'Transposed', '<th class="border-b border-l')
    has(html(<RunOut runs={[run('m1'), run('m2')]} sharded engine="mysql" />), 'Transposed')
    has(html(<CheckView check={check} conn={{ id: 'c', engine: 'mysql' }} out={{ notes: [], result: { sets: [{ columns: [{ name: 'a' }], rows: [[1]], rowCount: 1 }] } }} onRun={noop} />), 'Transposed')
    try {
      setRowsMode('members', 'records')
      has(grid(), '<dt', 'pxc-2', 'differs: ')
      has(html(<RunOut runs={[run('m1'), run('m2')]} sharded engine="mysql" />), 'Row 1')
      setRowsMode('members', 'transposed')
      has(grid(), 'Member</th>', 'TTL')
    } finally { setRowsMode('members', 'grid') }
  }],
  ['close: the zone of times is one setting, said beside the column', () => {
    const g = () => html(<DbxGrid engine="postgres" columns={[{ name: 'placed_at', databaseType: 'TIMESTAMPTZ', semanticType: 'datetime' }, { name: 'plain', databaseType: 'TIMESTAMP', semanticType: 'datetime' }]} rows={[['2026-01-02T01:04:05Z', '2026-01-02T01:04:05Z']]} />)
    try {
      setZone('utc')
      has(g(), 'placed_at<span class="font-normal text-muted">, UTC</span>', 'Times: UTC')
      hasNot(g(), 'plain<span')
      setZone('local')
      has(g(), `placed_at<span class="font-normal text-muted">, ${zoneName('local')}</span>`)
    } finally { setZone('') }
  }],
  ['close: Measure and a split come back after a reload', () => {
    let n = 0
    const newTab = (p) => { n += 1; return { key: `n${n}`, armed: false, session: null, split: '', splitOf: '', options: {}, ...p } }
    const a = newTab({ connectionId: 'c', sql: 'a', measure: true, rowsOn: 'server', armed: true, session: { id: 's' } })
    const b = newTab({ connectionId: 'c', sql: 'b', splitOf: a.key }); a.split = b.key
    const k = new KeptTabs()
    const sent = k.changes([a, b], b.key)
    eq([sent.tabs[0].measure, sent.tabs[1].splitOf], [true, sent.tabs[0].id])
    k.saved(sent, { revs: {}, copies: {} })
    ok(k.changes([a, b], b.key) === null, 'nothing changed')
    const back = tabsFromKept({ tabs: sent.tabs }, newTab)
    eq([back[0].measure, back[0].options, back[0].rowsOn, back[0].armed, back[0].session], [true, { measure: true }, 'server', false, null])
    eq([back[0].split, back[1].splitOf], [back[1].key, back[0].key], 'side by side')
    const k2 = new KeptTabs(); k2.read({ tabs: sent.tabs }, back); k2.active = sent.active
    ok(k2.changes(back, back[1].key) === null, 'read back is not a change')
    back[0].split = ''; back[1].splitOf = ''
    eq(k2.changes(back, back[1].key).tabs.map((t) => t.sql), ['b'], 'the split was closed')
    ok(!tabsFromKept({ tabs: [sent.tabs[1]] }, newTab)[0].splitOf, 'its other half is gone')
  }],
  ['close: two people on one notebook, cell by cell', () => {
    const c = (id, text) => ({ id, kind: 'note', text })
    const nb = (rev, title, ...cells) => ({ id: 'n', rev, title, cells })
    const was = nb(1, 't', c('a', '1'), c('b', '1'), c('d', '1'))
    const base = new Base(was)
    const go = (mine, theirs) => { const r = mergeNotebook(base, mine, theirs); return [r.nb.cells.map((x) => x.id + x.text).join(' '), r.nb.title, r.nb.rev, r.both.map((x) => x.id).join()] }
    eq(go(was, nb(2, 'T', c('a', '2'), c('b', '1'), c('d', '1'))), ['a2 b1 d1', 'T', 2, ''], 'theirs is taken')
    eq(go(nb(1, 'mine', c('a', '1'), c('b', '9'), c('d', '1')), nb(2, 'T', c('a', '2'), c('b', '1'), c('d', '1'))), ['a2 b9 d1', 'mine', 2, ''], 'other cells')
    eq(go(nb(1, 't', c('a', '9'), c('b', '1'), c('d', '1')), nb(2, 't', c('a', '2'), c('b', '1'), c('d', '1'))), ['a9 b1 d1', 't', 2, 'a'], 'the same cell')
    eq(go(nb(1, 't', c('a', '2'), c('b', '1'), c('d', '1')), nb(2, 't', c('a', '2'), c('b', '1'), c('d', '1')))[3], '', 'the same change')
    eq(go(nb(1, 't', c('a', '1'), c('x', 'n'), c('b', '1'), c('d', '1')), nb(2, 't', c('b', '1'), c('a', '1'), c('d', '1'), c('y', 'n')))[0], 'b1 a1 xn d1 yn', 'moved there, added on both')
    eq(go(nb(1, 't', c('b', '1'), c('a', '1'), c('d', '1')), nb(2, 't', c('a', '1'), c('b', '5'), c('d', '1')))[0], 'b5 a1 d1', 'moved here')
    eq(go(nb(1, 't', c('a', '1'), c('b', '1')), nb(2, 't', c('a', '1'), c('d', '1'))), ['a1', 't', 2, ''], 'deleted on both')
    eq(go(nb(1, 't', c('a', '9'), c('b', '1')), nb(2, 't', c('b', '1'), c('d', '7'))), ['a9 b1 d7', 't', 2, 'a'], 'a deletion never takes a change with it')
    // The server writes a cell its own way: that is no change of anybody's.
    const sent = new Base(nb(2, 't', { kind: 'note', id: 'a', text: '1' }), nb(2, 't', c('a', '1')))
    ok(!sent.mine(c('a', '1')) && !sent.mine({ kind: 'note', id: 'a', text: '1' }) && sent.mine(c('a', '2')), 'as sent, or as kept')
  }],
  ['close: a guest who watches cannot change or run a cell', () => {
    const cell = { id: 'a', kind: 'query', engine: 'mysql', text: 'SELECT 1' }
    const draw = (readOnly) => html(<NotebookCell cell={cell} index={0} cells={[cell]} conns={[]} readOnly={readOnly} patch={noop} />)
    has(draw(true), '<fieldset disabled'); hasNot(draw(true), 'Delete the cell', '>Run<')
    has(draw(false), 'Delete the cell', '>Run<')
  }],
  ['close: a notebook runs on one other connection', () => {
    const to = { id: 'x', engine: 'mysql', stackName: 's', label: 'other' }
    const cells = [{ id: '1', kind: 'query', engine: 'mysql', connectionId: 'a' }, { id: '2', kind: 'check', engine: 'mysql' }, { id: '3', kind: 'query', engine: 'postgres', connectionId: 'p' }, { id: '4', kind: 'note' },
      { id: '5', kind: 'run', servers: { A: { connectionId: 'a', engine: 'mysql' }, B: { connectionId: 'b', engine: 'mysql' } } }]
    const r = toConnection(cells, to)
    eq([r.ids, r.skipped], [['1', '2', '5'], 1])
    eq(cells.filter((c) => r.ids.includes(c.id)).map((c) => onStack(c, r.map)).map((c) => c.connectionId || Object.values(c.servers || {}).map((s) => s.connectionId)), ['x', 'x', ['x', 'x']])
  }],
  ['close: every answer shows the queries behind it, to open in a tab', () => {
    const conns = [{ id: 'a', engine: 'mysql' }, { id: 'b', engine: 'mysql' }]
    const queries = [{ text: 'SELECT 1', database: 'shop', connectionId: 'b' }, { text: 'SHOW TABLES;' }, { text: 'SELECT 1', database: 'shop' }]
    const draw = (el) => html(<QueriesHere.Provider value={{ openTab: noop, conns, conn: conns[0], database: 'd' }}>{el}</QueriesHere.Provider>)
    const h = draw(<Queries list={queries} more={3} />)
    has(h, 'Show the queries', 'SELECT 1;', 'SHOW TABLES;', '3 more like these')
    eq(h.split('Open in a tab').length, 3, 'each one once')
    eq(queryTab(queries[0], { conns, conn: conns[0], database: 'd' }), { connectionId: 'b', database: 'shop', title: 'By hand', sql: 'SELECT 1' })
    eq(queryTab({ text: 'INFO' }, { conn: { id: 'v', engine: 'valkey' } }).command, 'INFO')
    ok(draw(<Queries list={[]} />) === '', 'nothing asked, nothing shown')
    const cluster = { members: [{ id: 'a', label: 'a' }, { id: 'b', label: 'b' }] }
    has(draw(<DataResult d={{ cluster, key: ['id'], ranges: 1, read: 5, differ: 0, rows: [], note: '', ms: 1, queries }} />), 'Show the queries')
    has(draw(<ReferencesDialog tab={{}} engine="mysql" refTo={{ name: 't' }} set={{ columns: [] }} row={[]} onClose={noop} onOpen={noop} initial={{ references: [], queries }} />), 'Show the queries')
    has(draw(<PictureView cat={{ engine: 'mysql', database: 'd', tables: [{ id: 't', name: 't', kind: 'table', columns: [] }], refs: [], total: 1, queries }} conn={conns[0]} onOpen={noop} />), 'Show the queries')
    eq([askedFor('SELECT 1;', 'mysql'), askedFor('EXPLAIN SELECT 1', 'mysql'), askedFor('db.o.find({})', 'mongodb')], ['EXPLAIN FORMAT=JSON SELECT 1', 'EXPLAIN SELECT 1', 'db.o.find({}).explain("queryPlanner")'])
  }],
  ['close: headings are headings, the star says what it is, and Run says why not', () => {
    const c = { id: '1~x~p', kind: 'proxysql', stackId: 1, engine: 'mysql', label: 'proxy', preferred: true, host: 'h', port: 1, capabilities: {} }
    const h = html(<ConnectionTree gen={0} stacks={[{ stackId: 1, stackName: 's', connections: 1, groups: [{ name: 'MySQL', engine: 'mysql', connections: [c] }] }]} roles={{}} onPickConnection={noop} />)
    has(h, 'role="heading" aria-level="3"', 'MySQL', 'what an application would connect to')
    has(whyNotRun({}, null), 'Pick a connection'); has(whyNotRun({ connectionId: 'x', sql: 'a' }, null), 'not running'); has(whyNotRun({ connectionId: 'x', sql: ' ' }, c), 'Write a statement')
    eq([whyNotRun({ connectionId: 'x', sql: 'a' }, c), whyNotRun({ connectionId: 'x', mongo: { collection: 'o' } }, { engine: 'mongodb' }), whyNotRun({ connectionId: 'x', command: 'PING' }, { engine: 'valkey' })], ['', '', ''])
    eq([readLayout('{"builder":false}').builder, readLayout('').builder], [false, true])
  }],
  ['close: the open notebook takes in what somebody else saved', async () => {
    const was = globalThis.fetch
    let kept = { id: 'n1', title: 't', rev: 1, cells: [{ id: 'a', kind: 'note', text: '1' }, { id: 'b', kind: 'note', text: '1' }] }
    const puts = []
    globalThis.fetch = async (url, o = {}) => {
      const body = o.body && JSON.parse(o.body)
      const reply = (v, status = 200) => ({ ok: status < 300, status, headers: new Map([['content-type', 'application/json']]), json: async () => JSON.parse(JSON.stringify(v)), text: async () => JSON.stringify(v) })
      if (o.method === 'PUT') {
        puts.push(body)
        if (body.rev !== kept.rev) return reply({ error: 'changed' }, 409)
        kept = { ...body, rev: kept.rev + 1 }
        return reply(kept)
      }
      const since = /since=(\d+)/.exec(url)
      if (since && Number(since[1]) === kept.rev) return reply({ id: 'n1', rev: kept.rev, same: true })
      return reply(/builtin$|notebooks$/.test(url) ? [] : kept)
    }
    const other = (id, t) => { kept = { ...kept, rev: kept.rev + 1, cells: kept.cells.map((c) => (c.id === id ? { ...c, text: t } : c)) } }
    const mine = (id, t) => notebook.change((nb) => ({ cells: nb.cells.map((c) => (c.id === id ? { ...c, text: t } : c)) }))
    const texts = (nb) => nb.cells.map((c) => c.text).join()
    try {
      await notebook.open('n1')
      other('b', 'theirs'); await notebook.look(); await notebook.flush()
      eq([texts(notebook.now().nb), puts.length], ['1,theirs', 0], 'taken in, and nothing to save')
      mine('a', 'mine'); other('b', 'again'); await notebook.look(); await notebook.flush()
      eq([texts(kept), notebook.now().save], ['mine,again', 'saved'], 'another cell')
      // Not seen by a poll: the save itself is refused, and then goes through merged.
      mine('a', 'mine 2'); other('a', 'theirs 2'); await notebook.flush(); await notebook.flush()
      eq([texts(kept), notebook.now().both.map((b) => b.theirs.text)], ['mine 2,again', ['theirs 2']], 'the same cell')
      notebook.settle('a', true); await notebook.flush()
      eq([texts(kept), notebook.now().both.length], ['theirs 2,again', 0], 'theirs is taken when asked')
      const n = puts.length
      notebook.watch(true); mine('a', 'a guest'); await notebook.flush()
      eq([texts(notebook.now().nb), puts.length], ['theirs 2,again', n], 'a guest who watches')
    } finally { notebook.watch(false); globalThis.fetch = was }
  }],
]
