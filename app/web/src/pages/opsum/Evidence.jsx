import { useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { evidenceOf } from '../../lib/opsShell.js'
import { Cite, Nothing, Panel, Row, linkCls } from './bits.jsx'

const lower = (t) => (/^[A-Z][a-z]/.test(t) ? t[0].toLowerCase() + t.slice(1) : t)

// Evidence: what a step of a problem rests on: each claim with its file, its line and the text it was read
// from. A step that no line of the capture shows says so.
export default function Evidence({ ctx, p, step, start = false }) {
  const [all, setAll] = useState(start)
  const s = p.steps[step]
  const every = evidenceOf(p)
  const shown = all ? every : every.filter((e) => e.step === step)
  return (
    <Panel id="ops-evidence" pad={false} className="scroll-mt-4" title={all ? 'All the evidence' : `Evidence for: ${lower(s?.title || p.title)}`} sub="Each claim names its file and line. The marked text is what the claim was read from."
      action={every.length > (all ? 0 : shown.length) && <Button size="sm" variant="outline" aria-pressed={all} onClick={() => setAll((v) => !v)}>{all ? 'Only this step' : `Show all ${every.length}`}</Button>}>
      {!all && s?.trust === 'inferred' && <Row className="text-xs text-muted">This step is inferred{s.rule ? <> by the rule <span className="font-mono text-[11px] text-fg">{s.rule}</span></> : ''}{shown.length ? ', from these facts:' : ' from the steps before it.'}</Row>}
      {!all && s?.trust === 'missing' && <Row className="text-xs text-muted">The capture does not hold this. “What would settle it” says how to get it.</Row>}
      {shown.map((e, i) => (
        <Row key={i}>
          {all && (i === 0 || shown[i - 1].step !== e.step) && <div className="mb-1 text-[11px] text-muted">{p.steps[e.step].title}</div>}
          <Cite ctx={ctx} cite={e.at ? e : { ...e, at: p.steps[e.step].at }} />
        </Row>
      ))}
      {!shown.length && s?.trust === 'recorded' && <Nothing>No line was kept for this step.{s.obj && <> <button type="button" className={linkCls} onClick={() => ctx.openObject(s.obj)}>Open {s.obj.kind} {s.obj.name}</button></>}</Nothing>}
    </Panel>
  )
}
