import { useCallback, useEffect, useState } from 'react'
import { useDialog } from '../../components/Dialog.jsx'
import { Icon } from '../../components/Icons.jsx'
import { Button, Field, inputCls } from '../../components/ui.jsx'
import { count, opsKeepApi as api, runCount, runText, spanText, srcOfCluster } from '../../lib/opsKeep.js'
import { Time } from '../../lib/time.js'
import { usePolling } from '../../lib/usePolling.jsx'
import { useLiveRefresh } from '../../lib/useRefresh.jsx'

// CaptureWhen: captures nobody has to be there for. A condition takes one when something breaks; a
// series takes one every so many minutes. The server does both, with this page closed.

const KINDS = [
  ['unready', 'A database cluster leaves ready', 'Its custom resource says something else than ready. A cluster that somebody pauses does not count.'],
  ['restarts', 'A pod restarts too often', 'Counted from now, all containers of the pod together.'],
  ['backup', 'A backup fails', 'Backups that had failed before do not count.'],
]
const COOLS = [5, 15, 30, 60, 240, 1440]
const pickCls = `${inputCls} py-1.5 text-xs`

export default function CaptureWhen({ ctx }) {
  const [clusters, setClusters] = useState(null)
  const [when, setWhen] = useState([])
  const [runs, setRuns] = useState([])
  const [error, setError] = useState('')
  const [dialog, ask] = useDialog()
  const reload = useCallback(async () => {
    try {
      const [c, w, r] = await Promise.all([api.clusters(), api.when(), api.runs()])
      setClusters(c.filter((x) => x.stackId)); setWhen(w.when || []); setRuns(r.runs || []); setError('')
    } catch (e) { setError(e.message) }
  }, [])
  useEffect(() => { reload() }, [reload])
  useLiveRefresh(reload)
  usePolling(reload, 15000, { enabled: runs.some((r) => !r.endedAt) || when.some((w) => w.waiting) })
  const act = async (fn) => { await fn(); await reload() }
  const say = (fn) => act(fn).catch((e) => setError(e.message))
  const drop = async (w) => { if (await ask.confirm({ title: 'Stop waiting for this?', body: `${w.text}, on ${w.cluster}. The captures it took stay.`, confirmLabel: 'Stop waiting' })) say(() => api.removeWhen(w.id)) }
  const stop = async (r) => { if (await ask.confirm({ title: 'Stop the series?', body: `${r.cluster}: ${count(r.n, 'capture')} taken. They stay, and one that is being taken is finished.`, confirmLabel: 'Stop the series' })) say(() => api.stopRun(r.id)) }
  return (
    <section aria-labelledby="ops-when" className="ui-card rounded-xl border bg-surface">
      <div className="border-b px-4 py-3">
        <h2 id="ops-when" className="text-sm font-semibold">Capture by itself</h2>
        <p className="text-xs text-muted">For a fault that is over before anybody looks, and one that takes hours to develop. It works with this page closed.</p>
      </div>
      <div className="space-y-4 p-4">
        {error && <div role="alert" className="flex flex-wrap items-center gap-2 rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-xs"><span className="min-w-0 flex-1">{error}</span><Button size="sm" variant="outline" onClick={reload}>Try again</Button></div>}
        {!clusters && !error && <p role="status" className="text-xs text-muted">Loading…</p>}
        {clusters && <WhenBody clusters={clusters} when={when} runs={runs} onOpen={ctx?.openCapture} onAdd={(w) => act(() => api.addWhen(w))} onRemove={drop} onStart={(r) => act(() => api.startRun(r))} onStop={stop} />}
      </div>
      {dialog}
    </section>
  )
}

export function WhenBody({ clusters, when, runs, onOpen, onAdd, onRemove, onStart, onStop, start = '' }) {
  const [form, setForm] = useState(start)
  const live = runs.filter((r) => !r.endedAt)
  const over = runs.filter((r) => r.endedAt).slice(0, 5)
  return (
    <>
      {when.length + live.length + over.length > 0 && (
        <ul className="divide-y rounded-lg border">
          {when.map((w) => <WhenRow key={`w${w.id}`} w={w} onOpen={onOpen} onRemove={onRemove} />)}
          {live.map((r) => <RunRow key={`r${r.id}`} r={r} onOpen={onOpen} onStop={onStop} />)}
          {over.map((r) => <RunRow key={`r${r.id}`} r={r} onOpen={onOpen} />)}
        </ul>
      )}
      {!clusters.length ? <p className="text-xs text-muted">No cluster that DBCanvas runs is up now. Deploy one with Kubernetes in it to wait for something on it.</p> : (
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="outline" aria-expanded={form === 'when'} onClick={() => setForm(form === 'when' ? '' : 'when')}><Icon.Bell size={13} />When something happens…</Button>
          <Button size="sm" variant="outline" aria-expanded={form === 'run'} onClick={() => setForm(form === 'run' ? '' : 'run')}><Icon.Timeline size={13} />Every few minutes…</Button>
        </div>
      )}
      {clusters.length > 0 && form === 'when' && <WhenForm clusters={clusters} onAdd={onAdd} onClose={() => setForm('')} />}
      {clusters.length > 0 && form === 'run' && <RunForm clusters={clusters} runs={live} onStart={onStart} onClose={() => setForm('')} />}
    </>
  )
}

function WhenRow({ w, onOpen, onRemove }) {
  return (
    <li className="flex flex-wrap items-center gap-2 px-3 py-2 text-xs">
      <Icon.Bell size={13} aria-hidden="true" className="shrink-0 text-muted" />
      <div className="min-w-0 flex-[1_1_260px]">
        <div><span className="font-semibold">{w.text}</span> <span className="text-muted">on {w.cluster}</span></div>
        <div className="text-muted">
          {w.waiting ? 'Waiting' : 'Over: it fired once'}, at most one capture in {spanText(w.cool)}.{' '}
          {w.lastAt ? <>Last <Time at={w.lastAt} format="short" />: <span className="text-fg">{w.lastText}</span>{w.taken > 0 ? ` ${count(w.taken, 'capture')} kept.` : ' No capture of it is kept.'}</> : 'It has not happened yet.'}
        </div>
      </div>
      {w.dump > 0 && onOpen && <Button size="sm" variant="outline" onClick={() => onOpen(w.dump)}>Open the last one</Button>}
      <Button size="sm" variant="ghost" onClick={() => onRemove(w)} aria-label={`Stop waiting: ${w.text}, on ${w.cluster}`}>Remove</Button>
    </li>
  )
}

function RunRow({ r, onOpen, onStop }) {
  const last = r.dumps?.[r.dumps.length - 1]
  return (
    <li className="flex flex-wrap items-center gap-2 px-3 py-2 text-xs">
      <Icon.Timeline size={13} aria-hidden="true" className="shrink-0 text-muted" />
      <div className="min-w-0 flex-[1_1_260px]">
        <div><span className="font-semibold">Series</span> <span className="text-muted">of {r.cluster}, {r.endedAt ? 'over since ' : 'until '}<Time at={r.endedAt || r.until} format="short" /></span></div>
        <div className="text-muted">{runText(r)}{r.next && <> The next is due <Time at={r.next} format="short" />.</>}{r.lastError && <span className="text-danger"> The last failure: {r.lastError}</span>}</div>
        {!r.endedAt && <div role="progressbar" aria-label={`Series of ${r.cluster}`} aria-valuemin={0} aria-valuemax={r.of} aria-valuenow={r.n} className="mt-1 h-1 max-w-xs overflow-hidden rounded-full bg-surface2"><div className="h-full rounded-full bg-primary" style={{ width: `${Math.min(100, (100 * r.n) / Math.max(1, r.of))}%` }} /></div>}
      </div>
      {last && onOpen && <Button size="sm" variant="outline" onClick={() => onOpen(last.id)}>Open the last one</Button>}
      {onStop && <Button size="sm" variant="ghost" onClick={() => onStop(r)} aria-label={`Stop the series of ${r.cluster}`}>Stop</Button>}
    </li>
  )
}

function ClusterField({ clusters, value, onChange }) {
  return (
    <Field label="Cluster">
      <select className={pickCls} value={value} onChange={(e) => onChange(e.target.value)}>{clusters.map((c) => <option key={srcOfCluster(c)} value={srcOfCluster(c)}>{c.stackName} · {c.cluster}{c.operator ? ` (${c.operator})` : ''}</option>)}</select>
    </Field>
  )
}

// useSend runs a form's call and keeps what it said.
function useSend(onClose) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const send = async (e, fn) => {
    e.preventDefault(); setBusy(true); setError('')
    try { await fn(); onClose() } catch (x) { setError(x.message); setBusy(false) }
  }
  return [busy, error, send, () => setError('')]
}

function FormEnd({ busy, error, label, onClose }) {
  return (
    <>
      {error && <p role="alert" className="text-xs text-danger">{error}</p>}
      <div className="flex gap-2"><Button size="sm" type="submit" disabled={busy}>{label}</Button><Button size="sm" type="button" variant="outline" onClick={onClose}>Cancel</Button></div>
    </>
  )
}

export function WhenForm({ clusters, onAdd, onClose, start = {} }) {
  const [f, setF] = useState({ src: srcOfCluster(clusters[0]), kind: 'unready', ns: '', name: '', more: 3, cool: 30, ...start })
  const [busy, error, send, clear] = useSend(onClose)
  const set = (k) => (v) => { setF((x) => ({ ...x, [k]: v?.target ? v.target.value : v })); clear() }
  const kind = KINDS.find(([k]) => k === f.kind)
  const body = { src: f.src, kind: f.kind, ns: f.ns.trim(), name: f.name.trim(), cool: +f.cool, ...(f.kind === 'restarts' ? { more: Math.max(0, Math.round(+f.more) || 0) } : {}) }
  return (
    <form onSubmit={(e) => send(e, () => onAdd(body))} className="space-y-3 rounded-lg border p-3">
      <div className="grid gap-3 sm:grid-cols-2">
        <ClusterField clusters={clusters} value={f.src} onChange={set('src')} />
        <Field label="Take a capture when" hint={kind[2]}><select className={pickCls} value={f.kind} onChange={set('kind')}>{KINDS.map(([k, l]) => <option key={k} value={k}>{l}</option>)}</select></Field>
        {f.kind === 'restarts' && <Field label="More than so many times" hint="0 takes a capture at the first restart."><input type="number" min="0" max="1000" className={pickCls} value={f.more} onChange={set('more')} /></Field>}
        <Field label="Then wait at least" hint="So that a fault that repeats does not fill the disk."><select className={pickCls} value={f.cool} onChange={set('cool')}>{COOLS.map((m) => <option key={m} value={m}>{spanText(m)}</option>)}</select></Field>
        <Field label="Namespace" hint="Empty for every one."><input className={`${pickCls} font-mono`} value={f.ns} onChange={set('ns')} /></Field>
        <Field label="Name" hint="Empty for any. A star stands for any letters: cluster1-pxc-*"><input className={`${pickCls} font-mono`} value={f.name} onChange={set('name')} /></Field>
      </div>
      <FormEnd busy={busy} error={error} label="Wait for it" onClose={onClose} />
    </form>
  )
}

const EVERY = [2, 5, 10, 15, 30, 60, 240]
const HOURS = [1, 2, 4, 8, 24, 72, 168]
export function RunForm({ clusters, runs = [], onStart, onClose, start = {} }) {
  const [f, setF] = useState({ src: srcOfCluster(clusters[0]), every: 5, hours: 1, ...start })
  const [busy, error, send, clear] = useSend(onClose)
  const set = (k) => (v) => { setF((x) => ({ ...x, [k]: v?.target ? +v.target.value : v })); clear() }
  const n = runCount(f.every, f.hours)
  const on = runs.some((r) => `live:${r.stackId}/${r.frameId}` === f.src)
  const why = on ? 'A series runs on this cluster already. Stop it first.' : n > 300 ? 'A series holds up to 300 captures. Take them less often, or for a shorter time.' : ''
  return (
    <form onSubmit={(e) => { if (why) { e.preventDefault(); return } send(e, () => onStart(f)) }} className="space-y-3 rounded-lg border p-3">
      <div className="grid gap-3 sm:grid-cols-3">
        <ClusterField clusters={clusters} value={f.src} onChange={set('src')} />
        <Field label="A capture every"><select className={pickCls} value={f.every} onChange={set('every')}>{EVERY.map((m) => <option key={m} value={m}>{spanText(m)}</option>)}</select></Field>
        <Field label="For"><select className={pickCls} value={f.hours} onChange={set('hours')}>{HOURS.map((h) => <option key={h} value={h} disabled={h * 60 < f.every}>{spanText(h * 60)}</option>)}</select></Field>
      </div>
      <p className="text-xs text-muted">{why || `That is ${count(n, 'capture')}, the first at once. One that takes longer than the time between two makes the next be left out. Compare shows them as a strip.`}</p>
      <FormEnd busy={busy || !!why} error={error} label="Start the series" onClose={onClose} />
    </form>
  )
}
