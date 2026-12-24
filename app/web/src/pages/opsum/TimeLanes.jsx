import { memo, useCallback, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { COL, TONES, barAt, barsOf, byLane, columnsOf, headline, isQuiet, keyOf, nearest, spansOf, step, ticks, timeLabel, zoom, pan } from '../../lib/opsTime.js'
import { count } from '../../lib/k8sTime.js'
import { useWidth } from '../k8s/timeParts.jsx'

// TimeLanes: a lane per object. Its bar says how it stood, its marks what was recorded, gathered into
// columns of a few pixels so that thousands draw as fast as ten. A click selects the record nearest to
// it; a drag zooms to a stretch. Props: { tl, lanes, moments, whole, view, onView(view|null), at,
// onSelect(ms), onPick(ms) for a click, onObject(ref), busy }.

const H = 26
const GRID = 'grid grid-cols-[minmax(110px,190px)_minmax(0,1fr)] gap-3'
const tool = 'rounded-md border px-1.5 py-1 text-xs text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40 disabled:hover:bg-transparent'
const HATCH = 'repeating-linear-gradient(135deg, var(--muted) 0 1px, transparent 1px 5px)'
// Which end a mark stands at says what it is, not only its colour: a failure takes the whole height, a
// change hangs from the top, what is degraded stands on the ground, the rest is a short tick there.
const MARK = { bad: [1, H - 2], change: [1, 12], warn: [H - 13, 12], good: [H - 7, 6], none: [H - 6, 5] }

export function Legend() {
  return (
    <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted">
      {Object.entries(TONES).map(([id, t]) => (
        <span key={id} className="inline-flex items-center gap-1.5">
          <span aria-hidden="true" className="relative h-3 w-4 rounded-sm border bg-surface2" style={id === 'none' ? { background: HATCH } : undefined}>
            {id !== 'none' && <span className="absolute left-1.5 w-1" style={{ background: t.fill, ...({ bad: { top: 0, bottom: 0 }, change: { top: 0, height: 6 }, warn: { bottom: 0, height: 6 }, good: { bottom: 0, height: 3 } })[id] }} />}
          </span>{t.word.toLowerCase()}
        </span>
      ))}
    </span>
  )
}

// Track is one lane's drawing, apart so that a pointer moving over it draws none of it again.
export const Track = memo(function Track({ bars, list, view, width }) {
  const b = useMemo(() => barsOf(bars, view, width), [bars, view, width])
  const cols = useMemo(() => columnsOf(list, view, width), [list, view, width])
  const spans = useMemo(() => spansOf(list, view, width), [list, view, width])
  return (
    <svg width="100%" height={H} viewBox={`0 0 ${width} ${H}`} preserveAspectRatio="none" aria-hidden="true" className="block overflow-hidden rounded-md">
      {b.map((x, i) => (
        <rect key={i} x={x.a} width={x.w} y={5} height={H - 10} rx={2} fill={x.tone === 'none' ? 'url(#ops-hatch)' : TONES[x.tone]?.fill} opacity={x.tone === 'none' ? 0.8 : 0.42} />
      ))}
      {spans.map((s, i) => <rect key={`s${i}`} x={s.a} width={s.z - s.a} y={H - 4} height={3} fill={TONES[s.tone].fill} opacity="0.75" />)}
      {cols.map((c) => { const [y, h] = MARK[c.tone] || MARK.none; return <rect key={c.i} x={c.i * COL} width={COL - 1} y={y} height={h} rx={1} fill={(TONES[c.tone] || TONES.none).fill} opacity={c.tone === 'none' ? 0.6 : 1} /> })}
    </svg>
  )
})

function Tip({ hover, lane, list, view, width, day }) {
  const t = view.from + (hover.x / width) * (view.to - view.from)
  const reach = ((view.to - view.from) / width) * COL
  const bar = barAt(lane, t)
  const here = (list || []).filter((m) => m.at >= t - reach && m.at <= t + reach).sort((a, b) => (b.tone === 'bad') - (a.tone === 'bad'))
  const right = hover.x > width / 2
  return (
    <div className="pointer-events-none absolute top-full z-30 mt-1 w-80 rounded-lg border bg-surface p-2 text-xs shadow-xl" style={right ? { right: Math.max(0, width - hover.x - 12) } : { left: Math.max(0, hover.x - 12) }}>
      <div className="flex justify-between gap-2 font-semibold text-fg"><span className="truncate">{lane.label}</span><span className="font-mono text-[11px] font-normal text-muted">{timeLabel(here[0]?.at || t, day)}</span></div>
      {bar && <div className="mt-0.5 text-muted"><b className="font-semibold text-fg">{(TONES[bar.tone] || TONES.none).word}.</b> {bar.text}</div>}
      {here.slice(0, 4).map((m) => <div key={m.n} className="mt-0.5 line-clamp-2"><span className="font-medium">{m.who}</span> <span className="text-muted">{m.text}</span></div>)}
      {here.length > 4 && <div className="mt-0.5 text-muted">and {here.length - 4} more</div>}
      {!bar && !here.length && <div className="mt-0.5 text-muted">Nothing is recorded here.</div>}
    </div>
  )
}

export default function TimeLanes({ tl, lanes, moments, whole, view: zoomed, onView, at, onSelect, onPick = onSelect, onObject, busy = false }) {
  const box = useRef(null)
  const axis = useRef(null)
  const width = useWidth(box, 900)
  const view = zoomed || whole
  const long = view.to - view.from
  const lists = useMemo(() => byLane(moments), [moments])
  const [all, setAll] = useState(false)
  const [hover, setHover] = useState(null) // { lane, x }
  const [drag, setDrag] = useState(null) // { lane, a, b } in px
  const [focus, setFocus] = useState('') // the lane the arrow keys walk; '' all of them
  const quiet = useMemo(() => new Set(lanes.filter((l) => isQuiet(l, lists.get(l.id), view)).map((l) => l.id)), [lanes, lists, view])
  const shown = all ? lanes : lanes.filter((l) => !quiet.has(l.id))
  const timeAt = (x) => view.from + (Math.max(0, Math.min(width, x)) / width) * long
  const spot = (e) => { const el = e.target.closest?.('[data-lane]'); if (!el) return null; return { lane: el.dataset.lane, x: e.clientX - el.getBoundingClientRect().left } }
  const down = (e) => { if (e.button !== 0) return; const s = spot(e); if (!s) return; e.target.closest('[data-lane]').setPointerCapture?.(e.pointerId); setDrag({ lane: s.lane, a: s.x, b: s.x }) }
  const move = (e) => { const s = spot(e); setHover(s); if (drag && s) setDrag({ ...drag, b: s.x }) }
  const up = (e) => {
    const s = spot(e)
    if (!drag) return
    setDrag(null)
    axis.current?.focus({ preventScroll: true }) // the arrow keys go on from here
    const [a, b] = [Math.min(drag.a, s?.x ?? drag.b), Math.max(drag.a, s?.x ?? drag.b)]
    if (b - a > 8) { onView({ from: timeAt(a), to: Math.max(timeAt(b), timeAt(a) + 10e3) }); return }
    const t = timeAt(a)
    onPick(Math.round(nearest(lists.get(drag.lane), t, (long / width) * COL * 2)?.at ?? t))
  }
  const walk = focus && lists.has(focus) ? lists.get(focus) : moments
  const run = useCallback((what) => {
    const go = (t) => { if (t !== null && t !== undefined) onSelect(t) }
    const i = shown.findIndex((l) => l.id === focus)
    switch (what) {
      case 'prev': return go(step(walk, at, -1))
      case 'next': return go(step(walk, at, 1))
      case 'first': return go(walk[0]?.at)
      case 'last': return go(walk.at(-1)?.at)
      case 'earlier': return zoomed && onView(pan(view, whole, -1))
      case 'later': return zoomed && onView(pan(view, whole, 1))
      case 'in': return onView(zoom(view, whole, 2, at))
      case 'out': return onView(zoom(view, whole, 0.5, at))
      case 'whole': return onView(null)
      case 'laneUp': return setFocus(i <= 0 ? '' : shown[i - 1].id)
      case 'laneDown': return setFocus(shown[Math.min(shown.length - 1, i + 1)]?.id || '')
      default: return undefined
    }
  }, [walk, at, zoomed, view, whole, shown, focus, onSelect, onView])
  const key = (e) => { const what = keyOf(e); if (!what || e.target !== e.currentTarget) return; e.preventDefault(); e.stopPropagation(); run(what) }
  const x = (t) => ((t - view.from) / long) * width
  const cursor = at >= view.from && at <= view.to ? x(at) : null
  const day = tl.end
  const focused = lanes.find((l) => l.id === focus)

  return (
    <section aria-label="Lanes" className="ui-card min-w-0 rounded-xl border bg-surface">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b px-4 py-3">
        <div className="min-w-0 flex-[1_1_260px]">
          <h2 className="text-sm font-semibold text-fg">{headline(view, tl, !!zoomed)}</h2>
          <p className="text-xs text-muted">One lane per object. Click a mark to read what it was made from; drag to zoom to a stretch.</p>
        </div>
        <Legend />
        <span className="flex items-center gap-1" role="group" aria-label="Zoom">
          <button type="button" className={tool} aria-label="Earlier" title="Earlier   Shift ←" disabled={!zoomed || view.from <= whole.from} onClick={() => run('earlier')}><Icon.Chevron size={12} className="rotate-90" /></button>
          <button type="button" className={tool} aria-label="Zoom in" title="Zoom in   +" onClick={() => run('in')}><span className="block w-3 text-center leading-3">+</span></button>
          <button type="button" className={tool} aria-label="Zoom out" title="Zoom out   −" disabled={!zoomed} onClick={() => run('out')}><span className="block w-3 text-center leading-3">−</span></button>
          <button type="button" className={tool} title="The whole window   0" disabled={!zoomed} onClick={() => run('whole')}>Whole</button>
          <button type="button" className={tool} aria-label="Later" title="Later   Shift →" disabled={!zoomed || view.to >= whole.to} onClick={() => run('later')}><Icon.Chevron size={12} className="-rotate-90" /></button>
        </span>
      </div>
      <svg width="0" height="0" aria-hidden="true" className="absolute"><defs>
        <pattern id="ops-hatch" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><rect width="1.5" height="6" fill="var(--muted)" /></pattern>
      </defs></svg>
      <div onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={() => setDrag(null)} onPointerLeave={() => setHover(null)} className={`select-none px-4 pb-2 pt-2 ${busy ? 'opacity-70' : ''}`}>
        <div ref={axis} tabIndex={0} role="slider" aria-label={`The selected moment${focused ? `, on the lane ${focused.label}` : ''}. Left and Right go from record to record, Up and Down pick a lane.`}
        aria-valuemin={Math.round(view.from)} aria-valuemax={Math.round(view.to)} aria-valuenow={Math.round(Math.min(view.to, Math.max(view.from, at)))} aria-valuetext={timeLabel(at, day)} aria-busy={busy || undefined}
          onKeyDown={key} className={`${GRID} items-end rounded-md outline-none focus-visible:ring-2 focus-visible:ring-primary/50`}>
          <span aria-hidden="true" className="truncate text-[10px] text-muted">{focused ? `Arrows walk ${focused.label}` : ''}</span>
          <div ref={box} aria-hidden="true" className="relative h-5 font-mono text-[10px] text-muted">
            {ticks(view, width).filter((k) => x(k.t) > 16 && x(k.t) < width - 60).map((k) => <span key={k.t} className="absolute -translate-x-1/2 whitespace-nowrap" style={{ left: x(k.t) }}>{k.label}</span>)}
            <span className="absolute right-0">{view.to >= tl.end ? 'capture' : timeLabel(view.to, day, false)}</span>
          </div>
        </div>
        {shown.map((l) => (
          <div key={l.id} className={`${GRID} items-center border-t py-1 ${focus === l.id ? 'bg-primary/5' : ''}`}>
            <span className="min-w-0 leading-4">
              {l.obj
                ? <button type="button" title={`${l.obj.kind} ${l.obj.ns ? `${l.obj.ns}/` : ''}${l.obj.name}: open it beside the page`} onClick={() => onObject(l.obj)} className="block max-w-full truncate text-left text-xs font-semibold text-fg hover:text-primary hover:underline">{l.label}</button>
                : <span className="block truncate text-xs font-semibold" title={l.label}>{l.label}</span>}
              <span className="block truncate text-[11px] text-muted" title={l.sub}>{l.sub}</span>
            </span>
            <div data-lane={l.id} className="relative cursor-pointer rounded-md bg-surface2" style={{ height: H, touchAction: 'pan-y' }}>
              <Track bars={l.bars} list={lists.get(l.id) || NONE} view={view} width={width} />
              {drag && drag.lane && <span aria-hidden="true" className="pointer-events-none absolute -inset-y-1 border-x border-primary bg-primary/15" style={{ left: Math.max(0, Math.min(drag.a, drag.b)), width: Math.abs(drag.b - drag.a) }} />}
              {cursor !== null && <span aria-hidden="true" className="pointer-events-none absolute -inset-y-1.5 w-0.5 -translate-x-1/2 bg-primary" style={{ left: cursor }} />}
              {hover?.lane === l.id && !drag && <Tip hover={hover} lane={l} list={lists.get(l.id)} view={view} width={width} day={day} />}
            </div>
          </div>
        ))}
        {!shown.length && <p className="border-t py-4 text-center text-xs text-muted">Nothing is recorded in this stretch.</p>}
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t px-4 py-2 text-xs text-muted">
        {quiet.size > 0 && <button type="button" aria-expanded={all} className="font-medium text-primary hover:underline" onClick={() => setAll((v) => !v)}>{all ? 'Hide the lanes where nothing happened' : `${count(quiet.size, 'more lane')} where nothing happened`}</button>}
        <span>The violet line is the selected moment. {view.to >= tl.end && 'The right edge is the capture.'}</span>
        {tl.left > 0 && <span>{count(tl.left, 'quiet log line')} not drawn: zoom in to see {tl.left === 1 ? 'it' : 'them'}.</span>}
      </div>
    </section>
  )
}
const NONE = []
