// CostView: what the last run cost (app/dexmeasure_cost.go), filled when Run and measure is on.
import { Badge } from '../../ui.jsx'
import { fmtBytes, fmtDuration } from '../../../lib/dbxApi.js'
import { Queries, n0 } from './parts.jsx'
import { costCell } from '../../../lib/dbxKeep.js'
import { KeepButton } from '../KeepButton.jsx'

export const amount = (i) => (i.unit === 'bytes' ? fmtBytes(i.value) : i.unit === 'us' ? fmtDuration(i.value / 1000) : `${n0(i.value)}${i.unit ? ` ${i.unit}` : ''}`)

export function CostView({ res, tab, conn }) {
  const cost = res?.extra?.cost
  if (!cost) return <div className="p-6 text-sm text-muted">This run was not measured. Turn on Measure in the bar, then run it again.</div>
  return (
    <div className="h-full space-y-3 overflow-auto p-4 text-xs">
      <div className="flex flex-wrap items-center gap-3"><p className="text-base font-semibold text-fg">{cost.headline}</p>{tab && conn && <KeepButton cell={() => costCell({ tab, conn, res, amount })} />}</div>
      <div className="flex flex-wrap gap-3">
        {(cost.groups || []).map((g) => (
          <section key={g.title} className="min-w-[240px] rounded-lg border p-2">
            <h4 className="mb-1 font-medium text-fg">{g.title}</h4>
            <table className="w-full">
              <tbody>
                {g.items.map((i) => (
                  <tr key={i.name || i.label} className="align-baseline">
                    <td className="pr-4 text-muted" title={i.name}>{i.label}</td>
                    <td className="text-right tabular-nums">{i.hot ? <Badge tone="warning">{amount(i)}</Badge> : amount(i)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </section>
        ))}
      </div>
      {(res.warnings || []).length > 0 && (
        <section>
          <h4 className="font-medium text-fg">Warnings</h4>
          {res.warnings.map((w, i) => <p key={i} className="text-muted">{w}</p>)}
        </section>
      )}
      {(cost.notes || []).map((n, i) => <p key={i} className="max-w-3xl text-muted">{n}</p>)}
      <Queries list={cost.queries} />
    </div>
  )
}
