// relationDrop.js — what dragging a line from a cluster onto a node means, when that node is not
// something a link goes to but a service the cluster uses: PMM watches it, Orchestrator manages
// its topology, Keycloak logs people in, OpenBao keys its encryption, a Repository serves its
// packages, SeaweedFS keeps its backups. Those are settings of the cluster (its Monitoring,
// Security, General and Backup sections); the drag sets the same setting the panel would, and
// the canvas then draws it like any other relationship (lib/relations.js reads it back).

const DB = ['pxc', 'mysql', 'innodb', 'mariadbrepl', 'mariadbgalera', 'mysqlcerepl', 'mysqlceinnodb',
  'psmdb', 'psmrs', 'patroni', 'pgstream', 'repmgr', 'spock', 'valkeycluster', 'proxysql']
const set = (xs) => new Set(xs)

// Which clusters take which service, and the setting each writes. A cluster type missing from a
// row has no such setting in its panel, so the drag is refused rather than writing a key nothing reads.
const RULES = [
  { target: ['pmm', 'pmm2'], frames: set([...DB, 'k3d']), what: 'monitored by', patch: (id) => ({ pmmNodeId: id }) },
  { target: ['orchestrator'], frames: set(['mysql', 'mariadbrepl', 'mysqlcerepl']), what: 'managed by', patch: (id) => ({ orchestratorNodeId: id }) },
  { target: ['keycloak'], frames: set(['pxc', 'mysql']), what: 'logs in through', patch: (id) => ({ keycloakNodeId: id, enableOIDC: true }) },
  { target: ['openbao'], frames: set(['pxc', 'mysql']), what: 'keyed by', patch: (id) => ({ openbaoNodeId: id, enableVault: true, keyringFile: false }) },
  // Samba AD only: the Intranet is everyone's DNS and CA, so a line to it would not say "LDAP".
  { target: ['sambaad'], frames: set(['pxc', 'mysql']), what: 'authenticates users against', patch: (id) => ({ ldapDirNodeId: id, ldapAuth: true }) },
  { target: ['ceph'], frames: set(['k3d']), what: 'keeps its volumes on', patch: (id) => ({ cephNodeId: id, k3dStorage: 'ceph' }) },
  { target: ['repository'], frames: set(['pxc', 'mysql', 'innodb', 'psmdb', 'psmrs', 'patroni', 'pgstream', 'repmgr', 'spock', 'valkeycluster', 'proxysql', 'k3d']),
    what: 'installs from', patch: (id) => ({ repositoryNodeId: id }) },
  { target: ['seaweedfs'], frames: set(['pxc', 'mysql', 'mysqlcerepl', 'psmdb', 'psmrs', 'patroni', 'pgstream', 'repmgr']), what: 'backs up to',
    // The store, and the cluster's own backup engine switched on: a store with backups off backs nothing up.
    patch: (id, f) => {
      if (/^(pxc|mysql|mysqlcerepl)$/.test(f.type)) return { seaweedfsNodeId: id, useXtraBackup: true }
      if (/^psm/.test(f.type)) return { seaweedfsNodeId: id, enablePBM: true }
      if (f.type === 'repmgr' && f.useBarman) return { seaweedfsNodeId: id }
      return { seaweedfsNodeId: id, usePgBackRest: true }
    } },
]

// relationFor is what dropping a line from cluster frame f onto node n would set, or null when
// the cluster has no such setting: { patch, sentence } — sentence reads "pxc-01 is monitored by pmm-01".
export function relationFor(f, n) {
  if (!f || !n) return null
  const r = RULES.find((x) => x.target.includes(n.type) && x.frames.has(f.type))
  if (!r) return null
  return { patch: r.patch(n.id, f), sentence: `${f.label} ${r.what} ${n.label}`, already: Object.entries(r.patch(n.id, f)).every(([k, v]) => f[k] === v) }
}

// RELATION_TARGETS are the node types a cluster's line can be dropped on as a relationship.
export const RELATION_TARGETS = new Set(RULES.flatMap((r) => r.target))
