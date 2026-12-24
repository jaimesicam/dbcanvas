// k8sHandoff.js: the ways out of Kubernetes States and into it. Pure functions: which hand-offs an
// object, a change or a source has, the kubectl commands about an object, and the page's address
// for an object. components/ and pages/k8s/HandOffs.jsx draw and run them.

const enc = encodeURIComponent

// ---------------------------------------------------------------- in

// objectAddress names an object without its uid: "pod/pxc/cluster1-pxc-0". The page resolves it.
export const objectAddress = ({ kind, ns, namespace, name }) => `${String(kind || '').toLowerCase()}/${ns || namespace || ''}/${name}`

// statesAddress is Kubernetes States on a source and, with kind and name (or `object`, an address
// or a uid), on an object at a tab. `at` is a moment in milliseconds.
export function statesAddress({ src, view = '', object = '', kind = '', ns = '', namespace = '', name = '', tab = '', at = 0 } = {}) {
  const o = object || (kind && name ? objectAddress({ kind, ns: ns || namespace, name }) : '')
  const q = [src && `c=${enc(src)}`, `view=${view || 'owners'}`, o && `o=${enc(o)}`, o && tab && `tab=${tab}`, at > 0 && `at=${Math.round(at)}`].filter(Boolean)
  return `#diagnose/k8s?${q.join('&')}`
}

// statesCompare is Kubernetes States with two sources in Compare: from the first to the second.
export const statesCompare = (a, b) => `#diagnose/k8s?c=${enc(b)}&cmp=${enc(a)}`

// liveSource is the source of a cluster of a stack.
export const liveSource = (stackId, frameId) => `live:${stackId}/${frameId}`

// CLUSTER_KIND is the custom resource of a database cluster, by operator.
export const CLUSTER_KIND = { pxc: 'PerconaXtraDBCluster', ps: 'PerconaServerMySQL', psmdb: 'PerconaServerMongoDB', pg: 'PerconaPGCluster', cnpg: 'Cluster', pgo: 'PostgresCluster' }

// ---------------------------------------------------------------- kubectl

// q quotes a word for a shell when it needs it.
export const q = (s) => (/^[A-Za-z0-9_@%+=:,./-]+$/.test(String(s)) ? String(s) : `'${String(s).replaceAll("'", `'\\''`)}'`)

// Kinds whose short name another API group also uses, by the name that means only them.
const FULL = {
  Cluster: 'clusters.postgresql.cnpg.io', Backup: 'backups.postgresql.cnpg.io', ScheduledBackup: 'scheduledbackups.postgresql.cnpg.io',
  Pooler: 'poolers.postgresql.cnpg.io', Certificate: 'certificates.cert-manager.io', CertificateRequest: 'certificaterequests.cert-manager.io',
  Issuer: 'issuers.cert-manager.io', ClusterIssuer: 'clusterissuers.cert-manager.io', NetworkPolicy: 'networkpolicies.networking.k8s.io',
  Ingress: 'ingresses.networking.k8s.io',
}
export const resourceOf = (kind) => FULL[kind] || String(kind || '').toLowerCase()

const LOGGED = new Set(['StatefulSet', 'Deployment', 'DaemonSet', 'ReplicaSet', 'Job'])

// kubectlOf lists the commands about an object, as { id, label, text }.
export function kubectlOf(obj) {
  if (!obj?.kind || !obj.name || obj.gone) return []
  const ns = obj.namespace ? ` -n ${q(obj.namespace)}` : ''
  const what = `${resourceOf(obj.kind)} ${q(obj.name)}`
  const out = [
    { id: 'yaml', label: 'get -o yaml', text: `kubectl get${ns} ${what} -o yaml` },
    { id: 'describe', label: 'describe', text: `kubectl describe${ns} ${what}` },
  ]
  if (obj.kind === 'Pod') {
    const list = obj.containers || []
    if (!list.length) out.push({ id: 'logs', label: 'logs', text: `kubectl logs${ns} ${q(obj.name)}` })
    for (const c of list) {
      const cmd = `kubectl logs${ns} ${q(obj.name)}${list.length > 1 ? ` -c ${q(c.name)}` : ''}`
      const of = list.length > 1 ? ` of ${c.name}` : ''
      out.push({ id: `logs:${c.name}`, label: `logs${of}`, text: cmd })
      if (c.restarts > 0) out.push({ id: `previous:${c.name}`, label: `logs${of}, before its restart`, text: `${cmd} --previous` })
    }
  } else if (LOGGED.has(obj.kind)) {
    out.push({ id: 'logs', label: 'logs', text: `kubectl logs${ns} ${resourceOf(obj.kind)}/${q(obj.name)} --all-containers` })
  }
  return out
}

// ---------------------------------------------------------------- out

const prop = (obj, key) => (obj?.props || []).find((p) => p.key === key)?.value || ''
export const podIP = (obj) => { const ip = prop(obj, 'Pod IP'); return /^\d+\.\d+\.\d+\.\d+$/.test(ip) ? ip : '' }

// The containers a database server runs in, and its process: what a core is taken of.
const CORE_OF = { pxc: ['mysql', 'mysqld'], mysql: ['mysql', 'mysqld'], mongod: ['mongodb', 'mongod'], database: ['postgres', 'postgres'], postgres: ['postgres', 'postgres'] }

// databaseContainer is the container of a pod that runs a database server, with its engine.
export function databaseContainer(obj) {
  const c = obj?.kind === 'Pod' && (obj.containers || []).find((x) => !x.init && CORE_OF[x.name])
  return c && c.tone !== 'done' ? { name: c.name, engine: CORE_OF[c.name][0], process: CORE_OF[c.name][1] } : null
}

// peersOf is the other pods of a pod's workload that have an address, the ones on other nodes first.
export function peersOf(obj, objects) {
  if (!obj?.ownerUid || !podIP(obj)) return []
  return (objects || []).filter((o) => o.kind === 'Pod' && o.ownerUid === obj.ownerUid && o.uid !== obj.uid && !o.gone && podIP(o))
    .sort((a, b) => (a.node === obj.node) - (b.node === obj.node) || a.name.localeCompare(b.name))
}

// podTaps is what Packets needs to record a pod, alone or with a peer: one tap on each node.
export function podTaps(facts, obj, peer = null) {
  const at = (o) => facts?.nodes?.[o?.node]
  const a = at(obj)
  const ip = podIP(obj)
  if (!a || !ip) return null
  const filter = peer ? `host ${ip} and host ${podIP(peer)}` : `host ${ip}`
  const tap = (n, o) => ({ stackId: facts.stackId, nodeId: n.nodeId, toward: podIP(o), filter, allPorts: true, pod: o.name })
  const taps = [tap(a, obj)]
  if (peer && obj.node !== peer.node) {
    const b = at(peer)
    if (!b || !podIP(peer)) return null
    taps.push(tap(b, peer))
  }
  return { taps, title: peer ? `${obj.name} and ${peer.name}` : obj.name }
}

// objectHandoffs lists where an object can be taken, as { id, group, label, help, … }. facts is
// /api/k8sstates/handoff's answer; now says the board shows the running cluster and not a moment
// of the past. What does not work for the object or the source is not in the list.
export function objectHandoffs(obj, facts, { now = true, objects = [] } = {}) {
  if (!obj?.kind) return []
  const out = []
  if (facts?.captureId && !obj.gone) out.push({ id: 'summary', group: 'Look closer', label: 'Operator Summary: this object', help: 'What the capture says of it: its place in the files, its events and log, and the problems it is part of.' })
  const live = now && !obj.gone && (facts?.kind === 'live' || facts?.kind === 'kc')
  if (live) {
    const node = facts.nodes?.[obj.kind === 'Node' ? obj.name : obj.node]
    if (obj.kind === 'Pod') {
      if (podTaps(facts, obj)) {
        out.push({ id: 'packets', group: 'Look closer', label: 'Packets: record this pod', help: `Opens Packets ready to record what ${obj.name} sends and receives, on its node ${node.label}.` })
        for (const p of peersOf(obj, objects).slice(0, 4)) {
          if (podTaps(facts, obj, p)) out.push({ id: `packets:${p.uid}`, group: 'Look closer', peer: p, label: `Packets: record it with ${p.name}`, help: 'Records only what the two pods say to each other, on the node of each.' })
        }
      }
      if (facts.podShell) {
        for (const c of obj.containers || []) {
          if (c.init || c.tone === 'bad' || c.tone === 'done') continue
          out.push({ id: `console:${c.name}`, group: 'Look closer', container: c.name, label: (obj.containers.filter((x) => !x.init).length > 1) ? `Console in ${c.name}` : 'Console in the pod', help: `A shell in the ${c.name} container of ${obj.name}.` })
        }
      }
    }
    if (node && (obj.kind === 'Pod' || obj.kind === 'Node')) {
      out.push({ id: 'console.node', group: 'Look closer', node, label: obj.kind === 'Node' ? 'Console on this node' : `Console on its node, ${node.label}`, help: `A root console on ${node.label}.` })
    }
    const db = databaseContainer(obj)
    if (db) out.push({ id: 'core', group: 'Look closer', db, label: 'Core dump: take a core', help: `Opens Core dump with the commands that take a core of ${db.process} in this pod.` })
    if (facts.resource && facts.resource === `${obj.kind}/${obj.namespace}/${obj.name}`) {
      out.push({ id: 'edit.cr', group: 'Change it', label: 'Edit it in the cr.yaml form', help: 'The form on the cluster\u2019s server node. This page changes nothing itself.' })
    }
    if (facts.editors && (obj.kind === 'Secret' || obj.kind === 'ConfigMap')) {
      out.push({ id: 'edit.object', group: 'Change it', label: obj.kind === 'Secret' ? 'Edit it in the Secrets editor' : 'Edit it in the ConfigMaps editor', help: 'The editor on the cluster\u2019s server node. This page changes nothing itself.' })
    }
    if ((facts.debug || facts.operator) && reconciled(obj.kind)) {
      out.push({ id: 'debug', group: 'Look closer', label: 'Operator debugger: its controller', help: facts.debug ? 'What the operator does with this object, pass by pass, and the code that does it, with a place to stop at the next pass.' : 'What the operator does with this object, pass by pass. Read from its log and metrics: it runs without a debug build.' })
    }
  }
  for (const k of kubectlOf(obj)) out.push({ ...k, id: `kubectl:${k.id}`, group: 'Copy as kubectl', help: k.text })
  return out
}

// ---------------------------------------------------------------- the operator's writes

// Who else writes objects: Kubernetes itself, k3s, the add-ons, and people.
const NOT_OPERATOR = /^(k3s|k3s-supervisor|deploy|helm|helm-controller|kube-|kubelet|kubeadm|kubectl|local-path|controller$|metrics-server|coredns|cert-manager|cainjector|calico|cilium|flannel|tigera|dbcanvas|before-first-apply|metallb|speaker|curl|Go-http-client)/i

// byOperator says whether a field manager is a database operator. Crunchy's and Percona's
// PostgreSQL controllers have a name each; CloudNativePG and the MySQL operator are "manager".
export function byOperator(by) {
  const s = String(by || '')
  if (!s || NOT_OPERATOR.test(s)) return false
  return /operator|^manager$|(^|-)(pg|postgres|pgcluster|postgrescluster|perconapg)[a-z-]*(controller)?$|-controller$/i.test(s)
}

const reconciled = (kind) => /^(Percona|Postgres|Cluster$|Backup$|DatabaseCluster)/.test(kind) || ['StatefulSet', 'Deployment'].includes(kind)

// debugPlan is where the Operator debugger opens for an object: the breakpoint that catches the
// next pass over it, and the file that code is in. presets, files and startFile are the debugger's.
export function debugPlan(object, { presets = [], files = [], startFile = '' } = {}) {
  const kind = object?.kind || ''
  const named = (...labels) => labels.map((l) => presets.find((p) => p.label === l)).find(Boolean)
  const p = (/Restore$/.test(kind) && named('Restore Reconcile'))
    || (/Backup$/.test(kind) && named('Backup Reconcile'))
    || (kind === 'Secret' && /secrets|users|pguser/.test(object.name || '') && named('reconcileUsers'))
    || (kind === 'StatefulSet' && named('deploy', 'reconcileDatabase', 'reconcileReplsets', 'PostgresCluster Reconcile'))
    || (kind === 'Pod' && named('smartUpdate', 'PostgresCluster Reconcile'))
    || named('Reconcile') || presets[0] || null
  const pkg = p ? String(p.func).split('.')[0] : ''
  const inPkg = files.filter((f) => f.split('/').at(-2) === pkg && !f.endsWith('_test.go'))
  const file = pkg && !startFile.includes(`/${pkg}/`) ? inPkg.find((f) => /controller\.go$/.test(f)) || inPkg[0] || startFile : startFile
  return { preset: p, file }
}

// ---------------------------------------------------------------- a core of a database in a pod

// podCoreSteps is how a core of a database in a pod is taken: DBCanvas takes them only of its own
// database nodes, so these run where kubectl does, and Core dump reads what they bring back.
export function podCoreSteps({ namespace, name, container, engine, process }) {
  const ns = `-n ${q(namespace)}`
  const kit = `dbcanvas-core-kit-${engine}.tar.gz` // as /api/gdb/kit names it
  const take = [
    'set -e', 'mkdir -p /tmp/kit /tmp/out', 'tar -xzf /tmp/kit.tar.gz -C /tmp/kit --strip-components=1',
    `P=$(pgrep -o -x ${process})`, 'B=$(readlink "/proc/$P/exe")', 'python3 /tmp/kit/dbcanvas-corewriter.py "$P" /tmp/out/core',
    'cp "/proc/$P/root$B" /tmp/out/',
    'chroot "/proc/$P/root" ldd "$B" | grep -o "/[^ ]*" | cut -c2- | tar -czhf /tmp/out/libs.tar.gz -C "/proc/$P/root" -T -',
  ].join('; ')
  return [
    { title: 'Add a container with the tools to the pod', text: `kubectl debug ${ns} ${q(name)} --image=python:3.13-bookworm --target=${q(container)} --container=dbcanvas-core --profile=sysadmin -- sleep 7200`,
      note: 'It shares the server\u2019s processes and stays until the pod is replaced.' },
    { title: 'Copy the kit into it', text: `kubectl cp ${ns} -c dbcanvas-core ${kit} ${q(name)}:/tmp/kit.tar.gz` },
    { title: 'Take the core, with the server and its libraries', text: `kubectl exec ${ns} ${q(name)} -c dbcanvas-core -- sh -c ${q(take)}`,
      note: 'The server is paused while its memory is copied, about a second for each GiB. A cluster member may be left out by the others meanwhile.' },
    { title: 'Bring the files here', text: `kubectl cp ${ns} -c dbcanvas-core ${q(name)}:/tmp/out ${q(`core-${name}`)}` },
  ]
}
