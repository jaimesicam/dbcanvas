'use strict';
// Terminals on the cluster's nodes. Inside DBCanvas the page asks for a shell with
// dbcanvas:term-attach and a MessagePort; DBCanvas opens the node's terminal and relays it
// over the port, so this page gets a shell and never a credential. In a shared session
// DBCanvas may also offer a terminal someone else opened (dbcanvas:term-shared) and says
// who has the keyboard (control).
//
// Where a terminal is drawn:
//   - in this page: a dock at the bottom, a column beside the lesson (side), or a window
//     that floats over the page (float). The choice is remembered.
//   - in a DBCanvas window (detach): DBCanvas draws the same shell in one of its own
//     terminal windows, which can go anywhere on its page, snap to a half, or sit beside
//     this window (Beside the lesson). It tells this page what was typed (typed).
//   - in a browser window of its own (pop out), for a second screen.
// Wherever it is, this page keeps drawing it out of sight, so bringing it back loses nothing.
//
// The shell has one size, and what it prints is only right on a terminal of that size. In a
// shared session the terminal typed in asks for the size it has room for (resize), and every
// one takes the shell's size when the shell has it (size); one that is only watched has
// smaller text when that does not fit. A copy drawn out of sight has the shell's size too.
//
// The dock also keeps the command lines typed since the lab started, for the debrief's
// Faster way tip and the attempts log.

const Term = (() => {
  const inDBCanvas = window.parent !== window;
  const sessions = [] // {id, nodeId, host, term, fit, el, port, status, shared, driving, placed, popout, ring}
  let tab = null
  let count = 0
  let minimized = false
  // The dock's mode and boxes; remembered across visits.
  const keep = (() => { try { return JSON.parse(localStorage.getItem('cc-dock') || '{}') } catch { return {} } })()
  const save = () => { try { localStorage.setItem('cc-dock', JSON.stringify(keep)) } catch { /* private mode */ } }
  const MODES = ['bottom', 'side', 'float']
  let mode = MODES.includes(keep.mode) ? keep.mode : 'bottom'
  let full = false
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
  // want is asked for a terminal when there is none and one is wanted (Ctrl+` or a paste):
  // the page opens one on the control plane.
  let want = null
  const THEME = { background: '#141228', foreground: '#ecebf5', cursor: '#9d8cff', cursorAccent: '#141228', selectionBackground: '#6246ea66' }
  const $ = (id) => document.getElementById(id)
  const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]))
  const enc = new TextEncoder()
  const dec = new TextDecoder()

  function available () { return inDBCanvas && !!window.Terminal && !!window.FitAddon }

  // record keeps the command lines typed, roughly: printable keys, backspace, Ctrl-C and
  // Enter. Arrow keys and tab completion make it approximate, which is enough for a tip.
  function record (d) {
    if (d.startsWith('\x1b')) return
    for (const c of d) {
      if (c === '\r' || c === '\n') {
        const l = buf.trim()
        if (l) { lines.push(l); for (const f of listeners) try { f(l) } catch { /* */ } }
        if (lines.length > 500) lines = lines.slice(-500)
        buf = ''
      } else if (c === '\x7f' || c === '\b') buf = buf.slice(0, -1)
      else if (c === '\x03' || c === '\x15') buf = ''
      else if (c >= ' ') buf += c
    }
  }
  const listeners = new Set()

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
    const s = { id, nodeId, host, term, fit, el, port, status: 'connecting', shared, driving: !shared, placed: 'page', popout: null, ring: [], ringBytes: 0,
      size: null } // the shell's size, once told
    sessions.push(s)
    const send = (m) => { if (s.status !== 'closed') s.port.postMessage(m) }
    s.send = send
    s.input = (d) => { if (s.driving && s.status === 'open') { record(d); send({ type: 'data', data: enc.encode(d) }) } }
    // fresh wipes the screen and what scrolled off it, then has the shell draw its prompt
    // again: Ctrl-U drops a half-typed line and Ctrl-L redraws. The shell itself is not
    // restarted, so its directory and an ssh to another node stay as they are.
    s.fresh = () => {
      term.reset()
      s.ring = []; s.ringBytes = 0
      s.popout?.reset?.()
      if (s.placed === 'dbcanvas') send({ type: 'fresh' })
      if (s.status === 'open' && s.driving) send({ type: 'data', data: enc.encode('\x15\x0c') })
    }
    s.ended = (why) => {
      if (s.status === 'closed') return
      s.status = 'closed'
      clearTimeout(s.timer)
      term.write(`\r\n\x1b[33m[${why}]\x1b[0m\r\n`)
      s.popout?.write(`\r\n[${why}]\r\n`)
      draw()
    }
    s.port.onmessage = (e) => {
      const m = e.data || {}
      if (m.type === 'data') {
        const d = typeof m.data === 'string' ? m.data : new Uint8Array(m.data)
        term.write(d)
        keepRing(s, d)
        s.popout?.write(d)
      } else if (m.type === 'open') {
        // Once everything before it is drawn: a terminal answers questions in what it draws,
        // and the answers to old ones are not for the shell.
        term.write('', () => {
          if (s.status === 'closed') return
          s.status = 'open'
          clearTimeout(s.timer)
          fitOne(s)
          if (s.driving && s.placed === 'page' && !s.size) s.resize(term.cols, term.rows)
          draw()
          for (const f of s.onOpen || []) f()
          s.onOpen = []
        })
      } else if (m.type === 'reset') { s.status = 'connecting'; term.write('', () => term.reset()); s.ring = []; s.ringBytes = 0; s.popout?.reset?.(); draw() }
      else if (m.type === 'size') s.follow(m.cols, m.rows)
      else if (m.type === 'shared') s.shared = String(m.id || '')
      else if (m.type === 'control') {
        s.driving = !!m.driving
        term.options.disableStdin = !s.driving
        s.popout?.drive?.(s.driving)
        if (s.status === 'open') fitOne(s)
        draw()
      } else if (m.type === 'typed') {
        // Keys typed in the DBCanvas window: kept for the debrief like keys typed here.
        try { record(typeof m.data === 'string' ? m.data : dec.decode(new Uint8Array(m.data))) } catch { /* */ }
      } else if (m.type === 'placed') {
        s.placed = m.where === 'dbcanvas' ? 'dbcanvas' : s.popout ? 'popout' : 'page'
        draw()
        home(s)
      } else if (m.type === 'unavailable') {
        s.ended(m.reason || 'a terminal is not available here')
        if (m.stay) close(s.id, true)
      } else if (m.type === 'closed' || m.type === 'error') s.ended('session closed')
    }
    s.resize = (cols, rows) => { if (s.status === 'open' && s.driving) send({ type: 'resize', cols, rows }) }
    // follow takes the shell's size wherever the terminal is drawn, and take in this page's
    // copy, after the output before it has been drawn.
    s.follow = (cols, rows) => { s.popout?.size?.(cols, rows); s.take(cols, rows) }
    s.take = (cols, rows) => {
      term.write('', () => { if (s.status !== 'closed') { s.size = { cols, rows }; term.resize(cols, rows); if (!s.driving) fitOne(s) } })
    }
    term.onData((d) => { if (s.placed === 'page') s.input(d) })
    term.onBinary((d) => { if (s.driving && s.placed === 'page') send({ type: 'data', data: Uint8Array.from(d, (c) => c.charCodeAt(0) & 255) }) })
    term.onResize(({ cols, rows }) => { if (s.placed === 'page' && !s.size) s.resize(cols, rows) })
    return s
  }

  // keepRing keeps the recent output, to fill a pop-out window in.
  function keepRing (s, d) {
    s.ring.push(d)
    s.ringBytes += typeof d === 'string' ? d.length : d.byteLength
    while (s.ringBytes > 262144 && s.ring.length > 1) { const x = s.ring.shift(); s.ringBytes -= typeof x === 'string' ? x.length : x.byteLength }
  }

  function close (id, quiet) {
    const i = sessions.findIndex((x) => x.id === id)
    if (i < 0) return
    const s = sessions[i]
    try { if (s.status !== 'closed' && !quiet) s.port.postMessage({ type: 'close' }) } catch { /* */ }
    s.status = 'closed'
    clearTimeout(s.timer)
    try { s.popout?.close() } catch { /* */ }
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
    if (s && !noFocus && s.placed === 'page') setTimeout(() => s.term.focus(), 0)
  }

  // fitOne fits the terminal to its pane; a shared one's shell is asked for that size, or,
  // when it is only watched, its text is made to fit.
  function fitOne (s) {
    if (!s || !s.el.offsetWidth || !s.el.offsetHeight) return
    const font = (n) => { if (s.term.options.fontSize !== n) s.term.options.fontSize = n }
    try {
      // Measured without scrollbars, which a terminal still at another size would bring.
      s.el.style.overflow = 'hidden'
      s.el.scrollTop = s.el.scrollLeft = 0
      font(fontSize)
      if (!s.size) { s.fit.fit(); return }
      let room = s.fit.proposeDimensions()
      if (!room) return
      if (s.driving) { if (room.cols !== s.size.cols || room.rows !== s.size.rows) s.resize(room.cols, room.rows); return }
      const tight = () => room && (room.cols < s.size.cols || room.rows < s.size.rows)
      for (let n = fontSize; tight() && n > 5; room = s.fit.proposeDimensions()) {
        n = Math.max(5, Math.min(n - 0.5, Math.floor(2 * n * Math.min(room.cols / s.size.cols, room.rows / s.size.rows)) / 2))
        font(n)
      }
      if (tight()) s.el.style.overflow = 'auto'
    } catch { /* not laid out yet */ }
  }

  // home sizes a terminal that is drawn in this page again. The size of one that is not
  // shared is its pane's own, not one to be told.
  function home (s) {
    if (s.placed !== 'page') return
    if (!s.shared) s.size = null
    fitOne(s)
    if (!s.size) s.resize(s.term.cols, s.term.rows)
  }

  const cur = () => sessions.find((x) => x.id === tab)

  function layout () {
    const dock = $('dock')
    const st = dock.style
    const root = document.documentElement.style
    dock.classList.toggle('float', mode === 'float')
    dock.classList.toggle('side', mode === 'side')
    dock.classList.toggle('full', full && mode === 'bottom')
    st.left = st.top = st.width = st.height = st.right = st.bottom = ''
    root.setProperty('--dock-h', '0px')
    root.setProperty('--side-w', '0px')
    if (mode === 'float') {
      const w = Math.min(keep.w || 760, innerWidth - 16); const hh = Math.min(keep.fh || 420, innerHeight - 16)
      const x = Math.max(8, Math.min(keep.x ?? innerWidth - w - 24, innerWidth - w - 8))
      const y = Math.max(8, Math.min(keep.y ?? innerHeight - hh - 24, innerHeight - hh - 8))
      st.left = x + 'px'; st.top = y + 'px'; st.width = w + 'px'; st.height = hh + 'px'; st.right = 'auto'; st.bottom = 'auto'
    } else if (mode === 'side') {
      const w = Math.max(320, Math.min(keep.sw || Math.round(innerWidth * 0.42), innerWidth - 360))
      st.width = w + 'px'
      if (!minimized) root.setProperty('--side-w', w + 'px')
    } else {
      const hh = full ? innerHeight - 96 : Math.max(140, Math.min(keep.h || Math.round(innerHeight * 0.38), innerHeight - 140))
      root.setProperty('--dock-h', hh + 'px')
    }
  }

  function draw () {
    const dock = $('dock')
    if (!dock) return
    dock.hidden = sessions.length === 0
    document.body.classList.toggle('docked', sessions.length > 0 && !minimized && mode === 'bottom')
    document.body.classList.toggle('side-docked', sessions.length > 0 && !minimized && mode === 'side')
    dock.classList.toggle('min', minimized)
    layout()
    if (tab && !sessions.some((x) => x.id === tab)) tab = sessions[sessions.length - 1]?.id || null
    const where = { dbcanvas: ' ↗', popout: ' ⧉' }
    $('dock-tabs').innerHTML = sessions.map((s) => `<span class="dock-tab ${s.id === tab ? 'on' : ''}" data-tab="${s.id}" title="${s.placed === 'dbcanvas' ? 'In a DBCanvas window' : s.placed === 'popout' ? 'In its own window' : ''}">
      <span class="dot ${s.status === 'open' ? 'ok' : s.status === 'closed' ? 'bad' : 'warn'}"></span>${esc(s.host)}${where[s.placed] || ''}${s.driving ? '' : ' (watching)'}
      <button class="x" data-close="${s.id}" aria-label="Close the terminal on ${esc(s.host)}">×</button></span>`).join('')
    $('dock-min').textContent = minimized ? '▴ Show' : '▾ Hide'
    for (const m of MODES) { const b = $('dock-mode-' + m); if (b) b.setAttribute('aria-pressed', String(mode === m)) }
    $('dock-full').textContent = full ? '⤡ Smaller' : '⤢ Stretch'
    $('dock-full').hidden = mode !== 'bottom'
    const c = cur()
    const away = c && c.placed !== 'page'
    $('dock-detach').hidden = !c || c.placed === 'dbcanvas' || c.status !== 'open' || !!c.shared
    $('dock-beside').hidden = !c || c.placed !== 'dbcanvas'
    $('dock-popout').hidden = !c || c.placed !== 'page' || c.status !== 'open'
    $('dock-size').textContent = fontSize + ' px'
    $('dock-smaller').disabled = fontSize <= FONT_SIZES[0]
    $('dock-larger').disabled = fontSize >= FONT_SIZES[FONT_SIZES.length - 1]
    for (const s of sessions) s.el.style.display = s.id === tab && !minimized && s.placed === 'page' ? 'block' : 'none'
    const away$ = $('dock-away')
    away$.hidden = !away || minimized
    if (away) {
      away$.innerHTML = c.placed === 'dbcanvas'
        ? `<p>This terminal is in a DBCanvas window: the same shell, so what you type there is kept for the lab's debrief.</p><div class="row"><button data-dock="beside" class="primary">Beside the lesson</button><button data-dock="back">Bring it back here</button></div>`
        : `<p>This terminal is in a window of its own.</p><div class="row"><button data-dock="focus" class="primary">Show that window</button><button data-dock="back">Bring it back here</button></div>`
    }
    requestAnimationFrame(() => fitOne(c))
  }

  function setMode (m) {
    if (!MODES.includes(m)) return
    mode = keep.mode = m
    minimized = false
    full = false
    save()
    draw()
  }

  // applyFont sets every terminal to the size; the one shown is fitted again at once (its box did
  // not change), the others when they are shown. save is false for a change made elsewhere.
  function applyFont (n, store) {
    n = clampFont(n)
    if (n !== fontSize) {
      fontSize = n
      for (const s of sessions) { try { s.term.options.fontSize = n; s.popout?.font?.(n) } catch { /* disposed */ } }
      if (store) {
        try { if (n === FONT_DEFAULT) localStorage.removeItem(FONT_KEY); else localStorage.setItem(FONT_KEY, String(n)) } catch { /* private mode */ }
      }
    }
    draw()
  }
  const stepFont = (dir) => applyFont(dir > 0 ? (FONT_SIZES.find((x) => x > fontSize) ?? fontSize) : ([...FONT_SIZES].reverse().find((x) => x < fontSize) ?? fontSize), true)
  addEventListener('storage', (e) => { if (e.key === FONT_KEY || e.key === null) applyFont(readFont(), false) })

  // ---------------------------------------------------------------- elsewhere

  // detach asks DBCanvas to draw the current terminal in one of its own windows.
  function detach () {
    const s = cur()
    if (!s || s.status !== 'open' || s.shared) return
    if (s.popout) bringBack(s)
    s.send({ type: 'detach', title: `${s.host} · Cluster Cadet`, nodeId: s.nodeId })
  }

  // beside asks DBCanvas to put this window on the left half and the terminal on the right.
  function beside () { window.parent.postMessage({ type: 'dbcanvas:arrange', stackId, layout: 'side-by-side' }, location.origin) }

  function bringBack (s) {
    s = s || cur()
    if (!s) return
    if (s.placed === 'dbcanvas') s.send({ type: 'return' })
    if (s.popout) { const p = s.popout; s.popout = null; try { p.close() } catch { /* */ } }
    s.placed = 'page'
    show(s.id)
    home(s)
  }

  // popOut opens the current terminal in a browser window of its own (popout.html), which
  // asks for it with Term.popoutReady.
  function popOut () {
    const s = cur()
    if (!s || s.status !== 'open') return
    const w = window.open(`popout.html#${encodeURIComponent(s.id)}`, `cc-term-${s.id}`, 'popup,width=960,height=600')
    if (!w) { window.ccToast?.('The browser blocked the window: allow pop-ups for DBCanvas and try again.'); return }
    s.popWin = w
  }

  // popoutReady is called by a pop-out window once its terminal is drawn: it gets the
  // recent output, and its keys and size go to the shell.
  function popoutReady (id, api) {
    const s = sessions.find((x) => x.id === id)
    if (!s || s.status !== 'open') return null
    s.popout = api
    s.placed = 'popout'
    for (const d of s.ring) api.write(d)
    draw()
    return {
      title: `${s.host} · Cluster Cadet`,
      fontSize,
      input: (d) => s.input(d),
      driving: s.driving,
      size: s.size,
      shared: !!s.shared,
      // Of a shared terminal the shell's answer (size) sizes this page's copy.
      resize: (cols, rows) => { s.resize(cols, rows); if (!s.shared) s.take(cols, rows) },
      closed: () => { if (s.popout === api) bringBack(s) },
    }
  }

  // paste types text into the current terminal (opening one first when there is none),
  // wherever it is drawn; enter runs it.
  function paste (text, enter) {
    const s = cur() && cur().status !== 'closed' ? cur() : sessions.find((x) => x.status === 'open')
    const go = (x) => {
      if (!x.driving) { window.ccToast?.('Someone else has control of this terminal.'); return }
      const t = String(text).replace(/\r?\n/g, enter ? '\r' : ' ')
      record(t + (enter ? '\r' : ''))
      x.send({ type: 'data', data: enc.encode(t + (enter ? '\r' : '')) })
      if (x.placed === 'page') { minimized = false; show(x.id) } else draw()
    }
    if (s && s.status === 'open') { go(s); return true }
    if (s && s.status === 'connecting') { (s.onOpen = s.onOpen || []).push(() => go(s)); return true }
    if (!want) return false
    want()
    const n = sessions[sessions.length - 1]
    if (!n || n.status === 'closed') return false
    n.onOpen = n.onOpen || []
    n.onOpen.push(() => go(n))
    return true
  }

  // toggle shows or hides the terminal; with none open, it opens one.
  function toggle () {
    if (!sessions.length) { want?.(); return }
    minimized = !minimized
    draw()
    const s = cur()
    if (!minimized && s && s.placed === 'page') setTimeout(() => s.term.focus(), 0)
    if (s && s.placed === 'popout' && !minimized) s.popWin?.focus?.()
  }

  // ---------------------------------------------------------------- dragging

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
      const on = (e) => { move(base, e.clientX - ev.clientX, e.clientY - ev.clientY); layout(); fitOne(cur()) }
      const off = () => { el.removeEventListener('pointermove', on); el.removeEventListener('pointerup', off); el.removeEventListener('pointercancel', off); document.body.classList.remove('dragging'); save(); draw() }
      el.addEventListener('pointermove', on); el.addEventListener('pointerup', off); el.addEventListener('pointercancel', off)
    })
  }
  const box = () => { const r = $('dock').getBoundingClientRect(); return { x: r.left, y: r.top, w: r.width, h: r.height, ph: $('dock-panes').offsetHeight } }
  // The top edge stretches the bottom dock; the left edge widens the side column; floating,
  // the bar moves it and its edges size it.
  drag($('dock-grip'), () => (mode !== 'bottom' || minimized) ? null : (full = false, box()), (b, dx, dy) => { keep.h = Math.max(140, b.ph - dy) })
  drag($('dock-vgrip'), () => (mode !== 'side' || minimized) ? null : box(), (b, dx) => { keep.sw = Math.max(320, Math.min(b.w - dx, innerWidth - 360)) })
  drag($('dock-bar'), () => mode === 'float' ? box() : null, (b, dx, dy) => { keep.x = b.x + dx; keep.y = b.y + dy })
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
    drag(el, () => mode === 'float' && !minimized ? box() : null, size(dir))
  }
  $('dock-grip')?.addEventListener('dblclick', () => { delete keep.h; full = false; save(); draw() })
  $('dock-vgrip')?.addEventListener('dblclick', () => { delete keep.sw; save(); draw() })

  document.addEventListener('click', (ev) => {
    const c = ev.target.closest('[data-close]')
    if (c) { ev.stopPropagation(); close(c.dataset.close); return }
    const t = ev.target.closest('[data-tab]')
    if (t) { show(t.dataset.tab); return }
    const md = ev.target.closest('[data-dock-mode]')
    if (md) { setMode(md.dataset.dockMode); return }
    const dk = ev.target.closest('[data-dock]')
    if (dk) {
      const s = cur()
      if (dk.dataset.dock === 'back') bringBack(s)
      if (dk.dataset.dock === 'beside') beside()
      if (dk.dataset.dock === 'focus') s?.popWin?.focus?.()
      return
    }
    if (ev.target.closest('#dock-min')) { minimized = !minimized; draw(); return }
    if (ev.target.closest('#dock-smaller')) { stepFont(-1); return }
    if (ev.target.closest('#dock-larger')) { stepFont(1); return }
    if (ev.target.closest('#dock-size')) { applyFont(FONT_DEFAULT, true); return }
    if (ev.target.closest('#dock-detach')) { detach(); return }
    if (ev.target.closest('#dock-beside')) { beside(); return }
    if (ev.target.closest('#dock-popout')) { popOut(); return }
    if (ev.target.closest('#dock-full')) { full = !full; minimized = false; draw() }
  })
  // Ctrl+` (as in most editors) shows or hides the terminal from anywhere on the page.
  document.addEventListener('keydown', (ev) => {
    if (ev.ctrlKey && !ev.altKey && !ev.metaKey && (ev.key === '`' || ev.code === 'Backquote')) { ev.preventDefault(); toggle() }
  }, true)
  addEventListener('resize', () => { if (sessions.length) { layout(); fitOne(cur()) } })
  addEventListener('message', (ev) => {
    const m = ev.data
    if (ev.source !== window.parent || ev.origin !== location.origin || !m || m.type !== 'dbcanvas:term-shared') return
    if (ev.ports?.[0]) adopt(m, ev.ports[0])
  })
  // The page pings its relays while it is alive and lets go of them when it unloads.
  setInterval(() => { for (const s of sessions) if (s.status !== 'closed') s.port.postMessage({ type: 'ping' }) }, 10000)
  addEventListener('pagehide', () => {
    for (const s of sessions) {
      try { s.popout?.close() } catch { /* */ }
      if (s.status !== 'closed') s.port.postMessage({ type: 'close', unload: true })
    }
  })

  return {
    available,
    open,
    paste,
    toggle,
    popoutReady,
    want (fn) { want = fn },
    onLine (fn) { listeners.add(fn); return () => listeners.delete(fn) },
    any: () => sessions.some((x) => x.status !== 'closed'),
    mode: () => mode,
    setMode,
    hello (sid) { if (inDBCanvas && sid && sid !== stackId) { stackId = sid; window.parent.postMessage({ type: 'dbcanvas:term-hello', stackId: sid }, location.origin) } },
    history: () => lines.slice(),
    resetHistory () { lines = []; buf = '' },
    // fresh clears every open terminal: a new lab starts on a clean screen. What the last lab
    // left on screen stays until then, to be looked at.
    fresh () { for (const s of sessions) if (s.status !== 'closed') s.fresh() },
  }
})()
// A const is not a property of the window, and the pop-out window reads it as one.
window.Term = Term
