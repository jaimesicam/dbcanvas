// Operator debugger: values. Checks run by render.jsx. The cluster is the lab's odpxc (PXC operator 1.20.0).
import { renderToString } from 'react-dom/server'
import ValuesPane, { StaleLine, foundText } from '../src/pages/opdebug/ValuesPane.jsx'
import ValueRow, { EditBox, RowsTable, ValueMenu, ValueTree } from '../src/pages/opdebug/ValueRow.jsx'
import YamlView, { YamlText } from '../src/pages/opdebug/YamlView.jsx'
import ClusterDiff, { DiffResult } from '../src/pages/opdebug/ClusterDiff.jsx'
import Watches, { callGate, errWords } from '../src/pages/opdebug/Watches.jsx'
import * as V from '../src/lib/opdValues.js'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1800)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1800)}`) }
const same = (a, b) => { const [x, y] = [a, b].map((v) => JSON.stringify(v, (k, z) => (typeof z === 'bigint' ? `${z}n` : z))); if (x !== y) throw new Error(`got ${x}, want ${y}`) }

const OBJ = { apiVersion: 'pxc.percona.com/v1', kind: 'PerconaXtraDBCluster', ns: 'default', name: 'odpxc', rv: '48237' }
const cr = { name: 'cr', type: '*v1.PerconaXtraDBCluster', text: 'PerconaXtraDBCluster odpxc · ready', reader: 'object', expr: 'cr', ref: 11, object: OBJ }
const status = { name: 'Status', type: 'v1.PerconaXtraDBClusterStatus', text: '{…}', expr: 'cr.Status', ref: 12, changed: true }
const ready = { name: 'Ready', type: 'int32', text: '3', expr: 'cr.Status.Ready', edit: true, changed: true, was: '2' }
const conds = { name: 'Conditions', type: '[]v1.ClusterCondition', text: 'ready=True since 12:18:31', reader: 'conditions', expr: 'cr.Status.Conditions', ref: 13, rows: [['Type', 'Status', 'Since', 'Reason'], ['ready', 'True', '12:18:31', ''], ['initializing', 'False', '12:15:02', 'ErrorReconcile']] }
const pass = { name: 'rootPassword', type: 'string', text: '••••••••', raw: 'hunter2', secret: true, expr: 'rootPassword' }
const wait = { name: 'waitLimit', type: 'time.Duration', text: '1m30s', raw: '90000000000', reader: 'duration', expr: 'waitLimit', edit: true }
const roots = [{ id: 'args', label: 'Arguments', values: [cr, wait] }, { id: 'locals', label: 'Locals', values: [pass, { name: 'err', type: 'error', text: 'nil', nil: true }, { name: 'err', type: 'error', text: 'nil', shadowed: true }] }]
const [K, KS] = ['g:args\ncr', 'g:args\ncr\nStatus']
const kids = new Map([[K, { list: [status], more: 2 }], [KS, { list: [ready, conds], more: 0 }]])
const stop = { n: 3, at: Date.parse('2026-12-23T05:16:14Z'), frames: [{ i: 0, name: 'runtime.gopark' }, { i: 1, name: 'pxc.deploy', own: true, hasSource: true }] }
const ctx = { src: 'live:1/f', target: { operator: 'pxc' }, state: { status: 'stopped', stop }, driving: true, call: () => new Promise(() => {}) }

const checks = [
  ['the tree is a flat list the keys can walk', () => {
    const rows = V.treeRows(roots, { open: new Set([K, KS, `${KS}\nConditions`]), kids })
    same(rows.map((r) => `${r.type}:${r.depth}:${r.v?.name || r.label || ''}`), ['group:0:Arguments', 'value:0:cr', 'value:1:Status', 'value:2:Ready', 'value:2:Conditions', 'table:3:Conditions', 'more:1:cr', 'value:0:waitLimit', 'group:0:Locals', 'value:0:rootPassword', 'value:0:err', 'value:0:err'])
    same(rows[3].container, 12); same(new Set(rows.map((r) => r.key)).size, rows.length)
    same(V.toLoad(V.treeRows(roots, { open: new Set([K]) }), new Map()).map((r) => r.key), [K])
    same(V.treeRows(roots, { open: new Set([K]), kids: new Map([[K, { list: [], more: 0, err: 'gone' }]]) })[2].text, 'gone')
  }],
  ['changed shows the innermost, found by name and content, never by a secret', () => {
    same(V.changedRows(roots, kids).map((r) => r.path), ['cr.Status.Ready'])
    same(V.findLoaded(roots, kids, 'ready').map((r) => r.path), ['cr', 'cr.Status.Ready', 'cr.Status.Conditions'])
    same(V.findLoaded(roots, kids, 'hunter2'), []); same(V.findLoaded(roots, kids, 'rootpass').length, 1)
    same(V.objectsOf([...roots, { id: 'x', label: '', values: [{ ...cr, name: 'o', expr: 'o' }] }], kids).map((o) => o.expr), ['cr'])
  }],
  ['the frame, and where the values come from', () => {
    same(V.frameOf(stop), 1); same(V.frameOf(null), 0)
    const run = { status: 'running', stop: null }
    same(V.readingOf({ state: ctx.state }).kind, 'now'); same(V.readingOf({ state: ctx.state, stop: { n: 1 } }).kind, 'earlier')
    same(V.readingOf({ state: run, last: stop }), { kind: 'ran', stop }); same(V.readingOf({ state: run }).kind, 'none')
    has(html(<StaleLine kind="ran" stop={stop} />), 'The operator went on. These were read at'); has(html(<StaleLine kind="earlier" stop={stop} />), 'Stop 3, read at', 'cannot be changed'); same(html(<StaleLine kind="now" stop={stop} />), '')
  }],
  ['what is typed becomes a Go literal, or says why not', () => {
    const lit = (type, t, more) => { const r = V.goLiteral({ type, ...more }, t); return r.error ? `! ${r.error}` : r.literal }
    same(lit('string', 'a "b"\n'), '"a \\"b\\"\\n"'); same(lit('string', '"x"'), '"x"'); same(lit('v1.PodPhase', 'Running', { raw: '"Pending"' }), '"Running"')
    same(lit('int32', '2147483648'), '! int32 holds -2147483648 to 2147483647.'); same(lit('uint8', '-1'), '! uint8 holds 0 to 255.'); same(lit('int64', '7'), '7')
    same(lit('time.Duration', '1m30s'), '90000000000'); same(lit('time.Duration', '1.5s'), '1500000000'); has(lit('time.Duration', 'soon'), '! It is a time')
    same(lit('*int32', 'nil'), 'nil'); has(lit('*int32', '5'), '! It is nil'); has(lit('bool', 'yes'), '!'); same(lit('float64', '.5'), '.5')
    same(V.draftOf({ type: 'string', raw: '"a\\nb"' }), 'a\nb'); same(V.draftOf(wait), '1m30s')
    has(html(<EditBox v={wait} start="5s" />), 'Writes', '5000000000', 'nanoseconds', 'Write it (Enter)', 'Leave it as it is (Esc)')
    has(html(<EditBox v={ready} start="many" />), 'It is a whole number', 'disabled')
  }],
  ['a function call is told from a conversion', () => {
    same(['cr.Status.State()', 'len(list.Items)', 'list.Items[0].GetName()', '(*v1.Pod)(0xc000)', '[]byte(x)', 'string(b)', 'm["f()"]', 'pod.Name == "a"'].map(V.callIn), ['cr.Status.State', '', 'GetName', '', '', '', '', ''])
    has(callGate('f', false), 'Allow function calls in the session menu'); has(errWords('could not find symbol value for sfs'), 'There is no sfs in this function.')
  }],
  ['a row: changed, masked, edited, and what can be done with it', () => {
    const row = (v, more = {}) => html(<ValueRow r={{ key: 'k', depth: 0, v, path: v.expr || v.name, container: 12, can: V.hasKids(v) }} ctx={ctx} live active {...more} />)
    has(row(ready), 'Ready', 'was', '>2<', 'data-changed="1"', 'Change it (Enter)', 'More for Ready')
    const s = row(pass); has(s, '••••••••', 'Reveal', 'session log'); not(s, 'hunter2', 'Change it')
    V.noteEdit('live:1/f|3', 'cr.Status.Ready', '2'); const undo = { ctx: { ...ctx, state: { ...ctx.state, canUndo: true } } }
    has(row(ready, undo), 'edited, it was 2', 'Writes the old value back')
    V.noteEdit('live:1/f|3', 'waitLimit', '1'); has(row(ready, undo), 'edited, it was 2'); not(row(ready, undo), 'Writes the old value back')
    V.noteUndo(); V.noteUndo(); not(row(ready, undo), 'edited'); not(row({ ...pass, ref: 9 }), 'aria-expanded')
    not(row(ready, { ctx: { ...ctx, driving: false } }), 'Change it (Enter)'); not(row(ready, { live: false }), 'Change it (Enter)')
    has(row({ name: 's', type: 'string', text: 'x'.repeat(400) }), 'show all')
    const m = html(<ValueMenu v={cr} name="cr" live act={{ copy () {}, watch () {}, compare () {}, yaml () {} }} pick={(f) => f} />)
    has(m, 'Watch this value', 'Stop when it changes', 'Compare with the cluster', 'Read as YAML', 'Copy as a Go literal', 'Copy as JSON', 'Copy as YAML')
    has(html(<ValueMenu v={{ ...ready, expr: '' }} name="~r0" live={false} act={{ copy () {}, watch () {} }} pick={(f) => f} />), 'Only while the operator is stopped here.', 'it has no name')
  }],
  ['the tree, the table of conditions, the empty panes', () => {
    const tree = { rowsOf: () => V.treeRows(roots, { open: new Set([K, KS, `${KS}\nConditions`]), kids }), want () {}, asGo: new Set(), toggle () {} }
    const s = html(<ValueTree ctx={ctx} roots={roots} live tree={tree} label="Values" />)
    has(s, 'role="tree"', 'aria-expanded="true"', 'PerconaXtraDBCluster odpxc · ready', '<table', 'ErrorReconcile', 'Show more (2 not read yet)'); same((s.match(/tabindex="0"/gi) || []).length > 0, true)
    has(html(<RowsTable rows={conds.rows} name="c" />), 'scope="col"'); html(<RowsTable />)
    has(html(<ValuesPane ctx={ctx} />), 'Tree', 'YAML', 'Changed', 'Reading…', 'Name or content')
    has(html(<ValuesPane ctx={{ state: { status: 'running' } }} />), 'appear here when it stops'); html(<ValuesPane />)
    has(foundText({ n: 1, live: false }), 'read at that stop'); has(foundText({ n: 2, live: true, search: { busy: true } }), 'looking deeper')
  }],
  ['YAML: keys, managedFields, what changed since the last time', () => {
    const y = 'metadata:\n  name: odpxc\n  managedFields:\n  - manager: percona\n    operation: Update\n  uid: a\nstatus:\n  ready: 3\n'
    const f = V.foldManaged(V.yamlLines(y)); same([f.hidden, f.lines.length], [3, 5])
    same([...V.newLines(y.replace('ready: 3', 'ready: 2'), y)], [7]); same([...V.newLines('a\nb\nc', 'a\nx\nb\nc\ny')], [1, 4]); same(V.newLines('', y).size, 0)
    const s = html(<YamlText text={y} was={y.replace('ready: 3', 'ready: 2')} onAll={() => {}} />); has(s, 'odpxc', 'managedFields left out (3 lines)', 'changed: '); not(s, 'percona')
    same((s.match(/data-changed/g) || []).length, 1)
    has(html(<YamlView ctx={ctx} objects={[cr]} live stamp="s" />), 'cr: PerconaXtraDBCluster default/odpxc', 'Reading…'); has(html(<YamlView />), 'No Kubernetes object')
  }],
  ['against the cluster: the sentence, both ages, the diff', () => {
    const yaml = (rv, at) => `metadata:\n  managedFields:\n  - manager: k3s\n    time: "2026-12-23T05:15:00Z"\n  - manager: x\n    time: "2026-12-23T${at}Z"\n  resourceVersion: "${rv}"\n`
    const s = html(<DiffResult r={{ at: stop.at, says: "The operator's copy is 4 s old: it still counts odpxc-pxc-2 as ready.", inMemory: yaml('48237', '05:16:10'), live: yaml('48244', '05:16:13'), diff: [{ op: '@', text: 'status' }, { op: ' ', text: 'status:' }, { op: '-', text: '  readyReplicas: 3' }, { op: '+', text: '  readyReplicas: 2' }] }} />)
    has(s, 'still counts odpxc-pxc-2', 'last changed 4 s ago, version 48237', 'last changed 1 s ago, version 48244', 'in memory: ', 'in the cluster: ', 'data-op="-"')
    has(html(<DiffResult r={{ diff: [] }} />), 'holds what is in the cluster now'); same(V.sideOf('a: 1', 1), { rv: '', ms: -1 })
    has(html(<ClusterDiff ctx={ctx} value={cr} objects={[cr]} />), 'In memory against the cluster', 'Asking the API server', 'Show it in States'); same(html(<ClusterDiff />), '')
    same([0, 4000, 65000, 3600000 * 2 + 300000].map(V.agoWords), ['under a second', '4 s', '1 min 5 s', '2 h 5 min'])
  }],
  ['watches are kept for each operator', () => {
    same([V.addWatch('t-pxc', ' cr.Status.Ready '), V.addWatch('t-pxc', 'cr.Status.Ready'), V.addWatch('t-pxc', 'cr.Status.State()')], [true, false, true])
    same(V.watchList('t-ps'), [])
    const s = html(<Watches ctx={{ ...ctx, target: { operator: 't-pxc' } }} />)
    has(s, 'cr.Status.Ready', 'Reading…', 'Allow function calls in the session menu first', 'Stop watching cr.Status.Ready'); not(s, 'type="checkbox"', 'idle')
    V.replaceWatch('t-pxc', 'cr.Status.Ready', 'cr.Name'); V.removeWatch('t-pxc', 'cr.Status.State()'); same(V.watchList('t-pxc'), ['cr.Name'])
    has(html(<Watches ctx={{ ...ctx, target: { operator: 't-pxc' }, state: { status: 'running' } }} />), 'Read at the next stop.'); has(html(<Watches />), 'Nothing is watched')
  }],
]
export default async function run(check) { for (const [name, f] of checks) check(`operator debugger values: ${name}`, () => { f(); return 'ok' }) }
