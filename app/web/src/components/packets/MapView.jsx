import { pktEdgeFilter, pktProtoText } from '../../lib/pktViews.js'

// MapView is the capture as a graph (spec 8.4): a node per host, drawn solid where a tap
// was and dashed where none was, and an edge per pair of hosts that talked, as wide as its
// traffic, with its exchanges and errors from /overview. An edge is a button: it filters
// every view to that pair, and pressing it again clears the filter. The same edges are
// listed under the drawing, for reading and for the keyboard.
export function MapView({ model, filter, onFilter }) {
  if (!model) return <div className="h-24 animate-pulse rounded-lg bg-surface2" />
  if (!model.nodes.length) return <div className="rounded-lg border bg-bg px-3 py-6 text-center text-xs text-muted">No two hosts talked in this window.</div>
  const pick = (e) => onFilter?.(filter === pktEdgeFilter(e) ? '' : pktEdgeFilter(e))
  const NW = 150
  const NH = 46
  return (
    <div className="space-y-3">
      <p className="text-[11px] text-muted">An edge is as wide as its traffic. Click one to filter the views to that pair; click it again to clear.</p>
      <div className="overflow-x-auto rounded-lg border bg-bg">
        <svg viewBox={`0 0 ${model.w} ${model.h}`} className="mx-auto block w-full max-w-3xl" role="group" aria-label="Map of the hosts">
          {model.edges.map((e) => {
            if (e.x1 === undefined || e.x2 === undefined) return null
            const on = filter === pktEdgeFilter(e)
            const mx = (e.x1 + e.x2) / 2
            const my = (e.y1 + e.y2) / 2
            const color = e.errors ? 'var(--danger)' : 'var(--primary)'
            return (
              <g key={e.key} role="button" tabIndex={0} className="cursor-pointer focus:outline-none"
                aria-pressed={on}
                aria-label={`${e.aName} and ${e.bName}: ${e.exchanges} exchanges${e.errors ? `, ${e.errors} errors` : ''}. ${on ? 'Clear the filter' : 'Filter to this pair'}`}
                onClick={() => pick(e)}
                onKeyDown={(ev) => { if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); pick(e) } }}>
                <title>{`${e.aName} ⇄ ${e.bName}\n${pktProtoText(e.protos)}`}</title>
                <line x1={e.x1} y1={e.y1} x2={e.x2} y2={e.y2} stroke="transparent" strokeWidth={16} />
                <line x1={e.x1} y1={e.y1} x2={e.x2} y2={e.y2} stroke={color} strokeWidth={e.width}
                  strokeOpacity={on ? 1 : 0.55} strokeLinecap="round" />
                <rect x={mx - 62} y={my - 11} width={124} height={22} rx={6} fill="var(--surface)"
                  stroke={on ? 'var(--primary)' : 'var(--border)'} strokeWidth={on ? 2 : 1} />
                <text x={mx} y={my + 4} textAnchor="middle" fontSize="11" fill={e.errors ? 'var(--danger)' : 'var(--fg)'}>
                  {`${e.exchanges} exch.${e.errors ? ` · ✕ ${e.errors} err` : ''}`}
                </text>
              </g>
            )
          })}
          {model.nodes.map((n) => (
            <g key={n.ip}>
              <title>{`${n.name} (${n.ip})${n.tapped ? `, tap ${n.tap}` : ', not tapped'}`}</title>
              <rect x={n.x - NW / 2} y={n.y - NH / 2} width={NW} height={NH} rx={12} fill="var(--surface)"
                stroke={n.tapped ? 'var(--primary)' : 'var(--muted)'} strokeWidth={n.tapped ? 1.5 : 1}
                strokeDasharray={n.tapped ? undefined : '5 4'} />
              <text x={n.x} y={n.y - 3} textAnchor="middle" fontSize="13" fontWeight="600" fill="var(--fg)">{n.name}</text>
              <text x={n.x} y={n.y + 13} textAnchor="middle" fontSize="10" fill={n.tapped ? 'var(--success)' : 'var(--warning)'}>
                {n.tapped ? `tapped · ${n.tap}` : 'not tapped'}
              </text>
            </g>
          ))}
        </svg>
      </div>
      <ul className="grid grid-cols-1 gap-1.5 sm:grid-cols-2" aria-label="Pairs of hosts">
        {model.edges.map((e) => {
          const on = filter === pktEdgeFilter(e)
          return (
            <li key={e.key}>
              <button type="button" aria-pressed={on} onClick={() => pick(e)}
                className={`w-full rounded-md border px-2 py-1.5 text-left text-xs ${on ? 'border-primary bg-primary/10' : 'bg-bg hover:bg-surface2'}`}>
                <span className="font-medium">{e.aName} ⇄ {e.bName}</span>
                <span className="text-muted"> · {e.exchanges} exchange{e.exchanges === 1 ? '' : 's'}</span>
                {e.errors > 0
                  ? <span className="text-danger"> · <span aria-hidden="true">✕ </span>{e.errors} error{e.errors === 1 ? '' : 's'}</span>
                  : <span className="text-muted"> · no errors</span>}
                <span className="block truncate text-[11px] text-muted">{pktProtoText(e.protos)}</span>
              </button>
            </li>
          )
        })}
      </ul>
    </div>
  )
}
