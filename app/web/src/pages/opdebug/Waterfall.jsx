import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { OPD_GROUPS, opdColor, opdPan, opdTicks, opdUs, opdWaterfall, opdZoom, opdZoomTo } from '../../lib/opdPass.js'

// Waterfall: the steps of a pass with their calls under them, on one scale. Props: { pass, selected,
// onSelect(row), view, onView, gaps, onGaps, reveal } ; view is { from, to } in µs or null for the whole pass.
// Arrow keys walk the rows, Left and Right close and open a step, + and - zoom, 0 shows the whole pass.

const COLS = 'grid grid-cols-[minmax(10rem,2fr)_minmax(0,3fr)_4.5rem] gap-3'
const MOST = 400
const HATCH = 'repeating-linear-gradient(135deg, var(--muted) 0 1px, transparent 1px 5px)'
const tool = 'rounded-md border px-1.5 py-1 text-xs text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40'

export function Legend({ groups }) {
  return (
    <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted">
      {Object.entries(OPD_GROUPS).filter(([id]) => groups.has(id)).map(([id, g]) => (
        <span key={id} className="inline-flex items-center gap-1.5"><span aria-hidden="true" className="h-1.5 w-3 rounded-full" style={{ background: g.color }} />{g.word}</span>
      ))}
      {groups.has('gap') && <span className="inline-flex items-center gap-1.5"><span aria-hidden="true" className="h-2 w-3 rounded-sm border" style={{ background: HATCH }} />between markers</span>}
    </span>
  )
}

// Bar is one row's place on the scale.
export function Bar({ row, faded }) {
  if (!row) return <span className="block h-2 text-center text-[10px] leading-[8px] text-muted">not in this pass</span>
  const gap = row.type === 'gap'
  return (
    <span aria-hidden="true" className="relative block h-2 rounded-full bg-surface2">
      {row.out
        ? <span className="absolute top-[-4px] text-[10px] leading-4 text-muted" style={row.out === 'before' ? { left: 0 } : { right: 0 }}>{row.out === 'before' ? '◂' : '▸'}</span>
        : <span className={`absolute inset-y-0 rounded-full ${gap ? 'border' : ''}`} style={{ left: `min(${row.left}%, calc(100% - 3px))`, width: `${row.width}%`, minWidth: 3, background: gap ? HATCH : opdColor(row.group), opacity: faded ? 0.45 : 1, outline: row.err ? '1.5px solid var(--danger)' : undefined, outlineOffset: 1 }} />}
    </span>
  )
}

export function RowName({ row }) {
  return (
    <span className="block min-w-0">
      <span className={`block truncate text-xs ${row.type === 'step' ? 'font-semibold' : row.type === 'gap' ? 'italic text-muted' : ''}`}>
        {row.err && <span className="font-semibold text-danger">Failed: </span>}{row.name}
      </span>
      {row.note && row.type !== 'gap' && <span className={`block truncate text-[11px] ${row.err ? 'text-danger' : 'text-muted'}`}>{row.note}</span>}
    </span>
  )
}

export const rowLabel = (r) => [
  r.type === 'gap' ? 'Between markers' : `${OPD_GROUPS[r.group]?.word || ''}: ${r.name}`, r.err ? `failed: ${r.err}` : r.note,
  r.running ? 'still running' : r.lost ? 'its end was not seen' : `took ${opdUs(r.durUs)}`, `started ${opdUs(r.startUs) || 'at once'}${r.startUs ? ' into the pass' : ''}`,
].filter(Boolean).join(', ')

// A wait inside a wait is six deep: the deep ones go in by less, so that their names keep some room.
const indent = (depth) => Math.min(depth, 2) * 14 + Math.max(0, depth - 2) * 7

export default function Waterfall({ pass, selected, onSelect, view = null, onView, gaps = true, onGaps, timeless = false, stops }) {
  const [closed, setClosed] = useState(() => new Set())
  const [all, setAll] = useState(false)
  const [drag, setDrag] = useState(null) // { a, b } in shares of the axis
  const list = useRef(null)
  const axis = useRef(null)
  const m = useMemo(() => opdWaterfall(pass, { view, gaps, closed }), [pass, view, gaps, closed])
  const groups = useMemo(() => new Set(m.rows.map((r) => r.group)), [m])
  const rows = all ? m.rows : m.rows.slice(0, MOST)
  const span = m.to - m.from
  const chosen = m.rows.find((r) => r.key === selected)
  // A row picked elsewhere (a chip of the chain) is brought on screen; the one a pass opens with is
  // not, or the page would begin below what happened.
  const first = useRef('')
  useEffect(() => {
    if (!selected) return
    if (first.current !== pass.id) { first.current = pass.id; return }
    const el = [...(list.current?.querySelectorAll('[data-row]') || [])].find((n) => n.dataset.row === selected)
    if (el && el !== document.activeElement) el.scrollIntoView({ block: 'nearest' })
  }, [selected])
  if (!m.rows.length) return <p className="px-4 py-8 text-center text-xs text-muted">No step and no call of this pass was recorded.</p>

  const toggle = (key) => setClosed((c) => { const n = new Set(c); if (!n.delete(key)) n.add(key); return n })
  const zoom = (by) => onView?.(opdZoom(view, m.total, by, chosen && chosen.type !== 'gap' ? chosen.startUs + Math.max(0, chosen.durUs) / 2 : undefined))
  const key = (e) => {
    if (e.altKey || e.ctrlKey || e.metaKey) return
    const i = rows.findIndex((r) => r.key === selected)
    const to = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: rows.length - 1, PageDown: i + 10, PageUp: i - 10 }[e.key]
    const r = rows[i]
    if (to !== undefined) {
      const n = rows[Math.max(0, Math.min(rows.length - 1, to))]
      onSelect?.(n)
      ;[...list.current.querySelectorAll('[data-row]')].find((x) => x.dataset.row === n.key)?.focus()
    } else if (e.key === 'ArrowLeft' && r?.kids && r.open) toggle(r.key)
    else if (e.key === 'ArrowRight' && r?.kids && !r.open) toggle(r.key)
    else if (e.key === '+' || e.key === '=') zoom(2)
    else if (e.key === '-') zoom(0.5)
    else if (e.key === '0') onView?.(null)
    else return
    e.preventDefault(); e.stopPropagation()
  }
  const share = (e) => { const r = axis.current.getBoundingClientRect(); return Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)) }
  const drop = () => {
    if (drag && Math.abs(drag.b - drag.a) > 0.01) { const [a, b] = [drag.a, drag.b].sort((x, y) => x - y); onView?.({ from: m.from + a * span, to: m.from + Math.max(b, a + 200 / span) * span }) }
    setDrag(null)
  }
  return (
    <div>
      <div className="flex flex-wrap items-center gap-2 px-4 py-2">
        <Legend groups={groups} />
        <span className="ml-auto flex items-center gap-1">
          {onGaps && <label className="mr-1 inline-flex items-center gap-1.5 text-[11px] text-muted"><input type="checkbox" checked={gaps} onChange={(e) => onGaps(e.target.checked)} />Gaps</label>}
          {view && <button type="button" className={tool} title="Earlier" aria-label="Move the scale earlier" disabled={m.from <= 0} onClick={() => onView?.(opdPan(view, m.total, -0.5))}>◂</button>}
          {view && <button type="button" className={tool} title="Later" aria-label="Move the scale later" disabled={m.to >= m.total} onClick={() => onView?.(opdPan(view, m.total, 0.5))}>▸</button>}
          <button type="button" className={tool} title="Zoom out (-)" aria-label="Zoom out" disabled={!view} onClick={() => zoom(0.5)}><span aria-hidden="true" className="inline-block w-3">−</span></button>
          <button type="button" className={tool} title="Zoom in (+)" aria-label="Zoom in" onClick={() => zoom(2)}><Icon.Plus size={12} /></button>
          <button type="button" className={tool} disabled={!chosen || chosen.durUs === 0} title="Zoom to the row that is picked" onClick={() => onView?.(opdZoomTo(chosen, m.total))}>Row</button>
          <button type="button" className={tool} disabled={!view} title="The whole pass (0)" onClick={() => onView?.(null)}>Whole pass</button>
        </span>
      </div>
      <div className="overflow-x-auto">
        <div className="min-w-[34rem]" onKeyDown={key}>
          <div className={`${COLS} border-y bg-surface2/60 px-4 py-1 text-[10px] text-muted`}>
            <span>Step, and the calls it made</span>
            <span ref={axis} title="Drag across to zoom in" className="relative h-4 cursor-crosshair touch-none select-none"
              onPointerDown={(e) => { e.currentTarget.setPointerCapture?.(e.pointerId); const a = share(e); setDrag({ a, b: a }) }}
              onPointerMove={(e) => { if (drag) setDrag({ ...drag, b: share(e) }) }} onPointerUp={drop} onPointerCancel={() => setDrag(null)}>
              {opdTicks(m.from, m.to, 4).map((t) => {
                const at = ((t - m.from) / span) * 100
                return <span key={t} className="absolute whitespace-nowrap font-mono" style={{ left: `${at}%`, transform: at < 5 ? undefined : at > 93 ? 'translateX(-100%)' : 'translateX(-50%)' }}>{t === 0 ? '0' : opdUs(t)}</span>
              })}
              {drag && <span aria-hidden="true" className="absolute inset-y-0 rounded bg-primary/25" style={{ left: `${Math.min(drag.a, drag.b) * 100}%`, width: `${Math.abs(drag.b - drag.a) * 100}%` }} />}
            </span>
            <span className="text-right">{timeless ? 'not real' : 'took'}</span>
          </div>
          <ul ref={list} aria-label="Where the time went">
            {rows.map((r, i) => {
              const on = r.key === selected
              return (
                <li key={r.key} className="relative border-b last:border-b-0">
                  {r.kids > 0 && (
                    <button type="button" tabIndex={-1} aria-expanded={r.open} aria-label={`${r.open ? 'Close' : 'Open'} ${r.name}`} onClick={() => toggle(r.key)}
                      className="absolute top-1.5 z-10 rounded p-0.5 text-muted hover:bg-surface2 hover:text-fg" style={{ left: `${2 + indent(r.depth)}px` }}>
                      <Icon.Chevron size={12} className={`transition-transform ${r.open ? '' : '-rotate-90'}`} />
                    </button>
                  )}
                  <button type="button" data-row={r.key} aria-pressed={on} aria-label={`${rowLabel(r)}${stops?.has(r.key) ? ', the operator stops here' : ''}`} tabIndex={on || (!chosen && i === 0) ? 0 : -1} onClick={() => onSelect?.(r)}
                    className={`${COLS} w-full items-center px-4 py-1.5 text-left focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary ${on ? 'bg-primary/10' : 'hover:bg-surface2'}`}>
                    <span className="flex min-w-0 items-center gap-1.5" style={{ paddingLeft: `${indent(r.depth) + 2}px` }}>
                      <span className="min-w-0 flex-1"><RowName row={r} /></span>
                      {stops?.has(r.key) && <span title="The operator stops here" className="shrink-0 text-[10px] font-semibold text-danger"><span aria-hidden="true">● </span>stop</span>}
                    </span>
                    <Bar row={r} faded={timeless} />
                    <span className={`whitespace-nowrap text-right font-mono text-[11px] ${timeless ? 'text-muted line-through' : r.type === 'gap' ? 'text-muted' : ''}`}>{r.running ? 'running' : r.lost ? <span title="Its marker was taken off before it ended">no end seen</span> : opdUs(r.durUs)}</span>
                  </button>
                </li>
              )
            })}
          </ul>
          {m.rows.length > rows.length && <button type="button" className="px-4 py-2 text-xs text-primary hover:underline" onClick={() => setAll(true)}>Show {m.rows.length - rows.length} more rows</button>}
        </div>
      </div>
    </div>
  )
}
