import { useEffect, useRef, useState } from 'react'

// Minimap: the whole board at a glance, when it is larger than what is seen of it. It measures the
// cards where they are, so one serves a board that scrolls and one that is dragged and zoomed.
//   box, content   refs: the window onto the board, and the board
//   version        anything that moves cards; a change measures again
//   gutter         a column of its own at the right edge, as tall as the window; without it, a corner
//   onGo(x, y)     brings a point of the board to the middle
const W = 116
const H = 88
const GUTTER = 32
const FILL = { bad: 'var(--danger)', warn: 'var(--warning)', gone: 'var(--muted)', done: 'var(--muted)', ok: 'var(--success)' }

// fits says whether the board can be seen whole, give or take a margin.
export const mapNeeded = (m) => !!m && (m.w * m.z > m.vw + 24 || m.h * m.z > m.vh + 24)

export default function Minimap({ box, content, version, right = 0, gutter, onGo }) {
  const [map, setMap] = useState(null)
  const held = useRef(false)
  useEffect(() => {
    let frame = 0
    const measure = () => {
      frame = 0
      const b = box.current?.getBoundingClientRect()
      const el = content.current
      if (!b || !el?.offsetWidth) { setMap(null); return }
      const c = el.getBoundingClientRect()
      const z = c.width / el.offsetWidth || 1
      const cards = [...el.querySelectorAll('[data-k8s-card]')].slice(0, 1500).map((n) => {
        const r = n.getBoundingClientRect()
        return { x: (r.left - c.left) / z, y: (r.top - c.top) / z, w: r.width / z, h: r.height / z, tone: n.dataset.tone }
      })
      setMap({ cards, z, w: el.offsetWidth, h: el.offsetHeight, x: (b.left - c.left) / z, y: (b.top - c.top) / z, vw: b.width, vh: b.height })
    }
    const later = () => { if (!frame) frame = requestAnimationFrame(measure) }
    later()
    const ro = new ResizeObserver(later)
    if (box.current) { ro.observe(box.current); box.current.addEventListener('scroll', later, { passive: true }) }
    if (content.current) ro.observe(content.current)
    const at = box.current
    return () => { cancelAnimationFrame(frame); ro.disconnect(); at?.removeEventListener('scroll', later) }
  }, version) // eslint-disable-line react-hooks/exhaustive-deps

  if (!mapNeeded(map) || !map.cards.length) return null
  // In the gutter each direction has its own scale: a board there is far taller than wide.
  const k = gutter ? GUTTER / map.w : Math.min(W / map.w, H / map.h)
  const ky = gutter ? Math.min(k * 2.5, (map.vh - 8) / map.h) : k
  const go = (e) => { const r = e.currentTarget.getBoundingClientRect(); onGo((e.clientX - r.left) / k, (e.clientY - r.top) / ky) }
  return (
    <div className={`pointer-events-none absolute z-10 ${gutter ? 'right-3 top-1' : 'bottom-3'}`} style={gutter ? undefined : { right: right + 16 }}>
      <svg role="img" aria-label="Map of the board. Click or drag to go there." width={Math.max(24, map.w * k)} height={Math.max(24, map.h * ky)}
        className={`pointer-events-auto cursor-pointer rounded-lg border bg-surface/90 ${gutter ? '' : 'opacity-80 shadow-md hover:opacity-100'}`}
        onPointerDown={(e) => { e.stopPropagation(); held.current = true; e.currentTarget.setPointerCapture(e.pointerId); go(e) }}
        onPointerMove={(e) => { if (held.current) go(e) }} onPointerUp={() => { held.current = false }}>
        {map.cards.map((c, i) => <rect key={i} x={c.x * k} y={c.y * ky} width={Math.max(1.5, c.w * k)} height={Math.max(1.5, c.h * ky)} rx="0.5" fill={FILL[c.tone] || FILL.done} opacity={c.tone === 'ok' ? 0.45 : c.tone === 'bad' || c.tone === 'warn' ? 1 : 0.35} />)}
        <rect x={Math.max(0.5, map.x * k)} y={Math.max(0.5, map.y * ky)} width={Math.min(map.w * k - 1, (map.vw / map.z) * k)} height={Math.min(map.h * ky - 1, (map.vh / map.z) * ky)} fill="none" stroke="var(--primary)" strokeWidth="1.5" rx="2" />
      </svg>
    </div>
  )
}
