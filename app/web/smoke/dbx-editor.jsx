// Render and logic checks of the Explorer's editor: tokens, completion, parameters, the formatter,
// the line edits, and the components that show them.
import { renderToString } from 'react-dom/server'
import { CodeEditor, statementsOf } from '../src/components/dbx/CodeEditor.jsx'
import { MongoEditor, PipelineView, Stages } from '../src/components/dbx/MongoEditor.jsx'
import { CommandHelp, ValkeyEditor } from '../src/components/dbx/ValkeyEditor.jsx'
import { ParamsForm } from '../src/components/dbx/ParamsForm.jsx'
import { NameCardBody } from '../src/components/dbx/editor/Popups.jsx'
import { FindBar } from '../src/components/dbx/editor/FindBar.jsx'
import { errorSpot } from '../src/components/dbx/editor/mark.js'
import { nameSource, forgetNames } from '../src/components/dbx/editor/source.js'
import { columnOf, findAll, indent, indexAt, newline, outdent, replaceAll, toggleComment } from '../src/components/dbx/editor/edits.js'
import { complete, describeAt, destructiveText, tablesIn } from '../src/lib/dbxComplete.js'
import { applyParams, missingParams, paramOffset, paramsIn } from '../src/lib/dbxParams.js'
import { formatSQL } from '../src/lib/dbxFormat.js'
import { mongoText } from '../src/lib/dbxMongo.js'
import { isDestructiveSQL } from '../src/lib/dbxApi.js'
import { matchBracket, mongoStatements, tokenize, valkeyStatements } from '../src/lib/dbxTokens.js'

const noop = () => {}
const eq = (got, want, what) => {
  const [a, b] = [JSON.stringify(got), JSON.stringify(want)]
  if (a !== b) throw new Error(`${what || ''}\n   got ${a}\n  want ${b}`)
}
const has = (html, ...want) => { const h = html.replace(/<!--.*?-->/g, ''); for (const w of want) if (!h.includes(w)) throw new Error(`missing ${w} in ${h.slice(0, 1500)}`) }
const mongoTab = (p) => ({ key: 'q', sql: '', command: '', database: 'shop', mongo: { collection: 'orders', operation: 'find', filter: '{}', projection: '', sort: '', pipeline: '[]', skip: 0 }, ...p })

const COLS = { orders: ['id', 'status', 'total'], customers: ['id', 'name', 'Odd Name'] }
const source = {
  databases: async () => ['shop', 'other'], schemas: async () => ['public', 'audit'],
  tables: async () => [{ name: 'orders', kind: 'table', schema: 'public', rows: 5 }, { name: 'customers', kind: 'table', schema: 'public' }, { name: 'order', kind: 'view', schema: 'audit' }],
  columns: async (d, s, t) => (COLS[t] || []).map((name) => ({ name, kind: 'column', detail: 'int' })),
  words: async () => ({ keywords: ['SELECT', 'FROM', 'ORDER', 'WHERE', 'STATUS'], functions: [{ name: 'SUBSTR' }, { name: 'COUNT' }], reserved: null }),
  func: async (d, n) => [{ name: n, detail: `${n}(x)`, info: 'does' }],
  variables: async () => [{ name: 'sort_buffer_size', value: '262144', scope: 'global and session', dynamic: 'yes' }, { name: 'work_mem', value: '4 MB' }],
  status: async () => [{ name: 'Threads_running', value: '1' }],
  fields: async () => [{ name: 'status' }, { name: 'address.city' }],
  keys: async (d, q) => [{ name: `${q}1` }, { name: `${q} x` }],
  commands: async () => [{ name: 'GET', detail: 'GET key' }, { name: 'MGET', detail: 'MGET key [key …]' }, { name: 'CONFIG', subs: ['GET', 'SET'], detail: 'CONFIG' }, { name: 'CONFIG GET', detail: 'CONFIG GET parameter' }],
}
const offered = async (engine, marked) => {
  const at = marked.indexOf('|')
  const text = marked.replace('|', '')
  const list = await complete(text, at, { engine, database: 'shop', schema: '', source })
  return list.map((o) => o.insert)
}

export const checks = [
  ['editor: completion knows where the caret is', async () => {
    for (const [engine, text, want] of [
      ['mysql', 'SELECT o.| FROM orders o', ['id', 'status', 'total']],
      ['mysql', 'SELECT o.st| FROM shop.orders AS o JOIN customers c ON 1', ['status']],
      ['mysql', 'select * from ord|', ['orders', '`order`']],
      ['postgres', 'select * from ord|', ['orders', 'audit."order"']],
      ['mysql', 'select * from orders, c|', ['customers']],
      ['mysql', 'select `Odd| from customers', ['`Odd Name`']],
      ['mysql', 'select "Odd| from customers', []],
      ['mysql', 'SELECT @@global.so|', ['sort_buffer_size']],
      ['mysql', "SHOW GLOBAL STATUS LIKE 'Thr|", ['Threads_running']],
      ['postgres', 'SHOW wo|', ['work_mem']],
      ['mysql', 'USE sh|', ['shop']],
      ['mysql', "select 'fro|m'", []],
      ['mysql', '-- fro|', []],
      ['mysql', 'sel|', ['select']],
      ['mongodb', 'db.ord|', ['orders', 'order']],
      ['mongodb', 'db.orders.findO|', ['findOne()', 'findOneAndUpdate()', 'findOneAndReplace()', 'findOneAndDelete()']],
      ['mongodb', 'db.orders.find({st|', ['status: ']],
      ['mongodb', 'db.orders.find({addr|', ['"address.city": ']],
      ['mongodb', 'db.orders.find({}).so|', ['sort()']],
      ['mongodb', 'db.orders.aggregate([{$gro|', ['$group: ']],
      ['mongodb', 'db.orders.aggregate([{$group: {_id: "$st|"}}])', ['status']],
      ['valkey', 'PING\nCONFIG g|', ['get ']],
      ['valkey', 'GET us|', ['us1', '"us x"']],
      ['valkey', 'GET a us|', []],
    ]) eq(await offered(engine, text), want, `${engine} ${text}`)
    if (!(await offered('mysql', 'with r as (select 1) select * from |')).includes('r')) throw new Error('what WITH names is a table')
  }],
  ['editor: the tables of a statement', () => {
    const t = (s) => tablesIn(s, tokenize(s, 'mysql')).map((x) => [x.schema, x.name, x.alias, !!x.derived])
    eq(t('select * from (select 1 from x) d join a.b c on 1, z where y in (select 1 from w)'),
      [['', 'd', 'd', true], ['', 'x', '', false], ['a', 'b', 'c', false], ['', 'w', '', false]].concat([]), 'nested')
    eq(t('insert into t (a) select b from u for update'), [['', 't', '', false], ['', 'u', '', false]])
  }],
  ['editor: hovering a name', async () => {
    const at = async (engine, m) => describeAt(m.replace('|', ''), m.indexOf('|'), { engine, database: 'shop', source })
    eq((await at('mysql', 'select o.sta|tus from orders o')).title, 'orders.status')
    eq((await at('mysql', 'select * from ord|ers')).open, { name: 'orders', database: 'shop', schema: '', kind: 'table' })
    eq((await at('mysql', 'select @@sort_b|uffer_size')).lines.length, 3)
    eq((await at('mysql', 'select coun|t(1)')).code, 'count(x)')
    eq(await at('mysql', "select 'ord|ers' from orders"), null)
    const html = renderToString(<NameCardBody card={await at('mysql', 'select * from ord|ers')} onOpen={noop} />)
    has(html, 'orders', 'about 5 rows', 'status', 'Open')
  }],
  ['editor: names are kept per connection, and a large list is asked for by what is typed', async () => {
    let n = 0
    const api = { suggest: async (id, p) => { n += 1; return p.q ? { items: [{ name: `${p.q}!` }] } : { items: [{ name: 'a' }], truncated: true } } }
    const s = nameSource('c1', api)
    await s.tables('d', '', ''); await s.tables('d', '', '')
    if (n !== 1) throw new Error(`asked ${n} times`)
    eq((await s.tables('d', '', 'ord'))[0].name, 'ord!')
    forgetNames('c1'); await s.tables('d', '', '')
    if (n !== 3) throw new Error(`forgetting asks again: ${n}`)
    eq(await nameSource('c2', { suggest: async () => { throw new Error('down') } }).columns('d', '', 't'), [], 'a list that cannot be read is empty')
  }],
  ['editor: parameters are found where they are', () => {
    eq(paramsIn("select :a, ':b', x::int, :c /* :d */, :a -- :e\n , a[1:n], x := 1, \"x:y\", '12:30'"), ['a', 'c'])
    eq(paramsIn('select $$ :a $$, :b::int, $x$ :c $x$', 'postgres'), ['b'])
    eq(missingParams('select :a, :b', { a: '' }, {}), ['b'])
  }],
  ['editor: parameters are quoted by type', () => {
    const one = (v, t, engine) => applyParams(':x', { x: v }, { types: { x: t }, engine })
    eq([one('5'), one('-1.5'), one('007'), one("it's"), one(null), one(true), one(3)], ['5', '-1.5', "'007'", "'it''s'", 'NULL', 'TRUE', '3'])
    eq(one('5', 'text'), "'5'")
    eq(one('5 or 1=1', 'number'), "'5 or 1=1'")
    eq(one("1, x, '2'", 'list'), "1, 'x', '2'")
    // A backslash must not escape the closing quote where it can, and is itself where it cannot.
    eq([one("\\' or 1=1 -- ", 'text', 'mysql'), one("\\' or 1=1 -- ", 'text', 'postgres')], ["'\\\\'' or 1=1 -- '", "'\\'' or 1=1 -- '"])
    eq(applyParams('a-:n', { n: '-3' }), 'a- -3')
    eq(applyParams('select :a, :b', { a: 1 }), 'select 1, :b')
    const [q, v] = ['select :first, nope, :b', { first: 'a long value', b: 1 }]
    eq(paramOffset(q, v, {}, applyParams(q, v).indexOf('nope')), q.indexOf('nope'))
  }],
  ['editor: the formatter lays out, and changes nothing else', () => {
    const squash = (s) => s.replace(/\s+/g, '')
    for (const [engine, s] of [
      ['mysql', "select o.id,o.total, count (x), case when o.total>100 then 'big  one' when o.total > 10 then 'medium sized order' else 'small' end as size from orders o left join customers c on c.id=o.customer_id where o.status in ('paid','sent') and o.at between 1 and 2 and (o.total>10 or o.vip) group by o.id, c.name having count(*)>1 order by o.total desc limit 10; -- done\nselect 1"],
      ['mysql', 'with recent as (select * from orders where at > now() - interval 1 day), big as (select 1) select * from recent r where exists (select 1 from items i where i.order_id=r.id and i.qty>3) and r.x = 1'],
      ['mysql', "-- first\nselect a, -- the a\n b /* two */, c\n from t # end\nwhere x = 1 -- why\nand y = 2;\n\n\nupdate t set a=1, b = 2 where id=3"],
      ['mysql', "insert into t (a,b) values (1,'x;y'),(2,'z') on duplicate key update b=values(b), a = a+1"],
      ['mysql', 'create table orders (id bigint unsigned not null auto_increment primary key, customer_id bigint not null, status varchar(20) character set utf8mb4, key s (status)) engine=InnoDB'],
      ['postgres', "select a::int, b->>'x', $$ it;  $$ , arr[1:2] from t where a is distinct from b and x @> '{1}'"],
    ]) {
      const out = formatSQL(s, engine)
      eq(squash(out), squash(s), 'the text itself')
      eq(formatSQL(out, engine), out, 'formatting twice')
      if (!out.includes('\n')) throw new Error(`nothing was laid out: ${out}`)
    }
    eq(formatSQL('select a from t where x = 1 and y in (select id from u)'), 'select a\nfrom t\nwhere x = 1\n  and y in (\n    select id\n    from u\n  )')
    for (const same of ['create procedure p() begin select 1; select 2; end', 'select (1', 'show columns from t from db']) eq(formatSQL(same), same)
  }],
  ['editor: tokens per engine', () => {
    const t = (s, e) => tokenize(s, e).map((k) => `${k.t}:${s.slice(k.s, k.e)}`)
    eq(t('a "b" # c', 'mysql'), ['word:a', 'str:"b"', 'com:# c'])
    eq(t('a "b" $x$ ; $x$', 'postgres'), ['word:a', 'id:"b"', 'str:$x$ ; $x$'])
    eq(t("'a\\' b'", 'mysql').length, 1)
    eq(t("'a\\' b", 'postgres'), ["str:'a\\'", 'word:b'])
    eq(t('/a[/]b/i', 'mongodb'), ['regex:/a[/]b/i'])
    eq(t("'open", 'mysql'), ["str:'open"])
    const s = 'f(a, (b), ")")'
    eq(matchBracket(s, tokenize(s, 'mysql'), 2), [1, 13])
    eq(matchBracket('(a', tokenize('(a', 'mysql'), 0), [0, -1])
  }],
  ['editor: statements per engine', () => {
    eq(mongoStatements('db.a.find()\n  .sort({x: 1})\ndb.b.drop(); use c').length, 3)
    eq(valkeyStatements('GET a\n# note\nSET k "x\ny"\n').map((b) => [b.start, b.end]), [[0, 5], [13, 24]])
    eq(statementsOf('-- a note\nselect 1;\n\nselect 2', 'mysql').map((b) => b.start), [10, 21])
    if (!isDestructiveSQL('select 1; drop table t') || isDestructiveSQL("select '; drop table t'")) throw new Error('every statement is looked at')
    eq([destructiveText('db.a.drop()', 'mongodb'), destructiveText('// db.a.drop()\ndb.a.find()', 'mongodb'), destructiveText('GET a\nflushall', 'valkey'), destructiveText('GET del', 'valkey')], [true, false, true, false])
  }],
  ['editor: line edits', () => {
    const run = (text, x) => text.slice(0, x.from) + x.text + text.slice(x.to)
    const two = 'a\n  b\nc'
    const on = run(two, toggleComment(two, 0, 6, '--'))
    eq(on, '-- a\n--   b\nc', 'a selection that ends at a line start leaves that line')
    eq(run(on, toggleComment(on, 0, on.length - 2, '--')), two)
    eq(run('x', toggleComment('x', 1, 1, '//')), '// x')
    eq([run(two, indent(two, 0, 5)), run(two, outdent(two, 3, 3))], ['  a\n    b\nc', 'a\nb\nc'])
    eq([newline('  f(', 4, 4).text, newline('f()', 2, 2)], ['\n    ', { from: 2, to: 2, text: '\n  \n', start: 5, end: 5 }])
    eq(replaceAll('aXbx', findAll('aXbx', 'x', false), '--'), 'a--b--')
    eq([columnOf('\ta漢b', 3), indexAt('\ta漢b', 4), indexAt('abc', 9)], [5, 2, 3])
  }],
  ['editor: where an error points', () => {
    const tab = (error, ran, sets = []) => ({ result: { error, sets }, ran: { engine: 'mysql', ...ran } })
    const full = 'select 1;\nselect :a, nope'
    const text = 'select :a, nope'
    const sent = applyParams(text, { a: 'value' })
    eq(errorSpot(tab({ position: sent.indexOf('nope') + 1, message: 'm' }, { full, text, at: 10, values: { a: 'value' } }), full), { offset: full.indexOf('nope'), message: 'm' })
    eq(errorSpot(tab({ message: 'm' }, { full, text: full, at: 0 }, [{}]), full), { offset: 10, message: 'm', line: true })
    eq(errorSpot(tab({ position: 1, message: 'm' }, { full, text: full, at: 0 }), `${full} `), null, 'an edited text')
  }],
  ['editor: it renders with its colours, marks and gutter', () => {
    const html = renderToString(<CodeEditor value={"select 'a' from t;\nselect nope"} onChange={noop} ariaLabel="SQL query" language="mysql" onRunStatement={noop} mark={{ offset: 26, message: 'Unknown column' }} />)
    has(html, 'aria-label="SQL query"', 'text-success', 'decoration-wavy', 'Unknown column', 'Run the statement on line 2')
    has(renderToString(<FindBar find={{ q: 'a', by: '' }} count={3} current={0} patch={noop} />), '1 of 3', 'Replace all')
    has(renderToString(<FindBar find={{ q: 'a', by: '' }} count={0} current={0} patch={noop} />), 'No match')
  }],
  ['editor: MongoDB is typed as the shell, with a builder that writes it', () => {
    eq(mongoText({ collection: 'my-orders', operation: 'find', filter: '{ a: 1 }', projection: '{ _id: 0 }', sort: '{a: -1}', skip: 5 }), 'db.getCollection("my-orders").find({ a: 1 }, { _id: 0 }).sort({a: -1}).skip(5)')
    eq(mongoText({ collection: 'orders', operation: 'distinct', field: 'status', filter: '{}' }), 'db.orders.distinct("status")')
    has(renderToString(<MongoEditor tab={mongoTab({ command: 'db.orders.find({})' })} patch={noop} onRun={noop} />), 'MongoDB shell statements', 'Pipeline'.slice(0, 0) + 'Projection', 'Write it')
    has(renderToString(<PipelineView tab={mongoTab({ command: 'db.orders.find({})' })} conn={{ id: 'c' }} />), 'Run stage by stage', 'disabled')
    has(renderToString(<Stages stages={[{ name: '$match', text: '{}', count: 10, ms: 2, documents: [{ a: 1 }] }, { name: '$group', text: '{}', count: 0, documents: [] }, { name: '$out', text: '{}', documents: [], note: '$out writes' }]} />),
      '10 documents', 'from 10', 'Nothing is left', '$out writes')
  }],
  ['editor: Valkey takes several commands, with help', () => {
    has(renderToString(<ValkeyEditor tab={{ command: '' }} patch={noop} onRun={noop} />), 'SCAN', 'One command a line')
    has(renderToString(<CommandHelp doc={{ name: 'GET', detail: 'GET key', info: 'Returns a value.', complexity: 'O(1)', since: '1.0.0' }} />), 'GET key', 'O(1)', 'Since 1.0.0')
  }],
  ['editor: the parameter form', () => {
    const conn = { id: 'c', engine: 'mysql' }
    const tab = { key: 'q', connectionId: 'c', sql: 'select :id, :name', params: { id: '5' }, paramTypes: {} }
    has(renderToString(<ParamsForm tab={tab} conn={conn} patch={noop} onRun={noop} />), ':id', 'Goes in as 5', 'No value yet')
    has(renderToString(<ParamsForm tab={{ ...tab, askParams: { sql: tab.sql } }} conn={conn} patch={noop} onRun={noop} />), 'Give these a value', 'Run as written', 'Run with these')
    if (renderToString(<ParamsForm tab={{ ...tab, sql: 'select 1' }} conn={conn} patch={noop} onRun={noop} />)) throw new Error('nothing to ask, nothing shown')
  }],
]
