// Kubernetes States: the board's model, views, query line, keys and address, on a real cluster's
// board (k8s-board.json: a PXC cluster with a node cordoned and a namespace of broken things,
// written by TestK8sWriteBoards from app/testdata/k8sstates/pxc-drained.tgz).
import { renderToString } from 'react-dom/server'
import fixture from './k8s-board.json'
import * as B from '../src/lib/k8sBoard.js'
import { dismissGone, isFresh, changeNote } from '../src/lib/k8sStates.js'
import { KEYS, k8sKey, k8sCommands, k8sShortcuts } from '../src/lib/k8sKeys.js'
import { returnAddress } from '../src/lib/route.js'
import { hoverLines } from '../src/pages/K8sStates.jsx'
import OwnersView from '../src/pages/k8s/OwnersView.jsx'
import KindsView from '../src/pages/k8s/KindsView.jsx'
import TableView from '../src/pages/k8s/TableView.jsx'
import QueryLine, { KindChips } from '../src/pages/k8s/QueryLine.jsx'
import Related from '../src/pages/k8s/Related.jsx'
import SourcePicker from '../src/pages/k8s/SourcePicker.jsx'
import { Drawer, StatePane } from '../src/pages/k8s/Pane.jsx'
import { NoteChips, PodCard } from '../src/pages/k8s/Card.jsx'

const NOW = Date.parse(fixture.at)
const noop = () => {}
const is = (got, want, what) => { if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(`${what}: ${JSON.stringify(got)}, want ${JSON.stringify(want)}`) }
const has = (html, ...want) => { for (const w of want) if (!html.includes(w)) throw new Error(`missing ${w}`) }
const hasNot = (html, ...no) => { for (const w of no) if (html.includes(w)) throw new Error(`should not say ${w}`) }

const state = () => B.mergeBoard(null, fixture, NOW)
const S = state()
const M = B.modelOf(S, [])
const obj = (kind, name, m = M) => m.objects.find((o) => o.kind === kind && o.name === name)
const run = (q, m = M, now = NOW) => { const p = B.parseQuery(q); if (p.errors.length) throw new Error(p.errors.join(' ')); return m.objects.filter(B.matcher(p, m, now)) }
const names = (list) => list.map((o) => o.name)

function ctxOf(over = {}) {
  const state = over.state || S
  const model = over.model || B.modelOf(state, [])
  const query = over.query || ''
  const f = B.matcher(B.parseQuery(query), model, NOW)
  const openFolds = over.openFolds || new Set()
  return { src: 'live:8/f1', source: { kind: 'live' }, live: true, hasTime: true, board: state.board, at: null, now: NOW, model, sel: null, select: noop, open: noop, hover: '', setHover: noop, query, setQuery: noop,
    view: 'owners', setView: noop, density: 'comfortable', goTo: noop, goLive: noop, api: null, entries: [], notify: noop, shown: model.objects.filter(f), owners: B.ownerBands(model, { shown: f, open: openFolds }),
    related: null, hoverRelated: null, annotations: new Map(), watching: new Map(), pinned: new Set(), cardHandlers: { onOpen: noop, onPin: noop, onHover: noop, onMenu: noop, onNote: noop, onDismiss: noop },
    lineHandlers: { onOpen: noop, onHover: noop, onMenu: noop }, hidden: new Set(), isHidden: () => false, toggleKind: noop, showAllKinds: noop, kindCounts: new Map([['Pod', 30]]), openFolds, toggleFold: noop,
    stack: true, minimap: true, dismiss: noop, dismissAll: noop, surface: { current: null }, openLogs: noop, ...over }
}

export function k8sBoardChecks(check) {
  check('k8s board: the first board is not news, a later one says what changed', () => {
    if (S.objects.some((o) => isFresh(o, NOW))) throw new Error('the whole board arrived lit')
    const pod = obj('Pod', 'kpxc-pxc-0')
    const later = B.mergeBoard(S, { ...fixture, objects: fixture.objects.map((o) => (o.uid === pod.uid ? { ...o, props: o.props.map((p) => (p.key === 'Ready' ? { ...p, value: '1/3' } : p)) } : o)) }, NOW + 1000)
    is(changeNote(later.byKey.get(pod.key), 'Ready', NOW + 1000), 'was 3/3', 'after a relist')
    return 'ok'
  })

  check('k8s board: a delta changes, adds and removes, and keeps the rest', () => {
    const pod = obj('Pod', 'kpxc-pxc-1')
    const next = B.mergeDelta(S, { at: fixture.at, objects: [{ ...pod, tone: 'warn', summary: '2/3 Running' }, { uid: 'new-1', kind: 'Pod', namespace: 'default', name: 'kpxc-pxc-9', tone: 'warn', summary: 'Pending', props: [] }], gone: [obj('Pod', 'kpxc-pxc-0').uid] }, NOW + 5000)
    is(next.objects.length, S.objects.length + 1, 'objects')
    is(next.objects.findIndex((o) => o.key === pod.key), S.objects.findIndex((o) => o.key === pod.key), 'a changed card kept its place')
    if (!isFresh(next.byKey.get('new-1'), NOW + 5000)) throw new Error('a new object should arrive lit')
    const i = next.objects.findIndex((o) => o.key === 'new-1')
    if (next.objects[i - 1].name !== 'kpxc-pxc-2') throw new Error(`the new pod stands after ${next.objects[i - 1].name}`)
    const dead = next.byKey.get(obj('Pod', 'kpxc-pxc-0').uid)
    is([dead.gone, dead.tone], [NOW + 5000, 'gone'], 'the tombstone')
    if (next.board.edges !== S.board.edges) throw new Error('edges not in the delta must be kept as they were')
    // Its relations leave with it on the server; here it stays in its lane until dismissed.
    const without = B.mergeDelta(next, { at: fixture.at, edges: fixture.edges.filter((e) => e.from !== dead.uid && e.to !== dead.uid) }, NOW + 6000)
    const m = B.modelOf(without, [])
    const lane = B.ownerBands(m).bands.flatMap((b) => b.lanes).find((l) => l.obj?.name === 'kpxc-pxc')
    if (!lane.pods.some((p) => p.key === dead.key)) throw new Error('the deleted pod left its lane')
    const after = B.afterDismiss(without, dismissGone(without, dead.key))
    is([after.objects.length, after.board.objects.length], [S.objects.length, S.objects.length], 'after dismissing it')
    // Nothing to fold into yet: a delta before the first board is dropped.
    is(B.mergeDelta(B.emptyState(), { objects: [pod] }).objects.length, 0, 'a delta before the board')
    return 'ok'
  })

  check('k8s board: Owners, a band per owner and a lane per workload', () => {
    const { bands, loose, folds } = B.ownerBands(M)
    is(bands[0].root.name, 'kpxc', 'the custom resource leads')
    is(bands[0].lanes.map((l) => l.obj.name), ['kpxc-haproxy', 'kpxc-pxc', 'percona-xtradb-cluster-operator'], 'its lanes, the operator with them')
    const pxc = bands[0].lanes[1]
    is(names(pxc.pods), ['kpxc-pxc-2', 'kpxc-pxc-1', 'kpxc-pxc-0'], 'the highest number is restarted first')
    for (const n of ['datadir-kpxc-pxc-0', 'kpxc-pxc', 'kpxc-pxc-2']) if (!names(pxc.side).includes(n)) throw new Error(`${n} is not beside the pods`)
    is(B.bandCounts(bands[0]), '3 workloads, 7 pods, 3 claims', 'counts')
    const bare = bands.find((b) => b.key === 'bare:broken')
    if (!names(bare.lanes[0].pods).includes('wont-go')) throw new Error('pods nobody owns have no band')
    is(names(loose.filter((o) => o.kind === 'Node')), ['k3d-kpxc-s130-jaime-agent-0'], 'the cordoned node is in sight')
    if (!folds.some((f) => f.tone === 'system' && f.namespace === 'kube-system')) throw new Error('kube-system did not fold')
    // Nothing is lost: every object is in a band, loose or counted.
    const seen = new Set([...bands.flatMap((b) => b.members), ...loose, ...folds.flatMap((f) => f.objects)].map((o) => o.key))
    is(M.objects.filter((o) => !seen.has(o.key)).map((o) => `${o.kind} ${o.name}`), [], 'objects nowhere on the view')
    // Opened, the cluster's own namespace has its bands.
    const open = B.ownerBands(M, { open: new Set([B.foldId('kube-system', 'system')]) })
    if (!open.bands.some((b) => b.root?.name === 'coredns')) throw new Error('kube-system does not open')
    return 'ok'
  })

  check('k8s board: what is wrong in a system namespace is not folded away', () => {
    const o = obj('Pod', 'coredns-cdb7c5b85-2tpkw')
    const s = B.mergeDelta(S, { objects: [{ ...o, tone: 'bad', summary: 'CrashLoopBackOff' }] }, NOW)
    const { bands } = B.ownerBands(B.modelOf(s, []))
    if (!bands.some((b) => b.root?.name === 'coredns')) throw new Error('a broken coredns is folded')
    if (bands.some((b) => b.root?.name === 'metrics-server')) throw new Error('its healthy neighbours came with it')
    return 'ok'
  })

  const mini = (objects, edges, extra = {}) => B.modelOf(B.mergeBoard(null, { at: fixture.at, objects: objects.map((o) => ({ uid: o.name, namespace: 'n', tone: 'ok', summary: '', props: [], ...o })), edges, ...extra }, NOW), [])
  const own = (from, ...to) => to.map((t) => ({ from, to: t, type: 'owns' }))

  check('k8s board: backups stand under their cluster with their Job, and old ones fold', () => {
    const runs = [1, 2, 3, 4, 5].flatMap((i) => [{ kind: 'PerconaXtraDBClusterBackup', name: `b${i}`, tone: 'done', summary: 'Succeeded', createdAt: `2026-12-0${i}T00:00:00Z` }, { kind: 'Job', name: `j${i}`, tone: 'done' }, { kind: 'Pod', name: `j${i}-x`, tone: 'done' }])
    const edges = [1, 2, 3, 4, 5].flatMap((i) => [{ from: `b${i}`, to: 'c', type: 'acts on' }, { from: `j${i}`, to: `b${i}`, type: 'made by' }, ...own(`j${i}`, `j${i}-x`)])
    const m = mini([{ kind: 'PerconaXtraDBCluster', name: 'c' }, { kind: 'StatefulSet', name: 's' }, { kind: 'Pod', name: 's-0' }, ...runs], [...own('c', 's'), ...own('s', 's-0'), ...edges])
    const { bands } = B.ownerBands(m)
    is(bands.length, 1, 'bands')
    is(bands[0].lanes.map((l) => l.obj.name), ['s', 'b4', 'b5'], 'the newest backups stay')
    is([names(bands[0].lanes[2].jobs), names(bands[0].lanes[2].pods)], [['j5'], ['j5-x']], 'the Job and its pod are in the backup')
    is(bands[0].finished.n, 3, 'older ones')
    is(B.ownerBands(m, { open: new Set([bands[0].finished.id]) }).bands[0].lanes.length, 6, 'opened')
    return 'ok'
  })

  check('k8s board: a cluster that owns its pods itself, writer last', () => {
    const m = mini([{ kind: 'Cluster', name: 'pg' }, ...[1, 2, 3].map((i) => ({ kind: 'Pod', name: `pg-${i}` })), { kind: 'PersistentVolumeClaim', name: 'v1' }], [...own('pg', 'pg-1', 'pg-2', 'pg-3', 'v1'), { from: 'pg-1', to: 'v1', type: 'mounts' }],
      { roles: { 'pg-3': { role: 'primary', writer: true, text: 'Primary', source: 'label' } } })
    const [band] = B.ownerBands(m).bands
    is([band.lanes.length, names(band.lanes[0].pods), names(band.lanes[0].side)], [1, ['pg-2', 'pg-1', 'pg-3'], ['v1']], 'the lane')
    is(B.ownerBands(mini([{ kind: 'HelmChart', name: 'h' }], [])).bands.length, 0, 'a custom resource nothing came of heads no band')
    return 'ok'
  })

  check('k8s board: the operators for MySQL and PostgreSQL restart from the lowest number up', () => {
    const p = [0, 1, 2].map((i) => ({ key: `p${i}`, name: `p-${i}`, labels: { 'app.kubernetes.io/component': 'database' } }))
    const of = (root, pods = p) => names(B.restartOrder(pods, { roles: { p0: { writer: true } }, writerLast: true, up: B.lowestFirst(root, pods) }))
    is(of({ kind: 'PerconaServerMySQL', name: 'ps', custom: true, key: 'ps' }), ['p-1', 'p-2', 'p-0'], 'MySQL')
    is(of({ kind: 'PerconaPGCluster', name: 'pg' }, p.map((x) => ({ ...x, labels: {} }))), ['p-1', 'p-2', 'p-0'], 'PostgreSQL')
    is(of({ kind: 'PerconaXtraDBCluster', name: 'c' }, p.map((x) => ({ ...x, labels: { 'app.kubernetes.io/component': 'pxc' } }))), ['p-2', 'p-1', 'p-0'], 'PXC')
    return 'ok'
  })

  check('k8s board: healthy pods that are alike stack, a different one stands alone', () => {
    const pods = [3, 2, 1, 0].map((i) => ({ key: `p${i}`, name: `p-${i}`, tone: i === 2 ? 'warn' : 'ok', summary: i === 2 ? '2/3 Running' : '3/3 Running' }))
    is(B.stackPods(pods).map((g) => g.pods.length), [3, 1], 'stacked')
    is(B.stackPods(pods, { apart: new Set(['p0']) }).map((g) => g.pods.length), [2, 1, 1], 'the selected one stands alone')
    is(B.stackPods(pods, { roles: { p1: { text: 'Primary' } } }).map((g) => g.pods.length), [2, 1, 1], 'the writer stands alone')
    is(B.stackPods(pods, { notes: { p1: [{ kind: 'risk', text: 'x' }] } }).map((g) => g.pods.length), [2, 1, 1], 'one with something to say stands alone')
    const roll = pods.map((p, i) => ({ ...p, revision: i < 1 ? 'b' : 'a', createdAt: i < 1 ? '2' : '1' }))
    const marks = B.revisionMarks(roll)
    is(marks, { p3: 'new', p2: 'next', p1: 'old', p0: 'old' }, 'who is next is read off the lane')
    is(B.stackPods(roll, { marks }).length, 4, 'nothing stacks during a rolling update')
    is(B.revisionMarks(pods), {}, 'one revision has no marks')
    const calm = pods.map((p) => ({ ...p, revision: 'a' }))
    is(B.revisionMarks(calm, 'b'), { p3: 'next', p2: 'old', p1: 'old', p0: 'old' }, 'the set names its newest revision before a pod is replaced')
    is(B.revisionMarks(calm, 'a'), {}, 'all are of the newest')
    return 'ok'
  })

  check('k8s board: a long column folds its healthy cards, never the others', () => {
    const list = [...Array(30)].map((_, i) => ({ key: `k${i}`, name: `k${i}`, namespace: i % 2 ? 'a' : 'b', tone: i < 3 ? 'bad' : 'ok' }))
    const { cards, folds } = B.foldColumn(list, new Set(), { kind: 'Pod', keep: new Set(['k9']) })
    is([names(cards), folds.map((f) => [f.namespace, f.objects.length])], [['k0', 'k1', 'k2', 'k9'], [['a', 13], ['b', 13]]], 'folded')
    is(B.foldColumn(list, new Set(['Pod:a:ok']), { kind: 'Pod' }).cards.length, 17, 'one opened')
    is(B.foldColumn(list.slice(0, 12)).folds, [], 'a dozen are all shown')
    return 'ok'
  })

  check('k8s query: every field', () => {
    is(names(run('namespace:default kind:sts')), ['kpxc-haproxy', 'kpxc-pxc'], 'namespace and a short kind')
    is(names(run('kind:pod restarts>=3 namespace:broken')), ['crasher-5644d874bb-tvg2d', 'oom'], 'restarts')
    is(names(run('owner:kpxc-pxc kind:pod')).sort(), ['kpxc-pxc-0', 'kpxc-pxc-1', 'kpxc-pxc-2'], 'owner')
    if (!names(run('owner:kpxc kind:pvc')).includes('datadir-kpxc-pxc-0')) throw new Error('an owner owns through its workloads')
    is(names(run('kind:node tone:changing')), ['k3d-kpxc-s130-jaime-agent-0'], 'tone by its word')
    is(run('node:*agent-0 kind:pod').length, run('kind:pod').filter((o) => o.node?.endsWith('agent-0')).length, 'a star in a node')
    is(names(run('label:app.kubernetes.io/component=haproxy kind:pod')).length, 3, 'label with a value')
    if (!run('label:app.kubernetes.io/component').length) throw new Error('a label by its name')
    is(names(run('name:"kpxc-pxc-2" kind:pod')), ['kpxc-pxc-2'], 'quotes')
    is(run('-namespace:broken').some((o) => o.namespace === 'broken'), false, 'minus')
    is(run('kind:pod,node').length, run('kind:pod').length + 3, 'a comma is or')
    is(names(run('crashloopbackoff kind:pod')), names(run('kind:pod').filter((o) => o.props.some((p) => /crashloop/i.test(p.value)))), 'plain words look anywhere')
    const old = obj('Pod', 'coredns-cdb7c5b85-2tpkw')
    if (!run('age<1h').length || run('age>1d').length) throw new Error('age')
    const m = B.modelOf(S, [{ seq: 1, t: NOW - 60e3, op: 'mod', uid: old.uid }, { seq: 2, t: NOW, op: 'mod', uid: old.uid, quiet: true }])
    is(m.changedAt.get(old.key), NOW - 60e3, 'a quiet repeat is not a change')
    if (!names(run('changed<2m', m)).includes(old.name)) throw new Error('changed')
    return 'ok'
  })

  check('k8s query: what cannot be read is said, and the rest still applies', () => {
    const err = (q) => B.parseQuery(q).errors.join(' ')
    has(err('restarts>x'), 'restarts takes a number')
    has(err('age>soon'), 'age takes a time, as in age>1d')
    has(err('changed:10m'), 'changed takes < or >')
    has(err('tone:purple'), '"purple" is not a tone')
    has(err('foo:bar'), '"foo" is not a field')
    has(err('name:'), 'name: needs a value')
    has(err('kind>pod'), 'kind takes a colon')
    has(err('"half'), 'A quote is not closed')
    is(err('"foo:bar" percona/x:8.0 http://a'), '"http" is not a field. Fields: namespace, kind, tone, node, owner, label, name, restarts, changed, age. Put quotes round words to search for them as they are.', 'quoted, or not a word, is plain text')
    is(B.parseQuery('foo:bar kind:pod').terms.length, 1, 'terms left')
    is([B.parseDuration('10m'), B.parseDuration('1h30m'), B.parseDuration('1x')], [600e3, 5400e3, null], 'durations')
    return 'ok'
  })

  check('k8s query: the chips write the line', () => {
    is(B.toggleTone('kind:pod', 'bad'), 'kind:pod tone:bad', 'on')
    is(B.toggleTone('kind:pod tone:bad', 'warn'), 'kind:pod tone:bad,warn', 'and another')
    is(B.toggleTone('kind:pod tone:broken', 'bad'), 'kind:pod', 'off, whatever word it was')
    is(B.setTerm('ns:a "two words" -kind:pod', 'namespace', 'b c'), '"two words" -kind:pod namespace:"b c"', 'only its own term, by any name')
    const html = renderToString(<QueryLine ctx={ctxOf({ query: 'tone:warn oops:1' })} />)
    has(html, 'Broken 15', 'is not a field', 'aria-invalid="true"')
    if (!/aria-pressed="true"[^>]*>.{0,240}Changing/.test(html)) throw new Error('the chip of a tone in the query is not pressed')
    has(renderToString(<KindChips ctx={ctxOf({ hidden: new Set(['Lease', 'EndpointSlice']) })} />), 'Pod 30', '2 folded')
    is(B.toggleKind('tone:bad', 'StatefulSet'), 'tone:bad kind:statefulset', 'a kind chip')
    is(B.toggleKind('kind:sts', 'Pod'), 'kind:statefulset,pod', 'and another')
    is(B.toggleKind('kind:sts,pod', 'StatefulSet'), 'kind:pod', 'off again')
    const picked = renderToString(<KindChips ctx={ctxOf({ query: 'kind:lease', hidden: new Set(['Lease', 'EndpointSlice']) })} />)
    has(picked, 'All kinds', '1 folded')
    has(renderToString(<OwnersView ctx={ctxOf({ query: 'kind:service' })} />), 'not asked for')
    if (!/aria-pressed="true"[^>]*>Lease /.test(picked)) throw new Error('the chip of a kind in the query is not pressed')
    return html
  })

  check('k8s board: relations of an object', () => {
    const pod = obj('Pod', 'kpxc-pxc-2')
    const rel = B.relatedOf(M.graph, pod.key)
    for (const [k, n] of [['PerconaXtraDBCluster', 'kpxc'], ['StatefulSet', 'kpxc-pxc'], ['PersistentVolumeClaim', 'datadir-kpxc-pxc-2'], ['Node', 'k3d-kpxc-s130-jaime-server-0'], ['Service', 'kpxc-pxc'], ['Deployment', 'percona-xtradb-cluster-operator']]) if (!rel.has(obj(k, n).key)) throw new Error(`${k} ${n} is not related`)
    if (rel.has(obj('Pod', 'kpxc-pxc-0').key)) throw new Error('its twin is not something it depends on')
    is(names(B.relationsOf(M, pod.key)[0].objects), ['kpxc-pxc', 'kpxc'], 'owners up to the root')
    const html = renderToString(<Related ctx={ctxOf()} obj={pod} />)
    has(html, 'Belongs to', 'Runs on', 'Mounts', 'Selected by', 'affects 3')
    has(renderToString(<Related ctx={ctxOf()} obj={obj('Node', 'k3d-kpxc-s130-jaime-agent-0')} />), 'Pods here', 'Volumes that live here')
    is(B.resolveObject(M, 'pod/default/kpxc-pxc-2'), pod.key, 'by address')
    is(B.resolveObject(M, 'Node//k3d-kpxc-s130-jaime-agent-0'), obj('Node', 'k3d-kpxc-s130-jaime-agent-0').key, 'without a namespace')
    is(B.resolveObject(M, 'pod/other/kpxc-pxc-2'), '', 'not there')
    return html
  })

  check('k8s table: sorts, keeps empty cells last, exports', () => {
    const rows = B.tableRows(M.objects, M, NOW)
    is(rows.length, M.objects.length, 'rows')
    is(B.sortRows(rows, 'tone', true)[0].tone, 'bad', 'worst first')
    for (const desc of [true, false]) if (B.sortRows(rows, 'node', desc)[0].node === '') throw new Error('an empty cell leads')
    is(B.sortRows(rows, 'name').findIndex((r) => r.name === 'kpxc-pxc-0') < B.sortRows(rows, 'name').findIndex((r) => r.name === 'kpxc-pxc-2'), true, 'names')
    const csv = B.toCSV([{ ...rows[0], name: '=cmd()', summary: 'a "b", c' }])
    has(csv, "'=cmd()", '"a ""b"", c"', 'kind,name,namespace')
    const html = renderToString(<TableView ctx={ctxOf({ view: 'table', query: 'namespace:broken' })} />)
    has(html, 'Export as CSV', 'aria-sort="none"', 'claim-pending')
    hasNot(html, 'kpxc-haproxy-0')
    return html
  })

  check('k8s address: everything on screen, there and back', () => {
    const at = 1766444400000
    const l = { src: 'live:8/f1', view: 'table', q: 'kind:pod restarts>3 "a & b"', o: 'pod/default/x', tab: 'logs', at }
    const h = B.encodeLink(l)
    has(h, '#diagnose/k8s?c=live:8/f1&view=table&q=')
    is(B.decodeLink(h), l, 'round trip')
    is(B.encodeLink({}), '#diagnose/k8s', 'nothing said')
    is(B.decodeLink('#diagnose/k8s'), null, 'nothing to read')
    is(B.decodeLink('#diagnose/k8s-dump?c=live:8/f1'), null, 'another page')
    is(B.decodeLink('#diagnose/k8s?c=nonsense&view=pies&tab=why&at=yesterday'), null, 'junk is dropped')
    is(returnAddress('k8s-states', h), h, 'coming back lands where it was left')
    is(returnAddress('k8s-states', '#diagnose/k8s?target=6/pxc-1'), '#diagnose/k8s', 'but not on a node picked then')
    return h
  })

  check('k8s keys: one table for the page, the sheet and the palette', () => {
    const press = (key, more) => ({ key, ...more })
    is(k8sKey(press('w')), { id: 'tab.why', key: 'w' }, 'w')
    is(k8sKey(press('ArrowLeft')), { id: 'move', key: '←' }, 'an arrow')
    is(k8sKey(press(' ')), { id: 'play', key: 'Space' }, 'Space')
    is(k8sKey(press('g')), { wait: 'g' }, 'g waits')
    is([k8sKey(press('t'), 'g').id, k8sKey(press('l'), 'g').id, k8sKey(press('l')).id], ['view.table', 'view.logs', 'tab.logs'], 'g then')
    is(k8sKey(press('k', { metaKey: true })), null, 'not the application\'s own')
    is(k8sShortcuts()[0].keys.length, KEYS.length, 'the sheet has every key')
    const all = k8sCommands({ obj: { name: 'pxc-0' }, time: true }).map((c) => c.id)
    for (const k of KEYS) if (k.id !== 'move' && k.id !== 'close' && !all.includes(k.id.replace('.', '-'))) throw new Error(`${k.id} is not in the palette`)
    if (k8sCommands({}).some((c) => c.id === 'pin' || c.id === 'play')) throw new Error('commands with nothing to act on')
    // Two rows of two and one far to the right.
    const r = [['a', 0, 0], ['b', 100, 0], ['c', 0, 60], ['d', 100, 60], ['e', 400, 62]].map(([key, x, y]) => ({ key, x, y, w: 90, h: 50 }))
    is(['→', '↓'].map((d) => B.nearestCard(r, 'a', d)), ['b', 'c'], 'from the corner')
    is([B.nearestCard(r, 'd', '→'), B.nearestCard(r, 'd', '←'), B.nearestCard(r, 'd', '↑'), B.nearestCard(r, 'a', '↑'), B.nearestCard(r, '', '→')], ['e', 'c', 'b', 'a', 'a'], 'moves')
    return 'ok'
  })

  check('k8s Owners view: renders the cluster', () => {
    const html = renderToString(<OwnersView ctx={ctxOf()} />)
    has(html, 'kpxc-pxc', '×2', 'because of', 'affects 3', 'Budget: 0 disruptions allowed', 'Pods with no owner', 'Everything else', 'Not under an owner above', 'pxc 2 of 3')
    hasNot(html, 'coredns-')
    for (const density of ['compact', 'rows']) renderToString(<OwnersView ctx={ctxOf({ density })} />)
    has(renderToString(<OwnersView ctx={ctxOf({ stack: false })} />), 'kpxc-haproxy-0')
    // A query leaves the owner for context and takes out what does not match.
    const q = renderToString(<OwnersView ctx={ctxOf({ query: 'name:kpxc-pxc-2 kind:pod' })} />)
    has(q, 'kpxc-pxc-2', 'StatefulSet')
    hasNot(q, 'Budget:', 'kpxc-haproxy')
    return html
  })

  check('k8s Kinds view: renders, folds, in every density', () => {
    for (const density of ['comfortable', 'compact', 'rows']) has(renderToString(<KindsView ctx={ctxOf({ view: 'kinds', density })} />), 'StatefulSet', 'healthy')
    return 'ok'
  })

  check('k8s board: a board with nothing beside its objects still draws', () => {
    const bare = B.mergeBoard(null, { at: fixture.at, objects: fixture.objects, kinds: null, edges: null, notes: null, roles: null, usage: null, nodes: null, operations: null }, NOW)
    const ctx = ctxOf({ state: bare })
    renderToString(<OwnersView ctx={ctx} />)
    renderToString(<KindsView ctx={ctx} />)
    renderToString(<TableView ctx={ctx} />)
    renderToString(<StatePane ctx={ctx} obj={bare.objects[0]} view="related" now={NOW} onView={noop} onPin={noop} />)
    return 'ok'
  })

  check('k8s pane: Why opens for what is not healthy, six tabs, the way out of the drawer', () => {
    is([B.firstTab(obj('Pod', 'kpxc-pxc-2')), B.firstTab(obj('Pod', 'kpxc-pxc-0'))], ['why', 'state'], 'first tab')
    const ctx = ctxOf()
    const html = renderToString(<Drawer width={400} open count={1} onWidth={noop} onOpen={noop}><StatePane ctx={ctx} obj={obj('Pod', 'kpxc-pxc-2')} view="why" now={NOW} pinned onView={noop} onPin={noop} onPlace={noop} onWindow={noop} onMax={noop} onDismiss={noop} onMenu={noop} /></Drawer>)
    has(html, 'role="separator"', 'aria-selected="true"', 'Move it to a row under the board', 'Open it in a window of its own', 'Related')
    has(renderToString(<Drawer width={400} open={false} count={2} onWidth={noop} onOpen={noop} />), '2 panes')
    const noisy = { ...obj('Pod', 'crasher-5644d874bb-tvg2d'), eventsN: 23 }
    has(renderToString(<StatePane ctx={ctx} obj={noisy} view="state" now={NOW} onView={noop} onPin={noop} />), `${noisy.events.length} of 23`, 'All its events')
    return html
  })

  check('k8s cards: notes, watchers, marks, and a tombstone that says when', () => {
    const o = obj('Pod', 'spread-0')
    const html = renderToString(<NoteChips obj={o} notes={M.notes[o.key]} onOpen={noop} />)
    has(html, 'because of', 'k3d-kpxc-s130-jaime-agent-0', '→')
    has(renderToString(<PodCard obj={o} now={NOW} mark="next" watchers={[{ id: 2, user: 'bo' }]} annotated onOpen={noop} />), 'next to restart', 'bo has this open', 'Somebody left a note')
    const dead = renderToString(<PodCard obj={{ ...o, gone: NOW, tone: 'gone' }} now={NOW} onOpen={noop} onDismiss={noop} />)
    if (!/deleted \d\d:\d\d:\d\d/.test(dead)) throw new Error('the tombstone does not say when it went')
    const [a, b] = hoverLines(o, M)
    has(a, 'Pod spread-0'); has(b, 'part of spread', 'because of')
    is([B.plural(1, 'pod'), B.plural(2, 'pod'), B.kindPlural('NetworkPolicy', 2), B.kindPlural('StorageClass', 2)], ['1 pod', '2 pods', 'NetworkPolicies', 'StorageClasses'], 'plurals')
    is([B.agoText(900), B.agoText(200e3), B.agoText(3 * 3600e3), B.agoText(5 * 86400e3)], ['1 s', '3 min', '3 h', '5 d'], 'times')
    return html
  })

  check('k8s sources: a value from a link is named when no list has it', () => {
    const html = renderToString(<SourcePicker sources={{ targets: [], dumps: [], uploads: [] }} value="rec:4" label="The failover" onPick={noop} />)
    has(html, 'The failover')
    return html
  })

  check('k8s notes on objects: shown from the journal', () => {
    const o = obj('Pod', 'spread-0')
    const a = B.annotationsOf([{ seq: 1, t: 1, op: 'note', uid: o.uid, text: 'watch this' }, { seq: 2, t: 2, op: 'note', text: 'a moment' }])
    is([a.size, a.get(o.uid)[0].text], [1, 'watch this'], 'annotations')
    has(renderToString(<StatePane ctx={ctxOf({ annotations: a })} obj={o} view="state" now={NOW} onView={noop} onPin={noop} />), 'watch this')
    return 'ok'
  })
}
