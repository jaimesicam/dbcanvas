import { SettingsSection, generalSummary, replicationSummary, securitySummary, backupSummary, monitoringSummary, tuningSummary } from '../components/SettingsSection.jsx'
import { useEffect, useState } from 'react'
import { stackApi, frameApi } from '../lib/stackApi'
import { Badge, Button, Field, inputCls } from '../components/ui'
import { Icon } from '../components/Icons.jsx'
import { Help } from '../components/Tooltip.jsx'
import { HELP } from '../lib/help.js'
import { newestMajor } from '../lib/majors.js'
import { DBFileToolChecks } from '../components/FileTools.jsx'
import { MySQLTuningFields } from '../components/MySQLTuning.jsx'

// Designer forms for the non-Percona upstreams: MariaDB (standalone, replication,
// Galera) and MySQL Community (standalone, replication, InnoDB Cluster / GR).
//
// They live outside StackDesigner because all six share one non-trivial concern —
// picking an OS, a major series and a minor from a catalog whose coverage is uneven
// — and inlining that six more times is how the version pickers silently lost their
// minor lists once already. useUpstreamCatalog is the single implementation.

// useUpstreamCatalog drives the OS / OS-version / arch / major / minor pickers from
// a catalog endpoint, and keeps the object's current selection legal.
//
// The normalization effect is the point. Coverage genuinely differs across the
// image matrix (mariadb.org publishes no 10.6 for EL10 or Ubuntu noble; Oracle
// publishes no MySQL 8.0 for EL10), so switching OS can strand a selection on a
// series that has no packages. Rather than let that reach validation, each change
// re-derives the legal lists and snaps anything now-invalid to the first available
// value — except the minor, which falls back to '' meaning "newest available".
//
// `obj` is a node or a frame; majorKey/versionKey name its two version fields, so
// the same hook serves both shapes.
export function useUpstreamCatalog({ fetchCatalog, obj, majorKey, versionKey, patch, deployed }) {
  const [cat, setCat] = useState(null)
  useEffect(() => {
    let alive = true
    fetchCatalog(obj.arch).then((c) => { if (alive) setCat(c.images || []) }).catch(() => { /* keep defaults */ })
    return () => { alive = false }
  }, [obj.arch]) // eslint-disable-line react-hooks/exhaustive-deps

  const imgs = cat || []
  const hasAny = (i) => Object.values(i.versions || {}).some((a) => a.length)
  const osFamilies = [...new Set(imgs.filter(hasAny).map((i) => i.os))]
  const osVersions = [...new Set(imgs.filter((i) => i.os === obj.os).map((i) => i.osVersion))]
  const entry = imgs.find((i) => i.os === obj.os && i.osVersion === obj.osVersion)
  const majors = entry ? Object.keys(entry.versions || {}).filter((m) => (entry.versions[m] || []).length) : []
  const minors = (entry?.versions?.[obj[majorKey]]) || []

  useEffect(() => {
    if (deployed || !imgs.length) return
    const p = {}
    const osVer = osVersions.includes(obj.osVersion) ? obj.osVersion : (osVersions[0] ?? obj.osVersion)
    if (osVer !== obj.osVersion) p.osVersion = osVer
    const e2 = imgs.find((i) => i.os === obj.os && i.osVersion === osVer)
    const majorList = e2 ? Object.keys(e2.versions || {}).filter((m) => (e2.versions[m] || []).length) : []
    const major = majorList.includes(obj[majorKey]) ? obj[majorKey] : (newestMajor(majorList) ?? obj[majorKey])
    if (major !== obj[majorKey]) p[majorKey] = major
    const minorList = (e2?.versions?.[major]) || []
    if (obj[versionKey] && !minorList.includes(obj[versionKey])) p[versionKey] = ''
    if (Object.keys(p).length) patch(p)
  }, [imgs, obj.id, obj.os, obj.osVersion, obj[majorKey], obj[versionKey], deployed]) // eslint-disable-line react-hooks/exhaustive-deps

  return { imgs, osFamilies, osVersions, majors, minors, loading: cat === null }
}

// VersionPickers renders the five linked selects every one of these forms needs.
function VersionPickers({ obj, patch, deployed, majorKey, versionKey, majorLabel, cat }) {
  const lock = deployed ? 'opacity-70' : ''
  const { osFamilies, osVersions, majors, minors, loading } = cat
  return (
    <>
      <div className="grid grid-cols-2 gap-2">
        <Field label="OS" help={HELP.os} hint={deployed ? 'Fixed while it is deployed.' : ''}>
          <select className={`${inputCls} ${lock}`} value={obj.os} disabled={deployed} onChange={(e) => patch({ os: e.target.value })}>
            {osFamilies.map((o) => <option key={o} value={o}>{o}</option>)}
          </select>
        </Field>
        <Field label="OS version" help={HELP.osVersion}>
          <select className={`${inputCls} ${lock}`} value={obj.osVersion} disabled={deployed} onChange={(e) => patch({ osVersion: e.target.value })}>
            {osVersions.map((v) => <option key={v} value={v}>{v}</option>)}
          </select>
        </Field>
      </div>
      <div className="grid grid-cols-2 gap-2">
        <Field label={majorLabel} help={HELP.major(majorLabel)}>
          <select className={`${inputCls} ${lock}`} value={obj[majorKey]} disabled={deployed} onChange={(e) => patch({ [majorKey]: e.target.value, [versionKey]: '' })}>
            {majors.map((m) => <option key={m} value={m}>{m}</option>)}
          </select>
        </Field>
        <Field label="Version" help={HELP.minor(majorLabel)} hint={loading ? 'Loading…' : 'Blank = newest'}>
          <select className={`${inputCls} ${lock}`} value={obj[versionKey]} disabled={deployed} onChange={(e) => patch({ [versionKey]: e.target.value })}>
            <option value="">latest</option>
            {minors.map((v) => <option key={v} value={v}>{v}</option>)}
          </select>
        </Field>
      </div>
      {!loading && !majors.length && (
        <p className="text-xs text-warning">
          No packages for this OS/arch. Pick another combination, or run <code>dbcanvas versions update</code>.
        </p>
      )}
    </>
  )
}

// Check is one checkbox row, drawn the way every other designer form draws its options.
function Check({ checked, onChange, label, help, disabled }) {
  return (
    <label className={`flex items-center gap-2 text-sm ${disabled ? 'opacity-70' : ''}`}>
      <input type="checkbox" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
      <span>{label}</span>{help && <Help text={help} />}
    </label>
  )
}

// Shared tail: PMM, package proxy, file tools, InnoDB settings, TLS. Kept together because every form offers
// the same set and they behave identically across all six types. galera adds gcache-inspector
// to the file tools; cluster says they go on every member.
// CommonOptions are the settings every upstream MySQL-family node and cluster has. part, on a
// cluster, draws only the ones of one settings section ('general', 'replication', 'security',
// 'monitoring' or 'tuning'), so each lands in its section of the panel; a node draws them all.
function CommonOptions({ obj, patch, nodes, deployed, showGtid, showRepl, galera, cluster, part }) {
  const pmmNodes = nodes.filter((x) => x.type === 'pmm')
  const show = (k) => !part || part === k
  return (
    <>
      {show('replication') && showRepl && (
        <Field label="Replication mode" help={HELP.replMode} hint="Semi-sync makes the primary wait for one replica to acknowledge.">
          <select className={inputCls} value={obj.replMode || 'async'} disabled={deployed} onChange={(e) => patch({ replMode: e.target.value })}>
            <option value="async">async</option>
            <option value="semisync">semisync</option>
          </select>
        </Field>
      )}
      {show('monitoring') && (
        <Field label="Monitored by" help={HELP.pmm}>
          <select className={inputCls} value={obj.pmmNodeId || ''} disabled={deployed} onChange={(e) => patch({ pmmNodeId: e.target.value })}>
            <option value="">not monitored</option>
            {pmmNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
          </select>
        </Field>
      )}
      {show('replication') && showGtid && (
        <Check disabled={deployed} checked={obj.gtid !== false} onChange={(v) => patch({ gtid: v })} label="Enable GTID" help={HELP.gtid} />
      )}
      {show('general') && <Check disabled={deployed} checked={!!obj.useProxy} onChange={(v) => patch({ useProxy: v })} label="Install packages via the Intranet proxy" help={HELP.proxy} />}
      {show('general') && <DBFileToolChecks obj={obj} onPatch={patch} galera={galera} cluster={cluster} deployed={deployed} />}
      {show('tuning') && <MySQLTuningFields obj={obj} onPatch={patch} deployed={deployed} cluster={cluster} />}
      {show('security') && <Check disabled={deployed} checked={!!obj.generateCert} onChange={(v) => patch({ generateCert: v })} label="Issue a TLS certificate from the Intranet CA" help={HELP.generateCert} />}
      {show('security') && obj.generateCert && (
        <div className="grid grid-cols-2 gap-2">
          <Field label="Certificate TTL" help={HELP.certTTL}>
            <input type="number" min="1" className={inputCls} value={obj.certTtlValue ?? 365} disabled={deployed} onChange={(e) => patch({ certTtlValue: Number(e.target.value) })} />
          </Field>
          <Field label="Unit" help={HELP.certTTL}>
            <select className={inputCls} value={obj.certTtlUnit || 'days'} disabled={deployed} onChange={(e) => patch({ certTtlUnit: e.target.value })}>
              <option value="days">days</option>
              <option value="months">months</option>
              <option value="years">years</option>
            </select>
          </Field>
        </div>
      )}
    </>
  )
}

// OrchestratorPicker links a replication cluster to an Orchestrator node, and once
// the cluster is running lets discovery be re-seeded without a redeploy.
//
// Offered on the two replication kinds only. Orchestrator manages classic
// source/replica topologies — it has nothing to fail over in a Galera or Group
// Replication cluster, which elect their own primary.
//
// It works for MariaDB unchanged: Orchestrator detects the flavour from the version
// banner and reads MariaDB's own GTID state, and the topology account the baseline
// creates is the same one the Percona clusters use.
function OrchestratorPicker({ frame: f, stackId, nodes, patch, running }) {
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState('')
  const [err, setErr] = useState('')
  const orchestratorNodes = nodes.filter((x) => x.type === 'orchestrator')
  return (
    <>
      <Field
        label="Monitored by (Orchestrator)"
        hint={running ? 'Pick an Orchestrator node (or none), then apply to the running cluster.' : 'Optional — seeds topology discovery on an Orchestrator node.'}
      >
        <select className={inputCls} value={f.orchestratorNodeId || ''} onChange={(e) => { patch({ orchestratorNodeId: e.target.value }); setMsg(''); setErr('') }}>
          <option value="">none</option>
          {orchestratorNodes.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
        </select>
      </Field>
      {running && stackId && (
        <div className="space-y-1.5 rounded-lg border border-dashed p-2">
          <div className="text-xs text-muted">
            Seeds/refreshes topology discovery on the Orchestrator node now (clearing it just stops
            re-seeding — Orchestrator itself isn&apos;t asked to forget the cluster).
          </div>
          {err && <div className="rounded border border-danger/30 bg-danger/15 px-2 py-1 text-xs text-danger">{err}</div>}
          {msg && <div className="rounded border border-success/30 bg-success/15 px-2 py-1 text-xs text-success">{msg}</div>}
          <Button size="sm" className="w-full" disabled={busy}
            onClick={async () => {
              setBusy(true); setErr(''); setMsg('')
              try {
                const r = await frameApi(stackId, f.id).setOrchestrator(f.orchestratorNodeId || '')
                setMsg(f.orchestratorNodeId ? `Discovery seeded (${r.updated} node${r.updated === 1 ? '' : 's'}).` : `Link cleared (${r.updated} node${r.updated === 1 ? '' : 's'}).`)
              } catch (e) { setErr(e.message) } finally { setBusy(false) }
            }}>
            {busy ? 'Applying…' : (f.orchestratorNodeId ? 'Apply Orchestrator discovery' : 'Clear Orchestrator link')}
          </Button>
        </div>
      )}
    </>
  )
}

function ExportRow({ node: n, patchNode, deployed }) {
  return (
    <>
      <Check disabled={deployed} checked={!!n.exportEnabled} onChange={(v) => patchNode(n.id, { exportEnabled: v })} label="Publish port 3306 to the host" help={HELP.exportPort} />
      {n.exportEnabled && (
        <Field label="Host port" help={HELP.hostPort} hint={deployed ? 'Changing this needs a destroy + redeploy — published ports are fixed at container creation.' : '0 = pick a free port'}>
          <input type="number" min="0" className={inputCls} value={n.exportHostPort || 0} disabled={deployed} onChange={(e) => patchNode(n.id, { exportHostPort: Number(e.target.value) })} />
        </Field>
      )}
    </>
  )
}

// ---------------------------------------------------------------- MariaDB

// The DuckDB plugin's builds, as app/mariadb_duckdb.go has them: the gamma build exists for the
// one release in DUCKDB_GAMMA, the stable plugin from the release in DUCKDB_STABLE on (built for
// EL9, EL10, Debian and Ubuntu, not EL8). A series in neither has no plugin.
const DUCKDB_GAMMA = { '11.4': '11.4.13', '11.8': '11.8.9', '12.3': '12.3.3', '13.0': '13.0.2', '13.1': '13.1.1' }
const DUCKDB_STABLE = { '11.4': '11.4.14', '11.8': '11.8.10', '12.3': '12.3.4', '13.1': '13.1.2', '13.2': '13.2.1' }

// olderThan compares two dotted release numbers field by field.
function olderThan(a, b) {
  const x = a.split('.').map(Number); const y = b.split('.').map(Number)
  for (let i = 0; i < Math.max(x.length, y.length); i++) {
    if ((x[i] || 0) !== (y[i] || 0)) return (x[i] || 0) < (y[i] || 0)
  }
  return false
}

const isEL8 = (obj) => !['ubuntu', 'debian'].includes(obj.os) && String(obj.osVersion) === '8'

// duckDBBuild says which DuckDB plugin a MariaDB node or cluster gets: { build: 'stable' |
// 'gamma' } or { why } when it gets none. No exact version is the newest release with a plugin,
// which is what the deploy installs.
export function duckDBBuild(obj) {
  const major = obj.mariadbMajor; const version = obj.mariadbVersion
  const gamma = DUCKDB_GAMMA[major]
  const stable = isEL8(obj) ? undefined : DUCKDB_STABLE[major]
  if (!gamma && !stable) {
    if (DUCKDB_STABLE[major]) return { why: `The DuckDB plugin for ${major} is built for EL9 and EL10, not EL8.` }
    return { why: `MariaDB ${major} has no DuckDB plugin: pick 11.4 or newer.` }
  }
  if (!version) return { build: stable ? 'stable' : 'gamma' }
  if (stable && !olderThan(version, stable)) return { build: 'stable' }
  if (gamma && version === gamma) return { build: 'gamma' }
  const have = [gamma, stable && `${stable} or newer`].filter(Boolean).join(' or ')
  return { why: `The DuckDB plugin for ${major}${isEL8(obj) ? ' on EL8' : ''} exists for ${have} only.` }
}

// DuckDBOption installs the DuckDB storage engine plugin on a MariaDB node or on every member
// of a MariaDB cluster, and offers run_in_duckdb() (off unless ticked) where the stable plugin
// is installed. Both stay ticked when the version moves out of range, so the reason shows and
// validation refuses the deploy, rather than the choice vanishing unseen.
function DuckDBOption({ obj, patch, deployed, galera }) {
  const { build, why } = duckDBBuild(obj)
  const runWhy = build === 'stable' ? '' : 'Needs the stable DuckDB plugin (11.4.14, 11.8.10, 12.3.4, 13.1.2, 13.2.1 or newer, not on EL8).'
  return (
    <div>
      <Check disabled={deployed || (!!why && !obj.duckdb)} checked={!!obj.duckdb}
        onChange={(v) => patch(v ? { duckdb: true } : { duckdb: false, duckdbRunInDuckdb: false })}
        label="DuckDB storage engine (columnar analytics)" help={HELP.mariadbDuckDB} />
      {why && <p className={`ml-6 text-xs ${obj.duckdb ? 'text-danger' : 'text-muted'}`}>{why}</p>}
      {!why && obj.duckdb && build === 'gamma' && (
        <p className="ml-6 text-xs text-warning">This version gets the gamma build of the plugin; the stable plugin starts at 11.4.14, 11.8.10, 12.3.4, 13.1.2 and 13.2.1.</p>
      )}
      {!why && obj.duckdb && galera && (
        <p className="ml-6 text-xs text-warning">Galera replicates InnoDB tables only: a DuckDB table's rows stay on the member that wrote it.</p>
      )}
      {obj.duckdb && (
        <div className="ml-6">
          <Check disabled={deployed || (!!runWhy && !obj.duckdbRunInDuckdb)} checked={!!obj.duckdbRunInDuckdb}
            onChange={(v) => patch({ duckdbRunInDuckdb: v })}
            label="Allow run_in_duckdb()" help={HELP.mariadbDuckDBRun} />
          {runWhy && <p className={`ml-6 text-xs ${obj.duckdbRunInDuckdb ? 'text-danger' : 'text-muted'}`}>{runWhy}</p>}
        </div>
      )}
    </div>
  )
}

export function MariaDBNodeForm({ node: n, nodes, patchNode, deleteNode, deployed }) {
  const patch = (p) => patchNode(n.id, p)
  const cat = useUpstreamCatalog({
    fetchCatalog: stackApi.mariadbCatalog, obj: n,
    majorKey: 'mariadbMajor', versionKey: 'mariadbVersion', patch, deployed,
  })
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">MariaDB</span>
        <Badge tone="primary">standalone</Badge>
      </div>
      <Field label="Name" help={HELP.label}><input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patch({ label: e.target.value })} /></Field>
      <VersionPickers obj={n} patch={patch} deployed={deployed} majorKey="mariadbMajor" versionKey="mariadbVersion" majorLabel="MariaDB" cat={cat} />
      <DuckDBOption obj={n} patch={patch} deployed={deployed} />
      <CommonOptions obj={n} patch={patch} nodes={nodes} deployed={deployed} showGtid />
      <ExportRow node={n} patchNode={patchNode} deployed={deployed} />
    </div>
  )
}

export function MariaDBFrameForm({ frame: f, stackId, nodes, patchFrame, deleteFrame, deployed, running }) {
  const patch = (p) => patchFrame(f.id, p)
  const cat = useUpstreamCatalog({
    fetchCatalog: stackApi.mariadbCatalog, obj: f,
    majorKey: 'mariadbMajor', versionKey: 'mariadbVersion', patch, deployed,
  })
  const members = nodes.filter((x) => x.frameId === f.id)
  const primaries = members.filter((x) => x.role === 'primary').length
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">MariaDB Replication</span>
        <Badge tone="primary">{members.length} node{members.length === 1 ? '' : 's'}</Badge>
      </div>
      <SettingsSection title="General" summary={generalSummary(f)}>
        <Field label="Cluster name" help={HELP.clusterName} hint="Must be unique across the stack.">
          <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patch({ label: e.target.value })} />
        </Field>
        <VersionPickers obj={f} patch={patch} deployed={deployed} majorKey="mariadbMajor" versionKey="mariadbVersion" majorLabel="MariaDB" cat={cat} />
        <DuckDBOption obj={f} patch={patch} deployed={deployed} />
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} showGtid showRepl cluster part="general" />
      </SettingsSection>
      <SettingsSection title="Replication" summary={replicationSummary(f, nodes)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} showGtid showRepl cluster part="replication" />
        {/* MariaDB GTIDs are domain-server-seq; the domain is derived from the cluster
            name so every member shares it and two clusters never collide. */}
        {f.gtid !== false && (
          <p className="text-xs text-muted">
            GTID positions are <code>domain-server-seq</code>; the domain is derived from the cluster name.
          </p>
        )}
        <p className="text-xs text-warning">
          Secondaries are <code>read_only</code>, but MariaDB has no <code>super_read_only</code>, so a
          SUPER account (admin, app) can still write to one. Use the app credentials against the primary,
          or a non-SUPER user, if you need that guarantee — MySQL and Percona replicas set both.
        </p>
        {primaries !== 1 && (
          <p className="text-xs text-danger">Needs exactly one primary (has {primaries}).</p>
        )}
      </SettingsSection>
      <SettingsSection title="Security" summary={securitySummary(f)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} showGtid showRepl cluster part="security" />
      </SettingsSection>
      <SettingsSection title="Monitoring" summary={monitoringSummary(f, nodes)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} showGtid showRepl cluster part="monitoring" />
        <OrchestratorPicker frame={f} stackId={stackId} nodes={nodes} patch={patch} running={running} />
      </SettingsSection>
      <SettingsSection title="Tuning" summary={tuningSummary(f)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} showGtid showRepl cluster part="tuning" />
      </SettingsSection>

    </div>
  )
}

export function MariaDBGaleraFrameForm({ frame: f, nodes, patchFrame, deleteFrame, deployed }) {
  const patch = (p) => patchFrame(f.id, p)
  const cat = useUpstreamCatalog({
    fetchCatalog: stackApi.mariadbCatalog, obj: f,
    majorKey: 'mariadbMajor', versionKey: 'mariadbVersion', patch, deployed,
  })
  const members = nodes.filter((x) => x.frameId === f.id)
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">MariaDB Galera</span>
        <Badge tone="primary">{members.length} node{members.length === 1 ? '' : 's'}</Badge>
      </div>
      <SettingsSection title="General" summary={generalSummary(f)}>
        <Field label="Cluster name" help={HELP.clusterName} hint="Also the wsrep_cluster_name.">
          <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patch({ label: e.target.value })} />
        </Field>
        <VersionPickers obj={f} patch={patch} deployed={deployed} majorKey="mariadbMajor" versionKey="mariadbVersion" majorLabel="MariaDB" cat={cat} />
        <DuckDBOption obj={f} patch={patch} deployed={deployed} galera />
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} galera cluster part="general" />
      </SettingsSection>
      <SettingsSection title="Replication" summary={replicationSummary(f, nodes)}>
        <p className="text-xs text-muted">
          State transfer uses <code>mariabackup</code>. The seed is bootstrapped first, then each
          joiner starts in turn — Galera services one state transfer per donor at a time.
        </p>
        {members.length < 3 && (
          <p className="text-xs text-danger">Needs at least 3 members (has {members.length}).</p>
        )}
        {members.length >= 3 && members.length % 2 === 0 && (
          <p className="text-xs text-warning">
            An even member count cannot break a tie — use an odd number.
          </p>
        )}
      </SettingsSection>
      <SettingsSection title="Security" summary={securitySummary(f)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} galera cluster part="security" />
      </SettingsSection>
      <SettingsSection title="Monitoring" summary={monitoringSummary(f, nodes)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} galera cluster part="monitoring" />
      </SettingsSection>
      <SettingsSection title="Tuning" summary={tuningSummary(f)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} galera cluster part="tuning" />
      </SettingsSection>

    </div>
  )
}

// ---------------------------------------------------------------- MySQL Community

// `backup` is the XtraBackup options element (StackDesigner's XtraBackupOptions) and `encryption`
// the keyring-file one (KeyringFileFields), passed in so this file does not import the designer.
export function MySQLCENodeForm({ node: n, nodes, patchNode, deleteNode, deployed, backup, encryption }) {
  const patch = (p) => patchNode(n.id, p)
  const cat = useUpstreamCatalog({
    fetchCatalog: stackApi.mysqlceCatalog, obj: n,
    majorKey: 'mysqlceMajor', versionKey: 'mysqlceVersion', patch, deployed,
  })
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">MySQL Community</span>
        <Badge tone="primary">standalone</Badge>
      </div>
      <Field label="Name" help={HELP.label}><input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patch({ label: e.target.value })} /></Field>
      <VersionPickers obj={n} patch={patch} deployed={deployed} majorKey="mysqlceMajor" versionKey="mysqlceVersion" majorLabel="MySQL" cat={cat} />
      <CommonOptions obj={n} patch={patch} nodes={nodes} deployed={deployed} showGtid />
      {encryption}
      {backup}
      <ExportRow node={n} patchNode={patchNode} deployed={deployed} />
    </div>
  )
}

export function MySQLCEFrameForm({ frame: f, stackId, nodes, patchFrame, deleteFrame, deployed, running, backup, encryption }) {
  const patch = (p) => patchFrame(f.id, p)
  const cat = useUpstreamCatalog({
    fetchCatalog: stackApi.mysqlceCatalog, obj: f,
    majorKey: 'mysqlceMajor', versionKey: 'mysqlceVersion', patch, deployed,
  })
  const members = nodes.filter((x) => x.frameId === f.id)
  const primaries = members.filter((x) => x.role === 'primary').length
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">MySQL Replication</span>
        <Badge tone="primary">{members.length} node{members.length === 1 ? '' : 's'}</Badge>
      </div>
      <SettingsSection title="General" summary={generalSummary(f)}>
        <Field label="Cluster name" help={HELP.clusterName} hint="Must be unique across the stack.">
          <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patch({ label: e.target.value })} />
        </Field>
        <VersionPickers obj={f} patch={patch} deployed={deployed} majorKey="mysqlceMajor" versionKey="mysqlceVersion" majorLabel="MySQL" cat={cat} />
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} cluster showGtid showRepl part="general" />
      </SettingsSection>
      <SettingsSection title="Replication" summary={replicationSummary(f, nodes)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} cluster showGtid showRepl part="replication" />
        {primaries !== 1 && (
          <p className="text-xs text-danger">Needs exactly one primary (has {primaries}).</p>
        )}
      </SettingsSection>
      <SettingsSection title="Security" summary={securitySummary(f)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} cluster showGtid showRepl part="security" />
        {encryption}
      </SettingsSection>
      <SettingsSection title="Backup" summary={backupSummary(f, nodes)}>
        {backup}
      </SettingsSection>
      <SettingsSection title="Monitoring" summary={monitoringSummary(f, nodes)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} cluster showGtid showRepl part="monitoring" />
        <OrchestratorPicker frame={f} stackId={stackId} nodes={nodes} patch={patch} running={running} />
      </SettingsSection>
      <SettingsSection title="Tuning" summary={tuningSummary(f)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} cluster showGtid showRepl part="tuning" />
      </SettingsSection>

    </div>
  )
}

export function MySQLCEInnoDBFrameForm({ frame: f, nodes, patchFrame, deleteFrame, deployed }) {
  const patch = (p) => patchFrame(f.id, p)
  const cat = useUpstreamCatalog({
    fetchCatalog: stackApi.mysqlceCatalog, obj: f,
    majorKey: 'mysqlceMajor', versionKey: 'mysqlceVersion', patch, deployed,
  })
  const members = nodes.filter((x) => x.frameId === f.id)
  const mode = f.replMode || 'innodbcluster'
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">MySQL InnoDB Cluster / GR</span>
        <Badge tone="primary">{members.length} node{members.length === 1 ? '' : 's'}</Badge>
      </div>
      <SettingsSection title="General" summary={generalSummary(f)}>
        <Field label="Cluster name" help={HELP.clusterName} hint="Must be unique across the stack.">
          <input className={inputCls} value={f.label} disabled={deployed} onChange={(e) => patch({ label: e.target.value })} />
        </Field>
        <VersionPickers obj={f} patch={patch} deployed={deployed} majorKey="mysqlceMajor" versionKey="mysqlceVersion" majorLabel="MySQL" cat={cat} />
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} cluster part="general" />
      </SettingsSection>
      <SettingsSection title="Replication" summary={replicationSummary(f, nodes)}>
        <Field label="Mode" help={HELP.k8sPsReplication} hint="InnoDB Cluster adds MySQL Shell orchestration and cluster metadata on top of Group Replication.">
          <select className={inputCls} value={mode} disabled={deployed} onChange={(e) => patch({ replMode: e.target.value })}>
            <option value="innodbcluster">InnoDB Cluster (MySQL Shell)</option>
            <option value="groupreplication">Group Replication (raw)</option>
          </select>
        </Field>
        <Check disabled={deployed} checked={!!f.mysqlRouter} onChange={(v) => patch({ mysqlRouter: v })} label="Install MySQL Router on each member" />
        {members.length < 3 && (
          <p className="text-xs text-danger">Needs at least 3 members (has {members.length}).</p>
        )}
        {members.length >= 3 && members.length % 2 === 0 && (
          <p className="text-xs text-warning">
            Group Replication needs an odd member count to reach quorum.
          </p>
        )}
      </SettingsSection>
      <SettingsSection title="Security" summary={securitySummary(f)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} cluster part="security" />
      </SettingsSection>
      <SettingsSection title="Monitoring" summary={monitoringSummary(f, nodes)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} cluster part="monitoring" />
      </SettingsSection>
      <SettingsSection title="Tuning" summary={tuningSummary(f)}>
        <CommonOptions obj={f} patch={patch} nodes={nodes} deployed={deployed} cluster part="tuning" />
      </SettingsSection>

    </div>
  )
}

// ---------------------------------------------------------------- members

// UpstreamMemberForm edits one member of any of the four cluster types. Members
// carry only their own identity and export setting; everything else is the frame's.
export function UpstreamMemberForm({ node: n, frame, patchNode, deleteNode, deployed, roles }) {
  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">{frame?.label || 'Cluster'} member</span>
        {n.role ? <Badge tone={n.role === 'primary' ? 'primary' : 'muted'}>{n.role}</Badge> : null}
      </div>
      <Field label="Name" help={HELP.label}><input className={inputCls} value={n.label} disabled={deployed} onChange={(e) => patchNode(n.id, { label: e.target.value })} /></Field>
      {roles && (
        <Field label="Role" help={HELP.role} hint="Exactly one primary per cluster.">
          <select className={inputCls} value={n.role || 'secondary'} disabled={deployed} onChange={(e) => patchNode(n.id, { role: e.target.value })}>
            <option value="primary">primary</option>
            <option value="secondary">secondary</option>
          </select>
        </Field>
      )}
      <ExportRow node={n} patchNode={patchNode} deployed={deployed} />
    </div>
  )
}
