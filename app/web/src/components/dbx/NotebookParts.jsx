// What a notebook's cells show besides a table: a plan, a lock picture, a watch, a drawing, and a
// Query Runner run by card.
import { useMemo } from 'react'
import { Badge } from '../ui.jsx'
import { Time } from '../../lib/time.js'
import { ExplainView } from '../scratch/ExplainCard.jsx'
import { parseExplain } from '../../lib/scratch/explain.js'
import { fmtDuration, fmtNumber } from '../../lib/dbxApi.js'
import { nudgeHandoff, sendHandoff } from '../../lib/handoff.js'
import { fmtRate, planOf } from './measure/lib.js'
import { Spark } from './measure/parts.jsx'
import { Drawing, secs } from './WaitPanel.jsx'

// PlanText is a plan drawn, or as the server wrote it when it is not one that can be read.
export function PlanText({ text }) {
  const plan = useMemo(() => parseExplain(text), [text])
  if (plan.error) return <pre className="max-h-80 overflow-auto px-3 py-2 font-mono text-[11px]">{text}</pre>
  return <div className="max-h-[28rem] overflow-auto p-2"><ExplainView res={plan} details={false} /></div>
}
export const PlanSet = ({ set }) => <PlanText text={planOf(set)} />

export function KeptPlans({ plans }) {
  return (
    <div className="grid gap-2 px-3 py-2" style={{ gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 420px), 1fr))' }}>
      {plans.map((p, i) => (
        <section key={i} className="min-w-0 rounded-md border bg-bg text-xs">
          <h4 className="border-b bg-surface2/40 px-3 py-1 font-medium">{p.label}</h4>
          <PlanText text={p.text} />
        </section>
      ))}
    </div>
  )
}

export function KeptLocks({ locks }) {
  return (
    <div className="space-y-2 px-3 pb-3">
      {locks.map((l, i) => (
        <div key={i}>
          {(l.sentence || l.waitMs > 0) && <p className="mt-2 text-xs">{l.sentence} {l.waitMs > 0 && <span className="text-muted">Waiting for {secs(l.waitMs)}.</span>}</p>}
          <Drawing v={l} tab={{ ranSql: l.statement }} who={`Session ${l.serverId || 'not known'}`} />
        </div>
      ))}
    </div>
  )
}

// KeptPicture is an image, so nothing in a file somebody sent can run.
export const KeptPicture = ({ svg, title }) => (
  <div className="m-3 max-h-[32rem] overflow-auto rounded-md border bg-bg">
    <img alt={title || 'The tables and how they reference each other'} src={`data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`} className="max-w-none" />
  </div>
)

const num = (v) => Number(v).toLocaleString('en-US', { maximumFractionDigits: 2 })

export function WatchView({ watch, live }) {
  return (
    <div className="mx-3 mb-3 rounded-md border bg-bg text-xs">
      <p className="border-b bg-surface2/40 px-3 py-1 text-[11px] text-muted" role={live ? 'status' : undefined}>
        {watch.readings} {watch.readings === 1 ? 'reading' : 'readings'} in {secs(watch.tookS * 1000)}, every {watch.everyS} s
      </p>
      <div className="max-h-96 overflow-auto">
        <table className="w-full">
          <thead className="sticky top-0 bg-surface2 text-left text-muted"><tr>{['', 'Column', 'First', 'Last', 'Per second', 'Readings'].map((h, i) => <th key={i} className="px-2 py-1 font-medium">{h}</th>)}</tr></thead>
          <tbody>
            {(watch.lines || []).map((l, i) => (
              <tr key={i} className="border-t">
                <td className="max-w-[260px] truncate px-2 py-0.5 font-mono" title={l.row}>{l.row}</td><td className="px-2 py-0.5 font-mono">{l.column}</td>
                <td className="px-2 py-0.5 text-right tabular-nums">{num(l.first)}</td><td className="px-2 py-0.5 text-right tabular-nums">{num(l.last)}</td>
                <td className="px-2 py-0.5 text-right tabular-nums text-primary">{l.perS ? fmtRate(l.perS) : ''}</td>
                <td className="px-2 py-0.5">{l.values.some((v) => v !== l.values[0]) ? <Spark values={l.values} width={120} height={18} /> : <span className="text-muted">no change</span>}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {!(watch.lines || []).length && <p className="px-3 py-1.5 text-muted">No numbers to follow in this result.</p>}
      {watch.more > 0 && <p className="border-t px-3 py-1 text-muted">{fmtNumber(watch.more)} more numbers were read and not kept.</p>}
    </div>
  )
}

export function openTimeline(id) {
  sendHandoff('qr-run', String(id))
  location.hash = 'queryrun'
  nudgeHandoff()
}

export function RunTable({ run }) {
  const live = run.phase && run.phase !== 'finished'
  return (
    <div className="mx-3 mb-3 overflow-auto rounded-md border bg-bg">
      <div className="flex flex-wrap items-center gap-2 border-b bg-surface2/40 px-3 py-1 text-[11px] text-muted">
        {run.scenario && <b className="text-fg">{run.scenario}</b>}
        <Badge tone={run.outcome === 'done' ? 'success' : run.outcome === 'failed' ? 'danger' : 'warning'}>{live ? run.phase : run.outcome}</Badge>
        {run.start && <Time at={run.start} />}
        <span>{fmtDuration(run.durationMs)}</span>
        {run.message && <span>{run.message}</span>}
        <span className="flex-1" />
        {run.id && !live && <button type="button" className="text-primary hover:underline" onClick={() => openTimeline(run.id)}>Open its timeline</button>}
      </div>
      <table className="w-full text-xs">
        <thead><tr className="text-left text-muted">{['Card', 'Server', 'Sessions', 'Runs', 'Failed', 'p50', 'p95', 'Errors', 'Waited for'].map((h) => <th key={h} className="px-2 py-1 font-medium">{h}</th>)}</tr></thead>
        <tbody>
          {(run.cards || []).map((c, i) => (
            <tr key={i} className="border-t align-top">
              <td className="px-2 py-1" title={c.sql}>{c.label}</td><td className="px-2 py-1">{c.server}</td>
              <td className="px-2 py-1 tabular-nums">{c.sessions}</td><td className="px-2 py-1 tabular-nums">{fmtNumber(c.completed)}</td>
              <td className={`px-2 py-1 tabular-nums ${c.failed ? 'text-danger' : ''}`}>{fmtNumber(c.failed)}</td>
              <td className="px-2 py-1 tabular-nums">{fmtDuration(c.p50Ms)}</td><td className="px-2 py-1 tabular-nums">{fmtDuration(c.p95Ms)}</td>
              <td className="px-2 py-1">{c.errors}</td>
              <td className="max-w-[320px] px-2 py-1">{live ? '' : c.waits || <span className="text-muted" title="The run read no evidence from this server, or it goes through a proxy">Not known</span>}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {(run.expect || []).map((e, i) => <p key={i} className={`border-t px-3 py-1 text-xs ${e.startsWith('Failed') ? 'text-danger' : 'text-muted'}`}>{e}</p>)}
    </div>
  )
}
