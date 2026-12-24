import { useState } from 'react'
import { count } from '../../lib/k8sTime.js'
import { inZone } from '../../lib/time.js'
import { TONES, timeLabel, whenOf } from '../../lib/opsTime.js'
import { CiteLink, Excerpt, Nothing, ObjLink, Panel, Trust, linkCls } from './bits.jsx'

// TimeAround: what was recorded within 30 seconds of the selected moment, and what the order of the
// records shows. zoned turns the UTC times inside a sentence into the page's zone.

const zoned = (text, day) => inZone(text, day)
const TONE = { bad: 'text-danger', warn: 'text-warning' }

function Record({ ctx, m, at, day }) {
  const [open, setOpen] = useState(false)
  const lines = m.cite?.excerpt?.length > 0
  const hot = !m.going && Math.abs(whenOf(m) - at) < 1000
  return (
    <li className={`grid gap-x-2.5 gap-y-1 sm:grid-cols-[4.5rem_minmax(7rem,10rem)_minmax(0,1fr)] border-b px-4 py-2 text-[13px] last:border-b-0 ${hot ? 'bg-primary/10' : ''}`} aria-current={hot ? 'true' : undefined}>
      <time dateTime={new Date(whenOf(m)).toISOString()} className="font-mono text-[11px] leading-5 text-muted">{timeLabel(whenOf(m), day)}</time>
      <span className="min-w-0">
        {m.obj ? <ObjLink ctx={ctx} obj={m.obj} className="block !text-fg hover:!text-primary">{m.who}</ObjLink> : <span className="font-medium">{m.who}</span>}
        <span className="flex flex-wrap items-center gap-x-1.5 text-[11px] text-muted">{m.from}{m.tone !== 'none' && <span className={`inline-flex items-center gap-1 ${TONE[m.tone] || ''}`}><span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full" style={{ background: (TONES[m.tone] || TONES.none).fill }} />{(TONES[m.tone] || TONES.none).word.toLowerCase()}</span>}</span>
      </span>
      <span className="min-w-0">
        <span className="[overflow-wrap:anywhere]">{zoned(m.text, day)}</span>
        {m.count > 1 && <span className="text-muted"> ×{m.count.toLocaleString('en-US')}, {timeLabel(m.at, day)} to {timeLabel(m.end || m.at, day)}</span>}
        <span className="mt-0.5 flex flex-wrap items-baseline gap-x-3 gap-y-0.5 text-xs">
          <CiteLink ctx={ctx} cite={m.cite} />
          {m.trust !== 'recorded' && <Trust trust={m.trust} />}
          {lines && <button type="button" aria-expanded={open} className={linkCls} onClick={() => setOpen((v) => !v)}>{open ? 'Hide the lines' : 'Show the lines'}</button>}
          {m.problem && <button type="button" className={linkCls} onClick={() => ctx.openProblem(m.problem)}>Open the problem</button>}
        </span>
        {open && <Excerpt lines={m.cite.excerpt} />}
      </span>
    </li>
  )
}

export function Around({ ctx, records, left = 0, at, day, onStep, loading, error }) {
  const now = records.filter((m) => !m.going)
  const going = records.filter((m) => m.going)
  const tool = 'rounded-md border px-2 py-1 text-xs text-muted hover:bg-surface2 hover:text-fg'
  return (
    <Panel pad={false} title={`Around ${timeLabel(at, day)}`} sub="Every record within 30 seconds of the selected moment, in order, whatever file it came from."
      action={<span className="flex gap-1"><button type="button" className={tool} onClick={() => onStep(-1)}>Record before</button><button type="button" className={tool} onClick={() => onStep(1)}>Record after</button></span>}>
      {error && <p role="alert" className="px-4 py-3 text-xs text-danger">{error}</p>}
      <div aria-live="polite" aria-busy={loading || undefined} className={loading ? 'opacity-60' : ''}>
        {now.length > 0 && <ol>{now.map((m) => <Record key={`${m.n}`} ctx={ctx} m={m} at={at} day={day} />)}</ol>}
        {!now.length && !error && <Nothing>{loading ? 'Reading the records…' : 'Nothing is recorded within 30 seconds of this moment.'}</Nothing>}
        {going.length > 0 && (
          <>
            <h3 className="border-y bg-surface2/40 px-4 py-1.5 text-xs font-semibold">It repeated before and after this moment</h3>
            <ol>{going.map((m) => <Record key={`g${m.n}`} ctx={ctx} m={m} at={at} day={day} />)}</ol>
          </>
        )}
        {left > 0 && <p className="border-t px-4 py-2 text-xs text-muted">{count(left, 'more record')} of this minute, farther from the moment, {left === 1 ? 'is' : 'are'} not listed. Log Summary has them all.</p>}
      </div>
    </Panel>
  )
}

export function OrderCard({ ctx, tl, onSelect }) {
  const list = tl.order || []
  const day = tl.end
  return (
    <Panel title="What the order shows">
      <div className="space-y-2 text-[13px]">
        {list.length > 0 && (
          <ol className="space-y-2">
            {list.map((m, i) => (
              <li key={`${m.n} ${i}`} className="flex items-start gap-2.5">
                <button type="button" title="Select this moment" onClick={() => onSelect(m.at)} className="shrink-0 font-mono text-[11px] leading-5 text-primary hover:underline">{timeLabel(m.at, day)}</button>
                <span className="min-w-0 [overflow-wrap:anywhere]"><b className="font-semibold">{m.who}</b> <span className="line-clamp-3">{zoned(m.text, day)}</span> {m.trust === 'inferred' && <Trust trust="inferred" />}</span>
              </li>
            ))}
          </ol>
        )}
        <p className="text-muted">{zoned(tl.orderSay, day)} {tl.orderProblem && <button type="button" className={linkCls} onClick={() => ctx.openProblem(tl.orderProblem)}>Open the problem</button>}</p>
      </div>
    </Panel>
  )
}

const MOST = 3

// LogGroups is the operator's log in short; the Operator tab has all of it.
export function LogGroups({ ctx, view, day, onSelect }) {
  const rows = (view?.operators || []).flatMap((o) => o.groups || []).filter((g) => /warn|error/i.test(g.level)).sort((a, b) => b.count - a.count)
  if (!rows.length) return null
  const top = rows[0].count
  return (
    <Panel pad={false} title="Operator log, grouped" sub={`The same message with its numbers taken out is one row. A full bar is ${count(top, 'line')}.`}>
      {rows.slice(0, MOST).map((g) => (
        <div key={g.id} className="border-b px-4 py-2">
          <div className="font-mono text-[11px] [overflow-wrap:anywhere]"><b className="font-semibold">{g.level.toUpperCase()}</b> {g.message}</div>
          <div className="mt-1 flex items-center gap-2"><span aria-hidden="true" className="h-1 flex-1 rounded-full bg-surface2"><span className={`block h-1 rounded-full ${/error/i.test(g.level) ? 'bg-danger' : 'bg-warning'}`} style={{ width: `${Math.max(1, (g.count / top) * 100)}%` }} /></span><span className="font-mono text-[11px]">×{g.count.toLocaleString('en-US')}</span></div>
          <div className="mt-0.5 text-[11px] text-muted">
            {g.first > 0 && <button type="button" className={linkCls} onClick={() => onSelect(g.first)}>{timeLabel(g.first, day, false)}</button>}
            {g.last > g.first && <> to <button type="button" className={linkCls} onClick={() => onSelect(g.last)}>{timeLabel(g.last, day, false)}</button></>}{g.backoff && `, ${g.backoff}`}
          </div>
        </div>
      ))}
      <div className="px-4 py-2 text-xs"><button type="button" className={linkCls} onClick={() => ctx.setTab('operator')}>{rows.length > MOST ? `All ${rows.length} messages, with the code that writes them` : 'Open the Operator tab, with the code that writes them'}</button></div>
    </Panel>
  )
}
