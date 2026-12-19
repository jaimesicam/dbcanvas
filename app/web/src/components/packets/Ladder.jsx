import { useEffect, useMemo, useRef } from 'react'
import {
  pktLanePos, pktArrow, pktLadderKey, pktLadderT0, pktAt, pktMs, pktProtoColor, pktOutcome, pktWeakText, pktLabelText,
} from '../../lib/pktViews.js'

// Ladder is the sequence view of a capture (spec 8.2): one lifeline per host in path order
// (whoever asks first on the left), time running down, one row per chain, exchange,
// message or frame as /ladder returns them, each an arrow from the sender's lifeline to
// the receiver's. A chain row opens its chain in the chain panel and its caret shows its
// exchanges; any other row shows its first frame in the packet detail.
//
// Keyboard: ↑ ↓ Home End move between rows, → and ← open and close a chain, Enter opens,
// Esc closes the chain panel.

export const PKT_LEVELS = [
  ['chain', 'Chains'], ['exchange', 'Exchanges'], ['message', 'Messages'], ['frame', 'Frames'],
]

// moveRowFocus moves the focus between the buttons marked data-prow inside box.
export function moveRowFocus(box, e) {
  const keys = ['ArrowDown', 'ArrowUp', 'Home', 'End']
  if (!box || !keys.includes(e.key)) return false
  const rows = [...box.querySelectorAll('[data-prow]')]
  if (!rows.length) return false
  const at = rows.indexOf(document.activeElement)
  let next = at
  if (e.key === 'ArrowDown') next = Math.min(rows.length - 1, at + 1)
  if (e.key === 'ArrowUp') next = Math.max(0, at < 0 ? 0 : at - 1)
  if (e.key === 'Home') next = 0
  if (e.key === 'End') next = rows.length - 1
  e.preventDefault()
  rows[next]?.focus()
  rows[next]?.scrollIntoView?.({ block: 'nearest' })
  return true
}

export function Ladder({ data, level, setLevel, open, onToggle, onOpenChain, onPickRow, onClose, selectedKey,
  chainId, firstTs, exById, live = false }) {
  const box = useRef(null)
  const lifelines = data?.lifelines || []
  const rows = data?.rows || []
  const pos = useMemo(() => pktLanePos(lifelines), [lifelines])
  const t0 = pktLadderT0(rows, firstTs)
  const n = lifelines.length

  // When the chain panel closes, the focus goes back to the row that opened it.
  const prevChain = useRef(chainId)
  useEffect(() => {
    if (prevChain.current !== null && prevChain.current !== undefined && (chainId === null || chainId === undefined)) {
      const el = box.current?.querySelector(`[data-prow][data-chain="${prevChain.current}"]`)
      el?.focus?.()
    }
    prevChain.current = chainId
  }, [chainId])

  const onKeyDown = (e) => {
    if (moveRowFocus(box.current, e)) return
    if (e.key === 'Escape') { onClose?.(); return }
    const el = document.activeElement
    if (!el?.dataset || el.dataset.kind !== 'chain') return
    const cid = Number(el.dataset.chain)
    const isOpen = open.includes(cid)
    if ((e.key === 'ArrowRight' && !isOpen) || (e.key === 'ArrowLeft' && isOpen)) {
      e.preventDefault()
      onToggle?.(cid)
    }
  }

  const lanes = (
    <>
      {lifelines.map((l) => (
        <span key={l.ip} aria-hidden="true" className={`absolute inset-y-0 border-l ${l.tapped ? 'border-border' : 'border-dashed border-border'}`}
          style={{ left: `${pos[l.ip]}%` }} />
      ))}
    </>
  )

  return (
    <div>
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <span className="text-xs text-muted">Show</span>
        <div role="group" aria-label="Level" className="flex overflow-hidden rounded-lg border">
          {PKT_LEVELS.map(([id, label]) => (
            <button key={id} type="button" aria-pressed={level === id} onClick={() => setLevel(id)}
              className={`px-2.5 py-1 text-xs ${level === id ? 'bg-primary/15 font-semibold text-primary' : 'hover:bg-surface2'}`}>
              {label}
            </button>
          ))}
        </div>
        <span className="text-[11px] text-muted">
          Times in ms from the first packet · rows in time order{level === 'chain' ? ', a chain\u2019s exchanges depth first' : ''}
          {live && ' · following the live capture'}
        </span>
      </div>

      {!data ? (
        <div className="h-24 animate-pulse rounded-lg bg-surface2" />
      ) : rows.length === 0 ? (
        <div className="rounded-lg border bg-bg px-3 py-6 text-center text-xs text-muted">Nothing matches at this level.</div>
      ) : (
        <div className="overflow-x-auto rounded-lg border">
          <div className="min-w-[640px]">
            <div className="sticky top-0 z-10 grid grid-cols-[5.5rem_minmax(0,1fr)_6.5rem] border-b bg-surface2">
              <div className="px-3 py-2 text-[10px] uppercase tracking-wide text-muted" title="Milliseconds since the first packet">ms</div>
              <div className="grid py-2 text-center" style={{ gridTemplateColumns: `repeat(${Math.max(1, n)}, minmax(0, 1fr))` }}>
                {lifelines.map((l) => (
                  <div key={l.ip} className="min-w-0 px-1">
                    <div className="truncate text-xs font-semibold" title={l.ip}>{l.name || l.ip}</div>
                    <div className={`truncate text-[10px] ${l.tapped ? 'text-muted' : 'text-warning'}`}>
                      {l.tapped ? `tap ${l.tap}` : 'not tapped: seen from another tap'}
                    </div>
                  </div>
                ))}
              </div>
              <div className="px-3 py-2 text-right text-[10px] uppercase tracking-wide text-muted">took</div>
            </div>

            <div ref={box} role="list" aria-label={`Ladder, ${rows.length} rows`} onKeyDown={onKeyDown}>
              {rows.map((r, i) => {
                const key = pktLadderKey(r)
                const sel = key === selectedKey || (r.kind === 'chain' && chainId === r.chain)
                const out = pktOutcome(r.outcome)
                const at = pktAt(r.t, t0)
                const took = r.durMs > 0 ? pktMs(r.durMs) : ''
                const slow = r.durMs >= 100
                if (r.kind === 'chain') {
                  const isOpen = open.includes(r.chain)
                  return (
                    <div key={key} role="listitem"
                      className={`grid grid-cols-[5.5rem_minmax(0,1fr)_6.5rem] items-center border-b ${sel ? 'bg-primary/10' : 'bg-surface2/60'}`}>
                      <span className="px-3 font-mono text-[11px] text-muted">{at}</span>
                      <span className="flex min-w-0 items-center gap-1 py-1.5">
                        <button type="button" tabIndex={-1} aria-expanded={isOpen}
                          aria-label={`${isOpen ? 'Hide' : 'Show'} the exchanges of chain ${r.chain}`}
                          className="w-6 shrink-0 rounded text-muted hover:bg-surface2 hover:text-fg"
                          onClick={() => onToggle?.(r.chain)}>
                          <span aria-hidden="true">{isOpen ? '▾' : '▸'}</span>
                        </button>
                        <button type="button" data-prow data-kind="chain" data-chain={r.chain}
                          aria-pressed={sel} aria-expanded={isOpen}
                          title={r.weak ? `${r.label}\nHas weak links: a parent was guessed.` : r.label}
                          className="flex min-w-0 flex-1 flex-wrap items-center gap-2 rounded px-1 text-left focus-visible:outline focus-visible:outline-2 focus-visible:outline-primary"
                          onClick={() => onOpenChain?.(r.chain)}>
                          <span className="truncate text-[13px] font-semibold">{r.label}</span>
                          {r.result && <span className="truncate text-[11px] text-muted">{r.result}</span>}
                          <span className={`rounded-full px-2 py-0.5 text-[10px] font-semibold bg-${out.tone}/15 text-${out.tone}`}>
                            <span aria-hidden="true">{out.mark} </span>{out.word}
                          </span>
                          {r.secret && <span className="rounded-full bg-warning/15 px-2 py-0.5 text-[10px] text-warning">password crossed in the clear</span>}
                          {r.weak && <span className="rounded-full border border-dashed px-2 py-0.5 text-[10px] text-muted">weak links</span>}
                        </button>
                      </span>
                      <span className="whitespace-nowrap px-3 text-right font-mono text-xs font-semibold">{took}</span>
                    </div>
                  )
                }
                const ar = pktArrow(r, pos)
                const color = out.error ? 'var(--danger)' : pktProtoColor(r.proto)
                const weak = r.weak ? pktWeakText(exById?.[r.exchange], exById) : ''
                const label = `${r.proto} ${r.label}${r.result && r.kind !== 'frame' ? ` → ${r.result}` : ''}`
                return (
                  <div key={`${key}-${i}`} role="listitem">
                    <button type="button" data-prow data-kind={r.kind} data-chain={r.chain}
                      aria-pressed={sel}
                      aria-label={`${at} ms, ${r.from} to ${r.to}: ${label}${out.error ? `, ${out.word}` : ''}${weak ? ', weak link' : ''}${took ? `, took ${took}` : ''}`}
                      title={[label, `${r.from} → ${r.to}`, weak].filter(Boolean).join('\n')}
                      className={`grid w-full grid-cols-[5.5rem_minmax(0,1fr)_6.5rem] items-stretch border-b text-left focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary ${sel ? 'bg-primary/10' : 'hover:bg-surface2'}`}
                      onClick={() => onPickRow?.(r)}>
                      <span className="px-3 pt-2.5 font-mono text-[11px] text-muted">{at}</span>
                      <span className="relative block h-9">
                        {lanes}
                        <span aria-hidden="true" className="absolute top-[26px]"
                          style={{ left: `${ar.left}%`, width: `${ar.width}%`, borderTop: `2px ${r.weak ? 'dashed' : 'solid'} ${color}` }} />
                        <span aria-hidden="true" className="absolute top-[22px] h-0 w-0"
                          style={ar.right
                            ? { left: `calc(${ar.left + ar.width}% - 8px)`, borderTop: '5px solid transparent', borderBottom: '5px solid transparent', borderLeft: `8px solid ${color}` }
                            : { left: `${ar.left}%`, borderTop: '5px solid transparent', borderBottom: '5px solid transparent', borderRight: `8px solid ${color}` }} />
                        <span className="absolute top-1 truncate whitespace-nowrap px-1 text-xs leading-4"
                          style={{ left: `${ar.labelLeft}%`, maxWidth: `${ar.labelMax}%`, paddingLeft: `${(r.depth || 0) > 2 ? 4 : 0}px` }}>
                          {out.error && <span className="font-semibold text-danger"><span aria-hidden="true">{out.mark}</span> {out.word} </span>}
                          <b style={{ color: pktProtoColor(r.proto) }}>{r.proto}</b>{' '}
                          <span className={out.error ? 'text-danger' : ''}>{pktLabelText(r.proto, r.label)}</span>
                          {r.result && r.kind !== 'frame' && <span className={out.error ? 'font-semibold text-danger' : 'text-success'}> → {r.result}</span>}
                          {r.secret && <span className="ml-1 rounded-full bg-surface2 px-1.5 text-[10px] text-muted">password hidden</span>}
                          {r.weak && <span className="ml-1 text-[10px] text-muted">(weak link)</span>}
                        </span>
                      </span>
                      <span className={`whitespace-nowrap px-3 pt-2.5 text-right font-mono text-xs ${slow ? 'font-semibold text-warning' : 'text-muted'}`}>{took}</span>
                    </button>
                  </div>
                )
              })}
            </div>
          </div>
        </div>
      )}
      {data?.truncated && (
        <p className="mt-1 text-[11px] text-warning">Showing the first {rows.length.toLocaleString()} rows of {Number(data.total).toLocaleString()}: narrow the filter or pick a coarser level.</p>
      )}
      <p className="mt-2 flex flex-wrap gap-3 text-[11px] text-muted">
        <span><b style={{ color: 'var(--primary)' }}>database</b> · <b style={{ color: 'var(--info)' }}>LDAP, Kerberos</b> · <b style={{ color: 'var(--muted)' }}>DNS, TCP</b></span>
        <span><span className="font-semibold text-danger">✕ error</span> in red with its mark</span>
        <span>dashed arrow: a weak link (hover for the candidates)</span>
        <span>dashed lifeline: a host that was not tapped</span>
      </p>
    </div>
  )
}
