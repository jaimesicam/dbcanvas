// SessionsLocks.jsx — the Sessions and Locks tabs' own parts (spec 9.3, 9.4; mockup
// Session.dc.html): the session list, longest wait first, beside one session's page (what it does
// and why it matters, its statement, what it holds and wants, what was read from it); and one
// queue per locked object, granted then waiting, in order. The readers' raw tables stay below
// both (CoreViews' ReaderTab). The logic is lib/coreSessions.js.

import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Button } from '../ui.jsx'
import { Marked, KindChip, CopyButton } from './Sections.jsx'
import {
  lockQueues, sessionList, sessionDetail, queueDomId, queuesAsText, secText, LOCK_KIND_LABEL, cellOf, show,
} from '../../lib/coreModel.js'
import { sessionStatement } from '../../lib/coreSessions.js'
import { OpenInExplorer } from '../dbx/OpenInExplorer.jsx'

const card = 'ui-card rounded-xl border bg-surface'
const linkBtn = 'rounded text-primary underline decoration-dotted underline-offset-2 hover:decoration-solid focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40'

// plainEnvs: { rid: envelope } from useCoreData's { rid: { at, env } }.
export const plainEnvs = (envs) => Object.fromEntries(Object.entries(envs || {}).filter(([, v]) => v?.env).map(([k, v]) => [k, v.env]))

// ---------------------------------------------------------------- Locks

// StateWord: granted or waiting, as a word in a pill (never the colour alone).
function StateWord({ waiting }) {
  return (
    <span className={`inline-block whitespace-nowrap rounded-full px-2 py-px text-[11px] font-semibold ${waiting ? 'bg-warning/15 text-warning' : 'bg-success/15 text-success'}`}>
      {waiting ? 'waiting' : 'granted'}
    </span>
  )
}

function Who({ entry, onSession }) {
  if (entry.ref && onSession) {
    return <button type="button" className={linkBtn} onClick={() => onSession(entry.ref)} title="Open this session">{entry.who}</button>
  }
  return <span>{entry.who}</span>
}

// StatementOf opens what a session runs, or ran last, in the Database Explorer.
function StatementOf({ s, opens }) {
  return s && opens ? <OpenInExplorer {...opens} {...sessionStatement(s)} title={`${TITLE[s.engine] || 'Session'} ${s.id}`} /> : null
}

// LockQueues: every locked object with its queue. envs: { rid: envelope }.
export function LockQueues({ envs, graph, now, engine, focusKey, onSession, opens, limit = 40 }) {
  // Each session of a queue with what it runs.
  const said = useMemo(() => new Map(opens ? sessionList(envs, graph, { now }).map((s) => [s.ref, s]) : []), [envs, graph, now, opens])
  const { queues, none, notListed = [] } = useMemo(() => lockQueues(envs, graph, { now, engine }), [envs, graph, now, engine])
  const [all, setAll] = useState(false)
  const withWaiters = queues.filter((q) => q.waiting.length).length
  const focusIdx = focusKey ? queues.findIndex((q) => q.key === focusKey) : -1
  const shown = all || focusIdx >= limit ? queues : queues.slice(0, limit)
  const box = useRef(null)
  useEffect(() => {
    if (!focusKey) return
    const el = box.current?.querySelector(`#${queueDomId(focusKey)}`)
    if (el) { el.scrollIntoView?.({ block: 'center' }); el.focus?.() }
  }, [focusKey, queues.length])

  if (none) return <p className={`${card} px-4 py-3 text-xs text-muted`}>{none}</p>
  return (
    <section aria-label="Lock queues by object" className={`${card} space-y-3 p-4`} ref={box}>
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-sm font-semibold text-fg">Lock queues</h2>
        <span className="text-xs text-muted">
          {queues.length} {queues.length === 1 ? 'object' : 'objects'} locked · {withWaiters} with waiters · granted first, then the waiters in queue order
        </span>
        <span className="ml-auto"><CopyButton text={() => queuesAsText(queues)} label="Copy as text" /></span>
      </div>
      {notListed.map((n) => (
        <p key={n.rid} className="text-xs text-muted" role="note">{n.text}.</p>
      ))}
      <ul className="space-y-3">
        {shown.map((q) => (
          <li key={q.key} id={queueDomId(q.key)} tabIndex={-1} aria-label={`${LOCK_KIND_LABEL[q.kind] || q.kind} ${q.object}`}
            className={`rounded-lg border px-3 py-2 focus:outline-none ${q.key === focusKey ? 'border-primary ring-2 ring-primary/30' : ''}`}>
            <div className="flex flex-wrap items-baseline gap-x-2 text-xs">
              <span className="text-muted">{LOCK_KIND_LABEL[q.kind] || q.kind}</span>
              <span className="break-all font-mono font-semibold text-fg">{q.object}</span>
              <span className="text-[11px] text-muted">
                {q.granted.length} granted{q.waiting.length ? ` · ${q.waiting.length} waiting` : ''} · {q.rid}
              </span>
            </div>
            <ol className="mt-1.5 text-xs leading-relaxed" aria-label={`Queue of ${q.object}`}>
              {q.granted.map((g, i) => (
                <li key={`g${i}`} className="flex flex-wrap items-center gap-x-1.5 border-t py-1.5">
                  <StateWord /> <span className="font-mono">{g.mode}</span>
                  <span aria-hidden="true">·</span> <Who entry={g} onSession={onSession} /> <StatementOf s={said.get(g.ref)} opens={opens} />
                  {g.duration && <><span aria-hidden="true">·</span><span>{g.duration.toLowerCase()} duration</span></>}
                  <span aria-hidden="true">·</span><span className="text-muted">since</span> <Marked cell={g.since} />
                  {g.note && <><span aria-hidden="true">·</span><span className="text-muted">{g.note}</span></>}
                </li>
              ))}
              {q.waiting.map((w, i) => (
                <li key={`w${i}`} className="flex flex-wrap items-center gap-x-1.5 border-t py-1.5">
                  <StateWord waiting /> <span className="text-muted">#{i + 1}</span> <span className="font-mono">{w.mode}</span>
                  <span aria-hidden="true">·</span> <Who entry={w} onSession={onSession} /> <StatementOf s={said.get(w.ref)} opens={opens} />
                  <span aria-hidden="true">·</span><span className="text-muted">waited</span> <Marked cell={w.waited} />
                  {w.note && <><span aria-hidden="true">·</span><span className="text-muted">{w.note}</span></>}
                </li>
              ))}
              {q.note && (
                <li className="border-t py-1.5 text-muted">{q.note.label}: <Marked cell={q.note} mono /></li>
              )}
            </ol>
          </li>
        ))}
      </ul>
      {shown.length < queues.length && (
        <Button size="sm" variant="outline" onClick={() => setAll(true)}>Show {queues.length - shown.length} more locked objects</Button>
      )}
    </section>
  )
}

// ---------------------------------------------------------------- Sessions

const TITLE = { mysql: 'Session', postgres: 'Backend pid', mongodb: 'Operation', valkey: 'Client' }

// SessionsPage: the list (longest wait first) and the open session.
//   selected: a session id ("97") or a graph ref ("backend:20381"); onSelect(ref, id)
//   onQueue(queueKey): open the object's queue on the Locks tab; onThread(lwp): its stack.
export function SessionsPage({ envs, graph, verdict, now, selected, onSelect, onQueue, onThread, opens }) {
  const list = useMemo(() => sessionList(envs, graph, { now }), [envs, graph, now])
  const queues = useMemo(() => lockQueues(envs, graph, { now }).queues, [envs, graph, now])
  const sel = list.find((s) => s.ref === selected || (selected != null && String(s.id) === String(selected) && s.engine === 'mysql')) ||
    list.find((s) => selected != null && String(s.id) === String(selected)) || list[0]
  const detail = useMemo(() => (sel ? sessionDetail(sel.ref, envs, graph, { verdict, queues, now, list }) : null), [sel, envs, graph, verdict, queues, now, list])
  const listRef = useRef(null)
  if (!list.length) return null

  const pick = (s) => onSelect?.(s.ref, s.id)
  const onKey = (e, i) => {
    const n = e.key === 'ArrowDown' ? i + 1 : e.key === 'ArrowUp' ? i - 1 : e.key === 'Home' ? 0 : e.key === 'End' ? list.length - 1 : null
    if (n == null || n < 0 || n >= list.length) return
    e.preventDefault()
    pick(list[n])
    listRef.current?.querySelectorAll('button[data-session]')[n]?.focus()
  }
  const engines = new Set(list.map((s) => s.engine))

  return (
    <div className="flex flex-wrap items-start gap-3">
      <section aria-label="Sessions" className={`${card} min-w-0 flex-[1_1_26rem] py-3`}>
        <div className="flex flex-wrap items-center gap-2 px-4 pb-2">
          <h2 className="text-sm font-semibold text-fg">{engines.has('mongodb') ? 'Operations' : engines.has('valkey') ? 'Clients' : engines.has('postgres') ? 'Backends' : 'Sessions'}</h2>
          <span className="text-xs text-muted">{list.length} · longest wait first · ↑ ↓ to move</span>
        </div>
        <div className="overflow-x-auto">
          <div className="min-w-[30rem]" ref={listRef}>
            <div className="grid grid-cols-[3.5rem_minmax(0,1fr)_minmax(0,1.4fr)_4.5rem] gap-x-2.5 border-y bg-surface2/60 px-4 py-1.5 text-[11px] text-muted" aria-hidden="true">
              <span>Id</span><span>Who · state</span><span>Statement</span><span className="text-right">For</span>
            </div>
            <ul aria-label="Sessions, longest wait first">
              {list.map((s, i) => {
                const on = sel?.ref === s.ref
                const st = cellOf(s.statement)
                const dur = s.waitS ?? s.forS
                return (
                  <li key={s.ref}>
                    <button type="button" data-session={s.ref} aria-pressed={on} onClick={() => pick(s)} onKeyDown={(e) => onKey(e, i)}
                      tabIndex={on ? 0 : -1}
                      aria-label={`${TITLE[s.engine] || 'Session'} ${s.id}, ${s.who || 'no account'}, ${s.state || 'no state'}${s.kind ? `, ${s.kind}` : ''}${dur != null ? `, ${secText(dur)}` : ''}`}
                      className={`grid w-full grid-cols-[3.5rem_minmax(0,1fr)_minmax(0,1.4fr)_4.5rem] items-center gap-x-2.5 border-b border-l-[3px] px-4 py-2 text-left text-[13px] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary/40 ${on ? 'border-l-primary bg-primary/10' : 'border-l-transparent hover:bg-surface2/60'}`}>
                      <span className="font-mono font-semibold">{on && <span className="sr-only">open: </span>}{s.id}</span>
                      <span className="min-w-0">
                        <span className="block truncate">{s.who || '—'}</span>
                        <span className="block truncate text-xs text-muted">{s.state || '—'}{s.kind ? ` · ${s.kind}` : ''}</span>
                      </span>
                      <span className="truncate font-mono text-xs">{st.state === 'absent' ? <span className="italic text-muted">absent</span> : show(st.value) || '—'}</span>
                      <span className="text-right font-mono text-xs">{dur != null ? secText(dur) : '—'}</span>
                    </button>
                  </li>
                )
              })}
            </ul>
          </div>
        </div>
      </section>
      {detail && <SessionDetail d={detail} open={<StatementOf s={sel} opens={opens} />} onQueue={onQueue} onThread={onThread} onSession={(ref) => { const s = list.find((x) => x.ref === ref); if (s) pick(s) }} />}
    </div>
  )
}

function HoldList({ title, items, empty, onQueue, onSession }) {
  return (
    <div className="min-w-0 flex-[1_1_16rem]">
      <h3 className="mb-1.5 text-xs font-semibold text-fg">{title}</h3>
      <ul className="text-xs leading-relaxed">
        {items.length === 0 && <li className="border-t py-1.5 text-muted">{empty}</li>}
        {items.map((h, i) => (
          <li key={i} className="border-t py-1.5">
            <span className="break-words font-mono">{h.what}</span>
            {h.note && <span className="block text-muted">{h.note}</span>}
            <span className="flex flex-wrap gap-x-3">
              {h.queueKey && onQueue && <button type="button" className={`${linkBtn} text-[11px]`} onClick={() => onQueue(h.queueKey)}>Its queue in Locks</button>}
              {h.ref && onSession && <button type="button" className={`${linkBtn} text-[11px]`} onClick={() => onSession(h.ref)}>Open the holder</button>}
            </span>
          </li>
        ))}
      </ul>
    </div>
  )
}

// SessionDetail: one session's page.
export function SessionDetail({ d, onQueue, onThread, onSession, open }) {
  const st = cellOf(d.statement)
  return (
    <section aria-label={`${TITLE[d.engine] || 'Session'} ${d.id}`} className={`${card} flex min-w-0 flex-[1.4_1_34rem] flex-col gap-3.5 p-4`}>
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="text-base font-semibold text-fg">{TITLE[d.engine] || 'Session'} {d.id}</h2>
        {d.who && <span className="text-[13px] text-muted">{d.who}</span>}
        <KindChip kind={d.chip} />
        {d.lwp && onThread && (
          <Button size="sm" variant="subtle" className="ml-auto" onClick={() => onThread(d.lwp)}>
            <Icon.Nodes size={13} /> Its stack (LWP {d.lwp})
          </Button>
        )}
      </div>
      {d.lead && <p className="text-sm leading-relaxed text-fg">{d.lead}</p>}
      <div>
        <div className="mb-1.5 flex items-baseline gap-3 text-xs"><h3 className="font-semibold text-fg">Statement</h3>{open}</div>
        {st.state === 'absent'
          ? <p className="text-xs"><Marked cell={st} /></p>
          : <pre className="whitespace-pre-wrap break-words rounded-lg border bg-surface2/60 px-3 py-2 font-mono text-xs leading-relaxed">{show(st.value) || '(no statement)'}</pre>}
        {(d.statementNote || st.state === 'inferred') && (
          <p className="mt-1.5 text-xs text-muted">{d.statementNote}{st.state === 'inferred' && <> <Marked cell={{ value: '', state: 'inferred', why: st.why }} /></>}</p>
        )}
      </div>
      <div className="flex flex-wrap gap-4">
        <HoldList title="Holds" items={d.holds} empty="nothing the readers saw" onQueue={onQueue} onSession={onSession} />
        <HoldList title="Wants" items={d.wants} empty="nothing: not waiting" onQueue={onQueue} onSession={onSession} />
      </div>
      <div>
        <h3 className="mb-1.5 text-xs font-semibold text-fg">Read from the session</h3>
        <dl className="grid grid-cols-[minmax(8rem,max-content)_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-xs">
          {d.facts.map((f, i) => (
            <FactRow key={`${f.label}-${i}`} label={f.label} cell={f} />
          ))}
          <dt className="text-muted">Thread</dt>
          <dd className="min-w-0 break-words">
            {d.lwp
              ? <>LWP <span className="font-mono">{d.lwp}</span>{onThread && <> · <button type="button" className={linkBtn} onClick={() => onThread(d.lwp)}>its stack in the Stack tab</button></>}</>
              : <Marked cell={{ value: null, state: 'absent', why: d.engine === 'postgres' ? 'another process: only the cored backend\'s stack is in this core' : 'no thread was matched to this session (mysql.threadmap or the reader did not give one)' }} />}
          </dd>
        </dl>
      </div>
      <p className="border-t pt-2.5 text-xs text-muted">
        Each value is <span className="font-medium text-fg">read</span> (a field in memory), marked <span className="font-medium text-fg">inferred</span> (worked
        out; focus it for how) or <span className="font-medium text-fg">absent</span> (with why). Passwords in statements and connection attributes are masked by the readers.
      </p>
    </section>
  )
}

function FactRow({ label, cell }) {
  return (
    <>
      <dt className="text-muted">{label}</dt>
      <dd className="min-w-0 break-words font-mono"><Marked cell={cell} mono /></dd>
    </>
  )
}
