import { useCallback, useEffect, useMemo, useState } from 'react'
import { EmptyState, inputCls } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { nudgeHandoff } from '../../lib/handoff.js'
import { statesAddress } from '../../lib/k8sHandoff.js'
import { fmtTime, timeHover, useTimeZone } from '../../lib/time.js'
import { opdCallName, opdCallNote, opdColor, opdEffectChoices, opdEffects, opdFilterEffects, opdRunning, opdSinceStop, opdTraced, opdUnread, opdUs, OPD_GROUPS } from '../../lib/opdPass.js'
import { LazyCall } from './CallDetail.jsx'
import { box } from './passParts.jsx'

// EffectsTab: everything the operator wrote in this session, across its passes, and what it read,
// asked a database or ran in a pod where that is recorded. A row opens in place. Props: { ctx }.

const PAGE = 200
const READ_AT_ONCE = 40
const field = `${inputCls} w-auto py-1 text-xs`

export default function EffectsTab({ ctx }) {
  const [full, setFull] = useState(() => new Map())
  const [budget, setBudget] = useState(READ_AT_ONCE)
  const [bad, setBad] = useState(() => new Set())
  useEffect(() => { setFull(new Map()); setBad(new Set()); setBudget(READ_AT_ONCE) }, [ctx.src])
  const add = useCallback((p) => { if (p) setFull((m) => new Map(m).set(p.id, p)) }, [])
  const waiting = useMemo(() => opdUnread(ctx.passes, full).filter((p) => !bad.has(p.id)), [ctx.passes, full, bad])
  const next = budget > 0 ? waiting[0]?.id || '' : ''
  // One pass at a time: a list can bring its passes without their calls.
  useEffect(() => {
    if (!next) return undefined
    let over = false
    ctx.api.pass(next).then((p) => { if (over) return; setBudget((n) => n - 1); if (p) setFull((m) => new Map(m).set(next, p.pass || p)); else setBad((b) => new Set(b).add(next)) })
      .catch(() => { if (!over) setBad((b) => new Set(b).add(next)) })
    return () => { over = true }
  }, [ctx.api, next])
  const live = useRunning(ctx)
  const known = useMemo(() => new Map([...live, ...full]), [live, full])
  return <EffectsBody ctx={ctx} full={known} onFull={add} unread={budget > 0 ? 0 : waiting.length} reading={!!next} onMore={() => setBudget(READ_AT_ONCE)} />
}

// useRunning reads the passes that still run once a second, so that a long one shows its calls as they
// come. What was read last stays until the pass is read whole.
function useRunning(ctx) {
  const [got, setGot] = useState(() => new Map())
  const api = ctx.api
  const ids = opdRunning(ctx.passes).map((p) => p.id).join(' ')
  useEffect(() => { setGot(new Map()) }, [ctx.src])
  useEffect(() => {
    if (!ids) return undefined
    let over = false
    let timer = null
    const read = async () => {
      if (!document.hidden) {
        const l = (await Promise.all(ids.split(' ').map((id) => api.pass(id).catch(() => null)))).map((p) => p?.pass || p).filter(Boolean)
        if (over) return
        setGot((m) => new Map([...m, ...l.map((p) => [p.id, p])].slice(-READ_AT_ONCE)))
      }
      timer = setTimeout(read, 1000)
    }
    read()
    return () => { over = true; clearTimeout(timer) }
  }, [api, ids])
  return got
}

const GROUPS = [['writes', 'Wrote'], ['reads', 'Read'], ['db', 'Database'], ['exec', 'Commands in pods'], ['all', 'All']]
const SWITCH = { reads: ['reads', 'Reads are not recorded.', 'Record reads'], db: ['db', 'Database calls are not recorded.', 'Record database calls'], exec: ['exec', 'Commands in pods are not recorded.', 'Record commands'] }

export function EffectsBody({ ctx, full, onFull, unread = 0, reading, onMore, start = {} }) {
  useTimeZone()
  const [f, setF] = useState({ group: 'writes', kind: '', verb: '', q: '', noop: false, since: false, ...start })
  const [open, setOpen] = useState(start.open || '')
  const [cap, setCap] = useState(PAGE)
  const set = (patch) => { setF((x) => ({ ...x, ...patch })); setCap(PAGE) }
  const state = ctx.state
  const all = useMemo(() => opdEffects(ctx.passes, full), [ctx.passes, full])
  const since = useMemo(() => opdSinceStop(state, all), [state, all])
  const base = f.since ? since.rows : all
  const inGroup = useMemo(() => opdFilterEffects(base, { group: f.group }), [base, f.group])
  const choices = useMemo(() => opdEffectChoices(inGroup), [inGroup])
  const rows = useMemo(() => opdFilterEffects(base, { ...f, since: 0 }), [base, f])
  const unchanged = inGroup.filter((r) => r.call.noop).length
  const watch = (ctx.level || state?.level || 'watch') === 'watch'
  const why = ctx.target?.level === 'watch' ? ctx.target.why || 'This operator runs without a debug build, so it cannot be traced.' : ctx.driving === false ? 'Somebody else drives this session. Take over first.' : ''
  const [grp, offText, onText] = SWITCH[f.group] || []
  const off = grp && !watch && state?.groups && !state.groups[grp]
  const walk = (e) => {
    const by = { ArrowDown: 1, ArrowUp: -1 }[e.key]
    if (!by || !e.target.matches?.('[data-effect]')) return
    const l = [...e.currentTarget.querySelectorAll('[data-effect]')]
    e.preventDefault()
    l[Math.max(0, Math.min(l.length - 1, l.indexOf(e.target) + by))]?.focus()
  }
  return (
    <div className="space-y-3">
      <div className={`${box} flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-2.5 text-xs`}>
        <span className="min-w-0 flex-1 basis-72"><strong>Since the last stop.</strong> {since.says}</span>
        {since.stop && <button type="button" aria-pressed={f.since} onClick={() => set({ since: !f.since, kind: '', verb: '' })} className={`rounded-full border px-2.5 py-0.5 ${f.since ? 'border-primary/30 bg-primary/15 text-primary' : 'hover:bg-surface2'}`}>Only since then</button>}
        {ctx.src && <a href={statesAddress({ src: ctx.src })} onClick={() => setTimeout(nudgeHandoff, 50)} title="Kubernetes States on this cluster, where a change shows as it happens" className="font-medium text-primary hover:underline">Open the cluster in States</a>}
      </div>
      <section className={box} aria-label="What the operator did">
        <div className="flex flex-wrap items-center gap-2 border-b px-4 py-2.5">
          <div role="group" aria-label="What to list" className="flex flex-wrap gap-1 text-xs">
            {GROUPS.map(([id, label]) => <button key={id} type="button" aria-pressed={f.group === id} onClick={() => set({ group: id, kind: '', verb: '' })} className={`rounded-full border px-2.5 py-0.5 ${f.group === id ? 'border-primary/30 bg-primary/15 text-primary' : 'text-muted hover:bg-surface2'}`}>{label}</button>)}
          </div>
          <select aria-label="Kind" className={field} value={f.kind} onChange={(e) => set({ kind: e.target.value })}>
            <option value="">Every kind</option>
            {choices.kinds.map(([k, n]) => <option key={k} value={k}>{k} ({n})</option>)}
          </select>
          <select aria-label="Verb" className={field} value={f.verb} onChange={(e) => set({ verb: e.target.value })}>
            <option value="">Every verb</option>
            {choices.verbs.map(([k, n]) => <option key={k} value={k}>{k.replace(/^Status(.+)/, '$1 status')} ({n})</option>)}
          </select>
          <input type="search" aria-label="Object, statement or error" placeholder="Object, statement or error" className={`${field} min-w-40 flex-1`} value={f.q} onChange={(e) => set({ q: e.target.value })} />
          {(f.group === 'writes' || f.group === 'all') && unchanged > 0 && <label className="inline-flex items-center gap-1.5 text-xs text-muted"><input type="checkbox" checked={!f.noop} onChange={(e) => set({ noop: !e.target.checked })} />Hide {unchanged} sent unchanged</label>}
          <span className="text-xs text-muted" role="status">{rows.length} {rows.length === 1 ? 'call' : 'calls'}{reading && ', reading more'}</span>
        </div>
        {off && <p className="flex flex-wrap items-center gap-2 border-b px-4 py-2 text-xs text-muted">{offText}{f.group === 'reads' && ' The operator reads often, so they are off until you ask.'}<button type="button" disabled={!!why} title={why || undefined} onClick={() => ctx.send('groups', { groups: { ...state.groups, [grp]: true } })} className="rounded-lg border px-2 py-0.5 text-fg hover:bg-surface2 disabled:opacity-50">{onText}</button></p>}
        {rows.length === 0 ? (
          all.length || !watch || f.since
            ? <EmptyState title={all.length ? 'Nothing matches' : 'Nothing yet'} text={all.length ? unchanged && !f.noop ? `${unchanged === 1 ? 'The one write' : `The ${unchanged} writes`} here sent what was there already. Take the tick off to see ${unchanged === 1 ? 'it' : 'them'}.` : 'No call of this session matches what is picked above.' : ctx.passes?.some(opdTraced) ? 'The passes traced so far made no call that was recorded.' : 'Calls are listed here as the traced passes make them.'} />
            : <EmptyState icon={<Icon.Eye size={18} />} title="Watch does not see what the operator sends" text={why || 'Trace records every call of a pass: what it sent, against what was there. It pauses the operator for a moment at each.'}
              action={!why && <button type="button" className="rounded-lg bg-primary px-3 py-1.5 text-xs font-medium text-primary-fg hover:opacity-90" onClick={() => ctx.send('level', { level: 'trace' })}>Start tracing</button>} />
        ) : (
          <ul onKeyDown={walk}>
            {rows.slice(0, cap).map(({ key, call: c, pass, at }) => {
              const on = open === key
              const note = opdCallNote(c)
              return (
                <li key={key} className="border-b last:border-b-0">
                  <button type="button" data-effect aria-expanded={on} onClick={() => setOpen(on ? '' : key)} className={`grid w-full grid-cols-[5.5rem_minmax(0,5fr)_minmax(0,6fr)_4rem_1rem] items-baseline gap-3 px-4 py-1.5 text-left text-xs focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary ${on ? 'bg-primary/10' : 'hover:bg-surface2'}`}>
                    <time className="font-mono text-[11px] text-muted" title={timeHover(at)}>{fmtTime(at)}</time>
                    <span className="min-w-0"><span className="block truncate font-medium"><span aria-hidden="true" className="mr-1.5 inline-block h-2 w-2 rounded-full" style={{ background: opdColor(c.group) }} />{f.group === 'all' && <span className="sr-only">{OPD_GROUPS[c.group]?.word}: </span>}{opdCallName(c)}</span>
                      <span className="block truncate text-[11px] text-muted">{[c.ns, pass && `${pass.controller}, ${pass.object}`].filter(Boolean).join(' · ')}</span></span>
                    <span className={`min-w-0 truncate ${c.err ? 'text-danger' : 'text-muted'}`} title={note}>{c.err && 'Failed: '}{note}</span>
                    <span className="text-right font-mono text-[11px] text-muted">{pass?.stopped ? '' : opdUs(c.durUs)}</span>
                    <Icon.Chevron size={12} aria-hidden="true" className={`text-muted ${on ? '' : '-rotate-90'}`} />
                  </button>
                  {on && (
                    <div className="border-t bg-bg/50">
                      <LazyCall ctx={ctx} call={c} pass={pass} full={pass && full?.get(pass.id)} onFull={onFull} />
                      {pass && <p className="border-t px-4 py-1.5 text-xs text-muted">Made by the pass at {fmtTime(pass.start)}. <button type="button" className="text-primary hover:underline" onClick={() => ctx.openPass(pass.id)}>Open the pass</button></p>}
                    </div>
                  )}
                </li>
              )
            })}
          </ul>
        )}
        {(rows.length > cap || unread > 0) && (
          <div className="flex gap-3 border-t px-4 py-2 text-xs">
            {rows.length > cap && <button type="button" className="text-primary hover:underline" onClick={() => setCap(cap + PAGE)}>Show {Math.min(PAGE, rows.length - cap)} more</button>}
            {unread > 0 && <button type="button" className="text-primary hover:underline" onClick={onMore}>Read {unread} older {unread === 1 ? 'pass' : 'passes'}</button>}
          </div>
        )}
      </section>
    </div>
  )
}
