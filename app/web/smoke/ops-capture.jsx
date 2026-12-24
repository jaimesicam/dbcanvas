// Operator Summary, Capture now: the form, the command, the job, and a pasted kubeconfig.
import { renderToString } from 'react-dom/server'
import CapturePanel, { Command, Job, Kubeconfig, Options } from '../src/pages/opsum/CapturePanel.jsx'
import { FORM, clusterDetail, clusterName, elapsed, jobSay, linesOf, namespacesOf, optionsOf, optionsText, queryOf, toggleNamespace } from '../src/lib/opsCapture.js'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`); return s }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`); return s }
const same = (a, b, what = '') => { if (JSON.stringify(a) !== JSON.stringify(b)) throw new Error(`${what}: got ${JSON.stringify(a)}, want ${JSON.stringify(b)}`) }
const noop = () => {}
const ctx = { src: '', report: null, copy: noop, notify: noop }
const NOW = Date.parse('2026-12-23T15:01:15Z')
const at = (s) => new Date(NOW - s * 1000).toISOString()

// As GET /api/opsummary/capture/options answers (TestOpsCaptureEndpoints).
const info = {
  collector: { version: '3.7', guessed: true }, limits: { logLines: 1000000, namespaces: 50, previousLines: 5000, minutes: 20 },
  resources: [{ id: '', label: "By the cluster's operator" }, { id: 'pxc', label: 'Percona XtraDB Cluster' }, { id: 'none', label: "Only Kubernetes' own objects and the logs" }],
  clusters: [
    { src: 'live:3/f1', kind: 'k3d', label: 'k3d-01', stack: 'lab', operators: ['pxc'], extra: true, job: { status: 'idle' } },
    { src: 'live:4/f2', kind: 'kubeadm', label: 'kube', stack: 'edge', operators: ['psmdb', 'cnpg'], extra: true, job: { status: 'running', started: at(75), message: 'Collecting, 1 min 12 s, 3.1 MB written' } },
    { src: 'kc:2', kind: 'kubeconfig', label: 'Production', operators: [], server: 'https://10.1.1.1:6443', extra: false, job: { status: 'error', message: 'the collector wrote no archive. It said: Unauthorized' } },
  ],
}
const cmd = { collector: info.collector, commands: [
  { version: '3.7', line: 'pt-k8s-debug-collector --kubeconfig kubeconfig.yaml --resource pxc --namespace pxc --no-version-check', after: ['The collector takes the objects of pxc only, but the pod logs of every namespace. DBCanvas takes the others out of the archive afterwards.'] },
  { version: '3.6', line: 'pt-k8s-debug-collector --kubeconfig kubeconfig.yaml --resource pxc --namespace pxc', after: [] },
] }
const panel = (start) => html(<CapturePanel ctx={ctx} onDone={noop} start={{ info, cmd, now: NOW, ...start }} />)

const checks = [
  ['the form becomes what the server is asked', () => {
    same(namespacesOf(' pxc, op  pxc\nweb '), ['pxc', 'op', 'web']); same([toggleNamespace('pxc', 'op'), toggleNamespace('pxc, op', 'pxc')], ['pxc, op', 'op'])
    same(['', ' 500 ', '0', 'ten', '-1', '1.5'].map(linesOf), [0, 500, 0, null, null, null])
    same(optionsOf(FORM), { namespaces: [], resource: '', noSummaries: false, logLines: 0, noExtra: false })
    same(optionsOf({ ...FORM, ns: 'db', summaries: false, lines: '50', extra: false }), { namespaces: ['db'], resource: '', noSummaries: true, logLines: 50, noExtra: true })
    same(optionsOf({ ...FORM, lines: 'x' }).logLines, -1, 'the server refuses it in words')
    same(queryOf('kc:2', { ...FORM, ns: 'a b' }), { src: 'kc:2', clusters: 0, ns: 'a,b', resource: '', nosummaries: '', lines: '', noextra: '' })
    same(optionsText(FORM), 'all namespaces · with database summaries · whole logs')
    same(optionsText({ ...FORM, ns: 'a b c d', resource: 'pxc', summaries: false, lines: '5000' }), '4 namespaces · resource pxc · without database summaries · last 5,000 lines of each log')
  }],
  ['names and times', () => {
    same(info.clusters.map(clusterName), ['lab · k3d-01', 'edge · kube', 'Production'])
    same(info.clusters.map(clusterDetail), ['Percona XtraDB Cluster · K3D', 'Percona Server for MongoDB, CloudNativePG · Kubeadm', 'By kubeconfig · 10.1.1.1:6443'])
    same([elapsed(at(5), NOW), elapsed(at(75), NOW), elapsed('x', NOW)], ['5 s', '1 min 15 s', ''])
    same([jobSay(null), jobSay({ status: 'idle' })], [null, null])
    same(jobSay({ status: 'done', message: 'cluster-dump.tar.gz ready (1.2 MB)', started: at(75), finished: at(5) }).text, 'Cluster-dump.tar.gz ready (1.2 MB). It took 1 min 10 s.')
  }],
  ['the panel: clusters, folded options, the command', () => {
    const s = panel()
    has(s, 'lab · k3d-01', 'edge · kube', 'Another cluster, by its kubeconfig', 'not stored', 'all namespaces · with database summaries', '--namespace pxc', 'DBCanvas takes the others out', 'For 3.6', 'percona-toolkit 3.7 and later', 'aria-expanded="false"')
    return not(s, 'Log lines per container', 'Paste it here', 'undefined')
  }],
  ['a cluster that is being captured says how far it is, and cannot be started again', () => {
    const s = has(panel({ picked: 'live:4/f2' }), 'Collecting, 1 min 12 s, 3.1 MB written.', 'Started 1 min 15 s ago', 'It goes on if you leave this page', 'A capture of this cluster is running')
    return has(s, 'disabled=""')
  }],
  ['a capture that failed says why', () => has(panel({ picked: 'kc:2' }), 'role="alert"', 'The capture failed', 'The collector wrote no archive. It said: Unauthorized.')],
  ['another cluster: the kubeconfig comes first', () => {
    const s = has(panel({ picked: 'kubeconfig' }), 'Paste it here, or drop its file', 'kubectl config view --raw --flatten --minify', 'not written to a disk, a log or the database', 'Paste a kubeconfig that can be used first')
    has(html(<CapturePanel ctx={ctx} start={{ info: { ...info, clusters: [] }, cmd }} />), 'No Kubernetes cluster is running', 'Paste it here')
    return s
  }],
  ['what a kubeconfig holds', () => {
    const contexts = [{ name: 'prod', server: 'https://10.1.1.1:6443', user: 'admin' }, { name: 'eks', problem: 'this kubeconfig signs in by running a program' }]
    has(html(<Kubeconfig onChange={noop} start={{ contexts, context: 'prod', version: 'v1.33.4' }} />), 'It answers: Kubernetes v1.33.4 at https://10.1.1.1:6443, as admin.', 'eks (cannot be used)')
    return has(html(<Kubeconfig onChange={noop} start={{ contexts, context: 'eks', problem: 'this kubeconfig signs in by running a program, which DBCanvas does not do' }} />), 'This kubeconfig signs in by running a program, which DBCanvas does not do.')
  }],
  ['the options in full', () => {
    const s = html(<Options form={{ ...FORM, ns: 'pxc' }} set={noop} resources={info.resources} namespaces={['pxc', 'web', 'kube-system']} />)
    has(s, 'aria-pressed="true"', 'without it the operator’s log is missing', 'never their values', 'Percona XtraDB Cluster (pxc)', 'up to 20 minutes')
    has(html(<Options form={{ ...FORM, lines: 'x' }} set={noop} extra={false} namespacesSay="this access may not list the namespaces" />), 'A whole number', 'aria-invalid="true"', 'only added for clusters DBCanvas runs', 'could not be listed')
    return s
  }],
  ['the command, and what is wrong with the options', () => {
    has(html(<Command ctx={ctx} problem={'"--x" is not a namespace\'s name'} />), 'role="alert"', 'is not a namespace')
    same(html(<Command ctx={ctx} />), '')
    return has(html(<Command ctx={ctx} commands={cmd.commands.slice(0, 1)} />), 'Copy the collector', 'in place of kubeconfig.yaml')
  }],
  ['a finished capture opens, with what was cut', () => {
    const job = { status: 'done', dump: 12, message: 'cluster-dump.tar.gz ready (1.2 MB)', started: at(75), finished: at(5), warnings: ['Left out: what the collector wrote of 4 other namespaces.', 'Nothing of the namespace gone is in the capture. Is that its name?'] }
    has(html(<Job job={{ ...job, warnings: [] }} onOpen={noop} />), 'The capture is kept', 'Open it')
    return has(html(<Job job={job} title="lab · k3d-01" onOpen={noop} />), '2 things to know about it', 'Is that its name?', 'lab · k3d-01')
  }],
  ['before the server answered', () => has(html(<CapturePanel ctx={ctx} />), 'Looking for clusters')],
]

export default function run(check) { for (const [name, fn] of checks) check(`operator summary, capture: ${name}`, () => fn() || 'ok') }
