'use strict';
// Terminals on the cluster's nodes, in a dock at the bottom of the page, so they stay put
// while the page above redraws. Inside DBCanvas the page asks for a shell with
// dbcanvas:term-attach and a MessagePort; DBCanvas opens the node's terminal and relays it
// over the port, so this page gets a shell and never a credential. In a shared session
// DBCanvas may also offer a terminal someone else opened (dbcanvas:term-shared) and says
// who has the keyboard (control).
//
// The dock also keeps the command lines typed since the lab started, for the debrief's
// Faster way tip and the attempts log.

const Term = (() => {
  const inDBCanvas = window.parent !== window;
  const sessions = [] // {id, nodeId, host, term, fit, el, port, status, shared, driving}
  let tab = null
  let count = 0
  let minimized = false
  let floating = false
  let full = false
  // The dock's height when docked, and its box when undocked; remembered across visits.
  const keep = (() => { try { return JSON.parse(localStorage.getItem('cc-dock') || '{}') } catch { return {} } })()
  const save = () => { try { localStorage.setItem('cc-dock', JSON.stringify(keep)) } catch { /* private mode */ } }
  // The text size, from the bar's A− and A+: one for every terminal, under the same key as
  // DBCanvas's own terminals (app/web/src/lib/terminalFont.js), so either one sets both.
  const FONT_KEY = 'dbcanvas-term-font-size'
  const FONT_DEFAULT = 13
  const FONT_SIZES = [10, 11, 12, 13, 14, 15, 16, 18, 20, 22, 24]
  const clampFont = (v) => { const n = Math.round(Number(v)); return !Number.isFinite(n) || n <= 0 ? FONT_DEFAULT : Math.max(FONT_SIZES[0], Math.min(FONT_SIZES[FONT_SIZES.length - 1], n)) }
  const readFont = () => { try { return clampFont(localStorage.getItem(FONT_KEY) ?? FONT_DEFAULT) } catch { return FONT_DEFAULT } }
  let fontSize = readFont()
  let lines = []
  let buf = ''
  let stackId = 0
  const THEME = { background: '#141228', foreground: '#ecebf5', cursor: '#9d8cff', cursorAccent: '#141228', selectionBackground: '#6246ea66' }
  const $ = (id) => document.getElementById(id)
  const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]))

  function available () { return inDBCanvas && !!window.Terminal && !!window.FitAddon }

  // record keeps the command lines typed, roughly: printable keys, backspace, Ctrl-C and
  // Enter. Arrow keys and tab completion make it approximate, which is enough for a tip.
  function record (d) {
    if (d.startsWith('\x1b')) return
    for (const c of d) {
      if (c === '\r' || c === '\n') {
        const l = buf.trim()
        if (l) lines.push(l)
        if (lines.length > 500) lines = lines.slice(-500)
        buf = ''
      } else if (c === '\x7f' || c === '\b') buf = buf.slice(0, -1)
      else if (c === '\x03' || c === '\x15') buf = ''
      else if (c >= ' ') buf += c
    }
  }

  function open (sid, nodeId, host) {
    stackId = sid
    if (!available()) return false
    const have = sessions.find((x) => x.nodeId === nodeId && x.status !== 'closed')
    if (have) { show(have.id); return true }
    const ch = new MessageChannel()
    const s = mount(nodeId, host, ch.port1, '')
    s.timer = setTimeout(() => { if (s.status === 'connecting') s.ended('DBCanvas did not answer') }, 12000)
    window.parent.postMessage({ type: 'dbcanvas:term-attach', stackId: sid, nodeId, title: `${host} · Cluster Cadet` }, location.origin, [ch.port2])
    show(s.id)
    return true
  }

  function adopt (m, port) {
    if (!window.Terminal || !window.FitAddon || sessions.some((x) => x.shared === m.id && x.status !== 'closed')) { port.close(); return }
    const host = String(m.title || m.nodeId).split(' · ')[0]
    const s = mount(String(m.nodeId || ''), host, port, String(m.id))
    show(s.id, true)
  }

  function mount (nodeId, host, port, shared) {
    const id = `t${++count}`
    const el = document.createElement('div')
    el.className = 'term-host'
    $('dock-panes').appendChild(el)
    const term = new window.Terminal({ fontFamily: 'ui-monospace, "SF Mono", Menlo, Consolas, monospace', fontSize, lineHeight: 1.1, cursorBlink: true, scrollback: 5000, theme: THEME })
    const fit = new window.FitAddon.FitAddon()
    term.loadAddon(fit)
    term.open(el)
    const s = { id, nodeId, host, term, fit, el, port, status: 'connecting', shared, driving: true }
    sessions.push(s)
    const enc = new TextEncoder()
    const send = (m) => { if (s.status !== 'closed') s.port.postMessage(m) }
    // fresh wipes the screen and what scrolled off it, then has the shell draw its prompt
    // again: Ctrl-U drops a half-typed line and Ctrl-L redraws. The shell itself is not
    // restarted, so its directory and an ssh to another node stay as they are.
    s.fresh = () => {
      term.reset()
      if (s.status === 'open' && s.driving) send({ type: 'data', data: enc.encode('\x15\x0c') })
    }
    s.ended = (why) => {
      if (s.status === 'closed') return
      s.status = 'closed'
      clearTimeout(s.timer)
      term.write(`\r\n\x1b[33m[${why}]\x1b[0m\r\n`)
      draw()
    }
    s.port.onmessage = (e) => {
      const m = e.data || {}
      if (m.type === 'data') term.write(typeof m.data === 'string' ? m.data : new Uint8Array(m.data))
      else if (m.type === 'open') {
        s.status = 'open'
        clearTimeout(s.timer)
        fitOne(s)
        if (s.driving) send({ type: 'resize', cols: term.cols, rows: term.rows })
        draw()
      } else if (m.type === 'reset') term.reset()
      else if (m.type === 'shared') s.shared = String(m.id || '')
      else if (m.type === 'control') {
        s.driving = !!m.driving
        term.options.disableStdin = !s.driving
        if (s.driving && s.status === 'open') send({ type: 'resize', cols: term.cols, rows: term.rows })
        draw()
      } else if (m.type === 'unavailable') {
        s.ended(m.reason || 'a terminal is not available here')
        if (m.stay) close(s.id, true)
      } else if (m.type === 'closed' || m.type === 'error') s.ended('session closed')
    }
    term.onData((d) => { if (s.driving) { record(d); send({ type: 'data', data: enc.encode(d) }) } })
    term.onBinary((d) => { if (s.driving) send({ type: 'data', data: Uint8Array.from(d, (c) => c.charCodeAt(0) & 255) }) })
    term.onResize(({ cols, rows }) => { if (s.status === 'open' && s.driving) send({ type: 'resize', cols, rows }) })
    return s
  }

  function close (id, quiet) {
    const i = sessions.findIndex((x) => x.id === id)
    if (i < 0) return
    const s = sessions[i]
    try { if (s.status !== 'closed' && !quiet) s.port.postMessage({ type: 'close' }) } catch { /* */ }
    s.status = 'closed'
    clearTimeout(s.timer)
    s.port.close()
    s.term.dispose()
    s.el.remove()
    sessions.splice(i, 1)
    if (tab === id) tab = sessions[Math.max(0, i - 1)]?.id || null
    draw()
  }

  function show (id, noFocus) {
    tab = id
    minimized = false
    draw()
    const s = sessions.find((x) => x.id === id)
    if (s && !noFocus) setTimeout(() => s.term.focus(), 0)
  }

  function fitOne (s) {
    if (!s || !s.el.offsetWidth || !s.el.offsetHeight) return
    try { s.fit.fit() } catch { /* not laid out yet */ }
  }

  function layout () {
    const dock = $('dock')
    const st = dock.style
    const root = document.documentElement.style
    dock.classList.toggle('float', floating)
    dock.classList.toggle('full', full && !floating)
    if (floating) {
      const w = Math.min(keep.w || 760, innerWidth - 16); const hh = Math.min(keep.fh || 420, innerHeight - 16)
      const x = Math.max(8, Math.min(keep.x ?? innerWidth - w - 24, innerWidth - w - 8))
      const y = Math.max(8, Math.min(keep.y ?? innerHeight - hh - 24, innerHeight - hh - 8))
      st.left = x + 'px'; st.top = y + 'px'; st.width = w + 'px'; st.height = hh + 'px'; st.right = 'auto'; st.bottom = 'auto'
      root.setProperty('--dock-h', '0px')
    } else {
      st.left = st.top = st.width = st.height = st.right = st.bottom = ''
      const hh = full ? innerHeight - 96 : Math.max(140, Math.min(keep.h || Math.round(innerHeight * 0.38), innerHeight - 140))
      root.setProperty('--dock-h', hh + 'px')
    }
  }

  function draw () {
    const dock = $('dock')
    if (!dock) return
    dock.hidden = sessions.length === 0
    document.body.classList.toggle('docked', sessions.length > 0 && !minimized && !floating)
    dock.classList.toggle('min', minimized)
    layout()
    if (tab && !sessions.some((x) => x.id === tab)) tab = sessions[sessions.length - 1]?.id || null
    $('dock-tabs').innerHTML = sessions.map((s) => `<span class="dock-tab ${s.id === tab ? 'on' : ''}" data-tab="${s.id}">
      <span class="dot ${s.status === 'open' ? 'ok' : s.status === 'closed' ? 'bad' : 'warn'}"></span>${esc(s.host)}${s.driving ? '' : ' (watching)'}
      <button class="x" data-close="${s.id}" aria-label="Close the terminal on ${esc(s.host)}">×</button></span>`).join('')
    $('dock-min').textContent = minimized ? '▴ Show' : '▾ Hide'
    $('dock-float').textContent = floating ? '⇲ Dock' : '⇱ Undock'
    $('dock-full').textContent = full ? '⤡ Smaller' : '⤢ Stretch'
    $('dock-full').hidden = floating
    $('dock-size').textContent = fontSize + ' px'
    $('dock-smaller').disabled = fontSize <= FONT_SIZES[0]
    $('dock-larger').disabled = fontSize >= FONT_SIZES[FONT_SIZES.length - 1]
    for (const s of sessions) s.el.style.display = s.id === tab && !minimized ? 'block' : 'none'
    requestAnimationFrame(() => fitOne(sessions.find((x) => x.id === tab)))
  }

  // applyFont sets every terminal to the size; the one shown is fitted again at once (its box did
  // not change), the others when they are shown. save is false for a change made elsewhere.
  function applyFont (n, store) {
    n = clampFont(n)
    if (n !== fontSize) {
      fontSize = n
      for (const s of sessions) { try { s.term.options.fontSize = n } catch { /* disposed */ } }
      if (store) {
        try { if (n === FONT_DEFAULT) localStorage.removeItem(FONT_KEY); else localStorage.setItem(FONT_KEY, String(n)) } catch { /* private mode */ }
      }
    }
    draw()
  }
  const stepFont = (dir) => applyFont(dir > 0 ? (FONT_SIZES.find((x) => x > fontSize) ?? fontSize) : ([...FONT_SIZES].reverse().find((x) => x < fontSize) ?? fontSize), true)
  addEventListener('storage', (e) => { if (e.key === FONT_KEY || e.key === null) applyFont(readFont(), false) })

  // drag follows the pointer from a handle until it is let go; move gets the distance moved.
  function drag (el, start, move) {
    if (!el) return
    el.addEventListener('pointerdown', (ev) => {
      if (ev.button !== 0 || ev.target.closest('button, .dock-tab')) return
      const base = start()
      if (!base) return
      ev.preventDefault()
      el.setPointerCapture(ev.pointerId)
      document.body.classList.add('dragging')
      const on = (e) => { move(base, e.clientX - ev.clientX, e.clientY - ev.clientY); layout(); fitOne(sessions.find((x) => x.id === tab)) }
      const off = () => { el.removeEventListener('pointermove', on); el.removeEventListener('pointerup', off); el.removeEventListener('pointercancel', off); document.body.classList.remove('dragging'); save(); draw() }
      el.addEventListener('pointermove', on); el.addEventListener('pointerup', off); el.addEventListener('pointercancel', off)
    })
  }
  const box = () => { const r = $('dock').getBoundingClientRect(); return { x: r.left, y: r.top, w: r.width, h: r.height, ph: $('dock-panes').offsetHeight } }
  // The top edge stretches the docked terminal; undocked, the bar moves it and its edges size it.
  drag($('dock-grip'), () => (floating || minimized) ? null : (full = false, box()), (b, dx, dy) => { keep.h = Math.max(140, b.ph - dy) })
  drag($('dock-bar'), () => floating ? box() : null, (b, dx, dy) => { keep.x = b.x + dx; keep.y = b.y + dy })
  // Undocked, every edge and corner sizes the window, the way a window on a desktop does: an
  // edge moves that side, and the opposite side stays where it is.
  const MIN_W = 360; const MIN_H = 200
  const size = (dir) => (b, dx, dy) => {
    if (dir.includes('e')) keep.w = Math.max(MIN_W, Math.min(b.w + dx, innerWidth - b.x - 8))
    if (dir.includes('s')) keep.fh = Math.max(MIN_H, Math.min(b.h + dy, innerHeight - b.y - 8))
    if (dir.includes('w')) { const w = Math.max(MIN_W, Math.min(b.w - dx, b.x + b.w - 8)); keep.w = w; keep.x = b.x + b.w - w }
    if (dir.includes('n')) { const hh = Math.max(MIN_H, Math.min(b.h - dy, b.y + b.h - 8)); keep.fh = hh; keep.y = b.y + b.h - hh }
  }
  for (const dir of ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw']) {
    const el = document.createElement('div')
    el.className = 'dock-edge ' + dir
    el.title = 'Drag to resize'
    $('dock')?.appendChild(el)
    drag(el, () => floating && !minimized ? box() : null, size(dir))
  }
  $('dock-grip')?.addEventListener('dblclick', () => { delete keep.h; full = false; save(); draw() })

  document.addEventListener('click', (ev) => {
    const c = ev.target.closest('[data-close]')
    if (c) { ev.stopPropagation(); close(c.dataset.close); return }
    const t = ev.target.closest('[data-tab]')
    if (t) { show(t.dataset.tab); return }
    if (ev.target.closest('#dock-min')) { minimized = !minimized; draw(); return }
    if (ev.target.closest('#dock-smaller')) { stepFont(-1); return }
    if (ev.target.closest('#dock-larger')) { stepFont(1); return }
    if (ev.target.closest('#dock-size')) { applyFont(FONT_DEFAULT, true); return }
    if (ev.target.closest('#dock-float')) { floating = !floating; minimized = false; draw(); return }
    if (ev.target.closest('#dock-full')) { full = !full; minimized = false; draw() }
  })
  addEventListener('resize', () => { if (sessions.length) { layout(); fitOne(sessions.find((x) => x.id === tab)) } })
  addEventListener('message', (ev) => {
    const m = ev.data
    if (ev.source !== window.parent || ev.origin !== location.origin || !m || m.type !== 'dbcanvas:term-shared') return
    if (ev.ports?.[0]) adopt(m, ev.ports[0])
  })
  // The page pings its relays while it is alive and lets go of them when it unloads.
  setInterval(() => { for (const s of sessions) if (s.status !== 'closed') s.port.postMessage({ type: 'ping' }) }, 10000)
  addEventListener('pagehide', () => { for (const s of sessions) if (s.status !== 'closed') s.port.postMessage({ type: 'close', unload: true }) })

  return {
    available,
    open,
    any: () => sessions.some((x) => x.status !== 'closed'),
    hello (sid) { if (inDBCanvas && sid && sid !== stackId) { stackId = sid; window.parent.postMessage({ type: 'dbcanvas:term-hello', stackId: sid }, location.origin) } },
    history: () => lines.slice(),
    resetHistory () { lines = []; buf = '' },
    // fresh clears every open terminal: a new lab starts on a clean screen. What the last lab
    // left on screen stays until then, to be looked at.
    fresh () { for (const s of sessions) if (s.status !== 'closed') s.fresh() },
  }
})()
