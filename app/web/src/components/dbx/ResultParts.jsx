// What the dialogs over a result are made of.
import { useEffect } from 'react'
import { Icon } from '../Icons.jsx'
import { Button } from '../ui.jsx'

export const errText = (e) => (e && (e.display || e.message)) || 'it failed'

export function Box({ title, sub, onClose, children, footer, wide }) {
  useEffect(() => {
    const key = (e) => { if (e.key === 'Escape') onClose() }
    addEventListener('keydown', key)
    return () => removeEventListener('keydown', key)
  }, [onClose])
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div role="dialog" aria-label={title} onMouseDown={(e) => e.stopPropagation()}
        className={`flex max-h-[85vh] w-full flex-col rounded-xl border bg-surface shadow-2xl ${wide ? 'max-w-4xl' : 'max-w-2xl'}`}>
        <div className="flex items-start justify-between gap-3 border-b px-4 py-2.5">
          <div className="min-w-0"><h3 className="text-sm font-semibold">{title}</h3>{sub && <p className="mt-0.5 text-xs text-muted">{sub}</p>}</div>
          <Button aria-label="Close" size="sm" variant="ghost" onClick={onClose}><Icon.Close size={14} /></Button>
        </div>
        <div className="min-h-0 flex-1 overflow-auto p-4 text-xs">{children}</div>
        {footer && <div className="flex items-center justify-end gap-2 border-t px-4 py-2.5">{footer}</div>}
      </div>
    </div>
  )
}
export const Problem = ({ children }) => <div role="alert" className="mt-3 whitespace-pre-wrap rounded-lg border border-danger/40 bg-danger/5 p-2 text-xs text-danger">{children}</div>
export const Pre = ({ children }) => <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-words rounded-md border bg-bg p-2 font-mono text-[11px]">{children}</pre>

