import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { num, clock } from '../lib/mdApi.js'

// MdChart draws time series on a canvas: lines with the band between each bucket's lowest
// and highest sample, spans marked behind them, a crosshair shared with every other chart
// on the page, and a drag that zooms all of them.
//
// A canvas, not SVG: a page of thirty charts of six hundred buckets with a band each is a
// hundred thousand path segments, redrawn on every mouse move for the crosshair.

// createBus is the page's shared hover: one chart publishes the time under the pointer
// and all of them draw it, without React re-rendering any of them.
export function createBus() {
  const subs = new Set()
  let last = null
  return {
    emit: (t) => { last = t; subs.forEach((f) => f(t)) },
    on: (f) => { subs.add(f); return () => subs.delete(f) },
    get: () => last,
  }
}

const css = (name, fallback) => {
  const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim()
  return v || fallback
}

function niceMax(v) {
  if (!(v > 0)) return 1
  const p = 10 ** Math.floor(Math.log10(v))
  const m = v / p
  return (m <= 1 ? 1 : m <= 2 ? 2 : m <= 2.5 ? 2.5 : m <= 5 ? 5 : 10) * p
}

// timeTicks picks round instants for the x axis.
function timeTicks(from, to, want) {
  const steps = [1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 14400, 21600, 43200, 86400, 172800, 604800]
  const span = to - from
  const step = steps.find((s) => span / s <= want) || steps[steps.length - 1]
  const out = []
  for (let t = Math.ceil(from / step) * step; t <= to; t += step) out.push(t)
  return { ticks: out, step }
}

export const LEVEL_COLOR = { crit: '--danger', warn: '--warning', info: '--info' }

export default function MdChart({
  t, series, unit = '', height = 132, from, to, marks = [], events = [], bus, onZoom, onPick, zero = true, compact = false,
}) {
  const wrap = useRef(null)
  const canvas = useRef(null)
  const [width, setWidth] = useState(0)
  const [tip, setTip] = useState(null)
  const drag = useRef(null)
  const hover = useRef(null)
  const geom = useRef(null)
  const [hidden, setHidden] = useState({})

  useLayoutEffect(() => {
    const el = wrap.current
    if (!el) return undefined
    const ro = new ResizeObserver(() => setWidth(el.clientWidth))
    ro.observe(el)
    setWidth(el.clientWidth)
    return () => ro.disconnect()
  }, [])

  const draw = () => {
    const cv = canvas.current
    if (!cv || !width) return
    const dpr = window.devicePixelRatio || 1
    const W = width
    const H = height
    if (cv.width !== Math.round(W * dpr) || cv.height !== Math.round(H * dpr)) {
      cv.width = Math.round(W * dpr)
      cv.height = Math.round(H * dpr)
    }
    const g = cv.getContext('2d')
    g.setTransform(dpr, 0, 0, dpr, 0, 0)
    g.clearRect(0, 0, W, H)
    const fg = css('--fg', '#ddd')
    const muted = css('--muted', '#888')
    const grid = css('--grid', css('--border', '#333'))
    const padL = compact ? 4 : 52
    const padR = 6
    const padT = 6
    const padB = compact ? 4 : 18
    const x0 = padL
    const x1 = W - padR
    const y0 = H - padB
    const y1 = padT
    const f = from ?? (t?.[0] ?? 0)
    const e = to ?? (t?.[t.length - 1] ?? 1)
    const X = (tt) => x0 + ((tt - f) / Math.max(1e-9, e - f)) * (x1 - x0)
    // Scale: across what is shown, bands included.
    let lo = Infinity
    let hi = -Infinity
    const shown = series.filter((s, i) => !hidden[i] && s.v)
    for (const s of shown) {
      const top = s.hi || s.v
      const bot = s.lo || s.v
      for (let i = 0; i < s.v.length; i++) {
        const a = top[i] ?? s.v[i]
        const b = bot[i] ?? s.v[i]
        if (a != null && a > hi) hi = a
        if (b != null && b < lo) lo = b
        if (s.v[i] != null) { if (s.v[i] > hi) hi = s.v[i]; if (s.v[i] < lo) lo = s.v[i] }
      }
    }
    if (!Number.isFinite(lo)) { lo = 0; hi = 1 }
    if (zero && lo > 0) lo = 0
    if (hi === lo) hi = lo + (Math.abs(lo) || 1)
    const top = lo >= 0 ? niceMax(hi) : hi + (hi - lo) * 0.05
    const bottom = lo >= 0 ? (zero ? 0 : lo) : lo - (hi - lo) * 0.05
    const Y = (v) => y0 - ((v - bottom) / (top - bottom)) * (y0 - y1)
    geom.current = { x0, x1, y0, y1, f, e, X }

    // Marked spans, behind everything.
    for (const m of marks) {
      const a = Math.max(x0, X(m.from))
      const b = Math.min(x1, X(m.to))
      if (b <= x0 || a >= x1) continue
      g.fillStyle = css(LEVEL_COLOR[m.level] || '--info', '#888')
      g.globalAlpha = 0.13
      g.fillRect(a, y1, Math.max(2, b - a), y0 - y1)
      g.globalAlpha = 0.55
      g.fillRect(a, y1, 1, y0 - y1)
      g.fillRect(Math.max(a, b - 1), y1, 1, y0 - y1)
      g.globalAlpha = 1
    }
    // Grid and axis.
    g.font = '10px var(--ui-mono, ui-monospace, monospace)'
    g.textBaseline = 'middle'
    g.lineWidth = 1
    if (!compact) {
      for (let i = 0; i <= 3; i++) {
        const v = bottom + ((top - bottom) * i) / 3
        const y = Math.round(Y(v)) + 0.5
        g.strokeStyle = grid
        g.globalAlpha = 0.5
        g.beginPath(); g.moveTo(x0, y); g.lineTo(x1, y); g.stroke()
        g.globalAlpha = 1
        g.fillStyle = muted
        g.textAlign = 'right'
        g.fillText(num(v, unit), x0 - 5, y)
      }
      const { ticks } = timeTicks(f, e, Math.max(2, Math.floor((x1 - x0) / 90)))
      g.textAlign = 'center'
      g.textBaseline = 'top'
      for (const tk of ticks) {
        const x = X(tk)
        if (x < x0 + 18 || x > x1 - 18) continue
        g.fillStyle = muted
        g.fillText(clock(tk), x, y0 + 4)
        g.strokeStyle = grid
        g.globalAlpha = 0.35
        g.beginPath(); g.moveTo(Math.round(x) + 0.5, y1); g.lineTo(Math.round(x) + 0.5, y0); g.stroke()
        g.globalAlpha = 1
      }
    }
    // Series.
    g.save()
    g.beginPath(); g.rect(x0, y1 - 1, x1 - x0, y0 - y1 + 2); g.clip()
    series.forEach((s, si) => {
      if (hidden[si] || !s.v || !t) return
      const color = s.color
      if (s.lo && s.hi) {
        g.fillStyle = color
        g.globalAlpha = 0.16
        let open = false
        let startI = 0
        const flush = (endI) => {
          if (!open) return
          for (let i = endI; i >= startI; i--) g.lineTo(X(t[i]), Y(s.lo[i]))
          g.closePath(); g.fill()
          open = false
        }
        for (let i = 0; i < t.length; i++) {
          if (s.hi[i] == null || s.lo[i] == null) { flush(i - 1); continue }
          if (!open) { g.beginPath(); g.moveTo(X(t[i]), Y(s.hi[i])); open = true; startI = i } else g.lineTo(X(t[i]), Y(s.hi[i]))
        }
        flush(t.length - 1)
        g.globalAlpha = 1
      }
      g.strokeStyle = color
      g.lineWidth = 1.4
      g.setLineDash(s.dashed ? [4, 3] : [])
      g.beginPath()
      let pen = false
      let lone = -1
      for (let i = 0; i < t.length; i++) {
        const v = s.v[i]
        if (v == null) { if (lone >= 0) { g.rect(X(t[lone]) - 1, Y(s.v[lone]) - 1, 2, 2) } pen = false; lone = -1; continue }
        const x = X(t[i])
        const y = Y(v)
        if (!pen) { g.moveTo(x, y); pen = true; lone = i } else { g.lineTo(x, y); lone = -1 }
      }
      if (lone >= 0) g.rect(X(t[lone]) - 1, Y(s.v[lone]) - 1, 2, 2)
      g.stroke()
      g.setLineDash([])
    })
    g.restore()
    // Events: a tick at the top.
    for (const ev of events) {
      const x = X(ev.t)
      if (x < x0 || x > x1) continue
      g.fillStyle = css(LEVEL_COLOR[ev.level] || '--info', '#888')
      g.beginPath(); g.moveTo(x - 3, y1); g.lineTo(x + 3, y1); g.lineTo(x, y1 + 5); g.closePath(); g.fill()
    }
    // Crosshair and drag.
    const ht = hover.current
    if (ht != null && ht >= f && ht <= e) {
      const x = Math.round(X(ht)) + 0.5
      g.strokeStyle = fg
      g.globalAlpha = 0.45
      g.beginPath(); g.moveTo(x, y1); g.lineTo(x, y0); g.stroke()
      g.globalAlpha = 1
    }
    if (drag.current && drag.current.b != null) {
      const a = Math.min(drag.current.a, drag.current.b)
      const b = Math.max(drag.current.a, drag.current.b)
      g.fillStyle = css('--primary', '#88f')
      g.globalAlpha = 0.18
      g.fillRect(a, y1, b - a, y0 - y1)
      g.globalAlpha = 1
    }
  }

  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(draw)

  useEffect(() => {
    if (!bus) return undefined
    return bus.on((tt) => { hover.current = tt; draw() })
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bus, t, series, width, hidden, from, to])

  const timeAt = (clientX) => {
    const gm = geom.current
    if (!gm) return null
    const r = canvas.current.getBoundingClientRect()
    const x = Math.min(gm.x1, Math.max(gm.x0, clientX - r.left))
    return { x, t: gm.f + ((x - gm.x0) / (gm.x1 - gm.x0)) * (gm.e - gm.f) }
  }
  const nearest = (tt) => {
    if (!t?.length) return -1
    let lo = 0
    let hi = t.length - 1
    while (hi - lo > 1) { const m = (lo + hi) >> 1; if (t[m] < tt) lo = m; else hi = m }
    return Math.abs(t[lo] - tt) <= Math.abs(t[hi] - tt) ? lo : hi
  }
  const move = (ev) => {
    const p = timeAt(ev.clientX)
    if (!p) return
    if (drag.current) { drag.current.b = p.x; draw(); return }
    hover.current = p.t
    if (bus) bus.emit(p.t); else draw()
    const i = nearest(p.t)
    if (i >= 0) {
      setTip({ x: p.x, i, rows: series.map((s, si) => ({ label: s.label, color: s.color, v: s.v?.[i], lo: s.lo?.[i], hi: s.hi?.[i], off: !!hidden[si] })).filter((r) => !r.off) })
    }
  }
  const leave = () => { setTip(null); if (!drag.current) { hover.current = null; if (bus) bus.emit(null); else draw() } }
  const down = (ev) => {
    if (ev.button !== 0) return
    const p = timeAt(ev.clientX)
    if (p) drag.current = { a: p.x, b: null, t: p.t }
  }
  const up = (ev) => {
    const d = drag.current
    drag.current = null
    if (!d) return
    const p = timeAt(ev.clientX)
    if (p && d.b != null && Math.abs(p.x - d.a) > 6) {
      if (onZoom) onZoom(Math.min(d.t, p.t), Math.max(d.t, p.t))
    } else if (p && onPick) onPick(p.t)
    draw()
  }

  const many = series.length > 1
  return (
    <div ref={wrap} className="relative select-none">
      <canvas
        ref={canvas} style={{ width: '100%', height, display: 'block', cursor: onZoom ? 'crosshair' : 'default' }}
        onMouseMove={move} onMouseLeave={leave} onMouseDown={down} onMouseUp={up}
        onDoubleClick={() => onZoom && onZoom(null, null)}
      />
      {tip && !compact && tip.rows.length > 0 && (
        <div
          className="pointer-events-none absolute z-20 rounded-md border bg-surface px-2 py-1.5 text-[11px] shadow-lg"
          style={{ top: 4, ...(tip.x > width / 2 ? { right: width - tip.x + 10 } : { left: tip.x + 10 }) }}
        >
          <div className="mb-0.5 font-mono text-muted">{clock(t[tip.i])}</div>
          {tip.rows.map((r) => (
            <div key={r.label} className="flex items-center gap-1.5 whitespace-nowrap">
              <span className="inline-block h-2 w-2 rounded-sm" style={{ background: r.color }} />
              <span className="text-muted">{r.label}</span>
              <span className="ml-auto pl-3 font-mono text-fg">{num(r.v, unit)}</span>
              {r.lo != null && r.hi != null && r.lo !== r.hi && (
                <span className="font-mono text-muted">({num(r.lo, unit)} – {num(r.hi, unit)})</span>
              )}
            </div>
          ))}
        </div>
      )}
      {many && !compact && (
        <div className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 pl-[52px] text-[11px]">
          {series.map((s, i) => (
            <button
              key={s.label + i} type="button"
              className={`inline-flex items-center gap-1 ${hidden[i] ? 'opacity-40' : ''} ${s.v ? '' : 'line-through opacity-40'}`}
              title={s.err || (hidden[i] ? 'Show' : 'Hide; alt-click to show only this one')}
              onClick={(ev) => setHidden((h) => {
                if (ev.altKey) { const only = {}; series.forEach((_, k) => { if (k !== i) only[k] = true }); return h[i] === undefined && Object.keys(h).length === series.length - 1 ? {} : only }
                return { ...h, [i]: !h[i] }
              })}
            >
              <span className="inline-block h-2 w-2 rounded-sm" style={{ background: s.color }} />
              <span className="text-muted">{s.label}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  )
}
