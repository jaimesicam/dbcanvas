// What the Passes tab is given on a PXC 1.20.0 cluster: names, steps, files and messages are the
// operator's own (pkg/controller/pxc: controller.go, users.go, upgrade.go).
export const T0 = Date.parse('2026-12-23T04:51:18.138Z')
const R = 'pxc.(*ReconcilePerconaXtraDBCluster)'
const F = 'pkg/controller/pxc'
const step = (id, name, func, file, line, hint, more = {}) => ({ id, name, func: `${R}.${func}`, file: `${F}/${file}`, line, hint, from: 'curated', ...more })
const derived = (func, file, line) => ({ id: func, name: func, func: `${R}.${func}`, file: `${F}/${file}`, line, from: 'derived' })

export const controllers = [
  { name: 'pxc-controller', label: 'PXC cluster', kind: 'PerconaXtraDBCluster', main: true, reconcile: `${R}.Reconcile`, file: `${F}/controller.go`, line: 236, steps: [
    step('defaults', 'Read the resource', 'setCRVersion', 'controller.go', 276, 'Get the custom resource, fill in defaults, check the version'),
    step('users', 'Users', 'reconcileUsers', 'users.go', 53, 'System users and their passwords', { steps: [derived('updateUsers', 'users.go', 147), derived('handleRootUser', 'users.go', 197), derived('handleMonitorUser', 'users.go', 397)] }),
    step('tls', 'Certificates', 'reconcileSSL', 'tls.go', 28, 'TLS Secrets and cert-manager issuers'),
    step('deploy', 'Deploy', 'deploy', 'controller.go', 392, 'StatefulSets, Services, PodDisruptionBudgets'),
    step('smart', 'Smart update', 'smartUpdate', 'upgrade.go', 193, 'Which pod restarts next, and why', { steps: [derived('applyNWait', 'upgrade.go', 304), derived('waitPXCSynced', 'upgrade.go', 464), derived('waitPodRestart', 'upgrade.go', 494)] }),
    step('backups', 'Backups', 'reconcileBackups', 'backup.go', 30, 'Scheduled backups and their cron entries'),
    { ...step('asm', 'Autoscale storage', 'reconcileStorageResize', '', 0, ''), why: 'no function of this name in 1.20.0' },
    step('status', 'Status', 'updateStatus', 'status.go', 23, 'What the custom resource reports back'),
  ] },
  { name: 'pxcbackup-controller', label: 'Backup', kind: 'PerconaXtraDBClusterBackup', reconcile: 'pxcbackup.(*ReconcilePerconaXtraDBClusterBackup).Reconcile', steps: [] },
  { name: 'pxcrestore-controller', label: 'Restore', kind: 'PerconaXtraDBClusterRestore', reconcile: 'pxcrestore.(*ReconcilePerconaXtraDBClusterRestore).Reconcile', steps: [] },
]

const uuid = (n) => `26f6${String(n).padStart(4, '0')}-8d1c-4c43-9a55-0c1f4a7d2e90`
const resync = { text: 'Resync, every 5 s', how: 'inferred', kind: 'resync' }
let n = 0
const pass = (ago, more) => { n++; return { id: `p${n}`, how: 'log', controller: 'pxc-controller', object: 'default/odpxc', kind: 'PerconaXtraDBCluster', start: T0 - ago * 1000, durMs: 412, why: resync, did: 'No change', tone: 'quiet', class: 'quiet', writes: 0, reconcileID: uuid(n), ...more } }
const quiet = (from, count) => Array.from({ length: count }, (_, i) => pass(from + i * 5.4, { how: 'metrics', durMs: 390 + (i % 5) * 14, reconcileID: '' }))

export const passes = [
  pass(0, { why: { text: 'Pod odpxc-pxc-2 changed', how: 'inferred', kind: 'change', candidates: ['Pod odpxc-pxc-2 changed', 'Secret internal-odpxc changed'] }, durMs: 2310, did: 'Updated StatefulSet odpxc-pxc: rolling restart began', tone: 'warn', class: 'changes', writes: 2 }),
  ...quiet(5, 9),
  pass(51, { why: { text: 'Secret odpxc-secrets changed', how: 'read', kind: 'change' }, durMs: 1870, did: 'reconcileUsers: password of monitor changed on 3 pods', tone: 'ok', class: 'changes', writes: 3 }),
  pass(57, { controller: 'pxcbackup-controller', object: 'default/backup1', kind: 'PerconaXtraDBClusterBackup', why: { text: 'PerconaXtraDBClusterBackup backup1 created', how: 'read', kind: 'change' }, durMs: 200, did: 'Created Job xb-backup1; state Starting', tone: 'ok', class: 'changes', writes: 2 }),
  pass(70, { why: { text: 'Forced from DBCanvas (annotation)', how: 'read', kind: 'forced' }, durMs: 440 }),
  pass(89, { why: { text: 'Retry after an error, backing off', how: 'inferred', kind: 'retry' }, durMs: 65020, err: 'reconcile users: manage sys users: handle monitor user: dial tcp 10.42.1.14:33062: i/o timeout', did: 'reconcile users: manage sys users: handle monitor user: dial tcp 10.42.1.14:33062: i/o timeout', tone: 'danger', class: 'errors', requeue: 'after 5 s' }),
  pass(103, { why: { text: 'spec.pxc.size 3 → 5', how: 'read', kind: 'change' }, durMs: 930, did: 'Scaled StatefulSet odpxc-pxc to 5; status initializing', tone: 'ok', class: 'changes', writes: 2 }),
  ...quiet(110, 22),
]

const run = (id, name, func, startUs, durUs, depth = 0) => ({ step: id, name, func: `${R}.${func}`, depth, startUs, durUs })
export const traced = [0, 1, 2].map((i) => ({ ...pass(-10 - i * 6, { how: 'traced', durMs: 2300 + i * 10, why: { text: 'ConfigMap odpxc-pxc changed', how: 'traced', kind: 'change' }, did: 'Updated StatefulSet odpxc-pxc', class: 'changes', tone: 'ok', writes: 1 }),
  steps: [run('defaults', 'Read the resource', 'setCRVersion', 0, 12000), run('users', 'Users', 'reconcileUsers', 12000, 310000 + i * 1000), run('users.root', 'handleRootUser', 'handleRootUser', 13000, 90000, 1), run('tls', 'Certificates', 'reconcileSSL', 322000, 40000), run('deploy', 'Deploy', 'deploy', 362000, 620000), run('smart', 'Smart update', 'smartUpdate', 982000, 1200000 + i * 5000), run('status', 'Status', 'updateStatus', 2200000, 95000)] }))

const kv = (o) => Object.entries(o).map(([name, value]) => ({ name, value }))
const line = (ms, level, msg, id, fields = {}, more = {}) => {
  const at = T0 + ms
  const f = { controller: 'pxc-controller', controllerGroup: 'pxc.percona.com', controllerKind: 'PerconaXtraDBCluster', namespace: 'default', name: 'odpxc', reconcileID: uuid(id), ...fields }
  return { at, level, msg, raw: `${new Date(at).toISOString()}\t${level.toUpperCase()}\t${msg}\t${JSON.stringify(f)}`, kv: kv(f), controller: 'pxc-controller', object: 'default/odpxc', reconcileID: uuid(id), ...more }
}
export const oplog = [
  line(-89000, 'error', 'Reconciler error', 14, {}, { err: 'reconcile users: manage sys users: handle monitor user: dial tcp 10.42.1.14:33062: i/o timeout' }),
  line(-51000, 'info', 'Password changed, updating user', 11, { user: 'monitor' }),
  line(-50400, 'info', 'Password updated', 11, { user: 'monitor' }),
  line(-49900, 'info', 'Internal secrets updated', 11, { user: 'monitor' }),
  line(0, 'info', 'statefulSet was changed, run smart update', 1),
  line(210, 'info', 'primary pod', 1, { pod: 'odpxc-pxc-0.odpxc-pxc.default' }),
  line(480, 'info', 'apply changes to secondary pod', 1, { pod: 'odpxc-pxc-2' }),
]

export const errors = [
  { key: 'e1', text: 'reconcile users: manage sys users: handle monitor user: dial tcp <address>: i/o timeout', sample: oplog[0].raw, count: 3, first: T0 - 104000, last: T0 - 89000, step: 'Users', controller: 'pxc-controller', object: 'default/odpxc' },
  { key: 'e2', text: 'failed to update cr finalizers', sample: 'failed to update cr finalizers', count: 1, first: T0 - 400000, last: T0 - 400000, controller: 'pxc-controller', object: 'default/odpxc' },
]
export const loops = [{ controller: 'pxc-controller', object: 'default/odpxc', kind: 'StatefulSet', name: 'odpxc-pxc', count: 14, field: 'spec.template.metadata.annotations', managers: ['percona-xtradb-cluster-operator', 'kubectl-annotate'], first: T0 - 90000, last: T0 }]
export const tiles = { perMin: 13.2, byController: [{ controller: 'pxc-controller', perMin: 12 }, { controller: 'pxcbackup-controller', perMin: 1.2 }], errors10m: 3, commonest: 'handle monitor user: i/o timeout', queue: 0, workers: 3 }
export const recipes = [
  { id: 'restart', title: 'Why did the operator restart my pods?', level: 'trace' },
  { id: 'initializing', title: 'Why is the cluster stuck in initializing?', level: 'watch + snapshot' },
  { id: 'smart', title: 'Why is smart update not moving on?', level: 'trace' },
  { id: 'password', title: 'A password change is not applied', level: 'trace' },
  { id: 'backup', title: 'The backup stays in Starting', level: 'step' },
]
export const target = { src: 'live:3/f1', operator: 'pxc', operatorVer: '1.20.0', level: 'step', controllers }
export const card = { controller: 'pxc-controller', object: 'default/odpxc', why: { text: 'ConfigMap odpxc-pxc changed', how: 'traced' }, here: 'applyNWait', frame: 3,
  steps: [run('defaults', '', 'setCRVersion', 0, 12000), run('users', '', 'reconcileUsers', 12000, 310000), run('deploy', '', 'deploy', 362000, 620000), run('smart', '', 'smartUpdate', 982000, -1)] }

const noop = () => {}
const never = () => new Promise(() => {})
export const ctxOf = (over = {}) => ({
  src: target.src, target, targets: [target], state: { status: 'watching', level: 'watch', markers: [], groups: {}, queues: [], stoppedMs: 0 }, level: 'watch', driving: true,
  api: { passes: never, pass: never, map: never, recipes: never, fromLog: never, comparePasses: never }, call: never, send: never, attached: never, session: { reload: noop },
  passes, tiles, errors, loops, controllers, oplog, log: [], loading: false, error: '', tab: 'passes', setTab: noop, goto: noop, openPass: noop, notify: noop, ...over,
})
