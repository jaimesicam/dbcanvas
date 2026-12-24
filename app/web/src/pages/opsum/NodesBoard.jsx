import { useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { asked, halves, podTitle } from '../../lib/opsNodes.js'
import { Bar } from '../k8s/Bars.jsx'
import { Dot, Nothing, Panel, Tone } from './bits.jsx'
import useTab from './useTab.js'

// NodesBoard: where everything runs. A column a node, its pods as chips, and what they asked of it
// against what it has. A press on a pod or a node sets the page's filter chip; the same press again
// takes it away.

const count = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`
const ring = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40'
const TONE_WORD = { good: 'healthy', warn: 'take note', bad: 'failing', done: 'finished' }

export function PodChip({ ctx, p }) {
  const on = ctx.filters.pod === p.obj.name
  const calm = p.tone === 'good' && p.state === 'Ready'
  return (
    <div className={`flex items-stretch rounded-lg border ${on ? 'border-primary bg-primary/10 ring-1 ring-primary' : p.tone === 'bad' ? 'border-danger/40 bg-surface' : 'bg-surface'}`}>
      <button type="button" aria-pressed={on} title={podTitle(p)} aria-label={`${p.obj.name}, ${TONE_WORD[p.tone] || ''}, ${p.state}${p.role ? `, ${p.role}` : ''}. Show only this pod`}
        onClick={() => ctx.setFilter('pod', p.obj.name)} data-ops-pod={p.obj.name} className={`min-w-0 flex-1 rounded-l-lg px-2 py-1 text-left hover:bg-surface2 ${ring}`}>
        <span className="flex items-center gap-1.5 text-xs"><Dot tone={p.tone} /><span className="min-w-0 truncate">{p.obj.name}</span>{p.role && <span className="ml-auto shrink-0 text-[11px] text-muted">{p.role}</span>}</span>
        {!calm && <span className={`block truncate pl-3.5 text-[11px] ${p.tone === 'bad' ? 'text-danger' : p.tone === 'warn' ? 'text-warning' : 'text-muted'}`}>{p.state}</span>}
      </button>
      <button type="button" title="Open it beside the page" aria-label={`Open ${p.obj.name}`} onClick={() => ctx.openObject(p.obj)} className={`shrink-0 rounded-r-lg px-1.5 text-muted hover:bg-surface2 hover:text-fg ${ring}`}><Icon.PopOut size={11} aria-hidden="true" /></button>
    </div>
  )
}

function Measure({ n, measure }) {
  const a = asked(n, measure)
  return (
    <div className="mt-1.5" title={measure === 'mem' && n.noLimit ? `${count(n.noLimit, 'pod')} here ${n.noLimit === 1 ? 'has' : 'have'} no memory limit on every container, so ${n.noLimit === 1 ? 'it is' : 'they are'} not in the sum of limits` : undefined}>
      {a.has > 0 && <div className="flex"><Bar asked={a.ask} full={a.has} label={`${a.word}: ${a.figure}`} /></div>}
      <div className="text-[11px] text-muted"><span className="text-fg">{a.word}</span> <span className={a.near ? 'font-semibold text-warning' : ''}>{a.figure}</span>{a.limits && a.has > 0 && ` · ${a.limits}`}{a.has > 0 && measure === 'mem' && n.noLimit > 0 && `, ${n.noLimit} without`}</div>
    </div>
  )
}

function Folded({ ctx, pods, label }) {
  const [open, setOpen] = useState(false)
  const show = open || pods.some((p) => ctx.filters.pod === p.obj.name)
  if (!pods.length) return null
  return (
    <>
      <button type="button" aria-expanded={show} onClick={() => setOpen(!show)} className={`flex items-center gap-1 rounded px-1 py-0.5 text-[11px] text-muted hover:text-fg ${ring}`}><Icon.Chevron size={10} aria-hidden="true" className={show ? '' : '-rotate-90'} />{label}</button>
      {show && pods.map((p) => <PodChip key={`${p.obj.ns}/${p.obj.name}`} ctx={ctx} p={p} />)}
    </>
  )
}

export function NodeColumn({ ctx, n }) {
  const { own, done, system } = halves(n)
  const on = !!n.name && ctx.filters.node === n.name
  const none = !n.name
  return (
    <section aria-label={none ? 'Pods with no node' : `Node ${n.name}`} data-ops-node={n.name || 'none'} className={`min-w-0 rounded-xl border bg-surface2/40 p-2 ${on ? 'border-primary ring-1 ring-primary' : ''} ${none || n.tone === 'bad' || n.tone === 'none' ? 'border-dashed' : ''}`}>
      <div className="flex items-center gap-2 px-0.5">
        {none ? <h3 className="text-[13px] font-semibold">No node</h3>
          : <button type="button" aria-pressed={on} title={`${n.name}. Show only what runs here`} onClick={() => ctx.setFilter('node', n.name)} className={`min-w-0 truncate rounded text-left text-[13px] font-semibold hover:underline ${ring}`}>{n.short || n.name}</button>}
        <Tone tone={n.tone || (n.ready ? 'good' : 'bad')} className="ml-auto shrink-0 text-[11px]">{none ? count((n.pods || []).length, 'pod') : n.state || (n.ready ? 'Ready' : 'Not ready')}</Tone>
      </div>
      <div className="px-0.5">
        {n.note && <div className="text-[11px] text-muted first-letter:uppercase">{n.note}</div>}
        <Measure n={n} measure="mem" /><Measure n={n} measure="cpu" />
        {n.machine && <div className="text-[11px] text-muted">A K3D node: it reports the whole machine, which it shares with the others.</div>}
      </div>
      <div className="mt-2 space-y-1">
        {own.map((p) => <PodChip key={`${p.obj.ns}/${p.obj.name}`} ctx={ctx} p={p} />)}
        <Folded ctx={ctx} pods={done} label={`${count(done.length, 'finished pod')}`} />
        <Folded ctx={ctx} pods={system} label={`${count(system.length, 'system pod')}`} />
        {n.others > 0 && <div className="px-1 text-[11px] text-muted">{count(n.others, 'pod')} of other clusters, counted above</div>}
        {!own.length && !done.length && !system.length && !n.others && <div className="px-1 text-[11px] text-muted">No pods.</div>}
      </div>
    </section>
  )
}

export function NodesBody({ ctx, nodes, notes }) {
  if (!nodes.length) return <Nothing>No node and no pod is in this capture.</Nothing>
  const cols = nodes.length > 1 ? { gridTemplateColumns: `repeat(auto-fit, minmax(${nodes.length > 2 ? 170 : 210}px, 1fr))` } : undefined
  return (
    <>
      <div className="grid items-start gap-2.5 p-3" style={cols}>{nodes.map((n) => <NodeColumn key={n.name || 'none'} ctx={ctx} n={n} />)}</div>
      {notes.length > 0 && (
        <ul className="space-y-1 px-4 pb-3 text-xs">
          {notes.map((x) => (
            <li key={x.text} className="flex gap-2">
              <span className="pt-1"><Dot tone={x.tone} /></span>
              <span className={x.tone === 'none' ? 'text-muted' : ''}>{x.tone === 'bad' && <span className="sr-only">Failing: </span>}{x.text}{x.cite?.file && <> <button type="button" className="text-primary hover:underline" onClick={() => ctx.openFile(x.cite.file, x.cite.line || 0)}>Show where</button></>}</span>
            </li>
          ))}
        </ul>
      )}
    </>
  )
}

// The report has the columns and the notes as lines; the endpoint adds how much each note weighs.
export default function NodesBoard({ ctx }) {
  const { data } = useTab(ctx, 'nodes')
  const nodes = data?.nodes || ctx.report?.nodes || []
  const notes = data?.notes || (ctx.report?.nodesNote || '').split('\n').filter(Boolean).map((text) => ({ text, tone: 'none' }))
  const set = ctx.filters.pod || ctx.filters.node
  return (
    <Panel title="Where everything runs" sub="One column per node. Press a pod or a node to filter the whole page to it." pad={false}
      action={set ? <button type="button" className={`rounded text-xs text-primary hover:underline ${ring}`} onClick={() => { if (ctx.filters.pod) ctx.setFilter('pod', ''); if (ctx.filters.node) ctx.setFilter('node', '') }}>Show everything</button> : null}>
      <NodesBody ctx={ctx} nodes={nodes} notes={notes} />
    </Panel>
  )
}
