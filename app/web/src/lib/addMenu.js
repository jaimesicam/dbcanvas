import { LANES, laneOf } from './lanes.js'

// addMenu.js — the one menu that adds a node (components/AddNodeMenu.jsx): what it offers and in
// what order, kept pure so it can be checked without a canvas.
//
//   Home: a search box, "Suggested for this stack" (two or three entries, each with the reason
//   this stack wants it), then the lanes with how much each has to offer, and the things a stack
//   holds once that are already placed folded into one "N on the canvas already" line.
//   Data: an engine first (MySQL family, MongoDB, PostgreSQL, Valkey, Kubernetes, All in One),
//   then its topology and distribution, with defaults taken from what the stack already has.
//   Typing: everything at once, templates too, one flat list with each result's path.
//
// Catalog entries are the designer's ({ label, role, type, group, aliases, onClick }); state(item)
// says whether one can be added now and why not.

// The menu's lanes are the canvas's, except that the simulators and demos are "Apps & test
// workloads", kept apart from infrastructure. They are listed as a stack is read on the canvas —
// what everything stands on, then the data and what keeps and watches it — with the lanes that
// sit in front of the data (proxies, then the workloads) last.
const MENU_ORDER = ['access', 'identity', 'data', 'storage', 'observability', 'proxies', 'apps']
export const MENU_LANES = MENU_ORDER.map((id) => LANES.find((l) => l.id === id)).filter(Boolean)
  .map((l) => (l.id === 'apps' ? { ...l, label: 'Apps & test workloads' } : l))
// laneOfItem is the lane an entry is added to (the Linux Client is a test workload's tool).
export const laneOfItem = (it) => (it.type === 'linuxclient' ? 'apps' : laneOf(it.type))

// ENGINES are the Data lane's engines (tile: the two colours of the engine's icon), each a list
// of topologies, each a list of distributions:
// [distribution name, the catalog entry's label]. An entry this installation does not offer is
// left out where it is shown.
export const ENGINES = [
  { id: 'mysql', tile: ['#1E9BD7', '#0E6FA8'], name: 'MySQL family', ab: 'My', sub: 'Percona Server · MySQL · MariaDB · PXC', topologies: [
    { id: 'single', name: 'Standalone', sub: 'one server', dists: [['Percona Server', 'Percona Server'], ['MySQL', 'MySQL'], ['MariaDB', 'MariaDB']] },
    { id: 'repl', name: 'Replication', sub: 'async or semi-sync', dists: [['Percona Server', 'Percona Server Replication'], ['MySQL', 'MySQL Replication'], ['MariaDB', 'MariaDB Replication']] },
    { id: 'gr', name: 'Group Replication', sub: 'InnoDB Cluster · Router', dists: [['Percona Server', 'Percona Server InnoDB / GR'], ['MySQL', 'MySQL InnoDB / GR']] },
    { id: 'galera', name: 'Galera', sub: 'PXC or MariaDB Galera', dists: [['PXC', 'PXC'], ['MariaDB', 'MariaDB Galera']] },
  ] },
  { id: 'mongo', tile: ['#3DBE6C', '#13864A'], name: 'MongoDB', ab: 'Mo', sub: 'PSMDB · Community · sharded', topologies: [
    { id: 'single', name: 'Standalone', sub: 'one server', dists: [['Percona', 'PSMDB'], ['Community', 'MDB']] },
    { id: 'rs', name: 'Replica set', sub: 'a primary and secondaries', dists: [['Percona', 'PSMDB Replica Set'], ['Community', 'MDB Replica Set']] },
    { id: 'sharded', name: 'Sharded', sub: 'mongos, config servers, shards', dists: [['Percona', 'PSMDB Sharded'], ['Community', 'MDB Sharded']] },
  ] },
  { id: 'pg', tile: ['#4F7BD9', '#2B4F9E'], name: 'PostgreSQL', ab: 'Pg', sub: 'Percona · PGDG · Patroni · repmgr', topologies: [
    { id: 'single', name: 'Standalone', sub: 'one server', dists: [['Percona', 'PostgreSQL'], ['PGDG', 'PostgreSQL (PGDG)']] },
    { id: 'stream', name: 'Streaming replication', sub: 'a primary and hot standbys', dists: [['Percona', 'PostgreSQL Replication'], ['PGDG', 'PostgreSQL Replication (PGDG)']] },
    { id: 'patroni', name: 'Patroni', sub: 'automatic failover · etcd', dists: [['Percona', 'Patroni Cluster'], ['PGDG', 'Patroni Cluster (PGDG)']] },
    { id: 'repmgr', name: 'repmgr', sub: 'replication manager', dists: [['PGDG', 'repmgr Cluster']] },
    { id: 'spock', name: 'Multi-master', sub: 'Spock logical replication', dists: [['PGDG', 'Spock Cluster']] },
  ] },
  { id: 'valkey', tile: ['#E5484D', '#A8262B'], name: 'Valkey', ab: 'Vk', sub: 'standalone · Sentinel · cluster', topologies: [
    { id: 'single', name: 'Standalone', sub: 'one server', dists: [['Valkey', 'Valkey']] },
    { id: 'sentinel', name: 'Sentinel', sub: 'failover by Sentinel', dists: [['Valkey', 'Valkey Sentinel']] },
    { id: 'cluster', name: 'Cluster', sub: 'sharded', dists: [['Valkey', 'Valkey Cluster']] },
  ] },
  { id: 'k8s', tile: ['#4A7BE0', '#2650A8'], name: 'Kubernetes', ab: 'K8', sub: 'K3D · Kubeadm · Percona operators', topologies: [
    { id: 'k3d', name: 'K3D', sub: 'k3s in Docker, with an operator', dists: [['K3D', 'K3D Cluster']] },
    { id: 'kubeadm', name: 'Kubeadm', sub: 'upstream Kubernetes on VMs or containers', dists: [['Kubeadm', 'Kubeadm Cluster']] },
  ] },
  { id: 'aio', tile: ['#8B95A7', '#5B6475'], name: 'All in One', ab: 'A1', sub: 'many servers, one container', topologies: [
    { id: 'single', name: 'All in One', sub: 'many servers, one container', dists: [['All in One', 'All in One']] },
  ] },
]

// placeOf finds where a catalog label sits among the engines: { engine, topology, dist } or null.
export function placeOf(label) {
  for (const e of ENGINES) for (const t of e.topologies) for (const [d, l] of t.dists) if (l === label) return { engine: e, topology: t, dist: d }
  return null
}

// pathOf is the path a search result shows: "Data › MySQL family › Galera", or its lane.
export function pathOf(it) {
  const p = placeOf(it.label)
  if (p) return `Data › ${p.engine.name} › ${p.topology.name}`
  return MENU_LANES.find((l) => l.id === laneOfItem(it))?.label || ''
}

// laneRows are the home view's lanes, in the menu's order (MENU_LANES): each with how many entries can be added
// now ("5", or the Data lane's engines), greyed with a note when none can.
export function laneRows(items, state) {
  return MENU_LANES.map((lane) => {
    const mine = items.filter((it) => laneOfItem(it) === lane.id && !placeOf(it.label))
    if (lane.id === 'data') {
      const engines = ENGINES.filter((e) => e.topologies.some((t) => t.dists.some(([, l]) => items.some((it) => it.label === l))))
      return { ...lane, count: `${engines.length} engine${engines.length === 1 ? '' : 's'}`, empty: !engines.length }
    }
    if (!mine.length) return null
    const open = mine.filter((it) => !state(it).disabled)
    const placed = mine.filter((it) => it.off)
    const note = !open.length && placed.length ? `${placed.map((it) => it.label).join(', ')} ${placed.length === 1 ? 'is' : 'are'} on the canvas` : String(open.length)
    return { ...lane, count: note, empty: !open.length }
  }).filter(Boolean)
}

// placedOnce are the entries a stack holds once that are already on the canvas: shown folded,
// as one line, rather than greyed rows in every lane.
export const placedOnce = (items) => items.filter((it) => it.off)

// search is the typed view: every entry and template whose words match, as one flat list, each
// with its path. Entries that cannot be added now go last.
export function search(items, templates, query, state) {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean)
  if (!words.length) return []
  const text = (s) => s.toLowerCase()
  const hits = items
    .map((it) => ({ kind: 'item', it, name: it.label, path: pathOf(it), sub: it.role || '', ...state(it) }))
    .filter((r) => words.every((w) => text(`${r.name} ${r.sub} ${r.path} ${r.it.type || ''} ${r.it.aliases || ''} ${r.it.group || ''}`).includes(w)))
  const tpl = (templates || [])
    .map((t) => ({ kind: 'template', t, name: t.name, path: `Template${t.nodeCount ? ` · ${t.nodeCount} nodes` : ''}`, sub: t.description || '' }))
    .filter((r) => words.every((w) => text(`${r.name} ${r.sub} template`).includes(w)))
  // The name decides the order: the entry called exactly what was typed, then names that begin
  // with it, then names with a word that begins with it, then the rest (matched on a role, a
  // path or an alias). "valkey" used to put Valkey Cluster and a template above Valkey itself,
  // in whatever order the catalogue listed them.
  const q = words.join(' ')
  const rank = (r) => {
    const n = text(r.name)
    if (n === q) return 0
    if (n.startsWith(q)) return 1
    if (n.split(/[^a-z0-9]+/).some((w) => w.startsWith(words[0]))) return 2
    return words.every((w) => n.includes(w)) ? 3 : 4
  }
  const byRank = (list) => list.map((r, i) => [rank(r), i, r]).sort((a, b) => a[0] - b[0] || a[1] - b[1]).map((x) => x[2])
  return [...byRank(hits.filter((r) => !r.disabled)), ...byRank(tpl), ...byRank(hits.filter((r) => r.disabled))]
}

// suggestFor is "Suggested for this stack": up to three entries, each with the reason this stack
// wants it, from what is on the canvas. Only entries that can be added now.
export function suggestFor(design, items, state) {
  const { nodes = [], frames = [] } = design
  const has = (t) => nodes.some((n) => n.type === t) || frames.some((f) => f.type === t)
  const names = (list) => (list.length === 1 ? list[0].label : `${list.slice(0, -1).map((f) => f.label).join(', ')} and ${list.at(-1).label}`)
  const out = []
  const offer = (label, why) => {
    const it = items.find((x) => x.label === label)
    if (it && !state(it).disabled && !out.some((o) => o.it.label === label)) out.push({ it, why })
  }
  if (!has('intranet')) offer('Intranet', 'Every stack starts with it: DNS, a certificate authority, LDAP and a package proxy')
  const mysqlClusters = frames.filter((f) => ['mysql', 'mysqlcerepl', 'mariadbrepl', 'pxc', 'innodb', 'mysqlceinnodb', 'mariadbgalera'].includes(f.type))
  const asyncClusters = frames.filter((f) => ['mysql', 'mysqlcerepl', 'mariadbrepl'].includes(f.type))
  const pgClusters = frames.filter((f) => ['patroni', 'pgstream', 'repmgr', 'spock'].includes(f.type))
  const dbUnits = [...frames.filter((f) => !['proxysql', 'k3d', 'kubeadm'].includes(f.type)), ...nodes.filter((n) => !n.frameId && ['ps', 'mysqlce', 'mariadb', 'pg', 'psm', 'valkey'].includes(n.type))]
  if (mysqlClusters.length && !has('proxysql') && !has('haproxy')) offer('ProxySQL', `Route and pool connections to ${names(mysqlClusters)}`)
  if (asyncClusters.length && !has('orchestrator')) offer('Orchestrator', `Failover for your ${asyncClusters.length === 1 ? 'replication cluster' : `${asyncClusters.length} replication clusters`}`)
  if (pgClusters.length && !has('pgbouncer') && !has('haproxy')) offer('PgBouncer', `Pool connections to ${names(pgClusters)}`)
  if (dbUnits.length && !has('pmm')) offer('PMM 3', `Metrics and query analytics for ${names(dbUnits)}`)
  if (dbUnits.length && !has('linuxclient')) offer('Linux Client', 'Database clients and sysbench, to put load on them')
  if (dbUnits.length && !has('seaweedfs')) offer('SeaweedFS', `Somewhere for ${names(dbUnits)} to keep backups`)
  if (has('intranet') && !dbUnits.length) offer('Percona Server Replication', 'A database to start from: a primary and two replicas')
  return out.slice(0, 3)
}
