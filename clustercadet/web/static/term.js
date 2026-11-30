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
    const term = new window.Terminal({ fontFamily: 'ui-monospace, "SF Mono", Menlo, Consolas, monospace', fontSize: 13, lineHeight: 1.1, cursorBlink: true, scrollback: 5000, theme: THEME })
    const fit = new window.FitAddon.FitAddon()
    term.loadAddon(fit)
    term.open(el)
    const s = { id, nodeId, host, term, fit, el, port, status: 'connecting', shared, driving: true }
    sessions.push(s)
    const enc = new TextEncoder()
    const send = (m) => { if (s.status !== 'closed') s.port.postMessage(m) }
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

  function draw () {
    const dock = $('dock')
    if (!dock) return
    dock.hidden = sessions.length === 0
    document.body.classList.toggle('docked', sessions.length > 0 && !minimized)
    dock.classList.toggle('min', minimized)
    if (tab && !sessions.some((x) => x.id === tab)) tab = sessions[sessions.length - 1]?.id || null
    $('dock-tabs').innerHTML = sessions.map((s) => `<span class="dock-tab ${s.id === tab ? 'on' : ''}" data-tab="${s.id}">
      <span class="dot ${s.status === 'open' ? 'ok' : s.status === 'closed' ? 'bad' : 'warn'}"></span>${esc(s.host)}${s.driving ? '' : ' (watching)'}
      <button class="x" data-close="${s.id}" aria-label="Close the terminal on ${esc(s.host)}">×</button></span>`).join('')
    $('dock-min').textContent = minimized ? '▴ Show' : '▾ Hide'
    for (const s of sessions) s.el.style.display = s.id === tab && !minimized ? 'block' : 'none'
    requestAnimationFrame(() => fitOne(sessions.find((x) => x.id === tab)))
  }

  document.addEventListener('click', (ev) => {
    const c = ev.target.closest('[data-close]')
    if (c) { ev.stopPropagation(); close(c.dataset.close); return }
    const t = ev.target.closest('[data-tab]')
    if (t) { show(t.dataset.tab); return }
    if (ev.target.closest('#dock-min')) { minimized = !minimized; draw() }
  })
  addEventListener('resize', () => fitOne(sessions.find((x) => x.id === tab)))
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
    hello (sid) { if (inDBCanvas && sid && sid !== stackId) { stackId = sid; window.parent.postMessage({ type: 'dbcanvas:term-hello', stackId: sid }, location.origin) } },
    history: () => lines.slice(),
    resetHistory () { lines = []; buf = '' },
  }
})()
