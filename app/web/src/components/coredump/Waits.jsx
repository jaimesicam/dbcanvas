// Waits.jsx — "Who waits on whom" (spec section 6): the merged wait-for graph as one tree per
// root, roots widest first. A row under a row waits for it. Filters by kind (chips) and by table
// or session (text); every row says its kind in words, how long, and how many wait behind it.

import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { inputCls } from '../ui.jsx'
import { Hint } from '../Tooltip.jsx'
import { KindChip } from './Sections.jsx'
import { waitTree, flattenTree, nodeRef, rootLine, sinceAt } from '../../lib/coreModel.js'

// focusRoot: a root's id an investigation's item links to: its line and its row are scrolled to
// and lit, and onReached says so (once the graph has it, or has come in without it).
export function WaitTree({ graph, now, onOpen, onEvidence, compact = false, maxRows, rootAction, focusRoot = '', onReached }) {
  const tree = useMemo(() => waitTree(graph), [graph])
  const rootLi = useRef({})
  const lit = focusRoot
  useEffect(() => {
    if (!focusRoot || !graph) return
    rootLi.current[focusRoot]?.scrollIntoView?.({ block: 'center', behavior: 'smooth' })
    onReached?.()
  }, [focusRoot, graph]) // eslint-disable-line react-hooks/exhaustive-deps
  const [kind, setKind] = useState('all')
  const [text, setText] = useState('')
  const [collapsed, setCollapsed] = useState(() => new Set())
  const kinds = graph?.filters?.kinds?.length ? graph.filters.kinds : tree.kinds
  const rows = useMemo(() => flattenTree(tree.roots, { collapsed, kind, text }), [tree, collapsed, kind, text])
  const shown = maxRows ? rows.slice(0, maxRows) : rows
  const toggle = (key) => setCollapsed((p) => { const n = new Set(p); if (n.has(key)) n.delete(key); else n.add(key); return n })
  const counts = useMemo(() => {
    const c = {}
    const walk = (r) => { c[r.kind] = (c[r.kind] || 0) + 1; r.children.forEach(walk) }
    tree.roots.forEach(walk)
    return c
  }, [tree])

  if (!graph) return <p className="text-xs text-muted" role="status">Reading the wait graph…</p>
  if (tree.roots.length === 0) {
    return (
      <p className="text-xs text-muted">
        Nothing waits on anything else that the readers so far could see{typeof graph.idle === 'number' ? ` (${graph.idle} ${graph.idle === 1 ? 'thread or session, none' : 'threads and sessions, none'} waiting on another)` : graph.idle ? `. ${graph.idle}` : ''}. The graph grows as readers finish: run the
        sessions, locks and system-call readers to add to it.
      </p>
    )
  }

  return (
    <div className="space-y-3">
      {!compact && (
        <ul className="space-y-1 text-xs">
          {tree.roots.map((r, i) => (
            <li key={r.key} ref={(el) => { rootLi.current[r.id] = el }} data-root={r.id} aria-current={lit === r.id ? 'true' : undefined}
              className={`flex gap-2 ${lit === r.id ? '-mx-1 rounded bg-primary/10 px-1 ring-2 ring-primary/40' : ''}`}>
              <span className="shrink-0 font-mono text-muted">Root {i + 1}</span>
              <span className="text-fg">{rootLine(r, graph.total)}</span>
              {rootAction && <span className="ml-auto shrink-0">{rootAction(r)}</span>}
            </li>
          ))}
        </ul>
      )}
      {tree.cycles.length > 0 && (
        <div role="alert" className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-xs text-danger">
          <span className="font-semibold">Deadlock:</span>{' '}
          {tree.cycles.map((c, i) => <span key={i} className="font-mono">{c.join(' → ')}{i < tree.cycles.length - 1 ? '; ' : ''}</span>)}
          {' '}— no SHOW command shows a mutex deadlock; the core does.
        </div>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <div role="group" aria-label="Show waits of one kind" className="flex flex-wrap gap-1.5">
          {['all', ...kinds].map((k) => (
            <button key={k} type="button" aria-pressed={kind === k} onClick={() => setKind(k)}
              className={`rounded-full border px-2.5 py-1 text-[11px] transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40 ${
                kind === k ? 'border-primary bg-primary/15 font-semibold text-primary' : 'text-fg hover:bg-surface2'}`}>
              {kind === k && <Icon.Check size={10} className="mr-1 inline" aria-hidden="true" />}
              {k === 'all' ? 'All waits' : k}{k !== 'all' && counts[k] ? <span className="ml-1 text-muted">{counts[k]}</span> : null}
            </button>
          ))}
        </div>
        {!compact && (
          <label className="ml-auto flex items-center gap-1.5 text-xs text-muted">
            <Icon.Search size={13} aria-hidden="true" />
            <span className="sr-only">Filter by table or session</span>
            <input type="search" value={text} onChange={(e) => setText(e.target.value)} placeholder="table or session"
              className={`${inputCls} w-48 py-1 text-xs`} />
          </label>
        )}
      </div>
      <div className="overflow-x-auto">
        <table className="w-full border-collapse text-xs">
          <caption className="sr-only">Who waits on whom. A row under a row waits for it.</caption>
          <thead>
            <tr className="border-b text-left text-[11px] text-muted">
              <th scope="col" className="px-2 py-1.5 font-medium">Waits on</th>
              <th scope="col" className="px-2 py-1.5 font-medium">Who</th>
              <th scope="col" className="px-2 py-1.5 font-medium">Doing</th>
              <th scope="col" className="px-2 py-1.5 font-medium">The thing waited for</th>
              <th scope="col" className="px-2 py-1.5 text-right font-medium">Since</th>
              <th scope="col" className="px-2 py-1.5 text-right font-medium">Behind it</th>
            </tr>
          </thead>
          <tbody>
            {shown.map((r) => {
              const ref = nodeRef(r.node)
              const at = sinceAt(r.since, now)
              return (
                <tr key={r.key} data-root={r.depth === 0 ? r.id : undefined}
                  className={`border-b align-top last:border-0 ${r.depth === 0 && lit === r.id ? 'bg-primary/10' : r.depth === 0 ? 'bg-surface2/50' : ''} ${r.context ? 'opacity-55' : ''}`}>
                  <td className="px-2 py-1.5">
                    <KindChip kind={r.kind} />
                    {r.context && <span className="sr-only"> (shown as the path to a match)</span>}
                  </td>
                  <td className="px-2 py-1.5">
                    <span className="flex items-start gap-1" style={{ paddingLeft: r.depth * 16 }}>
                      {r.children.length > 0 && !r.also ? (
                        <button type="button" aria-expanded={r.open} onClick={() => toggle(r.key)}
                          aria-label={`${r.open ? 'Fold' : 'Unfold'} the ${r.behind} behind ${r.node.label}`}
                          className="mt-0.5 rounded p-0.5 text-muted hover:bg-surface2 hover:text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
                          <Icon.Chevron size={11} className={`transition-transform ${r.open ? '' : '-rotate-90'}`} />
                        </button>
                      ) : <span aria-hidden="true" className="w-[19px] shrink-0 text-center text-muted">{r.depth > 0 ? '└' : ''}</span>}
                      <span className="min-w-0">
                        {ref && onOpen ? (
                          <button type="button" onClick={() => onOpen(ref)}
                            title={ref.kind === 'session' ? 'Open this session' : 'Open its stack'}
                            className="font-semibold text-fg underline decoration-dotted underline-offset-2 hover:text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
                            {r.node.label}
                          </button>
                        ) : <span className="font-semibold text-fg">{r.node.label}</span>}
                        {r.node.sub && <span className="ml-1 text-muted">{r.node.sub}</span>}
                        {r.also && <span className="ml-1 text-[10px] text-muted">(also above)</span>}
                        {r.cycle && <span className="ml-1 text-[10px] font-semibold text-danger">cycle</span>}
                      </span>
                    </span>
                  </td>
                  <td className="max-w-[18rem] break-words px-2 py-1.5 font-mono text-[11px]">{r.node.doing || ''}</td>
                  <td className="max-w-[20rem] break-words px-2 py-1.5">
                    {r.object}
                    {r.evidence && onEvidence && (
                      <button type="button" onClick={() => onEvidence(r.evidence)}
                        className="ml-1 font-mono text-[10px] text-muted underline decoration-dotted hover:text-primary">{r.evidence}</button>
                    )}
                  </td>
                  <td className="whitespace-nowrap px-2 py-1.5 text-right font-mono">
                    {r.since != null ? (at ? <Hint text={`since ${at}, counted back from the core's now`}><span tabIndex={0}>{r.since} s</span></Hint> : `${r.since} s`) : ''}
                  </td>
                  <td className="px-2 py-1.5 text-right font-mono">{r.behind}</td>
                </tr>
              )
            })}
          </tbody>
        </table>
      </div>
      {maxRows && rows.length > maxRows && <p className="text-[11px] text-muted">{rows.length - maxRows} more rows on the Waits tab.</p>}
      {graph.idle > 0 && !compact && <p className="text-[11px] text-muted">{graph.idle} more with no wait in or out are not listed.</p>}
    </div>
  )
}
