import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { inputCls } from '../../components/ui.jsx'
import { EVENTS, CHANGES, mains, offers, currentOf, previousOf, isPrevious } from '../../lib/k8sLogs.js'
import { chip, useOutside, useInView } from './LogBits.jsx'

// SourcesPanel is what the stream is made of: a chip for each container, Kubernetes events and
// board changes, each switched off by a click and taken out by its cross.
//
//   info     what can be read (logsources), keys the chosen sources, off the ones switched off
//   states   source → { state, note }: a container that cannot be read says so on its chip

const STATE_WORD = { gone: 'gone', waiting: 'waiting to start', failed: 'could not be read', empty: 'has no lines', ended: 'ended', cut: 'not whole' }

function Swatch({ colour }) {
  return <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-sm" style={{ background: colour }} />
}

// AddMenu lists every pod there is, by workload.
function AddMenu({ info, keys, onAdd, onRemove }) {
  const [open, setOpen] = useState(false)
  const [q, setQ] = useState('')
  const ref = useRef(null)
  useOutside(ref, open, () => setOpen(false))
  const box = useInView(open)
  // Focused once the box is in the window: focusing it before would scroll the page to it.
  const find = useRef(null)
  useEffect(() => { if (open) find.current?.focus({ preventScroll: true }) }, [open])
  const groups = useMemo(() => {
    const w = q.trim().toLowerCase()
    return (info?.groups || []).map((g) => ({ ...g, sources: (g.sources || []).filter((s) => !w || `${g.label} ${s.ns} ${s.label} ${s.src}`.toLowerCase().includes(w)) })).filter((g) => g.sources.length)
  }, [info, q])
  return (
    <span ref={ref} className="relative" onKeyDown={(e) => { if (open && e.key === 'Escape') { e.stopPropagation(); setOpen(false) } }}>
      <button type="button" aria-expanded={open} aria-haspopup="dialog" onClick={() => setOpen(!open)} className={`${chip(false)} border-dashed`}><Icon.Plus size={12} /> Add a source</button>
      {open && (
        <div ref={box} role="dialog" aria-label="Add a source" className="absolute left-0 top-8 z-30 w-[22rem] max-w-[80vw] rounded-2xl border bg-surface p-2 shadow-xl">
          <input ref={find} value={q} onChange={(e) => setQ(e.target.value)} placeholder="Find a pod or a container" aria-label="Find a pod or a container" className={`${inputCls} mb-1.5 w-full px-2.5 py-1.5 text-xs`} />
          <div className="max-h-80 overflow-auto">
            {groups.length === 0 && <p className="p-2 text-xs text-muted">{q ? 'Nothing by that name.' : 'There is nothing to read here.'}</p>}
            {groups.map((g) => (
              <div key={g.id} className="pb-1.5">
                <div className="flex items-center gap-2 px-1.5 py-1 text-[11px] text-muted">
                  <span className="min-w-0 truncate font-semibold">{g.label}</span>
                  {g.ns && <span className="truncate">{g.ns}</span>}
                  {mains(g).length > 1 && <button type="button" onClick={() => onAdd(mains(g))} className="ml-auto shrink-0 text-primary hover:underline">Add every pod</button>}
                </div>
                {g.sources.map((s) => (
                  <div key={s.src} className="flex items-center gap-2 rounded-lg px-1.5 py-0.5 text-xs hover:bg-surface2">
                    <label className="flex min-w-0 flex-1 cursor-pointer items-center gap-2">
                      <input type="checkbox" checked={keys.includes(s.src)} onChange={(e) => (e.target.checked ? onAdd([s.src]) : onRemove([s.src]))} />
                      <span className="truncate">{s.label}</span>
                      <span className="shrink-0 text-[11px] text-muted">{[s.init && 'init', s.gone ? 'deleted' : !s.ready && s.state].filter(Boolean).join(', ')}</span>
                    </label>
                    {s.previous && (
                      <label className="flex shrink-0 cursor-pointer items-center gap-1 text-[11px] text-muted" title={`It has restarted ${s.restarts === 1 ? 'once' : `${s.restarts} times`}. This is the run before.`}>
                        <input type="checkbox" checked={keys.includes(previousOf(s.src))} onChange={(e) => (e.target.checked ? onAdd([previousOf(s.src)]) : onRemove([previousOf(s.src)]))} /> previous run
                      </label>
                    )}
                  </div>
                ))}
              </div>
            ))}
          </div>
        </div>
      )}
    </span>
  )
}

export default function SourcesPanel({ info, keys, off, names, colours, states = {}, events, changes, onToggle, onAdd, onRemove, onEvents, onChanges }) {
  const add = offers(info, keys)
  return (
    <div className="flex flex-wrap items-center gap-1.5" aria-label="Sources">
      <span className="mr-1 text-xs text-muted">Sources</span>
      {keys.map((k) => {
        const on = !off.has(k)
        const st = states[k]
        const word = STATE_WORD[st?.state]
        return (
          <span key={k} className={`${chip(on)} pr-1 ${st?.state === 'failed' ? 'border-danger/50' : ''}`}>
            <button type="button" aria-pressed={on} onClick={() => onToggle(k)} title={[names[k], word, st?.note].filter(Boolean).join('. ')} className="flex max-w-64 items-center gap-1.5">
              <Swatch colour={on ? colours[k] : 'var(--border)'} /><span className="truncate">{names[k]}</span>
              {word && <span className="shrink-0 text-[11px] text-muted">{word}</span>}
            </button>
            <button type="button" title={`Take ${names[k]} out`} aria-label={`Take ${names[k]} out`} onClick={() => onRemove([k])} className="rounded-full p-0.5 text-muted hover:bg-surface2 hover:text-fg"><Icon.Close size={11} /></button>
          </span>
        )
      })}
      {info?.events !== false && <button type="button" aria-pressed={events} onClick={() => onEvents(!events)} className={chip(events)}><Swatch colour={events ? colours[EVENTS] : 'var(--border)'} />Events</button>}
      {info?.changes !== false && <button type="button" aria-pressed={changes} onClick={() => onChanges(!changes)} className={chip(changes)}><Swatch colour={changes ? colours[CHANGES] : 'var(--border)'} />Board changes</button>}
      {add.map((g) => (
        <button key={g.id} type="button" onClick={() => onAdd(mains(g))} className={`${chip(false)} border-dashed`}><Icon.Plus size={12} />{g.operator ? 'the operator' : mains(g).length > 1 ? `every pod of ${g.label}` : g.label}</button>
      ))}
      <AddMenu info={info} keys={keys} onAdd={onAdd} onRemove={onRemove} />
    </div>
  )
}

// withPrevious is the chosen sources and, for each that has an earlier run, that run too.
export function withPrevious(keys, known, on) {
  if (!on) return keys.filter((k) => !isPrevious(k))
  return keys.flatMap((k) => (!isPrevious(k) && known.get(currentOf(k))?.previous && !keys.includes(previousOf(k)) ? [previousOf(k), k] : [k]))
}
