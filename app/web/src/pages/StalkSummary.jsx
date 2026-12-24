import { OpenInExplorer, StatementsHere } from '../components/dbx/OpenInExplorer.jsx'
import { createContext, useContext, useEffect, useRef, useState } from 'react'
import { Card, Button, Badge } from '../components/ui.jsx'
import { TargetPicker, nodeTarget } from '../components/TargetPicker.jsx'
import { Icon } from '../components/Icons.jsx'
import TimeChart, { ChartMarks } from '../components/TimeChart.jsx'
import StalkFiles from '../components/StalkFiles.jsx'
import StatusTab, { statusLane } from '../components/StatusTab.jsx'
import AddToCase from '../components/AddToCase.jsx'
import { stalkApi } from '../lib/stalkApi.js'
import { usePolling } from '../lib/usePolling.jsx'
import { useHandoff } from '../lib/handoff.js'
import { useLiveRefresh } from '../lib/useRefresh.jsx'
import { fmtDateTime, fmtTime } from '../lib/time.js'

// Stalk Summary — upload (or pull from a node) a pt-stalk archive and render it as
// professional timeline charts. ~90% charts, ~10% text. Every card renders only if its
// series is present in the parsed model (resilient to missing files in the archive).

export default function StalkSummary() {
  const [model, setModel] = useState(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState(null)
  const [nodes, setNodes] = useState([])
  const [sel, setSel] = useState('')
  const [drag, setDrag] = useState(false)
  // A pinned earlier capture to compare the current one against. "What changed
  // between these two configurations" is the question almost every capture is
  // taken to answer, and answering it by opening one archive at a time and
  // holding the numbers in your head is how a page-cache artefact gets mistaken
  // for saturated storage.
  const [baseline, setBaseline] = useState(null)
  // Kept captures, and the ones ticked for a head-to-head.
  const [archives, setArchives] = useState([])
  const [picked, setPicked] = useState([])
  const [cmp, setCmp] = useState(null)
  const fileRef = useRef(null)

  const reloadArchives = () =>
    stalkApi.archives().then((a) => setArchives(a || [])).catch(() => {})

  const loadNodes = () => stalkApi.nodes().then((n) => setNodes(n || [])).catch(() => {})
  useEffect(() => {
    loadNodes()
    reloadArchives()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  // The lists, not the summary on screen: a capture is read once, and re-reading
  // it would throw away the comparison and the zoom.
  useLiveRefresh(() => Promise.all([loadNodes(), reloadArchives()]))

  // A node's Diagnostics tab hands a capture over here.
  useHandoff('vs.target', (raw) => {
    try { const t = JSON.parse(raw); loadNode(t.stackId, t.nodeId) } catch { /* ignore */ }
  })

  async function run(fn) {
    setError(null); setLoading(true); setModel(null)
    try { setModel(await fn()) } catch (e) { setError(e.message || 'Failed to parse archive') } finally { setLoading(false) }
  }
  // A capture started here. { key, status: running|done|error, started, message }. The job is
  // the server's: this only watches it, so leaving the page loses nothing.
  const [capture, setCapture] = useState(null)
  const watching = capture?.status === 'running'
  usePolling(async () => {
    if (!capture) return
    const [s, n] = capture.key.split(':')
    try {
      const st = await stalkApi.captureStatus(Number(s), n)
      if (st.status === 'running') { setCapture((c) => (c ? { ...c, started: st.started || c.started } : c)); return }
      setCapture((c) => (c ? { ...c, status: st.status === 'done' ? 'done' : 'error', message: st.message || '' } : c))
      if (st.status === 'done') { reloadArchives(); loadNode(Number(s), n) }
    } catch { /* keep watching: the next poll says */ }
  }, 2000, { enabled: watching })
  async function captureNow() {
    if (!sel) return
    const [s, n] = sel.split(':')
    setError(null)
    try {
      await stalkApi.captureStart(Number(s), n)
      setCapture({ key: sel, status: 'running', started: new Date().toISOString(), message: '' })
    } catch (e) { setError(e.message || 'Could not start the capture') }
  }
  // An error belongs to the node it was about: "no capture available" stayed on screen after
  // another node was picked, and after a capture had been taken.
  useEffect(() => { setError(null) }, [sel, capture?.status])

  // Picking a node says whether a capture is already running on it (started here earlier, or
  // from the node's own panel).
  useEffect(() => {
    if (!sel || capture?.key === sel) return
    let live = true
    const [s, n] = sel.split(':')
    stalkApi.captureStatus(Number(s), n).then((st) => {
      if (live && st?.status === 'running') setCapture({ key: sel, status: 'running', started: st.started, message: '' })
    }).catch(() => {})
    return () => { live = false }
  }, [sel]) // eslint-disable-line react-hooks/exhaustive-deps

  // Where the archive itself is, for the file viewer: the uploaded file, a case's item, or a
  // kept capture (from the model).
  const [upSrc, setUpSrc] = useState(null)
  const loadUpload = (file) => { if (!file) return; setUpSrc({ file }); run(() => stalkApi.upload(file)) }
  const loadNode = (stackId, nodeId) => { setUpSrc(null); run(() => stalkApi.fromNode(stackId, nodeId)) }
  const loadArchive = (id) => { setUpSrc(null); setCmp(null); return run(() => stalkApi.fromArchive(id)) }
  // A case hands one of its pt-stalk items over (pages/CaseAnalysis.jsx).
  useHandoff('vs.case', (raw) => {
    try {
      const { caseId, itemId } = JSON.parse(raw)
      setUpSrc({ url: `/api/cases/${caseId}/items/${itemId}/raw` })
      setCmp(null)
      run(async () => {
        const res = await fetch(`/api/cases/${caseId}/items/${itemId}/stalksummary`, { method: 'POST', credentials: 'same-origin' })
        const data = await res.json().catch(() => null)
        if (!res.ok) throw new Error(data?.error || `Request failed (${res.status})`)
        return data
      })
    } catch { /* ignore */ }
  })

  // Ticking captures compares them; the order ticked is the order compared, so
  // the first is the baseline and "did this change help" reads left to right.
  const togglePick = (id) =>
    setPicked((p) => (p.includes(id) ? p.filter((x) => x !== id) : [...p, id]))

  async function runCompare() {
    setError(null); setLoading(true); setModel(null); setCmp(null)
    try { setCmp(await stalkApi.compare(picked)) }
    catch (e) { setError(e.message || 'Comparison failed') }
    finally { setLoading(false) }
  }

  async function dropArchive(id) {
    try {
      await stalkApi.removeArchive(id)
      setPicked((p) => p.filter((x) => x !== id))
      reloadArchives()
    } catch (e) { setError(e.message) }
  }

  return (
    <div className="space-y-4">
      <header>
        <p className="text-sm text-muted">Turn a pt-stalk archive into timeline charts — CPU, memory, swap, disk, and MySQL/InnoDB internals at a glance.</p>
      </header>

      <Card>
        <div className="grid gap-3 p-4 md:grid-cols-2">
          {/* Upload */}
          <div
            onDragOver={(e) => { e.preventDefault(); setDrag(true) }}
            onDragLeave={() => setDrag(false)}
            onDrop={(e) => { e.preventDefault(); setDrag(false); loadUpload(e.dataTransfer.files?.[0]) }}
            onClick={() => fileRef.current?.click()}
            className={`flex cursor-pointer flex-col items-center justify-center rounded-xl border-2 border-dashed px-4 py-8 text-center transition ${drag ? 'border-primary bg-primary/5' : 'border-border hover:border-primary/60'}`}>
            <Icon.Bucket size={22} />
            <div className="mt-2 text-sm font-medium text-fg">Drop a pt-stalk <span className="font-mono">.tar.gz</span> here</div>
            <div className="text-xs text-muted">or click to choose a file</div>
            <input ref={fileRef} type="file" accept=".gz,.tgz,.tar.gz,application/gzip" className="hidden"
              onChange={(e) => loadUpload(e.target.files?.[0])} />
          </div>
          {/* From node */}
          <div className="flex flex-col justify-center gap-2">
            <div className="text-sm font-medium text-fg">…or use a node's collected capture</div>
            <TargetPicker label="MySQL or PXC node" targets={nodes.map((n) => nodeTarget(n))}
              value={sel || null} onChange={(t) => setSel(t.key)}
              placeholder="Pick a MySQL / PXC node" empty="No running MySQL or PXC node yet." />
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="primary" disabled={!sel || watching} onClick={captureNow}
                title={!sel ? 'Pick a node first' : watching ? 'A capture is running' : 'Run pt-stalk on this node now: two samples, 30 seconds apart'}>
                <Icon.Play size={15} /> {watching ? 'Capturing…' : 'Capture now'}
              </Button>
              <Button size="sm" disabled={!sel || watching} onClick={() => { const [s, n] = sel.split(':'); loadNode(Number(s), n) }}>
                <Icon.Arrow size={15} /> Analyze the last capture
              </Button>
            </div>
            {capture && capture.key === sel ? (
              <p className="text-[11px] text-muted" role="status">
                {capture.status === 'running' && <>pt-stalk is running on this node (about two minutes). <CaptureClock since={capture.started} /> It keeps running if you leave this page, and a notification says when it is done.</>}
                {capture.status === 'done' && 'Capture finished: it is kept below and opened here.'}
                {capture.status === 'error' && <span className="text-danger">The capture failed: {capture.message || 'no message'}</span>}
              </p>
            ) : (
              <p className="text-[11px] text-muted">Capture now runs pt-stalk on the node (about two minutes) and opens the result. Analyze reads the node's last capture.</p>
            )}
          </div>
        </div>
      </Card>

      <KeptCaptures
        archives={archives} picked={picked}
        onAnalyze={loadArchive} onToggle={togglePick} onCompare={runCompare}
        onDelete={dropArchive} onClear={() => setPicked([])} />

      {loading && <div className="rounded-xl border bg-surface px-4 py-8 text-center text-sm text-muted">Parsing archive…</div>}
      {error && <div className="rounded-xl border border-danger/30 bg-danger/10 px-4 py-3 text-sm text-danger">{error}</div>}
      {model && (
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <button
            className="rounded-lg border border-border px-2.5 py-1 hover:border-primary/60"
            onClick={() => setBaseline(baseline && sameCapture(baseline, model) ? null : model)}>
            {baseline && sameCapture(baseline, model) ? 'Unpin baseline' : 'Pin as baseline to compare'}
          </button>
          {baseline && !sameCapture(baseline, model) && (
            <>
              <span className="text-muted">
                comparing against <span className="font-mono text-fg">{captureLabel(baseline)}</span>
              </span>
              <button className="rounded-lg border border-border px-2.5 py-1 hover:border-danger/60"
                onClick={() => setBaseline(null)}>Clear</button>
            </>
          )}
        </div>
      )}
      {cmp && <HeadToHead cmp={cmp} />}
      {model && baseline && !sameCapture(baseline, model) && <Comparison a={baseline} b={model} />}
      {model && <Report model={model} src={upSrc} baseline={baseline && !sameCapture(baseline, model) ? baseline : null} />}
    </div>
  )
}

// ---- kept captures ----

const capTime = (iso) => (iso ? fmtDateTime(iso) : 'unknown time')

// KeptCaptures lists every pt-stalk run dbcanvas has kept, newest first. Each
// finished capture is copied into dbcanvas's own storage under its capture time,
// so a node has a history instead of only its most recent run — which is what
// makes "take one before the change, take one after" possible at all.
export function KeptCaptures({ archives, picked, onAnalyze, onToggle, onCompare, onDelete, onClear }) {
  if (!archives?.length) return null
  return (
    <Card title="Kept pt-stalk captures"
      subtitle="Every capture is stored under the time it was taken. Open one, or tick two or more to compare them head to head — the first ticked is the baseline.">
      <div className="space-y-1 p-3">
        {archives.map((a) => {
          const idx = picked.indexOf(a.id)
          return (
            <div key={a.id} className="flex flex-wrap items-center gap-2 rounded-lg border border-border/60 px-2.5 py-1.5 text-xs">
              <label className="flex items-center gap-1.5">
                <input type="checkbox" checked={idx >= 0} onChange={() => onToggle(a.id)} />
                {idx >= 0 && <span className="font-mono text-[10px] text-primary">#{idx + 1}</span>}
              </label>
              <span className="font-mono text-fg">{capTime(a.capturedAt)}</span>
              <span className="text-muted">{a.nodeLabel || a.host}</span>
              {a.stackName && <span className="text-muted">· {a.stackName}</span>}
              {a.note && <span className="italic text-muted">— {a.note}</span>}
              <span className="ml-auto text-muted">{humanBytes(a.sizeBytes)}</span>
              <button className="rounded border border-border px-2 py-0.5 hover:border-primary/60"
                onClick={() => onAnalyze(a.id)}>Open</button>
              <a className="rounded border border-border px-2 py-0.5 hover:border-primary/60"
                href={`/api/ptstalk/archives/${a.id}/download`}>Download</a>
              <button className="rounded border border-border px-2 py-0.5 text-muted hover:border-danger/60 hover:text-danger"
                onClick={() => onDelete(a.id)}>Delete</button>
            </div>
          )
        })}
        {picked.length > 0 && (
          <div className="flex items-center gap-2 pt-1">
            <Button size="sm" disabled={picked.length < 2} onClick={onCompare}>
              Compare {picked.length} capture{picked.length === 1 ? '' : 's'}
            </Button>
            <button className="text-xs text-muted hover:text-fg" onClick={onClear}>clear selection</button>
            {picked.length < 2 && <span className="text-xs text-muted">tick at least two</span>}
          </div>
        )}
      </div>
    </Card>
  )
}

// HeadToHead renders the server-built comparison: which settings differ, every
// measurement side by side, and advisors that read the *deltas* — the part that
// answers "did that change help" rather than leaving it to be inferred.
export function HeadToHead({ cmp }) {
  const [showStatus, setShowStatus] = useState(false)
  if (!cmp?.captures?.length) return null
  const n = cmp.captures.length
  return (
    <Card title={`Head to head — ${n} captures`}
      subtitle="The first capture is the baseline; the change column is the newest against it.">
      <div className="space-y-4 p-4">
        {cmp.verdicts?.length > 0 && (
          <div className="space-y-2">
            {cmp.verdicts.map((v) => (
              <div key={v.id} className={`rounded-lg border px-3 py-2 ${VERDICT_TONE[v.level] || VERDICT_TONE.info}`}>
                <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <VerdictMark level={v.level} />
                  <span className="text-sm font-semibold text-fg">{v.title}</span>
                  <span className="font-mono text-xs text-muted">{v.headline}</span>
                </div>
                <VerdictBody v={v} />
              </div>
            ))}
          </div>
        )}

        {cmp.settings?.length > 0 && (
          <div>
            <div className="mb-1 text-xs font-semibold text-fg">Settings that differ</div>
            <div className="overflow-x-auto">
              <table className="w-full text-xs">
                <tbody className="font-mono">
                  {cmp.settings.map((s) => (
                    <tr key={s.key} className="border-t border-border/50">
                      <td className="py-1 pr-3 font-sans text-muted">{s.label}</td>
                      {s.values.map((v, i) => (
                        <td key={i} className="py-1 pr-3 text-fg">
                          {v ? (s.bytes ? humanBytes(Number(v)) : v) : '—'}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>
        )}

        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead className="text-muted">
              <tr>
                <th className="py-1 text-left font-medium">Measurement</th>
                {cmp.captures.map((c, i) => (
                  <th key={i} className="py-1 text-right font-medium">
                    {i === 0 ? 'baseline' : `#${i + 1}`}
                    <div className="font-normal text-[10px]">{c.note || capTime(c.capturedAt)}</div>
                  </th>
                ))}
                <th className="py-1 text-right font-medium">Change</th>
              </tr>
            </thead>
            <tbody className="font-mono">
              {cmp.metrics.map((m) => {
                // Colour only when the metric has a better direction AND moved
                // more than noise — CPU busy rises on a server that got faster.
                let tone = 'text-muted'
                if (m.meaningful && m.improved !== undefined && m.improved !== null) {
                  tone = m.improved ? 'text-primary' : 'text-danger'
                }
                return (
                  <tr key={m.key} className="border-t border-border/50">
                    <td className="py-1 pr-2 font-sans text-muted">{m.label}</td>
                    {m.values.map((v, i) => (
                      <td key={i} className="py-1 text-right text-fg">
                        {m.have[i] ? fmtCompare(v, m.unit) : '—'}
                      </td>
                    ))}
                    <td className={`py-1 text-right ${tone}`}>
                      {m.changePct === undefined || m.changePct === null
                        ? '—'
                        : `${m.changePct > 0 ? '+' : ''}${Math.round(m.changePct)}%`}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
        <p className="text-[11px] text-muted">
          Changes smaller than 10% are left uncoloured: a bit-for-bit repeat of one configuration
          measured almost three times different on this project's own hardware once the OS page
          cache had warmed, so small moves are not evidence of anything.
        </p>
      </div>
      {cmp.tables?.length === 2 && (
        <div className="border-t border-border p-4">
          <button type="button" className="text-sm font-semibold text-fg underline decoration-dotted" onClick={() => setShowStatus(!showStatus)}>
            {showStatus ? 'Hide' : 'Show'} every status variable, the newest capture against the baseline
          </button>
          {showStatus && <div className="mt-3"><StatusTab table={cmp.tables[1]} baseline={cmp.tables[0]} defaultSort="diff" /></div>}
        </div>
      )}
    </Card>
  )
}

// ---- report ----

const FINDING_TILES = [
  // Throughput leads: it is the only tile that says whether this server was
  // doing more or less work than another capture of it, which is the first
  // question anyone comparing two of them has.
  { key: 'qps', label: 'Throughput', unit: '/s', warn: Infinity, crit: Infinity },
  // CPU busy is deliberately NOT colour-coded any more. A capture measured 77.7%
  // busy on the configuration that was three times faster than the 49.3% one
  // beside it, because its buffer pool held the working set and it did no I/O at
  // all — so the tile was painting the better server in warning colours. Busy is
  // what a server getting work done looks like; iowait next to it is what says
  // whether the time went on work or on waiting, and the "What is the limit
  // here?" verdict reads them together.
  { key: 'cpuBusyPct', label: 'CPU busy', unit: '%', warn: Infinity, crit: Infinity },
  { key: 'cpuIowaitPct', label: 'CPU iowait', unit: '%', warn: 20, crit: 40 },
  { key: 'peakCpuBusyPct', label: 'Peak CPU busy', unit: '%', warn: Infinity, crit: Infinity },
  { key: 'diskUtilPct', label: 'Disk util', unit: '%', warn: 70, crit: 90 },
  { key: 'peakDiskUtilPct', label: 'Peak disk util', unit: '%', warn: 70, crit: 90 },
  { key: 'peakSwapUsedMB', label: 'Peak swap used', unit: ' MB', warn: 1, crit: 512 },
  // Sustained before peak — one bad second should not be the headline, though
  // the peak is still carried below.
  { key: 'bpMissRatioPct', label: 'BP read-miss (sustained)', unit: '%', warn: 1, crit: 5 },
  { key: 'peakBpMissRatioPct', label: 'BP read-miss (peak)', unit: '%', warn: 1, crit: 5 },
  { key: 'bpFreePages', label: 'BP free pages', unit: '', warn: Infinity, crit: Infinity },
  // Against the redo log it is measured in, never as a bare byte count: 11 MB
  // is 1% of a 1 GiB log and 11% of a 100 MiB one.
  { key: 'maxCheckpointAgePctOfRedo', label: 'Checkpoint age of redo', unit: '%', warn: 50, crit: 75 },
  { key: 'fsyncsPerSec', label: 'fsyncs', unit: '/s', warn: Infinity, crit: Infinity },
  { key: 'maxHistoryListLength', label: 'Max history list', unit: '', warn: 1e6, crit: 1e7 },
  { key: 'maxCheckpointAgeBytes', label: 'Max checkpoint age', unit: ' B', warn: 1e9, crit: 4e9, bytes: true },
  { key: 'maxReplicationLagSec', label: 'Max repl lag', unit: ' s', warn: 1, crit: 30 },
  { key: 'handlerReadRndNextPerSec', label: 'Rows/s (no index)', unit: '/s', warn: 1e5, crit: 1e7 },
  { key: 'peakHandlerReadRndNextPerSec', label: 'Peak rows/s (no index)', unit: '/s', warn: 1e5, crit: 1e7 },
  { key: 'maxLongQuerySec', label: 'Longest query', unit: ' s', warn: 5, crit: 60 },
]

// The settings a comparison is almost always about, in the order they matter.
const COMPARE_SETTINGS = [
  ['bufferPoolSize', 'innodb_buffer_pool_size', true],
  ['flushMethod', 'innodb_flush_method', false],
  ['redoLogCapacity', 'innodb_redo_log_capacity', true],
  ['syncBinlog', 'sync_binlog', false],
  ['flushLogAtTrxCommit', 'innodb_flush_log_at_trx_commit', false],
]

// Findings worth putting side by side. Throughput first — it is the one that
// says which capture was the better server.
const COMPARE_FINDINGS = [
  ['qps', 'Throughput', '/s', true],
  ['bpMissRatioPct', 'BP read-miss (sustained)', '%', false],
  ['bpFreePages', 'BP free pages', '', true],
  ['innodbReadMiBs', 'InnoDB read', ' MiB/s', false],
  ['deviceReadMiBs', 'Device read', ' MiB/s', false],
  ['fsyncsPerSec', 'fsyncs', '/s', false],
  ['cpuBusyPct', 'CPU busy', '%', false],
  ['cpuIowaitPct', 'CPU iowait', '%', false],
  ['diskUtilPct', 'Disk util', '%', false],
  ['maxCheckpointAgePctOfRedo', 'Checkpoint age of redo', '%', false],
]

const captureLabel = (m) =>
  `${m.source?.host || 'host'}${m.source?.capturedAt ? ' · ' + fmtDateTime(m.source.capturedAt) : ''}`
const sameCapture = (a, b) =>
  a?.source?.host === b?.source?.host && a?.source?.capturedAt === b?.source?.capturedAt

const fmtCompare = (v, unit) =>
  v === undefined || v === null ? '—'
    : (v >= 1000 ? Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 }).format(v)
      : Math.round(v * 100) / 100) + unit

// Comparison answers "what changed between these two captures" directly, rather
// than leaving it to be reconstructed from two separate readings of the page.
export function Comparison({ a, b }) {
  const fa = a.summary?.findings || {}
  const fb = b.summary?.findings || {}
  const sa = a.summary?.facts || {}
  const sb = b.summary?.facts || {}
  const settingRows = COMPARE_SETTINGS
    .filter(([k]) => (sa[k] ?? '') !== (sb[k] ?? ''))
    .map(([k, label, bytes]) => ({
      label,
      from: sa[k] === undefined ? '—' : bytes ? humanBytes(Number(sa[k])) : sa[k],
      to: sb[k] === undefined ? '—' : bytes ? humanBytes(Number(sb[k])) : sb[k],
    }))
  const findingRows = COMPARE_FINDINGS
    .filter(([k]) => fa[k] !== undefined || fb[k] !== undefined)
    .map(([k, label, unit, higherIsBetter]) => {
      const from = fa[k], to = fb[k]
      let pct = null
      if (typeof from === 'number' && typeof to === 'number' && from !== 0) pct = (to - from) / Math.abs(from) * 100
      // Colour by whether the change is an improvement, which depends on the
      // metric: more queries per second is good, more misses is not.
      let tone = 'text-muted'
      if (pct !== null && Math.abs(pct) >= 10) {
        const better = higherIsBetter ? pct > 0 : pct < 0
        tone = better ? 'text-primary' : 'text-danger'
      }
      return { label, from: fmtCompare(from, unit), to: fmtCompare(to, unit), pct, tone }
    })
  const verdictsOf = (m) => Object.fromEntries((m.verdicts || []).map((v) => [v.id, v]))
  const va = verdictsOf(a), vb = verdictsOf(b)
  const verdictRows = [...new Set([...Object.keys(va), ...Object.keys(vb)])]
    .filter((id) => (va[id]?.level ?? '') !== (vb[id]?.level ?? ''))
    .map((id) => ({ title: (vb[id] || va[id]).title, from: va[id]?.level || '—', to: vb[id]?.level || '—' }))

  return (
    <Card title="Comparison" subtitle={`${captureLabel(a)}  →  ${captureLabel(b)}`}>
      <div className="space-y-4 p-4">
        <div>
          <div className="mb-1 text-xs font-semibold text-fg">Settings that differ</div>
          {settingRows.length === 0
            ? <div className="text-xs text-muted">None of the tracked settings changed between these captures.</div>
            : (
              <div className="space-y-1">
                {settingRows.map((r) => (
                  <div key={r.label} className="flex flex-wrap items-baseline gap-2 text-xs">
                    <span className="font-mono text-muted">{r.label}</span>
                    <span className="font-mono text-fg">{r.from} → {r.to}</span>
                  </div>
                ))}
              </div>
            )}
        </div>
        <div>
          <div className="mb-1 text-xs font-semibold text-fg">Measurements</div>
          <div className="overflow-x-auto">
            <table className="w-full text-xs">
              <thead className="text-muted">
                <tr><th className="py-1 text-left font-medium">Metric</th>
                  <th className="py-1 text-right font-medium">Baseline</th>
                  <th className="py-1 text-right font-medium">Current</th>
                  <th className="py-1 text-right font-medium">Change</th></tr>
              </thead>
              <tbody className="font-mono">
                {findingRows.map((r) => (
                  <tr key={r.label} className="border-t border-border/50">
                    <td className="py-1 pr-2 font-sans text-muted">{r.label}</td>
                    <td className="py-1 text-right text-fg">{r.from}</td>
                    <td className="py-1 text-right text-fg">{r.to}</td>
                    <td className={`py-1 text-right ${r.tone}`}>
                      {r.pct === null ? '—' : `${r.pct > 0 ? '+' : ''}${Math.round(r.pct)}%`}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
        {verdictRows.length > 0 && (
          <div>
            <div className="mb-1 text-xs font-semibold text-fg">Verdicts that changed</div>
            <div className="space-y-1">
              {verdictRows.map((r) => (
                <div key={r.title} className="flex flex-wrap items-baseline gap-2 text-xs">
                  <span className="text-muted">{r.title}</span>
                  {/* Both ends carry their icon: a verdict that moved from
                      healthy to critical should be legible as a direction, not
                      only as two words that happen to be different colours. */}
                  <span className="flex items-center gap-1.5">
                    <VerdictMark level={r.from} />
                    <span className="text-muted">→</span>
                    <VerdictMark level={r.to} />
                  </span>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>
    </Card>
  )
}

// The verdict palette. Green means good, yellow means look, red means act — and
// the three are reserved for exactly that, never reused as a series colour.
//
// They come from the --status-* tokens rather than from --success/--warning/
// --danger, which are UI chrome tuned per theme for looks. See the block comment
// in index.css for the two triads, the surfaces they were validated against, and
// what was wrong with the themed colours they replace.
//
// "ok" used to be --primary, the brand indigo, which meant a healthy server and a
// button looked the same and nothing on the page read as *good*. A left border
// three times the width of the others is what makes crit carry across a scrolled
// page without turning the whole card red.
const VERDICT_TONE = {
  crit: 'border-status-crit/45 border-l-4 border-l-status-crit bg-status-crit/10',
  warn: 'border-status-warn/45 border-l-4 border-l-status-warn bg-status-warn/10',
  info: 'border-border border-l-4 border-l-muted bg-surface2',
  ok: 'border-status-ok/35 border-l-4 border-l-status-ok bg-status-ok/10',
}
const VERDICT_TEXT = {
  crit: 'text-status-crit', warn: 'text-status-warn', info: 'text-muted', ok: 'text-status-ok',
}
const VERDICT_LABEL = { crit: 'critical', warn: 'warning', info: 'info', ok: 'healthy' }
// The second and third signals, so the reading never rests on hue alone.
const VERDICT_ICON = {
  crit: Icon.StatusCrit, warn: Icon.StatusWarn, info: Icon.StatusInfo, ok: Icon.StatusOk,
}

// VerdictBody prints the two halves of a verdict under their own labels.
//
// The backend keeps them apart because they answer different questions: "What
// this measures" explains what the series on the chart actually is, and "What to
// do" is the recommendation. A reader who already knows what
// Handler_read_rnd_next counts wants only the second, and running the two
// together as one paragraph — which is what this page did before — made them
// skip both. Verdicts assembled field-by-field carry only `detail`, so that is
// the fallback.
export function VerdictBody({ v, className = '' }) {
  if (!v) return null
  if (!v.means && !v.action) {
    return v.detail
      ? <p className={`mt-1 text-xs leading-relaxed text-muted ${className}`}>{v.detail}</p>
      : null
  }
  return (
    <div className={`mt-1.5 space-y-1.5 ${className}`}>
      {v.means && <VerdictPart label="What this measures" text={v.means} />}
      {v.action && <VerdictPart label="What to do" text={v.action} />}
      {v.confidence && <div className="text-[11px] text-muted">Confidence: <span className="text-fg">{v.confidence}</span>{v.confidenceWhy ? ` — ${v.confidenceWhy}` : ''}</div>}
      <Evidence cites={v.cites} />
    </div>
  )
}

// Evidence: the samples and lines a finding rests on, each opening its file at that sample.
function Evidence({ cites }) {
  const open = useContext(OpenFile)
  const openStatus = useContext(OpenStatus)
  const [show, setShow] = useState(false)
  if (!cites || cites.length === 0) return null
  return (
    <div>
      <button type="button" className="text-[11px] text-muted underline decoration-dotted" onClick={() => setShow(!show)}>
        {show ? 'Hide' : 'Show'} the evidence ({cites.length})
      </button>
      {show && (
        <div className="mt-1 space-y-2">
          {cites.map((c, i) => (
            <div key={i} className="rounded border border-border p-2">
              <div className="mb-1 flex flex-wrap items-center gap-x-2 text-[11px] text-muted">
                <span className="font-mono text-fg">{c.file}</span>
                {c.t ? <span>{fmtDateTime(c.t * 1000)}</span> : null}
                {c.sample ? <span>sample {c.sample}</span> : null}
                <span>{c.what}</span>
                <span className="ml-auto flex gap-3">
                  {openStatus && (c.vars || []).length > 0 && <button type="button" className="underline decoration-dotted" onClick={() => openStatus({ vars: c.vars, t: c.t })}>open these variables in Status</button>}
                  {open && <button type="button" className="underline decoration-dotted" onClick={() => open({ suffix: c.file, sample: c.sample, what: c.what })}>open the file here</button>}
                </span>
              </div>
              {c.excerpt && <pre className="max-h-48 overflow-auto whitespace-pre-wrap font-mono text-[11px] text-fg">{c.excerpt}</pre>}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

function VerdictPart({ label, text }) {
  return (
    <div>
      <div className="text-[10px] font-semibold uppercase tracking-wide text-muted/80">{label}</div>
      <p className="text-xs leading-relaxed text-muted">{text}</p>
    </div>
  )
}

// VerdictMark is the icon+word pair every verdict and advisor leads with.
export function VerdictMark({ level, className = '' }) {
  const Glyph = VERDICT_ICON[level] || Icon.StatusInfo
  return (
    <span className={`inline-flex items-center gap-1.5 ${VERDICT_TEXT[level] || 'text-muted'} ${className}`}>
      <Glyph size={13} className="shrink-0" />
      <span className="text-xs font-semibold uppercase tracking-wide">
        {VERDICT_LABEL[level] || level}
      </span>
    </span>
  )
}

// Verdicts sit above the numbers because a wall of correct measurements is not
// an answer. Each one states the figure it turns on and what to do about it;
// the charts below are the evidence.
export function Verdicts({ verdicts }) {
  if (!verdicts?.length) return null
  return (
    <Card title="Verdicts" subtitle="What these measurements add up to">
      <div className="space-y-2 p-4">
        {verdicts.map((v) => (
          <div key={v.id} className={`rounded-lg border px-3 py-2 ${VERDICT_TONE[v.level] || VERDICT_TONE.info}`}>
            <div className="flex flex-wrap items-baseline gap-x-2">
              <span className={`text-xs font-semibold uppercase tracking-wide ${VERDICT_TEXT[v.level] || ''}`}>
                {VERDICT_LABEL[v.level] || v.level}
              </span>
              <span className="text-sm font-semibold text-fg">{v.title}</span>
              <span className="font-mono text-xs text-muted">{v.headline}</span>
            </div>
            <p className="mt-1 text-xs leading-relaxed text-muted">{v.detail}</p>
          </div>
        ))}
      </div>
    </Card>
  )
}

// ConfigAdvice — the variables to change, as opposed to the measurements that say why.
//
// Every advisor on this page explains one chart. This block reads the capture as a whole,
// because the recommendations that matter are cross-cutting: the buffer pool is too small
// AND the flush method is hiding how badly, because InnoDB's read counter and the device's
// read counter disagree by two orders of magnitude. Neither chart can say that alone.
//
// Two things it always shows and a benchmark blog never does: what a change costs (Risk),
// stated for exactly the settings that trade a guarantee for speed, and "keep this as it
// is" as a verdict in its own right.
export function ConfigAdvice({ config }) {
  if (!config?.length) return null
  const changes = config.filter((c) => c.level !== 'ok').length
  return (
    <Card title="Configuration"
      subtitle={changes === 0
        ? 'Nothing here needs changing — each line says why, from this capture'
        : `${changes} variable${changes === 1 ? '' : 's'} worth changing, argued from this capture`}>
      <div className="space-y-2 p-4">
        {config.map((c, i) => {
          const Glyph = VERDICT_ICON[c.level] || Icon.StatusInfo
          return (
            <div key={i} className={`rounded-lg border px-3 py-2 ${VERDICT_TONE[c.level] || VERDICT_TONE.info}`}>
              <div className="flex flex-wrap items-baseline gap-x-2">
                <Glyph size={13} className={`shrink-0 ${VERDICT_TEXT[c.level] || 'text-muted'}`} />
                <span className={`text-xs font-semibold uppercase tracking-wide ${VERDICT_TEXT[c.level] || ''}`}>
                  {c.level === 'ok' ? 'keep' : VERDICT_LABEL[c.level] || c.level}
                </span>
                <code className="text-sm font-semibold text-fg">{c.variable}</code>
              </div>
              <dl className="mt-1.5 grid gap-x-4 gap-y-0.5 text-xs sm:grid-cols-[auto_1fr]">
                {c.current && (<><dt className="text-muted">Now</dt><dd className="font-mono text-fg">{c.current}</dd></>)}
                {c.suggest && (<><dt className="text-muted">Change to</dt><dd className="font-mono text-fg">{c.suggest}</dd></>)}
              </dl>
              <p className="mt-1.5 text-xs leading-relaxed text-muted">{c.why}</p>
              {/* What it costs. Printed in the warning tone even on an otherwise calm
                  recommendation, because this is the half people skip. */}
              {c.risk && <p className="mt-1 text-xs leading-relaxed text-status-warn">Cost: {c.risk}</p>}
              {/* What the change was worth where it was measured — somebody else's
                  hardware, kept visually apart from this capture's own evidence. */}
              {c.effect && <p className="mt-1 border-l-2 border-border pl-2 text-xs leading-relaxed text-muted">{c.effect}</p>}
            </div>
          )
        })}
      </div>
    </Card>
  )
}

// OpenFile lets any finding's evidence open the file viewer at its sample.
const OpenFile = createContext(null)
// OpenStatus opens the Status tab at a finding's variables and second.
const OpenStatus = createContext(null)

function Report({ model, src, baseline }) {
  const [fileOpen, setFileOpen] = useState(null)
  const filesRef = useRef(null)
  // Charts (what somebody chose to draw) or Status (every variable of every sample).
  const [tab, setTab] = useState('charts')
  const [focus, setFocus] = useState(null)
  // Variables pinned in the Status tab are lanes on the charts too.
  const [pinned, setPinned] = useState([])
  const tabsRef = useRef(null)
  const openStatus = model.statusTable ? (f) => { setFocus({ ...f }); setTab('status'); setTimeout(() => tabsRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' }), 50) } : null
  const opens = { from: 'Stalk Summary', engine: 'mysql', name: model.source?.host || '', stackId: model.source?.stackId, nodeId: model.source?.nodeId }
  const source = src || (model.source?.archiveId ? { archiveId: model.source.archiveId } : null)
  const readSet = new Set([...(model.capture?.filesRead || [])])
  const openFile = source ? (t) => { setFileOpen(t); setTimeout(() => filesRef.current?.scrollIntoView({ behavior: 'smooth', block: 'start' }), 50) } : null
  const f = model.summary?.findings || {}
  const facts = model.summary?.facts || {}
  const has = (k) => model.available?.[k]
  // Per-chart advisor, if the backend produced one for that chart.
  const adv = (k) => model.advisors?.[k]
  const cap = model.capture
  // Restarts and sampling gaps break every chart's lines and are marked on them.
  // Events read from the status file (a marker statement, a state change, a rotation) are
  // marked too, except the kinds that are lanes of their own or would rule every second.
  const eventMarks = (model.events || [])
    .filter((e) => e.kind !== 'clock' && e.kind !== 'errorlog' && !(e.kind === 'connections' && !e.level))
    .slice(0, 40)
    .map((e) => ({ t: e.t, label: e.title }))
  const chartMarks = {
    breaks: [...(cap?.restarts || []).map((r) => r.to), ...(cap?.gaps || []).map((g) => g.to), ...(cap?.resets || []).map((r) => r.to)],
    marks: [...(cap?.restarts || []).map((r) => ({ t: r.to, label: 'server restarted' + (r.note ? ' — ' + r.note : '') })),
      ...(cap?.resets || []).map((r) => ({ t: r.to, label: 'status counters reset (FLUSH STATUS)' })), ...eventMarks],
  }

  return (
    <OpenFile.Provider value={openFile}>
    <OpenStatus.Provider value={openStatus}>
    <ChartMarks.Provider value={chartMarks}>
    <div className="space-y-4">
      {source && !source.url && (
        <div className="flex justify-end">
          <AddToCase getFile={async () => {
            if (source.file) return source.file
            const blob = await (await fetch(`/api/ptstalk/archives/${source.archiveId}/download`, { credentials: 'same-origin' })).blob()
            return new File([blob], `ptstalk-${model.source?.host || 'capture'}-${(model.source?.capturedAt || '').replace(/[^0-9]/g, '').slice(0, 14) || 'kept'}.tar.gz`)
          }} />
        </div>
      )}
      <CaptureBar cap={cap} />
      <Verdicts verdicts={model.verdicts} />
      <EventsCard events={model.events} dropped={model.eventsDropped} errorLane={model.series?.errorLogEvents} />
      <WhyNot held={model.held} />
      <ConfigAdvice config={model.config} />

      {model.statusTable && (
        <div ref={tabsRef} className="flex items-center gap-1 border-b border-border text-sm" role="tablist">
          {[['charts', 'Charts'], ['status', `Status · every variable (${model.statusTable.vars.length})`]].map(([k, label]) => (
            <button key={k} type="button" role="tab" aria-selected={tab === k} onClick={() => setTab(k)}
              className={`-mb-px border-b-2 px-3 py-1.5 ${tab === k ? 'border-primary text-fg' : 'border-transparent text-muted hover:text-fg'}`}>{label}</button>
          ))}
        </div>
      )}
      {tab === 'status' && model.statusTable && <StatusTab table={model.statusTable} baseline={baseline?.statusTable} focus={focus} pinned={pinned} onPinned={setPinned} />}
      {tab === 'charts' && (<>

      {/* 10% text: source facts + headline findings */}
      <Card title="Summary" subtitle={`${model.source?.host || 'host'} · ${model.capture?.fork || (model.source?.engine === 'pxc' ? 'Percona XtraDB Cluster' : 'MySQL / Percona Server')}${model.source?.capturedAt ? ' · captured ' + fmtDateTime(model.source.capturedAt) : ''}`}>
        <div className="space-y-3 p-4">
          <div className="flex flex-wrap gap-x-6 gap-y-1 text-xs text-muted">
            {facts.processors && <span>CPU: <span className="text-fg">{facts.processors}</span></span>}
            {facts.memory && <span>RAM: <span className="text-fg">{facts.memory}</span></span>}
            {facts.mysqlVersion && <span>Version: <span className="text-fg">{facts.mysqlVersion}</span></span>}
            {facts.uptime && <span>Uptime: <span className="text-fg">{facts.uptime}</span></span>}
            {facts.kernel && <span>Kernel: <span className="text-fg">{facts.kernel}</span></span>}
            {/* The settings the charts have to be read against. Without the
                flush method in particular, InnoDB's read counter is ambiguous. */}
            {facts.bufferPoolSize && <span>Buffer pool: <span className="text-fg">{humanBytes(Number(facts.bufferPoolSize))}</span></span>}
            {facts.flushMethod && <span>flush_method: <span className="text-fg">{facts.flushMethod}</span></span>}
            {facts.redoLogCapacity && <span>Redo: <span className="text-fg">{humanBytes(Number(facts.redoLogCapacity))}</span></span>}
            {facts.syncBinlog !== undefined && facts.syncBinlog !== '' && <span>sync_binlog: <span className="text-fg">{facts.syncBinlog}</span></span>}
            {facts.flushLogAtTrxCommit !== undefined && facts.flushLogAtTrxCommit !== '' && <span>flush_log_at_trx_commit: <span className="text-fg">{facts.flushLogAtTrxCommit}</span></span>}
          </div>
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
            {FINDING_TILES.filter((t) => f[t.key] !== undefined).map((t) => <StatTile key={t.key} tile={t} value={f[t.key]} />)}
            {f.deadlockDetected ? <div className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2"><div className="text-[11px] text-muted">Deadlock</div><div className="text-sm font-semibold text-danger">detected</div></div> : null}
          </div>
        </div>
      </Card>

      {/* 90% charts */}
      <div className="grid gap-4 lg:grid-cols-2">
        {pinned.length > 0 && model.statusTable && <SectionHead>Pinned from Status</SectionHead>}
        {model.statusTable && pinned.map((name) => {
          const lane = statusLane(model.statusTable, name)
          if (!lane) return null
          return (
            <ChartCard key={'pin-' + name} title={name} subtitle={(lane.counter ? 'per second' : 'value') + ' · pinned in the Status tab'}>
              <TimeChart points={lane.points} unit={lane.counter ? '/s' : ''} lines={[cl('x', name, 4)]} />
            </ChartCard>
          )
        })}
        <SectionHead>Operating system</SectionHead>
        {model.cpu?.overall && (
          <ChartCard advisor={adv('cpu')} title="CPU busy" subtitle="% by mode (excl. idle) · Overall + per-CPU" span>
            <TabbedChart data={model.cpu} labelFor={(k) => 'CPU ' + k} kind="stacked" unit="%"
              lines={[cl('usr', 'user', 0), cl('sys', 'system', 5), cl('iowait', 'iowait', 2), cl('steal', 'steal', 7)]} />
          </ChartCard>
        )}
        {has('memory') && (
          <ChartCard advisor={adv('memory')} title="Memory" subtitle="MB">
            <TimeChart points={model.series.memory.points} kind="stacked" unit="MB"
              lines={[cl('used', 'used', 0), cl('cache', 'cache', 1), cl('buff', 'buffers', 2), cl('free', 'free', 3)]} />
          </ChartCard>
        )}
        {has('swap') && (
          <ChartCard advisor={adv('swap')} title="Swap used" subtitle="MB">
            <TimeChart points={model.series.swap.points} unit="MB" lines={[cl('used', 'swap used', 0)]} />
          </ChartCard>
        )}
        {model.disk?.overall && <SectionHead>Disk</SectionHead>}
        {model.disk?.overall && (
          <ChartCard advisor={adv('disk')} title="Disk utilization" subtitle="% busy · Overall + per-device" span>
            <TabbedChart data={model.disk} labelFor={(k) => k} unit="%"
              linesOverall={[cl('util', 'avg %util', 0)]} lines={[cl('util', '%util', 0)]} />
          </ChartCard>
        )}
        {model.disk?.overall && (
          <ChartCard advisor={adv('disk')} title="Disk throughput" subtitle="KB/s · Overall + per-device" span>
            <TabbedChart data={model.disk} labelFor={(k) => k} unit="KB/s"
              lines={[cl('rKBs', 'read', 0), cl('wKBs', 'write', 5)]} />
          </ChartCard>
        )}
        {model.disk?.overall && (
          <ChartCard advisor={adv('disk')} title="Disk IOPS" subtitle="operations/s · Overall + per-device" span>
            <TabbedChart data={model.disk} labelFor={(k) => k} unit="/s"
              lines={[cl('rs', 'read', 0), cl('ws', 'write', 5), cl('iops', 'total (r+w)', 4)]} />
          </ChartCard>
        )}
        {model.disk?.overall && (
          <ChartCard advisor={adv('disk')} title="Disk latency (await)" subtitle="ms · Overall + per-device" span>
            <TabbedChart data={model.disk} labelFor={(k) => k} unit="ms"
              lines={[cl('rAwait', 'read await', 0), cl('wAwait', 'write await', 5)]} />
          </ChartCard>
        )}

        {(has('networkThroughput') || has('netStates') || has('sockQueues')) && <SectionHead>Network</SectionHead>}
        {has('networkThroughput') && (
          <ChartCard advisor={adv('networkThroughput')} title="MySQL network throughput" subtitle="bytes in/out per second (human-readable)">
            <TimeChart points={model.series.networkThroughput.points} unit="B/s" lines={[cl('received', 'received', 0), cl('sent', 'sent', 5)]} />
          </ChartCard>
        )}
        {has('netStates') && (
          <ChartCard title="Network connection states" subtitle="TCP connections by state (netstat)" span>
            <StackedStatesChart series={model.series.netStates} />
          </ChartCard>
        )}
        {has('sockQueues') && (
          <ChartCard advisor={adv('sockQueues')} title="Socket send/receive backlog" subtitle="count of sockets with non-zero Recv-Q / Send-Q">
            <TimeChart points={model.series.sockQueues.points} lines={[cl('recvBacklog', 'recv-Q backlog', 6), cl('sendBacklog', 'send-Q backlog', 7)]} />
          </ChartCard>
        )}

        <SectionHead>MySQL / InnoDB</SectionHead>
        {has('bufferPool') && (
          <ChartCard advisor={adv('bufferPoolPages')} title="InnoDB buffer pool pages" subtitle="pages">
            <TimeChart points={model.series.bufferPool.points}
              lines={[cl('dataPages', 'data', 0), cl('dirtyPages', 'dirty', 5), cl('freePages', 'free', 3)]} />
          </ChartCard>
        )}
        {has('bufferPool') && (
          <ChartCard advisor={adv('bufferPoolReads')} title="Buffer pool reads" subtitle="logical read requests vs pool misses (/s)">
            <div className="grid grid-cols-2 gap-2">
              <TimeChart points={model.series.bufferPool.points} unit="/s" lines={[cl('readReqPerSec', 'read requests', 0)]} height={148} />
              <TimeChart points={model.series.bufferPool.points} unit="/s" lines={[cl('diskReadPerSec', 'pool misses', 6)]} height={148} />
            </div>
          </ChartCard>
        )}
        {/* The pair that has to be read together: what InnoDB believes it read
            against what the block devices actually served. Under
            innodb_flush_method=fsync these routinely differ by orders of
            magnitude, because the OS page cache is answering the misses. */}
        {has('innodbIO') && (
          <ChartCard advisor={adv('innodbIO')} title="InnoDB I/O vs real device I/O" subtitle="InnoDB's own counters, and what the disks served">
            <div className="grid grid-cols-2 gap-2">
              <TimeChart points={model.series.innodbIO.points} unit="B/s" lines={[cl('read', 'InnoDB read', 0), cl('written', 'InnoDB written', 5)]} height={148} />
              {model.disk?.overall
                ? <TimeChart points={model.disk.overall.points} unit="KB/s" lines={[cl('rKBs', 'device read', 6), cl('wKBs', 'device write', 3)]} height={148} />
                : <div className="flex items-center justify-center text-xs text-muted">no iostat in this capture</div>}
            </div>
          </ChartCard>
        )}
        {has('fsyncs') && (
          <ChartCard advisor={adv('fsyncs')} title="Durability cost" subtitle="fsyncs per second — what sync_binlog and innodb_flush_log_at_trx_commit buy and cost">
            <TimeChart points={model.series.fsyncs.points} unit="/s" lines={[cl('data', 'data fsyncs', 0), cl('log', 'log fsyncs', 5)]} />
          </ChartCard>
        )}
        {has('handlerReadRndNext') && (
          <ChartCard advisor={adv('handlerReadRndNext')} title="Rows scanned without index" subtitle="Handler_read_rnd_next /s">
            <TimeChart points={model.series.handlerReadRndNext.points} unit="/s"
              lines={(model.series.handlerReadRndNext.metrics || []).includes('net') ? [cl('perSec', 'rows/s counted', 7), cl('net', "less the capture's own", 0)] : [cl('perSec', 'rows/s', 7)]} />
          </ChartCard>
        )}
        {has('historyList') && (
          <ChartCard advisor={adv('historyList')} title="InnoDB history list length" subtitle="undo records pending purge (sparse)">
            <TimeChart points={model.series.historyList.points} lines={[cl('value', 'history list', 4)]} />
          </ChartCard>
        )}
        {has('purgeLag') && (
          <ChartCard advisor={adv('purgeLag')} title="Purge lag" subtitle="transactions purge has not reached, and the age of the oldest read view · every second">
            <TimeChart points={model.series.purgeLag.points} lines={[cl('trx', 'purge behind (transactions)', 4), cl('snapshot', 'oldest read view (transactions old)', 6)]} skipMissing />
          </ChartCard>
        )}
        {has('redo') ? (
          <ChartCard advisor={adv('checkpointAge')} title="Redo log against its limit" subtitle={'checkpoint age, % of the limit · every second' + (model.redoBasis && !/checkpoint age against/.test(model.redoBasis) ? ' · of the redo capacity (this server has no checkpoint-age counter)' : '')}>
            <TimeChart points={model.series.redo.points} unit="%" lines={[cl('pct', '% of the limit', 5)]} />
          </ChartCard>
        ) : has('checkpointAge') && (
          <ChartCard advisor={adv('checkpointAge')} title="InnoDB checkpoint age" subtitle="redo since last checkpoint (sparse)">
            <TimeChart points={model.series.checkpointAge.points} unit="B" lines={[cl('age', 'checkpoint age', 5)]} />
          </ChartCard>
        )}
        {has('bpPressure') && (
          <ChartCard advisor={adv('bufferPoolPressure')} title="Buffer pool pressure" subtitle="threads that waited for a free page /s">
            <TimeChart points={model.series.bpPressure.points} unit="/s" lines={[cl('waitFree', 'waits for a free page', 5)]} />
          </ChartCard>
        )}
        {has('flushing') && (
          <ChartCard advisor={adv('flushing')} title="InnoDB flushing" subtitle="pages written from the buffer pool /s, against innodb_io_capacity_max">
            <TimeChart points={model.series.flushing.points} unit="/s" lines={[cl('pages', 'pages flushed', 2)]} />
          </ChartCard>
        )}
        {has('ioPending') && (
          <ChartCard advisor={adv('ioPending')} title="InnoDB I/O in flight" subtitle="reads, writes and fsyncs asked for and not yet back, at each sample">
            <TimeChart points={model.series.ioPending.points} kind="stacked" lines={[cl('reads', 'reads', 0), cl('writes', 'writes', 5), cl('fsyncs', 'data fsyncs', 2), cl('logFsyncs', 'log fsyncs', 4)]} />
          </ChartCard>
        )}
        {adv('applyScan') && has('rowsPerChange') && (
          <ChartCard advisor={adv('applyScan')} title="Rows read per row changed" subtitle="on a replica: 1 is a row found by its key, thousands is a scan for every row">
            <TimeChart points={model.series.rowsPerChange.points} lines={[cl('ratio', 'rows read per row changed', 7)]} skipMissing />
          </ChartCard>
        )}
        {(has('replicationLag') || has('replica')) && (
          <ChartCard advisor={adv('replicationLag')} title="Replication" subtitle={'seconds behind source' + (model.replica?.source ? ' · source ' + model.replica.source : '')}>
            {model.replica && (model.replica.sqlStopped > 0 || model.replica.ioStopped > 0) && (
              <div className="mb-2 rounded border border-danger/40 bg-danger/10 px-2 py-1.5 text-[11px] text-danger">
                {model.replica.sqlStopped > 0 ? 'SQL thread' : 'I/O thread'} not running
                {model.replica.stoppedAt ? ' from ' + fmtDateTime(model.replica.stoppedAt * 1000) : ''}
                {model.replica.sqlErrno ? ' · error ' + model.replica.sqlErrno : model.replica.ioErrno ? ' · error ' + model.replica.ioErrno : ''}
                {(model.replica.sqlError || model.replica.ioError) && <div className="mt-1 font-mono text-fg">{model.replica.sqlError || model.replica.ioError}</div>}
              </div>
            )}
            {has('replicationLag')
              ? <TimeChart points={model.series.replicationLag.points} unit="s" lines={[cl('seconds', 'lag', 6)]} />
              : <div className="py-4 text-center text-xs text-muted">No lag figure: the server reported it as NULL throughout.</div>}
          </ChartCard>
        )}
        {has('galera') && (
          <ChartCard advisor={adv('galera')} title="Galera flow control & recv queue" subtitle="PXC cluster replication health" span>
            <div className="grid grid-cols-2 gap-2">
              <TimeChart points={model.series.galera.points} unit="%" lines={[cl('flowControlPausedPct', 'flow-control paused %', 6)]} height={148} />
              <TimeChart points={model.series.galera.points} lines={[cl('recvQueue', 'recv queue', 0), cl('certDepsDistance', 'cert deps dist', 4)]} height={148} />
            </div>
          </ChartCard>
        )}
        {has('semiSync') && (
          <ChartCard advisor={adv('semiSync')} title="Semi-synchronous replication" subtitle="commits acknowledged by a replica, and commits that were not /s">
            <TimeChart points={model.series.semiSync.points} unit="/s" lines={[cl('acked', 'acknowledged', 1), cl('notAcked', 'not acknowledged', 5)]} />
          </ChartCard>
        )}
        {has('threadPool') && (
          <ChartCard advisor={adv('threadPool')} title="Thread pool" subtitle="worker threads, idle ones and requests waiting in the pool's queue; µs a request of that second waited to start">
            <div className="grid grid-cols-2 gap-2">
              <TimeChart points={model.series.threadPool.points} lines={[cl('threads', 'threads', 0), cl('idle', 'idle', 1), cl('waiting', 'waiting in queue', 5)]} height={148} />
              <TimeChart points={model.series.threadPool.points} unit="µs" lines={[cl('queueWaitUs', 'queue wait', 4)]} height={148} skipMissing />
            </div>
          </ChartCard>
        )}
        {has('xProtocol') && (
          <ChartCard title="X Protocol" subtitle="statements and sessions arriving over the X Protocol /s; they are already counted in Questions and Connections">
            <TimeChart points={model.series.xProtocol.points} unit="/s" lines={[cl('sql', 'SQL statements', 0), cl('crud', 'CRUD operations', 4), cl('sessions', 'sessions accepted', 2)]} />
          </ChartCard>
        )}
        {has('queryCache') && (
          <ChartCard advisor={adv('queryCache')} title="Query cache" subtitle="SELECTs answered from the cache, results stored, and results thrown out to make room /s">
            <TimeChart points={model.series.queryCache.points} unit="/s" lines={[cl('hits', 'hits', 1), cl('inserts', 'stored', 0), cl('prunes', 'thrown out for room', 5), cl('notCached', 'not cached', 6)]} />
          </ChartCard>
        )}
        {has('myRocks') && (
          <ChartCard advisor={adv('myRocks')} title="MyRocks" subtitle="rows changed in MyRocks tables /s (Innodb_rows_* do not count them) and log syncs; ms writers were held by a write stall in each second, summed over the writers">
            <div className="grid grid-cols-2 gap-2">
              <TimeChart points={model.series.myRocks.points} unit="/s" lines={[cl('inserted', 'inserted', 1), cl('updated', 'updated', 4), cl('deleted', 'deleted', 5), cl('walSyncs', 'log syncs', 6)]} height={148} />
              <TimeChart points={model.series.myRocks.points} unit="ms" lines={[cl('stallMs', 'writers held', 5)]} height={148} />
            </div>
          </ChartCard>
        )}
        {has('auditLog') && (
          <ChartCard title="Audit log" subtitle="audit events generated and written /s (Audit Log Filter component)">
            <TimeChart points={model.series.auditLog.points} unit="/s" lines={[cl('events', 'generated', 0), cl('written', 'written', 1), cl('filtered', 'filtered out', 6)]} />
          </ChartCard>
        )}
        {has('groupRepl') && (
          <ChartCard advisor={adv('groupReplication')} title="Group Replication timings" subtitle="ms for a round of consensus, and for a transaction sent from here to reach a majority">
            <TimeChart points={model.series.groupRepl.points} unit="ms" lines={[cl('consensusMs', 'consensus round', 0), cl('deliveryMs', 'delivery to a majority', 4)]} skipMissing />
          </ChartCard>
        )}
        {has('galeraConflicts') && (
          <ChartCard advisor={adv('galeraConflicts')} title="Galera conflicts" subtitle="this member's transactions that lost to the cluster, per second">
            <TimeChart points={model.series.galeraConflicts.points} lines={[cl('certFailures', 'certification failures', 5), cl('bfAborts', 'brute-force aborts', 2)]} />
          </ChartCard>
        )}
        {has('galeraWriteSets') && (
          <ChartCard title="Galera write-sets" subtitle="bytes replicated from here and received from the others /s · a spike is one large transaction">
            <TimeChart points={model.series.galeraWriteSets.points} unit="B/s" lines={[cl('replicatedBytes', 'originated here', 0), cl('receivedBytes', 'received', 4)]} />
          </ChartCard>
        )}
        {has('galeraReach') && (
          <ChartCard title="gcache reach" subtitle="write-sets of history this member can still give a joiner by IST · a fall means older members need a full SST">
            <TimeChart points={model.series.galeraReach.points} lines={[cl('writeSets', 'write-sets cached', 3)]} />
          </ChartCard>
        )}
        {has('galeraShare') && (
          <ChartCard title="Who writes" subtitle="commits by clients of this member against the whole cluster's /s">
            <TimeChart points={model.series.galeraShare.points} unit="/s" lines={[cl('cluster', 'cluster', 1), cl('local', 'this member', 0)]} />
          </ChartCard>
        )}
        {has('galeraLatency') && (
          <ChartCard title="Group communication latency" subtitle="ms between members (wsrep_evs_repl_latency) · a jump in the maximum is the network stalling">
            <TimeChart points={model.series.galeraLatency.points} unit="ms" lines={[cl('avgMs', 'average', 0), cl('maxMs', 'maximum', 5)]} />
          </ChartCard>
        )}
        {has('rowLockWaits') && (
          <ChartCard advisor={adv('rowLockWaits')} title="InnoDB row-lock waits" subtitle="lock contention (deadlock precursor) /s">
            <TimeChart points={model.series.rowLockWaits.points} unit="/s" lines={[cl('perSec', 'lock waits', 5)]} />
          </ChartCard>
        )}
        {has('threads') && (
          <ChartCard advisor={adv('threads')} title="Threads" subtitle="running vs connected">
            <TimeChart points={model.series.threads.points} lines={[cl('running', 'running', 0), cl('connected', 'connected', 1)]} />
          </ChartCard>
        )}
        {has('qps') && <QpsChart model={model} advisor={adv('qps')} />}
        {has('innodbRowOps') && (
          <ChartCard advisor={adv('innodbRowOps')} title="InnoDB row operations" subtitle="/s">
            <TimeChart points={model.series.innodbRowOps.points} unit="/s"
              lines={[cl('read', 'read', 0), cl('inserted', 'inserted', 3), cl('updated', 'updated', 2), cl('deleted', 'deleted', 6)]} />
          </ChartCard>
        )}
        {has('tmpDiskTables') && (
          <ChartCard advisor={adv('tmpDiskTables')} title="Temp tables on disk" subtitle="Created_tmp_disk_tables /s">
            <TimeChart points={model.series.tmpDiskTables.points} unit="/s"
              lines={(model.series.tmpDiskTables.metrics || []).includes('net') ? [cl('perSec', 'counted', 2), cl('net', "less the capture's own", 0)] : [cl('perSec', 'tmp disk tables', 2)]} />
          </ChartCard>
        )}
        {has('slowQueries') && (
          <ChartCard advisor={adv('slowQueries')} title="Slow queries" subtitle="/s">
            <TimeChart points={model.series.slowQueries.points} unit="/s" lines={[cl('perSec', 'slow queries', 7)]} />
          </ChartCard>
        )}
        {has('abortedConns') && (
          <ChartCard advisor={adv('abortedConns')} title="Aborted connections" subtitle="/s">
            <TimeChart points={model.series.abortedConns.points} unit="/s" lines={[cl('clients', 'clients', 6), cl('connects', 'connects', 7)]} />
          </ChartCard>
        )}
        {has('threadStates') && (
          <ChartCard title="Thread states" subtitle="what threads were doing (from processlist)" span>
            <StackedStatesChart series={model.series.threadStates} />
          </ChartCard>
        )}
      </div>

      {/* Which statements did the work. The counters above name a symptom —
          "126k rows/s scanned" — and this is the only thing in the archive that
          can say by what. */}
      {has('digests') && (
        <DigestCard digests={model.digests} window={model.digestsWindow} open={opens} />
      )}
      {has('processlist') && (
        <Card title="MySQL processlist" subtitle="consolidated per thread + query — a query recurring across captures is one row (Time = longest observed, Seen = captures). Click a column to sort.">
          <div className="p-3"><SortableTable columns={PL_COLS} open={opens} rows={model.processlist} initial={{ key: 'time', dir: 'desc' }} /></div>
        </Card>
      )}
      {/* Lock waits come first: a transaction blocking others is an outage in
          progress, while the transaction table below it is a list of what was
          open. This card only appears when a wait was actually caught — the
          query behind it inner-joins data_lock_waits, so a long transaction
          blocking nobody is absent here and shows up below instead. */}
      {has('lockWaits') && (
        <Card title="Lock waits — who is blocking whom"
          subtitle="from pt-stalk's INFORMATION_SCHEMA.INNODB_TRX join, consolidated per blocking thread (worst value seen). “Idle in trx” is seconds the blocker sat idle inside its transaction — the “idle in transaction” signal. Click a column to sort.">
          <div className="p-3"><SortableTable columns={LOCKWAIT_COLS} open={opens} rows={model.lockWaits} initial={{ key: 'waitSeconds', dir: 'desc' }} /></div>
          <Advisor a={adv('innodbTrx')} />
        </Card>
      )}
      {/* DDL blocking. Nothing else on this page can show it: a metadata lock is
          held by any statement that touched the table, so an uncommitted SELECT
          freezes an ALTER, and the pending exclusive lock then freezes every
          reader behind it — with InnoDB idle and every other chart healthy. */}
      {has('metadataLocks') && (
        <Card title="Metadata locks — DDL blocking"
          subtitle="from performance_schema.metadata_locks. Only objects something is waiting on are shown; PENDING rows are the waiters, GRANTED rows are who they are waiting for.">
          <div className="p-3"><SortableTable columns={MDL_COLS} rows={model.metadataLocks} initial={{ key: 'status', dir: 'asc' }} /></div>
          <Advisor a={adv('metadataLocks')} />
        </Card>
      )}
      {/* The two panels that can see a bad network. Everything else on this page
          is the database's own view, and §242 showed that view goes quiet when
          the link degrades — flow control stays at zero while the cluster
          crawls. Retransmits and the error log are what fill that in. */}
      {has('tcp') && (
        <Card title="TCP retransmits" subtitle="from netstat -s, differenced across the capture. Packet loss as the kernel counted it, rather than inferred from database behaviour.">
          <div className="p-3">
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              <Stat label="Retransmitted" value={`${model.tcp.retransmitPct}%`} />
              <Stat label="Segments sent" value={model.tcp.segmentsSent} />
              <Stat label="Fast retransmits" value={model.tcp.fastRetransmits} />
              <Stat label="Resets received" value={model.tcp.resetsReceived} />
            </div>
          </div>
          <Advisor a={adv('tcp')} />
        </Card>
      )}
      {has('errorLog') && (
        <Card title="Error log — notable lines" subtitle="filtered to crashes, cluster membership changes, state transfers, errors and aborted connections. Repeats are collapsed. Click a column to sort.">
          <div className="p-3"><SortableTable columns={ERRLOG_COLS} rows={model.errorLog} initial={{ key: 'time', dir: 'desc' }} /></div>
          <Advisor a={adv('errorLog')} />
        </Card>
      )}
      {/* The census, when the capture has it: every open transaction with a real
          start time, so an age larger than the capture reads correctly. The
          InnoDB-status table below is the fallback for captures without it. */}
      {has('trxCensus') && (
        <Card title="Open transactions"
          subtitle="from pt-stalk's unfiltered INFORMATION_SCHEMA.INNODB_TRX dump, consolidated per transaction. Age is measured from the transaction's own start time, so it is not capped by the capture window. Click a column to sort.">
          <div className="p-3"><SortableTable columns={TRXCENSUS_COLS} open={opens} rows={model.trxCensus} initial={{ key: 'ageSec', dir: 'desc' }} /></div>
          {!has('lockWaits') && <Advisor a={adv('innodbTrx')} />}
        </Card>
      )}
      {has('innodbTrx') && !has('trxCensus') && (
        <Card title="InnoDB transactions per session" subtitle="from SHOW ENGINE INNODB STATUS, consolidated per session (Active = longest observed). Sessions holding no transaction are omitted. Click a column to sort.">
          <div className="p-3"><SortableTable columns={TRX_COLS} open={opens} rows={model.innodbTrx} initial={{ key: 'active', dir: 'desc' }} /></div>
          {!has('lockWaits') && <Advisor a={adv('innodbTrx')} />}
        </Card>
      )}
      {model.netQueues && model.netQueues.length > 0 && (
        <Card title="Sockets with sustained send/receive backlog" subtitle="non-zero Recv-Q / Send-Q across multiple captures (possible network/consumer stalls). Click a column to sort.">
          <div className="p-3"><SortableTable columns={NETQ_COLS} rows={model.netQueues} initial={{ key: 'maxSend', dir: 'desc' }} /></div>
        </Card>
      )}
      {model.deadlock?.detected && (
        <Card title="Latest detected deadlock" subtitle={deadlockWhen(model.deadlock)}>
          <pre className="max-h-72 overflow-auto whitespace-pre-wrap p-3 font-mono text-[11px] text-fg">{model.deadlock.text}</pre>
          <div className="px-3 pb-3"><StatementsHere {...opens} text={model.deadlock.text} title="Its statements" /></div>
        </Card>
      )}
      </>)}
      <div ref={filesRef}><StalkFiles source={source} readSet={readSet} open={fileOpen} onOpen={setFileOpen} /></div>
    </div>
    </ChartMarks.Provider>
    </OpenStatus.Provider>
    </OpenFile.Provider>
  )
}

// CaptureBar says what the capture is before anything is read from it: how it was
// taken (sampled on demand or triggered, and on what), the window and how many samples
// it holds, the server's role, and the things that change how every number below must be
// read — a restart or a gap inside the window, a server still warming up, collectors that
// failed, and how much of the load is the capture's own.
function CaptureBar({ cap }) {
  const [open, setOpen] = useState(false)
  if (!cap) return null
  const samples = (cap.iterations || []).reduce((n, it) => n + (it.samples || 0), 0)
  const secs = cap.from && cap.to ? cap.to - cap.from : 0
  const trig = cap.trigger
  const how = cap.mode === 'triggered' && trig
    ? `triggered on ${trig.variable || trig.function || '?'} > ${trig.threshold || '?'}${trig.value ? ' (was ' + trig.value + ')' : ''}`
    : 'sampled on demand (no trigger)'
  const chips = []
  if ((cap.restarts || []).length) chips.push({ level: 'crit', text: `server restarted ${cap.restarts.length === 1 ? 'once' : cap.restarts.length + ' times'} inside the window` })
  if ((cap.gaps || []).length) chips.push({ level: 'warn', text: `${cap.gaps.length} gap${cap.gaps.length > 1 ? 's' : ''} in sampling` })
  if (cap.statusEnded) chips.push({ level: 'crit', text: `status samples stop at ${fmtDateTime(cap.statusEnded * 1000)}, before the capture was due to end — the server stopped answering` })
  if ((cap.stalls || []).length) chips.push({ level: 'warn', text: `${cap.stalls.length} stalled sample${cap.stalls.length > 1 ? 's' : ''}` })
  // The status counters were set back to zero inside the window: every per-second figure
  // skips the two samples around it, and totals since start-up no longer are.
  for (const r of cap.resets || []) chips.push({ level: 'warn', text: `status counters were reset at ${fmtDateTime(r.to * 1000)} (FLUSH STATUS) — no rate is taken across it` })
  const st = cap.status
  const mb = cap.membership
  if (mb?.leftAt) chips.push({ level: 'crit', text: `this member left its cluster during the capture, with seqno ${mb.leftSeq} committed` })
  for (const d of mb?.donor || []) chips.push({ level: d.kind === 'SST' ? 'warn' : 'info', text: d.kind === 'SST' ? `donor of an SST${d.method === 'clone' ? ' by clone' : ''} (a full copy to a joining member) for ${d.secs} s` : `donor of an IST to a joining member (${d.secs} s)` })
  if (mb?.istFrom) chips.push({ level: 'info', text: `sampled while receiving an IST: write-sets ${mb.istFrom} to ${mb.istTo}` })
  if (st?.overlap) chips.push({ level: 'info', text: `two iterations overlap: ${st.overlap} sample${st.overlap > 1 ? 's' : ''} covering seconds already sampled ${st.overlap > 1 ? 'were' : 'was'} left out` })
  if (st?.surpriseN) chips.push({ level: 'warn', text: `${st.surpriseN} time${st.surpriseN > 1 ? 's' : ''} a counter went backwards with no restart or reset` })
  const states = cap.states
  if ((states?.psLost || []).length) chips.push({ level: 'warn', text: `performance_schema dropped data (${states.psLost.length} instrument${states.psLost.length > 1 ? 's' : ''}) — the statement and lock tables below are incomplete` })
  if (cap.otherPolling >= 0.2) chips.push({ level: 'info', text: `something else is polling the server: ~${cap.otherPolling} status or process-list statements a second beyond this capture's own` })
  if (st?.unknownN) chips.push({ level: 'info', text: st.unknownN >= 100 || cap.fork
    ? `${cap.fork ? cap.fork + ': ' : ''}${st.unknownN} status variables are not in the catalogue, which is MySQL's, Percona Server's and PXC's. They are kept and can be read in the Status tab; no rule judges them, and rules written for MySQL read only what the two share`
    : `${st.unknownN} status variable${st.unknownN > 1 ? 's' : ''} not in the catalogue` })
  if (cap.warmup) chips.push({ level: 'warn', text: 'server still warming up — cache and rate findings are held back' })
  if (cap.archiveCut) chips.push({ level: 'crit', text: 'archive ends early (' + cap.archiveCut + ') — files after the cut are missing' })
  if ((cap.clipped || []).length) chips.push({ level: 'warn', text: 'read in part: ' + cap.clipped.join(', ') })
  if ((cap.collectorErrors || []).length) chips.push({ level: 'info', text: `${cap.collectorErrors.length} collector error${cap.collectorErrors.length > 1 ? 's' : ''}` })
  const tone = { crit: 'border-danger/40 bg-danger/10 text-danger', warn: 'border-warning/40 bg-warning/10 text-warning', info: 'border-border bg-surface2 text-muted' }
  return (
    <Card title="This capture" subtitle="How it was taken, and what changes how the numbers below should be read">
      <div className="space-y-2 p-3 text-xs">
        <div className="flex flex-wrap gap-x-5 gap-y-1 text-muted">
          <span>Mode: <span className="text-fg">{how}</span></span>
          {secs > 0 && <span>Window: <span className="text-fg">{fmtDateTime(cap.from * 1000)} · {secs}s · {samples} samples</span></span>}
          {cap.role && <span title={cap.roleWhy || ''}>Role: <span className="text-fg">{cap.role}{cap.galeraState ? ' (' + cap.galeraState + ')' : ''}</span></span>}
          {cap.uptimeAtStart > 0 && <span>Uptime at start: <span className="text-fg">{fmtUptime(cap.uptimeAtStart)}</span></span>}
          {cap.cpus > 0 && <span>CPUs seen: <span className="text-fg">{cap.cpus}</span></span>}
          {cap.ownQps > 0 && <span title={cap.ownHow || ''}>Capture's own load: <span className="text-fg">~{Math.round(cap.ownQps)} queries/s</span></span>}
          {st && <span title={`${humanBytes(st.bytes || 0)} of status text. ${st.text || 0} variables hold text, ${st.constant || 0} held one number throughout.`}>Status file: <span className="text-fg">{st.variables} variables × {st.samples} samples</span></span>}
        </div>
        {chips.length > 0 && (
          <div className="flex flex-wrap gap-1.5">
            {chips.map((c, i) => <span key={i} className={`rounded border px-2 py-0.5 ${tone[c.level]}`}>{c.text}</span>)}
          </div>
        )}
        <button type="button" className="text-[11px] text-muted underline decoration-dotted" onClick={() => setOpen(!open)}>
          {open ? 'Hide' : 'Show'} files, collector errors and status-file notes
        </button>
        {open && (
          <div className="space-y-1.5 text-[11px] text-muted">
            <div>Read ({(cap.filesRead || []).length}): <span className="font-mono text-fg">{(cap.filesRead || []).join(', ')}</span></div>
            <div>Collected but not read yet ({(cap.filesUnread || []).length}): <span className="font-mono">{(cap.filesUnread || []).join(', ') || '—'}</span></div>
            {(cap.collectorErrors || []).length > 0 && (
              <pre className="max-h-40 overflow-auto whitespace-pre-wrap rounded bg-surface2 p-2 font-mono">{cap.collectorErrors.join('\n')}</pre>
            )}
            {(states?.psLost || []).length > 0 && <div>performance_schema lost: <span className="font-mono text-fg">{states.psLost.join(', ')}</span></div>}
            {states?.poolLoadDone && <div>Buffer pool load completed at <span className="text-fg">{states.poolLoadDone}</span> (server time)</div>}
            {states?.certNotAfter && <div>Server certificate ends <span className="text-fg">{fmtDateTime(states.certNotAfter)}</span>{states.certDays !== undefined ? ` (${states.certDays} days from the capture)` : ''}</div>}
            {(cap.resets || []).map((r, i) => <div key={'r' + i}>Counters reset at {fmtDateTime(r.to * 1000)}: <span className="text-fg">{r.note}</span></div>)}
            {st?.unknownN > 0 && (
              <div>Status variables not in the catalogue ({st.unknownN}; kept, classified from their samples, judged by no rule): <span className="font-mono text-fg">{(st.unknown || []).join(', ')}{st.unknownN > (st.unknown || []).length ? ', …' : ''}</span></div>
            )}
            {st?.surpriseN > 0 && (
              <div>Counters that went backwards ({st.surpriseN}):
                <pre className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap rounded bg-surface2 p-2 font-mono">{(st.surprises || []).map((x) => `sample ${x.sample} · ${fmtDateTime(x.t * 1000)} · ${x.var} (${x.class}) ${x.from} → ${x.to}`).join('\n')}{st.surpriseN > (st.surprises || []).length ? '\n…' : ''}</pre>
              </div>
            )}
          </div>
        )}
      </div>
    </Card>
  )
}

// EventsCard lists what was done to the server and what it did, in the second it happened:
// marker statements (ALTER, FLUSH, KILL, backup locks), state changes, rotations, refusals.
// They come from the status file alone, so they are there even when no log is. The same
// moments are ruled on every chart below.
const fmtClock = (t) => fmtTime(t * 1000)
const EVENT_KIND = { size: 'transaction', replication: 'replication', marker: 'statement', galera: 'Galera', binlog: 'binary log', tables: 'tables', connections: 'connections', engine: 'MyRocks', errorlog: 'error log', innodb: 'InnoDB', state: 'state', clock: 'server' }
function EventsCard({ events, dropped, errorLane }) {
  const [all, setAll] = useState(false)
  if (!(events || []).length) return null
  const tone = { crit: 'text-danger', warn: 'text-warning' }
  const shown = all ? events : events.slice(0, 12)
  return (
    <Card title="Events" subtitle={`${events.length}${dropped ? '+' : ''} ${events.length === 1 && !dropped ? 'thing' : 'things'} that happened during the capture, from the status counters — marked on the charts below`}>
      <div className="p-3 text-xs">
        <table className="w-full">
          <tbody>
            {shown.map((e, i) => (
              <tr key={i} className="border-t border-border/50 align-top first:border-t-0">
                <td className="whitespace-nowrap py-1 pr-3 font-mono text-muted">{fmtClock(e.t)}{e.to && e.to !== e.t ? '–' + fmtClock(e.to) : ''}</td>
                <td className="whitespace-nowrap py-1 pr-3 text-muted">{EVENT_KIND[e.kind] || e.kind}</td>
                <td className="py-1">
                  <span className={`font-medium ${tone[e.level] || 'text-fg'}`}>{e.title}</span>
                  {e.detail && <span className="text-muted"> — {e.detail}</span>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {events.length > 12 && (
          <button type="button" className="mt-2 text-[11px] text-muted underline decoration-dotted" onClick={() => setAll(!all)}>
            {all ? 'Show the first 12' : `Show all ${events.length}`}
          </button>
        )}
        {errorLane && (
          <div className="mt-3">
            <div className="mb-1 text-[11px] text-muted">Error-log events per second (Error_log_buffered_events): what the log wrote, whether or not the log is in the archive</div>
            <TimeChart points={errorLane.points} unit="/s" height={90} lines={[cl('perSec', 'log events', 5)]} />
          </div>
        )}
      </div>
    </Card>
  )
}

// WhyNot lists the findings a gate set aside: what the rule would have said, which gate
// held it, and the number that failed the gate. A reader who expected a warning can see it
// was considered, rather than wondering whether it was checked at all.
const GATE_LABEL = { coverage: 'too few samples', activity: 'too little activity', role: 'not this server\'s role', 'warm-up': 'server warming up', window: 'outside the capture', persistence: 'did not last', 'own-load': 'the capture\'s own load' }
function WhyNot({ held }) {
  const [open, setOpen] = useState(false)
  if (!held || held.length === 0) return null
  return (
    <Card title="Why not?" subtitle={`${held.length} finding${held.length > 1 ? 's' : ''} held back by a gate`}>
      <div className="p-3 text-xs">
        <button type="button" className="text-[11px] text-muted underline decoration-dotted" onClick={() => setOpen(!open)}>{open ? 'Hide' : 'Show'} them</button>
        {open && (
          <ul className="mt-2 space-y-1.5">
            {held.map((h, i) => (
              <li key={i} className="flex flex-wrap items-baseline gap-x-2">
                <VerdictMark level={h.would} />
                <span className="font-semibold text-fg">{h.id}</span>
                {h.headline && <span className="text-muted">{h.headline}</span>}
                <span className="rounded border border-border bg-surface2 px-1.5 text-[11px] text-muted">{GATE_LABEL[h.gate] || h.gate}</span>
                <span className="text-muted">{h.reason}</span>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Card>
  )
}

function fmtUptime(s) {
  if (s < 120) return Math.round(s) + 's'
  if (s < 7200) return Math.round(s / 60) + ' min'
  if (s < 172800) return (s / 3600).toFixed(1) + ' h'
  return Math.round(s / 86400) + ' days'
}

// cl builds a chart line spec: value key, legend label, palette slot.
// The digest table, windowed to the capture when the capture took a start snapshot.
// The capture's own statements (SHOW GLOBAL STATUS and the performance_schema reads it
// runs every second) sit at the top of a quiet server's table; they are hidden by default
// so the first row is something the application ran.
function DigestCard({ digests, window, open }) {
  const [showOwn, setShowOwn] = useState(false)
  const own = digests.filter((d) => d.own).length
  const rows = (showOwn ? digests : digests.filter((d) => !d.own)).map((d) => ({ ...d, digestFull: d.digest, digest: (d.partial ? '† ' : '') + d.digest }))
  const sub = window === 'capture'
    ? 'performance_schema digest summary, during the capture only (end snapshot minus start snapshot). † = not in the start snapshot\'s top 30, so its numbers may include work from before the capture.'
    : 'performance_schema digest summary, cumulative since the server started — this capture has no start snapshot, so a statement here may be expensive from long before it.'
  return (
    <Card title="Statements by rows examined" subtitle={sub + ' Click a column to sort.'}>
      <div className="p-3">
        {own > 0 && (
          <label className="mb-2 flex items-center gap-1.5 text-[11px] text-muted">
            <input type="checkbox" checked={showOwn} onChange={(e) => setShowOwn(e.target.checked)} />
            show the capture's own {own} statement{own > 1 ? 's' : ''}
          </label>
        )}
        {rows.length > 0
          ? <SortableTable columns={DIGEST_COLS} open={open} rows={rows} initial={{ key: 'rowsExamined', dir: 'desc' }} />
          : <div className="py-4 text-center text-xs text-muted">Nothing but the capture's own statements ran during the window.</div>}
      </div>
    </Card>
  )
}

function deadlockWhen(d) {
  if (d.at) {
    const at = fmtDateTime(d.at)
    if (d.ageSec > 120) return `${at} — about ${Math.round(d.ageSec / 60)} min before this capture; it is history, not something the capture saw`
    return at
  }
  return d.when ? 'as reported at ' + fmtDateTime(d.when) : ''
}

function cl(key, label, color) { return { key, label, color } }

// QpsChart is the statement mix. pt-stalk's own collectors are statements too (about 70 a
// second, counted in each sample from the collectors' own counters), so the chart opens on
// the figures with those taken off and says so; "As counted" shows the raw counters.
function QpsChart({ model, advisor }) {
  const s = model.series.qps
  const hasNet = (s.metrics || []).includes('questionsNet')
  const [raw, setRaw] = useState(false)
  const net = hasNet && !raw
  const own = model.capture?.ownQps
  const otherWrites = (s.points || []).some((p) => (p.v?.writeOther || 0) > 0)
  const lines = [
    net ? cl('questionsNet', 'questions', 0) : cl('questions', 'questions', 0),
    net ? cl('selectNet', 'select', 1) : cl('select', 'select', 1),
    cl('insert', 'insert', 3), cl('update', 'update', 2), cl('delete', 'delete', 6),
    ...(otherWrites ? [cl('writeOther', 'other writes', 4)] : []),
  ]
  return (
    <ChartCard advisor={advisor} title="Query throughput"
      subtitle={net ? `questions + statement mix /s · less the capture's own${own ? ' (~' + Math.round(own) + '/s)' : ''}` : 'questions + statement mix /s · as counted, the capture\'s own included'}>
      {hasNet && (
        <div className="mb-1 flex justify-end gap-1 text-[11px]">
          <button type="button" onClick={() => setRaw(false)} className={`rounded border px-1.5 py-0.5 ${net ? 'border-primary/60 text-fg' : 'border-border text-muted'}`}>Less the capture</button>
          <button type="button" onClick={() => setRaw(true)} className={`rounded border px-1.5 py-0.5 ${!net ? 'border-primary/60 text-fg' : 'border-border text-muted'}`}>As counted</button>
        </div>
      )}
      <TimeChart points={s.points} unit="/s" lines={lines} />
    </ChartCard>
  )
}

// SectionHead is a full-width group heading inside the chart grid.
function SectionHead({ children }) {
  return <div className="lg:col-span-2 pt-1"><h2 className="text-sm font-semibold text-fg">{children}</h2></div>
}

// SortableTable renders rows (array of string maps) with click-to-sort columns.
// columns: [{ key, label, numeric?, mono?, muted?, wide? }].
// open is where the statements of the columns marked stmt came from; each then opens in the
// Database Explorer, whole when the table shortened it (vsWhole in app/stalksummary.go).
export function SortableTable({ columns, rows, initial, open }) {
  const [sortKey, setSortKey] = useState(initial?.key || columns[0].key)
  const [dir, setDir] = useState(initial?.dir || 'asc')
  const col = columns.find((c) => c.key === sortKey) || columns[0]
  const sorted = [...rows].sort((a, b) => {
    if (col.numeric) return (dir === 'asc' ? 1 : -1) * ((parseFloat(a[sortKey]) || 0) - (parseFloat(b[sortKey]) || 0))
    return (dir === 'asc' ? 1 : -1) * String(a[sortKey] || '').localeCompare(String(b[sortKey] || ''))
  })
  const toggle = (k) => { if (k === sortKey) setDir((d) => (d === 'asc' ? 'desc' : 'asc')); else { setSortKey(k); setDir(k === sortKey ? dir : 'asc') } }
  return (
    <div className="max-h-96 overflow-auto rounded-lg border">
      <table className="w-full text-xs">
        <thead className="sticky top-0 z-10 bg-surface2">
          <tr className="text-left">
            {columns.map((c) => (
              <th key={c.key} onClick={() => toggle(c.key)}
                className="cursor-pointer select-none whitespace-nowrap px-2 py-1.5 font-medium text-muted hover:text-fg">
                {c.label}{sortKey === c.key ? (dir === 'asc' ? ' ▲' : ' ▼') : ''}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {sorted.map((r, i) => (
            <tr key={i} className="border-t align-top">
              {columns.map((c) => (
                <td key={c.key} className={`px-2 py-1 ${c.mono ? 'font-mono' : ''} ${c.wide ? 'min-w-[16rem] break-all text-[11px]' : 'whitespace-nowrap'} ${c.muted ? 'text-muted' : 'text-fg'}`}>
                  {r[c.key] === '' ? '—' : r[c.key]}
                  {open && c.stmt && r[c.key] && <> <OpenInExplorer {...open} className="font-sans" text={r[`${c.key}Full`] || r[c.key]} database={r.db || r.schema} title={r.id || r.thread ? `Session ${r.id || r.thread}` : 'Statement'} /></>}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}

const DIGEST_COLS = [
  { key: 'schema', label: 'Schema', muted: true },
  { key: 'count', label: 'Execs', numeric: true, mono: true },
  { key: 'rowsExamined', label: 'Rows examined', numeric: true, mono: true },
  { key: 'rowsSent', label: 'Rows sent', numeric: true, mono: true },
  { key: 'noIndexUsed', label: 'No index', numeric: true, mono: true },
  { key: 'totalSec', label: 'Total (s)', numeric: true, mono: true },
  { key: 'avgMs', label: 'Avg (ms)', numeric: true, mono: true },
  { key: 'digest', label: 'Statement', mono: true, wide: true, stmt: true },
]

const PL_COLS = [
  { key: 'id', label: 'Id', numeric: true, mono: true },
  { key: 'user', label: 'User', muted: true },
  { key: 'db', label: 'DB', muted: true },
  { key: 'command', label: 'Command', muted: true },
  { key: 'state', label: 'State', muted: true },
  { key: 'time', label: 'Time (s)', numeric: true, mono: true },
  { key: 'seen', label: 'Seen', numeric: true, mono: true },
  { key: 'info', label: 'Query', mono: true, wide: true, stmt: true },
]
const TRX_COLS = [
  { key: 'thread', label: 'Thread', numeric: true, mono: true },
  { key: 'trx', label: 'Trx id', mono: true, muted: true },
  { key: 'status', label: 'Status', muted: true },
  { key: 'active', label: 'Active (s)', numeric: true, mono: true },
  { key: 'rowLocks', label: 'Row locks', numeric: true, mono: true },
  { key: 'lockWait', label: 'Lock wait', muted: true },
  { key: 'seen', label: 'Seen', numeric: true, mono: true },
  { key: 'query', label: 'Query', mono: true, wide: true, stmt: true },
]
const MDL_COLS = [
  { key: 'status', label: 'Status' },
  { key: 'thread', label: 'Thread', numeric: true, mono: true },
  { key: 'object', label: 'Object', mono: true },
  { key: 'lockType', label: 'Lock type', mono: true },
  { key: 'duration', label: 'Duration', muted: true },
  { key: 'seen', label: 'Seen', numeric: true, mono: true, muted: true },
]
const ERRLOG_COLS = [
  { key: 'time', label: 'Time', mono: true, muted: true },
  { key: 'category', label: 'Category' },
  { key: 'severity', label: 'Severity', muted: true },
  { key: 'when', label: 'When', muted: true },
  { key: 'message', label: 'Message', mono: true, wide: true },
]
const TRXCENSUS_COLS = [
  { key: 'thread', label: 'Thread', numeric: true, mono: true },
  { key: 'state', label: 'State' },
  { key: 'ageSec', label: 'Age (s)', numeric: true, mono: true },
  { key: 'startedAt', label: 'Started', mono: true, muted: true },
  { key: 'rowsLocked', label: 'Rows locked', numeric: true, mono: true },
  { key: 'rowsModified', label: 'Rows modified', numeric: true, mono: true },
  { key: 'isolation', label: 'Isolation', muted: true },
  { key: 'waited', label: 'Waited', muted: true },
  { key: 'query', label: 'Query', mono: true, wide: true, stmt: true },
]
const LOCKWAIT_COLS = [
  { key: 'blockingThread', label: 'Blocker', numeric: true, mono: true },
  { key: 'waiters', label: 'Waiters', numeric: true, mono: true },
  { key: 'waitSeconds', label: 'Waited (s)', numeric: true, mono: true },
  { key: 'idleInTrx', label: 'Idle in trx (s)', numeric: true, mono: true },
  { key: 'table', label: 'Table', mono: true },
  { key: 'blockingQuery', label: 'Blocking query', mono: true, wide: true, stmt: true },
  { key: 'waitingQuery', label: 'Waiting query', mono: true, wide: true, muted: true, stmt: true },
  { key: 'seen', label: 'Seen', numeric: true, mono: true, muted: true },
]
const NETQ_COLS = [
  { key: 'local', label: 'Local', mono: true },
  { key: 'foreign', label: 'Foreign', mono: true, muted: true },
  { key: 'state', label: 'State', muted: true },
  { key: 'prog', label: 'Program', muted: true },
  { key: 'maxRecv', label: 'max Recv-Q', numeric: true, mono: true },
  { key: 'maxSend', label: 'max Send-Q', numeric: true, mono: true },
  { key: 'hits', label: 'Seen', numeric: true, mono: true },
]

function humanBytes(v) {
  if (v < 1024) return v.toFixed(0) + ' B'
  const u = ['KB', 'MB', 'GB', 'TB']; let n = v, i = -1
  do { n /= 1024; i++ } while (n >= 1024 && i < u.length - 1)
  return n.toFixed(1) + ' ' + u[i]
}
// Stat is the plain label/value tile, for figures that are already formatted
// and carry no threshold of their own — the verdict beneath the card is what
// says whether the number is bad.
function Stat({ label, value }) {
  return (
    <div className="rounded-lg border bg-surface2 px-3 py-2">
      <div className="text-[11px] text-muted">{label}</div>
      <div className="font-mono text-sm font-semibold text-fg">{value}</div>
    </div>
  )
}

function StatTile({ tile, value }) {
  const tone = value >= tile.crit ? 'text-danger' : value >= tile.warn ? 'text-warning' : 'text-fg'
  let disp
  if (tile.bytes) disp = humanBytes(value)
  else if (value >= 1000) disp = Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 }).format(value) + tile.unit
  else disp = (Math.round(value * 10) / 10) + tile.unit
  return (
    <div className="rounded-lg border bg-surface2 px-3 py-2">
      <div className="text-[11px] text-muted">{tile.label}</div>
      <div className={`text-sm font-semibold ${tone}`}>{disp}</div>
    </div>
  )
}

// ChartCard takes an optional advisor — the per-chart explanation of what the
// graph above it measures, what this capture's numbers say, and what to change.
// It sits under the chart rather than above it so the picture still leads.
export function ChartCard({ title, subtitle, span, advisor, children }) {
  return (
    <Card title={title} subtitle={subtitle} className={span ? 'lg:col-span-2' : ''}>
      <div className="p-3 pt-2">{children}</div>
      {advisor && <Advisor a={advisor} />}
    </Card>
  )
}

// The advisor's own tint, so a chart that has found something reads as found
// from across the page rather than only once its paragraph is opened. Same three
// reserved colours as the verdicts above.
const ADVISOR_TONE = {
  crit: 'border-l-2 border-l-status-crit bg-status-crit/[0.07]',
  warn: 'border-l-2 border-l-status-warn bg-status-warn/[0.07]',
  info: 'border-l-2 border-l-transparent',
  ok: 'border-l-2 border-l-status-ok bg-status-ok/[0.05]',
}

// Advisor renders one chart's explanation. Collapsed to its headline by default
// — a reader scanning twenty charts wants the numbers and a colour, not twenty
// paragraphs — and expandable for the reasoning and the recommendation.
export function Advisor({ a }) {
  // A finding opens by default. The collapse exists so twenty healthy charts do
  // not bury the page in prose, and a chart that has actually found something is
  // the opposite case — hiding that behind a click is how it gets missed.
  const alarming = a && (a.level === 'crit' || a.level === 'warn')
  const [open, setOpen] = useState(alarming)
  if (!a) return null
  const Glyph = VERDICT_ICON[a.level] || Icon.StatusInfo
  return (
    <div className={`border-t border-border/60 px-3 py-2 ${ADVISOR_TONE[a.level] || ''}`}>
      <button className="flex w-full items-start gap-2 text-left" onClick={() => setOpen(!open)}>
        <Glyph size={13} className={`mt-0.5 shrink-0 ${VERDICT_TEXT[a.level] || 'text-muted'}`} />
        <span className="flex-1 font-mono text-[11px] leading-relaxed text-fg">{a.headline}</span>
        <Icon.Chevron size={13} className={`mt-0.5 shrink-0 text-muted transition ${open ? 'rotate-180' : ''}`} />
      </button>
      {open && <VerdictBody v={a} className="pl-[21px]" />}
    </div>
  )
}

// TabbedChart drives CPU/disk cards: an "Overall" tab plus one tab per CPU/device.
function TabbedChart({ data, lines, linesOverall, labelFor, unit, kind = 'line' }) {
  const [tab, setTab] = useState('overall')
  const tabs = ['overall', ...(data.order || [])]
  const series = tab === 'overall' ? data.overall : data.tabs?.[tab]
  return (
    <div>
      <div className="mb-2 flex flex-wrap gap-1 overflow-x-auto rounded-lg bg-surface2 p-1">
        {tabs.map((k) => (
          <button key={k} onClick={() => setTab(k)}
            className={`whitespace-nowrap rounded-md px-2 py-0.5 text-[11px] font-medium transition ${tab === k ? 'bg-surface text-fg shadow' : 'text-muted'}`}>
            {k === 'overall' ? 'Overall' : labelFor(k)}
          </button>
        ))}
      </div>
      {series
        ? <TimeChart points={series.points} lines={tab === 'overall' ? (linesOverall || lines) : lines} unit={unit} kind={kind} />
        : <div className="py-6 text-center text-xs text-muted">no data</div>}
    </div>
  )
}

// StackedStatesChart collapses dynamic state keys to the top 7 (+ "other") for a readable
// stacked-area, since categorical hues are never cycled beyond 8. Used for processlist
// thread states and netstat connection states.
function StackedStatesChart({ series }) {
  const totals = {}
  for (const p of series.points) for (const k of series.metrics) totals[k] = (totals[k] || 0) + (p.v[k] || 0)
  const top = Object.keys(totals).sort((a, b) => totals[b] - totals[a])
  const keep = top.slice(0, 7)
  const rest = top.slice(7)
  const points = series.points.map((p) => {
    const v = {}
    for (const k of keep) v[k] = p.v[k] || 0
    if (rest.length) v.other = rest.reduce((s, k) => s + (p.v[k] || 0), 0)
    return { t: p.t, v }
  })
  const lines = keep.map((k, i) => cl(k, k, i))
  if (rest.length) lines.push(cl('other', 'other', 7))
  return <TimeChart points={points} lines={lines} kind="stacked" />
}

// CaptureClock counts the seconds since a capture began.
function CaptureClock({ since }) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => { const id = setInterval(() => setNow(Date.now()), 1000); return () => clearInterval(id) }, [])
  const t0 = Date.parse(since)
  if (!Number.isFinite(t0)) return null
  return <span className="tabular-nums">{Math.max(0, Math.floor((now - t0) / 1000))}s so far. </span>
}
