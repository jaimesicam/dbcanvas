import { useEffect, useRef } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { fmtTime, timeHover, useTimeZone } from '../../lib/time.js'
import { reasonWords, stopPlace } from '../../lib/opdStep.js'

// StopStrip is every stop of the session, the oldest first. An earlier one shows the stack and values
// that were saved with it; the operator does not go back to it.
export default function StopStrip({ ctx }) {
  useTimeZone()
  const { state, stopN, openStop, live } = ctx
  const now = state?.status === 'stopped' ? state.stop : null
  const past = (state?.stops || []).filter((s) => s.n !== now?.n).sort((a, b) => a.n - b.n)
  const all = now ? [...past, now] : past
  const shown = stopN && all.some((s) => s.n === stopN) ? stopN : now?.n || 0
  const row = useRef(null)
  useEffect(() => { row.current?.querySelector('[aria-pressed="true"]')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' }) }, [shown, all.length])
  const sel = all.find((s) => s.n === shown)
  const keep = (s) => ctx.send('stopKeep', { n: s.n, on: !s.kept })
  if (!all.length) return <p className="shrink-0 px-1 text-[11px] text-muted">Stops of this session are listed here, each with its stack and values.</p>
  return (
    <section aria-label="Stops this session" className="flex shrink-0 items-center gap-2">
      <span className="shrink-0 text-[11px] text-muted">Stops</span>
      <div ref={row} className="flex min-w-0 flex-1 gap-1 overflow-x-auto py-0.5">
        {all.map((s) => {
          const on = s.n === shown
          return (
            <button key={s.n} type="button" aria-pressed={on} onClick={() => openStop(s === now ? 0 : s.n)} title={[`Stop ${s.n}, ${reasonWords(s)}`, s.detail, timeHover(s.at)].filter(Boolean).join('\n')}
              className={`inline-flex h-6 shrink-0 items-center gap-1 whitespace-nowrap rounded-full border px-2.5 text-[11px] ${on ? 'border-primary/50 bg-primary/15 text-primary' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>
              {s.kept && <><Icon.Pin size={10} /><span className="sr-only">kept</span></>}
              {s === now ? <b className="font-semibold">now</b> : fmtTime(s.at)} <span className="font-mono text-[10px]">{stopPlace(s)}</span>
            </button>
          )
        })}
      </div>
      {!live && sel && now && <button type="button" onClick={() => openStop(0)} className="shrink-0 rounded-lg border px-2 py-0.5 text-[11px] text-fg hover:bg-surface2">Back to now</button>}
      {sel && <button type="button" aria-pressed={!!sel.kept} disabled={!ctx.driving} onClick={() => keep(sel)} title={sel.kept ? 'Kept on disk. Click to let it go with the session' : 'Write this stop to disk: its place, stack and values, secrets masked'}
        className="inline-flex shrink-0 items-center gap-1 rounded-lg border px-2 py-0.5 text-[11px] text-fg hover:bg-surface2 disabled:opacity-50"><Icon.Pin size={11} /> {sel.kept ? 'Kept' : 'Keep'}</button>}
    </section>
  )
}
