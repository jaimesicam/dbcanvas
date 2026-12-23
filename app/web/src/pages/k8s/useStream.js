import { useCallback, useEffect, useRef, useState } from 'react'
import { k8sLogsApi } from '../../lib/k8sApi.js'
import { mergeRows, capRows, MAX_ROWS } from '../../lib/k8sLogs.js'

const PAGE = 1000
const NONE = { older: '', newer: '', sources: [], notes: [], clocks: null, operator: null, untimed: [], loaded: false }

// cursorAt is a moment as a cursor (nanoseconds, as text: a number cannot hold them).
const cursorAt = (t) => `${Math.floor(t)}000000`

// useStream holds the lines of a choice of sources: a first page (the newest, or around a
// moment), the pages before and after it as the reader reaches an end, and, while following, what
// arrives.
//
//   choice    { sources, events, changes, quiet, scope, uids, level, q }
//   start     { around, n }: where to open. A new n opens there again
//   follow    keep a socket open for new lines (a running cluster only)
//   whereAt   () → the moment the reader is at, or null for the newest: a changed choice is read
//             again around it, so ticking a source does not lose the place
//   onFull    the newest lines were let go to hold the oldest: following has to end
export function useStream({ src, choice, start, follow, limit = PAGE, whereAt, onFull }) {
  const [rows, setRowsState] = useState([])
  const [meta, setMeta] = useState(NONE)
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')
  const [socket, setSocket] = useState('')      // '' | open | lost
  const [states, setStates] = useState({})      // source → { state, note } from the socket
  const [opened, setOpened] = useState(null)    // { around, n, moved }: the page the rows began with
  const list = useRef([])
  const m = useRef(NONE)
  const run = useRef(0)
  const busyRef = useRef('')
  const quietUntil = useRef(0)
  const cut = useRef({ old: false, new: false })  // rows were let go at that end: page by time there
  const was = useRef(null)

  const setRows = (r) => { list.current = r; setRowsState(r) }
  const patch = (p) => { m.current = { ...m.current, ...p }; setMeta(m.current) }
  const mark = (b) => { busyRef.current = b; setBusy(b) }

  const key = JSON.stringify(choice)
  const nothing = !choice.sources?.length && !choice.events && !choice.changes

  useEffect(() => {
    const id = ++run.current
    const moved = !was.current || was.current.src !== src || was.current.n !== start.n
    was.current = { src, n: start.n }
    if (!src || nothing) { setRows([]); patch(NONE); mark(''); setErr(''); return undefined }
    const around = moved ? start.around : whereAt?.() || null
    mark('open')
    const go = async () => {
      try {
        const p = await k8sLogsApi.stream(src, choice, { limit, around: around || '' })
        if (run.current !== id) return
        cut.current = { old: false, new: false }
        quietUntil.current = 0
        setStates({})
        const { rows: first, ...rest } = p || {}
        setRows(first || [])
        patch({ ...NONE, ...rest, loaded: true })
        setErr('')
        setOpened({ around, n: id, moved })
      } catch (e) {
        if (run.current === id) { setErr(e.message); if (moved) { setRows([]); patch(NONE) } }
      } finally {
        if (run.current === id) mark('')
      }
    }
    const t = setTimeout(go, moved ? 0 : 200)
    return () => clearTimeout(t)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [src, key, start.n, limit])

  const more = useCallback(async (dir) => {
    const now = list.current
    if (busyRef.current || !now.length || !m.current.loaded) return
    if (dir < 0 ? !(m.current.older || cut.current.old) : !(m.current.newer || cut.current.new)) return
    if (dir > 0 && Date.now() < quietUntil.current) return
    const id = run.current
    mark(dir < 0 ? 'older' : 'newer')
    try {
      const page = dir < 0 ? (cut.current.old ? { to: now[0].t } : { before: m.current.older })
        : (cut.current.new ? { from: now[now.length - 1].t } : { after: m.current.newer })
      const p = await k8sLogsApi.stream(src, choice, { limit: PAGE, ...page })
      if (run.current !== id) return
      const next = mergeRows(list.current, p?.rows)
      if (dir > 0 && next === list.current) quietUntil.current = Date.now() + 3000
      const kept = capRows(next, dir < 0 ? 'old' : 'new')
      const over = kept !== next
      // Nothing new from a page by time means that end is reached.
      if (dir < 0) { patch({ older: p?.older || '' }); cut.current.old = false } else { patch({ newer: p?.newer || '' }); cut.current.new = false }
      if (over) cut.current[dir < 0 ? 'new' : 'old'] = true
      if (over && dir < 0) onFull?.()
      setRows(kept)
      setErr('')
    } catch (e) {
      if (run.current === id) { setErr(e.message); quietUntil.current = Date.now() + 3000 }
    } finally {
      if (run.current === id) mark('')
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [src, key])

  // seek finds the next line of a search beyond the ones on screen: its moment, or null.
  const seek = useCallback(async (dir, q) => {
    const now = list.current
    if (!now.length) return null
    const p = await k8sLogsApi.stream(src, { ...choice, q }, { limit: 1, ...(dir < 0 ? { before: cursorAt(now[0].t) } : { after: cursorAt(now[now.length - 1].t + 1) }) })
    return p?.rows?.[0] || null
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [src, key])

  // Following: the socket continues from the end of the page. A lost one is opened again from the
  // last line there is, and nothing in between is missed.
  const ready = opened?.n || 0
  useEffect(() => {
    if (!follow || !ready || !src || nothing) { setSocket(''); return undefined }
    let ws = null
    let over = false
    let timer = 0
    const open = () => {
      ws = new WebSocket(k8sLogsApi.socketURL(src, choice, m.current.newer))
      ws.onopen = () => setSocket('open')
      ws.onmessage = (ev) => {
        let d
        try { d = JSON.parse(ev.data) } catch { return }
        if (over) return
        if (d.type === 'rows') {
          const next = mergeRows(list.current, d.rows)
          const kept = capRows(next, 'new')
          if (kept !== next) cut.current.old = true
          if (kept !== list.current) setRows(kept)
        } else if (d.type === 'source') setStates((s) => ({ ...s, [d.src]: { state: d.state, note: d.note } }))
        else if (d.type === 'note') patch({ notes: [...(m.current.notes || []).filter((n) => n.text !== d.text), d].slice(-20) })
      }
      ws.onclose = () => {
        if (over) return
        setSocket('lost')
        timer = setTimeout(again, 2000)
      }
    }
    const again = async () => {
      const last = list.current[list.current.length - 1]
      try {
        const p = await k8sLogsApi.stream(src, choice, last ? { from: last.t, limit: 5000 } : { limit })
        if (over) return
        patch({ newer: p?.newer || '' })
        setRows(capRows(mergeRows(list.current, p?.rows), 'new'))
        open()
      } catch { if (!over) timer = setTimeout(again, 5000) }
    }
    // Rows were let go at the new end, or lines came after the page while nothing followed them:
    // catch up before listening.
    if (cut.current.new) { cut.current.new = false; again() } else open()
    return () => { over = true; clearTimeout(timer); ws?.close(); if (run.current === ready) cut.current.new = true }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [follow, ready, src])

  return { rows, ...meta, busy, err, socket, states, opened, more, seek, full: rows.length >= MAX_ROWS }
}
