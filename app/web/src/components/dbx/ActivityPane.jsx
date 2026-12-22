import { useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Badge, Button } from '../ui.jsx'
import { Icon } from '../Icons.jsx'
import { useDialog } from '../Dialog.jsx'
import { Blocking, DDL, Sessions, Transactions, isIdle } from '../Activity.jsx'
import { Time } from '../../lib/time.js'
import { request } from '../../lib/dbxApi.js'
import { endSession, ownerText } from './WaitPanel.jsx'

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

const path = (conn) => `/api/dbexplorer/connections/${encodeURIComponent(conn.id)}/activity`

export function ActivityPane({ conn, tab, openTab, say }) {
  const [d, setD] = useState(null)
  const [prev, setPrev] = useState(null)
  const [err, setErr] = useState('')
  const [view, setView] = useState('blocking')
  const [frozen, setFrozen] = useState(false)
  const [busy, setBusy] = useState('')
  const [plan, setPlan] = useState(null)
  const [dialog, ask] = useDialog()
  const last = useRef(null)
  const armed = !!tab?.armed

  const read = useCallback(async (live = () => true) => {
    if (!conn) return
    try {
      const r = await request('GET', `${path(conn)}?${new URLSearchParams({ database: (tab && tab.connectionId === conn.id && tab.database) || '', ...(armed ? { allowWrites: '1' } : {}) })}`)
      if (!live()) return
      if (r.error) { setErr(r.error.display || r.error.message); return }
      setPrev(last.current); last.current = r; setD(r); setErr('')
    } catch (e) {
      if (live()) setErr(e.message)
    }
  }, [conn?.id, armed, tab?.database]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => { last.current = null; setD(null); setPrev(null); setErr('') }, [conn?.id])
  useEffect(() => {
    if (frozen) return undefined
    let on = true
    let timer
    const loop = async () => {
      if (!document.hidden) await read(() => on)
      if (on) timer = setTimeout(loop, 2000)
    }
    loop()
    return () => { on = false; clearTimeout(timer) }
  }, [read, frozen])

  if (!conn) return <Empty text="Pick a connection in the tree to see what its server is doing." />

  const kill = async (s, how) => {
    const mode = how === 'connection' ? 'session' : 'statement'
    setBusy(s.id)
    const m = await endSession(ask, { ...s, rowsModified: s.trxRowsModified },
      { connectionId: conn.id, id: s.id, mode, server: d?.server || '', allowWrites: armed })
    setBusy('')
    if (m) say(m === 'done' ? (mode === 'session' ? `Session ${s.id} was ended.` : `The statement of session ${s.id} was ended.`) : m)
    if (m) read()
  }
  const explain = async (s) => {
    setPlan({ s, text: 'Asking the server.' })
    try {
      const r = await request('POST', `${path(conn)}/explain`, { session: s.id, statement: s.statement, database: s.db || '' })
      setPlan({ s, text: r.error ? r.error.display || r.error.message : r.plan })
    } catch (e) { setPlan({ s, text: e.message }) }
  }
  const open = (s) => openTab({ connectionId: conn.id, database: conn.engine === 'mongodb' ? '' : s.db || '', title: `Session ${s.id}`,
    ...(conn.engine === 'valkey' ? { command: s.statement } : { sql: s.statement }) })
  const a = {
    kill, explain, busy, highlight: tab?.activityFocus || '', killable: !!d?.canEnd,
    // Valkey ends a blocked command or the client; MongoDB an operation, or an idle transaction's session.
    explainable: conn.engine === 'mysql' || conn.engine === 'postgres',
    mark: (s) => { const t = ownerText(s.owner, tab); return t ? <Badge tone="primary">{t}</Badge> : null },
    open: conn.engine === 'mongodb' || conn.engine === 'valkey' ? null : open,
  }
  return (
    <>
      <ActivityView d={d} prev={prev} err={err} conn={conn} view={view} setView={setView} a={a} frozen={frozen} setFrozen={setFrozen}
        onQuery={conn.engine === 'mongodb' ? null : (q) => openTab({ connectionId: conn.id, title: 'Activity query', ...(conn.engine === 'valkey' ? { command: q } : { sql: q }) })} />
      {plan && createPortal(
        <div className="fixed inset-0 z-[60] flex items-center justify-center bg-black/40 p-4" onMouseDown={() => setPlan(null)}>
          <div role="dialog" aria-label={`Plan of session ${plan.s.id}`} className="flex max-h-[80vh] w-full max-w-3xl flex-col rounded-xl border bg-surface p-4 shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
            <div className="mb-2 text-sm font-semibold">Plan of session {plan.s.id}</div>
            <pre className="mb-2 max-h-24 overflow-auto whitespace-pre-wrap rounded border bg-bg p-2 font-mono text-[11px]">{plan.s.statement}</pre>
            <pre className="min-h-0 flex-1 overflow-auto whitespace-pre rounded border bg-bg p-2 font-mono text-[11px]">{plan.text}</pre>
            <div className="mt-2 flex justify-end"><Button size="sm" variant="ghost" onClick={() => setPlan(null)}>Close</Button></div>
          </div>
        </div>, document.body)}
      {dialog}
    </>
  )
}

const system = (s) => s.user === 'system user' || s.user === 'event_scheduler' || s.command === 'replication'

export function ActivityView({ d, prev, err, conn, view, setView, a, frozen, setFrozen, onQuery }) {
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
        <span className="truncate text-xs text-muted">{conn.label}{d?.server ? `, answered by ${d.server}` : ''}</span>
        {d && <span className="text-xs tabular-nums text-muted"><Time at={d.atMs} format="time" /></span>}
        <Button size="sm" variant={frozen ? 'primary' : 'outline'} onClick={() => setFrozen(!frozen)} title="Hold this reading still while you read it">{frozen ? 'Held. Resume' : 'Hold'}</Button>
      </div>
      <div className="min-h-0 flex-1 space-y-3 overflow-auto p-3">
        {err && <div className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-xs text-danger">{err}{d ? ' What is shown is the last reading.' : ''}</div>}
        {!d && !err && <p className="text-sm text-muted" role="status">Asking {conn.label}.</p>}
        {d && !d.canEnd && <p className="text-xs text-muted">This connection is read-only here, so sessions cannot be ended.</p>}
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
