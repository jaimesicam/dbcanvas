import { useEffect, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { casesApi } from '../../lib/casesApi.js'
import { copyText } from '../../lib/dbxApi.js'
import { nudgeHandoff, sendHandoff } from '../../lib/handoff.js'
import { k8sHandoffApi, k8sTimeApi } from '../../lib/k8sApi.js'
import { byOperator, liveSource, objectHandoffs, podTaps } from '../../lib/k8sHandoff.js'
import { openStackInDesigner } from '../../lib/stackNav.js'
import { k3dApi } from '../../lib/stackApi.js'
import { usePolling } from '../../lib/usePolling.jsx'
import { useTerminals } from '../../terminal/TerminalProvider.jsx'
import { Menu, MenuRule, menuItem } from './Menu.jsx'
import { WORDS } from './bits.jsx'

// HandOffs: from Kubernetes States to the pages that do something about what it shows.
//   default         the rows of an object's menu. Props: { ctx, obj, onDone }
//   EntryHandOffs   "Why did this object change?" on a line of the journal. Props: { ctx, entry }
//   BoardHandOffs   what is done with the whole board: capture it, send it. Props: { ctx }
//   SendToInvestigation  a button for a moment, a window or an object. Props: { ctx, what, label }
//   CaptureNow      Operator Summary's capture of this cluster. Props: { ctx }

const go = (hash) => { location.hash = hash; nudgeHandoff() }

// ---------------------------------------------------------------- what a source allows

const FRESH = 20000
const known = new Map() // src → { at, facts, wait }

function loadFacts(src) {
  const k = known.get(src)
  if (k?.wait) return k.wait
  if (k && Date.now() - k.at < FRESH) return Promise.resolve(k.facts)
  const wait = k8sHandoffApi.facts(src)
    .then((facts) => { known.set(src, { at: Date.now(), facts }); return facts })
    .catch((e) => { known.set(src, { ...k, wait: null }); throw e })
  known.set(src, { ...k, wait })
  return wait
}

// useFacts is what other pages can do with a source; null until it is known.
export function useFacts(src) {
  const [got, setGot] = useState(() => ({ src, facts: known.get(src)?.facts || null }))
  useEffect(() => {
    let on = true
    if (src) loadFacts(src).then((facts) => { if (on) setGot({ src, facts }) }).catch(() => { if (on) setGot({ src, facts: known.get(src)?.facts || null }) })
    return () => { on = false }
  }, [src])
  return got.src === src ? got.facts : known.get(src)?.facts || null
}

// ---------------------------------------------------------------- an object

const ICONS = { packets: 'Packet', console: 'Terminal', core: 'CoreDump', edit: 'Pencil', debug: 'Bug', kubectl: 'Copy', summary: 'Logs' }

// runHandoff does one of objectHandoffs' rows. It resolves to what to say, '' when the page changes.
export async function runHandoff(h, { obj, facts, terminals, src = '' }) {
  const kind = h.id.split(/[:.]/)[0]
  const name = { kind: obj.kind, ns: obj.namespace || '', name: obj.name }
  if (kind === 'kubectl') return (await copyText(h.text)) === false ? `The browser did not allow copying. The command is: ${h.text}` : `Copied: ${h.text}`
  if (kind === 'packets') {
    sendHandoff('pkt.pod', JSON.stringify(podTaps(facts, obj, h.peer || null)))
    go('diagnose/packets')
  } else if (h.id === 'console.node') {
    terminals?.openTerminal({ stackId: facts.stackId, nodeId: h.node.nodeId, title: `${h.node.label} · root`, ...(facts.frame === 'kubeadm' ? { user: '0' } : {}) })
  } else if (kind === 'console') {
    terminals?.openTerminal({ stackId: facts.stackId, nodeId: facts.server, title: `${obj.name} · ${h.container}`, pod: { namespace: obj.namespace, name: obj.name, container: h.container, shell: 'auto' } })
  } else if (kind === 'core') {
    sendHandoff('dbcanvas.corePod', JSON.stringify({ namespace: obj.namespace, name: obj.name, container: h.db.name, engine: h.db.engine, process: h.db.process }))
    go('diagnose/core-dump')
  } else if (kind === 'edit') {
    sendHandoff(`dbcanvas.k3dPanel.${facts.stackId}/${facts.server}`, JSON.stringify({ tab: h.id === 'edit.cr' ? 'cr' : 'data', ...name }))
    openStackInDesigner(null, facts.stackId, facts.server)
    setTimeout(nudgeHandoff, 50)
  } else if (kind === 'summary') {
    sendHandoff('op.dump', JSON.stringify({ id: facts.captureId, obj: name }))
    go('diagnose/k8s-dump')
  } else if (kind === 'debug') {
    openDebugger(facts, name, { src })
  }
  return ''
}

function openDebugger(facts, object, extra = {}) {
  sendHandoff('dbcanvas.debugTarget', JSON.stringify({ target: facts.stackId ? `${facts.stackId}/${facts.frameId}` : '', object, ...extra }))
  go('diagnose/k8s-debugger')
}

const isNow = (ctx) => !ctx?.at

export default function HandOffs({ ctx, obj, onDone }) {
  const facts = useFacts(ctx?.src)
  const terminals = useTerminals()
  const list = objectHandoffs(obj, facts || {}, { now: isNow(ctx), objects: ctx?.board?.objects })
  const run = (h) => async () => {
    onDone?.()
    if (h.id.startsWith('console')) ctx?.leaveFull?.() // its window opens inside the application's page
    try { const said = await runHandoff(h, { obj, facts, terminals, src: ctx?.src }); if (said) ctx?.notify?.(said) } catch (e) { ctx?.notify?.(e.message) }
  }
  const groups = [...new Set(list.map((h) => h.group))]
  // A capture has no clock to ask at, and an object that is gone is there only at a moment of the past.
  const what = obj?.gone ? null : { at: ctx?.at || undefined, uid: obj?.key || obj?.uid }
  return (
    <>
      {groups.map((g) => (
        <div key={g} role="group" aria-label={g}>
          <MenuRule />
          <div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted">{g}</div>
          {list.filter((h) => h.group === g).map((h) => {
            const I = Icon[ICONS[h.id.split(/[:.]/)[0]]] || Icon.Arrow
            return <button key={h.id} type="button" role="menuitem" title={h.help} className={menuItem} onClick={run(h)}><I size={14} className="shrink-0" /><span className="min-w-0 truncate">{h.label}</span></button>
          })}
        </div>
      ))}
      {what && ctx?.src && <><MenuRule /><CaseRows ctx={ctx} what={what} onDone={onDone} /></>}
    </>
  )
}

// ---------------------------------------------------------------- investigations

// CaseRows is "Send to an investigation" as rows of a menu: which one is asked in place.
function CaseRows({ ctx, what, onDone, open: opened = false }) {
  const [open, setOpen] = useState(opened)
  const [cases, setCases] = useState(null)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    if (!open) return undefined
    let on = true
    casesApi.list().then((r) => { if (on) setCases(r?.cases || []) }).catch(() => { if (on) setCases([]) })
    return () => { on = false }
  }, [open])
  const send = async (id) => {
    setBusy(true)
    try {
      const to = id || (await casesApi.create('')).id
      const r = await k8sTimeApi.evidence(ctx.src, { investigation: to, ...what })
      ctx.notify?.(r.added?.length ? `Sent to ${r.case?.title || 'the investigation'}. It is under Investigations.` : `Not sent: ${(r.skipped || []).join('; ') || 'nothing was added'}.`)
    } catch (e) { ctx.notify?.(`Not sent: ${e.message}`) }
    onDone?.()
  }
  if (!open) return <button type="button" role="menuitem" aria-expanded="false" className={menuItem} onClick={() => setOpen(true)}><Icon.Flask size={14} className="shrink-0" />Send to an investigation…</button>
  return (
    <div role="group" aria-label="Send to an investigation">
      <div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted">{busy ? 'Sending…' : 'Send it to'}</div>
      <button type="button" role="menuitem" autoFocus disabled={busy} className={menuItem} onClick={() => send(0)}><Icon.Plus size={14} className="shrink-0" />A new investigation</button>
      {(cases || []).map((c) => <button key={c.id} type="button" role="menuitem" disabled={busy} className={menuItem} onClick={() => send(c.id)}><span className="truncate">{c.title || 'Untitled'}</span></button>)}
      {cases === null && <div role="status" className="px-2.5 py-1 text-[11px] text-muted">Loading…</div>}
    </div>
  )
}

// SendToInvestigation: what is { from, to }, { at } or { at, uid }, in milliseconds; the moment on the
// board when it is left out.
export function SendToInvestigation({ ctx, what, label = 'Send to an investigation', short }) {
  const [at, setAt] = useState(null)
  if (!ctx?.src) return null
  return (
    <>
      <Button size="sm" variant="outline" aria-haspopup="menu" aria-expanded={!!at} title={short ? `${label} to an investigation` : undefined}
        onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setAt({ x: r.left, y: r.bottom + 4 }) }}><Icon.Flask size={13} /><span className={short ? WORDS : undefined}>{label}</span></Button>
      {at && <Menu x={at.x} y={at.y} label={label} onClose={() => setAt(null)}><CaseRows ctx={ctx} what={what || { at: ctx.at || Date.now() }} onDone={() => setAt(null)} open /></Menu>}
    </>
  )
}

// ---------------------------------------------------------------- a line of the journal

// EntryHandOffs is "Why did this object change?" on a change an operator wrote: the Operator
// debugger opens on the pass that wrote it when it is known.
export function EntryHandOffs({ ctx, entry, facts: known }) {
  const asked = useFacts(known ? '' : ctx?.src)
  const facts = known || asked
  if (!ctx || !(facts?.debug || facts?.operator) || !['add', 'mod', 'del'].includes(entry?.op) || !byOperator(entry.by)) return null
  return (
    <Button size="sm" variant="outline" title="Opens the Operator debugger on the pass that wrote this change, when it is known, and on the code that handles the object."
      onClick={() => openDebugger(facts, { kind: entry.kind, ns: entry.ns || '', name: entry.name }, { at: entry.t, by: entry.by, src: ctx.src })}>
      <Icon.Bug size={13} /> Why did this object change?
    </Button>
  )
}

// ---------------------------------------------------------------- the board

// CaptureNow runs pt-k8s-debug-collector against the cluster, as Operator Summary does, and offers
// the capture when it is kept. On a kept capture it leads to Operator Summary's reading of it.
export function CaptureNow({ ctx }) {
  const facts = useFacts(ctx?.src)
  const [state, setState] = useState(null) // the job, as the server tells it
  const [mine, setMine] = useState(false) // started here: say when it is done
  const [dump, setDump] = useState(0)
  const [err, setErr] = useState('')
  const src = facts?.kind === 'live' ? liveSource(facts.stackId, facts.frameId) : ''
  useEffect(() => { setState(facts?.capture || null); setMine(facts?.capture?.status === 'running'); setDump(0); setErr('') }, [src, facts?.capture?.status]) // eslint-disable-line react-hooks/exhaustive-deps
  const api = src ? k3dApi(facts.stackId, facts.frameId) : null
  const running = state?.status === 'running'
  const look = async () => {
    try {
      const s = await api.collectStatus()
      setState(s)
      if (s?.status === 'done') setDump((await api.collectDumps())?.dumps?.[0]?.id || 0)
    } catch (e) { setErr(e.message); setState(null) }
  }
  usePolling(look, 3000, { enabled: !!api && running })
  if (facts?.captureId) {
    return <Button size="sm" variant="outline" title="What this capture says, read by Operator Summary" onClick={() => openSummary(facts.captureId)}><Icon.Logs size={13} /><span className={WORDS}>Open in Operator Summary</span></Button>
  }
  if (!facts?.canCapture || !isNow(ctx)) return null
  const start = async () => {
    setErr(''); setDump(0); setMine(true)
    try { await api.collectStart(); known.delete(ctx.src); setState({ status: 'running', started: new Date().toISOString() }) } catch (e) { setErr(e.message) }
  }
  return <CaptureView running={running} started={state?.started} dump={mine ? dump : 0} err={err || (mine && state?.status === 'error' ? state.message || 'The capture failed.' : '')}
    onStart={start} onClose={() => setDump(0)} onSummary={() => openSummary(dump)} onBoard={() => { ctx.setSrc ? ctx.setSrc(`dump:${dump}`) : go(`diagnose/k8s?c=dump%3A${dump}`) }} />
}

export function BoardHandOffs({ ctx }) {
  return <><CaptureNow ctx={ctx} />{ctx?.board && <SendToInvestigation ctx={ctx} label="Send this moment" short />}</>
}

function openSummary(id) {
  sendHandoff('op.dump', String(id))
  go('diagnose/k8s-dump')
}

export function CaptureView({ running, started, dump, err, onStart, onSummary, onBoard, onClose, now = Date.now() }) {
  const s = started ? Math.max(0, Math.round((now - Date.parse(started)) / 1000)) : 0
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5 text-xs">
      <Button size="sm" variant="outline" disabled={running} onClick={onStart}
        title="Runs pt-k8s-debug-collector against this cluster, as Operator Summary does. The capture is kept and marked on the recorder.">
        <Icon.Package size={13} /> {running ? 'Capturing…' : <span className={WORDS}>Capture now</span>}
      </Button>
      {running && <span role="status" className="text-muted">{s >= 60 ? `${Math.floor(s / 60)} min ${s % 60} s` : `${s} s`}. It goes on if you leave.</span>}
      {!running && dump > 0 && (
        <span role="status" className="inline-flex items-center gap-1.5">The capture is kept.
          <button type="button" className="text-primary hover:underline" onClick={onSummary}>Open in Operator Summary</button>
          <button type="button" className="text-primary hover:underline" onClick={onBoard}>Open on this board</button>
          {onClose && <button type="button" title="Close this line" aria-label="Close this line" onClick={onClose} className="rounded p-0.5 text-muted hover:bg-surface2 hover:text-fg"><Icon.Close size={12} /></button>}
        </span>
      )}
      {!running && err && <span role="alert" className="text-danger">{err}</span>}
    </span>
  )
}
