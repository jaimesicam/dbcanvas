// A made-up twenty minutes of a PXC cluster: a backup starts, node-c is drained, a pod cannot be
// placed, the watcher loses sight for a minute, the node comes back. For the checks of the
// recorder, the changes and the replay (smoke/k8s-time.jsx).

export const T0 = Date.parse('2026-12-22T13:00:00Z')
const at = (min, s = 0, ms = 0) => T0 + min * 60e3 + s * 1000 + ms

const pod = (n, extra = {}) => ({ uid: `u-pxc-${n}`, kind: 'Pod', namespace: 'pxc', name: `cluster1-pxc-${n}`, tone: 'ok', summary: 'Running 3/3', owner: 'StatefulSet/cluster1-pxc', ownerUid: 'u-sts', node: `node-${'abc'[n]}`,
  props: [{ key: 'Phase', value: 'Running' }, { key: 'Ready', value: '3/3' }], ...extra })

export function boardAt(t) {
  const down = t >= at(2, 12)
  const back = t >= at(17)
  return {
    at: new Date(t).toISOString(), source: 'recording', namespaces: ['pxc'], kinds: ['Node', 'Pod', 'StatefulSet'],
    objects: [
      { uid: 'u-node-c', kind: 'Node', namespace: '', name: 'node-c', tone: down && !back ? 'warn' : 'ok', summary: 'Ready', props: [{ key: 'Schedulable', value: down && !back ? 'false' : 'true' }] },
      { uid: 'u-sts', kind: 'StatefulSet', namespace: 'pxc', name: 'cluster1-pxc', tone: down && !back ? 'warn' : 'ok', summary: down && !back ? '2/3' : '3/3', props: [{ key: 'Ready', value: down && !back ? '2/3' : '3/3', tone: down && !back ? 'warn' : '' }] },
      pod(0), pod(1),
      ...(down ? (t >= at(2, 13) ? [pod(2, { uid: 'u-pxc-2b', tone: back ? 'ok' : 'warn', summary: back ? 'Running 3/3' : 'Pending', node: back ? 'node-c' : '' })] : []) : [pod(2)]),
    ],
    edges: [0, 1].map((n) => ({ from: 'u-sts', to: `u-pxc-${n}`, type: 'owns' })).concat(down ? [{ from: 'u-sts', to: 'u-pxc-2b', type: 'owns' }] : [{ from: 'u-sts', to: 'u-pxc-2', type: 'owns' }]),
    notes: {}, roles: {}, usage: {}, nodes: [], risks: [], volumes: [], operations: [],
  }
}

export function journal() {
  const out = []
  const push = (t, e) => out.push({ seq: out.length + 1, t, ...e })
  const P = { kind: 'Pod', ns: 'pxc' }
  push(at(0, 2), { op: 'add', uid: 'u-job', kind: 'Job', ns: 'pxc', name: 'xb-cron-cluster1-s3', tone: 'ok', by: 'cronjob-controller' })
  push(at(2, 11), { op: 'mod', uid: 'u-node-c', kind: 'Node', name: 'node-c', tone: 'warn', wasTone: 'ok', spec: true, by: 'kubectl-drain', changes: [{ key: 'Schedulable', from: 'true', to: 'false', tone: 'warn' }, { key: 'spec.unschedulable', to: 'true' }] })
  push(at(2, 12), { op: 'del', uid: 'u-pxc-2', ...P, name: 'cluster1-pxc-2', wasTone: 'ok' })
  push(at(2, 12, 90), { op: 'del', uid: 'u-ha-2', ...P, name: 'cluster1-haproxy-2', wasTone: 'ok' })
  push(at(2, 13), { op: 'mod', uid: 'u-sts', kind: 'StatefulSet', ns: 'pxc', name: 'cluster1-pxc', tone: 'warn', wasTone: 'ok', by: 'kube-controller-manager', changes: [{ key: 'Ready', from: '3/3', to: '2/3', tone: 'warn' }] })
  push(at(2, 13, 20), { op: 'add', uid: 'u-pxc-2b', ...P, name: 'cluster1-pxc-2', tone: 'warn', by: 'kube-controller-manager' })
  push(at(2, 14), { op: 'mod', uid: 'u-pdb', kind: 'PodDisruptionBudget', ns: 'pxc', name: 'cluster1-pxc', tone: 'bad', wasTone: 'ok', by: 'kube-controller-manager', changes: [{ key: 'Disruptions allowed', from: '1', to: '0', tone: 'bad' }] })
  const failed = (n) => ({ op: 'event', uid: 'u-pxc-2b', ...P, name: 'cluster1-pxc-2', event: { uid: 'ev1', type: 'Warning', reason: 'FailedScheduling', count: n, message: '0/3 nodes are available: 1 node(s) were unschedulable, 2 node(s) had volume node affinity conflict.', source: 'default-scheduler', kind: 'Pod', namespace: 'pxc', name: 'cluster1-pxc-2' } })
  push(at(2, 15), failed(1))
  push(at(2, 20), { op: 'mod', uid: 'u-cr', kind: 'PerconaXtraDBCluster', ns: 'pxc', name: 'cluster1', tone: 'warn', wasTone: 'ok', by: 'percona-xtradb-cluster-operator', changes: [{ key: 'State', from: 'ready', to: 'initializing', tone: 'warn' }, { key: 'pxc.ready', from: '3', to: '2' }] })
  push(at(3), { op: 'bookmark', until: at(2, 11), text: 'drain started', by: 'jaime' })
  push(at(3, 30), { op: 'note', uid: 'u-pxc-2b', ...P, name: 'cluster1-pxc-2', until: at(3, 30), text: 'Its volume is on node-c, so it waits for that node.', by: 'jaime' })
  for (let i = 0; i < 34; i++) push(at(4, i * 15), { ...failed(i + 2), quiet: true })
  push(at(13), { op: 'gap', until: at(14), text: 'not watched' })
  push(at(14), { op: 'mod', uid: 'u-job', kind: 'Job', ns: 'pxc', name: 'xb-cron-cluster1-s3', tone: 'done', wasTone: 'ok', changes: [{ key: 'Active', from: '1', to: '0' }] })
  push(at(16, 59), { op: 'mod', uid: 'u-node-c', kind: 'Node', name: 'node-c', tone: 'ok', wasTone: 'warn', by: 'kubectl-uncordon', spec: true, changes: [{ key: 'Schedulable', from: 'false', to: 'true' }] })
  push(at(17), { op: 'mod', uid: 'u-pxc-2b', ...P, name: 'cluster1-pxc-2', tone: 'ok', wasTone: 'warn', by: 'kubelet', changes: [{ key: 'Phase', from: 'Pending', to: 'Running' }, { key: 'Ready', from: '0/3', to: '3/3' }] })
  return out
}

// many is a journal of n entries over two hours, for speed.
export function many(n, end = T0) {
  const out = []
  for (let i = 0; i < n; i++) {
    const k = i % 40
    out.push({ seq: i + 1, t: end - 7200e3 + Math.floor((i / n) * 7200e3), uid: `u${k}`, kind: k % 3 ? 'Pod' : 'StatefulSet', ns: 'pxc', name: `object-${k}`, op: i % 97 === 0 ? 'del' : i % 53 === 0 ? 'add' : i % 5 === 0 ? 'event' : 'mod',
      tone: i % 31 === 0 ? 'bad' : i % 11 === 0 ? 'warn' : 'ok', wasTone: 'ok', quiet: i % 5 === 0 && i % 10 !== 0, changes: [{ key: 'Ready', from: '3/3', to: '2/3' }], ...(i % 5 === 0 ? { event: { reason: 'Unhealthy', type: 'Warning', message: 'probe failed', count: 2 } } : {}) })
  }
  return out
}

export const summary = (from, to) => ({ from, to, bucketMs: (to - from) / 480, buckets: [], gaps: [{ from: at(13), to: at(14), text: 'not watched' }], marks: [], quiet: { n: 34, text: '34 scheduling retries' },
  bursts: [{ from: at(0, 2), to: at(0, 2), n: 1, text: 'backup started', kind: 'backup', tone: '', seq: 1 }, { from: at(2, 11), to: at(2, 20), n: 8, text: 'node-c drained: 8 changes in 9 s', kind: 'drain', tone: 'warn', seq: 2 }] })

export const entryAnswer = (e) => ({ entry: e, before: 'kind: Node\n', after: 'kind: Node\nspec:\n  unschedulable: true\n', by: e.by || '', byText: '', wrote: e.spec ? ['spec.unschedulable', 'spec.taints'] : [], changesBefore: 0,
  diff: [{ op: ' ', n: 1, text: 'kind: Node' }, { op: ' ', n: 2, text: 'metadata:' }, { op: ' ', n: 3, text: '  name: node-c' }, { op: ' ', n: 4, text: 'spec:' }, { op: '+', n: 5, text: '  unschedulable: true' }, { op: '+', n: 6, text: '  taints:' }, { op: '+', n: 7, text: '  - key: node.kubernetes.io/unschedulable' }, { op: '-', n: 5, text: '  podCIDR: 10.42.2.0/24' }, { op: 'fold', n: 212, text: '212 lines the same' }],
  followed: journal().filter((x) => x.t > e.t && x.t <= e.t + 60e3 && x.op !== 'bookmark').map((x) => ({ entry: x, after: x.t - e.t, relation: 'runs on this node', text: `${x.kind} ${x.name} ${x.op === 'del' ? 'deleted' : 'changed'}` })) })

export const history = () => ({ uid: 'u-pxc-2b', kind: 'Pod', ns: 'pxc', name: 'cluster1-pxc-2', entries: journal().filter((e) => e.uid === 'u-pxc-2b'), moments: [at(2, 13, 20), at(17)],
  restarts: [{ t: at(2, 13), n: 0 }, { t: at(17, 30), n: 1 }, { t: at(18), n: 3 }], generations: [{ t: at(2, 13), generation: 7, observed: 6 }], first: at(2, 13, 20), last: at(20), others: [{ uid: 'u-pxc-2', first: at(0), last: at(2, 12), deleted: at(2, 12) }] })

export const comparison = () => ({ a: { src: 'rec:1', label: 'lab-k3d · cluster-01', kind: 'rec', at: at(1) }, b: { src: 'rec:1', label: 'lab-k3d · cluster-01', kind: 'rec', at: at(5) }, sameSource: true, counts: { same: 2, changed: 2, added: 1, gone: 1 },
  objects: [...boardAt(at(5)).objects.map((o) => ({ ...o, state: o.uid === 'u-pxc-2b' ? 'added' : o.tone === 'warn' ? 'changed' : 'same', ...(o.uid === 'u-sts' ? { wasTone: 'ok', changes: [{ key: 'Ready', from: '3/3', to: '2/3' }] } : o.uid === 'u-node-c' ? { wasTone: 'ok', changes: [{ key: 'Schedulable', from: 'true', to: 'false' }] } : {}) })),
    { ...pod(2), state: 'gone' }],
  between: journal().filter((e) => e.t > at(1) && e.t <= at(5)), entries: [] })

export const recordings = () => [
  { id: 5, src: 'rec:5', name: 'node-c drained', label: 'lab-k3d · cluster-01', from: at(0), to: at(20), createdAt: at(21), createdBy: 'jaime', sizeBytes: 1.4 * 1024 * 1024, entries: 51, bookmarks: 1 },
  { id: 4, src: 'rec:4', name: 'first failover', label: 'lab-k3d · cluster-01', from: at(-300), to: at(-200), createdBy: 'jaime', sizeBytes: 9e6, entries: 1, bookmarks: 0 },
]
