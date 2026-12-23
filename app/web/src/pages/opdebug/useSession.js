import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { opdApi, opdSocketURL } from '../../lib/opdApi.js'
import { mergePasses } from '../../lib/opdShell.js'

// useSession: the live session with one operator.
//
//   useSession(src, { name, onNotice })
//     src       the operator, '' for none
//     name      who this is, for the others in the session
//     onNotice  (text, tone) what the server says to everybody, and why a command sent with send() failed
//   returns {
//     conn      'connecting' | 'open' | 'reconnecting' | ''
//     retryAt   ms, when the next try is
//     state     the server's state, whole, after every change (null until the first)
//     log       [{ at, kind, text, by }] of this session; oplog the operator's own lines
//     passes    light passes, newest first; tiles, errors, loops, controllers with them
//     hits      nothing is kept here: call('hits')
//     loading, error    of the first read of the passes
//     call(cmd, args)   a promise of the answer; rejects with the server's words
//     send(cmd, args)   the same, for a button: a refusal becomes a notice. Resolves to undefined then
//     on(type, fn)      other pushes: 'stop' | 'snapshot' | 'pass'. Returns what stops it
//     reload(), clearLog()
//   }
//
// The session is the server's: a browser that comes back finds the same markers and the same stop.
// Joining a stack's network resets connections that are open, this one too, so a socket that closes
// is opened again.

const LOG_MAX = 2000
const OPLOG_MAX = 3000
const FRESH = { conn: '', retryAt: 0, state: null, log: [], oplog: [], passes: [], tiles: null, errors: [], loops: [], controllers: [], loading: true, error: '' }
const tail = (list, max) => (list.length > max ? list.slice(list.length - max) : list)
const WATCHED = ['tiles', 'errors', 'loops', 'controllers']
const pick = (m) => Object.fromEntries(WATCHED.filter((k) => m[k] !== undefined).map((k) => [k, m[k] ?? (k === 'tiles' ? null : [])]))

// reduceMessage is what one push does to what is on screen. Pure.
export function reduceMessage(v, m) {
  switch (m.type) {
    case 'state': return { ...v, state: m.state || null }
    case 'queues': return v.state ? { ...v, state: { ...v.state, queues: m.queues || [] } } : v
    case 'log': return m.line ? { ...v, log: tail([...v.log, m.line], LOG_MAX) } : v
    // all: every line there is, sent to who joins. The next push can hold some of the same.
    case 'oplog': {
      if (!m.lines?.length) return v
      if (m.all) return { ...v, oplog: tail(m.lines, OPLOG_MAX), oplogNew: true }
      const had = v.oplogNew ? new Set(v.oplog.slice(-200).map((l) => `${l.at} ${l.raw}`)) : null
      return { ...v, oplog: tail([...v.oplog, ...(had ? m.lines.filter((l) => !had.has(`${l.at} ${l.raw}`)) : m.lines)], OPLOG_MAX), oplogNew: false }
    }
    case 'pass': return m.pass ? { ...v, passes: mergePasses(v.passes, [m.pass]) } : v
    // gone: passes read from the log or the metrics that a traced one took the place of.
    case 'passes': {
      const left = m.gone?.length ? v.passes.filter((p) => !m.gone.includes(p.id)) : v.passes
      return { ...v, ...pick(m), passes: m.passes ? mergePasses(left, m.passes) : left }
    }
    default: return v
  }
}

export default function useSession(src, { name = '', onNotice } = {}) {
  const [v, setV] = useState(FRESH)
  const ws = useRef(null)
  const waiting = useRef(new Map())
  const nextId = useRef(0)
  const listeners = useRef(new Map())
  const kick = useRef(null)
  const notice = useRef(onNotice)
  notice.current = onNotice
  const who = useRef(name)
  who.current = name
  const [again, setAgain] = useState(0)

  // `of` is the operator the state is of: for one drawing after a switch it is still the last one's.
  useEffect(() => { setV({ ...FRESH, of: src, conn: src ? 'connecting' : '', loading: !!src }) }, [src])

  useEffect(() => {
    if (!src) return undefined
    let over = false
    opdApi(src).passes().then((r) => {
      if (over || !r) return
      setV((x) => ({ ...x, ...pick(r), passes: mergePasses(r.passes, x.passes), state: x.state || r.state || null, loading: false, error: '' }))
    }).catch((e) => { if (!over) setV((x) => ({ ...x, loading: false, error: e.message })) })
    return () => { over = true }
  }, [src, again])

  useEffect(() => {
    if (!src) return undefined
    let over = false
    let timer = null
    let tries = 0
    const fail = (text) => { for (const w of waiting.current.values()) w.reject(new Error(text)); waiting.current.clear() }
    // Lines of the operator come many at once: they are drawn a few times a second, not one by one.
    let queue = []
    let drawing = null
    const draw = () => { clearTimeout(drawing); drawing = null; const q = queue; queue = []; if (!over && q.length) setV((x) => q.reduce(reduceMessage, x)) }
    const connect = () => {
      clearTimeout(timer); timer = null
      if (over || (ws.current && ws.current.readyState <= 1)) return
      const s = new WebSocket(opdSocketURL(src, who.current))
      ws.current = s
      // The server tells the session log from its start to everybody who joins.
      s.onopen = () => { if (!over && ws.current === s) setV((x) => ({ ...x, conn: 'open', retryAt: 0, log: [] })) }
      s.onmessage = (ev) => {
        if (over || ws.current !== s) return
        let m
        try { m = JSON.parse(ev.data) } catch { return }
        if (tries) { tries = 0; setAgain((n) => n + 1) } // back after a break: read the passes that ran meanwhile
        if (m.type === 'reply') {
          const w = waiting.current.get(m.id)
          if (!w) return
          waiting.current.delete(m.id)
          if (m.ok) { draw(); w.resolve(m.data ?? {}) } else w.reject(new Error(m.error || 'The debugger refused that.'))
          return
        }
        if (m.type === 'notice') notice.current?.(m.text, m.tone)
        queue.push(m)
        if (m.type === 'oplog' || m.type === 'pass' || m.type === 'passes' || m.type === 'log') { if (!drawing) drawing = setTimeout(draw, 120) } else draw()
        for (const f of listeners.current.get(m.type) || []) f(m)
      }
      s.onclose = () => {
        if (over || ws.current !== s) return
        ws.current = null
        fail('The connection to the session was lost. Try again when it is back.')
        const wait = Math.min(15000, 1000 * 2 ** tries)
        tries++
        setV((x) => ({ ...x, conn: 'reconnecting', retryAt: Date.now() + wait }))
        timer = setTimeout(connect, wait)
      }
    }
    kick.current = () => { if (timer) connect() }
    const look = () => { if (!document.hidden) kick.current?.() }
    document.addEventListener('visibilitychange', look)
    connect()
    return () => {
      over = true
      clearTimeout(timer); clearTimeout(drawing)
      document.removeEventListener('visibilitychange', look)
      const s = ws.current
      ws.current = null
      kick.current = null
      fail('The session was left.')
      try { s?.close() } catch { /* already gone */ }
    }
  }, [src])

  const call = useCallback((cmd, args = {}) => new Promise((resolve, reject) => {
    const s = ws.current
    if (!s || s.readyState !== 1) { reject(new Error('The session is not connected yet.')); return }
    const id = ++nextId.current
    waiting.current.set(id, { resolve, reject })
    s.send(JSON.stringify({ ...args, id, cmd }))
  }), [])
  const send = useCallback((cmd, args) => call(cmd, args).catch((e) => { notice.current?.(e.message, 'danger') }), [call])
  const on = useCallback((type, fn) => {
    const m = listeners.current
    if (!m.has(type)) m.set(type, new Set())
    m.get(type).add(fn)
    return () => { m.get(type)?.delete(fn) }
  }, [])
  const reload = useCallback(() => { kick.current?.(); setAgain((n) => n + 1) }, [])
  const clearLog = useCallback(() => setV((x) => ({ ...x, log: [] })), [])

  const shown = v.of === src ? v : { ...FRESH, of: src }
  return useMemo(() => ({ ...shown, call, send, on, reload, clearLog }), [shown === v ? v : src, call, send, on, reload, clearLog]) // eslint-disable-line react-hooks/exhaustive-deps
}
