import { useEffect } from 'react'
import { plural } from '../../lib/opsShell.js'
import { severityTone } from '../../lib/opsCompare.js'
import { Dot, Panel } from './bits.jsx'
import useTab from './useTab.js'

// SeriesStrip { ctx, onPick(src) }: the kept captures of this cluster with the problems found in each, so that
// when it was last healthy is one look. Draws nothing when there is only this one.
// Compare draws the same list with the role of each: { ctx, onPick, roles: { 'dump:12': 'Before' }, list }.

// useSeries reads the captures of the cluster on screen, and again while older ones are still being read.
export function useSeries(ctx) {
  const tab = useTab(ctx, 'series')
  const { data, again } = tab
  const pending = data?.pending || 0
  useEffect(() => {
    if (!pending) return undefined
    const t = setTimeout(again, 5000)
    return () => clearTimeout(t)
  }, [pending, data, again])
  return tab
}

const DOTS = 8
function Problems({ c }) {
  const l = c.problems || []
  return (
    <span className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-1">
      <span aria-hidden="true" className="flex gap-1">
        {l.slice(0, DOTS).map((p) => <Dot key={p.id} tone={severityTone(p.severity)} />)}
        {l.length === 0 && <Dot tone={c.healthy ? 'good' : 'warn'} />}
      </span>
      <span className="text-muted">{c.say}{c.again ? ', another cluster of the same name' : ''}</span>
    </span>
  )
}

const titles = (c) => (c.problems?.length ? c.problems.map((p) => `${p.severity}: ${p.title}`).join('\n') : undefined)
const nameOf = (c) => c.note || c.name

export function SeriesView({ ctx, series, pending = 0, onPick, roles, list }) {
  const l = series?.captures || []
  const act = (c) => (c.here && !roles ? null : () => onPick(c.src))
  const note = pending > 0 && <p role="status" className="px-4 py-2 text-xs text-muted">{plural(pending, 'older capture')} still being read. The list grows by itself.</p>
  if (list) {
    return (
      <Panel title="Captures of this cluster" sub={`${ctx.fmt.inZone(series?.healthy || '')} Pick any one to compare.`.trim()} pad={false}>
        <ul>
          {l.map((c) => {
            const role = roles?.[c.src] || ''
            return (
              <li key={c.src} className="border-b last:border-b-0">
                <button type="button" disabled={c.here || !!role} title={titles(c)} onClick={() => onPick(c.src)}
                  className="grid w-full grid-cols-[7.5rem_minmax(0,1fr)_auto] items-center gap-2.5 px-4 py-2 text-left text-xs enabled:hover:bg-surface2">
                  <time dateTime={new Date(c.at).toISOString()} title={ctx.fmt.hover(c.at)} className="font-mono text-[11px]">{ctx.fmt.short(c.at)}</time>
                  <span className="min-w-0"><Problems c={c} />{c.note && <span className="block truncate text-[11px] text-muted">{c.note}</span>}</span>
                  <span className={`text-right font-medium ${role ? 'text-primary' : 'text-muted'}`}>{role || (c.here ? 'On screen' : 'Compare')}</span>
                </button>
              </li>
            )
          })}
        </ul>
        {note}
      </Panel>
    )
  }
  if (l.length < 2 && !pending) return null
  if (l.length < 2) return <p role="status" className="text-xs text-muted">Reading {plural(pending, 'older capture')} to see which are of this cluster…</p>
  const oldestFirst = [...l].reverse().slice(-12)
  return (
    <Panel title="Captures of this cluster" sub={ctx.fmt.inZone(series.healthy)} pad={false}>
      <ol className="flex gap-2 overflow-x-auto p-3" aria-label="From the oldest to the newest">
        {oldestFirst.map((c) => {
          const go = act(c)
          return (
            <li key={c.src} className="shrink-0">
              <button type="button" disabled={!go} aria-current={c.here ? 'true' : undefined} title={[nameOf(c), titles(c)].filter(Boolean).join('\n')} onClick={go || undefined}
                className={`w-44 rounded-lg border px-3 py-2 text-left text-xs ${c.here ? 'border-primary/40 bg-primary/10' : 'enabled:hover:bg-surface2'}`}>
                <span className="flex items-baseline justify-between gap-2"><time dateTime={new Date(c.at).toISOString()} className="font-medium">{ctx.fmt.short(c.at)}</time><span className={c.here ? 'text-primary' : 'text-muted'}>{c.here ? 'this one' : 'compare'}</span></span>
                <span className="mt-1 block"><Problems c={c} /></span>
              </button>
            </li>
          )
        })}
      </ol>
      {l.length > oldestFirst.length && <p className="px-4 pb-2 text-xs text-muted">{plural(l.length - oldestFirst.length, 'older one')} not shown. Compare lists all of them.</p>}
      {note}
    </Panel>
  )
}

export default function SeriesStrip({ ctx, onPick }) {
  const { data } = useSeries(ctx)
  // One strip is about one cluster: with all of them on screen each has its own.
  const all = (data?.series || []).filter((s) => s.captures.length > 1)
  if (!data) return null
  if (!all.length) return <SeriesView ctx={ctx} series={data.series?.[0]} pending={data.pending} onPick={onPick} />
  return all.map((s, i) => (
    <div key={s.cluster}>
      {all.length > 1 && <p className="mb-1 text-xs font-medium text-muted">{s.label}</p>}
      <SeriesView ctx={ctx} series={s} pending={i === all.length - 1 ? data.pending : 0} onPick={onPick} />
    </div>
  ))
}
