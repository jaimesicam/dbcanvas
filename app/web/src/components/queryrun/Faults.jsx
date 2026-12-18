import { useEffect, useMemo, useState } from 'react'
import { Button, inputCls } from '../ui.jsx'
import { queryrunApi } from '../../lib/queryrunApi.js'
import { FAULT_KINDS, labelOf } from './model.js'

// Query Runner — faults and node actions (spec 7.5, queryrun_faults.go). A scenario can
// apply faults to a card's server during the run (a slow or frozen data disk, a stopped
// server process); each is undone after its hold, at Stop, at the run's end, and by a
// watchdog on the node whatever happens. A fault is never applied without the server's
// name typed for that run, and a scenario file never keeps it. What a node offers
// (VM or container, gdb, ptrace, cores, a slow disk) is checked before a run that needs it.

const fieldOf = (problems, i, k) => problems.filter((p) => p.field === `faults[${i}].${k}` || (k === '' && p.field.startsWith(`faults[${i}]`)))

// FaultsPanel is the draft's faults and evidence settings.
export function FaultsPanel({ draft, setDraft, targets, problems }) {
  const faults = draft.faults || []
  const cards = draft.cards || []
  const ev = draft.evidence || {}
  const set = (i, patch) => setDraft((d) => ({ ...d, faults: d.faults.map((f, j) => (j === i ? { ...f, ...patch } : f)) }))
  const add = () => setDraft((d) => ({ ...d, faults: [...(d.faults || []), { kind: 'sigstop', node: d.cards.find((c) => !c.skip)?.id || '', at: 5, holdS: 10, readMs: 20, writeMs: 100 }] }))
  const remove = (i) => setDraft((d) => ({ ...d, faults: d.faults.filter((_, j) => j !== i) }))
  const setEv = (patch) => setDraft((d) => ({ ...d, evidence: { ...(d.evidence || {}), ...patch } }))
  const raise = !!ev.settings?.log_error_verbosity
  const takeStacks = (ev.take || []).includes('stacks')
  // The servers a node check is for: those of the faults, and every card's when the
  // evidence takes stacks.
  const servers = useMemo(() => {
    const m = new Map()
    const want = new Set(faults.map((f) => f.node))
    for (const c of cards) {
      if (c.skip || !c.stackId || !c.nodeId) continue
      if (!want.has(c.id) && !takeStacks) continue
      const key = `${c.stackId}:${c.nodeId}`
      if (!m.has(key)) m.set(key, { stackId: c.stackId, nodeId: c.nodeId, label: serverName(targets, c) })
    }
    return [...m.values()]
  }, [faults, cards, takeStacks, targets])
  return (
    <section aria-label="Faults and evidence" className="rounded-lg border bg-surface p-3">
      <div className="mb-1 flex items-center gap-2">
        <h3 className="text-xs font-semibold">Faults · applied to a card's server during the run</h3>
        <Button size="sm" variant="subtle" className="ml-auto" onClick={add} disabled={!cards.length}>+ Add fault</Button>
      </div>
      {faults.length === 0 && <p className="text-[11px] text-muted">None. A fault slows or freezes a server's data disk, or stops its process, for a while; every run asks you to type the server's name first.</p>}
      {faults.map((f, i) => {
        const bad = (k) => (fieldOf(problems, i, k).some((p) => !p.warning) ? 'border-danger' : '')
        const msgs = fieldOf(problems, i, '')
        return (
          <div key={i} className="mb-1.5 flex flex-wrap items-center gap-1.5 text-xs">
            <select aria-label="Fault" value={f.kind} onChange={(e) => set(i, { kind: e.target.value })} className={`${inputCls} w-auto py-1 ${bad('kind')}`}>
              {Object.entries(FAULT_KINDS).map(([k, w]) => <option key={k} value={k}>{w}</option>)}
            </select>
            <span>on</span>
            <select aria-label="Card whose server" value={f.node} onChange={(e) => set(i, { node: e.target.value })} className={`${inputCls} w-auto py-1 ${bad('node')}`}>
              <option value="">choose a card…</option>
              {cards.map((c) => <option key={c.id} value={c.id}>{labelOf(cards, c.id)}'s server ({serverName(targets, c)})</option>)}
            </select>
            <span>at</span>
            <input type="number" min="0" aria-label="At, seconds from the run's start" value={f.at} onChange={(e) => set(i, { at: e.target.value })} className={`${inputCls} w-16 py-1 ${bad('at')}`} />
            <span>s for</span>
            <input type="number" min="1" max="1800" aria-label="Hold, seconds" value={f.holdS} onChange={(e) => set(i, { holdS: e.target.value })} className={`${inputCls} w-16 py-1 ${bad('holdS')}`} />
            <span>s</span>
            {f.kind === 'delay' && (
              <>
                <span>· reads +</span>
                <input type="number" min="0" max="10000" aria-label="Read delay, ms" value={f.readMs ?? 0} onChange={(e) => set(i, { readMs: e.target.value })} className={`${inputCls} w-16 py-1 ${bad('writeMs')}`} />
                <span>ms, writes +</span>
                <input type="number" min="0" max="10000" aria-label="Write delay, ms" value={f.writeMs ?? 0} onChange={(e) => set(i, { writeMs: e.target.value })} className={`${inputCls} w-16 py-1 ${bad('writeMs')}`} />
                <span>ms</span>
              </>
            )}
            <button type="button" aria-label="Remove fault" onClick={() => remove(i)} className="rounded px-1 text-muted hover:text-danger">✕</button>
            {msgs.length > 0 && <p className="w-full text-[11px] text-danger">{msgs.map((p) => p.message).join(' · ')}</p>}
            {(f.kind === 'delay' || f.kind === 'dmsuspend') && <p className="w-full text-[11px] text-muted">Needs the server's data folder on a slow disk first (the card's server, Node tools).</p>}
          </div>
        )
      })}
      <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 border-t pt-2 text-xs">
        <span className="font-semibold">Evidence</span>
        <label className="flex items-center gap-1"><input type="checkbox" checked={!ev.off} onChange={(e) => setEv({ off: !e.target.checked })} /> collect it (a few queries a second per server)</label>
        <label className="flex items-center gap-1" title="log_error_verbosity = 3 and innodb_print_all_deadlocks = ON for the run, put back after (MySQL)">
          <input type="checkbox" checked={raise} disabled={!!ev.off} onChange={(e) => setEv({ settings: e.target.checked ? { ...(ev.settings || {}), log_error_verbosity: '3', innodb_print_all_deadlocks: 'ON' } : omit(ev.settings, ['log_error_verbosity', 'innodb_print_all_deadlocks']) })} />
          raise error logging for the run
        </label>
        <label className="flex items-center gap-1" title="gdb pauses the server for each sample">
          <input type="checkbox" checked={takeStacks} disabled={!!ev.off} onChange={(e) => setEv({ take: e.target.checked ? [...new Set([...(ev.take || []), 'stacks'])] : (ev.take || []).filter((k) => k !== 'stacks') })} />
          take stacks with each snapshot
        </label>
      </div>
      {servers.length > 0 && <NodeNeedsList servers={servers} faults={faults} cards={cards} takeStacks={takeStacks} />}
    </section>
  )
}

const omit = (o, keys) => {
  const out = { ...(o || {}) }
  for (const k of keys) delete out[k]
  return out
}

export function serverName(targets, c) {
  const t = (targets || []).find((x) => String(x.stackId) === String(c.stackId) && x.nodeId === c.nodeId)
  return t ? t.label : c.nodeId || 'no server'
}

// useNodeNeeds asks what a node offers, once per node while the page is open.
const needsCache = new Map()
export function useNodeNeeds(stackId, nodeId, enabled = true) {
  const key = `${stackId}:${nodeId}`
  const [state, setState] = useState(() => needsCache.get(key) || null)
  const load = (force = false) => {
    if (!stackId || !nodeId) return
    if (!force && needsCache.get(key)?.needs) { setState(needsCache.get(key)); return }
    setState({ loading: true })
    queryrunApi.nodeNeeds(stackId, nodeId)
      .then((n) => { const v = { needs: n }; needsCache.set(key, v); setState(v) })
      .catch((e) => setState({ error: e.message }))
  }
  useEffect(() => { if (enabled) load() }, [key, enabled])
  return [state, () => load(true)]
}

function NodeNeedsList({ servers, faults, cards, takeStacks }) {
  return (
    <div className="mt-2 space-y-1 border-t pt-2">
      <p className="text-[11px] font-semibold">What the nodes offer</p>
      {servers.map((s) => <NodeNeedsRow key={`${s.stackId}:${s.nodeId}`} server={s}
        kinds={faults.filter((f) => cards.find((c) => c.id === f.node && String(c.stackId) === String(s.stackId) && c.nodeId === s.nodeId)).map((f) => f.kind)} takeStacks={takeStacks} />)}
    </div>
  )
}

function NodeNeedsRow({ server, kinds, takeStacks }) {
  const [st, reload] = useNodeNeeds(server.stackId, server.nodeId)
  const n = st?.needs
  const lacks = []
  if (n) {
    if (!n.vm && kinds.some((k) => k !== 'sigstop')) lacks.push('a VM node: a container\'s disk is the Docker host\'s, so only sigstop works there')
    if (kinds.some((k) => k === 'delay' || k === 'dmsuspend') && !n.slowDisk) lacks.push('its data folder on a slow disk (Node tools in the card)')
    if (takeStacks && !n.gdb) lacks.push('gdb (installed when stacks are first taken)')
    if (takeStacks && !n.ptrace) lacks.push('ptrace (a container needs SYS_PTRACE)')
  }
  return (
    <div className="text-[11px]">
      <span className="font-medium">{server.label}</span>{' '}
      {st?.loading && <span className="text-muted">checking…</span>}
      {st?.error && <span className="text-danger">could not check: {st.error}</span>}
      {n && (
        <span className="text-muted">
          {n.vm ? 'VM' : 'container'} · gdb {n.gdb ? 'yes' : 'no'} · ptrace {n.ptrace ? 'yes' : 'no'} · cores {n.coreFile ? 'on' : 'off'}{n.corePattern ? ` (${n.corePattern})` : ''}
          {n.dataDir ? ` · data ${n.dataDir}${n.dataMount ? ` on ${n.dataMount}` : ''}` : ''}{n.slowDisk ? ' · slow disk ready' : ''}
        </span>
      )}
      {' '}<button type="button" className="text-primary hover:underline" onClick={reload}>check again</button>
      {lacks.length > 0 && <p className="text-warning">Needs {lacks.join('; ')}.</p>}
      {(n?.missing || []).length > 0 && <p className="text-muted">Missing on the node: {n.missing.join(', ')}</p>}
    </div>
  )
}

// NodeTools is the card's server's node actions: what it offers, and on a VM node, putting
// its data folder on a slow disk (and back). Both restart the server; each asks for the
// server's name.
export function NodeTools({ stackId, nodeId, label, readOnly }) {
  const [open, setOpen] = useState(false)
  const [st, reload] = useNodeNeeds(stackId, nodeId, open)
  const [confirm, setConfirm] = useState('')
  const [size, setSize] = useState(10)
  const [busy, setBusy] = useState('')
  const [result, setResult] = useState(null)
  if (!stackId || !nodeId || String(nodeId).startsWith('k8s:') || String(nodeId).startsWith('proxy:')) return null
  const n = st?.needs
  const act = async (which) => {
    setBusy(which)
    setResult(null)
    try {
      const r = which === 'prepare'
        ? await queryrunApi.prepareSlowDisk(stackId, nodeId, confirm.trim(), size)
        : await queryrunApi.undoSlowDisk(stackId, nodeId, confirm.trim())
      setResult({ ok: true, text: r.status || 'Done' })
      setConfirm('')
      reload()
    } catch (e) { setResult({ ok: false, text: e.message }) } finally { setBusy('') }
  }
  return (
    <div className="rounded-md border bg-bg/60 px-2 py-1.5 text-[11px]">
      <button type="button" className="flex w-full items-center justify-between font-medium" aria-expanded={open} onClick={() => setOpen((o) => !o)}>
        <span>Node tools</span><span className="text-muted">{open ? '▴' : '▾'}</span>
      </button>
      {open && (
        <div className="mt-1 space-y-1.5">
          {st?.loading && <p className="text-muted">Checking the node…</p>}
          {st?.error && <p className="text-danger">{st.error}</p>}
          {n && (
            <p className="text-muted">
              {n.vm ? 'VM node' : 'Container node'} · {n.engine} · gdb {n.gdb ? 'yes' : 'no'} · ptrace {n.ptrace ? 'yes' : 'no'} · cores {n.coreFile ? 'on' : 'off'}
              {n.dataDir ? ` · data folder ${n.dataDir}${n.dataMount ? ` (${n.dataMount})` : ''}` : ''}
            </p>
          )}
          {n && !n.vm && <p className="text-muted">A slow or frozen data disk needs a VM node: a container's disk is the Docker host's.</p>}
          {n?.vm && !readOnly && (
            <>
              <p>{n.slowDisk ? <>The data folder is on a slow disk: <span className="text-muted">{n.slowDisk}</span></> : 'Put the data folder on a disk whose delay a fault can change (an image, a loop device and dm-delay at 0 ms). The server restarts, and its data is copied over.'}</p>
              <div className="flex flex-wrap items-center gap-1.5">
                {!n.slowDisk && (
                  <label className="flex items-center gap-1">size <input type="number" min="1" max="200" value={size} onChange={(e) => setSize(e.target.value)} className={`${inputCls} w-14 py-0.5 text-[11px]`} /> GB</label>
                )}
                <input aria-label={`Type ${label} to confirm`} placeholder={`type ${label} to confirm`} value={confirm} onChange={(e) => setConfirm(e.target.value)} className={`${inputCls} w-40 py-0.5 text-[11px]`} />
                {!n.slowDisk
                  ? <Button size="sm" variant="subtle" disabled={!!busy || confirm.trim() !== label} onClick={() => act('prepare')}>{busy === 'prepare' ? 'Moving the data folder…' : 'Put the data folder on a slow disk'}</Button>
                  : <Button size="sm" variant="subtle" disabled={!!busy || confirm.trim() !== label} onClick={() => act('undo')}>{busy === 'undo' ? 'Moving it back…' : 'Undo: back to its own disk'}</Button>}
              </div>
              {busy && <p className="text-muted" role="status">Working on the node: stopping the server, copying its data and starting it again. This can take several minutes.</p>}
            </>
          )}
          {result && <pre className={`max-h-40 overflow-auto whitespace-pre-wrap rounded bg-bg p-1.5 font-mono ${result.ok ? '' : 'text-danger'}`}>{result.text}</pre>}
          <button type="button" className="text-primary hover:underline" onClick={reload}>Check again</button>
        </div>
      )}
    </div>
  )
}
