import { useEffect, useRef, useState } from 'react'
import { pktEdgeFilter, pktProtoText, pktPlayAt, pktPlayStep, pktSecs } from '../../lib/pktViews.js'

// MapView is the capture as a graph (spec 8.4): a node per host, drawn solid where a tap
// was and dashed where none was, and an edge per pair of hosts that talked, as wide as its
// traffic, with its exchanges and errors from /overview. An edge is a button: it filters
// every view to that pair, and pressing it again clears the filter. The same edges are
// listed under the drawing, for reading and for the keyboard.
//
// Play moves through the capture's window (the overview's buckets) at 1×, 10× or 100×: an
// edge lights up while its exchanges happen and says how many, and one with an error
// flashes and says "error". With prefers-reduced-motion there is no Play, only the steps
// (previous / next moment with traffic) and the scrubber, and nothing flashes.

export const PKT_PLAY_SPEEDS = [1, 10, 100]

// useReducedMotion follows prefers-reduced-motion.
export function useReducedMotion() {
  const q = '(prefers-reduced-motion: reduce)'
  const [on, setOn] = useState(() => (typeof window !== 'undefined' && window.matchMedia ? window.matchMedia(q).matches : false))
  useEffect(() => {
    if (typeof window === 'undefined' || !window.matchMedia) return undefined
    const mq = window.matchMedia(q)
    const f = () => setOn(mq.matches)
    mq.addEventListener?.('change', f)
    return () => mq.removeEventListener?.('change', f)
  }, [])
  return on
}

// startAt (ms after the window's start) opens the Map already stepped to that moment;
// reducedMotion overrides the system's setting. Both are for tests.
export function MapView({ model, filter, onFilter, overview, reducedMotion, startAt }) {
  const sysReduced = useReducedMotion()
  const still = reducedMotion ?? sysReduced
  const [posMs, setPosMs] = useState(startAt ?? 0)
  const [playing, setPlaying] = useState(false)
  const [speed, setSpeed] = useState(1)
  const [engaged, setEngaged] = useState(startAt !== undefined)
  const [said, setSaid] = useState('')
  const raf = useRef(0)
  const last = useRef(0)
  const posRef = useRef(0)
  posRef.current = posMs

  const edges = model?.edges || []
  const span = overview?.toTs > overview?.fromTs ? (overview.toTs - overview.fromTs) * 1000 : 0
  const canPlay = span > 0 && edges.some((e) => (e.counts || []).length)
  // An edge stays lit a quarter of a second of real time, and at least one bucket.
  const glow = 250 * speed
  const p = engaged ? pktPlayAt(edges, overview, posMs, glow) : null

  // The animation: real time times the speed, until the end of the window.
  useEffect(() => {
    if (!playing || still) return undefined
    last.current = 0
    const tick = (now) => {
      const dt = last.current ? now - last.current : 0
      last.current = now
      const next = Math.min(span, posRef.current + dt * speed)
      setPosMs(next)
      if (next >= span) { setPlaying(false); setSaid(`Played to the end: ${pktSecs(span)} of ${pktSecs(span)}`); return }
      raf.current = requestAnimationFrame(tick)
    }
    raf.current = requestAnimationFrame(tick)
    return () => cancelAnimationFrame(raf.current)
  }, [playing, speed, still, span])

  // A new capture or filter starts from the beginning.
  const windowKey = `${overview?.fromTs}|${overview?.toTs}|${filter}`
  const prevWindow = useRef(windowKey)
  useEffect(() => {
    if (prevWindow.current === windowKey) return
    prevWindow.current = windowKey
    setPlaying(false); setPosMs(0); setEngaged(false)
  }, [windowKey])
  useEffect(() => { if (still) setPlaying(false) }, [still])

  if (!model) return <div className="h-24 animate-pulse rounded-lg bg-surface2" />
  if (!model.nodes.length) return <div className="rounded-lg border bg-bg px-3 py-6 text-center text-xs text-muted">No two hosts talked in this window.</div>
  const pick = (e) => onFilter?.(filter === pktEdgeFilter(e) ? '' : pktEdgeFilter(e))
  const NW = 150
  const NH = 46

  const activeText = (at) => {
    const src = at || p?.active || {}
    const list = edges.filter((e) => src[e.key])
      .map((e) => {
        const a = src[e.key]
        return `${e.aName} ⇄ ${e.bName} ${a.exchanges} exchange${a.exchanges === 1 ? '' : 's'}${a.errors ? `, ${a.errors} error${a.errors === 1 ? '' : 's'}` : ''}`
      })
    return list.length ? list.join('; ') : 'nothing on the wire'
  }
  const sayAt = (pos, verb) => {
    const at = pktPlayAt(edges, overview, pos, 0)
    setSaid(`${verb} at ${pktSecs(pos)} of ${pktSecs(span)}: ${activeText(at.active)}`)
  }
  const togglePlay = () => {
    setEngaged(true)
    if (playing) { setPlaying(false); sayAt(posMs, 'Paused'); return }
    const from = posMs >= span ? 0 : posMs
    setPosMs(from)
    setPlaying(true)
    setSaid(`Playing at ${speed}× from ${pktSecs(from)} of ${pktSecs(span)}`)
  }
  const step = (dir) => {
    setEngaged(true); setPlaying(false)
    const next = pktPlayStep(edges, overview, posMs, dir)
    setPosMs(next)
    sayAt(next, next === posMs ? (dir > 0 ? 'No later traffic; still' : 'No earlier traffic; still') : 'Stepped')
  }
  const scrub = (v) => { setEngaged(true); setPosMs(v); if (!playing) sayAt(v, 'Moved') }
  const reset = () => { setPlaying(false); setEngaged(false); setPosMs(0); setSaid('Playback off: the whole capture is shown') }
  const status = !engaged
    ? `The whole capture, ${pktSecs(span)}`
    : `${playing ? `Playing at ${speed}×` : 'Paused'}: ${pktSecs(posMs)} of ${pktSecs(span)} · ${activeText()}`

  return (
    <div className="space-y-3">
      <p className="text-[11px] text-muted">
        An edge is as wide as its traffic. Click one to filter the views to that pair; click it again to clear.
        {canPlay && (still ? ' Step moves through the capture.' : ' Play moves through the capture.')}
      </p>
      <div className="overflow-x-auto rounded-lg border bg-bg">
        <svg viewBox={`0 0 ${model.w} ${model.h}`} className="mx-auto block w-full max-w-3xl" role="group" aria-label="Map of the hosts">
          {edges.map((e) => {
            if (e.x1 === undefined || e.x2 === undefined) return null
            const on = filter === pktEdgeFilter(e)
            const mx = (e.x1 + e.x2) / 2
            const my = (e.y1 + e.y2) / 2
            const act = p?.active?.[e.key]
            const dim = engaged && !act
            const flash = act?.errors > 0
            const color = flash || (!engaged && e.errors) ? 'var(--danger)' : 'var(--primary)'
            const text = engaged
              ? (act ? `${flash ? '✕ error · ' : '● '}${act.exchanges} now` : 'quiet')
              : `${e.exchanges} exch.${e.errors ? ` · ✕ ${e.errors} err` : ''}`
            return (
              <g key={e.key} role="button" tabIndex={0} className="cursor-pointer focus:outline-none" data-pedge={act ? (flash ? 'error' : 'active') : engaged ? 'quiet' : 'all'}
                aria-pressed={on}
                aria-label={`${e.aName} and ${e.bName}: ${e.exchanges} exchanges${e.errors ? `, ${e.errors} errors` : ''}. ${on ? 'Clear the filter' : 'Filter to this pair'}`}
                onClick={() => pick(e)}
                onKeyDown={(ev) => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); pick(e) } }}>
                <title>{`${e.aName} ⇄ ${e.bName}\n${pktProtoText(e.protos)}`}</title>
                <line x1={e.x1} y1={e.y1} x2={e.x2} y2={e.y2} stroke="transparent" strokeWidth={16} />
                <line x1={e.x1} y1={e.y1} x2={e.x2} y2={e.y2} stroke={color} strokeWidth={e.width + (act ? 3 : 0)}
                  strokeOpacity={dim ? 0.18 : on || act ? 1 : 0.55} strokeLinecap="round"
                  strokeDasharray={dim ? '4 6' : undefined}
                  className={flash && !still ? 'animate-pulse' : undefined} />
                <rect x={mx - 62} y={my - 11} width={124} height={22} rx={6} fill="var(--surface)"
                  stroke={on || act ? (flash ? 'var(--danger)' : 'var(--primary)') : 'var(--border)'} strokeWidth={on || act ? 2 : 1} />
                <text x={mx} y={my + 4} textAnchor="middle" fontSize="11" fontWeight={act ? 600 : 400}
                  fill={flash || (!engaged && e.errors) ? 'var(--danger)' : dim ? 'var(--muted)' : 'var(--fg)'}>
                  {text}
                </text>
              </g>
            )
          })}
          {model.nodes.map((n) => (
            <g key={n.ip}>
              <title>{`${n.name} (${n.ip})${n.tapped ? `, tap ${n.tap}` : ', not tapped'}`}</title>
              <rect x={n.x - NW / 2} y={n.y - NH / 2} width={NW} height={NH} rx={12} fill="var(--surface)"
                stroke={n.tapped ? 'var(--primary)' : 'var(--muted)'} strokeWidth={n.tapped ? 1.5 : 1}
                strokeDasharray={n.tapped ? undefined : '5 4'} />
              <text x={n.x} y={n.y - 3} textAnchor="middle" fontSize="13" fontWeight="600" fill="var(--fg)">{n.name}</text>
              <text x={n.x} y={n.y + 13} textAnchor="middle" fontSize="10" fill={n.tapped ? 'var(--success)' : 'var(--warning)'}>
                {n.tapped ? `tapped · ${n.tap}` : 'not tapped'}
              </text>
            </g>
          ))}
        </svg>
      </div>

      {canPlay && (
        <div role="group" aria-label="Playback" data-pplay className="space-y-1.5 rounded-lg border bg-bg px-3 py-2">
          <div className="flex flex-wrap items-center gap-2">
            {!still && (
              <button type="button" aria-pressed={playing} onClick={togglePlay}
                className="min-h-8 rounded-lg border px-3 text-xs font-medium hover:bg-surface2">
                <span aria-hidden="true">{playing ? '❚❚ ' : '▶ '}</span>{playing ? 'Pause' : 'Play'}
              </button>
            )}
            <button type="button" onClick={() => step(-1)} className="min-h-8 rounded-lg border px-2 text-xs hover:bg-surface2"
              aria-label="Step back to the previous moment with traffic">
              <span aria-hidden="true">◀ </span>Step
            </button>
            <button type="button" onClick={() => step(1)} className="min-h-8 rounded-lg border px-2 text-xs hover:bg-surface2"
              aria-label="Step to the next moment with traffic">
              Step<span aria-hidden="true"> ▶</span>
            </button>
            {!still && (
              <div role="group" aria-label="Speed" className="flex overflow-hidden rounded-lg border">
                {PKT_PLAY_SPEEDS.map((v) => (
                  <button key={v} type="button" aria-pressed={speed === v} aria-label={`${v}× speed`}
                    onClick={() => { setSpeed(v); if (playing) setSaid(`Playing at ${v}×`) }}
                    className={`px-2 py-1 text-xs ${speed === v ? 'bg-primary/15 font-semibold text-primary' : 'hover:bg-surface2'}`}>
                    {`${v}×`}
                  </button>
                ))}
              </div>
            )}
            {engaged && (
              <button type="button" onClick={reset} className="text-[11px] text-muted underline hover:text-fg">Show the whole capture</button>
            )}
            {still && <span className="text-[11px] text-muted">Reduced motion is on: step through instead of playing.</span>}
          </div>
          <input type="range" min={0} max={Math.round(span)} step={Math.max(1, Math.round(overview?.bucketMs || span / 100))}
            value={Math.round(posMs)} onChange={(e) => scrub(Number(e.target.value))}
            aria-label="Playback position" aria-valuetext={`${pktSecs(posMs)} of ${pktSecs(span)}`}
            className="w-full accent-[var(--primary)]" />
          <p className="text-[11px] text-muted tabular-nums" data-pstatus>{status}</p>
          <p className="sr-only" aria-live="polite" aria-atomic="true">{said}</p>
        </div>
      )}

      <ul className="grid grid-cols-1 gap-1.5 sm:grid-cols-2" aria-label="Pairs of hosts">
        {edges.map((e) => {
          const on = filter === pktEdgeFilter(e)
          const act = p?.active?.[e.key]
          return (
            <li key={e.key}>
              <button type="button" aria-pressed={on} onClick={() => pick(e)}
                className={`w-full rounded-md border px-2 py-1.5 text-left text-xs ${on ? 'border-primary bg-primary/10' : 'bg-bg hover:bg-surface2'}`}>
                <span className="font-medium">{e.aName} ⇄ {e.bName}</span>
                <span className="text-muted"> · {e.exchanges} exchange{e.exchanges === 1 ? '' : 's'}</span>
                {e.errors > 0
                  ? <span className="text-danger"> · <span aria-hidden="true">✕ </span>{e.errors} error{e.errors === 1 ? '' : 's'}</span>
                  : <span className="text-muted"> · no errors</span>}
                {act && <span className={`ml-1 font-semibold ${act.errors ? 'text-danger' : 'text-primary'}`}> · now: {act.exchanges}{act.errors ? `, ${act.errors} error` : ''}</span>}
                <span className="block truncate text-[11px] text-muted">{pktProtoText(e.protos)}</span>
              </button>
            </li>
          )
        })}
      </ul>
    </div>
  )
}
