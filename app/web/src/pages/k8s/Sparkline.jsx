import { useEffect, useState } from 'react'
import { fmtTime } from '../../lib/time.js'
import { k8sUsageHistory } from '../../lib/k8sApi.js'
import { cpuText, memText, ofText, pctText, usageRows, NEAR, UsageBars } from './Bars.jsx'

// Sparkline.jsx: how an object's use moved over the recording, for the State tab.

const W = 240
const H = 36

// segments splits the samples where the recording has a hole, so no line is drawn over time that
// was not watched.
export function segments(points) {
  if (points.length < 2) return points.length ? [points] : []
  const steps = points.slice(1).map((p, i) => p.t - points[i].t).sort((a, b) => a - b)
  const gap = Math.max(60000, steps[Math.floor(steps.length / 2)] * 4)
  const out = [[points[0]]]
  for (let i = 1; i < points.length; i++) {
    if (points[i].t - points[i - 1].t > gap) out.push([])
    out[out.length - 1].push(points[i])
  }
  return out
}

function Line({ name, points, value, limit, text, title }) {
  const [at, setAt] = useState(null)
  const t0 = points[0].t
  const span = Math.max(1, points[points.length - 1].t - t0)
  const peak = Math.max(...points.map(value))
  // The limit is in the picture once use is anywhere near it; far below, it would flatten the line.
  const showLimit = limit > 0 && peak > 0.5 * limit
  const top = (showLimit ? Math.max(peak, limit) : peak) * 1.08 || 1
  const x = (t) => ((t - t0) / span) * W
  const y = (v) => H - 1 - (v / top) * (H - 3)
  const now = points[at ?? points.length - 1] || points[points.length - 1]
  const near = limit > 0 && value(now) / limit >= NEAR
  const move = (e) => {
    const box = e.currentTarget.getBoundingClientRect()
    const t = t0 + ((e.clientX - box.left) / Math.max(1, box.width)) * span
    let best = 0
    points.forEach((p, i) => { if (Math.abs(p.t - t) < Math.abs(points[best].t - t)) best = i })
    setAt(best)
  }
  return (
    <div title={title}>
      <div className="flex items-baseline justify-between gap-2 text-[11px]">
        <span className="text-muted">{name}</span>
        <span className={`font-mono tabular-nums ${near ? 'text-warning' : ''}`}>
          {at != null && <span className="text-muted">{fmtTime(now.t)} </span>}
          {limit > 0 ? `${ofText(value(now), limit, text)} (${pctText(value(now) / limit)})` : text(value(now))}
        </span>
      </div>
      <svg viewBox={`0 0 ${W} ${H}`} preserveAspectRatio="none" className="mt-0.5 block h-9 w-full" role="img" onPointerMove={move} onPointerLeave={() => setAt(null)}
        aria-label={`${name} from ${fmtTime(t0)} to ${fmtTime(points[points.length - 1].t)}: now ${text(value(points[points.length - 1]))}, at most ${text(peak)}`}>
        {showLimit && <line x1="0" x2={W} y1={y(limit)} y2={y(limit)} vectorEffect="non-scaling-stroke" strokeDasharray="4 3" className="stroke-warning" strokeWidth="1" />}
        {segments(points).map((s) => (s.length === 1
          ? <line key={s[0].t} x1={x(s[0].t) - 1} x2={x(s[0].t) + 1} y1={y(value(s[0]))} y2={y(value(s[0]))} vectorEffect="non-scaling-stroke" strokeWidth="2" className="stroke-primary" />
          : <polyline key={s[0].t} fill="none" vectorEffect="non-scaling-stroke" strokeWidth="1.5" strokeLinejoin="round" className="stroke-primary"
              points={s.map((p) => `${x(p.t).toFixed(1)},${y(value(p)).toFixed(1)}`).join(' ')} />))}
        {at != null && <line x1={x(now.t)} x2={x(now.t)} y1="0" y2={H} vectorEffect="non-scaling-stroke" strokeWidth="1" className="stroke-muted" />}
      </svg>
    </div>
  )
}

// UsageLines draws a series already read.
export function UsageLines({ data }) {
  const points = data?.points || []
  if (points.length < 2) return null
  const now = data.now || {}
  // A pod with one unlimited container has no limit of its own, so its line has none.
  return (
    <section className="space-y-2" aria-label="Use over the recording">
      {points.some((p) => p.mem) && <Line name="Memory" points={points} value={(p) => p.mem || 0} limit={now.memLimit || 0} text={memText} />}
      {points.some((p) => p.cpu) && <Line name="CPU" points={points} value={(p) => p.cpu || 0} limit={now.cpuLimit || 0} text={cpuText} />}
      {points.some((p) => p.volCap) && (
        <Line name={now.volShared ? "The node's disk" : 'Volume'} points={points} value={(p) => p.volUsed || 0} limit={points[points.length - 1].volCap || 0} text={memText}
          title={now.volShared ? "The volume is a directory on the node's disk." : undefined} />
      )}
      <div className="flex justify-between text-[10px] text-muted"><span>{fmtTime(points[0].t)}</span><span>{fmtTime(points[points.length - 1].t)}</span></div>
    </section>
  )
}

// Sparkline is what the State tab shows of an object's use: its lines over the recording, or its
// bars while there is only one reading (a capture, the first seconds of a watch).
export default function Sparkline({ ctx, uid }) {
  const [data, setData] = useState(null)
  const src = ctx?.src
  const at = ctx?.at || null
  const beat = ctx?.board?.metricsAt || ''
  const usage = ctx?.board?.usage?.[uid]
  const known = !!usage
  useEffect(() => { setData(null) }, [src, uid])
  useEffect(() => {
    if (!src || !uid || !known) return undefined
    const stop = new AbortController()
    k8sUsageHistory({ src, uid, to: at }, stop.signal).then(setData).catch(() => { /* the bars are still there */ })
    return () => stop.abort()
  }, [src, uid, at, beat, known])
  const lines = (data?.points || []).length > 1
  const rows = usageRows(usage)
  if (!lines && rows.length === 0) return null
  const notes = rows.filter((r) => r.note)
  return (
    <div className="space-y-1.5 border-b px-3 py-2.5">
      {lines ? <UsageLines data={data} /> : <UsageBars usage={usage} />}
      {lines && notes.map((r) => <p key={r.key} className="text-[11px] text-warning">{r.note}</p>)}
    </div>
  )
}
