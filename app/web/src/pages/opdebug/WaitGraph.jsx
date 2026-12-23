import { useId, useMemo } from 'react'
import { BOX, clip, layoutWaits, toneOf, waitGraph, waitLines } from '../../lib/opdGoroutines.js'

// WaitGraph: who waits on whom in a snapshot, read left to right. Props: { snap, selected, onOpen }.
// The boxes and lines are an SVG; a goroutine's box has a real button over it, and the same graph
// stands under it in sentences.

const SIDE = { danger: 'stroke-danger', warn: 'stroke-warning', ok: 'stroke-success', quiet: 'stroke-border' }

export default function WaitGraph({ snap, selected, onOpen }) {
  const { lay, lines } = useMemo(() => { const g = waitGraph(snap); return { lay: layoutWaits(g), lines: waitLines(g) } }, [snap])
  const arrow = useId().replace(/[^\w-]/g, '')
  if (!lay.nodes.length) return <p className="px-4 py-3 text-xs text-muted">Nothing waits on anything else: no lock is held up and no answer is outstanding.</p>
  return (
    <div className="space-y-2 px-4 py-3">
      {lay.cycles.length > 0 && <p role="alert" className="rounded-lg border border-danger/40 bg-danger/10 px-2.5 py-1.5 text-xs text-danger"><span className="font-semibold">Deadlock.</span> They wait for each other in a circle, and none of them can go on. Only a restart of the operator ends it.</p>}
      <div className="overflow-x-auto pb-1">
        <div className="relative" style={{ width: lay.width, height: lay.height }}>
          <svg width={lay.width} height={lay.height} viewBox={`0 0 ${lay.width} ${lay.height}`} aria-hidden="true" className="absolute inset-0 text-muted">
            <defs><marker id={arrow} viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto"><path d="M0 0.5L7.5 4L0 7.5z" fill="currentColor" /></marker></defs>
            {lay.edges.map((e) => <path key={`${e.from}>${e.to}`} d={e.d} fill="none" stroke="currentColor" strokeWidth="1.4" strokeDasharray={e.loop ? '4 3' : undefined} markerEnd={`url(#${arrow})`}><title>{e.text}</title></path>)}
            {lay.nodes.map((n) => {
              const last = n.kind === 'peer'
              const on = n.kind === 'go' && n.go === selected
              return (
                <g key={n.id} data-node={n.id}>
                  <rect x={n.x + 0.75} y={n.y + 0.75} width={BOX.w - 1.5} height={BOX.h - 1.5} rx={n.kind === 'lock' ? 3 : 9} strokeWidth={on ? 2 : 1.3} strokeDasharray={n.kind === 'lock' ? '3 2' : undefined}
                    className={`${last ? 'fill-warning/10' : on ? 'fill-primary/10' : 'fill-surface'} ${on ? 'stroke-primary' : SIDE[n.tone] || SIDE.quiet}`} />
                  <text x={n.x + 11} y={n.y + 21} fontSize="12" fontWeight="600" className="fill-fg">{clip(n.title, BOX.w - 20, 6.6)}</text>
                  <text x={n.x + 11} y={n.y + 37} fontSize="11" className={n.tone === 'danger' ? 'fill-danger' : n.tone === 'warn' ? 'fill-warning' : 'fill-muted'}>{clip(n.sub, BOX.w - 20, 5.8)}</text>
                </g>
              )
            })}
          </svg>
          {onOpen && lay.nodes.filter((n) => n.kind === 'go').map((n) => (
            <button key={n.id} type="button" aria-label={`Open the stack of ${n.title}`} aria-pressed={n.go === selected} title={[n.title, n.object, n.sub, toneOf(n.tone).word].filter(Boolean).join(', ')} onClick={() => onOpen(n.go)}
              className="absolute rounded-lg hover:bg-fg/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary" style={{ left: n.x, top: n.y, width: BOX.w, height: BOX.h }} />
          ))}
        </div>
      </div>
      <details className="text-xs text-muted" open={lay.width > 900 || undefined}>
        <summary className="cursor-pointer text-primary">In words</summary>
        <ul className="mt-1 list-disc space-y-0.5 pl-4">{lines.map((l) => <li key={l}>{l}</li>)}</ul>
      </details>
    </div>
  )
}
