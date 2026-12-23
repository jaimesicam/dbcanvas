import { useMemo } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Card } from '../../components/ui.jsx'
import { compareSnapshots, compareWords, doingOf, sinceWords, waitWords } from '../../lib/opdGoroutines.js'
import { agoWords } from '../../lib/opdValues.js'
import { Time } from '../../lib/time.js'
import { iconBtn } from './ValueRow.jsx'

// SnapshotCompare: two snapshots, what is stuck between them. Props: { a, b, onOpen, onClose }.
// The order does not matter. A goroutine at the same place in both, with the same wait, has not
// moved; the rest is traffic.

export default function SnapshotCompare({ a, b, onOpen, onClose }) {
  const c = useMemo(() => (a && b ? compareSnapshots(a, b) : null), [a, b])
  if (!c) return null
  return (
    <Card title="Two snapshots compared" subtitle={<><Time at={c.first.at} format="time" /> and <Time at={c.then.at} format="time" />, {agoWords(c.gapMs)} apart</>}
      action={onClose && <button type="button" aria-label="Close the comparison" onClick={onClose} className={iconBtn}><Icon.Close size={15} /></button>}>
      <p className="flex items-start gap-2 text-sm text-fg" data-compare-says>
        {c.stuck.length ? <Icon.StatusWarn size={16} className="mt-0.5 shrink-0 text-warning" /> : <Icon.StatusOk size={16} className="mt-0.5 shrink-0 text-success" />}<span>{compareWords(c)}</span>
      </p>
      <div className="mt-3 grid gap-4" style={{ gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 19rem), 1fr))' }}>
        <List title="Stuck: the same place, the same wait" rows={c.stuck} onOpen={onOpen} none="None." say={(x) => [doingOf(x.row), waitWords(x.row.wait) && `waits for ${waitWords(x.row.wait)}`, sinceWords(x.row.sinceMs)].filter(Boolean).join(', ')} strong />
        <List title="Moved on" rows={c.moved} onOpen={onOpen} none="None of the operator's own work." say={(x) => x.again ? `began another pass and is in ${doingOf(x.row)} again` : `was in ${doingOf(x.was) || 'another place'}, now in ${doingOf(x.row)}`} />
        <List title="New" rows={c.fresh} onOpen={onOpen} none="None of the operator's own work." say={(x) => doingOf(x.row)} />
        <List title="Ended" rows={c.ended} none="None of the operator's own work." say={(x) => `was in ${doingOf(x.row)}`} />
      </div>
      <p className="mt-3 text-xs text-muted">{`${c.resting} are at the same place because waiting is what they do: idle workers, watches, servers and Go itself. In all, ${c.counts.moved} moved, ${c.counts.fresh} are new and ${c.counts.ended} ended.`}</p>
    </Card>
  )
}

const SHOWN = 8

function List({ title, rows, say, none, onOpen, strong }) {
  return (
    <section aria-label={title}>
      <h4 className="text-xs font-semibold text-fg">{title}{rows.length > 0 && <span className="font-normal text-muted">{` ${rows.reduce((n, x) => n + x.n, 0)}`}</span>}</h4>
      {!rows.length ? <p className="mt-1 text-xs text-muted">{none}</p> : (
        <ul className="mt-1 space-y-1.5 text-xs">
          {rows.slice(0, SHOWN).map((x) => {
            const name = `${x.row.name}${x.row.object ? ` · ${x.row.object}` : ''}${x.n > 1 ? ` ×${x.n}` : ''}`
            return (
              <li key={`${x.id}-${x.n}`} className={strong ? 'border-l-2 border-warning pl-2' : 'border-l-2 border-transparent pl-2'}>
                {onOpen ? <button type="button" className="text-left font-medium text-fg hover:text-primary hover:underline" title="Open its stack" onClick={() => onOpen(x.id)}>{name}</button> : <span className="font-medium text-fg">{name}</span>}
                <span className="block break-words text-muted">{say(x)}</span>
              </li>
            )
          })}
          {rows.length > SHOWN && <li className="pl-2 text-muted">{`and ${rows.length - SHOWN} more`}</li>}
        </ul>
      )}
    </section>
  )
}
