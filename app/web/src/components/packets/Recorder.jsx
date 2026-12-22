import { useEffect, useState } from 'react'
import { Button, Badge, Field, inputCls } from '../ui.jsx'
import { Icon } from '../Icons.jsx'
import { pktTimeOfDay } from '../../lib/pktApi.js'
import { queryrunApi } from '../../lib/queryrunApi.js'
import { sendHandoff, nudgeHandoff } from '../../lib/handoff.js'
import {
  PKT_TRIGGER_KINDS, PKT_TRIGGER_PROTOS, PKT_TCP_EVENTS, PKT_MAX_TRIGGERS, PKT_RING_MIN_S, PKT_RING_MAX_S,
  PKT_RING_MAX_AFTER_S, PKT_RING_MAX_WAIT_S, PKT_RING_MAX_HITS, PKT_ACCESS_DENIED,
  pktNewTrigger, pktAccessDeniedTriggers, pktTriggerProblem, pktRecorderProblem, pktTriggerText, pktTriggersText,
  pktEngineProto, pktNeedsDecode, pktRecorderHits, pktMaxHits, pktRecorderEnded,
} from '../../lib/pktRecorder.js'

// The flight recorder on the Packets page (spec 7.7): "Record until…" on both capture tabs,
// the status strip while it is armed or has fired, and the hit once it is done. The
// recorder itself is the server's (app/pktrecorder.go); the settings and their limits are
// lib/pktRecorder.js.

// RecorderForm turns a capture into a flight recording. rec is { on, seconds, afterS,
// waitS, rearm, maxHits, triggers }; engines are the engines of the nodes being recorded,
// for the presets and the protocol a new trigger starts with; nodes ({ key, label }) are
// those nodes, whose server logs a log trigger may read. runs are the Query Runner runs a
// queryrun trigger may name ({ id, scenario, start }); left out, the running ones are
// fetched once such a trigger is added.
export function RecorderForm({ rec, setRec, engines = [], nodes = [], runs: givenRuns, legend = 'Record until… (optional)', disabled = false }) {
  const [slowMs, setSlowMs] = useState(500)
  const [fetchedRuns, setFetchedRuns] = useState(null)
  const [runsErr, setRunsErr] = useState('')
  const wantsRuns = !givenRuns && (rec.triggers || []).some((t) => t.kind === 'queryrun')
  const loadRuns = () => {
    setRunsErr('')
    queryrunApi.running().then((r) => setFetchedRuns(Array.isArray(r) ? r : [])).catch((e) => { setFetchedRuns([]); setRunsErr(e.message) })
  }
  useEffect(() => {
    if (wantsRuns && fetchedRuns === null) loadRuns()
  }, [wantsRuns]) // eslint-disable-line react-hooks/exhaustive-deps
  const runs = givenRuns || fetchedRuns
  const set = (p) => setRec({ ...rec, ...p })
  const ts = rec.triggers || []
  const full = ts.length >= PKT_MAX_TRIGGERS
  const add = (list) => set({ triggers: [...ts, ...list].slice(0, PKT_MAX_TRIGGERS) })
  const patch = (i, p) => set({ triggers: ts.map((t, j) => (j === i ? { ...t, ...p } : t)) })
  const put = (i, nt) => set({ triggers: ts.map((t, j) => (j === i ? nt : t)) })
  const remove = (i) => set({ triggers: ts.filter((_, j) => j !== i) })
  const engine = engines.find((e) => pktEngineProto(e)) || ''
  const denied = pktAccessDeniedTriggers(engines)
  const problem = pktRecorderProblem(rec, nodes)
  const nodeLabels = Object.fromEntries(nodes.map((n) => [n.key, n.label]))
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

          <div className="flex flex-wrap items-center gap-3 text-sm">
            <label className="flex items-center gap-2">
              <input type="checkbox" checked={!!rec.rearm} onChange={(e) => set({ rearm: e.target.checked, maxHits: rec.maxHits || 5 })} />
              <span>Re-arm after each hit <span className="text-xs text-muted">(keep every hit&apos;s window, then wait for the next)</span></span>
            </label>
            {rec.rearm && (
              <span className="inline-flex items-center gap-1 text-xs">
                <span className="text-muted">up to</span>
                <input type="number" min="1" max={PKT_RING_MAX_HITS} className={`${inputCls} w-20 py-1`} value={rec.maxHits ?? ''}
                  aria-label="Hits to keep before the recording ends" onChange={(e) => set({ maxHits: e.target.value })} />
                <span className="text-muted">hits (1–{PKT_RING_MAX_HITS})</span>
              </span>
            )}
          </div>

          <div className="space-y-1 text-sm">
            <label className="flex items-start gap-2">
              <input type="checkbox" className="mt-1" checked={!!rec.core} onChange={(e) => set({ core: e.target.checked })} />
              <span>
                Take a core of the server at the hit <span className="text-xs text-muted">(a live core, never an abort)</span>
                <span className="block text-[11px] text-muted">
                  DBCanvas&apos;s core writer copies the server&apos;s memory while it is stopped, about a second per GiB, so the
                  frames just after the hit show that pause. One core per hit, up to {PKT_CORES_MAX} per recording (a hit
                  that comes while the last core is still being taken gets none); each is collected for the Core dump page,
                  whose Overview names this capture and the hit.
                </span>
              </span>
            </label>
            {rec.core && nodes.length > 1 && (
              <label className="ml-6 flex items-center gap-2 text-xs">
                <span className="text-muted">of</span>
                <select className={`${inputCls} py-1`} value={rec.coreNode || ''} aria-label="The server a core is taken of"
                  onChange={(e) => set({ coreNode: e.target.value })}>
                  <option value="">the server of the hit (else the first database server recorded)</option>
                  {nodes.map((n) => <option key={n.key} value={n.key}>{n.label}</option>)}
                </select>
              </label>
            )}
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
              <TriggerRow key={i} n={i + 1} t={t} engine={engine} nodes={nodes} nodeLabels={nodeLabels}
                runs={runs} runsErr={runsErr} onReloadRuns={givenRuns ? null : loadRuns}
                onChange={(p) => patch(i, p)} onReplace={(nt) => put(i, nt)} onRemove={() => remove(i)} />
            ))}
          </ol>
          {!ts.length && <p className="text-[11px] text-muted">No trigger yet: add one, or pick a preset. The first trigger to fire ends the recording{rec.rearm ? ', or, re-armed, keeps its window and waits for the next' : ''}.</p>}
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
            {ts.some((t) => t.kind === 'log') && (
              <li>A server log trigger reads only the lines written after the recording starts, every couple of seconds, and fires at the line&apos;s own time when it has one.</li>
            )}
            {ts.some((t) => t.kind === 'queryrun') && (
              <li>A Query Runner trigger names a run that is still going: start the run first, then the recording.</li>
            )}
            {rec.rearm && (
              <li>Re-armed, the capture is every hit&apos;s window joined, with gaps between them; it ends at the last hit, the wait limit, or when the windows kept reach the memory limit.</li>
            )}
          </ul>
          {problem && <p role="alert" className="text-[11px] text-warning">{problem}</p>}
        </>
      )}
    </fieldset>
  )
}

// TriggerRow is one trigger: its kind, its kind's fields, and Remove.
function TriggerRow({ n, t, engine, nodes = [], nodeLabels = {}, runs = null, runsErr = '', onReloadRuns = null, onChange, onReplace, onRemove }) {
  const problem = pktTriggerProblem(t) || (t.kind === 'log' && t.node && !nodes.some((x) => x.key === t.node) ? 'its node is not recorded by this capture' : '')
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
        {t.kind === 'log' && (
          <>
            <select className={`${sm} w-44`} value={t.node || ''} aria-label={`Trigger ${n} node`}
              onChange={(e) => onChange({ node: e.target.value })}>
              <option value="">{nodes.length ? 'whose log?' : 'no node picked yet'}</option>
              {nodes.map((x) => <option key={x.key} value={x.key}>{x.label}</option>)}
            </select>
            <input className={`${sm} min-w-[12rem] flex-1 font-mono`} maxLength={500}
              placeholder="a regular expression, e.g. Aborted connection|deadlock" value={t.pattern || ''}
              aria-label={`Trigger ${n} log pattern`} onChange={(e) => onChange({ pattern: e.target.value })} />
          </>
        )}
        {t.kind === 'queryrun' && (
          <>
            <select className={`${sm} min-w-[14rem] flex-1`} value={t.runId || ''} aria-label={`Trigger ${n} Query Runner run`}
              onChange={(e) => onChange({ runId: e.target.value })}>
              <option value="">{runs === null ? 'loading the running runs…' : runs.length ? 'which run?' : 'no Query Runner run is running'}</option>
              {t.runId && !(runs || []).some((r) => r.id === t.runId) && <option value={t.runId}>{t.runId} (not running now)</option>}
              {(runs || []).map((r) => (
                <option key={r.id} value={r.id}>{r.scenario || 'run'} · {r.id}{r.start ? ` · started ${pktTimeOfDay(Date.parse(r.start) / 1000)}` : ''}</option>
              ))}
            </select>
            {onReloadRuns && (
              <Button size="sm" variant="subtle" type="button" onClick={onReloadRuns}>Refresh</Button>
            )}
          </>
        )}

        <button type="button" className="ml-auto rounded p-1 text-muted hover:bg-surface2 hover:text-danger"
          aria-label={`Remove trigger ${n}`} title="Remove" onClick={onRemove}>
          <Icon.Trash size={14} />
        </button>
      </div>
      <div className="mt-0.5 pl-4 text-[11px] text-muted">
        {problem ? <span className="text-warning">{problem}</span> : <>Fires on {pktTriggerText(t, nodeLabels)}.</>}
        {t.kind === 'queryrun' && runsErr && <span className="block text-warning">Could not list the runs: {runsErr}</span>}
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
// waits for) or triggered (what fired, and how much longer it records), with "hit 2 of
// 5" when it re-arms. Nothing for a capture without a recorder, or one that is over.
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
  const hits = pktRecorderHits(r)
  const max = pktMaxHits(r)
  const rearm = !!r.ring?.rearm

  if (cap.state === 'decoding') {
    return (
      <div role="status" className="mt-3 flex flex-wrap items-center gap-2 rounded-lg border border-primary/40 bg-primary/10 px-3 py-2 text-sm">
        <Badge tone="primary">recording over</Badge>
        <span>Joining the kept {hits.length > 1 ? 'windows' : 'slices'} and decoding them…</span>
      </div>
    )
  }
  const hit = hits[hits.length - 1]
  if (r.state === 'triggered' && hit) {
    const after = r.ring?.afterS || 0
    const end = hit.to ?? hit.ts + after
    const left = Math.max(0, Math.ceil(end - now / 1000))
    const where = pktHitWhere(hit, tapLabels)
    const last = hits.length >= max
    return (
      <div role="status" className="mt-3 flex flex-wrap items-center gap-2 rounded-lg border border-warning/50 bg-warning/10 px-3 py-2 text-sm">
        <Badge tone="warning">triggered</Badge>
        {rearm && <Badge tone="warning">hit {hits.length} of {max}</Badge>}
        <span className="min-w-0 break-words">
          Fired at <span className="font-mono">{pktTimeOfDay(hit.ts, 3)}</span> — {hit.what}
          {where && <span className="text-muted"> ({where})</span>}
          {' '}— {after > 0 ? (left > 0 ? `recording ${left} s more` : 'finishing') : last ? 'stopping now' : 'finishing'}
          {rearm && !last && <span className="text-muted">, then re-arming</span>}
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
      {rearm && <Badge tone="primary">hit {hits.length + 1} of {max}</Badge>}
      <span className="min-w-0 break-words">
        Recording — keeping the last {keep} s ({so} s so far), waiting for: {pktTriggersText(r.triggers)}
        {rearm && hits.length > 0 && <span className="text-muted"> · {hits.length} hit{hits.length > 1 ? 's' : ''} kept</span>}
        {waited !== null && wait > 0 && (
          <span className="text-muted tabular-nums"> · waited {Math.min(waited, wait)} s of {wait} s</span>
        )}
      </span>
      <Button size="sm" variant="danger" className="ml-auto" onClick={onStop}
        title={hits.length ? `Stop and keep the ${hits.length} hit${hits.length > 1 ? 's' : ''} so far` : `Stop and keep the last ${keep} s`}>
        <Icon.Bell size={14} /> Stop
      </Button>
    </div>
  )
}

// RecorderHit is the outcome of a finished flight recording, above the views: every hit,
// each with a button to its frame, or that nothing fired; and why it ended.
export function RecorderHit({ cap, tapLabels, onJump }) {
  const r = cap?.recorder
  if (!r || cap.state === 'capturing' || cap.state === 'decoding') return null
  const keep = r.ring?.seconds || 0
  const hits = pktRecorderHits(r)
  const ended = pktRecorderEnded(r)
  const notes = r.notes || []
  if (!hits.length) {
    return (
      <div role="note" className="flex flex-wrap items-center gap-2 rounded-lg border bg-bg px-3 py-2 text-sm">
        <Badge tone="muted">flight recording</Badge>
        <span>
          No trigger fired ({pktTriggersText(r.triggers)}). This is the last {keep} s before the recording stopped.
          {ended && <span className="block text-[11px] text-muted">{ended}</span>}
          {notes.map((x) => <span key={x} className="block text-[11px] text-muted">{x}</span>)}
        </span>
      </div>
    )
  }
  const after = r.ring?.afterS || 0
  const many = hits.length > 1 || !!r.ring?.rearm
  const cores = pktHitCores(r)
  return (
    <div role="note" aria-label="What fired the recording"
      className="space-y-1.5 rounded-lg border border-warning/50 bg-warning/10 px-3 py-2 text-sm">
      {many && (
        <div className="flex flex-wrap items-center gap-2">
          <Badge tone="warning">fired {hits.length} time{hits.length > 1 ? 's' : ''}</Badge>
          <span className="text-[11px] text-muted">
            Each hit kept {keep} s before it{after > 0 ? ` and ${after} s after` : ''}; the capture is those windows joined, with gaps between them.
          </span>
        </div>
      )}
      <ol className="space-y-1.5" aria-label="Hits">
        {hits.map((h, i) => {
          const where = pktHitWhere(h, tapLabels)
          const core = cores.find((x) => (x.hit || 1) === i + 1)
          return (
            <li key={`${h.ts}-${i}`} className="flex flex-wrap items-center gap-2">
              <Badge tone="warning">{many ? `hit ${i + 1}` : 'fired'}</Badge>
              <span className="min-w-0 flex-1 break-words">
                Fired at <span className="font-mono">{pktTimeOfDay(h.ts, 3)}</span> — {h.what}
                {where && <span className="text-muted"> ({where})</span>}
                <span className="block text-[11px] text-muted">
                  Trigger {h.trigger + 1}: {pktTriggerText(r.triggers?.[h.trigger])}.
                  {h.from != null && h.to != null
                    ? ` Kept ${pktTimeOfDay(h.from)} to ${pktTimeOfDay(h.to)}.`
                    : ` Kept ${keep} s before it${after > 0 ? ` and ${after} s after` : ''}.`}
                </span>
              </span>
              {onJump && (
                <Button size="sm" variant="primary" className="ml-auto" onClick={() => onJump(h)}
                  aria-label={many ? `Show the frame of hit ${i + 1}` : undefined}>
                  Show the frame
                </Button>
              )}
              {core && <div className="basis-full pl-2"><HitCore core={core} many={many} /></div>}
            </li>
          )
        })}
      </ol>
      {cores.filter((x) => !hits[(x.hit || 1) - 1]).map((x) => <HitCore key={`core-${x.hit}`} core={x} many={many} />)}
      {(ended || notes.length > 0) && (
        <p className="text-[11px] text-muted">
          {ended}
          {notes.map((x) => <span key={x} className="block">{x}</span>)}
        </p>
      )}
    </div>
  )
}

// PKT_CORES_MAX is pktCoresMax (app/pktcore.go): the cores a recording takes at its hits.
export const PKT_CORES_MAX = 3

// pktHitCores is every core taken at a hit: recorder.cores, or recorder.core alone from a capture
// recorded before there could be one per hit.
export function pktHitCores(r) {
  if (r?.cores?.length) return r.cores
  return r?.core ? [r.core] : []
}

// HitCore is the core taken at a hit (app/pktcore.go), with the button to its Overview once the
// Core dump page lists it.
export function HitCore({ core, many }) {
  if (!core) return null
  const open = () => { sendHandoff('dbcanvas.openCore', core.coreId); location.hash = 'diagnose/core-dump'; nudgeHandoff() }
  const after = core.afterMs > 0 ? ` ${(core.afterMs / 1000).toFixed(1)} s after hit ${core.hit || 1}` : ''
  const text = core.state === 'taking' ? `Taking a live core of ${core.label}…`
    : core.state === 'failed' ? core.message
      : `A live core of ${core.label} was taken${after}: ${core.message}.`
  return (
    <div className="flex flex-wrap items-center gap-2 text-[11px]" aria-label={many ? `The core taken at hit ${core.hit || 1}` : 'The core taken at the hit'}>
      <Badge tone={core.state === 'failed' ? 'danger' : core.state === 'taken' ? 'primary' : 'muted'}>core</Badge>
      <span className="min-w-0 flex-1 break-words">{text}</span>
      {core.coreId
        ? <Button size="sm" variant="outline" onClick={open} aria-label={many ? `Open the core of hit ${core.hit || 1}` : undefined}>Open the core</Button>
        : core.state === 'taken' && core.coreDir && <span className="text-muted">It opens from Core dump once collected.</span>}
    </div>
  )
}
