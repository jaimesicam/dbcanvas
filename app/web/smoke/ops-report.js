// A report of Operator Summary, made by hand to the types of app/opstypes.go: cluster1, whose buffer pool is larger than its
// memory limit, whose backups fail and whose TLS ends in 12 days. For the checks of ops-shell.jsx and the other parts'.
const D = (s) => Date.parse(s)
export const AT = D('2026-12-22T06:06:00Z')
const ref = (kind, name, ns = 'pxc') => ({ kind, ns, name })
const pod = (name, tone, state, part, more) => ({ obj: ref('Pod', name), tone, state, part, ...more })
const cite = (claim, file, line, lines, mark, more) => ({ claim, file, line, excerpt: lines.map((t, i) => ({ n: line - lines.length + 1 + i, t, ...(i === lines.length - 1 && mark ? { mark } : {}) })), ...more })

const oom = {
  id: 'oom-cluster1-pxc-1', sig: 'oom-setting:Pod/pxc', rule: 'oom-setting', severity: 'critical', stake: 'redundancy lost', now: true, cluster: 'pxc/PerconaXtraDBCluster/cluster1',
  title: 'cluster1-pxc-1 is killed for memory, again and again', detail: 'The buffer pool was raised to 3 GB at 05:10 UTC; the container may use 2 Gi.', rank: 'two of three members: one more loss stops writes',
  since: D('2026-12-22T05:12:00Z'), obj: ref('Pod', 'cluster1-pxc-1'), objs: [ref('Pod', 'cluster1-pxc-1'), ref('StatefulSet', 'cluster1-pxc'), ref('ConfigMap', 'cluster1-pxc')],
  steps: [
    { role: 'cause', title: 'innodb_buffer_pool_size 3G is larger than the limit 2Gi', detail: 'ConfigMap cluster1-pxc', trust: 'recorded', at: D('2026-12-22T05:10:00Z'), obj: ref('ConfigMap', 'cluster1-pxc'), evidence: [
      cite('The configuration sets a 3 GB buffer pool.', 'pxc/configmaps.yaml', 118, ['  init.cnf: |', '    [mysqld]', '    innodb_buffer_pool_size=3G'], 'innodb_buffer_pool_size=3G', { obj: ref('ConfigMap', 'cluster1-pxc') }),
      cite('The container may use 2 Gi.', 'pxc/pods.yaml', 2291, ['      limits:', '        memory: 2Gi'], '2Gi', { obj: ref('Pod', 'cluster1-pxc-1') })] },
    { role: 'consequence', title: 'cluster1-pxc-1 is OOMKilled', detail: '14 restarts; the last was OOMKilled at 06:05 UTC', trust: 'recorded', obj: ref('Pod', 'cluster1-pxc-1'), evidence: [
      cite('Kubernetes killed the container for memory.', 'pxc/pods.yaml', 2340, ['      terminated:', '        reason: OOMKilled'], 'OOMKilled', { obj: ref('Pod', 'cluster1-pxc-1'), at: D('2026-12-22T06:05:11Z') })] },
    { role: 'risk', title: 'cluster1-pxc-0 and cluster1-pxc-2 will follow', detail: 'At their next restart they load 3 GB too', trust: 'inferred', rule: 'same-config', evidence: [] },
  ],
  explains: ['f1', 'f2'], alternatives: [{ what: 'A memory leak, not the buffer pool.', why: 'Ruled out if memory at each kill is close to 2 Gi within minutes of start.', cmd: 'kubectl logs cluster1-pxc-1 -c pxc --previous | tail -50' }],
  next: [{ title: 'Set memory in the custom resource.', text: 'The operator owns the StatefulSet; a limit changed there by hand is put back.', cmd: "kubectl -n pxc patch pxc cluster1 --type merge -p '{}'", doc: 'https://docs.percona.com/percona-operator-for-mysql/pxc/' }, { title: 'Or take the buffer pool out of the configuration.' }],
  ask: [{ what: 'The log of the container that was killed.', cost: 'the reason for the last exit', cmd: 'kubectl logs cluster1-pxc-1 -c pxc --previous' }],
  seenIn: [{ dump: 7, name: 'case-lab', at: '2026-12-11T08:00:00Z' }], known: [{ key: 'K8SPXC-1', url: 'https://perconadev.atlassian.net/browse/K8SPXC-1', title: 'An example entry', fixed: '1.21.0', checked: '2026-12-01 on 1.20.0' }], makeIt: 'oom',
}
const backups = { id: 'backup-secret', sig: 'secret-absent:Secret/backup', rule: 'secret-absent', severity: 'critical', stake: 'data at risk', now: true, cluster: oom.cluster, title: 'No backup has succeeded for three days', detail: 'The Secret the storage names does not exist.',
  since: D('2026-12-19T18:00:00Z'), obj: ref('Secret', 's3-backup-creds'), objs: [ref('PerconaXtraDBClusterBackup', 'cron-1')], steps: [{ role: 'cause', title: 'Secret s3-backup-creds not found', trust: 'recorded', evidence: [] }], explains: ['f3'], next: [{ title: 'Create the Secret.' }] }
const tls = { id: 'tls', sig: 'cert:Secret/ssl', rule: 'cert', severity: 'warning', stake: 'a deadline', now: true, cluster: oom.cluster, title: 'TLS expires in 12 days and nothing will renew it', since: D('2027-01-03T00:00:00Z'), obj: ref('Secret', 'cluster1-ssl'), steps: [] }

export const report = {
  src: 'dump:12', name: 'cluster1', capturedAt: AT, cluster: oom.cluster, logBundle: 'b1', counts: { lint: 4, objects: 120, files: 214 },
  dump: { id: 12, stackId: 3, frameId: 'f1', stackName: 'case-lab', cluster: 'cluster1', operator: 'pxc', capturedAt: '2026-12-22T06:06:00Z', sizeBytes: 5400000, note: 'After the outage' },
  clusters: [{ id: oom.cluster, label: 'pxc/cluster1', engine: 'pxc', ns: 'pxc', state: 'initializing' }, { id: 'app/PerconaXtraDBCluster/other', label: 'app/other', engine: 'pxc', ns: 'app', state: 'ready' }],
  account: { headline: 'Percona Operator for MySQL (PXC) 1.20.0 · PXC 8.4.11 · Kubernetes 1.34', plain: '', read: 'Read from 214 files. 3 of 4 findings are explained by the three problems below.', healthy: false, pieces: [
    { t: 'cluster1 is serving on ' }, { t: 'two of three members', bold: true }, { t: '. ' }, { t: 'cluster1-pxc-1 has been killed for memory since 05:12 UTC', problem: oom.id }, { t: '.' }] },
  tiles: [['nodes', 'Nodes', 'good', '3 Ready', 'no pressure reported', 'security'], ['workloads', 'Workloads', 'bad', '1 of 4 short', 'cluster1-pxc 2 of 3', 'objects'], ['pods', 'Pods', 'bad', '1 failing', '11 healthy', 'objects'], ['database', 'Database', 'warn', 'Primary, 2 of 3', 'pxc-1 not synced', 'database'],
    ['backups', 'Backups', 'bad', '3 days old', 'last good 19 Dec 02:00 UTC', 'backups'], ['certificates', 'Certificates', 'warn', '12 days', 'no renewal set up', 'security'], ['operator', 'Operator', 'none', 'No log', 'not in the capture', 'operator']].map(([key, label, tone, value, hint, tab]) => ({ key, label, tone, value, hint, tab })),
  problems: [backups, oom, tls],
  findings: [{ id: 'f1', severity: 'critical', title: 'Pod cluster1-pxc-1 is crash-looping', obj: ref('Pod', 'cluster1-pxc-1'), evidence: [{ claim: 'x', file: 'pxc/pods.yaml', line: 2340 }] }, { id: 'f2', severity: 'critical', title: 'StatefulSet cluster1-pxc is 2 of 3', obj: ref('StatefulSet', 'cluster1-pxc') },
    { id: 'f3', severity: 'critical', title: 'Backup cron-1 failed' }, { id: 'f4', severity: 'note', title: 'cluster1-haproxy allows no disruptions', obj: ref('PodDisruptionBudget', 'cluster1-haproxy') }],
  folds: [{ key: 'unexplained', label: '1 finding not explained', text: 'cluster1-haproxy allows no disruptions', ids: ['f4'] }, { key: 'startup', label: 'Start-up, folded', text: '8 lines from the first bootstrap read as normal creation', lines: ['wsrep: no nodes coming from primary component'] }, { key: 'healthy', label: 'Healthy', text: 'HAProxy 3 of 3 · storage bound' }],
  nodes: [{ name: 'node-a', ready: true, pods: [pod('cluster1-pxc-0', 'good', 'Running', 'cluster1-pxc')] }, { name: 'node-b', ready: true, pods: [pod('cluster1-pxc-1', 'bad', 'OOMKilled', 'cluster1-pxc'), pod('cluster1-haproxy-1', 'good', 'Running', 'cluster1-haproxy')] }],
  db: { cluster: oom.cluster, engine: 'pxc', title: 'Galera state from each member’s files and summary.', lead: 'Primary component of 2.', tone: 'warn', members: [{ name: 'cluster1-pxc-0', obj: ref('Pod', 'cluster1-pxc-0'), state: 'Synced', tone: 'good', pos: '48211', how: 'summary', cells: [{ label: 'Bootstrap', value: 'safe' }] }, { name: 'cluster1-pxc-1', obj: ref('Pod', 'cluster1-pxc-1'), state: 'Crashed', tone: 'bad', pos: '-1', how: 'grastate.dat' }],
    joins: [{ rule: 'mem', k8s: '2Gi', db: '3G', reading: 'too small', tone: 'bad', cites: [] }], recover: { needed: false, why: 'If both remaining members stop, start from cluster1-pxc-0.', steps: [] } },
  missing: [{ what: 'Services and endpoints.', why: 'The collector does not write them.', cost: 'whether traffic reaches the pods', cmd: 'kubectl get svc,endpointslices -n pxc -o yaml' }],
  coverage: { files: 230, read: 214, bytes: 5400000, line: '214 files read · 3 pods without logs', collector: 'pt-k8s-debug-collector 3.7', notes: ['node-b was not listed'], errors: [{ what: 'mysql summary of cluster1-pxc-1', cost: 'the settings it runs with' }] },
}
export const healthy = { ...report, cluster: 'all', clusters: report.clusters.slice(1), account: { headline: 'PXC', healthy: true, pieces: [{ t: 'other is healthy.' }], plain: 'other is healthy.', read: 'Read from 98 files.' }, tiles: report.tiles.map((t) => ({ ...t, tone: 'good' })), problems: [], findings: [report.findings[3]], folds: report.folds }
