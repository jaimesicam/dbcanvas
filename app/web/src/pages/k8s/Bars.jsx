// Bars.jsx: how much of its share an object uses. The bars are notes beside a card: amber at 85 %
// of a limit is the bar's own colour and never the card's.

export const NEAR = 0.85

const UNITS = ['B', 'Ki', 'Mi', 'Gi', 'Ti', 'Pi']

// memText prints bytes as a manifest would write them: "1.7 Gi".
export function memText(n) {
  let v = Number(n) || 0
  let i = 0
  while (Math.abs(v) >= 1024 && i < UNITS.length - 1) { v /= 1024; i++ }
  return `${v >= 100 || i === 0 ? Math.round(v) : Number(v.toFixed(1))} ${UNITS[i]}`
}

// cpuText prints millicores as cores: "0.05 CPU".
export function cpuText(milli) {
  const v = Number(milli) || 0
  const d = v >= 100 || v === 0 ? 1 : v >= 10 ? 2 : 3
  return `${Number((v / 1000).toFixed(d))} CPU`
}

// ofText is "1.7 of 2 Gi", with the unit once when both share it.
export function ofText(used, full, text) {
  const [a, ua] = text(used).split(' ')
  const [b, ub] = text(full).split(' ')
  return ua === ub ? `${a} of ${b} ${ub}` : `${a} ${ua} of ${b} ${ub}`
}

export const pctText = (share) => `${Math.round(share * 100)} %`

const clamp = (v) => Math.max(0, Math.min(1, v || 0))

// Bar draws use (dark) over what was asked for (light) against a full measure. One of them may be null.
export function Bar({ used, asked, full, near, label, tall = false, className = '' }) {
  const h = tall ? 'h-2' : 'h-1'
  const u = full > 0 && used != null ? clamp(used / full) : null
  const a = full > 0 && asked != null ? clamp(asked / full) : null
  return (
    <span role="img" aria-label={label} title={label} className={`relative block min-w-0 flex-1 overflow-hidden rounded-full bg-surface2 ${h} ${className}`}>
      {a > 0 && <span className={`absolute left-0 top-0 rounded-full bg-primary/30 ${h}`} style={{ width: `${a * 100}%` }} />}
      {u > 0 && <span className={`absolute left-0 top-0 rounded-full ${near ? 'bg-warning' : 'bg-primary'} ${h}`} style={{ width: `${Math.max(u * 100, 1)}%` }} />}
    </span>
  )
}

// memoryOf picks the limit to measure memory by: the pod's own, or that of the container nearest
// its limit. The kernel kills a container at its own limit, whatever the rest of the pod uses.
export function memoryOf(u) {
  if (!u?.mem) return null
  const pod = u.memLimit > 0 ? u.mem / u.memLimit : 0
  const cont = u.contMemLimit > 0 ? u.contMem / u.contMemLimit : 0
  if (cont > pod || (cont > 0 && !u.memLimit)) return { used: u.contMem, full: u.contMemLimit, share: cont, cont: u.cont }
  return { used: u.mem, full: u.memLimit || 0, share: pod, cont: '' }
}

// usageRows is what there is to draw for one object: only what was measured.
export function usageRows(u) {
  if (!u) return []
  const rows = []
  const mem = memoryOf(u)
  if (mem) {
    rows.push({ key: 'mem', name: 'Memory', ...mem, asked: mem.cont ? null : u.memReq, near: mem.share >= NEAR,
      text: mem.full ? ofText(mem.used, mem.full, memText) : `${memText(mem.used)}, no limit`,
      note: mem.share >= NEAR ? `${mem.cont ? `Container ${mem.cont} is` : 'It is'} at ${pctText(mem.share)} of its memory limit. At the limit it is killed.` : '' })
  }
  if (u.cpu > 0) {
    const share = u.cpuLimit > 0 ? u.cpu / u.cpuLimit : 0
    rows.push({ key: 'cpu', name: 'CPU', used: u.cpu, full: u.cpuLimit || 0, share, asked: u.cpuReq, near: share >= NEAR,
      text: u.cpuLimit ? ofText(u.cpu, u.cpuLimit, cpuText) : `${cpuText(u.cpu)}, no limit`,
      note: share >= NEAR ? `It is at ${pctText(share)} of its CPU limit. At the limit it is slowed down.` : '' })
  }
  if (u.volCap > 0) {
    const share = u.volUsed / u.volCap
    const what = u.volShared ? "node's disk" : 'volume'
    rows.push({ key: 'vol', name: u.volShared ? 'Disk' : 'Volume', used: u.volUsed || 0, full: u.volCap, share, near: share >= NEAR,
      text: ofText(u.volUsed || 0, u.volCap, memText),
      title: u.volShared ? "The volume is a directory on the node's disk, so this is how full that disk is." : '',
      note: share >= NEAR ? `The ${what} is ${pctText(share)} full.` : '' })
  }
  return rows
}

// UsageBars: an object's use against its limits. compact for a card: thin bars, the rest on hover.
// Nothing measured draws nothing; the page says once why.
export function UsageBars({ usage, compact = false }) {
  const rows = usageRows(usage)
  if (rows.length === 0) return null
  if (compact) {
    return (
      <div className="mt-1 space-y-0.5" data-usage-bars="compact">
        {rows.map((r) => (
          <div key={r.key} className="flex items-center gap-1.5 text-[10px] text-muted" title={[`${r.name}: ${r.text}.`, r.note || r.title].filter(Boolean).join(' ')}>
            <span className="w-8 shrink-0">{{ mem: 'mem', cpu: 'cpu', vol: r.name === 'Disk' ? 'disk' : 'vol' }[r.key]}</span>
            {r.full > 0 && <Bar used={r.used} asked={r.asked} full={r.full} near={r.near} label={`${r.name}: ${r.text}`} />}
            <span className={`shrink-0 font-mono tabular-nums ${r.near ? 'font-semibold text-warning' : ''} ${r.full > 0 ? '' : 'ml-auto'}`}>
              {r.full > 0 ? pctText(r.share) : r.text.split(',')[0]}
            </span>
          </div>
        ))}
      </div>
    )
  }
  return (
    <div className="space-y-1.5" data-usage-bars="full">
      {rows.map((r) => (
        <div key={r.key}>
          <div className="flex items-center gap-2 text-xs">
            <span className="w-16 shrink-0 text-muted">{r.name}</span>
            {r.full > 0 ? <Bar tall used={r.used} asked={r.asked} full={r.full} near={r.near} label={`${r.name}: ${r.text}`} /> : <span className="flex-1" />}
            <span className="shrink-0 text-right font-mono text-[11px] tabular-nums" title={r.title}>{r.text}</span>
          </div>
          {(r.note || r.cont) && (
            <div className={`pl-[4.5rem] text-[11px] ${r.note ? 'text-warning' : 'text-muted'}`}>{r.note || `In container ${r.cont}, the nearest to its limit.`}</div>
          )}
        </div>
      ))}
    </div>
  )
}
