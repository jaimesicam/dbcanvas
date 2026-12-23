import { useEffect, useMemo, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { ShowInStates } from '../../components/ShowInStates.jsx'
import { fmtTime, timeHover, useTimeZone } from '../../lib/time.js'
import { opdCallDiff, opdCallName, opdIsWrite, opdStatesRef, opdUs } from '../../lib/opdPass.js'
import DiffView from './DiffView.jsx'
import { Head, PlaceLink, box, copyText } from './passParts.jsx'

// RowDetail is one row of a waterfall in full: a call (what was sent against what was there, the
// statement, the error), a step (the values its marker read) or a gap.
// Props: { ctx, row, pass, stop: { can, why, set, on }, plain } (plain: no card round it).

const small = 'inline-flex items-center gap-1 rounded-lg border px-2 py-1 text-xs hover:bg-surface2 disabled:cursor-not-allowed disabled:opacity-50'
const pre = 'overflow-auto whitespace-pre-wrap px-3 py-2 font-mono text-[11px] leading-[18px] [overflow-wrap:anywhere]'

export function CallBody({ call }) {
  const diff = useMemo(() => opdCallDiff(call), [call])
  const isWrite = opdIsWrite(call)
  const views = isWrite ? [
    (diff.length > 0 || call.noop) && ['diff', 'What it changed'],
    call.sent && ['sent', call.verb === 'Patch' || call.verb === 'StatusPatch' ? 'The object sent' : 'Whole object sent'],
    call.before && ['before', 'What was there'],
  ].filter(Boolean) : call.sent || call.before ? [['read', 'The object']] : []
  const [pick, setPick] = useState('')
  const view = views.some(([id]) => id === pick) ? pick : views[0]?.[0]
  return (
    <>
      {call.err && <p className="border-b bg-danger/10 px-4 py-2 text-xs text-danger [overflow-wrap:anywhere]"><strong>It failed: </strong>{call.err}</p>}
      {call.group === 'api' && call.text && <p className="border-b bg-warning/10 px-4 py-2 text-xs">{call.text}</p>}
      {call.group !== 'api' && call.text && (
        <pre tabIndex={0} aria-label={call.group === 'db' ? 'The statement' : 'The command'} className={`max-h-72 ${pre}`}>{call.text}</pre>
      )}
      {views.length > 1 && (
        <div role="group" aria-label="What to show" className="flex flex-wrap gap-1 px-3 pt-2 text-xs">
          {views.map(([id, label]) => <button key={id} type="button" aria-pressed={view === id} onClick={() => setPick(id)} className={`rounded-full border px-2.5 py-0.5 ${view === id ? 'border-primary/30 bg-primary/15 text-primary' : 'text-muted hover:bg-surface2'}`}>{label}</button>)}
        </div>
      )}
      {view === 'diff' && (call.noop && !diff.some((l) => l.op === '+' || l.op === '-')
        ? <p className="px-4 py-2 text-xs text-muted">It was sent as it already was, so the cluster changed nothing.</p>
        : <DiffView diff={diff} label={`${opdCallName(call)}: what differs`} />)}
      {view && view !== 'diff' && <pre tabIndex={0} aria-label={views.find(([id]) => id === view)[1]} className={`max-h-[26rem] ${pre}`}>{view === 'sent' ? call.sent : view === 'before' ? call.before : call.sent || call.before}</pre>}
      {isWrite && !views.length && !call.err && !call.text && <p className="px-4 py-2 text-xs text-muted">{call.verb === 'Delete' ? 'The object was deleted. There is nothing to compare.' : 'The object it sent was not recorded.'}</p>}
      {call.group === 'api' && !isWrite && !views.length && !call.err && <p className="px-4 py-2 text-xs text-muted">A read. The operator’s own cache may have answered it without asking the API server.</p>}
    </>
  )
}

export function CallActions({ ctx, call, stop }) {
  const ref = opdStatesRef(call)
  return (
    <div className="flex flex-wrap items-center gap-2 border-t px-4 py-2">
      {call.file && <button type="button" className={small} title={`${call.file}:${call.line}`} onClick={() => ctx.goto?.({ file: call.file, line: call.line, func: call.func })}>Open the line that {opdIsWrite(call) ? 'sent' : 'made'} it</button>}
      {call.kubectl && <button type="button" className={small} onClick={() => copyText(ctx, call.kubectl, 'The kubectl line is copied.')}>Copy as kubectl</button>}
      {call.group !== 'api' && call.text && <button type="button" className={small} onClick={() => copyText(ctx, call.text)}>Copy the {call.group === 'db' ? 'statement' : 'command'}</button>}
      {stop && <StopButton stop={stop} />}
      {ref && ctx.src && <ShowInStates src={ctx.src} {...ref} at={call.start ? call.start + Math.max(0, call.durUs) / 1000 : 0} />}
    </div>
  )
}

export function StopButton({ stop, primary = false }) {
  const text = stop.on ? 'Stops here next time' : 'Stop here next time'
  const title = stop.on ? 'There is a stop here for this object already.' : stop.can ? 'Stop the operator here the next time it reconciles this object. Nothing in the cluster is managed while it is stopped.' : stop.why
  if (primary) return <Button size="sm" disabled={!stop.can || stop.on} title={title} onClick={stop.set}>{text}</Button>
  return <button type="button" className={small} disabled={!stop.can || stop.on} title={title} onClick={stop.set}>{text}</button>
}

const When = ({ row, pass }) => {
  useTimeZone()
  const at = pass ? pass.start + row.startUs / 1000 : 0
  return <>{at ? <time title={timeHover(at)}>{fmtTime(at)}</time> : ''}, {opdUs(row.startUs) || '0 µs'} into the pass, {row.running ? 'still running' : row.lost ? 'its end was not seen: its marker was taken off meanwhile' : `took ${opdUs(row.durUs)}`}</>
}

export default function RowDetail({ ctx, row, pass, stop, plain }) {
  const s = row?.src
  const cls = plain ? 'min-w-0' : `min-w-0 overflow-hidden ${box}`
  if (!row) return <div className={`${box} px-4 py-6 text-center text-xs text-muted`}>Pick a row to see what it read, sent or waited for.</div>
  if (row.type === 'gap') {
    return (
      <section aria-label="The row in full" className={cls}>
        <Head title={`${opdUs(row.durUs)} between markers`} sub={<When row={row} pass={pass} />} />
        <p className="px-4 py-3 text-xs leading-5 text-muted">No marker covers this time: it is {row.note}. It can be the operator’s own work, or a wait nothing here watches. To see inside it, switch on the database and command markers, or mark a function of this step in the reconcile map.</p>
      </section>
    )
  }
  if (row.type === 'step') {
    return (
      <section aria-label="The row in full" className={cls}>
        <Head title={row.name} sub={<When row={row} pass={pass} />} />
        {s.err && <p className="border-b bg-danger/10 px-4 py-2 text-xs text-danger [overflow-wrap:anywhere]"><strong>It returned an error: </strong>{s.err}</p>}
        {s.values?.length > 0 ? (
          <dl className="max-h-80 overflow-auto px-4 py-2 text-xs">
            {s.values.map((v, i) => (
              <div key={`${v.name}${i}`} className="grid grid-cols-[minmax(0,2fr)_minmax(0,3fr)] gap-3 border-b py-1 last:border-b-0">
                <dt className="font-mono text-[11px] text-muted [overflow-wrap:anywhere]" title={v.type}>{v.name}</dt>
                <dd className="whitespace-pre-wrap font-mono text-[11px] [overflow-wrap:anywhere]">{v.value}</dd>
              </div>
            ))}
          </dl>
        ) : <p className="px-4 py-2 text-xs text-muted">{row.kids ? `Its marker read no value. It made ${row.kids} ${row.kids === 1 ? 'call or step' : 'calls and steps'}, listed under it.` : 'Its marker read no value.'}</p>}
        <div className="flex flex-wrap items-center gap-2 border-t px-4 py-2">
          {s.file && <button type="button" className={small} title={`${s.file}:${s.line}`} onClick={() => ctx.goto?.({ file: s.file, line: s.line, func: s.func })}>Open its code</button>}
          {stop && <StopButton stop={stop} />}
          {s.func && <span className="min-w-0 truncate font-mono text-[11px] text-muted" title={s.func}>{s.func}</span>}
        </div>
      </section>
    )
  }
  return (
    <section aria-label="The row in full" className={cls}>
      <Head title={opdCallName(s)} sub={<>{s.ns && `${s.ns}, `}<When row={row} pass={pass} /></>} />
      <CallBody call={s} />
      <CallActions ctx={ctx} call={s} stop={stop} />
      {s.file && <div className="border-t px-4 py-1.5"><PlaceLink ctx={ctx} at={s} /></div>}
    </section>
  )
}

// LazyCall is a call of a pass that is known in short: the pass is read when it is opened.
export function LazyCall({ ctx, call, pass, full, onFull }) {
  const [err, setErr] = useState('')
  const here = full?.calls?.find((c) => c.id === call.id) || call
  const short = opdIsWrite(call) && !here.sent && !here.before && !here.diff?.length && !full && !!pass
  useEffect(() => {
    if (!short) return undefined
    let over = false
    ctx.api.pass(pass.id).then((p) => { if (!over) onFull?.(p?.pass || p) }).catch((e) => { if (!over) setErr(e.message) })
    return () => { over = true }
  }, [short, pass?.id]) // eslint-disable-line react-hooks/exhaustive-deps
  if (short && !err) return <p className="px-4 py-3 text-xs text-muted">Reading what it sent…</p>
  return <>{err && <p role="alert" className="px-4 py-2 text-xs text-danger">{err}</p>}<CallBody call={here} /><CallActions ctx={ctx} call={here} /></>
}
