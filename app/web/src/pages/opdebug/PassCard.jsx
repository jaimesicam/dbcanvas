import { Icon } from '../../components/Icons.jsx'
import { Panel } from '../../components/DebugPanel.jsx'
import { ShowInStates } from '../../components/ShowInStates.jsx'
import { Time } from '../../lib/time.js'
import { STEP_WORD, howWord, passSteps, usText } from '../../lib/opdStep.js'
import { link } from './stepParts.jsx'

// PassCard is the pass the operator is stopped in: which object, why it ran, which pass it is, how far
// the operator is behind the resource, and the steps before this one with their times.

const DOT = { done: 'bg-success', here: 'bg-warning', before: 'bg-muted', todo: 'border border-muted' }

export default function PassCard({ ctx, className = '' }) {
  const { stop, live } = ctx
  const card = stop?.pass
  const controller = (ctx.target?.controllers || ctx.controllers || []).find((c) => c.name === card?.controller && c.steps)
  const steps = passSteps(card, controller)
  const [ns, name] = String(card?.object || '').split('/')
  const behind = card?.generation > 0 && card.observed > 0 && card.observed < card.generation
  const why = card?.why || {}
  const rows = card ? [
    ['Object', <span key="o" className="break-all">{card.object || 'not known'}{card.kind && <span className="block text-[11px] text-muted">{card.kind}</span>}</span>],
    ['Why it ran', <span key="w">{why.text || 'not known'}{why.how && why.kind !== 'unknown' && <span className="text-muted"> ({howWord(why.how)})</span>}
      {why.candidates?.length > 1 && <span className="block text-[11px] text-muted">Could also be: {why.candidates.filter((c) => c !== why.text).join(', ')}</span>}</span>],
    ['Started', <span key="s">{card.start ? <Time at={card.start} format="time" /> : 'before the debugger was attached'}{card.n ? `, pass ${card.n} of this session` : ''}</span>],
    ['Generation', card.generation ? <span key="g">{card.generation}{card.observed ? `, observed ${card.observed}` : ''}{behind && <span className="block text-[11px] text-warning">The operator has not finished with the latest change yet.</span>}</span> : null],
    ['State', card.state || null],
  ].filter(([, v]) => v) : []
  return (
    <Panel id="pass" title="This pass" className={`shrink-0 ${className}`} bodyClass="overflow-auto"
      action={card && ctx.src && ns && name && card.kind ? <ShowInStates src={ctx.src} kind={card.kind} ns={ns} name={name} label="In States" /> : null}>
      {!card ? (
        <p className="p-3 text-xs text-muted">{stop ? 'It is not stopped inside a reconcile, so there is no pass to show.' : 'When the operator is stopped inside a pass, this says which object it is for and why it ran.'}</p>
      ) : (
        <>
          <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-2 gap-y-1 px-3 py-2.5 text-xs">
            {rows.map(([k, v]) => <div key={k} className="contents"><dt className="text-muted">{k}</dt><dd className="min-w-0 text-fg">{v}</dd></div>)}
          </dl>
          {steps.length > 0 && (
            <ol aria-label="Steps of this pass" className="border-t px-1.5 py-1.5">
              {steps.map((s, i) => (
                <li key={`${s.id}${i}`} aria-current={s.state === 'here' ? 'step' : undefined} className={`flex items-center gap-2 rounded-lg px-2 py-1 text-xs ${s.state === 'here' ? 'bg-warning/15' : ''}`}>
                  <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${s.err ? 'bg-danger' : DOT[s.state]}`} />
                  {s.file ? <button type="button" onClick={() => ctx.goto({ file: s.file, line: s.line, func: s.func })} title={`${s.file}:${s.line}`} className={`min-w-0 flex-1 truncate text-left hover:underline ${s.state === 'here' ? 'font-semibold text-fg' : s.state === 'todo' ? 'text-muted' : 'text-fg'}`}>{s.name}</button>
                    : <span className="min-w-0 flex-1 truncate text-fg">{s.name}</span>}
                  <span className="sr-only">{STEP_WORD[s.state]}</span>
                  <span className={`shrink-0 text-[11px] tabular-nums ${s.err ? 'text-danger' : 'text-muted'}`} title={s.err || STEP_WORD[s.state]}>{s.err ? `failed ${usText(s.durUs)}` : s.state === 'here' ? 'here' : s.state === 'done' ? usText(s.durUs) : ''}</span>
                </li>
              ))}
            </ol>
          )}
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t px-3 py-1.5">
            {card.frame > 0 && ctx.frame !== card.frame && <button type="button" className={link} onClick={() => ctx.setFrame(card.frame)}>Go to Reconcile</button>}
            {card.id && <button type="button" className={link} onClick={() => ctx.openPass(card.id)}>Open the pass</button>}
            {live && steps.some((s) => s.state === 'done') && <span className="text-[11px] text-muted" title="A stop holds the clock: the step it happens in has no real time."><Icon.Timeline size={11} className="inline" /> times before this stop</span>}
          </div>
        </>
      )}
    </Panel>
  )
}
