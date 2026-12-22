// The parts a value is drawn with, shared by the grid, Records and Transposed so that a value
// reads, links and edits the same in all three.
import { useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { Icon } from '../Icons.jsx'
import { CELL_MAX, NULL_MARK, cellDisplay, isBinary, isNull, looksJson } from '../../lib/dbxApi.js'
import { clientText, hasZone, isGeometry, readGeometry, unitHint } from '../../lib/dbxText.js'
import { FILE_MAX, binaryOf, bitsText, hexText, isRemoved, isWKT, parseBits, parseHex, parseWKT } from '../../lib/dbxEdit.js'
import { extOf } from '../../lib/dbxMongoShape.js'
import { timeZoneMode } from '../../lib/time.js'
import { JsonNode } from './JsonTree.jsx'

// The zone times are shown in, one for the whole Explorer and kept in the browser. Until somebody
// has switched it, it is the app's own setting.
const ZONE_KEY = 'dbcanvas-dbx-zone'
const known = (z) => (z === 'utc' || z === 'local' ? z : '')
let zone = null
const subs = new Set()
const zoneNow = () => {
  if (zone === null) { try { zone = known(localStorage.getItem(ZONE_KEY)) } catch { zone = '' } }
  return zone || timeZoneMode()
}
export const useZone = () => useSyncExternalStore((f) => { subs.add(f); return () => subs.delete(f) }, zoneNow, zoneNow)
export const setZone = (z) => {
  zone = known(z)
  try { localStorage.setItem(ZONE_KEY, zone) } catch { /* not kept */ }
  for (const f of subs) f()
}
const HERE = (() => { try { return Intl.DateTimeFormat().resolvedOptions().timeZone || '' } catch { return '' } })()
export const zoneName = (z) => (z === 'utc' ? 'UTC' : HERE || 'this browser')
// zoneOf is the zone a column's times are shown in, '' where they are only what was stored.
export const zoneOf = (col, engine, z) => (hasZone(col, engine) ? zoneName(z) : '')
// ColName is a column's name as every view heads it: with the zone where its values are moments.
export function ColName({ col, engine }) {
  const at = zoneOf(col, engine, useZone())
  return <>{col.name}{at && <span className="font-normal text-muted">, {at}</span>}</>
}

// boolOf reads a boolean in any of the ways the engines send one, BIT(1)'s single byte included.
const boolOf = (v) => (isBinary(v) ? (v.len === 1 && (v.hex === '01' || v.hex === '00') ? v.hex === '01' : null)
  : v === true || v === 1 || v === '1' || v === 'true' || v === 't')

// CellBody is a value on one line.
export function CellBody({ value, col, engine }) {
  const z = useZone()
  if (isNull(value)) return <span className="italic text-muted/70" title="NULL">{NULL_MARK}</span>
  if (col && col.semanticType === 'boolean' && boolOf(value) !== null) {
    const on = boolOf(value)
    return <span className={on ? 'text-success' : 'text-muted'}>{on ? '✓ true' : '✗ false'}</span>
  }
  if (isRemoved(value)) return <span className="italic text-danger">field removed</span>
  if (isBinary(value)) {
    const g = isGeometry(col) ? readGeometry(value) : null
    return g ? <span>{g.text.slice(0, CELL_MAX)}</span> : <span className="text-accent" title={`${value.len} bytes`}>{cellDisplay(value)}</span>
  }
  const s = clientText(value, col, engine, z)
  return s.length > CELL_MAX ? `${s.slice(0, CELL_MAX)}…` : s
}

// cellTitle is what a cell says on hover: the whole value, and its size or duration in words.
export function cellTitle(value, col, engine, z) {
  if (isNull(value)) return 'NULL'
  const hint = unitHint(col, value)
  return `${(clientText(value, col, engine, z) || '').slice(0, 2000)}${hint ? ` (${hint})` : ''}`
}

const LONG = 3000

// WideValue is a value with room: wrapped, JSON as a tree, a geometry as its text and a drawing.
export function WideValue({ value, col, engine }) {
  const z = useZone()
  const [all, setAll] = useState(false)
  if (isNull(value) || (col && col.semanticType === 'boolean')) return <CellBody value={value} col={col} engine={engine} />
  const g = isGeometry(col) ? readGeometry(value) : null
  if (g) return <span className="flex flex-wrap items-center gap-3"><span className="break-all">{g.text}{g.srid ? <span className="text-muted"> SRID {g.srid}</span> : null}</span><GeometryDrawing g={g} /></span>
  if (isBinary(value)) return <CellBody value={value} col={col} engine={engine} />
  if (isRemoved(value)) return <CellBody value={value} col={col} engine={engine} />
  const text = clientText(value, col, engine, z)
  if (text.length < 200000 && !extOf(value) && looksJson(value, col) && /^\s*[[{]/.test(text)) {
    try { return <JsonNode value={typeof value === 'string' ? JSON.parse(value) : value} name={null} depth={0} /> } catch { /* shown as text */ }
  }
  const hint = unitHint(col, value)
  return (
    <span className="whitespace-pre-wrap break-words">
      {all ? text : text.slice(0, LONG)}
      {text === '' && <span className="italic text-muted/70">empty text</span>}
      {hint && <span className="ml-2 text-muted">{hint}</span>}
      {!all && text.length > LONG && (
        <button onClick={() => setAll(true)} className="ml-1 text-primary hover:underline">… show all {text.length.toLocaleString('en')} characters</button>
      )}
    </span>
  )
}

// GeometryDrawing is the shape alone, to scale with itself: no map, no axis.
export function GeometryDrawing({ g }) {
  const pts = g.lines.flatMap((l) => l.pts)
  if (!pts.length) return null
  const xs = pts.map((p) => p[0])
  const ys = pts.map((p) => p[1])
  const lo = (a) => a.reduce((m, v) => Math.min(m, v), Infinity)
  const hi = (a) => a.reduce((m, v) => Math.max(m, v), -Infinity)
  const x0 = lo(xs)
  const y0 = lo(ys)
  const size = Math.max(hi(xs) - x0, hi(ys) - y0) || 1
  const at = (p) => [4 + ((p[0] - x0) / size) * 56, 60 - ((p[1] - y0) / size) * 56]
  const path = (l) => l.pts.map((p, i) => `${i ? 'L' : 'M'}${at(p).map((n) => n.toFixed(1)).join(' ')}`).join('') + (l.kind === 'ring' ? 'Z' : '')
  return (
    <svg width="64" height="64" viewBox="0 0 64 64" className="shrink-0 rounded border bg-bg text-primary" role="img" aria-label="The shape, to scale with itself">
      <path d={g.lines.filter((l) => l.kind === 'ring').map(path).join('')} fill="currentColor" fillOpacity=".15" fillRule="evenodd" stroke="currentColor" />
      <path d={g.lines.filter((l) => l.kind === 'line').map(path).join('')} fill="none" stroke="currentColor" />
      {g.lines.filter((l) => l.kind === 'point').map((l, i) => { const [x, y] = at(l.pts[0]); return <circle key={i} cx={x} cy={y} r="3" fill="currentColor" /> })}
    </svg>
  )
}

// CellEdit is a cell being typed in. Enter keeps the text, Escape leaves the cell as it was, and
// NULL is a button, because in a text box it cannot be told from the word or from nothing.
export function CellEdit({ text, nullable, onSave, onCancel, className = '' }) {
  const [v, setV] = useState(text ?? '')
  const ref = useRef(null)
  const done = useRef(false)
  useEffect(() => { if (ref.current) { ref.current.focus(); ref.current.select() } }, [])
  const end = (fn, ...a) => { if (!done.current) { done.current = true; fn(...a) } }
  const lines = Math.min(8, (v.match(/\n/g) || []).length + 1 + (v.length > 80 ? 2 : 0))
  return (
    <span className={`flex items-start gap-1 ${className}`} onMouseDown={(e) => e.stopPropagation()} onDoubleClick={(e) => e.stopPropagation()}>
      <textarea ref={ref} aria-label="New value" rows={lines} value={v} spellCheck={false}
        onChange={(e) => setV(e.target.value)}
        onBlur={() => (v === (text ?? '') ? end(onCancel) : end(onSave, v))}
        onKeyDown={(e) => {
          e.stopPropagation()
          if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); end(onSave, v) }
          if (e.key === 'Escape') { e.preventDefault(); end(onCancel) }
        }}
        className="min-w-0 flex-1 resize-none rounded border border-primary bg-bg px-1.5 py-0.5 font-mono text-xs leading-5 text-fg outline-none" />
      {nullable && (
        <button onMouseDown={(e) => { e.preventDefault(); end(onSave, null) }} title="Write NULL"
          className="shrink-0 rounded border bg-surface px-1.5 py-0.5 text-[10px] leading-5 text-muted hover:bg-surface2">NULL</button>
      )}
    </span>
  )
}

// OddEdit is a cell that is not text being typed in: bytes as hex or from a file, bits as 0 and 1,
// a shape as its text. What was typed is kept only when it reads; until then the reason is shown.
export function OddEdit({ kind, value, type, col, nullable, onSave, onCancel, className = '' }) {
  const shape = kind === 'wkt' ? (isWKT(value) ? value : isNull(value) ? null : readGeometry(value)) : null
  const first = kind === 'hex' ? hexText(value) : kind === 'bits' ? bitsText(value, type) : (shape && shape.text) || ''
  const [v, setV] = useState(first)
  const [srid, setSrid] = useState(String((shape && shape.srid) || ''))
  const [err, setErr] = useState('')
  const ref = useRef(null)
  const file = useRef(null)
  useEffect(() => { if (ref.current) { ref.current.focus(); ref.current.select() } }, [])
  const keep = () => {
    if (v === first && srid === String((shape && shape.srid) || '')) { onCancel(); return }
    const r = kind === 'hex' ? parseHex(v) : kind === 'bits' ? parseBits(v, type) : parseWKT(v, srid)
    if (!r.error) { onSave(r.value); return }
    setErr(r.error)
    if (ref.current) ref.current.focus()
  }
  const load = async (f) => {
    if (!f) return
    if (f.size > FILE_MAX) { setErr(`The file has ${Math.ceil(f.size / (1 << 20))} MB, and a cell takes up to ${FILE_MAX >> 20} MB here.`); return }
    onSave(binaryOf(new Uint8Array(await f.arrayBuffer())))
  }
  const small = 'shrink-0 rounded border bg-surface px-1.5 py-0.5 text-[10px] leading-5 hover:bg-surface2'
  const keys = (e) => {
    e.stopPropagation()
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); keep() }
    if (e.key === 'Escape') { e.preventDefault(); onCancel() }
  }
  return (
    <span className={`block whitespace-normal rounded border border-primary bg-surface p-1 text-left shadow-lg ${className}`} onMouseDown={(e) => e.stopPropagation()} onDoubleClick={(e) => e.stopPropagation()}>
      <textarea ref={ref} aria-label={{ hex: `Bytes of ${col.name}, in hexadecimal`, bits: `Bits of ${col.name}`, wkt: `${col.name} as text` }[kind]} rows={kind === 'bits' ? 1 : Math.min(8, Math.ceil(v.length / 40) + 1)} value={v} spellCheck={false}
        onChange={(e) => { setV(e.target.value); setErr('') }} onKeyDown={keys}
        className="block w-full resize-none rounded border bg-bg px-1.5 py-0.5 font-mono text-xs leading-5 text-fg outline-none" />
      <span className="mt-1 flex flex-wrap items-center gap-1">
        {kind === 'wkt' && <label className="flex items-center gap-1 text-[10px] text-muted">SRID <input value={srid} onChange={(e) => { setSrid(e.target.value); setErr('') }} onKeyDown={keys} className="w-14 rounded border bg-bg px-1 text-xs text-fg outline-none" /></label>}
        {kind === 'hex' && (
          <>
            <button type="button" className={small} onClick={() => file.current && file.current.click()} title={`Take the bytes of a file, up to ${FILE_MAX >> 20} MB`}>File…</button>
            <input ref={file} type="file" aria-label={`A file for ${col.name}`} className="hidden" onChange={(e) => load(e.target.files && e.target.files[0])} />
          </>
        )}
        <span className="flex-1" />
        {nullable && <button type="button" className={small} onClick={() => onSave(null)}>NULL</button>}
        <button type="button" className={small} onClick={onCancel}>Cancel</button>
        <button type="button" className={`${small} border-primary text-primary`} onClick={keep}>Keep</button>
      </span>
      {err && <span role="alert" className="mt-1 block text-[11px] text-danger">{err}</span>}
    </span>
  )
}

// CellEditor is the editor a cell needs.
export function CellEditor({ ctx, row, i, zone, className }) {
  const s = cellState(ctx, row, i)
  const kind = ctx.stage.editKind ? ctx.stage.editKind(i, row) : 'text'
  const done = { onCancel: () => ctx.setEditing(null), onSave: (t) => { ctx.stage.edit(row, i, t); ctx.setEditing(null) } }
  if (kind !== 'text') return <OddEdit kind={kind} value={s.value} type={ctx.stage.type(i)} col={s.col} nullable={ctx.stage.nullable(i)} className={className} {...done} />
  return <CellEdit text={editText(ctx, row, i, zone)} nullable={ctx.stage.nullable(i)} className={className} {...done} />
}

// useCell is everything a cell can do, worked out once for every view: `ctx` is what the grid
// passes down ({columns, engine, stage, link, editing, setEditing}).
export function cellState(ctx, row, i) {
  const col = ctx.columns[i]
  const change = ctx.stage ? ctx.stage.change(row) : null
  const edited = !!(change && change.op === 'update' && col.name in change.values)
  return {
    col, change, edited,
    value: edited ? change.values[col.name] : row[i],
    // Text just typed is shown as typed, not read again as the column's type.
    shownCol: edited && !(change.values[col.name] && change.values[col.name].__dbx) ? { name: col.name, semanticType: 'string' } : col,
    link: !edited && ctx.link ? ctx.link(row, i) : null,
    canEdit: !!(ctx.stage && ctx.stage.canEdit(i, row) && !(change && change.op === 'delete')),
    editing: !!ctx.editing && ctx.editing.row === row && ctx.editing.i === i,
  }
}

export function editText(ctx, row, i, z) {
  const s = cellState(ctx, row, i)
  if (s.edited) return isRemoved(s.value) ? '' : s.value
  // MySQL reads a time in the session's zone, so it is typed as it was written; MongoDB's in UTC.
  return clientText(row[i], s.col, ctx.engine, ctx.engine === 'postgres' ? z : undefined)
}

// WideCell is one value of a record: the value with room, its link, and its editor.
export function WideCell({ ctx, row, i, className = '' }) {
  const z = useZone()
  const s = cellState(ctx, row, i)
  if (s.editing) {
    return <CellEditor ctx={ctx} row={row} i={i} zone={z} className="my-0.5" />
  }
  return (
    <div className={`group/cell flex min-w-0 items-start gap-1.5 rounded px-1 ${s.edited ? 'bg-warning/20' : ctx.marked && ctx.marked(row, i) ? 'bg-warning/15' : ''} ${className}`}
      title={s.edited ? `Was ${clientText(row[i], s.col, ctx.engine, z) ?? 'NULL'}` : undefined}
      onDoubleClick={() => s.canEdit && ctx.setEditing({ row, i })}>
      <div className="min-w-0"><WideValue value={s.value} col={s.shownCol} engine={ctx.engine} /></div>
      {s.link && <LinkButton link={s.link} />}
      {s.canEdit && (
        <button onClick={() => ctx.setEditing({ row, i })} aria-label={`Edit ${s.col.name}`} title="Edit (double-click)"
          className="shrink-0 text-muted opacity-0 hover:text-fg focus:opacity-100 group-hover/cell:opacity-100"><Icon.Pencil size={11} /></button>
      )}
      {ctx.onOpenValue && !isNull(s.value) && !isRemoved(s.value) && (
        <button onClick={() => ctx.onOpenValue({ value: s.value, col: s.shownCol, engine: ctx.engine })} aria-label={`View ${s.col.name} whole`} title="View the whole value"
          className="shrink-0 text-muted opacity-0 hover:text-fg focus:opacity-100 group-hover/cell:opacity-100"><Icon.Maximize size={11} /></button>
      )}
    </div>
  )
}

export function LinkButton({ link }) {
  return (
    <button onMouseDown={(e) => e.stopPropagation()} onClick={(e) => { e.stopPropagation(); link.go() }}
      title={link.title} aria-label={link.title} className="shrink-0 text-primary hover:opacity-70">
      <Icon.Link size={11} />
    </button>
  )
}

export function ZoneSwitch({ columns, engine }) {
  const z = useZone()
  if (!columns.some((c) => hasZone(c, engine))) return null
  return (
    <button onClick={() => setZone(z === 'utc' ? 'local' : 'utc')} className="rounded-md border px-2 py-1 text-xs hover:bg-surface2"
      title={`Times are shown in ${z === 'utc' ? 'UTC' : `this browser\u2019s zone, ${zoneName(z)}`}, in every tab and page of the Explorer. Click for ${z === 'utc' ? zoneName('local') : 'UTC'}. It goes for columns that hold a moment (timestamptz, MySQL\u2019s TIMESTAMP, MongoDB\u2019s dates), which say the zone beside their name. Other times are shown as the server stored them.`}>
      Times: {zoneName(z)}
    </button>
  )
}
