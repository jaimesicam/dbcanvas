import { useEffect, useRef, useState } from 'react'
import { Card, Button, inputCls } from '../ui.jsx'
import { Icon } from '../Icons.jsx'
import { pktApi } from '../../lib/pktApi.js'
import {
  pktMs, pktOutcome, pktSeverity, pktShareLabel, pktTreeRows, pktPredict, pktChainHosts, pktProtoColor, pktLabelText,
  PKT_HOST_COLORS,
} from '../../lib/pktViews.js'

// ChainPanel is one chain in full (spec 8.5, /chains/{cid}): where its time went, its
// round trips per pair of hosts, its findings and its tree of exchanges, with a "what if"
// delay per host. The delay is read by the server (?delay=host:ms) so the attribution says
// what a delay it was told about includes, and the prediction here multiplies it by the
// round trips in sequence that cross that host.
export function ChainPanel({ capId, cid, onClose, onPickFrame, onTryIt }) {
  const [detail, setDetail] = useState(null)
  const [err, setErr] = useState('')
  const [applied, setApplied] = useState({})
  const head = useRef(null)
  useEffect(() => { setApplied({}); setDetail(null) }, [capId, cid])
  useEffect(() => {
    if (cid === null || cid === undefined) return
    let gone = false
    setErr('')
    pktApi.chain(capId, cid, applied)
      .then((d) => { if (!gone) setDetail(d) })
      .catch((e) => { if (!gone) setErr(e.message) })
    return () => { gone = true }
  }, [capId, cid, JSON.stringify(applied)]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { head.current?.focus?.() }, [cid])
  if (cid === null || cid === undefined) return null
  return (
    <div onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); onClose?.() } }}>
      <Card
        title={<span ref={head} tabIndex={-1} className="outline-none">Chain {cid}</span>}
        subtitle={detail?.chain?.label || 'Loading…'}
        action={
          <button type="button" aria-label="Close the chain panel (Esc)" title="Close (Esc)"
            className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg" onClick={onClose}>
            <Icon.Close size={16} />
          </button>
        }
      >
        {err && <p role="alert" className="mb-2 text-xs text-danger"><span aria-hidden="true">✕ </span>{err}</p>}
        {detail
          ? <ChainDetail detail={detail} applied={applied} onApply={setApplied} onPickFrame={onPickFrame} onTryIt={onTryIt} />
          : !err && <div className="h-32 animate-pulse rounded-lg bg-surface2" />}
      </Card>
    </div>
  )
}

// ChainDetail draws one /chains/{cid} answer.
export function ChainDetail({ detail, applied = {}, onApply, onPickFrame, onTryIt }) {
  const c = detail.chain || {}
  const out = pktOutcome(c.outcome)
  const hosts = pktChainHosts(detail)
  const colorOf = (b) => (b.kind === 'transit' || b.kind === 'unknown' ? 'var(--muted)' : PKT_HOST_COLORS[Math.max(0, hosts.indexOf(b.host)) % PKT_HOST_COLORS.length])
  const buckets = detail.time?.buckets || []
  const tree = pktTreeRows(detail.tree)
  const pick = (frames) => { if (frames?.length) onPickFrame?.(frames[0]) }
  return (
    <div className="space-y-4 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        <span className={`rounded-full px-2 py-0.5 text-[11px] font-semibold bg-${out.tone}/15 text-${out.tone}`}>
          <span aria-hidden="true">{out.mark} </span>{out.word}
        </span>
        <span className="font-mono font-semibold">{pktMs(c.durMs)}</span>
        <span className="text-muted">
          {c.exchanges} exchange{c.exchanges === 1 ? '' : 's'} on {hosts.length} host{hosts.length === 1 ? '' : 's'}
          {c.user ? ` · user ${c.user}` : ''}
          {c.errors ? ` · ${c.errors} error${c.errors === 1 ? '' : 's'}` : ''}
          {c.weakLinks ? ` · ${c.weakLinks} weak link${c.weakLinks === 1 ? '' : 's'}` : ''}
        </span>
        {c.result && <span className="text-muted">· {c.result}</span>}
      </div>

      <section aria-label="Where the time went">
        <h4 className="text-xs font-semibold">Where the time went</h4>
        {detail.time?.sentence && <p className="mt-0.5 text-muted">{detail.time.sentence}</p>}
        <div className="mt-2 flex h-5 overflow-hidden rounded-md bg-surface2" role="img"
          aria-label={buckets.map((b) => `${pktShareLabel(b)} ${pktMs(b.ms)}`).join('; ')}>
          {buckets.filter((b) => b.pct > 0).map((b, i) => (
            <span key={i} title={`${pktShareLabel(b)}: ${pktMs(b.ms)} (${b.pct.toFixed(1)} %)${b.note ? ` — ${b.note}` : ''}`}
              style={{ flex: `0 0 ${Math.max(b.pct, 0.4)}%`, background: colorOf(b) }} />
          ))}
        </div>
        <ul className="mt-2 space-y-0.5">
          {buckets.map((b, i) => (
            <li key={i} className="flex flex-wrap items-center gap-1.5">
              <span aria-hidden="true" className="inline-block h-2.5 w-2.5 rounded-sm" style={{ background: colorOf(b) }} />
              <span>{pktShareLabel(b)}</span>
              <b className="font-mono">{pktMs(b.ms)}</b>
              <span className="text-muted">{b.pct >= 0.1 ? `${b.pct.toFixed(1)} %` : 'under 0.1 %'}</span>
              {b.note && <span className="text-warning">· {b.note}</span>}
            </li>
          ))}
        </ul>
      </section>

      <WhatIf detail={detail} hosts={hosts} applied={applied} onApply={onApply} onTryIt={onTryIt} />

      {(detail.roundTrips || []).length > 0 && (
        <section aria-label="Round trips">
          <h4 className="mb-1 text-xs font-semibold">Round trips in sequence</h4>
          <div className="overflow-x-auto">
            <table className="w-full border-separate border-spacing-0 rounded-md border text-xs">
              <thead>
                <tr className="bg-surface2">
                  <th scope="col" className="px-2 py-1 text-left font-semibold">Between</th>
                  <th scope="col" className="px-2 py-1 text-right font-semibold">In sequence</th>
                  <th scope="col" className="px-2 py-1 text-right font-semibold">Time</th>
                  <th scope="col" className="px-2 py-1 text-right font-semibold">1 ms of delay adds</th>
                </tr>
              </thead>
              <tbody>
                {detail.roundTrips.map((rt) => (
                  <tr key={`${rt.a}-${rt.b}`} title={rt.sentence}>
                    <th scope="row" className="border-t px-2 py-1 text-left font-normal">{rt.a} and {rt.b}</th>
                    <td className="border-t px-2 py-1 text-right font-semibold">{rt.sequential}{rt.total !== rt.sequential ? ` of ${rt.total}` : ''}</td>
                    <td className="border-t px-2 py-1 text-right font-mono">{pktMs(rt.ms)}</td>
                    <td className="border-t px-2 py-1 text-right">{rt.addsPerMs} ms</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}

      {(detail.findings || []).length > 0 && (
        <section aria-label="Findings of this chain">
          <h4 className="mb-1 text-xs font-semibold">Findings</h4>
          <ul className="divide-y rounded-md border">
            {detail.findings.map((f, i) => {
              const sv = pktSeverity(f.severity)
              return (
                <li key={i}>
                  <button type="button" disabled={!f.frames?.length} onClick={() => pick(f.frames)}
                    className="flex w-full items-start gap-2 px-2 py-1.5 text-left enabled:hover:bg-surface2">
                    <span className={`w-16 shrink-0 font-semibold text-${sv.tone}`}><span aria-hidden="true">{sv.mark} </span>{sv.word}</span>
                    <span className="min-w-0"><span className="block font-medium">{f.title}</span><span className="block text-muted">{f.text}</span></span>
                  </button>
                </li>
              )
            })}
          </ul>
        </section>
      )}

      <section aria-label="Exchanges of this chain">
        <h4 className="mb-1 text-xs font-semibold">Exchanges</h4>
        <ul className="rounded-md border">
          {tree.map((x) => {
            const o = pktOutcome(x.outcome)
            const weak = x.link?.strength === 'weak'
            return (
              <li key={x.id} className="border-b last:border-b-0">
                <button type="button" disabled={!x.frames?.length} onClick={() => pick(x.frames)}
                  title={[x.label, x.note, x.link ? `linked by ${x.link.rule} (${x.link.strength}): ${x.link.why}` : '',
                    weak && x.link.candidates?.length ? `candidates: ${x.link.candidates.map((n) => `#${n}`).join(', ')}` : ''].filter(Boolean).join('\n')}
                  className="flex w-full items-center gap-2 px-2 py-1 text-left enabled:hover:bg-surface2"
                  style={{ paddingLeft: `${8 + x.level * 14}px` }}>
                  <b style={{ color: pktProtoColor(x.proto) }}>{x.proto}</b>
                  <span className={`min-w-0 flex-1 truncate ${o.error ? 'text-danger' : ''}`}>{pktLabelText(x.proto, x.label)}</span>
                  {weak && <span className="shrink-0 rounded border border-dashed px-1 text-[10px] text-muted">weak</span>}
                  {o.word && <span className={`shrink-0 text-[10px] text-${o.tone}`}><span aria-hidden="true">{o.mark} </span>{o.word}</span>}
                  <span className="w-20 shrink-0 whitespace-nowrap text-right font-mono text-muted">{x.durMs > 0 ? pktMs(x.durMs) : ''}</span>
                </button>
              </li>
            )
          })}
        </ul>
      </section>
    </div>
  )
}

// WhatIf is the delay per host: typed, applied (which refetches the chain with ?delay=),
// and turned into a prediction from the round trips.
function WhatIf({ detail, hosts, applied, onApply, onTryIt }) {
  const [draft, setDraft] = useState(() => ({ ...applied }))
  useEffect(() => { setDraft({ ...applied }) }, [JSON.stringify(applied)]) // eslint-disable-line react-hooks/exhaustive-deps
  const pred = pktPredict(detail, applied)
  const clean = (d) => Object.fromEntries(Object.entries(d).filter(([, v]) => Number(v) > 0).map(([k, v]) => [k, Number(v)]))
  return (
    <section aria-label="What if a host were slower" className="rounded-md border bg-bg p-2">
      <h4 className="text-xs font-semibold">What if a host were slower?</h4>
      <form className="mt-1 flex flex-wrap items-end gap-2" onSubmit={(e) => { e.preventDefault(); onApply?.(clean(draft)) }}>
        {hosts.map((h) => (
          <label key={h} className="text-[11px] text-muted">
            {h}, ms
            <input type="number" min="0" max="10000" step="1" className={`${inputCls} mt-0.5 block w-24 px-2 py-1 text-xs`}
              aria-label={`Delay on ${h}, in milliseconds`} value={draft[h] ?? ''} placeholder="0"
              onChange={(e) => setDraft((d) => ({ ...d, [h]: e.target.value }))} />
          </label>
        ))}
        <Button type="submit" size="sm" variant="subtle">Apply</Button>
        {Object.keys(applied).length > 0 && (
          <Button type="button" size="sm" variant="ghost" onClick={() => onApply?.({})}>Reset</Button>
        )}
      </form>
      {pred.lines.length > 0 ? (
        <div className="mt-2 space-y-0.5" aria-live="polite">
          {pred.lines.map((l) => (
            <div key={`${l.a}-${l.b}`} className="text-muted">{l.sequential} round trip{l.sequential === 1 ? '' : 's'} {l.a} ⇄ {l.b} × {pktMs(l.ms)} = {pktMs(l.adds)}</div>
          ))}
          <div>Predicted: <b className="font-mono">{pktMs(pred.base)}</b> + {pktMs(pred.added)} = <b className="font-mono">{pktMs(pred.predicted)}</b></div>
        </div>
      ) : (
        <p className="mt-1 text-[11px] text-muted">Give a host a delay to see what this chain would take: each round trip in sequence across it carries the delay once.</p>
      )}
      {onTryIt && (
        <button type="button" className="mt-1 text-[11px] text-primary underline" onClick={() => onTryIt(Object.keys(applied)[0], Object.values(applied)[0])}>
          Try it for real: set a delay on a node, capture again and compare
        </button>
      )}
    </section>
  )
}
