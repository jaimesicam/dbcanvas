import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'

export const menuItem = 'flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs text-fg hover:bg-surface2 focus-visible:bg-surface2 focus-visible:outline-none disabled:opacity-50'

// Menu is a list of things to do at a point of the window. It closes on Escape, on a press
// outside it and once something is picked; the arrow keys walk it.
export function Menu({ x, y, label, onClose, children }) {
  const ref = useRef(null)
  const back = useRef(null)
  const [at, setAt] = useState({ left: x, top: y })
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const r = el.getBoundingClientRect()
    setAt({ left: Math.max(8, Math.min(x, innerWidth - r.width - 8)), top: Math.max(8, Math.min(y, innerHeight - r.height - 8)) })
  }, [x, y])
  useEffect(() => {
    back.current = document.activeElement
    ref.current?.querySelector('[role="menuitem"]')?.focus()
    const down = (e) => { if (!ref.current?.contains(e.target)) onClose() }
    // Escape closes it wherever the focus went.
    const esc = (e) => { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); onClose() } }
    addEventListener('pointerdown', down, true)
    addEventListener('keydown', esc, true)
    return () => { removeEventListener('pointerdown', down, true); removeEventListener('keydown', esc, true); back.current?.focus?.({ preventScroll: true }) }
  }, []) // eslint-disable-line react-hooks/exhaustive-deps
  const key = (e) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key]
    e.stopPropagation()
    if (!step) return
    e.preventDefault()
    const items = [...ref.current.querySelectorAll('[role="menuitem"]:not(:disabled)')]
    items[(items.indexOf(document.activeElement) + step + items.length) % items.length]?.focus()
  }
  if (typeof document === 'undefined') return null
  return createPortal(
    <div ref={ref} role="menu" aria-label={label} onKeyDown={key} style={at}
      className="fixed z-[80] max-h-[70vh] min-w-52 max-w-80 overflow-auto rounded-2xl border bg-surface p-1.5 shadow-xl">
      {children}
    </div>, document.body)
}

export const MenuRule = () => <div role="separator" className="my-1 border-t" />
