import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../components/Icons.jsx'
import { useSettings } from '../settings/SettingsProvider.jsx'

// WindowManager — every floating window in DBCanvas, managed in one place.
//
// Terminals, browser windows (node web UIs) and the file managers each used to draw
// their own frame, with their own drag code and their own idea of z-order — a
// browser window could climb over a dialog, a terminal could not be resized from its
// edges, and a file manager was a modal that blocked the page behind it. Now each of
// them renders a <Window>, and this provider owns what a window manager owns:
//
//   - geometry: move by the title bar, resize from any edge or corner;
//   - stacking: the window you touch comes to the front, always below dialogs and
//     menus (the whole layer is one z-index; windows are ranked inside it) — except
//     that an onTop window (a terminal or a file manager, under the default
//     terminalsOnTop setting) ranks above every other one until it is minimized;
//   - minimize, maximize (also a double-click on the title bar), close;
//   - snapping: drag to the left or right edge for half the screen, into a corner
//     for a quarter, to the top edge to maximize — with a preview of where it lands;
//   - a list of the open windows in the top bar (WindowsMenu), with what other
//     providers put there (the terminal dock's toggle, the hidden session panel).
//
// Windows live inside the main area: right of the icon rail, under the top bar, and
// clear of the session panel (the shell's inset).
//
// The content stays with whoever owns it. A window is a frame: its body is the
// owner's children, kept mounted while minimized (hidden, not unmounted), so a
// terminal's socket and an iframe's page survive it. Geometry is this browser's
// own; in a shared session the mirror (session/Mirror.jsx) is what shows it.

const Ctx = createContext(null)
const ApiCtx = createContext(null)
export const useWindowManager = () => useContext(Ctx)
// useWindowApi is the manager's commands alone — stable, so a caller that only opens,
// focuses or arranges windows is not re-rendered on every frame of a drag.
export const useWindowApi = () => useContext(ApiCtx)

const SNAP_EDGE = 14 // px from a screen edge that snaps
const SNAP_CORNER = 80 // px from a corner, along the edge, that makes it a quarter
const MIN_W = 320
const MIN_H = 180

// area is where windows live: the viewport less what the shell keeps for itself (insets:
// the icon rail on the left, the top bar, the session panel on the right).
const NO_INSET = { top: 0, right: 0, left: 0 }
const areaOf = (inset = NO_INSET) => ({
  x: inset.left || 0, y: inset.top, w: innerWidth - (inset.left || 0) - inset.right, h: innerHeight - inset.top,
})

// snapRect is the rectangle a snap zone stands for.
function snapRect(zone, a) {
  const hw = Math.round(a.w / 2), hh = Math.round(a.h / 2)
  switch (zone) {
    case 'max': return { x: a.x, y: a.y, w: a.w, h: a.h }
    case 'left': return { x: a.x, y: a.y, w: hw, h: a.h }
    case 'right': return { x: a.x + hw, y: a.y, w: a.w - hw, h: a.h }
    case 'tl': return { x: a.x, y: a.y, w: hw, h: hh }
    case 'tr': return { x: a.x + hw, y: a.y, w: a.w - hw, h: hh }
    case 'bl': return { x: a.x, y: a.y + hh, w: hw, h: a.h - hh }
    case 'br': return { x: a.x + hw, y: a.y + hh, w: a.w - hw, h: a.h - hh }
    default: return null
  }
}

// zoneAt is the snap zone under the pointer while dragging, if any.
function zoneAt(px, py, a) {
  const left = px <= a.x + SNAP_EDGE, right = px >= a.x + a.w - SNAP_EDGE
  const top = py <= a.y + SNAP_EDGE
  if (left || right) {
    if (py <= a.y + SNAP_CORNER) return left ? 'tl' : 'tr'
    if (py >= a.y + a.h - SNAP_CORNER) return left ? 'bl' : 'br'
    return left ? 'left' : 'right'
  }
  if (top) return 'max'
  return null
}

// clampRect keeps a window's title bar reachable and its left edge in the area: it can be
// pushed partly off the right side, never under the rail, above the top or below the bottom.
export function clampRect(r, a) {
  const KEEP = 80
  return {
    ...r,
    w: Math.max(MIN_W, Math.min(r.w, a.w)),
    h: Math.max(MIN_H, Math.min(r.h, a.h)),
    x: Math.min(Math.max(r.x, a.x), a.x + a.w - KEEP),
    y: Math.min(Math.max(r.y, a.y), a.y + a.h - 32),
  }
}

let cascadeN = 0

// ONTOP_Z lifts onTop windows into a band of their own inside the window layer: they
// still stack among themselves by order (the one touched last is in front), and every
// other window still takes focus when touched — it just cannot climb over them. order
// grows by one per focus, so it never reaches this.
const ONTOP_Z = 1_000_000
export const windowZ = (order, onTop) => (onTop ? ONTOP_Z + order : order)

// dragCursor holds one cursor over the whole page while a window is moved or resized.
// The pointer crosses terminals, buttons and text on the way, each with a cursor of its
// own, so setting it on <body> is not enough: index.css forces it on every element
// while html[data-wm-drag] is set. null puts the page's own cursors back.
const RESIZE_CURSOR = { n: 'ns-resize', s: 'ns-resize', e: 'ew-resize', w: 'ew-resize', ne: 'nesw-resize', sw: 'nesw-resize', nw: 'nwse-resize', se: 'nwse-resize' }
function dragCursor(cursor) {
  const el = document.documentElement
  if (cursor) {
    el.style.setProperty('--wm-drag-cursor', cursor)
    el.dataset.wmDrag = ''
  } else {
    el.style.removeProperty('--wm-drag-cursor')
    delete el.dataset.wmDrag
  }
}

export function WindowManagerProvider({ children }) {
  // wins: id -> { id, title, icon, rect, min, max, snap, order }
  //   rect is where the window is when it is neither maximized nor snapped; snap is
  //   the zone it is snapped to; order is its place in the stack (higher = front).
  const [wins, setWins] = useState({})
  const [extras, setExtras] = useState({}) // key -> { label, icon, active, onClick, title }
  // The shell's say: inset is the space it keeps clear (rail, top bar, session panel).
  const [shell, setShellState] = useState({ inset: NO_INSET })
  const insetRef = useRef(NO_INSET)
  insetRef.current = shell.inset
  const [preview, setPreview] = useState(null) // the snap preview rect while dragging
  const [dragging, setDragging] = useState(false)
  const [vp, setVp] = useState(0)
  const order = useRef(0)
  const layer = useRef(null)
  const [layerEl, setLayerEl] = useState(null)
  const winsRef = useRef(wins)
  winsRef.current = wins

  const area = useCallback(() => areaOf(insetRef.current), [])
  const setShell = useCallback((p) => setShellState((s) => {
    const n = { ...s, ...p }
    return n.inset.top === s.inset.top && n.inset.right === s.inset.right && (n.inset.left || 0) === (s.inset.left || 0) ? s : n
  }), [])

  // The shell's reserved space changed (the session
  // panel opened) or the browser was resized: every window is brought back inside
  // what is left. Maximized and snapped windows follow the area on their own (vp is
  // in the context value, so they re-render); this is for the rect each one goes back
  // to, which would otherwise keep edges past the viewport that nobody can grab.
  const refit = useCallback(() => setWins((ws) => {
    const a = areaOf(insetRef.current)
    // Pulled in, and narrowed or shortened to fit when it ran past the new edge.
    const fit = (r) => clampRect({
      ...r,
      w: r.x + r.w > a.x + a.w ? Math.max(MIN_W, a.x + a.w - Math.max(r.x, a.x)) : r.w,
      h: r.y + r.h > a.y + a.h ? Math.max(MIN_H, a.y + a.h - Math.max(r.y, a.y)) : r.h,
    }, a)
    let changed = false
    const out = {}
    for (const [k, w] of Object.entries(ws)) {
      const r = fit(w.rect)
      const same = r.x === w.rect.x && r.y === w.rect.y && r.w === w.rect.w && r.h === w.rect.h
      out[k] = same ? w : { ...w, rect: r }
      changed ||= !same
    }
    return changed ? out : ws
  }), [])

  useEffect(() => {
    const on = () => { setVp((n) => n + 1); refit() }
    addEventListener('resize', on)
    return () => removeEventListener('resize', on)
  }, [refit])

  useEffect(() => { refit() }, [shell.inset, refit])

  const patch = useCallback((id, p) => setWins((ws) => (ws[id] ? { ...ws, [id]: { ...ws[id], ...(typeof p === 'function' ? p(ws[id]) : p) } } : ws)), [])

  const register = useCallback((id, spec) => {
    setWins((ws) => {
      if (ws[id]) return { ...ws, [id]: { ...ws[id], title: spec.title, icon: spec.icon } }
      const a = areaOf(insetRef.current)
      const w = Math.min(spec.w || 720, a.w - 40)
      const h = Math.min(spec.h || 460, a.h - 40)
      const n = cascadeN++ % 8
      const rect = clampRect({
        x: spec.x ?? Math.round(a.x + Math.max(20, (a.w - w) / 2 - 120 + n * 32)),
        y: spec.y ?? Math.round(a.y + Math.max(12, (a.h - h) / 2 - 90 + n * 32)),
        w, h,
      }, a)
      return { ...ws, [id]: { id, title: spec.title, icon: spec.icon, rect, min: false, max: !!spec.max, snap: null, order: ++order.current } }
    })
  }, [])
  const unregister = useCallback((id) => setWins((ws) => {
    if (!ws[id]) return ws
    const { [id]: _, ...rest } = ws
    return rest
  }), [])

  const focus = useCallback((id) => {
    const w = winsRef.current[id]
    if (!w) return
    const top = Math.max(0, ...Object.values(winsRef.current).map((x) => x.order))
    if (w.order === top && !w.min) return
    patch(id, { order: ++order.current, min: false })
  }, [patch])
  const minimize = useCallback((id) => patch(id, { min: true }), [patch])
  const toggleMax = useCallback((id) => patch(id, (w) => ({ max: !(w.max || w.snap), snap: null, min: false })), [patch])
  const maximize = useCallback((id, on = true) => patch(id, { max: on, snap: null, min: false }), [patch])

  // The window at the front that is not minimized — what the windows list marks.
  const front = useMemo(() => {
    let best = null
    for (const w of Object.values(wins)) if (!w.min && (!best || w.order > best.order)) best = w
    return best?.id ?? null
  }, [wins])

  const setExtra = useCallback((key, item) => setExtras((es) => {
    if (!item) { const { [key]: _, ...rest } = es; return rest }
    return { ...es, [key]: item }
  }), [])

  useLayoutEffect(() => { setLayerEl(layer.current) }, [])

  const api = useMemo(() => ({
    register, unregister, patch, focus, minimize, maximize, toggleMax, setExtra,
    area, setPreview, setDragging, setShell,
  }), [register, unregister, patch, focus, minimize, maximize, toggleMax, setExtra, area, setShell])
  // vp is not read here: it makes a resized viewport a new value, so every Window
  // re-renders and re-reads area() for its maximized or snapped geometry.
  const value = useMemo(() => ({ ...api, wins, extras, front, layerEl }), // eslint-disable-line react-hooks/exhaustive-deps
    [api, wins, extras, front, layerEl, vp])

  return (
    <ApiCtx.Provider value={api}>
    <Ctx.Provider value={value}>
      {children}
      {/* One stacking context for every window: above the page and the terminal
          dock, below dialogs and menus (z-50 and up). The dock comes over it while
          it is in use — see dockUp in terminal/TerminalProvider.jsx. */}
      <div ref={layer} className={`pointer-events-none fixed inset-0 ${dragging ? 'wm-dragging' : ''}`} style={{ zIndex: 45 }} />
      {preview && (
        <div className="pointer-events-none fixed rounded-lg border-2 border-primary/70 bg-primary/10 transition-all"
          style={{ zIndex: 46, left: preview.x, top: preview.y, width: preview.w, height: preview.h }} />
      )}
    </Ctx.Provider>
    </ApiCtx.Provider>
  )
}

// Window is one managed window. Its owner keeps the content and says what closing
// means; the frame, the geometry and the stacking are the manager's.
//
//   id         stable for the window's life
//   title      the title bar and the windows list's label
//   icon       an element for both
//   size       { w, h } (and optionally x, y) for its first placement
//   header     extra title-bar controls (a browser window's toolbar), placed after
//              the title; a pointer-down on a button or input in it never drags
//   onClose    the close button; omitted, there is none
//   canClose   false greys the close button out, with closeTitle as the reason
//   menu       extra entries for the title bar's right-click menu: [{ label, onClick }]
//   bodyClass  classes for the body
//   private    the whole window is an empty box in a shared session's mirror
//   onTop      stays above windows without it while the user's terminalsOnTop
//              setting is on (terminals and both file managers pass it);
//              minimizing still hides it
//   onDragOver (x, y) on every move of a title-bar drag; true claims the pointer for a
//              drop of the owner's (a terminal tabbing into another), so no snap
//              zone is offered there
//   onDrop     (x, y) at the end of a drag onDragOver claimed; the window does not snap
const NO_WM = { register: () => {}, unregister: () => {}, wins: {}, layerEl: null, area: () => areaOf() }

export function Window({ id, title, icon, size, header, onClose, canClose = true, closeTitle, menu, bodyClass = '', private: priv, onTop = false, onDragOver, onDrop, children }) {
  const wm = useWindowManager() || NO_WM // outside the provider (a render check) it draws nothing
  const { settings } = useSettings()
  const pinned = onTop && settings.terminalsOnTop !== 'off'
  const { register, unregister } = wm
  const w = wm.wins[id]
  const drag = useRef(null)
  const [ctx, setCtx] = useState(null)
  // The drop handlers as of this render, for the listeners below that outlive it.
  const dropRef = useRef(null)
  dropRef.current = { onDragOver, onDrop }

  useEffect(() => {
    register(id, { title, icon, ...size })
  }, [id, title]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => () => unregister(id), [id, unregister])
  // A window closed mid-drag must not leave the page's cursor grabbing.
  useEffect(() => () => { if (drag.current) dragCursor(null) }, [])

  const a = wm.area()
  const geo = !w ? null : w.max ? snapRect('max', a) : w.snap ? snapRect(w.snap, a) : w.rect

  useEffect(() => {
    const move = (e) => {
      const d = drag.current
      if (!d) return
      const dx = e.clientX - d.sx, dy = e.clientY - d.sy
      if (d.kind === 'move') {
        if (!d.moved && Math.abs(dx) + Math.abs(dy) < 4) return
        let base = d.rect
        if (!d.moved && d.fromSnap) {
          // Dragging a maximized or snapped window out restores its size, under the
          // pointer at the same proportion along the title bar.
          const fx = (d.sx - d.geo.x) / d.geo.w
          base = { ...d.rect, x: d.sx - fx * d.rect.w, y: d.sy - 12 }
          d.rect = base
          wm.patch(id, { max: false, snap: null })
        }
        // Grabbing from the first real movement, not the press — a click on the
        // title bar should not flicker the cursor.
        if (!d.moved) dragCursor('grabbing')
        d.moved = true
        d.claimed = !!dropRef.current.onDragOver?.(e.clientX, e.clientY)
        const zone = d.claimed ? null : zoneAt(e.clientX, e.clientY, wm.area())
        d.zone = zone
        wm.setPreview(zone ? snapRect(zone, wm.area()) : null)
        wm.patch(id, { rect: clampRect({ ...base, x: base.x + dx, y: base.y + dy }, wm.area()) })
      } else {
        const r = { ...d.rect }
        const ed = d.edge
        if (ed.includes('e')) r.w = Math.max(MIN_W, d.rect.w + dx)
        if (ed.includes('s')) r.h = Math.max(MIN_H, d.rect.h + dy)
        if (ed.includes('w')) { const nw = Math.max(MIN_W, d.rect.w - dx); r.x = d.rect.x + d.rect.w - nw; r.w = nw }
        if (ed.includes('n')) { const nh = Math.max(MIN_H, d.rect.h - dy); r.y = Math.max(0, d.rect.y + d.rect.h - nh); r.h = d.rect.y + d.rect.h - r.y }
        wm.patch(id, { rect: r })
      }
    }
    const up = (e) => {
      const d = drag.current
      if (!d) return
      drag.current = null
      wm.setDragging(false)
      wm.setPreview(null)
      dragCursor(null)
      document.body.style.userSelect = ''
      if (d.kind === 'move' && d.moved && d.claimed) {
        dropRef.current.onDrop?.(e.clientX, e.clientY)
        return
      }
      if (d.kind === 'move' && d.moved && d.zone) {
        if (d.zone === 'max') wm.patch(id, { max: true, snap: null })
        else wm.patch(id, { snap: d.zone })
      }
    }
    addEventListener('pointermove', move)
    addEventListener('pointerup', up)
    // A drag the browser takes away (a touch turned into a scroll, the window losing the
    // pointer) ends the same way, or the cursor would stay grabbing.
    addEventListener('pointercancel', up)
    return () => { removeEventListener('pointermove', move); removeEventListener('pointerup', up); removeEventListener('pointercancel', up) }
  }, [id, wm])

  if (!w || !wm.layerEl) return null

  const start = (kind, edge) => (e) => {
    if (e.button !== 0) return
    if (kind === 'move' && e.target.closest('button, input, select, textarea, a, [data-no-drag]')) return
    if (kind === 'resize' && (w.max || w.snap)) {
      // Resizing a snapped window starts from where it is on screen.
      wm.patch(id, { rect: geo, max: false, snap: null })
    }
    e.preventDefault()
    if (kind === 'resize') dragCursor(RESIZE_CURSOR[edge])
    document.body.style.userSelect = 'none'
    wm.setDragging(true)
    drag.current = { kind, edge, sx: e.clientX, sy: e.clientY, rect: (kind === 'resize' && (w.max || w.snap)) ? geo : w.rect,
      geo, fromSnap: !!(w.max || w.snap) }
  }

  const fullish = w.max
  const btn = 'flex h-6 w-6 items-center justify-center rounded text-muted hover:bg-surface hover:text-fg'
  const ctxItems = [
    ...(menu || []),
    { label: w.max ? 'Restore' : 'Maximize', onClick: () => wm.toggleMax(id) },
    { label: 'Minimize', onClick: () => wm.minimize(id) },
    { label: 'Snap left', onClick: () => wm.patch(id, { snap: 'left', max: false }) },
    { label: 'Snap right', onClick: () => wm.patch(id, { snap: 'right', max: false }) },
    ...(onClose && canClose ? [{ label: 'Close', onClick: onClose, danger: true }] : []),
  ]
  const edges = ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw']
  const edgeStyle = {
    n: 'top-0 inset-x-2 h-1.5 cursor-ns-resize', s: 'bottom-0 inset-x-2 h-1.5 cursor-ns-resize',
    e: 'right-0 inset-y-2 w-1.5 cursor-ew-resize', w: 'left-0 inset-y-2 w-1.5 cursor-ew-resize',
    ne: 'right-0 top-0 h-3 w-3 cursor-nesw-resize', nw: 'left-0 top-0 h-3 w-3 cursor-nwse-resize',
    se: 'right-0 bottom-0 h-3 w-3 cursor-nwse-resize', sw: 'left-0 bottom-0 h-3 w-3 cursor-nesw-resize',
  }
  const active = wm.front === id
  // Depth says which window has focus: the front one is lifted (the deepest shadow, a
  // rim and a title bar washed in the primary), the rest sit back on a lighter shadow
  // with their titles muted. Their content is NOT dimmed — a log you are reading in a
  // second window has to stay readable while you type in the first. (.wm-front is in
  // index.css, where the flat Industrial look can keep the rim and drop the shadow.)

  return createPortal(
    <div
      data-wm-window={id}
      data-mirror-private={priv ? '' : undefined}
      className={`wm-open pointer-events-auto absolute flex flex-col overflow-hidden border bg-surface transition-shadow duration-150 ${fullish ? '' : 'rounded-lg'} ${active ? 'wm-front border-primary/40' : 'shadow-lg'}`}
      style={{ left: geo.x, top: geo.y, width: geo.w, height: geo.h, zIndex: windowZ(w.order, pinned), visibility: w.min ? 'hidden' : 'visible' }}
      aria-hidden={w.min}
      onPointerDownCapture={() => wm.focus(id)}
    >
      <div
        className={`flex shrink-0 items-center gap-1.5 border-b px-2 py-1 ${active ? '' : 'bg-surface'}`}
        style={{ cursor: 'default', touchAction: 'none', background: active ? 'color-mix(in srgb, var(--primary) 9%, var(--surface2))' : undefined }}
        onPointerDown={start('move')}
        onDoubleClick={(e) => { if (!e.target.closest('button, input, select, textarea, a')) wm.toggleMax(id) }}
        onContextMenu={(e) => { e.preventDefault(); setCtx({ x: e.clientX, y: e.clientY }) }}
      >
        {icon && <span className={`shrink-0 ${active ? 'text-primary' : 'text-muted'}`}>{icon}</span>}
        <span className={`truncate text-xs font-medium ${active ? 'text-fg' : 'text-muted'} ${header ? 'mr-2 max-w-[220px] shrink-0' : 'min-w-0 flex-1'}`}>{title}</span>
        {header}
        <button className={btn} title="Minimize" onClick={() => wm.minimize(id)}><Icon.Minus size={13} /></button>
        <button className={btn} title={w.max || w.snap ? 'Restore' : 'Maximize'} onClick={() => wm.toggleMax(id)}>
          {w.max || w.snap ? <Icon.Minimize size={12} /> : <Icon.Maximize size={12} />}
        </button>
        {onClose && (
          <button className={`${btn} hover:!text-danger disabled:cursor-not-allowed disabled:opacity-30`} title={canClose ? 'Close' : closeTitle}
            disabled={!canClose} onClick={onClose}>✕</button>
        )}
      </div>
      <div className={`relative min-h-0 flex-1 ${bodyClass}`}>{children}</div>
      {!fullish && edges.map((ed) => (
        <div key={ed} className={`absolute z-10 ${edgeStyle[ed]}`} style={{ touchAction: 'none' }} onPointerDown={start('resize', ed)} />
      ))}
      {ctx && <MenuAt at={ctx} items={ctxItems} onClose={() => setCtx(null)} />}
    </div>,
    wm.layerEl,
  )
}

function MenuAt({ at, items, onClose }) {
  return createPortal(
    <>
      <div className="fixed inset-0 z-[80]" onPointerDown={onClose} onContextMenu={(e) => { e.preventDefault(); onClose() }} />
      <div className="fixed z-[81] min-w-[170px] rounded-md border bg-surface py-1 text-xs shadow-xl"
        style={{ left: Math.min(at.x, innerWidth - 180), top: Math.min(at.y, innerHeight - 30 * items.length - 12) }}>
        {items.map((it) => (
          <button key={it.label} onClick={() => { it.onClick(); onClose() }}
            className={`block w-full px-3 py-1.5 text-left ${it.danger ? 'text-muted hover:bg-danger/10 hover:text-danger' : 'text-fg hover:bg-surface2'}`}>
            {it.label}
          </button>
        ))}
      </div>
    </>,
    document.body,
  )
}

// WindowsMenu is the top bar's list of open windows: a count, and a menu with a row per
// window (click to bring it forward, or to minimize the one in front) and what other
// providers put there (the terminal dock's toggle, the hidden session panel). Nothing while
// there is nothing to list.
export function WindowsMenu() {
  const wm = useWindowManager()
  const [open, setOpen] = useState(false)
  const ref = useRef(null)
  useEffect(() => {
    if (!open) return
    const down = (e) => { if (!ref.current?.contains(e.target)) setOpen(false) }
    const key = (e) => { if (e.key === 'Escape') setOpen(false) }
    addEventListener('pointerdown', down, true)
    addEventListener('keydown', key)
    return () => { removeEventListener('pointerdown', down, true); removeEventListener('keydown', key) }
  }, [open])
  if (!wm) return null
  const list = Object.values(wm.wins).sort((a, b) => a.id.localeCompare(b.id, undefined, { numeric: true }))
  const extras = Object.entries(wm.extras || {})
  const n = list.length + extras.length
  if (!n) return null
  return (
    <div ref={ref} className="relative">
      <button type="button" onClick={() => setOpen((v) => !v)} aria-expanded={open} aria-haspopup="menu"
        aria-label={`Open windows: ${n}`}
        className={`flex h-8 items-center gap-1.5 rounded-[9px] border px-2.5 text-xs font-medium ${open ? 'bg-surface2 text-fg' : 'bg-fg/[0.03] text-muted hover:text-fg'}`}>
        <Icon.PopOut size={14} /> <span className="tabular-nums">{n}</span>
      </button>
      {open && (
        <div role="menu" aria-label="Open windows" className="absolute right-0 z-20 mt-2 w-72 rounded-[14px] border bg-surface/95 p-1.5 shadow-xl backdrop-blur-xl">
          {extras.map(([k, x]) => (
            <button key={k} role="menuitem" type="button" title={x.title} onClick={() => { x.onClick(); setOpen(false) }}
              className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm ${x.active ? 'text-primary' : 'text-fg'} hover:bg-surface2`}>
              <span className="shrink-0 text-muted">{x.icon}</span><span className="truncate">{x.label}</span>
            </button>
          ))}
          {extras.length > 0 && list.length > 0 && <div className="my-1 border-t" />}
          {list.map((w) => {
            const on = wm.front === w.id
            return (
              <button key={w.id} role="menuitem" type="button" title={w.title}
                onClick={() => { if (on) wm.minimize(w.id); else wm.focus(w.id); setOpen(false) }}
                className={`flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm hover:bg-surface2 ${w.min ? 'text-muted' : 'text-fg'}`}>
                {w.icon && <span className="shrink-0 text-muted">{w.icon}</span>}
                <span className="min-w-0 flex-1 truncate">{w.title}</span>
                <span className="shrink-0 text-[11px] text-muted">{on ? 'in front' : w.min ? 'minimized' : ''}</span>
              </button>
            )
          })}
        </div>
      )}
    </div>
  )
}

// useTaskbarItem puts one entry of the caller's in the top bar's WindowsMenu while item is set.
export function useTaskbarItem(key, item) {
  const wm = useWindowManager()
  const setExtra = wm?.setExtra
  const sig = item ? `${item.label}|${item.active}|${item.title}` : ''
  const ref = useRef(item)
  ref.current = item
  useEffect(() => {
    if (!setExtra) return undefined
    if (!ref.current) { setExtra(key, null); return undefined }
    setExtra(key, { ...ref.current, onClick: () => ref.current?.onClick() })
    return () => setExtra(key, null)
  }, [key, sig, setExtra]) // eslint-disable-line react-hooks/exhaustive-deps
}
