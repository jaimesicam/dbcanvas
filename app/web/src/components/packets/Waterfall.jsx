import { useRef } from 'react'
import { pktMs, pktOutcome, pktProtoColor, pktTicks, pktTickLabel, pktLabelText } from '../../lib/pktViews.js'
import { moveRowFocus } from './Ladder.jsx'

// Waterfall is the capture on one time axis (spec 8.3): a row per chain, its exchanges
// under it as bars nested by depth, each as long as it took. A chain row opens the chain
// panel, an exchange row its first frame.
export function Waterfall({ model, onOpenChain, onPickRow, selectedKey, chainId, onClose }) {
  const box = useRef(null)
  if (!model) return <div className="h-24 animate-pulse rounded-lg bg-surface2" />
  if (!model.rows.length) return <div className="rounded-lg border bg-bg px-3 py-6 text-center text-xs text-muted">No chain matches.</div>
  const ticks = pktTicks(model.spanMs, 6)
  const pct = (ms) => (model.spanMs > 0 ? (ms / model.spanMs) * 100 : 0)
  return (
    <div className="overflow-x-auto rounded-lg border">
      <div className="min-w-[640px]">
        <div className="grid grid-cols-[minmax(0,20rem)_minmax(0,1fr)_6rem] gap-2 border-b bg-surface2 px-2 py-1.5">
          <span className="text-[10px] uppercase tracking-wide text-muted">Chain and its exchanges</span>
          <span className="relative h-4" aria-label={`Time axis, ${pktTickLabel(model.spanMs)} in all`}>
            {ticks.map((t) => (
              <span key={t} className="absolute -translate-x-1/2 font-mono text-[10px] text-muted" style={{ left: `${Math.min(100, pct(t))}%` }}>
                {pktTickLabel(t)}
              </span>
            ))}
          </span>
          <span className="text-right text-[10px] uppercase tracking-wide text-muted">took</span>
        </div>
        <div ref={box} role="list" aria-label="Waterfall"
          onKeyDown={(e) => { if (!moveRowFocus(box.current, e) && e.key === 'Escape') onClose?.() }}>
          {model.rows.map((r) => {
            const out = pktOutcome(r.outcome)
            const chain = r.kind === 'chain'
            const sel = r.key === selectedKey || (chain && chainId === r.chain)
            const color = out.error ? 'var(--danger)' : pktProtoColor(r.proto)
            return (
              <div key={r.key} role="listitem">
                <button type="button" data-prow aria-pressed={sel}
                  aria-label={`${chain ? 'Chain' : r.proto} ${r.label}${out.error ? `, ${out.word}` : ''}, took ${pktMs(r.durMs)}`}
                  title={`${r.label}${r.from ? `\n${r.from} → ${r.to}` : ''}${r.weak ? '\nweak link: the parent is a guess' : ''}`}
                  onClick={() => (chain ? onOpenChain?.(r.chain) : onPickRow?.(r))}
                  className={`grid w-full grid-cols-[minmax(0,20rem)_minmax(0,1fr)_6rem] items-center gap-2 border-b px-2 py-1 text-left focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary ${sel ? 'bg-primary/10' : chain ? 'bg-surface2/60 hover:bg-surface2' : 'hover:bg-surface2'}`}>
                  <span className={`truncate text-xs ${chain ? 'font-semibold' : ''}`} style={{ paddingLeft: `${(r.depth || 0) * 12}px` }}>
                    {!chain && <b style={{ color: pktProtoColor(r.proto) }}>{r.proto} </b>}
                    <span className={out.error ? 'text-danger' : ''}>{chain ? r.label : pktLabelText(r.proto, r.label)}</span>
                    {out.error && <span className="font-semibold text-danger"> <span aria-hidden="true">{out.mark}</span> {out.word}</span>}
                    {chain && r.findings > 0 && <span className="font-normal text-muted"> · {r.findings} finding{r.findings === 1 ? '' : 's'}</span>}
                  </span>
                  <span className="relative block h-3 rounded bg-surface2">
                    <span className="absolute inset-y-0 rounded" aria-hidden="true"
                      style={{ left: `${r.left}%`, width: `${r.width}%`, minWidth: 3, background: color, opacity: chain ? 0.55 : 1,
                        outline: r.weak ? '1px dashed var(--fg)' : undefined }} />
                  </span>
                  <span className={`whitespace-nowrap text-right font-mono text-xs ${r.durMs >= 100 ? 'font-semibold text-warning' : 'text-muted'}`}>{r.durMs > 0 ? pktMs(r.durMs) : ''}</span>
                </button>
              </div>
            )
          })}
        </div>
      </div>
    </div>
  )
}
