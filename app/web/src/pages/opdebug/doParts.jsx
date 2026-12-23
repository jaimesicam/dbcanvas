import { useEffect, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Window, CopyButton } from '../k8s/timeParts.jsx'

// Small parts of making it reconcile, recipes, by hand, reports and what is kept.

export { Window, CopyButton }

const TONES = {
  ok: ['text-success', Icon.StatusOk], done: ['text-success', Icon.StatusOk], warn: ['text-warning', Icon.StatusWarn], danger: ['text-danger', Icon.StatusCrit],
  info: ['text-muted', Icon.StatusInfo], quiet: ['text-muted', Icon.StatusInfo],
}

// Say is one line with a mark of its own, so that its colour is never all it says.
export function Say({ tone = 'info', children, className = '', role }) {
  const [cls, I] = TONES[tone] || TONES.info
  return (
    <div role={role || (tone === 'danger' ? 'alert' : undefined)} className={`flex items-start gap-1.5 text-xs ${className}`}>
      <I size={14} className={`mt-px shrink-0 ${cls}`} aria-hidden="true" />
      <div className="min-w-0 flex-1 break-words text-fg">{children}</div>
    </div>
  )
}

export const Busy = ({ children }) => (
  <div role="status" className="flex items-center gap-2 text-xs text-muted">
    <span aria-hidden="true" className="h-3 w-3 shrink-0 animate-spin rounded-full border-2 border-surface2 border-t-primary" />{children}
  </div>
)

// Code is commands to read and copy; long lines wrap, as they are read more than counted.
export function Code({ text, label, max = 'max-h-72' }) {
  return (
    <div className="relative rounded-lg border bg-surface2">
      <pre tabIndex={0} aria-label={label} className={`${max} overflow-auto whitespace-pre-wrap break-words px-2.5 py-2 pr-9 font-mono text-[11px] leading-[17px] text-fg focus-visible:outline-2 focus-visible:outline-primary`}>{text}</pre>
      <span className="absolute right-1.5 top-1.5 rounded bg-surface2"><CopyButton text={text} title={`Copy ${label || 'it'}`} /></span>
    </div>
  )
}

export const H = ({ children, id, className = '' }) => <h3 id={id} className={`text-xs font-semibold text-fg ${className}`}>{children}</h3>

export function Panel({ title, sub, action, children, className = '', body = 'p-4', label }) {
  return (
    <section aria-label={label || title} className={`ui-card min-w-0 rounded-xl border bg-surface ${className}`}>
      <div className="ui-card-head flex flex-wrap items-start justify-between gap-2 border-b px-4 py-3">
        <div className="min-w-0 flex-1 basis-60"><h2 className="text-sm font-semibold text-fg">{title}</h2>{sub && <p className="text-xs text-muted">{sub}</p>}</div>
        {action && <div className="flex flex-wrap items-center gap-1.5">{action}</div>}
      </div>
      <div className={body}>{children}</div>
    </section>
  )
}

export function saveText(name, text, type = 'text/plain') {
  const url = URL.createObjectURL(new Blob([text], { type }))
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.click()
  setTimeout(() => URL.revokeObjectURL(url), 5000)
}

// useNow is the time, again every ms while on.
export function useNow(on, ms = 1000) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!on) return undefined
    setNow(Date.now())
    const t = setInterval(() => setNow(Date.now()), ms)
    return () => clearInterval(t)
  }, [on, ms])
  return now
}

// useAlive: whether the component is still on screen, for answers that come late.
export function useAlive() {
  const on = useRef(true)
  useEffect(() => { on.current = true; return () => { on.current = false } }, [])
  return on
}
