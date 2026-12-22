// MeasureBar: Measure, Repeat, Watch and Try it in a transaction, in the query bar.
// CostView: the Cost result view. PlanTools: measured plan, compare, try an index.
//
// Nothing here runs a statement on its own. The one request made while typing asks for the plan of
// a write, to say how many rows it would touch (measure/Try.jsx).
import { CostView } from './measure/Cost.jsx'
import { RepeatPanel } from './measure/Repeat.jsx'
import { WatchPanel } from './measure/Watch.jsx'
import { useAcross } from './members/across.js'
import { TouchLine, TryPanel } from './measure/Try.jsx'
import { PlanTools } from './measure/Plans.jsx'
import { hasStatement } from './measure/lib.js'

export { CostView, PlanTools }

const MEASURE_WHY = {
  mysql: 'Read what each run costs: rows read, temporary tables, pages. Adds a few reads around the statement.',
  postgres: 'Read what each run costs: rows read, pages, write-ahead log. Adds a few reads around the statement, and gives a single statement a transaction of its own while it runs.',
  mongodb: 'Read what each run costs: documents and keys examined. MongoDB runs the operation a second time for this.',
}

// onLoop(runs) takes the statement to the Query Runner; without it Repeat only says where to go.
export function MeasureBar({ tab, conn, patch, onRun, say, selRef, onLoop }) {
  const open = tab.measurePanel || ''
  const across = useAcross(conn, tab, open === 'watch')
  if (!conn) return null
  const toggle = (id) => patch({ measurePanel: open === id ? '' : id })
  const ready = hasStatement(tab, conn)
  const btn = (on) => `rounded-md border px-2 py-1 text-xs hover:bg-surface2 disabled:cursor-not-allowed disabled:opacity-50 ${on ? 'border-primary bg-primary/10 text-primary' : ''}`
  const sql = conn.engine === 'mysql' || conn.engine === 'postgres'
  const props = { tab, conn, patch, selRef, say }
  const close = () => patch({ measurePanel: '' })
  return (
    <>
      {MEASURE_WHY[conn.engine] && (
        <button type="button" role="switch" aria-checked={!!tab.measure} className={btn(tab.measure)} title={MEASURE_WHY[conn.engine]}
          onClick={() => patch({ measure: !tab.measure, options: { ...tab.options, measure: !tab.measure } })}>
          Measure{tab.measure ? ' on' : ''}
        </button>
      )}
      <button type="button" className={btn(open === 'repeat')} disabled={!ready && !open} title={ready ? 'Run it several times and compare the times' : 'Write a statement first.'} onClick={() => toggle('repeat')}>Repeat</button>
      <button type="button" className={btn(open === 'watch')} disabled={!ready && !open} title={ready ? 'Run it every few seconds and see what changes' : 'Write a statement first.'} onClick={() => toggle('watch')}>Watch</button>
      {open === 'repeat' && <RepeatPanel {...props} onLoop={onLoop} onClose={close} />}
      {open === 'watch' && <WatchPanel key={tab.connectionId} {...props} onClose={close} across={across} />}
      {(sql || conn.engine === 'mongodb') && <TouchLine {...props} />}
      {tab.tried && <TryPanel {...props} onRun={onRun} />}
    </>
  )
}
