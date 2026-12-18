import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { colorOf, fmtS, fmtN, fmtMs, histQuantile, STATE_WORD, clip } from './model.js'

// Query Runner — the time axis the cards share: the axis, a card's lane (its plan before a
// run, what its sessions did during and after one), and the charts under the grid. Every
// one is drawn against the same domain [t0, t1] seconds, from the server's clock (nowMs),
// so a lane and the chart under it line up to the pixel.

export const LANE_H = 44
export const LEFT_W = 300

const useIsoLayout = typeof window === 'undefined' ? useEffect : useLayoutEffect

// useWidth is an element's width, kept current as it resizes.
export function useWidth(ref, fallback = 700) {
  const [w, setW] = useState(fallback)
  // The element can mount after the first render (the gallery shows first), so the
  // observer follows whichever element the ref holds now.
  const [el, setEl] = useState(null)
  useIsoLayout(() => { if (ref.current !== el) setEl(ref.current) })
  useIsoLayout(() => {
    if (!el || typeof ResizeObserver === 'undefined') return undefined
    const ro = new ResizeObserver(() => setW(Math.max(120, el.clientWidth)))
    ro.observe(el)
    setW(Math.max(120, el.clientWidth))
    return () => ro.disconnect()
  }, [el])
  return w
}

export function scaleX(domain, width) {
  const [a, b] = domain
  const span = Math.max(0.001, b - a)
  const f = (t) => ((t - a) / span) * width
  f.inv = (x) => a + (x / width) * span
  return f
}

const STEPS = [0.1, 0.2, 0.5, 1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800]
export function ticksFor(domain, width) {
  const span = domain[1] - domain[0]
  const want = Math.max(3, Math.floor(width / 90))
  const step = STEPS.find((s) => span / s <= want) || 3600
  const out = []
  for (let t = Math.ceil(domain[0] / step) * step; t <= domain[1] + 1e-9; t += step) out.push(Math.round(t * 1000) / 1000)
  return out
}

const tickLabel = (t) => (t >= 60 ? `${Math.floor(t / 60)}m${t % 60 ? `${Math.round(t % 60)}s` : ''}` : `${t}s`)

// Patterns: texture as well as colour for every state (spec 8.11): solid running,
// hatched waiting to start, dotted gated, crossed cut.
export function Patterns() {
  return (
    <svg width="0" height="0" aria-hidden="true" style={{ position: 'absolute' }}>
      <defs>
        <pattern id="qr-hatch" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
          <rect width="6" height="6" fill="var(--color-surface2, #ecebf3)" />
          <line x1="0" y1="0" x2="0" y2="6" stroke="#8a87a0" strokeWidth="2" />
        </pattern>
        <pattern id="qr-dots" width="5" height="5" patternUnits="userSpaceOnUse">
          <rect width="5" height="5" fill="#fdf3e1" />
          <circle cx="2.5" cy="2.5" r="1.1" fill="#a15f00" />
        </pattern>
        <pattern id="qr-cross" width="6" height="6" patternUnits="userSpaceOnUse">
          <rect width="6" height="6" fill="#fbe4e7" />
          <path d="M0 0L6 6M6 0L0 6" stroke="#d33b4c" strokeWidth="1" />
        </pattern>
        <pattern id="qr-left" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(-45)">
          <rect width="6" height="6" fill="#fdf3e1" />
          <line x1="0" y1="0" x2="0" y2="6" stroke="#a15f00" strokeWidth="2.5" />
        </pattern>
      </defs>
    </svg>
  )
}

export function stateFill(state, color) {
  switch (state) {
    case 'running': return color
    case 'sleep': return color
    case 'waiting': return 'url(#qr-hatch)'
    case 'blocked': return 'url(#qr-hatch)'
    case 'gated': return 'url(#qr-dots)'
    case 'cut': return 'url(#qr-cross)'
    case 'left': return 'url(#qr-left)'
    default: return '#ccc'
  }
}
const STACK = ['running', 'sleep', 'left', 'cut', 'blocked', 'gated', 'waiting']

// Axis is the row of ticks over the lanes; dragging across it selects a range.
export function Axis({ domain, width, now, label, onRangeDrag }) {
  const x = scaleX(domain, width)
  const ticks = ticksFor(domain, width)
  return (
    <svg width={width} height={28} className="block select-none" role="img" aria-label={`Time axis, ${tickLabel(domain[0])} to ${tickLabel(Math.round(domain[1]))}`}
      onPointerDown={onRangeDrag ? (e) => onRangeDrag(e, x) : undefined} style={{ cursor: onRangeDrag ? 'col-resize' : undefined }}>
      {ticks.map((t) => (
        <g key={t} transform={`translate(${x(t)},0)`}>
          <line y1={20} y2={28} stroke="var(--color-border, #e3e1ea)" />
          <text y={15} textAnchor={t === domain[0] ? 'start' : 'middle'} className="fill-muted" fontSize="10.5" fontFamily="Geist Mono, monospace">{tickLabel(t)}</text>
        </g>
      ))}
      {label && <text x={width - 2} y={15} textAnchor="end" className="fill-muted" fontSize="10.5">{label}</text>}
      {now != null && now >= domain[0] && now <= domain[1] && <line x1={x(now)} x2={x(now)} y1={18} y2={28} stroke="#6246ea" strokeWidth="2" />}
    </svg>
  )
}

// bandColumns turns every session's segments into, per pixel column, how many sessions
// were in each state — the band a lane draws, as high as the share of sessions. Built per
// column so a card of 64 sessions and thousands of segments stays a few hundred rects.
function bandColumns(segments, width, x, endMs) {
  const cols = STACK.map(() => new Float32Array(width))
  for (const sess of segments || []) {
    for (const s of sess || []) {
      const k = STACK.indexOf(s.s)
      if (k < 0) continue
      const a = x(s.a / 1000)
      const b = x((s.b || endMs) / 1000)
      if (!(b > 0) || a >= width || b <= a) continue
      const lo = Math.max(0, a)
      const hi = Math.min(width, b)
      for (let c = Math.floor(lo); c < Math.ceil(hi); c++) {
        const cover = Math.min(hi, c + 1) - Math.max(lo, c)
        if (cover > 0) cols[k][c] += cover
      }
    }
  }
  return cols
}

// LiveLane is what a card's sessions did: one band, its height the share of the card's
// sessions in each state, error ticks along the top, and the now line.
export function LiveLane({ card, idx, view, domain, width, now, threads, ghost, hover, onHover, onPick, onRangeDrag, label }) {
  const x = scaleX(domain, width)
  const color = colorOf(idx)
  const endMs = view?.endedMs != null && view?.status !== 'running' ? Math.max(view.endedMs, 0) : now * 1000
  const n = Math.max(1, threads || view?.threads || 1)
  const rects = useMemo(() => {
    if (!view?.segments) return []
    const cols = bandColumns(view.segments, Math.ceil(width), x, endMs)
    const out = []
    const H = LANE_H - 14
    for (let k = 0; k < STACK.length; k++) {
      // Stack from the bottom: each state's offset is the states below it.
      let run = null
      for (let c = 0; c <= cols[0].length; c++) {
        let below = 0
        for (let j = 0; j < k; j++) below += c < cols[0].length ? cols[j][c] : 0
        const v = c < cols[0].length ? cols[k][c] : 0
        const h = Math.round((v / n) * H * 2) / 2
        const y = Math.round((below / n) * H * 2) / 2
        if (run && (h !== run.h || y !== run.y)) {
          if (run.h > 0) out.push({ ...run, w: c - run.x })
          run = null
        }
        if (!run && c < cols[0].length) run = { x: c, h, y, k }
      }
    }
    return out
  }, [view?.segments, width, domain[0], domain[1], endMs, n])
  const ticks = useMemo(() => (view?.seconds || []).filter((s) => s.failed > 0), [view?.seconds])
  const ghostRects = useMemo(() => {
    if (!ghost?.segments) return []
    const cols = bandColumns(ghost.segments, Math.ceil(width), x, (ghost.endedMs ?? 0) + 1)
    const out = []
    let run = null
    const gn = Math.max(1, ghost.threads || 1)
    for (let c = 0; c <= cols[0].length; c++) {
      let v = 0
      for (let k = 0; k < STACK.length; k++) v += c < cols[0].length ? cols[k][c] : 0
      const on = v / gn > 0.01
      if (run && !on) { out.push({ x: run, w: c - run }); run = null }
      if (!run && on) run = c
    }
    return out
  }, [ghost?.segments, width, domain[0], domain[1]])
  const pick = (e) => {
    const rect = e.currentTarget.getBoundingClientRect()
    const t = x.inv(e.clientX - rect.left)
    const ms = t * 1000
    // The segment under the pointer: the session whose segment covers t, preferring a wait.
    let best = null
    for (let i = 0; i < (view?.segments || []).length; i++) {
      for (const s of view.segments[i] || []) {
        const b = s.b || endMs
        if (s.a <= ms && ms <= b && (!best || (best.seg.s === 'running' && s.s !== 'running'))) best = { session: i + 1, seg: { ...s, b } }
      }
    }
    if (best) onPick?.({ kind: 'segment', card: card.id, session: best.session, seg: best.seg })
    else onPick?.({ kind: 'second', card: card.id, t: Math.floor(t) })
  }
  return (
    <svg width={width} height={LANE_H} className="block" role="img" aria-label={label}
      onPointerMove={(e) => { const r = e.currentTarget.getBoundingClientRect(); onHover?.(x.inv(e.clientX - r.left)) }}
      onPointerLeave={() => onHover?.(null)}
      onPointerDown={(e) => { if (e.shiftKey && onRangeDrag) onRangeDrag(e, x) }}
      onClick={(e) => { if (!e.shiftKey) pick(e) }}
      style={{ cursor: 'pointer' }}>
      <rect x={0} y={0} width={width} height={LANE_H} fill="transparent" />
      {ghostRects.map((r, i) => (
        <rect key={`g${i}`} x={r.x} y={6} width={r.w} height={LANE_H - 12} fill="none" stroke={color} strokeDasharray="3 3" strokeOpacity="0.55" />
      ))}
      <g transform={`translate(0,${LANE_H - 7}) scale(1,-1)`}>
        {rects.map((r, i) => (
          <rect key={i} x={r.x} y={r.y} width={r.w} height={r.h} fill={stateFill(STACK[r.k], color)} fillOpacity={STACK[r.k] === 'sleep' ? 0.45 : 1} />
        ))}
      </g>
      {ticks.map((s) => (
        <rect key={`e${s.t}`} x={x(s.t + 0.5) - 1.5} y={1} width={3} height={7} fill="#d33b4c"
          onClick={(e) => { e.stopPropagation(); onPick?.({ kind: 'error', card: card.id, t: s.t }) }}>
          <title>{`${fmtN(s.failed)} failed at ${s.t}–${s.t + 1} s`}</title>
        </rect>
      ))}
      {view?.status === 'failed' && view?.why === 'connection lost' && view.endedMs != null && (
        <g transform={`translate(${x(view.endedMs / 1000)},${LANE_H / 2})`}>
          <path d="M-3 -10 L3 -4 L-3 2 L3 8" stroke="#d33b4c" strokeWidth="2" fill="none" />
          <text x={6} y={4} fontSize="10" fill="#d33b4c">connection lost</text>
        </g>
      )}
      {hover != null && <line x1={x(hover)} x2={x(hover)} y1={0} y2={LANE_H} stroke="#5d5a72" strokeOpacity="0.6" />}
      {now != null && view?.status === 'running' && <line x1={x(now)} x2={x(now)} y1={0} y2={LANE_H} stroke="#6246ea" strokeWidth="1.5" />}
    </svg>
  )
}

// SessionStrips is an opened card's sessions, one strip each.
export function SessionStrips({ view, idx, domain, width, now, onPick }) {
  const x = scaleX(domain, width)
  const color = colorOf(idx)
  const segs = view?.segments || []
  const endMs = view?.endedMs != null && view?.status !== 'running' ? view.endedMs : now * 1000
  const h = segs.length > 16 ? 5 : 9
  return (
    <svg width={width} height={Math.max(12, segs.length * (h + 2))} className="block" role="img"
      aria-label={`${segs.length} sessions`}>
      {segs.map((l, i) => (
        <g key={i} transform={`translate(0,${i * (h + 2)})`}>
          {(l || []).map((s, j) => {
            const a = x(s.a / 1000)
            const b = x((s.b || endMs) / 1000)
            if (b < 0 || a > width) return null
            return (
              <rect key={j} x={a} y={0} width={Math.max(1, b - a)} height={h} fill={stateFill(s.s, color)} fillOpacity={s.s === 'sleep' ? 0.45 : 1}
                style={{ cursor: 'pointer' }} onClick={() => onPick?.({ kind: 'segment', card: view.id, session: i + 1, seg: { ...s, b: s.b || endMs } })}>
                <title>{`session ${i + 1} (id ${view.serverIds?.[i] ?? '?'}) · ${STATE_WORD[s.s] || s.s}${s.why ? `: ${s.why}` : ''} · ${fmtS(s.a / 1000)}–${fmtS((s.b || endMs) / 1000)}`}</title>
              </rect>
            )
          })}
        </g>
      ))}
    </svg>
  )
}

// PlanLane is a card's plan before a run: when it should start and end, and why. Its start
// mark can be dragged: across the lane it sets a delay, onto another card's row it opens the
// start picker on that card.
export function PlanLane({ card, idx, p, domain, width, onDragStart, label, problem }) {
  const x = scaleX(domain, width)
  const color = colorOf(idx)
  if (!p) return <svg width={width} height={LANE_H} className="block" aria-label={label} role="img" />
  const a = x(p.start)
  const b = Math.max(a + 3, x(p.end))
  const fade = p.unbounded || p.unknownStart
  const gid = `qr-fade-${card.id}`
  return (
    <svg width={width} height={LANE_H} className="block" role="img" aria-label={label}>
      <defs>
        <linearGradient id={gid} x1="0" x2="1">
          <stop offset="0" stopColor={color} stopOpacity="0.22" />
          <stop offset="0.75" stopColor={color} stopOpacity="0.22" />
          <stop offset="1" stopColor={color} stopOpacity={fade ? 0 : 0.22} />
        </linearGradient>
      </defs>
      {p.dep && (
        <g>
          <line x1={a} x2={a} y1={0} y2={10} stroke={color} strokeDasharray="2 2" />
          <path d={`M${a - 3} 6 L${a} 10 L${a + 3} 6`} fill="none" stroke={color} />
        </g>
      )}
      <rect x={a} y={10} width={b - a} height={LANE_H - 20} rx={4} fill={`url(#${gid})`} stroke={problem ? '#d33b4c' : color} strokeOpacity={problem ? 1 : 0.6}
        strokeDasharray={p.unknownStart ? '4 3' : undefined} />
      <text x={a + 6} y={LANE_H / 2 + 4} fontSize="11" fill="currentColor" className="fill-fg">
        {clip(`${p.startWhy} · ${p.endWhy}`, Math.max(8, Math.floor((width - a) / 6.5)))}
      </text>
      <g style={{ cursor: 'ew-resize' }} onPointerDown={(e) => onDragStart?.(e, x)}>
        <rect x={a - 5} y={6} width={10} height={LANE_H - 12} fill="transparent" />
        <rect x={a - 1.5} y={8} width={3} height={LANE_H - 16} rx={1.5} fill={color} />
        <title>Drag to start this card later; drop on another card to start after it</title>
      </g>
    </svg>
  )
}

// Charts are the run's series under the grid: completed per second and p95 per card, errors per
// second by class. A compared run's series are dashed.
export function Charts({ cards, views, ghosts, domain, width, now, hover, onHover, onRangeDrag, range, asTable, onToggleTable }) {
  const x = scaleX(domain, width)
  const series = useMemo(() => cards.map((c, i) => {
    const v = views?.[c.id]
    const secs = v?.seconds || []
    return { id: c.id, label: c.label || c.id, color: colorOf(i), secs, ghost: ghosts?.[c.label]?.seconds || null }
  }), [cards, views, ghosts])
  const classes = useMemo(() => {
    const set = new Set()
    for (const s of series) for (const x2 of s.secs) for (const k of Object.keys(x2.errors || {})) set.add(k)
    return [...set]
  }, [series])
  const H = 46
  const maxOf = (f, withGhost = true) => {
    let m = 0
    for (const s of series) {
      for (const p of s.secs) m = Math.max(m, f(p) || 0)
      if (withGhost && s.ghost) for (const p of s.ghost) m = Math.max(m, f(p) || 0)
    }
    return m || 1
  }
  const p95 = (p) => (p.p95 || histQuantile(p.lat, 0.95))
  const charts = [
    { key: 'completed', title: 'Completed /s', f: (p) => p.completed, unit: '' },
    { key: 'p95', title: 'p95 ms', f: p95, unit: 'ms' },
  ]
  const errClassColor = (k, i) => ['#d33b4c', '#a15f00', '#a21caf', '#0e7490', '#5d5a72', '#c2410c'][i % 6]
  const hoverSec = hover != null ? Math.floor(hover) : null
  const move = (e) => { const r = e.currentTarget.getBoundingClientRect(); onHover?.(x.inv(e.clientX - r.left)) }
  const line = (pts, f, max) => {
    const vis = pts.filter((p) => p.t + 0.5 >= domain[0] && p.t <= domain[1])
    const y = (p) => (H - 3 - ((f(p) || 0) / max) * (H - 8)).toFixed(1)
    // A run of one second is one value: drawn across its second rather than as a point.
    if (vis.length === 1) return `M${x(vis[0].t).toFixed(1)} ${y(vis[0])}L${x(vis[0].t + 1).toFixed(1)} ${y(vis[0])}`
    return vis.map((p, i) => `${i ? 'L' : 'M'}${x(p.t + 0.5).toFixed(1)} ${y(p)}`).join(' ')
  }
  if (asTable) return <ChartTable series={series} classes={classes} onToggle={onToggleTable} />
  return (
    <div className="space-y-1">
      {charts.map((ch) => {
        const max = maxOf(ch.f)
        const at = hoverSec != null ? series.map((s) => ({ s, v: s.secs.find((p) => p.t === hoverSec) })).filter((r) => r.v) : []
        return (
          <div key={ch.key} className="flex items-stretch">
            <div className="flex w-[300px] shrink-0 flex-col justify-center pl-3 pr-3 text-[11px]">
              <div className="flex items-baseline justify-between">
                <span className="font-medium text-fg">{ch.title}</span>
                <span className="font-mono text-muted">max {fmtN(max)}{ch.unit ? ` ${ch.unit}` : ''}</span>
              </div>
              <div className="truncate text-muted">
                {at.length ? at.map((r) => `${clip(r.s.label, 12)} ${ch.key === 'p95' ? fmtMs(ch.f(r.v)) : fmtN(ch.f(r.v))}`).join(' · ') : series.length > 1 ? series.map((s) => clip(s.label, 10)).join(' · ') : ''}
              </div>
            </div>
            <svg width={width} height={H} className="block rounded bg-bg" onPointerMove={move} onPointerLeave={() => onHover?.(null)}
              onPointerDown={(e) => onRangeDrag?.(e, x)} role="img" aria-label={`${ch.title} by card`}>
              {series.map((s) => s.ghost && <path key={`g${s.id}`} d={line(s.ghost, ch.f, max)} fill="none" stroke={s.color} strokeWidth="1.2" strokeDasharray="4 3" strokeOpacity="0.7" />)}
              {series.map((s) => <path key={s.id} d={line(s.secs, ch.f, max)} fill="none" stroke={s.color} strokeWidth="1.6" />)}
              {range && <rect x={x(range[0])} width={Math.max(1, x(range[1]) - x(range[0]))} y={0} height={H} fill="#6246ea" fillOpacity="0.08" />}
              {hover != null && <line x1={x(hover)} x2={x(hover)} y1={0} y2={H} stroke="#5d5a72" strokeOpacity="0.6" />}
              {now != null && <line x1={x(now)} x2={x(now)} y1={0} y2={H} stroke="#6246ea" strokeOpacity="0.5" />}
            </svg>
          </div>
        )
      })}
      <div className="flex items-stretch">
        <div className="flex w-[300px] shrink-0 flex-col justify-center pl-3 pr-3 text-[11px]">
          <div className="flex items-baseline justify-between">
            <span className="font-medium text-fg">Errors /s</span>
            <button type="button" onClick={onToggleTable} className="text-muted underline-offset-2 hover:underline">Show as table</button>
          </div>
          <div className="truncate text-muted">
            {classes.length ? classes.map((k, i) => <span key={k} className="mr-2"><span style={{ color: errClassColor(k, i) }}>■</span> {k}</span>) : 'no errors'}
          </div>
        </div>
        <ErrorBars series={series} classes={classes} color={errClassColor} x={x} width={width} domain={domain} H={H} hover={hover} onMove={move} onLeave={() => onHover?.(null)} onRangeDrag={onRangeDrag} />
      </div>
    </div>
  )
}

function ErrorBars({ series, classes, color, x, width, domain, H, hover, onMove, onLeave, onRangeDrag }) {
  const byT = new Map()
  for (const s of series) {
    for (const p of s.secs) {
      if (!p.errors) continue
      const row = byT.get(p.t) || {}
      for (const [k, v] of Object.entries(p.errors)) row[k] = (row[k] || 0) + v
      byT.set(p.t, row)
    }
  }
  let max = 1
  for (const row of byT.values()) max = Math.max(max, Object.values(row).reduce((a, b) => a + b, 0))
  const bw = Math.max(1, x(domain[0] + 1) - x(domain[0]) - 1)
  return (
    <svg width={width} height={H} className="block rounded bg-bg" onPointerMove={onMove} onPointerLeave={onLeave}
      onPointerDown={(e) => onRangeDrag?.(e, x)} role="img" aria-label="Errors per second by class">
      {[...byT].map(([t, row]) => {
        let y = H - 2
        return classes.map((k, i) => {
          const v = row[k] || 0
          if (!v) return null
          const h = (v / max) * (H - 6)
          y -= h
          return <rect key={`${t}${k}`} x={x(t) + 0.5} y={y} width={bw} height={h} fill={color(k, i)}><title>{`${t}–${t + 1} s: ${fmtN(v)} ${k}`}</title></rect>
        })
      })}
      {hover != null && <line x1={x(hover)} x2={x(hover)} y1={0} y2={H} stroke="#5d5a72" strokeOpacity="0.6" />}
    </svg>
  )
}

function ChartTable({ series, classes, onToggle }) {
  const ts = [...new Set(series.flatMap((s) => s.secs.map((p) => p.t)))].sort((a, b) => a - b)
  return (
    <div className="max-h-[200px] overflow-auto rounded border bg-bg">
      <div className="sticky top-0 flex justify-between border-b bg-surface px-2 py-1 text-[11px]">
        <span className="font-medium">Per second, by card</span>
        <button type="button" onClick={onToggle} className="text-muted hover:underline">Show as charts</button>
      </div>
      <table className="w-full text-[11px]">
        <thead>
          <tr className="text-left text-muted">
            <th scope="col" className="px-2 py-1">Second</th>
            {series.map((s) => <th key={s.id} scope="col" className="px-2 py-1">{s.label}: done · p95 · failed</th>)}
            {classes.length > 0 && <th scope="col" className="px-2 py-1">Errors by class</th>}
          </tr>
        </thead>
        <tbody className="font-mono">
          {ts.map((t) => {
            const errs = {}
            return (
              <tr key={t} className="border-t">
                <th scope="row" className="px-2 py-0.5 text-left font-normal">{t}–{t + 1} s</th>
                {series.map((s) => {
                  const p = s.secs.find((x) => x.t === t)
                  for (const [k, v] of Object.entries(p?.errors || {})) errs[k] = (errs[k] || 0) + v
                  return <td key={s.id} className="px-2 py-0.5">{p ? `${fmtN(p.completed)} · ${fmtMs(p.p95 || histQuantile(p.lat, 0.95))} · ${fmtN(p.failed)}` : '—'}</td>
                })}
                {classes.length > 0 && <td className="px-2 py-0.5">{Object.entries(errs).map(([k, v]) => `${k} ${v}`).join(', ') || '—'}</td>}
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}
