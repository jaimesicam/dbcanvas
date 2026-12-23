import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { useTimeZone, timeHover } from '../../lib/time.js'
import { textOf, clockOf, cutMatches, estimate, tops, rowAt, visibleRange, LEVEL_WORD, LEVEL_TEXT, LINE_H, ROW_PAD } from '../../lib/k8sLogs.js'

// LogRows draws a long list of lines, only the ones in view. Wrapped lines have whatever height
// they have: each is estimated from its length until it has been drawn, then measured, and the
// row the reader is looking at stays where it is while the ones above it change.
//
//   rows, json, wrap, find       what is drawn, and the search that lights it
//   names, colours               of the sources; no names draws no source column (one container)
//   sel, onSelect                the picked row's id
//   stick, onStick(bool)         keep to the newest line; scrolling up lets go, the end takes hold
//   jump { id, n, top }          bring a row to the middle, or to the top; a new n does it again
//   onTop, onEnd                 the reader is near an end: load more
//   viewRef                      set to () → the moment of the row at the top of the view

const COLS = { full: 'grid-cols-[3px_5.5rem_9.5rem_minmax(0,1fr)]', one: 'grid-cols-[3px_5.5rem_minmax(0,1fr)]' }
const FIXED = { full: 3 + 88 + 152 + 3 * 8 + 12, one: 3 + 88 + 2 * 8 + 12 }

const Lit = ({ text, find, current }) => cutMatches(text, find).map((p, i) => (p.hit
  ? <mark key={i} className={`rounded-sm ${current ? 'bg-warning text-bg' : 'bg-warning/35 text-fg'}`}>{p.text}</mark> : p.text))

const Row = memo(function Row({ row, i, json, wrap, find, name, colour, full, on, current, onSelect }) {
  const level = LEVEL_WORD[row.level]
  const marker = row.kind === 'change' ? 'bg-surface2/70 font-semibold' : row.kind === 'event' ? 'bg-warning/[0.06]' : ''
  return (
    <div data-row={i} role="option" aria-selected={on} id={`log-${row.id}`}
      onClick={() => { if (!String(getSelection?.() || '')) onSelect?.(row, i) }}
      className={`grid cursor-pointer gap-x-2 border-b border-border/50 pr-3 font-mono text-[11px] leading-[18px] ${full ? COLS.full : COLS.one} ${on ? 'bg-primary/15' : `${marker} hover:bg-surface2`} ${current ? 'outline outline-1 -outline-offset-1 outline-warning' : ''}`}
      style={wrap ? { paddingBlock: 2 } : { height: LINE_H + ROW_PAD, paddingBlock: 2 }}>
      <span className="-my-0.5" style={{ background: colour }} />
      <span className="text-muted" title={row.approx ? 'This line has no time of its own' : timeHover(row.t)}>{row.approx ? <span className="opacity-60">{clockOf(row.t)}</span> : clockOf(row.t)}</span>
      {full && <span className="truncate font-sans font-semibold" style={{ color: `color-mix(in srgb, ${colour} 62%, var(--fg))` }} title={name}>{name}</span>}
      <span className={`${wrap ? 'whitespace-pre-wrap [overflow-wrap:anywhere]' : 'whitespace-pre'} ${LEVEL_TEXT[row.level] || 'text-fg'}`}>
        {level && <span className="mr-1.5 font-sans font-semibold">{level}</span>}
        <Lit text={textOf(row, json)} find={find} current={current} />
      </span>
    </div>
  )
})

export default function LogRows({ rows, json = true, wrap = true, find = null, names = null, colours = {}, sel = '', currentId = '', onSelect,
  stick = false, onStick, jump = null, onTop, onEnd, viewRef, empty = 'No lines.', label = 'Log lines' }) {
  useTimeZone()
  const box = useRef(null)
  const inner = useRef(null)
  const gauge = useRef(null)
  const [size, setSize] = useState({ w: 0, h: 0, cw: 6.6 })
  const [y, setY] = useState(0)
  const [ver, setVer] = useState(0)
  const known = useRef(new Map())   // row id → height: an estimate, then the measured one
  const anchor = useRef(null)       // { id, off }: the row at the top of the view, and how far into it
  const lastY = useRef(0)
  const full = !!names

  useLayoutEffect(() => {
    const el = box.current
    const read = () => setSize((s) => {
      const cw = gauge.current?.getBoundingClientRect().width / 20 || 6.6
      return s.w === el.clientWidth && s.h === el.clientHeight && s.cw === cw ? s : { w: el.clientWidth, h: el.clientHeight, cw }
    })
    read()
    const ro = new ResizeObserver(read)
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const cols = Math.floor((size.w - (full ? FIXED.full : FIXED.one)) / size.cw)
  // A height at another width or in the other reading is no use.
  const shape = `${cols} ${wrap} ${json}`
  const shaped = useRef(shape)
  if (shaped.current !== shape || known.current.size > rows.length * 2 + 20000) { shaped.current = shape; known.current = new Map() }
  const heights = useMemo(() => {
    const h = new Float64Array(rows.length)
    if (!wrap) return h.fill(LINE_H + ROW_PAD)
    const m = known.current
    for (let i = 0; i < rows.length; i++) {
      let v = m.get(rows[i].id)
      if (v === undefined) { v = estimate(textOf(rows[i], json), cols, true); m.set(rows[i].id, v) }
      h[i] = v
    }
    return h
  }, [rows, wrap, json, cols])

  const top = useMemo(() => tops(heights), [heights, ver]) // eslint-disable-line react-hooks/exhaustive-deps
  const total = top[rows.length] || 0
  const [from, to] = visibleRange(top, y, size.h || 600)
  const wide = useMemo(() => (wrap ? 0 : rows.reduce((n, r) => Math.max(n, textOf(r, json).length), 0)), [rows, wrap, json])

  const moveTo = (v) => {
    const el = box.current
    if (Math.abs(el.scrollTop - v) > 0.5) el.scrollTop = v
    lastY.current = el.scrollTop
    if (el.scrollTop !== y) setY(el.scrollTop)
  }
  const hold = (el) => {
    const i = rowAt(top, el.scrollTop)
    anchor.current = rows[i] ? { id: rows[i].id, i, off: el.scrollTop - top[i] } : null
  }

  useEffect(() => {
    if (viewRef) viewRef.current = () => rows[rowAt(top, lastY.current)]?.t || null
  })

  // Measure what was drawn, then put the view back where the reader had it.
  useLayoutEffect(() => {
    let changed = false
    if (wrap) {
      for (const el of inner.current.children) {
        const i = Number(el.dataset.row)
        const h = el.offsetHeight
        if (!rows[i] || !h) continue
        known.current.set(rows[i].id, h)
        if (Math.abs(heights[i] - h) > 0.5) { heights[i] = h; changed = true }
      }
    }
    if (changed) { setVer((v) => v + 1); return }
    const el = box.current
    if (stick) { moveTo(Math.max(0, total - el.clientHeight)); return }
    const a = anchor.current
    if (!a) return
    const i = rows[a.i]?.id === a.id ? a.i : rows.findIndex((r) => r.id === a.id)
    if (i < 0) { hold(el); return }
    a.i = i
    moveTo(Math.max(0, Math.min(top[i] + a.off, total - el.clientHeight)))
  }) // every draw: what is on screen may have changed height

  useLayoutEffect(() => {
    if (!jump?.id) return
    const i = rows.findIndex((r) => r.id === jump.id)
    if (i < 0) return
    anchor.current = { id: jump.id, i, off: jump.top ? 0 : -Math.round((box.current.clientHeight - heights[i]) / 2.5) }
    setVer((v) => v + 1)
  }, [jump?.id, jump?.n]) // eslint-disable-line react-hooks/exhaustive-deps

  // A list shorter than the view cannot be scrolled, so it asks for more by itself.
  useEffect(() => {
    if (size.h && total < size.h && rows.length) onTop?.()
  }, [total, size.h, rows]) // eslint-disable-line react-hooks/exhaustive-deps

  const onScroll = (e) => {
    const el = e.currentTarget
    const now = el.scrollTop
    const up = now < lastY.current - 1
    const moved = Math.abs(now - lastY.current) > 1
    lastY.current = now
    setY(now)
    if (!moved) return
    const end = el.scrollHeight - now - el.clientHeight
    if (stick && up && end > LINE_H) onStick?.(false)
    else if (!stick && !up && end < 4) onStick?.(true)
    hold(el)
    if (up && now < 400) onTop?.()
    if (!up && end < 400) onEnd?.()
  }

  const onKeyDown = (e) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key]
    if (e.metaKey || e.ctrlKey || e.altKey) return
    if (e.key === 'Home' || e.key === 'End') {
      e.preventDefault(); e.stopPropagation()
      if (e.key === 'End') box.current.scrollTop = box.current.scrollHeight
      else box.current.scrollTop = 0
      return
    }
    if (!step || !onSelect || !rows.length) return
    e.preventDefault()
    e.stopPropagation()
    const at = rows.findIndex((r) => r.id === sel)
    const i = at < 0 ? rowAt(top, y) : Math.max(0, Math.min(rows.length - 1, at + step))
    onSelect(rows[i], i)
    const el = box.current
    if (top[i] < el.scrollTop) el.scrollTop = top[i]
    else if (top[i + 1] > el.scrollTop + el.clientHeight) el.scrollTop = top[i + 1] - el.clientHeight
  }

  return (
    <div ref={box} onScroll={onScroll} onKeyDown={onKeyDown} tabIndex={0} role="listbox" aria-label={label}
      aria-activedescendant={sel && rows.length ? `log-${sel}` : undefined}
      className="relative min-h-0 flex-1 overflow-auto overscroll-contain bg-bg outline-none [overflow-anchor:none] focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary/40">
      <span ref={gauge} aria-hidden="true" className="pointer-events-none invisible absolute font-mono text-[11px]">{'0'.repeat(20)}</span>
      {rows.length === 0 && <div className="p-4 text-xs text-muted">{empty}</div>}
      <div style={{ height: total, minWidth: '100%', width: wrap ? '100%' : (full ? FIXED.full : FIXED.one) + (wide + 9) * size.cw, position: 'relative' }}>
        <div ref={inner} style={{ position: 'absolute', top: top[from] || 0, left: 0, right: 0 }}>
          {rows.slice(from, to).map((r, k) => (
            <Row key={r.id} row={r} i={from + k} json={json} wrap={wrap} find={find} full={full} name={names?.[r.src] || r.src} colour={colours[r.src] || 'var(--muted)'}
              on={r.id === sel} current={r.id === currentId} onSelect={onSelect} />
          ))}
        </div>
      </div>
    </div>
  )
}
