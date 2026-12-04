import { useId, useState } from 'react'
import { Icon } from './Icons.jsx'

// SettingsSection — one part of a cluster's settings: General, Replication, Security, Backup,
// Monitoring or Tuning, in that order in every cluster's panel, so a setting is found in the same
// place whatever the engine. Each says in one line what it holds now ("PMM: pmm-01", "LDAP ·
// Certificates"), so a folded panel still reads as a summary of the cluster.
//
// Folding is the reader's: it is remembered per section name in this browser, not per cluster, so
// someone who never touches Tuning folds it once. Every section starts open. A folded section's
// fields stay mounted (hidden), so what they are fetching or checking keeps going.

export const SECTION_ORDER = ['General', 'Replication', 'Security', 'Backup', 'Monitoring', 'Tuning']
const KEY = 'dbcanvas-settings-folded'
const loadFolded = () => { try { return new Set(JSON.parse(localStorage.getItem(KEY) || '[]')) } catch { return new Set() } }

export function SettingsSection({ title, summary, children }) {
  const [open, setOpen] = useState(() => !loadFolded().has(title))
  const id = useId()
  const toggle = () => setOpen((o) => {
    const next = !o
    try {
      const f = loadFolded()
      if (next) f.delete(title); else f.add(title)
      localStorage.setItem(KEY, JSON.stringify([...f]))
    } catch { /* not kept */ }
    return next
  })
  return (
    <section aria-labelledby={`${id}-h`} data-settings-section={title} className="rounded-lg border">
      <h4 id={`${id}-h`} className="m-0">
        <button type="button" aria-expanded={open} aria-controls={`${id}-b`} onClick={toggle}
          className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left hover:bg-surface2">
          <Icon.Chevron size={12} className={`shrink-0 text-muted transition-transform ${open ? '' : '-rotate-90'}`} />
          <span className="shrink-0 text-xs font-semibold uppercase tracking-wide">{title}</span>
          {summary && <span className="min-w-0 flex-1 truncate text-right text-xs text-muted" title={summary}>{summary}</span>}
        </button>
      </h4>
      <div id={`${id}-b`} hidden={!open} className="space-y-3 border-t px-2.5 pb-3 pt-2.5">{children}</div>
    </section>
  )
}

// The summaries the cluster forms share: the same settings carry the same keys on every engine.

const labelOf = (nodes, id) => nodes.find((n) => n.id === id)?.label || id

// monitoringSummary: who watches the cluster.
export function monitoringSummary(f, nodes) {
  const parts = []
  if (f.pmmNodeId) parts.push(`PMM: ${labelOf(nodes, f.pmmNodeId)}`)
  if (f.orchestratorNodeId) parts.push(`Orchestrator: ${labelOf(nodes, f.orchestratorNodeId)}`)
  return parts.join(' · ') || 'Not monitored'
}

// securitySummary: how members prove who they are, and who logs in how.
export function securitySummary(f) {
  const parts = []
  if (f.generateCert) parts.push('Certificates')
  if (f.ldapAuth) parts.push('LDAP')
  if (f.kerberosAuth) parts.push('Kerberos')
  if (f.enableOIDC) parts.push('Keycloak')
  if (f.enableVault) parts.push('OpenBao')
  if (f.keyringFile) parts.push('Keyring')
  return parts.join(' · ') || 'Defaults'
}

// backupSummary: what backs the cluster up, and to where.
export function backupSummary(f, nodes) {
  const parts = []
  if (f.useXtraBackup) parts.push('XtraBackup')
  if (f.enablePBM) parts.push('PBM')
  if (f.usePgBackRest) parts.push('pgBackRest')
  if (f.useBarman) parts.push('Barman')
  if (!parts.length) return 'None' // a store picked for a backup that is off backs nothing up
  if (f.xbPitr) parts.push('PITR')
  if (f.seaweedfsNodeId) parts.push(`to ${labelOf(nodes, f.seaweedfsNodeId)}`)
  return parts.join(' · ')
}

// TUNING_KEYS are the server settings the tuning fields write; empty means the engine's default.
const TUNING_KEYS = ['innodbBufferPoolSize', 'innodbRedoLogCapacity', 'innodbFlushLogAtTrxCommit', 'syncBinlog', 'maxConnections',
  'sharedBuffers', 'workMem', 'maintenanceWorkMem', 'effectiveCacheSize', 'walLevel', 'maxWalSize', 'wiredTigerCacheSizeGB', 'oplogSizeMB', 'maxmemory', 'maxmemoryPolicy']
export function tuningSummary(f) {
  const n = TUNING_KEYS.filter((k) => f[k] != null && String(f[k]).trim() !== '').length + (f.keepCoreDumps ? 1 : 0)
  return n ? `${n} setting${n === 1 ? '' : 's'} changed` : 'Defaults'
}

// generalSummary: the cluster's name, the version it runs (or will), and its OS.
export function generalSummary(f) {
  const ver = Object.keys(f).filter((k) => /Version$/.test(k) && k !== 'osVersion' && f[k]).map((k) => f[k])[0]
    || Object.keys(f).filter((k) => /Major$/.test(k) && f[k]).map((k) => f[k])[0]
  return [f.label, ver, [f.os, f.osVersion].filter(Boolean).join(' ')].filter(Boolean).join(' · ')
}

// replicationSummary: how many members, and how they keep each other in step.
export function replicationSummary(f, nodes) {
  const n = nodes.filter((x) => x.frameId === f.id).length
  const parts = [`${n} member${n === 1 ? '' : 's'}`]
  if (f.replMode) parts.push(f.replMode === 'semisync' ? 'semi-sync' : f.replMode)
  // GTID is a MySQL and MariaDB setting: a MongoDB, PostgreSQL or Valkey cluster never shows it.
  const gtidFamily = /^(pxc|mysql|mysqlcerepl|innodb|mysqlceinnodb|mariadbrepl|mariadbgalera)$/.test(f.type)
  if (gtidFamily && (f.gtid === true || (f.gtid == null && /^(pxc|mysql|mariadbrepl|mysqlcerepl)$/.test(f.type)))) parts.push('GTID')
  if (Number(f.pgSyncStandbys) > 0) parts.push(`${f.pgSyncStandbys} synchronous`)
  if (f.mysqlRouter) parts.push('Router')
  return parts.join(' · ')
}
