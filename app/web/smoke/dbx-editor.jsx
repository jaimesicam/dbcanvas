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
import { delimiterAfter, pieceOf, splitStatements, statementAt } from '../src/lib/dbxSplit.js'
import { joinSQL } from '../src/lib/dbxLoop.js'
import { KEYS, explorerKeys, keyIs } from '../src/lib/dbxKeys.js'
import { ShortcutSheet, SHORTCUTS } from '../src/components/Shortcuts.jsx'
import { MONGO_CURSOR, MONGO_DB, MONGO_METHODS, MONGO_OPS, MONGO_STAGES } from '../src/lib/dbxComplete.js'
import { METHOD_DOCS, OPERATOR_DOCS, STAGE_DOCS } from '../src/lib/dbxMongoDocs.js'
import { libraryOf } from '../src/components/dbx/editor/source.js'
import { addLine, addNext, copyAll, deleteAll, editAll, insertAll, lineAll, moveAll, pasteAll, toggleAt } from '../src/components/dbx/editor/carets.js'
import { lineStarts } from '../src/components/dbx/editor/edits.js'
import { paint, pieceAt } from '../src/components/dbx/CodeEditor.jsx'
import { PastValues } from '../src/components/dbx/ParamsForm.jsx'
import { isRevealed, openTo } from '../src/components/dbx/schema/reveal.js'
import { tabToKeep, tabsFromKept } from '../src/lib/dbxTabs.js'
import SPLITS from '../../testdata/dexsplit.json'
import PARAMS from '../../testdata/dexparams.json'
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
  ['editor: parameters in every engine, as the server reads them', () => {
    for (const c of PARAMS) {
      eq(paramsIn(c.src, c.engine), c.names, `${c.name} (${c.engine})`)
      eq(applyParams(c.src, c.params, { engine: c.engine, types: c.types }), c.want, `${c.name} (${c.engine})`)
    }
    return `${PARAMS.length} cases`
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
  ['editor: the splitter agrees with the server, case by case', () => {
    let n = 0
    for (const c of SPLITS) {
      for (const e of c.engines) {
        eq(splitStatements(c.src, e).map((b) => c.src.slice(b.start, b.stop).trim()), c.want, `${c.name} (${e || 'unknown'})`)
        n += 1
      }
    }
    // What a mark runs is what the key runs, wherever the caret is in the statement.
    for (const c of SPLITS) {
      const e = c.engines[0]
      for (const b of statementsOf(c.src, e)) eq(pieceAt(c.src, e, b.start), pieceOf(c.src, b.from, b.end, e), c.name)
    }
    return `${n} cases`
  }],
  ['editor: a statement under DELIMITER takes the line with it', () => {
    const src = 'SELECT 1;\nDELIMITER //\nCREATE PROCEDURE p() BEGIN SELECT 1; END//\nCREATE PROCEDURE q() BEGIN SELECT 2; END//\nDELIMITER ;\nCALL p();'
    const at = src.indexOf('PROCEDURE q')
    const p = pieceAt(src, 'mysql', at)
    eq(p.sql, 'DELIMITER //\nCREATE PROCEDURE q() BEGIN SELECT 2; END')
    eq(p.at + p.sql.indexOf('PROCEDURE q'), at, 'an error still points at its place')
    eq(splitStatements(p.sql, 'mysql').length, 1)
    eq(pieceAt(src, 'mysql', src.length).sql, 'CALL p()')
    eq(statementAt(src, 3, 'mysql'), 'SELECT 1')
    eq(delimiterAfter(src, 'mysql'), ';')
    eq(joinSQL([p.sql, 'CALL q()'], 'mysql'), `${p.sql}\n//\nDELIMITER ;\nCALL q();`, 'and gives it back in a script')
    eq(isDestructiveSQL('/*!40000 ALTER TABLE t DISABLE KEYS */', 'mysql'), true)
    eq(isDestructiveSQL("SELECT 'a\\'; DROP TABLE t; --'", 'postgres'), true)
  }],
  ['editor: several carets, one edit', () => {
    const run = (text, x) => text.slice(0, x.from) + x.text + text.slice(x.to)
    const text = 'a = 1\nb = 1\nabc = 1'
    const starts = lineStarts(text)
    let r = [{ a: 0, h: 0 }]
    r = addLine(text, starts, r, 1); r = addLine(text, starts, r, 1)
    eq(r.map((x) => x.h), [0, 6, 12], 'a caret below, twice')
    eq(addLine(text, starts, r, 1).length, 3, 'the last line has none below')
    const typed = insertAll(text, r, 'x.')
    eq([run(text, typed), typed.ranges.map((x) => x.h)], ['x.a = 1\nx.b = 1\nx.abc = 1', [2, 10, 18]])
    eq(moveAll(text, starts, r, 'lineEnd').map((x) => x.h), [5, 11, 19])
    eq(moveAll(text, starts, [{ a: 1, h: 1 }, { a: 3, h: 3 }], 'lineEnd'), [{ a: 5, h: 5 }], 'carets that meet are one')
    const del = deleteAll(text, moveAll(text, starts, r, 'lineEnd'), 'wordLeft')
    eq(run(text, del), 'a = \nb = \nabc = ')
    // The word, then the next places it is in, and round.
    let n = addNext('foo bar foo foo', [{ a: 9, h: 9 }])
    eq(n, [{ a: 8, h: 11 }])
    n = addNext('foo bar foo foo', n); n = addNext('foo bar foo foo', n)
    eq(n.map((x) => x.a), [8, 12, 0])
    eq(addNext('foo bar foo foo', n), n, 'there is no more')
    eq(copyAll('foo bar foo foo', n), 'foo\nfoo\nfoo')
    eq(run('a a', pasteAll('a a', [{ a: 2, h: 3 }, { a: 0, h: 1 }], 'one\ntwo')), 'one two', 'a line each, in their order')
    eq(run('a a', pasteAll('a a', [{ a: 2, h: 3 }, { a: 0, h: 1 }], 'x')), 'x x')
    // Two carets on a line: the line is commented once, and both keep their place.
    const c = lineAll(text, [{ a: 2, h: 2 }, { a: 4, h: 4 }, { a: 14, h: 14 }], (t, s, e) => toggleComment(t, s, e, '--'))
    eq([run(text, c), c.ranges.map((x) => x.h)], ['-- a = 1\nb = 1\n-- abc = 1', [5, 7, 20]])
    const nl = editAll(text, [{ a: 1, h: 1 }, { a: 7, h: 7 }], (x) => newline(text, x.h, x.h))
    eq(run(text, nl), 'a\n = 1\nb\n = 1\nabc = 1')
    eq([toggleAt([{ a: 1, h: 1 }], 5).length, toggleAt([{ a: 1, h: 1 }, { a: 5, h: 5 }], 5).length, toggleAt([{ a: 1, h: 1 }], 1).length], [2, 1, 1])
    eq((renderToString(<div>{paint(text, 0, 5, [], [], [0, 5, 7])}</div>).match(/data-caret/g) || []).length, 2, 'the carets of the line are drawn, at its end too')
  }],
  ['editor: snippets, checks and saved queries complete a statement', async () => {
    const lib = (engine) => libraryOf(engine, [{ name: 'Slow orders', engine: 'mysql', statement: 'SELECT * FROM orders WHERE total > :least' }],
      [{ engine: 'mysql', title: 'Long transactions', answers: 'Which?', statement: 'SELECT 1' }, { engine: 'mysql', title: 'Not here', statement: 'SELECT 2', why: 'needs Galera' },
        { engine: 'mongodb', title: 'Replica set members', statement: '{"replSetGetStatus": 1}', database: 'admin' }])
    const kept = { ...source, library: async (e) => lib(e) }
    const at = async (engine, text, caret = text.length) => (await complete(text, caret, { engine, database: 'shop', source: kept }))
    const one = async (...a) => (await at(...a)).find((o) => ['snippet', 'check', 'saved'].includes(o.kind))
    eq((await one('mysql', 'long')).insert, 'SELECT 1;')
    eq((await one('mysql', 'select 1;\nlong tr')), { ...(await one('mysql', 'select 1;\nlong tr')), kind: 'check', from: 10, to: 17 }, 'two words are one name')
    eq((await one('mysql', 'slow or')).insert, 'SELECT * FROM orders WHERE total > :least')
    eq(await one('mysql', 'select * from orders where long'), undefined, 'only where a statement starts')
    eq(await one('mysql', '-- long tr'), undefined)
    eq(await one('mysql', 'not here'), undefined, 'a check this server cannot answer')
    eq((await one('mongodb', 'replica se')).insert, 'db.getSiblingDB("admin").runCommand({"replSetGetStatus": 1})')
    eq((await one('mongodb', 'db.a.find()\ncount by')).kind, 'snippet')
    eq((await one('valkey', 'PING\nslowest com')).insert, 'SLOWLOG GET 20')
    const proc = await one('mysql', 'create a proc')
    eq(proc.insert.slice(...proc.select), 'procedure_name')
    const all = await at('mysql', '')
    if (all[0].label !== 'SELECT' || !all.some((o) => o.kind === 'snippet') || !all.some((o) => o.kind === 'saved')) throw new Error('Ctrl+Space on nothing lists them all')
    for (const e of ['mysql', 'postgres', 'mongodb', 'valkey', 'clickhouse']) if (!lib(e).some((o) => o.kind === 'snippet')) throw new Error(`no snippets for ${e}`)
  }],
  ['editor: hovering in MongoDB and Valkey', async () => {
    const own = { ...source, tables: async () => [{ name: 'orders', kind: 'collection', rows: 12 }], fields: async () => [{ name: 'status', detail: 'string', info: 'in 5 of 5', key: 'indexed' }, { name: 'address.city', detail: 'string' }],
      keys: async (d, q) => (q === 'user:1' ? [{ name: 'user:1', detail: 'hash' }] : []) }
    const at = async (engine, m) => describeAt(m.replace('|', ''), m.indexOf('|'), { engine, database: 'shop', source: own })
    const coll = await at('mongodb', 'db.ord|ers.find({})')
    eq([coll.title, coll.open.kind, coll.columns.length], ['orders', 'collection', 2])
    has(renderToString(<NameCardBody card={coll} onOpen={noop} />), 'about 12 documents', 'status', 'Open')
    eq((await at('mongodb', 'use other\ndb.getCollection("ord|ers").find()')).open.database, 'other')
    eq((await at('mongodb', 'db.orders.find({sta|tus: 1})')).lines, [['Type', 'string'], ['Seen', 'in 5 of 5'], ['Index', 'indexed']])
    eq((await at('mongodb', 'db.orders.find({address: {ci|ty: 1}})')).title, 'orders.address.city')
    eq((await at('mongodb', 'db.orders.aggregate([{$group: {_id: "$sta|tus"}}])')).title, 'orders.status')
    eq((await at('mongodb', 'db.orders.aggregate([{$gro|up: {_id: 1}}])')).kind, 'stage')
    eq((await at('mongodb', 'db.orders.updateOne({}, {$s|et: {a: 1}})')).kind, 'operator')
    eq((await at('mongodb', 'db.orders.fi|nd({})')).kind, 'method')
    eq(await at('mongodb', 'db.orders.find({a: "stat|us"})'), null, 'a value is not a field')
    for (const n of [...MONGO_METHODS, ...MONGO_CURSOR, ...MONGO_DB]) if (!METHOD_DOCS[n]) throw new Error(`nothing said about ${n}`)
    for (const n of MONGO_STAGES) if (!STAGE_DOCS[n]) throw new Error(`nothing said about ${n}`)
    for (const n of MONGO_OPS) if (!OPERATOR_DOCS[n]) throw new Error(`nothing said about ${n}`)
    eq((await at('valkey', 'PING\nge|t user:1')).title, 'GET')
    eq((await at('valkey', 'config g|et maxmemory')).title, 'CONFIG GET')
    eq((await at('valkey', 'GET us|er:1')).open, { name: 'user:1', database: 'shop', schema: '', kind: 'key' })
    eq(await at('valkey', '# G|ET'), null)
  }],
  ['editor: whether a MySQL variable can change is asked when it is not listed', async () => {
    const own = { ...source, variables: async () => [{ name: 'port', value: '3306', scope: 'global' }], variable: async () => ({ dynamic: 'no, it is set when the server starts', value: '' }) }
    const c = await describeAt('select @@port', 10, { engine: 'mysql', database: '', source: own })
    eq(c.lines, [['Value', '3306'], ['Scope', 'global'], ['Can change while running', 'no, it is set when the server starts']])
    eq((await describeAt("show variables like 'port'", 22, { engine: 'mysql', database: '', source: own })).title, 'port')
  }],
  ['editor: a failed Explain is marked too, and the later of the two counts', () => {
    const ran = { engine: 'mysql', full: 'select nope', text: 'select nope', at: 0 }
    const err = { error: { position: 8, message: 'm' } }
    eq(errorSpot({ marks: 'explain', explain: err, explainRan: ran, result: { sets: [] }, ran }, ran.full), { offset: 7, message: 'm' })
    eq(errorSpot({ marks: 'result', explain: err, explainRan: ran, result: { sets: [] }, ran }, ran.full), null)
    eq(errorSpot({ marks: 'explain', explain: err, explainRan: ran, running: true }, ran.full), null)
  }],
  ['editor: values used before are offered, and types are kept with the tab', () => {
    has(renderToString(<PastValues id="x" values={[{ value: '5' }, { value: '1, 2', type: 'list' }]} />), '<datalist id="x">', 'value="5"', 'List')
    const kept = { tabs: [{ key: 'a', connectionId: 'c', sql: 'x', params: { id: '1' }, paramTypes: { id: 'text' } }].map(tabToKeep) }
    eq(tabsFromKept(kept, (p) => p)[0].paramTypes, { id: 'text' })
  }],
  ['editor: going to an object opens its path in the tree', () => {
    const r = { connectionId: '1~n~a', stackId: 1, database: 'shop', schema: 'public', name: 'orders', kind: 'table' }
    eq([...openTo(new Set(['s1', 's2', 'c1~n~a:dshop:spublic:fTables', 'cx']), r)], ['s2', 'cx', 'c1~n~a', 'c1~n~a:dshop', 'c1~n~a:dshop:spublic'])
    eq([isRevealed(r, { name: 'orders', kind: 'view' }), isRevealed(r, { name: 'orders', kind: 'function' })], [true, false])
  }],
  ['editor: the shortcuts listed are the shortcuts handled', () => {
    // Every handler asks the table by id. The sources say which ids they ask for.
    const src = Object.entries({
      ...import.meta.glob(['../src/components/dbx/**/*.{js,jsx}', '../src/components/DbxGrid.jsx', '../src/pages/DatabaseExplorer.jsx'], { query: '?raw', import: 'default', eager: true }),
    })
    if (src.length < 20) throw new Error(`only ${src.length} sources read`)
    const asked = new Set(src.flatMap(([, text]) => [...text.matchAll(/(?:keyIs\(e, |act\(|\[)'(\w+)'(?=\)|, \(|, open|, cur|, 0\]|, rows)/g)].map((m) => m[1])))
    const table = KEYS.flatMap((g) => g.keys)
    eq(new Set(table.map((k) => k.id)).size, table.length, 'an id twice')
    for (const k of table) if (!k.app && !k.click && !k.then && !asked.has(k.id)) throw new Error(`${k.id} is listed and nothing handles it`)
    for (const id of asked) if (/^[a-z][A-Za-z]+$/.test(id) && !table.some((k) => k.id === id) && src.some(([, t]) => t.includes(`keyIs(e, '${id}')`) || t.includes(`act('${id}'`))) throw new Error(`${id} is handled and not listed`)
    // Nothing reads a letter with ⌘ or Ctrl around the table. Enter in a dialog's own box may.
    for (const [file, text] of src) for (const l of text.split('\n')) if (/(metaKey|ctrlKey).*e\.key/.test(l) && !/'Enter'/.test(l) && !/isComposing/.test(l)) throw new Error(`${file}: ${l.trim()}`)
    const press = (key, m = {}) => ({ key, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...m })
    eq([keyIs(press('Enter', { ctrlKey: true }), 'run'), keyIs(press('Enter', { ctrlKey: true, shiftKey: true }), 'run'), keyIs(press('Enter', { ctrlKey: true, shiftKey: true }), 'runAt'), keyIs(press('Enter', { ctrlKey: true, altKey: true }), 'runMembers')], [true, false, true, true])
    // A letter goes with ⌘ on a Mac, where Ctrl is the system's own, and with Ctrl elsewhere.
    const was = navigator.platform
    for (const [platform, mod, not] of [['MacIntel', 'metaKey', 'ctrlKey'], ['Linux x86_64', 'ctrlKey', 'metaKey']]) {
      Object.defineProperty(navigator, 'platform', { value: platform, configurable: true })
      eq([keyIs(press('d', { [mod]: true }), 'nextSame'), keyIs(press('d', { [not]: true }), 'nextSame'), keyIs(press('d'), 'nextSame'), keyIs(press('/', { [mod]: true, shiftKey: true }), 'comment'), keyIs({ ...press('d', { [mod]: true }), defaultPrevented: true }, 'nextSame')], [true, false, false, true, false])
    }
    Object.defineProperty(navigator, 'platform', { value: was, configurable: true })
    // No two of one place are the same press.
    for (const g of KEYS) { const on = g.keys.filter((k) => !k.then && !/^leave|^search/.test(k.id)).flatMap((k) => k.on); eq(new Set(on).size, on.length, g.area) }
    const html = renderToString(<ShortcutSheet areas={['Database Explorer']} onClose={noop} />)
    for (const k of table) has(html, k.what.replace(/&/g, '&amp;'))
    for (const g of explorerKeys()) if (!SHORTCUTS.some((x) => x.area === g.area)) throw new Error(`${g.area} is not in the list`)
    if (html.includes('Stacks canvas')) throw new Error('only the Explorer’s')
    return `${table.length} shortcuts`
  }],
]
