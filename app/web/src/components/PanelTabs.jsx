import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Icon } from './Icons.jsx'

// PanelTabs — a node panel's tabs, on one row. The side panel is narrow and a database node has a
// dozen tabs (Overview, Credentials, Users, Backup, TLS, …); wrapped, they made three rows that
// moved the content down and moved again whenever the panel was resized. Here the tabs that fit
// are shown and the rest are under More, which shows the open tab's name when it is one of them.
//
// tabs: [{ id, label }]. Arrow keys move between the shown tabs, as in any tab list.

export function PanelTabs({ tabs, value, onChange, label = 'Sections' }) {
  const row = useRef(null)
  const measure = useRef(null)
  const [fit, setFit] = useState(tabs.length)
  const [open, setOpen] = useState(false)
  const key = tabs.map((t) => `${t.id}:${t.label}`).join('|')

  // How many tabs fit beside a More button, from the widths a hidden copy of the row renders at.
  useLayoutEffect(() => {
    const el = row.current
    const m = measure.current
    if (!el || !m || typeof ResizeObserver === 'undefined') return undefined
    const calc = () => {
      const widths = [...m.children].map((c) => c.getBoundingClientRect().width + 4)
      const more = widths.pop() // the last measured child is the More button
      const room = el.clientWidth - 8
      const all = widths.reduce((a, b) => a + b, 0)
      if (all <= room) { setFit(tabs.length); return }
      // The More button shows the chosen tab's own name once that tab is among the folded
      // ones, and "Diagnostics" is wider than "More (8)": room is kept for whichever is wider,
      // or the row outgrows the panel the moment the tab is chosen.
      const at = tabs.findIndex((t) => t.id === value)
      let used = Math.max(more, at >= 0 ? widths[at] + 18 : 0)
      let n = 0
      while (n < widths.length && used + widths[n] <= room) { used += widths[n]; n++ }
      setFit(Math.max(1, n))
    }
    calc()
    const ro = new ResizeObserver(calc)
    ro.observe(el)
    return () => ro.disconnect()
  }, [key, value]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!open) return undefined
    const away = (e) => { if (!row.current?.contains(e.target)) setOpen(false) }
    const esc = (e) => { if (e.key === 'Escape') setOpen(false) }
    addEventListener('pointerdown', away, true)
    addEventListener('keydown', esc)
    return () => { removeEventListener('pointerdown', away, true); removeEventListener('keydown', esc) }
  }, [open])

  const shown = tabs.slice(0, fit)
  const rest = tabs.slice(fit)
  const inRest = rest.find((t) => t.id === value)
  const cls = (on) => `shrink-0 whitespace-nowrap rounded-md px-2.5 py-1 text-xs font-medium transition ${on ? 'bg-surface text-fg shadow' : 'text-muted hover:text-fg'}`
  const onKey = (e, i) => {
    if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return
    e.preventDefault()
    const n = (i + (e.key === 'ArrowRight' ? 1 : shown.length - 1)) % shown.length
    onChange(shown[n].id)
    e.currentTarget.parentElement.querySelectorAll('[role="tab"]')[n]?.focus()
  }

  return (
    <div ref={row} className="relative">
      <div role="tablist" aria-label={label} className="flex flex-nowrap items-center gap-1 overflow-hidden rounded-lg bg-surface2 p-1">
        {shown.map((t, i) => (
          <button key={t.id} type="button" role="tab" aria-selected={t.id === value} tabIndex={t.id === value || (!shown.some((x) => x.id === value) && i === 0) ? 0 : -1}
            onClick={() => onChange(t.id)} onKeyDown={(e) => onKey(e, i)} className={cls(t.id === value)}>{t.label}</button>
        ))}
        {rest.length > 0 && (
          <button type="button" aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen((o) => !o)}
            className={`${cls(!!inRest)} ml-auto flex items-center gap-1`}>
            {inRest ? inRest.label : `More (${rest.length})`}<Icon.Chevron size={11} />
          </button>
        )}
      </div>
      {open && (
        <div role="menu" aria-label={`More ${label.toLowerCase()}`} className="absolute right-0 top-full z-30 mt-1 min-w-40 rounded-[14px] border bg-surface/95 p-1 shadow-xl backdrop-blur-xl">
          {rest.map((t) => (
            <button key={t.id} type="button" role="menuitemradio" aria-checked={t.id === value}
              onClick={() => { onChange(t.id); setOpen(false) }}
              className={`block w-full rounded-lg px-2.5 py-1.5 text-left text-sm hover:bg-surface2 ${t.id === value ? 'font-semibold text-fg' : ''}`}>{t.label}</button>
          ))}
        </div>
      )}
      {/* The measuring copy: every tab and the More button, laid out but never seen. */}
      {/* Inside a box of no size: laid out at its full width it was a real, scrollable overflow
          of the side panel, and choosing a folded tab scrolled the whole panel sideways. */}
      <div aria-hidden="true" className="pointer-events-none absolute left-0 top-0 h-0 w-0 overflow-hidden">
        <div ref={measure} className="invisible flex w-max flex-nowrap gap-1">
          {tabs.map((t) => <span key={t.id} className={cls(false)}>{t.label}</span>)}
          <span className={`${cls(false)} flex items-center gap-1`}>More (99)<Icon.Chevron size={11} /></span>
        </div>
      </div>
    </div>
  )
}
