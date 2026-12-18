import { useEffect, useState } from 'react'
import { Button, EngineChip, EmptyState } from '../ui.jsx'
import { StatusPill } from '../StatusPill.jsx'
import { Icon } from '../Icons.jsx'
import { Time } from '../../lib/time.js'
import { usePolling } from '../../lib/usePolling.jsx'
import { queryrunApi, targetKey } from '../../lib/queryrunApi.js'
import { normalizeScenario, plan, fmtS, fmtN, fmtMs, clip, OUTCOME_TONE, outcomeLabel } from './model.js'

// Query Runner — the panels around the grid: the presets gallery a new page opens on, the
// History side panel, Expected vs seen, and the Evidence panel.

const ENGINE_NAME = { mysql: 'MySQL', postgres: 'PostgreSQL', pxc: 'PXC' }

// fitsTarget is whether a server can run a scenario made for these engines.
export function fitsTarget(engines, t) {
  if (!engines?.length) return true
  if (engines.includes(t.engine)) return !(engines.length === 1 && engines[0] === 'pxc')
  return engines.includes('pxc') && t.type === 'pxc'
}

function estimate(sc) {
  const p = plan(normalizeScenario(sc).cards)
  let end = 0
  for (const v of p.values()) end = Math.max(end, v.unbounded ? Math.min(v.end, v.start + 20) : v.end)
  return end
}

// Gallery is S1: the presets as tiles, Start from empty, and the saved scenarios.
export function Gallery({ presets, saved, targets, lastServer, onLoad, onEmpty, onImport }) {
  const [chosen, setChosen] = useState(null)
  const [server, setServer] = useState('')
  const noServer = targets && targets.length === 0
  const pickTile = (sc) => {
    const fit = (targets || []).filter((t) => fitsTarget(sc.engines, t))
    const last = fit.find((t) => targetKey(t) === lastServer)
    setServer(last ? targetKey(last) : fit[0] ? targetKey(fit[0]) : '')
    setChosen(sc)
  }
  return (
    <div className="space-y-4">
      {noServer && (
        <div className="flex flex-wrap items-center gap-3 rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-sm">
          <span>No MySQL or PostgreSQL server is running. The presets need one.</span>
          <Button size="sm" onClick={() => { location.hash = 'stacks' }}>Deploy a stack</Button>
        </div>
      )}
      <div>
        <h2 className="text-sm font-semibold">Start a run</h2>
        <p className="text-xs text-muted">A preset makes its own schema and sessions, and says what you should see. Pick it, pick the server, Load. Nothing runs until Run.</p>
      </div>
      <ul className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-3">
        <li>
          <button type="button" onClick={onEmpty} className="flex h-full w-full flex-col items-start gap-1 rounded-lg border border-dashed bg-bg p-3 text-left hover:border-primary/60">
            <span className="flex w-full items-center justify-between text-sm font-semibold">Start from empty <kbd className="rounded border px-1 font-mono text-[10px] text-muted">N</kbd></span>
            <span className="text-xs text-muted">One empty card{lastServer ? ' on the server you used last' : ''}.</span>
          </button>
        </li>
        {(presets || []).map((sc) => {
          const fit = (targets || []).some((t) => fitsTarget(sc.engines, t))
          const est = estimate(sc)
          return (
            <li key={sc.name}>
              <button type="button" onClick={() => pickTile(sc)} disabled={!fit} aria-pressed={chosen?.name === sc.name}
                className={`flex h-full w-full flex-col items-start gap-1.5 rounded-lg border bg-bg p-3 text-left ${chosen?.name === sc.name ? 'border-primary ring-1 ring-primary/40' : 'hover:border-primary/60'} disabled:cursor-not-allowed disabled:opacity-55`}>
                <span className="text-sm font-semibold">{sc.title || sc.name}</span>
                <span className="flex flex-wrap gap-1">{(sc.engines || []).map((e) => <EngineChip key={e} engine={e === 'pxc' ? 'mysql' : e}>{ENGINE_NAME[e] || e}</EngineChip>)}</span>
                <span className="text-xs text-muted">{clip(sc.note || '', 150)}</span>
                <span className="mt-auto text-[11px] text-muted">{fit ? `${(sc.cards || []).length} ${(sc.cards || []).length === 1 ? 'card' : 'cards'} · ~${fmtS(est)}` : `Needs a running ${(sc.engines || []).map((e) => ENGINE_NAME[e] || e).join(' or ')} server`}</span>
              </button>
            </li>
          )
        })}
      </ul>
      {chosen && (
        <div className="flex flex-wrap items-end gap-3 rounded-lg border bg-surface p-3" role="group" aria-label={`Load ${chosen.name}`}>
          <div className="min-w-0 flex-1">
            <p className="text-sm font-semibold">{chosen.name}</p>
            <p className="text-xs text-muted">{chosen.creates || 'It runs against the server you pick.'}</p>
          </div>
          <label className="text-xs">
            <span className="mb-1 block font-medium text-muted">Server</span>
            <select value={server} onChange={(e) => setServer(e.target.value)} className="rounded-md border bg-bg px-2 py-1.5 text-sm">
              {(targets || []).filter((t) => fitsTarget(chosen.engines, t)).map((t) => (
                <option key={targetKey(t)} value={targetKey(t)}>{t.stackName} › {t.label} · {ENGINE_NAME[t.engine] || t.engine}</option>
              ))}
            </select>
          </label>
          <Button onClick={() => onLoad(chosen, server)} disabled={!server}>Load</Button>
          <Button variant="subtle" onClick={() => setChosen(null)}>Cancel</Button>
        </div>
      )}
      {(saved || []).length > 0 && (
        <div>
          <h3 className="mb-1.5 text-xs font-semibold uppercase tracking-wide text-muted">Your scenarios</h3>
          <ul className="flex flex-wrap gap-2">
            {saved.map((sc) => (
              <li key={sc.name}><Button size="sm" variant="outline" onClick={() => onLoad(sc, '')}>{sc.title || sc.name}</Button></li>
            ))}
          </ul>
        </div>
      )}
      <p className="text-xs text-muted">Or <button type="button" className="text-primary hover:underline" onClick={onImport}>import a scenario file</button> (YAML).</p>
    </div>
  )
}

// qrHistoryRun is one Query Runner run as a History row: its scenario or first statement is the
// title, and where it ran is the line under it. It reads both versions' runs (v2 runs carry
// queries rows for exactly this).
export function qrHistoryRun(h) {
  const qs = h.queries || []
  const sum = (f) => qs.reduce((a, q) => a + (f(q) || 0), 0)
  const executed = sum((q) => q.executed)
  const first = (qs[0]?.sql || '').replace(/\s+/g, ' ').trim()
  const where = [...new Set(qs.map((q) => `${q.stackName ? `${q.stackName} › ` : ''}${q.label}`))]
  const named = h.scenario && h.scenario !== 'Untitled scenario' ? h.scenario : ''
  const v2 = h.v === 2
  return {
    id: h.id, at: h.start, status: h.status,
    title: named || (first ? (first.length > 48 ? `${first.slice(0, 47)}…` : first) : `${qs.length} queries`),
    sub: v2
      ? `${(h.cards || []).length} ${(h.cards || []).length === 1 ? 'card' : 'cards'} · ${[...new Set((h.cards || []).map((c) => c.server).filter(Boolean))].join(', ')}`
      : `${qs.length} ${qs.length === 1 ? 'query' : 'queries'} · ${where.join(', ')}`,
    stack: qs[0]?.stackId ? { id: qs[0].stackId, name: qs[0].stackName } : null,
    metrics: {
      executed, errors: sum((q) => q.errors),
      avg: executed ? sum((q) => (q.latAvgMs || 0) * q.executed) / executed : null,
      p95: qs.length ? Math.max(...qs.map((q) => q.latP95Ms || 0)) : null,
      max: qs.length ? Math.max(...qs.map((q) => q.latMaxMs || 0)) : null,
    },
    raw: h,
  }
}

// QR_METRICS are what two runs are compared on (components/RunHistory.jsx).
export const QR_METRICS = [
  { key: 'executed', label: 'Executed', better: 'higher', digits: 0 },
  { key: 'errors', label: 'Errors', better: 'lower', digits: 0 },
  { key: 'avg', label: 'Average latency', unit: 'ms', better: 'lower', digits: 1, optional: true },
  { key: 'p95', label: 'Worst p95 latency', unit: 'ms', better: 'lower', digits: 1 },
  { key: 'max', label: 'Slowest run', unit: 'ms', better: 'lower', digits: 1 },
]

const runTone = (s) => OUTCOME_TONE[s] || 'muted'

// HistoryPanel is the side panel History opens: every run, with Load into editor, Run again,
// View and Compare.
export function HistoryPanel({ runs, currentId, comparingId, onClose, onLoad, onRunAgain, onView, onCompare }) {
  return (
    <aside aria-label="History" className="fixed right-0 top-0 z-40 flex h-full w-[440px] max-w-[95vw] flex-col border-l bg-surface shadow-xl">
      <header className="flex items-center justify-between border-b px-4 py-3">
        <h2 className="text-sm font-semibold">History</h2>
        <button type="button" onClick={onClose} aria-label="Close History" className="rounded p-1 text-muted hover:bg-surface2"><Icon.Close size={16} /></button>
      </header>
      <div className="flex-1 overflow-auto p-3">
        {!runs.length && <EmptyState icon={<Icon.Timeline size={18} />} title="No runs yet" text="Each run is kept here, also after DBCanvas restarts. Run it again after a change and compare the two." />}
        <ul className="space-y-2">
          {runs.map((r) => (
            <li key={r.id} className={`rounded-lg border p-2.5 text-sm ${r.id === currentId ? 'border-primary/50 bg-primary/5' : 'bg-bg'}`}>
              <div className="flex items-center gap-2">
                <StatusPill tone={runTone(r.status)} label={outcomeLabel(r.status)} />
                <span className="min-w-0 flex-1 truncate font-medium" title={r.title}>{r.title}</span>
                <span className="text-[11px] text-muted"><Time at={r.at} format="short" /></span>
              </div>
              <p className="mt-0.5 truncate text-xs text-muted">{r.sub}</p>
              <p className="text-[11px] text-muted">{fmtN(r.metrics.executed)} executed · {fmtN(r.metrics.errors)} errors · p95 {fmtMs(r.metrics.p95)}</p>
              <div className="mt-1.5 flex flex-wrap gap-1.5">
                <Button size="sm" variant="subtle" onClick={() => onLoad(r)}>Load into editor</Button>
                <Button size="sm" variant="subtle" onClick={() => onRunAgain(r)}>Run again</Button>
                <Button size="sm" variant="subtle" onClick={() => onView(r)}>View</Button>
                {r.id !== currentId && (
                  <Button size="sm" variant={comparingId === r.id ? 'primary' : 'subtle'} onClick={() => onCompare(r)}>{comparingId === r.id ? 'Comparing' : 'Compare'}</Button>
                )}
              </div>
            </li>
          ))}
        </ul>
      </div>
    </aside>
  )
}

// ExpectPanel is Expected vs seen: each expectation line, the value seen and ✓ or ✗. In a
// draft it lists the lines the run will check, each removable.
export function ExpectPanel({ results, lines, onWhy, onRemove, draft }) {
  if (draft) {
    if (!lines?.length) return null
    return (
      <section aria-label="Expectations" className="rounded-lg border bg-surface p-3">
        <h3 className="mb-1 text-xs font-semibold">Expected · checked when the run ends</h3>
        <ul className="space-y-1 text-xs">
          {lines.map((l, i) => (
            <li key={i} className="flex items-center gap-2">
              <span className="font-mono">{expectWords(l)}</span>
              {l.note && <span className="text-muted">— {l.note}</span>}
              {onRemove && <button type="button" className="ml-auto text-muted hover:text-danger" aria-label="Remove this expectation" onClick={() => onRemove(i)}>✕</button>}
            </li>
          ))}
        </ul>
      </section>
    )
  }
  if (!results?.length) return null
  const seen = results.filter((r) => r.pass).length
  return (
    <section aria-label="Expected vs seen" className="rounded-lg border bg-surface p-3">
      <h3 className="mb-1 text-xs font-semibold">Expected vs seen · {seen} of {results.length} seen</h3>
      <table className="w-full text-xs">
        <thead><tr className="border-b text-left text-muted"><th scope="col" className="py-1">Expected</th><th scope="col">Seen</th><th scope="col">Result</th></tr></thead>
        <tbody>
          {results.map((r, i) => (
            <tr key={i} className="border-b last:border-0">
              <td className="py-1 pr-3">{r.note ? <>{r.note} <span className="font-mono text-muted">({r.line})</span></> : <span className="font-mono">{r.line}</span>}</td>
              <td className="pr-3 font-mono">{r.text || fmtN(r.seen)}</td>
              <td>{r.pass
                ? <span className="text-success">✓ seen</span>
                : <button type="button" className="text-danger hover:underline" onClick={() => onWhy?.(r)}>✗ not seen · why</button>}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <p className="mt-1 text-[11px] text-muted">Kept with the scenario. <code className="font-mono">dbcanvas queryrun run</code> exits non-zero when a line is not seen.</p>
    </section>
  )
}

export function expectWords(e) {
  const who = e.card || 'run'
  const b = (x) => [x?.gt != null ? `> ${x.gt}` : '', x?.lt != null ? `< ${x.lt}` : '', x?.between ? `between ${x.between[0]} and ${x.between[1]}` : ''].filter(Boolean).join(' and ')
  for (const k of ['executed', 'completed', 'waitedMs', 'p50Ms', 'p95Ms', 'p99Ms', 'maxMs', 'ratePerS', 'durationMs']) {
    if (e[k]) return `${who} ${k} ${b(e[k])}`
  }
  if (e.errors) return `${who} ${e.errors.class ? `${e.errors.class} ` : ''}errors ${b(e.errors)}`
  if (e.status) return `${who} ends ${e.status}`
  return who
}

// EvidencePanel shows what the servers said during the run, when the server collects it
// (GET /api/queryrun/runs/{id}/evidence). On a server without it, the panel is not shown.
export function EvidencePanel({ runId, running }) {
  const [ev, setEv] = useState(null)
  const [gone, setGone] = useState(false)
  const load = () => {
    if (!runId || gone) return
    queryrunApi.evidence(runId).then(setEv).catch((e) => { if (e.status === 404 || e.status === 405) setGone(true) })
  }
  useEffect(() => { setEv(null); setGone(false) }, [runId])
  useEffect(() => { load() }, [runId, running])
  usePolling(load, 2000, { enabled: !!runId && running && !gone })
  if (!runId || gone || !ev) return null
  const servers = Array.isArray(ev.servers) ? ev.servers : Array.isArray(ev) ? ev : [ev]
  return (
    <section aria-label="Evidence" className="rounded-lg border bg-surface p-3">
      <h3 className="mb-1 text-xs font-semibold">Evidence from the server</h3>
      {servers.map((s, i) => (
        <div key={i} className="mb-2 last:mb-0">
          {s.server && <p className="text-[11px] font-medium text-muted">{s.server}</p>}
          <ul className="space-y-0.5 text-xs">
            {(Array.isArray(s.sources) ? s.sources : []).map((src, j) => (
              <li key={j} className="flex gap-2">
                <span className="w-48 shrink-0 font-medium">{src.title || src.name || src.source}</span>
                <span className="min-w-0 flex-1 text-muted">{src.summary || src.text || src.reading || (src.empty ? 'nothing in this run' : '')}</span>
              </li>
            ))}
          </ul>
          {s.reading && <p className="mt-1 text-xs">{s.reading}</p>}
        </div>
      ))}
    </section>
  )
}

export { runTone }
