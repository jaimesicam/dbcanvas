import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { CopyButton } from '../../components/Secret.jsx'
import { Icon } from '../../components/Icons.jsx'
import { Help } from '../../components/Tooltip.jsx'
import { Button, Card, EmptyState, inputCls } from '../../components/ui.jsx'
import { shortFrameName } from '../../lib/opdGo.js'
import { casesApi } from '../../lib/casesApi.js'
import { copyText } from '../../lib/dbxApi.js'
import { nudgeHandoff, sendHandoff } from '../../lib/handoff.js'
import { k8sBoardApi, k8sHandoffApi } from '../../lib/k8sApi.js'
import { podTaps, statesAddress } from '../../lib/k8sHandoff.js'
import { barOf, byHandOf, coreSteps, doingOf, firstRow, foldedCount, groupsFor, nextSteps, ownFrame, podParts, PURPOSES, returnMarker, rowById, sinceWords, stackText, toneOf, waitWords } from '../../lib/opdGoroutines.js'
import { opdSnapApi } from '../../lib/opdSnapApi.js'
import { agoWords } from '../../lib/opdValues.js'
import { Time, useTimeZone } from '../../lib/time.js'
import { selectCls } from '../k8s/bits.jsx'
import SnapshotCompare from './SnapshotCompare.jsx'
import WaitGraph from './WaitGraph.jsx'

// GoroutinesTab: where is it stuck. Props: { ctx }. A snapshot pauses the operator for a fraction of
// a second, reads the stack of every goroutine (one line of work inside the operator) and lets it run.
// ctx.snapshotId is the one somebody asked to open: a link, an investigation, the session's own button.

const ring = 'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/50'
const link = `text-primary hover:underline disabled:opacity-50 rounded ${ring}`
export const AUTO = [[0, 'Off'], [30, 'after 30 s'], [60, 'after 1 min'], [120, 'after 2 min'], [300, 'after 5 min'], [600, 'after 10 min']]

export default function GoroutinesTab({ ctx = {} }) {
  useTimeZone()
  const { src, state } = ctx
  const [list, setList] = useState(null)
  const [snaps, setSnaps] = useState({}) // id -> snapshot
  const [id, setId] = useState('')
  const [other, setOther] = useState('') // the one compared with
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const on = useRef(src)
  on.current = src

  const refresh = useCallback(() => opdSnapApi.list(src).then((l) => { if (on.current === src) setList([...l].sort((a, b) => b.at - a.at)) }).catch((e) => { if (on.current === src) { setList((p) => p || []); setErr(e.message) } }), [src])
  useEffect(() => { setList(null); setSnaps({}); setId(''); setOther(''); setErr(''); if (src) refresh() }, [src]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => ctx.session?.on?.('snapshot', () => refresh()), [ctx.session?.on, refresh]) // one that was taken by itself, or by somebody else
  const asked = ctx.snapshotId
  useEffect(() => { if (asked && src) { setId(asked); setOther(''); refresh() } }, [asked]) // eslint-disable-line react-hooks/exhaustive-deps
  const cur = id || list?.[0]?.id || ''
  // Another snapshot is read from its verdict on.
  useEffect(() => { document.getElementById('opd-panel')?.scrollTo?.(0, 0) }, [cur])
  const load = useCallback((x) => {
    if (!x) return
    opdSnapApi.get(src, x).then((s) => { if (on.current === src) setSnaps((p) => ({ ...p, [x]: s })) }).catch((e) => { if (on.current === src) { setErr(`This snapshot could not be read: ${e.message}`); setSnaps((p) => ({ ...p, [x]: p[x] || false })) } })
  }, [src])
  useEffect(() => { for (const x of [cur, other]) if (x && snaps[x] === undefined) load(x) }, [cur, other, load]) // eslint-disable-line react-hooks/exhaustive-deps

  const open = (x) => { setId(x); ctx.openSnapshot?.(x) } // the address then holds it
  const take = async () => {
    setBusy(true); setErr('')
    try {
      const attached = ['running', 'stopped'].includes(state?.status) && ctx.call
      const r = await (attached ? ctx.call('snapshot', {}) : opdSnapApi.take(src))
      const s = r?.snapshot || r
      if (s?.groups) setSnaps((p) => ({ ...p, [s.id]: s }))
      await refresh()
      if (s?.id) open(s.id)
      setOther('')
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const why = whyNot(ctx)
  const snap = snaps[cur] || null
  const light = list?.find((s) => s.id === cur)
  const keep = async () => {
    const to = !(snap?.kept || light?.kept)
    try { await opdSnapApi.keep(src, cur, to); setSnaps((p) => ({ ...p, [cur]: { ...p[cur], kept: to } })); await refresh(); ctx.notify?.(to ? 'Kept: it stays when DBCanvas restarts.' : 'No longer kept: it goes with the session.') } catch (e) { setErr(e.message) }
  }

  if (ctx.level === 'watch' && ctx.target && ctx.target.level === 'watch') {
    return <EmptyState icon={<Icon.Pause size={18} />} title="A snapshot needs a debug build of the operator" text={ctx.target.why || 'Only Watch works on this operator. Make it debuggable to read what it is doing inside.'} />
  }
  const before = (list || []).filter((s) => s.id !== cur)
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="mr-auto flex items-center gap-1.5 text-sm font-semibold text-fg">Where is it stuck?<Help text="A snapshot pauses the operator for a fraction of a second, reads what every goroutine is doing and lets it run on. A goroutine is one line of work inside the operator: a worker running a pass, a timer, a connection it listens on." /></h2>
        {snap && before.length > 0 && (
          <select aria-label="Compare with another snapshot" className={selectCls} value={other} onChange={(e) => setOther(e.target.value)}>
            <option value="">Compare with…</option>
            {before.map((s) => <option key={s.id} value={s.id}>{optionText(s, snap.at)}</option>)}
          </select>
        )}
        <Button size="sm" disabled={busy || !!why || !src} why={why} title="Pauses the operator for a fraction of a second" onClick={take}><Icon.Pulse size={14} />{busy ? 'Reading…' : list?.length ? 'Take another snapshot' : 'Take a snapshot'}</Button>
      </div>
      {why && <p className="text-xs text-muted">{why}</p>}
      {err && <p role="alert" className="flex items-start justify-between gap-2 rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-xs text-danger"><span>{err}</span><button type="button" aria-label="Dismiss" onClick={() => setErr('')} className="shrink-0"><Icon.Close size={13} /></button></p>}
      {list === null && src ? <p role="status" className="text-xs text-muted">Reading the snapshots…</p>
        : !cur ? (
          <Card>
            <EmptyState icon={<Icon.Pulse size={18} />} title="No snapshot yet" text="For an operator that does nothing: a snapshot says what each part of it is waiting for, for how long, and who holds it up. It pauses the operator once, for well under a second." />
            <AutoSnapshot ctx={ctx} />
          </Card>
        ) : !snap ? <p role="status" className="text-xs text-muted">{snaps[cur] === false ? 'It is gone.' : 'Reading the snapshot…'}</p> : (
          <SnapshotView key={cur} ctx={ctx} snap={snap} kept={snap.kept || light?.kept} onKeep={keep} compare={other && snaps[other] ? snaps[other] : null} onEndCompare={() => setOther('')}
            aside={<Earlier list={list || []} cur={cur} onOpen={(x) => { open(x); setOther('') }} onCompare={(x) => setOther(x)} other={other} ctx={ctx} />} />
        )}
    </div>
  )
}

// whyNot is why a snapshot cannot be taken now, in words, or ''.
export function whyNot(ctx) {
  const s = ctx?.state
  if (s?.status === 'attaching') return 'Attaching to the debugger. A moment.'
  if (s?.status === 'stopped' && ctx.driving === false) return `${s.viewers?.find((v) => v.id === s.driver)?.name || 'Somebody else'} is stepping through the operator. Take over, or wait until it runs.`
  return ''
}

const optionText = (s, at) => `${agoWords(Math.abs(at - s.at))} ${s.at < at ? 'before' : 'after'}${s.kept ? ', kept' : ''}`

export const pausedWords = (us) => (us >= 1e6 ? `${(us / 1e6).toFixed(1)} s` : us >= 0 ? `${Math.max(1, Math.round(us / 1000))} ms` : '')

export function SnapshotView({ ctx = {}, snap, kept, onKeep, compare, onEndCompare, aside }) {
  const [sel, setSel] = useState(() => firstRow(snap)?.id ?? null)
  const [q, setQ] = useState('')
  const [open, setOpen] = useState(() => new Set())
  const [closed, setClosed] = useState(() => new Set())
  const [core, setCore] = useState(false)
  const [say, setSay] = useState('')
  const stack = useRef(null)
  const groups = useMemo(() => groupsFor(snap, { q, open, closed }), [snap, q, open, closed])
  const chosen = sel !== null ? rowById(snap, sel) : null
  const row = chosen?.row || null
  const folded = foldedCount(snap)
  const allOpen = groups.every((g) => g.open)
  const flip = (g) => { const set = g.folded ? setOpen : setClosed; set((p) => { const n = new Set(p); if (n.has(g.label)) n.delete(g.label); else n.add(g.label); return n }) }
  const pick = (id, move) => { setSel(id); if (move) requestAnimationFrame(() => stack.current?.focus?.()) }
  const run = async (n, r = row, frame) => {
    setSay('')
    try { const s = await runNext(ctx, n, r, frame); if (n.id === 'core') setCore(true); else if (s) { setSay(s); ctx.notify?.(s) } } catch (e) { setSay(e.message) }
  }
  const T = toneOf(snap.tone)
  const V = Icon[T.icon]
  const steps = nextSteps(snap, firstRow(snap))
  return (
    <>
      <Card>
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
          <span>Snapshot at <Time at={snap.at} format="time" />, {`${snap.total} goroutines, the operator was paused ${pausedWords(snap.pausedUs)}`}{snap.by && `, taken by ${snap.by}`}{snap.why && `. Taken by itself: ${snap.why}`}</span>
          <span className="ml-auto flex flex-wrap items-center gap-1.5">
            {onKeep && <button type="button" aria-pressed={!!kept} onClick={onKeep} title={kept ? 'It is kept on disk. Press to let it go with the session.' : 'Keeps it on disk: otherwise it goes with the session'} className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 text-xs text-fg hover:bg-surface2 ${ring}`}><Icon.Pin size={12} />{kept ? 'Kept' : 'Keep'}</button>}
            <SnapshotToCase ctx={ctx} id={snap.id} />
          </span>
        </div>
        <p className="mt-1 flex max-w-[1100px] items-start gap-2 text-[15px] leading-snug text-fg" data-verdict><V size={17} role="img" aria-label={T.word} className={`mt-0.5 shrink-0 ${T.text}`} /><span>{snap.verdict}</span></p>
        {steps.length > 0 && (
          <div className="mt-2.5 flex flex-wrap gap-2" role="group" aria-label="What to do next">
            {steps.map((n) => n.id === 'states' && ctx.src
              ? <a key={`${n.id}${n.arg}`} href={podHref(ctx.src, n.arg)} title={n.text} onClick={() => setTimeout(nudgeHandoff, 50)} className={`inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium text-fg hover:bg-surface2 ${ring}`}><Icon.K8sStates size={13} />{n.label}</a>
              : <Button key={`${n.id}${n.arg}`} size="sm" variant="outline" title={n.text} disabled={n.id === 'stop-on-return' && ctx.driving === false} why="Somebody else is driving." onClick={() => run(n, firstRow(snap))}><NextIcon id={n.id} />{n.label}</Button>)}
          </div>
        )}
        {say && <p role="status" className="mt-2 text-xs text-muted">{say}</p>}
        {core && <CoreSteps target={ctx.target} onClose={() => setCore(false)} />}
      </Card>
      {/* The whole width: a chain of four does not fit beside the table. */}
      <section aria-label="Who waits on whom" className="ui-card rounded-xl border bg-surface">
        <div className="border-b px-4 py-2.5"><h3 className="text-sm font-semibold text-fg">Who waits on whom</h3><p className="text-xs text-muted">Read left to right: each one waits for the next. Choose one to see its stack.</p></div>
        <WaitGraph snap={snap} selected={row?.id} onOpen={(id) => pick(id)} />
      </section>
      {compare && <SnapshotCompare a={compare} b={snap} onOpen={(id) => pick(id, true)} onClose={onEndCompare} />}
      <div className="flex flex-wrap items-start gap-3">
        <section aria-label="Goroutines, grouped by what they are for" className="ui-card min-w-0 rounded-xl border bg-surface" style={{ flex: '999 1 600px' }}>
          <div className="flex flex-wrap items-center gap-2 border-b px-4 py-3">
            <div className="min-w-0 flex-1 basis-60">
              <h3 className="text-sm font-semibold text-fg">Goroutines, grouped by what they are for</h3>
              <p className="text-xs text-muted">A full bar is a minute of waiting. The same stack several times is one row.</p>
            </div>
            <input type="search" aria-label="Filter the goroutines" placeholder="Function, object or state" value={q} onChange={(e) => setQ(e.target.value)} className={`${inputCls} w-56 py-1 text-xs`} />
          </div>
          <div className="overflow-x-auto">
            <table className="w-full min-w-[620px] table-fixed border-collapse text-xs">
              <caption className="sr-only">What each goroutine is, what it waits for and for how long. Choosing one shows its stack.</caption>
              <colgroup><col /><col className="w-[34%]" /><col className="w-36" /><col className="w-20" /></colgroup>
              <thead><tr className="border-b text-left text-[11px] text-muted"><th scope="col" className="px-4 py-1.5 font-medium">What it is, and where in the code</th><th scope="col" className="px-2 py-1.5 font-medium">Waits for</th><th scope="col" className="px-2 py-1.5 font-medium">For how long</th><th scope="col" className="px-3 py-1.5 text-right font-medium">Count</th></tr></thead>
              {groups.map((g) => <Group key={g.label} g={g} searching={!!q.trim()} sel={sel} onFlip={() => flip(g)} onPick={(id) => pick(id)} />)}
            </table>
            {!groups.length && <p className="px-4 py-3 text-xs text-muted">No goroutine has {q} in its function, object or state.</p>}
          </div>
          {!q && folded > 0 && <p className="px-4 py-2.5 text-xs text-muted">{`${folded} goroutines of Go, client libraries and the debugger are idle and folded. `}<button type="button" className={link} onClick={() => { setClosed(new Set()); setOpen(allOpen ? new Set() : new Set(snap.groups.filter((g) => g.folded).map((g) => g.label))) }}>{allOpen ? 'Fold them' : `Show all ${snap.total}`}</button></p>}
        </section>
        <div className="flex min-w-0 flex-col gap-3" style={{ flex: '1 1 400px' }}>
          <div ref={stack} tabIndex={-1} className="outline-none"><Stack ctx={ctx} row={row} group={chosen?.group} onReturn={(frame) => run({ id: 'stop-on-return', arg: frame?.name }, row, frame)} /></div>
          <ByHand target={ctx.target} row={row} />
          {aside}
        </div>
      </div>
    </>
  )
}

function Group({ g, searching, sel, onFlip, onPick }) {
  return (
    <tbody data-group={g.purpose}>
      <tr className="border-b bg-surface2/50">
        <th scope="rowgroup" colSpan={3} className="px-2 py-1 text-left font-medium text-fg">
          <button type="button" aria-expanded={g.open} onClick={onFlip} title={PURPOSES[g.purpose]} className={`inline-flex items-center gap-1 rounded px-1 text-left ${ring}`}><Icon.Chevron size={12} className={`shrink-0 transition-transform ${g.open ? '' : '-rotate-90'}`} />{g.label}{g.folded && !g.open && <span className="font-normal text-muted"> idle, folded</span>}</button>
        </th>
        <td className="px-3 py-1 text-right font-mono text-muted">{searching ? `${g.found}/${g.total}` : g.total}</td>
      </tr>
      {g.open && g.rows.map((r) => {
        const t = toneOf(r.tone)
        const on = r.id === sel || (r.ids || []).includes(sel)
        // Go says since when only after a memory cleaning: before that the time is a bound, not a measure.
        const long = sinceWords(r.sinceMs)
        const since = long && { most: `up to ${long}`, least: `over ${long}` }[r.sinceHow] || long
        const idle = ['ok', 'quiet'].includes(r.tone)
        return (
          <tr key={r.id} data-go={r.id} aria-selected={on} onClick={() => onPick(r.id)} className={`cursor-pointer border-b align-top last:border-0 ${on ? 'bg-primary/10' : 'hover:bg-surface2/60'}`}>
            <td className="break-words py-1.5 pl-4 pr-2">
              <span className="flex items-start gap-2">
                <span className={`mt-1 h-2 w-2 shrink-0 rounded-full ${t.dot}`} aria-hidden="true" />
                <span className="min-w-0">
                  <button type="button" onClick={(e) => { e.stopPropagation(); onPick(r.id) }} aria-pressed={on} title="Show its stack" className={`rounded text-left font-semibold text-fg ${ring}`}>{r.name}{r.object && <span className="font-normal">{` · ${r.object}`}</span>}</button>
                  {(r.tone === 'danger' || r.tone === 'warn' || r.stuck) && <span className={`ml-1.5 whitespace-nowrap text-[11px] font-medium ${r.stuck ? 'text-warning' : t.text}`}>{r.stuck ? 'same as in the snapshot before' : t.word}</span>}
                  <span className="block truncate font-mono text-[11px] text-muted" title={ownFrame(r)?.name || r.frames?.[0]?.name}>{doingOf(r)}</span>
                </span>
              </span>
            </td>
            <td className="break-words px-2 py-1.5 text-muted">{waitWords(r.wait)}</td>
            <td className="px-2 py-1.5"><span className="flex items-center gap-2">{since && !idle && <span aria-hidden="true" className="mt-px h-1 min-w-8 flex-1 overflow-hidden rounded-full bg-surface2"><span className={`block h-1 rounded-full ${t.dot}`} style={{ width: `${barOf(r.sinceMs)}%` }} /></span>}<span className="whitespace-nowrap text-right font-mono text-[11px]">{since}</span></span></td>
            <td className="px-3 py-1.5 text-right font-mono">{r.count || 1}</td>
          </tr>
        )
      })}
    </tbody>
  )
}

// Stack is one goroutine: its frames, innermost first, each opening the code it is in.
export function Stack({ ctx = {}, row, group, onReturn }) {
  if (!row) return <div className="ui-card rounded-xl border bg-surface px-4 py-3 text-xs text-muted">Choose a goroutine to see its stack.</div>
  const own = ownFrame(row)
  return (
    <section aria-label={`The stack of ${row.name}`} className="ui-card rounded-xl border bg-surface">
      <div className="border-b px-4 py-3">
        <h3 className="text-sm font-semibold text-fg">{row.name}{row.object && ` · ${row.object}`}</h3>
        <p className="text-xs text-muted">{`Goroutine ${row.id}${row.count > 1 ? ` and ${row.count - 1} more with this very stack` : ''}. ${group ? PURPOSES[group.purpose] || '' : ''} The innermost call comes first; the operator's own code is in bold.`}</p>
      </div>
      <ol className="max-h-[26rem] overflow-auto">
        {(row.frames || []).map((f, i) => {
          const name = shortFrameName(f.name)
          return (
            <li key={`${i}-${f.name}`} data-own={f.own || undefined} className="group/fr flex items-start gap-2 border-b px-4 py-1.5 text-xs last:border-0 hover:bg-surface2/60">
              {f.hasSource ? (
                <button type="button" title={`Open ${f.name}`} onClick={() => ctx.goto?.({ file: f.file, line: f.line, func: f.name })} className={`min-w-0 flex-1 rounded text-left ${ring}`}>
                  <span className={`block break-words text-fg hover:text-primary ${f.own ? 'font-semibold' : ''}`}>{name}</span><span className="block break-all font-mono text-[11px] text-muted">{`${f.file}:${f.line}`}</span>
                </button>
              ) : <span className="min-w-0 flex-1"><span className="block break-words text-muted">{name}</span><span className="block break-all font-mono text-[11px] text-muted">{`${fileText(f.file)}:${f.line}, no source here`}</span></span>}
              {f.own && onReturn && <button type="button" disabled={ctx.driving === false} aria-label={`Stop when ${name} returns`} title="Stop here when this call returns" onClick={() => onReturn(f)} className={`mt-0.5 shrink-0 rounded p-0.5 text-muted opacity-0 hover:text-fg focus-visible:opacity-100 group-hover/fr:opacity-100 ${ring}`}><Icon.StepOut size={13} /></button>}
            </li>
          )
        })}
      </ol>
      {row.created && <p className="break-words border-t px-4 py-1.5 text-[11px] text-muted">Started by <span className="font-mono">{shortFrameName(row.created)}</span></p>}
      <div className="flex flex-wrap gap-2 border-t px-4 py-2.5">
        {own && onReturn && <Button size="sm" variant="outline" disabled={ctx.driving === false} why="Somebody else is driving." title={`The operator stops once, when ${shortFrameName(own.name)} returns in this goroutine`} onClick={() => onReturn(own)}><Icon.StepOut size={13} />Stop this goroutine when it returns</Button>}
        <Button size="sm" variant="outline" onClick={async () => ctx.notify?.((await copyText(stackText(row))) === false ? 'The browser did not allow copying.' : 'The stack was copied.')}><Icon.Copy size={13} />Copy the stack</Button>
      </div>
    </section>
  )
}
const fileText = (f) => shortFrameName(f)

const NEXT_ICON = { packets: 'Packet', core: 'CoreDump', 'stop-on-return': 'StepOut', log: 'Logs', kubectl: 'Copy' }
function NextIcon({ id }) { const I = Icon[NEXT_ICON[id]] || Icon.Arrow; return <I size={13} /> }

// passOfRow is the pass a worker was in: the one over its object that began when the worker says.
export const passOfRow = (passes, row) => (row?.passStart > 0
  ? (passes || []).filter((p) => p.object === row.object && Math.abs(p.start - row.passStart) < 3000).sort((a, b) => Math.abs(a.start - row.passStart) - Math.abs(b.start - row.passStart))[0] : null) || null

const podHref = (src, arg) => { const p = podParts(arg); return statesAddress({ src, kind: 'Pod', ns: p.ns, name: p.name }) }

// runNext does one of a snapshot's next steps. It resolves to what to say, '' when the page changes.
export async function runNext(ctx, n, row, frame) {
  if (n.id === 'packets') {
    const p = podParts(n.arg)
    const [facts, board] = await Promise.all([k8sHandoffApi.facts(ctx.src), k8sBoardApi.board(ctx.src)])
    const pod = (board?.objects || []).find((o) => o.kind === 'Pod' && o.name === p.name && (!p.ns || o.namespace === p.ns) && !o.gone)
    if (!pod) throw new Error(`${p.name} is not in the cluster now.`)
    const taps = podTaps(facts, pod)
    if (!taps) throw new Error(`Packets cannot reach the node ${p.name} runs on, or the pod has no address now.`)
    sendHandoff('pkt.pod', JSON.stringify(taps))
    location.hash = 'diagnose/packets'; nudgeHandoff()
    return ''
  }
  if (n.id === 'stop-on-return') {
    const m = returnMarker(row, frame || row?.frames?.find((f) => f.name === n.arg) || undefined)
    if (!m) throw new Error('This goroutine is in none of the operator\'s own code.')
    await ctx.call('markers', { set: [m] })
    // Stops hold in Step only. The marker goes first, so that it is armed the moment the level is there.
    if (ctx.state?.level !== 'step' || !['running', 'stopped'].includes(ctx.state?.status)) await ctx.call('level', { level: 'step' })
    return `The operator stops once, when ${shortFrameName(m.func)} returns in goroutine ${row.id}. It may never come if that call never ends.`
  }
  if (n.id === 'kubectl') return (await copyText(n.arg)) === false ? `The browser did not allow copying. The command is: ${n.arg}` : `Copied: ${n.arg}`
  if (n.id === 'log') {
    const p = passOfRow(ctx.passes, row)
    if (p) { ctx.openPass?.(p.id); return '' }
    ctx.setTab?.('passes')
    return 'That pass is not in the list any more. These are the ones that are.'
  }
  return ''
}

// CoreSteps is how a core of the operator is taken. The debugger holds the process, so the way of a
// database's core does not work here: the debugger writes it.
export function CoreSteps({ target, onClose }) {
  const steps = coreSteps(target)
  return (
    <section aria-label="Take a core of the operator" className="mt-3 rounded-lg border bg-surface2/40 p-3">
      <div className="flex items-start justify-between gap-2">
        <div><h4 className="text-xs font-semibold text-fg">Take a core of the operator</h4><p className="text-xs text-muted">A copy of its memory, to read later or somewhere else. The debugger holds the process, so the debugger writes the core. Run these where kubectl reaches the cluster.</p></div>
        <button type="button" aria-label="Close" onClick={onClose} className="shrink-0 rounded p-0.5 text-muted hover:text-fg"><Icon.Close size={14} /></button>
      </div>
      {!steps.length && <p className="mt-2 text-xs text-muted">This operator does not run under the debugger.</p>}
      <ol className="mt-2 space-y-2 text-xs">
        {steps.map((s, i) => (
          <li key={s.title}>
            <div className="font-medium text-fg">{`${i + 1}. ${s.title}`}</div>
            <div className="mt-0.5 flex items-start gap-1"><code className="min-w-0 flex-1 break-all rounded bg-surface px-2 py-1 font-mono text-[11px] text-fg">{s.text}</code><CopyButton text={s.text} /></div>
            {s.note && <p className="mt-0.5 text-muted">{s.note}</p>}
          </li>
        ))}
      </ol>
      <Button size="sm" variant="outline" className="mt-2" onClick={() => { location.hash = 'diagnose/core-dump'; nudgeHandoff() }}><Icon.CoreDump size={13} />Open Core dump</Button>
    </section>
  )
}

function ByHand({ target, row }) {
  const text = byHandOf(target, row)
  return (
    <section aria-label="By hand" className="ui-card rounded-xl border bg-surface px-4 py-3 text-xs">
      <div className="flex items-start justify-between gap-2"><div><h3 className="font-semibold text-fg">By hand</h3><p className="text-muted">The same with Delve&apos;s own client. It stops the operator when it connects; exit -c lets it run again.</p></div><CopyButton text={text} /></div>
      <pre className="mt-1.5 overflow-x-auto rounded bg-surface2 px-2 py-1 font-mono text-[11px] text-fg">{text}</pre>
    </section>
  )
}

// Earlier is the snapshots of this session and the kept ones, newest first, and the setting that takes one by itself.
export function Earlier({ list, cur, other, onOpen, onCompare, ctx }) {
  const [all, setAll] = useState(false)
  const shown = all ? list : list.slice(0, 6)
  return (
    <section aria-label="Snapshots" className="ui-card rounded-xl border bg-surface">
      <div className="border-b px-4 py-3"><h3 className="text-sm font-semibold text-fg">{`Snapshots (${list.length})`}</h3><p className="text-xs text-muted">They go with the session unless they are kept.</p></div>
      <ul>
        {shown.map((s) => {
          const t = toneOf(s.tone)
          const I = Icon[t.icon]
          return (
            <li key={s.id} data-snapshot={s.id} aria-current={s.id === cur ? 'true' : undefined} className={`flex items-start gap-2 border-b px-4 py-2 text-xs ${s.id === cur ? 'bg-primary/10' : ''}`}>
              <I size={13} role="img" aria-label={t.word} className={`mt-0.5 shrink-0 ${t.text}`} />
              <button type="button" onClick={() => onOpen(s.id)} className={`min-w-0 flex-1 rounded text-left ${ring}`}>
                <span className="font-medium text-fg"><Time at={s.at} format="time" /></span><span className="text-muted">{[s.kept && 'kept', s.why && `by itself: ${s.why}`, s.by].filter(Boolean).map((x) => `, ${x}`).join('')}</span>
                <span className="line-clamp-2 text-muted">{s.verdict}</span>
              </button>
              {s.id !== cur && <button type="button" aria-pressed={other === s.id} onClick={() => onCompare(s.id)} className={`shrink-0 ${link}`}>Compare</button>}
            </li>
          )
        })}
      </ul>
      {list.length > 6 && <button type="button" className={`mx-4 my-2 text-xs ${link}`} onClick={() => setAll(!all)}>{all ? 'Show fewer' : `Show ${list.length - 6} more`}</button>}
      <AutoSnapshot ctx={ctx} />
    </section>
  )
}

export function AutoSnapshot({ ctx = {} }) {
  const sec = ctx.state?.autoSnapshotSec || 0
  const attached = ['running', 'stopped'].includes(ctx.state?.status)
  // From Watch the server attaches for the moment a snapshot takes.
  const can = attached || (ctx.state?.status === 'watching' && ctx.target?.level === 'step')
  const known = AUTO.some(([v]) => v === sec)
  return (
    <div className="px-4 py-2.5 text-xs text-muted">
      <label className="flex flex-wrap items-center gap-2"><span className="text-fg">Take one by itself when a pass runs long</span>
        <select className={selectCls} value={sec} disabled={!can || ctx.driving === false || !ctx.call} onChange={(e) => ctx.call('autoSnapshot', { seconds: Number(e.target.value) }).catch((x) => ctx.notify?.(x.message, 'danger'))}>
          {!known && <option value={sec}>{`after ${agoWords(sec * 1000)}`}</option>}
          {AUTO.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
        </select>
      </label>
      <p className="mt-1">{can ? 'One pause of a fraction of a second for each such pass, written to the session log. It says what the pass waits for while it still waits.' : 'It can be set when the debugger answers.'}</p>
    </div>
  )
}

function SnapshotToCase({ ctx, id }) {
  const [open, setOpen] = useState(false)
  const [cases, setCases] = useState(null)
  const [msg, setMsg] = useState('')
  const [made, setMade] = useState(0)
  const box = useRef(null)
  useEffect(() => {
    if (!open) return undefined
    casesApi.list().then((r) => setCases(r.cases || [])).catch((e) => setMsg(e.message))
    const out = (e) => { if (e.key === 'Escape' || (e.type === 'pointerdown' && !box.current?.contains(e.target))) setOpen(false) }
    addEventListener('pointerdown', out); addEventListener('keydown', out)
    return () => { removeEventListener('pointerdown', out); removeEventListener('keydown', out) }
  }, [open])
  const add = async (where) => {
    setMsg('Adding…')
    try { const r = await opdSnapApi.toCase(ctx.src, id, where); setMade(r?.caseId || where.caseId || 0); setMsg('Added, with its secrets masked.') } catch (e) { setMsg(e.message) }
  }
  const item = 'block w-full truncate rounded px-2 py-1 text-left text-fg hover:bg-surface2 focus-visible:bg-surface2 focus-visible:outline-none'
  return (
    <span ref={box} className="relative">
      <button type="button" aria-expanded={open} onClick={() => { setMsg(''); setOpen(!open) }} className={`rounded-md border px-2 py-1 text-xs text-fg hover:bg-surface2 ${ring}`}>Add to an investigation</button>
      {open && (
        <span className="absolute right-0 z-30 mt-1 block w-64 rounded-md border bg-surface p-1 text-xs shadow-lg">
          <button type="button" className={item} onClick={() => add({ title: 'What the operator was waiting for' })}>A new investigation</button>
          {(cases || []).slice(0, 12).map((c) => <button key={c.id} type="button" className={item} onClick={() => add({ caseId: c.id })}>{c.title}</button>)}
          {cases === null && !msg && <span className="block px-2 py-1">Loading…</span>}
          {msg && <span role="status" className="block px-2 py-1">{msg}{msg.startsWith('Added') && <button type="button" className={`ml-1.5 ${link}`} onClick={() => { if (made) sendHandoff('case.open', String(made)); location.hash = 'diagnose/analysis'; nudgeHandoff() }}>Open it</button>}</span>}
        </span>
      )}
    </span>
  )
}
