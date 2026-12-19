import { useState } from 'react'
import { pktSeverity, pktGroupFindings } from '../../lib/pktViews.js'

// FindingsStrip is "What this capture shows" (spec 8.5): every chain's findings from
// /findings, most severe first, each a button that opens its chain. Findings of one title
// are one line, "Secret in the clear ×5", that opens to list them. The per-frame issues
// are counted underneath: they are in the Table, with the frames they belong to.
export function FindingsStrip({ data, onOpen, max = 4 }) {
  const [all, setAll] = useState(false)
  const [opened, setOpened] = useState([])
  const list = data?.findings || []
  if (!data || (!list.length && !data.issueCount)) return null
  const groups = pktGroupFindings(list)
  const shown = all ? groups : groups.slice(0, max)
  const counts = list.reduce((m, f) => ({ ...m, [f.severity]: (m[f.severity] || 0) + 1 }), {})
  const toggle = (k) => setOpened((o) => (o.includes(k) ? o.filter((x) => x !== k) : [...o, k]))
  const item = (f, i, sv, inGroup) => (
    <button type="button" className={`flex w-full items-start gap-2 py-1.5 text-left hover:bg-surface2 ${inGroup ? 'pl-4' : ''}`}
      onClick={() => onOpen?.(f.chain, f)}
      aria-label={`${sv.word}: ${f.title}${inGroup ? `, ${i + 1}` : ''}. ${f.text} Open chain ${f.chain}`}>
      {!inGroup && (
        <span className={`mt-0.5 inline-flex w-14 shrink-0 items-center gap-1 text-[11px] font-semibold text-${sv.tone}`}>
          <span aria-hidden="true">{sv.mark}</span>{sv.word}
        </span>
      )}
      <span className="min-w-0">
        {!inGroup && <span className="block text-xs font-medium">{f.title}</span>}
        <span className="block text-[11px] text-muted">{f.text}</span>
        {inGroup && <span className="block text-[10px] text-muted">chain {f.chain}</span>}
      </span>
    </button>
  )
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
          {shown.map((g) => {
            const sv = pktSeverity(g.severity)
            if (g.items.length === 1) return <li key={g.key}>{item(g.items[0], 0, sv, false)}</li>
            const isOpen = opened.includes(g.key)
            const chains = [...new Set(g.items.map((f) => f.chain))]
            const id = `pkt-fgroup-${g.key.replace(/[^a-z0-9]+/gi, '-')}`
            return (
              <li key={g.key} data-fgroup={g.items.length}>
                <button type="button" className="flex w-full items-start gap-2 py-1.5 text-left hover:bg-surface2"
                  aria-expanded={isOpen} aria-controls={id} onClick={() => toggle(g.key)}
                  aria-label={`${sv.word}: ${g.title}, ${g.items.length} times in ${chains.length} chain${chains.length === 1 ? '' : 's'}. ${isOpen ? 'Hide' : 'Show'} them`}>
                  <span className={`mt-0.5 inline-flex w-14 shrink-0 items-center gap-1 text-[11px] font-semibold text-${sv.tone}`}>
                    <span aria-hidden="true">{sv.mark}</span>{sv.word}
                  </span>
                  <span className="min-w-0">
                    <span className="block text-xs font-medium">
                      {g.title} <span className="font-semibold">{`×${g.items.length}`}</span>
                      <span aria-hidden="true" className="ml-1 text-muted">{isOpen ? '▾' : '▸'}</span>
                    </span>
                    <span className="block truncate text-[11px] text-muted">
                      in {chains.length === 1 ? `chain ${chains[0]}` : `${chains.length} chains`} · {g.items[0].text}
                    </span>
                  </span>
                </button>
                {isOpen && (
                  <ul id={id} className="mb-1 divide-y border-l-2 border-border" aria-label={`${g.title}, ${g.items.length} findings`}>
                    {g.items.map((f, i) => <li key={`${f.chain}-${f.kind}-${i}`}>{item(f, i, sv, true)}</li>)}
                  </ul>
                )}
              </li>
            )
          })}
        </ul>
      )}
      {groups.length > max && (
        <button type="button" className="mt-1 text-[11px] text-muted underline hover:text-fg"
          aria-expanded={all} onClick={() => setAll((v) => !v)}>
          {all ? 'show fewer' : `show all ${groups.length}`}
        </button>
      )}
    </section>
  )
}
