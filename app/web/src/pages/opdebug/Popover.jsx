import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'

// Popover is a small panel under a button, for settings and lists that are more than a menu's rows.
// at is the button's rectangle (useUnder gives it). Escape and a press outside close it.
// It lines up with the button's side nearest to the window's edge.
const leftOf = (at, width) => (at.left + at.right < innerWidth ? at.left : at.right - width)

export default function Popover({ at, label, width = 360, onClose, children }) {
  const ref = useRef(null)
  const [pos, setPos] = useState({ left: leftOf(at, width), top: at.bottom + 6 })
  const close = useRef(onClose)
  close.current = onClose
  useLayoutEffect(() => {
    const r = ref.current?.getBoundingClientRect()
    if (r) setPos({ left: Math.max(8, Math.min(leftOf(at, r.width), innerWidth - r.width - 8)), top: Math.max(8, Math.min(at.bottom + 6, innerHeight - r.height - 8)) })
  }, [at])
  useEffect(() => {
    const back = document.activeElement
    ref.current?.focus({ preventScroll: true })
    // A press on the button that opened it is that button's: it closes the panel itself.
    const down = (e) => { if (!ref.current?.contains(e.target) && !back?.contains?.(e.target)) close.current() }
    const esc = (e) => { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close.current() } }
    addEventListener('pointerdown', down, true)
    addEventListener('keydown', esc, true)
    return () => { removeEventListener('pointerdown', down, true); removeEventListener('keydown', esc, true); back?.focus?.({ preventScroll: true }) }
  }, [])
  if (typeof document === 'undefined') return null
  return createPortal(
    <div ref={ref} role="dialog" aria-label={label} tabIndex={-1} style={{ ...pos, maxHeight: `calc(100vh - ${Math.max(8, pos.top)}px - 8px)`, width: `min(${width}px, calc(100vw - 16px))` }}
      className="fixed z-[70] overflow-auto rounded-2xl border bg-surface p-3 text-xs text-fg shadow-xl outline-none">{children}</div>, document.body)
}

// useUnder opens one thing under a button: [rect or null, the button's onClick, close].
export function useUnder() {
  const [at, setAt] = useState(null)
  return [at, (e) => { const r = e.currentTarget.getBoundingClientRect(); setAt((was) => (was ? null : r)) }, () => setAt(null)]
}
