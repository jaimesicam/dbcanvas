import { useMemo, useState } from 'react'
import { inputCls } from '../../components/ui.jsx'
import { SORTS, VIEWS, operatorNames, shownGroups } from '../../lib/opsOperator.js'
import { plural } from '../../lib/opsShell.js'
import { Loaded, Nothing, Panel, Pick, linkCls } from './bits.jsx'
import { Health, MessageRow, Owned, Passes, Unserved } from './OperatorParts.jsx'
import useTab from './useTab.js'

// OperatorTab: is the operator itself well, what comes back in its log and how often, how its passes go,
// what it manages, and the resources nobody looks after.
//   { ctx }

const FIRST = 40

export function Messages({ ctx, op, open: start = '' }) {
  const [how, setHow] = useState({ view: 'notable', sort: 'worst', text: '' })
  const [all, setAll] = useState(false)
  const set = (k) => (v) => setHow((h) => ({ ...h, [k]: v }))
  const rows = useMemo(() => shownGroups(op.groups, how, ctx.matches), [op.groups, how, ctx.matches])
  const top = Math.max(1, ...rows.map((g) => g.count))
  const hidden = op.groups.length - rows.length
  return (
    <Panel pad={false} id="ops-operator-log" title="Operator log, grouped"
      sub={rows.length ? `The same message with its names and numbers taken out is one row. A full bar is ${plural(top, 'line')}.` : 'The same message with its names and numbers taken out is one row.'}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2 border-b px-4 py-2">
        <Pick label="Show" value={how.view} options={VIEWS} onChange={set('view')} />
        <Pick label="Order" value={how.sort} options={SORTS} onChange={set('sort')} />
        <input type="search" aria-label="Look for words in the messages" placeholder="Look for words…" value={how.text} onChange={(e) => set('text')(e.target.value)} className={`${inputCls} w-48 py-1 text-xs`} />
      </div>
      {rows.length === 0 && (
        <Nothing>{!op.groups.length ? 'There is no log of this operator in the capture.' : how.view !== 'all' && !how.text ? 'Nothing failed, and nothing still comes back.' : 'No message passes this choice.'}</Nothing>
      )}
      <ul>{(all ? rows : rows.slice(0, FIRST)).map((g) => <MessageRow key={g.id} ctx={ctx} op={op} g={g} top={top} open={start === g.id} />)}</ul>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 px-4 py-2 text-xs text-muted empty:hidden">
        {rows.length > FIRST && <button type="button" className={linkCls} onClick={() => setAll((v) => !v)}>{all ? 'Show fewer' : `Show ${rows.length - FIRST} more`}</button>}
        {hidden > 0 && how.view !== 'all' && <button type="button" className={linkCls} onClick={() => set('view')('all')}>{`Show every message, ${hidden} more`}</button>}
        {op.left > 0 && <span>{`${plural(op.left, 'rare message is', 'rare messages are')} left out.`}</span>}
      </div>
    </Panel>
  )
}

export function OperatorView({ ctx, data, pick: at = 0 }) {
  const [pick, setPick] = useState(at)
  const [show, setShow] = useState('')
  const names = useMemo(() => operatorNames(data.operators), [data.operators])
  const op = data.operators[pick] || data.operators[0]
  const showGroup = (id) => {
    setShow(id)
    setTimeout(() => { const el = document.getElementById(`ops-msg-${id}`); el?.scrollIntoView({ block: 'center' }); el?.querySelector('button')?.focus({ preventScroll: true }) }, 60)
  }
  return (
    <div className="flex flex-col gap-4">
      {data.operators.length > 1 && (
        <div role="group" aria-label="Operators in this capture" className="flex flex-wrap gap-2">
          {data.operators.map((o, i) => (
            <button key={o.id} type="button" aria-pressed={o === op} onClick={() => { setPick(i); setShow('') }}
              className={`rounded-lg border px-3 py-1.5 text-xs ${o === op ? 'border-primary bg-primary/10 font-semibold text-fg' : 'text-muted hover:text-fg'}`}>{names[i]}</button>
          ))}
        </div>
      )}
      {data.unserved.length > 0 && <Unserved ctx={ctx} rows={data.unserved} />}
      {!op && <Panel><Nothing>{data.note || 'There is no operator in this capture.'}</Nothing></Panel>}
      {op && (
        <>
          <Health ctx={ctx} op={op} />
          <Passes ctx={ctx} op={op} onGroup={showGroup} />
          <Messages key={`${op.id} ${show}`} ctx={ctx} op={op} open={show} />
          <Owned ctx={ctx} op={op} />
        </>
      )}
    </div>
  )
}

export default function OperatorTab({ ctx }) {
  const tab = useTab(ctx, 'operator')
  return <Loaded tab={tab} what="the operator's log">{(data) => <OperatorView ctx={ctx} data={data} />}</Loaded>
}
