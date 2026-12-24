import { useEffect, useRef } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../../components/Icons.jsx'
import { usePageVisible } from '../../lib/usePolling.jsx'

// Sheet is a dialog over the page, for what is opened, used and left: the log line search, a file.
// A page that is left stays mounted: its dialog must not lie over the next one.
export default function Sheet(props) {
  return usePageVisible() ? <SheetBox {...props} /> : null
}

function SheetBox({ title, onClose, children }) {
  const ref = useRef(null)
  const close = useRef(onClose)
  close.current = onClose
  useEffect(() => {
    const back = document.activeElement
    if (!ref.current?.contains(document.activeElement)) (ref.current?.querySelector('input, textarea, select') || ref.current)?.focus()
    const key = (e) => {
      if (e.key === 'Escape' && !e.defaultPrevented) { e.preventDefault(); close.current() }
      if (e.key !== 'Tab') return
      const list = [...ref.current.querySelectorAll('button:not(:disabled), a[href], input:not(:disabled), select:not(:disabled), textarea:not(:disabled), [tabindex="0"]')]
      if (!list.length) return
      const edge = e.shiftKey ? list[0] : list[list.length - 1]
      if (document.activeElement === edge || !ref.current.contains(document.activeElement)) { e.preventDefault(); (e.shiftKey ? list[list.length - 1] : list[0]).focus() }
    }
    addEventListener('keydown', key)
    return () => { removeEventListener('keydown', key); back?.focus?.({ preventScroll: true }) }
  }, [])
  if (typeof document === 'undefined') return null
  return createPortal(
    <div className="fixed inset-0 z-[60] flex items-start justify-center bg-black/40 p-4 pt-[10vh]" onPointerDown={(e) => { if (e.target === e.currentTarget) onClose() }}>
      <div ref={ref} role="dialog" aria-modal="true" aria-label={title} tabIndex={-1} className="flex max-h-[80vh] w-full max-w-3xl flex-col rounded-2xl border bg-surface text-sm text-fg shadow-2xl outline-none">
        <div className="flex shrink-0 items-center justify-between gap-3 border-b px-4 py-2.5"><h2 className="text-sm font-semibold">{title}</h2><button type="button" aria-label="Close" onClick={onClose} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Close size={14} /></button></div>
        <div className="min-h-0 flex-1 overflow-auto p-4">{children}</div>
      </div>
    </div>, document.body)
}
