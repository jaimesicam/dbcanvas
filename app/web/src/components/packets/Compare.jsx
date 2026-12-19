import { useEffect, useState } from 'react'
import { Card, Button } from '../ui.jsx'
import { pktApi } from '../../lib/pktApi.js'
import { pktCompare, pktCompareOrder, pktMainChain, pktMs, pktProtoColor, pktLabelText } from '../../lib/pktViews.js'

// Compare is a capture and its Try it repeat side by side (spec 8.6, Compare.dc.html): the
// main chain of each (the login, else the longest), what it took without and with the
// delay, what the round trips predicted, the round trips per pair, where the time went,
// and exchange by exchange. The two captures are linked by comparedWith.
export function Compare({ cap, onOpen }) {
  const [other, setOther] = useState(null)
  const [cmp, setCmp] = useState(null)
  const [err, setErr] = useState('')
  const otherId = cap?.comparedWith

  useEffect(() => {
    setOther(null); setCmp(null); setErr('')
    if (!otherId) return
    let gone = false
    let t = null
    const load = () => pktApi.get(otherId).then((o) => {
      if (gone) return
      setOther(o)
      if (o.state === 'ready' || o.state === 'error') clearInterval(t)
    }).catch((e) => { if (!gone) { setErr(e.message); clearInterval(t) } })
    // The repeat may still be capturing: look again until it is read.
    t = setInterval(() => { if (!gone) load() }, 3000)
    load()
    return () => { gone = true; clearInterval(t) }
  }, [cap?.id, otherId])

  const bothReady = cap?.state === 'ready' && other?.state === 'ready'
  useEffect(() => {
    if (!bothReady || cmp) return
    let gone = false
    const { before, after } = pktCompareOrder(cap, other)
    const ti = after.tryIt
    const main = (c) => pktApi.chains(c.id, {}).then((l) => pktMainChain(l?.chains))
    Promise.all([main(before), main(after)]).then(([a, b]) => {
      if (!a || !b) throw new Error('one of the captures has no chain to compare')
      return Promise.all([
        pktApi.chain(before.id, a.id),
        pktApi.chain(after.id, b.id, ti?.node ? { [ti.node]: ti.delayMs } : null),
      ])
    }).then(([da, db]) => { if (!gone) setCmp({ before, after, model: pktCompare(da, db, ti), label: da.chain?.label || '' }) })
      .catch((e) => { if (!gone) setErr(e.message) })
    return () => { gone = true }
  }, [bothReady, cap?.id, other?.id]) // eslint-disable-line react-hooks/exhaustive-deps

  if (!otherId) return null
  if (err) return <Card title="Compare"><p role="alert" className="text-xs text-danger"><span aria-hidden="true">✕ </span>{err}</p></Card>
  if (!bothReady || !cmp) {
    return (
      <Card title="Compare" subtitle="This capture and its Try it repeat, side by side.">
        <p className="text-xs text-muted" aria-live="polite">
          {other && other.state !== 'ready' ? `The other capture is ${other.state}; the comparison opens once it is read.` : 'Reading both captures…'}
        </p>
      </Card>
    )
  }
  return <CompareCard {...cmp} current={cap.id} onOpen={onOpen} />
}

export function CompareCard({ before, after, model: m, label, current, onOpen }) {
  const ti = after?.tryIt || {}
  const tile = (head, value, foot) => (
    <div className="rounded-lg border bg-bg px-3 py-2">
      <div className="text-[11px] text-muted">{head}</div>
      <div className="text-lg font-semibold">{value}</div>
      <div className="text-[11px] text-muted">{foot}</div>
    </div>
  )
  const otherId = current === after?.id ? before?.id : after?.id
  return (
    <Card
      title={`${label || 'The chain'}, without and with ${m.delay} ms on ${m.node}`}
      subtitle={`DBCanvas set the delay on ${m.node}, repeated the capture with the same taps${after?.action ? ' and the same action' : ''}, and removed the delay.`}
      action={otherId ? <Button size="sm" variant="subtle" onClick={() => onOpen?.(otherId)}>
        {otherId === after?.id ? 'Open the capture with the delay' : 'Open the capture without the delay'}
      </Button> : null}
    >
      <div className="grid grid-cols-2 gap-2 lg:grid-cols-4">
        {tile('Without the delay', pktMs(m.without), 'measured')}
        {tile(`Predicted with ${m.delay} ms`, pktMs(m.predicted), `${pktMs(m.without)} + ${m.roundTripsOnNode} round trips × ${m.delay} ms`)}
        {tile(`Measured with ${m.delay} ms`, pktMs(m.with), m.overPct === null ? '' : `${Math.abs(m.overPct).toFixed(1)} % ${m.overPct >= 0 ? 'over' : 'under'} the prediction`)}
        {tile('Seen from the client alone', `${pktMs(m.gapAfter)} of silence`, `was ${pktMs(m.gapBefore)} without the delay`)}
      </div>

      <div className="mt-4 grid grid-cols-1 gap-4 lg:grid-cols-2">
        <section aria-label="Round trips per pair of hosts">
          <h4 className="mb-1 text-xs font-semibold">Round trips in sequence</h4>
          <table className="w-full border-separate border-spacing-0 rounded-md border text-xs">
            <thead><tr className="bg-surface2">
              <th scope="col" className="px-2 py-1 text-left font-semibold">Between</th>
              <th scope="col" className="px-2 py-1 text-right font-semibold">Without</th>
              <th scope="col" className="px-2 py-1 text-right font-semibold">With</th>
              <th scope="col" className="px-2 py-1 text-right font-semibold">1 ms adds</th>
            </tr></thead>
            <tbody>
              {m.pairs.map((p) => (
                <tr key={p.pair}>
                  <th scope="row" className="border-t px-2 py-1 text-left font-normal">{p.pair}</th>
                  <td className="border-t px-2 py-1 text-right">{p.before ?? '—'}</td>
                  <td className={`border-t px-2 py-1 text-right ${p.before !== p.after ? 'font-semibold text-warning' : ''}`}>
                    {p.after ?? '—'}{p.before !== p.after && <span className="sr-only"> (changed)</span>}
                  </td>
                  <td className="border-t px-2 py-1 text-right">{p.addsPerMs} ms</td>
                </tr>
              ))}
            </tbody>
          </table>
        </section>
        <section aria-label="Where the time went, side by side">
          <h4 className="mb-1 text-xs font-semibold">Where the time went</h4>
          {[['Without', m.sharesBefore], [`With ${m.delay} ms`, m.sharesAfter]].map(([head, shares]) => (
            <div key={head} className="mb-2">
              <div className="text-[11px] text-muted">{head}</div>
              <ul className="text-xs">
                {shares.filter((s) => s.pct >= 0.1).map((s, i) => (
                  <li key={i} className="flex items-center gap-2">
                    <span className="relative block h-2 w-24 shrink-0 rounded bg-surface2" aria-hidden="true">
                      <span className="absolute inset-y-0 left-0 rounded" style={{ width: `${Math.min(100, s.pct)}%`, background: s.kind === 'waiting' ? 'var(--warning)' : 'var(--primary)' }} />
                    </span>
                    <span className="min-w-0 flex-1 truncate">{s.label}</span>
                    <span className="font-mono">{pktMs(s.ms)}</span>
                    <span className="w-14 text-right text-muted">{s.pct.toFixed(1)} %</span>
                  </li>
                ))}
              </ul>
            </div>
          ))}
        </section>
      </div>

      <section aria-label="Exchange by exchange" className="mt-4">
        <h4 className="mb-1 text-xs font-semibold">Exchange by exchange</h4>
        <div className="overflow-x-auto">
          <table className="w-full min-w-[640px] border-separate border-spacing-0 rounded-md border text-xs">
            <thead><tr className="bg-surface2">
              <th scope="col" className="px-2 py-1 text-left font-semibold">Exchange</th>
              <th scope="col" className="px-2 py-1 text-right font-semibold">Without</th>
              <th scope="col" className="px-2 py-1 text-right font-semibold">With {m.delay} ms</th>
              <th scope="col" className="w-40 px-2 py-1 text-left font-semibold">Share of the growth</th>
            </tr></thead>
            <tbody>
              {m.rows.map((r, i) => (
                <tr key={i}>
                  <th scope="row" className="border-t px-2 py-1 text-left font-normal" style={{ paddingLeft: `${8 + (r.level || 0) * 12}px` }}>
                    <b style={{ color: pktProtoColor(r.proto) }}>{r.proto}</b> {pktLabelText(r.proto, r.label)}
                    {(!r.a || !r.b) && <span className="ml-1 text-[11px] text-muted">({r.a ? 'only without' : 'only with'} the delay)</span>}
                  </th>
                  <td className="whitespace-nowrap border-t px-2 py-1 text-right font-mono">{r.before === null ? '—' : pktMs(r.before)}</td>
                  <td className={`whitespace-nowrap border-t px-2 py-1 text-right font-mono ${r.grew ? 'font-semibold text-warning' : ''}`}>
                    {r.after === null ? '—' : pktMs(r.after)}{r.grew && <span className="font-sans"> ▲<span className="sr-only"> grew</span></span>}
                  </td>
                  <td className="border-t px-2 py-1">
                    <span className="block h-2 rounded" aria-hidden="true" style={{ width: `${Math.round(r.share * 100)}%`, minWidth: 2, background: r.grew ? 'var(--warning)' : 'var(--border)' }} />
                  </td>
                </tr>
              ))}
            </tbody>
            <tfoot><tr>
              <th scope="row" className="border-t px-2 py-1 text-left font-semibold">Whole chain</th>
              <td className="border-t px-2 py-1 text-right font-mono font-semibold">{pktMs(m.without)}</td>
              <td className="border-t px-2 py-1 text-right font-mono font-semibold">{pktMs(m.with)}</td>
              <td className="border-t" />
            </tr></tfoot>
          </table>
        </div>
      </section>
      <p className="mt-2 text-[11px] text-muted">
        {ti.state === 'removed' && `The delay on ${ti.node} was removed when the second capture ended.`}
        {ti.state === 'applied' && `The delay on ${ti.node} is on while the second capture runs.`}
        {ti.state === 'failed' && <span className="text-danger"><span aria-hidden="true">✕ </span>{ti.error}</span>}
        {ti.applied && <span> Applied: {ti.applied}.</span>}
      </p>
    </Card>
  )
}
