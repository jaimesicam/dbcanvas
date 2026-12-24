// Operator Summary: objects, files, the drawer and the search. ops-find.json is what the server answers for
// testdata/cluster-dump.tar.gz (a PXC cluster with a member that finds no room, two pods that crash and one
// whose image cannot be pulled), shortened.
import { renderToString } from 'react-dom/server'
import data from './ops-find.json'
import * as F from '../src/lib/opsFind.js'
import { fmtDate, fmtDateTime, fmtShort, fmtTime, timeHover } from '../src/lib/time.js'
import { DrawerBody } from '../src/pages/opsum/Drawer.jsx'
import FileDrawer, { FileView } from '../src/pages/opsum/FileDrawer.jsx'
import FileLines from '../src/pages/opsum/FileLines.jsx'
import { FilesView } from '../src/pages/opsum/FilesTab.jsx'
import { ObjectView } from '../src/pages/opsum/ObjectDrawer.jsx'
import { ObjectsView } from '../src/pages/opsum/ObjectsTab.jsx'
import Search, { Results, stopsOf } from '../src/pages/opsum/Search.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const same = (got, want, what = '') => { if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(`${what} ${JSON.stringify(got)}, want ${JSON.stringify(want)}`) }
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing ${x}`); return s }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`should not say ${x}`); return s }
const noop = () => {}
const AT = data.objects.at
const ctx = { src: 'dump:1', cluster: 'all', reads: 0, api: { get: async () => ({}), url: (n, p) => n + JSON.stringify(p || {}) }, filters: {}, matches: () => true, openObject: noop, openFile: noop, openProblem: noop, openStates: noop, openTime: noop, setFilter: noop, copy: noop, notify: noop,
  fmt: { dateTime: fmtDateTime, time: fmtTime, short: fmtShort, date: fmtDate, hover: timeHover, inZone: (t) => t, ago: () => 'before the capture' } }
const pod = (name, more) => ({ obj: { kind: 'Pod', ns: 'a', name }, state: '1/1 Running', tone: 'good', fold: true, ...more })

const checks = [
  ['rows are filtered, grouped and sorted', () => {
    const rows = [pod('p-10'), pod('p-2'), pod('p-3', { tone: 'bad', fold: false, severity: 'warning', problem: 'x', node: 'n1' }), pod('sys', { system: true }), pod('sys-bad', { system: true, fold: false, tone: 'bad', severity: 'critical', problem: 'y' })]
    const names = (l) => l.map((r) => r.obj.name)
    same(names(F.filterRows(rows)), ['p-10', 'p-2', 'p-3', 'sys-bad'], 'the system in trouble shows'); same(names(F.filterRows(rows, { system: true })).length, 5)
    same(names(F.filterRows(rows, { q: 'pod p-3 n1' })), ['p-3']); same(names(F.filterRows(rows, { matches: (o, s) => s === 'critical' })), ['sys-bad'])
    same(names(F.sortRows(rows, 'name')), ['p-2', 'p-3', 'p-10', 'sys', 'sys-bad']); same(names(F.sortRows(rows, 'problem')).slice(0, 2), ['sys-bad', 'p-3']); same(F.sortRows(rows, ''), rows)
    const g = F.groupRows(rows, 'kind'); same([g.length, g[0].label, g[0].rows.length, g[0].folded.length], [1, 'Pods', 2, 3]); same(F.groupRows(rows, 'node').map((x) => x.label), ['On no node', 'n1'])
    same(['StorageClass', 'NetworkPolicy', 'Pod', 'Gateway'].map(F.pluralKind), ['StorageClasses', 'NetworkPolicies', 'Pods', 'Gateways'])
    same([F.ageText(1000, 61000), F.ageText(1, 7200001), F.ageText(1, 864000001), F.ageText(0, 5)], ['60 s', '2 h', '10 days', '']); same(F.ageText(1, 7200001, true), '2 h or more')
  }],
  ['the table: what is wrong is there, what is healthy is a line', () => {
    const s = html(<ObjectsView ctx={ctx} data={data.objects} />)
    has(s, '>cluster1-pxc-2</button>', 'has too little free memory', 'crasher starts and then fails with exit code 1', 'with nothing wrong:', 'aria-sort="none"', 'Show the healthy ones', 'still on the old revision', 'Ages are counted to the capture')
    not(s, 'undefined', 'NaN', 'title="Pod demo-db/cluster1-haproxy-0')
    if (s.indexOf('>Pods <') > s.indexOf('ml-1 font-normal')) throw new Error('groups in trouble come first')
    has(html(<ObjectsView ctx={ctx} data={data.objects} start={{ q: 'haproxy' }} />), '>cluster1-haproxy-0</button>')
    has(html(<ObjectsView ctx={ctx} data={data.objects} start={{ by: 'image' }} />), 'registry.invalid.example/does-not-exist', 'cannot be pulled: ImagePullBackOff', '1 pod, 1 container')
    has(html(<ObjectsView ctx={ctx} data={{ ...data.objects, rows: data.objects.rows.map((r) => ({ ...r, fold: true, problem: '' })) }} />), 'nothing wrong with any of them')
    has(html(<ObjectsView ctx={{ ...ctx, matches: () => false }} data={data.objects} />), 'No object matches')
    has(html(<ObjectsView ctx={ctx} data={{ ...data.objects, rows: [pod('p', { fold: false, problem: 'T', problemId: 'p1', severity: 'critical', aside: true })] }} />), 'Critical', 'marked as expected')
    return s
  }],
  ['one object: its owners, why, what it uses, what is named and cannot be checked', () => {
    const s = html(<ObjectView ctx={ctx} v={data.pod} />)
    has(s, 'aria-label="Who owns it"', 'PerconaXtraDBCluster', '>cluster1-pxc</button>', 'Open in States', 'Narrow the page to this pod', 'old at the capture', 'role="tab"', '>YAML<', 'runs on', 'more are named', 'As its status says')
    not(s, 'undefined', 'cluster1-vault')
    has(html(<ObjectView ctx={ctx} v={data.crash} />), 'starts and then fails with exit code 1')
    has(html(<ObjectView ctx={{ ...ctx, filters: { pod: 'cluster1-pxc-0' } }} v={data.pod} />), 'Show the whole page again')
    const x = html(<ObjectView ctx={ctx} v={data.secret} />); has(x, 'does not list Secrets', 'Who names it', 'uses it'); not(x, 'Open in States', '>YAML<')
    has(html(<ObjectView ctx={ctx} v={{ ...data.pod, problems: [{ id: 'p', title: 'It is killed', severity: 'critical', main: true }], writers: [{ manager: 'kubectl-edit', time: '2026-12-22T05:10:00Z', fields: ['spec.x'] }], said: [{ id: 'g', level: 'ERROR', message: 'Reconciler error', count: 12, cite: { file: 'a', line: 3 } }], findings: [{ id: 'f', severity: 'warning', title: 'A finding', evidence: [{ file: 'b.yaml', line: 9 }] }] }} />), 'The problem it is part of', 'It is killed', '12 ×', 'b.yaml:9', 'kubectl-edit', '1 field')
    return s
  }],
  ['its events, oldest first, counted', () => {
    const s = html(<ObjectView ctx={ctx} v={data.crash} start="events" />)
    has(s, 'Oldest first', 'BackOff', 'times', 'In the file', 'On the timeline')
    return s
  }],
  ['its logs: the container asked for, the run before, why there is none', () => {
    const s = html(<ObjectView ctx={ctx} v={data.crash} want={{ container: 'crasher' }} />)
    has(s, 'aria-label="Whose log"', 'the run before', 'No line of it says that it is an error')
    has(html(<ObjectView ctx={ctx} v={{ ...data.crash, log: 1 }} start="logs" />), 'The collector keeps the log of the container that runs now', '--previous')
    has(html(<ObjectView ctx={ctx} v={data.pod} start="logs" />), `Opened at its last error, line ${F.n0(data.pod.logs[0].error)}`, 'every container into one file')
    return s
  }],
  ['the lines in view of a long file, with the file’s own numbers', () => {
    const f = data.file
    const page = new Map(f.rows.map((r) => [r.n, r]))
    F.keepPage(F.pageKey('dump:1', f.path, 0), page); F.keepPage(F.pageKey('dump:1', f.path, 1), page)
    const s = html(<FileLines ctx={ctx} path={f.path} last={100000} at={{ line: 400, n: 1 }} words={['wsrep']} />)
    has(s, 'data-line="400"', 'aria-current="true"', 'height:1800000px', 'Arrow keys move'); if ((s.match(/data-line=/g) || []).length > 80) throw new Error('too many lines are drawn')
    has(html(<FileView ctx={ctx} path={f.path} given={f} at={{ line: 398, n: 1 }} />), 'Last error', 'Find in logs.txt', 'Copy the line', 'Copy the place')
    has(html(<FileDrawer ctx={ctx} path={f.path} line={398} given={f} />), 'Copy the path', 'read by', F.sizeText(f.size))
    has(html(<FileView ctx={ctx} path={data.pods.path} given={data.pods} />), 'Go to an object of this file', 'cluster1-pxc-0')
    has(html(<FileView ctx={ctx} path="x" given={{ ...f, binary: true }} />), 'not text'); has(html(<FileView ctx={ctx} path="x" given={{ ...f, lines: 0 }} />), 'empty')
    return s
  }],
  ['pages, places and hits of a file', () => {
    same(F.pagesFor(1, 400, 1000), [0]); same(F.pagesFor(400, 401, 1000), [0, 1]); same(F.pagesFor(900, 1300, 1000), [2])
    same(F.topFor(50, 1, 0, 1800, 1000), 0, 'in view it stays'); same(F.topFor(500, 1, 0, 900, 1000), 499 * 18 - 288); same(F.topFor(1000, 1, 0, 900, 1000), 17100, 'the end'); same(F.topFor(3, 1, 9000, 900, 1000), 0)
    same([F.nextHit([3, 9], 3), F.nextHit([3, 9], 9), F.nextHit([3, 9], 3, -1), F.nextHit([], 1)], [9, 3, 9, 0])
    same(F.wordsOf('Error "access  Denied" x'), ['error', 'access  denied', 'x']); same(F.pieces('An ERROR (1)', ['error', '(']).filter((p) => p.hit).map((p) => p.t), ['ERROR', '(']); same(F.pieces('a', []), [{ t: 'a', hit: false }])
    F.rememberFind('p', 'q'); same([F.findFor('p'), F.findFor('z')], ['q', ''])
  }],
  ['the archive as a tree: sizes, what was not read and why', () => {
    const { rows, total } = F.treeRows(data.files.files, new Set(['demo-db']))
    same(total, data.files.files.length); same(rows.find((r) => r.id === 'demo-db').open, true); same(rows[0].dir, true)
    same(F.treeRows(data.files.files, new Set(), { only: 'unread' }).total, data.files.files.filter((f) => !f.by.length).length)
    if (!F.treeRows(data.files.files, new Set(), { q: 'pxc-0 logs' }).rows.some((r) => r.id === 'demo-db/cluster1-pxc-0/logs.txt')) throw new Error('a filter opens the folders')
    same(F.foldersOf('a/b/c.txt'), ['a', 'a/b'])
    const s = html(<FilesView ctx={ctx} data={data.files} />)
    has(s, 'role="tree"', 'role="treeitem"', 'aria-expanded="true"', 'not read', 'Pick a file to read it here')
    has(html(<FilesView ctx={ctx} data={data.files} start={{ file: data.files.files.find((f) => !f.by.length) }} />), 'Open beside the page', 'not read. ')
    return s
  }],
  ['the drawer stacks: object, then file, then back as it was', () => {
    const o = { type: 'object', obj: { kind: 'Pod', ns: 'a', name: 'p' } }, f = { type: 'file', path: 'a/pods.yaml', line: 9 }
    const one = F.stackWith([], o), two = F.stackWith(one, f), back = F.stackWith(two, { ...o })
    same([one.length, two.length, back.length, back[0].n], [1, 2, 1, 1]); const again = F.stackWith(two, { ...f, line: 20 }); same([again.length, again[1].line, again[1].n], [2, 20, 2])
    let s = []; for (let i = 0; i < 12; i++) s = F.stackWith(s, { type: 'file', path: `f${i}` }); same(s.length, 8)
    const h = html(<DrawerBody ctx={ctx} stack={two} onWide={noop} onBack={noop} onClose={noop} />)
    has(h, 'Back to p', 'aria-label="Close"', 'aria-label="File a/pods.yaml"', 'inert=""', 'Make it wide'); not(html(<DrawerBody ctx={ctx} stack={one} onClose={noop} />), 'Back to')
    return h
  }],
  ['the search: grouped by kind, each line opens, arrows go through all', () => {
    const stops = stopsOf(data.search)
    const s = html(<Results found={data.search} at={stops[1].id} onAt={noop} onOpen={noop} onMore={noop} uid="u" />)
    has(s, 'Objects by name', 'In the YAML of Pods', 'Logs', 'Events', '<mark', 'aria-selected="true"', 'role="option"'); not(s, 'undefined')
    same(new Set(stops.map((x) => x.id)).size, stops.length, 'each place once'); same(stopsOf({ groups: [{ ...data.search.groups[0], total: 99 }] }).at(-1), { id: 'name|more', more: 'name' })
    has(html(<Results found={{ words: ['x'], groups: [], total: 0, files: 9, note: '' }} uid="u" />), 'Nothing in 9 files holds this'); has(html(<Results uid="u" />), 'a phrase in quotes'); has(html(<Results error="It broke." uid="u" />), 'role="alert"')
    has(html(<Search ctx={ctx} />), 'data-ops-search', 'role="combobox"')
    return s
  }],
]

export default function run(check) { for (const [name, fn] of checks) check(`operator summary, find: ${name}`, () => fn() || 'ok') }
