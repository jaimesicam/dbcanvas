import { useState } from 'react'
import { StatusPill, runStatus } from './StatusPill.jsx'
import { Time } from '../lib/time.js'
import { EmptyState } from './ui.jsx'
import { getSharedTarget } from '../lib/sharedTarget.js'

// RunHistory — the runs of a tool (Benchmark, Query Runner) as a list, and two of them compared:
// pick two and every figure is set side by side with how it moved, in words and an arrow as well
// as colour. The same list in every tool that runs something repeatable, because "did that change
// help?" is the question all of them get asked.
//
// runs: [{ id, at, title, sub, status, stack: { id, name }, metrics: { key: number } }], newest first.
// metrics: [{ key, label, unit, better: 'higher' | 'lower', digits, optional }], what to compare;
// an optional one is left out of a comparison where neither run has it.
// compareExtra(a, b): more to show under the two runs' figures (Benchmark's throughput chart).
//
// Runs are kept across restarts, so the list soon holds more than one stack's: with two or
// more it can be narrowed to one, and starts on the stack of the node being worked on.

// change is how b moved from a, for a metric: { pct, dir: 'better' | 'worse' | 'same' }.
export function change(a, b, better = 'higher') {
  if (a == null || b == null || !isFinite(a) || !isFinite(b)) return null
  if (a === 0) return { pct: b === 0 ? 0 : null, dir: b === 0 ? 'same' : (b > 0) === (better === 'higher') ? 'better' : 'worse' }
  const pct = ((b - a) / Math.abs(a)) * 100
  if (Math.abs(pct) < 1) return { pct, dir: 'same' }
  return { pct, dir: (pct > 0) === (better === 'higher') ? 'better' : 'worse' }
}

const fmt = (v, m) => (v == null || !isFinite(v) ? '—' : `${Number(v).toFixed(m.digits ?? (Math.abs(v) >= 100 ? 0 : 1))}${m.unit ? ` ${m.unit}` : ''}`)

// runStacks is the stacks a list of runs was made on, each once, with how many runs.
export function runStacks(runs) {
  const by = new Map()
  for (const r of runs) {
    if (!r.stack?.id) continue
    const s = by.get(r.stack.id) || { id: r.stack.id, name: r.stack.name || `Stack ${r.stack.id}`, n: 0 }
    s.n++
    by.set(r.stack.id, s)
  }
  return [...by.values()]
}

export function RunHistory({ runs, metrics, empty, compareExtra }) {
  const [picked, setPicked] = useState([]) // ids, at most two, in the order picked
  const [stack, setStack] = useState(() => getSharedTarget()?.stackId ?? 'all')
  const toggle = (id) => setPicked((p) => (p.includes(id) ? p.filter((x) => x !== id) : [...p, id].slice(-2)))
  if (!runs.length) return empty || <EmptyState title="No runs yet" />
  const stacks = runStacks(runs)
  const on = stacks.length > 1 && stacks.some((s) => s.id === stack) ? stack : 'all'
  const shown = on === 'all' ? runs : runs.filter((r) => r.stack?.id === on)
  const [a, b] = picked.map((id) => runs.find((r) => r.id === id)).filter(Boolean)
  return (
    <div className="space-y-3">
      {stacks.length > 1 && (
        <div role="radiogroup" aria-label="Runs on" className="flex flex-wrap items-center gap-1.5 text-xs">
          {[{ id: 'all', name: 'All stacks', n: runs.length }, ...stacks].map((s) => (
            <button key={s.id} type="button" role="radio" aria-checked={on === s.id} onClick={() => setStack(s.id)}
              className={`rounded-full border px-2.5 py-1 ${on === s.id ? 'border-primary/50 bg-primary/10 text-fg' : 'text-muted hover:text-fg'}`}>
              {s.name} <span className="font-mono">{s.n}</span>
            </button>
          ))}
        </div>
      )}
      <ul className="space-y-1.5">
        {shown.map((r) => {
          const st = runStatus(r.status)
          const on = picked.includes(r.id)
          return (
            <li key={r.id} className={`flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border px-3 py-2 text-sm ${on ? 'border-primary/50 bg-primary/5' : 'bg-bg'}`}>
              <input type="checkbox" checked={on} onChange={() => toggle(r.id)} aria-label={`Compare ${r.title}`} />
              <StatusPill tone={st.tone} label={st.label} />
              <span className="font-medium">{r.title}</span>
              {r.sub && <span className="min-w-0 flex-1 truncate text-muted">{r.sub}</span>}
              <span className="ml-auto flex items-center gap-3 text-xs text-muted">
                {metrics.slice(0, 2).map((m) => <span key={m.key}><span className="font-mono text-fg">{fmt(r.metrics?.[m.key], m)}</span> {m.label.toLowerCase()}</span>)}
                <Time at={r.at} format="short" />
              </span>
            </li>
          )
        })}
      </ul>
      {picked.length === 1 && <p className="text-xs text-muted">Pick one more run to compare it with.</p>}
      {a && b && <RunCompare a={a} b={b} metrics={metrics} />}
      {a && b && compareExtra?.(a, b)}
    </div>
  )
}

const DIR = { better: ['text-success', '▲', 'better'], worse: ['text-danger', '▼', 'worse'], same: ['text-muted', '=', 'about the same'] }

// RunCompare is two runs side by side: A is the one picked first, B the second.
export function RunCompare({ a, b, metrics }) {
  return (
    <table className="w-full text-sm">
      <caption className="mb-1 text-left text-xs text-muted">A: {a.title} · B: {b.title}</caption>
      <thead>
        <tr className="border-b text-left text-xs text-muted">
          <th scope="col" className="py-1.5 pr-3">Figure</th>
          <th scope="col" className="py-1.5 pr-3 text-right">A</th>
          <th scope="col" className="py-1.5 pr-3 text-right">B</th>
          <th scope="col" className="py-1.5 text-right">B against A</th>
        </tr>
      </thead>
      <tbody>
        {metrics.filter((m) => !m.optional || a.metrics?.[m.key] != null || b.metrics?.[m.key] != null).map((m) => {
          const c = change(a.metrics?.[m.key], b.metrics?.[m.key], m.better)
          const [cls, arrow, word] = c ? DIR[c.dir] : ['text-muted', '', '']
          return (
            <tr key={m.key} className="border-b last:border-0">
              <th scope="row" className="py-1.5 pr-3 text-left font-normal">{m.label}</th>
              <td className="py-1.5 pr-3 text-right font-mono">{fmt(a.metrics?.[m.key], m)}</td>
              <td className="py-1.5 pr-3 text-right font-mono">{fmt(b.metrics?.[m.key], m)}</td>
              <td className={`py-1.5 text-right text-xs ${cls}`}>
                {c ? <>{arrow} {c.pct == null ? '' : `${c.pct > 0 ? '+' : ''}${c.pct.toFixed(1)}% · `}{word}</> : '—'}
              </td>
            </tr>
          )
        })}
      </tbody>
    </table>
  )
}
