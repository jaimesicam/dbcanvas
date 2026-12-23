import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Button, inputCls } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { fmtTime, fmtShort, useTimeZone } from '../../lib/time.js'
import { k8sTimeApi } from '../../lib/k8sApi.js'
import { encodeLink } from '../../lib/k8sBoard.js'
import {
  SPEEDS, clock, columnsOf, count, entryText, foldText, gapsOf, isChange, lasting, lowerBound, markTone, momentOf, sizeText, summaryColumns, ticksOf, zoneText,
} from '../../lib/k8sTime.js'
import { announce } from './useBoard.js'
import { MARK_FILL, Popover, Problem, SendToCase, changes, useWidth } from './timeParts.jsx'

// Strip: the recorder strip under every view. Props: { ctx }.
//
// One mark per change over the window, tall for what was created or deleted. The marks are
// gathered into columns of a few pixels, so twenty thousand changes draw as fast as twenty.
// A press or a drag moves the board to that moment; Shift and a drag zooms to a stretch.

const COL = 4 // px a column takes
const SPANS = [[600e3, '10 min'], [1800e3, '30 min'], [7200e3, '2 h'], [0, 'All']]
const MIN_SPAN = 20e3
const FOLDED = 'dbcanvas.k8s.strip.folded'

const isRec = (src) => String(src || '').startsWith('rec:')
const inWindow = (t, w) => t >= w.from && t <= w.to

export default function Strip({ ctx }) {
  if (!ctx?.src) return null
  // A capture is one moment: there is no time to show.
  if (/^(dump|upload):/.test(ctx.src)) return null
  return <Recorder key={ctx.src} ctx={ctx} />
}

function useSummary(ctx, w) {
  const [sum, setSum] = useState(null)
  const seq = ctx.entries?.length ? ctx.entries[ctx.entries.length - 1].seq : 0
  const last = useRef(0)
  // The window moves with the clock; reading it again is worth it once it has moved a twentieth.
  const step = Math.max(5000, (w.to - w.from) / 20)
  const key = `${Math.round(w.from / step)} ${Math.round(w.to / step)}`
  useEffect(() => {
    let over = false
    const id = setTimeout(() => {
      last.current = Date.now()
      k8sTimeApi.summary(ctx.src, { from: Math.floor(w.from), to: Math.ceil(w.to), n: 480 }).then((r) => { if (!over && r) setSum(r) }).catch(() => {})
    }, Math.max(300, 3000 - (Date.now() - last.current)))
    return () => { over = true; clearTimeout(id) }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ctx.src, seq, key])
  return sum
}

// useTick draws again as the clock moves, while anybody looks.
function useTick(ms, on) {
  const [, tick] = useState(0)
  useEffect(() => {
    if (!on) return undefined
    const id = setInterval(() => { if (!document.hidden) tick((n) => n + 1) }, ms)
    return () => clearInterval(id)
  }, [ms, on])
}

function Recorder({ ctx }) {
  useTimeZone()
  useTick(2000, !isRec(ctx.src))
  const { src, at } = ctx
  const kept = isRec(src)
  const entries = useMemo(() => ctx.entries || [], [ctx.entries])
  const rec = ctx.recording
  const [folded, setFolded] = useState(() => { try { return localStorage.getItem(FOLDED) === '1' } catch { return false } })
  const fold = () => setFolded((f) => { try { localStorage.setItem(FOLDED, f ? '' : '1') } catch { /* storage off */ } return !f })

  // The window: `span` ms ending at `end`, which is null while it follows the clock.
  const [span, setSpan] = useState(kept ? 0 : 1800e3)
  const [end, setEnd] = useState(null)
  const box = useRef(null)
  const width = useWidth(box)
  const wall = ctx.wallNow || (kept ? 0 : Date.now())
  const start = rec?.from || entries[0]?.t || 0
  const stop = Math.max(kept ? rec?.to || entries[entries.length - 1]?.t || 0 : wall, start + 1000)
  const w = useMemo(() => {
    const long = Math.max(MIN_SPAN, span || stop - start)
    // It moves a column at a time, so the marks do not shimmer.
    const px = Math.max(1000, (long / width) * COL)
    const to = end ?? (kept ? stop : Math.ceil(stop / px) * px)
    return { from: to - long, to }
  }, [span, end, start, stop, width, kept])
  // A moment outside the window brings the window to it.
  useEffect(() => {
    if (at && span && (at < w.from || at > w.to)) setEnd(Math.min(stop, at + span / 2))
    if (!at) setEnd(null)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [at])

  const sum = useSummary(ctx, w)
  const n = Math.max(1, Math.floor(width / COL))
  const cols = useMemo(() => {
    const mine = columnsOf(entries, w.from, w.to, n)
    // Older than the page's list reaches: the server's own count.
    const from = entries[0]?.t || Infinity
    return sum && from > w.from ? [...summaryColumns(sum, w.from, w.to, n, from), ...mine] : mine
  }, [entries, w, n, sum])
  const lost = ctx.status?.state === 'reconnecting' && !kept ? ctx.status.since || 0 : 0
  const gaps = useMemo(() => gapsOf(entries, { lost, now: wall, more: sum?.gaps || [] }).filter((g) => g.to > w.from && g.from < w.to), [entries, lost, wall, sum, w])
  const bookmarks = useMemo(() => entries.filter((e) => e.op === 'bookmark' || e.op === 'mark' || (e.op === 'note' && !e.uid)), [entries])
  const live = !at
  const bursts = useMemo(() => sum?.bursts || [], [sum])

  const [keepOpen, setKeepOpen] = useState(false)
  const zoom = (f) => {
    const all = stop - start
    const next = Math.round((span || all) * f)
    const mid = at || (w.from + w.to) / 2
    if (next >= all) { setSpan(0); setEnd(null); return }
    setSpan(Math.max(MIN_SPAN, next))
    setEnd(at || end !== null ? Math.min(stop, mid + Math.max(MIN_SPAN, next) / 2) : null)
  }
  const pan = (dir) => {
    const long = w.to - w.from
    const to = Math.max(start + long, Math.min(stop, w.to + dir * long * 0.5))
    setEnd(to >= stop ? null : to)
  }
  const r = ctx.replay || {}

  return (
    <section aria-label="Recorder" className="rounded-xl border bg-surface px-3 py-1.5 text-xs">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <button type="button" onClick={fold} aria-expanded={!folded} title={folded ? 'Show the recorder' : 'Fold the recorder'} className="flex items-center gap-1 rounded font-semibold text-fg hover:text-primary">
          <Icon.Chevron size={12} className={`transition-transform motion-reduce:transition-none ${folded ? '-rotate-90' : ''}`} />Recorder
        </button>
        <RecordingFacts ctx={ctx} rec={rec} kept={kept} start={start} stop={stop} empty={!entries.length} />
        <span className="ml-auto flex flex-wrap items-center gap-1">
          <IconButton label="Previous change  [" disabled={!r.hasPrev} onClick={r.prev}><Icon.ArrowLeft size={13} /></IconButton>
          <IconButton label={r.playing ? 'Pause  Space' : 'Play the changes  Space'} disabled={!r.can} onClick={r.toggle} on={r.playing}>{r.playing ? <Icon.Pause size={13} /> : <Icon.Play size={13} />}</IconButton>
          <select aria-label="Replay speed" title="How fast the replay runs. Quiet stretches are skipped." value={r.speed || 8} disabled={!r.can} onChange={(e) => r.setSpeed?.(Number(e.target.value))}
            className={`${inputCls} w-auto px-1 py-0.5 text-xs`}>
            {SPEEDS.map((s) => <option key={s} value={s}>×{s}</option>)}
          </select>
          <IconButton label="Next change  ]" disabled={!r.hasNext} onClick={r.next}><Icon.Arrow size={13} /></IconButton>
          <span className="mx-1 h-4 border-l" />
          {!kept && <KeepRecording ctx={ctx} rec={rec} />}
          {!kept && <Button size="sm" variant="outline" disabled={!entries.length} why="Nothing is recorded yet" onClick={() => setKeepOpen(true)}>Keep this recording</Button>}
          {/* The banner over the board has the way back (ReplayBanner.jsx). */}
          <span className={`rounded-full px-2 py-0.5 font-semibold ${!live || lost ? 'bg-warning/15 text-warning' : kept ? 'bg-surface2 text-muted' : 'bg-success/15 text-success'}`}>{!live ? 'Replaying' : kept ? 'At the end' : lost ? 'Not live' : 'Live'}</span>
        </span>
      </div>
      {keepOpen && <KeepThis ctx={ctx} w={w} onClose={() => setKeepOpen(false)} />}
      {!folded && (
        <>
          <Track ctx={ctx} box={box} width={width} w={w} cols={cols} gaps={gaps} entries={entries} bookmarks={bookmarks} bursts={bursts} start={start} stop={stop} kept={kept}
            onZoomTo={(a, b) => { setSpan(Math.max(MIN_SPAN, b - a)); setEnd(b >= stop ? null : b) }} />
          <div className="mt-1 flex items-center gap-1.5">
            <Chips ctx={ctx} w={w} bookmarks={bookmarks} bursts={bursts} entries={entries} gaps={gaps} now={wall} />
            <span className="ml-auto flex shrink-0 items-center gap-1 text-muted">
              <IconButton label="Earlier" disabled={w.from <= start} onClick={() => pan(-1)}><Icon.Chevron size={12} className="rotate-90" /></IconButton>
              {SPANS.map(([ms, text]) => (
                <button key={text} type="button" aria-pressed={span === ms} onClick={() => { setSpan(ms); setEnd(at && ms ? Math.min(stop, at + ms / 2) : null) }}
                  className={`rounded px-1.5 py-0.5 ${span === ms ? 'bg-primary/15 text-primary' : 'hover:bg-surface2 hover:text-fg'}`}>{text}</button>
              ))}
              <IconButton label="Zoom in. Shift and a drag on the strip zooms to a stretch." onClick={() => zoom(0.5)}><span className="block w-3 text-center leading-3">+</span></IconButton>
              <IconButton label="Zoom out" disabled={!span} onClick={() => zoom(2)}><span className="block w-3 text-center leading-3">−</span></IconButton>
              <IconButton label="Later" disabled={end === null} onClick={() => pan(1)}><Icon.Chevron size={12} className="-rotate-90" /></IconButton>
              <SendToCase src={src} what={{ from: Math.max(start, Math.floor(w.from)), to: Math.ceil(Math.min(w.to, stop)) }} label={<Icon.Send size={12} />} title="Send this window to an investigation" />
            </span>
          </div>
        </>
      )}
    </section>
  )
}

function IconButton({ label, on, children, ...rest }) {
  return (
    <button type="button" aria-label={label.split('  ')[0]} title={label.replace('  ', '   ')} {...rest}
      className={`rounded-md p-1 hover:bg-surface2 hover:text-fg disabled:opacity-40 disabled:hover:bg-transparent ${on ? 'bg-primary/15 text-primary' : 'text-muted'}`}>{children}</button>
  )
}

// RecordingFacts is how much is recorded and what limits it.
export function RecordingFacts({ rec, kept, start, stop, empty }) {
  if (rec?.failed) return <span className="text-danger">{rec.failed}</span>
  if (!start) return <span className="text-muted">Recording starts with the first reading of the cluster.</span>
  if (kept) return <span className="text-muted">A kept recording of {lasting(stop - start)}, {fmtShort(start)} to {fmtTime(stop, { seconds: false })}.</span>
  const limits = rec?.limitMs ? ` The last ${lasting(rec.limitMs)} or ${sizeText(rec.limitBytes)} are kept.` : ''
  return (
    <span className="text-muted" title={`${count(rec?.entries || 0, 'change')} in the recording.${limits}`}>
      {lasting(stop - start)}, {sizeText(rec?.bytes)}{rec?.limitBytes ? ` of ${sizeText(rec.limitBytes)}` : ''}{rec?.limitMs ? `, the last ${lasting(rec.limitMs)} kept` : ''}.
      {empty ? ' Nothing changed so far.' : <span className="max-xl:hidden"> Drag back to see the board as it was.</span>}
    </span>
  )
}

// ---------------------------------------------------------------- the track

const H = 32
const TALL = 26
const LOW = 14

export function Track({ ctx, box, width, w, cols, gaps, entries, bookmarks = [], bursts = [], start = 0, stop, kept, onZoomTo }) {
  const long = w.to - w.from
  const x = (t) => ((t - w.from) / long) * width
  const [hover, setHover] = useState(null) // px
  const [drag, setDrag] = useState(null) // { from, to, zoom } in px
  const pending = useRef(null)
  const timer = useRef(null)
  useEffect(() => () => clearTimeout(timer.current), [])

  const timeAt = (px) => w.from + (Math.max(0, Math.min(width, px)) / width) * long
  // A press near a mark means the mark: the moment of the last change in that column.
  const snap = useCallback((px) => {
    const t = w.from + (px / width) * long
    const near = (long / width) * COL
    let best = null
    for (let i = lowerBound(entries, t - near); i < entries.length && entries[i].t <= t + near; i++) {
      const e = entries[i]
      if (isChange(e) && !e.quiet && (best === null || Math.abs(e.t - t) <= Math.abs(best - t))) best = e.t
    }
    return Math.round(best ?? t)
  }, [entries, w.from, long, width])
  const go = (px, last) => {
    const edge = stop - (long / width) * 3
    const t = snap(px)
    const target = t >= edge ? null : Math.max(entries[0]?.t || t, t)
    if (last) { clearTimeout(timer.current); timer.current = null; if (target === null) ctx.goLive?.(); else ctx.goTo?.(target); return }
    pending.current = target
    if (timer.current) return
    timer.current = setTimeout(() => { timer.current = null; if (pending.current) ctx.goTo?.(pending.current) }, 120)
  }
  const px = (e) => { const r = e.currentTarget.getBoundingClientRect(); return e.clientX - r.left }
  const down = (e) => {
    if (e.button !== 0) return
    e.currentTarget.setPointerCapture?.(e.pointerId)
    ctx.replay?.pause?.()
    const p = px(e)
    setDrag({ from: p, to: p, zoom: e.shiftKey })
  }
  const move = (e) => {
    const p = px(e)
    setHover(p)
    if (!drag) return
    setDrag({ ...drag, to: p })
    if (!drag.zoom && Math.abs(p - drag.from) > 3) go(p, false)
  }
  const up = (e) => {
    if (!drag) return
    const p = px(e)
    setDrag(null)
    if (drag.zoom) {
      const [a, b] = [Math.min(drag.from, p), Math.max(drag.from, p)]
      if (b - a > 6) onZoomTo?.(timeAt(a), timeAt(b))
    } else go(p, true)
  }
  const key = (e) => {
    const r = ctx.replay || {}
    if (e.key === 'ArrowLeft') r.prev?.()
    else if (e.key === 'ArrowRight') r.next?.()
    else if (e.key === 'Home' && entries.length) ctx.goTo?.(entries[0].t)
    else if (e.key === 'End') ctx.goLive?.()
    else return
    e.preventDefault()
    e.stopPropagation()
  }
  const at = ctx.at || null
  const cursor = drag && !drag.zoom ? Math.max(0, Math.min(width, drag.to)) : at && inWindow(at, w) ? x(at) : null
  const ticks = ticksOf(w.from, w.to, Math.max(3, Math.floor(width / 110)))

  return (
    <div className="mt-1">
      <div ref={box} role="slider" tabIndex={0} aria-label="Recorder: the moment on the board" aria-valuemin={Math.round(w.from)} aria-valuemax={Math.round(w.to)}
        aria-valuenow={Math.round(at || stop)} aria-valuetext={at ? fmtTime(at) : kept ? 'the end' : 'live'}
        onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={() => setDrag(null)} onPointerLeave={() => setHover(null)} onKeyDown={key}
        className="relative cursor-pointer touch-none select-none rounded-md bg-surface2 outline-none focus-visible:ring-2 focus-visible:ring-primary" style={{ height: H }}>
        <Marks width={width} w={w} cols={cols} gaps={gaps} bursts={bursts} start={start} stop={kept ? stop : 0} />
        {bookmarks.filter((b) => inWindow(momentOf(b), w)).map((b) => (
          <span key={b.seq} aria-hidden="true" className="pointer-events-none absolute top-0 h-0 w-0 -translate-x-1/2 border-x-[5px] border-t-[7px] border-x-transparent"
            style={{ left: x(momentOf(b)), borderTopColor: b.op === 'mark' ? 'var(--info)' : 'var(--primary)' }} />
        ))}
        {drag?.zoom && <span aria-hidden="true" className="absolute inset-y-0 border-x border-primary bg-primary/15" style={{ left: Math.min(drag.from, drag.to), width: Math.abs(drag.to - drag.from) }} />}
        {cursor !== null && <span aria-hidden="true" className="pointer-events-none absolute -inset-y-1 w-0.5 -translate-x-1/2 bg-primary" style={{ left: cursor }} />}
        {hover !== null && <Preview px={hover} width={width} t={timeAt(hover)} near={(long / width) * COL} entries={entries} bookmarks={bookmarks} gaps={gaps} stop={stop} kept={kept} />}
      </div>
      <div aria-hidden="true" className="relative mt-0.5 h-4 font-mono text-[10px] text-muted">
        {ticks.filter((t) => x(t) > 18 && x(t) < width - 128).map((t) => <span key={t} className="absolute -translate-x-1/2 whitespace-nowrap" style={{ left: x(t) }}>{clock(t, long < 300e3)}</span>)}
        <span className="absolute right-0" title={`Times are in ${zoneText()}`}>{kept ? clock(w.to, false) : inWindow(stop, w) ? 'now' : clock(w.to, false)} · {zoneText() === 'UTC' ? 'UTC' : 'local time'}</span>
      </div>
    </div>
  )
}

// shades joins the stretches that overlap, so that many together are no darker than one.
export function shades(list) {
  const out = []
  for (const [a, z] of [...list].sort((p, q) => p[0] - q[0])) {
    const last = out.at(-1)
    if (last && a <= last[1]) last[1] = Math.max(last[1], z)
    else out.push([a, z])
  }
  return out
}

// Marks is the drawing itself. It is apart so that a pointer moving over it draws none of it again.
const Marks = memo(function Marks({ width, w, cols, gaps, bursts, start, stop }) {
  const x = (t) => ((t - w.from) / (w.to - w.from)) * width
  const end = stop ? x(stop) : width
  return (
    <svg width="100%" height={H} viewBox={`0 0 ${width} ${H}`} preserveAspectRatio="none" aria-hidden="true" className="block overflow-hidden rounded-md">
      <defs>
        <pattern id="k8s-gap" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
          <rect width="6" height="6" fill="var(--surface)" /><rect width="2" height="6" fill="var(--muted)" opacity="0.45" />
        </pattern>
      </defs>
      {/* One that goes on for most of the window would only tint all of it. */}
      {shades(bursts.filter((b) => b.to > w.from && b.from < w.to && b.n > 1 && b.to - b.from < (w.to - w.from) / 3).map((b) => [x(b.from) - 3, x(b.from) - 3 + Math.max(8, x(b.to) - x(b.from) + 8)])).map(([a, z]) => (
        <rect key={`b${a}`} x={a} width={z - a} y={0} height={H} rx={3} fill="var(--warning)" opacity="0.14" />
      ))}
      {cols.map((c) => <Column key={c.i} c={c} />)}
      {gaps.map((g) => <rect key={g.from} x={Math.max(0, x(g.from))} width={Math.max(3, Math.min(width, x(g.to)) - Math.max(0, x(g.from)))} y={0} height={H} fill="url(#k8s-gap)" />)}
      {/* Before the recording began, and after its end. */}
      {start > w.from && <rect x={0} width={Math.max(0, Math.min(width, x(start)) - COL)} y={0} height={H} fill="var(--surface)" opacity="0.7" />}
      {end < width - 1 && <rect x={end} width={width - end} y={0} height={H} fill="var(--surface)" opacity="0.7" />}
    </svg>
  )
})

function Column({ c }) {
  const x = c.i * COL
  return (
    <>
      {c.tall !== null && <rect x={x} width={COL - 1} y={H - 3 - TALL} height={TALL} rx={1} fill={MARK_FILL[c.tall]} opacity={c.tall === '' ? 0.55 : c.tall === 'gone' ? 0.75 : 1} />}
      {c.low !== null && <rect x={x} width={COL - 1} y={H - 3 - LOW} height={LOW} rx={1} fill={MARK_FILL[c.low]} opacity={c.low === '' ? 0.55 : 1} stroke={c.tall !== null ? 'var(--surface2)' : 'none'} strokeWidth={c.tall !== null ? 0.6 : 0} />}
      {c.tall === null && c.low === null && c.quiet > 0 && <rect x={x} width={COL - 1} y={H - 6} height={3} rx={1} fill="var(--muted)" opacity="0.4" />}
    </>
  )
}

// Preview is what happened under the pointer.
export function Preview({ px, width, t, near, entries, bookmarks = [], gaps = [], stop, kept }) {
  const here = []
  let quiet = 0
  for (let i = lowerBound(entries, t - near); i < entries.length && entries[i].t <= t + near; i++) {
    const e = entries[i]
    if (e.quiet) quiet++
    else if (isChange(e) || e.op === 'event') here.push(e)
  }
  const gap = gaps.find((g) => t >= g.from && t <= g.to)
  const marks = bookmarks.filter((b) => Math.abs(momentOf(b) - t) <= near * 1.5)
  const right = px > width / 2
  return (
    <div className="pointer-events-none absolute bottom-full z-30 mb-2 w-72 rounded-lg border bg-surface p-2 text-xs shadow-xl" style={right ? { right: Math.max(0, width - px - 12) } : { left: Math.max(0, px - 12) }}>
      <div className="flex justify-between gap-2 font-semibold text-fg"><span>{t >= stop ? (kept ? 'The end' : 'Now') : fmtTime(here.length ? here[here.length - 1].t : t)}</span>{here.length > 0 && <span className="font-normal text-muted">{changes(here.length)}</span>}</div>
      {gap && <div className="text-warning">Not watched {clock(gap.from)} to {clock(gap.to)}</div>}
      {marks.map((m) => <div key={m.seq} className="truncate text-primary">{m.text}</div>)}
      {here.slice(0, 4).map((e) => (
        <div key={e.seq} className="mt-0.5 flex gap-1.5"><span className="mt-1 h-2 w-2 shrink-0 rounded-full" style={{ background: MARK_FILL[markTone(e)] }} />
          <span className="min-w-0 truncate"><span className="font-medium">{e.name}</span> <span className="text-muted">{entryText(e, 1)}</span></span></div>
      ))}
      {here.length > 4 && <div className="mt-0.5 text-muted">and {here.length - 4} more</div>}
      {!here.length && !gap && !marks.length && <div className="text-muted">{quiet ? foldText(entries.slice(lowerBound(entries, t - near), lowerBound(entries, t + near))).text || 'No change' : 'No change'}</div>}
    </div>
  )
}

// ---------------------------------------------------------------- what stands under it

const CHIPS = 6

const gapText = (g, now) => (now - g.to < 5000 ? `not watched since ${clock(g.from)}` : g.to - g.from < 60e3 ? `not watched ${clock(g.from)} to ${clock(g.to)}` : `not watched ${clock(g.from, false)} to ${clock(g.to, false)}`)

// Chips are the named stretches of the window: bursts, bookmarks, marks, gaps and the quiet since.
export function Chips({ ctx, w, bookmarks, bursts, entries, gaps, now = 0 }) {
  const [all, setAll] = useState(false)
  const [err, setErr] = useState('')
  const list = [
    ...bursts.filter((b) => inWindow(b.from, w)).map((b) => ({ key: `b${b.seq}`, uid: b.uid, seq2: b.seq, t: b.from, go: b.to, text: b.text, cls: b.tone === 'bad' ? 'bg-danger/10 text-danger' : b.tone === 'warn' ? 'bg-warning/15 text-warning' : 'bg-primary/10 text-primary' })),
    ...bookmarks.filter((b) => inWindow(momentOf(b), w)).map((b) => ({ key: `m${b.seq}`, uid: b.uid, seq2: b.seq, t: momentOf(b), go: momentOf(b), text: b.text, by: b.by, seq: b.op === 'mark' ? 0 : b.seq, pin: true, cls: 'bg-primary/15 text-primary' })),
    ...gaps.map((g) => ({ key: `g${g.from}`, t: g.from, go: g.from, text: gapText(g, now), bare: true, cls: 'border border-dashed text-muted' })),
  ].sort((a, b) => a.t - b.t)
  const shown = all ? list : list.slice(-CHIPS)
  const last = shown.at(-1)
  const from = last ? last.go : w.from
  const quiet = foldText(entries.slice(lowerBound(entries, from), lowerBound(entries, w.to)))
  const forget = async (seq) => {
    try { await k8sTimeApi.forget(ctx.src, seq); announce(ctx.src, { dropped: [seq] }) } catch (e) { setErr(e.message) }
  }
  return (
    <>
      <div className="flex min-w-0 items-center gap-1.5 overflow-x-auto whitespace-nowrap [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
      {list.length > shown.length && <button type="button" className="rounded-full px-2 py-0.5 text-muted underline hover:text-fg" onClick={() => setAll(true)}>{list.length - shown.length} earlier</button>}
      {all && list.length > CHIPS && <button type="button" className="rounded-full px-2 py-0.5 text-muted underline hover:text-fg" onClick={() => setAll(false)}>fewer</button>}
      {shown.map((c) => (
        <span key={c.key} className={`inline-flex max-w-96 shrink-0 items-center rounded-full ${c.cls}`}>
          <button type="button" title={`Go to ${fmtTime(c.go)}${c.by ? `. Bookmarked by ${c.by}` : ''}`} onClick={() => ctx.goTo?.(c.go)} className="flex min-w-0 items-center gap-1 rounded-full px-2 py-0.5 hover:underline">
            {c.pin && <Icon.Pin size={10} />}{!c.bare && <span className="font-mono">{clock(c.t, false)}</span>}<span className="truncate">{c.text}</span>
          </button>
          {ctx.openLogs && !c.bare && <button type="button" aria-label={`Logs around ${c.text}`} title="The logs, events and changes around this" onClick={() => ctx.openLogs({ uid: c.uid || '', t: c.t, seq: c.seq2 })} className="mr-1 rounded-full p-0.5 opacity-60 hover:opacity-100"><Icon.Logs size={10} /></button>}
          {c.seq > 0 && <button type="button" aria-label={`Remove the bookmark ${c.text}`} title="Remove this bookmark" onClick={() => forget(c.seq)} className="mr-1 rounded-full p-0.5 opacity-60 hover:opacity-100"><Icon.Close size={10} /></button>}
        </span>
      ))}
      {quiet.n > 0 && <span className="shrink-0 rounded-full bg-surface2 px-2 py-0.5 text-muted">{last ? `since ${clock(from, false)}: ` : ''}{quiet.text} folded</span>}
      </div>
      <AddBookmark ctx={ctx} />
      <Problem>{err}</Problem>
    </>
  )
}

function AddBookmark({ ctx }) {
  return (
    <Popover variant="ghost" align="left" title="Bookmark this moment" label={<span className="whitespace-nowrap text-muted">+ bookmark {ctx.at ? 'this moment' : 'now'}</span>}>
      {(close) => <BookmarkForm ctx={ctx} onClose={close} />}
    </Popover>
  )
}

export function BookmarkForm({ ctx, onClose }) {
  const [text, setText] = useState('')
  const [at] = useState(ctx.at || 0) // the moment it was opened on, not the one the board has moved to
  const [opened] = useState(() => Date.now())
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const save = async (e) => {
    e.preventDefault()
    if (!text.trim() || busy) return
    setBusy(true)
    try {
      const made = await k8sTimeApi.bookmark(ctx.src, at || (isRec(ctx.src) ? ctx.recording?.to : opened), text.trim())
      announce(ctx.src, { entries: [made] })
      onClose()
    } catch (x) { setErr(x.message); setBusy(false) }
  }
  return (
    <form onSubmit={save} className="space-y-2">
      <label className="block text-muted">Name this moment ({at ? fmtTime(at) : 'now'})
        <input autoFocus className={`${inputCls} mt-1 py-1 text-xs`} value={text} maxLength={200} onChange={(e) => setText(e.target.value)} placeholder="failover started" />
      </label>
      <Problem>{err}</Problem>
      <Button size="sm" type="submit" disabled={!text.trim() || busy}>Bookmark</Button>
    </form>
  )
}

// ---------------------------------------------------------------- keeping

const KEEP_FOR = [[60, '1 hour'], [120, '2 hours'], [480, '8 hours'], [1440, '1 day'], [2880, '2 days']]

// KeepRecording lets the recording go on with nobody watching.
export function KeepRecording({ ctx, rec }) {
  const [minutes, setMinutes] = useState(480)
  const [err, setErr] = useState('')
  const send = (on, close) => {
    if (ctx.send?.({ cmd: 'keep', on, minutes }) === false) { setErr('Not connected just now. Try again in a moment.'); return }
    close()
  }
  return (
    <Popover title="Go on recording with nobody watching" icon={<Icon.Record size={12} className={rec?.keep ? 'text-danger' : ''} />}
      label={rec?.keep ? `Recording until ${clock(rec.keepUntil, false)}` : 'Keep recording'}>
      {(close) => (
        <>
          <p className="text-muted">Recording stops 10 minutes after the last person closes this board. Keep it going when you want to come back to what happened.</p>
          <label className="flex items-center gap-2">For
            <select className={`${inputCls} w-auto py-1 text-xs`} value={minutes} onChange={(e) => setMinutes(Number(e.target.value))}>{KEEP_FOR.map(([m, t]) => <option key={m} value={m}>{t}</option>)}</select>
          </label>
          {rec?.limitBytes > 0 && <p className="text-muted">Never more than {sizeText(rec.limitBytes)}: past that the oldest part goes.</p>}
          <div className="flex gap-2">
            <Button size="sm" onClick={() => send(true, close)}>{rec?.keep ? 'Start that again from now' : 'Keep recording'}</Button>
            {rec?.keep && <Button size="sm" variant="outline" onClick={() => send(false, close)}>Stop with the last viewer</Button>}
          </div>
          <Problem>{err}</Problem>
        </>
      )}
    </Popover>
  )
}

// KeepThis names what is recorded and keeps it for good.
export function KeepThis({ ctx, w, onClose }) {
  const [name, setName] = useState('')
  const [part, setPart] = useState('all')
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [made, setMade] = useState(null)
  const save = async (e) => {
    e.preventDefault()
    setBusy(true); setErr('')
    const span = part === 'all' ? { from: 0, to: 0 } : { from: Math.floor(w.from), to: Math.ceil(w.to) }
    try { setMade(await k8sTimeApi.keep({ src: ctx.src, name: name.trim(), ...span })) } catch (x) { setErr(x.message) } finally { setBusy(false) }
  }
  return (
    <form onSubmit={save} aria-label="Keep this recording" onKeyDown={(e) => { e.stopPropagation(); if (e.key === 'Escape') onClose() }} className="mt-2 flex flex-wrap items-end gap-2 rounded-lg border bg-bg p-2">
      {made ? (
        <p role="status" className="flex-1">Kept as <strong>{made.name}</strong>, {sizeText(made.sizeBytes)}. <a className="text-primary underline" href={encodeLink({ src: made.src })}>Open it</a></p>
      ) : (
        <>
          <label className="min-w-60 flex-1 text-muted">Name
            <input autoFocus className={`${inputCls} mt-1 py-1 text-xs`} value={name} maxLength={120} onChange={(e) => setName(e.target.value)} placeholder={ctx.feed?.label || 'the cluster and its time'} />
          </label>
          <label className="text-muted">How much
            <select className={`${inputCls} mt-1 block w-auto py-1 text-xs`} value={part} onChange={(e) => setPart(e.target.value)}>
              <option value="all">All that is recorded</option>
              <option value="window">{`Only the strip's window, ${clock(w.from, false)} to ${clock(w.to, false)}`}</option>
            </select>
          </label>
          <Button size="sm" type="submit" disabled={busy}>{busy ? 'Keeping…' : 'Keep'}</Button>
          <Problem>{err}</Problem>
        </>
      )}
      <Button size="sm" variant="ghost" type="button" onClick={onClose}>{made ? 'Done' : 'Cancel'}</Button>
    </form>
  )
}
