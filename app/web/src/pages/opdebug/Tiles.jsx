import { useEffect, useState } from 'react'
import { tilesOf } from '../../lib/opdPasses.js'

// Tiles: the numbers above the passes. A tile with something behind it is a button.
//   ctx, stats (stepStats), onFilter(class)

const TONE = { danger: 'text-danger', warn: 'text-warning' }

export default function Tiles({ ctx, stats, metrics = true, now, onFilter }) {
  // The time it is stopped for runs while it is stopped.
  const [, tick] = useState(0)
  const stopped = ctx.state?.status === 'stopped'
  useEffect(() => {
    if (!stopped) return undefined
    const t = setInterval(() => { if (!document.hidden) tick((n) => n + 1) }, 1000)
    return () => clearInterval(t)
  }, [stopped])
  const tiles = tilesOf({ tiles: ctx.tiles, errors: ctx.errors, passes: ctx.passes, state: ctx.state, stats, metrics, now })
  return (
    <ul aria-label="The operator now" className="grid grid-cols-5 gap-3">
      {tiles.map((t) => {
        const body = (
          <>
            <span className="block truncate text-xs text-muted">{t.label}</span>
            <span className={`block text-[22px] font-medium leading-7 ${TONE[t.tone] || 'text-fg'}`}>{t.value}{t.tone === 'warn' && <span className="sr-only"> (worth a look)</span>}</span>
            <span className="block truncate text-[11px] text-muted" title={t.hint}>{t.hint}</span>
          </>
        )
        const look = 'ui-card block h-full w-full min-w-0 rounded-xl border bg-surface px-3.5 py-3 text-left'
        return (
          <li key={t.id} title={t.title} className="min-w-0">
            {t.filter && onFilter
              ? <button type="button" onClick={() => onFilter(t.filter)} title="Show the passes that failed" className={`${look} hover:bg-surface2`}>{body}</button>
              : <div className={look}>{body}</div>}
          </li>
        )
      })}
    </ul>
  )
}
