// SessionBar: the connection a tab holds, under the query bar: who the server thinks it is, its
// transaction with Commit and Roll back, what it changed, and when it is closed for being idle.
// Props: tab, conn, conns, patch(fields), onRun({sql}), say(text), onSplit (absent inside a split).
import { useEffect, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Badge, Button } from '../ui.jsx'
import { useDialog } from '../Dialog.jsx'
import { usePageVisible } from '../../lib/usePolling.jsx'
import { dbxApi, request } from '../../lib/dbxApi.js'
import { stepEnd, stepStart } from '../../lib/dbxLoop.js'
import { measureApi } from './measure/lib.js'
import { PRODUCT, connsFor } from '../../lib/dbxOpen.js'

const ISOLATION = ['READ UNCOMMITTED', 'READ COMMITTED', 'REPEATABLE READ', 'SERIALIZABLE']
const CHIPS = 6

// A session's ages are the server's, as of the moment its state arrived; since then this clock counts.
const arrived = new WeakMap()
const sinceArrival = (s, now) => {
  if (!arrived.has(s)) arrived.set(s, now)
  return Math.max(0, now - arrived.get(s))
}

export function clock(ms) {
  const s = Math.max(0, Math.floor(ms / 1000))
  const h = Math.floor(s / 3600)
  const m = Math.floor(s / 60) % 60
  return `${h ? `${h}:${String(m).padStart(2, '0')}` : m}:${String(s % 60).padStart(2, '0')}`
}

// offReason is why a connection cannot hold a session, known before the first run says it.
export function offReason(tab, conn) {
  if (tab.sessionOff && tab.sessionOffFor === tab.connectionId) return tab.sessionOff
  if (conn?.engine === 'clickhouse') return 'ClickHouse is reached over HTTP here: each run is a request of its own.'
  if (conn?.transport === 'exec') return 'This database is reached by running its client inside the container, so no connection can be held. Each run is a connection of its own.' + (conn.exposable ? ' Expose it for the tools to give it an address, and it can hold one.' : '')
  return ''
}

const endedText = (why) => String(why || '').replace(/^this session has ended(: )?/, '') || 'the server closed it'

const CHIP = { set: '', var: '', temp: 'temporary table ', prepare: 'prepared ', use: 'database ', listen: 'listens to ', cursor: 'cursor ', lock: '', doc: '' }
const plural = (n, one) => `${Number(n).toLocaleString('en-US')} ${one}${n === 1 ? '' : 's'}`
export const chipText = (c) => (c.kind === 'doc' ? `${c.name}: ${plural(c.count, 'document')} changed` : c.kind === 'lock' ? plural(c.count, 'advisory lock') : `${CHIP[c.kind] || ''}${c.name}`)

// Account is who the tab signs in as, and the others DBCanvas made that it could be. They are asked
// for when somebody opens the list, not with every tab.
export function Account({ tab, conn, onPick, disabled, initial = null }) {
  const [d, setD] = useState(initial)
  const [open, setOpen] = useState(!!initial)
  useEffect(() => { setD(initial); setOpen(!!initial) }, [conn.id]) // eslint-disable-line react-hooks/exhaustive-deps
  const now = tab.runAs || conn.user || ''
  const show = () => {
    setOpen((o) => !o)
    if (!d) request('GET', `/api/dbexplorer/connections/${encodeURIComponent(conn.id)}/accounts`).then(setD).catch((e) => setD({ accounts: [], why: e.message }))
  }
  if (!now) return null
  const list = d?.accounts || []
  return (
    <span className="inline-flex flex-wrap items-center gap-1">
      <button type="button" onClick={show} aria-expanded={open} disabled={disabled} title="The account this tab signs in as. Pick another to see what it sees and may do."
        className={`rounded border px-1 py-0.5 text-[11px] hover:bg-surface2 disabled:opacity-60 ${tab.runAs ? 'border-warning/50 text-warning' : ''}`}>as {now}</button>
      {open && !d && <span className="text-muted">Reading the accounts…</span>}
      {open && d && list.length > 1 && (
        <select aria-label="Run as" value={now} disabled={disabled} onChange={(e) => { setOpen(false); onPick(list.find((x) => x.name === e.target.value)) }} className="rounded border bg-bg px-1 py-0.5 text-[11px]">
          {list.map((x) => <option key={x.name} value={x.name}>{x.name}, {x.what}</option>)}
        </select>
      )}
      {open && d && list.length < 2 && <span className="text-muted">{d.why || d.error?.message || 'There is no other account to pick.'}</span>}
    </span>
  )
}

export function SessionBar({ tab, conn, conns, patch, onRun, say, onSplit }) {
  const [dialog, ask] = useDialog()
  const visible = usePageVisible()
  const [now, setNow] = useState(() => Date.now())
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [all, setAll] = useState(false)
  const held = tab.session
  const ses = held && held.connectionId === tab.connectionId ? held : null
  const tx = (ses && ses.tx) || { state: 'none' }
  const passed = ses ? sinceArrival(ses, now) : 0
  const left = ses ? ses.closesInMs - passed : Infinity
  const inTx = tx.state !== 'none'
  const warn = !!ses && !tab.running && left < 60000

  // The tab moved to another connection: the one it held is let go now, not at its next run, so its
  // locks do not outlive the reason for them.
  useEffect(() => {
    if (!held || held.connectionId === tab.connectionId || tab.running) return
    dbxApi.sessionClose(held.id).catch(() => {})
    patch({ session: null })
  }, [held, tab.connectionId, tab.running]) // eslint-disable-line react-hooks/exhaustive-deps

  const ticking = !!ses && visible && (inTx || left < 90000)
  useEffect(() => {
    if (!ticking) return undefined
    const t = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(t)
  }, [ticking])

  // The server is asked only when it could have something to say: on return to the tab, while a
  // transaction is open, and around the time the session is closed for being idle.
  const patchRef = useRef(patch)
  patchRef.current = patch
  const id = ses ? ses.id : ''
  const near = left < 75000
  useEffect(() => {
    if (!id || !visible || tab.running || busy) return undefined
    let gone = false
    const read = () => dbxApi.sessionGet(id).then((d) => {
      if (gone) return
      if (d.ended) patchRef.current({ session: null, sessionEnded: endedText(d.ended) })
      else if (d.session) patchRef.current({ session: d.session })
      setNow(Date.now())
    }).catch(() => {})
    read()
    const wait = !inTx && !near ? Math.max(1000, Math.min(left - 70000, 2 ** 31 - 1)) : 0
    const t = wait ? setTimeout(read, wait) : setInterval(read, 5000)
    return () => { gone = true; clearTimeout(t); clearInterval(t) }
  }, [id, visible, tab.running, busy, inTx, near]) // eslint-disable-line react-hooks/exhaustive-deps

  if (!conn) return tab.offer && !tab.connectionId ? <div className="border-b text-xs"><Offer offer={tab.offer} conns={conns} onPick={(c) => patch(pickedServer(tab, c))} onClose={() => patch({ offer: null })} /></div> : null

  // What the bar sends runs in the session without taking the place of the result on screen.
  const exec = async (text, done) => {
    setBusy(true); setErr('')
    const stepId = `b-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    patch((t) => ({ steps: stepStart(t.steps, stepId, text) }))
    let res
    try {
      res = await dbxApi.query({ connectionId: tab.connectionId, queryId: stepId, sessionId: ses.id, database: tab.database, ...(conn.engine === 'valkey' ? { command: text } : { sql: text }) })
    } catch (e) { res = { error: { message: e.message } } }
    patch((t) => ({
      steps: stepEnd(t.steps, stepId, res),
      ...(res.sessionEnded ? { session: null, sessionEnded: endedText((res.session && res.session.closed) || (res.error && res.error.message)) } : res.session ? { session: res.session } : {}),
    }))
    setBusy(false)
    if (res.error) setErr(res.error.display || res.error.message)
    else if (done && say) say(done)
  }
  const swap = async (call) => {
    setBusy(true); setErr('')
    try {
      const d = await call()
      if (d.session) patch({ session: d.session, sessionEnded: '' })
      else if (d.ended) patch({ session: null, sessionEnded: endedText(d.ended) })
      else if (d.error) { patch({ session: null }); setErr(d.error.display || d.error.message) }
    } catch (e) { setErr(e.message) }
    setBusy(false)
  }
  const reset = async () => {
    if (inTx && !await ask.confirm({ title: 'Reset this session?', body: 'The open transaction is rolled back, and the settings and temporary tables of this session are gone.', confirmLabel: 'Reset', danger: true })) return
    swap(() => dbxApi.sessionReset(ses.id))
  }

  // MongoDB has no statement for this: the session's own calls are behind the buttons.
  const mongoTx = async (action, done) => {
    setBusy(true); setErr('')
    const d = await measureApi.tx(ses.id, action).catch((e) => ({ error: { message: e.message } }))
    if (d.sessionEnded) patch({ session: null, sessionEnded: endedText(d.session && d.session.closed) })
    else if (d.session) patch({ session: d.session })
    setBusy(false)
    if (d.error) setErr(d.error.display || d.error.message)
    else if (say) say(done)
  }
  const pickAccount = async (a) => {
    const to = !a || a.name === conn.user ? '' : a.name
    if (to === (tab.runAs || '')) return
    if (inTx && !await ask.confirm({ title: `Sign in as ${a.name}?`, body: 'The open transaction is rolled back, and the settings and temporary tables of this session are gone.', confirmLabel: 'Sign in', danger: true })) return
    if (ses) dbxApi.sessionClose(ses.id).catch(() => {})
    patch({ runAs: to, session: null, sessionEnded: ses ? `the tab changed account${inTx ? ', and its open transaction was rolled back' : ''}` : '' })
  }

  const off = offReason(tab, conn)
  const mongo = conn.engine === 'mongodb'
  const sql = conn.engine === 'mysql' || conn.engine === 'postgres'
  const stop = busy || tab.running
  const why = tab.running ? 'A statement is running in this session.' : ''
  const age = inTx ? clock((tx.ageMs || 0) + passed) : ''
  const count = tx.statements || 0
  const words = tx.state === 'multi' ? `MULTI for ${age}, ${count} queued`
    : tx.state === 'failed' ? `failed transaction, open for ${age}`
      : `transaction open for ${age}, ${count} ${count === 1 ? 'statement' : 'statements'}`
  const changes = (ses && ses.changes) || []
  const shown = all ? changes : changes.slice(0, CHIPS)
  const setIso = (lvl) => exec(conn.engine === 'postgres' ? `SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL ${lvl}` : `SET SESSION TRANSACTION ISOLATION LEVEL ${lvl}`,
    inTx ? `${lvl.toLowerCase()} from the next transaction on.` : '')
  const small = 'rounded border bg-bg px-1 py-0.5 text-[11px] disabled:opacity-60'

  return (
    <div className="border-b text-xs" aria-label="Session" role="group">
      {dialog}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-1">
        {ses ? (
          <>
            <span className="flex min-w-0 items-center gap-1.5" title={`${conn.engine === 'mongodb' ? 'The session id' : conn.engine === 'postgres' ? 'The backend pid' : 'The connection id'} as the server knows it, and the server that answers.`}>
              <Icon.Link size={12} className="shrink-0 text-muted" />
              <span className="font-mono">{conn.engine === 'postgres' ? 'pid ' : 'id '}{ses.serverId ? (ses.serverId.length > 14 ? `${ses.serverId.slice(0, 12)}…` : ses.serverId) : 'not known'}</span>
              <span className="truncate text-muted">on {ses.server || conn.label}{conn.engine === 'valkey' ? ` · db ${ses.database || 0}` : ''}</span>
              <Account tab={tab} conn={conn} onPick={pickAccount} disabled={stop} />
              {ses.standing && <Badge tone="warning">{ses.standing === 'replica' && conn.engine === 'postgres' ? 'replica, in recovery' : ses.standing}</Badge>}
            </span>
            {inTx ? (
              <span className="flex items-center gap-1.5">
                <span className={`tabular-nums ${tx.state === 'failed' ? 'text-danger' : 'text-warning'}`}>{words}</span>
                {tx.state !== 'failed' && (
                  <Button size="sm" variant="outline" className="!px-2 !py-0.5 !text-[11px]" disabled={stop} why={why}
                    onClick={() => (tx.state === 'multi' ? exec('EXEC', 'Executed.') : mongo ? mongoTx('commit', 'Committed.') : exec('COMMIT', 'Committed.'))}>{tx.state === 'multi' ? 'Exec' : 'Commit'}</Button>
                )}
                <Button size="sm" variant="outline" className="!px-2 !py-0.5 !text-[11px]" disabled={stop} why={why}
                  onClick={() => (tx.state === 'multi' ? exec('DISCARD', 'Discarded.') : mongo ? mongoTx('rollback', 'Rolled back.') : exec('ROLLBACK', 'Rolled back.'))}>{tx.state === 'multi' ? 'Discard' : 'Roll back'}</Button>
                {mongo && tx.state === 'open' && tx.limitS > 0 && <span className="text-muted">MongoDB ends it by itself after {clock(tx.limitS * 1000)}</span>}
                {mongo && tx.state === 'failed' && <span className="text-muted">MongoDB has ended it. Nothing in it was kept.</span>}
              </span>
            ) : mongo ? (
              <Button size="sm" variant="outline" className="!px-2 !py-0.5 !text-[11px]" disabled={stop} why={why} title="What runs in this tab is then one transaction, until you commit or roll back"
                onClick={() => mongoTx('begin', 'A transaction is open.')}>Begin a transaction</Button>
            ) : <span className="text-muted">no transaction</span>}
            {sql && ses.isolation && (
              <select aria-label="Isolation level" value={ses.isolation} disabled={stop} onChange={(e) => setIso(e.target.value)} className={small}
                title={inTx ? 'Changes from the next transaction on.' : 'The isolation level of this session.'}>
                {!ISOLATION.includes(ses.isolation) && <option value={ses.isolation}>{ses.isolation.toLowerCase()}</option>}
                {ISOLATION.map((l) => <option key={l} value={l}>{l.toLowerCase()}</option>)}
              </select>
            )}
            {conn.engine === 'mysql' && ses.autocommit && (
              <label className="inline-flex items-center gap-1" title={inTx ? 'Commit or roll back first: turning autocommit on commits.' : 'Off: the first statement opens a transaction, until you commit or roll back.'}>
                <input type="checkbox" checked={ses.autocommit === 'on'} disabled={stop || inTx} onChange={(e) => exec(`SET SESSION autocommit = ${e.target.checked ? 1 : 0}`)} />
                autocommit
              </label>
            )}
            {changes.length > 0 && (
              <span className="flex min-w-0 flex-wrap items-center gap-1">
                <span className="text-muted">changed:</span>
                {shown.map((c) => (
                  <span key={`${c.kind}-${c.name}`} title={c.setup || ''} className="max-w-[180px] truncate rounded bg-surface2 px-1.5 py-0.5 font-mono text-[11px]">{chipText(c)}</span>
                ))}
                {changes.length > CHIPS && <button type="button" className="text-primary hover:underline" onClick={() => setAll((x) => !x)}>{all ? 'fewer' : `${changes.length - CHIPS} more`}</button>}
              </span>
            )}
          </>
        ) : (
          <span className="min-w-0 text-muted">
            {!off && <Account tab={tab} conn={conn} onPick={pickAccount} disabled={stop} />}{' '}
            {off ? <><b className="font-medium text-fg">No session.</b> {off}</>
              : tab.sessionEnded ? <><b className="font-medium text-warning">The session ended:</b> {endedText(tab.sessionEnded)}. The next run opens a new one.</>
                : 'No session yet. The first run opens a connection that this tab keeps.'}
          </span>
        )}
        <span className="ml-auto flex shrink-0 items-center gap-1.5">
          {ses && <button type="button" disabled={stop} onClick={reset} title={why || 'Replace the connection: its transaction, settings and temporary tables are gone.'} className="rounded border px-1.5 py-0.5 text-[11px] hover:bg-surface2 disabled:opacity-50">Reset</button>}
          {onSplit && (
            <button type="button" onClick={onSplit} disabled={!!off} title={off || 'Open a second session beside this one, to try a lock wait or a deadlock step by step.'}
              className="inline-flex items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] hover:bg-surface2 disabled:opacity-50"><Icon.Split size={11} /> Split</button>
          )}
        </span>
      </div>
      {ses && ses.note && <p className={`px-3 pb-1 text-[11px] ${ses.pooled ? 'text-warning' : 'text-muted'}`}>{ses.note}</p>}
      {ses && ses.standingNote && <p className="px-3 pb-1 text-[11px] text-warning">{ses.standingNote}</p>}
      {ses && tab.sessionEnded && <p className="px-3 pb-1 text-[11px] text-muted">The session before this one was closed: {endedText(tab.sessionEnded)}.</p>}
      {warn && (
        <div role="status" className="flex flex-wrap items-center gap-2 border-t border-warning/40 bg-warning/10 px-3 py-1 text-warning">
          <Icon.StatusWarn size={13} className="shrink-0" />
          <span className="tabular-nums">{left > 0 ? `Closes in ${clock(left)} for being idle` : 'Closing for being idle'}{inTx ? ', and its transaction is rolled back.' : '.'}</span>
          <Button size="sm" variant="outline" className="!px-2 !py-0.5 !text-[11px]" disabled={busy} onClick={() => swap(() => dbxApi.sessionKeep(ses.id))}>Keep it open</Button>
        </div>
      )}
      {err && (
        <p role="alert" className="flex items-start gap-2 px-3 pb-1 text-danger"><span className="min-w-0 flex-1">{err}</span>
          <button type="button" aria-label="Dismiss the error" onClick={() => setErr('')}><Icon.Close size={11} /></button></p>
      )}
      {tab.offer && <Offer offer={tab.offer} ran={(tab.steps || []).length > 0} running={tab.running} onRun={() => { patch({ offer: { ...tab.offer, setup: '' } }); onRun({ sql: tab.offer.setup }) }} onClose={() => patch({ offer: null })} />}
    </div>
  )
}

// pickedServer moves a tab that came without a server to the one chosen for it. Its text was in the
// SQL editor; MongoDB and Valkey read theirs from the command.
export const pickedServer = (tab, c) => ({
  connectionId: c.id, offer: { ...tab.offer, pick: false },
  ...(c.engine === 'mongodb' || c.engine === 'valkey' ? { command: tab.sql } : {}),
})

// Offer is what came with a tab opened from another tool: where it is from, what the reader should
// know about it, a card's Setup to be run first or not, and the choice of a server when its own is
// not running.
export function Offer({ offer, ran, running, conns, onPick, onRun, onClose }) {
  const servers = offer.pick && onPick ? connsFor(conns, offer) : null
  const product = PRODUCT[offer.engine] || ''
  return (
    <div className="flex flex-wrap items-start gap-2 border-t bg-surface2/50 px-3 py-1.5" role="note">
      <div className="min-w-0 flex-1">
        <p>From {offer.from || 'the Query Runner'}{offer.name && offer.name !== offer.title ? `, ${offer.name}` : ''}{offer.title ? <>, <b className="font-medium">{offer.title}</b></> : ''}.{ran ? '' : ' Nothing has run here.'}{offer.note ? ` ${offer.note}` : ''}</p>
        {servers && servers.length > 0 && (
          <label className="mt-1 flex flex-wrap items-center gap-1.5">
            <span className="text-warning">{offer.name ? `${offer.name} is not among the running servers.` : 'It does not say which running server it is from.'}</span>
            <span>Open it on</span>
            <select value="" onChange={(e) => onPick(servers.find((c) => c.id === e.target.value))} className="max-w-[260px] rounded border bg-bg px-1 py-0.5 text-xs">
              <option value="">{`Pick a ${product} server…`}</option>
              {servers.map((c) => <option key={c.id} value={c.id}>{c.stackName} · {c.label}</option>)}
            </select>
          </label>
        )}
        {servers && !servers.length && <p className="mt-1 text-warning">No {product} server is running here. Deploy one, press Refresh, then pick it here.</p>}
        {offer.setup && <pre className="mt-1 max-h-24 overflow-auto rounded bg-bg p-1.5 font-mono text-[11px]">{offer.setup}</pre>}
      </div>
      {offer.setup && onRun && <Button size="sm" variant="outline" disabled={running} why="A statement is running in this session." onClick={onRun}>Run this setup first</Button>}
      <button type="button" aria-label="Dismiss" onClick={onClose} className="mt-1 text-muted hover:text-fg"><Icon.Close size={12} /></button>
    </div>
  )
}
