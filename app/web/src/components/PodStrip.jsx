import { Icon } from './Icons.jsx'
import { DOT } from './LiveOverlay.jsx'
import { POD_HEAD, POD_ROW, POD_W, podCols } from '../lib/k8sMembers.js'

// PodStrip is a Kubernetes frame's database pods, under the frame (lib/k8sMembers.js says which
// pods and how healthy). The colour is never alone: each pod says its phase and how many of its
// containers are ready, and the dot's tooltip spells it out. The header opens the cluster in
// Kubernetes States, a pod opens it on that pod.
const WORD = { ok: 'ready', warn: 'not ready yet', down: 'failed' }

export function PodStrip({ pods, frame, namespace, onOpen }) {
  const cols = podCols(frame.w)
  return (
    <div className="overflow-hidden rounded-lg border bg-surface text-[11px] shadow-sm" style={{ width: Math.max(frame.w, POD_W) }}
      onPointerDown={(e) => e.stopPropagation()} data-pod-strip="">
      <button type="button" onClick={() => onOpen()} title={`Open this cluster in Kubernetes States (namespace ${namespace})`}
        className="flex w-full items-center gap-2 bg-surface2 px-2 text-left font-semibold text-muted hover:text-fg" style={{ height: POD_HEAD }}>
        <span className="shrink-0"><Icon.Kubernetes size={12} /></span>
        {/* One line at any frame width: the count stays with its label, the namespace gives
            way first (it is in the tooltip too), and on a one-node frame the link is short. */}
        <span className="shrink-0 whitespace-nowrap text-[10px] tracking-wide">DATABASE PODS · {pods.length}</span>
        <span className="min-w-0 truncate font-normal" title={`namespace ${namespace}`}>{namespace}</span>
        <span className="ml-auto shrink-0 whitespace-nowrap font-normal">{frame.w < 360 ? 'States →' : 'Kubernetes States →'}</span>
      </button>
      <div className="grid gap-1 p-1" style={{ gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))` }}>
        {pods.map((p) => (
          <button key={p.name} type="button" onClick={() => onOpen(p)} data-pod-health={p.health}
            title={`${p.name}: ${p.phase}, ${p.ready} containers ready — ${WORD[p.health]}`}
            className="flex min-w-0 items-center gap-1.5 rounded-md border px-1.5 text-left hover:bg-surface2"
            style={{ height: POD_ROW - 4, borderColor: p.health === 'ok' ? undefined : DOT[p.health] }}>
            <span className="h-2 w-2 shrink-0 rounded-full" style={{ background: DOT[p.health] }} aria-hidden="true" />
            <span className="min-w-0 flex-1 truncate font-mono text-fg">{p.name}</span>
            <span className="shrink-0 tabular-nums text-muted">{p.ready}</span>
          </button>
        ))}
      </div>
    </div>
  )
}
