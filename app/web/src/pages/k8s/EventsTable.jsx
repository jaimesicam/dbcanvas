import { useMemo, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { fmtDateTime, useTimeZone, inZone } from '../../lib/time.js'
import { foldEvents, whoOf, countOf, spanText, plural } from '../../lib/k8sLogs.js'

// EventsTable is the Kubernetes events of a scope, one row for each reason and object, with how
// often it came and when. Normal ones and the probe failures of a cluster that was still coming
// up are folded: neither is news.
//
//   data             the answer of /api/k8sstates/events, null before it arrives
//   onSelect(uid)    select the object; onAt(ms, uid) open the stream at a moment

const PAGE = 30

// Bar is when it happened: one column for each slice of the window, its darkness how often.
function Bar({ row, max, tone, from, to }) {
  const n = row.buckets?.length || 0
  const peak = Math.max(1, ...(row.buckets || []))
  return (
    <span className="flex h-3 flex-1 items-end gap-px" title={`${plural(row.count, 'time')}${row.spread ? '. The cluster kept only the first time, the last time and the count, so the bar spreads them evenly.' : ''}`}>
      {n > 1 ? row.buckets.map((v, i) => (
        <span key={i} className="min-w-px flex-1 rounded-[1px]" style={{ height: v ? `${Math.max(25, (v / peak) * 100)}%` : 1, background: v ? tone : 'var(--border)' }} />
      )) : <span className="h-1 self-center rounded-full" style={{ width: `${Math.max(3, (row.count / Math.max(1, max)) * 100)}%`, background: tone }} />}
      <span className="sr-only">{spanText(from, to)}</span>
    </span>
  )
}

function Group({ row, max, data, tone, onSelect, onAt }) {
  const [open, setOpen] = useState(false)
  const many = row.members.length > 1
  const more = many || row.messages?.length > 1
  return (
    <li className="border-b border-border/60 px-3 py-2 last:border-b-0">
      <div className="flex items-baseline gap-2 text-xs">
        <span className="shrink-0 font-semibold text-fg">{row.reason}</span>
        {!many && row.uid && onSelect
          ? <button type="button" onClick={() => onSelect(row.uid)} title={`Select ${row.kind} ${row.name}`} className="min-w-0 truncate text-primary hover:underline">{whoOf(row)}</button>
          : <span className="min-w-0 truncate text-muted" title={row.name}>{whoOf(row)}</span>}
        <span className="ml-auto shrink-0 font-mono text-[11px] text-fg">×{Number(row.count || 0).toLocaleString('en-US')}</span>
      </div>
      <p className="mt-0.5 text-[11px] leading-snug text-muted [overflow-wrap:anywhere]">{row.message}</p>
      <div className="mt-1 flex items-center gap-2">
        <Bar row={row} max={max} tone={tone} from={data.from} to={data.to} />
        <button type="button" disabled={!onAt} onClick={() => onAt?.(row.last, row.uid)} title={`Last at ${fmtDateTime(row.last)}. Open the stream there.`}
          className="shrink-0 font-mono text-[10px] text-muted enabled:hover:text-fg enabled:hover:underline">{spanText(row.first, row.last)}</button>
        {more && (
          <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} title={open ? 'Less' : 'Each of them'} className="shrink-0 rounded p-0.5 text-muted hover:bg-surface2 hover:text-fg">
            <Icon.Chevron size={12} style={{ transform: open ? 'rotate(180deg)' : 'none' }} />
          </button>
        )}
      </div>
      {open && (
        <ul className="mt-1.5 space-y-1 border-l pl-2 text-[11px] text-muted">
          {many ? row.members.map((g) => (
            <li key={g.key} className="flex gap-2">
              <button type="button" disabled={!g.uid || !onSelect} onClick={() => onSelect(g.uid)} className="min-w-0 truncate enabled:text-primary enabled:hover:underline">{g.name}</button>
              <span className="ml-auto shrink-0 font-mono">×{g.count} · {spanText(g.first, g.last)}</span>
            </li>
          )) : row.messages.map((x) => (
            <li key={x.text} className="flex gap-2"><span className="min-w-0 [overflow-wrap:anywhere]">{x.text}</span><span className="ml-auto shrink-0 font-mono">×{x.count}</span></li>
          ))}
        </ul>
      )}
    </li>
  )
}

function Section({ rows, ...rest }) {
  const [all, setAll] = useState(false)
  const shown = all ? rows : rows.slice(0, PAGE)
  return (
    <>
      <ul>{shown.map((r) => <Group key={r.key} row={r} {...rest} />)}</ul>
      {rows.length > PAGE && !all && <button type="button" onClick={() => setAll(true)} className="px-3 py-1.5 text-xs text-primary hover:underline">Show {rows.length - PAGE} more</button>}
    </>
  )
}

// Fold is a line that says what is under it.
function Fold({ text, detail, children }) {
  const [open, setOpen] = useState(false)
  return (
    <div className="border-t">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex w-full items-center gap-1.5 px-3 py-2 text-left text-xs text-muted hover:bg-surface2 hover:text-fg">
        <Icon.Chevron size={12} className="shrink-0" style={{ transform: open ? 'none' : 'rotate(-90deg)' }} />
        <span className="min-w-0">{text}</span>
      </button>
      {open && <>{detail && <p className="px-3 pb-1 text-[11px] text-muted">{detail}</p>}{children}</>}
    </div>
  )
}

const reasons = (rows) => {
  const names = [...new Set(rows.map((r) => r.reason))]
  return names.length > 3 ? `${names.slice(0, 3).join(', ')} and ${names.length - 3} more` : names.join(', ')
}

export default function EventsTable({ data, onSelect, onAt }) {
  useTimeZone()
  const { warnings, starting, normal } = useMemo(() => foldEvents(data?.groups), [data])
  if (!data) return <p className="p-3 text-xs text-muted">Reading the events…</p>
  const rest = { max: data.max || 1, data, onSelect, onAt }
  return (
    <div>
      {warnings.length === 0
        ? <p className="px-3 py-2.5 text-xs text-muted">{starting.length || normal.length ? 'No warnings.' : 'No events in this time.'}</p>
        : <Section rows={warnings} tone="var(--warning)" {...rest} />}
      {starting.length > 0 && (
        <Fold text={`${plural(countOf(starting), 'probe failure')} while starting, not counted as ${countOf(starting) === 1 ? 'a warning' : 'warnings'}`} detail={data.startupNote}>
          <Section rows={starting} tone="var(--muted)" {...rest} />
        </Fold>
      )}
      {normal.length > 0 && (
        <Fold text={`${plural(countOf(normal), 'normal event')} (${reasons(normal)})`}>
          <Section rows={normal} tone="var(--muted)" {...rest} />
        </Fold>
      )}
      {data.note && <p className="border-t px-3 py-2 text-[11px] text-muted">{inZone(data.note)}</p>}
    </div>
  )
}
