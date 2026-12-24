import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { stackApi } from '../lib/stackApi.js'
import { noteSecret } from '../lib/secretRegistry.js'
import { copyText } from '../lib/clipboard.js'
import { accountsText, cliCommand, isHidden, linkHere, listGroups, SHOWN_MS } from '../lib/stackPasswords.js'
import { tileGradient, tileStyle } from '../lib/engines.js'
import { HELP } from '../lib/help.js'
import { Badge, Button, inputCls, NodeCode } from './ui.jsx'
import { Hint } from './Tooltip.jsx'
import { Icon } from './Icons.jsx'

// StackPasswords.jsx — every account of the stack in one list: the panel behind the stack
// toolbar's Passwords button. It takes the place of the Properties column (StackDesigner), whose
// frame and width handle it shares.
//
// The ordinary nodes come in one answer, from what their deployment recorded. A Kubernetes
// cluster is asked on its own, because its operator keeps its passwords and it may be slow or
// stopped: its group is a line that loads, or says why it could not be read, while the rest of
// the list is already in use.
//
// Values are handled as components/Secret.jsx handles them: masked until asked for, copied
// without being shown, and noted for the mirror of a shared session.

const WIDTH_KEY = 'dbcanvas-passwords-width'
const WIDTH = 660 // a generated password (20 characters) on one line
const MIN_WIDTH = 380
// The canvas keeps at least this much beside the panel, or the panel lies over it instead.
const CANVAS_MIN = 480
// Fixed, unlike a Secret's: the masked column lines up, and does not tell the lengths.
const DOTS = '•'.repeat(10)

const loadWidth = () => { try { return Number(localStorage.getItem(WIDTH_KEY)) || WIDTH } catch { return WIDTH } }

// useStackPasswords reads the list, and each cluster in it with a request of its own. Read again
// — reload, or `retry` for one cluster — it keeps what it has until the new answer is there.
function useStackPasswords(stackId) {
  const [groups, setGroups] = useState(null)
  const [error, setError] = useState('')
  const [clusters, setClusters] = useState({}) // frameId → { loading, groups, error }
  const asked = useRef(0) // the newest read: an older one's answers are dropped
  const askedOf = useRef({})

  const readCluster = useCallback(async (frameId) => {
    const turn = (askedOf.current[frameId] || 0) + 1
    askedOf.current[frameId] = turn
    const put = (v) => { if (askedOf.current[frameId] === turn) setClusters((c) => ({ ...c, [frameId]: { ...c[frameId], ...v } })) }
    put({ loading: true, error: '' })
    try {
      const r = await stackApi.clusterPasswords(stackId, frameId)
      put({ loading: false, groups: r?.groups || [] })
    } catch (e) {
      put({ loading: false, groups: null, error: e.message })
    }
  }, [stackId])

  const reload = useCallback(async () => {
    const turn = ++asked.current
    try {
      const r = await stackApi.passwords(stackId)
      if (asked.current !== turn) return
      const got = r?.groups || []
      setGroups(got)
      setError('')
      for (const g of got) if (g.state === 'cluster' && g.frameId) readCluster(g.frameId)
    } catch (e) {
      if (asked.current === turn) setError(e.message)
    }
  }, [stackId, readCluster])

  // A cluster's own groups stand where its placeholder is.
  const list = useMemo(() => (groups || []).flatMap((g) => {
    if (g.state !== 'cluster') return [g]
    const c = clusters[g.frameId]
    if (c?.error) return [{ ...g, state: 'error', note: c.error }]
    if (!c?.groups) return [g]
    if (!c.groups.length) return [{ ...g, state: 'ready', note: g.note || 'No accounts found in this cluster.' }]
    return c.groups.map((x) => ({ ...x, frameId: x.frameId || g.frameId, nodeIds: x.nodeIds?.length ? x.nodeIds : g.nodeIds, retrying: c.loading }))
  }), [groups, clusters])

  return { list, loaded: groups !== null, error, reload, retry: readCluster }
}

// clearLeft is how much of the page's left the canvas tools reach over at the bottom: a panel that
// would cover them ends above them. canOpen and onOpen are "Open node"; openLink is given for a
// shared session's guest, whose browser cannot reach a node's own address.
export default function StackPasswords({
  stackId, stackName, deploying = false, top = 0, clearLeft = 0, guest = false,
  canOpen = () => true, onOpen, openLink = null, onClose, onWidth, shownMs = SHOWN_MS,
}) {
  const { list, loaded, error, reload, retry } = useStackPasswords(stackId)
  const [query, setQuery] = useState('')
  const [unfolded, setUnfolded] = useState(() => new Set())
  // What is shown: with Show all everything but `flipped`, else only `flipped`.
  const [until, setUntil] = useState(0) // when Show all ends; 0 = it is off
  const [left, setLeft] = useState(0) // whole seconds of it, for the button
  const [flipped, setFlipped] = useState(() => new Set())
  const [copied, setCopied] = useState({ key: '', ok: true })
  const [said, setSaid] = useState('')
  const titleId = useId()
  const findRef = useRef(null)

  // Read on opening — during a deploy that is what there is so far — and again when a deploy ends.
  useEffect(() => { reload() }, [reload])
  const wasDeploying = useRef(deploying)
  useEffect(() => {
    if (wasDeploying.current && !deploying) reload()
    wasDeploying.current = deploying
  }, [deploying, reload])
  useEffect(() => { findRef.current?.focus({ preventScroll: true }) }, [])

  const all = until > 0
  const hideAll = useCallback((why = '') => { setUntil(0); setFlipped(new Set()); if (why) setSaid(why) }, [])
  useEffect(() => {
    if (!until) return undefined
    const tick = () => setLeft(Math.max(1, Math.ceil((until - Date.now()) / 1000)))
    tick()
    const end = setTimeout(() => hideAll('Passwords hidden again.'), Math.max(0, until - Date.now()))
    const each = setInterval(tick, 1000)
    // Nobody is looking at a hidden page, and it may come back in front of somebody else.
    const away = () => { if (document.hidden) hideAll() }
    document.addEventListener('visibilitychange', away)
    return () => { clearTimeout(end); clearInterval(each); document.removeEventListener('visibilitychange', away) }
  }, [until, hideAll])

  const copyTimer = useRef(null)
  useEffect(() => () => clearTimeout(copyTimer.current), [])
  const copy = async (key, text, what) => {
    const ok = await copyText(text)
    clearTimeout(copyTimer.current)
    setCopied({ key, ok })
    setSaid(ok ? `Copied ${what}.` : `The browser did not allow copying ${what}.`)
    copyTimer.current = setTimeout(() => setCopied({ key: '', ok: true }), ok ? 1300 : 2600)
  }
  const copyWord = (key, word) => (copied.key !== key ? word : copied.ok ? 'Copied' : 'Refused')

  // ---- Place and width: the Properties column's, over the canvas's right edge ----
  const box = useRef(null)
  const drag = useRef(null)
  const [ownWidth, setOwnWidth] = useState(loadWidth)
  const [room, setRoom] = useState(0) // the page's width
  useEffect(() => {
    const page = box.current?.offsetParent
    if (!page) return undefined
    const read = () => setRoom(page.clientWidth)
    read()
    const ro = new ResizeObserver(read)
    ro.observe(page)
    return () => ro.disconnect()
  }, [])
  const width = room ? Math.min(ownWidth, room - 24) : ownWidth
  const beside = room - width - 24
  useEffect(() => { onWidth?.(beside >= CANVAS_MIN ? width : 0) }, [beside, width, onWidth])
  useEffect(() => { try { localStorage.setItem(WIDTH_KEY, String(ownWidth)) } catch { /* the width lasts while the page is open */ } }, [ownWidth])
  useEffect(() => {
    const move = (e) => { const d = drag.current; if (d) setOwnWidth(Math.min(820, Math.max(MIN_WIDTH, d.w0 + d.x0 - e.clientX))) }
    const up = () => { drag.current = null }
    addEventListener('pointermove', move)
    addEventListener('pointerup', up)
    return () => { removeEventListener('pointermove', move); removeEventListener('pointerup', up) }
  }, [])
  const belowGap = room && beside < clearLeft ? 68 : 12

  // ---- The list ----
  const listed = useMemo(() => listGroups(list, query), [list, query])
  const searching = !!query.trim()
  const accounts = listed.flatMap((g) => [...g.rows, ...g.more])
  const readable = accounts.filter((a) => !isHidden(a))
  const deployed = list.filter((g) => g.state !== 'undeployed')
  const shown = (key) => all !== flipped.has(key)
  const flip = (key) => setFlipped((s) => { const n = new Set(s); n.has(key) ? n.delete(key) : n.add(key); return n })
  const fold = (id) => setUnfolded((s) => { const n = new Set(s); n.has(id) ? n.delete(id) : n.add(id); return n })
  const whyNot = !accounts.length ? 'No password is listed' : !readable.length ? 'Hidden by the host' : undefined

  const row = (g, a) => {
    const of = `${a.user} on ${g.name}`
    const hidden = isHidden(a)
    const on = !hidden && shown(a.key)
    const link = a.link && linkHere(a.link)
    if (!hidden) noteSecret(a.password)
    return (
      <li key={a.key} data-account={a.user}
        className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-0.5 border-t px-3 py-1.5 @xl:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)_minmax(0,1.3fr)_11.75rem]">
        <span className="block min-w-0 text-xs leading-snug">
          <span className="font-mono font-medium text-fg [overflow-wrap:anywhere]">{a.user}</span>
          {a.initial && (
            <Hint text={HELP.uiPasswordInitial} className="ml-1.5 align-middle">
              <span data-initial=""><Badge>initial</Badge><span className="sr-only">: {HELP.uiPasswordInitial}</span></span>
            </Hint>
          )}
        </span>
        <span className="col-start-1 row-start-2 min-w-0 text-xs text-muted @xl:col-start-2 @xl:row-start-1">
          <span className="block">{a.use}</span>
          {a.from && <span className="block font-mono text-[11px] leading-snug [overflow-wrap:anywhere]" title={`Read from the Secret ${a.from}`}>{a.from}</span>}
        </span>
        <span className="col-span-2 row-start-3 min-w-0 @xl:col-span-1 @xl:col-start-3 @xl:row-start-1">
          {hidden
            ? <span className="text-xs text-muted">Hidden by the host</span>
            : <span data-secret="" className={`block font-mono text-xs leading-snug [overflow-wrap:anywhere] ${on ? 'select-all text-fg' : 'text-muted'}`}>{on ? a.password : DOTS}</span>}
        </span>
        <span className="col-start-2 row-span-2 row-start-1 flex flex-wrap items-center justify-end self-center @xl:col-start-4 @xl:row-span-1">
          {!hidden && <>
            <RowButton cell="w-12" onClick={() => flip(a.key)} aria-label={`${on ? 'Hide' : 'Show'} the password of ${of}`}>{on ? 'Hide' : 'Show'}</RowButton>
            <RowButton cell="w-[3.75rem]" onClick={() => copy(a.key, a.password, `the password of ${of}`)} aria-label={`Copy the password of ${of}`}>{copyWord(a.key, 'Copy')}</RowButton>
          </>}
          {a.command && (
            <RowButton cell={last} onClick={() => copy(`${a.key}#`, a.command, `the command to sign in as ${of}`)} title={a.command}
              aria-label={`Copy the command to sign in as ${of}`}>{copyWord(`${a.key}#`, 'Command')}</RowButton>
          )}
          {link && (openLink
            ? <RowButton cell={last} onClick={() => openLink(link)} title={link} aria-label={`Open the sign-in page of ${of}`}>Link</RowButton>
            : <a href={link} target="_blank" rel="noreferrer" title={link} aria-label={`Open the sign-in page of ${of} in a new tab`} className={`${rowBtn} ${last}`}>Link <Icon.External size={12} /></a>)}
          {!a.command && !link && <span aria-hidden="true" className={`hidden @xl:block ${last}`} />}
        </span>
      </li>
    )
  }

  return (
    <section ref={box} aria-labelledby={titleId} data-stack-passwords=""
      onKeyDown={(e) => {
        if (e.key !== 'Escape' || e.defaultPrevented) return
        // One thing a press: what was typed in the search, then the panel.
        e.preventDefault()
        if (query && e.target === findRef.current) setQuery('')
        else onClose?.()
      }}
      className="ui-card @container absolute right-3 z-30 flex flex-col rounded-2xl border bg-surface shadow-2xl"
      style={{ width, top: top || 12, maxHeight: `calc(100% - ${(top || 12) + belowGap}px)` }}>
      <div onPointerDown={(e) => { drag.current = { x0: e.clientX, w0: width } }} title={HELP.uiDragToResize}
        className="absolute left-0 top-4 bottom-4 z-10 w-1.5 -translate-x-1 cursor-ew-resize hover:bg-primary" />
      <header className="shrink-0 space-y-3 px-4 pb-3 pt-4">
        <div className="flex items-start gap-2">
          <div className="min-w-0 flex-1">
            <h3 id={titleId} className="text-sm font-semibold">Passwords</h3>
            <p className="text-xs text-muted">What each deployed node really uses. Copy works without showing.</p>
          </div>
          <button type="button" aria-label="Close passwords" title="Close (Esc)" onClick={onClose}
            className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Close size={14} /></button>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <input ref={findRef} type="text" value={query} onChange={(e) => setQuery(e.target.value)} spellCheck={false} autoComplete="off"
            aria-label="Find an account or node" placeholder="Find an account or node…" className={`${inputCls} min-w-0 flex-[1_1_180px]`} />
          <Button size="sm" variant="outline" disabled={!!whyNot && !all} why={whyNot} title={all ? undefined : HELP.uiPasswordsShowAll}
            aria-label={all ? 'Hide all passwords' : 'Show all passwords for 30 seconds'}
            onClick={() => {
              if (all) { hideAll('Passwords hidden.'); return }
              setFlipped(new Set())
              setUntil(Date.now() + shownMs)
              setSaid('All passwords are shown, for 30 seconds.')
            }}>
            {all ? <>Hide all <span aria-hidden="true" className="min-w-[2.2em] text-right tabular-nums text-muted">{left}s</span></> : 'Show all'}
          </Button>
          <Button size="sm" variant="outline" disabled={!!whyNot} why={whyNot} title={HELP.uiPasswordsCopyAll} aria-label="Copy all listed passwords"
            onClick={() => copy('*', accountsText(stackName, listed), `${readable.length} password${readable.length === 1 ? '' : 's'}`)}>
            {copyWord('*', 'Copy all')}
          </Button>
        </div>
      </header>

      <div role="status" className="sr-only">{said}</div>
      <div className="min-h-0 flex-1 space-y-2.5 overflow-y-auto px-4 pb-4">
        {error && (
          <div role="alert" className="flex items-center gap-2 rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-xs text-danger">
            <span className="min-w-0 flex-1">{error}</span>
            <Button size="sm" variant="outline" onClick={reload}>Try again</Button>
          </div>
        )}
        {!loaded && !error && <p className="py-6 text-center text-sm text-muted">Loading…</p>}
        {loaded && !list.length && <p className="py-6 text-center text-sm text-muted">No accounts yet: nothing in this stack has a password.</p>}
        {loaded && list.length > 0 && !deployed.length && !searching && (
          <p className="text-sm text-muted">Nothing is deployed yet. Each node’s passwords appear here after its deploy.</p>
        )}
        {loaded && list.length > 0 && !listed.length && <p className="py-6 text-center text-sm text-muted">No account or node matches.</p>}

        {listed.map((g) => {
          const open = unfolded.has(g.id)
          const again = g.state === 'error' && g.frameId
          return (
            <div key={g.id} role="group" aria-label={g.name} data-password-group={g.id} className="overflow-hidden rounded-xl border">
              <div className="flex items-center gap-2.5 px-3 py-2">
                <span aria-hidden="true" data-engine-tile={tileGradient(g.type) ? '' : undefined}
                  className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border" style={tileStyle(g.type)}>
                  <NodeCode type={g.type} label={g.kind} size={28} />
                </span>
                <div className="min-w-0 flex-1" title={g.nodes?.length > 1 ? g.nodes.join(', ') : undefined}>
                  <h4 className="truncate text-[13px] font-semibold leading-tight text-fg">{g.name}</h4>
                  {g.kind && <p className="truncate text-xs leading-tight text-muted">{g.kind}</p>}
                </div>
                {again && <Button size="sm" variant="outline" disabled={g.retrying} onClick={() => retry(g.frameId)} aria-label={`Try again to read ${g.name}`}>{g.retrying ? 'Reading…' : 'Try again'}</Button>}
                {onOpen && canOpen(g) && <RowButton onClick={() => onOpen(g)} aria-label={`Open node ${g.name}`}>Open node</RowButton>}
              </div>
              {g.state === 'cluster'
                ? <p role="status" className="flex items-center gap-2 border-t px-3 py-2 text-xs text-muted"><span aria-hidden="true" className="h-2 w-2 shrink-0 animate-pulse rounded-full bg-warning" />Reading this cluster’s passwords…</p>
                : g.state === 'error'
                  ? <p className="border-t px-3 py-2 text-xs text-danger">{g.note || 'The passwords could not be read.'}</p>
                  : g.state === 'undeployed'
                    ? deployed.length > 0 && <p className="border-t px-3 py-2 text-xs text-muted">{g.note || 'Its passwords appear after deploy.'}</p>
                    : (g.note || (!g.rows.length && !g.more.length)) && <p className="border-t px-3 py-2 text-xs text-muted">{g.note || 'No accounts are known here.'}</p>}
              {(g.rows.length > 0 || (open && g.more.length > 0)) && <ul>{g.rows.map((a) => row(g, a))}{open && g.more.map((a) => row(g, a))}</ul>}
              {g.more.length > 0 && (
                <button type="button" aria-expanded={open} onClick={() => fold(g.id)} title={open ? undefined : HELP.uiPasswordsMore}
                  className="flex w-full items-center gap-1.5 border-t px-3 py-1.5 text-left text-xs text-muted hover:bg-surface2 hover:text-fg">
                  <Icon.Chevron size={13} className={open ? 'rotate-180' : ''} />
                  {open ? 'Show fewer' : <><span className="font-medium">{g.more.length} more</span> <span className="min-w-0 truncate">· {g.more.map((a) => a.user).join(', ')}</span></>}
                </button>
              )}
            </div>
          )
        })}
      </div>

      {/* A guest has no terminal on the host's machine. */}
      {!guest && (
        <footer className="flex shrink-0 items-center gap-2 border-t px-4 py-2 text-xs text-muted">
          <span className="shrink-0">In a terminal:</span>
          <code className="min-w-0 truncate font-mono text-fg" title={cliCommand(stackName)}>{cliCommand(stackName)}</code>
          <RowButton onClick={() => copy('cli', cliCommand(stackName), 'the terminal command')} aria-label="Copy the terminal command">{copyWord('cli', 'Copy')}</RowButton>
        </footer>
      )}
    </section>
  )
}

// The buttons of a row have a width each, so they stand in columns down the list whatever they say.
const last = 'w-20'
const rowBtn = 'inline-flex h-7 shrink-0 items-center justify-center gap-1 whitespace-nowrap rounded-lg px-2 text-xs text-muted hover:bg-surface2 hover:text-fg'
function RowButton({ children, cell = '', ...rest }) {
  return <button type="button" className={`${rowBtn} ${cell}`} {...rest}>{children}</button>
}
