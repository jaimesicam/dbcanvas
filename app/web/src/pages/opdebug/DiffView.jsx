import { useMemo, useState } from 'react'
import { opdDiffCounts, opdFoldDiff } from '../../lib/opdPass.js'

// DiffView: what was there against what was sent, folded to the lines that differ. A fold opens on a
// press and says where in the object the next lines are. Props: { diff: [{op, text}], label, className }.

const LOOK = {
  '-': ['−', 'removed', 'bg-danger/10 text-danger'],
  '+': ['+', 'added', 'bg-success/10 text-success'],
  ' ': ['', '', 'text-fg'],
}
const MOST = 1500
const LONG = 400

// A line can hold a whole object, written into an annotation: its start is enough until asked.
function Text({ text }) {
  const [whole, setWhole] = useState(false)
  if (whole || text.length <= LONG) return text || ' '
  return <>{text.slice(0, 160)}… <button type="button" className="font-sans text-primary hover:underline" onClick={() => setWhole(true)}>show all {text.length} characters</button></>
}

export default function DiffView({ diff, label = 'What differs', className = 'max-h-[26rem]' }) {
  const [open, setOpen] = useState(() => new Set())
  const [all, setAll] = useState(false)
  const rows = useMemo(() => opdFoldDiff(diff), [diff])
  const n = useMemo(() => opdDiffCounts(diff), [diff])
  if (!diff?.length) return <p className="px-3 py-2 text-xs text-muted">Nothing differs.</p>
  if (!n.add && !n.del) return <p className="px-3 py-2 text-xs text-muted">{`Nothing differs: ${n.same} lines the same.`}</p>
  const flat = rows.flatMap((r) => (r.fold && open.has(r.i) ? r.lines.map((l, k) => ({ ...l, i: r.i + k })) : [r]))
  const shown = all ? flat : flat.slice(0, MOST)
  const folds = rows.some((r) => r.fold)
  return (
    <div>
      <div className="flex flex-wrap items-center gap-2 px-3 py-1.5 text-[11px] text-muted">
        <span>{n.del} {n.del === 1 ? 'line' : 'lines'} removed, {n.add} added</span>
        {folds && <button type="button" className="ml-auto rounded px-1 text-primary hover:underline" onClick={() => setOpen(open.size ? new Set() : new Set(rows.filter((r) => r.fold).map((r) => r.i)))}>{open.size ? 'Only what differs' : 'Show every line'}</button>}
      </div>
      <div role="region" tabIndex={0} aria-label={label} className={`overflow-auto border-t py-1 font-mono text-[11px] leading-[18px] focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary ${className}`}>
        {shown.map((r) => {
          if (r.fold) {
            return (
              <button key={`f${r.i}`} type="button" onClick={() => setOpen(new Set([...open, r.i]))} className="block w-full border-y border-dashed bg-surface2/50 px-3 text-left font-sans text-[11px] text-muted hover:bg-surface2 hover:text-fg">
                {r.fold} lines the same{r.path.length > 0 && <span className="font-mono">, then in {r.path.join('.')}</span>}
              </button>
            )
          }
          if (r.op === '@') return <div key={r.i} className="border-y border-dashed bg-surface2/50 px-3 text-muted">{r.text || 'further on'}</div>
          const [sign, word, cls] = LOOK[r.op] || LOOK[' ']
          return (
            <div key={r.i} className={`flex px-1 ${cls}`}>
              <span aria-hidden="true" className="w-4 shrink-0 select-none text-center">{sign}</span>
              {word && <span className="sr-only">{word}: </span>}
              <span className="min-w-0 whitespace-pre-wrap [overflow-wrap:anywhere]"><Text text={r.text} /></span>
            </div>
          )
        })}
        {flat.length > shown.length && <button type="button" className="px-3 py-1 font-sans text-primary hover:underline" onClick={() => setAll(true)}>Show {flat.length - shown.length} more lines</button>}
      </div>
    </div>
  )
}
