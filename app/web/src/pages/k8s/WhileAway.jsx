import { useEffect, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { fmtShort, fmtTime, useTimeZone } from '../../lib/time.js'
import { k8sTimeApi } from '../../lib/k8sApi.js'
import { lookedAt, lookedNow, momentOf } from '../../lib/k8sTime.js'

// WhileAway: one line of what changed since this cluster was last looked at. Props: { ctx }.

const AWAY = 2 * 60 * 1000 // shorter than this is not away
const EVERY = 10e3
const told = new Map() // src → a promise of { since, data } or null, until it is put away: a replay takes the line off and brings it back

const looking = () => !document.hidden && /^#(diagnose\/k8s|k8s-states)/.test(location.hash)

export default function WhileAway({ ctx }) {
  const src = ctx?.src || ''
  const [got, setGot] = useState(null) // { src, ...told }
  useEffect(() => {
    if (!src) return undefined
    let over = false
    const tell = (p) => p?.then((t) => { if (!over && t && told.get(src) === p) setGot({ src, ...t }) })
    const ask = () => {
      const now = Date.now()
      const since = lookedAt(src)
      lookedNow(src, now)
      if (!since || now - since < AWAY) return
      // A cluster that does not answer says so elsewhere.
      const p = k8sTimeApi.away(src, since).then((data) => (data?.n ? { since, data } : null)).catch(() => null)
      told.set(src, p)
      tell(p)
    }
    tell(told.get(src))
    if (looking()) ask()
    let was = looking()
    const beat = () => {
      const is = looking()
      if (is && !was) ask()
      else if (is) lookedNow(src)
      was = is
    }
    const id = setInterval(beat, EVERY)
    document.addEventListener('visibilitychange', beat)
    addEventListener('hashchange', beat)
    return () => { over = true; clearInterval(id); document.removeEventListener('visibilitychange', beat); removeEventListener('hashchange', beat) }
  }, [src])
  if (!got || got.src !== src) return null
  return <AwayLine ctx={ctx} since={got.since} data={got.data} onClose={() => { told.delete(src); setGot(null) }} />
}

export function AwayLine({ ctx, since, data, onClose }) {
  useTimeZone()
  if (!data?.n) return null
  const day = new Date(since).toDateString() === new Date().toDateString()
  const what = data.text || (data.parts || []).join(', ')
  return (
    <div role="status" className="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-xl border bg-surface px-3 py-1.5 text-xs text-muted">
      <span><span className="font-semibold text-fg">While you were away.</span> You last looked at {day ? fmtTime(since, { seconds: false }) : fmtShort(since)}. {data.partial ? 'The recording begins later than that. Since it began' : 'Since then'}: <span className="text-fg">{what.replace(/\.$/, '')}</span>.</span>
      {data.first && <button type="button" className="text-primary underline" onClick={() => { onClose?.(); ctx.goTo?.(momentOf(data.first)) }}>Go to the first change</button>}
      {ctx?.setView && <button type="button" className="text-primary underline" onClick={() => ctx.setView('changes')}>Show the changes</button>}
      <button type="button" aria-label="Close this line" title="Close" onClick={onClose} className="ml-auto rounded p-0.5 hover:bg-surface2 hover:text-fg"><Icon.Close size={12} /></button>
    </div>
  )
}
