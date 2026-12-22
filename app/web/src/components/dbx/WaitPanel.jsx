import { LoopDialog } from './LoopHandoff.jsx'
import { SendEvidence } from './Evidence.jsx'
import { Queries as ShownQueries } from './Queries.jsx'
import { captureReason, errorCells, lastRunAt, nodeOf, openLogAt, openNode, takeCore } from '../../lib/dbxOut.js'
import { holderWaiter, loopReason, serverOf } from '../../lib/dbxLoop.js'
import { useEffect, useRef, useState } from 'react'
import { Badge, Button } from '../ui.jsx'
import { Icon } from '../Icons.jsx'
import { useDialog } from '../Dialog.jsx'
import { request, cellDisplay } from '../../lib/dbxApi.js'
import { waitCell } from '../../lib/dbxKeep.js'

// What a running statement waits for, in the result area while it runs (WaitPanel); what remains of
// that when it has ended (WaitSummary); and what is known about an error, under it (ErrorHelp).
//
// The server reads the statement once a second on the session's second connection (app/dexwait.go),
// from a little before its first second. This only shows the latest reading.

export const waitApi = {
  wait: (ses) => request('GET', `/api/dbexplorer/sessions/${ses}/wait`),
  help: (req) => request('POST', '/api/dbexplorer/errorhelp', req),
  kill: (req) => request('POST', '/api/dbexplorer/kill', req),
}

export const secs = (ms) => {
  if (ms == null) return ''
  const s = Math.max(0, ms) / 1000
  if (s < 10) return `${s.toFixed(1)} s`
  if (s < 120) return `${Math.round(s)} s`
  if (s < 7200) return `${Math.floor(s / 60)} min ${Math.round(s % 60)} s`
  return `${Math.floor(s / 3600)} h ${Math.round((s % 3600) / 60)} min`
}
const count = (n) => Number(n).toLocaleString('en-US')
const oneLine = (s) => (s || '').replace(/\s+/g, ' ').trim()

export function ownerText(owner, tab) {
  if (!owner) return ''
  if (owner.tool === 'queryrun') return owner.card ? `Query Runner: ${owner.card}` : 'Query Runner'
  return tab?.session?.id === owner.session ? 'this tab' : 'another Explorer tab'
}

// endSession asks, then ends a session. It resolves to a message, or '' when it was not done.
export async function endSession(ask, who, req) {
  const whole = req.mode === 'session'
  const ok = await ask.confirm({
    title: whole ? `End session ${who.id}?` : `End the statement of session ${who.id}?`,
    body: [
      [who.user && `${who.user}${who.host ? ` from ${who.host}` : ''}`, oneLine(who.statement).slice(0, 160)].filter(Boolean).join(': '),
      whole ? 'Its connection is closed, and an open transaction is rolled back.' : 'Its connection and its transaction stay.',
      who.rowsModified ? `It has changed ${count(who.rowsModified)} rows. Undoing that can take as long as it took to write them.` : '',
    ].filter(Boolean).join(' '),
    confirmLabel: whole ? 'End session' : 'End statement', danger: true,
  })
  if (!ok) return ''
  try {
    const r = await waitApi.kill(req)
    return r.error ? r.error.display || r.error.message : 'done'
  } catch (e) {
    return e.message
  }
}

// onCapture({sql, running}) opens the capture question (CaptureDialog.jsx).
export function WaitPanel({ tab, conn, onCancel, goPage, patch, onCapture }) {
  const [d, setD] = useState(null)
  const [err, setErr] = useState('')
  const [, tick] = useState(0)
  const ses = tab.session?.id
  useEffect(() => {
    let live = true
    let timer
    const poll = async () => {
      try {
        const r = await waitApi.wait(ses)
        if (live) { setD(r); setErr('') }
      } catch (e) {
        if (live) setErr(e.message)
      }
      if (live) timer = setTimeout(poll, 1000)
    }
    timer = setTimeout(poll, 1000)
    const clock = setInterval(() => tick((n) => n + 1), 500)
    return () => { live = false; clearTimeout(timer); clearInterval(clock) }
  }, [ses, tab.queryId])
  const [dialog, ask] = useDialog()
  const [said, setSaid] = useState('')
  const [pair, setPair] = useState(null) // the holder and the waiter as Query Runner cards
  const reproduce = (h) => setPair(holderWaiter({ holder: { sql: h.statement }, waiter: { sql: tab.ranSql } })
    .map((c) => ({ database: h.db || tab.database, ...serverOf(conn, c.id === 'waiter' ? tab : null), ...c })))
  const end = async (h) => {
    const m = await endSession(ask, h, { sessionId: ses, id: h.id, mode: 'session', server: d?.server || '', allowWrites: !!tab.armed })
    setSaid(m === 'done' ? `Session ${h.id} was ended.` : m)
  }
  const core = async () => {
    try { const m = await takeCore(ask, await nodeOf(conn, { session: ses, server: d?.server || '' })); if (m) setSaid(m) } catch (e) { setSaid(e.message) }
  }
  return (
    <>
      <WaitView d={d} err={err} tab={tab} conn={conn} said={said} elapsed={Date.now() - (tab.runningSince || Date.now())}
        onCancel={onCancel} onEnd={end} onCore={core} onCapture={onCapture && tab.ranSql ? () => onCapture({ sql: tab.ranSql, running: true }) : undefined} onLoop={tab.ranSql && !loopReason(conn) ? reproduce : undefined} onActivity={goPage && ((id) => { patch?.({ activityFocus: id || '' }); goPage('activity') })} />
      {dialog}
      {pair && <LoopDialog tab={tab} conn={conn} cards={pair} onClose={() => setPair(null)}
        notes={['The holder runs its last statement, keeps its transaction open for 5 s and rolls back. What it ran before that is not here.']} />}
    </>
  )
}

// WaitView draws one reading.
export function WaitView({ d, err, tab, conn, elapsed, said, onCancel, onEnd, onActivity, onLoop, onCapture, onCore }) {
  const v = d?.view
  const readOnly = !!(conn?.readOnly && !tab?.armed)
  const cluster = v?.kind === 'cluster'
  const wait = v && ['row', 'table', 'metadata', 'lock', 'cluster'].includes(v.kind)
  const h = v?.holder
  return (
    <div className="h-full overflow-auto p-4 text-sm" aria-live="off">
      <div className="flex flex-wrap items-center gap-2">
        <Icon.Pulse size={15} className={wait ? 'text-warning' : 'text-primary'} />
        <span className="font-medium">{v ? v.sentence : 'Running.'}</span>
        <span className="font-mono text-xs tabular-nums text-muted">
          {secs(elapsed)}{wait && v.waitMs ? `, waiting for ${secs(v.waitMs)} of it` : ''}
        </span>
        <span className="flex-1" />
        {onCancel && <Button size="sm" variant="outline" onClick={onCancel}>Cancel my statement</Button>}
      </div>

      {wait && <Drawing v={v} tab={tab} />}

      {v?.total > 0 && (
        <div className="mt-3 max-w-xl">
          <div className="h-1.5 overflow-hidden rounded-full bg-surface2"><div className="h-full rounded-full bg-primary" style={{ width: `${Math.min(100, (v.done / v.total) * 100)}%` }} /></div>
          <p className="mt-1 text-xs text-muted">{v.phase}: {((v.done / v.total) * 100).toFixed(0)}%</p>
        </div>
      )}

      {wait && !cluster && (h || onActivity) && (
        <div className="mt-3 flex flex-wrap items-center gap-2">
          {h && onEnd && (
            <Button size="sm" variant="danger" onClick={() => onEnd(h)} disabled={readOnly || !h.killable}
              why={readOnly ? 'This connection is read-only here.' : 'The server does not let this session be ended.'}>End the session that holds it</Button>
          )}
          {onActivity && <Button size="sm" variant="outline" onClick={() => onActivity(h?.id)}>Open in Activity</Button>}
          {onLoop && h?.statement && <Button size="sm" variant="outline" onClick={() => onLoop(h)} title="Send both statements to the Query Runner as two cards. You see them first, and nothing starts there.">Reproduce in Query Runner</Button>}
        </div>
      )}
      {(onCapture || onCore || wait) && (
        <div className="mt-2 flex flex-wrap items-center gap-2">
          {onCapture && <Button size="sm" variant="subtle" disabled={!!captureReason(conn)} why={captureReason(conn)} onClick={onCapture} title="Record this session's traffic at the proxy and the server, and run the statement once more">Capture in Packets</Button>}
          {onCore && !captureReason(conn) && <Button size="sm" variant="subtle" onClick={onCore} title="For a server that is stuck: keep its memory, to read what every thread waits for. It is asked first.">Take a core of the server</Button>}
          {wait && <SendEvidence title={`Lock wait on ${conn?.label || 'the server'}`} cells={() => [waitCell({ conn, tab, view: v })]} />}
        </div>
      )}
      {said && <p className="mt-2 text-xs text-muted" role="status">{said}</p>}

      {v && (
        <dl className="mt-3 flex flex-wrap gap-x-6 gap-y-1 text-xs">
          {v.state && <Fact label="Server says" value={v.state} />}
          {v.rowsExamined != null && <Fact label="Rows read so far" value={count(v.rowsExamined)} />}
          {v.timeout && <Fact label="Ends by itself in" value={`${secs(v.timeout.leftMs)} (${v.timeout.name}, ${secs(v.timeout.seconds * 1000)})`} />}
          {(v.facts || []).map((f) => <Fact key={f.label} label={f.label} value={f.value} />)}
          {v.serverId && <Fact label="Session" value={`${v.serverId}${d.server ? ` on ${d.server}` : ''}`} />}
        </dl>
      )}
      {(v?.maybe || []).length > 0 && (
        <div className="mt-3">
          <p className="text-xs text-muted">The server does not say who holds it. These sessions have a transaction open:</p>
          <ul className="mt-1 space-y-1">
            {v.maybe.map((m) => <li key={m.id} className="rounded-md border px-2 py-1 text-xs"><Who h={m} tab={tab} /></li>)}
          </ul>
        </div>
      )}
      {(v?.notes || []).map((n) => <p key={n} className="mt-2 text-xs text-muted">{n}</p>)}
      <Queries list={v?.queries} />
      {(err || d?.error || d?.ended) && <p className="mt-2 text-xs text-warning">{err || d.error || d.ended}</p>}
    </div>
  )
}

const Fact = ({ label, value }) => (
  <div className="flex gap-1.5"><dt className="text-muted">{label}</dt><dd className="font-mono">{value}</dd></div>
)

const Box = ({ title, tone = '', children }) => (
  <div className={`min-w-0 flex-1 basis-52 rounded-lg border p-2.5 text-xs ${tone}`}>
    <div className="mb-1 text-[11px] font-semibold text-muted">{title}</div>
    {children}
  </div>
)
const Arrow = ({ text }) => (
  <div className="flex shrink-0 flex-col items-center justify-center text-[11px] text-muted"><span>{text}</span><span aria-hidden="true">→</span></div>
)

function Who({ h, tab }) {
  const own = ownerText(h.owner, tab)
  return (
    <span className="flex flex-wrap items-center gap-1.5">
      <b className="font-mono">{h.id}</b>
      <span className="text-muted">{h.user}{h.host ? ` from ${h.host}` : ''}</span>
      {own && <Badge tone="primary">{own}</Badge>}
    </span>
  )
}

// Drawing is you, the thing, and who holds it.
// who names the waiting session, when it is not this tab's.
export function Drawing({ v, tab, who = 'You' }) {
  const h = v.holder
  const t = v.thing || {}
  return (
    <div className="mt-3 flex flex-wrap items-stretch gap-2">
      <Box title={who}>
        <div className="font-mono">{v.serverId}</div>
        <div className="mt-1 line-clamp-3 break-words font-mono text-[11px]">{oneLine(tab?.ranSql || tab?.sql)}</div>
      </Box>
      <Arrow text="wants" />
      <Box title="What" tone="border-warning/50 bg-warning/5">
        <div className="font-medium">{t.text}</div>
        {t.data && <div className="mt-1 break-all font-mono">{t.data}</div>}
        {t.index && <div className="text-muted">index {t.index}</div>}
        {t.mode && <div className="text-muted">asked for {t.mode}{t.held ? `, held as ${t.held}` : ''}</div>}
      </Box>
      <Arrow text={v.kind === 'cluster' ? 'waits for' : 'held by'} />
      {v.kind === 'cluster' ? (
        <Box title="Which member" tone={v.behind ? 'border-danger/40 bg-danger/5' : ''}>
          {v.behind ? <><div className="font-medium">{v.behind.label}</div>
            <div className="mt-1 text-muted">{v.behind.queue > 0 ? `${count(v.behind.queue)} write sets it has yet to apply, the most of any member.` : 'No queue now.'}{v.behind.paused > 0 ? ` It asked the others to pause ${count(v.behind.paused)} times.` : ''}</div></>
            : <span className="text-muted">No single member stands out.</span>}
        </Box>
      ) : h ? (
        <Box title="Who holds it" tone="border-danger/40 bg-danger/5">
          <Who h={h} tab={tab} />
          {h.statement && <div className="mt-1 line-clamp-3 break-words font-mono text-[11px]" title={h.statement}>{oneLine(h.statement)}</div>}
          {!h.statement && <div className="mt-1 text-muted">What it ran last is not known.</div>}
          <div className="mt-1 text-muted">
            {h.idle ? `Runs nothing for ${secs(h.idleS * 1000)}${h.trxAgeS != null ? ', with its transaction still open' : ''}. That was its last statement.` : 'Running this now.'}
            {h.trxAgeS != null && ` Transaction open for ${secs(h.trxAgeS * 1000)}.`}
            {(h.waitsFor || []).length > 0 && ` It waits itself, for ${h.waitsFor.join(', ')}.`}
          </div>
          {v.others > 0 && <div className="mt-1 text-muted">{v.others} more {v.others === 1 ? 'session holds' : 'sessions hold'} it too.</div>}
        </Box>
      ) : <Box title="Who holds it"><span className="text-muted">Not known.</span></Box>}
    </div>
  )
}

const Queries = ({ list }) => <div className="mt-3 empty:hidden"><ShownQueries list={list} /></div>

// WaitSummary stays over the result of a statement that waited for a lock.
export function WaitSummary({ res, tab, conn }) {
  const w = res?.extra?.wait
  if (!w) return null
  return (
    <details className="shrink-0 border-b bg-warning/5 px-3 py-1.5 text-xs">
      <summary className="cursor-pointer">{w.sentence}{w.last?.holder && <span className="text-muted"> Session {w.last.holder.id} held it.</span>}</summary>
      {w.last && <Drawing v={w.last} tab={tab} />}
      {w.last && <div className="mt-2"><SendEvidence title={`Lock wait on ${conn?.label || 'the server'}`} cells={() => [waitCell({ conn, tab, view: w.last, sentence: w.sentence })]} /></div>}
    </details>
  )
}

export function ErrorHelp({ tab, conn, conns, err, res, goPage, openTab }) {
  const [state, setState] = useState({ busy: true })
  const asked = useRef(null)
  const wait = res?.extra?.wait
  const statement = tab.ranSql || tab.sql || ''
  useEffect(() => {
    if (asked.current === err) return
    asked.current = err
    // The Explorer's own refusals (DBX_…) say all there is to say.
    if (!err || !tab.connectionId || String(err.code || '').startsWith('DBX_')) { setState({}); asked.current = tab.connectionId ? err : null; return }
    setState({ busy: true })
    waitApi.help({ sessionId: tab.session?.id || '', connectionId: tab.connectionId, database: tab.database || '', statement, error: err, past: !!err.past })
      .then((r) => { if (asked.current === err) setState(r.error ? { failed: r.error } : { help: r.help }) })
      .catch((e) => { if (asked.current === err) setState({ failed: e.message }) })
  }, [err, tab.connectionId]) // eslint-disable-line react-hooks/exhaustive-deps
  const away = async (open) => { try { open(await nodeOf(conn, { session: tab.session?.id || '' })) } catch (e) { setState((s) => ({ ...s, went: e.message })) } }
  const on = !conn || captureReason(conn) || String(err?.code || '').startsWith('DBX_') ? {} : { onLog: () => away((n) => openLogAt(n, lastRunAt(tab))), onNode: () => away(openNode) }
  return <HelpView {...state} {...on} wait={wait} err={err} statement={statement} tab={tab} conn={conn} conns={conns} goPage={goPage} openTab={openTab} />
}

const READ_ONLY = ['1290', '1792', '1836', '3100', '10107', '13435']
const PAGE_LABEL = { activity: 'Open Activity', schema: 'Open Schema' }

export function HelpView({ busy, failed, help, wait, err, statement, tab, conn, conns, goPage, openTab, onLog, onNode, went }) {
  const w = wait || help?.wait
  const at = err?.position || help?.position
  // Where writes go: the entry point of the same database in the same stack.
  const writer = err?.name === 'READONLY' || err?.sqlState === '25006' || READ_ONLY.includes(String(err?.code))
    ? (conns || []).find((c) => conn && c.id !== conn.id && c.stackId === conn.stackId && c.group === conn.group && c.preferred) : null
  if (busy && !w && !at) return <p className="mt-3 text-xs text-muted" role="status">Looking for what the server knows about this error.</p>
  const links = (writer && openTab) || (help?.page && goPage) || onLog
  if (!help && !w && !at && !failed && !onLog) return null
  return (
    <div className="mt-3 space-y-3 rounded-lg border bg-surface p-3 text-sm">
      {help?.title && <div className="font-medium">{help.title}</div>}
      {at > 0 && <Excerpt text={statement} at={at} />}
      {w && <div><div className="font-medium">{w.sentence}</div>{w.last && <Drawing v={w.last} tab={tab} />}</div>}
      {(help?.points || []).map((p, i) => <p key={i} className="break-words text-[13px]">{p}</p>)}
      {help?.deadlock && <Deadlock d={help.deadlock} you={help.you} />}
      {help?.rows && <Rows r={help.rows} />}
      {help?.figures?.length > 0 && <dl className="flex flex-wrap gap-x-6 gap-y-1 text-xs">{help.figures.map((f) => <Fact key={f.label} label={f.label} value={f.value} />)}</dl>}
      {failed && <p className="text-xs text-muted">{failed}</p>}
      {links && (
        <div className="flex flex-wrap items-center gap-2">
          {writer && openTab && <Button size="sm" variant="outline" onClick={() => openTab({ connectionId: writer.id, database: tab.database, sql: statement, title: writer.label })}>Open this on {writer.label}</Button>}
          {help?.page === 'node' && onNode && <Button size="sm" variant="outline" onClick={onNode}>Open the node</Button>}
          {PAGE_LABEL[help?.page] && goPage && <Button size="sm" variant="outline" onClick={() => goPage(help.page)}>{PAGE_LABEL[help.page]}</Button>}
          {onLog && <Button size="sm" variant="outline" onClick={onLog} title="Log Summary reads this server's log and opens at the time of the error">Open its log at this time</Button>}
          {err && <SendEvidence title={`Error ${err.code || err.sqlState || ''} on ${conn?.label || 'the server'}`.replace('  ', ' ')} cells={() => errorCells({ err, help, statement, conn, wait: w })} />}
          {went && <span role="status" className="text-xs text-muted">{went}</span>}
        </div>
      )}
      <Queries list={help?.queries || (help?.rows?.sql ? [help.rows.sql] : null)} />
    </div>
  )
}

// excerptAt is the line a position is on, and how far along it. Positions count characters, not
// UTF-16 units.
export function excerptAt(text, at) {
  const chars = Array.from(text || '')
  if (at < 1 || at > chars.length + 1) return null
  const before = chars.slice(0, at - 1).join('')
  const start = before.lastIndexOf('\n') + 1
  const rest = chars.slice(at - 1).join('')
  return { line: before.split('\n').length, before: before.slice(start), after: rest.split('\n')[0] }
}

function Excerpt({ text, at }) {
  const e = excerptAt(text, at)
  if (!e) return null
  return (
    <div>
      <div className="text-xs text-muted">Line {e.line}</div>
      <pre className="mt-1 overflow-x-auto rounded-md border bg-bg p-2 font-mono text-xs">{e.before.slice(-60)}<mark className="rounded-sm bg-danger/25 text-fg">{e.after.slice(0, 1) || ' '}</mark>{e.after.slice(1, 80)}</pre>
    </div>
  )
}

function Deadlock({ d, you }) {
  return (
    <div>
      {d.at && <p className="mb-2 text-xs text-muted">At {d.at}, server time.</p>}
      <div className="grid gap-2 md:grid-cols-2">
        {d.txs.map((t) => (
          <div key={t.n} className={`rounded-lg border p-2.5 text-xs ${t.victim ? 'border-danger/40' : ''}`}>
            <div className="mb-1 flex flex-wrap items-center gap-1.5">
              <b className="font-mono">{t.thread || t.n}</b><span className="text-muted">{t.user}</span>
              {you && t.thread === you && <Badge tone="primary">you</Badge>}
              {t.victim && <Badge tone="danger">rolled back</Badge>}
            </div>
            <pre className="whitespace-pre-wrap break-words font-mono text-[11px]">{t.statement || 'Its statement is not known.'}</pre>
            {t.holds && <div className="mt-1"><span className="text-muted">Held</span> {t.holds}</div>}
            {t.waitsFor && <div className="mt-1"><span className="text-muted">Wanted</span> {t.waitsFor}</div>}
          </div>
        ))}
      </div>
      <details className="mt-2 text-xs"><summary className="cursor-pointer text-muted">The server&apos;s own report</summary><pre className="mt-1 max-h-64 overflow-auto rounded-md border bg-bg p-2 font-mono text-[11px]">{d.raw}</pre></details>
    </div>
  )
}

function Rows({ r }) {
  return (
    <div>
      <div className="mb-1 text-xs text-muted">{r.title}</div>
      <div className="max-h-56 overflow-auto rounded-md border">
        <table className="w-full border-collapse text-left text-xs">
          <thead><tr className="bg-surface2">{r.columns.map((c, i) => <th key={i} className="px-2 py-1 font-medium">{c.name}</th>)}</tr></thead>
          <tbody>{r.rows.map((row, i) => <tr key={i} className="border-t">{row.map((c, j) => <td key={j} className="px-2 py-1 font-mono">{cellDisplay(c)}</td>)}</tr>)}</tbody>
        </table>
      </div>
    </div>
  )
}
