import { useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button } from '../../components/ui.jsx'
import { asksText } from '../../lib/opsShell.js'
import { Cmd, Fold, Panel, Row } from './bits.jsx'

const FEW = 4

export function Ask({ ctx, ask }) {
  const z = ctx.fmt.inZone
  return (
    <>
      <span className="font-semibold">{z(ask.what)}</span>{ask.why && <span className="text-muted"> {z(ask.why)}</span>}
      {ask.cost && <div className="text-xs text-muted">What it costs: {z(ask.cost)}</div>}
      <Cmd ctx={ctx} text={ask.cmd} />
    </>
  )
}

// AskButton copies everything that is missing as one message, written by the server (GET ask).
export function AskButton({ ctx, variant = 'outline' }) {
  const [busy, setBusy] = useState(false)
  const run = async () => {
    setBusy(true)
    let text = ''
    try { text = (await ctx.api.ask())?.text || '' } catch { /* written here instead */ }
    await ctx.copy(text || asksText(ctx.report.missing), 'The request is copied: the commands, and why each is asked for.')
    setBusy(false)
  }
  return <Button size="sm" variant={variant} disabled={busy} onClick={run}><Icon.Copy size={13} /> Copy as a request for the customer</Button>
}

// MissingCard: what the capture cannot tell, what that costs the reading, and how to get it.
export default function MissingCard({ ctx, id = 'ops-cannot' }) {
  const { missing = [], coverage } = ctx.report
  const [all, setAll] = useState(false)
  const errors = coverage?.errors || []
  if (!missing.length && !errors.length) return null
  const shown = all ? missing : missing.slice(0, FEW)
  return (
    <Panel id={id} title="This capture cannot tell you" sub="What is missing, what it costs the reading, and how to get it." pad={false} className="scroll-mt-4">
      {shown.map((a, i) => <Row key={i}><Ask ctx={ctx} ask={a} /></Row>)}
      {errors.length > 0 && <Row><Fold title={`The collector itself failed to read ${errors.length === 1 ? 'one thing' : `${errors.length} things`}`}><div className="space-y-2.5">{errors.map((a, i) => <div key={i}><Ask ctx={ctx} ask={a} /></div>)}</div></Fold></Row>}
      <div className="flex flex-wrap items-center gap-2 px-4 py-2.5">
        {missing.length > 0 && <AskButton ctx={ctx} />}
        {missing.length > FEW && <Button size="sm" variant="ghost" aria-expanded={all} onClick={() => setAll((v) => !v)}>{all ? 'Show fewer' : `Show all ${missing.length}`}</Button>}
      </div>
    </Panel>
  )
}
