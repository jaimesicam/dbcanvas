import { Icon } from '../../components/Icons.jsx'
import { Button } from '../../components/ui.jsx'
import { ShowInStates } from '../../components/ShowInStates.jsx'
import { fmtDateTime, fmtTime } from '../../lib/time.js'

// Arrival is what Kubernetes States asked about: an object, and perhaps a change of it that the
// operator wrote. about is { object, at, by, found, looking }, found what passThatWrote answered.
const HOW = {
  traced: 'The pass that wrote it was traced: its call is in it.',
  said: 'The operator’s log of this pass names it.',
}
export default function Arrival({ about, target, plan, set, canStep, busy, onOpenPass, onStop, onReconcile, onClose }) {
  const o = about.object
  const p = about.found?.pass
  const name = `${o.kind} ${o.ns ? `${o.ns}/` : ''}${o.name}`
  const says = !about.at ? 'is handled by the code below.' : `was changed by ${about.by || 'the operator'} at ${fmtDateTime(about.at)}.`
  const found = about.looking ? 'Looking for the pass that wrote it.' : !about.at ? '' : !p ? 'No pass of that moment is known: the page was not watching then, or it is too long ago.'
    : HOW[about.found.how] || `No pass says that it wrote it. The nearest one, at ${fmtTime(p.start)}, was over ${p.object}: likely, not certain.`
  return (
    <div role="status" className="flex shrink-0 flex-wrap items-start gap-x-3 gap-y-2 rounded-xl border border-primary/30 bg-primary/10 px-3 py-2 text-xs">
      <div className="min-w-0 flex-1 basis-80">
        <p><span className="font-semibold text-fg">{name}</span> {says}</p>
        <p className="mt-0.5 text-muted">{found}{found ? ' ' : ''}{plan?.preset && canStep ? <>The code is <span className="font-medium text-fg">{plan.preset.label}</span>{plan.preset.hint ? `: ${plan.preset.hint}` : ''}. {set ? 'It stops there at the next pass; make it reconcile to have one now.' : ''}</> : null}</p>
      </div>
      {p && <Button size="sm" variant="outline" onClick={() => onOpenPass(p.id)}><Icon.Timeline size={13} /> Open the pass</Button>}
      {canStep && plan?.preset && !set && <Button size="sm" variant="outline" disabled={busy} onClick={onStop} title="The operator stops there at its next pass, and manages nothing until you continue."><Icon.Bug size={13} /> Stop there next time</Button>}
      {set && onReconcile && <Button size="sm" variant="outline" disabled={busy} onClick={onReconcile}><Icon.Both size={13} /> Reconcile now</Button>}
      <ShowInStates src={target?.src} kind={o.kind} ns={o.ns} name={o.name} tab={about.at ? 'history' : ''} at={about.at || 0} className="self-center" />
      <button type="button" aria-label="Close" onClick={onClose} className="self-center rounded p-0.5 text-muted hover:text-fg"><Icon.Close size={13} /></button>
    </div>
  )
}
