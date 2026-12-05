import { createContext, useContext, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from './Icons.jsx'
import { Hint } from './Tooltip.jsx'
import { Avatar } from './Avatar.jsx'
import { DIAGNOSE_PAGES, DIAGNOSE_TABS, lastDiagnosePage } from '../lib/route.js'

// Shell.jsx — the frame every page sits in: a 60 px icon rail on the left, a 52 px top
// bar with the breadcrumb, ⌘K, presence, Share and notifications, and one main area. There
// are no page windows and no tabs: a page is opened once and kept (App.jsx).

// RAIL is the rail, top to bottom. An entry is a page, or a group whose pages open from a
// flyout menu beside the rail (Data tools, Diagnose). Profile, not named here, is reached from
// the account menu and ⌘K.
export const RAIL = [
  { page: 'stack-designer', label: 'Stacks', icon: 'Stacks' },
  { page: 'database-explorer', label: 'Database Explorer', icon: 'Explorer' },
  { group: 'data', label: 'Data tools', icon: 'Database', pages: ['data-generator', 'queryrun', 'benchmark', 'sample-code'] },
  // Diagnose is one workspace with its tools as tabs (components/DiagnoseTabs.jsx), so its rail
  // button opens it — on the tab used last — rather than a menu of eight pages.
  { group: 'diagnose', label: 'Diagnose', icon: 'Pulse', pages: DIAGNOSE_PAGES, direct: true },
  { page: 'scratchboard', label: 'Scratchboard', icon: 'Pencil' },
  { page: 'kanban', label: 'Kanban', icon: 'Kanban' },
]
export const RAIL_BOTTOM = [
  { page: 'api', label: 'API', icon: 'Code' },
  { page: 'settings', label: 'Settings', icon: 'Settings' },
]

// railEntryOf is the rail entry a page lives under (its own, or its group's), or null.
export function railEntryOf(pageId) {
  return [...RAIL, ...RAIL_BOTTOM].find((r) => r.page === pageId || r.pages?.includes(pageId)) || null
}

// crumbsFor is the breadcrumb for a page: its group (when it has one), its name, then what
// the page itself says it has open (a stack's name). Each crumb is { label, onClick? }.
export function crumbsFor(nav, pageId, own = {}) {
  const meta = nav.find((n) => n.id === pageId)
  const entry = railEntryOf(pageId)
  const out = []
  if (entry?.group) out.push({ label: entry.label })
  // A Diagnose tool is named as its tab is ("Diagnose / Packets"), so the breadcrumb and the tab
  // under it say the same word.
  const tabName = DIAGNOSE_TABS.find(([id]) => id === pageId)?.[2]
  const name = entry && !entry.group ? entry.label : (meta && tabName) || meta?.label || 'Page not found'
  out.push({ label: name, onClick: own.onRoot || null })
  for (const c of own.items || []) out.push(c)
  return out
}

// A page says what it has open with useCrumbs: items after the page's name, and onRoot, which
// makes the page's name a link back to its first screen (Stacks › a stack → the stack list).
// stack, when the page has one open ({ id, name }), is what the top bar's Share starts a
// session on.
const CrumbCtx = createContext(null)
export const CrumbProvider = CrumbCtx.Provider
export function useCrumbs(items, onRoot, stack = null) {
  const set = useContext(CrumbCtx)
  const key = JSON.stringify([(items || []).map((c) => c.label), stack?.id ?? null, stack?.name ?? null])
  const rootRef = useRef(onRoot)
  rootRef.current = onRoot
  const hasRoot = !!onRoot
  useEffect(() => {
    if (!set) return
    set({ items: items || [], onRoot: hasRoot ? () => rootRef.current?.() : null, stack })
    return () => set(null)
  }, [set, key, hasRoot]) // eslint-disable-line react-hooks/exhaustive-deps
}

export function Breadcrumb({ crumbs }) {
  return (
    <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-2 text-[13.5px]">
      {crumbs.map((c, i) => {
        const last = i === crumbs.length - 1
        return (
          <span key={i} className="flex min-w-0 items-center gap-2">
            {i > 0 && <span aria-hidden="true" className="text-muted/60">/</span>}
            {c.onClick && !last
              ? <button type="button" onClick={c.onClick} className="truncate text-muted hover:text-fg">{c.label}</button>
              : <span className={`truncate ${last ? 'font-semibold text-fg' : 'text-muted'}`} aria-current={last ? 'page' : undefined}>{c.label}</span>}
          </span>
        )
      })}
    </nav>
  )
}

// RailButton is one 40 px square on the rail: the active one wears the accent gradient.
function RailButton({ label, icon, active, onClick, expanded, refEl, haspopup }) {
  const Ico = Icon[icon] || Icon.Dashboard
  return (
    <Hint text={label} placement="right" delay={600}>
      <button ref={refEl} type="button" aria-label={label} aria-current={active ? 'page' : undefined}
        aria-haspopup={haspopup ? 'menu' : undefined} aria-expanded={haspopup ? !!expanded : undefined} onClick={onClick}
        className={`flex h-10 w-10 items-center justify-center rounded-[11px] transition ${active
          ? 'text-white shadow-[0_6px_18px_-4px_var(--grad-from)]'
          : 'text-muted hover:bg-surface2 hover:text-fg'}`}
        style={active ? { backgroundImage: 'linear-gradient(135deg, var(--grad-from), var(--grad-to))', color: 'var(--grad-fg)' } : undefined}>
        <Ico size={18} />
      </button>
    </Hint>
  )
}

// RailGroup is a rail entry with a flyout of pages. The menu is portalled beside the rail
// (fixed, above the page and its panels, below dialogs), focuses its first item, moves with
// the arrow keys and closes on Escape, a pick, or a press outside it.
function RailGroup({ entry, nav, active, onOpen }) {
  const [open, setOpen] = useState(false)
  const btn = useRef(null)
  const menu = useRef(null)
  const [pos, setPos] = useState(null)
  const pages = entry.pages.map((id) => nav.find((n) => n.id === id)).filter(Boolean)
  useLayoutEffect(() => {
    if (!open || !btn.current) return
    const r = btn.current.getBoundingClientRect()
    setPos({ left: r.right + 10, top: Math.max(8, Math.min(r.top, innerHeight - 40 - pages.length * 46)) })
  }, [open, pages.length])
  useEffect(() => {
    if (!open) return
    menu.current?.querySelector('[role="menuitem"]')?.focus()
    const down = (e) => { if (!menu.current?.contains(e.target) && !btn.current?.contains(e.target)) setOpen(false) }
    const key = (e) => { if (e.key === 'Escape') { setOpen(false); btn.current?.focus() } }
    addEventListener('pointerdown', down, true)
    addEventListener('keydown', key)
    return () => { removeEventListener('pointerdown', down, true); removeEventListener('keydown', key) }
  }, [open, pos])
  if (!pages.length) return null
  const move = (e) => {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
    e.preventDefault()
    const items = [...menu.current.querySelectorAll('[role="menuitem"]')]
    const i = items.indexOf(document.activeElement)
    items[(i + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length]?.focus()
  }
  return (
    <>
      <RailButton refEl={btn} label={entry.label} icon={entry.icon} active={entry.pages.includes(active)}
        haspopup expanded={open} onClick={() => setOpen((v) => !v)} />
      {open && createPortal(
        <div ref={menu} role="menu" aria-label={entry.label} onKeyDown={move} style={pos || { left: -9999, top: 0 }}
          className="fixed z-[70] w-72 rounded-[14px] border bg-surface/90 p-1.5 shadow-2xl backdrop-blur-xl">
          <div className="px-2.5 pb-1 pt-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted">{entry.label}</div>
          {pages.map((p) => {
            const Ico = Icon[p.icon] || Icon.Dashboard
            return (
              <button key={p.id} role="menuitem" type="button" onClick={(e) => { setOpen(false); onOpen(p.id, e) }}
                className={`flex w-full items-start gap-2.5 rounded-lg px-2.5 py-2 text-left hover:bg-surface2 focus:bg-surface2 focus:outline-none ${p.id === active ? 'text-primary' : 'text-fg'}`}>
                <Ico size={16} className="mt-0.5 shrink-0" />
                <span className="min-w-0">
                  <span className="block text-sm font-medium">{p.label}</span>
                  {p.short && <span className="block truncate text-xs text-muted">{p.short}</span>}
                </span>
              </button>
            )
          })}
        </div>,
        document.body,
      )}
    </>
  )
}

// RAIL_W is the rail's width; index.css has it as --rail-w for the fixed layers that start
// right of it (the terminal dock, the floating windows' area).
export const RAIL_W = 60

export function IconRail({ nav, active, onOpen }) {
  const has = (id) => nav.some((n) => n.id === id)
  const directTo = (r) => {
    const last = lastDiagnosePage()
    return r.pages.includes(last) && has(last) ? last : r.pages.find(has)
  }
  const item = (r) => r.direct
    ? r.pages.some(has) && <RailButton key={r.group} label={r.label} icon={r.icon} active={r.pages.includes(active)} onClick={(e) => onOpen(directTo(r), e)} />
    : r.group
    ? <RailGroup key={r.group} entry={r} nav={nav} active={active} onOpen={onOpen} />
    : has(r.page) && <RailButton key={r.page} label={r.label} icon={r.icon} active={active === r.page} onClick={(e) => onOpen(r.page, e)} />
  return (
    <nav aria-label="Main" className="relative z-[46] flex w-[60px] shrink-0 flex-col items-center gap-1.5 border-r bg-surface/70 py-3 backdrop-blur-xl">
      <div aria-hidden="true" className="mb-2 flex h-8 w-8 items-center justify-center rounded-[9px] text-white shadow-[0_4px_14px_-2px_var(--grad-from)]"
        style={{ backgroundImage: 'linear-gradient(135deg, var(--grad-from), var(--grad-to))', color: 'var(--grad-fg)' }}>
        <Icon.Brand size={17} />
      </div>
      {RAIL.map(item)}
      <div className="flex-1" />
      {RAIL_BOTTOM.map(item)}
    </nav>
  )
}

// Presence is who is in the shared session, as overlapping avatars: the host, then the guests
// who were let in. Nothing when there is no session.
export function Presence({ presence }) {
  if (!presence) return null
  const people = [
    ...(presence.host ? [{ key: 'host', name: presence.host.name, avatar: presence.host.avatar, role: 'host' }] : []),
    ...(presence.guests || []).filter((g) => g.state === 'admitted').map((g) => ({ key: g.id, name: g.name, avatar: g.avatar, role: 'guest' })),
  ]
  if (!people.length) return null
  const shown = people.slice(0, 4)
  return (
    <div role="group" aria-label={`In this session: ${people.map((p) => p.name || 'someone').join(', ')}`} className="flex items-center">
      {shown.map((p, i) => (
        <span key={p.key} className={`rounded-full ring-2 ring-bg ${i ? '-ml-2' : ''}`}>
          <Avatar avatar={p.avatar} name={p.name} size={26} title={`${p.name || 'someone'} (${p.role})`} />
        </span>
      ))}
      {people.length > shown.length && (
        <span className="-ml-2 flex h-[26px] min-w-[26px] items-center justify-center rounded-full bg-surface2 px-1 text-[10.5px] font-semibold ring-2 ring-bg">
          +{people.length - shown.length}
        </span>
      )}
    </div>
  )
}
