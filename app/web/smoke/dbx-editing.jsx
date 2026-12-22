// Checks for reading on past the limit, staged changes to documents and keys, values that are not
// text, times in another zone, results in a tab of their own, and what a table's Overview adds.
import { renderToString } from 'react-dom/server'
import { ResultSet, shapeOf } from '../src/components/dbx/ResultSet.jsx'
import { DocDialog, ExpiryDialog, KeyAddDialog, ReviewDialog, docsOf, keyIdentity, wireChanges } from '../src/components/dbx/Staging.jsx'
import { DocumentsView } from '../src/components/dbx/DocumentsView.jsx'
import { KeptResult, keepResult } from '../src/components/dbx/KeptResult.jsx'
import { Neighbours, TableNotes, near } from '../src/components/dbx/ObjectExtras.jsx'
import { OddEdit } from '../src/components/dbx/CellParts.jsx'
import { RowForm } from '../src/components/dbx/RowForm.jsx'
import { WatchTable } from '../src/components/dbx/measure/Watch.jsx'
import { watchStep } from '../src/components/dbx/measure/lib.js'
import { Compare, CompareResult, SnapshotList } from '../src/components/dbx/schema/Compare.jsx'
import { openRef } from '../src/components/dbx/schema/Find.jsx'
import { tabToKeep } from '../src/lib/dbxTabs.js'
import { clientText, hasZone, momentOf, mysqlVertical, shapeSQL, stageCell, stageCounts, stageDelete } from '../src/lib/dbxText.js'
import { REMOVED, binaryOf, bitsText, editKind, hexText, mongoChange, parseBits, parseHex, parseWKT, sameValue, valkeyChange } from '../src/lib/dbxEdit.js'
import { flatDocs, mergeDocs, mongoLit, mongoShapeable, mongoSummary, readCall, shapeMongo, typedLit } from '../src/lib/dbxMongoShape.js'

const noop = () => {}
const eq = (got, want, what) => { const [a, b] = [got, want].map((x) => (typeof x === 'string' ? x : JSON.stringify(x))); if (a !== b) throw new Error(`${what}:\n${a}\nwanted:\n${b}`) }
const text = (el) => renderToString(el).replace(/<!--.*?-->/g, '')
const has = (html, ...words) => { for (const w of words) if (!html.includes(w)) throw new Error(`missing: ${w}\n${html.replace(/<[^>]*>/g, ' ').replace(/\s+/g, ' ').slice(0, 1200)}`) }
const lacks = (html, ...words) => { for (const w of words) if (html.includes(w)) throw new Error(`should not be there: ${w}`) }

const mongoConn = { id: '1~rs~a', engine: 'mongodb', label: 'rs', stackName: 'lab', transport: 'network', capabilities: { editableRows: true } }
const docs = [{ _id: { $oid: '65a0000000000000000000ff' }, n: 1, at: { $date: '2026-01-02T03:04:05Z' }, a: { b: 1, l: [1, 2] } }, { _id: 7, n: 2, extra: 'x', a: { b: 1, l: [1] } }]
const dset = {
  statement: 'db.orders.find({})', truncated: true, documents: docs,
  columns: [{ name: '_id', semanticType: 'json' }, { name: 'n', semanticType: 'integer' }, { name: 'at', semanticType: 'datetime' }, { name: 'a', semanticType: 'document' }, { name: 'extra', semanticType: 'string' }],
  rows: [['{"$oid":"65a0000000000000000000ff"}', 1, '{"$date":"2026-01-02T03:04:05Z"}', '{"b":1,"l":[1,2]}', null], [7, 2, null, '{"b":1,"l":[1]}', 'x']],
}
const base = { key: 'q1', title: 'orders', connectionId: 'c', database: 'shop', limit: 2, mongo: {}, trail: [], sql: '', command: '' }
const rs = { index: 0, only: true, patch: noop, onRun: noop, onOpenValue: noop, onEditRow: noop, ensureSession: noop, say: noop }
const showDocs = (t = {}, s = {}) => text(<ResultSet {...rs} conn={mongoConn} detail={null} tab={{ ...base, ...t }} set={{ ...dset, ...s }} res={{ sets: [dset] }} />)

const keyConn = { id: '1~n~v', engine: 'valkey', label: 'v', transport: 'network', capabilities: { editableRows: true } }
const keyDetail = (type) => ({ editable: true, rowEstimate: 900, props: [{ label: 'Type', value: type }, { label: 'TTL', value: '1h' }] })
const showKey = (type, columns, rows, t = {}) => text(<ResultSet {...rs} conn={keyConn} detail={keyDetail(type)} tab={{ ...base, database: '0', object: { ref: { database: '0', name: 'k', kind: 'key' }, detail: keyDetail(type) }, ...t }}
  set={{ columns: columns.map((name) => ({ name, semanticType: name === 'index' || name === 'score' ? 'number' : 'string' })), rows, truncated: true }} res={{ sets: [] }} />)

const cat = {
  engine: 'mysql', database: 'shop', total: 4, tables: ['customer', 'orders', 'line', 'far'].map((n) => ({ id: n, name: n, kind: 'table', columns: [{ name: 'id', type: 'int', pk: true }] })),
  refs: [['orders', 'customer'], ['line', 'orders'], ['far', 'line']].map(([from, to]) => ({ name: from, from, to, columns: ['x'], refColumns: ['id'] })),
}

export const checks = [
  ['bytes, bits and shapes are read as typed, or say why not', () => {
    eq(hexText(parseHex('0x00 ff\nAB').value), '00ffab', 'hex')
    has(parseHex('0g').error, 'not a hexadecimal'); has(parseHex('abc').error, 'one is missing')
    eq(parseHex('').value.len, 0, 'no bytes')
    eq(parseBits('100000000001', 'bit(12)').value.b64, btoa('\x08\x01'), 'twelve bits')
    eq(bitsText(parseBits("b'101'", 'bit(12)').value, 'bit(12)'), '000000000101', 'back')
    has(parseBits('111', 'bit(2)').error, 'holds 2 bits'); has(parseBits('2', 'bit(1)').error, '0 and 1')
    eq(parseWKT(' POINT(1 2) ', '4326').value, { __dbx: 'wkt', text: 'POINT(1 2)', srid: 4326 }, 'a shape')
    has(parseWKT('1 2').error, 'POINT(1 2)'); has(parseWKT('POINT(1 2').error, 'brackets'); has(parseWKT('POINT(1 2)', 'x').error, 'SRID')
    for (const [t, e, k] of [['varbinary(8)', 'mysql', 'hex'], ['longblob', 'mysql', 'hex'], ['bytea', 'postgres', 'hex'], ['bit(3)', 'mysql', 'bits'], ['bit(3)', 'postgres', 'text'], ['point', 'mysql', 'wkt'], ['point', 'postgres', 'text'], ['geometry(Point,4326)', 'postgres', 'wkt'], ['varchar(9)', 'mysql', 'text']]) eq(editKind(t, e), k, `${e} ${t}`)
    const a = binaryOf(Uint8Array.from([1, 2]))
    if (!sameValue(a, { ...a, hex: '' }) || sameValue(a, null)) throw new Error('bytes are compared by their bytes')
    eq(stageCell([], { id: '1' }, 'b', a, { ...a }), [], 'the same bytes are no change')
    has(text(<OddEdit kind="hex" value={a} col={{ name: 'b' }} nullable onSave={noop} onCancel={noop} />), '0102', 'File…', 'NULL')
    has(text(<OddEdit kind="wkt" value={null} col={{ name: 'g' }} onSave={noop} onCancel={noop} />), 'SRID')
  }],
  ['a MySQL TIMESTAMP is shown in the page\u2019s zone only when the session\u2019s is known', () => {
    const c = (zone) => ({ name: 'at', databaseType: 'TIMESTAMP', semanticType: 'datetime', ...(zone ? { zone } : {}) })
    const v = '2026-07-01T12:00:00.000Z'
    eq(clientText(v, c('+05:30'), 'mysql', 'utc'), '2026-07-01 06:30:00+00', 'an offset')
    eq(clientText(v, c('+05:30'), 'mysql'), '2026-07-01 12:00:00', 'as the server wrote it, for a statement')
    eq(clientText(v, c('+00:00'), 'mysql', 'utc'), '2026-07-01 12:00:00', 'the same zone')
    eq(clientText(v, c(''), 'mysql', 'utc'), '2026-07-01 12:00:00', 'an unknown zone')
    eq(momentOf(v, 'Europe/Paris'), '2026-07-01T10:00:00.000Z', 'summer'); eq(momentOf('2026-01-01T12:00:00.000Z', 'Europe/Paris'), '2026-01-01T11:00:00.000Z', 'winter')
    eq(momentOf(v, 'Nowhere/Land'), null, 'a zone that is not one')
    if (hasZone(c('')) || !hasZone(c('+00:00')) || !hasZone({ semanticType: 'datetime' }, 'mongodb') || hasZone({ semanticType: 'datetime' }, 'mysql')) throw new Error('which columns are moments')
    eq(mysqlVertical([c('+05:30')], [[v]], 'mysql'), '*************************** 1. row ***************************\nat: 2026-07-01 12:00:00\n', 'the client\u2019s own text')
  }],
  ['a MongoDB statement takes a condition and an order', () => {
    const w = [{ name: 'n', op: '>', lit: '5' }]
    const o = [{ name: 'at', dir: 'desc' }]
    eq(shapeMongo({ mongo: 'db.o.find({})', where: w, order: o }), 'db.o.find({ n: { $gt: 5 } }).sort({ at: -1 })', 'an empty filter')
    eq(shapeMongo({ mongo: 'db.getCollection("a-b").find({s: "a)}", r: /[)/]x/i}, {n: 1}).limit(5);', where: w, order: [] }), 'db.getCollection("a-b").find({ $and: [{s: "a)}", r: /[)/]x/i}, { n: { $gt: 5 } }] }, {n: 1}).limit(5)', 'a filter')
    eq(shapeMongo({ mongo: 'db.o.aggregate([{$group: {_id: "$s"}}], {hint: 1})', where: [{ name: 'a.b', op: 'like', text: 'x.y' }], order: o }), 'db.o.aggregate([{$group: {_id: "$s"}}, { $match: { "a.b": { $regex: "x\\\\.y", $options: "i" } } }, { $sort: { at: -1 } }], {hint: 1})', 'a pipeline')
    for (const [s, ok] of [['db.o.find()', true], ['db.o.find({}).explain()', false], ['db.o.aggregate([{$out: "x"}])', false], ['db.o.countDocuments({})', false], ['db.runCommand({ping: 1})', false]]) if (mongoShapeable(s) !== ok) throw new Error(s)
    eq(readCall("db.a.b.find({x: 1 /* ) */})").coll, 'a.b', 'a name with a dot')
    eq([mongoLit('{"$oid":"65a0000000000000000000ff"}'), mongoLit('{"$date":"2026-01-02T00:00:00Z"}'), mongoLit({ __dbx: 'bignum', text: '9007199254740993' }), mongoLit('a"b'), mongoLit(null)], ['ObjectId("65a0000000000000000000ff")', 'ISODate("2026-01-02T00:00:00Z")', 'NumberLong("9007199254740993")', '"a\\"b"', 'null'], 'values')
    eq([typedLit('5', { semanticType: 'integer' }), typedLit('5', { semanticType: 'string' }), typedLit('2026-01-02', { semanticType: 'datetime' })], ['5', '"5"', 'ISODate("2026-01-02")'], 'typed')
    has(mongoSummary({ mongo: 'db.o.find({a: 1})', where: w }, 'n'), 'db.o.aggregate([{ $match: { $and: [{a: 1}, { n: { $gt: 5 } }] } }, { $facet:', '"$n"')
    eq(shapeOf({}, dset, 'mongodb', null).mongo, 'db.orders.find({})', 'the statement'); eq(shapeSQL('mongodb', { mongo: 'db.o.find({})', where: [], order: [] }, { limit: 5 }), 'db.o.find({})', 'no limit is written')
  }],
  ['pages of documents keep their columns', () => {
    const m = mergeDocs({ columns: [{ name: '_id' }, { name: 'a' }], rows: [[1, 2]], documents: [{}] }, { columns: [{ name: 'b' }, { name: '_id' }], rows: [[3, 4]], documents: [{}] })
    eq(m.columns.map((c) => c.name), ['_id', 'a', 'b'], 'columns'); eq(m.rows, [[1, 2, null], [4, null, 3]], 'rows'); eq(m.documents.length, 2, 'documents')
  }],
  ['documents: edits, a removed field and a whole document', () => {
    if (docsOf(dset, 'mongodb') !== 'orders' || docsOf({ ...dset, statement: 'db.orders.aggregate([])' }, 'mongodb')) throw new Error('which documents are as stored')
    has(showDocs(), 'Next 2 rows', '>Count<', 'Document</button>', '2026-01-02 ', 'Times:')
    let l = stageCell([], { _id: docs[0]._id }, 'n', '9', '1')
    l = stageCell(l, { _id: docs[0]._id }, 'a', REMOVED, '{}')
    const staged = { table: 'mongodb:shop:orders', list: l }
    has(showDocs({ staged }), '1 document staged', 'field removed')
    eq(mongoChange(l[0]), { op: 'update', identity: { _id: docs[0]._id }, values: { n: '9' }, unset: ['a'] }, 'what is sent')
    eq(mongoChange({ op: 'update', identity: { _id: 1 }, text: '{a: 2}', wasText: '{a: 1}', values: {} }), { op: 'update', identity: { _id: 1 }, text: '{a: 2}', was: '{a: 1}' }, 'a whole document')
    lacks(showDocs({}, { statement: 'db.orders.aggregate([])' }), 'Document</button>')
    const st = { kind: 'mongo', staged: l, refTo: { database: 'shop', name: 'orders' }, setStaged: noop }
    has(text(<ReviewDialog st={st} tab={base} conn={mongoConn} ensureSession={noop} onClose={noop} onSession={noop} onApplied={noop} initial={{ statements: ['db.orders.updateOne()'], how: 'This server is a standalone.' }} />), 'This server is a standalone.', 'Apply 1 change')
    has(text(<DocDialog st={st} tab={base} conn={mongoConn} identity={{ _id: 1 }} initial="{ a: 1 }" ensureSession={noop} onClose={noop} />), '{ a: 1 }', 'Only the fields that you change are written')
  }],
  ['documents side by side, field by field', () => {
    const f = flatDocs(docs)
    eq(f.columns.map((c) => c.name), ['_id', 'n', 'at', 'a.b', 'a.l', 'extra'], 'field paths')
    const html = text(<DocumentsView sets={[dset]} tab={{ ...base, docsAside: true }} conn={mongoConn} patch={noop} />)
    has(html, 'Document 1', 'Document 2', 'a.b', 'a.l', 'fields differ', 'Find a field'); lacks(html, 'a.b ≠')
    has(text(<DocumentsView sets={[dset]} tab={{ ...base, staged: { table: 'mongodb:shop:orders', list: stageDelete([], { _id: 7 }) } }} conn={mongoConn} patch={noop} />), 'to be deleted', 'Edit', 'Tick document 1', '1 document staged')
  }],
  ['keys: each type is changed in its own way', () => {
    has(showKey('hash', ['field', 'value'], [['a', '1']]), 'Add</button>', '>Key', 'of 900', 'Next 2 rows'); lacks(showKey('hash', ['field', 'value'], [['a', '1']]), '>Count<')
    lacks(showKey('string', ['value'], [['x']]), 'Add</button>')
    const cols = (...n) => n.map((name) => ({ name }))
    eq(keyIdentity('list', cols('index', 'value'), [3, 'z']), { index: '3', value: 'z' }, 'a list element')
    eq(keyIdentity('hash', cols('field', 'value'), ['a\ufffd', 'z']), null, 'a name that is not text')
    for (const [type, x, want] of [
      ['hash', { op: 'update', identity: { field: 'a' }, values: { value: 'n' } }, { op: 'update', keyType: 'hash', field: 'a', value: 'n' }],
      ['list', { op: 'delete', identity: { index: '3', value: 'z' } }, { op: 'delete', keyType: 'list', index: 3, was: 'z', value: '' }],
      ['set', { op: 'update', identity: { member: 'p' }, values: { member: 'q' } }, { op: 'update', keyType: 'set', member: 'q', was: 'p' }],
      ['set', { op: 'delete', identity: { member: 'p' } }, { op: 'delete', keyType: 'set', member: 'p', was: 'p' }],
      ['zset', { op: 'update', identity: { member: 'm' }, values: { score: '2' } }, { op: 'update', keyType: 'zset', member: 'm', score: '2' }],
      ['stream', { op: 'delete', identity: { id: '1-1' } }, { op: 'delete', keyType: 'stream', member: '1-1' }],
      ['string', { op: 'update', identity: { value: 'the value' }, values: { value: 'n' } }, { op: 'update', keyType: 'string', value: 'n' }],
      ['string', { op: 'ttl', ttl: -1 }, { op: 'ttl', keyType: 'string', ttl: -1 }], ['hash', { op: 'drop' }, { op: 'drop', keyType: 'hash' }],
    ]) eq(valkeyChange(type, x), want, `${type} ${x.op}`)
    eq(stageCounts([{ op: 'ttl' }, { op: 'drop' }, { op: 'insert' }]), '1 new, the expiry, the key deleted', 'counted')
    const st = { kind: 'key', type: 'zset', staged: [], refTo: { name: 'k' }, setStaged: noop }
    eq(wireChanges({ ...st, staged: [{ op: 'ttl', ttl: 60 }] }), [{ op: 'ttl', keyType: 'zset', ttl: 60 }], 'sent')
    has(text(<KeyAddDialog st={st} onClose={noop} />), 'Member', 'Score', 'Stage it'); has(text(<ExpiryDialog st={st} ttl="1h" onClose={noop} />), 'Now: 1h', 'Never')
  }],
  ['what is known of how many rows there are, and how they are read', () => {
    has(showDocs({}, { more: { id: 'x', how: 'cursor', note: 'n', total: null } }), 'from one cursor', '>Count<')
    const done = showDocs({}, { truncated: false, more: { id: 'x', how: 'again', note: 'why', total: 1234 } })
    has(done, 'of 1,234', 'run again for each page'); lacks(done, 'Next 2 rows', '>Count<')
  }],
  ['a result in a tab of its own says where and when it ran', () => {
    const t = keepResult({ ...base, sql: 'SELECT 1' }, { ...mongoConn, engine: 'mysql' }, { at: Date.UTC(2026, 0, 2), durationMs: 12, session: { server: 'db-1:3306', tx: { state: 'open' } }, sets: [{ statement: 'SELECT 1', columns: [{ name: 'a' }, { name: 'b' }], rows: [[1, 2]] }] })
    const html = text(<KeptResult tab={{ ...base, ...t }} patch={noop} openTab={noop} onOpenValue={noop} say={noop} />)
    has(html, 'Kept result', 'lab · rs', 'database shop', 'server db-1:3306', '2026', 'SELECT 1', 'transaction that was open then', 'Records'); lacks(html, 'Review and apply', 'Next 2 rows', '>Where<')
    has(text(<KeptResult tab={{ ...base, ...keepResult(base, mongoConn, { sets: [dset] }) }} patch={noop} openTab={noop} say={noop} />), 'Documents', 'Chart')
    for (const key of ['session', 'armed', 'staged', 'steps', 'split', 'queryId']) if (key in t) throw new Error(`${key} went with it`)
    const plan = keepResult({ ...base, explain: { sets: [{ columns: [{ name: 'QUERY PLAN' }], rows: [['Seq Scan on t  (cost=0.00..1.00 rows=1 width=4)']] }] }, explainRan: { text: 'SELECT 9' } }, null, null)
    has(text(<KeptResult tab={{ ...base, ...plan }} patch={noop} openTab={noop} say={noop} />), 'Plan', 'SELECT 9', 'Seq Scan')
    has(text(<KeptResult tab={{ ...base, ...keepResult(base, null, { sets: [{ statement: 'x', affectedRows: 1 }] }) }} patch={noop} openTab={noop} say={noop} />), 'returned no rows')
    eq([{ ...base, ...t }, { ...base, key: 'q2', sql: 'SELECT 2' }].map(tabToKeep).map((x) => x && x.sql), [null, 'SELECT 2'], 'not kept across a reload')
  }],
  ['watching one row is a record with the change per second', () => {
    let s = watchStep(null, { columns: ['name', 'n', 'same'], rows: [['x', 10, 1]] }, 0)
    s = watchStep(s, { columns: ['name', 'n', 'same'], rows: [['x', 30, 1]] }, 2000)
    has(text(<WatchTable state={s} />), '<dl', '+10/s', 'same')
    has(text(<WatchTable state={s} onPick={noop} />), 'Use it as the run condition')
    lacks(text(<WatchTable state={s} onlyMoved />), 'same')
    has(text(<WatchTable state={watchStep(null, { columns: ['a', 'b'], rows: [[1, 2], [3, 4]] }, 0)} />), '<table')
  }],
  ['a table\u2019s Overview: its notes and its neighbours', () => {
    const r = { database: 'shop', schema: '', name: 'orders', kind: 'table' }
    const n = near(cat, 'orders')
    eq(n.tables.map((t) => t.id), ['customer', 'orders', 'line'], 'one step away'); eq(n.refs.length, 2, 'its own references')
    const c = { ...mongoConn, engine: 'mysql' }
    has(text(<Neighbours objRef={r} conn={c} openObject={noop} goPage={noop} initial={cat} />), 'Open in the picture', 'customer', 'line', '<svg')
    has(text(<Neighbours objRef={{ ...r, name: 'alone' }} conn={c} openObject={noop} goPage={noop} initial={{ ...cat, tables: [{ id: 'alone', name: 'alone' }], refs: [] }} />), 'No foreign key leads')
    const g = { id: 'x', title: 'Unused index', why: 'It costs.', statement: 'SELECT 1', count: 1, notes: [{ text: 'k2 is not used', fix: 'ALTER' }] }
    has(text(<TableNotes objRef={r} conn={c} initial={{ groups: [g] }} openTab={noop} openObject={noop} say={noop} />), 'Worth a look', 'k2 is not used')
    has(text(<TableNotes objRef={r} conn={c} initial={{ groups: [{ ...g, notes: [] }, { ...g, notes: [], skipped: 'off' }] }} />), 'Nothing found about this table by the 1 checks')
  }],
  ['schema snapshots: listed, compared, and no statements for a file', () => {
    const x = { id: 's1', name: 'before', connection: 'lab · a', database: 'shop', objects: 12, savedAt: '2026-01-02T00:00:00Z', engine: 'mysql', version: '8.0' }
    has(text(<SnapshotList list={[x, { id: 'bad', name: 'bad', problem: 'does not read' }]} onRename={noop} onDrop={noop} />), 'before', '12 objects', 'Rename', 'does not read')
    has(text(<SnapshotList list={[]} />), 'None yet')
    const res = { left: { snapshot: 'before', connection: 'lab · a', engine: 'mysql', database: 'shop' }, right: { connection: 'lab · a', engine: 'mysql', database: 'shop' }, same: { policy: 2 }, diffs: [{ kind: 'table', name: 't', state: 'left', left: 'CREATE' }], toRight: [], toLeft: [] }
    const html = text(<CompareResult res={res} />)
    has(html, 'before, saved from lab · a', 'Statements for the right', '2 policies'); lacks(html, 'Statements for the left')
    has(text(<Compare conn={null} conns={[{ ...mongoConn, stackId: 1 }]} where={{}} say={noop} />), 'Snapshots (0)', 'Connection or snapshot')
  }],
  ['find opens a collection for its index, and a row form takes bytes', () => {
    eq(openRef({ kind: 'index', table: 'c', database: 'd', name: 'i' }, 'mongodb').kind, 'collection', 'MongoDB'); eq(openRef({ kind: 'index', table: 'c', database: 'd', name: 'i' }, 'mysql').kind, 'table', 'MySQL')
    const detail = { columns: [{ name: 'id', type: 'int' }, { name: 'b', type: 'blob', nullable: true }, { name: 'g', type: 'int', extra: 'STORED GENERATED' }] }
    const html = text(<RowForm state={{ mode: 'insert', tab: base, conn: { engine: 'mysql' }, detail, stage: noop }} onClose={noop} />)
    has(html, 'pick a file', 'Stage the new row'); lacks(html, 'STORED', '>g<')
  }],
]
