import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from './Icons.jsx'
import { ENGINES, MENU_LANES, laneOfItem, laneRows, placeOf, placedOnce, search, suggestFor } from '../lib/addMenu.js'

// AddNodeMenu — the one add-node menu (lib/addMenu.js says what it offers and in what order). It
// opens where it was asked for (the pointer, the canvas's centre, or straight into a lane when the
// right-click was inside one), takes typing at once, and is driven from the keyboard: ↑↓ move,
// → opens a lane or an entry's options, ← goes back, ↵ adds, Esc goes back and then closes.
//
//   items      catalog entries ({ label, role, type, off, onClick, … })
//   state      item → { disabled, reason }
//   templates  saved templates, found by typing
//   design     { nodes, frames }: what the stack already has, for suggestions and defaults
//   startLane  a lane id to open on
//   defaults   label → { nodes (null when it has no size), versions: [{ label, patch }] }
//   addAgain   { label, sub, item, opts } — "Add again: like psrepl-00" — or null
//   onAdd      (item, { nodes, patch, open }) — open: add, then show its settings ("More options")
//   onTemplate (template)

const W = 380

export function AddNodeMenu({ x, y, items, state, templates = [], design, startLane, defaults, addAgain, onAdd, onTemplate, onClose }) {
  const [view, setView] = useState(() => (startLane === 'data' ? { kind: 'engines' } : startLane ? { kind: 'lane', id: startLane } : { kind: 'home' }))
  const [q, setQ] = useState('')
  const [at, setAt] = useState(0)
  const atRef = useRef(0)
  const move = (n) => { atRef.current = n; setAt(n) }
  const box = useRef(null)
  const panel = useRef(null)
  const id = useRef(`add-${Math.random().toString(36).slice(2)}`).current
  const has = (label) => items.some((it) => it.label === label)
  const itemOf = (label) => items.find((it) => it.label === label)

  // The rows of the current view, each { key, label, sub, right, disabled, run, open, tile }:
  // run is what ↵ does, open what → does.
  const rows = useMemo(() => {
    if (q.trim()) {
      return search(items, templates, q, state).map((r) => ({
        key: `${r.kind}:${r.name}`, label: r.name, path: r.path, sub: r.disabled ? r.reason : r.sub, disabled: r.disabled,
        run: () => (r.kind === 'template' ? onTemplate?.(r.t) : add(r.it)),
        open: r.kind === 'item' && placeOf(r.it.label) ? () => openOptions(r.it.label) : null,
      }))
    }
    if (view.kind === 'home') {
      const out = []
      for (const s of suggestFor(design, items, state)) out.push({ key: `sug:${s.it.label}`, group: 'Suggested for this stack', label: s.it.label, sub: s.why, run: () => add(s.it) })
      for (const l of laneRows(items, state)) {
        out.push({ key: `lane:${l.id}`, group: 'Add by lane', label: l.label, right: l.count, color: l.color, dim: l.empty, more: true,
          run: () => goLane(l.id), open: () => goLane(l.id) })
      }
      const placed = placedOnce(items)
      if (placed.length) out.push({ key: 'placed', group: '', label: `${placed.length} on the canvas already`, quiet: true, more: true, run: () => go({ kind: 'placed' }), open: () => go({ kind: 'placed' }) })
      return out
    }
    if (view.kind === 'placed') {
      return placedOnce(items).map((it) => ({ key: it.label, label: it.label, sub: state(it).reason, disabled: true, run: () => {} }))
    }
    if (view.kind === 'lane') {
      return items.filter((it) => laneOfItem(it) === view.id && !placeOf(it.label)).map((it) => {
        const st = state(it)
        return { key: it.label, label: it.label, sub: st.disabled ? st.reason : it.role, disabled: st.disabled, run: () => add(it) }
      })
    }
    if (view.kind === 'engines') {
      const out = ENGINES.filter((e) => e.topologies.some((t) => t.dists.some(([, l]) => has(l)))).map((e) => {
        const here = (design.frames || []).some((f) => placeOf(itemLabelOfType(f.type))?.engine.id === e.id) || (design.nodes || []).some((n) => !n.frameId && placeOf(itemLabelOfType(n.type))?.engine.id === e.id)
        return { key: `eng:${e.id}`, label: e.name, sub: e.sub, right: here ? 'IN STACK' : '', ab: e.ab, tile: e.tile, more: true, run: () => goEngine(e.id), open: () => goEngine(e.id) }
      })
      if (addAgain) out.push({ key: 'again', group: 'Add again', label: addAgain.label, sub: addAgain.sub, run: () => onAdd(addAgain.item, addAgain.opts) })
      return out
    }
    return []
  }, [q, view, items, templates, design]) // eslint-disable-line react-hooks/exhaustive-deps

  function itemLabelOfType(type) { return items.find((it) => it.type === type)?.label }
  function add(it) { if (!state(it).disabled) { onAdd(it, {}); onClose() } }
  function go(v) { setView(v); setQ(''); move(0) }
  function goLane(laneId) { go(laneId === 'data' ? { kind: 'engines' } : { kind: 'lane', id: laneId }) }
  function goEngine(engineId) { go(optionsFor(engineId)) }
  function openOptions(label) {
    const p = placeOf(label)
    if (p) go({ ...optionsFor(p.engine.id), topo: p.topology.id, dist: p.dist })
  }
  // optionsFor is an engine's options view, its defaults from what the stack already has: the
  // topology and distribution of a cluster of that engine on the canvas, else the first offered.
  function optionsFor(engineId) {
    const e = ENGINES.find((x) => x.id === engineId)
    const present = (design.frames || []).map((f) => itemLabelOfType(f.type)).concat((design.nodes || []).filter((n) => !n.frameId).map((n) => itemLabelOfType(n.type)))
      .map((l) => l && placeOf(l)).filter((p) => p && p.engine.id === engineId)
    const avail = e.topologies.filter((t) => t.dists.some(([, l]) => has(l)))
    const t = (present[0] && avail.find((x) => x.id === present[0].topology.id)) || avail.find((x) => x.id !== 'single') || avail[0]
    const d = (present[0] && t?.dists.find(([n, l]) => n === present[0].dist && has(l))) || t?.dists.find(([, l]) => has(l))
    return { kind: 'options', engine: engineId, topo: t?.id, dist: d?.[0] }
  }
  const back = () => {
    if (q) { setQ(''); return true }
    if (view.kind === 'options') { go({ kind: 'engines' }); return true }
    if (view.kind !== 'home') { go({ kind: 'home' }); return true }
    return false
  }

  useEffect(() => { box.current?.focus() }, [view.kind])
  useEffect(() => { move(Math.max(0, rows.findIndex((r) => !r.disabled && !r.quiet))) }, [q, view]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { panel.current?.querySelector(`#${id}-${at}`)?.scrollIntoView({ block: 'nearest' }) }, [at, id])

  // Placed at the point, then moved inside the window once its height is known.
  const [pos, setPos] = useState({ left: x, top: y })
  useLayoutEffect(() => {
    const h = panel.current?.offsetHeight || 0
    setPos({ left: Math.max(8, Math.min(x, innerWidth - W - 8)), top: Math.max(8, Math.min(y, innerHeight - h - 8)) })
  }, [x, y, view.kind])

  const opt = view.kind === 'options' ? optionsView() : null
  const onKey = (e) => {
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); if (!back()) onClose(); return }
    if (opt) {
      if (e.key === 'Enter') { e.preventDefault(); opt.addNow() }
      if (e.key === 'ArrowLeft' && !q) { e.preventDefault(); back() }
      return
    }
    if (e.key === 'ArrowDown') { e.preventDefault(); move(Math.min(rows.length - 1, atRef.current + 1)) }
    else if (e.key === 'ArrowUp') { e.preventDefault(); move(Math.max(0, atRef.current - 1)) }
    else if (e.key === 'Enter') { e.preventDefault(); const r = rows[atRef.current]; if (r && !r.disabled) r.run() }
    else if (e.key === 'ArrowRight' && rows[atRef.current]?.open) { e.preventDefault(); rows[atRef.current].open() }
    else if ((e.key === 'ArrowLeft' || (e.key === 'Backspace' && !q)) && view.kind !== 'home') { e.preventDefault(); back() }
  }

  // optionsView is an engine's topology → distribution → size → version, with a one-line preview.
  function optionsView() {
    const e = ENGINES.find((x) => x.id === view.engine)
    const topos = e.topologies.filter((t) => t.dists.some(([, l]) => has(l)))
    const t = topos.find((x) => x.id === view.topo) || topos[0]
    const dists = t.dists.filter(([, l]) => has(l))
    const [distName, label] = dists.find(([n]) => n === view.dist) || dists[0]
    const it = itemOf(label)
    const def = defaults(label)
    const nodes = view.nodes ?? def.nodes
    const ver = def.versions[view.ver ?? 0] || def.versions[0]
    const st = state(it)
    const opts = (open) => ({ nodes: def.nodes != null ? nodes : undefined, patch: ver?.patch, open })
    const addNow = (open = false) => { if (!st.disabled) { onAdd(it, opts(open)); onClose() } }
    const like = def.like ? `Matches ${def.like}` : ''
    return { e, topos, t, dists, distName, it, def, nodes, ver, st, addNow, like }
  }

  let i = -1
  const title = q ? 'Add a node' : view.kind === 'engines' ? 'Data' : view.kind === 'options' ? opt.e.name
    : view.kind === 'lane' ? MENU_LANES.find((l) => l.id === view.id)?.label : view.kind === 'placed' ? 'On the canvas already' : null
  return createPortal(
    <div className="fixed inset-0 z-[70]" onPointerDown={(e) => { if (!panel.current?.contains(e.target)) onClose() }}
      onContextMenu={(e) => { e.preventDefault(); onClose() }}>
      <div ref={panel} role="dialog" aria-label={title ? `Add a node: ${title}` : 'Add a node'} data-add-node-menu=""
        className="absolute flex max-h-[min(600px,85vh)] flex-col rounded-[18px] border bg-surface/95 p-2 shadow-2xl backdrop-blur-xl"
        style={{ left: pos.left, top: pos.top, width: W }} onKeyDown={onKey}>
        {title && !q && (
          <div className="mb-1 flex items-center gap-2 px-1">
            <button type="button" aria-label="Back" onClick={back} className="flex h-7 w-7 items-center justify-center rounded-lg text-muted hover:bg-surface2 hover:text-fg">‹</button>
            <span className="text-sm font-semibold">{title}</span>
          </div>
        )}
        <label className="mb-1 flex shrink-0 items-center gap-2 rounded-xl border bg-bg px-2.5 py-1.5 text-muted">
          <Icon.Search size={13} />
          <input ref={box} value={q} onChange={(e) => setQ(e.target.value)}
            role="combobox" aria-expanded="true" aria-controls={`${id}-list`} aria-activedescendant={!opt && rows[at] ? `${id}-${at}` : undefined}
            aria-label="Add a node" placeholder={view.kind === 'home' ? 'Add a node — type to search' : 'Type to search everything'}
            className="min-w-0 flex-1 bg-transparent text-sm text-fg outline-none" />
        </label>

        {opt && !q ? (
          <div className="min-h-0 space-y-3 overflow-y-auto px-1 pb-1 pt-1" data-add-options="">
            <fieldset>
              <legend className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-muted">Topology</legend>
              <div className="grid grid-cols-2 gap-1.5">
                {opt.topos.map((t) => (
                  <label key={t.id} className={`cursor-pointer rounded-xl border px-2.5 py-1.5 ${t.id === opt.t.id ? 'border-primary bg-primary/5' : 'hover:bg-surface2'}`}>
                    <span className="flex items-center gap-1.5 text-sm font-medium"><input type="radio" name={`${id}-topo`} checked={t.id === opt.t.id}
                      onChange={() => setView((v) => ({ ...v, topo: t.id, dist: undefined, nodes: undefined, ver: undefined }))} />{t.name}</span>
                    <span className="block text-xs text-muted">{t.sub}</span>
                  </label>
                ))}
              </div>
            </fieldset>
            {opt.dists.length > 1 && (
              <fieldset>
                <legend className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-muted">Distribution</legend>
                <div role="radiogroup" aria-label="Distribution" className="flex flex-wrap gap-1.5">
                  {opt.dists.map(([n]) => (
                    <button key={n} type="button" role="radio" aria-checked={n === opt.distName}
                      onClick={() => setView((v) => ({ ...v, dist: n, ver: undefined }))}
                      className={`rounded-lg border px-2.5 py-1 text-sm ${n === opt.distName ? 'border-primary bg-primary/10 font-medium text-primary' : 'hover:bg-surface2'}`}>{n}</button>
                  ))}
                </div>
                {opt.like && <div className="mt-1 text-xs text-muted">{opt.like}</div>}
              </fieldset>
            )}
            <div className="flex items-center gap-4 text-sm">
              {opt.def.nodes != null && (
                <span className="flex items-center gap-2">Nodes
                  <span className="flex items-center rounded-lg border">
                    <button type="button" aria-label="One node fewer" className="px-2 py-0.5 text-muted hover:text-fg" onClick={() => setView((v) => ({ ...v, nodes: Math.max(opt.def.min || 1, opt.nodes - 1) }))}>−</button>
                    <span className="w-6 text-center font-mono tabular-nums">{opt.nodes}</span>
                    <button type="button" aria-label="One node more" className="px-2 py-0.5 text-muted hover:text-fg" onClick={() => setView((v) => ({ ...v, nodes: Math.min(9, opt.nodes + 1) }))}>+</button>
                  </span>
                </span>
              )}
              {opt.def.versions.length > 1 && (
                <label className="flex min-w-0 items-center gap-2">Version
                  <select aria-label="Version" className="min-w-0 rounded-lg border bg-bg px-1.5 py-0.5 text-sm" value={view.ver ?? 0} onChange={(e) => setView((v) => ({ ...v, ver: Number(e.target.value) }))}>
                    {opt.def.versions.map((v, n) => <option key={v.label} value={n}>{v.label}</option>)}
                  </select>
                </label>
              )}
            </div>
            <p className="rounded-xl bg-surface2 px-2.5 py-2 text-xs text-muted" data-add-preview="">
              {opt.st.disabled ? opt.st.reason : <>Adds <b className="text-fg">{opt.it.label}</b> to the Data lane{opt.def.nodes != null ? `, ${opt.nodes} node${opt.nodes === 1 ? '' : 's'}` : ''}{opt.ver?.patch ? `, ${opt.ver.label.toLowerCase()}` : ''}. Directory, keys, backups and PMM can be set after.</>}
            </p>
            <div className="flex gap-2">
              <button type="button" disabled={opt.st.disabled} onClick={() => opt.addNow(false)}
                className="flex flex-1 items-center justify-center gap-2 rounded-xl bg-primary px-3 py-2 text-sm font-medium text-primary-fg disabled:opacity-40">
                Add to canvas <span className="font-mono text-xs opacity-80">↵</span>
              </button>
              <button type="button" disabled={opt.st.disabled} onClick={() => opt.addNow(true)} className="rounded-xl border px-3 py-2 text-sm hover:bg-surface2 disabled:opacity-40">More options</button>
            </div>
          </div>
        ) : (
          <div id={`${id}-list`} role="listbox" aria-label="Node types" className="min-h-0 flex-1 overflow-y-auto">
            {!rows.length && <div className="px-2.5 py-3 text-sm text-muted">{q ? `Nothing matches “${q}”.` : 'Nothing to add here.'}</div>}
            {rows.map((r, n) => {
              i++
              const head = r.group !== undefined && r.group !== rows[n - 1]?.group && r.group
              const on = i === at
              const k = i
              return (
                <div key={r.key}>
                  {head && <div className="px-2.5 pb-0.5 pt-2 text-[11px] font-semibold uppercase tracking-wide text-muted">{head}</div>}
                  <div id={`${id}-${k}`} role="option" aria-selected={on} aria-disabled={r.disabled || undefined}
                    onPointerEnter={() => move(k)} onClick={() => !r.disabled && r.run()}
                    className={`flex items-center gap-2.5 rounded-xl px-2.5 ${r.quiet ? 'mt-1 border-t py-1.5 text-xs text-muted' : 'py-1.5'} ${on ? 'bg-primary/10' : ''} ${r.disabled ? 'cursor-not-allowed' : 'cursor-pointer'}`}>
                    {r.color && <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full" style={{ background: r.color }} />}
                    {r.ab && (
                      <span aria-hidden="true" className={`flex h-7 w-7 shrink-0 items-center justify-center rounded-lg text-[11px] font-semibold ${r.tile ? 'text-white' : 'bg-surface2'}`}
                        style={r.tile ? { background: `linear-gradient(135deg, ${r.tile[0]}, ${r.tile[1]})` } : undefined}>{r.ab}</span>
                    )}
                    <span className="min-w-[45%] flex-1">
                      <span className={`flex items-baseline gap-2 ${r.disabled || r.dim ? 'text-muted' : 'text-fg'}`}>
                        {/* The name keeps its width; the note beside it is what gives way. */}
                        <span className={`max-w-[70%] shrink-0 truncate ${r.quiet ? '' : 'text-sm font-medium'}`}>{r.label}</span>
                        {r.path && <span className="min-w-0 truncate text-xs text-muted" title={r.path}>{r.path}</span>}
                      </span>
                      {/* A search result says what it is only on the highlighted row; a reason it cannot be added always shows. */}
                      {r.sub && (!q || on || r.disabled) && <span className="block truncate text-xs text-muted">{r.sub}</span>}
                    </span>
                    {/* A long note on the right gives way to the row's name, not the other way round. */}
                    {r.right && <span title={r.right.length > 24 ? r.right : undefined} className={`min-w-0 truncate text-xs ${r.right === 'IN STACK' ? 'shrink-0 rounded bg-primary/10 px-1 font-semibold text-primary' : 'text-muted'}`}>{r.right}</span>}
                    {r.more && <span aria-hidden="true" className="shrink-0 text-muted">›</span>}
                  </div>
                </div>
              )
            })}
          </div>
        )}
        <div className="mt-1 flex shrink-0 justify-between border-t px-2 pt-1.5 text-[11px] text-muted">
          <span>{opt ? '↵ add to canvas' : q ? '↵ add with defaults · → choose options' : '↑↓ · → open · ↵ add'}</span>
          <span className="font-mono">esc</span>
        </div>
      </div>
    </div>,
    document.body,
  )
}
