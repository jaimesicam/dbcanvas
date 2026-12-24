import { fmtBytes } from '../lib/dashApi.js'

// LiveOverlay.jsx — what the canvas's Live view knows about a node, and the pieces that draw it:
// the bars, the role chip, the problems the engine reports, and LiveDetailsBody, the full details
// shown in the side panel's Live details tab (lib/useLiveStates.js polls for the figures). Every
// card carries a strip of its own (components/LiveCard.jsx) built from the same pieces, so a card
// and its details never disagree. Nothing here is drawn over the canvas.
//
// Trouble comes first: amber when the engine reports a replication problem (a stopped channel, a
// peer it cannot reach — app/livehealth.go), red when the database does not answer or the
// container is not running; the problems themselves are listed under the role.

// Green below 70%, amber to 90%, red above — and the number is always printed beside the bar,
// so the colour is never the only way to tell.
export const tone = (pct) => (pct >= 90 ? 'var(--danger)' : pct >= 70 ? 'var(--warning)' : 'var(--success)')

export const rate = (v) => (v == null ? '—' : `${fmtBytes(v)}/s`)
export const iops = (v) => (v == null ? '—' : v >= 1000 ? `${(v / 1000).toFixed(1)}k` : `${Math.round(v)}`)

// swapView: the bar and text for swap. A host with no swap at all says so — "0 B" alone would
// read as "fine" when it really means "the OOM killer, not swap, is what happens next".
export function swapView(d) {
  if (d.swapUsed == null && !d.hostSwapTotal) return null
  const used = d.swapUsed || 0
  const cap = d.swapMax || d.hostSwapTotal || 0
  if (!cap) return { pct: 0, text: 'no swap', title: 'The host has no swap configured: memory pressure ends in the OOM killer, not in swapping.' }
  return { pct: (used / cap) * 100, text: fmtBytes(used), title: `${fmtBytes(used)} swapped out of ${fmtBytes(cap)}${d.swapMax ? ' (container limit)' : ' (host swap)'}` }
}

export const ROLE_LABEL = {
  primary: 'PRIMARY', replica: 'REPLICA', secondary: 'SECONDARY', member: 'MEMBER',
  arbiter: 'ARBITER', router: 'ROUTER', standalone: 'STANDALONE',
}

export function Bar({ label, pct, text, hist }) {
  const p = Math.max(0, Math.min(100, pct || 0))
  return (
    <div className="flex items-center gap-1.5">
      <span className="w-8 shrink-0 text-[10px] font-semibold text-muted">{label}</span>
      <div className="relative h-1.5 min-w-0 flex-1 overflow-hidden rounded-full bg-surface2">
        <div className="absolute inset-y-0 left-0 rounded-full transition-[width] duration-500" style={{ width: `${p}%`, background: tone(p) }} />
      </div>
      {hist && <Spark values={hist} />}
      <span className="shrink-0 text-right font-mono text-[10px] tabular-nums text-fg" style={{ minWidth: 34 }}>{text}</span>
    </div>
  )
}

// Spark is the last minute or so of a percentage, on a fixed 0–100 scale so a flat 3% does not
// get stretched into a dramatic line.
function Spark({ values }) {
  if (values.length < 2) return null
  const w = 36, h = 12
  const pts = values.map((v, i) => `${(i / (values.length - 1)) * w},${h - (Math.min(100, v) / 100) * h}`).join(' ')
  return (
    <svg width={w} height={h} className="shrink-0" aria-hidden="true">
      <polyline points={pts} fill="none" stroke="var(--primary)" strokeWidth="1.2" strokeLinejoin="round" />
    </svg>
  )
}

export const warnStyle = { background: 'color-mix(in srgb, var(--warning) 20%, transparent)', color: 'var(--warning)' }
export const dangerStyle = { background: 'color-mix(in srgb, var(--danger) 18%, transparent)', color: 'var(--danger)' }

// health is the popup's one-word verdict, for the header dot: down, warn, ok, or unknown when the
// check got no answer.
export function health(data) {
  if (data.state !== 'running' || data.role?.down) return 'down'
  if (data.role?.problems?.length) return 'warn'
  if (data.role?.error || data.role?.settingUp) return 'unknown'
  return 'ok'
}
export const DOT = { down: 'var(--danger)', warn: 'var(--warning)', ok: 'var(--success)', unknown: 'var(--muted)' }

// NOT_RUNNING is what a deployed node that is not running says instead of its figures.
export const NOT_RUNNING = {
  stopped: ['NODE STOPPED', 'The container is stopped. Start it from the node’s menu.'],
  error: ['DEPLOY FAILED', 'The node failed to deploy; its log says why.'],
  unreachable: ['NOT RESPONDING', 'The deployment says running, but the container does not answer.'],
}

// crossFrom names where a cross-cluster primary replicates from: the source host's short name.
export const crossFrom = (role) => (role?.channels?.[0]?.source || role?.source || '').split('.')[0]

export const SETTING_UP = 'Its cluster is still being set up, so it has no role yet.'

export function RoleChip({ role, mismatch }) {
  if (!role) return null
  if (role.down) {
    return <span title={role.error || 'The database did not answer.'} className="rounded px-1.5 py-px text-[10px] font-bold tracking-wide" style={dangerStyle}>DB DOWN</span>
  }
  if (role.error) {
    return <span title={role.error} className="rounded bg-surface2 px-1.5 py-px text-[10px] font-semibold text-muted">ROLE ?</span>
  }
  if (role.settingUp) {
    return <span title={SETTING_UP} className="rounded bg-surface2 px-1.5 py-px text-[10px] font-semibold text-muted">SETTING UP</span>
  }
  const lead = role.role === 'primary' || (role.role === 'standalone' && role.access === 'rw') || role.role === 'router'
  return (
    <span className="flex shrink-0 items-center gap-1">
      <span className="whitespace-nowrap rounded px-1.5 py-px text-[10px] font-bold tracking-wide"
        title={role.crossCluster ? `The primary of this cluster, and the replica end of a link from ${crossFrom(role)} in another cluster.` : undefined}
        style={lead
          ? { background: 'color-mix(in srgb, var(--primary) 16%, transparent)', color: 'var(--primary)' }
          : { background: 'var(--surface2)', color: 'var(--fg)' }}>
        {ROLE_LABEL[role.role] || role.role.toUpperCase()}{role.access ? ` · ${role.access.toUpperCase()}` : ''}{role.crossCluster ? ` ← ${crossFrom(role)}` : ''}
      </span>
      {mismatch && (
        <span title={`The design says ${mismatch}; the server says otherwise — a failover, or a role changed by hand.`}
          className="whitespace-nowrap rounded px-1 py-px text-[10px] font-semibold" style={warnStyle}>
          ≠ design
        </span>
      )}
    </span>
  )
}

// roleDetail is the one line under the chip: the engine's own word for its state, lag, fan-out.
export function roleDetail(r) {
  if (!r || r.error || r.down) return ''
  const bits = []
  if (r.state) bits.push(r.state)
  if (r.lagSec != null) bits.push(`lag ${r.lagSec < 10 ? r.lagSec.toFixed(1) : Math.round(r.lagSec)}s`)
  if (r.replicas != null) bits.push(`${r.replicas} replica${r.replicas === 1 ? '' : 's'}`)
  return bits.join(' · ')
}

// designMismatch says what the design expected when the live role contradicts it. Only a
// member the design marks as primary, or explicitly not, can disagree.
export function designMismatch(node, frame, role) {
  if (!frame || !role || role.error || !node.role) return ''
  const livePrimary = role.role === 'primary'
  const liveFollower = role.role === 'replica' || role.role === 'secondary'
  if (node.role === 'primary' && liveFollower) return 'primary'
  if (node.role !== 'primary' && node.role !== 'arbitrator' && livePrimary) return node.role
  return ''
}

// Problems lists what the engine says is wrong with this node's replication, one line each. Zoomed
// out it is a count; the lines are in its tooltip.
const PROBLEMS_SHOWN = 4

export function Problems({ list, compact }) {
  if (!list?.length) return null
  const all = list.join('\n')
  if (compact) {
    return <span title={all} className="rounded px-1.5 py-px text-[10px] font-bold" style={warnStyle}>⚠ {list.length}</span>
  }
  const more = list.length - PROBLEMS_SHOWN
  return (
    <div className="space-y-0.5" title={all}>
      {list.slice(0, PROBLEMS_SHOWN).map((p) => (
        <div key={p} className="line-clamp-2 text-[10px] leading-tight" style={{ color: 'var(--warning)' }}>⚠ {p}</div>
      ))}
      {more > 0 && <div className="text-[10px] text-muted">+{more} more</div>}
    </div>
  )
}

// LiveDetailsBody is everything Live knows about one node: its role and what the engine reports
// wrong with it, then CPU (with its last minute), memory, disk, I/O wait, swap, network, read and
// write IOPS, and disk throughput. The side panel's Live details tab draws it.
export function LiveDetailsBody({ node, frame, data, compact }) {
  if (data.state !== 'running') {
    const [label, text] = NOT_RUNNING[data.state] || [String(data.state || '').toUpperCase(), '']
    return (
      <div className="space-y-1">
        <span title={text} className="rounded px-1.5 py-px text-[10px] font-bold tracking-wide" style={dangerStyle}>{label}</span>
        {!compact && text && <div className="text-[10px] text-muted">{text}</div>}
      </div>
    )
  }
  const r = data.role
  const d = data.disk
  const fsPct = d && d.fsTotal ? (d.fsUsed / d.fsTotal) * 100 : null
  const memText = data.memLimit ? `${fmtBytes(data.memUsed)}/${fmtBytes(data.memLimit)}` : fmtBytes(data.memUsed)
  const detail = roleDetail(r)
  const swap = swapView(data)
  const iowaitText = data.iowait == null ? '—' : `${data.iowait < 10 ? data.iowait.toFixed(1) : Math.round(data.iowait)}%`
  return (
    <div className="space-y-1">
      {r && (
        <div className="space-y-0.5">
          <span className="flex flex-wrap items-center gap-1">
            <RoleChip role={r} mismatch={designMismatch(node, frame, r)} />
            {compact && <Problems list={r.problems} compact />}
          </span>
          {!compact && detail && <div className="truncate text-[10px] text-muted" title={detail}>{detail}</div>}
          {!compact && r.down && r.error && (
            <div className="line-clamp-2 text-[10px] leading-tight" style={{ color: 'var(--danger)' }} title={r.error}>{r.error}</div>
          )}
          {!compact && <Problems list={r.problems} />}
        </div>
      )}
      <Bar label="CPU" pct={data.cpuPercent} text={`${Math.round(data.cpuPercent || 0)}%`} hist={compact ? null : data.cpuHist} />
      <Bar label="MEM" pct={data.memPercent} text={compact ? `${Math.round(data.memPercent || 0)}%` : memText} />
      {d && (
        <Bar label="DISK" pct={fsPct} text={compact ? `${Math.round(fsPct || 0)}%` : fmtBytes(d.dataBytes)} />
      )}
      {data.iowait != null && (
        <div title="I/O wait: the share of the last 10 seconds some task in this node was stalled on I/O (pressure stall info).">
          <Bar label="IOW" pct={data.iowait} text={iowaitText} />
        </div>
      )}
      {swap && !compact && (
        <div title={swap.title}><Bar label="SWAP" pct={swap.pct} text={swap.text} /></div>
      )}
      {!compact && (
        <>
          {d && (
            <div className="truncate text-[10px] text-muted" title={`${d.path} holds ${fmtBytes(d.dataBytes)}; the filesystem under it is ${fmtBytes(d.fsUsed)} of ${fmtBytes(d.fsTotal)} used`}>
              {d.path} · fs {Math.round(fsPct || 0)}% of {fmtBytes(d.fsTotal)}
            </div>
          )}
          {r?.load && <LoadRows load={r.load} qps={data.qps} tps={data.tps} />}
          <div className="flex items-center justify-between gap-1 font-mono text-[10px] tabular-nums text-fg">
            <span className="font-sans font-semibold text-muted">NET</span>
            <span title="Network in">↓ {rate(data.netIn)}</span>
            <span title="Network out">↑ {rate(data.netOut)}</span>
          </div>
          <div className="flex items-center justify-between gap-1 font-mono text-[10px] tabular-nums text-fg"
            title={data.readIops == null && data.writeIops == null ? 'Operation counts need two samples, and a kernel that reports them per container (cgroup v2).' : undefined}>
            <span className="font-sans font-semibold text-muted">IOPS</span>
            <span title="Read operations per second">R {iops(data.readIops)}</span>
            <span title="Write operations per second">W {iops(data.writeIops)}</span>
          </div>
          <div className="flex items-center justify-between gap-1 font-mono text-[10px] tabular-nums text-fg">
            <span className="font-sans font-semibold text-muted">I/O</span>
            <span title="Disk read">R {rate(data.diskRead)}</span>
            <span title="Disk write">W {rate(data.diskWrite)}</span>
          </div>
        </>
      )}
    </div>
  )
}

// perSec is a rate for the load rows: whole numbers, thousands as k.
export const perSec = (v) => (v == null ? '—' : v >= 1000 ? `${(v / 1000).toFixed(1)}k` : v >= 10 ? `${Math.round(v)}` : v.toFixed(1))

// connText is "used / max", the share in a tooltip.
export const connText = (l) => (l?.conns == null ? '—' : l.maxConns ? `${l.conns}/${l.maxConns}` : `${l.conns}`)

// LoadRows is what the database itself is doing: queries and transactions a second, and its
// connections against the most it accepts, with how many are running something now. An engine
// that does not count one shows a dash (PostgreSQL has no statement count without
// pg_stat_statements; MongoDB and Valkey no transactions).
function LoadRows({ load, qps, tps }) {
  const pct = load.conns != null && load.maxConns ? (load.conns / load.maxConns) * 100 : null
  return (
    <>
      <div className="flex items-center justify-between gap-1 font-mono text-[10px] tabular-nums text-fg">
        <span className="font-sans font-semibold text-muted">DB</span>
        <span title={load.queries == null ? 'This engine does not count statements' : 'Statements a second'}>QPS {perSec(qps)}</span>
        <span title={load.commits == null ? 'This engine does not count transactions' : 'Transactions committed or rolled back a second'}>TPS {perSec(tps)}</span>
      </div>
      <div title={`${load.conns ?? '?'} client connections open of ${load.maxConns ?? '?'} allowed${load.active != null ? `; ${load.active} running something now` : ''}`}>
        <Bar label="CONN" pct={pct} text={`${connText(load)}${load.active != null ? ` · ${load.active} act` : ''}`} />
      </div>
    </>
  )
}
