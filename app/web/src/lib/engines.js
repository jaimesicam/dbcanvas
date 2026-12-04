// engines.js — which database engine a node is, and that engine's colour.
//
// engineOf mirrors dbEngineOf in app/dashboard.go, which is what the API's "by engine"
// counts come from, so a colour here and a count there always agree. Keep the two in step.
//
// The colours are the Canvas theme's role colours:
// one per engine family, used where a colour says WHICH ENGINE — a dot, a chart series, a
// tile's tint. Anything that is not a database is neutral here: on a stack the databases
// are what you are looking for. The engine is never only a colour — its name or the node's
// label is always printed beside it.
//
// A node's tile is drawn from TILE_GRADIENT instead: a lit
// gradient square per product, which also covers the supporting nodes the design gives a
// colour (PMM, Samba AD, SeaweedFS, the Intranet, the proxies, k3d, the Linux Client).

const ENGINE_OF = {
  pg: 'postgres', patroni: 'postgres', repmgr: 'postgres', spock: 'postgres',
  pxc: 'mysql', ps: 'mysql', mysql: 'mysql', innodb: 'mysql',
  mariadb: 'mysql', mariadbrepl: 'mysql', mariadbgalera: 'mysql',
  mysqlce: 'mysql', mysqlcerepl: 'mysql', mysqlceinnodb: 'mysql',
  psm: 'mongodb', psmdb: 'mongodb', psmrs: 'mongodb',
  valkey: 'valkey', valkeycluster: 'valkey',
}

export const ENGINE_TONE = {
  mysql: '#1E7FA8',
  postgres: '#4256B8',
  mongodb: '#2E8B57',
  valkey: '#C2410C',
}
export const NEUTRAL_TONE = 'var(--muted)'

export const engineOf = (type) => ENGINE_OF[type] || ''

// engineName is what a node is called beside its label in every picker: the engine, in one
// spelling. The same node used to be "PostgreSQL" on the canvas, "Percona Distribution for
// PostgreSQL · primary" in the Explorer and "pg · postgres" in the Query Runner.
export const ENGINE_NAME = { mysql: 'MySQL', postgres: 'PostgreSQL', mongodb: 'MongoDB', valkey: 'Valkey', clickhouse: 'ClickHouse' }
export const engineName = (engine, type) => ENGINE_NAME[engine] || ENGINE_NAME[engineOf(type)] || engine || type || ''
export const engineTone = (type) => ENGINE_TONE[engineOf(type)] || NEUTRAL_TONE

// TILE_GRADIENT is a node tile's [from, to], by product.
// MariaDB has no tile of its own in the design; its pair is drawn from its role colour (#8A5A3C).
const G = {
  mysql: ['#1E9BD7', '#0E6FA8'], mariadb: ['#B07A55', '#7A4B2E'], mongodb: ['#3FB27F', '#1F7A55'],
  postgres: ['#5B7BD9', '#3550A8'], valkey: ['#E4572E', '#B23A1B'], proxy: ['#9B7BFF', '#6A4BD6'],
  pmm: ['#F59E0B', '#D9480F'], seaweedfs: ['#17C3B2', '#0E8C8C'], intranet: ['#8B95A7', '#5B6475'],
  sambaad: ['#E0559B', '#A3267A'], k3d: ['#326CE5', '#1B47A8'], linuxclient: ['#64748B', '#334155'],
}
const TILE_OF = {
  mariadb: 'mariadb', mariadbrepl: 'mariadb', mariadbgalera: 'mariadb',
  proxysql: 'proxy', haproxy: 'proxy', pgbouncer: 'proxy',
  pmm: 'pmm', pmm2: 'pmm', seaweedfs: 'seaweedfs', intranet: 'intranet', sambaad: 'sambaad',
  k3d: 'k3d', linuxclient: 'linuxclient',
}
export const tileGradient = (type) => G[TILE_OF[type] || engineOf(type)] || null

// tileStyle is the inline style a node tile wears: the tinted tile (toneTile) for every
// type, plus the gradient ends for the types that have one — [data-engine-tile] in index.css
// paints those as a lit gradient with a white code.
export function tileStyle(type, tone = engineTone(type)) {
  const g = tileGradient(type)
  const st = {
    '--tone': tone, color: tone,
    background: `color-mix(in srgb, ${tone} 14%, var(--surface))`,
    borderColor: `color-mix(in srgb, ${tone} 30%, transparent)`,
  }
  if (g) { st['--tile-from'] = g[0]; st['--tile-to'] = g[1] }
  return st
}

// NODE_CODE is the short code a node's tile shows in place of a drawn icon (desktop stack
// folders, canvas cards, cluster-member cards and cluster headers). A drawn icon could not
// tell 44 node types apart — PXC, Percona Server, MySQL, MariaDB and PostgreSQL all wore the
// same database glyph — where a code names the product outright, and the tile's colour
// (engineTone) still says which engine family it belongs to.
//
// Codes are two letters, written like element symbols (capital, then lower case) so that two
// that share a first letter are still easy to tell apart. The only three-letter codes are the
// products whose own short name is three letters: PXC and PMM. Every member type of a family
// shares the family's code (all Percona Server types are Ps, all PSMDB types Mo). The tile
// always carries the full name as its tooltip and accessible label.
export const NODE_CODE = {
  pxc: 'PXC', ps: 'Ps', mysql: 'Ps', innodb: 'Ps',
  mysqlce: 'My', mysqlcerepl: 'My', mysqlceinnodb: 'My',
  mariadb: 'Ma', mariadbrepl: 'Ma', mariadbgalera: 'Ma',
  psm: 'Mo', psmdb: 'Mo', psmrs: 'Mo',
  pg: 'Pg', patroni: 'Pa', repmgr: 'Rm', spock: 'Sp',
  valkey: 'Vk', valkeycluster: 'Vk',
  proxysql: 'Pr', haproxy: 'Ha', pgbouncer: 'Pb',
  pmm: 'PMM', pmm2: 'PMM', orchestrator: 'Or',
  intranet: 'In', sambaad: 'Ad', keycloak: 'Kc', openbao: 'Ob', seaweedfs: 'Sw', ceph: 'Ce',
  repository: 'Re', linuxclient: 'Lc', vnc: 'Vn', k3d: 'K3', aio: 'Ai', mclusteradmin: 'Mc',
  stocksim: 'St', perfsim: 'Pf', pagerpanic: 'Pp', clustercadet: 'Cc',
}

// nodeCode is a type's code; a type missing from the map (a new one) gets the first two
// letters of its name rather than nothing, so it is visible that it needs a code.
export const nodeCode = (type, label = '') => {
  if (NODE_CODE[type]) return NODE_CODE[type]
  const s = String(label || type || '?').replace(/[^A-Za-z0-9]/g, '')
  return (s[0] || '?').toUpperCase() + (s[1] || '').toLowerCase()
}
