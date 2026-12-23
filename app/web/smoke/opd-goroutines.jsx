// Operator debugger: goroutines. Checks run by render.jsx. opd-snapshot.json is what 174 goroutines did, read
// from the PXC operator 1.20.0 in the lab; the two that wait for something are put on its real stacks.
import { renderToString } from 'react-dom/server'
import snap from './opd-snapshot.json'
import GoroutinesTab, { AutoSnapshot, CoreSteps, Earlier, SnapshotView, Stack, passOfRow, pausedWords, whyNot } from '../src/pages/opdebug/GoroutinesTab.jsx'
import WaitGraph from '../src/pages/opdebug/WaitGraph.jsx'
import SnapshotCompare from '../src/pages/opdebug/SnapshotCompare.jsx'
import * as G from '../src/lib/opdGoroutines.js'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&gt;/g, '>').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1800)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1800)}`) }
const same = (a, b) => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }

const target = { operator: 'pxc', namespace: 'default', hostPort: 40123 }
const ctx = { src: 'live:1/f', target, state: { status: 'running' }, driving: true, call: async () => ({}) }
const worker = G.rowById(snap, 213).row
// The same snapshot 20 s earlier: the worker was there already, the version check was not.
const before = { ...snap, id: 's1', at: snap.at - 20000, groups: snap.groups.map((g) => ({ ...g, rows: g.rows.filter((r) => r.id !== 388).map((r) => (r.id === 213 ? { ...r, sinceMs: 21000 } : r)) })) }

const checks = [
  ['groups: folded, searched, the worst first', () => {
    const g = G.groupsFor(snap)
    same(g.map((x) => [x.purpose, x.open]), [['worker', true], ['cron', true], ['watch', true], ['server', true], ['runtime', false]])
    same(G.groupsFor(snap, { q: 'mysql odpxc-pxc-1' }).map((x) => x.rows.map((r) => r.id)), [[213]])
    same(G.groupsFor(snap, { q: 'goexit runtime' }).some((x) => x.folded && x.open), true)
    same(G.firstRow(snap).id, 213); has(G.doingOf(worker), 'WsrepLocalStateComment, queries.go:214'); same(G.foldedCount(snap) > 100, true)
    same([G.barOf(0), G.barOf(30000), G.barOf(90000)], [0, 50, 100])
  }],
  ['who waits on whom goes through the lock to its holder', () => {
    const g = G.waitGraph(snap)
    same(g.nodes.map((n) => n.kind).sort(), ['go', 'go', 'lock', 'peer']); same(g.edges.length, 3)
    const l = G.layoutWaits(g); const x = Object.fromEntries(l.nodes.map((n) => [n.title, n.x]))
    if (!(x['Version check'] < x['Lock statusMutex'] && x['Lock statusMutex'] < x['Cluster worker'] && x['Cluster worker'] < x['odpxc-pxc-1'])) throw new Error(JSON.stringify(x))
    const [line] = G.waitLines(g); has(line, 'Version check', ' waits for Lock statusMutex', ', held by Cluster worker', ', which waits for odpxc-pxc-1', 'no answer for 41 s')
    const s = html(<WaitGraph snap={snap} selected={213} onOpen={() => {}} />); has(s, '<svg', 'Open the stack of Cluster worker', 'aria-pressed="true"', 'In words'); same((s.match(/<button/g) || []).length, 2)
    has(html(<WaitGraph snap={{ groups: [], edges: [] }} />), 'Nothing waits on anything else'); html(<WaitGraph />)
  }],
  ['a circle is a deadlock, and ends', () => {
    const two = { groups: [{ purpose: 'worker', rows: [{ id: 1, name: 'A', frames: [] }, { id: 2, name: 'B', frames: [] }] }], edges: [{ from: 1, to: 'g:2' }, { from: 2, to: 'g:1' }] }
    const l = G.layoutWaits(G.waitGraph(two)); same(l.cycles.length, 1); same(l.edges.filter((e) => e.loop).length, 1); same(l.nodes.every((n) => n.x >= 0 && n.y >= 0), true)
    has(html(<WaitGraph snap={two} />), 'Deadlock.', 'none of them can go on')
  }],
  ['two snapshots: what is stuck, and what is only waiting for work', () => {
    const c = G.compareSnapshots(snap, before)
    same([c.first.id, c.then.id, c.gapMs], ['s1', 's2', 20000]); same(c.stuck.map((x) => x.id), [213]); same(c.fresh.map((x) => x.id), [388]); same(c.moved, []); same(c.resting > 15, true)
    has(G.compareWords(c), 'Cluster worker on default/odpxc is stuck: 20 s later it is still in WsrepLocalStateComment')
    const s = html(<SnapshotCompare a={before} b={snap} />); has(s, 'Two snapshots compared', '20 s apart', 'Stuck: the same place, the same wait', 'Version check', 'waiting is what they do')
    const gone = { ...snap, groups: snap.groups.map((g) => ({ ...g, rows: g.rows.filter((r) => ![213, 388].includes(r.id)) })) }
    // A worker at the same line in another pass came back there; one that polls all through one pass did not move.
    const at = (passStart, more) => ({ at: passStart, groups: [{ purpose: 'worker', label: 'Workers', total: 1, rows: [{ id: 9, ids: [9], name: 'pxc worker', tone: 'warn', wait: { kind: 'sleep', text: 'a pause of 1 s to end' }, frames: [{ name: 'pxc.waitPodRestart', file: 'upgrade.go', line: 5, own: true }], passStart, ...more }] }] })
    same([G.compareSnapshots(at(1000), { ...at(1000), at: 9000 }).stuck.length, G.compareSnapshots(at(1000), at(9000)).moved.map((x) => x.again)], [1, [true]])
    has(G.compareWords(G.compareSnapshots(before, gone)), 'Nothing is stuck'); same(html(<SnapshotCompare a={snap} />), '')
  }],
  ['the snapshot on the page', () => {
    const s = html(<SnapshotView ctx={ctx} snap={snap} onKeep={() => {}} />)
    has(s, 'the operator was paused 412 ms', 'taken by Jaime', 'has waited 41 s', 'Capture packets to odpxc-pxc-1', 'href="#diagnose/k8s?c=live', 'o=pod%2Fdefault%2Fodpxc-pxc-1', 'Take a core of the operator', 'Stop it when it returns', 'Add to an investigation', '>Keep<', 'waits long', 'Show all 176', 'idle, folded', 'dlv connect 127.0.0.1:40123')
    has(s, 'waitPXCSynced', 'pkg/controller/pxc/upgrade.go:212', 'Stop this goroutine when it returns', 'Copy the stack')
    not(html(<Stack ctx={ctx} row={{ id: 5, name: 'x', count: 3, frames: [{ name: 'runtime.gopark', file: '<autogenerated>', line: 1 }] }} onReturn={() => {}} />), 'Stop this goroutine', '<ol><button')
    has(html(<Stack />), 'Choose a goroutine')
  }],
  ['stop this goroutine when it returns is a marker of its own', () => {
    const m = G.returnMarker(worker); same([m.kind, m.return, m.cond], ['once', true, 'runtime.curg.goid == 213']); has(m.func, 'queries.(*Database).WsrepLocalStateComment'); same(G.returnMarker({ id: 1, frames: [] }), null)
    has(G.stackText(worker), 'goroutine 213 [io, 41 s]: Cluster worker default/odpxc', '\tpkg/controller/pxc/upgrade.go:212'); same(G.podParts('a/b'), { ns: 'a', name: 'b' })
  }],
  ['the operator\'s core is written by the debugger that holds it', () => {
    has(html(<CoreSteps target={target} />), 'deploy/percona-xtradb-cluster-operator', 'dump /tmp/operator.core', 'echo y | /dbcanvas-debug/dlv connect 127.0.0.1:40000', 'passwords too'); has(html(<CoreSteps target={{ operator: 'cnpg' }} />), 'does not run under the debugger')
    same(G.coreSteps({ operator: 'ps' })[0].text.includes('-c manager --'), true)
  }],
  ['earlier ones, the setting, and why not now', () => {
    has(html(<Earlier ctx={ctx} cur="s2" list={[{ ...snap }, { ...before, kept: true, why: 'a pass ran longer than 1 min' }]} />), 'Snapshots (2)', ', kept', 'by itself: a pass ran', 'Compare', 'Take one by itself when a pass runs long')
    has(html(<AutoSnapshot ctx={{ ...ctx, state: { status: 'running', autoSnapshotSec: 45 } }} />), 'after 45 s', 'written to the session log'); has(html(<AutoSnapshot />), 'when the debugger answers'); has(html(<AutoSnapshot ctx={{ ...ctx, target: { level: 'step' }, call: () => {}, state: { status: 'watching' } }} />), 'written to the session log'); same([passOfRow([{ id: 'a', object: 'default/x', start: 1000 }, { id: 'b', object: 'default/x', start: 9000 }], { object: 'default/x', passStart: 8800 })?.id, passOfRow([], {})], ['b', null])
    same(whyNot(ctx), ''); has(whyNot({ driving: false, state: { status: 'stopped', driver: 'a', viewers: [{ id: 'a', name: 'Ana' }] } }), 'Ana is stepping')
    same([412000, 1500000, 200].map(pausedWords), ['412 ms', '1.5 s', '1 ms'])
    html(<GoroutinesTab />); has(html(<GoroutinesTab ctx={ctx} />), 'Where is it stuck?', 'Reading the snapshots'); has(html(<GoroutinesTab ctx={{ level: 'watch', target: { level: 'watch', why: 'CloudNativePG has no debug build.' } }} />), 'needs a debug build', 'CloudNativePG has no')
  }],
]
export default async function run(check) { for (const [name, f] of checks) check(`operator debugger goroutines: ${name}`, () => { f(); return 'ok' }) }
