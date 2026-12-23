// Kubernetes States: what is happening, tell me when, and the role line of a database pod.
import { renderToString } from 'react-dom/server'
import Operations, { Expected, OperationCard, headOf, idleText } from '../src/pages/k8s/Operations.jsx'
import TellMe, { TellForm, TellList, keysOf, specOf, startOf } from '../src/pages/k8s/TellMe.jsx'
import RoleLine from '../src/pages/k8s/RoleLine.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`) }
const same = (a, b) => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }

const NOW = Date.parse('2026-12-22T13:20:00Z')
const drain = { id: 'drain/n/1', kind: 'drain', title: 'node-c is being drained', since: NOW - 18 * 60e3, seen: true, step: '4 evicted, 2 not placed', progress: 66, stuck: true,
  wait: 'Stuck for 17 min: cluster1-pxc-2 has no node to go to.', uid: 'n', uids: ['n', 'p2'],
  steps: [{ text: 'Cordoned', state: 'done', uid: 'n', note: 'takes no new pods' }, { text: 'cluster1-pxc-2', state: 'now', uid: 'p2' }] }
const backup = { id: 'backup/b', kind: 'backup', title: 'Backup cron-1300 is running', since: NOW - 20 * 60e3, seen: true, step: 'step 3 of 4', progress: 62, wait: 'Copying the data to s3-main.', past: 'Earlier runs took 31 min.', steps: [] }
const cr = { key: 'c', uid: 'c', kind: 'PerconaXtraDBCluster', namespace: 'pxc', name: 'cluster1', tone: 'warn', props: [{ key: 'State', value: 'initializing' }, { key: 'pxc.ready', value: '2' }] }
const p2 = { key: 'p2', uid: 'p2', kind: 'Pod', namespace: 'pxc', name: 'cluster1-pxc-2', tone: 'warn', props: [{ key: 'Ready', value: '2/3' }] }
const roles = { p2: { role: 'member', text: 'Synced · cluster of 3', source: 'asked the database', at: new Date().toISOString(), writer: true, pod: 'cluster1-pxc-2', cluster: 'c' } }
const board = { at: new Date(NOW).toISOString(), operations: [drain, backup], roles, namespaces: ['pxc'], kinds: ['Pod'] }
const model = { objects: [cr, p2], byKey: new Map([['c', cr], ['p2', p2]]), roles }
const ctx = { src: 'live:1/f', live: true, hasTime: true, board, model, now: NOW, entries: [], goTo () {}, open () {}, send () {}, feed: { dbreads: true } }
const entries = [{ t: NOW - 14 * 60e3, op: 'mod' }, { t: NOW - 60e3, op: 'mod', quiet: true }, { t: NOW - 30e3, op: 'event' }]

export const k8sOpsChecks = [
  ['two cards, with what each waits for', () => {
    const s = html(<Operations ctx={ctx} />)
    has(s, 'since ', 'node-c is being drained', '4 evicted, 2 not placed', 'Stuck for 17 min', 'width:66%', 'Copying the data to s3-main. Earlier runs took 31 min.', '2 steps', 'Replay it from its start', 'Ask the databases', 'checked')
    not(s, 'Nothing in progress')
  }],
  ['idle says when the last change was, without retries and events', () => {
    has(html(<Operations ctx={{ ...ctx, board: { ...board, operations: [] }, entries }} />), 'Nothing in progress. Last change 14 min ago.')
    same(idleText({ entries: [], now: NOW, hasTime: true }), 'Nothing in progress.')
    same(idleText({ now: NOW, hasTime: false }), 'Nothing was in progress when this was captured.')
    same(idleText({ entries, now: NOW, hasTime: true, at: NOW }), 'Nothing was in progress at this moment. Last change 14 min before.')
  }],
  ['nothing at all, a capture and a guess', () => {
    html(<Operations />); html(<Operations ctx={{ board: {} }} />); html(<OperationCard op={{ id: 'x', title: 't' }} now={NOW} />)
    const s = html(<Operations ctx={{ ...ctx, live: false, hasTime: false, src: 'dump:1' }} />)
    has(s, 'Open the object it is about'); not(s, 'Tell me when this ends', 'Ask the databases')
    same(headOf({ since: NOW, seen: false }, NOW).left, 'It looks like')
    same(headOf({ since: NOW - 300e3, ended: NOW - 60e3 }, NOW).right, '1 min ago, took 4 min')
    has(headOf({ seen: true }, NOW).right, 'before the recording')
    same(headOf({ seen: true }, NOW, true).left, 'In progress then')
  }],
  ['more than four fold', () => {
    const s = html(<Operations ctx={{ ...ctx, board: { ...board, operations: Array.from({ length: 6 }, (_, i) => ({ ...backup, id: `b${i}` })) } }} />)
    has(s, 'Show 2 more'); same((s.match(/data-operation/g) || []).length, 4)
  }],
  ['what a lab expects', () => {
    has(html(<Expected x={{ app: 'Cluster Cadet', lab: 'l', text: 'Node-2 is drained' }} />), 'Cluster Cadet expects: Node-2 is drained.', 'Not seen yet.')
    has(html(<Expected x={{ app: 'Pager Panic', text: 'x', seen: true, since: NOW }} />), 'Seen at')
  }],
  ['the role line: writer, source and age', () => {
    has(html(<RoleLine role={roles.p2} />), 'writes', 'Synced · cluster of 3', 'Read from: asked the database', ' s ago')
    not(html(<RoleLine role={{ role: 'replica', text: 'Replica · 3 of 3 ready' }} />), 'writes', 'ago')
    same(html(<RoleLine />), '')
  }],
  ['the form opens on what it was asked about', () => {
    const o = [cr, p2]
    same([startOf({}, o).object, startOf({}, o).value], ['PerconaXtraDBCluster pxc/cluster1', 'ready'])
    same([startOf({ obj: p2, key: 'Ready' }).value, startOf({ obj: p2 }).when, startOf({ op: drain }).operation], ['3/3', 'ok', drain.id])
    same(startOf({ obj: cr, key: 'pxc.ready' }).when, 'changes')
    has(html(<TellForm ctx={ctx} about={{ obj: cr, key: 'State' }} />), 'Now: initializing', 'Take a capture for Operator Summary')
    has(html(<TellForm ctx={ctx} about={{ op: drain }} />), 'node-c is being drained')
    html(<TellForm />)
  }],
  ['the form says what is missing and sends what the server takes', () => {
    const all = { objects: [cr, p2], operations: [drain] }
    const f = startOf({ obj: cr, key: 'State' })
    same(specOf({ ...f, then: 'capture' }, all), { kind: 'property', objKind: 'PerconaXtraDBCluster', namespace: 'pxc', name: 'cluster1', key: 'State', when: 'is', value: 'ready', then: 'capture' })
    has(specOf({ ...f, value: ' ' }, all).error, 'which value'); has(specOf({ ...f, object: 'Pod x/y' }, all).error, 'no such object')
    same(specOf({ ...startOf({ op: drain }), repeat: true }, all), { kind: 'operation', operation: drain.id, title: drain.title })
    same(specOf({ ...f, kind: 'restart', repeat: true }, all), { kind: 'restart', repeat: true })
    same(specOf({ ...f, kind: 'object', name: 'a-*', namespace: 'pxc' }, all), { kind: 'object', objKind: 'Pod', namespace: 'pxc', name: 'a-*', when: 'appears' })
    same(keysOf(p2, roles), ['Ready', 'Restarts', 'Role']); same(keysOf(cr, roles), ['State', 'pxc.ready', 'Writer'])
  }],
  ['the button and the list', () => {
    has(html(<TellMe ctx={ctx} />), 'Tell me when…'); same(html(<TellMe ctx={{ live: false }} />), ''); same(html(<TellMe />), '')
    const s = html(<TellList ctx={ctx} list={[{ id: 1, text: 'cluster1: State is ready', createdAt: board.at, then: 'stop' }, { id: 2, text: 'Any pod restarts', createdAt: board.at, repeat: true, firedAt: board.at, firedText: 'x restarted.' }, { id: 3, text: 'old', firedAt: board.at }]} />)
    has(s, 'cluster1: State is ready', 'then stops keeping the recording', 'every time', 'x restarted.', 'Stop waiting for it', 'Remove it from the list')
    has(html(<TellList />), 'Nothing is waited for')
  }],
]
