// lib/sharedTerm.js: a shared terminal's socket, and the size a terminal is drawn at.
import { sharedTermSocket, termSizer } from '../src/lib/sharedTerm.js'

const same = (got, want, what) => { if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(`${what}: ${JSON.stringify(got)}, want ${JSON.stringify(want)}`) }

function socket() {
  const log = []
  const made = []
  class WS {
    constructor() { this.readyState = 1; made.push(this) }
    send(d) { log.push(`sent ${d}`) }
    close() { this.readyState = 3 }
  }
  let there = true
  const c = sharedTermSocket('ws://x', { still: () => there, WS, retryMs: 0 })
  c.onopen = () => log.push('open')
  c.onreset = () => log.push('reset')
  c.onsize = (w, h) => log.push(`${w}x${h}`)
  c.onmessage = (e) => log.push(`data ${e.data.byteLength}`)
  c.onclose = () => log.push('closed')
  const say = (...ms) => { for (const m of ms) made.at(-1).onmessage({ data: typeof m === 'number' ? new ArrayBuffer(m) : JSON.stringify(m) }) }
  return { c, log, made, say, gone: () => { there = false } }
}

// A terminal whose cells are 0.6 by 1.2 times its text size, in a box of w by h pixels.
function terminal(w, h) {
  const box = { w, h }
  const term = { cols: 80, rows: 24, options: { fontSize: 10 }, write: (_, done) => done(), resize: (c, r) => { term.cols = c; term.rows = r } }
  const proposeDimensions = () => ({ cols: Math.floor(box.w / (0.6 * term.options.fontSize)), rows: Math.floor(box.h / (1.2 * term.options.fontSize)) })
  const fit = { proposeDimensions, fit: () => { const d = proposeDimensions(); term.resize(d.cols, d.rows) } }
  const asked = []
  const el = { style: {} }
  return { term, fit, box, el, asked, opts: { base: () => 10, box: () => el, shared: true, ask: (c, r) => asked.push(`${c}x${r}`) } }
}

export const checks = [
  ['a shared terminal is open once the scrollback was replayed, and nothing is typed before', () => {
    const { c, log, made, say } = socket()
    made[0].onopen()
    c.send('early')
    say({ type: 'size', cols: 60, rows: 19 }, 5, { type: 'live' })
    c.send('ls')
    same(log, ['60x19', 'data 5', 'open', 'sent ls'], 'events')
  }],
  ['a shared terminal whose viewer was dropped starts over, and ends with the terminal', async () => {
    const { log, made, say, gone } = socket()
    say({ type: 'live' })
    made[0].onclose()
    await new Promise((r) => setTimeout(r, 5))
    same(made.length, 2, 'sockets')
    made[1].onopen()
    say(7, { type: 'live' })
    gone()
    made[1].onclose()
    same(log, ['open', 'reset', 'data 7', 'open', 'closed'], 'events')
  }],
  ['a watched terminal has the shell\'s size and smaller text', () => {
    const { term, fit, el, asked, opts } = terminal(360, 240) // room for 60x20 at 10 px
    const s = termSizer(term, fit, opts)
    s.size(120, 30)
    same([term.cols, term.rows], [120, 30], 'the size watched')
    const room = fit.proposeDimensions()
    if (room.cols < 120 || room.rows < 30) throw new Error(`cut off at ${term.options.fontSize} px`)
    s.size(400, 30)
    same([term.options.fontSize, el.style.overflow], [5, 'auto'], 'far too wide: the smallest text, and scrolled')
    same(asked, [], 'a watcher asked for')
  }],
  ['with control a terminal asks for the size of its window, and changes when the shell has it', () => {
    const { term, fit, box, asked, opts } = terminal(360, 240)
    const s = termSizer(term, fit, opts)
    s.size(120, 30)
    s.drive(true)
    same([term.cols, term.rows, term.options.fontSize, asked], [120, 30, 10, ['60x20']], 'before the shell answered')
    s.size(60, 20)
    s.refit()
    same([term.cols, term.rows, asked], [60, 20, ['60x20']], 'after')
    s.drive(false)
    box.w = 180
    s.refit()
    same([term.cols, term.rows, term.options.fontSize, asked], [60, 20, 5, ['60x20']], 'control given away, then a narrower window')
  }],
]
