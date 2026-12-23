import { loopText, nameOf, nsOf } from '../../lib/opdPasses.js'
import { Time, useTimeZone } from '../../lib/time.js'
import { Icon } from '../../components/Icons.jsx'
import { ShowInStates } from '../../components/ShowInStates.jsx'
import { linkCls } from './passBits.jsx'

// Loops: an object that is changed on every pass. Something else writes the same field, and the two
// undo each other for good.
//   ctx, onShow(loop)  shows the passes over that object

export default function Loops({ ctx, onShow }) {
  useTimeZone()
  const loops = ctx.loops || []
  if (!loops.length) return null
  return (
    <ul aria-label="Loops" className="space-y-2">
      {loops.map((l, i) => {
        const t = loopText(l)
        const name = l.name ? nameOf(l.name) : nameOf(l.object)
        return (
          <li key={l.key || l.id || `${l.controller} ${l.object} ${l.field} ${i}`} className="flex items-start gap-2.5 rounded-xl border border-warning/40 bg-[color-mix(in_srgb,var(--warning)_8%,var(--surface))] px-4 py-3 text-xs">
            <Icon.StatusWarn size={16} className="mt-0.5 shrink-0 text-warning" />
            <div className="min-w-0 flex-1 space-y-1">
              <p className="text-sm font-semibold text-fg [overflow-wrap:anywhere]">Loop: {t.fields.length && t.who.length > 1 ? 'something else is fighting over ' : t.fields.length ? 'the operator keeps changing ' : 'the operator keeps changing the same thing'}{t.fields.map((f, k) => <span key={f}>{k > 0 && ', '}<code className="text-xs">{f}</code></span>)}</p>
              <p className="text-muted [overflow-wrap:anywhere]">{t.text}</p>
              {t.values.length > 1 && <p className="text-muted">It goes back and forth between {t.values.slice(0, 4).map((v, k, a) => <span key={k}>{k > 0 && (k === a.length - 1 ? ' and ' : ', ')}<code className="text-[11px] text-fg [overflow-wrap:anywhere]">{v || 'nothing'}</code></span>)}.</p>}
              {t.who.length > 1 && <p className="text-muted">Written in turn by {t.who.map((w, k) => <span key={w}>{k > 0 && (k === t.who.length - 1 ? ' and ' : ', ')}<strong className="font-semibold text-fg">{w}</strong></span>)}. Stop one of them from setting it, or put the value it wants in the custom resource.</p>}
              <p className="flex flex-wrap items-baseline gap-x-4 gap-y-1 text-[11px] text-muted">
                {l.first > 0 && <span>Since <Time at={l.first} format="time" /></span>}
                {onShow && <button type="button" className={linkCls} onClick={() => onShow(l)}>Show its passes</button>}
                {l.kind && name && <ShowInStates src={ctx.src} kind={l.kind} ns={l.ns || nsOf(l.object)} name={name} tab="history" label="Who changed it, in States" />}
              </p>
            </div>
          </li>
        )
      })}
    </ul>
  )
}
