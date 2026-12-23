import { useEffect, useMemo, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Toggle } from '../../components/ui.jsx'
import { GROUPS, MARKS, PLACES, budgetText, canStep, cycleMark, durText, kindOf, markerOf, nextKind, placesOf, statOf, plural } from '../../lib/opdPasses.js'
import { selectCls } from '../k8s/bits.jsx'
import { Section, linkCls } from './passBits.jsx'

// MapPanel: the reconcile map, the steps of one pass in order. In Trace each has its share of the
// pass and its p95; stopped, it says where the operator is. One press moves a step's marker on:
// none, trace, stop.
//   ctx, stats (stepStats of the controller's traced passes), controller, onController(name)

export default function MapPanel({ ctx, stats, controller: wanted = '', onController, open: opened }) {
  const { target, state } = ctx
  const [own, setOwn] = useState('')
  const [asked, setAsked] = useState({ of: '', controllers: null, err: '' })
  const given = target?.controllers?.length ? target.controllers : null
  const need = !given && !!ctx.src
  // The targets carry the map; one that was not parsed yet is asked for by itself.
  useEffect(() => {
    if (!need || !ctx.api?.map) return undefined
    let over = false
    ctx.api.map().then((r) => { if (!over) setAsked({ of: ctx.src, controllers: r?.controllers || [], err: '' }) }).catch((e) => { if (!over) setAsked({ of: ctx.src, controllers: [], err: e.message }) })
    return () => { over = true }
  }, [need, ctx.src]) // eslint-disable-line react-hooks/exhaustive-deps
  const controllers = given || (asked.of === ctx.src ? asked.controllers : null)
  const card = state?.status === 'stopped' ? state.stop?.pass : null
  const name = own || card?.controller || wanted
  const c = controllers?.find((x) => x.name === name) || controllers?.find((x) => x.main) || controllers?.[0]
  const level = state?.level || ctx.level || 'watch'
  const step = canStep(target)
  const places = useMemo(() => (c && card && card.controller === c.name ? placesOf(c.steps, card) : new Map()), [c, card])
  const timed = level !== 'watch' && stats?.n > 0
  const pick = (v) => { setOwn(v); onController?.(v) }

  const sub = card && places.size ? 'Where the operator is stopped now, and what is still to come.'
    : timed ? `A full bar is the whole pass. Times are the p95 of ${plural(stats.n, 'traced pass', 'traced passes')}.`
      : 'The steps of one pass, in order.'
  return (
    <Section id="opd-map" title={`Reconcile map${c?.kind ? ` · ${c.kind}` : ''}`} sub={sub}
      action={controllers?.length > 1 && (
        <select aria-label="Controller" value={c.name} onChange={(e) => pick(e.target.value)} className={`${selectCls} max-w-44`}>
          {controllers.map((x) => <option key={x.name} value={x.name}>{x.label || x.name}</option>)}
        </select>
      )}>
      {!controllers && <p className="px-4 py-3 text-xs text-muted">Reading the operator’s source…</p>}
      {controllers && !c && <p className="px-4 py-3 text-xs text-muted">{asked.err ? `The map could not be read: ${asked.err}` : 'There is no map for this operator: its source is not here. Its passes are shown all the same.'}</p>}
      {c && (
        <>
          <ol className="px-2 py-1.5">
            {(c.steps || []).map((s, i) => (
              <Step key={s.id} ctx={ctx} step={s} n={i + 1} stats={timed ? stats : null} places={places} mark={step} watch={level === 'watch'} opened={opened} />
            ))}
          </ol>
          {!c.steps?.length && <p className="px-4 pb-3 text-xs text-muted">No step of this controller is known.</p>}
          <p className="border-t px-4 py-2 text-[11px] text-muted">
            {!step ? 'This operator can only be watched, so its steps cannot be marked: that needs a debug build.'
              : <><span className="font-mono">◇</span> trace records a step and lets it run. <span className="font-mono">●</span> stop halts the operator there.{level === 'watch' ? ' Marks begin to work in Trace.' : level === 'trace' && ' Stops work in Step only.'}</>}
            {step && level === 'watch' && <> <button type="button" className={linkCls} onClick={() => (ctx.attached ? ctx.attached(() => ctx.call('level', { level: 'trace' })) : ctx.send('level', { level: 'trace' }))}>Start Trace</button></>}
          </p>
        </>
      )}
      {step && c && <Groups ctx={ctx} level={level} />}
    </Section>
  )
}

function Step({ ctx, step, n, stats, places, mark, watch, depth = 0, opened }) {
  const place = step.why ? undefined : places.get(step.id)
  const kids = step.steps || []
  const [open, setOpen] = useState(!!opened)
  // The step the operator stands in opens by itself.
  const shown = kids.length > 0 && (open || (place === 'here' && kids.some((k) => places.get(k.id) === 'here')))
  const stat = statOf(stats, step)
  const p = PLACES[place]
  const derived = step.from === 'derived'
  return (
    <li>
      <div className={`grid grid-cols-[1.75rem_minmax(0,1fr)_auto_auto] items-center gap-2 rounded-lg px-2 py-1.5 ${place === 'here' ? 'bg-warning/15' : ''}`} style={{ paddingLeft: 8 + depth * 16 }}>
        {kids.length > 0 ? (
          <button type="button" aria-expanded={shown} aria-label={`${shown ? 'Close' : 'Open'} ${step.name}: ${plural(kids.length, 'step')} inside`} onClick={() => setOpen(!shown)}
            className="inline-flex items-center gap-0.5 rounded font-mono text-[11px] text-muted hover:text-fg">
            <Icon.Chevron size={11} style={{ transform: shown ? 'none' : 'rotate(-90deg)' }} />{n}
          </button>
        ) : <span className="pl-3 font-mono text-[11px] text-muted">{n}</span>}
        <span className="min-w-0">
          <span className="flex min-w-0 flex-wrap items-baseline gap-x-1.5">
            {step.file && !step.why
              ? <button type="button" title={`${step.func}\n${step.file}:${step.line}`} onClick={() => ctx.goto({ file: step.file, line: step.line, func: step.func })} className="min-w-0 break-words text-left text-xs font-medium text-fg hover:text-primary hover:underline">{step.name}</button>
              : <span className={`min-w-0 break-words text-xs font-medium ${step.why ? 'text-muted' : 'text-fg'}`} title={step.func}>{step.name}</span>}
            {p?.word && <span className={`text-[10px] ${place === 'here' ? 'font-semibold text-fg' : 'text-muted'}`}><span aria-hidden="true">{p.sign} </span>{p.word}</span>}
            {derived && <span title="Read from the source: a call this function makes to the controller’s own methods. Nobody has checked that it is a step worth naming." className="rounded-full border border-dashed px-1.5 text-[10px] leading-4 text-muted">from the source</span>}
          </span>
          {step.why ? <span className="block text-[11px] text-muted">Not in this build: {step.why}</span>
            : step.hint && <span className="block text-[11px] leading-snug text-muted">{step.hint}</span>}
        </span>
        {stats ? (
          <span className="flex w-[5.75rem] items-center gap-2" title={stat ? `${Math.round(stat.share * 100)} % of a pass on average, p95 ${durText(stat.p95)}, from ${plural(stat.n, 'pass', 'passes')}` : 'Not traced: mark it to time it'}>
            <span className="h-1 flex-1 overflow-hidden rounded-full bg-surface2" role="img" aria-label={stat ? `${Math.round(stat.share * 100)} % of the pass` : 'not timed'}>
              {stat && <span className="block h-1 rounded-full bg-primary" style={{ width: `${Math.max(2, stat.share * 100)}%` }} />}
            </span>
            <span className="w-12 text-right font-mono text-[11px] text-fg">{stat ? durText(stat.p95) : <span className="text-muted">-</span>}</span>
          </span>
        ) : <span />}
        {mark ? <MarkButton ctx={ctx} step={step} watch={watch} /> : <span />}
      </div>
      {shown && <ol>{kids.map((k, i) => <Step key={k.id} ctx={ctx} step={k} n={`${n}.${i + 1}`} stats={stats} places={places} mark={mark} watch={watch} depth={depth + 1} />)}</ol>}
    </li>
  )
}

const LOOK = { none: 'bg-surface text-muted hover:text-fg', trace: 'border-primary/40 bg-primary/15 text-fg', stop: 'border-danger/50 bg-danger/15 font-semibold text-fg' }

export function MarkButton({ ctx, step, watch }) {
  const [busy, setBusy] = useState(false)
  const marker = markerOf(ctx.state?.markers, step)
  const kind = kindOf(marker)
  if (step.why) return <span title={`Not in this build: ${step.why}`} className="w-16 rounded-full border border-dashed py-0.5 text-center text-[11px] text-muted"><span aria-hidden="true">◌ </span>none</span>
  // Placed, but Delve could not arm it: hollow, with its reason.
  const bad = marker && !marker.verified && marker.message && !watch
  const m = MARKS[kind]
  const next = MARKS[nextKind(kind)]
  const hits = marker?.hits > 0 ? ` Reached ${plural(marker.hits, 'time')}.` : ''
  const press = async () => {
    const { cmd, args } = cycleMark(ctx.state?.markers, step)
    setBusy(true)
    try { await ctx.send(cmd, args) } finally { setBusy(false) }
  }
  return (
    <button type="button" disabled={busy || ctx.driving === false} onClick={press}
      aria-label={`${step.name}: ${kind === 'none' ? 'no marker' : m.word.toLowerCase()}. Press for ${nextKind(kind) === 'none' ? 'no marker' : next.word.toLowerCase()}.`}
      title={ctx.driving === false ? 'Somebody else drives this session: take over first' : `${bad ? `Not armed: ${marker.message}. ` : ''}${m.says}.${hits} Press for ${nextKind(kind) === 'none' ? 'no marker' : next.word.toLowerCase()}.`}
      className={`w-16 rounded-full border py-0.5 text-center text-[11px] transition disabled:cursor-not-allowed disabled:opacity-60 ${LOOK[kind]} ${bad ? 'border-dashed !bg-transparent' : ''}`}>
      {m.sign && <span aria-hidden="true">{bad ? (kind === 'stop' ? '○' : '◌') : m.sign} </span>}{m.word}
    </button>
  )
}

// Groups are the ready-made sets of trace markers, each with what it costs the operator.
export function Groups({ ctx, level }) {
  const on = ctx.state?.groups || {}
  const off = level === 'watch'
  const blocked = off || ctx.driving === false
  const trace = ctx.state?.trace
  return (
    <div className="border-t px-4 py-3">
      <h4 className="text-xs font-semibold text-fg">Record as well</h4>
      <ul className="mt-2 space-y-2.5">
        {GROUPS.map((g) => (
          <li key={g.id} className="flex items-start gap-3">
            <fieldset disabled={blocked} title={off ? 'Start Trace first' : blocked ? 'Somebody else drives this session: take over first' : undefined} className={`shrink-0 ${blocked ? 'cursor-not-allowed opacity-50' : ''}`}>
              <GroupSwitch checked={!!on[g.id]} label={g.label} onChange={(v) => ctx.send('groups', { groups: { ...on, [g.id]: v } })} />
            </fieldset>
            <span className="min-w-0 text-xs"><span className="font-medium text-fg">{g.label}</span> <span className="text-[11px] text-muted">{!on[g.id] ? 'off' : trace?.off?.includes(g.id) ? <span className="text-warning">on, in part: the budget took a marker off</span> : 'on'}</span>
              <span className="block text-[11px] leading-snug text-muted">{g.says} Cost: {g.cost.charAt(0).toLowerCase() + g.cost.slice(1)}</span></span>
          </li>
        ))}
      </ul>
      {!off && trace && (trace.tripped
        ? <p role="status" className="mt-2.5 text-[11px] text-warning">Some markers were taken off{typeof trace.tripped === 'string' ? `: ${trace.tripped.replace(/\.$/, '')}` : ': they paused the operator for too much of the time'}. Turn on fewer or raise the budget, then press Trace again above.</p>
        : <p className="mt-2.5 text-[11px] text-muted">{budgetText(trace)}</p>)}
    </div>
  )
}

// The app's switch, named for a reader that cannot see the row it stands in.
function GroupSwitch({ checked, label, onChange }) {
  return <Toggle checked={checked} onChange={onChange} name={`Record ${label}`} />
}
