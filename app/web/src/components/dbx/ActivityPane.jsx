import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Badge, Button } from '../ui.jsx'
import { Icon } from '../Icons.jsx'
import { useDialog } from '../Dialog.jsx'
import { Blocking, DDL, Sessions, RunningPlan, Transactions, isIdle } from '../Activity.jsx'
import { Time } from '../../lib/time.js'
import { request } from '../../lib/dbxApi.js'
import { useAcross } from './members/across.js'
import { errText } from './members/lib.js'
import { cutOf } from '../../lib/dbxOpen.js'
import { explainAsk, openable } from '../../lib/dbxRunning.js'
import { endSession, ownerText } from './WaitPanel.jsx'
import { activityCell } from '../../lib/dbxKeep.js'
import { SendEvidence } from './Evidence.jsx'
import { LoopDialog } from './LoopHandoff.jsx'
import { captureReason, nodeOf, openLogAt, takeCore } from '../../lib/dbxOut.js'
import { holderWaiter, loopReason, serverOf } from '../../lib/dbxLoop.js'

// Activity: sessions, lock waits and long transactions of the connection.
//
// The lists are the node Activity view's (components/Activity.jsx), so both read the same; the
// data is the same snapshot, read over the connection (app/dexactivity.go).
//
// Props, the same for every page of the Explorer (pages/DatabaseExplorer.jsx, PAGES):
//   conn, conns   the connection of the tab in use (or null), and all of them
//   tab           that tab: database, schema, sql, session
//   openTab(p)    a new query tab with these fields; the page switches to Query
//   openObject(conn, ref)  an object's own tab
//   runTab(tab)   run a tab returned by openTab
//   goPage(id)    another page of the Explorer
//   say(text)     a toast
//   onOpenValue   the value viewer

const path = (id) => `/api/dbexplorer/connections/${encodeURIComponent(id)}/activity`
const allPath = (id) => `/api/dbexplorer/connections/${encodeURIComponent(id)}/members/activity`

// acrossIds: the members to read together, on the Across members page. On the Activity page the
// choice between this server and all of them is made here.
export function ActivityPane({ conn, tab, openTab, say, acrossIds }) {
  const [every, setEvery] = useState(false)
  const across = useAcross(conn, tab || {}, !acrossIds)
  const all = !!acrossIds || (every && !!across)
  const [d, setD] = useState(null)
  const [prev, setPrev] = useState(null)
  const [err, setErr] = useState('')
  const [view, setView] = useState('blocking')
  const [frozen, setFrozen] = useState(false)
  const [busy, setBusy] = useState('')
  const [plan, setPlan] = useState(null)
  const [dialog, ask] = useDialog()
  const [pair, setPair] = useState(null)
  const last = useRef(null)
  const armed = !!tab?.armed

  const read = useCallback(async (live = () => true) => {
    if (!conn) return
    try {
      const r = await request('GET', `${all ? allPath(conn.id) : path(conn.id)}?${new URLSearchParams({ ...(acrossIds ? { ids: acrossIds } : {}), database: (tab && tab.connectionId === conn.id && tab.database) || '', ...(armed ? { allowWrites: '1' } : {}) })}`)
      if (!live()) return
      if (r.error) { setErr(r.error.display || r.error.message); return }
      setPrev(last.current); last.current = r; setD(r); setErr('')
    } catch (e) {
      if (live()) setErr(e.message)
    }
  }, [conn?.id, armed, tab?.database, all, acrossIds]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => { last.current = null; setD(null); setPrev(null); setErr('') }, [conn?.id, all, acrossIds])
  useEffect(() => {
    if (frozen) return undefined
    let on = true
    let timer
    const loop = async () => {
      if (!document.hidden) await read(() => on)
      if (on) timer = setTimeout(loop, all ? 4000 : 2000)
    }
    loop()
    return () => { on = false; clearTimeout(timer) }
  }, [read, frozen, all])

  if (!conn) return <Empty text="Pick a connection in the tree to see what its server is doing." />

  const kill = async (s, how) => {
    const mode = how === 'connection' ? 'session' : 'statement'
    setBusy(s.id)
    // In the list of every member a session is ended on the member it is on.
    const m = await endSession(ask, { ...s, rowsModified: s.trxRowsModified },
      { connectionId: s.memberId || conn.id, id: s.memberSession || s.id, mode, server: s.memberId ? '' : d?.server || '', allowWrites: armed })
    setBusy('')
    if (m) say(m === 'done' ? (mode === 'session' ? `Session ${s.id} was ended.` : `The statement of session ${s.id} was ended.`) : m)
    if (m) read()
  }
  const explain = async (s) => {
    setPlan({ s, text: 'Asking the server.' })
    try {
      const r = await request('POST', `${path(s.memberId || conn.id)}/explain`, { session: s.memberSession || s.id, server: s.memberId ? '' : d?.server || '', ...explainAsk(s, conn.engine) })
      setPlan({ s, text: r.error ? r.error.display || r.error.message : r.plan })
    } catch (e) { setPlan({ s, text: e.message }) }
  }
  const console = conn.engine === 'mongodb' || conn.engine === 'valkey'
  const open = (s) => { const o = openable(s, conn.engine); return openTab({ connectionId: s.memberId || conn.id, database: o.database, title: `Session ${s.id}`,
    ...(console ? { command: o.text } : { sql: o.text }),
    ...(cutOf(s.statement, conn.engine) ? { offer: { from: 'Activity', name: conn.label, title: `session ${s.id}`, note: 'The text may be cut: it is exactly as long as what is kept of a long statement.' } } : {}) }) }
  // A row's two sessions as Query Runner cards: only where both statements are known.
  const loop = (s) => {
    const w = (d?.waits || []).find((x) => x.waiter === s.id && x.blocker)
    const h = w && (d.sessions || []).find((x) => x.id === w.blocker)
    if (!h?.statement || !s.statement) return null
    return () => setPair(holderWaiter({ holder: { sql: h.statement }, waiter: { sql: s.statement } })
      .map((c) => ({ ...serverOf(conn), database: (c.id === 'holder' ? h.db : s.db) || '', ...c })))
  }
  const toNode = async (fn) => { try { const m = await fn(await nodeOf(conn, { server: d?.server || '' })); if (m) say(m) } catch (e) { say(e.message) } }
  const a = {
    loop: loopReason(conn) || all ? null : loop,
    kill, explain, busy, member: all, highlight: tab?.activityFocus || '', killable: !!d?.canEnd,
    // Valkey ends a blocked command or the client; MongoDB an operation, or an idle transaction's session.
    explainable: conn.engine !== 'valkey',
    mark: (s) => { const t = ownerText(s.owner, tab); return t ? <Badge tone="primary">{t}</Badge> : null },
    open, noOpen: (s) => openable(s, conn.engine).why,
  }
  return (
    <>
      <ActivityView d={d} prev={prev} err={err} conn={conn} view={view} setView={setView} a={a} frozen={frozen} setFrozen={setFrozen} all={all}
        choose={!acrossIds && across ? { every, setEvery, n: across.cluster.members.length } : null}
        onCore={all || captureReason(conn) ? null : () => toNode((n) => takeCore(ask, n))} onLog={all || captureReason(conn) ? null : () => toNode((n) => openLogAt(n, d?.atMs || Date.now()))} say={say}
        onQuery={(q) => openTab({ connectionId: conn.id, title: 'Activity query', ...(console ? { command: q } : { sql: q }) })} />
      {plan && createPortal(
        <div className="fixed inset-0 z-[60] flex items-center justify-center bg-black/40 p-4" onMouseDown={() => setPlan(null)}>
          <div role="dialog" aria-label={`Plan of session ${plan.s.id}`} className="flex max-h-[80vh] w-full max-w-3xl flex-col rounded-xl border bg-surface p-4 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
            <div className="mb-2 text-sm font-semibold">Plan of session {plan.s.id}</div>
            <pre className="mb-2 max-h-24 overflow-auto whitespace-pre-wrap rounded border bg-bg p-2 font-mono text-[11px]">{plan.s.statement}</pre>
            <RunningPlan s={plan.s} text={plan.text} />
            <div className="mt-2 flex justify-end"><Button size="sm" variant="ghost" onClick={() => setPlan(null)}>Close</Button></div>
          </div>
        </div>, document.body)}
      {dialog}
      {pair && <LoopDialog tab={tab} conn={conn} cards={pair} onClose={() => setPair(null)} notes={['The holder runs its last statement, keeps its transaction open for 5 s and rolls back. What it ran before that is not here.']} />}
    </>
  )
}

const system = (s) => s.user === 'system user' || s.user === 'event_scheduler' || s.command === 'replication'

export function ActivityView({ d, prev, err, conn, view, setView, a, frozen, setFrozen, onQuery, onCore, onLog, say, all: whole, choose }) {
  const all = d?.sessions || []
  const people = all.filter((s) => !system(s))
  const trx = all.filter((s) => s.trxAgeSec != null)
  const idleTrx = trx.filter(isIdle)
  const VIEWS = [
    ['blocking', 'Who blocks whom', new Set((d?.waits || []).map((w) => w.waiter)).size],
    ['trx', 'Transactions', trx.length],
    ['sessions', 'Sessions', people.length],
    ...(conn.engine === 'valkey' ? [] : [['ddl', 'Schema changes', (d?.ddl || []).length]]),
  ].filter(([id]) => id !== 'trx' || conn.engine !== 'valkey')
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-1 border-b bg-surface2/40 px-2 py-1" role="tablist" aria-label="Activity">
        {VIEWS.map(([id, label, n]) => (
          <button key={id} type="button" role="tab" aria-selected={view === id} onClick={() => setView(id)}
            className={`rounded px-2 py-1 text-xs ${view === id ? 'bg-surface font-medium shadow-sm' : 'text-muted hover:bg-surface/60'}`}>
            {label}{n ? <span className={`ml-1 tabular-nums ${id === 'blocking' ? 'text-danger' : 'text-muted'}`}>{n}</span> : null}
          </button>
        ))}
        <span className="flex-1" />
        {choose && (
          <label className="flex items-center gap-1 text-xs" title="One list of every member's sessions, with the member beside each">
            <input type="checkbox" checked={choose.every} onChange={(e) => choose.setEvery(e.target.checked)} /> all {choose.n} members
          </label>
        )}
        <span className="truncate text-xs text-muted">{whole ? (d?.cluster ? `${d.cluster.name || conn.label}, every member` : conn.label) : <>{conn.label}{d?.server ? `, answered by ${d.server}` : ''}</>}</span>
        {d && <span className="text-xs tabular-nums text-muted"><Time at={d.atMs} format="time" /></span>}
        {d && <SendEvidence title={`Activity on ${conn.label}`} cells={() => [activityCell({ conn, d, view })]} say={say} />}
        {onLog && <Button size="sm" variant="ghost" onClick={onLog} title="Its log in Log Summary, at the time of this reading">Log</Button>}
        {onCore && <Button size="sm" variant="ghost" onClick={onCore} title="For a server that is stuck: keep its memory, to read what every thread waits for. It is asked first.">Take a core</Button>}
        <Button size="sm" variant={frozen ? 'primary' : 'outline'} onClick={() => setFrozen(!frozen)} title="Hold this reading still while you read it">{frozen ? 'Held. Resume' : 'Hold'}</Button>
      </div>
      <div className="min-h-0 flex-1 space-y-3 overflow-auto p-3">
        {err && <div className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-xs text-danger">{err}{d ? ' What is shown is the last reading.' : ''}</div>}
        {!d && !err && <p className="text-sm text-muted" role="status">Asking {conn.label}.</p>}
        {d && !d.canEnd && <p className="text-xs text-muted">This connection is read-only here, so sessions cannot be ended.</p>}
        {(d?.cluster?.members || []).filter((m) => m.error).map((m) => <p key={m.id} className="text-xs text-danger">{m.label} could not be read: {errText(m.error)}</p>)}
        {(d?.notes || []).map((n) => <p key={n} className="text-xs text-muted">{n}</p>)}
        {d && view === 'blocking' && <Blocking s={d} a={a} />}
        {d && view === 'trx' && (
          <>
            {idleTrx.length > 0 && <p className="text-xs text-warning">{idleTrx.length} of {trx.length} open transactions {idleTrx.length === 1 ? 'runs' : 'run'} nothing now.</p>}
            {(d.held || []).map((h) => (
              <p key={h.label} className="text-xs"><b className="font-medium">{h.label}</b> <span className="font-mono">{h.value}</span>{h.session && `, session ${h.session}`}. <span className="text-muted">{h.note}</span></p>
            ))}
            <Transactions s={d} a={a} />
          </>
        )}
        {d && view === 'sessions' && <><Sessions s={{ ...d, sessions: people }} a={a} />{all.length > people.length && <Folded list={all.filter(system)} />}</>}
        {d && view === 'ddl' && <DDL s={d} prev={prev} />}
        {d?.queries?.length > 0 && (
          <details className="text-xs">
            <summary className="cursor-pointer text-muted hover:text-fg">Show the queries</summary>
            <ul className="mt-1 space-y-1">
              {d.queries.map((q) => (
                <li key={q} className="flex items-center gap-2 font-mono text-[11px]"><span className="min-w-0 flex-1 truncate" title={q}>{q}</span>
                  {onQuery && <Button size="sm" variant="ghost" onClick={() => onQuery(q)}>Open in a tab</Button>}</li>
              ))}
            </ul>
          </details>
        )}
      </div>
    </div>
  )
}

function Folded({ list }) {
  return (
    <details className="text-xs">
      <summary className="cursor-pointer text-muted">{list.length} of the server&apos;s own {list.length === 1 ? 'session' : 'sessions'}</summary>
      <ul className="mt-1 space-y-0.5 font-mono text-[11px] text-muted">{list.map((s) => <li key={s.id}>{s.id} {s.command} {s.state}</li>)}</ul>
    </details>
  )
}

function Empty({ text }) {
  return <div className="flex h-full flex-col items-center justify-center gap-2 p-8 text-center text-sm text-muted"><Icon.Pulse size={22} className="opacity-40" /><p>{text}</p></div>
}
