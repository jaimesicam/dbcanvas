import { useEffect, useMemo, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { fmtDateTime } from '../../lib/time.js'
import { TONE_LABEL } from '../../lib/k8sStates.js'
import { TABLE_COLUMNS, agoText, parseQuery, plural, setTerm, sortRows, tableRows, termOf, toCSV } from '../../lib/k8sBoard.js'
import { ToneDot, TONE_TEXT, MenuButton } from './Card.jsx'

// TableView: every object as a row. The filters over the columns write the query line, so what is
// left out is always said in one place.

const PAGE = 300
const FILTERS = { tone: 'tone', kind: 'kind', namespace: 'namespace', node: 'node', owner: 'owner' }

export default function TableView({ ctx }) {
  const [sort, setSort] = useState({ by: '', desc: false })
  const [page, setPage] = useState(PAGE)
  const rows = useMemo(() => sortRows(tableRows(ctx.shown, ctx.model, ctx.now), sort.by, sort.desc), [ctx.shown, ctx.model, ctx.now, sort])
  const choices = useMemo(() => {
    const all = tableRows(ctx.model.objects, ctx.model, ctx.now)
    return Object.fromEntries(Object.keys(FILTERS).map((c) => [c, [...new Set(all.map((r) => r[c]))].filter(Boolean).sort()]))
  }, [ctx.model]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => setPage(PAGE), [ctx.query, sort])
  const terms = parseQuery(ctx.query)

  const save = () => {
    const a = document.createElement('a')
    a.href = URL.createObjectURL(new Blob([toCSV(rows)], { type: 'text/csv;charset=utf-8' }))
    a.download = `kubernetes-states-${new Date(ctx.at || Date.now()).toISOString().slice(0, 19).replaceAll(':', '-')}.csv`
    a.click()
    setTimeout(() => URL.revokeObjectURL(a.href), 1000)
  }
  const pick = (by) => setSort((s) => (s.by !== by ? { by, desc: by === 'tone' || by === 'restarts' || by === 'changed' } : s.desc === (by === 'tone' || by === 'restarts' || by === 'changed') ? { by, desc: !s.desc } : { by: '', desc: false }))
  const pad = ctx.density === 'comfortable' ? 'px-2 py-1.5' : 'px-2 py-0.5'

  return (
    <div className="min-w-[960px]">
      <div className="mb-2 flex items-center gap-2 text-xs text-muted">
        <span>{plural(rows.length, 'object')}</span>
        <Button size="sm" variant="outline" disabled={!rows.length} onClick={save}><Icon.File size={13} /> Export as CSV</Button>
      </div>
      <table className="w-full border-separate border-spacing-0 rounded-2xl border bg-surface text-xs">
        <thead className="sticky top-0 z-10">
          <tr>
            {TABLE_COLUMNS.map(([id, label]) => (
              <th key={id} scope="col" aria-sort={sort.by === id ? (sort.desc ? 'descending' : 'ascending') : 'none'} className="border-b bg-surface px-2 pt-1.5 text-left align-top font-medium text-muted">
                <button type="button" onClick={() => pick(id)} className="flex items-center gap-1 whitespace-nowrap hover:text-fg" title={`Sort by ${label.toLowerCase()}`}>
                  {label}<Icon.Chevron size={11} className={sort.by !== id ? 'opacity-0' : sort.desc ? '' : 'rotate-180'} />
                </button>
                {FILTERS[id] ? (
                  <select aria-label={`Only this ${label.toLowerCase()}`} value={oneOf(termOf(terms, FILTERS[id]), choices[id])} onChange={(e) => ctx.setQuery(setTerm(ctx.query, FILTERS[id], e.target.value))}
                    className="mb-1.5 mt-0.5 w-full max-w-36 rounded border bg-bg px-1 py-0.5 text-[11px] font-normal text-fg">
                    <option value="">All</option>
                    {choices[id].map((v) => <option key={v} value={v}>{id === 'tone' ? TONE_LABEL[v] : v}</option>)}
                  </select>
                ) : null}
              </th>
            ))}
            <th className="border-b bg-surface" aria-label="More" />
          </tr>
        </thead>
        <tbody>
          {rows.slice(0, page).map((r) => (
            <tr key={r.key} tabIndex={0} data-k8s-card={r.key} data-tone={r.tone} aria-label={`${r.kind} ${r.name}: ${r.summary}`}
              onClick={(e) => { if (!e.target.closest('button')) ctx.cardHandlers.onOpen(r.key) }} onContextMenu={(e) => { e.preventDefault(); ctx.cardHandlers.onMenu(r.key, e.clientX, e.clientY) }}
              className={`group cursor-pointer hover:bg-surface2/60 focus-visible:bg-primary/15 focus-visible:outline-none ${ctx.sel?.key === r.key ? 'bg-primary/15' : ''} ${ctx.related && !ctx.related.has(r.key) ? 'opacity-45' : ''}`}>
              <td className={`${pad} whitespace-nowrap border-b`}><span className="flex items-center gap-1.5"><ToneDot tone={r.tone} />{TONE_LABEL[r.tone]}</span></td>
              <td className={`${pad} border-b`}>{r.kind}</td>
              <td className={`${pad} max-w-72 border-b`}><span className={`block truncate font-mono ${r.obj.gone ? 'line-through' : ''}`} title={r.name}>{r.name}</span></td>
              <td className={`${pad} border-b text-muted`}>{r.namespace}</td>
              <td className={`${pad} max-w-56 border-b`}><span className={`block truncate ${r.tone === 'bad' || r.tone === 'warn' ? TONE_TEXT[r.tone] : ''}`} title={r.summary}>{r.summary}</span></td>
              <td className={`${pad} max-w-44 border-b text-muted`}><span className="block truncate" title={r.node}>{r.node}</span></td>
              <td className={`${pad} max-w-48 border-b`}>{r.ownerUid ? <button type="button" className="block max-w-full truncate text-primary hover:underline" title={r.owner} onClick={() => ctx.open(r.ownerUid)}>{r.owner}</button> : <span className="block truncate text-muted" title={r.owner}>{r.owner}</span>}</td>
              <td className={`${pad} border-b text-right tabular-nums`}>{r.restarts ?? ''}</td>
              <td className={`${pad} whitespace-nowrap border-b text-muted`} title={fmtDateTime(r.obj.createdAt)}>{r.age === null ? '' : agoText(r.age)}</td>
              <td className={`${pad} whitespace-nowrap border-b text-muted`} title={r.changed ? fmtDateTime(r.changed) : undefined}>{r.changed ? `${agoText(ctx.now - r.changed)} ago` : ''}</td>
              <td className={`${pad} border-b`}><MenuButton obj={r.obj} onMenu={ctx.cardHandlers.onMenu} /></td>
            </tr>
          ))}
        </tbody>
      </table>
      {rows.length > page && <Button size="sm" variant="ghost" className="mt-2" onClick={() => setPage((n) => n + PAGE * 3)}>{`Show more (${rows.length - page} left)`}</Button>}
    </div>
  )
}

// oneOf is the column's choice the query names, whatever its case; '' when it names none or several.
const oneOf = (terms, choices) => (terms.length === 1 ? choices.find((c) => c.toLowerCase() === terms[0]) || '' : '')
