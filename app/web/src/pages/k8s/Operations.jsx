import { useEffect, useMemo, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Help } from '../../components/Tooltip.jsx'
import { fmtDateTime, fmtTime } from '../../lib/time.js'
import { agoText, plural } from '../../lib/k8sBoard.js'
import { k8sTellApi } from '../../lib/k8sApi.js'
import { tellMe } from './TellMe.jsx'

// Operations: what is happening, as cards above the board. Props: { ctx }.
//
// The server reads the operations out of the journal (app/k8soperations.go). A card says the one
// thing it is, how far it is and what it waits for; pressing it opens the replay at its start.
// The changes it was read from stay where they are, on the board and in the journal.

const FIRST = 4 // cards shown before "Show N more"

export default function Operations({ ctx = {} }) {
  const { board, entries, hasTime, live } = ctx
  const [all, setAll] = useState(false)
  const [allOver, setAllOver] = useState(false)
  const [opened, setOpened] = useState('') // the ended one that is open
  const expected = useExpected(ctx)
  if (!board) return null
  const now = ctx.at || ctx.now || Date.parse(board.at) || 0
  const ops = board.operations || []
  const running = ops.filter((o) => !o.ended)
  const shown = all ? running : running.slice(0, FIRST)
  const over = ops.filter((o) => o.ended)
  const asks = live && String(ctx.src || '').startsWith('live:') && Object.keys(board.roles || {}).length > 0
  return (
    <section aria-label="What is happening" className="flex flex-col gap-2">
      {shown.length > 0 && (
        <div className="grid gap-3" style={{ gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 24rem), 1fr))' }}>
          {shown.map((op) => <OperationCard key={op.id} op={op} ctx={ctx} now={now} />)}
        </div>
      )}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 px-1 text-xs text-muted">
        {!running.length && <span>{idleText({ entries, now, hasTime, at: ctx.at })}</span>}
        {running.length > FIRST && <button type="button" className="text-primary hover:underline" onClick={() => setAll(!all)}>{all ? 'Show fewer' : `Show ${running.length - FIRST} more`}</button>}
        {(allOver ? over : over.slice(0, FIRST)).map((op) => <Ended key={op.id} op={op} now={now} open={opened === op.id} onOpen={() => setOpened(opened === op.id ? '' : op.id)} />)}
        {over.length > FIRST && <button type="button" className="text-primary hover:underline" onClick={() => setAllOver(!allOver)}>{allOver ? 'Fewer that ended' : `${over.length - FIRST} more that ended`}</button>}
        {expected.map((x) => <Expected key={`${x.lab}/${x.expect}`} x={x} ctx={ctx} />)}
        {asks && !ctx.at && <AskDatabases ctx={ctx} />}
      </div>
      {over.filter((o) => o.id === opened).map((op) => <OperationCard key={op.id} op={op} ctx={ctx} now={now} steps />)}
    </section>
  )
}

// Ended is an operation that is over, as one line: pressed, it says the rest.
function Ended({ op, now, open, onOpen }) {
  return (
    <button type="button" data-operation-ended={op.kind} aria-expanded={open} onClick={onOpen} title={`${open ? 'Hide' : 'Show'} its steps`}
      className={`inline-flex max-w-full items-center gap-1.5 rounded-full border bg-surface px-2.5 py-0.5 hover:bg-surface2 ${open ? 'border-primary' : ''}`}>
      {op.failed ? <Icon.Close size={12} className="shrink-0 text-danger" /> : <Icon.Check size={12} className="shrink-0 text-success" />}
      <span className="min-w-0 truncate text-fg">{op.title}</span><span className="shrink-0">{`${agoText(now - op.ended)} ago`}</span>
    </button>
  )
}

// idleText is the line shown when nothing is in progress.
export function idleText({ entries, now, hasTime, at }) {
  if (hasTime === false) return 'Nothing was in progress when this was captured.'
  let last = 0
  for (let i = (entries || []).length - 1; i >= 0; i--) {
    const e = entries[i]
    if (!e.quiet && ['add', 'mod', 'del'].includes(e.op) && (!now || e.t <= now)) { last = e.t; break }
  }
  const was = at ? 'Nothing was in progress at this moment.' : 'Nothing in progress.'
  return last ? `${was} Last change ${agoText(now - last)} ${at ? 'before' : 'ago'}.` : was
}

const BAR = { stuck: 'bg-warning', failed: 'bg-danger', ended: 'bg-success', '': 'bg-primary' }
const stateOf = (op) => (op.failed ? 'failed' : op.ended ? 'ended' : op.stuck ? 'stuck' : '')

// headOf is the small line on top of a card: whether it goes on, and since when.
export function headOf(op, now, past = false) {
  if (op.ended) {
    const took = op.since && op.ended > op.since ? `, took ${agoText(op.ended - op.since)}` : ''
    return { left: past ? 'Had just ended' : 'Just ended', right: `${agoText(now - op.ended)} ${past ? 'before' : 'ago'}${took}` }
  }
  return { left: !op.seen ? 'It looks like' : past ? 'In progress then' : '', right: op.since ? `since ${fmtTime(op.since, { seconds: false })}` : 'since before the recording' }
}

export function OperationCard({ op, ctx = {}, now, steps: wide = false }) {
  const [open, setOpen] = useState(wide)
  const head = headOf(op, now, !!ctx.at || ctx.hasTime === false)
  const state = stateOf(op)
  const replay = ctx.hasTime !== false && op.since && ctx.goTo
  const go = () => { if (replay) ctx.goTo(op.since); else if (op.uid) ctx.open?.(op.uid) }
  const steps = op.steps || []
  const says = [op.wait, op.past].filter(Boolean).join(' ')
  const bar = op.progress > 0 || op.kind !== 'restarts' // a restart loop is on its way to nowhere
  return (
    <article data-operation={op.kind} className={`relative rounded-2xl border bg-surface px-4 py-2 shadow-sm ${state === 'failed' ? 'border-danger/50' : state === 'stuck' ? 'border-warning/50' : ''} ${op.ended ? 'opacity-90' : ''}`}>
      <div className="flex items-start gap-2">
        <button type="button" onClick={go} title={replay ? 'Replay it from its start' : 'Open the object it is about'}
          className="min-w-0 rounded text-left text-[15px] font-semibold leading-snug text-fg hover:text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary">
          <span className="break-words">{op.title}</span>{replay && <Icon.Arrow size={13} className="ml-1 inline-block align-[-1px] text-muted" />}
        </button>
        {!bar && op.step && <span className="shrink-0 font-mono text-[11px] leading-5 text-muted">{op.step}</span>}
        <span className="ml-auto flex shrink-0 items-center gap-1 text-xs leading-5 text-muted">
          <span title={op.since ? fmtDateTime(op.since) : undefined}>{[head.left, head.right].filter(Boolean).join(', ')}</span>
          {!op.ended && ctx.live && !ctx.at && <button type="button" title="Tell me when this ends" aria-label={`Tell me when this ends: ${op.title}`} onClick={() => tellMe({ op })} className="-my-1 rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Bell size={13} /></button>}
        </span>
      </div>
      {bar && (
        <div className="mt-1.5 flex items-center gap-2.5">
          <span className="h-1 flex-1 overflow-hidden rounded-full bg-surface2" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={op.progress || 0} aria-label={op.title}>
            <span className={`block h-1 rounded-full ${BAR[state]}`} style={{ width: `${op.progress || 0}%` }} />
          </span>
          {op.step && <span className="shrink-0 font-mono text-[11px] text-muted">{op.step}</span>}
        </div>
      )}
      {(says || steps.length > 0) && (
        <div className="mt-1 flex items-baseline gap-3">
          {says && <p className={`min-w-0 break-words text-[13px] ${state === 'stuck' || state === 'failed' ? 'text-fg' : 'text-muted'}`}>{says}</p>}
          {steps.length > 0 && (
            <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="ml-auto inline-flex shrink-0 items-center gap-1 text-xs text-primary hover:underline">
              <Icon.Chevron size={12} className={open ? 'rotate-180' : ''} />{open ? 'Hide the steps' : plural(steps.length, 'step')}
            </button>
          )}
        </div>
      )}
      {open && (
        <ol className="mt-1 space-y-0.5 text-xs">
          {steps.map((s, i) => <Step key={`${i}/${s.text}`} s={s} ctx={ctx} />)}
        </ol>
      )}
    </article>
  )
}

const STEP = {
  done: { icon: 'Check', cls: 'text-success', say: 'done' },
  now: { icon: 'Play', cls: 'text-warning', say: 'now' },
  todo: { icon: 'Minus', cls: 'text-muted', say: 'to do' },
  failed: { icon: 'Close', cls: 'text-danger', say: 'failed' },
}

function Step({ s, ctx }) {
  const st = STEP[s.state] || STEP.todo
  const I = Icon[st.icon]
  const there = s.uid && ctx.model?.byKey?.has(s.uid)
  return (
    <li className="flex items-baseline gap-1.5">
      <I size={11} role="img" aria-label={st.say} className={`shrink-0 translate-y-0.5 ${st.cls}`} />
      {there ? <button type="button" className="min-w-0 truncate text-left font-medium text-fg hover:text-primary hover:underline" onClick={() => ctx.open?.(s.uid)}>{s.text}</button>
        : <span className="min-w-0 truncate font-medium text-fg">{s.text}</span>}
      {s.note && <span className="min-w-0 text-muted">{s.note}</span>}
    </li>
  )
}

// useExpected asks what the labs open on this cluster expect to happen, again whenever the
// operations change.
function useExpected(ctx) {
  const [list, setList] = useState([])
  const on = ctx.live && !ctx.at && String(ctx.src || '').startsWith('live:')
  const key = useMemo(() => (ctx.board?.operations || []).map((o) => `${o.id}${o.seen}`).join(), [ctx.board?.operations])
  useEffect(() => {
    if (!on) { setList([]); return undefined }
    let over = false
    const read = () => k8sTellApi.expected(ctx.src).then((r) => { if (!over) setList(r?.expected || []) }).catch(() => { /* no labs, or the cluster is away */ })
    read()
    const t = setInterval(read, 30000) // a lab opened meanwhile
    return () => { over = true; clearInterval(t) }
  }, [on, ctx.src, key])
  return list
}

export function Expected({ x, ctx = {} }) {
  return (
    <span className="inline-flex items-center gap-1" title={x.lab}>
      {x.seen ? <Icon.Check size={12} className="text-success" /> : <Icon.Eye size={12} />}
      <span>{`${x.app} expects: ${x.text}.`}</span>
      {x.seen ? <button type="button" className="text-primary hover:underline" onClick={() => ctx.goTo?.(x.since)}>{x.since ? `Seen at ${fmtTime(x.since)}` : 'Seen'}</button> : <span>Not seen yet.</span>}
    </span>
  )
}

const ASK_HELP = 'The roles on the cards come from what Kubernetes already holds. Switched on, DBCanvas also asks each member itself every 15 seconds: its state, the cluster size and how far a replica is behind. That is one short statement in every database pod each time, only while somebody has this page open.'

function AskDatabases({ ctx }) {
  const on = !!ctx.feed?.dbreads
  return (
    <span className="ml-auto inline-flex items-center gap-1">
      <label className="inline-flex cursor-pointer items-center gap-1.5">
        <input type="checkbox" checked={on} onChange={(e) => ctx.send?.({ cmd: 'dbreads', on: e.target.checked })} />Ask the databases for their state
      </label>
      <Help text={ASK_HELP} />
    </span>
  )
}
