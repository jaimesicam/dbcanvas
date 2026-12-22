import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from './Icons.jsx'
import { Badge, Button } from './ui.jsx'
import {
  cellText, cellNumber, copyText, csvField, download,
  filterRows, fmtNumber, isBinary, isNull, isNumericCol, looksJson, prettyJson,
  sortRows,
} from '../lib/dbxApi.js'
import { keyIs } from '../lib/dbxKeys.js'
import { FORMATS, clientText, isGeometry, rangeStats, readGeometry, toVertical } from '../lib/dbxText.js'
import { CellBody, CellEditor, ColName, GeometryDrawing, LinkButton, ZoneSwitch, cellState, cellTitle, useZone } from './dbx/CellParts.jsx'
import { setRowsMode, useRowsMode } from './dbx/rowsMode.js'
import { RecordsView, RowsSwitch, TransposedView } from './dbx/RecordsView.jsx'

// DbxGrid — the result grid.
//
// The one hard requirement is that it must not fall over on a large result, and the
// answer is windowing: rows are a fixed height, only the visible slice is in the DOM,
// and the rest is two spacer divs. A thousand rows of thirty columns is thirty
// thousand cells, and rendering them all is how a browser tab stops responding to a
// query that the server answered in eight milliseconds.
//
// Everything else follows from being a tool for *looking at data*: NULL is visibly
// not the empty string, numbers are right-aligned so their magnitudes line up, a
// value too long to show is cut with the whole thing still one click away, binary is
// shown as a length and a hex head rather than as mojibake, and the header stays put.
//
// The same rows can be read three ways (mode): the grid, Records (each row vertically) and
// Transposed (a few rows side by side). The filter, the hidden columns, the sort, the row in hand
// and the staged edits belong to the result, not to the view, so they are held here and the views
// draw them.

const ROW_H = 28
const HEAD_H = 34
const OVERSCAN = 12
const DEFAULT_W = 168
const MIN_W = 56
const NUM_COL_W = 56

// widthFor is the first guess at a column's width, from its name and what kind of
// value it holds. A guess rather than a measurement: measuring every cell of a large
// result to lay out the header is the same mistake as rendering them all.
function widthFor(col) {
  const base = Math.min(320, Math.max(DEFAULT_W, col.name.length * 9 + 44))
  if (col.semanticType === 'boolean') return Math.min(base, 92)
  if (col.semanticType === 'integer' || col.semanticType === 'number') return Math.min(base, 140)
  if (col.semanticType === 'datetime') return Math.max(base, 200)
  return base
}

// Props beyond the rows. All optional: a grid without them is a table to read.
//   mode, onMode(m)      grid | records | transposed; without onMode there is no switch
//   keepMode             where nothing else keeps the choice: the name it is kept under (dbx/rowsMode.js),
//                        and mode is then what it is until somebody chooses
//   server               {on, why, order, term, onSwitch(on), onSort(i, dir), onFilter(text)}: whether the
//                        header's sort and the filter act on the rows here or are the server's
//   engine, table        how values are written, and the table INSERT statements name
//   stage                staged edits: {key(row), change(row), canEdit(i, row), nullable(i), edit(row, i, text), remove(row)}
//   link(row, i)         {title, go} for a cell that names a row elsewhere (a foreign key)
//   onReferences(row), onServerSort(i, dir), onSummary(i), onFilterByValue({col, value})
//   more                 {label, title, onClick, busy} for the rows past the limit; onExport for all of them
//   howMany              what is known of how many there are, beside it
export function DbxGrid({
  columns = [], rows = [], truncated = false, rowLimit = 0, name = 'result', engine = '', table = '',
  editable = false, onEditRow, onInsertRow, onPasteRows, mode: given = 'grid', onMode: tell, keepMode = '', server = null, stage = null, link = null,
  onReferences, onServerSort, onSummary, more = null, howMany = null, onExport, insertLabel = 'Row',
  onFilterByValue, onOpenValue, emptyLabel = 'No rows.', footerExtra = null,
}) {
  const chosen = useRowsMode(keepMode)
  const mode = keepMode ? chosen || given : given
  const onMode = tell || (keepMode ? (m) => setRowsMode(keepMode, m) : undefined)
  // The one choice the header's sort and the filter box both follow.
  const onServer = !!server && server.on && !server.why
  const [sort, setSort] = useState({ index: null, dir: null })
  const [term, setTerm] = useState('')
  const [hidden, setHidden] = useState(() => new Set())
  const [order, setOrder] = useState(null)
  const [widths, setWidths] = useState(null)
  const [scrollTop, setScrollTop] = useState(0)
  const [viewport, setViewport] = useState(520)
  const [sel, setSelOne] = useState(null) // {r, c}, and {r2, c2} where a range ends
  const [picked, setPicked] = useState(() => new Set()) // whole rows, by their place in the view
  const [editing, setEditing] = useState(null) // {row, i}
  const [focusRecords, setFocusRecords] = useState(false)
  const zone = useZone()
  const setSel = useCallback((next, extend) => {
    setSelOne((cur) => (extend && cur && next ? { ...cur, r2: next.r, c2: next.c } : next))
  }, [])
  const anchor = useRef(null)
  const [menu, setMenu] = useState(null)
  const [picker, setPicker] = useState(false)
  const scroller = useRef(null)

  // A new result is a new grid: the sort, the hidden columns and the widths belonged
  // to the old one and carrying them over would silently reorder somebody's rows.
  const colKey = useMemo(() => columns.map((c) => `${c.name}:${c.databaseType || ''}`).join('|'), [columns])
  useEffect(() => {
    setSort({ index: null, dir: null })
    setHidden(new Set())
    setOrder(columns.map((_, i) => i))
    setWidths(columns.map(widthFor))
    setSel(null)
    setPicked(new Set())
    if (scroller.current) scroller.current.scrollTop = 0
    setScrollTop(0)
  }, [colKey]) // eslint-disable-line react-hooks/exhaustive-deps

  const colOrder = order || columns.map((_, i) => i)
  const colWidths = widths || columns.map(widthFor)
  const visibleCols = colOrder.filter((i) => !hidden.has(i))

  const filtered = useMemo(() => filterRows(rows, term), [rows, term])
  const view = useMemo(
    () => sortRows(filtered, sort.index, sort.dir, columns[sort.index]),
    [filtered, sort.index, sort.dir, columns],
  )

  // A place in the view means another row once the view is ordered or narrowed differently.
  useEffect(() => { setSel(null); setPicked(new Set()); setEditing(null) }, [term, sort.index, sort.dir, setSel])

  useEffect(() => {
    const el = scroller.current
    if (!el || typeof ResizeObserver === 'undefined') return undefined
    const ro = new ResizeObserver(() => setViewport(el.clientHeight || 520))
    ro.observe(el)
    setViewport(el.clientHeight || 520)
    return () => ro.disconnect()
  }, [mode])

  const first = Math.max(0, Math.floor(scrollTop / ROW_H) - OVERSCAN)
  const count = Math.ceil(viewport / ROW_H) + OVERSCAN * 2
  const last = Math.min(view.length, first + count)
  const slice = view.slice(first, last)

  // What the server ordered by is marked too, unless the rows here were ordered since.
  const ordered = sort.index === null && server && server.order ? { index: columns.findIndex((c) => c.name === server.order.name), dir: server.order.dir, server: true } : sort
  const toggleSort = (i) => {
    if (onServer) {
      const dir = ordered.server && ordered.index === i ? (ordered.dir === 'asc' ? 'desc' : null) : 'asc'
      server.onSort(i, dir)
      return
    }
    setSort((s) => {
      if (s.index !== i) return { index: i, dir: 'asc' }
      if (s.dir === 'asc') return { index: i, dir: 'desc' }
      return { index: null, dir: null } // a third click restores the database's order
    })
  }
  // The server's order and filter are not shown through one made here.
  const switchTo = (on) => { if (on) { setSort({ index: null, dir: null }); setTerm('') } server.onSwitch(on) }

  const setWidth = useCallback((i, w) => {
    setWidths((ws) => {
      const next = [...(ws || columns.map(widthFor))]
      next[i] = Math.max(MIN_W, w)
      return next
    })
  }, [columns])

  const move = useCallback((from, to) => {
    setOrder((o) => {
      const next = [...(o || columns.map((_, i) => i))]
      const at = next.indexOf(from)
      const target = next.indexOf(to)
      if (at < 0 || target < 0) return next
      next.splice(at, 1)
      next.splice(target, 0, from)
      return next
    })
  }, [columns])

  const pick = useCallback((n, e = {}) => {
    setPicked((cur) => {
      const next = new Set(cur)
      if (e.shiftKey && anchor.current !== null) {
        for (let i = Math.min(anchor.current, n); i <= Math.max(anchor.current, n); i += 1) next.add(i)
      } else if (next.has(n)) next.delete(n)
      else next.add(n)
      return next
    })
    if (!e.shiftKey) anchor.current = n
  }, [])

  // The range of cells selected: rows r0..r1 of the view, and columns as they are ordered.
  const range = useMemo(() => {
    if (!sel || sel.r2 === undefined || !view[sel.r]) return null
    const a = visibleCols.indexOf(sel.c)
    const b = visibleCols.indexOf(sel.c2)
    return { r0: Math.min(sel.r, sel.r2), r1: Math.min(view.length - 1, Math.max(sel.r, sel.r2)), cols: visibleCols.slice(Math.min(a, b), Math.max(a, b) + 1) }
  }, [sel, view, visibleCols.join()]) // eslint-disable-line react-hooks/exhaustive-deps
  const inRange = (r, i) => (range ? r >= range.r0 && r <= range.r1 && range.cols.includes(i) : !!sel && sel.r === r && sel.c === i)

  // What a copy or a download takes: the rows picked, else the range of cells, else what is shown.
  const taken = useMemo(() => {
    const some = picked.size ? [...picked].sort((a, b) => a - b).map((n) => view[n]).filter(Boolean) : range ? view.slice(range.r0, range.r1 + 1) : view
    const cols = !picked.size && range ? range.cols : visibleCols
    const n = `${fmtNumber(some.length)} ${some.length === 1 ? 'row' : 'rows'}`
    return {
      label: picked.size ? `${n} selected` : range ? `${n} by ${cols.length} columns selected` : `${n} shown`,
      ctx: () => ({
        engine, zone, table: table || 'table_name',
        columns: cols.map((i) => columns[i]), rows: some.map((r) => cols.map((i) => r[i])),
        at: Math.max(0, cols.indexOf(sel ? sel.c : cols[0])),
      }),
    }
  }, [picked, range, view, columns, engine, zone, table, sel, visibleCols.join()]) // eslint-disable-line react-hooks/exhaustive-deps
  const one = (n) => ({ engine, zone, columns: visibleCols.map((i) => columns[i]), rows: [visibleCols.map((i) => view[n][i])] })

  const copyCell = () => {
    if (!sel || !view[sel.r]) return
    if (range) copyText(range2text(range, view, columns, engine, zone))
    else copyText(clientText(view[sel.r][sel.c], columns[sel.c], engine, zone) ?? '')
  }
  const copyRow = () => sel && view[sel.r] && copyText(view[sel.r].map((v, i) => csvField(clientText(v, columns[i], engine, zone))).join('\t'))
  const openRecord = (r) => { setSel({ r, c: sel ? sel.c : visibleCols[0] }); setFocusRecords(true); onMode('records') }

  const cur = Math.min(sel ? sel.r : 0, Math.max(0, view.length - 1))
  const ctx = { columns, engine, stage, link, onReferences, onOpenValue, editing, setEditing, onEditDoc: stage && stage.kind === 'mongo' ? onEditRow : null }

  // Keyboard: arrows move the selection, Ctrl/Cmd+C copies it. The handler is bound
  // to the grid rather than the document so it never steals keys from the editor.
  const onKeyDown = (e) => {
    if (!sel || !view[sel.r]) return
    if (onMode && keyIs(e, 'record')) { e.preventDefault(); openRecord(sel.r); return }
    if (keyIs(e, 'cell')) {
      e.preventDefault()
      if (stage && cellState(ctx, view[sel.r], sel.c).canEdit) setEditing({ row: view[sel.r], i: sel.c })
      else if (onOpenValue) onOpenValue({ value: view[sel.r][sel.c], col: columns[sel.c], engine })
      return
    }
    if (e.key === 'Escape') { setPicked(new Set()); setSel({ r: sel.r, c: sel.c }); return }
    const vis = visibleCols
    const wider = keyIs(e, 'extend')
    const at = vis.indexOf(wider && range ? sel.c2 : sel.c)
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault()
      const r = Math.min(view.length - 1, Math.max(0, (wider && range ? sel.r2 : sel.r) + (e.key === 'ArrowDown' ? 1 : -1)))
      setSel({ r, c: wider && range ? sel.c2 : sel.c }, wider)
      if (scroller.current) {
        const top = r * ROW_H
        const el = scroller.current
        if (top < el.scrollTop) el.scrollTop = top
        else if (top + ROW_H > el.scrollTop + el.clientHeight - HEAD_H) el.scrollTop = top + ROW_H - el.clientHeight + HEAD_H
      }
    } else if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
      e.preventDefault()
      const j = Math.min(vis.length - 1, Math.max(0, at + (e.key === 'ArrowRight' ? 1 : -1)))
      setSel({ r: wider && range ? sel.r2 : sel.r, c: vis[j] }, wider)
    } else if (keyIs(e, 'copyRow')) { e.preventDefault(); copyRow() } else if (keyIs(e, 'copyCell')) { e.preventDefault(); copyCell() }
  }

  const totalW = NUM_COL_W + visibleCols.reduce((a, i) => a + colWidths[i], 0)

  if (!columns.length) {
    return <div className="flex h-full items-center justify-center p-8 text-sm text-muted">{emptyLabel}</div>
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <GridToolbar
        columns={columns} hidden={hidden} setHidden={setHidden} picker={picker} setPicker={setPicker} server={server} onServer={onServer} onSwitch={switchTo}
        term={term} setTerm={setTerm} shown={view.length} total={rows.length}
        truncated={truncated} rowLimit={rowLimit} mode={mode} onMode={onMode && ((m) => { setFocusRecords(m === 'records'); onMode(m) })}
        taken={taken} name={name} engine={engine} more={more} howMany={howMany} onExport={onExport} insertLabel={insertLabel}
        onInsertRow={editable ? onInsertRow : null} onPasteRows={editable ? onPasteRows : null}
        extra={footerExtra}
      />

      {mode === 'records' && view.length > 0 && (
        <RecordsView ctx={ctx} rows={view} cols={visibleCols} cur={cur} setCur={(r) => setSel({ r, c: sel ? sel.c : visibleCols[0] })}
          picked={picked} onPick={pick} focus={focusRecords} onLeave={() => onMode && onMode('grid')}
          onCopy={(n) => copyText(toVertical(one(n)))} />
      )}
      {mode === 'transposed' && view.length > 0 && <TransposedView ctx={ctx} rows={view} cols={visibleCols} picked={picked} cur={cur} zone={zone} onCopy={(n) => copyText(toVertical(one(n)))} />}

      {(mode === 'grid' || !view.length) && <div
        ref={scroller}
        tabIndex={0}
        onKeyDown={onKeyDown}
        onScroll={(e) => setScrollTop(e.currentTarget.scrollTop)}
        className="relative min-h-0 flex-1 overflow-auto outline-none focus:ring-1 focus:ring-primary/30"
      >
        <div style={{ width: totalW, minWidth: '100%' }}>
          <div className="sticky top-0 z-20 flex border-b bg-surface2" style={{ height: HEAD_H }}>
            <div className="shrink-0 border-r px-2 py-2 text-[11px] font-medium text-muted" style={{ width: NUM_COL_W }}>#</div>
            {visibleCols.map((i) => (
              <HeaderCell
                key={`${columns[i].name}-${i}`} col={columns[i]} index={i} width={colWidths[i]}
                sort={ordered} onSort={() => toggleSort(i)} engine={engine} onServer={onServer} whole={!truncated && !more} onWidth={(w) => setWidth(i, w)}
                onMove={move} onHide={() => setHidden((h) => new Set(h).add(i))}
              />
            ))}
          </div>

          <div style={{ height: first * ROW_H }} />
          {slice.map((row, k) => {
            const r = first + k
            return (
              <div
                key={r}
                className={`flex border-b border-border/40 text-[13px] ${stage && stage.change(row)?.text !== undefined ? 'bg-warning/10' : picked.has(r) ? 'bg-primary/10' : sel && sel.r === r ? 'bg-primary/5' : 'hover:bg-surface2/60'} ${
                  stage && stage.change(row)?.op === 'delete' ? 'text-danger line-through' : ''}`}
                style={{ height: ROW_H }}
              >
                <div className="shrink-0 cursor-pointer select-none border-r px-2 text-right text-[11px] leading-[28px] text-muted hover:text-fg" style={{ width: NUM_COL_W }}
                  onClick={(e) => pick(r, e)} onDoubleClick={() => onMode && openRecord(r)}
                  title={`Click to select the row, with Shift for several${onMode ? '. Double-click, or Space, to read it vertically' : ''}`}>
                  {r + 1}
                </div>
                {visibleCols.map((i) => (
                  <Cell
                    key={i} ctx={ctx} row={row} i={i} width={colWidths[i]} zone={zone}
                    selected={inRange(r, i)}
                    onSelect={(e) => { if (e.button === 0) setSel({ r, c: i }, e.shiftKey) }}
                    onDrag={(e) => { if (e.buttons === 1 && sel && (sel.r !== r || sel.c !== i || range)) setSel({ r, c: i }, true) }}
                    onMenu={(ev) => {
                      ev.preventDefault()
                      setSel({ r, c: i })
                      setMenu({ x: ev.clientX, y: ev.clientY, r, c: i })
                    }}
                  />
                ))}
              </div>
            )
          })}
          <div style={{ height: Math.max(0, (view.length - last) * ROW_H) }} />

          {view.length === 0 && (
            <div className="p-8 text-center text-sm text-muted">
              {rows.length ? 'Nothing in this result matches the filter.' : emptyLabel}
            </div>
          )}
        </div>
      </div>}
      {mode === 'grid' && range && <RangeStats range={range} view={view} columns={columns} />}

      {menu && view[menu.r] && (
        <CellMenu
          at={menu}
          value={view[menu.r][menu.c]}
          col={columns[menu.c]}
          row={view[menu.r]}
          engine={engine}
          editable={editable} stage={stage}
          link={link ? link(view[menu.r], menu.c) : null}
          onClose={() => setMenu(null)}
          onCopyCell={copyCell}
          onCopyRow={copyRow}
          onCopyVertical={() => copyText(toVertical(one(menu.r)))}
          onRecord={onMode ? () => openRecord(menu.r) : null}
          onEditCell={() => setEditing({ row: view[menu.r], i: menu.c })}
          canEditCell={!!stage && cellState(ctx, view[menu.r], menu.c).canEdit}
          onRemoveField={() => stage.removeField(view[menu.r], menu.c)}
          onReferences={onReferences} onSummary={onSummary ? () => onSummary(menu.c) : null}
          onSort={(dir) => setSort({ index: menu.c, dir })}
          onServerSort={onServerSort ? (dir) => onServerSort(menu.c, dir) : null}
          onFilterByValue={onFilterByValue}
          onOpenValue={onOpenValue}
          onEditRow={onEditRow}
        />
      )}
    </div>
  )
}

function range2text(range, view, columns, engine, zone) {
  return view.slice(range.r0, range.r1 + 1)
    .map((r) => range.cols.map((i) => csvField(clientText(r[i], columns[i], engine, zone))).join('\t')).join('\n')
}

function RangeStats({ range, view, columns }) {
  const s = useMemo(() => rangeStats(view.slice(range.r0, range.r1 + 1).flatMap((r) => range.cols.map((i) => ({ v: r[i], col: columns[i] })))), [range, view, columns])
  const n = (v) => Number(v.toPrecision(15)).toLocaleString('en', { maximumFractionDigits: 6 })
  return (
    <div className="flex shrink-0 gap-4 border-t bg-surface px-3 py-1 text-xs tabular-nums text-muted" role="status">
      <span>Cells {fmtNumber(s.count)}</span>
      {s.nulls > 0 && <span>NULL {fmtNumber(s.nulls)}</span>}
      {s.nums > 0 && <><span>Sum <b className="font-medium text-fg">{n(s.sum)}</b></span><span>Average <b className="font-medium text-fg">{n(s.avg)}</b></span></>}
    </div>
  )
}

// Menu is a button with a list under it. The list closes on a choice, a click elsewhere or Escape.
export function Menu({ label, title, children }) {
  const [open, setOpen] = useState(false)
  const box = useRef(null)
  useEffect(() => {
    if (!open) return undefined
    const away = (e) => { if (e.type === 'keydown' ? e.key === 'Escape' : !(box.current && box.current.contains(e.target))) setOpen(false) }
    addEventListener('mousedown', away)
    addEventListener('keydown', away)
    return () => { removeEventListener('mousedown', away); removeEventListener('keydown', away) }
  }, [open])
  return (
    <div ref={box} className="relative">
      <button aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen((o) => !o)} title={title}
        className="flex items-center gap-1 rounded-md border px-2 py-1 text-xs hover:bg-surface2">{label}<Icon.Chevron size={10} /></button>
      {open && (
        <div role="menu" onClick={() => setOpen(false)} className="absolute right-0 z-40 mt-1 w-60 rounded-lg border bg-surface p-1 shadow-lg">{children}</div>
      )}
    </div>
  )
}
const menuItem = 'block w-full rounded px-2 py-1 text-left text-xs hover:bg-surface2'

function GridToolbar({
  columns, hidden, setHidden, picker, setPicker, term, setTerm, shown, total,
  truncated, rowLimit, mode, onMode, server, onServer, onSwitch, taken, name, engine, more, howMany, onExport, onInsertRow, insertLabel, onPasteRows, extra,
}) {
  const [copied, setCopied] = useState('')
  const sqlish = engine === 'mysql' || engine === 'postgres' || engine === 'clickhouse'
  const copy = async (f) => {
    setCopied(await copyText(f.make(taken.ctx())) ? 'Copied' : 'Could not copy')
    setTimeout(() => setCopied(''), 1500)
  }
  const save = (f) => download(`${name}.${f.ext}`, f.make(taken.ctx()), f.mime)
  return (
    <div className="flex flex-wrap items-center gap-2 border-b bg-surface px-2 py-1.5">
      {onMode && <RowsSwitch mode={mode} onMode={onMode} />}
      <div className="flex items-center gap-1">
        <div className="relative flex items-center">
          <Icon.Search size={13} className="pointer-events-none absolute left-2 text-muted" />
          {onServer ? <ServerFilter key={server.term || ''} term={server.term || ''} onFilter={server.onFilter} /> : (
            <input aria-label="Filter the rows here"
              value={term}
              onChange={(e) => setTerm(e.target.value)}
              placeholder="Filter the rows here"
              className={FILTER_BOX}
            />
          )}
        </div>
        {server && <WhichRows server={server} onServer={onServer} onSwitch={onSwitch} />}
      </div>
      <span className="text-xs tabular-nums text-muted">
        {shown === total ? `${fmtNumber(total)} ${total === 1 ? 'row' : 'rows'}` : `${fmtNumber(shown)} of ${fmtNumber(total)} rows`}
      </span>
      {truncated && !more && <Badge tone="warning">capped at {fmtNumber(rowLimit || total)} rows, there are more</Badge>}
      {more && (
        <button onClick={more.onClick} disabled={more.busy} title={more.title}
          className="rounded-md border border-warning/50 px-2 py-1 text-xs text-warning hover:bg-warning/10 disabled:opacity-50">{more.busy ? 'Reading…' : more.label}</button>
      )}
      {howMany}
      <div className="flex-1" />
      {extra}
      <ZoneSwitch columns={columns} engine={engine} />
      {onInsertRow && (
        <button onClick={onInsertRow} className="rounded-md border px-2 py-1 text-xs hover:bg-surface2" title="Add one. It is staged with the other changes.">
          <Icon.Plus size={12} className="inline" /> {insertLabel}
        </button>
      )}
      {onPasteRows && (
        <button onClick={onPasteRows} className="rounded-md border px-2 py-1 text-xs hover:bg-surface2" title="Add rows copied from a spreadsheet">Paste rows</button>
      )}
      <div className="relative">
        <button
          onClick={() => setPicker((v) => !v)}
          className="rounded-md border px-2 py-1 text-xs hover:bg-surface2"
          title="Show or hide columns"
        >
          Columns{hidden.size ? ` (${columns.length - hidden.size}/${columns.length})` : ''}
        </button>
        {picker && (
          <div className="absolute right-0 z-40 mt-1 max-h-72 w-56 overflow-auto rounded-lg border bg-surface p-1.5 shadow-lg">
            <div className="flex gap-1 border-b pb-1.5">
              <button className="flex-1 rounded px-1.5 py-1 text-xs hover:bg-surface2" onClick={() => setHidden(new Set())}>All</button>
              <button className="flex-1 rounded px-1.5 py-1 text-xs hover:bg-surface2" onClick={() => setHidden(new Set(columns.map((_, i) => i).slice(1)))}>None</button>
            </div>
            {columns.map((c, i) => (
              <label key={i} className="flex cursor-pointer items-center gap-2 rounded px-1.5 py-1 text-xs hover:bg-surface2">
                <input
                  type="checkbox"
                  checked={!hidden.has(i)}
                  onChange={() => setHidden((h) => {
                    const n = new Set(h)
                    if (n.has(i)) n.delete(i); else n.add(i)
                    return n
                  })}
                />
                <span className="truncate">{c.name}</span>
                <span className="ml-auto shrink-0 text-[10px] text-muted">{c.databaseType || c.semanticType}</span>
              </label>
            ))}
          </div>
        )}
      </div>
      <Menu label={copied || 'Copy'} title="Copy these rows">
        <div className="px-2 py-1 text-[11px] text-muted">{taken.label}</div>
        {FORMATS.filter((f) => sqlish || !f.sql).map((f) => (
          <button key={f.id} role="menuitem" className={menuItem} onClick={() => copy(f)}>{f.label}</button>
        ))}
      </Menu>
      <Menu label="Download" title="Download these rows as a file">
        <div className="px-2 py-1 text-[11px] text-muted">{taken.label}</div>
        {FORMATS.filter((f) => f.ext && (sqlish || !f.sql)).map((f) => (
          <button key={f.id} role="menuitem" className={menuItem} onClick={() => save(f)}>{f.label}</button>
        ))}
        {onExport && (
          <div className="mt-1 border-t pt-1">
            <button role="menuitem" className={menuItem} onClick={onExport} title="Streamed by the server, however many rows there are">Every row, past the limit…</button>
          </div>
        )}
      </Menu>
    </div>
  )
}

const FILTER_BOX = 'ui-input w-44 rounded-md border bg-bg py-1 pl-7 pr-2 text-xs outline-none focus:border-primary'

// ServerFilter is the filter box when the server does it: the statement runs again, so it waits for
// Enter.
function ServerFilter({ term, onFilter }) {
  const [v, setV] = useState(term)
  const keep = () => { if (v.trim() !== term) onFilter(v.trim()) }
  return (
    <input aria-label="Filter on the server. Enter runs the statement again." value={v} onChange={(e) => setV(e.target.value)} placeholder="Filter on the server"
      title="Rows with this text in any column. Enter runs the statement again; empty takes the filter away."
      onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); keep() } }}
      className={`${FILTER_BOX} ${v.trim() !== term ? 'border-warning/60' : ''}`} />
  )
}

// WhichRows: what the filter box and a click on a header act on.
export function WhichRows({ server, onServer, onSwitch }) {
  const [told, setTold] = useState(false)
  const pick = (on) => { if (on && server.why) { setTold(true); return } setTold(false); if (on !== onServer) onSwitch(on) }
  const cls = (on) => `px-2 py-1 ${on ? 'bg-surface2 font-medium text-fg' : 'text-muted hover:bg-surface2'}`
  return (
    <>
      <div className="inline-flex overflow-hidden rounded-md border text-xs" role="group" aria-label="What the filter and the header's sort act on">
        <button type="button" aria-pressed={!onServer} onClick={() => pick(false)} className={cls(!onServer)} title="The filter and a click on a header act on the rows fetched. Nothing is run.">The rows here</button>
        <button type="button" aria-pressed={onServer} aria-disabled={!!server.why} onClick={() => pick(true)} className={`border-l ${cls(onServer)} ${server.why ? 'cursor-not-allowed opacity-50' : ''}`}
          title={server.why || 'The filter and a click on a header rewrite the statement and run it again, over every row it returns.'}>On the server</button>
      </div>
      {server.why && (told || server.on) && <span role="status" className="text-[11px] text-muted">{server.why}</span>}
    </>
  )
}

function HeaderCell({ col, index, width, sort, onSort, onWidth, onMove, onHide, engine, onServer, whole }) {
  const dragging = useRef(null)
  const active = sort.index === index
  const acts = onServer ? 'Click to sort on the server: the statement runs again.' : whole ? 'Click to sort the rows here.' : 'Click to sort the rows here. There are more on the server.'
  const start = (e) => {
    e.preventDefault()
    e.stopPropagation()
    dragging.current = { x: e.clientX, w: width }
    const onMove2 = (ev) => onWidth(dragging.current.w + (ev.clientX - dragging.current.x))
    const onUp = () => {
      removeEventListener('mousemove', onMove2)
      removeEventListener('mouseup', onUp)
    }
    addEventListener('mousemove', onMove2)
    addEventListener('mouseup', onUp)
  }
  return (
    <div
      className="group relative flex shrink-0 items-center gap-1 border-r px-2 text-xs font-medium"
      style={{ width }}
      draggable
      onDragStart={(e) => e.dataTransfer.setData('text/dbx-col', String(index))}
      onDragOver={(e) => e.preventDefault()}
      onDrop={(e) => {
        e.preventDefault()
        const from = Number(e.dataTransfer.getData('text/dbx-col'))
        if (!Number.isNaN(from) && from !== index) onMove(from, index)
      }}
      title={`${col.name}${col.databaseType ? ` · ${col.databaseType}` : ''}\n${acts}`}
    >
      <button onClick={onSort} aria-label={`${col.name}. ${active ? `Sorted ${sort.dir === 'asc' ? 'ascending' : 'descending'}${sort.server ? ' by the server' : ' here'}. ` : ''}${acts}`} className="flex min-w-0 flex-1 items-center gap-1 text-left">
        <span className="truncate"><ColName col={col} engine={engine} /></span>
        {active && <span aria-hidden="true" className="shrink-0 text-primary">{sort.dir === 'asc' ? '▲' : '▼'}</span>}
      </button>
      {/* The database's own type, always on screen. It is the thing you open a client
          to see, and hiding it behind a hover would be hiding the answer. */}
      <span className="shrink-0 text-[10px] font-normal lowercase text-muted">{col.databaseType || col.semanticType}</span>
      <button
        onClick={onHide}
        className="hidden shrink-0 text-muted hover:text-danger group-hover:block"
        title="Hide this column"
      >
        <Icon.Close size={11} />
      </button>
      <span
        onMouseDown={start}
        className="absolute right-0 top-0 h-full w-1.5 cursor-col-resize hover:bg-primary/40"
      />
    </div>
  )
}

function Cell({ ctx, row, i, width, zone, selected, onSelect, onDrag, onMenu }) {
  const s = cellState(ctx, row, i)
  if (s.editing) {
    return (
      <div className="relative shrink-0" style={{ width }}>
        <CellEditor ctx={ctx} row={row} i={i} zone={zone} className="absolute left-0 top-0 z-30 w-full min-w-[220px] bg-surface" />
      </div>
    )
  }
  return (
    <div
      onMouseDown={onSelect}
      onMouseEnter={onDrag}
      onContextMenu={onMenu}
      onDoubleClick={() => { if (s.canEdit) ctx.setEditing({ row, i }) }}
      className={`flex shrink-0 items-center gap-1 border-r px-2 leading-[28px] ${isNumericCol(s.col) ? 'justify-end text-right tabular-nums' : ''} ${
        selected ? 'bg-primary/15 ring-1 ring-inset ring-primary/50' : s.edited ? 'bg-warning/20' : ''
      }`}
      style={{ width }}
      title={s.edited ? `Was ${clientText(row[i], s.col, ctx.engine, zone) ?? 'NULL'}` : cellTitle(row[i], s.col, ctx.engine, zone)}
    >
      <span className="select-none truncate"><CellBody value={s.value} col={s.shownCol} engine={ctx.engine} /></span>
      {s.link && <LinkButton link={s.link} />}
    </div>
  )
}

function CellMenu({
  at, value, col, row, engine, editable, stage, link, onClose, onCopyCell, onCopyRow, onCopyVertical,
  onRecord, onReferences, onSummary, onSort, onServerSort, onFilterByValue, onOpenValue, onEditRow, onEditCell, canEditCell, onRemoveField,
}) {
  useEffect(() => {
    const close = () => onClose()
    addEventListener('mousedown', close)
    addEventListener('keydown', close)
    return () => {
      removeEventListener('mousedown', close)
      removeEventListener('keydown', close)
    }
  }, [onClose])
  const item = (label, fn, tone = '') => (
    <button
      onMouseDown={(e) => { e.stopPropagation(); fn(); onClose() }}
      className={`block w-full rounded px-2 py-1 text-left text-xs hover:bg-surface2 ${tone}`}
    >
      {label}
    </button>
  )
  const json = looksJson(value, col)
  return (
    <div
      className="fixed z-50 w-56 overflow-auto rounded-lg border bg-surface p-1 shadow-xl"
      style={{ left: Math.min(at.x, (typeof window !== 'undefined' ? window.innerWidth : 1200) - 220),
        // Opened upwards in the lower half, so the last entries stay on the screen.
        ...(typeof window !== 'undefined' && at.y > window.innerHeight / 2 ? { bottom: window.innerHeight - at.y, maxHeight: at.y - 8 } : { top: at.y, maxHeight: `calc(100vh - ${at.y + 8}px)` }) }}
      onMouseDown={(e) => e.stopPropagation()}
    >
      <div className="truncate px-2 py-1 text-[10px] uppercase tracking-wide text-muted">{col ? col.name : 'cell'}</div>
      {item('Copy cell', onCopyCell)}
      {item('Copy row (TSV)', onCopyRow)}
      {item('Copy row vertically', onCopyVertical)}
      {item('Copy column name', () => copyText(col ? col.name : ''))}
      <div className="my-1 border-t" />
      {onRecord && item('Read this row vertically', onRecord)}
      {link && item(link.title, link.go)}
      {onReferences && item('Referenced by…', () => onReferences(row))}
      {item('View full value', () => onOpenValue && onOpenValue({ value, col, engine }))}
      {json && item('View as JSON', () => onOpenValue && onOpenValue({ value, col, engine, json: true }))}
      <div className="my-1 border-t" />
      {item('Sort these rows, ascending', () => onSort('asc'))}
      {item('Sort these rows, descending', () => onSort('desc'))}
      {onServerSort && item('Sort on the server, ascending', () => onServerSort('asc'))}
      {onServerSort && item('Sort on the server, descending', () => onServerSort('desc'))}
      {onFilterByValue && item('Only rows with this value', () => onFilterByValue({ col, value }))}
      {onSummary && item('Summarise this column', onSummary)}
      {editable && stage && stage.key(row) && (
        <>
          <div className="my-1 border-t" />
          {canEditCell && item('Edit this cell', onEditCell)}
          {canEditCell && stage.removeField && item('Remove this field', () => onRemoveField())}
          {onEditRow && item(stage.kind === 'mongo' ? 'Edit the document…' : 'Edit row…', () => onEditRow(row))}
          {stage.remove && (stage.change(row)?.op === 'delete' ? item('Keep this row', () => stage.remove(row)) : item('Delete row', () => stage.remove(row), 'text-danger'))}
        </>
      )}
    </div>
  )
}

// ValueViewer is the "this cell is bigger than a cell" panel: the whole value, JSON
// pretty-printed when it is JSON, and a copy button — because the reason to open a
// long value is usually to take it somewhere else.
export function ValueViewer({ open, onClose }) {
  const [copied, setCopied] = useState(false)
  const zone = useZone()
  if (!open) return null
  const { value, col, json, engine } = open
  const text = isNull(value) ? 'NULL' : engine ? clientText(value, col, engine, zone) : cellText(value)
  const geometry = isGeometry(col) ? readGeometry(value) : null
  const shown = json ? prettyJson(text) : text
  const n = cellNumber(value)
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div
        className="flex max-h-[80vh] w-full max-w-3xl flex-col rounded-xl border bg-surface shadow-2xl"
        onMouseDown={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between gap-3 border-b px-4 py-2.5">
          <div className="min-w-0">
            <div className="truncate text-sm font-semibold">{col ? col.name : 'Value'}</div>
            <div className="text-xs text-muted">
              {col && col.databaseType ? `${col.databaseType} · ` : ''}
              {isNull(value) ? 'NULL' : `${text.length} characters`}
              {n !== null && !isNull(value) ? ` · numeric ${n}` : ''}
            </div>
          </div>
          <div className="flex items-center gap-2">
            <Button size="sm" variant="subtle" onClick={async () => { setCopied(await copyText(text)); setTimeout(() => setCopied(false), 1500) }}>
              <Icon.Copy size={13} /> {copied ? 'Copied' : 'Copy'}
            </Button>
            <Button aria-label="Close" size="sm" variant="ghost" onClick={onClose}><Icon.Close size={14} /></Button>
          </div>
        </div>
        <pre className="min-h-0 flex-1 overflow-auto whitespace-pre-wrap break-words p-4 font-mono text-xs leading-relaxed">
          {geometry && <span className="mb-3 flex items-center gap-3"><GeometryDrawing g={geometry} />{geometry.text}{geometry.srid ? ` (SRID ${geometry.srid})` : ''}</span>}
          {isBinary(value) ? `${value.len} bytes\nbase64: ${value.b64}` : shown}
        </pre>
      </div>
    </div>
  )
}

export default DbxGrid
