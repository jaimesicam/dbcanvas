// Small pieces the measuring views share.
import { copyText } from '../../../lib/dbxApi.js'

export const n0 = (v) => (v === null || v === undefined ? '' : Number(v).toLocaleString('en-US', { maximumFractionDigits: 2 }))

// Queries lists the statements behind a reading, to copy and run by hand.
export function Queries({ list, say }) {
  const all = [...new Set(list || [])]
  if (!all.length) return null
  return (
    <details className="text-xs text-muted">
      <summary className="cursor-pointer select-none hover:text-fg">Show the queries</summary>
      <pre className="mt-1 max-h-48 overflow-auto whitespace-pre-wrap break-words rounded border bg-bg p-2 font-mono text-[11px]">{all.map((q) => `${q.replace(/;\s*$/, '')};`).join('\n')}</pre>
      <button type="button" className="mt-1 underline" onClick={async () => { const ok = await copyText(all.map((q) => `${q.replace(/;\s*$/, '')};`).join('\n')); if (say) say(ok ? 'Copied.' : 'The browser did not allow the copy.') }}>Copy</button>
    </details>
  )
}

// Panel is a block under the query bar: a title, what it holds, and a way to close it.
export function Panel({ title, note, onClose, closeLabel = 'Close', children }) {
  return (
    <div className="order-last w-full basis-full rounded-lg border bg-surface2/40 p-2 text-xs" role="region" aria-label={title}>
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1"><b className="text-fg">{title}</b>{note && <span className="ml-2 text-muted">{note}</span>}</div>
        {onClose && <button type="button" onClick={onClose} className="shrink-0 text-muted hover:text-fg">{closeLabel}</button>}
      </div>
      <div className="mt-2 space-y-2">{children}</div>
    </div>
  )
}

export const Problem = ({ children }) => (children ? <p role="alert" className="break-words text-xs text-danger">{children}</p> : null)

export function Spark({ values, width = 56, height = 14 }) {
  if (!values || values.length < 2) return null
  const lo = Math.min(...values)
  const span = Math.max(...values) - lo || 1
  const pts = values.map((v, i) => `${((i / (values.length - 1)) * width).toFixed(1)},${(height - 1 - ((v - lo) / span) * (height - 2)).toFixed(1)}`)
  return (
    <svg width={width} height={height} className="inline-block text-primary" aria-hidden="true">
      <polyline points={pts.join(' ')} fill="none" stroke="currentColor" strokeWidth="1.2" />
    </svg>
  )
}
