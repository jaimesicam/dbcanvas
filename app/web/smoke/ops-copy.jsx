// Operator Summary: Deploy a copy and Make it happen. The plan is what the server answers for the
// fixture cluster-dump-partial (its changes shortened); the scenario is opsmake.go's.
import { renderToString } from 'react-dom/server'
import { opsUrl } from '../src/lib/opsApi.js'
import CopyDialog, { Changes, Copies, Issues, Job, MadeBody, MakeBody, Options, PlanBody, Scenario, copyParams } from '../src/pages/opsum/CopyDialog.jsx'
import { ctxOf } from './ops-shell.jsx'

const html = (el) => renderToString(el).replace(/<!-- -->/g, '').replace(/&#x27;/g, "'").replace(/&quot;/g, '"').replace(/&amp;/g, '&')
const has = (s, ...w) => { for (const x of w) if (!s.includes(x)) throw new Error(`missing "${x}" in ${s.slice(0, 1600)}`); return s }
const not = (s, ...w) => { for (const x of w) if (s.includes(x)) throw new Error(`"${x}" should not be in ${s.slice(0, 1600)}`); return s }
const noop = () => {}

const plan = {
  ok: true, cluster: 'default/PerconaXtraDBCluster/cluster1', name: 'copy-cluster1', says: 'A K3D cluster with the Percona Operator for MySQL (PXC) 1.20.0. Secrets are generated, not copied.',
  options: { name: 'copy-cluster1', nodes: 1, cpus: 4, memoryGb: 8, storageGb: 5, backup: true, monitor: true, perfsim: false, delve: false, vault: false },
  can: { backup: '', monitor: '', perfsim: '', delve: '', vault: 'The captured cluster uses no key server, such as Vault or OpenBao.' },
  changes: [
    { key: 'backup', kind: 'changed', what: 'Where backups go', was: 'seaweedfs (http://sw-01.example.net:8333)', now: 'SeaweedFS, storage "seaweedfs"', why: 'The copy must not write to the captured cluster\'s store.', paths: ['a', 'b', 'c', 'd', 'e'] },
    { key: 'place', kind: 'removed', what: 'Rules about which nodes a pod may use', was: 'nodeSelector', why: 'K3D\'s nodes have none of these labels.' },
  ],
  issues: [{ level: 'warning', message: 'K3D cluster cluster1 is allotted much of this host' }],
  copies: [{ stack: 4, name: 'copy-cluster1-old', frame: 'f', status: 'running', ready: true }, { stack: 5, name: 'mine', frame: 'f', status: 'not deployed', ready: false }],
  file: '# A copy of default/cluster1\napiVersion: dbcanvas/v1\n',
}
const oom = { id: 'oom', title: 'A member is killed for memory', what: 'Fills the memory of one member.', shows: 'OOMKilled.', undoes: 'Takes the limit away again.', steps: [{ title: 'Fill the memory', cmd: 'kubectl exec POD' }], undo: [{ title: 'Put it back' }] }
const galera = { id: 'galera-down', title: 'Every member goes down', not: 'Only Percona XtraDB Cluster needs it.', steps: [], undo: [] }

const checks = [
  ['the plan: what differs, the options with their reasons, the copies there are', () => {
    const s = html(<PlanBody ctx={ctxOf()} plan={plan} file={plan.file} setFile={noop} onOptions={noop} onMake={noop} onOpen={noop} />)
    has(s, 'Secrets are generated, not copied', 'It is not the captured cluster', 'What was changed (2)', 'The stack file', 'Deploy the copy', 'Make the stack, deploy later', 'The captured cluster uses no key server, such as Vault or OpenBao.', 'Run the operator under Delve', 'copy-cluster1-old', 'Make a problem happen on it', 'Take note')
    not(s, 'Write the stack file again', 'It was changed')
    return s
  }],
  ['a cluster that cannot be copied is one sentence, with nothing to press', () => not(has(html(<PlanBody ctx={ctxOf()} plan={{ ok: false, why: 'Pick a cluster first: a copy is made of one cluster.', changes: [] }} file="" />), 'Pick a cluster first'), '<button')],
  ['changes and issues', () => {
    has(html(<Changes changes={plan.changes} />), 'Changed', 'Removed', 'and 2 more', 'nodeSelector', 'K3D\'s nodes have none'); has(html(<Issues issues={[{ level: 'error', message: 'no k3d' }]} />), 'To put right', 'no k3d')
    if (html(<Issues issues={null} />) !== '') throw new Error('no issues draw nothing')
    has(html(<Copies copies={plan.copies.slice(0, 1)} onOpen={noop} />), 'There is a copy'); has(html(<Options plan={plan} onOptions={noop} />), 'Volumes up to, GiB', 'value="copy-cluster1"')
  }],
  ['an error keeps the deploy button off', () => { const s = html(<PlanBody ctx={ctxOf()} plan={{ ...plan, issues: [{ level: 'error', message: 'x' }] }} file={plan.file} setFile={noop} onMake={noop} />); if (!/disabled=""[^>]*>Deploy the copy/.test(s)) throw new Error('it can be pressed') }],
  ['the options reach the server', () => { const u = opsUrl('copy', { src: 'dump:1', ...copyParams(plan.options) }); has(u, 'options=1', 'memoryGb=8', 'backup=1'); not(u, 'perfsim', 'vault'); return u }],
  ['after it is made', () => {
    has(html(<MadeBody made={{ stackId: 9, name: 'copy-cluster1', deployed: true }} at={null} onStack={noop} onMake={noop} />), 'Being deployed', 'takes some minutes', 'Open the stack')
    has(html(<MadeBody made={{ stackId: 9, name: 'c', deployed: true }} at={{ status: 'running', ready: true }} problem={{ id: 'a' }} onStack={noop} onMake={noop} />), 'Make this problem happen')
    has(html(<MadeBody made={{ stackId: 9, name: 'c', deployed: false, problem: 'did not start' }} at={null} onStack={noop} />), 'Not deployed', 'did not start')
  }],
  ['make it happen: the wanted one first, what is in effect, and why not', () => {
    const v = { id: 'oom', copies: [], scenarios: [galera, oom], job: { title: oom.title, action: 'do', status: 'running', steps: [{ title: 'Pick a member', state: 'done', said: 'cluster1-pxc-2' }, { title: 'Fill the memory', state: 'running' }, { title: 'x' }] } }
    const s = html(<MakeBody ctx={ctxOf()} v={v} name="copy-cluster1" running onAct={noop} />)
    has(s, 'breaks stack', 'the captured cluster is never touched', 'Being made to happen', 'cluster1-pxc-2', 'At work', 'To do', 'What you will see', 'A run is at work', 'Other problems')
    has(html(<MakeBody ctx={ctxOf()} v={{ ...v, job: null, scenarios: [galera, { ...oom, made: '2026-12-23T00:00:00Z' }] }} name="c" onAct={noop} />), 'In effect', 'Undo it')
    has(html(<Scenario ctx={ctxOf()} s={galera} name="c" open onAct={noop} />), 'Only Percona XtraDB Cluster'); has(html(<Scenario ctx={ctxOf()} s={oom} name="c" open other="An image" onAct={noop} />), '"An image" is still in effect')
    has(html(<MakeBody ctx={ctxOf()} v={{ id: 'disk-full', why: 'DBCanvas does not fill a disk on purpose.', scenarios: [oom] }} name="c" onAct={noop} />), 'does not fill a disk')
    has(html(<Job job={{ title: 'a', action: 'do', status: 'failed', error: 'no', steps: [] }} />), 'Stopped halfway', 'Undo puts it back')
    return s
  }],
  ['the dialog itself', () => html(<CopyDialog ctx={ctxOf()} problem={null} onClose={noop} />)],
]

export default function run(check) { for (const [name, fn] of checks) check(`operator summary, copy: ${name}`, () => fn() || 'ok') }
