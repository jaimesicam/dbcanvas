import { useState } from 'react'
import { countText, dayLabel, dayText, lastWrong, months, stateTone, stateWord } from '../../lib/opsBackups.js'
import { Cite, Fold, ObjLink, Tone, linkCls } from './bits.jsx'

// BackupStrip.jsx: a schedule as a calendar. One column per day; a day's state is a shape, a colour and,
// on hover, for a screen reader and once it is picked, words.

const BOX = {
  succeeded: 'border-success bg-success/20 text-success', failed: 'border-danger bg-danger text-white', missed: 'border-dashed border-danger bg-transparent text-danger',
  running: 'border-primary bg-primary/15 text-primary', unknown: 'border-border bg-surface2 text-muted', none: 'border-transparent bg-transparent text-muted',
}
const SHAPE = {
  succeeded: <polyline points="3 6.5 5 8.5 9 3.8" />, failed: <><line x1="3.4" y1="3.4" x2="8.6" y2="8.6" /><line x1="8.6" y1="3.4" x2="3.4" y2="8.6" /></>, missed: <line x1="3" y1="6" x2="9" y2="6" />,
  running: <polygon points="4 3 9 6 4 9" fill="currentColor" />, unknown: <><path d="M4.2 4.4a1.8 1.8 0 1 1 2.6 1.7c-.6.3-.8.6-.8 1.1" /><line x1="6" y1="9.1" x2="6" y2="9.1" /></>, none: <circle cx="6" cy="6" r=".6" fill="currentColor" />,
}
export const StateMark = ({ state, className = '' }) => (
  <span aria-hidden="true" data-state={state} className={`inline-flex h-[18px] w-[18px] shrink-0 items-center justify-center rounded border ${BOX[state] || BOX.unknown} ${className}`}>
    <svg width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round">{SHAPE[state] || SHAPE.unknown}</svg>
  </span>
)

export function StripLegend() {
  return (
    <div className="flex flex-wrap gap-x-4 gap-y-1 text-[11px] text-muted">
      {['succeeded', 'failed', 'missed', 'running', 'unknown', 'none'].map((s) => <span key={s} className="inline-flex items-center gap-1.5"><StateMark state={s} />{stateWord(s)}</span>)}
    </div>
  )
}

const SHOWN = 35
export default function BackupStrip({ ctx, s, onRun, start }) {
  const [all, setAll] = useState(false)
  const [day, setDay] = useState(start ?? lastWrong(s.days))
  const days = all ? s.days : s.days.slice(-SHOWN)
  const picked = s.days.find((d) => d.day === day)
  const say = ctx.fmt.inZone
  return (
    <div className="border-b px-4 py-3 last:border-b-0">
      <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-[13px]">
        <h3 className="font-semibold">{s.name}</h3>
        {s.expr && <span className="text-muted">{s.words ? `${s.words} ${s.zone} ` : ''}<code className="font-mono text-[11px]">{s.expr}</code></span>}
        <Tone tone={s.tone} className="min-w-0 flex-1 basis-60">{say(s.lead)}</Tone>
      </div>
      <p className="mt-0.5 text-xs text-muted">
        {[s.type, s.storage && `to ${s.storage}`, s.keep, s.next > 0 && !s.suspended && `next ${ctx.fmt.dateTime(s.next, { seconds: false })}`].filter(Boolean).join(' · ')}
      </p>
      {s.days.length > 0 && (
        <div className="mt-2 overflow-x-auto pb-1">
          <div className="w-max" role="group" aria-label={`${s.name}, day by day, in ${s.zone || 'UTC'}`}>
            <div aria-hidden="true" className="flex text-[10px] leading-4 text-muted">{months(days).map((m, i, list) => <span key={m.key} className="whitespace-nowrap" style={{ width: m.n * 22 }}>{m.n > 2 || i === list.length - 1 ? m.label : ''}</span>)}</div>
            <div className="flex">
              {days.map((d) => (
                <button key={d.day} type="button" title={dayLabel(d)} aria-label={dayLabel(d)} aria-pressed={d.day === day} onClick={() => setDay(d.day === day ? '' : d.day)}
                  className={`flex w-[22px] flex-col items-center rounded py-0.5 hover:bg-surface2 ${d.day === day ? 'bg-surface2 ring-1 ring-primary' : ''}`}>
                  <StateMark state={d.state} /><span className="text-[10px] leading-4 text-muted">{+d.day.slice(8)}</span>
                </button>
              ))}
            </div>
          </div>
        </div>
      )}
      <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted">
        {s.days.length > SHOWN && <button type="button" className={linkCls} onClick={() => setAll(!all)}>{all ? `Only the last ${SHOWN} days` : `Show all ${s.days.length} days`}</button>}
        {s.from > 0 && s.fromWhy && <span>From {ctx.fmt.date(s.from)}: {s.fromWhy}.</span>}
      </div>
      {picked && (
        <div className="mt-2 rounded-lg bg-surface2/60 px-3 py-2 text-xs">
          <div className="font-semibold">{dayText(picked.day)} <span className="font-normal text-muted">{picked.state === 'none' ? 'Nothing was due.' : countText(picked.n)}</span></div>
          <ul>
            {picked.slots.map((x, i) => (
              <li key={i} className="flex flex-wrap items-baseline gap-x-2 py-0.5">
                <span className="tabular-nums">{ctx.fmt.dateTime(x.at)}</span>
                <Tone tone={stateTone(x.state)}>{stateWord(x.state)}</Tone>
                {x.why && <span className="min-w-0 text-muted">{say(x.why)}</span>}
                {x.run && <button type="button" className={linkCls} onClick={() => onRun(x.run)}>Show this run</button>}
              </li>
            ))}
          </ul>
          {picked.more > 0 && <p className="text-muted">And {picked.more} more, all of them without trouble or not known.</p>}
        </div>
      )}
      <Fold title="Where this was read" className="mt-1.5 text-muted">
        <div className="space-y-2">
          {s.zone && s.zoneHow && <p className="text-xs">Times are read in {s.zone}: {s.zoneHow}.</p>}
          {s.obj && <p className="text-xs">Set in <ObjLink ctx={ctx} obj={s.obj} kind /></p>}
          {(s.cites || []).map((c, i) => <Cite key={i} ctx={ctx} cite={c} links={false} />)}
        </div>
      </Fold>
    </div>
  )
}
