import { useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button, Card } from '../../components/ui.jsx'
import { sendHandoff } from '../../lib/handoff.js'
import { operatorName, targetName } from '../../lib/opdShell.js'
import MakeDebuggable from './MakeDebuggable.jsx'

export const newStack = () => { sendHandoff('stk-new-template', 'k3d-pxc-operator-debug'); location.hash = 'stacks' }

// Empty is the page with no operator to step: what runs without a debug build, each with a way to
// make it debuggable and one to watch it as it is, and how to start a new one.
export default function Empty({ ctx = {}, targets = [], error = '', onWatch, onReload }) {
  const [making, setMaking] = useState('')
  const plain = targets.filter((t) => t.level !== 'step')
  return (
    <div className="mx-auto w-full max-w-4xl space-y-4 overflow-auto py-2">
      {error && <p role="alert" className="flex flex-wrap items-center gap-2 rounded-xl border border-danger/40 bg-danger/10 px-3 py-2 text-xs text-danger">The operators could not be listed: {error} <Button size="sm" variant="outline" onClick={onReload}>Try again</Button></p>}
      {plain.length > 0 && (
        <Card title="Operators running without a debug build" subtitle="Each can be watched as it is. To trace or step one, make it debuggable first.">
          <ul className="-my-2 divide-y">
            {plain.map((t) => (
              <li key={t.src} className="py-2.5">
                <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
                  <Icon.Kubernetes size={16} className="shrink-0 text-muted" />
                  <span className="min-w-0 flex-1 basis-56"><span className="block truncate text-sm font-medium text-fg">{targetName(t)}</span><span className="block truncate text-xs text-muted">{operatorName(t)}{t.cr ? ` · ${t.namespace ? `${t.namespace}/` : ''}${t.cr}` : ''}</span></span>
                  <Button size="sm" variant="outline" onClick={() => onWatch(t.src)} title="Its passes, errors and loops, read from its metrics and log. Nothing is changed."><Icon.Eye size={13} /> Watch</Button>
                  {(t.canMake || t.making) && <Button size="sm" aria-expanded={making === t.src} onClick={() => setMaking(making === t.src ? '' : t.src)}><Icon.Bug size={13} /> {t.making ? 'Being made debuggable' : 'Make debuggable'}</Button>}
                </div>
                {!t.canMake && !t.making && t.why && <p className="mt-1 pl-7 text-xs text-muted">{t.why}</p>}
                {making === t.src && <div className="mt-2 pl-7"><MakeDebuggable ctx={ctx} target={t} onClose={() => setMaking('')} onDone={onReload} /></div>}
              </li>
            ))}
          </ul>
        </Card>
      )}
      <Card title={targets.length ? 'Or start a new one' : error ? 'Start a new one' : 'No operator is running'} subtitle="A stack whose operator runs under its debugger from the start.">
        <div className="space-y-3 text-sm text-muted">
          <p>The page reads what a Kubernetes operator does: every pass over your cluster, why it ran, what it read and wrote. With a debug build it can also trace a pass and stop inside it.</p>
          <p>In a stack’s design, select a <span className="font-medium text-fg">K3D cluster</span> with a Percona operator, for PXC, Percona Server, MongoDB or PostgreSQL, and tick <span className="font-medium text-fg">Run the operator under Delve</span> (Delve is Go’s debugger). A running cluster can be made debuggable later, from here. The cluster comes up as usual either way.</p>
          <div className="flex flex-wrap gap-2">
            <Button size="sm" onClick={newStack} title="Opens New stack with the debuggable PXC operator template chosen: name it and deploy."><Icon.Plus size={14} /> New debuggable stack</Button>
            <Button size="sm" variant="outline" onClick={() => { location.hash = 'stacks' }}><Icon.Stacks size={14} /> Open Stacks</Button>
          </div>
        </div>
      </Card>
    </div>
  )
}
