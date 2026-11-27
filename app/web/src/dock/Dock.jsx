import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../components/Icons.jsx'
import { pageAddress, stackSection } from '../lib/route.js'

// Dock.jsx — where working surfaces live: node terminals, node web UIs and the file managers,
// as tabs of one dock along the bottom of the main area. The page shrinks above it; nothing is
// drawn over it and it covers nothing. There are no floating windows.
//
// A surface belongs to where it was opened: a page, and on Database Stacks the stack. Its tab
// shows there and is hidden everywhere else — leaving a stack takes its consoles with it — but
// it stays open: the top bar's list (DockMenu) has every one, and picking one goes back to
// where it lives.
//
// The owner of a surface keeps its content and renders a <DockPanel>; the dock is the frame.
// The content is portalled into a holder element that is placed in the dock once and never
// moved or removed while the surface is open: an iframe that is moved in the DOM reloads, and a
// node's web UI must not lose its page (or its login) because its tab was hidden.

const DockCtx = createContext(null)
export const useDock = () => useContext(DockCtx)

const LAYOUT_KEY = 'dbcanvas-dock'
const loadLayout = () => {
  try { return { height: 300, ...JSON.parse(localStorage.getItem(LAYOUT_KEY) || '{}') } } catch { return { height: 300 } }
}

// inScope reports whether a surface shows where the user is now.
export const inScope = (p, scope) => p.page === scope.page && (scope.page !== 'stack-designer' || (p.stackId ?? null) === (scope.stackId ?? null))
const scopeKey = (s) => `${s.page}|${s.page === 'stack-designer' ? s.stackId ?? '' : ''}`

// addressOf is where a surface lives, as the address that shows it.
export const addressOf = (p) => (p.page === 'stack-designer' && p.stackId != null ? pageAddress('stack-designer', stackSection(p.stackId)) : pageAddress(p.page))

export function DockProvider({ children }) {
  const [panels, setPanels] = useState([]) // [{ id, title, status, canClose, closeTitle, page, stackId, place }]
  const [scope, setScopeState] = useState({ page: '', stackId: null })
  const scopeRef = useRef(scope)
  scopeRef.current = scope
  const [active, setActive] = useState({}) // scope key -> panel id
  const [open, setOpen] = useState(true)
  const [extras, setExtras] = useState({}) // key -> { label, icon, active, onClick, title } (the session panel)
  const slots = useRef(new Map()) // id -> { body, head } holder elements
  const handlers = useRef(new Map()) // id -> { onClose, icon }
  const [, bump] = useState(0)

  const setScope = useCallback((s) => setScopeState((cur) => (cur.page === s.page && (cur.stackId ?? null) === (s.stackId ?? null) ? cur : { page: s.page, stackId: s.stackId ?? null })), [])

  const slotsFor = useCallback((id) => {
    let s = slots.current.get(id)
    if (!s) {
      const body = document.createElement('div')
      body.style.cssText = 'position:absolute;inset:0;display:none'
      body.dataset.dockBody = id
      const head = document.createElement('div')
      head.style.cssText = 'display:none;min-width:0;flex:1'
      s = { body, head }
      slots.current.set(id, s)
    }
    return s
  }, [])

  // register adds a surface where the user is now (or where place says), and shows it.
  const register = useCallback((id, meta) => {
    const sc = scopeRef.current
    const place = { page: meta.page ?? sc.page, stackId: meta.stackId !== undefined ? meta.stackId : (meta.page ? null : sc.stackId) }
    setPanels((ps) => (ps.some((p) => p.id === id) ? ps : [...ps, { id, ...meta, ...place }]))
    setActive((a) => ({ ...a, [scopeKey(place)]: id }))
    setOpen(true)
  }, [])
  const update = useCallback((id, meta) => setPanels((ps) => ps.map((p) => {
    if (p.id !== id) return p
    const n = { ...p, ...meta }
    return Object.keys(meta).every((k) => p[k] === n[k]) ? p : n
  })), [])
  const unregister = useCallback((id) => {
    setPanels((ps) => ps.filter((p) => p.id !== id))
    const s = slots.current.get(id)
    if (s) { s.body.remove(); s.head.remove(); slots.current.delete(id) }
    handlers.current.delete(id)
  }, [])

  // show brings a surface's tab forward in its own place and opens the dock.
  const show = useCallback((id) => {
    setPanels((ps) => {
      const p = ps.find((x) => x.id === id)
      if (p) setActive((a) => ({ ...a, [scopeKey(p)]: id }))
      return ps
    })
    setOpen(true)
  }, [])

  const setExtra = useCallback((key, item) => setExtras((es) => {
    if (!item) { const { [key]: _, ...rest } = es; return rest }
    return { ...es, [key]: item }
  }), [])

  // slotOf finds a surface's holders without making them: the dock draws from a panel list that
  // can be a render behind a close, and must not bring a closed surface's holder back.
  const slotOf = useCallback((id) => slots.current.get(id), [])

  const value = useMemo(() => ({
    panels, scope, setScope, active, setActive, open, setOpen, register, update, unregister, show, slotsFor, slotOf, handlers, extras, setExtra, bump,
  }), [panels, scope, setScope, active, open, register, update, unregister, show, slotsFor, slotOf, extras, setExtra])
  return <DockCtx.Provider value={value}>{children}</DockCtx.Provider>
}

// DockPanel is one working surface: a tab in the dock while it is mounted.
//
//   id         stable for the surface's life
//   title      the tab's label (and the top bar list's)
//   icon       an element for the tab
//   status     'connected' | 'connecting' | 'error' | 'closed', drawn as a dot (terminals)
//   header     controls for the surface (a browser's address bar), shown over it while its tab is
//              the one shown
//   onClose    the tab's close button; canClose false greys it out, closeTitle says why
//   page, stackId  where it belongs, when not where the user is now (a shared terminal)
export function DockPanel({ id, title, icon, status, header, onClose, canClose = true, closeTitle, page, stackId, children }) {
  const dock = useDock()
  const slots = dock ? dock.slotsFor(id) : null
  if (dock) dock.handlers.current.set(id, { onClose, icon })
  useLayoutEffect(() => {
    if (!dock) return undefined
    dock.register(id, { title, status, canClose, closeTitle, page, stackId })
    return () => dock.unregister(id)
  }, [id]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { dock?.update(id, { title, status, canClose, closeTitle }) }, [id, title, status, canClose, closeTitle]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!dock) return null // outside the provider (a render check) it draws nothing
  return (
    <>
      {createPortal(children, slots.body)}
      {header ? createPortal(<div className="flex min-w-0 flex-1 items-center gap-1 border-b bg-surface px-2 py-1">{header}</div>, slots.head) : null}
    </>
  )
}

const DOT = { connected: 'bg-success', error: 'bg-danger', closed: 'bg-danger', connecting: 'bg-warning' }

// DockArea is the dock itself, in the main area's column under the page. Always rendered, so
// the holders it carries are never removed; hidden while nothing belongs here.
export function DockArea() {
  const dock = useDock()
  const body = useRef(null)
  const head = useRef(null)
  const [layout, setLayout] = useState(loadLayout)
  const drag = useRef(null)
  useEffect(() => { try { localStorage.setItem(LAYOUT_KEY, JSON.stringify(layout)) } catch { /* not kept */ } }, [layout])
  useEffect(() => {
    const move = (e) => {
      const d = drag.current
      if (!d) return
      setLayout((l) => ({ ...l, height: Math.min(Math.max(140, d.h0 + (d.y0 - e.clientY)), innerHeight - 160) }))
    }
    const up = () => { drag.current = null; document.body.style.userSelect = '' }
    addEventListener('pointermove', move)
    addEventListener('pointerup', up)
    return () => { removeEventListener('pointermove', move); removeEventListener('pointerup', up) }
  }, [])

  const here = dock ? dock.panels.filter((p) => inScope(p, dock.scope)) : []
  const key = dock ? scopeKey(dock.scope) : ''
  const activeId = here.find((p) => p.id === dock?.active[key])?.id ?? here.at(-1)?.id ?? null
  const expanded = !!dock?.open && here.length > 0
  // Split: two tabs side by side — the active one on the left, a second on the right (two
  // terminals, a console beside its node's files). A click on another tab puts it on the right.
  const [split, setSplit] = useState(false)
  const [rightPick, setRightPick] = useState(null)
  const rightId = split && here.length > 1
    ? (here.find((p) => p.id === rightPick && p.id !== activeId)?.id ?? here.filter((p) => p.id !== activeId).at(-1)?.id)
    : null

  // Every holder goes into the dock once; which one shows is a matter of display.
  useLayoutEffect(() => {
    if (!dock || !body.current || !head.current) return
    for (const [id, s] of dockSlots(dock)) {
      if (!s) continue
      if (s.body.parentElement !== body.current) body.current.appendChild(s.body)
      if (s.head.parentElement !== head.current) head.current.appendChild(s.head)
      const left = expanded && id === activeId
      const right = expanded && id === rightId
      s.body.style.display = left || right ? 'block' : 'none'
      s.body.style.left = right ? '50%' : '0'
      s.body.style.right = left && rightId ? '50%' : '0'
      s.body.style.borderLeft = right ? '1px solid var(--border)' : ''
      s.head.style.display = left || right ? 'flex' : 'none'
    }
  })

  if (!dock) return null
  const select = (id) => {
    if (rightId && id !== activeId) { setRightPick(id); return }
    dock.setActive((a) => ({ ...a, [key]: id }))
    dock.setOpen(true)
  }
  const close = (p) => dock.handlers.current.get(p.id)?.onClose?.()
  return (
    // Always dark: a terminal, a log or a file listing reads as a working surface in either theme.
    <section data-theme="dark" aria-label="Dock" data-terminal-dock
      className={`flex shrink-0 flex-col border-t bg-[#0B0B12] text-fg ${here.length ? '' : 'hidden'}`}
      style={{ height: expanded ? layout.height : undefined }}>
      {expanded && (
        <div role="separator" aria-orientation="horizontal" aria-label="Resize the dock" tabIndex={0}
          onPointerDown={(e) => { drag.current = { y0: e.clientY, h0: layout.height }; document.body.style.userSelect = 'none' }}
          onKeyDown={(e) => {
            if (e.key === 'ArrowUp') setLayout((l) => ({ ...l, height: Math.min(l.height + 24, innerHeight - 160) }))
            if (e.key === 'ArrowDown') setLayout((l) => ({ ...l, height: Math.max(140, l.height - 24) }))
          }}
          className="h-1 w-full shrink-0 cursor-ns-resize bg-border/60 hover:bg-primary focus-visible:bg-primary" />
      )}
      <div className="flex shrink-0 items-center gap-1 border-b bg-surface px-2 py-1">
        <div role="tablist" aria-label="Open here" className="flex min-w-0 flex-1 gap-1 overflow-x-auto">
          {here.map((p) => {
            const on = expanded && (p.id === activeId || p.id === rightId)
            const ic = dock.handlers.current.get(p.id)?.icon
            return (
              <div key={p.id} className={`flex shrink-0 items-center gap-1.5 rounded-md px-2 py-1 text-xs ${on ? 'bg-surface2 text-fg' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>
                <button type="button" role="tab" aria-selected={on} onClick={() => select(p.id)} className="flex items-center gap-1.5">
                  {p.status && <span aria-label={p.status} className={`h-1.5 w-1.5 rounded-full ${DOT[p.status] || 'bg-muted'}`} />}
                  {ic && <span aria-hidden="true" className="text-muted">{ic}</span>}
                  <span className="max-w-[180px] truncate">{p.title}</span>
                </button>
                <button type="button" aria-label={`Close ${p.title}`} title={p.canClose === false ? p.closeTitle : 'Close'} disabled={p.canClose === false}
                  onClick={() => close(p)} className="rounded px-0.5 text-muted hover:text-danger disabled:opacity-30"><Icon.Close size={11} /></button>
              </div>
            )
          })}
        </div>
        {here.length > 1 && expanded && (
          <button type="button" aria-pressed={split} onClick={() => setSplit((v) => !v)} title={split ? 'One tab at a time' : 'Two tabs side by side'}
            className={`rounded px-1.5 py-0.5 text-xs ${split ? 'bg-surface2 text-fg' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>Split</button>
        )}
        <button type="button" onClick={() => dock.setOpen(!dock.open)} aria-expanded={expanded}
          aria-label={expanded ? 'Collapse the dock' : 'Expand the dock'} title={expanded ? 'Collapse' : 'Expand'}
          className="rounded px-1.5 py-0.5 text-muted hover:bg-surface2 hover:text-fg">
          <span className={`inline-block transition-transform ${expanded ? 'rotate-90' : '-rotate-90'}`}><Icon.Chevron size={14} /></span>
        </button>
      </div>
      <div ref={head} className={`${expanded ? 'flex' : 'hidden'} shrink-0`} />
      <div ref={body} className={`relative min-h-0 flex-1 overflow-hidden ${expanded ? '' : 'h-0'}`} />
    </section>
  )
}
const dockSlots = (dock) => dock.panels.map((p) => [p.id, dock.slotOf(p.id)])

// DockMenu is the top bar's list of everything open: the surfaces here first, then the ones
// that belong elsewhere (picking one goes there), and what other providers add (the hidden
// session panel). Nothing while there is nothing to list.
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
  const n = dock.panels.length + extras.length
  if (!n) return null
  const here = dock.panels.filter((p) => inScope(p, dock.scope))
  const away = dock.panels.filter((p) => !inScope(p, dock.scope))
  const pick = (p) => {
    setOpen(false)
    if (!inScope(p, dock.scope)) location.hash = addressOf(p)
    dock.show(p.id)
  }
  const row = (p) => (
    <button key={p.id} role="menuitem" type="button" onClick={() => pick(p)}
      className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm hover:bg-surface2">
      <span className="shrink-0 text-muted">{dock.handlers.current.get(p.id)?.icon}</span>
      <span className="min-w-0 flex-1 truncate">{p.title}</span>
    </button>
  )
  return (
    <div ref={ref} className="relative">
      <button type="button" onClick={() => setOpen((v) => !v)} aria-expanded={open} aria-haspopup="menu" aria-label={`Open surfaces: ${n}`}
        title="Terminals, web UIs and file managers that are open"
        className={`flex h-8 items-center gap-1.5 rounded-[9px] border px-2.5 text-xs font-medium ${open ? 'bg-surface2 text-fg' : 'bg-fg/[0.03] text-muted hover:text-fg'}`}>
        <Icon.Terminal size={14} /> <span className="tabular-nums">{n}</span>
      </button>
      {open && (
        <div role="menu" aria-label="Open surfaces" className="absolute right-0 z-20 mt-2 w-80 rounded-[14px] border bg-surface/95 p-1.5 shadow-xl backdrop-blur-xl">
          {extras.map(([k, x]) => (
            <button key={k} role="menuitem" type="button" onClick={() => { x.onClick(); setOpen(false) }}
              className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left text-sm hover:bg-surface2">
              <span className="shrink-0 text-muted">{x.icon}</span><span className="truncate">{x.label}</span>
            </button>
          ))}
          {here.length > 0 && <div className="px-2.5 pb-0.5 pt-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted">Here</div>}
          {here.map(row)}
          {groups(away, labelOf).map(([label, list]) => (
            <div key={label}>
              <div className="px-2.5 pb-0.5 pt-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted">{label}</div>
              {list.map(row)}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

// groups puts the surfaces that belong elsewhere under where they belong: "Stack lab", or a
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
