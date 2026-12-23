import { useEffect, useMemo, useRef, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { fmtShort, fmtTime, timeHover, useTimeZone } from '../../lib/time.js'
import { k8sBoardApi, k8sTimeApi } from '../../lib/k8sApi.js'
import { clock, count, entryText, foldText, lasting, markTone, momentOf, whoText, zoneText } from '../../lib/k8sTime.js'
import { Diff, useEntry } from './EntryDetail.jsx'
import { Changes, CopyButton, MARK_FILL, MarkDot, Problem, useWidth } from './timeParts.jsx'

// HistoryTab: one object's own changes, its YAML at any of them, its restarts and generations.
// Props: { ctx, obj }.
export default function HistoryTab({ ctx, obj }) {
  useTimeZone()
  const uid = obj?.key || obj?.uid || ''
  const [got, setGot] = useState({ uid: '', data: null, err: '' })
  // It is read again when the journal gains a line about this object.
  const seq = useMemo(() => { const l = ctx?.entries || []; for (let i = l.length - 1; i >= 0; i--) if (l[i].uid === uid) return l[i].seq; return 0 }, [ctx?.entries, uid])
  const capture = /^(dump|upload):/.test(ctx?.src || '')
  useEffect(() => {
    if (!uid || !ctx?.src || capture) return undefined
    let over = false
    const id = setTimeout(() => {
      k8sTimeApi.history(ctx.src, uid).then((data) => { if (!over) setGot({ uid, data, err: '' }) })
        .catch((e) => { if (!over) setGot((g) => ({ uid, data: g.uid === uid ? g.data : null, err: e.message })) })
    }, 150)
    return () => { over = true; clearTimeout(id) }
  }, [ctx?.src, uid, seq, capture])
  if (!uid) return null
  if (capture) return <p className="p-3 text-xs text-muted">A capture is one moment: it does not hold what this object was before. Kubernetes gives its age as {obj.createdAt ? lasting(Date.parse(ctx.board?.at || '') - Date.parse(obj.createdAt) || 0) : 'unknown'}.</p>
  const h = got.uid === uid ? got : { data: null, err: '' }
  if (h.err && !h.data) return <div className="p-3"><Problem>{h.err}</Problem></div>
  if (!h.data) return <p role="status" className="p-3 text-xs text-muted">Reading its history…</p>
  return <HistoryBody key={uid} ctx={ctx} h={h.data} />
}

export function HistoryBody({ ctx, h }) {
  const [quiet, setQuiet] = useState(false)
  const [seq, setSeq] = useState(0)
  const [yaml, setYaml] = useState(null) // { at, text, err }
  const all = useMemo(() => (h?.entries || []).filter((e) => e.op !== 'base'), [h])
  const rows = useMemo(() => all.filter((e) => quiet || !e.quiet).reverse(), [all, quiet])
  const fold = foldText(all)
  const picked = rows.find((e) => e.seq === seq) || null
  const { data, err, loading } = useEntry(ctx?.src, picked)
  const moments = h?.moments || []
  const gen = (h?.generations || []).at(-1)
  const restarts = h?.restarts || []
  const pick = (e) => { setSeq((s) => (s === e.seq ? 0 : e.seq)); setYaml(null) }
  const readYaml = (at) => {
    setYaml({ at, text: '', err: '' })
    k8sBoardApi.object(ctx.src, h.uid, at).then((r) => setYaml((y) => (y?.at === at ? { at, text: r?.yaml || '', err: '' } : y)))
      .catch((e) => setYaml((y) => (y?.at === at ? { at, text: '', err: e.message } : y)))
  }
  return (
    <div className="min-h-0 flex-1 overflow-auto text-xs">
      <div className="space-y-2 border-b px-3 py-2">
        <p className="text-muted">
          {h?.first ? `Seen since ${fmtShort(h.first)}` : 'Never seen'}{h?.deleted ? `, deleted at ${fmtTime(h.deleted)}` : ''}. {count(all.filter((e) => !e.quiet && e.op !== 'event' && e.op !== 'note').length, 'change')} in the recording. Times are in {zoneText()}.
        </p>
        <Timeline h={h} entries={all} seq={seq} at={ctx?.at} onPick={pick} />
        {gen && <Generation gen={gen} />}
        {restarts.length > 0 && <Restarts list={restarts} from={h.first} to={h.deleted || h.last} />}
      </div>
      {rows.length === 0 && <p className="px-3 py-3 text-muted">Nothing about it changed while it was recorded.</p>}
      <ul>
        {rows.map((e) => (
          <li key={e.seq} className="border-b">
            <button type="button" aria-expanded={e.seq === seq} onClick={() => pick(e)} className={`flex w-full gap-2 px-3 py-1.5 text-left hover:bg-surface2 ${e.seq === seq ? 'bg-primary/10' : ''} ${e.quiet ? 'opacity-70' : ''}`}>
              <span className="w-14 shrink-0 font-mono text-[11px] leading-[18px] text-muted" title={timeHover(momentOf(e))}>{clock(momentOf(e))}</span>
              <MarkDot entry={e} />
              <span className="min-w-0 flex-1 break-words leading-[18px]"><Changes entry={e} cap={6} />{whoText(e) && <span className="text-muted">{` · ${whoText(e)}`}</span>}</span>
            </button>
            {e.seq === seq && (
              <div className="border-t bg-bg">
                {loading && <p role="status" className="px-3 py-2 text-muted">Reading what changed…</p>}
                {err && <div className="px-3 py-2"><Problem>{err}</Problem></div>}
                {data?.diff?.length > 0 && <Diff lines={data.diff} cut={data.diffCut} max="max-h-80" />}
                <div className="flex flex-wrap items-center gap-1.5 px-3 py-2">
                  <Button size="sm" variant="outline" onClick={() => ctx.goTo?.(momentOf(e))}>Board at this moment</Button>
                  {e.op !== 'del' && moments.length > 0 && <Button size="sm" variant="outline" onClick={() => readYaml(momentOf(e))}>Its YAML then</Button>}
                </div>
                {yaml && (
                  <div className="border-t">
                    <div className="flex items-center gap-2 px-3 py-1 text-muted">YAML at {fmtTime(yaml.at)}<span className="ml-auto"><CopyButton text={yaml.text} title="Copy the YAML" /></span></div>
                    <Problem>{yaml.err}</Problem>
                    {!yaml.err && <pre className="max-h-96 overflow-auto px-3 pb-2 font-mono text-[11px] leading-[18px]">{yaml.text || 'Reading…'}</pre>}
                  </div>
                )}
              </div>
            )}
          </li>
        ))}
      </ul>
      {fold.n > 0 && <p className="px-3 py-2 text-muted">{quiet ? 'Quiet changes are shown.' : `${fold.text} folded.`} <button type="button" className="text-primary underline" onClick={() => setQuiet((q) => !q)}>{quiet ? 'Fold them' : 'Show all'}</button></p>}
      {h?.others?.length > 0 && (
        <div className="border-t px-3 py-2">
          <div className="mb-1 font-medium text-muted">Others that had this name</div>
          {h.others.map((o) => (
            <button key={o.uid} type="button" title="Go to the board as it was when this one was last there" onClick={() => ctx.goTo?.(o.deleted ? Math.max(o.first, o.deleted - 1) : o.last)} className="block text-left text-primary hover:underline">
              {fmtTime(o.first)} to {o.deleted ? `${fmtTime(o.deleted)}, deleted` : fmtTime(o.last)}
            </button>
          ))}
        </div>
      )}
    </div>
  )
}

const TL = 22
function Timeline({ h, entries, seq, at, onPick }) {
  const box = useRef(null)
  const width = useWidth(box, 380)
  const from = h?.first || entries[0]?.t || 0
  const to = Math.max(h?.last || 0, entries.at(-1)?.t || 0, from + 1000)
  const x = (t) => 3 + ((t - from) / (to - from)) * (width - 8)
  return (
    <div ref={box}>
      <svg width="100%" height={TL} viewBox={`0 0 ${width} ${TL}`} role="img" aria-label="When it changed" className="block rounded bg-surface2">
        <line x1="0" x2={x(h?.deleted || to)} y1={TL - 4} y2={TL - 4} stroke="var(--muted)" opacity="0.5" />
        {/* The past few hundred are enough to see when; the list has them all. */}
        {entries.filter((e) => !e.quiet).slice(-400).map((e) => {
          const tall = e.op === 'add' || e.op === 'del' ? 15 : e.op === 'event' ? 6 : 10
          return <rect key={e.seq} x={x(e.t) - 1.5} y={TL - 4 - tall} width={e.seq === seq ? 4 : 3} height={tall} rx="1" fill={e.seq === seq ? 'var(--primary)' : MARK_FILL[markTone(e)]} className="cursor-pointer" onClick={() => onPick(e)}><title>{`${fmtTime(e.t)} ${entryText(e)}`}</title></rect>
        })}
        {at >= from && at <= to && <line x1={x(at)} x2={x(at)} y1="0" y2={TL} stroke="var(--primary)" strokeWidth="1.5" />}
      </svg>
      <div className="flex justify-between font-mono text-[10px] text-muted"><span>{clock(from, false)}</span><span>{clock(to, false)}</span></div>
    </div>
  )
}

// Generation is the settings' version and the one its controller has acted on.
export function Generation({ gen }) {
  if (!gen?.generation) return null
  const behind = gen.observed > 0 && gen.observed < gen.generation
  return (
    <p className={behind ? 'text-warning' : 'text-muted'} title="Kubernetes numbers each change of an object's settings (generation). Its controller writes the number it last acted on (observed generation).">
      Generation {gen.generation}{gen.observed > 0 ? `, observed ${gen.observed}${behind ? `: its controller has not acted on the last ${gen.generation - gen.observed === 1 ? 'change' : `${gen.generation - gen.observed} changes`} yet` : ''}` : ''}.
    </p>
  )
}

export function Restarts({ list, from, to }) {
  const total = list.at(-1).n
  const base = list[0].n
  const end = Math.max(to || 0, list.at(-1).t, (from || list[0].t) + 1)
  const start = Math.min(from || list[0].t, list[0].t)
  if (total === 0) return null
  const x = (t) => ((t - start) / Math.max(1, end - start)) * 120
  const y = (n) => 18 - (total > base ? ((n - base) / (total - base)) * 15 : 0)
  let d = `M0,${y(base)}`
  for (const p of list) d += ` H${x(p.t).toFixed(1)} V${y(p.n).toFixed(1)}`
  return (
    <p className="flex items-center gap-2 text-muted">
      {count(total, 'restart')}{total > base ? `, ${total - base} of them recorded; the last at ${clock(list.at(-1).t)}` : ' before the recording began'}.
      {total > base && <svg width="120" height="20" viewBox="0 0 120 20" role="img" aria-label="Restarts over time"><path d={`${d} H120`} fill="none" stroke="var(--warning)" strokeWidth="1.5" /></svg>}
    </p>
  )
}
