// Render and rule checks for the Explorer's results: the three views, the clients' vertical text,
// \G, staged edits, following keys, exports. The vertical texts below are what `mysql` 8.0 and
// `psql` 16 printed for these values.
import { renderToString } from 'react-dom/server'
import { DbxGrid, ValueViewer } from '../src/components/DbxGrid.jsx'
import {
  CompareDialog, ExportDialog, PasteDialog, ReferencesDialog, ResultSet, SummaryDialog, autoMode, computed, shapeOf,
} from '../src/components/dbx/ResultSet.jsx'
import { ReviewDialog } from '../src/components/dbx/Staging.jsx'
import { ResultBody } from '../src/pages/DatabaseExplorer.jsx'
import { RowForm } from '../src/components/dbx/RowForm.jsx'
import { statementAt } from '../src/lib/dbxApi.js'
import {
  FORMATS, clientText, compareResults, identityKey, mysqlVertical, pastedRows, psqlExpanded, rangeStats, readGeometry, readsTable,
  rowIdentity, shapeSQL, stageCell, stageCounts, stageDelete, stageInsert, stripVertical, unitHint,
} from '../src/lib/dbxText.js'

const noop = () => {}
const eq = (got, want, what) => {
  const [a, b] = [got, want].map((x) => (typeof x === 'string' ? x : JSON.stringify(x)))
  if (a !== b) throw new Error(`${what}:\n${a}\nwanted:\n${b}`)
}
const has = (raw, ...words) => { const html = raw.replaceAll('<!-- -->', ''); for (const w of words) if (!html.includes(w)) throw new Error(`missing: ${w}\n${html.slice(0, 1500)}`) }
const bin = (hex) => ({ __dbx: 'binary', b64: btoa((hex.match(/../g) || []).map((h) => String.fromCharCode(parseInt(h, 16))).join('')), len: hex.length / 2, hex: hex.slice(0, 64) })

const myCols = [
  { name: 'id', databaseType: 'UNSIGNED BIGINT', semanticType: 'integer' }, { name: 'd', databaseType: 'DATE', semanticType: 'date' },
  { name: 'dt3', databaseType: 'DATETIME', semanticType: 'datetime', decimals: 3 }, { name: 'dt', databaseType: 'DATETIME', semanticType: 'datetime' },
  { name: 'db', databaseType: 'DOUBLE', semanticType: 'number' }, { name: 'b', databaseType: 'BLOB', semanticType: 'binary' }, { name: 's', databaseType: 'TEXT', semanticType: 'string' },
]
const myRows = [
  [{ __dbx: 'bignum', text: '18446744073709551615' }, '2026-01-02T00:00:00.000Z', '2026-01-02T03:04:05.120Z', '2026-01-02T03:04:05.000Z', 1e20, bin('00ff'), 'line1\nline2'],
  [3, null, null, null, 0.00001, bin(''), ''],
]
const MYSQL = `*************************** 1. row ***************************
 id: 18446744073709551615
  d: 2026-01-02
dt3: 2026-01-02 03:04:05.120
 dt: 2026-01-02 03:04:05
 db: 1e20
  b: 0x00FF
  s: line1
line2
*************************** 2. row ***************************
 id: 3
  d: NULL
dt3: NULL
 dt: NULL
 db: 0.00001
  b: 0x
  s: 
`
const pgCols = [
  { name: 'id', databaseType: 'INT4', semanticType: 'integer' }, { name: 'tz', databaseType: 'TIMESTAMPTZ', semanticType: 'datetime' },
  { name: 'f8', databaseType: 'FLOAT8', semanticType: 'number' }, { name: 'bo', databaseType: 'BOOL', semanticType: 'boolean' },
  { name: 'b', databaseType: 'BYTEA', semanticType: 'binary' }, { name: 's', databaseType: 'TEXT', semanticType: 'string' },
]
const pgRows = [
  [1, '2026-01-02T01:04:05.123456Z', 1e15, true, bin('00ff'), 'line1\nlonger line2'],
  [2, null, 1e-5, false, null, '\u00e9\u65e5\tx\r'],
]
const PSQL = `-[ RECORD 1 ]---------------------
id | 1
tz | 2026-01-02 01:04:05.123456+00
f8 | 1e+15
bo | t
b  | \\x00ff
s  | line1                        +
   | longer line2
-[ RECORD 2 ]---------------------
id | 2
tz | 
f8 | 1e-05
bo | f
b  | 
s  | \u00e9\u65e5     x\\r

`

const detail = {
  editable: true, primaryKey: ['id'], indexes: [], rowEstimate: 120000,
  columns: [{ name: 'id', type: 'int', nullable: false }, { name: 'customer_id', type: 'int', nullable: true }, { name: 'note', type: 'text', nullable: true }, { name: 'total', type: 'int', extra: 'STORED GENERATED' }],
  foreignKeys: [{ name: 'fk', columns: ['customer_id'], refSchema: 'shop', refTable: 'customer', refColumns: ['id'] }],
}
const ref = { database: 'shop', schema: '', name: 'orders', kind: 'table' }
const cols = [
  { name: 'id', databaseType: 'INT', semanticType: 'integer' }, { name: 'customer_id', databaseType: 'INT', semanticType: 'integer' },
  { name: 'note', databaseType: 'TEXT', semanticType: 'string' }, { name: 'total', databaseType: 'INT', semanticType: 'integer' },
]
const rows = [[1, 7, 'a', 5], [2, null, 'b', 6], [3, 7, 'c', 6]]
const conn = { id: '1~n~x', engine: 'mysql', label: 'pxc-1', transport: 'network' }
const tab = { key: 'q1', title: 'orders', connectionId: conn.id, database: 'shop', limit: 3, object: { ref, detail }, mongo: {}, trail: [], sql: '' }
const set = { statement: 'SELECT * FROM `shop`.`orders` LIMIT 3', columns: cols, rows, rowCount: 3 }
const props = { conn, index: 0, only: true, detail, patch: noop, onRun: noop, onOpenValue: noop, onEditRow: noop, ensureSession: noop, say: noop }
const show = (t = {}, s = {}, p = {}) => {
  const st = { ...set, ...s }
  return renderToString(<ResultSet {...props} {...p} tab={{ ...tab, ...t }} set={st} res={{ sets: [st], limit: 3 }} />)
}

export const checks = [
  ['results: vertical text is the mysql client\u2019s, character for character', () => { eq(mysqlVertical(myCols, myRows), MYSQL, 'mysql'); return 'same' }],
  ['results: vertical text is psql\u2019s, character for character', () => {
    eq(psqlExpanded(pgCols, pgRows), PSQL, 'psql')
    // A short record keeps the bracket whole, a long column name moves the +.
    eq(psqlExpanded([{ name: 'a', semanticType: 'integer' }, { name: 'verylongcolumnname_here', semanticType: 'integer' }], [[1, 2]]),
      '-[ RECORD 1 ]-----------+--\na                       | 1\nverylongcolumnname_here | 2\n\n', 'a long name')
    eq(psqlExpanded([{ name: 'id', semanticType: 'integer' }], [[1]]), '-[ RECORD 1 ]\nid | 1\n\n', 'a short record')
    return 'same'
  }],
  ['results: \\G, \\gx and \\x come off, and nothing moves', () => {
    for (const [e, sql, want, v] of [
      ['mysql', 'SELECT 1\\G', 'SELECT 1; ', true], ['mysql', "SELECT '\\G', `\\G` -- \\G", "SELECT '\\G', `\\G` -- \\G", false],
      ['mysql', 'SELECT 1\\g', 'SELECT 1; ', false], ['mysql', 'SELECT 1\\G\nSELECT 2', 'SELECT 1; \nSELECT 2', true],
      ['postgres', 'SELECT 1 \\gx', 'SELECT 1 ;  ', true], ['postgres', '\\x\nSELECT 1', '; \nSELECT 1', true],
      ['postgres', "SELECT '\\x00', $a$ \\gx $a$", "SELECT '\\x00', $a$ \\gx $a$", false], ['postgres', 'SELECT 1\\G', 'SELECT 1\\G', false],
      ['valkey', 'GET a\\G', 'GET a\\G', false],
    ]) {
      const got = stripVertical(sql, e)
      eq(got, { sql: want, vertical: v }, sql)
      if (got.sql.length !== sql.length) throw new Error(`the text moved: ${sql}`)
    }
    eq(statementAt('SELECT 1\\G\nSELECT 2;', 14), 'SELECT 2', 'the statement at the caret')
    eq(statementAt('SELECT 1\\G\nSELECT 2;', 2), 'SELECT 1\\G', 'its terminator stays on it')
    return 'ok'
  }],
  ['results: the copy forms', () => {
    const c = { engine: 'mysql', table: 'orders', columns: cols, rows: [[1, null, "it's a \\ | b\n2", 5], [1, 2, '', 5]], at: 0 }
    const f = Object.fromEntries(FORMATS.map((x) => [x.id, x.make(c)]))
    eq(f.insert, "INSERT INTO `orders` (`id`, `customer_id`, `note`, `total`) VALUES\n(1, NULL, 'it''s a \\\\ | b\n2', 5),\n(1, 2, '', 5);\n", 'insert')
    eq(f.in, '(1)', 'in')
    eq(f.markdown.split('\n')[2], "| 1 | NULL | it's a \\\\ \\| b<br>2 | 5 |", 'markdown')
    eq(f.tsv.split('\n')[1], "1\t\tit's a \\ | b 2\t5", 'tsv')
    has(f.csv, '1,,"it\'s a')
    eq(JSON.parse(f.json)[0].customer_id, null, 'json')
    eq(clientText(true, pgCols[3], 'postgres'), 't', 'a psql boolean')
    return FORMATS.length
  }],
  ['results: one row opens vertically, and the choice is the tab\u2019s', () => {
    eq(autoMode({ columns: cols, rows: [rows[0]] }), 'records', 'one row')
    eq(autoMode({ columns: cols.slice(0, 1), rows: [[5]] }), 'grid', 'one number')
    eq(autoMode({ columns: cols, rows }), 'grid', 'three rows')
    has(show({}, { rows: [rows[0]] }), 'Row 1', 'aria-label="Records.')
    has(show({ vertical: true }), 'aria-label="Records.', 'Row 3')
    if (show({ rowsView: 'grid' }, { rows: [rows[0]] }).includes('aria-label="Records.')) throw new Error('the grid was asked for')
    has(show({ rowsView: 'transposed' }), 'columns differ', 'note: the values differ')
    return 'ok'
  }],
  ['results: JSON is a tree and a geometry a drawing in Records', () => {
    const g = bin('000000000101000000000000000000f03f0000000000000040')
    eq(readGeometry(g).text, 'POINT(1 2)', 'a MySQL point')
    eq(readGeometry('0101000020E6100000000000000000F03F0000000000000040').srid, 4326, 'a PostGIS point')
    if (readGeometry(bin('00000000019900000000')) || readGeometry('abc')) throw new Error('nonsense was read as a shape')
    has(renderToString(<DbxGrid mode="records" onMode={noop} engine="mysql" columns={[{ name: 'j', semanticType: 'json' }, { name: 'g', databaseType: 'GEOMETRY', semanticType: 'string' }]} rows={[['{"deep":{"x":1}}', g]]} />), 'deep', 'POINT(1 2)', '<circle')
    has(renderToString(<ValueViewer open={{ value: '2026-01-02T00:00:00.000Z', col: myCols[1], engine: 'mysql' }} onClose={noop} />), '>2026-01-02<')
    return 'ok'
  }],
  ['results: sizes and durations only where the name says the unit', () => {
    eq(unitHint({ name: 'index_bytes', semanticType: 'integer' }, 1288490189), '1.2 GiB', 'bytes')
    eq(unitHint({ name: 'uptime_seconds', semanticType: 'integer' }, 93784), '1d 2h', 'seconds')
    eq(unitHint({ name: 'length', semanticType: 'integer' }, 99999), '', 'a bare length')
    return 'ok'
  }],
  ['results: a row is a row of the table only when the statement says so', () => {
    for (const q of ['SELECT * FROM orders', 'select * from `shop`.`orders`\nWHERE id > 1 ORDER BY id LIMIT 3;', 'SELECT * FROM shop.orders LIMIT 3']) if (!readsTable(q, ref, 'mysql')) throw new Error(`refused: ${q}`)
    for (const q of ['SELECT * FROM orders, customer', 'SELECT * FROM orders o JOIN customer c', 'SELECT id FROM orders', 'SELECT * FROM other.orders', 'SELECT * FROM orders WHERE 1 UNION SELECT * FROM t', 'SELECT * FROM orders2']) if (readsTable(q, ref, 'mysql')) throw new Error(`accepted: ${q}`)
    has(show(), 'Go to the row of customer with id 7', 'Paste rows', 'Next 3 rows', 'of about 120,000', '>Count<')
    const join = show({}, { statement: 'SELECT * FROM orders o JOIN customer c ON c.id = o.customer_id' })
    if (join.includes('Paste rows') || join.includes('Go to the row')) throw new Error('a join was taken for the table')
    has(join, 'not rows of')
    return 'ok'
  }],
  ['results: the server\u2019s sort and filter are written as a statement', () => {
    const s = { ref, where: [{ name: 'note', op: 'like', text: "50%'" }, { name: 'id', op: '=', lit: '7' }], order: [{ name: 'id', dir: 'desc' }] }
    eq(shapeSQL('mysql', s, { limit: 10, offset: 20 }), "SELECT * FROM `shop`.`orders`\nWHERE `note` LIKE '%50\\\\%''%' AND `id` = 7\nORDER BY `id` DESC\nLIMIT 10 OFFSET 20", 'a table')
    eq(shapeSQL('postgres', { sql: 'SELECT 1 AS a;', where: [], order: [{ name: 'a', dir: 'asc' }] }), 'SELECT * FROM (\nSELECT 1 AS a\n) AS dbx_rows\nORDER BY "a"', 'a statement')
    eq(shapeOf(tab, set, 'mysql', ref).ref, ref, 'the table browsed')
    if (shapeOf(tab, { statement: 'SHOW TABLES' }, 'mysql', null)) throw new Error('SHOW cannot be wrapped')
    has(show({ shape: { sql: set.statement, shape: s } }), 'On the server', 'note contains', 'order by id desc')
    return 'ok'
  }],
  ['results: edits are staged, counted, and undone by typing the old value', () => {
    const id = rowIdentity(detail, cols, rows[0], 'mysql')
    eq(id, { id: '1' }, 'the key')
    if (rowIdentity({ ...detail, primaryKey: [] }, cols, rows[0], 'mysql')) throw new Error('no key, no identity')
    let l = stageCell([], id, 'note', 'z', 'a')
    l = stageCell(l, id, 'customer_id', null, '7')
    eq(l.length, 1, 'one row')
    has(show({ staged: { table: '`shop`.`orders`', list: l } }), '1 row staged', '1 edited', 'bg-warning/20', 'Was a')
    l = stageCell(stageCell(l, id, 'note', 'a', 'a'), id, 'customer_id', '7', '7')
    eq(l, [], 'back to nothing')
    l = stageInsert(stageDelete(stageCell([], id, 'note', 'z', 'a'), id), { id: '9' })
    eq(stageCounts(l), '1 new, 1 deleted', 'a delete replaces an edit')
    eq(stageDelete(l, id).length, 1, 'kept again')
    if (identityKey(id) !== l[0].key) throw new Error('the key names the row')
    const other = show({ staged: { table: '`shop`.`other`', list: l } })
    if (other.includes('Review and apply')) throw new Error('another table\u2019s edits were shown')
    return 'ok'
  }],
  ['results: rows pasted from a spreadsheet', () => {
    const c = detail.columns.slice(0, 3)
    eq(pastedRows('id\tNote\n1\t"two\nlines"\n2\tNULL\n3\t', c).rows, [{ id: '1', note: 'two\nlines' }, { id: '2', note: null }, { id: '3' }], 'with names')
    eq(pastedRows('1\t7\tx', c).rows, [{ id: '1', customer_id: '7', note: 'x' }], 'without')
    has(pastedRows('1\t2\t3\t4', c).error, 'Row 1 has 4 values for 3 columns')
    has(renderToString(<PasteDialog detail={detail} skip={computed(detail, 'mysql')} initial={'1\t2'} onClose={noop} onAdd={noop} />), 'in the order of the table', 'id, customer_id, note<')
    return 'ok'
  }],
  ['results: ranges and two results compared', () => {
    eq(rangeStats([{ v: 1, col: cols[0] }, { v: null, col: cols[0] }, { v: 5, col: cols[0] }, { v: 'x', col: cols[2] }]), { count: 4, nulls: 1, nums: 2, sum: 6, avg: 3 }, 'range')
    const b = { columns: [cols[2], cols[0]], rows: [['a', 1], ['B', 2], ['d', 4]] }
    const d = compareResults({ columns: cols, rows }, b, ['id'], 'mysql')
    eq([d.same, d.changed.length, d.changed[0].cells, d.onlyA, d.onlyB, d.unshared], [1, 1, [{ name: 'note', a: 'b', b: 'B' }], [['3']], [['4']], ['customer_id', 'total']], 'compared')
    has(renderToString(<CompareDialog a={{ columns: cols, rows, truncated: true }} b={b} engine="mysql" detail={detail} onClose={noop} />), 'Only in the pinned result', 'may only not have been read')
    has(show({ pinned: { set, title: 'before' } }), 'Compare', 'Unpin')
    return 'ok'
  }],
  ['results: the dialogs and the trail', () => {
    const list = stageDelete([], { id: '1' })
    has(renderToString(<ReviewDialog tab={tab} conn={conn} st={{ staged: list, kind: 'sql', refTo: ref, setStaged: noop }} onClose={noop} initial={{ statements: ['DELETE FROM t WHERE id = 1'], error: { message: 'change 1 found no row' }, failed: 1, tried: true }} />), 'Nothing was written.', 'DELETE FROM t', 'found no row')
    has(renderToString(<ReferencesDialog tab={tab} engine="mysql" refTo={ref} set={set} row={rows[0]} onClose={noop} onOpen={noop} initial={{ references: [{ name: 'a', schema: 'shop', table: 'line', columns: ['order_id'], refColumns: ['id'], count: 1000, more: true }, { name: 'b', schema: 'x', table: 'big', columns: ['o'], refColumns: ['id'], error: 'not counted in 5 seconds: the column may have no index' }] }} />), '1,000 or more rows', '>x.big<', 'not counted')
    const ex = renderToString(<ExportDialog tab={tab} conn={conn} engine="mysql" set={set} shape={{ ref, where: [], order: [] }} detail={detail} onClose={noop} initial={{ id: 'x', state: 'failed', rows: 12000, bytes: 2048, error: 'gone' }} />)
    has(ex, '12,000 rows, 2.0 KiB', 'The file is not complete.')
    if (ex.includes('LIMIT')) throw new Error('a full export has no limit')
    has(renderToString(<SummaryDialog tab={tab} engine="mysql" set={set} i={0} shape={{ ref, where: [], order: [] }} onClose={noop} />), 'COUNT(DISTINCT `id`)', 'Histogram')
    has(show({ trail: [{ label: 'customer (id = 7)' }] }), 'Back to customer', 'orders')
    has(renderToString(<RowForm state={{ mode: 'update', tab, conn, detail, row: rows[0], columns: cols, stage: noop }} onClose={noop} />), 'Stage the changes')
    return 'ok'
  }],
  ['results: what ran before a failure is shown under it', () => {
    const sets = [set, { statement: 'UPDATE t SET a = 1', affectedRows: 4 }]
    const t = { ...tab, view: 'results' }
    const body = (res) => renderToString(<ResultBody {...props} tab={{ ...t, result: res }} res={res} sets={res.sets} primary={res.sets[0]} />)
    has(body({ sets, error: { engine: 'mysql', message: 'no such table' } }), 'no such table', 'The 2 statements before it ran', '2 of 2', 'UPDATE t SET a = 1', '4 rows affected', 'Filter the rows here')
    if (body({ sets: [], error: { engine: 'mysql', message: 'no' } }).includes('before it ran')) throw new Error('nothing ran before it')
    return 'ok'
  }],
  ['results: nothing fails on an empty or an odd result', () => {
    for (const m of ['grid', 'records', 'transposed']) {
      show({ rowsView: m }, { rows: [] })
      renderToString(<DbxGrid mode={m} onMode={noop} columns={[{ name: 'a' }, { name: 'a' }]} rows={[[null, bin('01')], [{ x: 1 }, 2]]} />)
    }
    renderToString(<ResultSet {...props} conn={{ ...conn, engine: 'mongodb' }} detail={{ editable: true }} tab={{ ...tab, mongo: { operation: 'find', collection: 'c' } }} set={{ columns: cols, rows, documents: [], truncated: true }} res={{ sets: [] }} />)
    return 'ok'
  }],
]
