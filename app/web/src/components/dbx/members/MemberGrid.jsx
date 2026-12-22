import { useMemo, useState } from 'react'
import { inputCls } from '../../ui.jsx'
import { NULL_MARK, cellDisplay, isNull } from '../../../lib/dbxApi.js'
import { errText } from './lib.js'
import { setRowsMode, useRowsMode } from '../rowsMode.js'
import { SendEvidence } from '../Evidence.jsx'
import { memberGrid } from '../../../lib/dbxKeep.js'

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

const isOdd = (r, i) => !r.expected && (r.odd || []).includes(i)

function CellValue({ r, c, i, members, missing }) {
  const failed = members[i] && members[i].error
  const text = failed ? '' : c === undefined || c === null ? null : cellDisplay(c)
  const note = r.notes && r.notes[i]
  return (
    <>
      {isOdd(r, i) && <span className="sr-only">differs: </span>}
      {text === null
        ? <span className="font-sans italic text-muted">{c === null && missing === 'null' ? NULL_MARK : missing === 'null' ? 'no such row' : missing}</span>
        : <span className="line-clamp-3 break-all">{text === '' && !failed ? <span className="font-sans italic text-muted">empty</span> : text}</span>}
      {note && <span className="block font-sans text-[11px] text-warning">{note}</span>}
    </>
  )
}

const RowName = ({ r }) => (
  <>
    <span className="font-mono">{r.name}</span>
    {r.sub && <span className="block text-muted">{r.sub}</span>}
    {r.reading && r.differs && <span className="block text-[11px] text-muted">{r.reading}</span>}
    {r.expected && r.differs && <span className="block text-[11px] text-muted">{r.expected}</span>}
  </>
)

// Records: a row of the grid at a time, its members under one another. Transposed: a line for each
// member, a column for each row.
function Records({ list, members, missing, cellProps }) {
  return list.map((r, n) => (
    <section key={n} aria-label={r.name} className="border-b">
      <div className="flex flex-wrap items-baseline gap-x-2 bg-surface2/60 px-3 py-1">{r.group && <span className="text-[11px] text-muted">{r.group}</span>}<RowName r={r} /></div>
      <dl className="grid grid-cols-[minmax(6rem,max-content)_minmax(0,1fr)] gap-x-3 px-3 py-1">
        {r.cells.map((c, i) => (
          <div key={i} className="contents">
            <dt className="text-right text-muted">{members[i] && members[i].label}</dt>
            <dd {...cellProps(r, c, i, 'min-w-0 px-1')}><CellValue r={r} c={c} i={i} members={members} missing={missing} /></dd>
          </div>
        ))}
      </dl>
    </section>
  ))
}
function Transposed({ list, members, missing, cellProps }) {
  return (
    <table className="border-separate border-spacing-0">
      <thead className="sticky top-0 z-10 bg-surface text-left align-top"><tr>
        <th className="sticky left-0 border-b border-r bg-surface px-3 py-1.5 font-medium text-muted">Member</th>
        {list.map((r, n) => <th key={n} className="max-w-[320px] border-b border-r px-3 py-1.5 font-normal">{r.group && <span className="block text-[11px] text-muted">{r.group}</span>}<RowName r={r} /></th>)}
      </tr></thead>
      <tbody>
        {members.map((m, i) => (
          <tr key={m.id || m.label} className="align-top">
            <th className="sticky left-0 border-b border-r bg-surface px-3 py-1 text-left font-medium">{m.label}{m.error && <span className="ml-1.5 font-normal text-danger">not read</span>}</th>
            {list.map((r, n) => <td key={n} {...cellProps(r, r.cells[i], i, 'max-w-[320px] border-b border-r px-3 py-1')}><CellValue r={r} c={r.cells[i]} i={i} members={members} missing={missing} /></td>)}
          </tr>
        ))}
      </tbody>
    </table>
  )
}

// MemberGrid: a row per name, a column per member, the cells that are not like the others marked.
// Rows: { group, name, sub, cells, odd, differs, expected, notes }. missing says what an absent
// value means here; noted names the filter for the rows with a remark on a cell.
// keep says what the rows on screen are called in a notebook: title, conn, database, text and notes
// (lib/dbxKeep.js memberGrid). null is where the page around offers that itself.
export function MemberGrid({ members, rows, first = 'Name', all: startAll = false, missing = 'not there', empty, noted, onOpenValue, children, keep }) {
  const [which, setWhich] = useState(startAll ? 'all' : 'diff')
  const all = which === 'all'
  const [find, setFind] = useState('')
  const [expected, setExpected] = useState(false)
  const [shown, setShown] = useState(PAGE)
  const counts = useMemo(() => ({
    differ: rows.filter((r) => r.differs && !r.expected).length,
    expected: rows.filter((r) => r.differs && r.expected).length,
    noted: rows.filter((r) => r.notes && Object.keys(r.notes).length > 0).length,
  }), [rows])
  const list = useMemo(() => {
    const t = find.trim().toLowerCase()
    return rows.filter((r) => (all || (which === 'noted' ? r.notes && Object.keys(r.notes).length > 0 : r.differs && (expected || !r.expected)))
      && (!t || `${r.name} ${r.sub || ''}`.toLowerCase().includes(t)))
  }, [rows, all, which, expected, find])
  const mode = useRowsMode('members') || 'grid'
  // Side by side, more than a screen of columns is not read: the find box narrows them.
  const page = mode === 'transposed' ? shown - PAGE + 60 : shown
  const cellProps = (r, c, i, cls) => ({
    title: c !== undefined && c !== null && cellDisplay(c).length > 60 ? cellDisplay(c) : undefined,
    onDoubleClick: () => onOpenValue && !isNull(c) && onOpenValue({ value: c, col: { name: r.sub || r.name } }),
    className: `${cls} font-mono ${isOdd(r, i) ? 'bg-warning/15 text-fg' : ''}`,
  })
  let group = null
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-1.5 text-xs text-muted">
        <Choice label="How to show the rows" value={mode} onChange={(m) => setRowsMode('members', m)} options={[['grid', 'Grid', 'A row for each name, a column for each member'], ['records', 'Records', 'Each row vertically, its members under one another'], ['transposed', 'Transposed', 'A line for each member, a column for each row']]} />
        <Choice label="Which rows" value={which} onChange={(v) => { setWhich(v); setShown(PAGE) }}
          options={[['diff', `Differences ${counts.differ}`], ...(noted ? [['noted', `${noted} ${counts.noted}`]] : []), ['all', `All ${rows.length}`]]} />
        {which === 'diff' && counts.expected > 0 && (
          <label className="flex items-center gap-1.5">
            <input type="checkbox" checked={expected} onChange={(e) => setExpected(e.target.checked)} />
            and {counts.expected} expected to differ
          </label>
        )}
        <input aria-label="Find by name" value={find} onChange={(e) => { setFind(e.target.value); setShown(PAGE) }}
          placeholder="Find by name" className={`${inputCls} w-44 py-0.5 text-xs`} />
        {keep !== null && <SendEvidence title={`${first} on ${members.length} members`} cells={() => [memberGrid({ title: first, ...keep, members, rows: list, first, missing, all: true })]} />}
        {children}
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        {mode === 'records' && <div className="text-xs"><Records list={list.slice(0, page)} members={members} missing={missing} cellProps={cellProps} /></div>}
        {mode === 'transposed' && list.length > 0 && <div className="text-xs"><Transposed list={list.slice(0, page)} members={members} missing={missing} cellProps={cellProps} /></div>}
        {mode === 'grid' && <table className="w-full border-separate border-spacing-0 text-xs">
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
                    <RowName r={r} />
                  </td>
                  {r.cells.map((c, i) => (
                    <td key={i} {...cellProps(r, c, i, 'max-w-[320px] border-b border-l px-3 py-1')}><CellValue r={r} c={c} i={i} members={members} missing={missing} /></td>
                  ))}
                </tr>,
              ]
            })}
          </tbody>
        </table>}
        {!list.length && (
          <p className="p-6 text-center text-sm text-muted">
            {find.trim() ? 'No name matches.' : which === 'noted' ? 'None.' : empty || (counts.expected && !expected ? 'No differences, other than the ones that are expected.' : 'No differences.')}
          </p>
        )}
        {list.length > page && (
          <button onClick={() => setShown((s) => s + PAGE)} className="m-3 rounded-md border px-2 py-1 text-xs hover:bg-surface2">
            Show more ({list.length - page} left)
          </button>
        )}
      </div>
    </div>
  )
}
