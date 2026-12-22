// Records: every row vertically, one after another, as \G and \x print it, and Transposed: a few
// rows side by side, a line per column, with what differs between them marked.
import { useEffect, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { keyIs } from '../../lib/dbxKeys.js'
import { clientText } from '../../lib/dbxText.js'
import { fmtNumber } from '../../lib/dbxApi.js'
import { ColName, WideCell } from './CellParts.jsx'

const PAGE = 20

export const MODES = [['grid', 'Grid', 'A table'], ['records', 'Records', 'Every row vertically, as \\G and \\x print it'], ['transposed', 'Transposed', 'A few rows side by side, what differs marked']]

// RowsSwitch is the choice between them, the same on every result.
export function RowsSwitch({ mode, onMode }) {
  return (
    <div className="inline-flex shrink-0 overflow-hidden rounded-md border text-xs" role="group" aria-label="How to show the rows">
      {MODES.map(([id, label, title], k) => (
        <button key={id} type="button" aria-pressed={mode === id} onClick={() => onMode(id)} title={title}
          className={`px-2 py-1 ${k ? 'border-l' : ''} ${mode === id ? 'bg-surface2 font-medium text-fg' : 'text-muted hover:bg-surface2'}`}>{label}</button>
      ))}
    </div>
  )
}

export function RecordsView({ ctx, rows, cols, cur, setCur, picked, onPick, onLeave, onCopy, focus }) {
  const box = useRef(null)
  // The window of records in the DOM follows the current one: a record is as tall as its values,
  // so it cannot be windowed by height as the grid is.
  const from = Math.floor(Math.min(cur, Math.max(0, rows.length - 1)) / PAGE) * PAGE
  useEffect(() => { if (focus && box.current) box.current.focus() }, [focus])
  const walk = (to) => {
    const n = Math.min(rows.length - 1, Math.max(0, to))
    setCur(n)
    setTimeout(() => {
      const el = box.current && box.current.querySelector(`[data-rec="${n}"]`)
      if (el) el.scrollIntoView({ block: 'nearest' })
    }, 0)
  }
  const onKeyDown = (e) => {
    for (const [id, to] of [['recordNext', cur + 1], ['recordBack', cur - 1], ['recordFirst', 0], ['recordLast', rows.length - 1]]) {
      if (keyIs(e, id)) { e.preventDefault(); walk(to); return }
    }
    if (keyIs(e, 'toGrid')) { e.preventDefault(); onLeave() }
  }
  return (
    <div ref={box} tabIndex={0} onKeyDown={onKeyDown} aria-label="Records. The arrow keys, or j and k, move between them."
      className="relative min-h-0 flex-1 overflow-auto outline-none">
      {rows.slice(from, from + PAGE).map((row, k) => {
        const n = from + k
        const change = ctx.stage ? ctx.stage.change(row) : null
        const gone = !!change && change.op === 'delete'
        return (
          <section key={n} data-rec={n} aria-label={`Row ${n + 1}`} onMouseDown={() => setCur(n)}
            className={`border-b ${n === cur ? 'bg-primary/5' : ''} ${gone ? 'opacity-60' : ''}`}>
            <div className={`sticky top-0 z-10 flex items-center gap-2 border-b border-l-2 bg-surface2 px-2 py-1 text-[11px] ${n === cur ? 'border-l-primary' : 'border-l-transparent'}`}>
              <input type="checkbox" aria-label={`Select row ${n + 1}`} checked={picked.has(n)} onChange={() => onPick(n)} />
              <span className="font-semibold tabular-nums">Row {fmtNumber(n + 1)}</span>
              {gone && <span className="text-danger">to be deleted</span>}
              <div className="flex-1" />
              <RowActions ctx={ctx} row={row} gone={gone} onCopy={() => onCopy(n)} />
            </div>
            <dl className={`grid grid-cols-[minmax(6rem,max-content)_minmax(0,1fr)] gap-x-3 px-2 py-1 font-mono text-xs leading-5 ${gone ? 'line-through' : ''}`}>
              {cols.map((i) => (
                <div key={i} className="contents">
                  <dt className="max-w-[18rem] truncate text-right text-muted" title={`${ctx.columns[i].name}${ctx.columns[i].databaseType ? ` · ${ctx.columns[i].databaseType}` : ''}`}><ColName col={ctx.columns[i]} engine={ctx.engine} /></dt>
                  <dd className="min-w-0"><WideCell ctx={ctx} row={row} i={i} /></dd>
                </div>
              ))}
            </dl>
          </section>
        )
      })}
      {rows.length > PAGE && (
        <div className="sticky bottom-0 flex items-center gap-2 border-t bg-surface px-2 py-1 text-xs text-muted">
          <button disabled={from === 0} onClick={() => walk(from - PAGE)} className="rounded border px-2 py-0.5 hover:bg-surface2 disabled:opacity-40">Previous</button>
          <button disabled={from + PAGE >= rows.length} onClick={() => walk(from + PAGE)} className="rounded border px-2 py-0.5 hover:bg-surface2 disabled:opacity-40">Next</button>
          <span className="tabular-nums">Rows {fmtNumber(from + 1)} to {fmtNumber(Math.min(rows.length, from + PAGE))} of {fmtNumber(rows.length)}</span>
        </div>
      )}
    </div>
  )
}

function RowActions({ ctx, row, gone, onCopy }) {
  const cls = 'flex items-center gap-1 text-muted hover:text-fg'
  return (
    <>
      {ctx.onReferences && <button className={cls} onClick={() => ctx.onReferences(row)} title="The rows of other tables that point at this one">Referenced by</button>}
      {onCopy && <button className={cls} onClick={onCopy} title="Copy this row as the client prints it vertically"><Icon.Copy size={11} /> Copy</button>}
      {ctx.onEditDoc && ctx.stage && ctx.stage.key(row) && <button className={cls} onClick={() => ctx.onEditDoc(row)} title="Edit the whole document"><Icon.Pencil size={11} /> Edit</button>}
      {ctx.stage && ctx.stage.remove && ctx.stage.key(row) && (
        <button className={cls} onClick={() => ctx.stage.remove(row)} title={gone ? 'Keep this row' : 'Stage this row to be deleted'}>
          <Icon.Trash size={11} /> {gone ? 'Keep' : 'Delete'}
        </button>
      )}
    </>
  )
}

const SIDE = 8

// what names a row: the rows of the grid, or the documents of the Documents view.
export function TransposedView({ ctx, rows, cols, picked, cur, zone, what = 'Row', onCopy, hint = '' }) {
  const [onlyDiff, setOnlyDiff] = useState(false)
  // The rows picked, or three from where the reader is.
  const chosen = picked.size ? [...picked].sort((a, b) => a - b).filter((n) => rows[n])
    : rows.slice(cur, cur + 3).map((_, k) => cur + k)
  const shown = chosen.slice(0, SIDE)
  const differs = (i) => new Set(shown.map((n) => clientText(rows[n][i], ctx.columns[i], ctx.engine, zone))).size > 1
  const lines = cols.map((i) => ({ i, diff: shown.length > 1 && differs(i) }))
  const count = lines.filter((l) => l.diff).length
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-3 border-b px-2 py-1 text-xs text-muted">
        <span>
          {picked.size ? `${fmtNumber(chosen.length)} selected ${chosen.length === 1 ? what.toLowerCase() : `${what.toLowerCase()}s`}` : hint || (what === 'Row' ? 'Rows from the one you are on. Click row numbers in the grid to pick others.' : 'The first ones. Tick others in the list to compare them.')}
          {chosen.length > SIDE && `, the first ${SIDE} shown`}
        </span>
        {shown.length > 1 && <span>{count ? `${count} of ${lines.length} ${what === 'Row' ? 'columns' : 'fields'} differ` : what === 'Row' ? 'These rows are the same in every column shown' : 'These documents are the same in every field shown'}</span>}
        {count > 0 && (
          <label className="flex items-center gap-1"><input type="checkbox" checked={onlyDiff} onChange={(e) => setOnlyDiff(e.target.checked)} /> Only what differs</label>
        )}
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        <table className="font-mono text-xs leading-5">
          <thead>
            <tr>
              <th className="sticky left-0 top-0 z-20 border-b border-r bg-surface2 px-2 py-1 text-left font-medium text-muted">{what === 'Row' ? 'Column' : 'Field'}</th>
              {shown.map((n) => {
                const gone = !!ctx.stage && (ctx.stage.change(rows[n]) || {}).op === 'delete'
                return (
                  <th key={n} className="sticky top-0 z-10 border-b border-r bg-surface2 px-2 py-1 text-left font-medium">
                    <span className="flex items-center gap-2 whitespace-nowrap font-sans text-[11px]"><span className={`flex-1 font-mono text-xs ${gone ? 'text-danger line-through' : ''}`}>{what} {fmtNumber(n + 1)}</span>
                      <RowActions ctx={ctx} row={rows[n]} gone={gone} onCopy={onCopy ? () => onCopy(n) : null} /></span>
                  </th>
                )
              })}
            </tr>
          </thead>
          <tbody>
            {lines.filter((l) => !onlyDiff || l.diff).map(({ i, diff }) => (
              <tr key={i} className="border-b border-border/40">
                <th className={`sticky left-0 z-10 max-w-[16rem] truncate border-r bg-surface px-2 text-left align-top font-normal ${diff ? 'text-warning' : 'text-muted'}`}
                  title={diff ? `${ctx.columns[i].name}: the values differ` : ctx.columns[i].name}><ColName col={ctx.columns[i]} engine={ctx.engine} />{diff ? ' ≠' : ''}</th>
                {shown.map((n) => (
                  <td key={n} className={`max-w-[28rem] border-r px-1 align-top ${diff ? 'bg-warning/10' : ''}`} style={{ minWidth: 160 }}>
                    <WideCell ctx={ctx} row={rows[n]} i={i} />
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
