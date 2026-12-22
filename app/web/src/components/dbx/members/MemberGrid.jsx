import { useMemo, useState } from 'react'
import { inputCls } from '../../ui.jsx'
import { NULL_MARK, cellDisplay, isNull } from '../../../lib/dbxApi.js'
import { errText } from './lib.js'

const PAGE = 400
export const pill = (on) => `px-2 py-0.5 text-xs ${on ? 'bg-surface2 font-medium text-fg' : 'text-muted hover:text-fg'}`

// Choice is a small group of exclusive buttons.
export function Choice({ label, value, onChange, options }) {
  return (
    <div className="inline-flex shrink-0 overflow-hidden rounded-md border" role="group" aria-label={label}>
      {options.map(([id, text, title]) => (
        <button key={id} type="button" aria-pressed={value === id} title={title} onClick={() => onChange(id)}
          className={`border-l first:border-l-0 ${pill(value === id)}`}>{text}</button>
      ))}
    </div>
  )
}

// MemberGrid: a row per name, a column per member, the cells that are not like the others marked.
// Rows: { group, name, sub, cells, odd, differs, expected, notes }. missing says what an absent
// value means here.
export function MemberGrid({ members, rows, first = 'Name', all: startAll = false, missing = 'not there', empty, onOpenValue, children }) {
  const [all, setAll] = useState(startAll)
  const [find, setFind] = useState('')
  const [expected, setExpected] = useState(false)
  const [shown, setShown] = useState(PAGE)
  const counts = useMemo(() => ({
    differ: rows.filter((r) => r.differs && !r.expected).length,
    expected: rows.filter((r) => r.differs && r.expected).length,
  }), [rows])
  const list = useMemo(() => {
    const t = find.trim().toLowerCase()
    return rows.filter((r) => (all || (r.differs && (expected || !r.expected)))
      && (!t || `${r.name} ${r.sub || ''}`.toLowerCase().includes(t)))
  }, [rows, all, expected, find])
  let group = null
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-1.5 text-xs text-muted">
        <Choice label="Which rows" value={all ? 'all' : 'diff'} onChange={(v) => { setAll(v === 'all'); setShown(PAGE) }}
          options={[['diff', `Differences ${counts.differ}`], ['all', `All ${rows.length}`]]} />
        {!all && counts.expected > 0 && (
          <label className="flex items-center gap-1.5">
            <input type="checkbox" checked={expected} onChange={(e) => setExpected(e.target.checked)} />
            and {counts.expected} expected to differ
          </label>
        )}
        <input aria-label="Find by name" value={find} onChange={(e) => { setFind(e.target.value); setShown(PAGE) }}
          placeholder="Find by name" className={`${inputCls} w-44 py-0.5 text-xs`} />
        {children}
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        <table className="w-full border-separate border-spacing-0 text-xs">
          <thead className="sticky top-0 z-10 bg-surface text-left">
            <tr>
              <th className="border-b px-3 py-1.5 font-medium text-muted">{first}</th>
              {members.map((m) => (
                <th key={m.id || m.label} className="border-b border-l px-3 py-1.5 font-medium" title={m.error ? errText(m.error) : m.host}>
                  {m.label}{m.error && <span className="ml-1.5 font-normal text-danger">not read</span>}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {list.slice(0, shown).map((r, n) => {
              const head = r.group && r.group !== group ? r.group : null
              group = r.group || group
              return [
                head && (
                  <tr key={`g${n}`}><td colSpan={members.length + 1} className="border-b bg-surface2/40 px-3 py-1 text-[11px] font-semibold text-muted">{head}</td></tr>
                ),
                <tr key={`r${n}`} className="align-top hover:bg-surface2/40">
                  <td className="max-w-[340px] break-words border-b px-3 py-1">
                    <span className="font-mono">{r.name}</span>
                    {r.sub && <span className="block text-muted">{r.sub}</span>}
                    {r.expected && r.differs && <span className="block text-[11px] text-muted">{r.expected}</span>}
                  </td>
                  {r.cells.map((c, i) => {
                    const failed = members[i] && members[i].error
                    const odd = !r.expected && (r.odd || []).includes(i)
                    const note = r.notes && r.notes[i]
                    const text = failed ? '' : c === undefined || c === null ? null : cellDisplay(c)
                    return (
                      <td key={i} title={text && text.length > 60 ? text : undefined}
                        onDoubleClick={() => onOpenValue && !isNull(c) && onOpenValue({ value: c, col: { name: r.sub || r.name } })}
                        className={`max-w-[320px] border-b border-l px-3 py-1 font-mono ${odd ? 'bg-warning/15 text-fg' : ''}`}>
                        {odd && <span className="sr-only">differs: </span>}
                        {text === null
                          ? <span className="font-sans italic text-muted">{c === null && missing === 'null' ? NULL_MARK : missing === 'null' ? 'no such row' : missing}</span>
                          : <span className="line-clamp-3 break-all">{text === '' && !failed ? <span className="font-sans italic text-muted">empty</span> : text}</span>}
                        {note && <span className="block font-sans text-[11px] text-warning">{note}</span>}
                      </td>
                    )
                  })}
                </tr>,
              ]
            })}
          </tbody>
        </table>
        {!list.length && (
          <p className="p-6 text-center text-sm text-muted">
            {find.trim() ? 'No name matches.' : empty || (counts.expected && !expected ? 'No differences, other than the ones that are expected.' : 'No differences.')}
          </p>
        )}
        {list.length > shown && (
          <button onClick={() => setShown((s) => s + PAGE)} className="m-3 rounded-md border px-2 py-1 text-xs hover:bg-surface2">
            Show more ({list.length - shown} left)
          </button>
        )}
      </div>
    </div>
  )
}
