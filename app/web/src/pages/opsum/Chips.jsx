import { Icon } from '../../components/Icons.jsx'

// Chips: what the page is narrowed to. They stay across tabs, and in the address.

// chipChoices lists what each chip can be set to in this capture.
export function chipChoices(report) {
  const pods = (report.nodes || []).flatMap((n) => (n.pods || []).map((p) => ({ ...p, node: n.name })))
  const ns = new Set([...report.clusters.map((c) => c.ns), ...pods.map((p) => p.obj.ns), ...report.problems.flatMap((p) => [p.obj?.ns, ...(p.objs || []).map((o) => o.ns)])].filter(Boolean))
  return {
    ns: [...ns].sort(),
    node: (report.nodes || []).map((n) => n.name).filter(Boolean),
    pod: pods.filter((p) => !p.system).map((p) => p.obj.name).sort(),
    severity: ['critical', 'warning', 'note'].filter((s) => report.problems.some((p) => p.severity === s) || report.findings?.some((f) => f.severity === s)),
  }
}

const NAMES = { ns: ['Namespace', 'every namespace'], node: ['Node', 'every node'], pod: ['Pod', 'every pod'], severity: ['Severity', 'every severity'] }

function Chip({ name, value, choices, onChange }) {
  const [label, all] = NAMES[name]
  const list = value && !choices.includes(value) ? [value, ...choices] : choices
  return (
    <span className={`inline-flex items-center gap-1 rounded-full border py-0.5 pl-2.5 pr-1 text-xs ${value ? 'border-primary/40 bg-primary/10 text-fg' : 'text-muted'}`}>
      <label className="inline-flex items-center gap-1">{label}
        <select value={value} onChange={(e) => onChange(e.target.value)} className="max-w-52 cursor-pointer truncate rounded bg-transparent py-0.5 text-xs font-medium text-fg outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
          <option value="">{all}</option>
          {list.map((v) => <option key={v} value={v}>{v}</option>)}
        </select>
      </label>
      {value && <button type="button" aria-label={`Show ${all}`} title={`Show ${all}`} onClick={() => onChange('')} className="rounded-full p-0.5 text-muted hover:bg-surface2 hover:text-fg"><Icon.Close size={11} /></button>}
    </span>
  )
}

export default function Chips({ ctx }) {
  const { filters, report } = ctx
  const c = chipChoices(report)
  const on = Object.keys(NAMES).filter((k) => filters[k])
  // A chip that can say only one thing says nothing.
  const show = Object.keys(NAMES).filter((k) => filters[k] || (c[k].length > 1 && (k !== 'severity' || ctx.tab !== 'overview'))) // the Overview has its own pills for severity
  if (!show.length) return null
  return (
    <div role="group" aria-label="Show only" className="flex flex-wrap items-center gap-2">
      <span className="text-xs text-muted">Show</span>
      {show.map((k) => <Chip key={k} name={k} value={filters[k]} choices={c[k]} onChange={(v) => ctx.setFilter(k, v)} />)}
      {on.length > 0 && <button type="button" className="text-xs font-medium text-primary hover:underline" onClick={ctx.clearFilters}>Show everything</button>}
    </div>
  )
}
