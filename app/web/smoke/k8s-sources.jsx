// Kubernetes States: where a board comes from (the picker, adding a cluster, more kinds).
import { renderToString } from 'react-dom/server'
import SourcePicker from '../src/pages/k8s/SourcePicker.jsx'
import AddCluster from '../src/pages/k8s/AddCluster.jsx'
import MoreKinds from '../src/pages/k8s/MoreKinds.jsx'
import { sourceGroups, filterSources, findSource, sizeText, lengthText, accessText, sentence } from '../src/lib/k8sSources.js'
import { SECONDARY_KINDS, hiddenByDefault, groupOthers, otherKey, NOT_FOLLOWED } from '../src/lib/k8sKinds.js'
import { mergeBoard, mergeDelta } from '../src/lib/k8sBoard.js'

const noop = () => {}
const is = (got, want, what) => { if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(`${what}: ${JSON.stringify(got)}, want ${JSON.stringify(want)}`) }
const has = (html, ...want) => { for (const w of want) if (!html.includes(w)) throw new Error(`missing ${w}`) }
const hasNot = (html, ...no) => { for (const w of no) if (html.includes(w)) throw new Error(`should not say ${w}`) }

const sources = {
  targets: [
    { stackId: 8, stackName: 'lab', frameId: 'f1', label: 'k3d', operator: 'pxc', kind: 'k3d', src: 'live:8/f1', recording: { from: 0, to: 25 * 60e3, bytes: 3 << 20 } },
    { stackId: 9, stackName: 'edge', frameId: 'f2', label: 'kube', operators: ['psmdb', 'cnpg'], operator: 'psmdb', kind: 'kubeadm', src: 'live:9/f2' },
  ],
  clusters: [{ id: 3, src: 'kc:3', name: 'Production', server: 'https://10.1.1.1:6443', version: 'v1.33.4', cannot: ['nodes', 'secrets'], insecure: true }],
  dumps: [{ id: 5, cluster: 'k8s-lab', operator: 'pxc', capturedAt: '2026-12-20T10:00:00Z', sizeBytes: 102357, note: '', stackName: 'lab' }],
  uploads: [{ id: 7, cluster: 'cluster1', operator: 'pg', capturedAt: '2026-12-21T10:00:00Z', sizeBytes: 5 << 20, note: 'Before the failover', uploadedAt: '2026-12-22T10:00:00Z', fileName: 'cluster-dump.tar.gz' }],
  recordings: [{ id: 2, src: 'rec:2', name: 'The drain', label: 'lab · k3d', from: Date.parse('2026-12-22T10:00:00Z'), to: Date.parse('2026-12-22T11:30:00Z'), sizeBytes: 900 }],
  uploadedBytes: 5 << 20, uploadLimitBytes: 2 * 2 ** 30,
}

export function k8sSourceChecks(check) {
  check('k8s sources: one grouped list, with times and sizes', () => {
    const g = sourceGroups(sources)
    is(g.map((x) => [x.title, x.items.length]), [['Running clusters', 2], ['Clusters by kubeconfig', 1], ['Captures', 1], ['Uploaded captures', 1], ['Kept recordings', 1]], 'groups')
    is(g[0].items.map((i) => i.detail), ['Percona XtraDB Cluster · recording 25 min', 'Percona Server for MongoDB, CloudNativePG · Kubeadm'], 'running')
    is([g[3].items[0].name, g[3].items[0].detail, g[3].items[0].src], ['Before the failover', 'cluster1 · Percona PostgreSQL · cluster-dump.tar.gz', 'dump:7'], 'an upload')
    is([findSource(g, 'upload:7')?.src, findSource(g, 'rec:2')?.name, findSource(g, 'dump:99')], ['dump:7', 'The drain', null], 'found')
    is(filterSources(g, 'mongodb kubeadm').map((x) => x.items.map((i) => i.src)), [['live:9/f2']], 'search')
    is(sourceGroups({ targets: null }), [], 'nothing yet')
    is([sizeText(0), sizeText(900), sizeText(102357), sizeText(3 << 20), sizeText(2 * 2 ** 30)], ['', '900 B', '100 KB', '3.0 MB', '2.0 GB'], 'sizes')
    is([lengthText(8e3), lengthText(60e3), lengthText(3600e3), lengthText(5400e3)], ['8 s', '1 min', '1 h', '1 h 30 min'], 'lengths')
    return 'ok'
  })

  check('k8s sources: the picker, closed and open', () => {
    const closed = renderToString(<SourcePicker sources={sources} value="kc:3" onPick={noop} />)
    has(closed, 'Production'); hasNot(closed, 'Kept recordings')
    const html = renderToString(<SourcePicker sources={sources} value="live:8/f1" onPick={noop} onAdd={noop} onUpload={noop} defaultOpen />)
    has(html, 'Running clusters', 'Clusters by kubeconfig', 'Uploaded captures', 'Kept recordings', 'aria-current="true"', 'Add a cluster', 'Upload a cluster-dump', 'Uploads use 5.0 MB of 2.0 GB', 'What can be done with Before the failover', 'Its certificate is not checked')
    hasNot(html, 'What can be done with lab · k3d')
    has(renderToString(<SourcePicker sources={{ targets: null }} value="" onPick={noop} defaultOpen />), 'Loading…')
    has(renderToString(<SourcePicker sources={{ targets: [] }} value="" onPick={noop} defaultOpen />), 'No cluster is running and no capture is kept.')
    has(renderToString(<SourcePicker sources={{ targets: [] }} value="rec:4" label="The failover" onPick={noop} />), 'The failover')
    return html
  })

  check('k8s sources: adding a cluster by its kubeconfig', () => {
    const html = renderToString(<AddCluster onAdded={noop} onClose={noop} />)
    has(html, 'only reads from it', 'stored encrypted', '--flatten --minify', 'Connect and add', 'disabled=""')
    const contexts = [{ name: 'lab', server: 'https://127.0.0.1:6443', user: 'reader' }, { name: 'cloud', server: 'https://c', user: 'sso', problem: 'this kubeconfig signs in by running a program' }]
    const two = renderToString(<AddCluster initial={{ text: 'x', contexts, context: 'lab' }} onAdded={noop} onClose={noop} />)
    has(two, 'Connects to https://127.0.0.1:6443 as reader.', 'cloud (cannot be used)', 'Only this one is stored.')
    has(renderToString(<AddCluster initial={{ text: 'x', contexts, context: 'cloud' }} onAdded={noop} onClose={noop} />), 'This kubeconfig signs in by running a program.')
    has(renderToString(<AddCluster cluster={sources.clusters[0]} onAdded={noop} onClose={noop} />), 'New kubeconfig for Production', 'Connect and replace')
    has(renderToString(<AddCluster initial={{ added: sources.clusters[0] }} onAdded={noop} onClose={noop} />), 'Production is connected', 'may not list nodes or secrets', 'Open it')
    is([accessText({ cannot: [] }), sentence('no route'), sentence('Done.'), sentence('')], ['Its access may list everything the board shows.', 'No route.', 'Done.', ''], 'words')
    return html
  })

  const others = [{ group: 'metallb.io', version: 'v1', plural: 'bgppeers', kind: 'BGPPeer' }, { group: 'traefik.io', version: 'v1', plural: 'middlewares', kind: 'Middleware' }, { group: 'metallb.io', version: 'v1', plural: 'bfdprofiles', kind: 'BFDProfile' }]
  check('k8s sources: more kinds, only on a watched cluster', () => {
    const html = renderToString(<MoreKinds ctx={{ live: true, others, extra: ['bgppeers.metallb.io'], send: noop }} defaultOpen />)
    has(html, 'More kinds (1 on)', 'metallb.io', 'BGPPeer', 'Middleware', 'checked=""')
    if (renderToString(<MoreKinds ctx={{ live: false, others }} />) !== '' || renderToString(<MoreKinds ctx={{ live: true }} />) !== '') throw new Error('offered with nothing to offer')
    is(groupOthers(others).map((g) => [g.group, g.kinds.map((k) => k.kind)]), [['metallb.io', ['BFDProfile', 'BGPPeer']], ['traefik.io', ['Middleware']]], 'groups')
    is([groupOthers(others, 'traefik').length, groupOthers(null).length, otherKey(others[0])], [1, 0, 'bgppeers.metallb.io'], 'search')
    return html
  })

  check('k8s sources: what starts folded, and a kind switched off leaves no tombstones', () => {
    for (const k of ['EndpointSlice', 'Lease', 'Ingress', 'HorizontalPodAutoscaler', 'NetworkPolicy', 'Certificate', 'ClusterIssuer', 'VolumeSnapshot', 'ConfigMap', 'Secret']) if (!SECONDARY_KINDS.has(k)) throw new Error(`${k} is not folded`)
    const first = hiddenByDefault(['Pod', 'Lease', 'PerconaXtraDBCluster'])
    is([...first.hidden], ['Lease'], 'folded')
    is([...hiddenByDefault(['Pod', 'Lease'], first.seen, new Set()).hidden], [], 'turned on, it stays on')
    const o = (uid, kind) => ({ uid, kind, namespace: 'a', name: uid, tone: 'ok', summary: 'x', props: [] })
    const s = mergeBoard(null, { at: '2026-12-22T10:00:00Z', objects: [o('p', 'Pod'), o('b', 'BGPPeer')], edges: [], notes: {} }, 1000)
    const n = mergeDelta(s, { at: '2026-12-22T10:00:01Z', gone: ['p', 'b'], entries: [{ seq: 1, op: 'del', uid: 'b', quiet: true, text: NOT_FOLLOWED }, { seq: 2, op: 'del', uid: 'p' }] }, 2000)
    is(n.objects.map((x) => [x.uid, !!x.gone]), [['p', true]], 'left')
    return 'ok'
  })
}
