import { useEffect, useMemo, useState } from 'react'
import { Button } from '../ui.jsx'
import { queryrunApi } from '../../lib/queryrunApi.js'
import { scaleX } from './Timeline.jsx'
import { fmtN, fmtMs, fmtS, clip } from './model.js'
import { sendHandoff, nudgeHandoff } from '../../lib/handoff.js'

// The case made from each run's evidence, so a second click opens it again.
const caseOfRun = {}

// Query Runner — evidence from the server (spec 7.3, 7.4, 8.13): under the charts, on the
// same time axis, one row per source that had something to say. Processlist states are
// bands with their count, pending metadata locks and row-lock waits are step charts,
// chosen status counters are per-second deltas, log lines are ticks coloured by
// priority, and each snapshot is a mark. A source that saw nothing gets a line saying so,
// because what is absent is part of the lesson. A snapshot opens below with one tab per
// source, filtered to the run's sessions. The data is the run's own snapshot
// (qrRunView.evidence, queryrun_evidence.go), merged poll by poll.

const ROW_H = 22
const STEP_H = 30

// mergeEvidence folds a poll's evidence into what is held: lane seconds and log lines
// arrive from `since` on; marks, readings, notes and settings are current.
export function mergeEvidence(held, incoming, since) {
  if (!incoming) return held
  if (!since || !held) return incoming
  const byKey = new Map((held.servers || []).map((s) => [s.key, s]))
  const servers = (incoming.servers || []).map((s) => {
    const prev = byKey.get(s.key)
    if (!prev) return s
    const lane = new Map((prev.lane || []).map((l) => [l.t, l]))
    for (const l of s.lane || []) lane.set(l.t, l)
    const seen = new Set((prev.logs || []).map((l) => `${l.ms}|${l.source}|${l.text}`))
    const logs = [...(prev.logs || [])]
    for (const l of s.logs || []) {
      const k = `${l.ms}|${l.source}|${l.text}`
      if (!seen.has(k)) { seen.add(k); logs.push(l) }
    }
    return { ...prev, ...s, lane: [...lane.values()].sort((a, b) => a.t - b.t), logs, snapshots: s.snapshots || prev.snapshots }
  })
  return { ...incoming, servers }
}

const PRIO_COLOR = { error: '#d33b4c', warning: '#a15f00', system: '#2f7bea', note: '#5d5a72' }
const prioColor = (p) => PRIO_COLOR[String(p || '').toLowerCase()] || '#5d5a72'

// The lane values that have rows of their own, by engine.
const STEPS = {
  mysql: [['mdl_pending', 'Pending metadata locks'], ['lock_waits', 'Row-lock waits'], ['trx', 'InnoDB transactions']],
  postgres: [['waiting_lock', 'Sessions waiting on a lock'], ['locks_waiting', 'Locks not granted'], ['idle_in_txn', 'Idle in transaction']],
}
// The counters shown by default, as per-second deltas or as read (gauges).
const DEFAULT_COUNTERS = {
  mysql: ['Threads_running', 'lock_deadlocks', 'lock_timeouts', 'Innodb_row_lock_waits'],
  postgres: ['active', 'deadlocks', 'xact_rollback'],
}

// stateRows is a server's processlist states, the busiest first.
function stateRows(lane) {
  const tot = new Map()
  for (const l of lane || []) for (const [k, v] of Object.entries(l.states || {})) {
    if (/^(\(no state\)|active|idle)$/.test(k)) continue
    const t = tot.get(k) || { sum: 0, max: 0 }
    t.sum += v
    t.max = Math.max(t.max, v)
    tot.set(k, t)
  }
  return [...tot.entries()].sort((a, b) => b[1].sum - a[1].sum).slice(0, 6).map(([k, t]) => ({ state: k, max: t.max }))
}

function valueKeys(lane) {
  const ks = new Set()
  for (const l of lane || []) for (const k of Object.keys(l.values || {})) ks.add(k)
  return [...ks].sort()
}

// runFilter keeps the rows of a snapshot table that belong to the run: a cell carrying the
// run's token, or an id column naming one of its sessions.
function runFilter(runId, ids) {
  const token = runId ? `dbcanvas-qr-${runId}` : null
  const idSet = new Set((ids || []).filter(Boolean).map(String))
  return (cols, row) => row.some((v, i) => (token && String(v).includes(token)) ||
    (idSet.has(String(v)) && /(^id$|_id$|^pid$|_pid$|processlist_id|thread_id)/i.test(cols[i] || '')))
}

export function EvidenceSection({ runId, run, evidence, inMemory, live, domain, width, hover, onHover, cards, views, onError, onFlash, ask }) {
  const [sel, setSel] = useState(null) // { server, snapshot } | { server, logs: [from,to] } | { server, take }
  const [extra, setExtra] = useState({}) // server key -> chosen counters
  const [takes, setTakes] = useState([])
  const [busy, setBusy] = useState('')
  const servers = evidence?.servers || []
  const faults = run?.faults || []
  const sessionIds = useMemo(() => Object.values(views || {}).flatMap((v) => v.serverIds || []), [views])
  useEffect(() => { setSel(null); setTakes([]) }, [runId])
  if (!servers.length && !faults.length) return null
  const x = scaleX(domain, width)
  const doTake = async (server, kind) => {
    let confirm = ''
    if (kind === 'gcore') {
      const ok = await ask.confirm({ title: `Live core of ${server.label}?`, body: 'gdb pauses the server while it writes a core about the size of its memory, on the node\'s disk. The server keeps running.', confirmLabel: 'Take the core' })
      if (!ok) return
    }
    if (kind === 'abort') {
      confirm = await ask.prompt({ title: `Fatal core of ${server.label}`, body: `mysqld is sent SIGABRT: it prints its stack trace, writes a core and restarts, and every session ends. Type the server's name, ${server.label}, to confirm.`, label: 'Server name', confirmLabel: 'Abort the server' })
      if (!confirm) return
    }
    setBusy(`${server.key}/${kind}`)
    try {
      const r = await queryrunApi.take(runId, { server: server.key, kind, samples: kind === 'stacks' ? 2 : 0, intervalMs: 1000, install: true, confirm })
      setTakes((t) => [...t, r])
      setSel({ server: server.key, take: r })
      onFlash?.(r.message || 'Done')
    } catch (e) { onError?.(e.message) } finally { setBusy('') }
  }
  const snapNow = async (server) => {
    setBusy(`${server.key}/snap`)
    try {
      const list = await queryrunApi.evidenceSnapshot(runId, { server: server.key })
      const sn = Array.isArray(list) ? list[0] : null
      if (sn) setSel({ server: server.key, snapshot: sn })
    } catch (e) { onError?.(e.message) } finally { setBusy('') }
  }
  // One case per run: a second click opens the case made by the first rather than
  // making another copy.
  const toCase = async () => {
    setBusy('case')
    try {
      let id = caseOfRun[runId]
      if (!id) {
        const r = await queryrunApi.evidenceCase(runId)
        id = r.caseId
        caseOfRun[runId] = id
      }
      sendHandoff('case.open', String(id))
      location.hash = 'diagnose/analysis'
      nudgeHandoff()
    } catch (e) { onError?.(e.message) } finally { setBusy('') }
  }
  const copyMd = async () => {
    try {
      await navigator.clipboard.writeText(evidenceMarkdown(run, servers, faults))
      onFlash?.('Evidence copied as Markdown')
    } catch (e) { onError?.(`Could not copy: ${e.message}`) }
  }
  return (
    <section aria-label="Evidence from the server" className="rounded-lg border bg-surface">
      <div className="flex flex-wrap items-center gap-2 border-b px-3 py-1.5">
        <h3 className="text-xs font-semibold">Evidence from the server</h3>
        <span className="text-[11px] text-muted">same clock as the lanes</span>
        <span className="ml-auto flex flex-wrap items-center gap-1.5">
          {inMemory && servers.length > 0 && <Button size="sm" variant="ghost" onClick={toCase} disabled={!!busy}>Open as an investigation</Button>}
          <Button size="sm" variant="ghost" onClick={copyMd}>Copy as Markdown</Button>
        </span>
      </div>
      {faults.length > 0 && <FaultRows faults={faults} x={x} width={width} live={live} now={run?.nowMs} />}
      {servers.map((s) => {
        const steps = STEPS[s.engine] || STEPS.mysql
        const keys = valueKeys(s.lane)
        const stepKeys = new Set(steps.map((t) => t[0]))
        const chosen = extra[s.key] || (DEFAULT_COUNTERS[s.engine] || []).filter((k) => keys.includes(k))
        const states = stateRows(s.lane)
        const errLogs = (s.logs || []).filter((l) => l.source !== 'slow')
        const slow = (s.logs || []).filter((l) => l.source === 'slow')
        const hoverT = hover != null ? Math.floor(hover) : null
        const atHover = hoverT != null ? (s.lane || []).find((l) => l.t === hoverT) : null
        return (
          <div key={s.key} className="border-b py-1.5 pr-3 last:border-0">
            <div className="flex flex-wrap items-center gap-2 pl-3">
              <span className="text-xs font-semibold">{s.label}</span>
              <span className="text-[11px] text-muted">{s.engine === 'postgres' ? 'PostgreSQL' : 'MySQL'}</span>
              {inMemory && (
                <span className="ml-auto flex flex-wrap gap-1">
                  {live && <Button size="sm" variant="subtle" disabled={!!busy} onClick={() => snapNow(s)}>{busy === `${s.key}/snap` ? 'Taking…' : 'Snapshot now'}</Button>}
                  <Button size="sm" variant="subtle" disabled={!!busy} onClick={() => doTake(s, 'stacks')} title="gdb pauses the server for each sample, usually well under a second">{busy === `${s.key}/stacks` ? 'Taking stacks…' : 'Take stacks now'}</Button>
                  <Button size="sm" variant="subtle" disabled={!!busy} onClick={() => doTake(s, 'gcore')} title="Pauses the server while it writes; it keeps running">{busy === `${s.key}/gcore` ? 'Writing core…' : 'Live core…'}</Button>
                  {s.engine === 'mysql' && <Button size="sm" variant="ghost" disabled={!!busy} onClick={() => doTake(s, 'abort')} title="Restarts mysqld; asks for the server's name">Fatal core…</Button>}
                </span>
              )}
            </div>
            {(s.readings || []).length > 0 && (
              <div className="mt-1 space-y-0.5 pl-3 text-xs" role="note">
                {s.readings.map((r, i) => <p key={i}><b>Reading:</b> {r}</p>)}
              </div>
            )}
            {(s.notes || []).map((n, i) => <p key={i} className="pl-3 text-[11px] text-warning">{n}</p>)}
            {(s.changes || []).length > 0 && (
              <p className="pl-3 text-[11px] text-muted">
                Raised for the run: {s.changes.map((c) => `${c.name} ${c.before} → ${c.set}${c.restored ? ' (put back)' : c.note ? ` (${c.note})` : ''}`).join(' · ')}
              </p>
            )}
            <div className="mt-1 space-y-0.5">
              {states.length ? states.map((st) => (
                <EvRow key={st.state} label={`${clip(st.state, 34)} × ${st.max}`} title={st.state} width={width}
                  value={atHover ? (atHover.states?.[st.state] || 0) : null} onHover={onHover} x={x}>
                  <StateBand lane={s.lane} state={st.state} max={st.max} x={x} />
                </EvRow>
              )) : <EmptyRow text={`Processlist: no session in a named state${s.lane?.length ? '' : ' (not read yet)'}`} />}
              {steps.filter(([k]) => keys.includes(k)).map(([k, title]) => (
                <EvRow key={k} label={title} width={width} h={STEP_H} value={atHover ? atHover.values?.[k] ?? 0 : maxOf(s.lane, k)} valueWord={atHover ? '' : 'max '} onHover={onHover} x={x}>
                  <Step lane={s.lane} k={k} x={x} h={STEP_H} color="#a15f00" />
                </EvRow>
              ))}
              {chosen.map((k) => (
                <EvRow key={k} label={`${k}${GAUGE(s, k) ? '' : ' /s'}`} width={width} h={STEP_H} value={atHover ? atHover.values?.[k] ?? 0 : maxOf(s.lane, k)} valueWord={atHover ? '' : 'max '} onHover={onHover} x={x}
                  onRemove={() => setExtra((e) => ({ ...e, [s.key]: chosen.filter((c) => c !== k) }))}>
                  <Step lane={s.lane} k={k} x={x} h={STEP_H} color="#2f7bea" />
                </EvRow>
              ))}
              <CounterPicker keys={keys.filter((k) => !stepKeys.has(k) && !chosen.includes(k))} onAdd={(k) => setExtra((e) => ({ ...e, [s.key]: [...chosen, k] }))} />
              {errLogs.length ? (
                <EvRow label={`Error log · ${errLogs.length} line${errLogs.length === 1 ? '' : 's'}`} width={width} x={x} onHover={onHover}>
                  {errLogs.map((l, i) => (
                    <rect key={i} x={x(l.ms / 1000) - 1.5} y={3} width={3} height={ROW_H - 6} fill={prioColor(l.prio)} style={{ cursor: 'pointer' }}
                      onClick={() => setSel({ server: s.key, logs: [l.ms - 1000, l.ms + 1000] })}>
                      <title>{`${fmtS(l.ms / 1000)} · ${clip(l.text, 160)}`}</title>
                    </rect>
                  ))}
                </EvRow>
              ) : <EmptyRow text={`Error log: no lines in this run${s.settings?.log_error_verbosity && s.settings.log_error_verbosity !== '3' ? ` (log_error_verbosity = ${s.settings.log_error_verbosity}: notes such as deadlock dumps are not written)` : ''}`} />}
              {slow.length > 0 && (
                <EvRow label={`Slow log · ${slow.length}`} width={width} x={x} onHover={onHover}>
                  {slow.map((l, i) => (
                    <rect key={i} x={x(l.ms / 1000) - 1.5} y={3} width={3} height={ROW_H - 6} fill="#0e7490" style={{ cursor: 'pointer' }}
                      onClick={() => setSel({ server: s.key, logs: [l.ms - 1000, l.ms + 1000], slow: true })}>
                      <title>{clip(l.text, 160)}</title>
                    </rect>
                  ))}
                </EvRow>
              )}
              <EvRow label={`Snapshots · ${(s.marks || []).length}`} width={width} x={x} onHover={onHover}>
                {(s.marks || []).map((m) => (
                  <g key={m.id} transform={`translate(${x(m.ms / 1000)},${ROW_H / 2})`} style={{ cursor: 'pointer' }}
                    onClick={() => setSel({ server: s.key, mark: m })} role="button" aria-label={`Snapshot at ${fmtS(m.ms / 1000)}: ${(m.why || []).join(', ')}`}>
                    <path d="M0 -6 L6 0 L0 6 L-6 0 Z" fill={sel?.mark?.id === m.id && sel.server === s.key ? '#6246ea' : '#5d5a72'} />
                    <title>{`${fmtS(m.ms / 1000)} · ${(m.why || []).join(', ')}`}</title>
                  </g>
                ))}
              </EvRow>
            </div>
          </div>
        )
      })}
      {hover != null && <HoverValues servers={servers} t={Math.floor(hover)} />}
      {sel && (
        <EvidenceDrawer sel={sel} servers={servers} runId={runId} inMemory={inMemory} sessionIds={sessionIds} takes={takes} onClose={() => setSel(null)} onError={onError} />
      )}
    </section>
  )
}

const GAUGE = (s, k) => (s.gauges || []).includes(k)
const maxOf = (lane, k) => (lane || []).reduce((m, l) => Math.max(m, l.values?.[k] || 0), 0)

function EvRow({ label, title, width, h = ROW_H, value, valueWord = '', onRemove, x, onHover, children }) {
  return (
    <div className="flex items-center">
      <div className="flex w-[300px] shrink-0 items-center justify-between gap-2 pl-3 pr-3 text-[11px]" title={title || label}>
        <span className="truncate">{label}</span>
        <span className="flex items-center gap-1">
          {value != null && <span className="font-mono text-muted">{valueWord}{fmtN(value)}</span>}
          {onRemove && <button type="button" onClick={onRemove} aria-label={`Hide ${label}`} className="text-muted hover:text-fg">✕</button>}
        </span>
      </div>
      <svg width={width} height={h} className="block rounded bg-bg"
        onPointerMove={(e) => { const r = e.currentTarget.getBoundingClientRect(); onHover?.(x.inv(e.clientX - r.left)) }}
        onPointerLeave={() => onHover?.(null)}>
        {children}
      </svg>
    </div>
  )
}

function EmptyRow({ text }) {
  return <p className="pl-3 text-[11px] italic text-muted">{text}</p>
}

function StateBand({ lane, state, max, x }) {
  return (lane || []).filter((l) => l.states?.[state]).map((l) => {
    const n = l.states[state]
    const h = Math.max(3, ((ROW_H - 4) * n) / Math.max(1, max))
    return <rect key={l.t} x={x(l.t)} y={ROW_H - 2 - h} width={Math.max(1, x(l.t + 1) - x(l.t) - 0.5)} height={h} fill="url(#qr-hatch)" stroke="#a15f00" strokeWidth="0.5"><title>{`${l.t}–${l.t + 1} s: ${n} session${n === 1 ? '' : 's'} in "${state}"`}</title></rect>
  })
}

function Step({ lane, k, x, h, color }) {
  const pts = (lane || []).filter((l) => l.values && k in l.values)
  if (!pts.length) return <text x={6} y={h / 2 + 3} fontSize="10" className="fill-muted">nothing read</text>
  const max = Math.max(1, ...pts.map((l) => l.values[k] || 0))
  const y = (v) => h - 2 - ((v || 0) / max) * (h - 6)
  let d = ''
  for (const l of pts) d += `${d ? 'L' : 'M'}${x(l.t).toFixed(1)} ${y(l.values[k]).toFixed(1)} L${x(l.t + 1).toFixed(1)} ${y(l.values[k]).toFixed(1)} `
  return <path d={d} fill="none" stroke={color} strokeWidth="1.5" />
}

function CounterPicker({ keys, onAdd }) {
  if (!keys.length) return null
  return (
    <div className="flex items-center gap-2 pl-3 text-[11px] text-muted">
      <label htmlFor="qr-ev-counter">Add a counter</label>
      <select id="qr-ev-counter" value="" onChange={(e) => e.target.value && onAdd(e.target.value)} className="rounded border bg-bg px-1 py-0.5 text-[11px]">
        <option value="">choose…</option>
        {keys.map((k) => <option key={k} value={k}>{k}</option>)}
      </select>
    </div>
  )
}

function FaultRows({ faults, x, width, live, now }) {
  return (
    <div className="border-b py-1.5 pr-3">
      {faults.map((f, i) => {
        const a = f.atMs || f.at * 1000
        const b = f.undoMs || (live ? now : a + f.holdS * 1000)
        return (
          <div key={i} className="flex items-center">
            <div className="w-[300px] shrink-0 truncate pl-3 pr-3 text-[11px]" title={f.message || ''}>
              <b className="text-danger">Fault</b> {f.kind} on {f.server} · {f.state}
            </div>
            <svg width={width} height={ROW_H} className="block rounded bg-bg" role="img" aria-label={`${f.what} on ${f.server}, ${f.state}`}>
              {f.atMs > 0 || f.state === 'applied' || f.state === 'undone' ? (
                <rect x={x(a / 1000)} y={3} width={Math.max(2, x(b / 1000) - x(a / 1000))} height={ROW_H - 6} fill="#d33b4c" fillOpacity="0.25" stroke="#d33b4c">
                  <title>{`${f.what} on ${f.server}: ${f.state}${f.message ? ` · ${f.message}` : ''}`}</title>
                </rect>
              ) : (
                <line x1={x(f.at)} x2={x(f.at)} y1={2} y2={ROW_H - 2} stroke="#d33b4c" strokeDasharray="3 2"><title>{`planned at ${f.at} s for ${f.holdS} s`}</title></line>
              )}
            </svg>
          </div>
        )
      })}
    </div>
  )
}

function HoverValues({ servers, t }) {
  const rows = servers.map((s) => ({ s, l: (s.lane || []).find((x) => x.t === t) })).filter((r) => r.l)
  if (!rows.length) return null
  return (
    <div className="border-t px-3 py-1 text-[11px] text-muted" aria-live="polite">
      <span className="font-medium text-fg">{t}–{t + 1} s</span>{' '}
      {rows.map(({ s, l }) => {
        const st = Object.entries(l.states || {}).filter(([k]) => !/^(\(no state\)|active|idle)$/.test(k)).map(([k, v]) => `${v} ${clip(k, 30)}`)
        return `${s.label}: ${st.length ? st.join(', ') : 'no waits'}${l.err ? ` (${l.err})` : ''}`
      }).join(' · ')}
    </div>
  )
}

// EvidenceDrawer is what is selected in the evidence: a snapshot with a tab per source, log
// lines around a tick, or a take's result.
function EvidenceDrawer({ sel, servers, runId, inMemory, sessionIds, takes, onClose, onError }) {
  const server = servers.find((s) => s.key === sel.server)
  const [snap, setSnap] = useState(sel.snapshot || null)
  // A core the run took: where it went, and its id in the Core dump page once an analysis
  // client mounts it (the run's takes, coreqrlink.go).
  const [core, setCore] = useState(null)
  useEffect(() => {
    setCore(null)
    const t = sel.take
    if (!t || (t.kind !== 'gcore' && t.kind !== 'abort') || !inMemory) return undefined
    let off = false
    queryrunApi.takes(runId)
      .then((r) => { if (!off) setCore((r?.takes || []).find((x) => x.kind === t.kind && x.atMs === t.atMs && x.server === t.server) || null) })
      .catch(() => {})
    return () => { off = true }
  }, [sel, runId, inMemory])
  const [tab, setTab] = useState(0)
  const [all, setAll] = useState(false)
  useEffect(() => {
    setTab(0)
    if (sel.snapshot) { setSnap(sel.snapshot); return }
    setSnap(null)
    if (!sel.mark) return
    const kept = (server?.snapshots || []).find((x) => x.id === sel.mark.id)
    if (kept) { setSnap(kept); return }
    if (!inMemory) return
    let off = false
    queryrunApi.evidence(runId, { server: sel.server, snapshot: sel.mark.id }).then((s) => { if (!off) setSnap(s) }).catch((e) => !off && onError?.(e.message))
    return () => { off = true }
  }, [sel, runId])
  const keep = runFilter(runId, sessionIds)
  let title = ''
  let body = null
  if (sel.logs) {
    const [a, b] = sel.logs
    const lines = (server?.logs || []).filter((l) => l.ms >= a && l.ms <= b && (!!sel.slow === (l.source === 'slow')))
    title = `${server?.label} · ${sel.slow ? 'slow log' : 'error log'} around ${fmtS((a + 1000) / 1000)}`
    body = (
      <div className="max-h-56 overflow-auto font-mono text-[11px]">
        {lines.map((l, i) => <p key={i} style={{ color: prioColor(l.prio) }}><span className="text-muted">{fmtS(l.ms / 1000)} {l.source}</span> {l.text}</p>)}
      </div>
    )
  } else if (sel.take) {
    const t = sel.take
    title = `${t.server} · ${t.kind === 'stacks' ? 'stacks' : t.kind === 'gcore' ? 'live core' : 'fatal core'} at ${fmtS((t.atMs || 0) / 1000)}`
    body = (
      <div className="max-h-64 overflow-auto text-[11px]">
        <p className="mb-1">{t.message}</p>
        {core?.coreId ? (
          <p className="mb-1">
            <button type="button" className="text-primary underline hover:no-underline"
              onClick={() => { sendHandoff('dbcanvas.openCore', core.coreId); location.hash = 'diagnose/core-dump'; nudgeHandoff() }}>
              Open {core.coreName || 'the core'} in Core dump (its Overview)
            </button>
          </p>
        ) : core?.coreDir ? (
          <p className="mb-1 text-muted">Collected to {core.coreDir}/{core.coreName}: mount that directory on an analysis client to open it in Core dump.</p>
        ) : null}
        {(t.stacks || []).map((s, i) => (
          <div key={i} className="mb-1.5">
            <p className="font-semibold">{s.count} thread{s.count === 1 ? '' : 's'}</p>
            <p className="font-mono text-muted">{s.frames.join(' ← ')}</p>
          </div>
        ))}
      </div>
    )
  } else {
    const secs = snap?.sections || []
    const cur = secs[Math.min(tab, secs.length - 1)]
    title = `${server?.label} · snapshot at ${sel.mark ? fmtS(sel.mark.ms / 1000) : snap ? fmtS(snap.ms / 1000) : ''}${(snap?.why || sel.mark?.why || []).length ? ` · ${(snap?.why || sel.mark.why).join(', ')}` : ''}`
    body = !snap ? <p className="text-xs text-muted">{inMemory ? 'Loading…' : 'This saved run did not keep the snapshot.'}</p> : (
      <div>
        {(snap.reading || []).map((r, i) => <p key={i} className="mb-1 text-xs"><b>Reading:</b> {r}</p>)}
        <div role="tablist" aria-label="Snapshot sources" className="mb-1 flex flex-wrap gap-1">
          {secs.map((s, i) => (
            <button key={i} type="button" role="tab" aria-selected={i === tab} onClick={() => setTab(i)}
              className={`rounded px-2 py-0.5 text-[11px] ${i === tab ? 'bg-primary/15 font-semibold text-primary' : 'text-muted hover:bg-surface2'}`}>
              {s.name}{s.rows ? ` (${s.rows.length})` : ''}{s.error ? ' !' : ''}
            </button>
          ))}
          {takes.length > 0 && <span className="ml-2 self-center text-[11px] text-muted">{takes.length} take{takes.length === 1 ? '' : 's'} this session</span>}
        </div>
        {cur && <SectionView sec={cur} keep={all ? null : keep} all={all} onAll={setAll} />}
      </div>
    )
  }
  return (
    <div className="border-t px-3 py-2">
      <div className="mb-1 flex items-center gap-2">
        <p className="min-w-0 flex-1 truncate text-xs font-semibold">{title}</p>
        <button type="button" aria-label="Close" onClick={onClose} className="rounded px-1 text-muted hover:bg-surface2">✕</button>
      </div>
      {body}
    </div>
  )
}

function SectionView({ sec, keep, all, onAll }) {
  if (sec.error) return <p className="text-xs text-danger">{sec.name}: {sec.error}</p>
  if (sec.text != null && !sec.rows) return <pre className="max-h-64 overflow-auto whitespace-pre-wrap rounded bg-bg p-2 font-mono text-[11px]">{sec.text || '(empty)'}</pre>
  const cols = sec.columns || []
  const rows = sec.rows || []
  const shown = keep ? rows.filter((r) => keep(cols, r)) : rows
  return (
    <div>
      <div className="mb-1 flex items-center gap-2 text-[11px] text-muted">
        <span>{keep ? `${shown.length} of ${rows.length} rows are this run's sessions` : `${rows.length} rows`}{sec.more ? ' (cut at the row limit)' : ''}</span>
        <label className="flex items-center gap-1"><input type="checkbox" checked={all} onChange={(e) => onAll(e.target.checked)} /> show everything</label>
      </div>
      {shown.length ? (
        <div className="max-h-64 overflow-auto rounded border">
          <table className="w-full font-mono text-[11px]">
            <thead className="sticky top-0 bg-surface2"><tr>{cols.map((c) => <th key={c} scope="col" className="px-1.5 py-0.5 text-left font-semibold">{c}</th>)}</tr></thead>
            <tbody>{shown.map((r, i) => <tr key={i} className="border-t">{r.map((v, j) => <td key={j} className="px-1.5 py-0.5 align-top" title={v}>{clip(v, 80)}</td>)}</tr>)}</tbody>
          </table>
        </div>
      ) : <p className="text-[11px] italic text-muted">{rows.length ? 'Nothing of this run\'s sessions here; tick "show everything" for the whole table.' : `${sec.name}: no rows at that moment.`}</p>}
    </div>
  )
}

// evidenceMarkdown is the evidence as a reader of a ticket or a KB article wants it.
function evidenceMarkdown(run, servers, faults) {
  const out = [`## Evidence${run?.scenario ? ` · ${run.scenario}` : ''}`, '']
  for (const f of faults || []) out.push(`- Fault: ${f.what} on ${f.server} at ${f.at} s for ${f.holdS} s (${f.state})${f.message ? `: ${f.message}` : ''}`)
  if (faults?.length) out.push('')
  for (const s of servers) {
    out.push(`### ${s.label} (${s.engine === 'postgres' ? 'PostgreSQL' : 'MySQL'})`, '')
    for (const r of s.readings || []) out.push(`- **Reading:** ${r}`)
    for (const n of s.notes || []) out.push(`- Note: ${n}`)
    for (const c of s.changes || []) out.push(`- Setting ${c.name}: ${c.before} → ${c.set}${c.restored ? ', put back' : ''}`)
    const st = stateRows(s.lane)
    if (st.length) {
      out.push('', '| State | Most sessions at once |', '|---|---|')
      for (const x of st) out.push(`| ${x.state} | ${x.max} |`)
    } else out.push('- Processlist: no session in a named state.')
    const steps = STEPS[s.engine] || STEPS.mysql
    for (const [k, title] of steps) if (s.lane?.some((l) => l.values && k in l.values)) out.push(`- ${title}: at most ${fmtN(maxOf(s.lane, k))}`)
    const logs = (s.logs || []).filter((l) => l.source !== 'slow')
    if (logs.length) {
      out.push('', '```')
      for (const l of logs.slice(0, 40)) out.push(`${fmtS(l.ms / 1000).padStart(7)}  ${l.text}`)
      if (logs.length > 40) out.push(`… ${logs.length - 40} more`)
      out.push('```')
    } else out.push('- Error log: no lines in this run.')
    out.push(`- Snapshots: ${(s.marks || []).map((m) => `${fmtMs(m.ms)} (${(m.why || []).join(', ')})`).join('; ') || 'none'}`, '')
  }
  return out.join('\n')
}
