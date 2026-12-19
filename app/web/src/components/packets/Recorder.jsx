import { useEffect, useState } from 'react'
import { Button, Badge, Field, inputCls } from '../ui.jsx'
import { Icon } from '../Icons.jsx'
import { pktTimeOfDay } from '../../lib/pktApi.js'
import {
  PKT_TRIGGER_KINDS, PKT_TRIGGER_PROTOS, PKT_TCP_EVENTS, PKT_MAX_TRIGGERS, PKT_RING_MIN_S, PKT_RING_MAX_S,
  PKT_RING_MAX_AFTER_S, PKT_RING_MAX_WAIT_S, PKT_ACCESS_DENIED,
  pktNewTrigger, pktAccessDeniedTriggers, pktTriggerProblem, pktRecorderProblem, pktTriggerText, pktTriggersText,
  pktEngineProto, pktNeedsDecode,
} from '../../lib/pktRecorder.js'

// The flight recorder on the Packets page (spec 7.7): "Record until…" on both capture tabs,
// the status strip while it is armed or has fired, and the hit once it is done. The
// recorder itself is the server's (app/pktrecorder.go); the settings and their limits are
// lib/pktRecorder.js.

// RecorderForm turns a capture into a flight recording. rec is { on, seconds, afterS,
// waitS, triggers }; engines are the engines of the nodes being recorded, for the presets
// and the protocol a new trigger starts with.
export function RecorderForm({ rec, setRec, engines = [], legend = 'Record until… (optional)', disabled = false }) {
  const [slowMs, setSlowMs] = useState(500)
  const set = (p) => setRec({ ...rec, ...p })
  const ts = rec.triggers || []
  const full = ts.length >= PKT_MAX_TRIGGERS
  const add = (list) => set({ triggers: [...ts, ...list].slice(0, PKT_MAX_TRIGGERS) })
  const patch = (i, p) => set({ triggers: ts.map((t, j) => (j === i ? { ...t, ...p } : t)) })
  const put = (i, nt) => set({ triggers: ts.map((t, j) => (j === i ? nt : t)) })
  const remove = (i) => set({ triggers: ts.filter((_, j) => j !== i) })
  const engine = engines.find((e) => pktEngineProto(e)) || ''
  const denied = pktAccessDeniedTriggers(engines)
  const problem = pktRecorderProblem(rec)
  const deniedWhy = denied.length ? '' : `No node here speaks ${Object.values(PKT_ACCESS_DENIED).map((x) => x.text.split(' ')[0]).join(', ')}`

  return (
    <fieldset disabled={disabled} className="space-y-2 rounded-lg border bg-bg p-3" aria-label="Flight recorder">
      <legend className="px-1 text-xs font-semibold">{legend}</legend>
      <label className="flex items-start gap-2 text-sm">
        <input type="checkbox" className="mt-1" checked={!!rec.on} onChange={(e) => set({ on: e.target.checked })} />
        <span>
          Record until a trigger fires <span className="text-xs text-muted">(flight recorder)</span>
          <span className="block text-[11px] text-muted">
            For a problem that comes once an hour: record continuously, keep only the last seconds, and
            when the trigger fires keep those and a few more, then stop. Off, the capture records for its
            duration as usual.
          </span>
        </span>
      </label>

      {rec.on && (
        <>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            <Field label="Keep the last (s)" hint={`${PKT_RING_MIN_S}–${PKT_RING_MAX_S}: what is kept before the trigger`}>
              <input type="number" min={PKT_RING_MIN_S} max={PKT_RING_MAX_S} className={inputCls} value={rec.seconds}
                aria-label="Seconds to keep before the trigger" onChange={(e) => set({ seconds: e.target.value })} />
            </Field>
            <Field label="Keep after (s)" hint={`0–${PKT_RING_MAX_AFTER_S}: recording goes on this long after it fires`}>
              <input type="number" min="0" max={PKT_RING_MAX_AFTER_S} className={inputCls} value={rec.afterS}
                aria-label="Seconds to keep after the trigger" onChange={(e) => set({ afterS: e.target.value })} />
            </Field>
            <Field label="Wait up to (s)" hint={`1–${PKT_RING_MAX_WAIT_S}: then it stops with the last seconds kept`}>
              <input type="number" min="1" max={PKT_RING_MAX_WAIT_S} className={inputCls} value={rec.waitS}
                aria-label="Seconds to wait for the trigger" onChange={(e) => set({ waitS: e.target.value })} />
            </Field>
          </div>

          <div className="flex flex-wrap items-center gap-2 text-xs">
            <span className="text-muted">Presets:</span>
            <Button size="sm" variant="subtle" type="button" disabled={full || !denied.length}
              why={full ? `At most ${PKT_MAX_TRIGGERS} triggers` : deniedWhy}
              title={denied.length ? denied.map((t) => PKT_ACCESS_DENIED[t.proto].text).join(' · ') : undefined}
              onClick={() => add(denied)}>
              Access denied / login failed
            </Button>
            <Button size="sm" variant="subtle" type="button" disabled={full}
              onClick={() => add([{ kind: 'tcp', event: 'reset', perSecond: 10 }])}>
              Connection reset
            </Button>
            <span className="inline-flex items-center gap-1">
              <Button size="sm" variant="subtle" type="button" disabled={full || !(Number(slowMs) > 0)}
                onClick={() => add([{ kind: 'slow', proto: pktEngineProto(engine) || 'mysql', op: '', thresholdMs: Number(slowMs) }])}>
                Slow answer over
              </Button>
              <input type="number" min="1" className={`${inputCls} w-20 py-1`} value={slowMs}
                aria-label="Slow answer threshold in ms" onChange={(e) => setSlowMs(e.target.value)} />
              <span className="text-muted">ms</span>
            </span>
          </div>

          <ol className="space-y-1.5" aria-label="Triggers">
            {ts.map((t, i) => (
              <TriggerRow key={i} n={i + 1} t={t} engine={engine}
                onChange={(p) => patch(i, p)} onReplace={(nt) => put(i, nt)} onRemove={() => remove(i)} />
            ))}
          </ol>
          {!ts.length && <p className="text-[11px] text-muted">No trigger yet: add one, or pick a preset. The first trigger to fire ends the recording.</p>}
          <Button size="sm" variant="outline" type="button" disabled={full}
            why={`At most ${PKT_MAX_TRIGGERS} triggers`} onClick={() => add([pktNewTrigger('error', engine)])}>
            <Icon.Plus size={13} /> Add trigger
          </Button>

          <ul className="list-disc space-y-0.5 pl-5 text-[11px] text-muted">
            <li>
              An error, slow-answer or filter trigger fires only on frames the decoder can read. It cannot see an
              error inside TLS: on an encrypted connection the error is in the encrypted bytes. Record the client
              without TLS, or use a TCP trigger, which fires on any connection.
            </li>
            {pktNeedsDecode(ts) && (
              <li>The frames are decoded every couple of seconds as slices arrive, so a trigger fires within a few seconds of its frame.</li>
            )}
            <li>Re-arming after a trigger, and triggers on a server log line or a Query Runner run, are not available yet.</li>
          </ul>
          {problem && <p role="alert" className="text-[11px] text-warning">{problem}</p>}
        </>
      )}
    </fieldset>
  )
}

// TriggerRow is one trigger: its kind, its kind's fields, and Remove.
function TriggerRow({ n, t, engine, onChange, onReplace, onRemove }) {
  const problem = pktTriggerProblem(t)
  const sm = `${inputCls} py-1`
  return (
    <li className="rounded-md border bg-surface px-2 py-1.5">
      <div className="flex flex-wrap items-end gap-2">
        <span className="pb-1.5 font-mono text-[11px] text-muted">{n}</span>
        <label className="block text-xs">
          <span className="sr-only">Trigger {n} kind</span>
          <select className={`${sm} w-44`} value={t.kind} aria-label={`Trigger ${n} kind`}
            onChange={(e) => onReplace(pktNewTrigger(e.target.value, engine))}>
            {PKT_TRIGGER_KINDS.map((k) => (
              <option key={k.v} value={k.v} disabled={!!k.off} title={k.off || k.hint}>{k.label}{k.off ? ` (${k.off})` : ''}</option>
            ))}
          </select>
        </label>

        {(t.kind === 'error' || t.kind === 'slow') && (
          <select className={`${sm} w-36`} value={t.proto || ''} aria-label={`Trigger ${n} protocol`}
            onChange={(e) => onChange({ proto: e.target.value })}>
            {t.kind === 'error' && <option value="">any protocol</option>}
            {PKT_TRIGGER_PROTOS.filter((p) => t.kind === 'error' || p.v !== 'tls').map((p) => <option key={p.v} value={p.v}>{p.label}</option>)}
          </select>
        )}
        {t.kind === 'error' && (
          <>
            <input className={`${sm} w-28 font-mono`} placeholder="code, e.g. 1045" value={t.code || ''}
              aria-label={`Trigger ${n} code`} onChange={(e) => onChange({ code: e.target.value })} />
            <input className={`${sm} w-36 font-mono`} placeholder="class, e.g. 40P01" value={t.class || ''}
              aria-label={`Trigger ${n} class`} onChange={(e) => onChange({ class: e.target.value })} />
          </>
        )}
        {t.kind === 'tcp' && (
          <>
            <select className={`${sm} w-60`} value={t.event || 'reset'} aria-label={`Trigger ${n} event`}
              onChange={(e) => onChange({ event: e.target.value })}>
              {PKT_TCP_EVENTS.map((ev) => <option key={ev.v} value={ev.v}>{ev.label}</option>)}
            </select>
            {t.event === 'retrans' && (
              <span className="inline-flex items-center gap-1 text-xs">
                <input type="number" min="1" className={`${sm} w-20`} value={t.perSecond ?? ''}
                  aria-label={`Trigger ${n} retransmissions per second`} onChange={(e) => onChange({ perSecond: e.target.value })} />
                <span className="text-muted">per second</span>
              </span>
            )}
          </>
        )}
        {t.kind === 'slow' && (
          <>
            <input className={`${sm} w-36 font-mono`} placeholder="operation, optional" value={t.op || ''}
              aria-label={`Trigger ${n} operation`} onChange={(e) => onChange({ op: e.target.value })} />
            <span className="inline-flex items-center gap-1 text-xs">
              <span className="text-muted">over</span>
              <input type="number" min="1" className={`${sm} w-24`} value={t.thresholdMs ?? ''}
                aria-label={`Trigger ${n} threshold in ms`} onChange={(e) => onChange({ thresholdMs: e.target.value })} />
              <span className="text-muted">ms</span>
            </span>
          </>
        )}
        {t.kind === 'text' && (
          <input className={`${sm} min-w-[14rem] flex-1 font-mono`} maxLength={500}
            placeholder="a filter, e.g. proto:ldap issue:error" value={t.filter || ''}
            aria-label={`Trigger ${n} filter`} onChange={(e) => onChange({ filter: e.target.value })} />
        )}

        <button type="button" className="ml-auto rounded p-1 text-muted hover:bg-surface2 hover:text-danger"
          aria-label={`Remove trigger ${n}`} title="Remove" onClick={onRemove}>
          <Icon.Trash size={14} />
        </button>
      </div>
      <div className="mt-0.5 pl-4 text-[11px] text-muted">
        {problem ? <span className="text-warning">{problem}</span> : <>Fires on {pktTriggerText(t)}.</>}
      </div>
    </li>
  )
}

// useNow ticks every half second while on, for the strip's counters.
function useNow(on) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!on) return undefined
    const id = setInterval(() => setNow(Date.now()), 500)
    return () => clearInterval(id)
  }, [on])
  return now
}

// pktHitWhere is "frame 812, at ps-01": where the frame that fired was seen.
export function pktHitWhere(hit, tapLabels) {
  if (!hit) return ''
  const tap = hit.tap ? tapLabels?.[hit.tap] || hit.tap : ''
  return [hit.frame ? `frame ${hit.frame}` : '', tap ? `at ${tap}` : ''].filter(Boolean).join(', ')
}

// RecorderStrip is the status of a running flight recording: armed (what it keeps and
// waits for) or triggered (what fired, and how much longer it records). Nothing for a
// capture without a recorder, or one that is over.
export function RecorderStrip({ cap, tapLabels, onStop, now: fixedNow }) {
  const r = cap?.recorder
  const running = cap && (cap.state === 'capturing' || cap.state === 'decoding')
  const ticking = useNow(!!r && !!running && fixedNow === undefined)
  if (!r || !running) return null
  const now = fixedNow ?? ticking
  const keep = r.ring?.seconds || 0
  const so = Math.min(keep, Math.round(r.keptS || 0))
  const t0 = Date.parse(cap.start)
  const waited = Number.isFinite(t0) ? Math.max(0, Math.floor((now - t0) / 1000)) : null
  const wait = cap.wantedSeconds || 0

  if (cap.state === 'decoding') {
    return (
      <div role="status" className="mt-3 flex flex-wrap items-center gap-2 rounded-lg border border-primary/40 bg-primary/10 px-3 py-2 text-sm">
        <Badge tone="primary">recording over</Badge>
        <span>Joining the kept slices and decoding them…</span>
      </div>
    )
  }
  if (r.state === 'triggered' && r.hit) {
    const after = r.ring?.afterS || 0
    const left = Math.max(0, Math.ceil(r.hit.ts + after - now / 1000))
    const where = pktHitWhere(r.hit, tapLabels)
    return (
      <div role="status" className="mt-3 flex flex-wrap items-center gap-2 rounded-lg border border-warning/50 bg-warning/10 px-3 py-2 text-sm">
        <Badge tone="warning">triggered</Badge>
        <span className="min-w-0 break-words">
          Fired at <span className="font-mono">{pktTimeOfDay(r.hit.ts, 3)}</span> — {r.hit.what}
          {where && <span className="text-muted"> ({where})</span>}
          {' '}— {after > 0 ? (left > 0 ? `recording ${left} s more` : 'finishing') : 'stopping now'}
        </span>
        <Button size="sm" variant="danger" className="ml-auto" onClick={onStop}>
          <Icon.Bell size={14} /> Stop now
        </Button>
      </div>
    )
  }
  return (
    <div role="status" className="mt-3 flex flex-wrap items-center gap-2 rounded-lg border border-primary/40 bg-primary/10 px-3 py-2 text-sm">
      <Badge tone="primary">armed</Badge>
      <span className="min-w-0 break-words">
        Recording — keeping the last {keep} s ({so} s so far), waiting for: {pktTriggersText(r.triggers)}
        {waited !== null && wait > 0 && (
          <span className="text-muted tabular-nums"> · waited {Math.min(waited, wait)} s of {wait} s</span>
        )}
      </span>
      <Button size="sm" variant="danger" className="ml-auto" onClick={onStop}
        title={`Stop and keep the last ${keep} s`}>
        <Icon.Bell size={14} /> Stop
      </Button>
    </div>
  )
}

// RecorderHit is the outcome of a finished flight recording, above the views: what fired
// and a button to the frame, or that nothing fired.
export function RecorderHit({ cap, tapLabels, onJump }) {
  const r = cap?.recorder
  if (!r || cap.state === 'capturing' || cap.state === 'decoding') return null
  const keep = r.ring?.seconds || 0
  if (!r.hit) {
    return (
      <div role="note" className="flex flex-wrap items-center gap-2 rounded-lg border bg-bg px-3 py-2 text-sm">
        <Badge tone="muted">flight recording</Badge>
        <span>
          No trigger fired ({pktTriggersText(r.triggers)}). This is the last {keep} s before the recording stopped.
        </span>
      </div>
    )
  }
  const where = pktHitWhere(r.hit, tapLabels)
  const after = r.ring?.afterS || 0
  return (
    <div role="note" aria-label="What fired the recording"
      className="flex flex-wrap items-center gap-2 rounded-lg border border-warning/50 bg-warning/10 px-3 py-2 text-sm">
      <Badge tone="warning">fired</Badge>
      <span className="min-w-0 break-words">
        Fired at <span className="font-mono">{pktTimeOfDay(r.hit.ts, 3)}</span> — {r.hit.what}
        {where && <span className="text-muted"> ({where})</span>}
        <span className="block text-[11px] text-muted">
          Trigger {r.hit.trigger + 1}: {pktTriggerText(r.triggers?.[r.hit.trigger])}. Kept {keep} s before it
          {after > 0 ? ` and ${after} s after` : ''}.
        </span>
      </span>
      {onJump && (
        <Button size="sm" variant="primary" className="ml-auto" onClick={() => onJump(r.hit)}>
          Show the frame
        </Button>
      )}
    </div>
  )
}
