import { useEffect, useMemo, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { fmtDateTime, fmtShort, fmtTime, inZone, useTimeZone } from '../../lib/time.js'
import { k8sBoardApi, k8sTimeApi } from '../../lib/k8sApi.js'
import { changeText, compareState, count, momentOf } from '../../lib/k8sTime.js'
import { momentBoard } from './useBoard.js'
import { JournalTable } from './JournalView.jsx'
import { Problem, Window, smallField } from './timeParts.jsx'

// Compare: any two of a moment, a capture, a recording and a cluster, as one board: the second one
// with what is different lit, what it was, and what only the first had. Props: { ctx, sources, start, onClose };
// start { a, b } are two sources to compare at once.

const timed = (src) => /^(live|rec|kc):/.test(src || '')
let last = null // { a, b, r } of the last comparison, for when the dialog is opened again

export default function Compare({ ctx, sources, start, onClose }) {
  const here = ctx?.src || ''
  const [a, setA] = useState(() => (start && { src: start.a, at: 0 }) || last?.a || { src: here, at: 0, first: !ctx?.at && timed(here), ...(ctx?.at ? { at: ctx.at } : {}) })
  const [b, setB] = useState(() => (start && { src: start.b, at: 0 }) || last?.b || { src: timed(here) ? here : '', at: 0 })
  const [recordings, setRecordings] = useState([])
  const [r, setR] = useState(start ? null : last?.r || null)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  useEffect(() => { let over = false; k8sTimeApi.recordings().then((l) => { if (!over) setRecordings(l) }).catch(() => {}); return () => { over = true } }, [])
  const options = useMemo(() => sourceOptions(sources, recordings), [sources, recordings])
  const change = (set) => (v) => { set(v); setR(null) }

  const run = async () => {
    setBusy(true); setErr('')
    try {
      const got = await k8sTimeApi.compare({ a: a.src, aAt: a.at, b: b.src, bAt: b.at })
      let entries = got.entries || []
      if (got.sameSource) {
        const [from, to] = [a.at || got.a.at, b.at || got.b.at].sort((x, y) => x - y)
        entries = (await k8sBoardApi.entries(a.src, { from: from + 1, to, quiet: true }))?.entries || []
      }
      const all = { ...got, between: entries }
      last = { a, b, r: all }
      setR(all)
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  useEffect(() => { if (start) run() }, []) // eslint-disable-line react-hooks/exhaustive-deps
  const show = async () => {
    setBusy(true); setErr('')
    try {
      const board = (side, at) => (at ? momentBoard(side.src, at) : k8sBoardApi.board(side.src))
      const [ba, bb] = await Promise.all([board(a, a.at).catch(() => null), board(b, b.at)])
      const state = compareState(r, ba, bb)
      const title = `${sideText(r.a)} compared with ${sideText(r.b)}`
      state.board = { ...state.board, compare: { entries: r.between, sameSource: r.sameSource, title } }
      ctx.showBoard?.(state, `${title}: ${countsText(r.counts)}. What is different is lit; what only the first had is drawn as deleted.`)
      onClose?.()
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const same = a.src && a.src === b.src && a.at === b.at && !a.first
  return (
    <Window title="Compare" sub="Two moments of one recording, two captures, a capture and a running cluster, or two clusters." wide onClose={onClose}>
      <div className="grid gap-3 sm:grid-cols-[1fr_auto_1fr]">
        <Side label="From" v={a} onChange={change(setA)} options={options} ctx={ctx} />
        <button type="button" title="Swap the two" aria-label="Swap the two" onClick={() => { setA(b); setB(a); setR(null) }} className="self-center rounded-lg border p-1.5 text-muted hover:bg-surface2 hover:text-fg"><Icon.Refresh size={14} /></button>
        <Side label="To" v={b} onChange={change(setB)} options={options} ctx={ctx} />
      </div>
      <div className="mt-3 flex flex-wrap items-center gap-2">
        <Button size="sm" disabled={!a.src || !b.src || busy || same} why={same ? 'Both sides are the same moment' : 'Pick both sides first'} onClick={run}>{busy && !r ? 'Comparing…' : 'Compare'}</Button>
        {r && <Button size="sm" variant="outline" disabled={busy} onClick={show}>Show on the board</Button>}
        <Problem>{err}</Problem>
      </div>
      {r && <CompareResult r={r} onPick={r.sameSource && r.a?.src === ctx?.src ? (e) => { onClose?.(); ctx.goTo?.(momentOf(e)) } : undefined} />}
    </Window>
  )
}

// sourceOptions is every source there is to pick: [group, [[src, label]]].
export function sourceOptions(sources, recordings) {
  const s = sources || {}
  return [
    ['Running clusters', (s.targets || []).map((t) => [t.src || `live:${t.stackId}/${t.frameId}`, `${t.stackName} · ${t.label}`])],
    ['Clusters by kubeconfig', (s.clusters || []).map((c) => [c.src || `kc:${c.id}`, c.name || c.label])],
    ['Recordings', (recordings || []).map((r) => [r.src, r.name])],
    ['Captures', (s.dumps || []).map((d) => [d.src || `dump:${d.id}`, `${d.cluster} · ${fmtDateTime(d.capturedAt)}`])],
    ['Uploaded', (s.uploads || []).map((u) => [u.src || `upload:${u.token}`, u.name || u.label || u.cluster])],
  ].filter(([, l]) => l.length)
}

// A capture's name has its moment in it.
const sideText = (s) => `${inZone(s?.label) || s?.src || 'one side'}${s?.at && !/^(dump|upload)$/.test(s?.kind) ? ` at ${fmtShort(s.at, { seconds: true })}` : ''}`
const countsText = (c) => [`${c?.changed || 0} changed`, `${c?.added || 0} new`, `${c?.gone || 0} gone`, `${c?.same || 0} the same`].join(', ')

function Side({ label, v, onChange, options, ctx }) {
  useTimeZone()
  const [span, setSpan] = useState(null) // { src, from, to, marks, bursts }
  const known = options.some(([, l]) => l.some(([s]) => s === v.src))
  useEffect(() => {
    if (!timed(v.src)) return undefined
    let over = false
    k8sTimeApi.summary(v.src, { n: 1 }).then((r) => {
      if (over || !r) return
      setSpan({ ...r, src: v.src })
      // The first moment there is, until another is picked.
      if (v.first && r.from) onChange({ src: v.src, at: r.from })
    }).catch(() => {})
    return () => { over = true }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [v.src])
  const s = span?.src === v.src && span.to > span.from ? span : null
  const named = s ? [
    ...(s.marks || []).filter((m) => m.op !== 'note').map((m) => [momentOf(m), m.text]),
    ...(s.bursts || []).flatMap((b) => [[b.from - 1, `before ${b.text}`], [b.to, `after ${b.text}`]]),
  ].filter(([t]) => t >= s.from && t <= s.to).sort((x, y) => x[0] - y[0]) : []
  const at = v.at || s?.to || 0
  return (
    <fieldset className="min-w-0 space-y-2 rounded-xl border p-3 text-xs">
      <legend className="px-1 font-semibold text-fg">{label}</legend>
      <select aria-label={`${label}: source`} className={`${smallField} w-full`} value={v.src} onChange={(e) => onChange({ src: e.target.value, at: 0 })}>
        {!v.src && <option value="">Pick a source</option>}
        {v.src && !known && <option value={v.src}>{(v.src === ctx?.src && ctx?.feed?.label) || v.src}</option>}
        {options.map(([group, l]) => <optgroup key={group} label={group}>{l.map(([src, text]) => <option key={src} value={src}>{text}</option>)}</optgroup>)}
      </select>
      {timed(v.src) && (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <select aria-label={`${label}: moment`} className={`${smallField} max-w-full`} value={v.at === 0 ? '0' : named.some(([t]) => t === v.at) ? String(v.at) : v.at === ctx?.at ? String(v.at) : v.at === s?.from ? 'first' : 'x'}
              onChange={(e) => { const x = e.target.value; if (x !== 'x') onChange({ src: v.src, at: x === 'first' ? s.from : Number(x) }) }}>
              <option value="0">{v.src.startsWith('rec:') ? 'The end' : 'Now'}</option>
              {s && <option value="first">The beginning</option>}
              {ctx?.at && v.src === ctx.src && <option value={ctx.at}>The moment on the board, {fmtTime(ctx.at)}</option>}
              {named.map(([t, text], i) => <option key={`${t} ${i}`} value={t}>{fmtTime(t)} {text}</option>)}
              <option value="x" disabled>Another moment</option>
            </select>
            <span className="font-mono text-muted">{v.at ? fmtShort(v.at, { seconds: true }) : ''}</span>
          </div>
          {s && <input type="range" aria-label={`${label}: moment on the recording`} aria-valuetext={fmtTime(at)} className="w-full accent-[var(--primary)]" min={s.from} max={s.to} step={1000} value={at}
            onChange={(e) => { const t = Number(e.target.value); onChange({ src: v.src, at: t >= s.to - 1000 ? 0 : t }) }} />}
        </>
      )}
    </fieldset>
  )
}

const STATE = { changed: ['changed', 'bg-warning/15 text-warning'], added: ['new', 'bg-info/15 text-info'], gone: ['gone', 'bg-surface2 text-muted'] }
const MOST = 300

export function CompareResult({ r, onPick }) {
  useTimeZone()
  const [tab, setTab] = useState('objects')
  const diff = (r?.objects || []).filter((o) => o.state !== 'same')
  const rows = (r?.between || []).filter((e) => !e.quiet && e.op !== 'base')
  return (
    <div className="mt-3 border-t pt-3">
      <p className="text-sm"><strong>{countsText(r?.counts)}.</strong> <span className="text-xs text-muted">{sideText(r?.a)}, then {sideText(r?.b)}.</span></p>
      {r?.leftOut?.length > 0 && <p className="mt-1 text-xs text-muted" title={r.leftOut.join(', ')}>{`Left out: ${r.leftOut.length === 1 ? r.leftOut[0] : `${r.leftOut.length} kinds`} that only one of the two can hold. A capture has every kind and no Secrets, a cluster is watched for the ones of the board.`}</p>}
      {r?.sameSource && (
        <div role="group" aria-label="What to list" className="mt-2 flex gap-1 text-xs">
          {[['objects', 'What is different'], ['between', `${count(rows.length, 'change')} in between`]].map(([id, text]) => (
            <button key={id} type="button" aria-pressed={tab === id} onClick={() => setTab(id)} className={`rounded-full border px-2.5 py-0.5 ${tab === id ? 'border-primary/30 bg-primary/15 text-primary' : 'text-muted hover:bg-surface2'}`}>{text}</button>
          ))}
        </div>
      )}
      {tab === 'between' && r?.sameSource ? <div className="mt-2 rounded-lg border"><JournalTable rows={rows} height="h-[40vh]" empty="Nothing changed between the two." onPick={onPick} /></div> : (
        <ul className="mt-2 divide-y text-xs">
          {diff.length === 0 && <li className="py-3 text-muted">Nothing is different.</li>}
          {diff.slice(0, MOST).map((o) => (
            <li key={o.uid} className="flex gap-3 py-1.5">
              <span className={`h-fit w-16 shrink-0 rounded-full px-2 text-center ${STATE[o.state]?.[1] || ''}`}>{STATE[o.state]?.[0] || o.state}</span>
              <span className="w-56 shrink-0 break-words"><span className="block text-[11px] text-muted">{o.kind}{o.namespace ? ` · ${o.namespace}` : ''}</span><span className="font-medium">{o.name}</span></span>
              <span className="min-w-0 flex-1 break-words text-muted">{o.state === 'changed' ? <>{o.recreated && 'Deleted and created again. '}{(o.changes || []).slice(0, 6).map((c) => changeText(c)).join('; ')}{o.changes?.length > 6 ? `; and ${o.changes.length - 6} more` : ''}</> : o.summary}</span>
            </li>
          ))}
          {diff.length > MOST && <li className="py-2 text-muted">and {diff.length - MOST} more. Show it on the board to see them all.</li>}
        </ul>
      )}
    </div>
  )
}
