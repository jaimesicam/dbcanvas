import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { EmptyState } from '../../components/ui.jsx'
import { errorKey, noticesOf, stepStats, wantPasses } from '../../lib/opdPasses.js'
import ComparePasses from './ComparePasses.jsx'
import ErrorGroups from './ErrorGroups.jsx'
import FromLog from './FromLog.jsx'
import Loops from './Loops.jsx'
import MapPanel from './MapPanel.jsx'
import PassList from './PassList.jsx'
import Questions from './Questions.jsx'
import Tiles from './Tiles.jsx'
import { linkCls } from './passBits.jsx'

// PassesTab: what the operator does, without stopping it: the numbers, the loops, the passes, the
// errors, the reconcile map and the questions to start from. The operator's log is in the pane at the
// foot of the page (LogPane.jsx). Props: { ctx }.

export const ANY = { class: 'all', controller: '', object: '', error: '', ids: [] }

// useStepStats reads traced passes whole, a few at a time, for what each step costs: the list has
// them without their steps.
function useStepStats(ctx, controller) {
  const full = useRef({ of: '', by: new Map(), busy: false })
  const [n, setN] = useState(0)
  if (full.current.of !== ctx.src) full.current = { of: ctx.src, by: new Map(), busy: false }
  const mine = full.current
  const watching = (ctx.state?.level || ctx.level) !== 'watch'
  const want = watching ? wantPasses(ctx.passes, mine.by)[0] : ''
  useEffect(() => {
    if (!want || mine.busy || !ctx.api?.pass) return
    mine.busy = true
    const at = setTimeout(async () => {
      let p = null
      try { p = await ctx.api.pass(want) } catch { /* it has gone: not asked again */ }
      mine.by.set(want, p?.pass || p)
      while (mine.by.size > 60) mine.by.delete(mine.by.keys().next().value)
      mine.busy = false
      setN((x) => x + 1)
    }, mine.by.size < 6 ? 0 : 800)
    return () => { clearTimeout(at); mine.busy = false }
  }, [want, n]) // eslint-disable-line react-hooks/exhaustive-deps
  return useMemo(() => {
    // Passes that came with their steps count as they are.
    const all = new Map([...mine.by].filter(([, p]) => p))
    for (const p of ctx.passes || []) if (p.steps?.length) all.set(p.id, p)
    return stepStats([...all.values()], controller)
  }, [mine, n, ctx.passes, controller])
}

const NOTE = { danger: 'border-danger/40 bg-[color-mix(in_srgb,var(--danger)_8%,var(--surface))]', warn: 'border-warning/40 bg-[color-mix(in_srgb,var(--warning)_8%,var(--surface))]', info: 'bg-surface' }
const MARK = { danger: [Icon.StatusCrit, 'text-danger'], warn: [Icon.StatusWarn, 'text-warning'], info: [Icon.StatusInfo, 'text-muted'] }

export function Notice({ notice: n, onRetry }) {
  const [I, colour] = MARK[n.tone] || MARK.info
  return (
    <div role={n.tone === 'danger' ? 'alert' : 'status'} className={`flex items-start gap-2.5 rounded-xl border px-4 py-2.5 text-xs ${NOTE[n.tone] || NOTE.info}`}>
      <I size={15} className={`mt-0.5 shrink-0 ${colour}`} />
      <p className="min-w-0 text-muted"><span className="font-semibold text-fg">{n.title}.</span> {n.text}{n.id === 'error' && onRetry && <> <button type="button" className={linkCls} onClick={onRetry}>Try again</button></>}</p>
    </div>
  )
}

export default function PassesTab({ ctx, start = {} }) {
  const [filter, setFilter] = useState({ ...ANY, ...start.filter })
  const [compare, setCompare] = useState(start.compare || null)
  const [mapped, setMapped] = useState('')
  useEffect(() => { setFilter({ ...ANY, ...start.filter }); setCompare(start.compare || null); setMapped('') }, [ctx.src]) // eslint-disable-line react-hooks/exhaustive-deps
  const top = useRef(null)
  const onFilter = useCallback((patch) => setFilter((f) => ({ ...f, ...patch })), [])
  const goList = (patch) => { setFilter({ ...ANY, ...patch }); top.current?.scrollIntoView({ block: 'nearest', behavior: 'smooth' }) }

  const watch = ctx.tiles?.sources || ctx.state?.watch
  const main = ctx.target?.controllers?.find((c) => c.main) || ctx.target?.controllers?.[0]
  const controller = mapped || filter.controller || main?.name || ''
  const stats = useStepStats(ctx, controller)
  const notices = noticesOf({ state: ctx.state, passes: ctx.passes, loading: ctx.loading, error: ctx.error, watch })
  const none = notices.find((n) => n.tone === 'empty')

  if (compare) return <ComparePasses ctx={ctx} a={compare.a} b={compare.b} onClose={() => setCompare(null)} onOpen={ctx.openPass} />
  return (
    <div className="space-y-3.5">
      {notices.filter((n) => n !== none).map((n) => <Notice key={n.id} notice={n} onRetry={ctx.session?.reload} />)}
      <Tiles ctx={ctx} stats={stats} metrics={watch?.metrics !== false || !!watch?.starting} onFilter={(c) => goList({ class: c })} />
      <Loops ctx={ctx} onShow={(l) => goList({ controller: l.controller || '', object: l.object || '' })} />
      <div className="grid items-start gap-3.5 xl:grid-cols-[minmax(0,1fr)_25rem]">
        <div className="min-w-0 space-y-3.5">
          <div ref={top}>
            <PassList ctx={ctx} filter={filter} onFilter={onFilter} onCompare={(a, b) => setCompare({ a, b })} start={start.list}
              empty={none && <EmptyState icon={<Icon.Pulse size={20} />} title={none.title} text={none.text} />} />
          </div>
          <ErrorGroups ctx={ctx} onShow={(g) => goList({ class: 'errors', controller: g.controller || '', object: g.object || '', error: errorKey(g.sample || g.text), ids: g.ids })} />
        </div>
        <div className="grid min-w-0 items-start gap-3.5 max-xl:grid-cols-2">
          <MapPanel ctx={ctx} stats={stats} controller={controller} onController={setMapped} />
          <div className="min-w-0 space-y-3.5">
            <Questions ctx={ctx} recipes={start.recipes} />
            <FromLog ctx={ctx} />
          </div>
        </div>
      </div>
    </div>
  )
}
