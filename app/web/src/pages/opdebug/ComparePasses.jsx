import { useEffect, useMemo, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { fmtTime, inZone, useTimeZone } from '../../lib/time.js'
import { opdDiffGroups, opdMs, opdOfferPasses, opdPairRows, opdTicks, opdTotalUs, opdTraced, opdUs, opdWaterfall } from '../../lib/opdPass.js'
import RowDetail from './CallDetail.jsx'
import { Popover, Problem } from '../k8s/timeParts.jsx'
import { Bar, RowName } from './Waterfall.jsx'
import { Head, box } from './passParts.jsx'

// ComparePasses: two passes of one controller over one object: the answer in a sentence, what
// differs by kind, and the two waterfalls on one scale. The earlier pass is always the left one.
// Props: { ctx, a, b (ids), here (the id of the pass it was opened from), onClose, onOpen(id) }.

const cache = new Map() // the last few answers of ended passes, for going back and forth
export default function ComparePasses({ ctx, a, b, here, onClose, onOpen }) {
  const [v, setV] = useState({ key: '', d: null, err: '' })
  const key = `${ctx.src} ${a} ${b}`
  useEffect(() => {
    if (cache.has(key)) { setV({ key, d: cache.get(key), err: '' }); return undefined }
    let over = false
    ctx.api.comparePasses(a, b).then((d) => {
      if (over) return
      cache.set(key, d)
      if (cache.size > 6) cache.delete(cache.keys().next().value)
      setV({ key, d, err: '' })
    }).catch((e) => { if (!over) setV({ key, d: null, err: e.message }) })
    return () => { over = true }
  }, [key]) // eslint-disable-line react-hooks/exhaustive-deps
  const now = v.key === key ? v : { d: null, err: '' }
  if (now.d) return <CompareBody ctx={ctx} diff={now.d} here={here} onClose={onClose} onOpen={onOpen} />
  return (
    <div className={`${box} flex flex-wrap items-center gap-3 px-4 py-4 text-xs text-muted`}>
      {now.err ? <Problem>{now.err}</Problem> : <span role="status">Comparing the two passes…</span>}
      <Button size="sm" variant="outline" className="ml-auto" onClick={onClose}>{here ? 'Back to the pass' : 'Back to the passes'}</Button>
    </div>
  )
}

const TONE = { danger: 'text-danger', warn: 'text-warning', ok: 'text-success' }
const PAIR = 'grid grid-cols-[minmax(10rem,15rem)_minmax(0,1fr)_minmax(0,1fr)_7.5rem] gap-3'

export function CompareBody({ ctx, diff, here, onClose, onOpen }) {
  useTimeZone()
  const a = diff.a || diff.A, b = diff.b || diff.B
  const timeless = !!(a?.stopped || b?.stopped)
  const groups = useMemo(() => opdDiffGroups(diff.rows, { timeless }), [diff, timeless])
  const scale = Math.max(opdTotalUs(a), opdTotalUs(b))
  const pairs = useMemo(() => {
    const rows = (p) => opdWaterfall(p, { scale, gaps: false }).rows
    return opdPairRows(rows(a), rows(b))
  }, [a, b, scale])
  const [only, setOnly] = useState(false)
  const [pick, setPick] = useState(-1)
  const shown = pairs.map((p, i) => ({ ...p, i })).filter((p) => !only || !p.a || !p.b || p.a.note !== p.b.note || !!p.a.err !== !!p.b.err)
  const got = pairs[pick]
  const name = (p) => `${fmtTime(p.start)}${p.id === here ? ', this pass' : ''}`
  return (
    <div className="space-y-3">
      <section className={box} aria-label="Two passes compared">
        <Head title={`${fmtTime(a.start)} compared with ${fmtTime(b.start)}`} sub={`${b.controller}, ${b.object}. ${opdMs(a.durMs) || 'Unknown time'} against ${opdMs(b.durMs) || 'unknown time'}.`}>
          {onOpen && [a, b].filter((p) => p.id !== here).map((p) => <Button key={p.id} size="sm" variant="outline" onClick={() => onOpen(p.id)}>Open the pass at {fmtTime(p.start)}</Button>)}
          <Button size="sm" variant="outline" onClick={onClose}>{here ? 'Back to the pass' : 'Back to the passes'}</Button>
        </Head>
        <p className="max-w-4xl px-4 py-3 text-[15px] leading-[22px]">{inZone(diff.says) || (groups.length ? 'They differ in what is listed here.' : 'The two passes did the same.')}</p>
        {timeless && <p className="px-4 pb-3 text-xs text-warning">The operator was stopped inside {a.stopped && b.stopped ? 'both passes' : `the pass at ${fmtTime((a.stopped ? a : b).start)}`}, so times are not compared.</p>}
        {[a, b].some((p) => !opdTraced(p)) && <p className="px-4 pb-3 text-xs text-muted">{[a, b].every((p) => !opdTraced(p)) ? 'Neither pass was traced' : `The pass at ${fmtTime((opdTraced(a) ? b : a).start)} was not traced`}, so steps and calls cannot be compared.</p>}
      </section>
      {groups.length > 0 && (
        <section className={box} aria-label="What differs">
          <Head title="What differs" />
          <div className="overflow-x-auto">
            <table className="w-full min-w-[40rem] table-fixed text-xs">
              <thead><tr className="border-b text-left text-[11px] text-muted"><th scope="col" className="w-1/4 px-4 py-1.5 font-medium">What</th><th scope="col" className="px-2 py-1.5 font-medium">{name(a)}</th><th scope="col" className="px-4 py-1.5 font-medium">{name(b)}</th></tr></thead>
              {groups.map((g) => (
                <tbody key={g.id}>
                  <tr className="bg-surface2/60"><th scope="colgroup" colSpan={3} className="px-4 py-1 text-left text-[11px] font-semibold text-muted">{g.label} <span className="font-normal">{g.rows.length}</span></th></tr>
                  {g.rows.map((r, i) => (
                    <tr key={i} className="border-b align-top">
                      <th scope="row" className="px-4 py-1.5 text-left font-medium [overflow-wrap:anywhere]">{r.name}</th>
                      <Side text={r.a} /><Side text={r.b} tone={r.tone} last />
                    </tr>
                  ))}
                </tbody>
              ))}
            </table>
          </div>
        </section>
      )}
      {pairs.length > 0 && (
        <section className={box} aria-label="The two waterfalls">
          <Head title="Where the time went, on one scale" sub={`Both run from 0 to ${opdUs(scale)}. A step or a call only one of them made is empty on the other side.`}>
            <label className="inline-flex items-center gap-1.5 text-xs text-muted"><input type="checkbox" checked={only} onChange={(e) => setOnly(e.target.checked)} />Only rows that differ</label>
          </Head>
          <div className="overflow-x-auto">
            <div className="min-w-[46rem]">
              <div className={`${PAIR} border-b bg-surface2/60 px-4 py-1 text-[10px] text-muted`}>
                <span>Step, and the calls it made</span><Axis scale={scale} name={name(a)} /><Axis scale={scale} name={name(b)} /><span className="text-right">took</span>
              </div>
              <ul onKeyDown={(e) => walk(e)}>
                {shown.map(({ a: x, b: y, i }) => (
                  <li key={i} className="border-b last:border-b-0">
                    <button type="button" data-pair aria-expanded={pick === i} onClick={() => setPick(pick === i ? -1 : i)}
                      aria-label={`${(x || y).name}: ${x ? opdUs(x.durUs) || 'no end seen' : 'not made'} in the pass at ${fmtTime(a.start)}, ${y ? opdUs(y.durUs) || 'no end seen' : 'not made'} in the pass at ${fmtTime(b.start)}`}
                      className={`${PAIR} w-full items-center px-4 py-1.5 text-left focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary ${pick === i ? 'bg-primary/10' : 'hover:bg-surface2'}`}>
                      <span className="min-w-0" style={{ paddingLeft: `${(x || y).depth * 14}px` }}><RowName row={y || x} /></span>
                      <Bar row={x} faded={timeless} /><Bar row={y} faded={timeless} />
                      <span className="text-right font-mono text-[11px]">{timeless ? <span className="text-muted">not real</span> : <>{x ? opdUs(x.durUs) : 'none'}<span className="text-muted"> / </span>{y ? opdUs(y.durUs) : 'none'}</>}</span>
                    </button>
                    {pick === i && got && (
                      <div className="grid gap-3 border-t bg-bg p-3 md:grid-cols-2">
                        {[[a, x], [b, y]].map(([p, r], k) => (
                          <div key={k} className={`${box} min-w-0`}>
                            <div className="border-b px-4 py-1 text-[11px] font-semibold text-muted">{name(p)}</div>
                            {r ? <RowDetail ctx={ctx} row={r} pass={p} plain /> : <p className="px-4 py-3 text-xs text-muted">This pass did not do it.</p>}
                          </div>
                        ))}
                      </div>
                    )}
                  </li>
                ))}
                {shown.length === 0 && <li className="px-4 py-4 text-xs text-muted">Both made the same steps and calls, with the same results.</li>}
              </ul>
            </div>
          </div>
        </section>
      )}
    </div>
  )
}

function walk(e) {
  const by = { ArrowDown: 1, ArrowUp: -1 }[e.key]
  if (!by || !e.target.matches?.('[data-pair]')) return
  const all = [...e.currentTarget.querySelectorAll('[data-pair]')]
  e.preventDefault()
  all[Math.max(0, Math.min(all.length - 1, all.indexOf(e.target) + by))]?.focus()
}

const Side = ({ text, tone, last }) => <td className={`${last ? 'px-4' : 'px-2'} whitespace-pre-wrap py-1.5 [overflow-wrap:anywhere] ${text ? TONE[tone] || '' : 'text-muted'}`}>{text || 'none'}</td>

function Axis({ scale, name }) {
  const t = opdTicks(0, scale, 3).filter((x) => x > 0 && x / scale < 0.93)
  return (
    <span className="relative block h-7">
      <span className="block truncate font-medium text-fg">{name}</span>
      <span aria-hidden="true">{t.map((x) => <span key={x} className="absolute bottom-0 -translate-x-1/2 whitespace-nowrap font-mono" style={{ left: `${(x / scale) * 100}%` }}>{opdUs(x)}</span>)}</span>
    </span>
  )
}

// ComparePicker offers the other passes of the same controller and object.
export function ComparePicker({ pass, list, onPick, disabled, why }) {
  return (
    <Popover label="Compare with…" title="Compare with another pass of the same object" width="w-96" disabled={disabled} why={why}>
      {(close) => <PickList pass={pass} list={list} onPick={(id) => { close(); onPick(id) }} />}
    </Popover>
  )
}
export function PickList({ pass, list, onPick }) {
  useTimeZone()
  const [all, setAll] = useState(false)
  const offer = opdOfferPasses(pass, list)
  const plain = offer.filter((p) => !opdTraced(p)).length
  const shown = (all ? offer : offer.filter(opdTraced)).slice(0, 200)
  return (
    <>
      <p className="text-muted">Other passes of {pass.controller} over {pass.object}.</p>
      {shown.length === 0 && <p>{offer.length ? 'No other pass of this object was traced yet.' : 'There is no other pass of this object yet.'}</p>}
      <div className="max-h-72 overflow-auto">
        {shown.map((p, i) => (
          <button key={p.id} type="button" onClick={() => onPick(p.id)} className="block w-full rounded-lg px-2 py-1.5 text-left hover:bg-surface2">
            <span className="flex gap-2"><span className="font-mono">{fmtTime(p.start)}</span><span className="text-muted">{opdMs(p.durMs)}</span>{i === 0 && opdTraced(p) && p.start < pass.start && <span className="text-muted">the one before</span>}{!opdTraced(p) && <span className="text-muted">not traced</span>}{p.kept && <span className="text-muted">kept</span>}</span>
            <span className={`block truncate ${p.class === 'errors' ? 'text-danger' : 'text-muted'}`}>{p.class === 'errors' && 'Failed: '}{p.did || p.err}</span>
          </button>
        ))}
      </div>
      {plain > 0 && !all && <button type="button" className="text-primary hover:underline" onClick={() => setAll(true)}>Show {plain} that {plain === 1 ? 'was' : 'were'} not traced</button>}
    </>
  )
}
