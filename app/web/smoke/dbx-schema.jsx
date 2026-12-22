// Render and logic checks for the Explorer's Schema page, its list of connections and its layout.
import { renderToString } from 'react-dom/server'
import { ConnectionTree, TabStrip } from '../src/pages/DatabaseExplorer.jsx'
import { SchemaPane } from '../src/components/dbx/SchemaPane.jsx'
import { PictureView, Scene, svgFile } from '../src/components/dbx/schema/Picture.jsx'
import { CompareResult, changedPart, scriptText } from '../src/components/dbx/schema/Compare.jsx'
import { FindPane, FindResults, groupHits, openRef, scopeConns } from '../src/components/dbx/schema/Find.jsx'
import { arrange, isEntry, liveRoleOf, roleText, tabEdge } from '../src/components/dbx/schema/connections.js'
import { layoutSchema, mermaid, neighbourhood } from '../src/components/dbx/schema/layout.js'
import { LAYOUT, readLayout } from '../src/components/dbx/schema/useLayout.js'

const noop = () => {}
const text = (el) => renderToString(el).replace(/<!--.*?-->/g, '')
const must = (ok, why) => { if (!ok) throw new Error(why) }

const col = (name, type = 'int', p = {}) => ({ name, type, ...p })
const table = (id, cols, p = {}) => ({ id, name: id, kind: 'table', rows: 10, bytes: 4096, columns: cols, ...p })
const ref = (from, c, to, p = {}) => ({ name: `${from}_${c}`, from, columns: [c], to, refColumns: ['id'], ...p })
const cat = {
  engine: 'mysql', database: 'shop', total: 5, notes: [],
  tables: [
    table('customer', [col('id', 'int', { pk: true }), col('email', "enum('a','b')"), col('boss_id', 'int', { nullable: true })]),
    table('orders', [col('id', 'bigint', { pk: true }), col('customer_id')]),
    table('line', [col('id', 'int', { pk: true }), col('order_id'), col('customer_id', 'int', { nullable: true })]),
    table('loop_a', [col('id', 'int', { pk: true }), col('b_id')]),
    table('settings', [col('id', 'int', { pk: true })]),
  ],
  refs: [ref('orders', 'customer_id', 'customer', { onDelete: 'CASCADE' }), ref('line', 'order_id', 'orders'), ref('line', 'customer_id', 'customer', { one: true }), ref('customer', 'boss_id', 'customer')],
}
const overlaps = (l) => l.nodes.some((a) => l.nodes.some((b) => a !== b && a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h))

const conn = (label, p = {}) => ({ id: `1~n~${label}`, stackId: 1, stackName: 'lab', nodeId: label, label, engine: 'mysql', kind: 'pxc', role: 'member', transport: 'network', capabilities: {}, ...p })
const list = [
  conn('proxy · write port', { id: '1~hap~p~write', kind: 'haproxy-write', role: 'primary', preferred: true }),
  conn('proxy · read port', { id: '1~hap~p~read', kind: 'haproxy-read', role: 'replica' }),
  conn('pxc · pxc-1'), conn('pxc · pxc-2'),
  conn('ps-1', { kind: 'ps', role: 'primary', preferred: true }),
]

const diff = {
  left: { connection: 'a', engine: 'mysql', version: '8.0', database: 'l' }, right: { connection: 'b', engine: 'mysql', version: '8.4', database: 'r' },
  same: { table: 3 }, notes: ['A note.'],
  diffs: [
    { kind: 'table', name: 'customer', state: 'differs', items: [{ kind: 'column', name: 'email', state: 'differs', left: '`email` varchar(80)', right: '`email` varchar(60)' }] },
    { kind: 'view', name: 'v', state: 'differs', left: 'SELECT 1\nFROM a', right: 'SELECT 2\nFROM a' },
    { kind: 'table', name: 'gone', state: 'right', right: 'CREATE TABLE gone' },
  ],
  toRight: [{ object: 'gone', sql: 'DROP TABLE `gone`;', loses: 'the table and its rows' }], toLeft: [],
}

export const checks = [
  ['schema picture: a layout has no overlap, and a referenced table is left of what references it', () => {
    const l = layoutSchema(cat.tables, cat.refs)
    const at = Object.fromEntries(l.nodes.map((n) => [n.id, n]))
    must(at.customer.x < at.orders.x && at.orders.x < at.line.x, 'the order of the columns')
    must(!overlaps(l), 'tables overlap')
    must(l.edges.length === 4 && l.edges.every((e) => e.path && !e.path.includes('NaN')), 'an edge has no path')
    must(at.settings.y > at.customer.y + at.customer.h, 'a table without references stands apart')
  }],
  ['schema picture: circles, several references and a wide star are laid out', () => {
    const t = Array.from({ length: 120 }, (_, i) => table(`t${i}`, [col('id'), col('x')]))
    const r = [...t.slice(1).map((x) => ref(x.id, 'x', 't0')), ref('t0', 'x', 't1'), ref('t5', 'id', 't6'), ref('t6', 'id', 't5'), ref('t5', 'x', 't6')]
    const l = layoutSchema(t, r)
    must(!overlaps(l), 'tables overlap')
    must(l.edges.length === r.length && !JSON.stringify(l.edges.map((e) => e.points)).includes('null'), 'an edge is lost')
    must(new Set(l.nodes.map((n) => n.x)).size > 5, 'a hundred tables stand in one column')
    must(layoutSchema([], []).nodes.length === 0, 'an empty database')
  }],
  ['schema picture: a neighbourhood goes both ways, step by step', () => {
    must([...neighbourhood('orders', cat.refs, 1)].sort().join() === 'customer,line,orders', 'one step')
    must(neighbourhood('settings', cat.refs, 3).size === 1, 'no references')
  }],
  ['schema picture: the Mermaid text names keys and says a guess is one', () => {
    const m = mermaid(cat.tables, [...cat.refs, ref('settings', 'x', 'customer', { guess: true })])
    must(m.startsWith('erDiagram\n'), 'not an erDiagram')
    must(m.includes('"customer" ||--o{ "orders" : "customer_id"'), m)
    must(m.includes('"customer" |o--o| "line"'), 'an optional one to one')
    must(m.includes('(guess)') && m.includes('..o{'), 'a guess')
    must(!mermaid(cat.tables, [], 'all').includes("enum('"), 'a type that Mermaid cannot read')
  }],
  ['schema picture: it renders, with its tables, sizes and what is not shown', () => {
    const h = text(<PictureView cat={{ ...cat, total: 900 }} onOpen={noop} onRefresh={noop} onAround={noop} />)
    for (const w of ['customer', '~10 rows', '4.0 KiB', 'of 900 tables', 'then the largest', 'Copy as text']) must(h.includes(w), `missing: ${w}`)
    const g = text(<PictureView cat={{ ...cat, engine: 'mongodb', refs: [ref('orders', 'customer_id', 'customer', { guess: true, why: 'the name' })] }} onOpen={noop} onRefresh={noop} />)
    must(g.includes('guessed references') && g.includes('stroke-dasharray'), 'a guess must look like one')
  }],
  ['schema picture: the saved file has colours in place of variables', () => {
    const lay = layoutSchema(cat.tables, cat.refs)
    const f = svgFile(text(<svg><Scene lay={lay} sel="orders" near={null} onSelect={noop} onOpen={noop} onFocus={noop} /></svg>), lay, (v) => (v === '--bg' ? '#fff' : ''))
    must(f.startsWith('<svg xmlns=') && f.includes('fill="#fff"') && !f.includes('var(--') && !f.includes('opacity="0.25"') && !f.includes('tabindex'), f.slice(0, 200))
  }],
  ['schema page: every view renders, with and without a connection', () => {
    must(text(<SchemaPane conn={null} conns={[]} tab={{}} openObject={noop} say={noop} />).includes('Pick a connection'), 'no connection')
    const h = text(<SchemaPane conn={list[4]} conns={list} tab={{ database: 'shop' }} openObject={noop} say={noop} />)
    for (const w of ['Picture', 'Notes', 'Users', 'Compare', 'Find']) must(h.includes(w), `missing: ${w}`)
    must(text(<SchemaPane conn={conn('v', { engine: 'valkey' })} conns={list} tab={{}} openObject={noop} say={noop} />).includes('No picture'), 'Valkey')
  }],
  ['schema compare: differences, the script and what it loses', () => {
    const h = text(<CompareResult res={diff} />)
    for (const w of ['Differences (3)', 'Only on the right', 'customer', '3 tables', 'A note.']) must(h.includes(w), `missing: ${w}`)
    must(changedPart('varchar(80) x', 'varchar(60) x')[0][1] === '80', 'the changed part')
    const s = scriptText(diff, 'toRight', 'mysql')
    must(s.includes('-- Run on b · r') && s.includes('-- This loses the table and its rows.\nDROP TABLE'), s)
    must(text(<CompareResult res={{ ...diff, diffs: [] }} />).includes('No difference found'), 'nothing differs')
  }],
  ['find: what a hit opens, and where a search looks', () => {
    must(openRef({ kind: 'column', table: 't', name: 'c', database: 'd' }).name === 't', 'a column opens its table')
    must(openRef({ kind: 'function', name: 'f', database: 'd' }) === null, 'a routine is read in place')
    must(scopeConns('one', list[0], list).length === 1 && scopeConns('entry', null, list).length === 3, 'scopes')
    must(groupHits([{ kind: 'field' }, { kind: 'table' }]).map((g) => g.id).join() === 'tables,columns', 'groups')
    must(text(<FindPane conn={list[0]} conns={list} openObject={noop} />).includes('Every entry point (3)'), 'the scope list')
    const h = text(<FindResults open={noop} got={{ term: 'cust', list: [
      { conn: list[0], state: 'done', hits: [{ kind: 'view', database: 'd', name: 'v', line: 2, text: 'from customer', code: 'a\nfrom customer' }], notes: [] },
      { conn: list[2], state: 'failed', error: 'no route' }, { conn: list[3], state: 'done', hits: [], notes: [] }] }} />)
    for (const w of ['1 found', 'Show code', '<mark', 'Could not search: no route', 'Nothing on pxc · pxc-2']) must(h.includes(w), `missing: ${w}`)
  }],
  ['connections: entry points first, then the members of a cluster, then the rest', () => {
    must(arrange(list).map((s) => `${s.label}:${s.conns.length}`).join() === 'Entry points:2,Members of pxc:2,Servers:1', JSON.stringify(arrange(list).map((s) => s.label)))
    must(arrange([list[4]])[0].label === '', 'one server needs no heading')
    must(!isEntry(conn('pmm', { preferred: true, policy: 'pmm-internal' })), 'PMM is no entry point')
    const h = text(<ConnectionTree gen={0} stacks={[{ stackId: 1, stackName: 'lab', connections: 5, groups: [{ name: 'MySQL', engine: 'mysql', connections: list }] }]}
      roles={{ 1: { 'pxc · pxc-2': { role: { role: 'replica', access: 'ro', lagSec: 12.4 } } } }} onPickConnection={noop} onOpenObject={noop} onNewQuery={noop} />)
    must(h.indexOf('Entry points') < h.indexOf('Members of pxc') && h.includes('replica · 12 s behind') && h.includes('writes ★'), h.slice(0, 600))
  }],
  ['connections: a role is the server\'s when it is known, and says when it is not', () => {
    must(roleText(list[2], null).title.includes('From the design'), 'the design')
    must(roleText(list[2], { role: 'primary', access: 'rw' }).text === 'primary', 'live')
    must(roleText(list[2], { down: true }).text === 'not answering', 'down')
    must(liveRoleOf(list[0], { 1: { [list[0].nodeId]: { role: { role: 'x' } } } }) === null, 'a proxy has no database role')
  }],
  ['tabs: the edge says entry point, writer, reader or armed', () => {
    const e = (t, c, l) => (tabEdge(t, c, l) || { text: '' }).text
    must(e({}, list[0]).startsWith('An entry point'), 'entry')
    must(e({}, list[2], { role: 'primary', access: 'rw' }).startsWith('A writer'), 'writer')
    must(e({}, list[2], { role: 'replica', access: 'ro' }).startsWith('A reader'), 'reader')
    must(e({ armed: true }, { ...list[4], policy: 'p', unlockable: true }).includes('armed'), 'armed')
    must(tabEdge({}, null) === null && tabEdge({}, list[2]) === null, 'unknown has no edge')
    must(text(<TabStrip tabs={[{ key: 'a', title: 'Query 1', connectionId: list[0].id }]} active="a" conns={list} setActive={noop} onClose={noop} onNew={noop} />).includes('proxy · write port'), 'a tab names its connection')
  }],
  ['layout: what was kept is read within its limits', () => {
    must(JSON.stringify(readLayout('nonsense')) === JSON.stringify(LAYOUT), 'nonsense')
    const l = readLayout('{"treeW":9000,"beside":true,"editorH":"x"}')
    must(l.treeW === 620 && l.beside && l.editorH === LAYOUT.editorH, JSON.stringify(l))
  }],
]
