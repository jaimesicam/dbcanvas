import { useEffect, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button } from '../../components/ui.jsx'
import { casesApi } from '../../lib/casesApi.js'
import { nudgeHandoff, sendHandoff } from '../../lib/handoff.js'
import { k8sBoardApi, k8sHandoffApi } from '../../lib/k8sApi.js'
import { CLUSTER_KIND, podTaps, statesAddress } from '../../lib/k8sHandoff.js'
import { caseBody, operatorCore, operatorPod } from '../../lib/opdOut.js'
import { sendToScratchboard } from '../../lib/scratch/bus.js'
import { NARROW } from './Header.jsx'
import { Menu, MenuRule, menuItem } from '../k8s/Menu.jsx'

const go = (hash) => { location.hash = hash; nudgeHandoff() }

async function findPod(ctx) {
  const pod = operatorPod(await k8sBoardApi.board(ctx.src), ctx.target)
  if (!pod) throw new Error('The operator’s pod is not on the board of its cluster now.')
  return pod
}

// The ways out to other pages, for any part to use: each rejects with what to tell.
// recordPod opens Packets ready to record a pod (the operator's own, when none is named).
export async function recordPod(ctx, name) {
  const [facts, board] = await Promise.all([k8sHandoffApi.facts(ctx.src), k8sBoardApi.board(ctx.src)])
  const pod = name ? (board.objects || []).find((o) => o.kind === 'Pod' && !o.gone && `${o.namespace}/${o.name}` === (name.includes('/') ? name : `${o.namespace}/${name}`)) : operatorPod(board, ctx.target)
  const taps = pod && podTaps(facts, pod)
  if (!taps) throw new Error(pod ? 'Packets cannot listen on the node of this pod: it is not a node of a stack.' : `${name || 'The operator’s pod'} is not running now.`)
  sendHandoff('pkt.pod', JSON.stringify(taps))
  go('diagnose/packets')
}
export async function coreOfOperator(ctx) {
  sendHandoff('dbcanvas.corePod', JSON.stringify(operatorCore(await findPod(ctx), ctx.target)))
  go('diagnose/core-dump')
}
export async function operatorInStates(ctx) {
  const pod = await findPod(ctx)
  go(statesAddress({ src: ctx.src, kind: 'Pod', ns: pod.namespace, name: pod.name, tab: 'logs' }).slice(1))
}
// toCase puts evidence into an investigation (a new one without an id) and says so.
export async function toCase(ctx, body, id) {
  const r = await ctx.api.toCase({ ...body, ...(id ? { caseId: id } : { title: '' }) })
  if (!r?.added?.length) throw new Error((r?.skipped || []).join('; ') || 'nothing was added')
  const at = r.caseId || id
  ctx.notify(`Added to ${r.title || 'the investigation'}.${r.skipped?.length ? ` Left out: ${r.skipped.join('; ')}.` : ''}`, 'ok', at ? { label: 'Open it', run: () => { sendHandoff('case.open', String(at)); go('diagnose/analysis') } } : null)
}

// CaseRows asks which investigation, as rows of a menu.
export function CaseRows({ ctx, body, onDone }) {
  const [cases, setCases] = useState(null)
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    let on = true
    casesApi.list().then((r) => { if (on) setCases(r?.cases || []) }).catch(() => { if (on) setCases([]) })
    return () => { on = false }
  }, [])
  const add = async (id) => { setBusy(true); try { await toCase(ctx, body, id) } catch (e) { ctx.notify(`Not added: ${e.message}`, 'danger') } onDone?.() }
  return (
    <div role="group" aria-label="Add to an investigation">
      <div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted">{busy ? 'Adding…' : 'Add it to'}</div>
      <button type="button" role="menuitem" autoFocus disabled={busy} className={menuItem} onClick={() => add(0)}><Icon.Plus size={14} className="shrink-0" />A new investigation</button>
      {(cases || []).map((c) => <button key={c.id} type="button" role="menuitem" disabled={busy} className={menuItem} onClick={() => add(c.id)}><span className="truncate">{c.title || 'Untitled'}</span></button>)}
      {cases === null && <div role="status" className="px-2.5 py-1 text-[11px] text-muted">Loading…</div>}
    </div>
  )
}

export function OutRows({ ctx, onDone }) {
  const [asking, setAsking] = useState(false)
  const { target: t, pass, tab, stopN, state } = ctx
  const it = caseBody(ctx)
  const run = (fn) => async () => { onDone?.(); try { await fn() } catch (e) { ctx.notify(e.message, 'danger') } }
  if (asking && it) return <CaseRows ctx={ctx} body={it.body} onDone={onDone} />
  const n = tab === 'step' ? stopN || state?.stop?.n : 0
  const report = async () => {
    const md = tab === 'passes' && pass ? await ctx.api.passReport(pass) : n ? await ctx.api.stopReport(n) : await ctx.api.sessionReport()
    sendToScratchboard({ type: 'note', title: tab === 'passes' && pass ? 'A pass of the operator' : n ? `Operator, stop ${n}` : 'Operator session', input: md, back: { hash: location.hash.slice(1), label: 'Back to the debugger' } })
  }
  const kind = CLUSTER_KIND[t?.operator]
  const row = (icon, label, help, fn, off) => { const I = Icon[icon]; return <button type="button" role="menuitem" disabled={!!off} title={off || help} className={menuItem} onClick={fn}><I size={14} className="shrink-0" /><span className="min-w-0 truncate">{label}</span></button> }
  return (
    <>
      <div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted">Kubernetes States</div>
      {kind && t.cr && row('K8sStates', 'The cluster it manages', 'Its custom resource on the board, with why it is in its state.', run(() => go(statesAddress({ src: ctx.src, kind, ns: t.namespace, name: t.cr }).slice(1))))}
      {row('K8sStates', 'The operator’s own pod', 'With its log.', run(() => operatorInStates(ctx)))}
      <MenuRule />
      <div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted">Look closer</div>
      {row('Packet', 'Packets: record the operator', 'What the operator sends and receives: the API server, the databases.', run(() => recordPod(ctx)))}
      {row('CoreDump', 'Core dump: take a core of it', 'The commands that write the operator’s memory to a file, to read offline.', run(() => coreOfOperator(ctx)))}
      <MenuRule />
      <div className="px-2.5 pb-0.5 pt-1 text-[11px] text-muted">Keep</div>
      {row('Flask', it ? `Add ${it.what} to an investigation…` : 'Add to an investigation', 'As evidence, on the same clock as logs and packets. Secrets are masked.', () => setAsking(true), it ? '' : 'Open a pass, a stop or a snapshot first.')}
      {row('Pencil', tab === 'passes' && pass ? 'This pass to the Scratchboard' : n ? 'This stop to the Scratchboard' : 'The session to the Scratchboard', 'Its report, as a note. Secrets are masked.', run(report))}
    </>
  )
}

export default function OutMenu({ ctx }) {
  const [at, setAt] = useState(null)
  return (
    <>
      <Button size="sm" variant="outline" aria-haspopup="menu" aria-expanded={!!at} title="Take what is here to another page"
        onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setAt({ x: r.right - 280, y: r.bottom + 4 }) }}><Icon.External size={14} /> <span className={NARROW}>Open in</span></Button>
      {at && <Menu x={at.x} y={at.y} label="Open in" onClose={() => setAt(null)}><OutRows ctx={ctx} onDone={() => setAt(null)} /></Menu>}
    </>
  )
}
