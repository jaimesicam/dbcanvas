import { Button } from '../../components/ui.jsx'
import { fmtShort, fmtTime, timeHover, useTimeZone } from '../../lib/time.js'
import { gapsOf, lasting } from '../../lib/k8sTime.js'

// ReplayBanner says that the board is of a moment in the past, and leads back. Props: { ctx }.
// It is nothing while the board is of now.
export default function ReplayBanner({ ctx }) {
  useTimeZone()
  const at = ctx?.at
  if (!at) return null
  const kept = String(ctx.src || '').startsWith('rec:')
  const wall = ctx.wallNow || Date.now()
  const today = new Date(at).toDateString() === new Date(wall).toDateString()
  const from = ctx.recording?.from || 0
  const before = from > at // nothing was recorded yet
  const gap = gapsOf(ctx.entries).find((g) => at > g.from && at < g.to)
  return (
    <div role="status" className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-xl border border-warning/50 bg-warning/10 px-3 py-2 text-sm">
      <span className="font-semibold text-fg" title={timeHover(at)}>The board at {today ? fmtTime(at) : fmtShort(at, { seconds: true })}</span>
      <span className="text-muted">{lasting(wall - at)} ago</span>
      {ctx.replay?.loading && <span className="text-xs text-muted">Reading this moment…</span>}
      {gap && <span className="text-xs text-warning">Not watched from {fmtTime(gap.from)} to {fmtTime(gap.to)}: this is how it was before that.</span>}
      {before && <span className="text-xs text-warning">The recording begins at {today ? fmtTime(from) : fmtShort(from, { seconds: true })}: there is nothing before it. <button type="button" className="underline" onClick={() => ctx.goTo?.(from + 1000)}>Go to its start</button></span>}
      <Button size="sm" className="ml-auto" onClick={() => ctx.goLive?.()}>{kept ? 'Go to the end' : 'Back to live'}</Button>
    </div>
  )
}
