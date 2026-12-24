import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { inZone, timeZoneMode, useTimeZone } from '../../lib/time.js'
import { filterTime, fit, reveal, step, wholeView, windowFor } from '../../lib/opsTime.js'
import { Loaded } from './bits.jsx'
import { Around, LogGroups, OrderCard } from './TimeAround.jsx'
import TimeLanes from './TimeLanes.jsx'
import useTab from './useTab.js'

// TimelineTab { ctx }: what the capture remembers, on one clock. ctx.time is the moment asked for (ms,
// 0 for none); ctx.openTime(ms) moves it, and puts it in the address.

export const zoneName = () => {
  if (timeZoneMode() === 'utc') return 'UTC'
  try { return Intl.DateTimeFormat().resolvedOptions().timeZone || 'your local time' } catch { return 'your local time' }
}

export function Windows({ tl, value, onPick }) {
  return (
    <div role="group" aria-label="Window" className="flex rounded-xl border bg-surface p-0.5">
      {tl.windows.map((w) => (
        <button key={w.id} type="button" aria-pressed={value === w.id} title={`${w.n.toLocaleString('en-US')} records`} onClick={() => onPick(w.id)}
          className={`rounded-lg px-3 py-1 text-xs ${value === w.id ? 'bg-primary font-semibold text-primary-fg' : 'text-muted hover:text-fg'}`}>{w.label}</button>
      ))}
    </div>
  )
}

export default function TimelineTab({ ctx }) {
  useTimeZone()
  const [win, setWin] = useState('') // '' until somebody picks: the server takes the shortest that holds the moment
  const [zoomed, setZoomed] = useState(null)
  const [at, setAt] = useState(ctx.time || 0)
  const asked = useRef(ctx.time || 0) // what the first answer is made for
  const tab = useTab(ctx, 'timeline', win ? { window: win } : { at: asked.current || '' })
  const tl = tab.data

  // Another capture or cluster: its own window and moment.
  const place = `${ctx.src} ${ctx.cluster}`
  const was = useRef(place)
  useEffect(() => {
    if (was.current === place) return
    was.current = place
    setWin(''); setZoomed(null); setAt(ctx.time || 0); asked.current = ctx.time || 0
  }, [place]) // eslint-disable-line react-hooks/exhaustive-deps

  const whole = useMemo(() => (tl ? wholeView(tl) : null), [tl])
  const sel = at || tl?.at || 0
  const show = useCallback((ms) => {
    setAt(ms)
    if (!tl) return
    if (ms < whole.from) { setZoomed(null); setWin(windowFor(tl.windows, ms)) } else setZoomed((v) => reveal(v, whole, ms))
  }, [tl, whole])
  // The moment asked for from elsewhere: a citation, a step of a problem, Back.
  useEffect(() => { if (ctx.time && ctx.time !== at) show(ctx.time) }, [ctx.time]) // eslint-disable-line react-hooks/exhaustive-deps

  // With more records than one answer carries, a stretch is asked for by itself.
  const [part, setPart] = useState(null)
  const many = tl?.left > 0
  useEffect(() => {
    if (!zoomed || !many) { setPart(null); return undefined }
    const id = setTimeout(() => setPart({ from: Math.floor(zoomed.from), to: Math.ceil(zoomed.to) }), 250)
    return () => clearTimeout(id)
  }, [zoomed, many])
  const fine = useTab(ctx, part ? 'timeline' : '', part ? { ...part, at: Math.round(sel) } : {})
  const drawn = part && zoomed && fine.data && fine.data.start <= zoomed.from + 1000 && fine.data.start >= part.from - 1000 ? { ...tl, moments: fine.data.moments, left: fine.data.left || 0 } : tl

  // The records of the moment: with the first answer, then on their own, a little after the last step.
  const [ask, setAsk] = useState(0)
  useEffect(() => { const id = setTimeout(() => setAsk(sel), 120); return () => clearTimeout(id) }, [sel])
  const mine = tl && tl.at === sel
  const near = useTab(ctx, !mine && ask === sel && sel ? 'timeline' : '', { only: 'around', at: Math.round(sel) })
  const op = useTab(ctx, tl ? 'operator' : '')
  const got = mine ? tl : near.data?.at === Math.round(sel) ? near.data : null

  const kept = useMemo(() => (drawn ? filterTime(drawn, ctx.matches) : { lanes: [], moments: [] }), [drawn, ctx.matches])
  // A click is a place to come back to; the steps of the keyboard are not.
  const pick = (ms) => { show(ms); if (ms !== ctx.time) ctx.openTime(ms) }

  return (
    <Loaded tab={tab} what="everything the capture remembers">
      {() => (
        <div className="space-y-3.5">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
            <Windows tl={tl} value={win || tl.window} onPick={(id) => { setZoomed(null); setWin(id) }} />
            <span className="text-xs text-muted">Times in {zoneName()}</span>
            <span className="ml-auto"><Button size="sm" variant="outline" disabled={!ctx.report?.hasLogs} why="This capture has no log that Log Summary can read" onClick={() => ctx.openLogs(sel)}>Open all of it in Log Summary</Button></span>
          </div>
          <p className="rounded-xl border bg-surface px-4 py-3 text-[13px] text-muted">
            <b className="font-semibold text-fg">A capture is one instant, but it remembers.</b> Creation times, condition changes, container starts and ends, events, backup runs and log lines are put on one clock here. {inZone(tl.thin || '', tl.end)}
          </p>
          <TimeLanes tl={drawn} lanes={kept.lanes} moments={kept.moments} whole={whole} view={zoomed} busy={tab.loading || (part && fine.loading)}
            onView={(v) => setZoomed(v && fit(v.from, v.to - v.from, whole))} at={sel} onSelect={show} onPick={pick} onObject={ctx.openObject} />
          <div className="flex flex-wrap items-start gap-3.5">
            <div className="min-w-0 flex-[999_1_560px]">
              <Around ctx={ctx} records={(got?.around || []).filter((m) => !m.obj || ctx.matches(m.obj))} left={got?.aroundLeft} at={sel} day={tl.end} loading={!got && !near.error} error={mine ? '' : near.error}
                onStep={(dir) => { const t = step(kept.moments, sel, dir); if (t !== null) show(t) }} />
            </div>
            <div className="flex min-w-0 flex-[1_1_340px] flex-col gap-3.5">
              <OrderCard ctx={ctx} tl={tl} onSelect={pick} />
              <LogGroups ctx={ctx} view={op.data} day={tl.end} onSelect={pick} />
            </div>
          </div>
        </div>
      )}
    </Loaded>
  )
}
