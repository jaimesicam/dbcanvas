// CaptureDialog: this statement's traffic in Packets. What will be recorded is shown first; then the
// capture starts at the proxy and the servers on the session's path, the statement runs once in the
// tab as any other run, the capture ends, and Packets opens on it.
//   ask            { sql, running }: the statement as it ran, and whether it is running now
//   ensureSession  gives the tab's session, opening one when it has none
//   onRun, onCancel  the tab's own; onRun resolves to the result
//   CaptureButton  the button that opens it
import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Button } from '../ui.jsx'
import { nudgeHandoff, sendHandoff } from '../../lib/handoff.js'
import { captureReason, outApi } from '../../lib/dbxOut.js'
import { mayWrite } from '../../lib/dbxLoop.js'

export function CaptureButton({ conn, sql, onClick, label = 'Capture in Packets' }) {
  const why = captureReason(conn) || (String(sql || '').trim() ? '' : 'Write a statement first.')
  return (
    <button type="button" onClick={onClick} disabled={!!why}
      className="rounded-md border px-2 py-1 text-xs hover:bg-surface2 disabled:cursor-not-allowed disabled:opacity-50"
      title={why || 'Record this session\u2019s traffic at the proxy and the server, and run the statement once. You see what will be recorded first.'}>
      {label}
    </button>
  )
}

const ROLE = { proxy: 'proxy', server: 'server', shard: 'shard', config: 'config server', member: 'member' }

// CaptureView draws the question; the dialog below has the steps.
export function CaptureView({ plan, sql, engine = 'mysql', running, plain, setPlain, again, setAgain, why, onGo, onClose }) {
  const enc = plan?.encrypted
  const writes = mayWrite(sql, engine)
  return (
    <div role="dialog" aria-modal="true" aria-label="Capture this statement" onMouseDown={(e) => e.stopPropagation()}
      className="flex max-h-[85vh] w-full max-w-xl flex-col rounded-2xl border bg-surface text-sm shadow-xl">
      <div className="border-b px-5 py-3">
        <h2 className="text-base font-semibold">Capture this statement</h2>
        <p className="mt-0.5 text-xs text-muted">The recording starts first. The statement then runs once in this tab, and Packets opens on it.</p>
      </div>
      <div className="min-h-0 flex-1 space-y-3 overflow-auto px-5 py-3">
        <pre className="max-h-32 overflow-auto whitespace-pre-wrap rounded bg-bg p-2 font-mono text-xs">{sql}</pre>
        {!plan && !why && <p role="status" className="text-xs text-muted">Finding the path of this session.</p>}
        {why && <p role="alert" className="text-xs text-danger">{why}</p>}
        {plan && (
          <>
            <div>
              <p className="mb-1 text-xs text-muted">Recorded at</p>
              <ul className="space-y-1">
                {plan.taps.map((t) => (
                  <li key={t.nodeId} className="rounded-md border px-2 py-1 text-xs">
                    <b className="font-medium">{t.label}</b> <span className="text-muted">{ROLE[t.role] || t.role}</span>
                    <span className="mt-0.5 block break-words font-mono text-[11px] text-muted">{t.filter}</span>
                  </li>
                ))}
              </ul>
              <p className="mt-1 text-xs text-muted">
                {plan.one ? 'Only this session\u2019s connection is recorded.' : 'Other connections on the same port are recorded too; Packets opens on this statement.'}
                {' '}The client is DBCanvas, which is not a node, so the path starts at {plan.taps[0].label}.
              </p>
            </div>
            {running && (
              <fieldset className="space-y-1 text-xs">
                <legend className="mb-1 text-muted">It is running now</legend>
                <label className="flex items-center gap-1.5"><input type="radio" name="cap-again" checked={again} onChange={() => setAgain(true)} /> Cancel it, then run it once while recording</label>
                <label className="flex items-center gap-1.5"><input type="radio" name="cap-again" checked={!again} onChange={() => setAgain(false)} /> Record the rest of this run. Its text was sent before, so only the answer is there</label>
              </fieldset>
            )}
            {plan.canPlain && (again || !running) && (
              <label className="flex items-start gap-1.5 text-xs">
                <input type="checkbox" className="mt-0.5" checked={plain} onChange={(e) => setPlain(e.target.checked)} />
                <span>Use a connection without encryption, so that the text and the rows can be read. {plan.loses ? <span className="text-warning">The session is replaced and loses {plan.loses}.</span> : <span className="text-muted">The session is replaced; its settings are made again.</span>}</span>
              </label>
            )}
            {enc && (!plain || (running && !again)) && <p className="text-xs text-warning">This connection is encrypted: the capture shows sizes and times, not the text.</p>}
            {writes && (again || !running) && <p className="text-xs text-warning">{engine === 'mongodb' || engine === 'valkey' ? 'It writes. It runs once, and what it writes is kept.' : 'It writes. It runs once, and what it writes is kept unless the tab has a transaction open that you roll back.'}</p>}
            {(plan.notes || []).map((n) => <p key={n} className="text-xs text-muted">{n}</p>)}
          </>
        )}
      </div>
      <div className="flex items-center justify-end gap-2 border-t px-5 py-3">
        <Button variant="outline" size="sm" onClick={onClose}>Cancel</Button>
        <Button size="sm" disabled={!plan} why="The path is not known yet." onClick={onGo}>{running && !again ? 'Record the rest' : 'Record and run once'}</Button>
      </div>
    </div>
  )
}

const sleep = (ms) => new Promise((r) => { setTimeout(r, ms) })

export function CaptureDialog({ tab, conn, ask, ensureSession, onRun, onCancel, patch, say, onClose }) {
  const [plan, setPlan] = useState(null)
  const [why, setWhy] = useState('')
  const [plain, setPlain] = useState(false)
  const [again, setAgain] = useState(true)
  const [step, setStep] = useState('')
  const now = useRef(null)
  now.current = { tab, onRun, onCancel }
  const alive = useRef(true)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])

  useEffect(() => {
    let live = true
    ;(async () => {
      try {
        const s = tab.session ? { session: tab.session } : await ensureSession()
        if (s.error) throw new Error(s.error.display || s.error.message)
        if (!s.session) throw new Error('This connection cannot hold a session, so its traffic cannot be told apart.')
        const d = await outApi.capturePlan(s.session.id)
        if (!live) return
        if (!d.plan) { setWhy(d.why || d.ended || 'The path is not known.'); return }
        setPlan(d.plan)
        setPlain(!!d.plan.canPlain && !d.plan.loses)
      } catch (e) { if (live) setWhy(e.message) }
    })()
    return () => { live = false }
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

  // until waits for the page to have drawn a state of the tab.
  const until = async (ok, ms) => {
    for (const end = Date.now() + ms; Date.now() < end;) { if (ok(now.current.tab)) return true; await sleep(100) }
    return false
  }
  const go = async () => {
    const rest = ask.running && !again && now.current.tab.running
    let id = now.current.tab.session?.id
    let captureId = ''
    try {
      if (ask.running && again && now.current.tab.running) {
        setStep('Ending the statement that is running')
        await now.current.onCancel()
        if (!await until((t) => !t.running, 20000)) throw new Error('The statement did not end, so nothing was recorded.')
        id = now.current.tab.session?.id
        if (!id) throw new Error('The session ended with the statement. Run it again, then capture it.')
      }
      setStep('Starting the capture')
      const d = await outApi.capture(id, { seconds: rest ? 300 : 90, statement: ask.sql, plain: plain && !rest })
      if (d.session) {
        id = d.session.id
        patch({ session: d.session, sessionEnded: 'a connection without encryption took its place, for the capture' })
        await until((t) => t.session?.id === id, 5000)
      }
      if (!d.captureId) throw new Error(d.why || d.ended || 'The capture did not start.')
      captureId = d.captureId
      for (const t of d.skipped || []) say(t)
      let error = ''
      if (rest) {
        setStep('Recording until the statement ends')
        await until((t) => !t.running, 290000)
        error = now.current.tab.result?.error?.message || ''
      } else {
        setStep('Running the statement')
        // As it ran: its parameters are already in it.
        const res = await now.current.onRun({ sql: ask.sql, asWritten: true })
        error = res?.error?.message || ''
      }
      setStep('Reading the capture')
      const end = await outApi.captureEnd(id, { captureId, error }).catch((e) => ({ note: e.message }))
      if (end.why) throw new Error(end.why)
      if (!alive.current) return
      if (end.note) say(end.note)
      open(captureId, end)
    } catch (e) {
      if (alive.current) { say(e.message); if (captureId) open(captureId, {}) }
    } finally { if (alive.current) onClose() }
  }
  if (step) {
    return createPortal(
      <div role="status" className="fixed bottom-6 right-6 z-[9400] flex items-center gap-2 rounded-lg border bg-surface px-3 py-2 text-sm shadow-lg">
        <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-primary" /> {step}
      </div>, document.body)
  }
  return createPortal(
    <div className="fixed inset-0 z-[9400] flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}
      onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); onClose() } }}>
      <CaptureView plan={plan} sql={ask.sql} engine={conn.engine} running={ask.running} plain={plain} setPlain={setPlain} again={again} setAgain={setAgain} why={why} onGo={go} onClose={onClose} />
    </div>, document.body)
}

function open(id, { chain, frame }) {
  sendHandoff('pkt.open', JSON.stringify({ id, ...(chain >= 0 ? { chain } : {}), ...(frame ? { frame } : {}) }))
  location.hash = 'diagnose/packets'
  nudgeHandoff()
}
