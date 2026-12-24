import { Fragment, useEffect, useMemo, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button, inputCls } from '../../components/ui.jsx'
import { statesAddress, statesCompare } from '../../lib/k8sHandoff.js'
import { opSummaryApi } from '../../lib/opSummaryApi.js'
import { compareChips, compareText, severityTone, shownRows, sidesOf, valueText } from '../../lib/opsCompare.js'
import { plural } from '../../lib/opsShell.js'
import { Diff } from '../k8s/EntryDetail.jsx'
import { SeriesView, useSeries } from './SeriesStrip.jsx'
import { Cite, Dot, Failed, Fold, Nothing, ObjLink, Panel, Row, SEVERITY, Waiting, linkCls } from './bits.jsx'
import { StillTrue } from './parts.jsx'
import useTab from './useTab.js'

// CompareView { ctx, a, b, onPick(src), onClose }: two captures read together (GET compare). a is the capture
// on screen, b the other one ("dump:13"), "" to ask which. The earlier one is always "before", until swapped.

const go = (hash) => { location.hash = hash }

// ctxOn is the page's ctx for something in the other capture: what is opened there opens that capture.
export function ctxOn(ctx, src) {
  if (!src || src === ctx.src) return ctx
  return {
    ...ctx, src,
    openObject: (obj) => ctx.openCapture(src, { obj }), openFile: (file, line) => ctx.openCapture(src, { file, line }),
    openProblem: (problem, step = 0) => ctx.openCapture(src, { problem, step }), openTime: (at) => ctx.openCapture(src, { tab: 'timeline', at }),
    openStates: (o, tab) => go(statesAddress({ src, kind: o.kind, ns: o.ns, name: o.name, tab })),
  }
}

const nameOf = (d) => d?.note || d?.cluster || d?.fileName || (d ? `capture ${d.id}` : '')

function Side({ ctx, label, src, dumps, other, onPick }) {
  const known = dumps?.some((d) => `dump:${d.id}` === src)
  return (
    <label className="flex min-w-0 items-center gap-1.5 text-xs text-muted">{label}
      <select value={src} onChange={(e) => onPick(e.target.value)} className={`${inputCls} w-auto min-w-0 max-w-72 py-1.5 text-xs`}>
        {!src && <option value="">Pick a capture</option>}
        {src && !known && <option value={src}>{src === ctx.src ? nameOf(ctx.report?.dump) || src : src}</option>}
        {(dumps || []).map((d) => <option key={d.id} value={`dump:${d.id}`} disabled={`dump:${d.id}` === other}>{ctx.fmt.short(d.capturedAt)} · {nameOf(d)}</option>)}
      </select>
    </label>
  )
}

function Column({ ctx, title, tone, list, none }) {
  return (
    <Panel pad={false}>
      <div className="flex items-center gap-2 border-b px-4 py-3"><Dot tone={tone} /><h2 className="text-sm font-semibold">{title}</h2><span className="ml-auto text-[22px] font-medium leading-7">{list.length}</span></div>
      {list.map((p) => (
        <button key={`${p.src} ${p.id}`} type="button" onClick={() => ctxOn(ctx, p.src).openProblem(p.id)} title={p.src === ctx.src ? 'Open the problem' : 'Open the problem in its capture'}
          className="flex w-full items-start gap-2 border-b px-4 py-2.5 text-left text-[13px] last:border-b-0 hover:bg-surface2">
          <span className="mt-1.5"><Dot tone={severityTone(p.severity)} /></span>
          <span className="min-w-0"><span className="font-semibold">{ctx.fmt.inZone(p.title)}</span>
            <span className="block text-xs text-muted">{(SEVERITY[p.severity] || SEVERITY.note)[1]}. {ctx.fmt.inZone(p.detail)}{p.aside ? ' Set aside.' : ''}</span></span>
        </button>
      ))}
      {!list.length && <Nothing>{none}</Nothing>}
    </Panel>
  )
}

const INK = { bad: 'text-danger', warn: 'text-warning', good: 'text-success' }
const JUDGED = { bad: 'worse', warn: 'to look at', good: 'better' }
const GRID = 'grid gap-x-3 gap-y-1 md:grid-cols-[6.5rem_minmax(0,1.2fr)_minmax(0,1.3fr)_minmax(0,1fr)_minmax(0,1.1fr)]'
const value = 'font-mono text-[11px] [overflow-wrap:anywhere]'

function DiffRow({ ctx, r, row, open, onOpen, byId }) {
  const from = byId.get(row.follows)
  return (
    <div className={`border-b last:border-b-0 ${row.first ? 'bg-warning/15' : ''}`}>
      <button type="button" aria-expanded={open} onClick={onOpen} className={`${GRID} w-full items-start px-4 py-2 text-left text-[13px] focus-visible:outline focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary ${row.first ? '' : 'hover:bg-surface2'}`}>
        <span className="text-muted">{row.cat}{row.first && <b className="block text-[11px] font-semibold text-warning">First change</b>}</span>
        <span className="min-w-0 [overflow-wrap:anywhere]"><span className="block text-[11px] text-muted">{row.obj.kind}{row.obj.ns ? ` · ${row.obj.ns}` : ''}</span><span className="font-semibold">{row.obj.name}</span>{row.was && <span className="block text-[11px] text-muted">was {row.was}</span>}</span>
        <span className={value}>{row.field}{row.in && <span className="block text-muted">{row.in}</span>}{row.set && <span className="block font-sans text-muted">a setting</span>}</span>
        <span className={`${value} text-muted`}>{valueText(row.a)}</span>
        <span className={`${value} font-semibold ${INK[row.tone] || ''}`}>{valueText(row.b)}{JUDGED[row.tone] && <span className="sr-only"> ({JUDGED[row.tone]})</span>}
          {row.at > 0 && <span className="block font-sans font-normal text-muted">{row.by ? 'by ' : ''}{ctx.fmt.short(row.at)}</span>}</span>
      </button>
      {open && (
        <div className="space-y-3 border-t bg-surface px-4 py-3">
          <p className="flex flex-wrap gap-x-3 gap-y-1 text-xs text-muted">
            {row.at > 0 && row.how && <span>{row.by ? 'At the latest at' : 'At'} {ctx.fmt.dateTime(row.at)}: {row.how}.</span>}
            {from && <span>It follows from {from.obj.kind} {from.obj.name}, {from.field}.</span>}
            {row.at > 0 && <button type="button" className={linkCls} onClick={() => ctxOn(ctx, r.b.src).openTime(row.at)}>Show on the timeline</button>}
            {row.obj.kind !== 'Operator' && row.obj.kind !== 'Cluster' && <ObjLink ctx={ctxOn(ctx, row.state === 'gone' ? r.a.src : r.b.src)} obj={row.obj}>Open the object</ObjLink>}
          </p>
          <div className="grid gap-3 lg:grid-cols-2">
            {[['Before', row.citeA, r.a.src], ['After', row.citeB, r.b.src]].map(([side, cite, src]) => (
              <div key={side} className="min-w-0"><div className="text-[11px] font-semibold text-muted">{side}</div>
                {cite ? <Cite ctx={ctxOn(ctx, src)} cite={cite} links={false} /> : <p className="text-xs text-muted">{row.state !== 'changed' && valueText(side === 'Before' ? row.a : row.b) === 'none' ? 'Not in this capture.' : 'Put together from several places of the capture.'}</p>}
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}

const FIRST = 100
export function Differences({ ctx, r }) {
  const [cat, setCat] = useState('')
  const [find, setFind] = useState('')
  const [open, setOpen] = useState('')
  const [all, setAll] = useState(false)
  const chips = useMemo(() => compareChips(r.rows), [r.rows])
  const rows = shownRows(r.rows, { cat, find })
  const byId = useMemo(() => new Map(r.rows.map((x) => [x.id, x])), [r.rows])
  const shown = all ? rows : rows.slice(0, FIRST)
  return (
    <Panel pad={false} title="Every difference that matters" sub="Fields that always differ (resource versions, heartbeat times, counters that only grow) are left out. A new name that Kubernetes made up is not a new object."
      action={r.rows.length > 8 && <input value={find} onChange={(e) => setFind(e.target.value)} placeholder="Find a difference" aria-label="Find a difference" className={`${inputCls} w-44 py-1 text-xs`} />}>
      {chips.length > 2 && (
        <div role="group" aria-label="Which kind" className="flex flex-wrap gap-1.5 border-b px-4 py-2">
          {chips.map(([id, word, n]) => (
            <button key={id} type="button" aria-pressed={cat === id} onClick={() => setCat(id)} className={`rounded-full border px-2.5 py-0.5 text-xs ${cat === id ? 'border-primary/30 bg-primary/15 text-primary' : 'text-muted hover:bg-surface2'}`}>{word} {n}</button>
          ))}
        </div>
      )}
      <div className="overflow-x-auto">
        <div className="min-w-[720px]">
          {rows.length > 0 && <div className={`${GRID} border-b px-4 py-1.5 text-[11px] text-muted max-md:hidden`}><span>Kind</span><span>Object</span><span>Field</span><span>Before, {ctx.fmt.short(r.a.at)}</span><span>After, {ctx.fmt.short(r.b.at)}</span></div>}
          {shown.map((row) => <DiffRow key={row.id} ctx={ctx} r={r} row={row} byId={byId} open={open === row.id} onOpen={() => setOpen(open === row.id ? '' : row.id)} />)}
        </div>
      </div>
      {!rows.length && <Nothing>{r.rows.length ? 'No difference is like that.' : 'Nothing that matters is different.'}</Nothing>}
      {rows.length > shown.length && <div className="border-t px-4 py-2"><button type="button" className={`${linkCls} text-xs`} onClick={() => setAll(true)}>Show all {rows.length}</button></div>}
      <p className="border-t px-4 py-2.5 text-xs text-muted">
        {r.firstSay && <>{ctx.fmt.inZone(r.firstSay)} </>}{r.left > 0 && <>{plural(r.left, 'more difference')} not shown. </>}
        {r.firstAt > 0 && <><button type="button" className={linkCls} onClick={() => ctxOn(ctx, r.b.src).openTime(r.firstAt)}>See the order</button> · </>}
        <a className={linkCls} href={statesCompare(r.a.src, r.b.src)}>Every object, in States</a>
      </p>
    </Panel>
  )
}

function Texts({ r }) {
  if (!r.config.length) return null
  const word = { new: 'new', gone: 'gone', changed: '' }
  return (
    <Panel title="Configuration, line by line" sub="The custom resource's spec and the ConfigMaps. Passwords are masked.">
      <div className="space-y-2">
        {r.config.map((c, i) => <Fold key={`${c.title} ${i}`} title={c.title} note={word[c.state]} open={i === 0 && c.lines.length < 60}><Diff lines={c.lines} />{c.cut && <p className="text-xs text-muted">The rest is left out. Open the object in both captures to read all of it.</p>}</Fold>)}
      </div>
    </Panel>
  )
}

// Said is a panel with nothing under its sentence.
const Said = ({ title, children }) => <Panel><h2 className="text-sm font-semibold">{title}</h2><p className="text-xs text-muted">{children}</p></Panel>

function Images({ r }) {
  if (!r.images.length) return <Said title="Images">{r.imagesSay}</Said>
  return (
    <Panel title="Images" sub={r.imagesSay} pad={false}>
      {r.images.map((x, i) => (
        <Row key={i}><span className="font-semibold">{x.obj.name}</span> <span className="text-muted">{x.container}</span>
          <div className={value}><span className="text-muted">{x.a}</span> → <b className="font-semibold">{x.b}</b></div>
          {x.digest && <div className="text-xs text-muted">The tag is the same and the image behind it is not.</div>}</Row>
      ))}
    </Panel>
  )
}

const MSG = { new: 'New', gone: 'Gone', rate: 'Another rate' }
export function Messages({ ctx, r }) {
  const [all, setAll] = useState(false)
  const l = all ? r.messages : r.messages.slice(0, 8)
  if (!r.messages.length) return <Said title="What the operator says">{r.messagesSay}</Said>
  const each = (n, rate) => (rate > 0 ? `${n} (${rate} an hour)` : n)
  return (
    <Panel title="What the operator says" sub={r.messagesSay} pad={false}>
      {l.map((m, i) => (
        <Row key={i}>
          <div className="flex flex-wrap items-baseline justify-between gap-2"><b className="font-semibold">{MSG[m.state]}</b><span className="text-xs text-muted">{m.level.toLowerCase()} · {each(m.a, m.rateA)} → {each(m.b, m.rateB)}</span></div>
          <div className={value}>{m.message}</div>
          {m.cite?.file && <button type="button" className={`${linkCls} text-xs`} onClick={() => ctxOn(ctx, m.src).openFile(m.cite.file, m.cite.line)}>Open the line</button>}
        </Row>
      ))}
      {r.messages.length > l.length && <Row><button type="button" className={`${linkCls} text-xs`} onClick={() => setAll(true)}>Show all {r.messages.length}</button></Row>}
    </Panel>
  )
}

export function CompareBody({ ctx, r, aside }) {
  const z = ctx.fmt.inZone
  return (
    <div className="space-y-3.5">
      <Panel>
        <p className="text-xs text-muted">{z(r.line)}</p>
        <p className="mt-1 max-w-[1120px] text-base leading-6">
          {r.account.map((p, i) => (p.problem
            ? <button key={i} type="button" title="Open this problem" onClick={() => ctxOn(ctx, p.src).openProblem(p.problem)} className="inline text-left underline decoration-primary/40 decoration-1 underline-offset-4 hover:decoration-primary">{z(p.t)}</button>
            : p.bold ? <b key={i} className="font-semibold">{z(p.t)}</b> : <Fragment key={i}>{z(p.t)}</Fragment>))}
        </p>
        {r.notes.map((n) => <p key={n} className="mt-1.5 text-xs text-muted">{n}</p>)}
      </Panel>
      <div className="grid gap-3.5 md:grid-cols-3">
        <Column ctx={ctx} title="New" tone="bad" list={r.new} none="No new problem." />
        <Column ctx={ctx} title="Still there" tone="warn" list={r.still} none="No problem is in both." />
        <Column ctx={ctx} title="Gone" tone="good" list={r.gone} none="No problem went away." />
      </div>
      <div className="flex flex-wrap items-start gap-3.5">
        <div className="min-w-0 flex-[999_1_640px] space-y-3.5"><Differences ctx={ctx} r={r} /><Texts r={r} /></div>
        <div className="min-w-0 flex-[1_1_340px] space-y-3.5">
          {aside}
          <Images r={r} />
          <Messages ctx={ctx} r={r} />
          <Panel><p className="text-xs text-muted"><b className="font-semibold text-fg">From a terminal.</b> <span className="font-mono text-[11px]">dbcanvas opsummary compare before.tar.gz after.tar.gz --md</span></p></Panel>
        </div>
      </div>
    </div>
  )
}

export function AskWhich({ ctx, dumps, series, onPick }) {
  const mine = new Set((series || []).flatMap((s) => s.captures.map((c) => c.src)))
  const rest = (dumps || []).filter((d) => `dump:${d.id}` !== ctx.src && !mine.has(`dump:${d.id}`))
  const some = (series || []).filter((s) => s.captures.some((c) => !c.here))
  if (dumps === null) return <Waiting>Looking for the other captures…</Waiting>
  return (
    <div className="grid items-start gap-3.5 lg:grid-cols-2">
      {some.map((s) => <SeriesView key={s.cluster} ctx={ctx} series={s} onPick={onPick} list />)}
      <Panel title={some.length ? 'Other captures' : 'Pick the capture to compare with'} sub={some.length ? 'Of other clusters. They can be compared too, and the page says that they are not the same.' : 'There is no other capture of this cluster yet. One of another cluster can be compared too.'} pad={false}>
        <ul className="max-h-[28rem] overflow-auto">
          {rest.map((d) => (
            <li key={d.id} className="border-b last:border-b-0"><button type="button" onClick={() => onPick(`dump:${d.id}`)} className="flex w-full gap-3 px-4 py-2 text-left text-[13px] hover:bg-surface2"><span className="w-28 shrink-0 text-muted">{ctx.fmt.short(d.capturedAt)}</span><span className="min-w-0 flex-1 truncate">{nameOf(d)}</span><span className="text-xs text-muted">{d.operator}</span></button></li>
          ))}
        </ul>
        {!rest.length && <Nothing>There is no other capture. Take one, or upload one, and come back.</Nothing>}
      </Panel>
    </div>
  )
}

export default function CompareView({ ctx, a, b, onPick, onClose }) {
  const [dumps, setDumps] = useState(null)
  const [swapped, setSwapped] = useState(false)
  const [cluster, setCluster] = useState(ctx.cluster || 'all')
  useEffect(() => { let over = false; opSummaryApi.dumps().then((l) => { if (!over) setDumps(l || []) }).catch(() => { if (!over) setDumps([]) }); return () => { over = true } }, [])
  const series = useSeries(ctx)
  const at = (src) => ({ src, at: Date.parse(dumps?.find((d) => `dump:${d.id}` === src)?.capturedAt || (src === a && ctx.report?.dump?.capturedAt) || 0) || 0 })
  const [before, after] = b ? sidesOf(at(a), at(b), swapped) : [at(a), at('')]
  const ready = !!b && dumps !== null
  const got = useTab(ctx, ready ? 'compare' : '', { a: before.src, b: after.src, cluster, asked: swapped })
  const r = ready ? got.data : null
  // A side that is not the capture on screen is the other one; the one on screen changes with the page.
  const pick = (old) => (src) => { if (!src) return; if (old === a) ctx.openCapture(src, { vs: b || 'ask' }); else onPick(src) }
  const pairs = r?.pairs || []
  const roles = { [before.src]: 'Before', ...(after.src ? { [after.src]: 'After' } : {}) }
  const mine = series.data?.series || []
  const aside = (
    <>
      <StillTrue ctx={ctx} wait={null} />
      {mine.map((s) => <SeriesView key={s.cluster} ctx={ctx} series={s} pending={series.data.pending} onPick={onPick} roles={roles} list />)}
    </>
  )
  return (
    <div className="space-y-3.5">
      <div className="flex flex-wrap items-center gap-2.5">
        <div className="min-w-0 flex-[1_1_260px]">
          <button type="button" className={`${linkCls} text-xs`} onClick={onClose}>Back to the capture</button>
          <h1 className="text-xl font-semibold leading-tight">What changed between two captures</h1>
        </div>
        <Side ctx={ctx} label="Before" src={before.src} dumps={dumps} other={after.src} onPick={pick(before.src)} />
        <Icon.Arrow size={14} aria-hidden="true" className="text-muted" />
        <Side ctx={ctx} label="After" src={after.src} dumps={dumps} other={before.src} onPick={pick(after.src)} />
        <Button variant="outline" size="sm" aria-pressed={swapped} disabled={!b} why="Pick the other capture first" title="Read it the other way round" onClick={() => setSwapped((v) => !v)}>Swap</Button>
        <Button variant="outline" size="sm" disabled={!r} why="There is nothing to copy yet" title="The comparison as Markdown, for a case" onClick={() => ctx.copy(compareText(r, ctx.fmt.inZone, (s) => s.note || s.name), 'The comparison is copied.')}><Icon.Copy size={13} />Copy</Button>
      </div>
      {pairs.length > 1 && (
        <div role="group" aria-label="Which cluster" className="flex flex-wrap items-center gap-1.5 text-xs">
          {[{ id: 'all', label: 'All clusters', text: '' }, ...pairs].map((p) => (
            <button key={p.id} type="button" title={p.text || undefined} aria-pressed={r.cluster === p.id} onClick={() => setCluster(p.id)} className={`rounded-full border px-2.5 py-0.5 ${r.cluster === p.id ? 'border-primary/30 bg-primary/15 text-primary' : 'text-muted hover:bg-surface2'}`}>{p.label}{p.how === 'new' ? ', only after' : p.how === 'gone' ? ', only before' : ''}</button>
          ))}
        </div>
      )}
      {!b && <AskWhich ctx={ctx} dumps={dumps} series={mine} onPick={onPick} />}
      {b && got.error && <Failed error={got.error} onAgain={got.again} />}
      {b && !r && !got.error && <Waiting>Comparing the two captures… One that was not open yet is read first.</Waiting>}
      {r && <div aria-busy={got.loading || undefined} className={got.loading ? 'opacity-60' : ''}><CompareBody ctx={ctx} r={r} aside={aside} /></div>}
    </div>
  )
}
