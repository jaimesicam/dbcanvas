import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { k8sBoardApi } from '../../lib/k8sApi.js'
import { emptyState, mergeBoard, mergeDelta, afterDismiss } from '../../lib/k8sBoard.js'
import { dismissGone, dismissAllGone, HIGHLIGHT_MS } from '../../lib/k8sStates.js'
import {
  mergeEntries, dropEntries, stepsOf, stepFrom, advance, momentState, goneBefore, relight, stampGone, lowerBound, ENTRIES_MAX,
} from '../../lib/k8sTime.js'

// useBoard: a source's board, what changes on it, and its past.
//
//   useBoard(src, { live, at, goTo })
//     src    '' for none. live: a running cluster, followed over the WebSocket; else read once
//     at     the moment to show, in ms, or null for the latest
//     goTo   sets that moment (null: back to live)
//   returns {
//     state      lib/k8sBoard.js's state for the moment shown: { objects, byKey, graph, board }
//     shownAt    the moment `state` is of; behind `at` while that one is being read
//     entries    the journal, oldest first, quiet ones too; cut: older ones were left out
//     recording, viewers, you, others, extra, dbreads, label    from the socket
//     status     { state: 'watching' | 'sampling' | 'reconnecting' | '', text, since, retryAt }
//     loading, error
//     updatedAt  ms, when the last message came
//     replay     { can, playing, speed, setSpeed(n), toggle(), pause(), prev(), next(), hasPrev, hasNext, loading, first, last }
//     send(cmd), reload(), dismiss(uid), dismissAll()
//   }
//
// A tab in the background goes on receiving and merging, and draws again when it is looked at.

const FRESH = { state: emptyState(), entries: [], cut: false, recording: null, viewers: [], you: 0, others: [], extra: [], dbreads: false, label: '', refused: null,
  status: { state: '' }, loading: true, error: '', updatedAt: 0 }

// ---------------------------------------------------------------- what other parts of the page wrote

const listeners = new Set()
// announce puts entries written over HTTP (a bookmark, a note) on every board of that source at
// once: a kept recording has no socket to bring them.
export function announce(src, { entries = [], dropped = [] }) {
  for (const f of listeners) f(src, entries, dropped)
}

// ---------------------------------------------------------------- moments

const MOMENTS = 40
const moments = new Map() // `${src} ${at}` → { src, at, board, promise }, the newest used last

export function momentBoard(src, at) {
  const key = `${src} ${at}`
  let m = moments.get(key)
  if (m) moments.delete(key)
  else {
    m = { src, at, board: null }
    m.promise = k8sBoardApi.board(src, at).then((b) => { m.board = b; return b })
    m.promise.catch(() => { if (moments.get(key) === m) moments.delete(key) })
  }
  moments.set(key, m)
  while (moments.size > MOMENTS) moments.delete(moments.keys().next().value)
  return m.promise
}

const cardOn = (board, uid) => {
  const obj = board?.objects?.find((o) => o.uid === uid && !o.gone)
  return obj ? { obj, edges: (board.edges || []).filter((e) => e.from === uid || e.to === uid) } : null
}

// lastCard is an object on the latest board read from before a time.
function lastCard(src, uid, before) {
  let best = null
  for (const m of moments.values()) {
    if (m.src !== src || !m.board || m.at >= before || (best && m.at <= best.at)) continue
    const card = cardOn(m.board, uid)
    if (card) best = { at: m.at, card }
  }
  return best?.card || null
}

const hidden = () => typeof document !== 'undefined' && document.hidden

export default function useBoard(src, { live, at = null, goTo } = {}) {
  const [v, setV] = useState(FRESH)
  const store = useRef(FRESH) // ahead of v while the tab is in the background
  const [again, setAgain] = useState(0)
  const ws = useRef(null)
  const connectNow = useRef(null)

  const patch = useCallback((f) => {
    store.current = { ...store.current, ...(typeof f === 'function' ? f(store.current) : f) }
    if (!hidden()) setV(store.current)
  }, [])

  // `of` is the source a state is of: for one drawing after a switch it is still the last one's.
  useEffect(() => { store.current = { ...FRESH, of: src }; setV(store.current) }, [src])

  useEffect(() => {
    let since = hidden() ? Date.now() : 0
    const onChange = () => {
      const now = Date.now()
      if (hidden()) { since = now; return }
      const x = store.current
      const state = since && now - since > HIGHLIGHT_MS ? relight(x.state, since, now) : x.state
      since = 0
      store.current = { ...x, state }
      setV(store.current)
      connectNow.current?.()
    }
    document.addEventListener('visibilitychange', onChange)
    return () => document.removeEventListener('visibilitychange', onChange)
  }, [])

  useEffect(() => {
    const on = (s, entries, dropped) => {
      if (s === src) patch((x) => ({ entries: dropEntries(mergeEntries(x.entries, entries), dropped) }))
    }
    listeners.add(on)
    return () => listeners.delete(on)
  }, [src, patch])

  useEffect(() => {
    if (!src) { patch({ loading: false }); return undefined }
    let over = false
    let timer = null
    let tries = 0
    let opened = false
    const readOnce = () => k8sBoardApi.board(src)
      .then((b) => { if (!over) patch((x) => ({ state: mergeBoard(x.state, b), loading: false, error: '', updatedAt: Date.now() })) })
      .catch((e) => { if (!over) patch({ error: e.message, loading: false }) })
    const readEntries = () => {
      const have = store.current.entries
      const from = have.length ? have[have.length - 1].t : 0
      k8sBoardApi.entries(src, { from: from || '', quiet: true }).then((r) => {
        if (over || !r) return
        patch((x) => ({ entries: mergeEntries(x.entries, r.entries, { from: r.from || 0 }), cut: x.cut || !!r.cut,
          recording: x.recording || (!live && r.from ? { from: r.from, to: r.to, bytes: r.bytes, entries: r.entries?.length || 0, kept: true } : null) }))
      }).catch(() => { /* the board says what is wrong */ })
    }
    if (!live) {
      readOnce()
      if (src.startsWith('rec:')) readEntries()
      return () => { over = true }
    }

    const known = { extra: [] } // the kinds the server says are on
    const take = (m) => {
      const now = Date.now()
      switch (m.type) {
        case 'hello':
          known.extra = m.extra || []
          patch({ recording: m.recording || null, viewers: m.viewers || [], you: m.you || 0, others: m.others || [], extra: m.extra || [], dbreads: !!m.dbreads, label: m.label || '',
            status: { state: m.state, text: m.text, since: m.since }, updatedAt: now })
          readEntries()
          break
        case 'board':
          tries = 0
          opened = true
          patch((x) => ({ state: mergeBoard(x.state, m.board, now), loading: false, error: '', updatedAt: now }))
          break
        case 'delta':
          patch((x) => ({ state: stampGone(mergeDelta(x.state, m, now), m.entries), updatedAt: now,
            entries: dropEntries(mergeEntries(x.entries, m.entries, { from: x.recording?.from || 0 }), m.dropped) }))
          break
        case 'status':
          patch({ status: { state: m.state, text: m.text, since: m.since } })
          break
        case 'recording': patch({ recording: m.recording }); break
        case 'viewers': patch({ viewers: m.viewers || [] }); break
        case 'kinds': patch({ others: m.others || [], extra: m.extra || [] }); known.extra = m.extra || []; break
        case 'dbreads': patch({ dbreads: !!m.on }); break
        // Somebody who may only look: what was drawn ahead of the answer goes back.
        case 'refused': patch((x) => ({ refused: { text: m.text, at: now }, extra: [...known.extra], dbreads: x.dbreads })); break
        default:
      }
    }

    const connect = () => {
      clearTimeout(timer)
      timer = null
      if (over || (ws.current && ws.current.readyState <= 1)) return
      const s = new WebSocket(k8sBoardApi.socketURL(src))
      ws.current = s
      s.onmessage = (ev) => {
        if (over || ws.current !== s) return
        let m
        try { m = JSON.parse(ev.data) } catch { return }
        take(m)
      }
      s.onclose = () => {
        if (over || ws.current !== s) return
        ws.current = null
        const now = Date.now()
        const wait = Math.min(15000, 1000 * 2 ** tries)
        patch((x) => ({ status: { state: 'reconnecting', text: 'The connection to DBCanvas was lost.', retryAt: now + wait,
          since: x.status.state === 'reconnecting' && x.status.since ? x.status.since : now } }))
        // A socket that never opens (a proxy that lets none through): the board is read instead.
        if (!opened) { readOnce(); readEntries() }
        tries++
        timer = setTimeout(connect, wait)
      }
    }
    connectNow.current = () => { if (timer) connect() }
    connect()
    return () => {
      over = true
      clearTimeout(timer)
      connectNow.current = null
      const s = ws.current
      ws.current = null
      try { s?.close() } catch { /* already gone */ }
    }
  }, [src, live, again, patch])

  // ---- the past

  const entries = v.entries
  const steps = useMemo(() => stepsOf(entries), [entries])
  const [past, setPast] = useState(null) // { src, at, board, more }
  const [reading, setReading] = useState(false)
  const [pastError, setPastError] = useState('')
  const [put, setPut] = useState(() => new Set()) // deleted objects put away while replaying
  const latest = useRef(null)
  latest.current = { at, steps, entries, goTo, live, src, recording: v.recording, reading }

  useEffect(() => { setPut(new Set()); setPast(null) }, [src])

  useEffect(() => {
    setPastError('')
    if (!at || !src) { setPast(null); setReading(false); return undefined }
    let over = false
    setReading(true)
    momentBoard(src, at).then((board) => {
      if (over) return
      setPast({ src, at, board, more: 0 })
      setReading(false)
      if (latest.current.recording || latest.current.entries.length) {
        for (const dir of [1, -1]) {
          const t = stepFrom(latest.current.steps, at, dir)
          if (t) momentBoard(src, t).catch(() => {})
        }
      }
      // What was deleted just before is drawn as it last was, so the board before that is read too.
      const live = latest.current
      const lost = goneBefore(live.entries, at).filter((e) => !lastCard(src, e.uid, e.t))
      if (!lost.length) return
      momentBoard(src, Math.max(1, lost[0].t - 1)).then(() => { if (!over) setPast((p) => (p && p.at === at ? { ...p, more: p.more + 1 } : p)) }).catch(() => {})
    }).catch((e) => { if (!over) { setPastError(e.message); setReading(false) } })
    return () => { over = true }
  }, [src, at])

  // Entries that arrive after the moment do not change it.
  const known = past ? lowerBound(entries, past.at + 1) : 0
  const pastState = useMemo(() => {
    if (!past || past.src !== src) return null
    const live = store.current.state
    return momentState(past.board, entries, past.at, { dismissed: put,
      card: (uid, before) => lastCard(src, uid, before) || (live.byKey.get(uid) ? { obj: live.byKey.get(uid), edges: (live.board?.edges || []).filter((e) => e.from === uid || e.to === uid) } : null) })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [past, src, put, known, entries[0]?.seq])

  // ---- replay

  const [speed, setSpeed] = useState(8)
  const [playing, setPlaying] = useState(false)
  latest.current.playing = playing
  const clock = useRef(0)
  const played = useRef(null)
  useEffect(() => { if (at !== played.current) clock.current = at || 0 }, [at])
  useEffect(() => { setPlaying(false) }, [src])

  useEffect(() => {
    if (!playing) return undefined
    let last = Date.now()
    const id = setInterval(() => {
      const x = latest.current
      const now = Date.now()
      const dt = now - last
      last = now
      if (x.reading) return // the board of the last step first
      const end = x.live ? now : x.recording?.to || x.steps[x.steps.length - 1] || 0
      const r = advance(clock.current, dt, speed, x.steps, end)
      clock.current = r.clock
      if (r.done) { played.current = null; setPlaying(false); x.goTo?.(null); return }
      if (r.at) { played.current = r.at; x.goTo?.(r.at) }
    }, 100)
    return () => clearInterval(id)
  }, [playing, speed])

  const controls = useMemo(() => {
    const step = (dir) => {
      const x = latest.current
      setPlaying(false)
      const t = stepFrom(x.steps, x.at, dir)
      if (t) x.goTo?.(t)
      else if (dir > 0 && x.at) x.goTo?.(null)
    }
    return {
      prev: () => step(-1),
      next: () => step(1),
      pause: () => setPlaying(false),
      setSpeed,
      toggle: () => {
        const x = latest.current
        if (x.playing || !x.steps.length) { setPlaying(false); return }
        if (!x.at) {
          // From now there is nothing to play: go back ten minutes, or to the start of a recording.
          const from = x.live ? stepFrom(x.steps, Date.now() - 600e3, 1) || x.steps[x.steps.length - 1] : x.steps[0]
          clock.current = from
          played.current = from
          x.goTo?.(from)
        } else clock.current = x.at
        setPlaying(true)
      },
    }
  }, [])

  const timed = !!live || src?.startsWith?.('rec:') || false
  const replay = useMemo(() => ({ ...controls, can: timed && steps.length > 0, playing, speed, loading: reading,
    hasPrev: stepFrom(steps, at, -1) !== null, hasNext: !!at, first: steps[0] || 0, last: steps[steps.length - 1] || 0 }),
  [controls, timed, playing, speed, reading, steps, at])

  const inPast = !!at && !!pastState
  return {
    ...v,
    error: v.error || pastError,
    cut: v.cut || entries.length >= ENTRIES_MAX,
    state: inPast ? pastState : v.state,
    shownAt: inPast ? past.at : null,
    replay,
    send: useCallback((cmd) => {
      const s = ws.current
      if (!s || s.readyState !== 1) return false
      s.send(JSON.stringify(cmd))
      // Shown at once; the server's own list follows.
      if (cmd.cmd === 'kind') patch((x) => ({ extra: cmd.on ? [...new Set([...x.extra, cmd.kind])] : x.extra.filter((k) => k !== cmd.kind) }))
      return true
    }, [patch]),
    reload: useCallback(() => setAgain((n) => n + 1), []),
    dismiss: useCallback((uid) => {
      if (latest.current.at) { setPut((s) => new Set([...s, uid])); return }
      patch((x) => ({ state: afterDismiss(x.state, dismissGone(x.state, uid)) }))
    }, [patch]),
    dismissAll: useCallback(() => {
      const x = latest.current
      if (x.at) { setPut((s) => new Set([...s, ...goneBefore(x.entries, x.at).map((e) => e.uid)])); return }
      patch((y) => ({ state: afterDismiss(y.state, dismissAllGone(y.state)) }))
    }, [patch]),
  }
}
