import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { fmtDateTime, timeHover, useTimeZone } from '../../lib/time.js'
import {
  NO_FILTER, PRESETS, clock, count, entriesCSV, entryText, filterEntries, foldText, isChange, kindsIn, momentOf, whoText, zoneText,
} from '../../lib/k8sTime.js'
import EntryDetail from './EntryDetail.jsx'
import { Changes, MarkDot, ObjectName, SendToCase, changes, fileName, saveFile, smallField } from './timeParts.jsx'

// JournalView: every change, as a table, and the picked one in full. Props: { ctx }.
//
// A row moves the board to its moment; the marked row is where the board is.

const ROW = 44
const GRID = 'grid grid-cols-[5.5rem_minmax(9rem,14rem)_minmax(12rem,1fr)_minmax(6rem,10rem)] gap-3'
const TONES = [['', 'Any state'], ['bad', 'Broken'], ['warn', 'Changing'], ['ok', 'Healthy'], ['done', 'Finished'], ['gone', 'Deleted']]

export default function JournalView({ ctx, start }) {
  useTimeZone()
  const [f, setF] = useState(() => ({ ...NO_FILTER, ...(start || {}) }))
  const [newest, setNewest] = useState(true)
  const [picked, setPicked] = useState(0) // seq
  const set = (p) => setF((x) => ({ ...x, ...p }))
  const entries = useMemo(() => ctx?.entries || [], [ctx?.entries])
  const { rows, folded, total } = useMemo(() => filterEntries(entries, f), [entries, f])
  const kinds = useMemo(() => kindsIn(entries), [entries])
  const byName = useMemo(() => { const m = new Map(); for (const e of entries) if (e.uid && e.name) m.set(e.uid, e); return m }, [entries])
  const at = ctx?.at || null

  // The row the board stands on: the picked one while the board is at its moment, else the last
  // one before it.
  const here = useMemo(() => {
    if (!at) return null
    const p = picked && entries.find((e) => e.seq === picked)
    if (p && momentOf(p) === at) return p
    for (let i = rows.length - 1; i >= 0; i--) if (rows[i].t <= at && (isChange(rows[i]) || rows[i].op === 'event')) return rows[i]
    return null
  }, [at, picked, entries, rows])

  const pick = useCallback((e) => {
    setPicked(e.seq)
    ctx.replay?.pause?.()
    ctx.goTo?.(momentOf(e))
  }, [ctx])

  if (!ctx?.src) return null
  if (ctx.comparing && ctx.board?.compare) return <Between ctx={ctx} c={ctx.board.compare} />
  if (/^(dump|upload):/.test(ctx.src)) return <p className="p-4 text-sm text-muted">A capture is one moment of a cluster: there are no changes in it. Compare two captures to see what is different between them.</p>

  const fold = foldText(folded)
  const sel = ctx.sel?.key && byName.get(ctx.sel.key)
  const filtered = f.preset !== 'all' || f.kind || f.tone || f.uid || f.text
  const shown = rows.filter((e) => e.op !== 'gap').length
  const list = newest ? [...rows].reverse() : rows
  const span = rows.length ? { from: momentOf(rows[0]), to: momentOf(rows[rows.length - 1]) } : null
  return (
    <div className="@container h-full min-h-0 overflow-auto">
    <div className="flex flex-col gap-3 @4xl:h-full @4xl:flex-row">
      <section aria-label="Changes" className="flex min-w-0 flex-col rounded-xl border bg-surface @4xl:min-h-0 @4xl:flex-1">
        <header className="flex flex-wrap items-center gap-2 border-b px-3 py-2">
          <div className="min-w-48 flex-1">
            <h2 className="text-sm font-semibold text-fg">Changes</h2>
            <p className="truncate text-xs text-muted" title={`Every value that changed, with what it was. Times are in ${zoneText()}.`}>Pick a row to see the board at that moment.</p>
          </div>
          <div role="group" aria-label="Which changes" className="flex flex-wrap gap-1">
            {PRESETS.map(([id, text]) => (
              <button key={id} type="button" aria-pressed={f.preset === id} onClick={() => set({ preset: id })}
                className={`rounded-full border px-2.5 py-0.5 text-xs ${f.preset === id ? 'border-primary/30 bg-primary/15 text-primary' : 'text-muted hover:bg-surface2 hover:text-fg'}`}
                title={id === 'asked' ? 'Changes to what was asked for: an object’s spec' : undefined}>{text}</button>
            ))}
          </div>
          <div className="flex w-full flex-wrap items-center gap-2">
            <select aria-label="Kind" className={smallField} value={f.kind} onChange={(e) => set({ kind: e.target.value })}>
              <option value="">Any kind</option>{kinds.map((k) => <option key={k} value={k}>{k}</option>)}
            </select>
            <select aria-label="State after the change" className={smallField} value={f.tone} onChange={(e) => set({ tone: e.target.value })}>{TONES.map(([v, t]) => <option key={v} value={v}>{t}</option>)}</select>
            <input aria-label="Find in the changes" type="search" className={`${smallField} min-w-40 flex-1`} placeholder="Find an object, a value or who changed it" value={f.text} onChange={(e) => set({ text: e.target.value })} />
            {f.uid ? (
              <button type="button" onClick={() => set({ uid: '' })} title="Show every object again" className="inline-flex items-center gap-1 rounded-full bg-primary/15 px-2 py-0.5 text-xs text-primary">Only {byName.get(f.uid)?.name || 'one object'}<Icon.Close size={11} /></button>
            ) : sel ? <button type="button" onClick={() => set({ uid: ctx.sel.key })} className="rounded-full border px-2 py-0.5 text-xs text-muted hover:bg-surface2 hover:text-fg">Only {sel.name}</button> : null}
            {filtered && <button type="button" className="text-xs text-primary underline" onClick={() => setF((x) => ({ ...NO_FILTER, quiet: x.quiet }))}>Clear</button>}
          </div>
        </header>
        <JournalTable rows={list} here={here?.seq || 0} onPick={pick} newest={newest} onOrder={() => setNewest((v) => !v)}
          empty={total ? 'No change passes these filters.' : ctx.feed?.loading ? 'Reading the changes…' : 'Nothing has changed since the recording began.'} />
        <footer className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-t px-3 py-2 text-xs text-muted">
          <span>{count(shown, 'change')} of {total.toLocaleString('en-US')} shown{fold.n ? `: ${fold.text} ${fold.n === 1 ? 'is' : 'are'} folded` : ''}.{ctx.feed?.cut && entries.length ? ` The list begins at ${clock(entries[0].t)}; what is older is on the recorder.` : ''}</span>
          {(fold.n > 0 || f.quiet) && <button type="button" className="text-primary underline" onClick={() => set({ quiet: !f.quiet })}>{f.quiet ? 'Fold the quiet ones' : 'Show all'}</button>}
          <span className="ml-auto flex items-center gap-2">
            <Button size="sm" variant="outline" disabled={!shown} title={`These ${changes(shown)}, one per line`} onClick={() => saveFile(`${fileName(ctx.feed?.label)}-changes.csv`, entriesCSV(rows))}>Download as CSV</Button>
            {span && <SendToCase src={ctx.src} what={span} label="Send this window to an investigation" />}
          </span>
        </footer>
      </section>
      <aside aria-label="The picked change" className="min-w-0 @4xl:w-[26rem] @4xl:shrink-0 @4xl:overflow-auto @6xl:w-[30rem]">
        <EntryDetail ctx={ctx} entry={here} onPick={pick} onOnly={(uid) => set({ uid })} />
      </aside>
    </div>
    </div>
  )
}

// Between is the changes of a comparison on the board (Compare.jsx).
function Between({ ctx, c }) {
  const [quiet, setQuiet] = useState(false)
  const { rows, folded } = filterEntries(c.entries, { ...NO_FILTER, quiet })
  return (
    <section aria-label="Changes between the two" className="flex h-full min-h-0 flex-col rounded-xl border bg-surface">
      <header className="border-b px-3 py-2">
        <h2 className="text-sm font-semibold text-fg">{c.sameSource ? 'Changes between the two moments' : 'What is different'}</h2>
        <p className="text-xs text-muted">{c.title}{c.sameSource ? '' : '. The two are not one recording, so when each came about is not known.'}</p>
      </header>
      <JournalTable rows={rows} height="min-h-24 flex-1" empty="Nothing is different." onPick={(e) => ctx.open?.(e.uid, 'state')} noTime={!c.sameSource} />
      <footer className="flex gap-3 border-t px-3 py-2 text-xs text-muted">
        <span>{count(rows.length, 'change')}{folded.length ? `, ${foldText(folded).text} folded` : ''}.</span>
        {(folded.length > 0 || quiet) && <button type="button" className="text-primary underline" onClick={() => setQuiet((q) => !q)}>{quiet ? 'Fold the quiet ones' : 'Show all'}</button>}
      </footer>
    </section>
  )
}

// JournalTable draws the rows in sight and nothing else. here: the marked row's seq.
export function JournalTable({ rows, here = 0, onPick, empty, newest = false, onOrder, noTime, height = 'h-[50vh] @4xl:h-auto @4xl:min-h-24 @4xl:flex-1' }) {
  const box = useRef(null)
  const [top, setTop] = useState(0)
  const [tall, setTall] = useState(600)
  useEffect(() => {
    const el = box.current
    if (!el || typeof ResizeObserver === 'undefined') return undefined
    const o = new ResizeObserver(() => setTall(el.clientHeight || 600))
    o.observe(el)
    return () => o.disconnect()
  }, [])

  // New rows arrive on top: what is being read stays where it is.
  const first = useRef(null)
  useLayoutEffect(() => {
    const el = box.current
    const was = first.current
    first.current = rows[0]?.seq ?? null
    if (!el || !newest || was === null || el.scrollTop < ROW) return
    const i = rows.findIndex((r) => r.seq === was)
    if (i > 0) el.scrollTop += i * ROW
  }, [rows, newest])

  // The marked row is kept in sight as the replay moves it.
  useEffect(() => {
    const el = box.current
    if (!el || !here) return
    const i = rows.findIndex((r) => r.seq === here)
    if (i < 0) return
    const y = i * ROW
    if (y < el.scrollTop) el.scrollTop = Math.max(0, y - ROW)
    else if (y + ROW > el.scrollTop + el.clientHeight) el.scrollTop = y - el.clientHeight + ROW * 2
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [here])

  const from = Math.max(0, Math.floor(top / ROW) - 6)
  const to = Math.min(rows.length, Math.ceil((top + tall) / ROW) + 6)
  const key = (e, i) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key]
    if (e.key === 'Enter') { e.preventDefault(); e.stopPropagation(); onPick?.(rows[i]); return }
    if (!step || !rows[i + step]) return
    e.preventDefault()
    e.stopPropagation()
    const el = box.current
    const y = (i + step) * ROW
    if (y < el.scrollTop) el.scrollTop = y
    else if (y + ROW > el.scrollTop + el.clientHeight) el.scrollTop = y - el.clientHeight + ROW
    requestAnimationFrame(() => el.querySelector(`[data-i="${i + step}"]`)?.focus())
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-x-auto">
      <div role="table" aria-label="Changes" aria-rowcount={rows.length} className="flex min-h-0 min-w-[36rem] flex-1 flex-col text-xs">
        <div role="row" className={`${GRID} overflow-hidden border-b px-3 py-1.5 text-[11px] text-muted`} style={{ scrollbarGutter: 'stable' }}>
          <span role="columnheader" aria-sort={newest ? 'descending' : 'ascending'}>{onOrder
            ? <button type="button" onClick={onOrder} title={newest ? 'Newest first. Press for oldest first' : 'Oldest first. Press for newest first'} className="flex items-center gap-1 hover:text-fg">When<Icon.Chevron size={10} className={newest ? '' : 'rotate-180'} /></button> : 'When'}</span>
          <span role="columnheader">Object</span><span role="columnheader">What changed</span><span role="columnheader">Changed by</span>
        </div>
        <div ref={box} onScroll={(e) => setTop(e.currentTarget.scrollTop)} className={`${height} overflow-y-auto`} style={{ scrollbarGutter: 'stable' }}>
          {rows.length === 0 && <p className="px-3 py-6 text-center text-muted">{empty || 'Nothing here.'}</p>}
          <div className="relative" style={{ height: rows.length * ROW }}>
            {rows.slice(from, to).map((e, k) => <Row key={e.seq} e={e} i={from + k} on={e.seq === here} onPick={onPick} onKey={key} noTime={noTime} />)}
          </div>
        </div>
      </div>
    </div>
  )
}

function Row({ e, i, on, onPick, onKey, noTime }) {
  const style = { position: 'absolute', top: i * ROW, left: 0, right: 0, height: ROW }
  if (e.op === 'gap') {
    return (
      <div role="row" data-i={i} style={style} className="flex items-center gap-2 border-b border-dashed bg-surface2/60 px-3 text-muted">
        <span role="cell" className="font-mono text-[11px]">{clock(e.t)} to {clock(e.until)}</span><span role="cell">The cluster was not watched.</span>
      </div>
    )
  }
  const who = whoText(e)
  const at = momentOf(e)
  return (
    <div role="row" data-i={i} data-seq={e.seq} tabIndex={0} aria-current={on || undefined} style={style} onClick={() => onPick?.(e)} onKeyDown={(k) => onKey(k, i)}
      className={`${GRID} cursor-pointer items-center border-b px-3 outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary ${on ? 'bg-warning/15' : 'hover:bg-surface2'} ${e.quiet ? 'opacity-70' : ''}`}>
      <span role="cell" className="font-mono text-[11px] text-muted" title={`${fmtDateTime(at)} · ${timeHover(at)}`}>{noTime ? '' : clock(at)}</span>
      <span role="cell" className="min-w-0"><ObjectName entry={e} /></span>
      <span role="cell" className="flex min-w-0 gap-1.5" title={entryText(e, 99)}><MarkDot entry={e} /><span className="line-clamp-2 min-w-0 break-words leading-[18px]"><Changes entry={e} /></span></span>
      <span role="cell" className="line-clamp-2 break-words text-muted" title={e.by || e.event?.source || undefined}>{who}</span>
    </div>
  )
}
