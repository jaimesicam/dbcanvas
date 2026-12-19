import { Fragment, createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../components/Icons.jsx'
import { useDialog } from '../components/Dialog.jsx'
import { pageAddress, stackSection } from '../lib/route.js'
import { useTerminalDark } from '../lib/terminalTheme.js'
import { TERM_FONT_DEFAULT, TERM_FONT_SIZES, setTermFontSize, stepFontSize, useTermFontSize } from '../lib/terminalFont.js'

// Dock.jsx — working windows: node terminals, the file managers, node web UIs and VNC desktops,
// and copies onto nodes, each a tab of a floating window inside the page (right of the rail,
// below the top bar). Nothing is docked under the page any more; the name stays because every
// surface still says <DockPanel>.
//
//   Terminals share a window: a new console joins the front terminal window as a tab. A tab
//   dragged out of its strip becomes a window of its own; a tab or a window dropped on another
//   window's tab strip merges into it ("Release to merge"). Split shows two tabs side by side.
//   Snap puts a window on the left or right half, the bottom half, or the whole page.
//   The file manager opens in a window of its own at about 70% of the page. Web UIs and VNC
//   desktops open at about 90%, and a second one joins the same window as a tab.
//   Every kind of window opens where and as big as the last one of its kind was left, in this
//   browser.
//
// Terminal windows go with you: they show on every page, so a node's shell is at hand from the
// Query Runner or Diagnose without going back to Stacks. Every other window belongs to where its
// surfaces were opened — a page, and on Database Stacks the stack: it hides when you leave and is
// back when you return. Minimised, a window is only in the top bar's list (DockMenu), where
// picking it brings it back.
//
// The owner of a surface keeps its content and renders a <DockPanel>; the windows are the frame.
// The content is portalled into a holder element that is placed in the window layer once and
// never moved or removed while the surface is open — an iframe that is moved in the DOM reloads,
// and a node's web UI must not lose its page (or its login) because its tab was hidden, merged
// or dragged into another window. A holder is only positioned over the window it is shown in.

const DockCtx = createContext(null)
export const useDock = () => useContext(DockCtx)

// inScope reports whether a surface (or a window) shows where the user is now. Terminals show
// everywhere.
export const inScope = (p, scope) => p.kind === 'term' || (p.page === scope.page && (scope.page !== 'stack-designer' || (p.stackId ?? null) === (scope.stackId ?? null)))

// addressOf is where a surface lives, as the address that shows it.
export const addressOf = (p) => (p.page === 'stack-designer' && p.stackId != null ? pageAddress('stack-designer', stackSection(p.stackId)) : pageAddress(p.page))

// kindOf is what a surface is, from its id: it decides the window it joins and its first size.
export const kindOf = (id) => (id.startsWith('term:') ? 'term' : id.startsWith('files:') ? 'files' : 'web')
// Kinds whose surfaces join one window as tabs; a file manager has a window of its own.
const JOINS = new Set(['term', 'web'])

// Where a kind first opens, as fractions of the page area: terminals low and wide, files at
// ~70% of the page, web UIs and desktops at ~90%.
export const DEFAULT_RECT = {
  term: { x: 0.1, y: 0.38, w: 0.62, h: 0.56 },
  files: { x: 0.15, y: 0.13, w: 0.7, h: 0.74 },
  web: { x: 0.05, y: 0.05, w: 0.9, h: 0.9 },
}
const RECT_KEY = 'dbcanvas-window-rects'
const loadRects = () => { try { return JSON.parse(localStorage.getItem(RECT_KEY) || '{}') } catch { return {} } }
const saveRect = (kind, r) => { try { localStorage.setItem(RECT_KEY, JSON.stringify({ ...loadRects(), [kind]: r })) } catch { /* not kept */ } }

const STRIP = 40 // the window's tab strip
const HEAD = 32 // a surface's own toolbar row (a browser's address bar), under the strip
const PANE_LABEL = 26 // split, each pane's name row
const MIN_W = 320
const MIN_H = 200

// clampRect keeps a window (fractions) inside the page area and at least its minimum size.
export function clampRect(r, W, H) {
  const w = Math.min(1, Math.max(r.w, W ? MIN_W / W : 0.2))
  const h = Math.min(1, Math.max(r.h, H ? MIN_H / H : 0.2))
  return { x: Math.min(Math.max(0, r.x), 1 - w), y: Math.min(Math.max(0, r.y), 1 - h), w, h }
}

// pxOf is a window's rectangle on the page area W × H, by its mode. split is where the snapped
// halves meet (fractions of the page): left and right share x, the bottom half starts at y.
export const SPLIT = { x: 0.5, y: 0.5 }
export function pxOf(win, W, H, split = SPLIT) {
  if (win.mode === 'full') return { x: 0, y: 0, w: W, h: H }
  if (win.mode === 'left') return { x: 0, y: 0, w: W * split.x, h: H }
  if (win.mode === 'right') return { x: W * split.x, y: 0, w: W * (1 - split.x), h: H }
  if (win.mode === 'bottom') return { x: 0, y: H * split.y, w: W, h: H * (1 - split.y) }
  const r = win.rect
  return { x: r.x * W, y: r.y * H, w: r.w * W, h: r.h * H }
}

// resizeRect is a free window's rectangle (fractions) after its edges ('l', 'r', 't', 'b', or a
// corner's two) moved by dx, dy (fractions): never below its minimum size, never off the page,
// and the edge not dragged stays put.
export function resizeRect(r, edges, dx, dy, W, H) {
  const minW = W ? MIN_W / W : 0.2
  const minH = H ? MIN_H / H : 0.2
  let { x, y, w, h } = r
  if (edges.includes('l')) { const nx = Math.max(0, Math.min(x + dx, x + w - minW)); w += x - nx; x = nx }
  if (edges.includes('r')) w = Math.max(minW, Math.min(w + dx, 1 - x))
  if (edges.includes('t')) { const ny = Math.max(0, Math.min(y + dy, y + h - minH)); h += y - ny; y = ny }
  if (edges.includes('b')) h = Math.max(minH, Math.min(h + dy, 1 - y))
  return { x, y, w, h }
}

// handlesOf is where a window's resize handles go: [edges, box, cursor] for the four edges (10 px,
// half outside the window) and the four corners (20 px square, on the corner).
const EDGE_WORD = { t: 'top edge', b: 'bottom edge', l: 'left edge', r: 'right edge', tl: 'top left corner', tr: 'top right corner', bl: 'bottom left corner', br: 'bottom right corner' }
export function handlesOf(r) {
  const E = 10, C = 20
  return [
    ['t', { x: r.x + C / 2, y: r.y - E / 2, w: r.w - C, h: E }, 'ns-resize'],
    ['b', { x: r.x + C / 2, y: r.y + r.h - E / 2, w: r.w - C, h: E }, 'ns-resize'],
    ['l', { x: r.x - E / 2, y: r.y + C / 2, w: E, h: r.h - C }, 'ew-resize'],
    ['r', { x: r.x + r.w - E / 2, y: r.y + C / 2, w: E, h: r.h - C }, 'ew-resize'],
    ['tl', { x: r.x - C / 2, y: r.y - C / 2, w: C, h: C }, 'nwse-resize'],
    ['br', { x: r.x + r.w - C / 2, y: r.y + r.h - C / 2, w: C, h: C }, 'nwse-resize'],
    ['tr', { x: r.x + r.w - C / 2, y: r.y - C / 2, w: C, h: C }, 'nesw-resize'],
    ['bl', { x: r.x - C / 2, y: r.y + r.h - C / 2, w: C, h: C }, 'nesw-resize'],
  ]
}

// sharedEdge is the edge of a snapped window it shares with the other half ('r' of the left half,
// 'l' of the right, 't' of the bottom): dragging it moves the split, resizing both.
export const sharedEdge = (mode) => ({ left: 'r', right: 'l', bottom: 't' }[mode] || null)

// shownOf is the tabs a window shows: its active one, and when split a second one beside it —
// the one shown with it before (other), else its neighbour — the two in the strip's order.
export function shownOf(win) {
  if (!(win.split && win.tabs.length > 1)) return [win.active]
  const i = win.tabs.indexOf(win.active)
  const other = win.other && win.other !== win.active && win.tabs.includes(win.other)
    ? win.other : win.tabs[i + 1 < win.tabs.length ? i + 1 : i - 1]
  return [win.active, other].sort((a, b) => win.tabs.indexOf(a) - win.tabs.indexOf(b))
}

// choose makes id a window's active tab. Split, a tab already in a pane keeps the pair as it is;
// another one takes the place of the pane that was not active, beside the one that was.
export function choose(win, id) {
  if (win.active === id) return win
  const shown = shownOf(win)
  const other = shown.includes(id) ? shown.find((t) => t !== id) : win.active
  return { ...win, active: id, other }
}

// insertAt puts tabs into a strip at index at (the end when at is left out).
export function insertAt(list, tabs, at) {
  const i = at == null ? list.length : Math.max(0, Math.min(list.length, at))
  return [...list.slice(0, i), ...tabs, ...list.slice(i)]
}

let winSeq = 0
const newWinId = () => `w${++winSeq}`

export function DockProvider({ children }) {
  const [panels, setPanels] = useState([]) // [{ id, kind, title, status, canClose, closeTitle, page, stackId }]
  const [wins, setWins] = useState([]) // [{ id, kind, tabs: [ids], active, other, split, rect, mode, min, z, page, stackId }]
  const [scope, setScopeState] = useState({ page: '', stackId: null })
  const [split, setSplit] = useState(SPLIT) // where snapped halves meet
  const scopeRef = useRef(scope)
  scopeRef.current = scope
  const [extras, setExtras] = useState({}) // key -> { label, icon, active, onClick, title } (the session panel)
  const slots = useRef(new Map()) // id -> { body, head } holder elements
  const handlers = useRef(new Map()) // id -> { onClose, icon }
  const zTop = useRef(1)

  const setScope = useCallback((s) => setScopeState((cur) => (cur.page === s.page && (cur.stackId ?? null) === (s.stackId ?? null) ? cur : { page: s.page, stackId: s.stackId ?? null })), [])

  // Whether terminals are dark now (lib/terminalTheme.js): their windows and slots wear the dark
  // palette then, and the page's own otherwise.
  const termDark = useTerminalDark()
  const termDarkRef = useRef(termDark)
  termDarkRef.current = termDark
  useEffect(() => {
    for (const [id, s] of slots.current) {
      if (kindOf(id) !== 'term') continue
      for (const el of [s.body, s.head]) { if (termDark) el.dataset.theme = 'dark'; else delete el.dataset.theme }
    }
  }, [termDark])
  const slotsFor = useCallback((id) => {
    let s = slots.current.get(id)
    if (!s) {
      const body = document.createElement('div')
      body.style.cssText = 'position:absolute;display:none;overflow:hidden'
      body.dataset.dockBody = id
      body.addEventListener('pointerdown', () => pressRef.current?.(id), true)
      const head = document.createElement('div')
      head.style.cssText = 'position:absolute;display:none;min-width:0'
      head.dataset.dockHead = id
      // A terminal is dark when terminals are (Always dark, or the Dark theme); everything else
      // follows the theme.
      if (kindOf(id) === 'term' && termDarkRef.current) { body.dataset.theme = 'dark'; head.dataset.theme = 'dark' }
      s = { body, head }
      slots.current.set(id, s)
    }
    return s
  }, [])
  const slotOf = useCallback((id) => slots.current.get(id), [])

  // register adds a surface where the user is now (or where place says), in the front window of
  // its kind there when its kind joins, else in a window of its own.
  const register = useCallback((id, meta) => {
    const sc = scopeRef.current
    const place = { page: meta.page ?? sc.page, stackId: meta.stackId !== undefined ? meta.stackId : (meta.page ? null : sc.stackId) }
    const kind = kindOf(id)
    const p = { id, kind, ...meta, ...place }
    setPanels((ps) => (ps.some((x) => x.id === id) ? ps : [...ps, p]))
    setWins((ws) => {
      if (ws.some((w) => w.tabs.includes(id))) return ws
      const z = ++zTop.current
      // A window belongs where its first surface was opened (its own page and stackId).
      const sameScope = (w) => inScope(w, { page: place.page, stackId: place.stackId })
      if (JOINS.has(kind)) {
        const front = ws.filter((w) => w.kind === kind && !w.min && sameScope(w)).sort((a, b) => b.z - a.z)[0]
        if (front) return ws.map((w) => (w === front ? { ...choose({ ...w, tabs: [...w.tabs, id] }, id), z } : w))
      }
      // A file manager beside another one is offset, so the two are not exactly on top of each other.
      const others = ws.filter((w) => w.kind === kind && sameScope(w)).length
      const base = loadRects()[kind] || DEFAULT_RECT[kind]
      const rect = clampRect({ ...base, x: base.x + others * 0.03, y: base.y + others * 0.03 }, 0, 0)
      return [...ws, { id: newWinId(), kind, tabs: [id], active: id, split: false, rect, mode: 'free', min: false, z, ...place }]
    })
  }, [])
  const update = useCallback((id, meta) => setPanels((ps) => ps.map((p) => {
    if (p.id !== id) return p
    const n = { ...p, ...meta }
    return Object.keys(meta).every((k) => p[k] === n[k]) ? p : n
  })), [])
  const unregister = useCallback((id) => {
    setPanels((ps) => ps.filter((p) => p.id !== id))
    setWins((ws) => ws.flatMap((w) => {
      if (!w.tabs.includes(id)) return [w]
      const tabs = w.tabs.filter((t) => t !== id)
      if (!tabs.length) return []
      return [{ ...w, tabs, active: w.active === id ? (w.other && tabs.includes(w.other) ? w.other : tabs[Math.max(0, w.tabs.indexOf(id) - 1)]) : w.active, split: w.split && tabs.length > 1 }]
    }))
    const s = slots.current.get(id)
    if (s) { s.body.remove(); s.head.remove(); slots.current.delete(id) }
    handlers.current.delete(id)
  }, [])

  // show brings a surface's tab forward in its window, the window to the front and out of the list.
  const show = useCallback((id) => {
    setWins((ws) => ws.map((w) => (w.tabs.includes(id) ? { ...choose(w, id), min: false, z: ++zTop.current } : w)))
  }, [])
  // press is a pointer going down in a surface: split, the pane pressed becomes the active one
  // (the keyboard is there now), and its window comes to the front.
  const press = useCallback((id) => setWins((ws) => {
    const w = ws.find((x) => x.tabs.includes(id))
    if (!w || (w.active === id && w.z === zTop.current)) return ws
    const z = w.z === zTop.current ? w.z : ++zTop.current
    return ws.map((x) => (x === w ? { ...choose(x, id), z } : x))
  }), [])
  const pressRef = useRef(press)
  pressRef.current = press
  // focusSoon gives a surface the keyboard once its holder is on screen (a tab just chosen is
  // still hidden until the window layer places it): its owner's onFocus, tried for a few frames.
  // Once in, it watches a few more ticks: a window brought back re-renders round it, and focus
  // that fell to the page meanwhile is put back — focus the user moved somewhere else is left there.
  const focusSoon = useCallback((id) => {
    let tries = 0
    let held = 0
    const go = () => {
      const s = slots.current.get(id)
      const f = handlers.current.get(id)?.focus
      if (!s || !f) return
      const at = document.activeElement
      const inside = s.body.contains(at)
      if (held && !inside && at && at !== document.body) return // the user went elsewhere
      if (!inside && s.body.style.display !== 'none' && s.body.isConnected) f()
      if (s.body.contains(document.activeElement)) held++
      if (held >= 8) return
      if (++tries < 60) setTimeout(go, 16)
    }
    // Timers, not animation frames: a tab chosen in a page that is not drawing (a background
    // tab) still gets the keyboard when it is shown, and the holder is placed by then anyway.
    setTimeout(go, 16)
  }, [])
  // focusTab is choosing a tab: shown, its window in front, and the keyboard in it.
  const focusTab = useCallback((id) => { show(id); focusSoon(id) }, [show, focusSoon])

  // Window operations, for the window layer.
  const patchWin = useCallback((wid, p) => setWins((ws) => ws.map((w) => (w.id === wid ? { ...w, ...(typeof p === 'function' ? p(w) : p) } : w))), [])
  const front = useCallback((wid) => setWins((ws) => {
    const w = ws.find((x) => x.id === wid)
    if (!w || w.z === zTop.current) return ws
    const z = ++zTop.current
    return ws.map((x) => (x.id === wid ? { ...x, z } : x))
  }), [])
  // moveTab puts a tab elsewhere in its own window's strip, into another window (merging), or,
  // with no target, into a new window at rect. at is the drop position among the target's tabs as
  // drawn (the moved tab still counted where it was); left out, the tab goes at the end.
  const moveTab = useCallback((tab, toWin, rect, at) => setWins((ws) => {
    const from = ws.find((w) => w.tabs.includes(tab))
    if (!from) return ws
    if (from.id === toWin) {
      const i = from.tabs.indexOf(tab)
      const to = Math.max(0, Math.min(from.tabs.length - 1, at == null ? from.tabs.length - 1 : at > i ? at - 1 : at))
      if (to === i) return ws
      const tabs = from.tabs.filter((t) => t !== tab)
      tabs.splice(to, 0, tab)
      return ws.map((w) => (w === from ? choose({ ...w, tabs }, tab) : w))
    }
    const z = ++zTop.current
    let out = ws.flatMap((w) => {
      if (w !== from) return [w]
      const tabs = w.tabs.filter((t) => t !== tab)
      return tabs.length ? [{ ...w, tabs, active: w.active === tab ? tabs[0] : w.active, split: w.split && tabs.length > 1 }] : []
    })
    if (toWin) out = out.map((w) => (w.id === toWin ? { ...choose({ ...w, tabs: insertAt(w.tabs, [tab], at) }, tab), min: false, z } : w))
    else out = [...out, { id: newWinId(), kind: from.kind, tabs: [tab], active: tab, split: false, rect, mode: 'free', min: false, z, page: from.page, stackId: from.stackId }]
    return out
  }), [])
  // mergeWin puts every tab of one window into another, at the drop position (else at the end).
  const mergeWin = useCallback((fromWin, toWin, at) => setWins((ws) => {
    const from = ws.find((w) => w.id === fromWin)
    if (!from || fromWin === toWin) return ws
    const z = ++zTop.current
    return ws.filter((w) => w.id !== fromWin).map((w) => (w.id === toWin ? { ...choose({ ...w, tabs: insertAt(w.tabs, from.tabs, at) }, from.active), z } : w))
  }), [])
  const rememberRect = useCallback((kind, rect) => saveRect(kind, rect), [])

  const setExtra = useCallback((key, item) => setExtras((es) => {
    if (!item) { const { [key]: _, ...rest } = es; return rest }
    return { ...es, [key]: item }
  }), [])

  const value = useMemo(() => ({
    panels, wins, scope, setScope, register, update, unregister, show, focusSoon, focusTab, slotsFor, slotOf, handlers, extras, setExtra,
    patchWin, front, moveTab, mergeWin, rememberRect, split, setSplit, termDark,
  }), [termDark, split, panels, wins, scope, setScope, register, update, unregister, show, focusSoon, focusTab, slotsFor, slotOf, extras, setExtra, patchWin, front, moveTab, mergeWin, rememberRect])
  return <DockCtx.Provider value={value}>{children}</DockCtx.Provider>
}

// DockPanel is one working surface: a tab of a window while it is mounted.
//
//   id         stable for the surface's life; its prefix (term:, files:) is its kind
//   title      the surface's name: the top bar list's, and the tab's unless tab is given
//   tab, tip   a shorter label for the tab ("galera02 (2)") and the tooltip that names it in full
//   icon       an element for the tab
//   status     'connected' | 'connecting' | 'error' | 'closed', drawn as a dot (terminals)
//   header     controls for the surface (a browser's address bar), in a row under the tab strip
//              while its tab is shown
//   onClose    the tab's close button; canClose false greys it out, closeTitle says why
//   onFocus    gives the surface the keyboard (a terminal's xterm), when its tab is chosen
//   page, stackId  where it belongs, when not where the user is now (a shared terminal)
export function DockPanel({ id, title, tab, tip, icon, status, header, onClose, onFocus, canClose = true, closeTitle, page, stackId, children }) {
  const dock = useDock()
  const slots = dock ? dock.slotsFor(id) : null
  if (dock) dock.handlers.current.set(id, { onClose, icon, hasHead: !!header, focus: onFocus })
  useLayoutEffect(() => {
    if (!dock) return undefined
    dock.register(id, { title, tab, tip, status, canClose, closeTitle, page, stackId })
    return () => dock.unregister(id)
  }, [id]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { dock?.update(id, { title, tab, tip, status, canClose, closeTitle }) }, [id, title, tab, tip, status, canClose, closeTitle]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!dock) return null // outside the provider (a render check) it draws nothing
  return (
    <>
      {createPortal(children, slots.body)}
      {header ? createPortal(<div className={`flex h-full min-w-0 items-center gap-1 border-b px-2 ${kindOf(id) === 'term' && dock.termDark ? 'border-white/10 bg-[#15151F]' : 'bg-surface2 text-fg'}`}>{header}</div>, slots.head) : null}
    </>
  )
}

const DOT = { connected: 'bg-success', error: 'bg-danger', closed: 'bg-danger', connecting: 'bg-warning' }

// A window's chrome: DARK for terminals while they are dark (lib/terminalTheme.js), THEMED (the
// page's tokens) for the rest, and for terminals in a light theme that follows it.
const DARK = {
  win: 'border-white/10 bg-[#0E0E16]', strip: 'border-white/[0.07] bg-[#15151F]',
  tabOn: 'bg-white/[0.09] text-[#EDEBF7]', tabOff: 'text-[#8B88A3] hover:text-[#EDEBF7]', faint: 'text-[#7C7994]',
  btn: 'flex h-7 w-7 items-center justify-center rounded-lg text-[#A19DB8] hover:bg-white/10 hover:text-white',
  btnTone: 'text-[#A19DB8] hover:bg-white/10', on: 'bg-[#8B7BFF]/20 text-[#C9C1FF]',
  menu: 'border-white/10 bg-[#15151F] text-[#EDEBF7]', hover: 'hover:bg-white/10', rule: 'bg-white/10',
  paneRow: 'border-white/[0.05] bg-white/[0.03]', paneOn: 'text-[#C9C1FF] shadow-[inset_0_2px_0_#8B7BFF]', paneOff: 'text-[#8B88A3] hover:text-[#EDEBF7]',
}
const THEMED = {
  win: 'border-border bg-surface', strip: 'border-border bg-surface2',
  tabOn: 'bg-fg/[0.07] text-fg', tabOff: 'text-muted hover:text-fg', faint: 'text-muted',
  btn: 'flex h-7 w-7 items-center justify-center rounded-lg text-muted hover:bg-fg/[0.07] hover:text-fg',
  btnTone: 'text-muted hover:bg-fg/[0.07]', on: 'bg-primary-soft text-primary',
  menu: 'border-border bg-surface text-fg', hover: 'hover:bg-surface2', rule: 'bg-border',
  paneRow: 'border-border bg-fg/[0.02]', paneOn: 'text-primary shadow-[inset_0_2px_0_var(--primary)]', paneOff: 'text-muted hover:text-fg',
}

// panesOf is where a window's shown tabs go inside it (px, relative to the page area): one pane,
// or two side by side when split, in the strip's order, each under a row with its tab's name.
export function panesOf(win, r, hasHead) {
  const shown = shownOf(win)
  const label = shown.length > 1 ? PANE_LABEL : 0
  // Inside the window's 1px border, with the window's rounded corners at the bottom.
  const x0 = r.x + 1
  const w = (r.w - 2) / shown.length
  const R = '13px'
  return shown.map((id, i) => {
    const head = hasHead(id) ? HEAD : 0
    const top = r.y + STRIP + label
    const radius = shown.length === 1 ? `0 0 ${R} ${R}` : i === 0 ? `0 0 0 ${R}` : `0 0 ${R} 0`
    return { id, radius, head: { x: x0 + i * w, y: top, w, h: head }, body: { x: x0 + i * w, y: top + head, w, h: r.h - STRIP - label - head - 1 } }
  })
}

// DockArea is the window layer, over the page area. Always rendered, so the holders it carries
// are never removed.
export function DockArea() {
  const dock = useDock()
  const layer = useRef(null)
  const [area, setArea] = useState({ w: 0, h: 0 })
  const [drag, setDrag] = useState(null) // { kind: 'move'|'resize'|'tab', … } while the pointer is down
  const dragRef = useRef(null)
  dragRef.current = drag
  const [snapFor, setSnapFor] = useState(null) // the window whose Snap menu is open
  const snapBtn = useRef(null)
  const [textFor, setTextFor] = useState(null) // the terminal window whose Text size menu is open
  const textBtn = useRef(null)
  const fontSize = useTermFontSize()
  const [dialog, ask] = useDialog()
  const [hoverEdge, setHoverEdge] = useState(null) // the window whose edge the pointer is on
  // A tab or a window press is pending until it moves; a resize is a drag from the start.
  const dragging = !!drag && (drag.kind === 'resize' || drag.moved)

  useLayoutEffect(() => {
    const el = layer.current
    if (!el) return undefined
    const measure = () => setArea({ w: el.clientWidth, h: el.clientHeight })
    measure()
    if (typeof ResizeObserver === 'undefined') return undefined
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const here = dock ? dock.wins.filter((w) => inScope(w, dock.scope)) : []
  const shownWins = here.filter((w) => !w.min)
  const hasHead = (id) => {
    const s = dock?.slotOf(id)
    return !!dock?.handlers.current.get(id)?.hasHead && !!s?.head.firstChild
  }

  // Every holder goes into the layer once; which show, and where, is a matter of style.
  useLayoutEffect(() => {
    if (!dock || !layer.current) return
    const place = new Map()
    for (const w of shownWins) {
      const r = pxOf(w, area.w, area.h, dock.split)
      for (const p of panesOf(w, r, hasHead)) place.set(p.id, { ...p, z: 10 + w.z * 3 + 1 })
    }
    for (const p of dock.panels) {
      const s = dock.slotOf(p.id)
      if (!s) continue
      if (s.body.parentElement !== layer.current) layer.current.appendChild(s.body)
      if (s.head.parentElement !== layer.current) layer.current.appendChild(s.head)
      const at = place.get(p.id)
      const set = (el, box, show) => {
        el.style.display = show ? 'block' : 'none'
        if (!show) return
        el.style.left = `${box.x}px`; el.style.top = `${box.y}px`; el.style.width = `${box.w}px`; el.style.height = `${box.h}px`
        el.style.zIndex = String(at.z)
        // An iframe under a drag would swallow the pointer: the content ignores it meanwhile.
        el.style.pointerEvents = dragging ? 'none' : 'auto'
      }
      set(s.body, at?.body, !!at)
      if (at) s.body.style.borderRadius = at.radius
      set(s.head, at?.head, !!at && at.head.h > 0)
    }
  })

  // The drag in progress: moving, resizing, or a tab on its way out or into another window.
  useEffect(() => {
    if (!drag) return undefined
    const rel = (e) => {
      const b = layer.current.getBoundingClientRect()
      return { x: e.clientX - b.left, y: e.clientY - b.top }
    }
    // stripAt is the window (other than skip) whose tab strip is under the point.
    const stripAt = (pt, skip, kind) => shownWins.filter((w) => w.id !== skip && w.kind === kind).sort((a, b) => b.z - a.z).find((w) => {
      const r = pxOf(w, area.w, area.h, dock.split)
      return pt.x >= r.x && pt.x <= r.x + r.w && pt.y >= r.y && pt.y <= r.y + STRIP
    })
    // dropAt is where on a window's strip a drop lands: the index among its tabs as drawn (the
    // first tab whose middle is right of the point), and the marker's place between two tabs.
    // Only the tabs in view are on the strip (the rest are under "N more"), so the index is the
    // drawn tab's place among all of the window's tabs.
    const dropAt = (wid, pt) => {
      const b = layer.current.getBoundingClientRect()
      const order = winsRef.current?.find((x) => x.id === wid)?.tabs || []
      const els = [...layer.current.querySelectorAll(`[data-win-id="${wid}"] [role="tab"]`)].map((el) => ({ id: el.dataset.tabId, r: el.getBoundingClientRect() }))
      if (!els.length) return { at: 0, marker: null }
      const i = els.findIndex((e) => pt.x < e.r.left - b.left + e.r.width / 2)
      const ref = i >= 0 ? els[i].r : els[els.length - 1].r
      const at = i >= 0 ? order.indexOf(els[i].id) : order.indexOf(els[els.length - 1].id) + 1
      const x = (i >= 0 ? ref.left - 3 : ref.right + 1) - b.left
      return { at: at < 0 ? order.length : at, marker: { x, y: ref.top - b.top, h: ref.height } }
    }
    // Only the pointer that started the drag moves it: a second finger, or a pointer elsewhere, does not.
    const mine = (e) => dragRef.current && (e.pointerId === dragRef.current.pointer || dragRef.current.pointer == null)
    const move = (e) => {
      const d = dragRef.current
      if (!d || !mine(e)) return
      const pt = rel(e)
      if (d.kind === 'move') {
        // Pending until it moves a few pixels, so a double-click on the strip stays a double-click.
        if (!d.moved && Math.hypot(pt.x - d.from.x, pt.y - d.from.y) <= 3) return
        const rect = clampRect({ ...d.rect, x: d.rect.x + (pt.x - d.from.x) / area.w, y: d.rect.y + (pt.y - d.from.y) / area.h }, area.w, area.h)
        dock.patchWin(d.win, { rect, mode: 'free' })
        const over = stripAt(pt, d.win, d.wkind)?.id || null
        setDrag({ ...d, moved: true, rect0: rect, over, pt, ...(over ? dropAt(over, pt) : { at: null, marker: null }) })
      } else if (d.kind === 'resize' && d.shared) {
        // The edge two snapped halves share: the split moves, both windows follow.
        const minX = MIN_W / area.w, minY = MIN_H / area.h
        if (d.shared === 'y') dock.setSplit((sp) => ({ ...sp, y: Math.min(1 - minY, Math.max(minY, pt.y / area.h)) }))
        else dock.setSplit((sp) => ({ ...sp, x: Math.min(1 - minX, Math.max(minX, pt.x / area.w)) }))
      } else if (d.kind === 'resize') {
        const rect = resizeRect(d.rect, d.edges, (pt.x - d.from.x) / area.w, (pt.y - d.from.y) / area.h, area.w, area.h)
        dock.patchWin(d.win, { rect, mode: 'free' })
        setDrag({ ...d, rect0: rect })
      } else if (d.kind === 'tab') {
        const moved = d.moved || Math.hypot(pt.x - d.from.x, pt.y - d.from.y) > 6
        if (!moved) return
        if (!d.moved) document.body.style.userSelect = 'none'
        // Its own strip counts: dragging a tab along it reorders.
        const over = stripAt(pt, null, d.wkind)?.id || null
        setDrag({ ...d, moved, pt, over, ...(over ? dropAt(over, pt) : { at: null, marker: null }) })
      }
    }
    const up = (e) => {
      if (!mine(e)) return
      const d = dragRef.current
      setDrag(null)
      document.body.style.userSelect = ''
      if (!d) return
      const pt = rel(e)
      if (d.kind === 'move') {
        if (d.over) dock.mergeWin(d.win, d.over, d.at)
        else if (d.rect0) dock.rememberRect(d.wkind, d.rect0)
      } else if (d.kind === 'resize' && d.rect0) {
        dock.rememberRect(d.wkind, d.rect0)
      } else if (d.kind === 'tab' && !d.moved) {
        // A press that never moved is a click: the tab is chosen and takes the keyboard.
        dock.focusTab(d.tab)
      } else if (d.kind === 'tab') {
        if (d.over) { dock.moveTab(d.tab, d.over, null, d.at); return }
        const own = here.find((w) => w.id === d.win)
        const r = own ? pxOf(own, area.w, area.h, dock.split) : null
        const inside = r && pt.x >= r.x && pt.x <= r.x + r.w && pt.y >= r.y && pt.y <= r.y + r.h
        if (!inside && own && own.tabs.length > 1) {
          const size = own.mode === 'free' ? own.rect : (loadRects()[own.kind] || DEFAULT_RECT[own.kind])
          dock.moveTab(d.tab, null, clampRect({ ...size, x: pt.x / area.w - 0.05, y: pt.y / area.h - 0.02 }, area.w, area.h))
        }
      }
    }
    addEventListener('pointermove', move)
    addEventListener('pointerup', up)
    return () => { removeEventListener('pointermove', move); removeEventListener('pointerup', up) }
  }, [!!drag, area.w, area.h, here.length]) // eslint-disable-line react-hooks/exhaustive-deps

  // Ctrl+PgUp / Ctrl+PgDn (or Ctrl+Shift+[ / ]) move between the tabs of the window that has the
  // keyboard: in a terminal, on a tab, or in a surface's toolbar. Caught before the terminal
  // sees the keys, so they do not reach the shell.
  const winsRef = useRef(null)
  winsRef.current = dock?.wins
  useEffect(() => {
    if (!dock) return undefined
    const key = (e) => {
      if (!e.ctrlKey || e.metaKey || e.altKey) return
      const step = e.key === 'PageUp' || (e.shiftKey && e.code === 'BracketLeft') ? -1
        : e.key === 'PageDown' || (e.shiftKey && e.code === 'BracketRight') ? 1 : 0
      if (!step) return
      const el = e.target instanceof Element ? e.target : document.activeElement
      const at = el?.closest?.('[data-dock-body],[data-dock-head],[data-tab-id]')
      const id = at?.dataset.dockBody || at?.dataset.dockHead || at?.dataset.tabId
      const w = id && winsRef.current?.find((x) => x.tabs.includes(id))
      if (!w || w.tabs.length < 2) return
      e.preventDefault()
      e.stopPropagation()
      const i = w.tabs.indexOf(w.active)
      dock.focusTab(w.tabs[(i + step + w.tabs.length) % w.tabs.length])
    }
    addEventListener('keydown', key, true)
    return () => removeEventListener('keydown', key, true)
  }, [dock?.focusTab]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!snapFor) return undefined
    const away = (e) => { if (!e.target.closest?.('[data-snap-menu],[data-float-menu]')) setSnapFor(null) }
    addEventListener('pointerdown', away, true)
    return () => removeEventListener('pointerdown', away, true)
  }, [snapFor])
  useEffect(() => {
    if (!textFor) return undefined
    const away = (e) => { if (!e.target.closest?.('[data-text-menu],[data-float-menu]')) setTextFor(null) }
    const key = (e) => { if (e.key === 'Escape') setTextFor(null) }
    addEventListener('pointerdown', away, true)
    addEventListener('keydown', key)
    return () => { removeEventListener('pointerdown', away, true); removeEventListener('keydown', key) }
  }, [textFor])

  if (!dock) return null
  const closeTab = (id) => dock.handlers.current.get(id)?.onClose?.()
  // Closing a window of several tabs asks first, naming what goes; one tab closes at once.
  const closeWin = async (w) => {
    const tabs = w.tabs.map((id) => dock.panels.find((p) => p.id === id)).filter((p) => p && p.canClose !== false)
    if (!tabs.length) return
    if (tabs.length > 1) {
      const what = { term: 'terminal sessions', files: 'file managers', web: 'web pages' }[w.kind] || 'tabs'
      const names = tabs.slice(0, 5).map((p) => p.tab || p.title).join(', ') + (tabs.length > 5 ? ', …' : '')
      const ok = await ask.confirm({
        title: `Close ${tabs.length} ${what}?`,
        // A list cut short ends on its ellipsis, not "…." (then the next sentence).
        body: `${names}${tabs.length > 5 ? '' : '.'}${w.kind === 'term' ? ' Running commands stop.' : ''}`,
        confirmLabel: 'Close', danger: true,
      })
      if (!ok) return
    }
    for (const p of tabs) closeTab(p.id)
  }

  return (
    <div ref={layer} aria-label="Windows" data-window-layer=""
      className="pointer-events-none absolute inset-0 z-40 overflow-hidden text-fg">
      {shownWins.map((w) => {
        const r = pxOf(w, area.w, area.h, dock.split)
        const tabs = w.tabs.map((id) => dock.panels.find((p) => p.id === id)).filter(Boolean)
        const shown = shownOf(w)
        const pane2 = shown.length > 1
        const over = drag?.over === w.id
        const name = w.kind === 'term' ? 'Terminals' : w.kind === 'files' ? 'Files' : 'Web pages'
        // A terminal window is dark while terminals are; a file manager, a web page or a copy follows the theme.
        const termDarkWin = w.kind === 'term' && dock.termDark
        const c = termDarkWin ? DARK : THEMED
        const lit = hoverEdge === w.id || (drag?.kind === 'resize' && drag.win === w.id)
        return (
          <Fragment key={w.id}>
          <section aria-label={`${name}: ${tabs.map((t) => t.title).join(', ')}`} data-window={w.kind} data-win-id={w.id}
            data-theme={termDarkWin ? 'dark' : undefined}
            onPointerDownCapture={() => dock.front(w.id)}
            className={`pointer-events-auto absolute flex flex-col overflow-hidden rounded-[14px] border ${c.win}`}
            style={{ left: r.x, top: r.y, width: r.w, height: r.h, zIndex: 10 + w.z * 3,
              boxShadow: over || lit ? '0 0 0 2px #8B7BFF, 0 24px 64px rgba(15,12,40,.45)' : '0 24px 64px rgba(15,12,40,.38), 0 0 0 1px rgba(98,70,234,.18)' }}>
            <div className={`flex shrink-0 cursor-grab items-center gap-1 border-b px-2 active:cursor-grabbing ${c.strip}`} style={{ height: STRIP }}
              onPointerDown={(e) => {
                if (e.button !== 0 || e.target.closest('button,[role="tab"]')) return
                document.body.style.userSelect = 'none'
                setDrag({ pointer: e.pointerId, kind: 'move', win: w.id, wkind: w.kind, from: { x: e.clientX - layer.current.getBoundingClientRect().left, y: e.clientY - layer.current.getBoundingClientRect().top }, rect: w.mode === 'free' ? w.rect : clampRect({ x: r.x / area.w, y: r.y / area.h, w: r.w / area.w, h: r.h / area.h }, area.w, area.h) })
              }}
              onDoubleClick={(e) => { if (!e.target.closest('button,[role="tab"]')) dock.patchWin(w.id, { mode: w.mode === 'full' ? 'free' : 'full' }) }}>
              <TabStrip w={w} tabs={tabs} shown={shown} c={c} name={name} handlers={dock.handlers}
                onChoose={(id) => dock.focusTab(id)} onClose={closeTab}
                onTabDown={(e, p) => {
                  if (e.button !== 0 || e.target.closest('button')) return
                  e.stopPropagation()
                  const b = layer.current.getBoundingClientRect()
                  // Pending until it moves past a few pixels: no sheet yet, so a click stays a click.
                  setDrag({ pointer: e.pointerId, kind: 'tab', tab: p.id, win: w.id, wkind: w.kind, from: { x: e.clientX - b.left, y: e.clientY - b.top }, moved: false })
                }} />
              {w.tabs.length > 1 && (
                <button type="button" aria-pressed={!!w.split} onClick={() => dock.patchWin(w.id, { split: !w.split })} title={w.split ? 'One tab at a time' : 'Two tabs side by side'}
                  className={`flex h-7 items-center gap-1.5 rounded-lg px-2 text-[11.5px] ${w.split ? c.on : c.btnTone}`}>
                  <Icon.Split size={13} /> Split
                </button>
              )}
              {w.kind === 'term' && (
                // Text size: every terminal's, in this browser (lib/terminalFont.js). The menu stays
                // open while the size is stepped, so the change can be watched.
                <div className="relative" data-text-menu="">
                  <button type="button" aria-label={`Text size: ${fontSize} px`} title={`Text size (${fontSize} px)`} aria-haspopup="menu" aria-expanded={textFor === w.id}
                    ref={textFor === w.id ? textBtn : undefined}
                    onClick={() => setTextFor(textFor === w.id ? null : w.id)} className={c.btn}><Icon.Text size={14} /></button>
                  {textFor === w.id && (
                    <FloatMenu anchor={textBtn} label="Text size" className={`w-48 rounded-xl border p-1.5 text-sm shadow-xl ${c.menu}`}>
                      <div className={`px-1.5 pb-1 text-[11px] ${c.faint}`}>Text size, every terminal</div>
                      <div className="flex items-center gap-1">
                        <button type="button" role="menuitem" aria-label="Smaller text" title="Smaller" disabled={fontSize <= TERM_FONT_SIZES[0]}
                          onClick={() => setTermFontSize(stepFontSize(fontSize, -1))} className={`${c.btn} text-xs disabled:opacity-40`}>A−</button>
                        <span aria-live="polite" data-term-font-size="" className="flex-1 text-center font-mono text-xs tabular-nums">{fontSize} px</span>
                        <button type="button" role="menuitem" aria-label="Larger text" title="Larger" disabled={fontSize >= TERM_FONT_SIZES[TERM_FONT_SIZES.length - 1]}
                          onClick={() => setTermFontSize(stepFontSize(fontSize, 1))} className={`${c.btn} text-[15px] disabled:opacity-40`}>A+</button>
                      </div>
                      <button type="button" role="menuitem" disabled={fontSize === TERM_FONT_DEFAULT} onClick={() => setTermFontSize(TERM_FONT_DEFAULT)}
                        className={`mt-1 block w-full rounded-lg px-2.5 py-1.5 text-left text-xs ${c.hover} disabled:opacity-40 disabled:hover:bg-transparent`}>Reset to {TERM_FONT_DEFAULT} px</button>
                    </FloatMenu>
                  )}
                </div>
              )}
              <div className="relative" data-snap-menu="">
                <button type="button" aria-label="Snap: left, right, bottom or full page" aria-haspopup="menu" aria-expanded={snapFor === w.id}
                  ref={snapFor === w.id ? snapBtn : undefined}
                  onClick={() => setSnapFor(snapFor === w.id ? null : w.id)} className={c.btn}><Icon.Snap size={14} /></button>
                {snapFor === w.id && (
                  <FloatMenu anchor={snapBtn} label="Snap" className={`w-40 rounded-xl border p-1 text-sm shadow-xl ${c.menu}`}>
                    {[['left', 'Left half'], ['right', 'Right half'], ['bottom', 'Bottom half'], ['full', 'Full page'], ['free', 'Where it was']].map(([m, label]) => (
                      <button key={m} type="button" role="menuitemradio" aria-checked={w.mode === m}
                        onClick={() => { dock.patchWin(w.id, { mode: m }); setSnapFor(null) }}
                        className={`block w-full rounded-lg px-2.5 py-1.5 text-left ${c.hover} ${w.mode === m ? 'font-semibold' : ''}`}>{label}</button>
                    ))}
                  </FloatMenu>
                )}
              </div>
              <button type="button" aria-label="Minimise to the windows list" title="Minimise to the windows list" onClick={() => dock.patchWin(w.id, { min: true })} className={c.btn}>–</button>
              <button type="button" aria-label={w.mode === 'full' ? 'Restore the window' : 'Fill the page'} title={w.mode === 'full' ? 'Restore' : 'Fill the page'}
                onClick={() => dock.patchWin(w.id, { mode: w.mode === 'full' ? 'free' : 'full' })} className={c.btn}>□</button>
              <button type="button" aria-label={`Close ${tabs.length > 1 ? `all ${tabs.length} tabs in this window` : 'this window'}`} onClick={() => closeWin(w)} className={c.btn}><Icon.Close size={13} /></button>
            </div>
            {/* The holders are positioned over this area (they live in the layer, see above). */}
            <div className="relative min-h-0 flex-1">
              {pane2 && <div aria-hidden="true" className={`absolute inset-y-0 left-1/2 w-px ${c.rule}`} />}
              {/* Split: each pane under its tab's name; the one with the keyboard is marked. */}
              {pane2 && shown.map((id, i) => {
                const t = tabs.find((p) => p.id === id)
                const on = id === w.active
                return (
                  <button key={id} type="button" data-pane-label={id} aria-current={on ? 'true' : undefined} onClick={() => dock.focusTab(id)}
                    title={on ? 'This pane has the keyboard' : 'Type in this pane'}
                    className={`absolute top-0 flex items-center gap-1.5 truncate border-b px-3 text-left font-mono text-[11px] ${c.paneRow} ${on ? c.paneOn : c.paneOff}`}
                    style={{ left: i === 0 ? 0 : '50%', width: '50%', height: PANE_LABEL }}>
                    {t?.status && <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 rounded-full ${DOT[t.status] || 'bg-muted'}`} />}
                    <span className="truncate">{t?.title}</span>
                  </button>
                )
              })}
            </div>
          </section>
          {/* Resize from any edge (10 px across it) or corner (20 px); the outline lights up on
              hover. A snapped window's shared edge moves the split, resizing both halves; any
              other edge makes it a free window of that size. A full-page window has none. */}
          {w.mode !== 'full' && handlesOf(r).map(([edges, box, cursor]) => (
            <div key={edges} role="separator" aria-label={`Resize the window (${EDGE_WORD[edges]})`} data-resize={edges}
              onPointerEnter={() => setHoverEdge(w.id)} onPointerLeave={() => setHoverEdge(null)}
              onPointerDown={(e) => {
                if (e.button !== 0) return
                e.stopPropagation()
                dock.front(w.id)
                const b = layer.current.getBoundingClientRect()
                document.body.style.userSelect = 'none'
                const shared = edges === sharedEdge(w.mode) ? (edges === 't' ? 'y' : 'x') : null
                const rect = w.mode === 'free' ? w.rect : { x: r.x / area.w, y: r.y / area.h, w: r.w / area.w, h: r.h / area.h }
                setDrag({ pointer: e.pointerId, kind: 'resize', win: w.id, wkind: w.kind, edges, shared, cursor, from: { x: e.clientX - b.left, y: e.clientY - b.top }, rect })
              }}
              className="pointer-events-auto absolute"
              style={{ left: box.x, top: box.y, width: box.w, height: box.h, cursor, zIndex: 10 + w.z * 3 + 2 }} />
          ))}
          </Fragment>
        )
      })}
      {dialog}
      {/* Minimised windows: a pill each at the bottom of the page; a click brings the window back. */}
      {here.some((w) => w.min) && (
        <div aria-label="Minimised windows" data-min-pills="" className="pointer-events-auto absolute bottom-3 left-1/2 z-[60] flex max-w-[90%] -translate-x-1/2 flex-wrap justify-center gap-2">
          {here.filter((w) => w.min).map((w) => <MinPill key={w.id} w={w} dock={dock} />)}
        </div>
      )}
      {/* A tab on its way: its name follows the pointer, and over another window says what a release does. */}
      {drag?.kind === 'tab' && drag.moved && drag.pt && (
        <div className="pointer-events-none absolute z-[9999] flex -rotate-2 flex-col items-start gap-1.5" style={{ left: drag.pt.x + 8, top: drag.pt.y - 10 }}>
          <div className="flex h-7 items-center gap-1.5 rounded-lg border border-[#8B7BFF]/60 bg-[#22222F] px-3 font-mono text-xs text-[#EDEBF7] shadow-xl">
            {dock.panels.find((p) => p.id === drag.tab)?.title}
          </div>
          <span className="rounded-full bg-primary px-2 py-0.5 text-[11px] font-medium text-white">
            {drag.over === drag.win ? 'Release to move the tab here' : drag.over ? 'Release to merge into this window' : 'Release to open in a window of its own'}
          </span>
        </div>
      )}
      {/* Where on a strip the tab (or the window's tabs) would land. */}
      {(drag?.kind === 'tab' ? drag.moved : drag?.kind === 'move') && drag.over && drag.marker && (
        <div aria-hidden="true" data-drop-marker="" className="pointer-events-none absolute z-[9999] w-0.5 rounded-full bg-[#8B7BFF]"
          style={{ left: drag.marker.x, top: drag.marker.y, height: drag.marker.h }} />
      )}
      {drag?.kind === 'move' && drag.over && drag.pt && (
        <span className="pointer-events-none absolute z-[9999] rounded-full bg-primary px-2 py-0.5 text-[11px] font-medium text-white" style={{ left: drag.pt.x + 12, top: drag.pt.y + 12 }}>
          Release to merge into this window
        </span>
      )}
      {/* While a window or a tab is dragged, a sheet over everything keeps the pointer from iframes.
          A tab press gets it only once it moves: the sheet would otherwise take the click. */}
      {dragging && <div className="pointer-events-auto absolute inset-0 z-[9998]" style={{ cursor: drag.kind === 'resize' ? drag.cursor : 'grabbing' }} />}
    </div>
  )
}

// FloatMenu is a menu a window's strip opens ("N more", Snap), drawn at the top of the page under
// its button: inside the window it would be under the window's own content (a terminal's text
// area sits above the window box). data-float-menu marks it, so a press in it is not "elsewhere".
function FloatMenu({ anchor, className, label, children }) {
  const [at, setAt] = useState(null)
  useLayoutEffect(() => {
    const el = anchor.current
    if (!el) return
    const r = el.getBoundingClientRect()
    setAt({ top: r.bottom + 4, right: Math.max(8, window.innerWidth - r.right) })
  }, [anchor])
  if (!at || typeof document === 'undefined') return null
  return createPortal(
    <div role="menu" aria-label={label} data-float-menu="" className={`fixed z-[110] ${className}`} style={{ top: at.top, right: at.right }}>
      {children}
    </div>,
    document.body,
  )
}

// windowName is what a window is called in the lists: its kind, or its only tab.
const KIND_NAME = { term: 'Terminals', files: 'Files', web: 'Web pages' }
export const windowName = (w, panels) => (w.tabs.length > 1 ? KIND_NAME[w.kind] || 'Window' : panels.find((p) => p.id === w.tabs[0])?.title || KIND_NAME[w.kind])

// MinPill is a minimised window at the bottom of the page: its active tab's name and how many
// more it holds ("galera02 +5"); hovering lists them, a click restores it with the keyboard in it.
function MinPill({ w, dock }) {
  const [tip, setTip] = useState(false)
  const tabs = w.tabs.map((id) => dock.panels.find((p) => p.id === id)).filter(Boolean)
  const lead = tabs.find((p) => p.id === w.active) || tabs[0]
  if (!lead) return null
  const term = w.kind === 'term'
  const dark = term && dock.termDark
  const ic = dock.handlers.current.get(lead.id)?.icon
  return (
    <div className="relative" data-theme={dark ? 'dark' : undefined} onPointerEnter={() => setTip(true)} onPointerLeave={() => setTip(false)}>
      <button type="button" data-min-pill={w.id} onClick={() => dock.focusTab(lead.id)} onFocus={() => setTip(true)} onBlur={() => setTip(false)}
        aria-label={`Restore ${windowName(w, dock.panels)}: ${tabs.map((p) => p.tab || p.title).join(', ')}`}
        className={`flex h-9 items-center gap-2 rounded-[11px] border pl-2.5 pr-3 text-xs shadow-lg ${dark ? 'border-[#8B7BFF]/50 bg-[#15151F] text-[#EDEBF7]' : 'border-border bg-surface text-fg'}`}>
        {term ? <span aria-hidden="true" className={`font-mono ${dark ? 'text-[#8B7BFF]' : 'text-primary'}`}>&gt;_</span> : ic && <span aria-hidden="true" className="text-primary">{ic}</span>}
        <span className="max-w-[180px] truncate font-mono">{lead.tab || lead.title}</span>
        {tabs.length > 1 && <span className={`rounded-full px-1.5 text-[10.5px] ${dark ? 'bg-white/10 text-[#C9C1FF]' : 'bg-primary-soft text-primary'}`}>+{tabs.length - 1}</span>}
      </button>
      {tip && (
        <div role="tooltip" className={`absolute bottom-full left-1/2 mb-2 w-60 -translate-x-1/2 rounded-[11px] border p-2 text-[11.5px] shadow-xl ${dark ? 'border-white/10 bg-[#1B1B27] text-[#EDEBF7]' : 'border-border bg-surface text-fg'}`}>
          <div className={`px-1.5 pb-1 text-[10.5px] ${dark ? 'text-[#8B88A3]' : 'text-muted'}`}>{windowName(w, dock.panels)}{tabs.length > 1 ? ` · ${tabs.length} tabs` : ''} · click to restore</div>
          {tabs.map((p) => (
            <div key={p.id} className={`truncate px-1.5 py-0.5 font-mono ${p.id === lead.id ? (dark ? 'text-[#C9C1FF]' : 'text-primary') : (dark ? 'text-[#A19DB8]' : 'text-muted')}`}>
              {p.id === lead.id ? '● ' : ''}{p.tab || p.title}{p.id === lead.id && tabs.length > 1 ? ' (last used)' : ''}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

// TabStrip is a window's tabs: each the surface's short label and its status dot, as wide as
// there is room for (76–150 px), never a scrollbar. Tabs that do not fit are under "N more ▾",
// which lists every tab; the tabs shown (the active one, and its split partner) are always among
// those in view, so choosing, opening or switching to a tab brings it onto the strip.
const TAB_MIN = 76
const TAB_GAP = 3
const MORE_W = 84
// moreW is the "N more" button as drawn, when it is: its text is wider in some fonts than
// MORE_W allows for, and a strip that reserves too little for it scrolls.
export function visibleTabs(ids, shown, width, moreW = MORE_W) {
  const n = ids.length
  if (!width || n * (TAB_MIN + TAB_GAP) <= width) return ids
  const k = Math.max(1, Math.floor((width - 1 - Math.max(moreW, MORE_W) - TAB_GAP) / (TAB_MIN + TAB_GAP)))
  const must = ids.filter((id) => shown.includes(id))
  const vis = ids.slice(0, k)
  for (const m of must) {
    if (vis.includes(m)) continue
    let j = vis.length - 1
    while (j >= 0 && must.includes(vis[j])) j--
    if (j >= 0) vis.splice(j, 1)
    vis.push(m)
  }
  return ids.filter((id) => vis.includes(id))
}

function TabStrip({ w, tabs, shown, c, name, handlers, onChoose, onClose, onTabDown }) {
  const ref = useRef(null)
  const moreRef = useRef(null)
  const [width, setWidth] = useState(0)
  const [moreW, setMoreW] = useState(MORE_W)
  const [more, setMore] = useState(false)
  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return undefined
    setWidth(el.clientWidth)
    if (typeof ResizeObserver === 'undefined') return undefined
    const ro = new ResizeObserver(() => setWidth(el.clientWidth))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  useEffect(() => {
    if (!more) return undefined
    const away = (e) => { if (!ref.current?.contains(e.target) && !e.target.closest?.('[data-float-menu]')) setMore(false) }
    const key = (e) => { if (e.key === 'Escape') setMore(false) }
    addEventListener('pointerdown', away, true)
    addEventListener('keydown', key)
    return () => { removeEventListener('pointerdown', away, true); removeEventListener('keydown', key) }
  }, [more])
  const vis = visibleTabs(tabs.map((p) => p.id), shown, width, moreW)
  const hidden = tabs.length - vis.length
  // Measured again after every render as well as by the observer: a window given a new rect
  // re-renders before the observer's next delivery, and the strip must fit in that same frame.
  useLayoutEffect(() => {
    const w = moreRef.current?.offsetWidth
    if (w && w !== moreW) setMoreW(w)
    const sw = ref.current?.clientWidth
    if (sw && sw !== width) setWidth(sw)
  })
  return (
    <div ref={ref} className="relative flex min-w-0 flex-1 items-center" style={{ gap: TAB_GAP }}>
      <div role="tablist" aria-label={`${name} tabs`} className="flex min-w-0 flex-1 items-center overflow-hidden" style={{ gap: TAB_GAP }}>
        {tabs.filter((p) => vis.includes(p.id)).map((p) => {
          const on = shown.includes(p.id)
          const ic = handlers.current.get(p.id)?.icon
          const label = p.tab || p.title
          return (
            <div key={p.id} role="tab" aria-selected={on} tabIndex={0} data-tab-id={p.id} title={p.tip || p.title}
              onKeyDown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); onChoose(p.id) } }}
              onPointerDown={(e) => onTabDown(e, p)}
              style={{ flex: '1 1 110px', minWidth: TAB_MIN, maxWidth: 150 }}
              className={`flex h-7 cursor-pointer items-center gap-1.5 rounded-lg pl-2 pr-0.5 text-xs ${on ? c.tabOn : c.tabOff}`}>
              {p.status && <span aria-label={p.status} className={`h-1.5 w-1.5 shrink-0 rounded-full ${DOT[p.status] || 'bg-muted'}`} />}
              {ic && !p.status && <span aria-hidden="true" className={`shrink-0 ${c.faint}`}>{ic}</span>}
              <span className="min-w-0 flex-1 truncate font-mono">{label}</span>
              <button type="button" aria-label={`Close ${p.title}`} title={p.canClose === false ? p.closeTitle : 'Close'} disabled={p.canClose === false}
                onClick={(e) => { e.stopPropagation(); onClose(p.id) }} className={`flex h-4 w-4 shrink-0 items-center justify-center rounded hover:text-danger disabled:opacity-30 ${c.faint}`}><Icon.Close size={10} /></button>
            </div>
          )
        })}
      </div>
      {hidden > 0 && (
        <button ref={moreRef} type="button" aria-haspopup="menu" aria-expanded={more} onClick={() => setMore((v) => !v)} data-more-tabs=""
          title={`Every tab in this window (${tabs.length})`}
          className={`flex h-7 shrink-0 items-center whitespace-nowrap rounded-lg px-2 text-[11.5px] font-medium ${more ? c.on : c.btnTone}`}>
          {hidden} more ▾
        </button>
      )}
      {more && hidden > 0 && (
        <FloatMenu anchor={moreRef} label="All tabs" className={`max-h-64 w-56 overflow-auto rounded-xl border p-1 shadow-xl ${c.menu}`}>
          {tabs.map((p) => (
            <button key={p.id} type="button" role="menuitem" title={p.tip || p.title} onClick={() => { setMore(false); onChoose(p.id) }}
              className={`flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-xs ${c.hover} ${shown.includes(p.id) ? 'font-semibold' : ''}`}>
              <span aria-hidden="true" className={`h-1.5 w-1.5 shrink-0 rounded-full ${DOT[p.status] || 'bg-muted'}`} />
              <span className="min-w-0 flex-1 truncate font-mono">{p.tab || p.title}</span>
              {shown.includes(p.id) && <span className={`shrink-0 text-[10.5px] ${c.faint}`}>showing</span>}
            </button>
          ))}
        </FloatMenu>
      )}
    </div>
  )
}

// DockMenu is the top bar's "Open windows" list: every window, the ones here first, then the ones
// that belong elsewhere under where they belong (picking one goes there), and what other
// providers add (the hidden session panel). A window of several tabs is one row with its tabs
// under it; a minimised one says so. The count is of windows, not tabs. Picking brings the window
// back with the keyboard in the tab picked. Nothing while there is nothing to list.
export function DockMenu({ labelOf }) {
  const dock = useDock()
  const [open, setOpen] = useState(false)
  const ref = useRef(null)
  useEffect(() => {
    if (!open) return undefined
    const down = (e) => { if (!ref.current?.contains(e.target)) setOpen(false) }
    const key = (e) => { if (e.key === 'Escape') setOpen(false) }
    const away = () => setOpen(false)
    addEventListener('pointerdown', down, true)
    addEventListener('keydown', key)
    addEventListener('hashchange', away)
    return () => { removeEventListener('pointerdown', down, true); removeEventListener('keydown', key); removeEventListener('hashchange', away) }
  }, [open])
  if (!dock) return null
  const extras = Object.entries(dock.extras)
  const wins = dock.wins.filter((w) => w.tabs.some((id) => dock.panels.some((p) => p.id === id)))
  const n = wins.length + extras.length
  if (!n) return null
  const here = wins.filter((w) => inScope(w, dock.scope))
  const away = wins.filter((w) => !inScope(w, dock.scope))
  const pick = (w, id) => {
    setOpen(false)
    if (!inScope(w, dock.scope)) location.hash = addressOf(w)
    dock.focusTab(id)
  }
  const icon = (id) => dock.handlers.current.get(id)?.icon
  const win = (w) => {
    const tabs = w.tabs.map((id) => dock.panels.find((p) => p.id === id)).filter(Boolean)
    if (tabs.length === 1) {
      const p = tabs[0]
      return (
        <button key={w.id} role="menuitem" type="button" onClick={() => pick(w, p.id)}
          className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm hover:bg-surface2">
          <span className="shrink-0 text-muted">{icon(p.id)}</span>
          <span className="min-w-0 flex-1 truncate">{p.title}</span>
          {w.min && <span className="shrink-0 text-[11px] text-muted">minimised</span>}
        </button>
      )
    }
    return (
      <div key={w.id} role="group" aria-label={`${windowName(w, dock.panels)}, ${tabs.length} tabs`}>
        <button role="menuitem" type="button" onClick={() => pick(w, w.active)}
          className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm font-medium hover:bg-surface2">
          <span className="shrink-0 text-muted">{icon(w.active)}</span>
          <span className="min-w-0 flex-1 truncate">{windowName(w, dock.panels)} · {tabs.length} tabs</span>
          {w.min && <span className="shrink-0 text-[11px] font-normal text-muted">minimised</span>}
        </button>
        {tabs.map((p) => (
          <button key={p.id} role="menuitem" type="button" onClick={() => pick(w, p.id)} title={p.tip || p.title}
            className="flex w-full items-center gap-2 rounded-lg py-1 pl-8 pr-2.5 text-left text-xs hover:bg-surface2">
            <span className="min-w-0 flex-1 truncate font-mono">{p.tab || p.title}</span>
            {p.id === w.active && <span className="shrink-0 text-[11px] text-muted">last used</span>}
          </button>
        ))}
      </div>
    )
  }
  return (
    <div ref={ref} className="relative">
      <button type="button" onClick={() => setOpen((v) => !v)} aria-expanded={open} aria-haspopup="menu" aria-label={`Open windows: ${n}`}
        title="Terminals, files, web pages and desktops that are open"
        className={`flex h-8 items-center gap-1.5 rounded-[9px] border px-2.5 text-xs font-medium ${open ? 'bg-surface2 text-fg' : 'bg-fg/[0.03] text-muted hover:text-fg'}`}>
        <Icon.Terminal size={14} /> <span className="tabular-nums">{n}</span>
      </button>
      {open && (
        <div role="menu" aria-label="Open windows" className="absolute right-0 z-20 mt-2 max-h-[70vh] w-80 overflow-auto rounded-[14px] border bg-surface/95 p-1.5 shadow-xl backdrop-blur-xl">
          {extras.map(([k, x]) => (
            <button key={k} role="menuitem" type="button" onClick={() => { x.onClick(); setOpen(false) }}
              className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm hover:bg-surface2">
              <span className="shrink-0 text-muted">{x.icon}</span><span className="truncate">{x.label}</span>
            </button>
          ))}
          {here.length > 0 && <div className="px-2.5 pb-0.5 pt-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted">Here</div>}
          {here.map(win)}
          {groups(away, labelOf).map(([label, list]) => (
            <div key={label}>
              <div className="px-2.5 pb-0.5 pt-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted">{label}</div>
              {list.map(win)}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

// groups puts the windows that belong elsewhere under where they belong: "Stack lab", or a
// page's name.
function groups(list, labelOf) {
  const out = new Map()
  for (const p of list) {
    const label = labelOf ? labelOf(p) : p.page
    if (!out.has(label)) out.set(label, [])
    out.get(label).push(p)
  }
  return [...out]
}

// useDockExtra puts one entry of the caller's in the top bar's list while item is set (the
// session panel, when it is hidden).
export function useDockExtra(key, item) {
  const dock = useDock()
  const setExtra = dock?.setExtra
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
