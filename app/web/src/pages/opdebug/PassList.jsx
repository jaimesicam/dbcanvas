import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button } from '../../components/ui.jsx'
import { fmtTime, fmtShort, timeHover, useTimeZone } from '../../lib/time.js'
import {
  CLASSES, KEYS, barOf, choicesOf, countsOf, didText, durText, filterPasses, foldMembers, foldPasses, foldedNote, holdList, idsMissing, isRunning, mergePasses, moveRow, nameOf, nsOf,
  orderPair, pickPass, plural, scaleOf, scaleText, shortController, toneOf, waitingCount, whyNotCompare, whyText,
} from '../../lib/opdPasses.js'
import { Spin, chip, usePersisted } from '../k8s/LogBits.jsx'
import { selectCls } from '../k8s/bits.jsx'
import { How, Section, ToneDot, linkCls } from './passBits.jsx'

// PassList: one row for each run of a Reconcile, newest first, live. While somebody reads it (the
// pointer or the focus is in it, or it is scrolled) nothing moves: newer passes wait behind a button.
//   ctx, filter { class, controller, object, error }, onFilter(patch), onCompare(a, b)

const COLS = 'grid-cols-[4.75rem_minmax(7rem,.9fr)_minmax(0,1.5fr)_8.25rem_minmax(0,1.6fr)_0.75rem]'
const DRAWN = 300

export default function PassList({ ctx, filter, onFilter, onCompare, empty = null, start = {} }) {
  useTimeZone()
  const [all, setAll] = usePersisted('dbcanvas.opd.everypass', false)
  const [older, setOlder] = useState({ of: '', passes: [], busy: false, end: false, err: '' })
  const [hold, setHold] = useState({ hover: false, focus: false, scrolled: false })
  const [frozen, setFrozen] = useState(start.held || null)
  const [open, setOpen] = useState(() => new Set(start.open || []))
  const [picked, setPicked] = useState(start.picked || [])
  const [at, setAt] = useState('')
  const [most, setMost] = useState(DRAWN)
  const box = useRef(null)
  const scale = useRef(0)

  const mine = older.of === ctx.src ? older : { passes: [], busy: false, end: false, err: '' }
  const latest = useMemo(() => mergePasses(mine.passes, ctx.passes), [mine.passes, ctx.passes])
  const holding = hold.hover || hold.focus || hold.scrolled
  const { passes, waiting } = useMemo(() => holdList(frozen, latest), [frozen, latest])
  // The list stands still from the moment somebody begins to read it, not from the first change.
  const now = useRef(latest)
  now.current = passes
  useEffect(() => { setFrozen(holding ? now.current : null) }, [holding])
  useEffect(() => { setFrozen(null); setPicked([]); setOpen(new Set()); setAt('') }, [ctx.src])

  const shown = useMemo(() => filterPasses(passes, filter), [passes, filter])
  const rows = useMemo(() => foldPasses(shown, { all }), [shown, all])
  scale.current = scaleOf(shown, scale.current)
  const counts = countsOf(latest, filter)
  const choices = useMemo(() => choicesOf(latest, ctx.controllers?.length ? ctx.controllers : ctx.target?.controllers, filter.controller), [latest, ctx.controllers, ctx.target, filter.controller])
  const fresh = waitingCount(waiting, filter)
  const byId = useMemo(() => new Map([...latest, ...passes].map((p) => [p.id, p])), [latest, passes])
  const first = byId.get(picked[0])
  const second = byId.get(picked[1])

  const showNew = () => {
    setFrozen(holding ? latest : null)
    if (box.current) box.current.scrollTop = 0
  }
  const toggle = (row, want) => {
    const next = new Set(open)
    const is = next.has(row.key)
    if (want === is) return
    if (is) next.delete(row.key); else next.add(row.key)
    setOpen(next)
  }
  const pick = (p) => { if (!(picked.length === 1 && whyNotCompare(first, p))) setPicked(pickPass(picked, p.id)) }

  const readOlder = async () => {
    const last = latest[latest.length - 1]
    if (!last) return
    setOlder({ ...mine, of: ctx.src, busy: true, err: '' })
    try {
      const r = await ctx.api.passes({ before: last.foldFrom || last.start, n: 200, all, controller: filter.controller, object: filter.object, class: filter.class === 'all' ? '' : filter.class })
      const got = r?.passes || []
      setOlder((o) => ({ of: ctx.src, passes: mergePasses(o.passes, got), busy: false, end: got.length === 0, err: '' }))
      setMost((n) => n + got.length)
    } catch (e) { setOlder((o) => ({ ...o, busy: false, err: e.message })) }
  }

  const onKeyDown = (e) => {
    if (e.metaKey || e.ctrlKey || e.altKey) return
    const list = [...box.current.querySelectorAll('[data-row]')]
    const i = list.indexOf(e.target.closest('[data-row]'))
    const to = moveRow(e.key, i, list.length)
    if (to >= 0) { e.preventDefault(); e.stopPropagation(); list[to].querySelector('[data-open]')?.focus(); return }
    if (e.key === 'n' && fresh > 0) { e.preventDefault(); showNew(); requestAnimationFrame(() => box.current?.querySelector('[data-open]')?.focus()); return }
    if (e.key === 'Escape' && picked.length) { e.preventDefault(); e.stopPropagation(); setPicked([]); return }
    const el = list[i]
    if (!el) return
    const row = rows.find((r) => r.key === el.dataset.row)
    if (row?.n > 1 && (e.key === 'ArrowRight' || e.key === 'ArrowLeft')) { e.preventDefault(); toggle(row, e.key === 'ArrowRight'); return }
    if (e.key === 'c' && el.dataset.pass) { e.preventDefault(); const p = byId.get(el.dataset.pass); if (p) pick(p) }
  }

  const drawn = rows.slice(0, most)
  // One stop for Tab: the row last visited, or the first.
  const stopAt = drawn.some((r) => r.key === at) ? at : drawn[0]?.key
  const rowProps = { ctx, scale: scale.current, picked, first, pick, focusAt: stopAt, setAt }
  return (
    <Section id="opd-passes" title="Reconcile passes" sub={`One row for each run of a Reconcile, newest first. A full bar is ${scaleText(scale.current)}.`}
      action={(
        <div className="flex flex-wrap items-center gap-1.5">
          <div role="group" aria-label="Show" className="flex flex-wrap gap-1.5">
            {CLASSES.map((c) => <button key={c.id} type="button" aria-pressed={filter.class === c.id} onClick={() => onFilter({ class: c.id })} className={chip(filter.class === c.id)}>{c.label} <span className="font-mono text-[11px]">{counts[c.id].toLocaleString('en-US')}</span></button>)}
          </div>
          <Pick label="Controller" none="Every controller" rows={choices.controllers} value={filter.controller} text={shortController} onChange={(controller) => onFilter({ controller, object: '' })} />
          <Pick label="Object" none="Every object" rows={choices.objects} value={filter.object} text={nameOf} onChange={(object) => onFilter({ object })} />
        </div>
      )}>
      {filter.error && (
        <p className="flex items-baseline gap-3 border-b bg-surface2/60 px-4 py-2 text-xs text-muted"><span className="min-w-0 truncate">Only passes that failed with: <span className="font-mono text-[11px] text-fg">{filter.error}</span></span>
          <button type="button" className={linkCls} onClick={() => onFilter({ error: '', ids: [] })}>Show the others</button></p>
      )}
      <div className="relative">
        <div className={`grid ${COLS} gap-3 border-b py-2 pl-[3.75rem] pr-4 text-[11px] text-muted`} aria-hidden="true">
          <span>When</span><span>Controller and object</span><span>Why it ran</span><span>Time</span><span>What it did</span><span />
        </div>
        {fresh > 0 && (
          <div className="pointer-events-none absolute inset-x-0 top-9 z-10 flex justify-center">
            <button type="button" onClick={showNew} className="pointer-events-auto inline-flex items-center gap-1.5 rounded-full bg-primary px-3 py-1 text-xs font-medium text-primary-fg shadow-lg">{plural(fresh, 'new pass', 'new passes')}</button>
          </div>
        )}
        <div ref={box} role="group" aria-label="Passes, newest first" onKeyDown={onKeyDown}
          onPointerEnter={(e) => { if (e.pointerType === 'mouse') setHold((h) => ({ ...h, hover: true })) }}
          onPointerLeave={() => setHold((h) => ({ ...h, hover: false }))}
          onFocus={() => setHold((h) => (h.focus ? h : { ...h, focus: true }))}
          onBlur={(e) => { if (!e.currentTarget.contains(e.relatedTarget)) setHold((h) => ({ ...h, focus: false })) }}
          onScroll={(e) => { const s = e.currentTarget.scrollTop > 4; setHold((h) => (h.scrolled === s ? h : { ...h, scrolled: s })) }}
          className="max-h-[36rem] overflow-y-auto overscroll-contain [overflow-anchor:none]">
          {!rows.length && (empty && !latest.length ? empty : (
            <p className="px-4 py-6 text-center text-xs text-muted">{latest.length ? 'No pass here goes with these filters. ' : ''}{latest.length > 0 && <button type="button" className={linkCls} onClick={() => onFilter({ class: 'all', controller: '', object: '', error: '', ids: [] })}>Show all of them</button>}</p>
          ))}
          {drawn.map((r) => <PassRow key={r.key} row={r} open={open.has(r.key)} onToggle={() => toggle(r)} {...rowProps} />)}
          {(rows.length > most || (latest.length > 0 && !mine.end)) && (
            <div className="flex items-center gap-3 px-4 py-2.5">
              {rows.length > most ? <button type="button" className={linkCls} onClick={() => setMost(most + DRAWN)}>Show {Math.min(DRAWN, rows.length - most)} more</button>
                : <button type="button" className={linkCls} disabled={mine.busy} onClick={readOlder}>Look for older passes</button>}
              {mine.busy && <Spin label="Reading older passes" />}
              {mine.err && <span role="alert" className="text-xs text-danger">{mine.err}</span>}
            </div>
          )}
        </div>
      </div>
      <div className="flex min-h-10 flex-wrap items-center gap-x-4 gap-y-1.5 border-t px-4 py-2 text-xs text-muted">
        {picked.length > 0 ? (
          <span role="status" className="flex flex-wrap items-center gap-2 text-fg">
            {picked.length === 1 ? `Picked the pass of ${fmtTime(first?.start)}. Pick another one to compare it with.` : `Picked ${fmtTime(first?.start)} and ${fmtTime(second?.start)}.`}
            {first && second && <Button size="sm" onClick={() => { const [a, b] = orderPair(first, second); onCompare(a.id, b.id) }}>Compare the two</Button>}
            <button type="button" className={linkCls} onClick={() => setPicked([])}>Drop</button>
          </span>
        ) : (
          <>
            <span>{all ? 'Every pass has its own row.' : foldedNote(rows) || 'Quiet passes fold into one row.'}</span>
            <button type="button" aria-pressed={all} className={linkCls} onClick={() => setAll(!all)}>{all ? 'Fold the quiet ones' : 'Show every pass'}</button>
          </>
        )}
        <span className="ml-auto hidden text-[11px] 2xl:inline" title={KEYS.map((k) => `${k.on.join(' ')}  ${k.what}`).join('\n')}>↑ ↓ move, Enter opens, c picks to compare</span>
      </div>
    </Section>
  )
}

function Pick({ label, none, rows, value, text, onChange }) {
  if (rows.length < 2 && !value) return null
  const known = rows.some((r) => r.id === value)
  return (
    <select aria-label={label} value={value} onChange={(e) => onChange(e.target.value)} className={`${selectCls} max-w-44`}>
      <option value="">{none}</option>
      {value && !known && <option value={value}>{text(value)} (0)</option>}
      {rows.map((r) => <option key={r.id} value={r.id}>{text(r.id)}{label === 'Object' && rows.some((o) => o.id !== r.id && nameOf(o.id) === nameOf(r.id)) ? `, ${nsOf(r.id)}` : ''} ({r.n})</option>)}
    </select>
  )
}

// PassRow is one row, and the single passes under it when it is a fold that is open.
export function PassRow({ row, open, onToggle, ctx, ...rest }) {
  const missing = row.n > 1 && open ? idsMissing(row) : []
  const unnamed = row.members.some((p) => p.fold > 1 && !p.foldIds?.length)
  const [more, setMore] = useState({ of: '', passes: [], err: '', busy: false })
  const want = open && (missing.length || unnamed) ? `${row.key} ${row.n}` : ''
  useEffect(() => {
    if (!want || more.of === want) return undefined
    let over = false
    setMore((m) => ({ ...m, of: want, busy: true, err: '' }))
    ctx.api.passes({ all: true, class: 'quiet', controller: row.pass.controller, object: row.pass.object, before: row.pass.start + 1, n: Math.min(500, row.n + 5) })
      .then((r) => { if (!over) setMore({ of: want, passes: (r?.passes || []).filter((p) => p.start >= row.from), err: '', busy: false }) })
      .catch((e) => { if (!over) setMore((m) => ({ ...m, err: e.message, busy: false })) })
    return () => { over = true }
  }, [want]) // eslint-disable-line react-hooks/exhaustive-deps
  if (row.n < 2) return <One {...rest} ctx={ctx} row={row} />
  const kids = open ? (unnamed && more.passes.length ? mergePasses(more.passes, row.members.filter((p) => !(p.fold > 1))) : foldMembers(row, more.passes)) : []
  return (
    <>
      <One {...rest} ctx={ctx} row={row} open={open} onToggle={onToggle} />
      {open && (
        <div role="group" aria-label={`The ${row.n} passes of this row`} className="border-b bg-surface2/40">
          {kids.map((p) => <One key={p.id} {...rest} ctx={ctx} row={{ key: `in:${p.id}`, pass: p, n: 1, from: p.start, members: [p] }} inner />)}
          {(more.busy || more.err || kids.length < row.n) && <p className="px-4 py-1.5 pl-[3.75rem] text-[11px] text-muted">{more.busy ? 'Reading the others…' : more.err ? `The others could not be read: ${more.err}` : `${plural(row.n - kids.length, 'pass', 'passes')} of these ${row.n - kids.length === 1 ? 'was' : 'were'} only counted: a quiet pass writes nothing to tell it by.`}</p>}
        </div>
      )}
    </>
  )
}

const day = (t) => new Date(t).toDateString()

function One({ row, open, onToggle, inner, ctx, scale, picked, first, pick, focusAt, setAt }) {
  const p = row.pass
  const fold = row.n > 1
  const tone = toneOf(p)
  const bar = barOf(p.durMs, scale)
  const running = isRunning(p)
  const on = picked.includes(p.id)
  const whyNot = fold ? 'Open the row and pick one pass' : picked.length === 1 ? whyNotCompare(first, p) : running ? 'This pass has not ended yet' : ''
  const full = p.durMs >= 0 ? durText(p.durMs) : running ? 'running' : ''
  return (
    <div data-row={row.key} data-pass={fold ? undefined : p.id} className={`group flex items-stretch border-b border-border/60 ${on ? 'bg-primary/10' : 'hover:bg-surface2/70'} ${inner ? 'last:border-b-0' : ''}`}>
      <span className="flex w-[3.75rem] shrink-0 items-center justify-center gap-1 pl-2">
        {fold ? (
          <button type="button" tabIndex={-1} aria-expanded={open} aria-label={`${open ? 'Close' : 'Open'} the ${row.n} passes of this row`} title={`${plural(row.n, 'quiet pass', 'quiet passes')} since ${fmtTime(row.from)}`} onClick={onToggle}
            className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Chevron size={13} style={{ transform: open ? 'none' : 'rotate(-90deg)' }} /></button>
        ) : (
          <button type="button" tabIndex={-1} role="checkbox" aria-checked={on} aria-disabled={!!whyNot} aria-label={`Compare the pass of ${fmtTime(p.start)}`} title={whyNot || (on ? 'Picked to compare. Press to drop it' : 'Pick to compare with another pass')} onClick={() => { if (!whyNot || on) pick(p) }}
            className={`flex h-4 w-4 items-center justify-center rounded border transition ${on ? 'border-primary bg-primary text-primary-fg' : `bg-surface text-transparent ${whyNot ? 'cursor-not-allowed opacity-40' : 'opacity-80 !border-muted/60 hover:!border-primary group-hover:opacity-100'}`}`}>{on && <Icon.Check size={11} />}</button>
        )}
      </span>
      <button type="button" data-open tabIndex={focusAt === row.key ? 0 : -1} onFocus={() => setAt(row.key)} onClick={() => (fold ? onToggle() : ctx.openPass(p.id))} title={fold ? `Open the ${row.n} passes of this row` : 'Open the pass'}
        className={`grid min-w-0 flex-1 ${COLS} items-center gap-3 py-2 pr-4 text-left text-xs text-fg outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary`}>
        <span className="font-mono text-[11px] text-muted" title={timeHover(p.start)}>{day(p.start) === day(Date.now()) ? fmtTime(p.start) : fmtShort(p.start)}</span>
        <span className="min-w-0" title={`${p.controller} · ${p.object}`}><span className="block truncate font-semibold">{shortController(p.controller)}</span><span className="block truncate text-muted">{nameOf(p.object) || 'object not known'}</span></span>
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="line-clamp-2 min-w-0 [overflow-wrap:anywhere]" title={p.why?.candidates?.length ? `It could also be: ${p.why.candidates.join('; ')}` : undefined}>{whyText(row)}{p.why?.candidates?.length > 1 && <span className="text-muted"> or {plural(p.why.candidates.length - 1, 'other')}</span>}</span>
          {p.why?.text && <How how={p.why.how} />}
        </span>
        <span className="flex items-center gap-2" title={p.stopped ? 'The debugger stopped this pass, so its time says nothing about the operator.' : bar.over ? `Longer than the ${scaleText(scale)} a full bar stands for` : full || 'It logged only one line, so it could not be timed'}>
          <span className="relative h-1 flex-1 overflow-hidden rounded-full bg-surface2">
            {bar.w > 0 && !p.stopped && <span className="absolute inset-y-0 left-0 rounded-full" style={{ width: `${bar.w}%`, background: tone === 'danger' ? 'var(--danger)' : tone === 'warn' ? 'var(--warning)' : 'var(--primary)' }} />}
          </span>
          <span className="w-[4.75rem] shrink-0 whitespace-nowrap text-right font-mono text-[11px]">{p.stopped ? <span className="text-muted">stopped</span> : full ? `${bar.over ? '› ' : ''}${full}` : <span className="text-muted">not timed</span>}</span>
        </span>
        <span className="flex min-w-0 items-center gap-2"><ToneDot tone={tone} /><span className={`line-clamp-2 min-w-0 [overflow-wrap:anywhere] ${tone === 'quiet' ? 'text-muted' : ''}`} title={p.err || p.did}>{p.class === 'errors' && !/^error/i.test(didText(p)) && 'Error: '}{didText(p)}{p.requeue && !fold && <span className="text-muted">, again {p.requeue}</span>}</span>{p.kept && <Icon.Pin size={11} className="shrink-0 text-muted" aria-label="kept" />}</span>
        <span aria-hidden="true" className="text-muted">{fold ? '' : '→'}</span>
      </button>
    </div>
  )
}
