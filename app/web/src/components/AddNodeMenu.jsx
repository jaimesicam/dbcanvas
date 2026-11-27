import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from './Icons.jsx'
import { addMenuSections } from '../lib/addMenu.js'

// AddNodeMenu — the one add-node menu (lib/addMenu.js says how it is ordered). It opens where it
// was asked for (the pointer, or the canvas's centre), takes typing at once, and is driven from
// the keyboard: arrows move, Enter adds, Escape closes. A greyed entry can be reached and read,
// not picked.

const W = 320

export function AddNodeMenu({ x, y, items, recent, state, onPick, onClose }) {
  const [q, setQ] = useState('')
  const [at, setAt] = useState(0)
  const atRef = useRef(0)
  const move = (n) => { atRef.current = n; setAt(n) }
  const search = useRef(null)
  const panel = useRef(null)
  const id = useRef(`add-${Math.random().toString(36).slice(2)}`).current
  const sections = addMenuSections(items, { recent, query: q, state })
  const flat = sections.flatMap((s) => s.items.map((it) => ({ ...it, section: s.id })))
  useEffect(() => { search.current?.focus() }, [])
  useEffect(() => { move(Math.max(0, flat.findIndex((it) => !it.disabled))) }, [q]) // eslint-disable-line react-hooks/exhaustive-deps
  // Keep the highlighted row in view as the arrows move it.
  useEffect(() => { panel.current?.querySelector(`#${id}-${at}`)?.scrollIntoView({ block: 'nearest' }) }, [at, id])

  // Placed at the point, then moved inside the window once its height is known.
  const [pos, setPos] = useState({ left: x, top: y })
  useLayoutEffect(() => {
    const h = panel.current?.offsetHeight || 0
    setPos({ left: Math.max(8, Math.min(x, innerWidth - W - 8)), top: Math.max(8, Math.min(y, innerHeight - h - 8)) })
  }, [x, y])

  const pick = (it) => { if (it && !it.disabled) { onPick(it); onClose() } }
  const onKey = (e) => {
    if (e.key === 'ArrowDown') { e.preventDefault(); move(Math.min(flat.length - 1, atRef.current + 1)) }
    else if (e.key === 'ArrowUp') { e.preventDefault(); move(Math.max(0, atRef.current - 1)) }
    else if (e.key === 'Enter') { e.preventDefault(); pick(flat[atRef.current]) }
    else if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); onClose() }
  }

  let i = -1
  return createPortal(
    <div className="fixed inset-0 z-[70]" onPointerDown={(e) => { if (!panel.current?.contains(e.target)) onClose() }}
      onContextMenu={(e) => { e.preventDefault(); onClose() }}>
      <div ref={panel} role="dialog" aria-label="Add a node" data-add-node-menu=""
        className="absolute flex max-h-[min(560px,80vh)] flex-col rounded-[14px] border bg-surface/95 p-1.5 shadow-xl backdrop-blur-xl"
        style={{ left: pos.left, top: pos.top, width: W }}>
        <label className="mb-1 flex shrink-0 items-center gap-2 rounded-lg border bg-bg px-2.5 py-1.5 text-muted">
          <Icon.Search size={13} />
          <input ref={search} value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={onKey}
            role="combobox" aria-expanded="true" aria-controls={`${id}-list`} aria-activedescendant={flat[at] ? `${id}-${at}` : undefined}
            aria-label="Find a node type" placeholder="Add a node: type to search"
            className="min-w-0 flex-1 bg-transparent text-sm text-fg outline-none" />
        </label>
        <div id={`${id}-list`} role="listbox" aria-label="Node types" className="min-h-0 flex-1 overflow-y-auto">
          {!flat.length && <div className="px-2.5 py-3 text-sm text-muted">Nothing matches “{q}”.</div>}
          {sections.map((s) => (
            <div key={s.id} role="group" aria-labelledby={`${id}-g-${s.id}`}>
              <div id={`${id}-g-${s.id}`} className="flex items-center gap-1.5 px-2.5 pb-0.5 pt-2 text-[11px] font-semibold uppercase tracking-wide text-muted">
                {s.color && <span className="h-1.5 w-1.5 rounded-full" style={{ background: s.color }} />}
                {s.title}
              </div>
              {s.items.map((it) => {
                i++
                const n = i
                return (
                  <div key={`${s.id}:${it.label}`} id={`${id}-${n}`} role="option" aria-selected={n === at} aria-disabled={it.disabled || undefined}
                    title={it.disabled ? undefined : it.reason}
                    onPointerEnter={() => move(n)} onClick={() => pick(it)}
                    className={`rounded-lg px-2.5 py-1.5 text-sm ${n === at ? 'bg-surface2' : ''} ${it.disabled ? 'cursor-not-allowed' : 'cursor-pointer'}`}>
                    <div className={`flex items-baseline gap-2 ${it.disabled ? 'text-muted' : 'text-fg'}`}>
                      <span className="shrink-0 font-medium">{it.label}</span>
                      {it.role && <span className="min-w-0 flex-1 truncate text-xs text-muted">{it.role}</span>}
                    </div>
                    {/* Why it cannot be added, on the row: the reason is the point of showing it. */}
                    {it.disabled && it.reason && <div className="text-xs text-muted">{it.reason}</div>}
                  </div>
                )
              })}
            </div>
          ))}
        </div>
      </div>
    </div>,
    document.body,
  )
}
