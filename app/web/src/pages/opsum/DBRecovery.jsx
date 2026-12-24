import { useEffect, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { Cmd, Fold, Panel, Tone } from './bits.jsx'

// DBRecovery: which member to start from and why, and the operator's documented steps with this cluster's
// names in them. Commands to copy: this page never runs one.

const HAND = /^By hand/

export function recoveryText(v) {
  const r = v.recover
  const lines = [`Recovery of ${v.title}`, r.why, '']
  r.steps.forEach((s, i) => lines.push(`${i + 1}. ${s.title}`, ...(s.text ? [`   ${s.text}`] : []), ...(s.cmd ? s.cmd.split('\n').map((l) => `   ${l}`) : []), ''))
  const doc = r.steps.find((s) => s.doc)?.doc
  if (doc) lines.push(`Documentation: ${doc}`)
  return lines.join('\n').trimEnd()
}

function Steps({ ctx, steps, from = 1 }) {
  return (
    <ol className="space-y-4" start={from}>
      {steps.map((s, i) => (
        <li key={`${s.title}${i}`} className="flex gap-3">
          <span aria-hidden="true" className="flex h-6 w-6 shrink-0 items-center justify-center rounded-full bg-primary/15 text-xs font-semibold text-primary">{from + i}</span>
          <div className="min-w-0 flex-1">
            <div className="text-[13px] font-medium">{s.title}</div>
            {s.text && <p className="text-xs text-muted">{ctx.fmt.inZone(s.text)}</p>}
            <Cmd ctx={ctx} text={s.cmd} label={`the command of step ${from + i}`} />
          </div>
        </li>
      ))}
    </ol>
  )
}

export default function DBRecovery({ ctx, v, asked = 0 }) {
  const r = v.recover
  const [open, setOpen] = useState(!!r?.needed)
  useEffect(() => { if (asked) setOpen(true) }, [asked])
  if (!r) return null
  const steps = r.steps || []
  const cut = steps.findIndex((s) => HAND.test(s.title))
  const first = cut < 0 ? steps : steps.slice(0, cut), hand = cut < 0 ? [] : steps.slice(cut)
  const doc = steps.find((s) => s.doc)?.doc
  return (
    <Panel id={`ops-recovery-${v.cluster}`} className="scroll-mt-4" title={r.needed ? 'How to bring it back' : 'If every member stops'}
      sub="The operator’s documented steps, with this cluster’s names. Nothing is run from here."
      action={<div className="flex gap-2">{!r.needed && <Button size="sm" variant="ghost" aria-expanded={open} onClick={() => setOpen((o) => !o)}>{open ? 'Hide the steps' : 'Show the steps'}</Button>}{steps.length > 0 && <Button size="sm" variant="outline" onClick={() => ctx.copy(recoveryText(v), 'The recovery steps are copied.')}>Copy all steps</Button>}</div>}>
      <p className="text-[13px]">{r.needed && r.from && <><Tone tone="bad" className="font-semibold">Start from {r.from}.</Tone> </>}{ctx.fmt.inZone(r.why)}</p>
      {open && (
        <div className="mt-4 space-y-4">
          <Steps ctx={ctx} steps={first} />
          {hand.length > 0 && <Fold title="The long way, by hand" note="only when a member never comes as far as waiting"><div className="pt-2"><Steps ctx={ctx} steps={hand} from={first.length + 1} /></div></Fold>}
          {doc && <p className="text-xs"><a href={doc} target="_blank" rel="noreferrer" className="font-medium text-primary hover:underline">The same in the operator’s documentation</a></p>}
        </div>
      )}
    </Panel>
  )
}
