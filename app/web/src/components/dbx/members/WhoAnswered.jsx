import { Time } from '../../../lib/time.js'
import { whoText } from './lib.js'

// WhoAnswered: which server behind a proxy or a set took the statement, beside the result's time.
export function WhoAnswered({ who }) {
  if (!who) return null
  return (
    <span className={who.behind ? 'text-warning' : ''} title={`${whoText(who)}${who.server ? `: ${who.server}` : ''}. ${who.how}`}>
      · {who.guess ? 'probably ' : ''}{who.label}{who.behind && who.lag ? `, ${who.lag}` : ''}
    </span>
  )
}

// WhoList: which server took each statement this tab has run, the latest first (the Messages view).
export function WhoList({ steps }) {
  const list = (steps || []).filter((s) => s.who).slice(-20).reverse()
  if (!list.length) return null
  return (
    <aside aria-label="Who answered" className="w-72 shrink-0 overflow-auto border-l p-3 text-xs">
      <h3 className="mb-2 font-semibold">Who answered</h3>
      <ul className="space-y-2">
        {list.map((s) => (
          <li key={s.id} title={s.who.how}>
            <div className="flex items-baseline gap-1.5">
              <span className={`min-w-0 flex-1 truncate font-medium ${s.who.behind ? 'text-warning' : ''}`}>{s.who.guess ? 'probably ' : ''}{s.who.label}</span>
              <span className="shrink-0 text-muted"><Time at={s.at} format="time" /></span>
            </div>
            <div className="text-muted">{[s.who.role, s.who.role !== 'primary' && s.who.lag, s.who.hostgroup && `hostgroup ${s.who.hostgroup}`, s.who.rule && `rule ${s.who.rule}`].filter(Boolean).join(' · ')}</div>
            <div className="truncate font-mono text-[11px] text-muted">{s.sql}</div>
          </li>
        ))}
      </ul>
    </aside>
  )
}
