import { engineOf } from './engines.js'

// fileShortcuts.js — where a node's engine keeps what you open a file manager for: its data, its
// logs and its configuration. The paths differ by operating system (Oracle Linux and Ubuntu name
// the MongoDB and PostgreSQL directories differently), so these are candidates: the file manager
// offers only the ones that exist on the node (FileManager.jsx Shortcuts).

const COMMON = [{ label: 'Logs', path: '/var/log' }, { label: 'Configuration', path: '/etc' }]
const BY_ENGINE = {
  mysql: [{ label: 'Data directory', path: '/var/lib/mysql' }, { label: 'MySQL logs', path: '/var/log/mysql' }, { label: 'MySQL configuration', path: '/etc/mysql' }, { label: 'my.cnf.d', path: '/etc/my.cnf.d' }],
  postgres: [{ label: 'Data (Oracle Linux)', path: '/var/lib/pgsql' }, { label: 'Data (Ubuntu)', path: '/var/lib/postgresql' }, { label: 'PostgreSQL configuration', path: '/etc/postgresql' }, { label: 'Patroni', path: '/etc/patroni' }],
  mongodb: [{ label: 'Data directory', path: '/var/lib/mongo' }, { label: 'Data directory', path: '/var/lib/mongodb' }, { label: 'mongod logs', path: '/var/log/mongo' }, { label: 'mongod logs', path: '/var/log/mongodb' }],
  valkey: [{ label: 'Data directory', path: '/var/lib/valkey' }, { label: 'Valkey configuration', path: '/etc/valkey' }],
}

// shortcutCandidates is every place worth a shortcut on a node of this type, engine first.
export function shortcutCandidates(type) {
  return [...(BY_ENGINE[engineOf(type)] || []), ...COMMON]
}
