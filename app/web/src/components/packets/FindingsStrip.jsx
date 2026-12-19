import { useState } from 'react'
import { pktSeverity } from '../../lib/pktViews.js'

// FindingsStrip is "What this capture shows" (spec 8.5): every chain's findings from
// /findings, most severe first, each a button that opens its chain. The per-frame issues
// are counted underneath: they are in the Table, with the frames they belong to.
export function FindingsStrip({ data, onOpen, max = 4 }) {
  const [all, setAll] = useState(false)
  const list = data?.findings || []
  if (!data || (!list.length && !data.issueCount)) return null
  const shown = all ? list : list.slice(0, max)
  const counts = list.reduce((m, f) => ({ ...m, [f.severity]: (m[f.severity] || 0) + 1 }), {})
  return (
    <section aria-label="What this capture shows" className="mb-3 rounded-lg border bg-bg px-3 py-2">
      <div className="flex flex-wrap items-baseline gap-2">
        <h4 className="text-xs font-semibold">What this capture shows</h4>
        <span className="text-[11px] text-muted">
          {list.length} finding{list.length === 1 ? '' : 's'}
          {counts.error ? ` · ${counts.error} error${counts.error === 1 ? '' : 's'}` : ''}
          {counts.warning ? ` · ${counts.warning} warning${counts.warning === 1 ? '' : 's'}` : ''}
          {data.issueCount ? ` · ${data.issueCount.toLocaleString()} per-frame issue${data.issueCount === 1 ? '' : 's'} in the Table` : ''}
        </span>
      </div>
      {shown.length > 0 && (
        <ul className="mt-1 divide-y">
          {shown.map((f, i) => {
            const sv = pktSeverity(f.severity)
            return (
              <li key={`${f.chain}-${f.kind}-${i}`}>
                <button type="button" className="flex w-full items-start gap-2 py-1.5 text-left hover:bg-surface2"
                  onClick={() => onOpen?.(f.chain, f)}
                  aria-label={`${sv.word}: ${f.title}. Open chain ${f.chain}`}>
                  <span className={`mt-0.5 inline-flex w-14 shrink-0 items-center gap-1 text-[11px] font-semibold text-${sv.tone}`}>
                    <span aria-hidden="true">{sv.mark}</span>{sv.word}
                  </span>
                  <span className="min-w-0">
                    <span className="block text-xs font-medium">{f.title}</span>
                    <span className="block text-[11px] text-muted">{f.text}</span>
                  </span>
                </button>
              </li>
            )
          })}
        </ul>
      )}
      {list.length > max && (
        <button type="button" className="mt-1 text-[11px] text-muted underline hover:text-fg"
          aria-expanded={all} onClick={() => setAll((v) => !v)}>
          {all ? 'show fewer' : `show all ${list.length}`}
        </button>
      )}
    </section>
  )
}
