import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { fmtTime, inZone, timeHover, useTimeZone } from '../../lib/time.js'
import {
  OPD_DEBUG_BUILD, opdCost, opdHasStop, opdKnownFrom, opdKubectl, opdMs, opdNeighbours, opdOfferPasses, opdSinceStart, opdSplitText, opdStopMarker,
  opdStory, opdTotalUs, opdTraced, opdUs, opdWaterfall,
} from '../../lib/opdPass.js'
import RowDetail, { StopButton } from './CallDetail.jsx'
import Chain from './Chain.jsx'
import ComparePasses, { ComparePicker } from './ComparePasses.jsx'
import Waterfall from './Waterfall.jsx'
import { Popover, Problem } from '../k8s/timeParts.jsx'
import { CaseMenu, Head, How, PlaceLink, ReportButton, box, copyText, useFullPass } from './passParts.jsx'

// PassView: one pass read end to end: what happened, the chain of values that led to it, where the
// time went, the operator's log meanwhile and what it returned. Props: { ctx, id }; without an id it is
// ctx.pass, the pass as the list has it or its id. ctx.closePass() goes back to the list.
// [ and ] go to the pass before and after, Escape goes back.

export default function PassView({ ctx, id: given }) {
  const at = given ?? ctx.pass
  const id = typeof at === 'object' ? at?.id || '' : at || ''
  const light = (ctx.passes || []).find((p) => p.id === id) || (typeof at === 'object' ? at : null)
  const got = useFullPass(ctx.api, id, light)
  const pass = got.pass || light
  const [others, setOthers] = useState([])
  const [other, setOther] = useState('')
  const who = pass ? `${pass.controller} ${pass.object}` : ''
  useEffect(() => { setOther('') }, [id])
  useEffect(() => {
    if (!who) return undefined
    let over = false
    ctx.api.passes({ controller: pass.controller, object: pass.object, all: 1, n: 300 }).then((r) => { if (!over) setOthers(r?.passes || []) }).catch(() => {}) // the session's own list is still there
    return () => { over = true }
  }, [ctx.api, who]) // eslint-disable-line react-hooks/exhaustive-deps
  const list = useMemo(() => {
    const m = new Map(others.map((p) => [p.id, p]))
    for (const p of ctx.passes || []) if (!p.fold || !m.has(p.id)) m.set(p.id, p)
    return [...m.values()]
  }, [others, ctx.passes])
  if (!id) return null
  if (!pass) {
    return (
      <div className={`${box} m-4 flex flex-wrap items-center gap-3 px-4 py-6 text-xs text-muted`}>
        {got.err ? <><Problem>{got.err}</Problem><span>Passes are kept for a while only, unless you keep them.</span></> : <span role="status">Reading the pass…</span>}
        <Button size="sm" variant="outline" className="ml-auto" onClick={() => ctx.closePass()}>Back to the passes</Button>
      </div>
    )
  }
  return <PassBody ctx={ctx} pass={pass} list={list} loading={!got.pass && !got.err} err={got.err} again={got.again} other={other} onOther={setOther} />
}

const canTrace = (ctx) => ctx.target?.level !== 'watch'
const driving = (ctx) => ctx.driving !== false
const levelOf = (ctx) => ctx.level || ctx.state?.level || 'watch'

const COMMANDS = [
  { id: 'earlier', label: 'Pass: open the one before', icon: 'ArrowLeft', hint: '[', find: 'earlier previous' },
  { id: 'later', label: 'Pass: open the one after', icon: 'Arrow', hint: ']', find: 'later next' },
  { id: 'before', label: 'Pass: compare with the one before', icon: 'Split', find: 'diff difference why' },
  { id: 'stop', label: 'Pass: stop here next time', icon: 'Bug', find: 'marker breakpoint row' },
  { id: 'kubectl', label: 'Pass: copy what it wrote as kubectl', icon: 'Copy', find: 'commands' },
  { id: 'keep', label: 'Pass: keep it, or let it go', icon: 'Pin', find: 'save' },
]

export function PassBody({ ctx, pass, list = [], loading, err, again, other = '', onOther, start = '' }) {
  useTimeZone()
  const traced = opdTraced(pass)
  const [picked, setPicked] = useState(start)
  const [view, setView] = useState(null)
  const [gaps, setGaps] = useState(true)
  const [link, setLink] = useState(-1)
  const [busy, setBusy] = useState(false)
  const detail = useRef(null)
  const top = useRef(null)
  useEffect(() => { setPicked(start); setView(null); setLink(-1); top.current?.focus({ preventScroll: true }) }, [pass.id]) // eslint-disable-line react-hooks/exhaustive-deps

  const rows = useMemo(() => opdWaterfall(pass, { gaps }).rows, [pass, gaps])
  // Opened on nothing in particular, it shows what matters most: the failure, else the first real write, else the longest row.
  const first = useMemo(() => (rows.find((r) => r.type === 'call' && r.err) || rows.find((r) => r.type === 'call' && r.group === 'api' && !r.src.noop && !/^(Get|List)$/.test(r.src.verb))
    || rows.filter((r) => r.type !== 'gap').sort((a, b) => b.durUs - a.durUs)[0])?.key || '', [rows])
  const row = rows.find((r) => r.key === picked) || rows.find((r) => r.key === first)
  const markers = ctx.state?.markers
  const stopOf = (r) => {
    const m = opdStopMarker(r, pass, markers)
    const why = !r ? 'Pick a row first.' : !m ? (r.type === 'gap' ? 'There is no place in the code for the time between markers. Pick a step or a call.' : 'The line of this row is not known.')
      : !canTrace(ctx) ? ctx.target?.why || 'This operator runs without a debug build, so it cannot be stopped.' : !driving(ctx) ? 'Somebody else drives this session. Take over first.' : ''
    return { can: !why && !busy, why, on: opdHasStop(m, markers) && levelOf(ctx) === 'step', set: () => stopHere(m, r) }
  }
  const stopHere = async (m, r) => {
    setBusy(true)
    const done = await ctx.attached(async () => {
      await ctx.call('markers', { set: [m] })
      if (levelOf(ctx) !== 'step') await ctx.call('level', { level: 'step' })
      return true
    })
    if (done) {
      const more = (markers || []).filter((x) => x.kind !== 'trace' && !x.off && x.id !== m.id).length
      ctx.notify?.(`The operator stops at ${r.name} the next time it reconciles ${pass.object}.${more ? ` ${more} other ${more === 1 ? 'stop is' : 'stops are'} armed too.` : ''}`, 'ok')
    }
    setBusy(false)
  }
  const stops = useMemo(() => new Set(rows.filter((r) => opdHasStop(opdStopMarker(r, pass, markers), markers)).map((r) => r.key)), [rows, markers, pass])
  const keep = async () => {
    setBusy(true)
    try { await ctx.api.keepPass(pass.id, !pass.kept); again?.(); ctx.notify?.(pass.kept ? 'It is no longer kept for good.' : 'Kept. It stays until you remove it.', 'ok') } catch (e) { ctx.notify?.(e.message, 'danger') } finally { setBusy(false) }
  }
  const near = opdNeighbours(pass, list)
  const go = (p) => p && ctx.openPass(p.id)
  const toCall = useCallback((id, scroll) => {
    setPicked(`c${id}`)
    if (scroll) detail.current?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
  }, [])
  const kubectl = opdKubectl(pass)
  const running = pass.durMs < 0
  const key = (e) => {
    if (e.ctrlKey || e.metaKey || e.altKey || e.defaultPrevented || /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName)) return
    if (e.key === '[') go(near.earlier)
    else if (e.key === ']') go(near.later)
    else if (e.key === 'Escape') { if (other) onOther?.(''); else ctx.closePass() }
    else return
    e.preventDefault(); e.stopPropagation()
  }
  // The same, from ⌘K.
  const does = useRef({})
  const stop = stopOf(row)
  does.current = { earlier: () => go(near.earlier), later: () => go(near.later), before: () => onOther?.(before?.id || ''), stop: () => stop.can && !stop.on && stop.set(), kubectl: () => copyText(ctx, kubectl, 'What the pass wrote is copied as kubectl lines.'), keep }
  const before = opdOfferPasses(pass, list).find((p) => p.start < pass.start && opdTraced(p))
  const has = [near.earlier && 'earlier', near.later && 'later', before && traced && 'before', traced && stop.can && !stop.on && 'stop', kubectl && 'kubectl', 'keep'].filter(Boolean).join(' ')
  useEffect(() => ctx.addCommands?.('pass', COMMANDS.filter((c) => has.split(' ').includes(c.id)), (id) => does.current[id]?.()), [ctx.addCommands, has])
  const pair = other ? [pass, list.find((p) => p.id === other) || { id: other, start: 0 }].sort((x, y) => x.start - y.start) : null
  const split = !pass.stopped && !running ? opdSplitText(pass) : ''
  return (
    <div ref={top} tabIndex={-1} onKeyDown={key} className="space-y-3 outline-none" aria-label={`Pass at ${fmtTime(pass.start)}`} role="region">
      <header className="flex flex-wrap items-center gap-2">
        <div className="min-w-0 flex-1 basis-72">
          <p className="truncate text-xs text-muted"><button type="button" className="text-primary hover:underline" onClick={() => ctx.closePass()}>Passes</button> / {pass.controller} · {pass.object}</p>
          <h2 className="text-lg font-semibold leading-7 text-fg">Pass at <time title={timeHover(pass.start)}>{fmtTime(pass.start)}</time>{running ? ', still running' : pass.stopped ? '' : opdMs(pass.durMs) && `, ${opdMs(pass.durMs)}`}</h2>
          <p className="text-xs text-muted">{traced ? `Traced${pass.stopped ? ', and stopped inside' : ', not stopped'}` : 'Not traced'}{pass.kept && ', kept'}{pass.reconcileID && <> · <span className="font-mono text-[11px]" title="The operator’s own number for this pass (reconcileID in its log)">{pass.reconcileID.slice(0, 8)}</span></>}</p>
        </div>
        <div className="ml-auto flex flex-wrap items-center justify-end gap-2">
        <span className="inline-flex gap-1">
          <Button size="sm" variant="outline" disabled={!near.earlier} why="There is no earlier pass of this object here" title="The pass before this one, of the same object ([)" onClick={() => go(near.earlier)}><Icon.ArrowLeft size={12} />Earlier</Button>
          <Button size="sm" variant="outline" disabled={!near.later} why="There is no later pass of this object yet" title="The pass after this one, of the same object (])" onClick={() => go(near.later)}>Later<Icon.Arrow size={12} /></Button>
        </span>
        <ComparePicker pass={pass} list={list} onPick={onOther} disabled={!opdOfferPasses(pass, list).length} why="There is no other pass of this object yet" />
        <Button size="sm" variant="outline" aria-pressed={!!pass.kept} disabled={busy} title={pass.kept ? 'Kept for good. Press to let it go after a while.' : 'Keep this pass for good. The others go after 14 days.'} onClick={keep}><Icon.Pin size={12} />{pass.kept ? 'Kept' : 'Keep'}</Button>
        <CaseMenu ctx={ctx} ids={[pass.id]} />
        {traced && <Button size="sm" variant="outline" disabled={!kubectl} why="This pass wrote nothing" title="What this pass wrote, as kubectl lines" onClick={() => copyText(ctx, kubectl, 'What the pass wrote is copied as kubectl lines.')}>Copy as kubectl</Button>}
        {pass.byHand?.length > 0 && <Popover label="By hand" title="The same without DBCanvas" width="w-[30rem]">{() => <ByHand ctx={ctx} list={pass.byHand} />}</Popover>}
        <ReportButton ctx={ctx} id={pass.id} />
        {traced && !other && <StopButton primary stop={stop} />}
        </div>
      </header>
      {err && <Problem>{err}</Problem>}
      {pass.stopped && !other && (
        <p className="rounded-xl border border-warning/40 bg-warning/10 px-4 py-2 text-xs"><strong>The operator was stopped inside this pass, so its times mean nothing.</strong> What it did, and in what order, is right.</p>
      )}
      {pair ? <ComparePasses ctx={ctx} a={pair[0].id} b={pair[1].id} here={pass.id} onClose={() => onOther?.('')} onOpen={(p) => { onOther?.(''); ctx.openPass(p) }} /> : (
        <>
          <section className={`${box} px-4 py-3`} aria-label="What happened">
            <h3 className="text-xs text-muted">What happened</h3>
            <p className="max-w-5xl text-[15px] leading-[22px] [overflow-wrap:anywhere]">{inZone(opdStory(pass))}</p>
            <Chain ctx={ctx} chain={pass.chain} open={link} onOpen={setLink} onCall={toCall} at={pass.start} />
            {!pass.chain?.length && pass.why?.text && (
              <p className="mt-2 flex flex-wrap items-center gap-2 text-xs"><span className="text-muted">Why it ran:</span>{inZone(pass.why.text)}<How how={pass.why.how} />
                {pass.why.candidates?.length > 0 && <span className="text-muted">It could also be: {pass.why.candidates.join(', ')}.</span>}</p>
            )}
            {pass.did && pass.story && !pass.chain?.length && <p className="mt-1 text-xs text-muted">{pass.did}</p>}
          </section>
          <div className="grid items-start gap-3 min-[1240px]:grid-cols-[minmax(0,1fr)_minmax(20rem,26rem)]">
            {traced ? (
              <section className={`${box} min-w-0`} aria-label="Where the time went">
                <Head title="Where the time went" sub={pass.stopped ? 'The steps in order, and under each the calls it made.' : `Steps, and under each the calls it made. The scale is the whole pass, 0 to ${opdUs(opdTotalUs(pass)) || '0'}.`} />
                {split && <p className="px-4 pt-2 text-xs">{split}</p>}
                {loading && !pass.steps?.length ? <p role="status" className="px-4 py-8 text-center text-xs text-muted">Reading its steps…</p>
                  : <Waterfall pass={pass} selected={row?.key} onSelect={(r) => setPicked(r.key)} view={view} onView={setView} gaps={gaps} onGaps={setGaps} timeless={pass.stopped} stops={stops} />}
                <Returned pass={pass} />
                <p className="border-t px-4 py-2 text-xs text-muted">{opdCost(pass)} {OPD_DEBUG_BUILD}</p>
                <Missing ctx={ctx} />
              </section>
            ) : <Known ctx={ctx} pass={pass} />}
            <div className="min-w-0 space-y-3 min-[1240px]:sticky min-[1240px]:top-0 min-[1240px]:max-h-[calc(100vh-11rem)] min-[1240px]:overflow-auto">
              {traced && <div ref={detail}><RowDetail ctx={ctx} row={row} pass={pass} stop={stop} /></div>}
              <PassLog ctx={ctx} pass={pass} loading={loading} />
            </div>
          </div>
        </>
      )}
    </div>
  )
}

function Returned({ pass }) {
  if (pass.durMs < 0) return <p className="border-t px-4 py-2 text-xs text-muted">It has not returned yet.</p>
  const again = pass.requeue === 'now' ? 'It asks to run again at once.' : pass.requeue ? `It asks to run again ${pass.requeue}.` : ''
  return (
    <div className="border-t px-4 py-2 text-xs">
      <p><span className="text-muted">Returned </span>{pass.returned ? <span className="font-mono text-[11px] [overflow-wrap:anywhere]">{pass.returned}</span> : pass.err ? 'an error' : 'without an error'}{again && <span className="text-muted">. {again}</span>}</p>
      {pass.err && <pre tabIndex={0} aria-label="The error in full" className="mt-1 max-h-48 overflow-auto whitespace-pre-wrap rounded-lg bg-danger/10 px-3 py-2 font-mono text-[11px] text-danger [overflow-wrap:anywhere]">{pass.err}</pre>}
    </div>
  )
}

const GROUPS = [['db', 'database calls'], ['exec', 'commands in pods'], ['reads', 'reads from the API server']]
// Missing says which calls are not being recorded now, so that an empty waterfall is not read as "did nothing".
function Missing({ ctx }) {
  const g = ctx.state?.groups
  if (!g || levelOf(ctx) === 'watch') return null
  const off = GROUPS.filter(([id]) => !g[id])
  if (!off.length) return null
  return (
    <p className="flex flex-wrap items-center gap-2 border-t px-4 py-2 text-xs text-muted">Not recorded at the moment:
      {off.map(([id, label]) => <button key={id} type="button" disabled={!driving(ctx)} title={`Record ${label} from the next pass on`} onClick={() => ctx.send('groups', { groups: { ...g, [id]: true } })} className="rounded-full border px-2 py-0.5 hover:bg-surface2 hover:text-fg disabled:opacity-50">{label}, turn on</button>)}
    </p>
  )
}

function ByHand({ ctx, list }) {
  return (
    <div className="max-h-96 space-y-3 overflow-auto">
      <p className="text-muted">The same trace with nothing from DBCanvas.</p>
      {list.map((b, i) => (
        <div key={i}>
          <div className="flex items-center justify-between gap-2"><span className="font-medium">{b.label}</span><button type="button" className="text-primary hover:underline" onClick={() => copyText(ctx, b.text)}>Copy</button></div>
          <pre className="mt-1 overflow-auto rounded-lg border bg-bg p-2 font-mono text-[10px] leading-4">{b.text}</pre>
        </div>
      ))}
    </div>
  )
}

// Known is a pass nobody traced: what the log and the counters say of it, and how to have the next one whole.
export function Known({ ctx, pass }) {
  const facts = [
    ['Object', `${pass.kind ? `${pass.kind} ` : ''}${pass.object}`],
    ['Started', <time key="t" title={timeHover(pass.start)}>{fmtTime(pass.start)}</time>],
    ['Took', opdMs(pass.durMs) || (pass.durMs < 0 ? 'Not known' : 'Under a millisecond')],
    ['Why it ran', pass.why?.text ? <span key="w" className="inline-flex flex-wrap items-center gap-2">{inZone(pass.why.text)}<How how={pass.why.how} /></span> : 'Not known'],
    ['What it did', pass.did || 'Not known'],
    ['Runs again', pass.requeue === 'now' ? 'At once' : pass.requeue || 'When something changes'],
    pass.fold > 1 && ['Stands for', `${pass.fold} quiet passes in a row`],
  ].filter(Boolean)
  return (
    <section className={`${box} min-w-0`} aria-label="What is known of this pass">
      <Head title="What is known of this pass" sub={opdKnownFrom(pass)} />
      <dl className="px-4 py-2 text-xs">
        {facts.map(([k, v]) => <div key={k} className="grid grid-cols-[7rem_minmax(0,1fr)] gap-3 border-b py-1.5 last:border-b-0"><dt className="text-muted">{k}</dt><dd className="[overflow-wrap:anywhere]">{v}</dd></div>)}
      </dl>
      {pass.err && <pre tabIndex={0} aria-label="The error in full" className="mx-4 mb-3 max-h-48 overflow-auto whitespace-pre-wrap rounded-lg bg-danger/10 px-3 py-2 font-mono text-[11px] text-danger [overflow-wrap:anywhere]">{pass.err}</pre>}
      <TraceNext ctx={ctx} pass={pass} />
    </section>
  )
}

// TraceNext switches tracing on and opens the next pass of this object when it is there.
function TraceNext({ ctx, pass }) {
  const [since, setSince] = useState(0)
  const next = since ? (ctx.passes || []).filter((p) => opdTraced(p) && p.controller === pass.controller && p.object === pass.object && p.start >= since && p.durMs >= 0).sort((a, b) => a.start - b.start)[0] : null
  useEffect(() => { if (next) ctx.openPass(next.id) }, [next?.id]) // eslint-disable-line react-hooks/exhaustive-deps
  const on = levelOf(ctx) !== 'watch'
  const why = !canTrace(ctx) ? ctx.target?.why || 'This operator runs without a debug build, so it cannot be traced.' : !driving(ctx) ? 'Somebody else drives this session. Take over first.' : ''
  const go = async () => {
    // The clock of the passes is the operator's: "next" is after the newest pass seen, not after now.
    const seen = Math.max(pass.start, ...(ctx.passes || []).map((p) => p.start)) + 1
    const done = await ctx.attached(async () => { if (!on) await ctx.call('level', { level: 'trace' }); return true })
    if (done) setSince(seen)
  }
  return (
    <div className="space-y-2 border-t px-4 py-3 text-xs">
      {since ? (
        <p role="status">Tracing. The next pass of {pass.object} opens here by itself. <span className="text-muted">“Make it reconcile” in the header brings it sooner.</span> <button type="button" className="text-primary hover:underline" onClick={() => setSince(0)}>Do not wait</button></p>
      ) : (
        <div className="flex flex-wrap items-center gap-3">
          <Button size="sm" disabled={!!why} why={why} onClick={go}>Trace the next one</Button>
          <span className="min-w-0 flex-1 text-muted">{why || (on ? 'Tracing is on: the next pass of this object is recorded with its steps and calls.' : 'Its steps, its calls and what it sent are then recorded. The operator is paused for a moment at each marker, usually a few milliseconds, and runs on by itself.')}</span>
        </div>
      )}
    </div>
  )
}

// ---------------------------------------------------------------- the log

const LEVEL = { error: 'text-danger', warn: 'text-warning' }
const PLACES = 12 // lines whose code is looked up without being asked

export function PassLog({ ctx, pass, loading }) {
  useTimeZone()
  const lines = pass.log || []
  const [found, setFound] = useState({}) // raw → { matches } | { err }
  const [open, setOpen] = useState(-1)
  const look = useCallback(async (raw) => {
    try { const r = await ctx.api.fromLog(raw); return { matches: r?.matches || [] } } catch (e) { return { matches: [], err: e.message } }
  }, [ctx.api])
  useEffect(() => {
    if (ctx.target?.level === 'watch') return undefined // without a debug build there may be no source
    let over = false
    ;(async () => {
      for (const raw of [...new Set(lines.map((l) => l.raw))].slice(0, PLACES)) {
        const r = await look(raw)
        if (over || r.err) return
        setFound((f) => ({ ...f, [raw]: r }))
      }
    })()
    return () => { over = true }
  }, [pass.id, lines.length, look]) // eslint-disable-line react-hooks/exhaustive-deps
  const press = async (l, i) => {
    let r = found[l.raw]
    if (!r) { r = await look(l.raw); setFound((f) => ({ ...f, [l.raw]: r })) }
    const [a, b] = r.matches
    if (a && (!b || a.score > b.score)) ctx.goto?.(a)
    else setOpen(open === i ? -1 : i)
  }
  return (
    <section className={box} aria-label="Operator log during this pass">
      <Head title="Operator log during this pass" sub={lines.length ? 'Each line opens the code that wrote it.' : ''} />
      {!lines.length ? <p className="px-4 py-3 text-xs text-muted">{loading ? 'Reading it…' : 'The operator logged nothing. A quiet pass often does not.'}</p> : (
        <ul className="max-h-[28rem] overflow-auto">
          {lines.map((l, i) => {
            const r = found[l.raw]
            return (
              <li key={i} className="border-b last:border-b-0">
                <button type="button" title={l.raw} onClick={() => press(l, i)} className="grid w-full grid-cols-[3.75rem_minmax(0,1fr)] gap-2 px-4 py-1.5 text-left hover:bg-surface2 focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary">
                  <span className="font-mono text-[11px] text-muted" title={fmtTime(l.at)}>{pass.stopped ? fmtTime(l.at) : opdSinceStart(l.at, pass)}</span>
                  <span className="min-w-0">
                    <span className="block font-mono text-[11px] leading-4 [overflow-wrap:anywhere]"><span className={LEVEL[l.level] || 'text-muted'}>{String(l.level || '').toUpperCase()}</span> {l.msg}</span>
                    {l.err && <span className="block font-mono text-[11px] leading-4 text-danger [overflow-wrap:anywhere]">{l.err}</span>}
                    {r?.matches[0] && <span className="block truncate text-[11px] text-muted">{r.matches[0].file}:{r.matches[0].line}{r.matches.length > 1 && r.matches[1].score >= r.matches[0].score ? `, or ${r.matches.length - 1} other` : ''}</span>}
                  </span>
                </button>
                {open === i && (
                  <div className="space-y-1 px-4 pb-2 pl-20 text-xs">
                    {r?.matches.length ? <><p className="text-muted">More than one place writes this line:</p>{r.matches.map((m) => <div key={`${m.file}:${m.line}`} className="flex min-w-0 items-center gap-2"><PlaceLink ctx={ctx} at={m} /><span className="truncate text-muted">{m.func}</span></div>)}</>
                      : <p className="text-muted">{r?.err || 'No line of the operator’s source writes this. A library it uses may.'}</p>}
                  </div>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}
