import { Icon } from './Icons.jsx'
import { StatusPill as SharedPill } from './StatusPill.jsx'
import { sparkPath, lifeText, SOON_FRAC } from '../lib/stacksHome.js'
import { fmtBytes } from '../lib/dashApi.js'
import { notifDump, notifStack, openNotifDump } from '../lib/notifApi.js'
import { Time } from '../lib/time.js'

// StacksHome.jsx — the parts of the Stacks home page that draw one thing each: a status pill,
// a load line, a lifetime ring, this machine's figures, the side column's lists. The page
// itself, which owns the data, is StackList in pages/StackDesigner.jsx; the rules are in
// lib/stacksHome.js.

// DOT and STROKE spell the classes and colours out: Tailwind only generates the classes it
// can find written whole.
const DOT = { success: 'bg-success', warning: 'bg-warning', danger: 'bg-danger', info: 'bg-info', progress: 'bg-info', primary: 'bg-muted', muted: 'bg-muted/60' }
const STROKE = { success: 'var(--success)', warning: 'var(--warning)', danger: 'var(--danger)', info: 'var(--info)', progress: 'var(--info)', primary: 'var(--muted)', muted: 'var(--muted)' }

// StatusPill is a stack's state in the shared pill (components/StatusPill.jsx).
export function StatusPill({ state }) {
  return <SharedPill tone={state.tone} label={state.label} />
}

// StatusDot glows in its colour, and pulses while the stack is live. Decorative: the pill
// beside it says the same in words.
export function StatusDot({ state }) {
  const c = DOT[state.tone] || DOT.muted
  return (
    <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${c} ${state.live ? 'status-glow' : ''}`}
      style={{ boxShadow: `0 0 10px ${STROKE[state.tone] || 'transparent'}` }} />
  )
}

// Sparkline is a stack's last hour of load. With no samples it says so in a dash and a title —
// the watcher records history only while the history sampler is on, and only for running stacks.
export function Sparkline({ load, tone = 'success', w = 110, h = 26 }) {
  // The line and the figure that gives it a scale: the hour's peak. They share the width given.
  const lineW = w - 36
  const d = sparkPath(load, lineW, h)
  if (!d) {
    return <span className="text-xs text-muted" title="No load recorded in the last hour: the stack is not running, or the history sampler is off (Settings › Administration)">—</span>
  }
  const peak = Math.max(...load)
  return (
    <span className="flex items-center gap-1.5" title={`CPU over the last hour. Peak ${peak.toFixed(0)}%.`}>
      <svg role="img" aria-label={`Load over the last hour, peak ${peak.toFixed(0)}% CPU`} width={lineW} height={h} viewBox={`0 0 ${lineW} ${h}`}>
        <path d={d} fill="none" stroke={STROKE[tone] || STROKE.success} strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
      <span aria-hidden="true" className="w-[30px] shrink-0 text-right font-mono text-[10.5px] tabular-nums text-muted">{peak.toFixed(0)}%</span>
    </span>
  )
}

// LifeRing is how much of a stack's lifetime is left, as a ring and the time: amber under a
// quarter. "Never" for no expiry, a dash for a stack that is not deployed.
export function LifeRing({ life, never }) {
  if (!life) return <span className="font-mono text-xs text-muted">{never ? 'never' : '—'}</span>
  const C = 2 * Math.PI * 8.5
  const soon = life.frac < SOON_FRAC
  return (
    <span className="flex items-center gap-2" title={`${Math.round(life.frac * 100)}% of its lifetime left`}>
      <svg aria-hidden="true" width="22" height="22" viewBox="0 0 22 22">
        <circle cx="11" cy="11" r="8.5" fill="none" stroke="color-mix(in srgb, var(--fg) 10%, transparent)" strokeWidth="3" />
        <circle cx="11" cy="11" r="8.5" fill="none" stroke={soon ? 'var(--warning)' : 'var(--primary)'} strokeWidth="3"
          strokeDasharray={`${(C * life.frac).toFixed(1)} ${C.toFixed(1)}`} strokeLinecap="round" transform="rotate(-90 11 11)" />
      </svg>
      <span className={`font-mono text-xs tabular-nums ${soon ? 'text-warning' : 'text-muted'}`}>{lifeText(life.ms)}</span>
    </span>
  )
}

// HostFooter is this machine: the containers' CPU and memory against what the container host
// has, and the disk the data folder is on. A figure the server could not read is left out.
export function HostFooter({ host }) {
  if (!host) return null
  const items = []
  if (host.cpuPct != null) items.push({ k: 'CPU', v: `${Math.round(host.cpuPct)}%`, pct: host.cpuPct })
  if (host.memTotal) items.push({ k: 'Memory', v: `${fmtBytes(host.memUsed)} / ${fmtBytes(host.memTotal)}`, pct: (host.memUsed / host.memTotal) * 100 })
  if (host.diskTotal) items.push({ k: 'Disk', v: `${fmtBytes(host.diskUsed)} / ${fmtBytes(host.diskTotal)}`, pct: (host.diskUsed / host.diskTotal) * 100 })
  return (
    <div className="flex flex-wrap items-center gap-x-[18px] gap-y-1 px-4 py-2.5 text-xs text-muted">
      <span>This machine</span>
      {items.map((it) => (
        <span key={it.k} className="inline-flex items-center gap-[7px]">
          {it.k}
          <span role="meter" aria-label={`${it.k} in use`} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(it.pct)}
            className="inline-block h-[5px] w-[70px] overflow-hidden rounded-[3px] bg-fg/10">
            <span className="block h-full" style={{ width: `${Math.min(100, it.pct)}%`, backgroundImage: 'linear-gradient(135deg, var(--grad-from), var(--grad-to))' }} />
          </span>
          <span className="font-mono tabular-nums text-fg">{it.v}</span>
        </span>
      ))}
    </div>
  )
}

// AttentionCard is the side column's first card: what needs a look, each with the way to it.
// Calm, and short, when there is nothing.
export function AttentionCard({ items, loading, onOpen }) {
  // "Nothing needs attention" is a finding, so it waits for the list it is read from.
  if (loading) {
    return (
      <section aria-label="Needs attention" aria-busy="true" className="rounded-2xl border bg-surface p-4 shadow-sm">
        <div className="h-4 w-40 animate-pulse rounded bg-surface2" />
        <div className="mt-2 h-3 w-52 animate-pulse rounded bg-surface2" />
      </section>
    )
  }
  if (!items.length) {
    return (
      <section aria-label="Needs attention" className="rounded-2xl border bg-surface p-4 shadow-sm">
        <h2 className="flex items-center gap-2 text-sm font-semibold"><Icon.StatusOk size={15} className="text-success" /> Nothing needs attention</h2>
        <p className="mt-1 text-xs text-muted">No open alerts and no failed nodes.</p>
      </section>
    )
  }
  return (
    <section aria-label="Needs attention" className="rounded-2xl border border-warning/35 bg-surface p-4 shadow-sm">
      <h2 className="flex items-center gap-2 text-sm font-semibold">
        <span aria-hidden="true" className="h-2 w-2 rounded-full bg-warning" style={{ boxShadow: '0 0 10px var(--warning)' }} />
        Needs attention <span className="font-mono text-xs font-normal text-muted">{items.length}</span>
      </h2>
      <ul className="mt-1">
        {items.slice(0, 4).map((it) => (
          <li key={it.key} className="border-t pt-2.5 first:border-t-0 [&:not(:first-child)]:mt-2.5">
            <div className="flex items-start gap-1.5 text-[13px] font-medium">
              {it.tone === 'danger' ? <Icon.StatusCrit size={14} className="mt-0.5 shrink-0 text-danger" /> : <Icon.StatusWarn size={14} className="mt-0.5 shrink-0 text-warning" />}
              <span className="min-w-0 break-words">{it.title}</span>
            </div>
            <div className="mt-0.5 break-words text-xs text-muted">{it.meta}</div>
            <div className="mt-2 flex gap-2">
              <button type="button" onClick={() => onOpen(it.stackId)}
                className="ui-btn bg-primary inline-flex h-7 items-center rounded-lg px-2.5 text-xs font-medium text-primary-fg">Investigate</button>
            </div>
          </li>
        ))}
      </ul>
      {items.length > 4 && <div className="mt-2 text-xs text-muted">and {items.length - 4} more</div>}
    </section>
  )
}

const ACT_TONE = { success: ['bg-success/15', 'text-success', Icon.StatusOk], error: ['bg-danger/15', 'text-danger', Icon.StatusCrit],
  warning: ['bg-warning/15', 'text-warning', Icon.StatusWarn], info: ['bg-info/15', 'text-info', Icon.StatusInfo] }

// ActivityCard is the latest notifications, each with a tile for its kind; one about a stack
// opens that stack.
export function ActivityCard({ items, onOpen }) {
  return (
    <section aria-label="Recent activity" className="min-h-0 rounded-2xl border bg-surface p-4 shadow-sm">
      <h2 className="mb-2 text-sm font-semibold">Recent activity</h2>
      {items == null && <div className="space-y-2" aria-hidden="true">{[0, 1, 2].map((i) => <div key={i} className="h-8 animate-pulse rounded-lg bg-surface2" />)}</div>}
      {items && items.length === 0 && <p className="text-xs text-muted">Nothing yet. Deploys, alerts and finished jobs show here.</p>}
      {items && items.length > 0 && (
        <ol>
          {items.slice(0, 6).map((n) => {
            const [bg, fg, Ico] = ACT_TONE[n.severity] || ACT_TONE.info
            const stackId = notifStack(n)
            const opens = !!stackId || notifDump(n) > 0
            const Row = opens ? 'button' : 'div'
            return (
              <li key={n.id} className="border-t first:border-t-0">
                <Row {...(opens ? { type: 'button', onClick: () => { if (!openNotifDump(n)) onOpen(stackId) } } : {})}
                  className={`flex w-full gap-2.5 py-2 text-left ${opens ? '-mx-1.5 rounded-lg px-1.5 hover:bg-surface2' : ''}`}>
                  <span aria-hidden="true" className={`flex h-[26px] w-[26px] shrink-0 items-center justify-center rounded-lg ${bg} ${fg}`}><Ico size={13} /></span>
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-[12.5px]">{n.title}</span>
                    <span className="block break-words text-[11px] leading-snug text-muted">{n.body ? `${n.body} · ` : ''}<Time at={n.createdAt} relative /></span>
                  </span>
                </Row>
              </li>
            )
          })}
        </ol>
      )}
    </section>
  )
}
