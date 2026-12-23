import { Icon } from '../../components/Icons.jsx'
import { Button } from '../../components/ui.jsx'
import { bannerOf } from '../../lib/opdShell.js'
import { useClock } from './Header.jsx'

const BOX = { info: 'bg-surface', warn: 'border-warning/40 bg-warning/10', bad: 'border-danger/40 bg-danger/10' }
const MARK = { info: ['StatusInfo', 'text-primary'], warn: ['StatusWarn', 'text-warning'], bad: ['StatusCrit', 'text-danger'] }

// Banner says what the level costs the operator, measured, and how to leave. on is
// { more, finish, continue, make, attach, retrace, budget }: what its buttons do.
export default function Banner({ state, target, level, driving = true, on = {}, now }) {
  const clock = useClock(state?.status === 'stopped')
  const b = bannerOf(state, target, now ?? clock, { level })
  if (!b) return null
  const [icon, ink] = MARK[b.tone]
  const I = Icon[icon]
  const why = 'Somebody else drives. Take over to give commands.'
  const act = (id, label, { variant = 'outline', title } = {}) => b.acts.includes(id) && (
    <Button key={id} size="sm" variant={variant} disabled={!driving} why={why} title={title} onClick={on[id]}>{label}</Button>
  )
  return (
    <div className={`flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 rounded-xl border px-3 py-2 text-xs ${BOX[b.tone]}`}>
      <I size={15} aria-hidden="true" className={`shrink-0 ${ink}`} />
      <p className="min-w-0 flex-1 basis-96 text-muted"><span className="font-semibold text-fg">{b.title}</span> {b.text}{b.back && <> <span className="tabular-nums text-fg">{b.back}</span></>}</p>
      {b.left != null && (
        <span role="progressbar" aria-label="Of the wait until it runs on by itself" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(b.left * 100)} className="h-1 w-40 shrink-0 overflow-hidden rounded-full bg-surface2">
          <span className="block h-full rounded-full bg-warning" style={{ width: `${b.left * 100}%` }} />
        </span>
      )}
      {b.acts.length > 0 && (
        <span className="flex shrink-0 flex-wrap items-center gap-2">
          {act('more', '+5 min', { title: 'Wait five minutes longer before it runs on by itself.' })}
          {act('finish', 'Finish this pass, then run', { title: 'Runs to the end of this Reconcile, shows what it returned, and lets the operator go on. The polite way to leave.' })}
          {act('continue', 'Continue', { variant: 'primary', title: 'Lets the operator run on (F8).' })}
          {act('attach', 'Attach', { variant: 'primary', title: 'Connects to the operator’s debugger. The operator goes on working.' })}
          {act('retrace', 'Trace again', { variant: 'primary', title: 'Puts the markers back with the same budget.' })}
          {act('budget', 'Double the budget and go on')}
          {act('make', 'Make debuggable…', { title: 'Builds the operator with its debugger and restarts it. Says what it changes first.' })}
        </span>
      )}
    </div>
  )
}
