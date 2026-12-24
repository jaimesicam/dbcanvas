// Operator Summary: the Security tab and the node board. ops-security.json is what the server answers
// for two real captures: a PXC cluster whose backups name a Secret that is not there, and the nodes of a
// three-node cluster with one of them drained (opssecurity_test.go writes it, with OPS_JSON).
import { renderToString } from 'react-dom/server'
import fx from './ops-security.json'
import { asked, halves } from '../src/lib/opsNodes.js'
import NodesBoard, { NodeColumn, NodesBody, PodChip } from '../src/pages/opsum/NodesBoard.jsx'
import SecurityTab, { Certificates, Operator, SecurityBody } from '../src/pages/opsum/SecurityTab.jsx'
import { ctxOf } from './ops-shell.jsx'
import { report } from './ops-report.js'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`); return s }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`); return s }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
const { security, nodes } = fx
const on = { ...report, nodes: nodes.nodes, nodesNote: nodes.note }

// press finds what a control does, by walking the tree that a component returns.
const find = (el, is) => {
  if (!el || typeof el !== 'object') return null
  if (Array.isArray(el)) { for (const x of el) { const f = find(x, is); if (f) return f } return null }
  return el.props && is(el) ? el : find(el.props?.children, is)
}

export default async function checks(check) {
  check('ops security: a measure of a node, in words', () => {
    const G = 1024 ** 3
    const a = asked({ memAsk: 3 * G, memHas: 4 * G, memLimit: 6 * G }, 'mem')
    same([a.figure, a.limits, a.near], ['3 Gi of 4 Gi asked, 75 %', 'limits 6 Gi, more than it has', false], 'memory')
    same(asked({ cpuAsk: 950, cpuHas: 1000 }, 'cpu').near, true, 'near full')
    same(asked({ memAsk: G }, 'mem').figure, '1 Gi asked for', 'a node that is not in the capture')
    const h = halves({ pods: [{ tone: 'good' }, { tone: 'done' }, { tone: 'bad', system: true }] })
    same([h.own.length, h.done.length, h.system.length], [1, 1, 1], 'halves')
    return 'ok'
  })
  check('ops security: the node board', () => {
    const h = has(html(<NodesBoard ctx={ctxOf(on)} />), 'Where everything runs', 'agent-0', 'Cordoned', 'it takes no new pods', 'kpxc-pxc-0', 'writer', 'proxy', 'OOMKilled (c), restarted 4 times',
      'Waits for Secret not-there', 'No node: too little memory', '2 finished pods', 'system pods', 'asked,', 'too-big has no node', 'takes the writes')
    not(h, 'fails-wh4px', 'undefined', 'NaN', 'coredns')
    if (/<(div|span)[^>]*onclick/i.test(h)) throw new Error('something that is pressed is no button')
    return h
  })
  check('ops security: a press on a pod or a node sets the chip', () => {
    const did = []
    const ctx = ctxOf(on, { setFilter: (...a) => did.push(a), openObject: (o) => did.push(['open', o.name]) })
    const n = nodes.nodes[0]
    find(NodeColumn({ ctx, n }), (e) => e.type === 'button').props.onClick()
    const chip = PodChip({ ctx, p: n.pods[0] })
    find(chip, (e) => e.props['data-ops-pod']).props.onClick()
    find(chip, (e) => e.props['aria-label']?.startsWith('Open')).props.onClick()
    same(did, [['node', n.name], ['pod', n.pods[0].obj.name], ['open', n.pods[0].obj.name]], 'what was asked for')
    const set = html(<NodesBoard ctx={ctxOf(on, { filters: { pod: 'fails-wh4px' } })} />)
    return has(set, 'aria-pressed="true"', 'fails-wh4px', 'Show everything') // folded, and shown because it is the one
  })
  check('ops security: a capture without nodes, or with nothing', () => {
    has(html(<NodesBody ctx={ctxOf(on)} notes={[]} nodes={[{ name: 'n1', ready: false, tone: 'none', state: 'Not in the capture', note: 'the node is not in the capture: only its pods are known', pods: [] }]} />), 'Not in the capture', 'only its pods are known', 'No pods.')
    return has(html(<NodesBody ctx={ctxOf(on)} notes={[]} nodes={[]} />), 'No node and no pod')
  })
  check('ops security: certificates, Secrets and roles', () => {
    const h = has(html(<SecurityBody ctx={ctxOf(on)} data={security} />), 'ospxc-ssl', '89 days left', 'Nothing renews it', 'The name matches', 'Inferred', 'It does not cover ospxc-haproxy', 'No cert-manager',
      'ospxc-backup-s3', 'Absent', 'could not find it', 'Used by 2 objects', 'Not known', 'It has everything that release 1.20.0', 'watches default', 'copies kept beside', 'of the Kubernetes cluster itself')
    not(h, 'undefined', 'NaN', 'null', '\u2014')
    if (h.indexOf('ospxc-backup-s3') > h.indexOf('azure-secret')) throw new Error('what is absent comes first')
    return h
  })
  check('ops security: the chips narrow Certificates and Secrets', () => {
    const h = html(<SecurityBody ctx={ctxOf({ ...on, nodes: [{ name: 'n', pods: [{ obj: { kind: 'Pod', ns: 'default', name: 'ospxc-haproxy-0' }, part: 'ospxc-haproxy' }] }] }, { filters: { pod: 'ospxc-haproxy-0' } })} data={security} />)
    not(h, 'ospxc-backup-s3')
    return has(h, 'internal-ospxc', 'No certificate passes')
  })
  check('ops security: what an operator lacks, and what it was refused', () => {
    const v = { ...security.rbac[0], tone: 'bad', say: 'It lacks 1 permission that release 1.20.0 has in its own role.',
      missing: [{ ns: 'default', group: '', resource: 'secrets', verbs: ['get', 'list'], breaks: 'It cannot read the Secrets.', cites: [] }, { ns: 'default', group: 'cert-manager.io', resource: 'issuers', verbs: ['create'], breaks: '', optional: 'only where cert-manager makes the certificates', cites: [] }],
      denied: [{ account: 'default/op', verb: 'list', group: '', resource: 'nodes', count: 3, now: 'no', cite: { claim: 'x', file: 'a/b.log', line: 7 } }],
      wild: [{ role: { kind: 'ClusterRole', name: 'cluster-admin' }, rule: '* on *', text: 'It allows everything in namespace default, Secrets included, like an administrator.' }] }
    const h = html(<Operator ctx={ctxOf(on)} v={v} />)
    return has(h, 'Lacks permissions', 'it cannot get and list in namespace default', 'Refused', 'list nodes in the whole cluster, <span class="text-muted">3 times', 'a/b.log:7', 'Rules with a *', 'like an administrator')
  })
  check('ops security: an expired certificate, one with no end, and an empty capture', () => {
    const c = security.certs[0]
    const h = html(<Certificates ctx={ctxOf(on)} data={{ ...security, certs: [{ ...c, days: -3, left: 'expired 3 days before the capture', tone: 'bad' }, { ...c, secret: 'forever', days: 2912000, left: 'no real end date', renew: 'unneeded' }] }} />)
    has(h, 'expired 3 days before the capture', 'the year 9999', 'Need not be renewed')
    has(html(<SecurityBody ctx={ctxOf(on)} data={{ certs: [], secrets: [], rbac: [], denied: [], notes: [], certManager: { state: 'unknown', text: '', cites: [] } }} />), 'No certificate is in this capture', 'names a Secret', 'No operator is in this capture')
    return has(html(<SecurityTab ctx={ctxOf(on)} />), 'Reading certificates')
  })
}
