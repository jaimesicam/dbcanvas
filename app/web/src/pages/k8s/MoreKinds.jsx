import { useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../../components/Icons.jsx'
import { groupOthers, otherKey } from '../../lib/k8sKinds.js'

// MoreKinds: custom resources of APIs that are not watched by themselves, for the reader to
// switch on. Props: { ctx }. ctx.others and ctx.extra come from the socket's hello and "kinds"
// messages; ctx.send({ cmd: 'kind', kind, on }) asks for one. Everybody looking at the cluster sees it.
export default function MoreKinds({ ctx, defaultOpen = false }) {
  const others = ctx?.others || []
  const extra = useMemo(() => new Set(ctx?.extra || []), [ctx?.extra])
  const [open, setOpen] = useState(defaultOpen)
  const [q, setQ] = useState('')
  const [asked, setAsked] = useState({}) // what was clicked and not answered yet
  const [at, setAt] = useState({ left: 0, top: 0 })
  const button = useRef(null)
  const panel = useRef(null)

  useEffect(() => { setAsked({}) }, [ctx?.extra])
  useEffect(() => {
    if (!open) return undefined
    const away = (e) => { if (!panel.current?.contains(e.target) && !button.current?.contains(e.target)) setOpen(false) }
    const key = (e) => { if (e.key === 'Escape') { e.stopPropagation(); setOpen(false); button.current?.focus() } }
    addEventListener('pointerdown', away, true)
    addEventListener('keydown', key, true)
    return () => { removeEventListener('pointerdown', away, true); removeEventListener('keydown', key, true) }
  }, [open])

  // Only a cluster that is being watched can be asked for more.
  if (!ctx?.live || !others.length) return null
  const groups = groupOthers(others, q)
  const isOn = (k) => asked[k] ?? extra.has(k)
  const toggle = (k) => { const on = !isOn(k); setAsked((a) => ({ ...a, [k]: on })); ctx.send?.({ cmd: 'kind', kind: k, on }) }
  const show = () => {
    const r = button.current?.getBoundingClientRect()
    if (r) setAt({ left: Math.max(8, Math.min(r.left, innerWidth - 328)), top: Math.max(8, Math.min(r.bottom + 4, innerHeight - 340)) })
    setOpen((v) => !v)
  }
  const list = open && (
    <div ref={panel} role="dialog" aria-label="More kinds to watch" style={at} className="fixed z-[80] w-80 rounded-2xl border bg-surface p-2 text-xs shadow-xl" onKeyDown={(e) => e.stopPropagation()}>
      <p className="px-1.5 pb-1.5 text-muted">Other custom resources this cluster has. A kind you tick is watched and recorded too, for everybody looking at this cluster.</p>
      {others.length > 8 && (
        <label className="mb-1 flex items-center gap-2 rounded-lg border bg-bg px-2 py-1 text-muted">
          <Icon.Search size={12} />
          <input autoFocus aria-label="Find a kind" placeholder="Kind or API" value={q} onChange={(e) => setQ(e.target.value)} className="min-w-0 flex-1 bg-transparent text-fg outline-none" />
        </label>
      )}
      <div className="max-h-64 overflow-auto">
        {groups.map((g) => (
          <fieldset key={g.group}>
            <legend className="px-1.5 pb-0.5 pt-1 font-mono text-[11px] text-muted">{g.group}</legend>
            {g.kinds.map((o) => (
              <label key={otherKey(o)} className="flex cursor-pointer items-center gap-2 rounded-lg px-1.5 py-1 hover:bg-surface2">
                <input type="checkbox" checked={isOn(otherKey(o))} onChange={() => toggle(otherKey(o))} />
                <span className="min-w-0 truncate">{o.kind}</span>
              </label>
            ))}
          </fieldset>
        ))}
        {!groups.length && <p className="px-1.5 py-2 text-muted">Nothing matches.</p>}
      </div>
    </div>
  )
  return (
    <>
      <button ref={button} type="button" aria-haspopup="dialog" aria-expanded={open} onClick={show} title="Watch custom resources of other APIs too"
        className="inline-flex items-center gap-1 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] text-primary hover:underline">
        <Icon.Plus size={11} />{extra.size ? `More kinds (${extra.size} on)` : 'More kinds'}
      </button>
      {list && (typeof document === 'undefined' ? list : createPortal(list, document.body))}
    </>
  )
}
