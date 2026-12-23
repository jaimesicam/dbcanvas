// Kubernetes States: the ways out of the page and into it.
import { renderToString } from 'react-dom/server'
import HandOffs, { BoardHandOffs, CaptureView, EntryHandOffs, SendToInvestigation } from '../src/pages/k8s/HandOffs.jsx'
import { ShowInStates, StatesSource } from '../src/components/ShowInStates.jsx'
import { PodCore } from '../src/components/coredump/PodCore.jsx'
import { AboutObject } from '../src/pages/OperatorDebugger.jsx'
import { Findings, Pods, Workloads, CRs } from '../src/pages/OperatorSummary.jsx'
import { ServiceInStates } from '../src/pages/DatabaseExplorer.jsx'
import { PodNote } from '../src/pages/PacketInspector.jsx'
import { WatchStates } from '../src/pages/StackDesigner.jsx'
import { K8sObjectEditor } from '../src/pages/K8sObjectEditor.jsx'
import { pktTapsBody } from '../src/lib/pktViews.js'
import * as board from '../src/lib/k8sBoard.js'
import {
  byOperator, databaseContainer, debugPlan, kubectlOf, liveSource, objectHandoffs, peersOf, podCoreSteps, podTaps, q, statesAddress,
} from '../src/lib/k8sHandoff.js'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`) }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`) }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
const noop = () => {}

const pod = (n, node, extra = {}) => ({
  uid: `p${n}`, key: `p${n}`, kind: 'Pod', namespace: 'pxc', name: `cluster1-pxc-${n}`, node, ownerUid: 'sts', tone: 'ok', summary: '3/3 Running',
  props: [{ key: 'Pod IP', value: `10.42.${n}.7` }], containers: [{ name: 'pxc-init', init: true, tone: 'done', restarts: 0 }, { name: 'logs', tone: 'ok', restarts: 0 }, { name: 'pxc', tone: 'ok', restarts: 2 }], ...extra,
})
const p0 = pod(0, 'k3d-c-server-0')
const p1 = pod(1, 'k3d-c-server-0')
const p2 = pod(2, 'k3d-c-agent-0')
const k3d = { kind: 'live', frame: 'k3d', stackId: 3, frameId: 'f1', server: 'n1', nodes: { 'k3d-c-server-0': { nodeId: 'n1', label: 'k3d-01-1' }, 'k3d-c-agent-0': { nodeId: 'n2', label: 'k3d-01-2' } },
  operator: 'pxc', debug: true, editors: true, podShell: true, canCapture: true, resource: 'PerconaXtraDBCluster/pxc/cluster1' }
const kubeadm = { kind: 'live', frame: 'kubeadm', stackId: 4, frameId: 'f2', server: 'm1', nodes: { 'k3d-c-server-0': { nodeId: 'm1', label: 'kube-01' } }, canCapture: false }
const cr = { uid: 'cr', key: 'cr', kind: 'PerconaXtraDBCluster', namespace: 'pxc', name: 'cluster1', props: [] }
const secret = { uid: 's', key: 's', kind: 'Secret', namespace: 'pxc', name: 'cluster1-secrets', props: [] }
const ids = (list) => list.map((h) => h.id).filter((x) => !x.startsWith('kubectl:'))
const texts = (o) => kubectlOf(o).map((c) => c.text)

export const checks = [
  ['kubectl commands of a kind', () => {
    same(q("it's"), `'it'\\''s'`, 'quote')
    same(texts({ kind: 'Node', name: 'kube-01', namespace: '' }), ['kubectl get node kube-01 -o yaml', 'kubectl describe node kube-01'], 'a node has no namespace')
    same(texts({ kind: 'StatefulSet', name: 'c1', namespace: 'pxc' })[2], 'kubectl logs -n pxc statefulset/c1 --all-containers', 'a workload')
    same(texts({ kind: 'Backup', name: 'b1', namespace: 'pg' })[0], 'kubectl get -n pg backups.postgresql.cnpg.io b1 -o yaml', 'a name two groups use')
    same(texts(p0).slice(2), ['kubectl logs -n pxc cluster1-pxc-0 -c pxc-init', 'kubectl logs -n pxc cluster1-pxc-0 -c logs', 'kubectl logs -n pxc cluster1-pxc-0 -c pxc', 'kubectl logs -n pxc cluster1-pxc-0 -c pxc --previous'], 'a pod')
    same(texts({ kind: 'Pod', name: 'a', namespace: 'x y', containers: [{ name: 'a', restarts: 0 }] })[2], "kubectl logs -n 'x y' a", 'one container needs no name')
    same(texts({ ...p0, gone: 5 }), [], 'an object that is gone')
  }],
  ['what a pod is offered, by source', () => {
    same(ids(objectHandoffs(p0, k3d, { objects: [p0, p1, p2] })), ['packets', 'packets:p2', 'packets:p1', 'console:logs', 'console:pxc', 'console.node', 'core'], 'k3d')
    same(ids(objectHandoffs(p0, kubeadm, { objects: [p0] })), ['packets', 'console.node', 'core'], 'kubeadm')
    same(ids(objectHandoffs(p0, { kind: 'kc', nodes: {} })), ['core'], 'a cluster by its kubeconfig')
    for (const kind of ['dump', 'upload', 'rec']) same(ids(objectHandoffs(p0, { kind, nodes: {} })), [], kind)
    same(ids(objectHandoffs(p0, k3d, { now: false })), [], 'a moment of the past')
    same(objectHandoffs({ ...p0, gone: 9 }, k3d), [], 'a deleted pod')
    same(ids(objectHandoffs(pod(5, ''), k3d)), ['console:logs', 'console:pxc', 'core'], 'a pod that is on no node')
    same(objectHandoffs(p0, {}).map((h) => h.group), Array(6).fill('Copy as kubectl'), 'before the facts are known')
  }],
  ['the editors and the debugger, for what they take', () => {
    same(ids(objectHandoffs(cr, k3d)), ['edit.cr', 'debug'], 'the custom resource')
    same(ids(objectHandoffs({ ...cr, name: 'other' }, k3d)), ['debug'], 'another one: the form edits the frame\u2019s own')
    same(ids(objectHandoffs(secret, k3d)), ['edit.object'], 'a Secret')
    same(ids(objectHandoffs(secret, kubeadm)), [], 'kubeadm has no editor')
    same(ids(objectHandoffs({ kind: 'Node', name: 'k3d-c-agent-0' }, k3d)), ['console.node'], 'a node')
  }],
  ['packets of a pod, alone and with a peer', () => {
    same(peersOf(p0, [p0, p1, p2]).map((p) => p.name), ['cluster1-pxc-2', 'cluster1-pxc-1'], 'the ones elsewhere first')
    const one = podTaps(k3d, p0)
    same(one.taps, [{ stackId: 3, nodeId: 'n1', toward: '10.42.0.7', filter: 'host 10.42.0.7', allPorts: true, pod: 'cluster1-pxc-0' }], 'alone')
    same(podTaps(k3d, p0, p1).taps.length, 1, 'a peer on the same node needs one tap')
    const two = podTaps(k3d, p0, p2)
    same(two.taps.map((t) => [t.nodeId, t.toward, t.filter]), [['n1', '10.42.0.7', 'host 10.42.0.7 and host 10.42.2.7'], ['n2', '10.42.2.7', 'host 10.42.0.7 and host 10.42.2.7']], 'each node its own pod')
    same(pktTapsBody([{ key: '3:n1', filter: 'host 10.42.0.7', allPorts: true, toward: '10.42.0.7' }])[0].toward, '10.42.0.7', 'the capture is told')
    has(html(<PodNote pod={one} />), 'cluster1-pxc-0', 'on the interface that leads to the pod')
    has(html(<PodNote pod={two} />), 'One tap on the node of each')
  }],
  ['a core of a database in a pod', () => {
    same(databaseContainer(p0), { name: 'pxc', engine: 'mysql', process: 'mysqld' })
    same(databaseContainer({ kind: 'Pod', containers: [{ name: 'haproxy', tone: 'ok' }] }), null, 'a proxy')
    const s = podCoreSteps({ namespace: 'pxc', name: 'c1-pxc-0', container: 'pxc', engine: 'mysql', process: 'mysqld' }).map((x) => x.text)
    has(s[0], '--target=pxc', '--profile=sysadmin'); has(s[1], 'dbcanvas-core-kit-mysql.tar.gz c1-pxc-0:/tmp/kit.tar.gz'); has(s[2], "sh -c 'set -e;", 'pgrep -o -x mysqld'); has(s[3], 'core-c1-pxc-0')
    has(html(<PodCore pod={{ namespace: 'pxc', name: 'c1-pxc-0', container: 'pxc', engine: 'mysql', process: 'mysqld' }} onUpload={noop} onClose={noop} />), 'Take a core of c1-pxc-0', '/api/gdb/kit?engine=mysql', 'Upload a core', 'paused')
  }],
  ['who wrote a change', () => {
    for (const by of ['percona-xtradb-cluster-operator', 'percona-server-mongodb-operator', 'manager', 'postgrescluster-controller', 'perconapgcluster-controller']) if (!byOperator(by)) throw new Error(by)
    for (const by of ['', 'k3s', 'deploy@k3d-x-server-0', 'k3s-supervisor@k3d', 'helm', 'helm-controller@k3d', 'kubectl', 'kubectl-client-side-apply', 'kube-controller-manager', 'kubelet', 'local-path-provisioner', 'controller', 'kubeadm']) if (byOperator(by)) throw new Error(by)
  }],
  ['where the debugger opens for an object', () => {
    const presets = [{ label: 'Reconcile', func: 'pxc.(*R).Reconcile', hint: 'the main loop' }, { label: 'deploy', func: 'pxc.(*R).deploy', hint: 'x' }, { label: 'reconcileUsers', func: 'pxc.(*R).reconcileUsers', hint: 'x' }, { label: 'Backup Reconcile', func: 'pxcbackup.(*R).Reconcile', hint: 'x' }]
    const files = ['pkg/controller/pxc/controller.go', 'pkg/controller/pxcbackup/controller_test.go', 'pkg/controller/pxcbackup/controller.go']
    const at = (kind, name = 'c') => { const p = debugPlan({ kind, name }, { presets, files, startFile: files[0] }); return [p.preset.label, p.file] }
    same(at('PerconaXtraDBClusterBackup'), ['Backup Reconcile', files[2]]); same(at('StatefulSet'), ['deploy', files[0]])
    same(at('Secret', 'cluster1-secrets'), ['reconcileUsers', files[0]]); same(at('Service'), ['Reconcile', files[0]])
    same(debugPlan({ kind: 'Pod' }).preset, null, 'nothing known yet')
    const about = { target: '3/f1', object: { kind: 'StatefulSet', ns: 'pxc', name: 'c1-pxc' }, at: 1797940800000, by: 'percona-xtradb-cluster-operator' }
    const s = html(<AboutObject about={about} plan={debugPlan(about.object, { presets, files, startFile: files[0] })} state={null} target={{ stackId: 3, frameId: 'f1' }} busy="" onStop={noop} onReconcile={noop} onClose={noop} />)
    has(s, 'StatefulSet pxc/c1-pxc', 'keeps no record of past passes', 'Stop there', 'o=statefulset%2Fpxc%2Fc1-pxc&tab=history&at=1797940800000')
    has(html(<AboutObject about={{ ...about, at: 0 }} plan={debugPlan(about.object, { presets, files, startFile: files[0] })} state={{ functions: [{ name: 'pxc.(*R).deploy' }] }} target={{ stackId: 3, frameId: 'f1' }} busy="" onStop={noop} onReconcile={noop} onClose={noop} />), 'is handled by the code below', 'Force a reconcile')
  }],
  ['the address of an object is one the page reads', () => {
    const a = statesAddress({ src: liveSource(3, 'f 1'), kind: 'Pod', ns: 'pxc', name: 'c1-pxc-0', tab: 'why', at: 1797940800123.4 })
    const l = board.decodeLink(a)
    same(l, { src: 'live:3/f 1', view: 'owners', o: 'pod/pxc/c1-pxc-0', tab: 'why', at: 1797940800123 }, a)
    const find = board['resolveObject'] // the page's own, once it is there
    if (find) same(find({ byKey: new Map(), objects: [{ ...p0, name: 'c1-pxc-0' }] }, l.o), 'p0', 'and it finds the object')
    same(board.decodeLink(statesAddress({ src: 'dump:4', kind: 'Node', name: 'kube-01' })).o, 'node//kube-01', 'no namespace')
    if (find) same(find({ byKey: new Map(), objects: [{ key: 'n', kind: 'Node', name: 'kube-01', namespace: '' }] }, 'node//kube-01'), 'n', 'a node')
  }],
  ['links from Operator Summary to the objects it names', () => {
    const f = [{ severity: 'critical', title: 'Pod c1 is OOMKilled', where: 'pxc/c1', kind: 'Pod' }, { severity: 'warning', title: 'Node cordoned', where: 'kube-02', kind: 'Node' }, { severity: 'note', title: 'x', where: 'logs' }]
    const s = html(<StatesSource value={{ src: 'dump:7' }}><Findings findings={f} /></StatesSource>)
    has(s, '#diagnose/k8s?c=dump%3A7&view=owners&o=pod%2Fpxc%2Fc1&tab=why', 'o=node%2F%2Fkube-02')
    if (s.split('Show it in States').length !== 3) throw new Error('a finding about no object has a link')
    not(html(<Findings findings={f} />), 'Show it in States')
    has(html(<StatesSource value={{ find: noop }}><Pods pods={[{ namespace: 'a', name: 'b', reason: 'Error' }]} /><Workloads workloads={[{ kind: 'Deployment', namespace: 'a', name: 'd', ready: 1, desired: 1 }]} /><CRs crs={[{ kind: 'K', namespace: 'a', name: 'c' }]} /></StatesSource>), '<button', 'Show it in States')
    not(html(<ShowInStates src="dump:1" kind="Pod" name="" />), 'States')
  }],
  ['links from the explorer and the designer', () => {
    has(html(<ServiceInStates conn={{ stackId: 3, nodeId: 'f1', inCluster: 'pxc/cluster1-haproxy' }} />), 'c=live%3A3%2Ff1', 'o=service%2Fpxc%2Fcluster1-haproxy&tab=related')
    has(html(<WatchStates stackId={3} frameId="f1" />), 'Watch Kubernetes states')
    has(html(<K8sObjectEditor stackId={3} frame={{ id: 'f1' }} isServer want={{ kind: 'ConfigMap', ns: 'pxc', name: 'c', n: 1 }} />), 'ConfigMaps')
  }],
  ['menus and buttons with nothing known yet', () => {
    has(html(<HandOffs ctx={{ src: 'live:3/f1', board: null }} obj={p0} onDone={noop} />), 'Copy as kubectl', 'role="menuitem"', 'Send to an investigation')
    not(html(<HandOffs ctx={{ src: 'live:3/f1' }} obj={{ ...p0, gone: 4 }} onDone={noop} />), 'kubectl', 'investigation')
    html(<HandOffs ctx={null} obj={null} />)
    const entry = { op: 'mod', t: 5, uid: 'u', kind: 'Pod', name: 'a', by: 'manager' }
    has(html(<EntryHandOffs ctx={{ src: 'live:3/f1' }} entry={entry} facts={k3d} />), 'Why did this object change?')
    for (const [e, f] of [[{ ...entry, by: 'k3s' }, k3d], [entry, { ...k3d, debug: false }], [{ ...entry, op: 'event' }, k3d], [entry, null]]) if (html(<EntryHandOffs ctx={{ src: 'live:3/f1' }} entry={e} facts={f} />)) throw new Error('offered with nothing to open')
    has(html(<BoardHandOffs ctx={{ src: 'dump:1', board: {} }} />), 'Send this moment')
    if (html(<EntryHandOffs ctx={null} entry={null} />) || html(<SendToInvestigation ctx={null} />)) throw new Error('drawn with no page')
  }],
  ['capture now: before, while and after', () => {
    has(html(<CaptureView onStart={noop} />), 'Capture now')
    const run = html(<CaptureView running started="2026-12-22T10:00:00Z" now={Date.parse('2026-12-22T10:01:05Z')} onStart={noop} />)
    has(run, 'Capturing…', '1 min 5 s', 'It goes on if you leave', 'disabled')
    has(html(<CaptureView dump={12} onStart={noop} />), 'The capture is kept.', 'Open in Operator Summary', 'Open on this board')
    has(html(<CaptureView err="no image" onStart={noop} />), 'role="alert"', 'no image')
  }],
]
