import { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { Icon } from '../components/Icons.jsx'
import { useSession } from '../session/SessionProvider.jsx'
import { sharedTermSocket, termSizer } from '../lib/sharedTerm.js'
import { shareApi } from '../lib/shareApi.js'
import { termClaimed } from '../lib/termClaims.js'
import { DockPanel, useDock } from '../dock/Dock.jsx'
import { stackUnavailable } from '../lib/stackGone.js'
import { useTerminalDark, xtermOptions } from '../lib/terminalTheme.js'
import { useTermFontSize } from '../lib/terminalFont.js'

// A top-level terminal manager. Because the provider lives above the page switch, xterm
// instances and their WebSockets stay mounted across navigation — a session is not reset when
// you leave and come back.
//
// Each session is a tab of a terminal window (dock/Dock.jsx), belonging to the page — and on Database
// Stacks the stack — it was opened from: it shows there, and is listed in the top bar
// everywhere else. The xterm is opened into a host <div> of its own, made once, so scrollback
// and the live socket survive the tab being hidden.

const TermCtx = createContext(null)
export const useTerminals = () => useContext(TermCtx)

// The terminal is set in the app's bundled monospace (main.jsx imports it), not
// whatever the OS calls ui-monospace. xterm measures one character when it opens and
// lays the grid out from that, so a face that arrives later would leave every column
// the wrong width: the font is asked for as soon as this module loads (a terminal is
// never the first thing on screen, so it is normally there in time), and a terminal
// that did open first is re-measured when it lands — see attach.
const TERM_FONT = '"Geist Mono Variable", ui-monospace, monospace'
const TERM_FONT_READY = typeof document !== 'undefined' && document.fonts?.load
  ? document.fonts.load('13px "Geist Mono Variable"').catch(() => {})
  : Promise.resolve()


export function TerminalProvider({ children }) {
  const [sessions, setSessions] = useState([]) // [{ id, title, status, shared, stackId, nodeId, user }]
  const sessionsRef = useRef(sessions)
  sessionsRef.current = sessions
  const dock = useDock()
  const dockRef = useRef(dock)
  dockRef.current = dock
  const termsRef = useRef(new Map()) // id -> { term, ws, host, opened, shared, sizer, drive }
  // Light or dark (lib/terminalTheme.js): a new terminal opens in it, and the open ones repaint
  // when it changes — the theme, the OS under System, or the Terminal preference. No reconnect.
  const termDark = useTerminalDark()
  const termDarkRef = useRef(termDark)
  termDarkRef.current = termDark
  useEffect(() => {
    const o = xtermOptions(termDark)
    for (const t of termsRef.current.values()) {
      try { t.term.options.theme = o.theme; t.term.options.minimumContrastRatio = o.minimumContrastRatio } catch { /* disposed */ }
      if (t.host) t.host.style.background = o.theme.background
    }
  }, [termDark])
  // The text size (lib/terminalFont.js, set from a terminal window's top bar): a new terminal
  // opens at it, and the open ones change to it at once. A shown one is fitted again here (its box
  // did not change, so nothing else would); a hidden one is fitted when it is shown.
  const fontSize = useTermFontSize()
  const fontSizeRef = useRef(fontSize)
  fontSizeRef.current = fontSize
  useEffect(() => {
    for (const t of termsRef.current.values()) {
      try {
        if (!t.sizer.refit()) t.term.options.fontSize = fontSize
      } catch { /* disposed */ }
    }
  }, [fontSize])
  const counter = useRef(0)

  const setStatus = useCallback((id, status) => {
    setSessions((ss) => ss.map((s) => (s.id === id ? { ...s, status } : s)))
  }, [])

  // A shared session (session/SessionProvider.jsx) changes where a terminal comes
  // from: opened by the driver or the host, it is one shell the whole session sees
  // (app/shareterm.go), and every browser — the opener's too — attaches to it when
  // the hub announces it. Outside a session a terminal is this browser's alone.
  const share = useSession()
  const shareRef = useRef(share)
  shareRef.current = share

  // attach creates a session from a socket URL: the xterm, its host div, its window tab. conn,
  // given instead of a URL, is a relay with a WebSocket's shape (send, close, onmessage, …):
  // a terminal another page draws, moved into a window here (attachRelay).
  const attach = useCallback(({ id, title, url, conn, shared, stackId, nodeId, user, pod, back }) => {
    const term = new Terminal({
      fontSize: fontSizeRef.current, cursorBlink: true, convertEol: false,
      fontFamily: TERM_FONT, ...xtermOptions(termDarkRef.current),
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    const entry = { opened: false }
    const sizer = termSizer(term, fit, {
      base: () => fontSizeRef.current, shared: !!shared, ask: (cols, rows) => tellSize(cols, rows),
      box: () => (entry.opened && entry.host.offsetWidth && entry.host.offsetHeight ? entry.host : null),
    })
    // Re-measure once the face is in. xterm only re-measures when fontFamily CHANGES,
    // hence the round trip through a fallback; a no-op for a terminal not yet opened.
    TERM_FONT_READY.then(() => {
      if (!term.element) return
      term.options.fontFamily = 'monospace'
      term.options.fontFamily = TERM_FONT
      try { sizer.refit() } catch { /* */ }
    })

    // A shared terminal has the size of whoever drives (lib/sharedTerm.js).
    const ws = conn || (shared
      ? sharedTermSocket(url, { still: () => { const s = shareRef.current; return s.active && s.terms.some((t) => t.id === shared) } })
      : new WebSocket(url))
    if (!conn && !shared) ws.binaryType = 'arraybuffer'
    const enc = new TextEncoder()

    ws.onmessage = (e) => term.write(typeof e.data === 'string' ? e.data : new Uint8Array(e.data))
    const tellSize = (cols, rows) => { try { ws.send(JSON.stringify({ type: 'resize', cols, rows })) } catch { /* */ } }
    const drive = (on) => {
      term.options.disableStdin = !on
      sizer.drive(on)
    }
    ws.onopen = () => {
      setStatus(id, 'connected')
      if (shared) term.write('', () => drive(shareRef.current.isDriver))
      else tellSize(term.cols, term.rows)
    }
    ws.onsize = sizer.size
    ws.onreset = () => { setStatus(id, 'connecting'); term.write('', () => term.reset()) }
    ws.onclose = () => { setStatus(id, 'closed'); term.write('\r\n\x1b[33m[session closed]\x1b[0m\r\n') }
    ws.onerror = () => setStatus(id, 'error')

    term.onData((d) => { if (ws.readyState === WebSocket.OPEN) ws.send(enc.encode(d)) })
    term.onResize(({ cols, rows }) => { if (!shared && ws.readyState === WebSocket.OPEN) tellSize(cols, rows) })

    // The xterm's own host div, made once: the tab's body adopts it. content-box, because the
    // fit reads its height and width, which must not count the padding.
    const host = document.createElement('div')
    host.style.cssText = 'position:absolute;inset:0;padding:4px;box-sizing:content-box'
    host.style.background = xtermOptions(termDarkRef.current).theme.background

    termsRef.current.set(id, Object.assign(entry, { term, ws, host, shared, sizer, drive }))
    setSessions((ss) => [...ss, { id, title, status: 'connecting', shared: !!shared, stackId, nodeId, user: user || '', pod: pod?.name || '', back: back || '' }])
    if (conn) setTimeout(() => { try { ws.onopen?.() } catch { /* */ } }, 0)
  }, [setStatus])

  // attachRelay draws a terminal another page relays (a Cluster Cadet lab terminal) in a
  // window here, as a tab like any other: the same shell, only drawn here. Closing the tab
  // gives it back to the page (back names where it goes).
  const relays = useRef(0)
  const attachRelay = useCallback(({ win, title, stackId, nodeId, conn, back }) => {
    const id = `relay:${win}:${++relays.current}`
    attach({ id, title, conn, stackId, nodeId, back })
    dockRef.current?.focusSoon(`term:${id}`)
    return id
  }, [attach])

  // pod, when given, opens the console one layer further in: inside a container of a
  // pod in the Kubernetes cluster this node runs, rather than in the node itself
  // ({ namespace, name, container, shell } — see app/k3dpods.go). Same socket, same
  // protocol; the server decides what to exec.
  const openTerminal = useCallback(({ stackId, nodeId, title, user, pod, fresh }) => {
    // A stack being deleted, or already gone, has no node to open a console on (lib/stackGone.js).
    if (stackUnavailable(stackId)) return
    // One tab per node: a console already open on this node (as this user, in this pod) is shown
    // rather than a second one opened. fresh (the tab's "New console") opens another anyway.
    if (!fresh) {
      const open = sessionsRef.current.find((x) => !x.shared && x.stackId === stackId && x.nodeId === nodeId && x.user === (user || '') && x.pod === (pod?.name || ''))
      if (open) { dockRef.current?.focusTab(`term:${open.id}`); return }
    }
    const sh = shareRef.current
    if (sh.active) {
      if (!sh.isDriver && !sh.isHost) {
        sh.notice('Ask the host for control to open a terminal.')
        return
      }
      sh.openSharedTerm({
        stackId, nodeId, title: title || nodeId, user,
        namespace: pod?.name ? (pod.namespace || 'default') : '', pod: pod?.name || '',
        container: pod?.container || '', shell: pod?.name ? (pod.shell || 'auto') : '',
      }).catch((e) => sh.notice(e.message))
      return // the hub's terminal-open opens it here, and everywhere else
    }
    // A fresh session id every call → multiple concurrent terminals per node.
    const n = ++counter.current
    const id = `${stackId}:${nodeId}#${n}`
    const proto = location.protocol === 'https:' ? 'wss' : 'ws'
    const params = new URLSearchParams()
    if (user) params.set('user', user)
    if (pod?.name) {
      params.set('namespace', pod.namespace || 'default')
      params.set('pod', pod.name)
      params.set('container', pod.container || '')
      params.set('shell', pod.shell || 'auto')
    }
    const qs = params.toString()
    const q = qs ? `?${qs}` : ''
    attach({ id, stackId, nodeId, user, pod, title: `${title || nodeId} · ${n}`, url: `${proto}://${location.host}/api/stacks/${stackId}/nodes/${nodeId}/term${q}` })
    // Opened here, by this user: typing goes to it straight away.
    dockRef.current?.focusSoon(`term:${id}`)
  }, [attach])

  // The nodes a console can be opened on, per stack, as the Stacks page last saw them running
  // ([{ id, label, user }]): the "New console" picker lists them.
  const consoleNodes = useRef(new Map())
  const setConsoleNodes = useCallback((stackId, list) => { consoleNodes.current.set(stackId, list) }, [])

  // Shared terminals a viewer closed for themselves, so the list below does not
  // reopen them.
  const dismissed = useRef(new Set())

  const dropTerminal = useCallback((id) => {
    const t = termsRef.current.get(id)
    if (t) {
      try { t.ws.close() } catch { /* */ }
      try { t.term.dispose() } catch { /* */ }
      try { t.host.remove() } catch { /* */ }
      termsRef.current.delete(id)
    }
    setSessions((ss) => ss.filter((s) => s.id !== id))
  }, [])

  // A shared terminal is closed by whoever has control, for everyone. Anyone else —
  // the host too, while a guest drives — cannot (the server refuses it as well).
  const closeTerminal = useCallback((id) => {
    const t = termsRef.current.get(id)
    const sh = shareRef.current
    if (t?.shared && sh.active) {
      if (!sh.isDriver) { sh.notice('Only whoever has control can close a shared terminal.'); return }
      sh.closeSharedTerm(t.shared)
      return
    }
    dropTerminal(id)
  }, [dropTerminal])
  // canClose is what the close buttons ask.
  const canClose = useCallback((s) => !s.shared || !share.active || share.isDriver, [share.active, share.isDriver])

  // The session's shared terminals, kept in step with the hub: a viewer for each one
  // open, and gone when it closes (or when the session does). One a Pager Panic window
  // draws in its game is left to that window (lib/termClaims.js).
  useEffect(() => {
    const open = new Set(share.active ? share.terms.map((t) => t.id) : [])
    for (const t of share.active ? share.terms : []) {
      const id = `share:${t.id}`
      if (!termsRef.current.has(id) && !dismissed.current.has(t.id) && !termClaimed(t)) {
        attach({ id, title: `${t.title} · shared`, url: shareApi.termURL(share.sid, t.id), shared: t.id, stackId: t.stackId })
      }
    }
    for (const [id, t] of termsRef.current) {
      if (t.shared && !open.has(t.shared)) dropTerminal(id)
    }
  }, [share.active, share.sid, share.terms, attach, dropTerminal])

  // Control moving moves the keyboard, and with it whose window the shell's size is.
  useEffect(() => {
    for (const t of termsRef.current.values()) if (t.shared) { try { t.drive(share.isDriver) } catch { /* disposed */ } }
  }, [share.isDriver])

  const value = { sessions, openTerminal, closeTerminal, canClose, setConsoleNodes, attachRelay, dropRelay: dropTerminal }
  const labels = tabLabels(sessions)
  return (
    <TermCtx.Provider value={value}>
      {children}
      {sessions.map((s) => (
        <DockPanel key={s.id} id={`term:${s.id}`} title={s.title} tab={labels.get(s.id)?.tab} tip={labels.get(s.id)?.tip} status={s.status} stackId={s.stackId}
          icon={<Icon.Terminal size={12} />} onClose={() => closeTerminal(s.id)}
          onFocus={() => termsRef.current.get(s.id)?.term.focus()}
          header={s.back ? (
            <>
              <span className="min-w-0 truncate font-mono text-[11px] opacity-70" title={s.title}>{s.title}</span>
              <button type="button" onClick={() => dropTerminal(s.id)} title="The same shell goes back into the Cluster Cadet window"
                className="ml-auto flex items-center gap-1 rounded px-1.5 py-0.5 text-xs text-muted hover:bg-surface2 hover:text-fg">
                Back to {s.back}
              </button>
            </>
          ) : !s.shared && s.nodeId && !s.pod ? (
            // The row says which node and user this console is on (a tab shows a short name), and
            // holds the way to another one.
            <>
              <span className="min-w-0 truncate font-mono text-[11px] opacity-70" title={labels.get(s.id)?.tip || s.title}>{s.title}</span>
              <NewConsole session={s} nodes={() => consoleNodes.current.get(s.stackId) || []} openTerminal={openTerminal} />
            </>
          ) : null}
          canClose={canClose(s)} closeTitle="Only whoever has control can close a shared terminal">
          <TermBody term={termsRef.current.get(s.id)} />
        </DockPanel>
      ))}
    </TermCtx.Provider>
  )
}

// tabLabels is each session's tab: the node's name ("galera02"), a later session on the same node
// numbered ("galera02 (2)"); the user and the session number are in the tooltip
// ("galera02 · root · session 5"). A shared terminal keeps its whole title.
export function tabLabels(sessions) {
  const out = new Map()
  const seen = new Map()
  for (const s of sessions) {
    if (s.shared || !s.nodeId) { out.set(s.id, { tab: s.title, tip: s.title }); continue }
    const m = / · (\d+)$/.exec(s.title)
    const base = m ? s.title.slice(0, m.index) : s.title
    const name = base.split(' · ')[0]
    const key = `${s.stackId}|${s.nodeId}|${s.pod || ''}`
    const k = (seen.get(key) || 0) + 1
    seen.set(key, k)
    out.set(s.id, { tab: k > 1 ? `${name} (${k})` : name, tip: m ? `${base} · session ${m[1]}` : base })
  }
  return out
}

// consoleChoices is the New console menu for session s, from the stack's running nodes
// ([{ id, label, user, frameId }]): [{ id, title, user }], its own node first.
export function consoleChoices(s, all) {
  const here = { id: s.nodeId, title: s.title.replace(/ · \d+$/, ''), user: s.user || undefined }
  const cluster = all.find((n) => n.id === s.nodeId)?.frameId
  const others = all.filter((n) => n.id !== s.nodeId)
  const ordered = cluster ? [...others.filter((n) => n.frameId === cluster), ...others.filter((n) => n.frameId !== cluster)] : others
  return [here, ...ordered.map((n) => ({ id: n.id, title: `${n.label} · ${n.user === '0' || !n.user ? 'root' : n.user}`, user: n.user }))]
}

// NewConsole is a terminal's "New console": a menu of the stack's running nodes, the terminal's
// own node first (as its user), then the other members of its cluster, then the rest in canvas
// order, so another session can be on any of them.
function NewConsole({ session: s, nodes, openTerminal }) {
  const [open, setOpen] = useState(false)
  const ref = useRef(null)
  useEffect(() => {
    if (!open) return undefined
    const down = (e) => { if (!ref.current?.contains(e.target)) setOpen(false) }
    const key = (e) => { if (e.key === 'Escape') setOpen(false) }
    addEventListener('pointerdown', down, true)
    addEventListener('keydown', key)
    return () => { removeEventListener('pointerdown', down, true); removeEventListener('keydown', key) }
  }, [open])
  const list = open ? consoleChoices(s, nodes()) : []
  const pick = (n) => { setOpen(false); openTerminal({ stackId: s.stackId, nodeId: n.id, user: n.user, title: n.title, fresh: true }) }
  return (
    <div ref={ref} className="relative ml-auto">
      <button type="button" aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen((v) => !v)}
        className="flex items-center gap-1 rounded px-1.5 py-0.5 text-xs text-muted hover:bg-surface2 hover:text-fg">
        <Icon.Plus size={12} /> New console <Icon.Chevron size={11} />
      </button>
      {open && (
        <div role="menu" aria-label="Open a console on" className="absolute right-0 top-full z-10 mt-1 max-h-72 w-60 overflow-auto rounded-xl border bg-surface p-1 text-sm text-fg shadow-xl">
          {list.map((n, i) => (
            <button key={`${n.id}|${n.user || ''}`} type="button" role="menuitem" onClick={() => pick(n)}
              className="flex w-full items-center gap-2 rounded-lg px-2.5 py-1.5 text-left font-mono text-xs hover:bg-surface2">
              <span className="min-w-0 flex-1 truncate">{n.title}</span>
              {i === 0 && <span className="shrink-0 font-sans text-[11px] text-muted">this node</span>}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

// TermBody is a terminal's tab: it adopts the session's host div, opens the xterm into it the
// first time, and fits the grid to the tab whenever its size changes (shown, its window resized or split).
function TermBody({ term: t }) {
  const ref = useRef(null)
  useEffect(() => {
    const el = ref.current
    if (!el || !t) return undefined
    if (t.host.parentElement !== el) el.appendChild(t.host)
    if (!t.opened) { try { t.term.open(t.host) } catch { /* */ } t.opened = true }
    const ro = new ResizeObserver(() => {
      if (el.offsetWidth && el.offsetHeight) requestAnimationFrame(() => { try { t.sizer.refit() } catch { /* */ } })
    })
    ro.observe(el)
    return () => ro.disconnect()
  }, [t])
  // The xterm draws its own background; this one shows for the moment before it opens.
  return <div ref={ref} className="absolute inset-0" style={{ background: t?.term?.options?.theme?.background }} />
}
