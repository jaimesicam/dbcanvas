import { useCallback, useEffect, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { opdApi } from '../../lib/opdApi.js'
import { progressOf } from '../../lib/opdDo.js'
import { usePolling } from '../../lib/usePolling.jsx'
import { Busy, H, Say, useAlive, useNow } from './doParts.jsx'

// MakeDebuggable: put a running operator under Delve, or one that runs under it back to its release
// build. It says what that does to the operator, starts it, and follows it.
// Props: { target, onDone(src), onClose }. It has no frame of its own: the shell's sheet and the
// page's empty state hold it. ctx.target is taken when target is left out.

export default function MakeDebuggable({ ctx, target: given, onDone, onClose }) {
  const target = given || ctx?.target
  return target ? <Making key={target.src} target={target} onDone={onDone} onClose={onClose} /> : null
}

function Making({ target, onDone, onClose }) {
  const [back] = useState(target.level === 'step') // the list says otherwise once it is done
  const [p, setP] = useState(null)
  const [mine, setMine] = useState(!!target.making) // started here, or found running
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const alive = useAlive()
  const src = target.src
  const look = useCallback(async () => {
    try { const r = await opdApi(src).makeProgress(); if (alive.current) { setP(progressOf(r)); setErr('') } } catch (e) { if (alive.current) setErr(e.message) }
  }, [src]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { look() }, [look])
  const running = p?.state === 'running'
  useEffect(() => { if (running) setMine(true) }, [running])
  usePolling(look, 1500, { enabled: mine && (running || !p) })
  useEffect(() => { if (mine && p?.state === 'done') onDone?.(src) }, [mine, p?.state]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!back && !target.canMake && !mine) return <Say tone="warn">{target.why || 'This operator cannot be made debuggable from here.'}</Say>
  const go = async () => {
    setBusy(true); setErr('')
    try {
      const r = progressOf(await opdApi(src)[back ? 'unmake' : 'make']())
      if (alive.current) { setMine(true); setP(r.state === 'idle' ? { ...r, state: 'running' } : r) }
    } catch (e) { if (alive.current) setErr(e.message) }
    if (alive.current) setBusy(false)
  }
  return <MakeView target={target} back={mine && p?.undo ? true : back} p={mine ? p : null} err={err} busy={busy} onGo={go} onClose={onClose} />
}

const FACTS = {
  make: [
    ['The operator’s pod restarts.', 'The databases go on; for that time nothing in the cluster is managed.'],
    ['Its probes are turned off.', 'Kubernetes would restart an operator that is stopped at a marker, because it does not answer.'],
    ['Leader election is turned off.', 'A stopped operator would lose its lease. Do not run a second replica of it meanwhile.'],
    ['It runs a debug build of the same release.', 'It is built from the release’s source here, without optimisation, so it is somewhat slower.'],
  ],
  back: [
    ['The operator’s pod restarts', 'with the image, the probes and the leader election it had.'],
    ['The debugger is gone.', 'A session that is open ends. Passes can still be watched, not traced or stepped.'],
    ['What was built is kept,', 'so making it debuggable again is quick.'],
  ],
}

export function MakeView({ target, back, p, err, busy, onGo, onClose, now: given }) {
  const running = p?.state === 'running'
  const tick = useNow(running && given === undefined)
  const now = given ?? tick
  const name = target.label || target.cluster || 'this cluster'
  const over = p?.state === 'done' || p?.state === 'failed'
  return (
    <section aria-label={back ? 'Back to the release build' : 'Make debuggable'} className="space-y-3">
      <p className="text-xs text-fg">{back ? `Puts the operator of ${name} back to the build it was released with.` : `Puts the operator of ${name} under Delve, the Go debugger, so that it can be traced and stepped.`}</p>
        {!p && <ul className="space-y-2">{FACTS[back ? 'back' : 'make'].map(([a, b]) => <li key={a} className="flex items-start gap-2 text-xs"><Icon.StatusInfo size={14} aria-hidden="true" className="mt-px shrink-0 text-muted" /><span><b className="font-semibold text-fg">{a}</b> <span className="text-muted">{b}</span></span></li>)}</ul>}
        {!p && !back && <p className="text-xs text-muted">The first build of a release takes minutes and downloads its libraries. After that the build is kept. Back to the release build undoes it.</p>}
        {p && p.state !== 'idle' && <MakeProgress p={p} back={back} now={now} />}
        {err && <Say tone="danger">{err}</Say>}
        <div className="flex justify-end gap-2 border-t pt-3">
          {over ? <>{p.state === 'failed' && <Button variant="outline" disabled={busy} onClick={onGo}>Try again</Button>}<Button onClick={onClose}>Close</Button></>
            : running ? <Button variant="outline" onClick={onClose} title="It goes on">Close, and let it go on</Button>
              : <><Button variant="outline" onClick={onClose}>Cancel</Button><Button disabled={busy} onClick={onGo}>{busy ? 'Starting…' : back ? 'Restart with the release build' : 'Build and restart the operator'}</Button></>}
        </div>
    </section>
  )
}

const MARKS = { done: [Icon.StatusOk, 'text-success', 'done'], failed: [Icon.StatusCrit, 'text-danger', 'failed'], running: [null, '', 'now'], waiting: [Icon.Minus, 'text-muted', 'to come'] }

export function MakeProgress({ p, back, now = Date.now() }) {
  const secs = p.started ? Math.max(0, Math.round((now - p.started) / 1000)) : 0
  return (
    <div className="space-y-2.5">
      {p.state === 'done' ? <Say tone="ok" role="status">{back ? 'The operator runs its release build again.' : 'The operator runs under Delve. Trace, Step and Snapshot are available.'}</Say>
        : p.state === 'failed' ? <div className="space-y-1"><Say tone="danger">{p.error || 'It failed. The log below says where.'}</Say><p className="pl-5 text-xs text-muted">{back ? 'The operator may still run the debug build.' : 'If the pod had been changed already, the operator was put back to its release build.'}</p></div>
          : <Busy>{`${p.phase || (back ? 'Putting the release build back' : 'Making it debuggable')}…${secs ? ` ${secs >= 60 ? `${Math.floor(secs / 60)} min ${secs % 60} s` : `${secs} s`}` : ''}`}</Busy>}
      {p.state === 'running' && p.pct > 0 && <div role="progressbar" aria-valuenow={p.pct} aria-valuemin={0} aria-valuemax={100} aria-label="How far it is" className="h-1.5 overflow-hidden rounded-full bg-surface2"><div className="h-full rounded-full bg-primary transition-[width]" style={{ width: `${p.pct}%` }} /></div>}
      {p.steps.length > 0 && (
        <ol className="space-y-1 text-xs">
          {p.steps.map((s) => {
            const [I, cls, word] = MARKS[s.state]
            return <li key={s.label} className="flex items-start gap-2" aria-current={s.state === 'running' ? 'step' : undefined}>{I ? <I size={14} aria-hidden="true" className={`mt-px shrink-0 ${cls}`} /> : <span aria-hidden="true" className="m-0.5 h-2.5 w-2.5 shrink-0 animate-spin rounded-full border-2 border-surface2 border-t-primary" />}
              <span className={`min-w-0 flex-1 ${s.state === 'waiting' ? 'text-muted' : 'text-fg'}`}>{s.label}<span className="sr-only">{`, ${word}`}</span>{s.note && <span className="block text-muted">{s.note}</span>}</span></li>
          })}
        </ol>
      )}
      {p.log.length > 0 && <details className="text-xs" open={p.state === 'failed' || undefined}><summary className="cursor-pointer text-muted hover:text-fg">What it did</summary><pre tabIndex={0} aria-label="The log" className="mt-1.5 max-h-48 overflow-auto whitespace-pre-wrap break-words rounded-lg border bg-surface2 p-2 font-mono text-[11px] text-fg">{p.log.slice(-200).join('\n')}</pre></details>}
      {p.state === 'running' && <p className="text-xs text-muted">It goes on if you close this or leave the page.</p>}
    </div>
  )
}
