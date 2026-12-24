import { plural, shownProblems } from '../../lib/opsShell.js'
import Account from './Account.jsx'
import Checks from './Checks.jsx'
import DBCard from './DBCard.jsx'
import Folds from './Folds.jsx'
import MissingCard from './MissingCard.jsx'
import ProblemCard from './ProblemCard.jsx'
import { Fold, Nothing, Panel, Row, linkCls } from './bits.jsx'
import { NodesBoard, SeriesStrip, StillTrue } from './parts.jsx'

// Severities: the pills over the problems. They are the page's severity chip.
function Severities({ ctx, problems }) {
  const n = (s) => problems.filter((p) => p.severity === s).length
  const list = [['critical', 'Critical'], ['warning', 'Warning'], ['note', 'Note']].filter(([s]) => n(s) > 0 || ctx.filters.severity === s)
  if (list.length < 2 && !ctx.filters.severity) return null
  const pill = (on) => `rounded-full border px-2.5 py-1 text-xs ${on ? 'border-primary/40 bg-primary/10 font-medium text-fg' : 'bg-surface text-muted hover:text-fg'}`
  return (
    <div role="group" aria-label="Severity" className="flex flex-wrap gap-1.5">
      <button type="button" aria-pressed={!ctx.filters.severity} className={pill(!ctx.filters.severity)} onClick={() => ctx.setFilter('severity', '')}>All {problems.length}</button>
      {list.map(([s, label]) => <button key={s} type="button" aria-pressed={ctx.filters.severity === s} className={pill(ctx.filters.severity === s)} onClick={() => ctx.setFilter('severity', s)}>{label} {n(s)}</button>)}
    </div>
  )
}

// Overview: the account first, then the checks, the problems, and the rest folded. A healthy capture is
// a short page: one sentence, green checks, and lines that open.
export default function Overview({ ctx }) {
  const { report } = ctx
  const open = report.problems.filter((p) => !p.aside)
  const shown = shownProblems(report, ctx.matches)
  const head = (
    <>
      <Account ctx={ctx} />
      <SeriesStrip ctx={ctx} onPick={ctx.openCompare} wait={null} />
      <Checks ctx={ctx} />
    </>
  )
  if (!open.length) {
    return (
      <div className="space-y-3.5">
        {head}
        <Folds ctx={ctx} />
        <Panel pad={false}>
          {report.nodes?.length > 0 && <Row><Fold title="Where everything runs" note={plural(report.nodes.filter((n) => n.name).length, 'node')}><NodesBoard ctx={ctx} /></Fold></Row>}
          {report.db && <Row><Fold title="The database’s own view" note={report.db.lead}><DBCard ctx={ctx} /></Fold></Row>}
          {(report.missing?.length > 0 || report.coverage?.errors?.length > 0) && <div id="ops-cannot" data-folded="1" className="scroll-mt-4"><Row><Fold title="What this capture cannot tell you" note={report.missing?.length ? plural(report.missing.length, 'thing') : 'the collector failed to read something'}><MissingCard ctx={ctx} id={null} /></Fold></Row></div>}
        </Panel>
      </div>
    )
  }
  return (
    <div className="space-y-3.5">
      {head}
      <div className="grid items-start gap-3.5 min-[1080px]:grid-cols-[minmax(0,1.5fr)_minmax(0,1fr)]">
        <div className="min-w-0 space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2"><h2 className="text-sm font-semibold">{open.length === 1 ? 'The problem' : 'Problems, most urgent first'}</h2><Severities ctx={ctx} problems={open} /></div>
          {shown.map((p) => <ProblemCard key={p.id} ctx={ctx} p={p} />)}
          {!shown.length && <Panel><Nothing>None of the {plural(open.length, 'problem')} passes what the page is set to show. <button type="button" className={linkCls} onClick={ctx.clearFilters}>Show everything</button></Nothing></Panel>}
          {shown.length > 0 && shown.length < open.length && <p className="text-xs text-muted">{plural(open.length - shown.length, 'other problem')} hidden by what the page is set to show. <button type="button" className={linkCls} onClick={ctx.clearFilters}>Show everything</button></p>}
          <Folds ctx={ctx} />
          <StillTrue ctx={ctx} wait={null} />
        </div>
        <div className="min-w-0 space-y-3.5">
          <NodesBoard ctx={ctx} />
          <DBCard ctx={ctx} />
          <MissingCard ctx={ctx} />
        </div>
      </div>
    </div>
  )
}
