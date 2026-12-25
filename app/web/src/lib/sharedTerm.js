// sharedTerm.js — a browser's side of a shared terminal (app/shareterm.go).
//
// A shell has one size, the driver's, and its output is only right on a terminal of that
// size: on any other the shell's cursor moves land on the wrong line, and typing erases
// what was there. So whoever drives asks for the size their window has room for, and every
// terminal, theirs too, takes the shell's size when the shell has it: changed any sooner,
// what the shell still prints for the size before lands on the wrong line. Everyone else's
// text is smaller when their window is.

const OPEN = 1
const CLOSED = 3

// sharedTermSocket is a shared terminal's socket with a WebSocket's shape (send, close,
// readyState, onopen, onmessage, onclose), and two more events: onsize(cols, rows), the
// shell's size from here on, and onreset, before the scrollback is sent again.
// It is open once the scrollback has been replayed: a terminal answers questions in the
// output it draws (where is the cursor?), and answers to old ones must not be typed into
// the shell. The server drops a viewer that falls behind; still() says whether the
// terminal is still there to reconnect to.
export function sharedTermSocket(url, { still = () => false, WS = globalThis.WebSocket, retryMs = 1000 } = {}) {
  let ws = null
  let tries = 0 // reconnects since the last one that worked
  let timer = null
  const c = {
    readyState: 0, onopen: null, onmessage: null, onclose: null, onerror: null, onsize: null, onreset: null,
    send: (d) => { if (c.readyState === OPEN && ws.readyState === OPEN) ws.send(d) },
    close: () => {
      if (c.readyState === CLOSED) return
      c.readyState = CLOSED
      clearTimeout(timer)
      try { ws.close() } catch { /* */ }
      c.onclose?.()
    },
  }
  const connect = (again) => {
    if (c.readyState === CLOSED) return
    ws = new WS(url)
    ws.binaryType = 'arraybuffer'
    ws.onopen = () => { if (again) c.onreset?.() }
    ws.onmessage = (e) => {
      if (c.readyState === CLOSED) return
      if (typeof e.data !== 'string') { c.onmessage?.(e); return }
      let m
      try { m = JSON.parse(e.data) } catch { return }
      if (m.type === 'size') c.onsize?.(m.cols, m.rows)
      else if (m.type === 'live') { tries = 0; c.readyState = OPEN; c.onopen?.() }
    }
    ws.onclose = () => {
      if (c.readyState === CLOSED) return
      c.readyState = 0
      if (still() && ++tries <= 5) timer = setTimeout(() => connect(true), retryMs)
      else { c.readyState = CLOSED; c.onclose?.() }
    }
  }
  connect(false)
  return c
}

// termSizer keeps an xterm at the right size. A terminal of its user's own fits its box.
// A shared one has the shell's size once told (size()); while its user drives (drive()),
// ask(cols, rows) asks the shell for what the box has room for. refit() after the box or
// the text size changed. base() is the text size its user chose, and box() the element
// it is drawn in, or null while that is not laid out.
export function termSizer(term, fit, { base, box, shared = false, ask = () => {} }) {
  let driving = !shared
  let shell = null // the shell's size, once told
  const font = (n) => { if (term.options.fontSize !== n) term.options.fontSize = n }
  const s = {
    refit() {
      const el = box()
      if (!el) return false
      // Measured without scrollbars, which a terminal still at another size would bring.
      el.style.overflow = 'hidden'
      el.scrollTop = el.scrollLeft = 0
      font(base())
      if (!shared) { fit.fit(); return true }
      if (!shell) {
        fit.fit()
        if (driving) ask(term.cols, term.rows)
        return true
      }
      let room = fit.proposeDimensions()
      if (!room) return true
      if (driving) {
        if (room.cols !== shell.cols || room.rows !== shell.rows) ask(room.cols, room.rows)
        return true
      }
      const tight = () => room && (room.cols < shell.cols || room.rows < shell.rows)
      for (let n = base(); tight() && n > MIN_FONT; room = fit.proposeDimensions()) {
        n = Math.max(MIN_FONT, Math.min(n - 0.5, Math.floor(2 * n * Math.min(room.cols / shell.cols, room.rows / shell.rows)) / 2))
        font(n)
      }
      if (tight()) el.style.overflow = 'auto'
      return true
    },
    // size is applied after the output before it has been drawn: xterm draws a little later
    // than it is written to.
    size(cols, rows) {
      if (!(cols > 1 && rows > 0)) return
      term.write('', () => {
        shell = { cols, rows }
        try { term.resize(cols, rows) } catch { return /* disposed */ }
        if (!driving) s.refit()
      })
    },
    drive(on) {
      driving = !!on
      return s.refit()
    },
  }
  return s
}
const MIN_FONT = 5
