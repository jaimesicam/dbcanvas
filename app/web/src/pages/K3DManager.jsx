import { useEffect, useRef, useState } from 'react'
import { PanelTabs } from '../components/PanelTabs.jsx'
import { isVMNode, nodeHandle, nodeHandleLabel } from '../components/RuntimeField.jsx'
import { Button, Badge, Field, ConfirmButton, inputCls } from '../components/ui.jsx'
import { Icon } from '../components/Icons.jsx'
import { DEPLOY_TONE, k3dApi } from '../lib/stackApi.js'
import { SecretInline } from '../components/Secret.jsx'
import { K8sCollectorCard } from '../components/Diagnostics.jsx'
import { sendHandoff, useHandoff } from '../lib/handoff.js'
import { liveSource, statesAddress } from '../lib/k8sHandoff.js'
import { useTerminals } from '../terminal/TerminalProvider.jsx'
import { Help } from '../components/Tooltip.jsx'
import { HELP, TOOL_HELP, DEP_HELP } from '../lib/help.js'
import { CRFormEditor } from './CRFormEditor.jsx'
import { K8sObjectEditor } from './K8sObjectEditor.jsx'
import { K8sBackupManager } from './K8sBackupManager.jsx'
import { K8sLogicalReplicas } from './K8sLogicalReplicas.jsx'
import { K8sStorage } from './K8sStorage.jsx'
import { useFollowedState } from '../session/SessionProvider.jsx'
import K3DClusterSync from '../components/K3DClusterSync.jsx'
import { usePolling } from '../lib/usePolling.jsx'
import { sendToScratchboard } from '../lib/scratch/bus.js'

// K3DManager — a running k3s node of a K3D cluster frame.
//
// Everything Kubernetes happens on the *server* node: k3s ships kubectl and the admin kubeconfig,
// the operator source sits in /root, and that is where cr.yaml was applied from. So the panel
// leads with a root console on that node and the handful of commands worth having.

function CopyButton({ text }) {
  const [done, setDone] = useState(false)
  return (
    <button title="Copy"
      onClick={async () => { try { await navigator.clipboard.writeText(text) } catch { /* */ } setDone(true); setTimeout(() => setDone(false), 1200) }}
      className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg">
      {done ? <Icon.Check size={14} /> : <Icon.Copy size={14} />}
    </button>
  )
}

// KV renders one label/value row. `v` may be a React node — a link, a masked secret — so only
// primitives go through String(): an element would come out as "[object Object]".
function KV({ k, v, mono, help }) {
  const empty = v == null || v === ''
  return (
    <div className="flex justify-between gap-3">
      <span className="flex shrink-0 items-center gap-1 text-muted">{k}<Help text={help} /></span>
      <span className={`truncate text-fg ${mono ? 'font-mono text-xs' : ''}`}>
        {empty ? '—' : typeof v === 'object' ? v : String(v)}
      </span>
    </div>
  )
}

// The primary's pod is asked for by its labels: its name has four characters the operator makes up.
// Patroni 4 calls the role primary, the versions before it master.
export const pgPrimaryExec = (ns, cr) => `kubectl -n ${ns} exec -it -c database \\
  $(kubectl -n ${ns} get pod -o name -l 'postgres-operator.crunchydata.com/cluster=${cr},postgres-operator.crunchydata.com/role in (primary,master)') \\
  -- psql -U postgres`

function Code({ label, text }) {
  return (
    <div>
      <div className="mb-1 flex items-center justify-between">
        <span className="text-xs font-medium text-muted">{label}</span>
        <CopyButton text={text} />
      </div>
      <pre className="max-h-60 overflow-auto whitespace-pre rounded-lg border bg-bg p-2 font-mono text-[11px] leading-relaxed text-fg">{text}</pre>
    </div>
  )
}

const TABS = [
  { id: 'overview', label: 'Overview' },
  { id: 'kubectl', label: 'kubectl' },
  { id: 'kubeconfig', label: 'Kubeconfig' },
  { id: 'users', label: 'Users' },
  { id: 'operator', label: 'Operator' },
  // The custom resource as a form, generated from the CRD this cluster is running. Only for the
  // four Percona operators — the two Helm-installed community PostgreSQL ones are not a cr.yaml
  // DBCanvas wrote, and their charts are the place to change them.
  { id: 'cr', label: 'cr.yaml' },
  // The Secrets and ConfigMaps of the cluster. Beside cr.yaml deliberately: that tab is what the
  // operator is told to do, this is the objects it is told it with — the credentials it
  // reconciles, the TLS chains, and the tuning file. Any Kubernetes frame has them, so unlike
  // cr.yaml this is not gated on the operator being a Percona one.
  { id: 'data', label: 'Secrets & configs' },
  // What the cluster's TLS Secrets hold — ca.crt and tls.crt parsed — and whether they are valid,
  // read live so a cert-manager renewal shows up (app/k3dcerts.go).
  { id: 'certs', label: 'Certificates' },
  // The operator-run ClusterSync, when the frame was deployed with one (k3dclustersync.go).
  { id: 'sync', label: 'ClusterSync' },
  // Backups, restores, and the bucket they live in. Beside cr.yaml and the Secrets for the same
  // reason they are beside each other: that tab is the standing instruction to the operator, this
  // is the two things you ask it to do once — take a backup, put one back — plus the object store
  // underneath, which is the only part of a Percona cluster no Kubernetes object reports on.
  { id: 'backup', label: 'Backups' },
  // The cluster's volumes: every PVC with its size and use, and — on Ceph, with an operator that
  // can — growing the database volumes (app/k3dstorage.go). Any operator but OpenEverest, whose
  // clusters are its own.
  { id: 'storage', label: 'Storage' },
  // Only ever shown for a PXC-operator cluster that is one end of a replication link on the
  // canvas — it is the one operator whose custom resource can replicate from another cluster.
  { id: 'replication', label: 'Replication' },
  // Logical replicas of a Percona PostgreSQL cluster (app/k3dlogrepl.go). Everything interesting
  // about the feature happens after the cluster exists — add one to a running cluster, find out
  // why it is stuck, reseed it after a failover broke its slot — so it is a tab, not a frame knob.
  { id: 'logicalreplicas', label: 'Logical replicas' },
  { id: 'diag', label: 'Diagnostics' },
]

// The operators whose custom resource the cr.yaml editor can build a form for — the four Percona
// ones, which is where k3dCRDNames in app/k3dcrform.go stops too. CloudNativePG and Crunchy PGO
// are Helm-installed and were never a cr.yaml DBCanvas rewrote.
const CR_EDITABLE = new Set(['pxc', 'ps', 'psmdb', 'pg'])

// spec.logicalReplicas arrived in Percona Operator for PostgreSQL 3.1.0, so the tab is offered
// only for a cluster actually running that or newer — on an older one every action it exposes
// would be rejected by the API server. cfg.operatorVer is what is INSTALLED, resolved at deploy,
// so there is no "latest" to interpret here. Mirrors pgHasClusterFeatures in app/k3dpg.go.
const PG_LOGICAL_REPLICAS = (cfg) => {
  const v = String(cfg.operatorVer || '')
  if (!v) return false
  const seg = (i) => parseInt(v.split('.')[i] ?? '0', 10) || 0
  return seg(0) > 3 || (seg(0) === 3 && seg(1) >= 1)
}

// ClusterSync is the PSMDB operator's PerconaServerMongoDBClusterSync, from 1.23.0 — the tab is
// there on any such cluster, with a sync or without one (it can start one). Mirrors
// psmdbHasClusterSync in app/k3dclustersync.go.
const PSMDB_CLUSTERSYNC = (cfg) => {
  if (cfg.operator !== 'psmdb') return false
  const v = String(cfg.operatorVer || '')
  const seg = (i) => parseInt(v.split('.')[i] ?? '0', 10) || 0
  return !!v && (seg(0) > 1 || (seg(0) === 1 && seg(1) >= 23))
}

const ROLE_HELP = {
  view: 'read-only, this namespace',
  edit: 'read/write, this namespace (no RBAC/quota changes)',
  admin: 'full control, this namespace (including RBAC)',
  'cluster-admin': 'full control, every namespace',
}

function UsersTab({ stackId, frame, isServer }) {
  const api = frame ? k3dApi(stackId, frame.id) : null
  const [users, setUsers] = useState(null)
  const [err, setErr] = useState(null)
  const [busy, setBusy] = useState(false)
  const [form, setForm] = useState({ username: '', namespace: 'default', role: 'view' })

  const load = () => { if (api) api.users().then((r) => setUsers(r.users || [])).catch((e) => setErr(e.message)) }
  useEffect(load, [frame?.id])

  const run = async (fn) => {
    setErr(null); setBusy(true)
    try { await fn(); load() } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }

  const copyKubeconfig = async (username) => {
    try {
      const r = await api.userKubeconfig(username)
      await navigator.clipboard.writeText(r.kubeconfig)
    } catch (e) { setErr(e.message) }
  }

  if (!isServer) {
    return (
      <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
        RBAC users are cluster-wide — open the <span className="font-medium text-fg">server</span> node to manage them.
      </div>
    )
  }

  return (
    <div className="space-y-3">
      <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
        Each user is a real Kubernetes <span className="font-mono">User</span> (an X.509 client certificate), bound to a
        built-in ClusterRole. Copy a user's kubeconfig, use it from another node on this stack (e.g. the Linux Client
        node's terminal) with <span className="font-mono">--kubeconfig</span>, and confirm what it can and can't do.
      </div>
      {err && <div className="rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-xs text-danger">{err}</div>}

      <div className="space-y-2 rounded-lg border p-2">
        <div className="grid grid-cols-2 gap-2">
          <Field label="Username" help={TOOL_HELP.k8sUsername}>
            <input className={inputCls} value={form.username}
              onChange={(e) => setForm((f) => ({ ...f, username: e.target.value }))} placeholder="alice" />
          </Field>
          <Field label="Role" help={TOOL_HELP.k8sRole}>
            <select className={inputCls} value={form.role}
              onChange={(e) => setForm((f) => ({ ...f, role: e.target.value }))}>
              {Object.keys(ROLE_HELP).map((r) => <option key={r} value={r}>{r}</option>)}
            </select>
          </Field>
        </div>
        {form.role !== 'cluster-admin' && (
          <Field label="Namespace" help={HELP.k8sNamespace}>
            <input className={inputCls} value={form.namespace}
              onChange={(e) => setForm((f) => ({ ...f, namespace: e.target.value }))} placeholder="default" />
          </Field>
        )}
        <div className="text-xs text-muted">{ROLE_HELP[form.role]}</div>
        <Button size="sm" disabled={busy || !form.username.trim()}
          onClick={() => run(() => api.userCreate(form))}>
          <Icon.Plus size={14} /> Create user
        </Button>
      </div>

      <div className="space-y-1.5">
        {users === null && <div className="text-xs text-muted">Loading…</div>}
        {users !== null && users.length === 0 && <div className="text-xs text-muted">No users yet.</div>}
        {(users || []).map((u) => (
          <div key={u.username} className="flex items-center justify-between gap-2 rounded-lg border px-2.5 py-1.5 text-xs">
            <div className="min-w-0">
              <div className="truncate font-mono font-medium text-fg">{u.username}</div>
              <div className="truncate text-muted">
                {u.role}{u.role !== 'cluster-admin' && u.namespace ? ` · ${u.namespace}` : ''}
              </div>
            </div>
            <div className="flex shrink-0 gap-1">
              <Button variant="outline" size="sm" onClick={() => copyKubeconfig(u.username)}>
                <Icon.Copy size={14} /> Kubeconfig
              </Button>
              <ConfirmButton aria-label={`Delete user ${u.username}`} variant="outline" size="sm" disabled={busy}
                onConfirm={() => run(() => api.userDelete(u.username))}>
                <Icon.Trash size={14} />
              </ConfirmButton>
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}

// ReplicationTab — where this cluster sits in a cross-cluster replication link, and whether it
// is actually running. See app/k3drepl.go: the source declares the channel in its cr.yaml, the
// replica is seeded from a backup of the source and only then has the channel patched in.
function ReplicationTab({ stackId, frame, isServer }) {
  const api = frame ? k3dApi(stackId, frame.id) : null
  const [view, setView] = useState(null)
  const [err, setErr] = useState(null)
  const [busy, setBusy] = useState(false)
  const [note, setNote] = useState(null)

  const load = () => {
    if (!api) return
    api.replication().then(setView).catch((e) => setErr(e.message))
  }
  useEffect(load, [frame?.id])

  const reseed = async () => {
    setNote(null); setErr(null); setBusy(true)
    try { const r = await api.reseed(); setNote(r.message) } catch (e) { setErr(e.message) } finally { setBusy(false); load() }
  }
  return <ReplicationView view={view} err={err} note={note} busy={busy} isServer={isServer} onRefresh={load} onReseed={reseed} />
}

// CertsTab reads the cluster's TLS Secrets every 30 seconds while it is on screen, and remembers
// each certificate's serial between reads: a serial that changes is a renewal (or a re-issue), and
// says so until the panel is closed.
function CertsTab({ stackId, frame }) {
  const api = frame ? k3dApi(stackId, frame.id) : null
  const [view, setView] = useState(null)
  const [err, setErr] = useState(null)
  const [busy, setBusy] = useState(false)
  const seen = useRef({})       // secret → leaf serial first seen
  const [renewed, setRenewed] = useState({}) // secret → { from, at }

  const load = async () => {
    if (!api) return
    setBusy(true)
    try {
      const v = await api.certs()
      const changed = {}
      for (const s of v.secrets || []) {
        const serial = s.chain?.[0]?.serial
        if (!serial) continue
        const before = seen.current[s.secret]
        if (before && before !== serial) changed[s.secret] = { from: before, at: v.checkedAt }
        seen.current[s.secret] = serial
      }
      if (Object.keys(changed).length) setRenewed((prev) => ({ ...prev, ...changed }))
      setView(v); setErr(null)
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  useEffect(() => { load() }, [frame?.id])
  usePolling(load, 30000)
  return <CertsView view={view} err={err} busy={busy} renewed={renewed} onRefresh={load} />
}

const CERT_TONE = { valid: 'success', warning: 'warning', invalid: 'danger' }
const CHECK_LABEL = { dates: 'Dates', chain: 'Chain to ca.crt', strict: 'openssl verify -CAfile (strict)', key: 'tls.key matches' }

function fmtDate(s) {
  if (!s) return '—'
  const d = new Date(s)
  return isNaN(d) ? s : d.toISOString().replace('T', ' ').replace(/\.\d+Z$/, ' UTC')
}

function CertDetails({ c, title }) {
  return (
    <div className="space-y-0.5 rounded border bg-bg px-2 py-1.5 text-[11px]">
      <div className="flex items-center gap-1">
        <span className="font-medium text-fg">{title}</span>
        {c.isCA && <Badge tone="accent">CA</Badge>}
        {c.selfSigned && <Badge tone="muted">self-signed</Badge>}
        <span className={`ml-auto ${c.daysLeft < 0 ? 'text-danger' : c.daysLeft < 14 ? 'text-warning' : 'text-muted'}`}>
          {c.daysLeft < 0 ? 'expired' : `${c.daysLeft} days left`}
        </span>
      </div>
      <div className="font-mono text-fg break-all">{c.subject || '(empty subject)'}</div>
      <div className="text-muted">issued by <span className="font-mono">{c.issuer}</span></div>
      <div className="text-muted">{fmtDate(c.notBefore)} → {fmtDate(c.notAfter)}</div>
      {(c.dnsNames?.length > 0 || c.ips?.length > 0) && (
        <div className="text-muted">SANs: <span className="font-mono text-fg break-all">{[...(c.dnsNames || []), ...(c.ips || [])].join(', ')}</span></div>
      )}
      {c.usages?.length > 0 && <div className="text-muted">Usage: {c.usages.join(', ')}</div>}
      <div className="text-muted">Serial <span className="font-mono">{c.serial}</span></div>
      <div className="text-muted break-all">SHA-256 <span className="font-mono">{c.fingerprint}</span></div>
    </div>
  )
}

// CertsView is the rendering half of the Certificates tab (fetching is CertsTab's), so every state
// can be rendered without a server.
export function CertsView({ view, err, busy, renewed = {}, onRefresh }) {
  if (err) return <div className="rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-xs text-danger">{err}</div>
  if (!view) return <div className="text-xs text-muted">Loading…</div>
  return (
    <div className="space-y-3">
      <div className="flex items-center gap-2 text-[11px] text-muted">
        <span className="min-w-0 flex-1">
          Namespace <span className="font-mono">{view.namespace}</span> · read {fmtDate(view.checkedAt)} · refreshes every 30 s
        </span>
        <Button variant="outline" size="sm" disabled={busy} onClick={onRefresh}><Icon.Refresh size={14} /> Refresh</Button>
      </div>
      {view.secrets.length === 0 && (
        <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] text-muted">No Secret in this namespace carries a tls.crt yet.</div>
      )}
      {view.secrets.map((s) => (
        <div key={s.secret} className="space-y-2 rounded-lg border p-2 text-xs">
          <div className="flex items-center gap-2">
            <span className="min-w-0 flex-1 truncate font-mono font-medium text-fg">{s.secret}</span>
            {renewed[s.secret] && <Badge tone="primary">renewed</Badge>}
            <Badge tone={CERT_TONE[s.status] || 'muted'}>{s.status}</Badge>
            {s.tlsPem && (
              <button className="rounded p-0.5 text-muted hover:text-fg" title="Open in the Scratchboard's TLS Inspector (certificates only, not the key)"
                onClick={() => sendToScratchboard({ type: 'tls', title: s.secret, input: s.tlsPem, state: { ca: s.caPem || '' } })}>
                <Icon.Send size={13} />
              </button>
            )}
          </div>
          {renewed[s.secret] && (
            <div className="text-[11px] text-primary">Re-issued while this tab was open — serial was {renewed[s.secret].from}.</div>
          )}
          {s.certManager && (
            <div className="text-[11px] text-muted">
              cert-manager Certificate <span className="font-mono">{s.certManager.name}</span> · {s.certManager.issuer}
              {' · '}{s.certManager.ready ? 'Ready' : <span className="text-warning">not Ready{s.certManager.reason ? `: ${s.certManager.reason}` : ''}</span>}
              {s.certManager.revision ? ` · revision ${s.certManager.revision}` : ''}
              {s.certManager.renewalTime ? ` · renews ${fmtDate(s.certManager.renewalTime)}` : ''}
            </div>
          )}
          {s.parseError && <div className="text-[11px] text-danger">{s.parseError}</div>}
          {s.checks?.length > 0 && (
            <div className="space-y-0.5">
              {s.checks.map((c) => (
                <div key={c.name} className="flex items-start gap-1.5 text-[11px]">
                  <span className={c.ok ? 'text-success' : 'text-danger'}>{c.ok ? '✓' : '✗'}</span>
                  <span className="shrink-0 font-medium text-fg">{CHECK_LABEL[c.name] || c.name}</span>
                  <span className="min-w-0 text-muted">{c.detail}</span>
                </div>
              ))}
            </div>
          )}
          {(s.chain || []).map((c, i) => <CertDetails key={`t${i}`} c={c} title={i === 0 ? 'tls.crt — certificate' : `tls.crt — chain ${i}`} />)}
          {(s.ca || []).map((c, i) => <CertDetails key={`c${i}`} c={c} title={s.ca.length > 1 ? `ca.crt — ${i + 1}` : 'ca.crt'} />)}
          {s.ca?.length === 0 && s.chain?.length > 0 && <div className="text-[11px] text-muted">No ca.crt in this Secret.</div>}
        </div>
      ))}
    </div>
  )
}

// ReplicationView is the rendering half, separated from the fetching half so every state it can be
// in — not linked, source, replica running, replica stopped, still loading, errored — can be
// rendered and checked without a server. See app/k3drepl.go for what produces `view`.
export function ReplicationView({ view, err, note, busy, isServer, onRefresh, onReseed }) {
  if (!isServer) {
    return (
      <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
        Replication is a property of the whole cluster — open its <span className="font-medium text-fg">server</span> node.
      </div>
    )
  }
  if (err) return <div className="rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-xs text-danger">{err}</div>
  if (!view) return <div className="text-xs text-muted">Loading…</div>

  if (!view.role) {
    return (
      <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
        This cluster is not part of a replication link. Draw one on the canvas between it and another Kubernetes
        cluster running the PXC operator, then Deploy: the replica is restored from a backup of the source and
        follows it read-only.
      </div>
    )
  }

  const isReplica = view.role === 'replica'
  // Three states, not two. `running` is absent when there is nothing to read yet — a source, or a
  // replica whose channel has not been attached — and saying "stopped" there would be a lie.
  const runTone = view.running == null ? 'muted' : view.running ? 'success' : 'danger'
  const runText = view.running == null ? 'not attached yet' : view.running ? 'running' : 'stopped'

  return (
    <div className="space-y-3">
      <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
        {isReplica
          ? <>This cluster is a <span className="font-medium text-fg">replica</span> of <span className="font-mono">{view.peer}</span>. It
            was restored from a backup of it and the operator holds it read-only — write to the source.</>
          : <>This cluster is a <span className="font-medium text-fg">replication source</span> for <span className="font-mono">{view.peer}</span>. Its
            database pods each have their own address so the replica can dial them.</>}
      </div>

      <div className="space-y-2 text-sm">
        <KV k="Role" v={view.role} />
        <KV k="Channel" v={view.channel} mono />
        <KV k="This cluster" v={view.cluster} mono />
        <KV k="Other cluster" v={view.peer} mono />
        {isReplica && <KV k="Reads from" v={(view.sources || []).join(', ')} mono />}
        {!isReplica && <KV k="Reachable at" v={(view.exposed || []).join(', ')} mono />}
        {isReplica && <KV k="Seeded from" v={view.seededFrom} mono />}
        {isReplica && <KV k="Channel SSL" v={view.ssl || 'off'} />}
        {/* Present when a link over SSL had DBCanvas make this cluster's certificates from the
            Intranet CA — see app/k3dreplssl.go. */}
        {!!view.tlsCerts && <KV k="Certificates" v={view.tlsCerts} />}
        {!!view.tlsSans?.length && <KV k="Also naming" v={view.tlsSans.join(', ')} mono />}
      </div>

      {isReplica && (
        <>
          <div className="flex items-center justify-between rounded-lg border px-3 py-2">
            <span className="text-xs text-muted">Replication</span>
            <Badge tone={runTone}>{runText}</Badge>
          </div>
          {view.running === false && (
            <div className="rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-[11px] leading-snug text-danger">
              IO {view.ioRunning || '—'} · SQL {view.sqlRunning || '—'}
              {view.lastError ? <div className="mt-1 font-mono">{view.lastError}</div> : null}
            </div>
          )}
        </>
      )}

      {note && <div className="rounded-lg border px-3 py-2 text-[11px] leading-snug text-muted">{note}</div>}

      <div className="flex gap-2">
        <Button variant="ghost" size="sm" onClick={onRefresh} disabled={busy}>Refresh</Button>
        {isReplica && (
          <ConfirmButton variant="danger" size="sm" className="flex-1" disabled={busy} onConfirm={onReseed}
            confirmLabel={`Replace ${view.cluster}'s data?`}>
            Re-seed from {view.peer}
          </ConfirmButton>
        )}
      </div>
      {isReplica && (
        <p className="text-[11px] leading-snug text-muted">
          Deploy never re-seeds on its own — it only reconciles the channel — because the restore replaces this
          cluster's data. This button is how you ask for it deliberately; watch the node's deployment log.
        </p>
      )}
    </div>
  )
}

export default function K3DManager({ stackId, nodeId, frame, dep }) {
  const [tab, setTab] = useFollowedState(`tab:${nodeId}`, 'overview')
  const { openTerminal } = useTerminals()
  const cfg = dep.config || {}
  const sec = dep.secrets || {}
  const isServer = cfg.role === 'server'
  // Kubernetes States opens an editor of this cluster on an object: { tab, kind, ns, name }.
  const [sent, setSent] = useState(null)
  useHandoff(`dbcanvas.k3dPanel.${stackId}/${nodeId}`, (raw) => {
    try { const h = JSON.parse(raw); setSent({ ...h, n: Date.now() }); if (h.tab) setTab(h.tab) } catch { /* not ours */ }
  })
  const [kubeconfig, setKubeconfig] = useState(null)
  const [kubeconfigErr, setKubeconfigErr] = useState(null)
  useEffect(() => {
    if (tab !== 'kubeconfig' || !isServer || !frame || kubeconfig) return
    k3dApi(stackId, frame.id).kubeconfig()
      .then((r) => setKubeconfig(r.kubeconfig))
      .catch((e) => setKubeconfigErr(e.message))
  }, [tab, isServer, frame, stackId, kubeconfig])
  const ns = cfg.namespace || 'default'
  const cr = cfg.crName || 'cluster1'
  const isMongo = cfg.operator === 'psmdb'
  const isPG = cfg.operator === 'pg'
  const isPS = cfg.operator === 'ps'
  // CloudNativePG has no proxy tier and its own expose/status shape, so the Percona-shaped
  // front-end and expose rows below do not apply to it.
  const isCNPG = cfg.operator === 'cnpg'
  // Crunchy PGO does have the Percona shape (a primary Service plus pgBouncer, and it reuses
  // exposePg/exposePgbouncer), so it keeps those rows and only adds its own status block.
  const isPGO = cfg.operator === 'pgo'
  // OpenEverest is a platform, not one operator's cluster: there is no database cluster of
  // DBCanvas's making to describe, only the platform and the operators it installed.
  const isEverest = cfg.operator === 'everest'
  // The UI's host port (like a PMM node's), on the host this browser reached DBCanvas at.
  const everestHostUrl = isEverest && cfg.everestHostPort
    ? `http://${typeof location !== 'undefined' ? location.hostname : 'localhost'}:${cfg.everestHostPort}/` : null
  // The four operators name the same ideas differently: PXC and PS put a proxy in front of the
  // database, PSMDB has routers (and only when sharded), PostgreSQL has a pgBouncer pool.
  const kind = isMongo ? 'psmdb' : isPG ? 'pg' : isPS ? 'ps' : 'pxc'
  const anyPG = isPG || isPGO
  const frontEnd = isMongo
    ? (cfg.sharding ? 'mongos routers' : 'none (replica set)')
    : anyPG ? 'pgBouncer'
      : isPS ? (cfg.proxy === 'router' ? 'MySQL Router' : 'HAProxy')
        : (cfg.proxy === 'proxysql' ? 'ProxySQL' : 'HAProxy')
  const exposeDb = (isMongo ? cfg.exposeReplset : anyPG ? cfg.exposePg : isPS ? cfg.exposeMysql : cfg.exposePxc) || cfg.expose
  const exposeFront = (isMongo ? cfg.exposeMongos : anyPG ? cfg.exposePgbouncer : cfg.exposeProxy) || cfg.expose

  return (
    <div className="space-y-3">
      <div className="flex items-center justify-between">
        <span className="text-sm font-semibold">k3s {cfg.role || 'node'} · {cfg.hostname}</span>
        <Badge tone={DEPLOY_TONE[dep.state] || 'muted'}>{dep.state}</Badge>
      </div>

      {!isServer && (
        <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
          This is a worker node. kubectl, the kubeconfig and the operator source live on the cluster's
          <span className="font-medium text-fg"> server</span> node — open that one to drive the cluster.
        </div>
      )}

      <PanelTabs tabs={TABS.filter((t) => (t.id !== 'operator' || cfg.operator)
          && (t.id !== 'diag' || isServer)
          && (t.id !== 'data' || isServer)
          && (t.id !== 'certs' || (isServer && cfg.operator && cfg.operator !== 'everest'))
          && (t.id !== 'sync' || (isServer && PSMDB_CLUSTERSYNC(cfg)))
          && (t.id !== 'cr' || CR_EDITABLE.has(cfg.operator))
          && (t.id !== 'backup' || (CR_EDITABLE.has(cfg.operator) && isServer))
          && (t.id !== 'storage' || (cfg.operator && cfg.operator !== 'everest' && isServer))
          && (t.id !== 'replication' || (cfg.operator === 'pxc' && isServer))
          && (t.id !== 'logicalreplicas' || (cfg.operator === 'pg' && PG_LOGICAL_REPLICAS(cfg) && isServer)))} value={tab} onChange={setTab} />

      {tab === 'overview' && (
        <div className="space-y-2 text-sm">
          {everestHostUrl && (
            <a href={everestHostUrl} target="_blank" rel="noreferrer"
              className="flex items-center justify-center gap-2 rounded-lg border border-primary/40 bg-primary/10 px-3 py-2 text-sm font-medium text-primary hover:bg-primary/15">
              <Icon.External size={15} /> Open OpenEverest
            </a>
          )}
          <KV k="Cluster" help={DEP_HELP.Cluster} v={cfg.cluster} mono />
          <KV k="Role" help={DEP_HELP.Role} v={cfg.role === 'server' ? 'server (control plane)' : 'agent (worker)'} />
          <KV k="FQDN" help={DEP_HELP.FQDN} v={cfg.fqdn} mono />
          <KV k="Nodes" help={DEP_HELP.Nodes} v={cfg.nodes} />
          <KV k="Kubernetes" help={DEP_HELP.Kubernetes} v={cfg.k3sVersion || cfg.serverVersion} mono />
          <KV k="Budget" help={DEP_HELP.Budget} v={`${cfg.cpus} CPU · ${cfg.memoryGb} GiB (whole cluster)`} />
          {cfg.diskLimit && <KV k="Disk limit" help={DEP_HELP['Disk limit']} v={cfg.diskLimit} />}
          <KV k="LoadBalancer pool" help={DEP_HELP['LoadBalancer pool']} v={cfg.metallbRange || 'MetalLB not installed'} mono />
          {/* What is on the cluster, not what the canvas asked for: the two differ when the
              install failed, and this is the row that would have to say so. */}
          <KV k="cert-manager" help={DEP_HELP['cert-manager']} v={cfg.certManager || 'not installed'} mono />
          {cfg.certManager && <KV k="Certificate issuer" help={DEP_HELP['Certificate issuer']} v={cfg.certIssuer || 'the operator\u2019s own CA'} />}
          {Array.isArray(cfg.tlsHostList) && cfg.tlsHostList.length > 0 && (
            <div className="space-y-0.5">
              <div className="flex items-center gap-1 text-muted">Host names<Help text={DEP_HELP['Host names']} /></div>
              {cfg.tlsHostList.map((h) => (
                <div key={h.host} className="flex items-center gap-2 font-mono text-xs">
                  <span className="min-w-0 flex-1 truncate text-fg">{h.host}</span>
                  <span className="text-muted">{h.ip}</span>
                  <Badge tone={h.inCert ? 'success' : 'warning'}>{h.inCert ? 'in cert' : 'DNS only'}</Badge>
                </div>
              ))}
            </div>
          )}
          <KV k="Operator" help={DEP_HELP.Operator} v={cfg.operator ? `${isEverest ? 'OpenEverest' : cfg.operator.toUpperCase()} ${cfg.operatorVer}` : 'none'} />
          {cfg.operator && <KV k={isEverest ? 'DB namespace' : 'Namespace'} help={isEverest ? DEP_HELP['DB namespace'] : DEP_HELP.Namespace} v={ns} mono />}
          {cfg.operator && !isEverest && <KV k="Database cluster" help={DEP_HELP['Database cluster']} v={cr} mono />}
          {isEverest && (
            <KV k="Operators" help={DEP_HELP['Everest operators']}
              v={(cfg.everestEngines?.length ? cfg.everestEngines : (cfg.everestOperators || []).map((o) => `${o} pending`)).join(' · ') || '—'} mono />
          )}
          {everestHostUrl && (
            <KV k="Everest (host)" help={DEP_HELP['Everest (host)']} v={
              <a className="text-accent underline" href={everestHostUrl} target="_blank" rel="noreferrer">{everestHostUrl}</a>
            } />
          )}
          {isEverest && cfg.everestUrl && (
            <KV k="OpenEverest" help={DEP_HELP.OpenEverest} v={cfg.everestUrl === 'pending' ? 'awaiting a LoadBalancer address' : (
              <a className="text-accent underline" href={cfg.everestUrl} target="_blank" rel="noreferrer">{cfg.everestUrl}</a>
            )} />
          )}
          {isEverest && cfg.everestService && <KV k="Everest service" help={DEP_HELP['Everest service']} v={cfg.everestService} mono />}
          {isEverest && cfg.everestUser && <KV k="Everest user" help={DEP_HELP['Everest user']} v={cfg.everestUser} mono />}
          {isEverest && sec.everestPassword && (
            <KV k="Everest password" help={DEP_HELP['Everest password']} v={<SecretInline value={sec.everestPassword} />} />
          )}
          {cfg.operator && isCNPG && <KV k="Status" help={DEP_HELP.Status} v={cfg.cnpgStatus || 'unknown'} />}
          {cfg.operator && isCNPG && <KV k="Instances" help={DEP_HELP.Instances} v={`${cfg.cnpgInstances} · ${cfg.cnpgStorageGb} GiB each`} />}
          {cfg.operator && isCNPG && <KV k="PostgreSQL" help={DEP_HELP.PostgreSQL} v={cfg.cnpgPgVersion || "operator default"} />}
          {cfg.operator && isCNPG && <KV k="Expose · Postgres" help={DEP_HELP['Expose · Postgres']} v={cfg.cnpgExpose || 'ClusterIP'} />}
          {cfg.operator && isCNPG && <KV k="Endpoint" help={DEP_HELP.Endpoint} v={cfg.cnpgEndpoint || '—'} mono />}
          {cfg.operator && isCNPG && cfg.cnpgPooler && <KV k="PgBouncer" help={DEP_HELP.PgBouncer} v={`${cfg.cnpgPoolerInstances} pod(s) · ${cfg.cnpgPoolerMode} · ${cfg.cnpgPoolerExpose}`} />}
          {cfg.operator && isCNPG && cfg.cnpgPooler && <KV k="PgBouncer endpoint" help={DEP_HELP['PgBouncer endpoint']} v={cfg.cnpgPoolerEndpoint || '—'} mono />}
          {cfg.operator && isCNPG && <KV k="App role / database" help={DEP_HELP['App role / database']} v={`${cfg.cnpgAppUser || '—'} / ${cfg.cnpgAppDb || '—'}`} mono />}
          {cfg.operator && isCNPG && <KV k="Password in Secret" help={DEP_HELP['Password in Secret']} v={cfg.cnpgAppSecret || '—'} mono />}
          {cfg.operator && isPGO && <KV k="Status" help={DEP_HELP.Status} v={cfg.pgoStatus || 'unknown'} />}
          {cfg.operator && isPGO && <KV k="Instances" help={DEP_HELP.Instances} v={`${cfg.pgoInstances} · ${cfg.pgoStorageGb} GiB each`} />}
          {cfg.operator && isPGO && <KV k="PostgreSQL" help={DEP_HELP.PostgreSQL} v={cfg.pgoPgVersion || '—'} />}
          {cfg.operator && isPGO && <KV k="Endpoint" help={DEP_HELP.Endpoint} v={cfg.pgoEndpoint || '—'} mono />}
          {cfg.operator && isPGO && <KV k="App role / database" help={DEP_HELP['App role / database']} v={`${cfg.pgoAppUser || '—'} / ${cfg.pgoAppDb || '—'}`} mono />}
          {cfg.operator && isPGO && <KV k="Password in Secret" help={DEP_HELP['Password in Secret']} v={cfg.pgoAppSecret || '—'} mono />}
          {cfg.operator && isPS && <KV k="Replication" help={DEP_HELP.Replication} v={cfg.clusterType === 'async' ? 'Async (Orchestrator)' : 'Group Replication'} />}
          {cfg.operator && !isCNPG && !isEverest && <KV k={isMongo ? 'Topology' : 'Front end'} help={isMongo ? DEP_HELP.Topology : DEP_HELP.Backend} v={isMongo ? (cfg.sharding ? 'Sharded (rs0 + config servers + mongos)' : 'Replica set (rs0)') : frontEnd} />}
          {cfg.operator && !isCNPG && !isEverest && <KV k={isMongo ? 'Expose · replica set' : 'Expose · database'} help={HELP.k8sExpose} v={exposeDb} />}
          {cfg.operator && !isCNPG && !isEverest && (!isMongo || cfg.sharding) && (
            <KV k={isMongo ? 'Expose · mongos' : isPG ? 'Expose · pgBouncer' : 'Expose · proxy'} help={HELP.k8sExpose} v={exposeFront} />
          )}
          {/* The Percona PostgreSQL operator's 3.1.0 features, and only when the cluster has
              them: on an older operator these rows would all read "off", which is true of every
              cluster below 3.1.0 and tells nobody anything. */}
          {cfg.operator && isPG && !!cfg.pgStandbyOf && (
            <>
              <KV k="Standby of" v={cfg.pgStandbyOf} mono />
              <KV k="Streams from" v={cfg.pgStandbyHost || '—'} mono />
              <KV k="Source repository" v={cfg.pgStandbyRepo || 'not shared (streaming only)'} mono />
            </>
          )}
          {cfg.operator && isPG && !!cfg.pgLogicalReplicas && (
            <KV k="Logical replicas" help={DEP_HELP['Logical replicas']} v={cfg.pgLogicalReplicas} />
          )}
          {cfg.operator && isPG && !!cfg.pgTde && (
            <KV k="Encryption at rest" help={DEP_HELP['Encryption at rest']} v={cfg.pgTde} mono />
          )}
          {/* PXC and MongoDB keep theirs in their own field — same row, different CR section.
              Only when there is something to say: a row reading "off" would be true of most
              clusters and tell nobody anything. */}
          {cfg.operator && !!cfg.vaultEncryption && (
            <KV k="Encryption at rest" help={DEP_HELP['Encryption at rest']} v={cfg.vaultEncryption} mono />
          )}
          {cfg.operator && isPG && cfg.pgLogCollector && (
            <KV k="Persistent logging" help={DEP_HELP['Persistent logging']} v="fluent-bit + logrotate" />
          )}
          {!isEverest && <KV k="Backups" help={DEP_HELP.Backups} v={cfg.backupRepo || 'none'} />}
          {/* Only when there is something to say: an operator with no PITR configured would
              otherwise get a row saying "off", which is true of five of the six. */}
          {!!cfg.pitr && <KV k="Point-in-time recovery" help={DEP_HELP['Point-in-time recovery']} v={cfg.pitr} />}
          {cfg.debugStatus && (
            <KV k="Debugger" help={DEP_HELP.Debugger}
              v={cfg.debugStatus === 'listening'
                ? (cfg.debugPort
                  ? `Delve on 127.0.0.1:${cfg.debugPort} (in-stack ${cfg.fqdn}:${cfg.debugNodePort})`
                  : `Delve in-stack only (${cfg.fqdn}:${cfg.debugNodePort})`)
                : cfg.debugStatus}
              mono={cfg.debugStatus === 'listening'} />
          )}
          {!isEverest && <KV k="Monitored by" help={DEP_HELP['Monitored by']} v={cfg.monitoredBy} mono />}
          {cfg.monitoredBy && !isCNPG && !isPGO && <KV k="PMM service token" help={DEP_HELP['PMM service token']} v={cfg.pmmToken || 'not created'} />}
          {cfg.grafanaUrl && (
            <KV k="Grafana" help={DEP_HELP.Grafana} v={cfg.grafanaUrl === 'pending' ? 'awaiting a LoadBalancer address' : (
              <a className="text-accent underline" href={cfg.grafanaUrl} target="_blank" rel="noreferrer">{cfg.grafanaUrl}</a>
            )} />
          )}
          {/* The address above is a MetalLB one, so the Service it came from is worth naming:
              it is the single `kubectl get svc` that confirms it, and the only way to find the
              address again if the pool ever reassigns it. */}
          {cfg.grafanaService && <KV k="Grafana service" help={DEP_HELP['Grafana service']} v={cfg.grafanaService} mono />}
          {/* Credentials, so signing in does not mean going and reading $GRAFANA_PASSWORD.
              The password is masked in place — same contract as every other secret row. */}
          {cfg.grafanaUrl && <KV k="Grafana user" help={DEP_HELP['Grafana user']} v={cfg.grafanaUser || 'admin'} mono />}
          {cfg.grafanaUrl && sec.grafanaPassword && (
            <KV k="Grafana password" help={DEP_HELP['Grafana password']} v={<SecretInline value={sec.grafanaPassword} />} />
          )}
          {/* Whether a dashboard landed is worth stating: Grafana with Prometheus wired up
              but nothing to look at is the state that reads as "monitoring doesn't work". */}
          {cfg.grafanaUrl && <KV k="Grafana dashboard" help={DEP_HELP['Grafana dashboard']} v={cfg.grafanaDashboard || 'none installed'} />}
          {cfg.manifestDir && <KV k="Manifests" help={DEP_HELP.Manifests} v={cfg.manifestDir} mono />}
          <KV k={nodeHandleLabel(dep)} help={isVMNode(dep) ? DEP_HELP.VM : DEP_HELP.Container} v={nodeHandle(dep)} mono />
          {/* The live view of this cluster. Here rather than as another tab because it is a
              whole canvas — every object in the cluster at once — and this panel is a column.
              Server nodes only: the canvas samples through the server's kubectl, which is the
              only node that has one. */}
          {isServer && frame && (
            <Button variant="outline" size="sm" className="mt-2 w-full" title={HELP.k8sStatesWatch}
              onClick={() => {
                location.hash = statesAddress({ src: liveSource(stackId, frame.id) })
              }}>
              <Icon.Kubernetes size={16} /> Watch Kubernetes states
            </Button>
          )}
          <Button variant="outline" size="sm" className="w-full"
            onClick={() => openTerminal({ stackId, nodeId, title: `${cfg.hostname} · root` })}>
            <Icon.Nodes size={16} /> Open root console
          </Button>
        </div>
      )}

      {tab === 'kubectl' && (
        <div className="space-y-3">
          <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
            k3s ships kubectl and its own admin kubeconfig, so there is nothing to install or copy — open a root
            console on the <span className="font-medium text-fg">server</span> node and run these.
          </div>
          <Code label="The cluster" text={`kubectl get nodes -o wide
kubectl get pods -A`} />
          <Code label="MetalLB (LoadBalancer addresses come from the stack subnet)" text={`kubectl -n metallb-system get pods
kubectl -n metallb-system get ipaddresspool dbcanvas -o yaml`} />
          <Code label="From another node in the stack" text={`# LoadBalancer IPs are on the stack network, so any node (e.g. the VNC
# desktop) can reach them directly:
kubectl get svc -n ${ns}`} />
        </div>
      )}

      {tab === 'kubeconfig' && (
        isServer ? (
          <div className="space-y-3">
            <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
              This is the cluster's admin kubeconfig, pointed at k3d's own load balancer
              (<span className="font-mono">k3d-{cfg.cluster}-serverlb</span>) so it works from any other node
              on this stack — e.g. paste it into the <span className="font-medium text-fg">Linux Client</span> node's
              terminal after installing <span className="font-mono">kubectl</span> there. It is not reachable from
              your own machine unless you're on the stack's Docker network.
            </div>
            {kubeconfigErr && <div className="rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-xs text-danger">{kubeconfigErr}</div>}
            {kubeconfig ? <Code label="kubeconfig (admin)" text={kubeconfig} /> : !kubeconfigErr && <div className="text-xs text-muted">Loading…</div>}
          </div>
        ) : (
          <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
            The kubeconfig comes from the cluster's <span className="font-medium text-fg">server</span> node — open that one.
          </div>
        )
      )}

      {tab === 'users' && <UsersTab stackId={stackId} frame={frame} isServer={isServer} />}
      {tab === 'replication' && <ReplicationTab stackId={stackId} frame={frame} isServer={isServer} />}
      {tab === 'certs' && <CertsTab stackId={stackId} frame={frame} />}
      {tab === 'cr' && <CRFormEditor stackId={stackId} frame={frame} isServer={isServer} />}
      {tab === 'data' && <K8sObjectEditor stackId={stackId} frame={frame} isServer={isServer} want={sent?.tab === 'data' ? sent : null} />}
      {tab === 'sync' && isServer && PSMDB_CLUSTERSYNC(cfg) && frame && <K3DClusterSync stackId={stackId} frame={frame} cfg={cfg} />}
      {tab === 'backup' && <K8sBackupManager stackId={stackId} frame={frame} isServer={isServer} />}
      {tab === 'logicalreplicas' && <K8sLogicalReplicas stackId={stackId} frame={frame} isServer={isServer} />}
      {tab === 'storage' && <K8sStorage stackId={stackId} frame={frame} isServer={isServer} />}

      {tab === 'diag' && (
        frame
          ? <K8sCollectorCard stackId={stackId} frameId={frame.id} operator={cfg.operator} />
          : <div className="rounded-lg bg-surface2 px-3 py-2 text-xs text-muted">This node is not part of a Kubernetes frame.</div>
      )}

      {/* Crunchy PGO is installed from a Helm chart, not from a release tarball, so there is no
          bundle.yaml or cr.yaml to describe — what was applied is the archive on the server
          node. Everything below this branch is about the Percona operators' source tree. */}
      {tab === 'operator' && isPGO && (
        <div className="space-y-3">
          <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
            <span className="font-medium text-fg">Crunchy Postgres for Kubernetes {cfg.operatorVer}</span> is installed
            in <span className="font-mono">{ns}</span> from Crunchy's OCI Helm chart, through k3s' bundled
            helm-controller — so there is no release tarball on disk. The manifests DBCanvas generated and applied
            are archived on the server node instead.
          </div>
          <KV k="Manifests" help={DEP_HELP.Manifests} v={cfg.manifestDir || '—'} mono />
          <div className="rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-[11px] leading-snug text-muted">
            <span className="font-medium text-fg">The application role is deliberately not a superuser.</span>{' '}
            pgBouncer authenticates through an auth_query whose function excludes superusers, so a superuser
            application role can reach the primary directly but gets <span className="font-mono">no such user</span>{' '}
            from the pooler. Both tiers require TLS — connect with{' '}
            <span className="font-mono">sslmode=require</span>.
          </div>
          <Code label="The cluster the operator built" text={`kubectl get postgrescluster -n ${ns}
kubectl get pods -n ${ns}
kubectl get svc -n ${ns}          # EXTERNAL-IP comes from the MetalLB pool`} />
          <Code label={`Connect as ${cfg.pgoAppUser || cr}`} text={`kubectl -n ${ns} get secret ${cfg.pgoAppSecret || `${cr}-pguser-${cr}`} \\
  -o jsonpath='{.data.password}' | base64 -d; echo
# through the pgBouncer pool, from any node on the stack network:
psql "postgres://${cfg.pgoAppUser || cr}:<password>@${cfg.pgoEndpoint || '<EXTERNAL-IP>:5432'}/${cfg.pgoAppDb || cr}?sslmode=require"
# ...or straight from the primary pod:
${pgPrimaryExec(ns, cr)}`} />
          <Code label="What was applied, in order" text={`ls ${cfg.manifestDir || '/root/pgo'}
cat ${cfg.manifestDir || '/root/pgo'}/README.md
# the user Secrets go on BEFORE the PostgresCluster: PGO adopts an existing
# <cluster>-pguser-<user> Secret only when it carries the labels it selects by.
cd ${cfg.manifestDir || '/root/pgo'} && for f in [0-9]*.yaml; do kubectl apply -f "$f"; done`} />
        </div>
      )}

      {/* OpenEverest: the chart, its namespaces, and where the databases come from. */}
      {tab === 'operator' && isEverest && (
        <div className="space-y-3">
          <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
            <span className="font-medium text-fg">OpenEverest {cfg.operatorVer}</span> is installed from its Helm chart
            through k3s' helm-controller (release <span className="font-mono">everest-core</span> in{' '}
            <span className="font-mono">everest-system</span>). The Percona operators were installed by OLM into{' '}
            <span className="font-mono">{ns}</span>, from the catalog that chart release pins. This frame created no
            database: sign in to the Everest UI and create one there — it lands in <span className="font-mono">{ns}</span>.
          </div>
          <div className="rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-[11px] leading-snug text-muted">
            <span className="font-medium text-fg">Two addresses:</span>{' '}
            {everestHostUrl
              ? <>from your browser, <a className="text-accent underline" href={everestHostUrl} target="_blank" rel="noreferrer">{everestHostUrl}</a> (a host port on k3d's load balancer, like a PMM node's); </>
              : <>this cluster was deployed before the UI was published on the host, so redeploy it for a browser address, or port-forward with the kubectl line below; </>}
            from other nodes, {cfg.everestUrl || 'the MetalLB address'} on the stack network. Backups and PMM are
            configured in the UI too: a SeaweedFS node is a backup storage, a PMM node a monitoring endpoint.
          </div>
          <Code label="What Everest put on the cluster" text={`kubectl get pods -n everest-system     # everest-server, everest-operator
kubectl get pods -n everest-olm        # OLM and the everest-catalog
kubectl get databaseengines -n ${ns}   # one per operator, with the version OLM installed
kubectl get subscription,csv -n ${ns}
kubectl get databaseclusters -n ${ns}  # what the UI has created`} />
          <Code label="Reach the UI from your own machine" text={`kubectl -n everest-system port-forward svc/everest 8080:8080
# then http://localhost:8080 — sign in as ${cfg.everestUser || 'admin'}`} />
          <Code label="Add an operator later (a helm upgrade)" text={`kubectl -n kube-system edit helmchart everest-core
# under valuesContent → dbNamespace, set pxc / psmdb / postgresql: true
kubectl -n kube-system logs -f job/helm-install-everest-core`} />
          {cfg.manifestDir && <KV k="Manifests" help={DEP_HELP.Manifests} v={cfg.manifestDir} mono />}
        </div>
      )}

      {tab === 'operator' && cfg.operator && !isPGO && !isEverest && (
        <div className="space-y-3">
          <div className="rounded-lg bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
            The <span className="font-medium text-fg">{cfg.operator.toUpperCase()} operator {cfg.operatorVer}</span> is
            installed in <span className="font-mono">{ns}</span>. Its source — the tag's
            <span className="font-mono"> deploy/bundle.yaml</span> and the <span className="font-mono">cr.yaml</span> that
            was actually applied — is on the server node.
          </div>
          <KV k="Source" help={DEP_HELP.Source} v={cfg.operatorSrc} mono />
          <div className="rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-[11px] leading-snug text-muted">
            <span className="font-medium text-fg">cr.yaml was rewritten before it was applied:</span> every section's
            CPU/memory requests are commented out (the shipped requests do not fit this budget)
            {!isPG && <>, and anti-affinity is set to <span className="font-mono">none</span> — a 1–3 node cluster
              cannot place one database pod per node</>}.
            {isMongo ? (
              <> The cluster is a <span className="font-mono">{cfg.sharding ? 'sharded cluster' : 'replica set'}</span>,
                and its mongod pods are exposed as <span className="font-mono">{exposeDb}</span>
                {cfg.sharding && <> and the mongos routers as <span className="font-mono">{exposeFront}</span></>}.
              </>
            ) : isPG ? (
              <> PostgreSQL's own anti-affinity is already soft, so only the requests were touched. The primary is
                exposed as <span className="font-mono">{exposeDb}</span> and the pgBouncer pool as
                <span className="font-mono"> {exposeFront}</span>. Backups go to pgBackRest's
                <span className="font-mono"> repo1</span>.
              </>
            ) : (
              <> The front end is <span className="font-mono">{frontEnd}</span> (the other is disabled — the operator
                runs one). Services are exposed per section: the database as
                <span className="font-mono"> {cfg.exposePxc || cfg.expose}</span>, the proxy as
                <span className="font-mono"> {cfg.exposeProxy || cfg.expose}</span>.
              </>
            )}
          </div>
          <Code label="The cluster the operator built" text={`kubectl get ${kind} -n ${ns}
kubectl get pods -n ${ns}
kubectl get svc -n ${ns}          # EXTERNAL-IP comes from the MetalLB pool`} />
          {isPG ? (
            <Code label={`Connect to it as ${cr}`} text={`kubectl -n ${ns} get secret ${cr}-pguser-${cr} \\
  -o jsonpath='{.data.password}' | base64 -d; echo
# through the pgBouncer pool, which has no superusers, from any node on the stack network:
psql "postgres://${cr}:<password>@<EXTERNAL-IP>:5432/${cr}?sslmode=require"
# ...or as postgres, straight from the primary pod:
${pgPrimaryExec(ns, cr)}`} />
          ) : isMongo ? (
            <Code label="Connect to it (the userAdmin password)" text={`kubectl -n ${ns} get secret ${cr}-secrets \\
  -o jsonpath='{.data.MONGODB_USER_ADMIN_PASSWORD}' | base64 -d; echo
# from any node on the stack network (a LoadBalancer address, or from inside the cluster):
mongosh "mongodb://userAdmin:<password>@<EXTERNAL-IP>:27017/admin"
# ...or straight from a pod, which needs no exposed Service at all (it asks for the password):
kubectl -n ${ns} exec -it ${cr}-rs0-0 -c mongod -- mongosh -u userAdmin`} />
          ) : (
            <Code label="Connect to it (root password)" text={`kubectl -n ${ns} get secret ${cr}-secrets -o jsonpath='{.data.root}' | base64 -d; echo
# then, from any node on the stack network:
mysql -h <EXTERNAL-IP> -u root -p`} />
          )}
          {cfg.monitoredBy && (
            <Code label="Rotate the PMM service token (it expires)" text={`# create a new token on the PMM server (Admin role), then:
kubectl -n ${ns} patch secret ${isPG ? `${cr}-pmm-secret` : `${cr}-secrets`} --type='merge' \\
  -p='{"stringData": {"${isPG || isMongo ? 'PMM_SERVER_TOKEN' : 'pmmservertoken'}": "<new-token>"}}'
kubectl -n ${ns} rollout restart statefulset -l ${isPG
    ? `postgres-operator.crunchydata.com/cluster=${cr}`
    : `app.kubernetes.io/instance=${cr}`}`} />
          )}
          <Code label="The source, as applied" text={`ls ${cfg.operatorSrc}/deploy
# secrets.yaml was applied BEFORE cr.yaml (the operator reads the users while creating
# the cluster; a secret that arrives later changes nothing). Passwords are the node passwords (dbcanvas passwords).
kubectl apply -f ${cfg.operatorSrc}/deploy/secrets.yaml -n ${ns}
kubectl apply -f ${cfg.operatorSrc}/deploy/cr.yaml -n ${ns}   # re-apply after editing`} />
          {cfg.debugStatus && <IDEAttachGuide cfg={cfg} ns={ns} cr={cr} frameId={frame?.id} stackId={stackId} />}
        </div>
      )}
    </div>
  )
}

// Delve's listener inside the pod — k3ddebug.go's k3dDebugPort, which the NodePort fronts.
const K3D_DELVE_PORT = 40000

// Where each operator's main reconcile loop lives, for the "put your first breakpoint here" step.
// Mirrors k3ddebugapi.go's k3dDebugStartFile, which is what the in-app debugger opens on. The
// Deployment's name is not listed with it: it is the repository name, which the frame already
// records as the tail of debugBuildDir (/go/src/github.com/percona/<repo>).
const K3D_DEBUG_START_FILE = {
  pxc: 'pkg/controller/pxc/controller.go',
  ps: 'pkg/controller/ps/controller.go',
  psmdb: 'pkg/controller/perconaservermongodb/psmdb_controller.go',
  pg: 'percona/controller/pgcluster/controller.go',
}

// IDEAttachGuide — everything needed to attach an *external* IDE to the operator running under
// Delve. The in-app alternative is the Operator Debugger page, which needs none of it; this is
// here for people who would rather stay in their own editor.
//
// The three steps are in the order they have to happen: a local clone at the tag the deployed
// binary was built from (or the source paths will not match), the launch configuration, and the
// annotation that forces a reconcile so a breakpoint in Reconcile is actually reached.
//
// substitutePath is the piece that is easy to miss. The binary was compiled inside a builder
// container, so the paths in its DWARF are that container's — /go/src/github.com/percona/... — and
// without the mapping the debugger stops at a breakpoint it cannot show source for.
function IDEAttachGuide({ cfg, ns, cr, stackId, frameId }) {
  const listening = cfg.debugStatus === 'listening'
  const published = listening && cfg.debugPort > 0
  // The operator's repository: the Deployment's name, the clone's directory, and the tail of the
  // build directory the binary's DWARF was written with. One value, three uses.
  const repo = (cfg.debugBuildDir || '').split('/').filter(Boolean).pop() || 'percona-xtradb-cluster-operator'
  const startFile = K3D_DEBUG_START_FILE[cfg.operator] || ''
  const launch = `{
  "version": "0.2.0",
  "configurations": [
    {
      "name": "Attach ${cfg.operator.toUpperCase()} operator (dbcanvas)",
      "type": "go",
      "request": "attach",
      "mode": "remote",
      "host": "127.0.0.1",
      "port": ${cfg.debugPort},
      "substitutePath": [
        { "from": "\${workspaceFolder}", "to": "${cfg.debugBuildDir}" }
      ]
    }
  ]
}`
  // The operator only ever builds for Linux: it uses syscall.SIGUSR1, syscall.Mkfifo and
  // golang.org/x/sys/unix. A clone on Windows or macOS therefore type-checks as that OS and the
  // language server marks every one of those undefined — errors that are about the workspace's
  // platform, not the code. Pinning gopls to the platform the deployed binary was built for makes
  // them go away, and is a no-op on a Linux clone.
  const settings = `{
  "go.toolsEnvVars": { "GOOS": "linux", "GOARCH": "${cfg.debugGoarch || 'amd64'}" }
}`
  return (
    <div className="space-y-3">
      {listening && (
        <div className="flex items-center justify-between gap-3 rounded-lg border bg-surface2 px-3 py-2">
          <span className="text-[11px] leading-snug text-muted">
            <span className="font-medium text-fg">Debug it here instead.</span> The Operator debugger
            shows every pass of this operator and why it ran, traces one without stopping it, and steps
            through the code. No IDE, no clone and no Go toolchain.
          </span>
          <Button size="sm" onClick={() => {
            sendHandoff('dbcanvas.debugTarget', `${stackId}/${frameId}`)
            location.hash = 'diagnose/k8s-debugger'
          }}>
            <Icon.Bug size={14} /> Open debugger
          </Button>
        </div>
      )}
      <div className={`rounded-lg px-3 py-2 text-[11px] leading-snug text-muted ${listening
        ? 'border border-accent/30 bg-accent/10' : 'border border-warning/30 bg-warning/10'}`}>
        {listening ? (
          <>
            <span className="font-medium text-fg">The operator is running under Delve.</span> It was rebuilt from
            the {cfg.operatorVer} source with the optimiser off and runs as
            <span className="font-mono"> dlv exec</span>, listening on
            {published && <><span className="font-mono"> 127.0.0.1:{cfg.debugPort}</span> here and</>}
            <span className="font-mono"> {cfg.fqdn}:{cfg.debugNodePort}</span> from inside the stack. The pod keeps
            the released image — only its command changed — so the init containers it gives the database pods still
            resolve to the real operator image. Delve was started with
            <span className="font-mono"> --continue</span>, so the cluster is built whether or not you attach; the
            liveness and readiness probes and leader election are off, which is what lets you sit on a breakpoint
            without kubelet, the lease, or a lost Service endpoint taking the session down.
            <span className="mt-1 block">
              You can stop the debug session whenever you like: a <span className="font-mono">dbcanvas-debug-watchdog</span>{' '}
              sidecar clears any breakpoints your IDE left armed and resumes the operator within 10 seconds. Without it a
              leftover breakpoint fires on the next reconcile with nobody attached and the operator freezes silently —
              and the session after that shows the breakpoint as unverified. Check it with{' '}
              <span className="font-mono">kubectl -n {ns} logs deploy/{repo} -c dbcanvas-debug-watchdog</span>.
            </span>
            <span className="mt-1 block">
              On a Windows or macOS clone, set <span className="font-mono">GOOS</span> before anything else — the
              operator is Linux-only code (<span className="font-mono">syscall.SIGUSR1</span>,{' '}
              <span className="font-mono">syscall.Mkfifo</span>, <span className="font-mono">x/sys/unix</span>), so the
              language server otherwise fills the workspace with "undefined" errors that say nothing about the code.
              Breakpoints are unaffected either way: Delve resolves them, not gopls, and a Windows path is mapped by
              the <span className="font-mono">substitutePath</span> below.
            </span>
          </>
        ) : (
          <>
            <span className="font-medium text-fg">The debugger was requested but is not attached.</span>{' '}
            {cfg.debugStatus} — the operator is running normally from its released image.
          </>
        )}
      </div>
      {listening && !published && (
        <div className="rounded-lg border bg-surface2 px-3 py-2 text-[11px] leading-snug text-muted">
          The debugger is not published to the host, so there is nothing for an
          external IDE to attach to — use the button above. To attach an IDE instead, deploy again with
          <span className="font-medium text-fg"> Also publish the debugger to the host</span> ticked on the frame;
          k3d can only publish a port while the cluster is being created.
        </div>
      )}
      {published && (
        <>
          <Code label="1 · clone the source your IDE will step through (the tag the binary was built from)"
            text={`git clone -b v${cfg.operatorVer} https://github.com/percona/${repo}.git
cd ${repo}   # open THIS directory as the workspace`} />
          <Code label="2 · .vscode/settings.json — the operator is Linux-only code" text={settings} />
          <Code label="3 · .vscode/launch.json in that clone" text={launch} />
          <Code label="4 · break in Reconcile, then force one"
            text={`# breakpoint: ${startFile}, at the top of Reconcile()
# then, with the debugger attached:
kubectl -n ${ns} annotate ${cfg.operator} ${cr} debug="$(date +%s)" --overwrite`} />
          <Code label="Check on it from here" text={`kubectl -n ${ns} logs deploy/${repo} -c dbcanvas-debug-watchdog
kubectl -n ${ns} get svc ${repo}-delve
kubectl -n ${ns} logs deployment/${repo} | head -3
# ...prints Delve's own "API server listening at: [::]:${K3D_DELVE_PORT}"`} />
        </>
      )}
    </div>
  )
}
