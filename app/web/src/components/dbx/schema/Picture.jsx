// Picture: a database's tables and how they reference each other, drawn (layout.js).
//
// The drawing uses the theme's variables as attributes rather than classes, so the picture saved
// as a file is the one on screen with the variables replaced by their colours.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../Icons.jsx'
import { Badge, Button, EmptyState, inputCls } from '../../ui.jsx'
import { keyIs } from '../../../lib/dbxKeys.js'
import { copyText, download, fmtBytes, fmtNumber } from '../../../lib/dbxApi.js'
import { errText, schemaApi } from './api.js'
import { DETAILS, layoutSchema, mermaid, neighbourhood } from './layout.js'
import { Queries } from '../Queries.jsx'
import { KeepButton } from '../KeepButton.jsx'
import { pictureCell } from '../../../lib/dbxKeep.js'

const FONT = 'ui-monospace, SFMono-Regular, Menlo, monospace'
const SANS = 'ui-sans-serif, system-ui, sans-serif'

const clamp = (v, a, b) => Math.min(b, Math.max(a, v))
const sizeOf = (t) => [t.rows != null ? `~${fmtNumber(t.rows)} rows` : '', t.bytes != null ? fmtBytes(t.bytes) : ''].filter(Boolean).join(' · ')

export function Picture({ conn, where, start = '', openObject, say }) {
  const [cat, setCat] = useState(null)
  const [err, setErr] = useState('')
  const [gen, setGen] = useState(0)
  const [around, setAround] = useState(start) // a table to draw it around, among the ones read or not
  useEffect(() => {
    setCat(null); setErr('')
    if (!conn || !where.database) return undefined
    let on = true
    schemaApi.catalog(conn.id, { database: where.database, schema: where.schema, focus: around })
      .then((d) => { if (!on) return; if (d.error) setErr(errText(d.error)); else setCat(d) })
      .catch((e) => on && setErr(e.message))
    return () => { on = false }
  }, [conn && conn.id, where.database, where.schema, gen, around]) // eslint-disable-line react-hooks/exhaustive-deps

  if (!where.database) return null
  if (err) {
    return (
      <EmptyState icon={<Icon.Table size={18} />} title="No picture of this database" text={err}
        action={<Button size="sm" variant="subtle" onClick={() => setGen((g) => g + 1)}>Try again</Button>} />
    )
  }
  if (!cat) return <div role="status" className="p-6 text-sm text-muted">Reading the tables of {where.database}…</div>
  if (!cat.tables.length) return <EmptyState icon={<Icon.Table size={18} />} title={`No tables in ${where.schema || where.database}`} text="Create one, or pick another database." />
  return <PictureView conn={conn} key={`${where.database}/${where.schema}/${around}`} cat={cat} start={around} onRefresh={() => setGen((g) => g + 1)} onAround={setAround} say={say}
    onOpen={(t) => openObject(conn, { database: where.database, schema: t.schema || where.schema || '', name: t.name, kind: t.kind })} />
}

export function PictureView({ conn, cat, start = '', onOpen, onRefresh, onAround, say = () => {} }) {
  const many = cat.tables.length > 60
  const [detail, setDetail] = useState(many ? 'names' : 'keys')
  const [q, setQ] = useState('')
  const [focus, setFocus] = useState(start && cat.tables.some((t) => t.id === start) ? { id: start, depth: 1 } : null)
  const [sel, setSel] = useState(start)
  const [alone, setAlone] = useState(true) // tables without references

  const shown = useMemo(() => {
    let tables = cat.tables
    if (focus) {
      const keep = neighbourhood(focus.id, cat.refs, focus.depth)
      tables = tables.filter((t) => keep.has(t.id))
    } else if (!alone) {
      const tied = new Set(cat.refs.flatMap((r) => [r.from, r.to]))
      tables = tables.filter((t) => tied.has(t.id))
    }
    const ids = new Set(tables.map((t) => t.id))
    return { tables, refs: cat.refs.filter((r) => ids.has(r.from) && ids.has(r.to)) }
  }, [cat, focus, alone])
  const lay = useMemo(() => layoutSchema(shown.tables, shown.refs, detail), [shown, detail])

  const term = q.trim().toLowerCase()
  const hits = useMemo(() => (term ? cat.tables.filter((t) => t.id.toLowerCase().includes(term) || (t.columns || []).some((c) => c.name.toLowerCase().includes(term))) : []), [cat, term])
  const nearSel = useMemo(() => (sel ? neighbourhood(sel, cat.refs, 1) : null), [sel, cat])
  const chosen = cat.tables.find((t) => t.id === sel) || null
  const single = cat.tables.length - new Set(cat.refs.flatMap((r) => [r.from, r.to])).size

  // ---- pan and zoom
  const box = useRef(null)
  const scene = useRef(null)
  const [view, setView] = useState({ x: 20, y: 20, k: 1 })
  const fit = useCallback((max = 1.2) => {
    const r = box.current && box.current.getBoundingClientRect()
    if (!r || !r.width) return
    const k = clamp(Math.min((r.width - 40) / lay.w, (r.height - 40) / lay.h), 0.05, max)
    setView({ k, x: (r.width - lay.w * k) / 2, y: (r.height - lay.h * k) / 2 })
  }, [lay])
  useEffect(() => {
    // Everything, as long as the names can still be read; else the top left at a readable size.
    const r = box.current && box.current.getBoundingClientRect()
    if (!r || !r.width) return
    const k = Math.min((r.width - 40) / lay.w, (r.height - 40) / lay.h)
    if (k >= 0.45) fit(1)
    else setView({ x: 20, y: 20, k: 0.6 })
  }, [lay]) // eslint-disable-line react-hooks/exhaustive-deps
  const zoom = useCallback((f, cx, cy) => setView((v) => {
    const r = box.current.getBoundingClientRect()
    const x = cx === undefined ? r.width / 2 : cx - r.left; const y = cy === undefined ? r.height / 2 : cy - r.top
    const k = clamp(v.k * f, 0.05, 3)
    return { k, x: x - (x - v.x) * (k / v.k), y: y - (y - v.y) * (k / v.k) }
  }), [])
  useEffect(() => {
    // Not React's onWheel: that listener is passive, and the page would scroll or zoom as well.
    const el = box.current
    if (!el) return undefined
    const wheel = (e) => {
      e.preventDefault()
      if (e.ctrlKey || e.metaKey) zoom(Math.exp(-e.deltaY * 0.01), e.clientX, e.clientY)
      else setView((v) => ({ ...v, x: v.x - e.deltaX, y: v.y - e.deltaY }))
    }
    el.addEventListener('wheel', wheel, { passive: false })
    return () => el.removeEventListener('wheel', wheel)
  }, [zoom])
  const drag = useRef(null)
  const show = (id) => {
    const n = lay.nodes.find((x) => x.id === id)
    const r = box.current && box.current.getBoundingClientRect()
    if (n && r) setView((v) => { const k = Math.max(v.k, 0.8); return { k, x: r.width / 2 - (n.x + n.w / 2) * k, y: r.height / 2 - (n.y + n.h / 2) * k } })
  }
  const pick = (id) => {
    setSel(id)
    if (focus && !lay.nodes.some((n) => n.id === id)) setFocus({ ...focus, id })
    else show(id)
  }

  const name = `${cat.schema || cat.database}-schema`.replace(/[^\w.-]+/g, '-')
  const drawn = () => {
    const css = getComputedStyle(document.documentElement)
    return svgFile(scene.current.innerHTML, lay, (v) => css.getPropertyValue(v).trim())
  }
  const saveSVG = () => download(`${name}.svg`, drawn(), 'image/svg+xml')
  const saveText = () => mermaid(shown.tables, shown.refs, detail)

  const guesses = cat.refs.some((r) => r.guess)
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-1.5 text-xs">
        <div className="relative">
          <input aria-label="Find a table in the picture" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Table or column…"
            onKeyDown={(e) => {
              if (e.key === 'Escape') setQ('')
              if (e.key === 'Enter' && hits.length) { pick(hits[0].id); setQ('') }
              // A database with more tables than were read: ask for the picture around this one.
              else if (e.key === 'Enter' && term && cat.total > cat.tables.length && onAround) onAround(q.trim())
            }}
            className={`${inputCls} w-44 py-1 text-xs`} />
          {term && (
            <div className="absolute left-0 top-full z-20 mt-1 max-h-64 w-64 overflow-auto rounded-md border bg-surface p-1 shadow-lg">
              {hits.slice(0, 50).map((t) => (
                <button key={t.id} type="button" onClick={() => { pick(t.id); setQ('') }} className="flex w-full items-center gap-2 rounded px-2 py-1 text-left hover:bg-surface2">
                  <span className="min-w-0 flex-1 truncate">{t.id}</span>
                  <span className="shrink-0 truncate text-[10px] text-muted">{t.id.toLowerCase().includes(term) ? '' : (t.columns || []).find((c) => c.name.toLowerCase().includes(term))?.name}</span>
                </button>
              ))}
              {!hits.length && (
                <div className="px-2 py-1 text-muted">
                  {cat.total > cat.tables.length ? 'Not among the tables shown. Press Enter to draw the picture around a table with exactly this name.' : 'No table or column by that name.'}
                </div>
              )}
            </div>
          )}
        </div>
        <Segments label="What each table shows" value={detail} onChange={setDetail} options={DETAILS} />
        {focus ? (
          <span className="flex items-center gap-1.5 rounded-md bg-primary/10 px-2 py-1 text-primary">
            Only what relates to <b>{focus.id}</b>
            <Segments label="How far" value={focus.depth} onChange={(depth) => setFocus({ ...focus, depth })} options={[[1, '1 step'], [2, '2'], [3, '3']]} />
            <button type="button" onClick={() => setFocus(null)} className="font-medium hover:underline">Show all</button>
          </span>
        ) : single > 0 && cat.refs.length > 0 && (
          <label className="flex items-center gap-1.5 text-muted"><input type="checkbox" checked={alone} onChange={(e) => setAlone(e.target.checked)} /> {single} without references</label>
        )}
        <span className="flex-1" />
        <span className="text-muted">{fmtNumber(shown.tables.length)} of {fmtNumber(cat.total)} {cat.engine === 'mongodb' ? 'collections' : 'tables'} · {shown.refs.length} {guesses ? 'guessed references' : 'foreign keys'}</span>
        <div className="flex items-center rounded-md border">
          <button type="button" aria-label="Zoom out" title="Zoom out" onClick={() => zoom(1 / 1.25)} className="px-1.5 py-1 hover:bg-surface2"><Icon.Minus size={12} /></button>
          <button type="button" title="Fit the whole picture" onClick={() => fit()} className="min-w-[44px] border-x px-1.5 py-0.5 tabular-nums hover:bg-surface2">{Math.round(view.k * 100)}%</button>
          <button type="button" aria-label="Zoom in" title="Zoom in" onClick={() => zoom(1.25)} className="px-1.5 py-1 hover:bg-surface2"><Icon.Plus size={12} /></button>
        </div>
        <Button size="sm" variant="subtle" onClick={saveSVG} title="Save what is drawn as an SVG file">SVG</Button>
        <Button size="sm" variant="subtle" onClick={async () => say(await copyText(saveText()) ? 'Copied as Mermaid text.' : 'The browser did not allow copying.')} title="Copy what is drawn as Mermaid text, which GitHub, GitLab and most wikis draw">Copy as text</Button>
        <Button size="sm" variant="subtle" onClick={() => download(`${name}.mmd`, saveText())} title="Save the Mermaid text as a file">Save text</Button>
        {conn && <KeepButton cell={() => pictureCell({ conn, cat, text: saveText(), svg: drawn() })} />}
        <button type="button" aria-label="Read the tables again" title="Read the tables again" onClick={onRefresh} className="rounded-md border p-1.5 hover:bg-surface2"><Icon.Refresh size={12} /></button>
      </div>
      {(cat.total > cat.tables.filter((t) => !t.outside).length || (cat.notes || []).length > 0) && (
        <div className="shrink-0 space-y-0.5 border-b bg-surface2/40 px-3 py-1.5 text-xs text-muted">
          {cat.total > cat.tables.filter((t) => !t.outside).length && cat.engine !== 'mongodb' && (
            <p>{start ? `Shown: ${start} and the tables nearest to it.` : 'Shown: the tables that relate to others, then the largest.'} Type a table’s name to draw the picture around it.
              {start && <button type="button" onClick={() => onAround('')} className="ml-1.5 font-medium text-primary hover:underline">Back to the first picture</button>}</p>
          )}
          {(cat.notes || []).map((n) => <p key={n}>{n}</p>)}
        </div>
      )}
      <div className="flex min-h-0 flex-1">
        <div ref={box} className="relative min-w-0 flex-1 cursor-grab touch-none overflow-hidden bg-bg active:cursor-grabbing"
          onPointerDown={(e) => { if (e.button === 0) drag.current = { x: e.clientX, y: e.clientY, moved: false } }}
          onPointerMove={(e) => {
            const d = drag.current
            if (!d) return
            const dx = e.clientX - d.x; const dy = e.clientY - d.y
            // A few pixels of a click are not a drag; the capture waits for it, or the click on a table is lost.
            if (!d.moved && Math.abs(dx) + Math.abs(dy) < 4) return
            if (!d.moved) { d.moved = true; e.currentTarget.setPointerCapture(e.pointerId) }
            d.x = e.clientX; d.y = e.clientY
            setView((v) => ({ ...v, x: v.x + dx, y: v.y + dy }))
          }}
          onPointerUp={(e) => { const d = drag.current; drag.current = null; if (d && !d.moved && !e.target.closest('[data-table]')) setSel('') }}
          onPointerCancel={() => { drag.current = null }}>
          <svg width="100%" height="100%" role="group" aria-label={`${lay.nodes.length} tables and ${lay.edges.length} references`} style={{ display: 'block' }}>
            <g ref={scene} transform={`translate(${view.x} ${view.y}) scale(${view.k})`}>
              <Scene lay={lay} sel={sel} near={nearSel} onSelect={setSel} onOpen={onOpen} onFocus={(id) => setFocus({ id, depth: 1 })} />
            </g>
          </svg>
          <Legend guesses={guesses} />
        </div>
        {chosen && (
          <TableCard t={chosen} refs={cat.refs} focus={focus} onOpen={onOpen} onPick={pick} onClose={() => setSel('')}
            onFocus={() => setFocus({ id: chosen.id, depth: 1 })} />
        )}
      </div>
      <div className="shrink-0 border-t px-3 py-1.5 empty:hidden"><Queries list={cat.queries} more={cat.queriesMore} conn={conn} database={cat.database} say={say} /></div>
    </div>
  )
}

function Segments({ label, value, onChange, options }) {
  return (
    <span role="group" aria-label={label} className="inline-flex overflow-hidden rounded-md border bg-surface">
      {options.map(([id, text], i) => (
        <button key={id} type="button" aria-pressed={value === id} onClick={() => onChange(id)}
          className={`px-2 py-0.5 ${i ? 'border-l' : ''} ${value === id ? 'bg-surface2 font-medium text-fg' : 'text-muted hover:text-fg'}`}>{text}</button>
      ))}
    </span>
  )
}

function Legend({ guesses }) {
  return (
    <div className="pointer-events-none absolute bottom-2 left-2 flex flex-wrap gap-3 rounded-md border bg-surface/90 px-2 py-1 text-[10px] text-muted">
      <span><b className="text-warning">PK</b> primary key</span>
      <span><b className="text-primary">FK</b> {guesses ? 'guessed reference' : 'foreign key'}</span>
      <span>The arrow points at the table referenced; a fork means many rows</span>
      <span>Drag to move, pinch or Ctrl and scroll to zoom</span>
    </div>
  )
}

// Scene is the drawing itself.
export function Scene({ lay, sel, near, onSelect, onOpen, onFocus }) {
  const biggest = Math.max(1, ...lay.nodes.map((n) => n.t.bytes || 0))
  const on = (e) => sel && (e.ref.from === sel || e.ref.to === sel)
  const lines = [...lay.edges].sort((a, b) => (on(a) ? 1 : 0) - (on(b) ? 1 : 0))
  return (
    <>
      {lay.aloneY !== null && <text x={0} y={lay.aloneY - 12} fontSize="11" fontFamily={SANS} fill="var(--muted)">No references</text>}
      {lines.map((e, i) => <Edge key={i} e={e} hot={on(e)} dim={!!sel && !on(e)} />)}
      {lay.nodes.map((n) => (
        <TableBox key={n.id} n={n} share={(n.t.bytes || 0) / biggest} selected={n.id === sel} dim={!!near && !near.has(n.id)}
          onSelect={() => onSelect(n.id)} onOpen={() => !n.t.outside && onOpen(n.t)} onFocus={() => onFocus(n.id)} />
      ))}
    </>
  )
}

function Edge({ e, hot, dim }) {
  const r = e.ref
  const p = e.points
  const [ax, ay] = p[0]; const [bx, by] = p[p.length - 1]
  const da = p[1][0] >= ax ? 1 : -1 // which way the line leaves the referenced table
  const db = p[p.length - 2][0] >= bx ? 1 : -1
  const color = hot ? 'var(--primary)' : 'var(--muted)'
  return (
    <g opacity={dim ? 0.25 : undefined} fill="none" stroke={color} strokeWidth={hot ? 1.8 : 1.1}>
      <title>{`${r.guess ? 'Guess: ' : ''}${r.from} (${r.columns.join(', ')}) → ${r.to} (${r.refColumns.join(', ')})${r.guess ? `\n${r.why}` : `\n${r.name}${r.onDelete ? `, on delete ${r.onDelete.toLowerCase()}` : ''}`}`}</title>
      <path d={e.path} stroke="transparent" strokeWidth="9" />
      <path d={e.path} strokeDasharray={r.guess ? '5 4' : undefined} />
      <path d={`M${ax} ${ay}l${7 * da} -4v8z`} fill={color} stroke="none" />
      {!r.one && <path d={`M${bx + 8 * db} ${by}L${bx} ${by - 5}M${bx + 8 * db} ${by}L${bx} ${by + 5}`} />}
    </g>
  )
}

function TableBox({ n, share, selected, dim, onSelect, onOpen, onFocus }) {
  const t = n.t
  const label = t.name.length > 34 ? `${t.name.slice(0, 33)}…` : t.name
  const size = t.outside ? 'in another database or schema' : sizeOf(t)
  return (
    <g data-table={n.id} transform={`translate(${n.x} ${n.y})`} opacity={dim ? 0.25 : undefined} style={{ cursor: 'pointer' }}
      role="button" tabIndex={0} aria-label={`${n.id}${size ? `, ${size}` : ''}`} aria-pressed={selected}
      onClick={onSelect} onDoubleClick={onOpen}
      onKeyDown={(e) => {
        if (keyIs(e, 'tablePick')) { e.preventDefault(); onSelect() }
        else if (keyIs(e, 'tableOpen')) onOpen()
        else if (keyIs(e, 'tableFocus')) onFocus()
      }}>
      <title>{`${n.id}${size ? `\n${size}` : ''}`}</title>
      <rect width={n.w} height={n.h} rx="6" fill="var(--surface)" stroke={selected ? 'var(--primary)' : 'var(--border)'} strokeWidth={selected ? 2 : 1} strokeDasharray={t.outside ? '4 3' : undefined} />
      <text x="9" y="14" fontSize="11.5" fontWeight="600" fontFamily={SANS} fill="var(--fg)">{label}</text>
      <text x="9" y="26" fontSize="9" fontFamily={SANS} fill="var(--muted)">{size}</text>
      {/* How large it is beside the largest table shown. */}
      <rect x="0.5" y="31" width={n.w - 1} height="2" fill="var(--surface2)" />
      {share > 0 && <rect x="0.5" y="31" width={Math.max(2, (n.w - 1) * share)} height="2" fill="var(--accent)" />}
      {n.rows.map((c, i) => (
        <g key={c.full} transform={`translate(0 ${34 + i * 15})`}>
          <title>{`${c.full} ${c.type}${c.nullable ? ', may be NULL' : ''}`}</title>
          <text x="9" y="11" fontSize="8" fontWeight="700" fontFamily={SANS} fill={c.pk ? 'var(--warning)' : 'var(--primary)'}>{c.pk ? 'PK' : c.fk ? 'FK' : ''}</text>
          <text x="25" y="11" fontSize="10" fontFamily={FONT} fill="var(--fg)">{c.name}</text>
          <text x={n.w - 8} y="11" fontSize="9" textAnchor="end" fontFamily={FONT} fill="var(--muted)">{c.type}</text>
        </g>
      ))}
      {n.more > 0 && <text x="25" y={34 + n.rows.length * 15 + 11} fontSize="9" fontFamily={SANS} fill="var(--muted)">{n.more} more</text>}
    </g>
  )
}

function TableCard({ t, refs, focus, onOpen, onPick, onFocus, onClose }) {
  const out = refs.filter((r) => r.from === t.id)
  const into = refs.filter((r) => r.to === t.id)
  const line = (r, other) => (
    <li key={`${r.from}.${r.name}`}>
      <button type="button" onClick={() => onPick(other)} className="w-full rounded px-1.5 py-1 text-left hover:bg-surface2">
        <span className="font-medium">{other}</span>
        <span className="block font-mono text-[10px] text-muted">{r.columns.join(', ')} → {r.refColumns.join(', ')}</span>
        {r.guess ? <span className="block text-[10px] text-muted">Guess: {r.why}</span>
          : r.onDelete && !['NO ACTION', 'RESTRICT'].includes(r.onDelete) && <span className="block text-[10px] text-warning">On delete: {r.onDelete.toLowerCase()}</span>}
      </button>
    </li>
  )
  return (
    <aside aria-label={t.id} className="w-64 shrink-0 overflow-auto border-l bg-surface p-3 text-xs">
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1 break-words text-sm font-semibold">{t.id}</div>
        <button type="button" aria-label="Close" onClick={onClose} className="rounded p-0.5 text-muted hover:text-fg"><Icon.Close size={12} /></button>
      </div>
      <p className="mt-0.5 text-muted">{t.outside ? 'In another database or schema.' : sizeOf(t) || 'Its size is not known.'}</p>
      {!t.outside && (
        <div className="mt-2 flex flex-wrap gap-1.5">
          <Button size="sm" onClick={() => onOpen(t)}>Open</Button>
          {!(focus && focus.id === t.id) && <Button size="sm" variant="subtle" onClick={onFocus}>Only what relates</Button>}
        </div>
      )}
      {out.length > 0 && <><h4 className="mt-3 font-semibold text-muted">References</h4><ul>{out.map((r) => line(r, r.to))}</ul></>}
      {into.length > 0 && <><h4 className="mt-3 font-semibold text-muted">Referenced by</h4><ul>{into.map((r) => line(r, r.from))}</ul></>}
      {!out.length && !into.length && <p className="mt-3 text-muted">No references to or from it.</p>}
      {(t.columns || []).length > 0 && (
        <>
          <h4 className="mt-3 flex items-center gap-1.5 font-semibold text-muted">Columns <Badge>{t.columns.length}</Badge></h4>
          <ul className="mt-1 space-y-0.5 font-mono text-[11px]">
            {t.columns.map((c) => (
              <li key={c.name} className="flex gap-2" title={c.type}>
                <span className={`min-w-0 flex-1 truncate ${c.pk ? 'font-semibold' : ''}`}>{c.name}</span>
                <span className="max-w-[110px] shrink-0 truncate text-muted">{c.type}{c.nullable ? '' : ' *'}</span>
              </li>
            ))}
          </ul>
          <p className="mt-1 text-[10px] text-muted">{t.kind === 'collection' ? '* in every document of the sample' : '* never NULL'}</p>
        </>
      )}
    </aside>
  )
}

// svgFile is the scene as a file: its own size and ground, and colours in place of the variables.
export function svgFile(inner, lay, color) {
  const body = inner.replace(/ opacity="0\.25"/g, '').replace(/ (tabindex|role|aria-[a-z]+)="[^"]*"/g, '').replace(/&nbsp;/g, '\u00a0')
  const doc = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="-24 -24 ${Math.ceil(lay.w + 48)} ${Math.ceil(lay.h + 48)}" width="${Math.ceil(lay.w + 48)}" height="${Math.ceil(lay.h + 48)}"><rect x="-24" y="-24" width="100%" height="100%" fill="var(--bg)"/>${body}</svg>`
  return doc.replace(/var\((--[\w-]+)\)/g, (_, v) => color(v) || '#888')
}
