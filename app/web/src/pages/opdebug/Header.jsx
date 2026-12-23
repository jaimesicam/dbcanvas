import { useEffect, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button, inputCls } from '../../components/ui.jsx'
import { Help } from '../../components/Tooltip.jsx'
import { LEVELS, drivingOf, operatorName, statusOf, targetName, whoText } from '../../lib/opdShell.js'
import { OPD_HELP } from '../../lib/opdHelp.js'
import Popover, { useUnder } from './Popover.jsx'

// The parts of the page's head: which operator, at which level, how it is, and who is here.

// NARROW is a button's word where its icon and title stand for it, so that the head stays one line. In a
// smaller window the buttons have a line of their own, and their words back.
export const NARROW = 'min-[1180px]:max-[1400px]:sr-only'

// useClock is the time, moving once a second while something on screen counts.
export function useClock(on) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!on) return undefined
    setNow(Date.now())
    const t = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(t)
  }, [on])
  return on ? now : Date.now()
}

const DOT = { ok: 'bg-success', warn: 'bg-warning', bad: 'bg-danger', muted: 'bg-muted' }
const INK = { ok: 'text-fg', warn: 'text-warning', bad: 'text-danger', muted: 'text-muted' }

const canStep = (t) => t?.level === 'step'
const stepWord = (t) => (canStep(t) ? 'watch, trace, step' : t.making ? 'being made debuggable' : 'watch only')

// TargetPicker lists every operator that can be watched and says which can be stepped.
export function TargetPicker({ targets, value, onChange, onNew, opened = null }) {
  const [under, toggle, close] = useUnder()
  const [q, setQ] = useState('')
  const at = under || opened
  const t = (targets || []).find((x) => x.src === value)
  const shown = (targets || []).filter((x) => `${targetName(x)} ${operatorName(x)} ${x.cr || ''} ${x.namespace || ''}`.toLowerCase().includes(q.trim().toLowerCase()))
  const group = (label, list) => list.length > 0 && (
    <div role="group" aria-label={label} className="mt-2">
      <div className="px-2 pb-1 text-[11px] text-muted">{label}</div>
      {list.map((x) => (
        <button key={x.src} type="button" aria-current={x.src === value ? 'true' : undefined} onClick={() => { close(); setQ(''); onChange(x.src) }}
          className={`flex w-full items-start gap-2 rounded-lg px-2 py-1.5 text-left hover:bg-surface2 ${x.src === value ? 'bg-primary/10' : ''}`}>
          {canStep(x) ? <Icon.Bug size={14} className="mt-0.5 shrink-0 text-primary" /> : <Icon.Eye size={14} className="mt-0.5 shrink-0 text-muted" />}
          <span className="min-w-0 flex-1">
            <span className="block truncate font-medium text-fg">{targetName(x)}</span>
            <span className="block truncate text-[11px] text-muted">{operatorName(x)}{x.cr ? ` · ${x.namespace ? `${x.namespace}/` : ''}${x.cr}` : ''}</span>
          </span>
          <span className="shrink-0 text-[11px] text-muted">{stepWord(x)}</span>
        </button>
      ))}
    </div>
  )
  return (
    <>
      <Button variant="outline" size="sm" aria-haspopup="dialog" aria-expanded={!!at} onClick={toggle} className="min-w-0 max-w-[26rem] min-[1180px]:min-w-[11rem]" title="Pick the operator to look at">
        {canStep(t) ? <Icon.Bug size={14} className="shrink-0" /> : <Icon.Eye size={14} className="shrink-0" />}
        <span className="truncate">{t ? `${targetName(t)} · ${operatorName(t)}` : 'Pick an operator'}</span>
        <Icon.Chevron size={13} className="shrink-0" />
      </Button>
      {at && (
        <Popover at={at} label="Operators" width={440} onClose={close}>
          {(targets || []).length > 6 && <input aria-label="Filter the operators" autoFocus placeholder="Filter by stack, operator or cluster" className={`${inputCls} w-full py-1 text-xs`} value={q} onChange={(e) => setQ(e.target.value)} />}
          {group('Can be stepped', shown.filter(canStep))}
          {group('Can be watched', shown.filter((x) => !canStep(x)))}
          {!shown.length && <p className="px-2 py-2 text-muted">No operator matches.</p>}
          {onNew && <div className="mt-2 border-t pt-2"><button type="button" className="flex items-center gap-1 rounded-lg px-2 py-1 text-primary hover:underline" onClick={() => { close(); onNew() }}><Icon.Plus size={13} /> New debuggable stack</button></div>}
        </Popover>
      )}
    </>
  )
}

// LevelSwitch says what each level does to the operator, on it and in its help.
export function LevelSwitch({ level, target, disabled, busy, onChange }) {
  return (
    <div className="flex shrink-0 items-center gap-1">
      <div role="radiogroup" aria-label="How closely to look" className="flex rounded-lg border bg-surface p-0.5">
        {LEVELS.map((l) => {
          const on = l.id === level
          const no = l.id !== 'watch' && !canStep(target) ? (target?.why || 'This operator runs without a debug build.') : disabled
          return (
            <button key={l.id} type="button" role="radio" aria-checked={on} disabled={!on && (!!no || !!busy)} title={no && !on ? no : l.does} onClick={() => !on && onChange(l.id)}
              className={`rounded-md px-3 py-1 text-xs transition disabled:cursor-not-allowed disabled:opacity-50 ${on ? 'bg-primary font-semibold text-primary-fg' : 'text-muted hover:text-fg'}`}>
              {l.label}<span className="sr-only">: {l.short}</span>
            </button>
          )
        })}
      </div>
      <Help text={OPD_HELP.levels} />
    </div>
  )
}

export function Status({ state, conn, now }) {
  const ticking = state?.status === 'stopped'
  const clock = useClock(ticking)
  const s = statusOf(state, conn, now ?? clock)
  return (
    <span role={ticking ? 'timer' : 'status'} aria-live="off" className="inline-flex min-w-0 items-center gap-1.5 text-xs min-[1180px]:min-w-28 min-[1180px]:flex-1">
      <span aria-hidden="true" className={`h-2 w-2 shrink-0 rounded-full ${DOT[s.tone]} ${ticking ? 'rounded-sm' : ''}`} />
      <span className={`shrink-0 font-semibold tabular-nums ${INK[s.tone]}`}>{s.text}</span>
      {s.more && <span className="truncate text-muted" title={s.more}>{s.more}</span>}
    </span>
  )
}

// Viewers is who has this session open. One drives and the others look on.
export function Viewers({ state, onTake, opened = null }) {
  const [under, toggle, close] = useUnder()
  const at = under || opened
  const all = state?.viewers || []
  if (all.length < 2) return null
  const driving = drivingOf(state)
  const nobody = !all.some((v) => v.id === state.driver)
  return (
    <span className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap text-xs">
      <button type="button" aria-haspopup="dialog" aria-expanded={!!at} onClick={toggle} className="inline-flex items-center gap-1 rounded-lg px-1.5 py-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Users size={13} />{whoText(state)}</button>
      {!driving && <Button size="sm" variant="outline" onClick={onTake} title="You give the commands from now on; the others look on. The session log says so.">Take over</Button>}
      {at && (
        <Popover at={at} label="Who is here" width={280} onClose={close}>
          <p className="pb-2 text-muted">One person drives, the others see the same. {nobody ? 'The first to give a command drives.' : ''}</p>
          <ul className="space-y-1">
            {all.map((v) => <li key={v.id} className="flex items-center gap-2"><Icon.User size={13} className="text-muted" /><span className="min-w-0 flex-1 truncate">{v.name || 'Somebody'}{v.you ? ' (you)' : ''}</span><span className="text-muted">{v.id === state.driver ? 'drives' : 'looks on'}</span></li>)}
          </ul>
        </Popover>
      )}
    </span>
  )
}
