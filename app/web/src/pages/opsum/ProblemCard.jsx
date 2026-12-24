import { Fragment } from 'react'
import { plural, sinceText } from '../../lib/opsShell.js'
import { Severity } from './bits.jsx'

const CHIP = { cause: 'bg-danger/12 text-danger', risk: 'bg-warning/15 text-warning', consequence: 'bg-primary/10 text-fg' }
const ROLE = { cause: 'Cause', risk: 'What happens next', consequence: 'Consequence' }

// Chain: a problem's steps in one line. The role is on hover and for a screen reader, and the order says it.
export function Chain({ steps, z = (t) => t }) {
  if (!steps?.length) return null
  return (
    <ol className="flex flex-wrap items-center gap-1.5">
      {steps.map((s, i) => (
        <Fragment key={i}>
          {i > 0 && <li aria-hidden="true" className="text-muted">→</li>}
          <li title={`${ROLE[s.role] || 'Step'}${s.detail ? `: ${z(s.detail)}` : ''}`} className={`max-w-full rounded-full px-2.5 py-0.5 text-xs [overflow-wrap:anywhere] ${CHIP[s.role] || CHIP.consequence}`}><span className="sr-only">{ROLE[s.role]}: </span>{z(s.title)}</li>
        </Fragment>
      ))}
    </ol>
  )
}

export default function ProblemCard({ ctx, p }) {
  const chosen = ctx.selected === p.id
  const z = ctx.fmt.inZone
  const n = p.explains?.length || 0
  return (
    <article className={`ui-card relative rounded-xl border bg-surface px-4 py-3.5 shadow-sm transition hover:border-primary/50 ${chosen ? 'border-primary ring-1 ring-primary/40' : ''}`}>
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs text-muted">
        <Severity severity={p.severity} /><span>{sinceText(p, ctx.report.capturedAt, ctx.fmt)}</span>
        {n > 0 && <span className="ml-auto">explains {plural(n, 'finding')} →</span>}
      </div>
      <h3 className="mt-1 text-[15px] font-semibold leading-snug">
        {/* The button covers the card: one target, and the text of the card stays readable to all. */}
        <button type="button" data-problem={p.id} onFocus={() => ctx.setSelected(p.id)} onClick={() => ctx.openProblem(p.id)} className="text-left outline-none after:absolute after:inset-0 after:rounded-xl focus-visible:after:outline-2 focus-visible:after:outline-primary">{z(p.title)}</button>
      </h3>
      {p.detail && <p className="mt-0.5 text-[13px] text-muted">{z(p.detail)}</p>}
      {p.steps?.length > 0 && <div className="mt-2.5"><Chain steps={p.steps} z={z} /></div>}
      {(p.next?.length > 0 || p.rank) && <div className="mt-2.5 space-y-0.5 text-xs text-muted">
        {p.next?.[0] && <p><b className="font-semibold text-fg">Next:</b> {z(p.next[0].title)}</p>}
        {p.rank && <p><b className="font-semibold text-fg">Why it is here in the list:</b> {z(p.rank)}</p>}
      </div>}
    </article>
  )
}
