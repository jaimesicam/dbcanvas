import { memo, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { LINE, PAGE, count, keepPage, n0, pageKey, pageOf, pagesFor, pieces, topFor } from '../../lib/opsFind.js'
import { windowOf } from '../../lib/opdFind.js'

// FileLines draws a file, or a part of one, by the lines in view. Its pages are fetched as they come into
// view, so a log of a hundred thousand lines opens at any line as fast as at its first.
//
//   ctx, path
//   first, last   the lines it shows, the file's own numbers
//   at            { line, n }: the line to show and mark. A new n shows it again
//   words         marked where they stand
//   onLine(n)     the line that is marked now

const TONE = { bad: ['bg-danger', 'An error'], warn: ['bg-warning', 'A warning'] }

export function useLines(ctx, path, need) {
  const [, draw] = useState(0)
  const [error, setError] = useState('')
  const going = useRef(new Set())
  const alive = useRef(true)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  const ask = need.filter((p) => !pageOf(pageKey(ctx.src, path, p)))
  useEffect(() => {
    for (const p of ask) {
      const k = pageKey(ctx.src, path, p)
      if (going.current.has(k)) continue
      going.current.add(k)
      ctx.api.get('file', { path, from: p * PAGE + 1, n: PAGE })
        .then((r) => { keepPage(k, new Map(r.rows.map((x) => [x.n, x]))); if (alive.current) { setError(''); draw((n) => n + 1) } })
        .catch((e) => { if (alive.current) setError(e.message) })
        .finally(() => going.current.delete(k))
    }
  }, [ctx.src, path, ask.join()]) // eslint-disable-line react-hooks/exhaustive-deps
  return { row: (n) => pageOf(pageKey(ctx.src, path, Math.floor((n - 1) / PAGE)))?.get(n), error, again: () => { setError(''); draw((n) => n + 1); going.current.clear() } }
}

export const Words = ({ text, words }) => pieces(text, words).map((p, i) => (p.hit ? <mark key={i} className="rounded-sm bg-warning/30 text-fg">{p.t}</mark> : p.t))

const Row = memo(function Row({ n, row, on, words, digits, onPick }) {
  const [dot, what] = TONE[row?.tone] || []
  return (
    <div className={`flex ${on ? 'bg-primary/12' : 'hover:bg-surface2/50'}`} style={{ height: LINE }} aria-current={on ? 'true' : undefined}>
      <button type="button" tabIndex={on ? 0 : -1} data-line={n} onClick={(e) => onPick(n, e.shiftKey)} title={what ? `${what}: ${row.said}` : 'Mark this line'} aria-label={`Line ${n}${what ? `, ${what.toLowerCase()}: ${row.said}` : ''}`}
        className={`sticky left-0 z-10 flex shrink-0 select-none items-center justify-end gap-1.5 border-r pr-2 tabular-nums focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary ${on ? 'bg-[color-mix(in_srgb,var(--primary)_16%,var(--surface))] font-semibold text-fg' : 'bg-surface text-muted hover:text-fg'}`} style={{ width: `calc(${digits}ch + 28px)` }}>
        {dot && <span aria-hidden="true" className={`h-1.5 w-1.5 rounded-full ${dot}`} />}{n}
      </button>
      <span className="whitespace-pre pl-2.5 pr-4 text-fg">{row ? <Words text={row.t} words={words} /> : <span className="text-muted">…</span>}{row?.cut > 0 && <span className="text-muted"> and more: {n0(row.cut)} characters in all</span>}</span>
    </div>
  )
})

export default function FileLines({ ctx, path, first = 1, last, wide = 200, at, words, onLine, label, range, setRange }) {
  const total = Math.max(0, last - first + 1)
  const box = useRef(null)
  const [view, setView] = useState(() => ({ top: at?.line ? topFor(at.line, first, -1e9, 500, total) : 0, height: 500 }))
  const [mark, setMark] = useState(at?.line || 0)
  const focus = useRef(0)
  const { from, to } = windowOf(total, view.top, view.height, LINE, 12)
  const { row, error, again } = useLines(ctx, path, total ? pagesFor(first + from, first + Math.max(from, to - 1), last) : [])

  const measure = useCallback(() => { const el = box.current; if (el) setView((v) => (v.top === el.scrollTop && v.height === el.clientHeight ? v : { top: el.scrollTop, height: el.clientHeight || v.height })) }, [])
  useLayoutEffect(() => {
    const el = box.current
    if (!el) return undefined
    measure()
    const o = new ResizeObserver(measure)
    o.observe(el)
    return () => o.disconnect()
  }, [measure])
  const show = useCallback((n) => {
    const el = box.current
    if (!el || !n) return
    el.scrollTop = topFor(n, first, el.scrollTop, el.clientHeight, total)
    measure()
  }, [first, total, measure])
  useLayoutEffect(() => { if (at?.line) { const n = Math.max(first, Math.min(last, at.line)); setMark(n); show(n) } }, [at?.line, at?.n, path, first, last]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { onLine?.(mark) }, [mark]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { // the line may be drawn only after the scroll
    if (!focus.current) return
    const b = box.current?.querySelector(`[data-line="${focus.current}"]`)
    if (b) { focus.current = 0; b.focus({ preventScroll: true }) }
  })

  const pick = useCallback((n, more) => { setRange?.((r) => (more ? [Math.min(r?.[2] || n, n), Math.max(r?.[2] || n, n), r?.[2] || n] : [n, n, n])); setMark(n) }, [setRange])
  const onKey = (e) => {
    const page = Math.max(1, Math.floor(view.height / LINE) - 2)
    const by = { ArrowDown: 1, ArrowUp: -1, PageDown: page, PageUp: -page, Home: -1e9, End: 1e9 }[e.key]
    if (!by || e.altKey || e.metaKey || e.ctrlKey) return
    e.preventDefault()
    const n = Math.max(first, Math.min(last, (mark || first + Math.floor(view.top / LINE)) + by))
    focus.current = n
    pick(n, e.shiftKey)
    show(n)
  }
  const digits = String(last).length
  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      <div ref={box} tabIndex={0} role="group" aria-label={label || `${path}, ${count(total, 'line')}. Arrow keys move the marked line, with Shift they take more lines.`} onScroll={measure} onKeyDown={onKey}
        className="min-h-0 flex-1 overflow-auto font-mono text-[11px] outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-primary/40" style={{ lineHeight: `${LINE}px`, tabSize: 4 }}>
        <div className="relative min-w-full" style={{ height: total * LINE, width: `calc(${Math.min(wide, 3100) + digits + 6}ch + 40px)` }}>
          <div style={{ transform: `translateY(${from * LINE}px)` }}>
            {Array.from({ length: Math.max(0, to - from) }, (_, i) => {
              const n = first + from + i
              return <Row key={n} n={n} row={row(n)} on={n === mark || (range && n >= range[0] && n <= range[1])} words={words} digits={digits} onPick={pick} />
            })}
          </div>
        </div>
      </div>
      {error && <p role="alert" className="absolute inset-x-3 bottom-3 flex items-center gap-2 rounded-lg border border-danger/40 bg-surface px-3 py-2 text-xs"><Icon.StatusCrit size={14} aria-hidden="true" className="text-danger" /><span className="flex-1">{error}</span><button type="button" className="font-medium text-primary hover:underline" onClick={again}>Try again</button></p>}
    </div>
  )
}
