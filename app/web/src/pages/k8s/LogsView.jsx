import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Button, inputCls } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { useTimeZone, fmtDateTime, fmtTime, inZone, timeZoneMode } from '../../lib/time.js'
import { sendHandoff } from '../../lib/handoff.js'
import { usePolling } from '../../lib/usePolling.jsx'
import { k8sLogsApi } from '../../lib/k8sApi.js'
import {
  LEVELS, EVENTS, CHANGES, passesLevel, nearestRow, sourceColours, sourceNames, knownSources, splitSource, kubectlLines, spanText, plural,
  tidyRows,
} from '../../lib/k8sLogs.js'
import { useStream } from './useStream.js'
import LogRows from './LogRows.jsx'
import LogDetail from './LogDetail.jsx'
import EventsTable from './EventsTable.jsx'
import SourcesPanel, { withPrevious } from './SourcesPanel.jsx'
import { chip, tick, Spin, CopyText, SearchBox, useSearch, usePersisted, useOutside } from './LogBits.jsx'

// LogsView: the lines of any containers, Kubernetes events and the board's own changes as one
// stream in time order. It opens on what ctx.logsAt asks for ({ t, uid, seq }: a journal row, a
// mark on the strip, a card), else on the selected object, else on what the server suggests.

const uidOf = (sel) => (typeof sel === 'string' ? sel : sel?.uid || sel?.key || '')
const NO_INFO = { groups: [], preselected: [] }
const SCOPES = [['related', 'of the chosen pods'], ['ns', 'of their namespaces'], ['all', 'of the whole cluster']]

export default function LogsView({ ctx }) {
  useTimeZone()
  const src = ctx?.src || ''
  const [ask, setAsk] = useState(() => (ctx?.logsAt ? { ...ctx.logsAt } : { uid: uidOf(ctx?.sel), t: ctx?.at || null }))
  const [info, setInfo] = useState(null)
  const [infoErr, setInfoErr] = useState('')
  const [keys, setKeys] = useState([])
  const [off, setOff] = useState(() => new Set())
  const [events, setEvents] = useState(true)
  const [changes, setChanges] = useState(true)
  const [scope, setScope] = usePersisted('dbcanvas.k8s.logs.scope', 'ns')
  const [level, setLevel] = useState('all')
  const [wrap, setWrap] = usePersisted('dbcanvas.k8s.logs.wrap', true)
  const [json, setJson] = usePersisted('dbcanvas.k8s.logs.json', true)
  const [only, setOnly] = useState(false)
  const [start, setStart] = useState({ around: null, n: 0 })
  const [follow, setFollow] = useState(false)
  const [stick, setStick] = useState(true)
  const [sel, setSel] = useState(null)
  const [jump, setJump] = useState(null)
  const [file, setFile] = useState('')
  const [seeking, setSeeking] = useState(false)
  const [seekNote, setSeekNote] = useState('')
  const [sending, setSending] = useState(false)
  const [sent, setSent] = useState(null)
  const view = useRef(null)
  const wantRow = useRef(null)     // { id } or { seq }: the row to pick once the page around it is in

  const openAt = useCallback((around, want = null) => {
    wantRow.current = want
    setStart((s) => ({ around: around || null, n: s.n + 1 }))
    setFile('')
    setStick(!around)
  }, [])

  // A new question from the board opens the stream again.
  const first = useRef(true)
  useEffect(() => {
    if (first.current) { first.current = false; return }
    if (ctx?.logsAt) setAsk({ ...ctx.logsAt })
  }, [ctx?.logsAt]) // eslint-disable-line react-hooks/exhaustive-deps
  const srcWas = useRef(src)
  useEffect(() => {
    if (srcWas.current === src) return
    srcWas.current = src
    setAsk(ctx?.logsAt ? { ...ctx.logsAt } : { t: ctx?.at || null })
  }, [src]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!src) return undefined
    let over = false
    setInfoErr('')
    k8sLogsApi.sources(src, { uid: ask.uid, at: ask.t, seq: ask.seq }).then((r) => {
      if (over) return
      const i = { ...NO_INFO, ...r }
      setInfo(i)
      setKeys(i.preselected || [])
      setOff(new Set())
      setSel(null)
      setFollow(!!i.live && !ask.t)
      openAt(ask.t, { seq: ask.seq, pick: !!ask.t })
    }, (e) => { if (!over) { setInfoErr(e.message); setInfo((x) => x || NO_INFO) } })
    return () => { over = true }
  }, [src, ask, openAt])

  const known = useMemo(() => knownSources(info), [info])
  const colours = useMemo(() => sourceColours(keys), [keys])
  const names = useMemo(() => sourceNames(keys, known), [keys, known])
  const active = useMemo(() => keys.filter((k) => !off.has(k)), [keys, off])
  const canChanges = info?.changes !== false

  // The search goes to the server only when the other lines are to be left out.
  const [q, setQ] = useState('')
  const choice = useMemo(() => ({
    sources: active, events: events && info?.events !== false, changes: changes && canChanges, scope, level, q: only ? q : '', uids: scope === 'related' && ask.uid ? [ask.uid] : [],
  }), [active, events, changes, canChanges, info, scope, level, only, q, ask.uid])

  const stream = useStream({
    src: start.n ? src : '', choice, start, follow, onFull: () => { setFollow(false); setStick(false) },
    whereAt: () => (follow && stick ? null : view.current?.()),
  })
  const { rows: all, opened } = stream

  const untimed = stream.untimed || []
  const alone = untimed.find((u) => u.src === file) || (!all.length && untimed[0]) || null
  const rows = useMemo(() => {
    if (alone) return alone.rows || []
    const on = new Set(active)
    if (choice.events) on.add(EVENTS)
    if (choice.changes) on.add(CHANGES)
    return tidyRows(all.filter((r) => on.has(r.src) && passesLevel(r.level, level)), fmtTime)
  }, [all, alone, active, choice.events, choice.changes, level])

  // Reading a line: the newest ones must not carry it away.
  const pick = useCallback((r) => { setSel(r); setStick(false) }, [])
  const bring = (r) => { setStick(false); setJump((j) => ({ id: r.id, n: (j?.n || 0) + 1 })) }

  // A page came: show the moment it was read around, or its end.
  useEffect(() => {
    if (!opened) return
    const want = wantRow.current
    wantRow.current = null
    const list = rows
    if (!list.length) return
    const exact = want && list.find((r) => (want.id && r.id === want.id) || (want.seq && r.seq === want.seq))
    const at = exact || (opened.around ? list[nearestRow(list, opened.around)] : list[list.length - 1])
    if (exact || (want?.pick && opened.around)) setSel(at)
    if (want?.id) search.setCurrent(want.id)
    if (opened.around || !follow) setJump((j) => ({ id: at.id, n: (j?.n || 0) + 1, top: !opened.moved }))
  }, [opened]) // eslint-disable-line react-hooks/exhaustive-deps

  // The strip moved while the stream is open: go there, without reading again what is here.
  const at = ctx?.at || null
  const atWas = useRef(at)
  useEffect(() => {
    if (atWas.current === at) return undefined
    atWas.current = at
    const t = setTimeout(() => {
      if (!at) { if (info?.live) { setFollow(true); openAt(null) } return }
      setFollow(false)
      if (all.length && at >= all[0].t && at <= all[all.length - 1].t && rows.length) bring(rows[nearestRow(rows, at)])
      else openAt(at)
    }, 300)
    return () => clearTimeout(t)
  }, [at]) // eslint-disable-line react-hooks/exhaustive-deps

  const search = useSearch(rows, json, {
    onRow: (r) => { setSeekNote(''); bring(r) },
    beyond: alone ? null : async (dir) => {
      if (seeking) return
      setSeeking(true); setSeekNote('')
      try {
        // With no match on screen either way will do, so the other one is tried too.
        const r = await stream.seek(dir, search.query) || (search.hits.length ? null : await stream.seek(-dir, search.query))
        if (r) { setFollow(false); openAt(r.t, { id: r.id }) } else setSeekNote(!search.hits.length ? 'None' : dir < 0 ? 'None before' : 'None after')
      } catch (e) { setSeekNote(e.message) } finally { setSeeking(false) }
    },
  })
  useEffect(() => { setSeekNote(''); const t = setTimeout(() => setQ(search.query.trim()), 350); return () => clearTimeout(t) }, [search.query])

  const add = (list) => { setKeys((k) => [...k, ...list.filter((s) => !k.includes(s))]); setOff((o) => new Set([...o].filter((x) => !list.includes(x)))) }
  const remove = (list) => setKeys((k) => k.filter((x) => !list.includes(x)))
  const toggle = (k) => setOff((o) => { const n = new Set(o); if (n.has(k)) n.delete(k); else n.add(k); return n })
  const onlyThis = (s) => {
    setOff(new Set(keys.filter((k) => k !== s)))
    setEvents(s === EVENTS); setChanges(s === CHANGES)
  }
  const muted = off.size > 0 || !events || (!changes && canChanges)

  const hasPrevious = keys.some((k) => known.get(k)?.previous)
  const previousOn = keys.some((k) => k.endsWith(':previous'))

  // The grouped events beside the stream, for the namespaces in it.
  const [grouped, setGrouped] = useState(null)
  const spaces = useMemo(() => [...new Set(keys.map((k) => splitSource(k).ns).filter(Boolean))].sort().join(','), [keys])
  const readEvents = useCallback(async () => {
    if (!src || !info || info.events === false) return
    try { setGrouped(await k8sLogsApi.events(src, { ns: scope === 'all' ? '' : spaces, at: at || '' })) } catch { /* the last answer stays */ }
  }, [src, info, spaces, scope, at])
  useEffect(() => { readEvents() }, [readEvents])
  usePolling(readEvents, 15000, { enabled: !!info?.live && !at })

  const loaded = all.length ? { from: Math.floor(all[0].t), to: Math.ceil(all[all.length - 1].t) } : {}
  const hand = useMemo(() => (info?.live ? kubectlLines({ sources: active, objects: ctx?.board?.objects || [], from: all[0]?.t, events: choice.events }) : []),
    [info, active, ctx?.board?.objects, all[0]?.t, choice.events]) // eslint-disable-line react-hooks/exhaustive-deps

  const toSummary = async () => {
    setSending(true); setSent(null)
    try {
      const r = await k8sLogsApi.toLogSummary(src, { sources: active, events: choice.events, ...(opened?.around ? loaded : {}) })
      if (r?.bundle) { sendHandoff('ls.bundle', String(r.bundle)); location.hash = 'diagnose/logs' } else setSent(r?.notes?.map((n) => n.text).join(' ') || 'There was nothing to read.')
    } catch (e) { setSent(e.message) } finally { setSending(false) }
  }

  const notes = [info?.note && { text: info.note }, ...(stream.notes || [])].filter(Boolean).filter((n, i, all) => all.findIndex((x) => x.text === n.text && x.src === n.src) === i)
  const states = useMemo(() => ({ ...Object.fromEntries((stream.sources || []).map((s) => [s.src, s])), ...stream.states }), [stream.sources, stream.states])
  const reading = stream.busy === 'open' || (!info && !!src)
  const op = stream.operator
  const goBoard = ctx?.goTo && canChanges && ctx?.hasTime !== false ? (t) => { ctx.goTo(Math.round(t)); ctx.setView?.('') } : null

  const empty = !src ? 'Pick a cluster to read its logs.'
    : reading ? 'Reading…'
      : stream.err ? 'Nothing could be read.'
        : !keys.length && !choice.events && !choice.changes ? 'Add a source to read it.'
          : level !== 'all' || only ? 'No line passes the filter.' : 'Nothing was written in this time.'

  return (
    <section aria-label="Logs and events" className="@container h-full min-h-0 flex-1 overflow-y-auto">
      <div className="flex min-h-[34rem] flex-col gap-3 @4xl:h-full @4xl:min-h-[22rem]">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="mr-auto min-w-0 truncate text-base font-semibold text-fg">{info?.title ? `Around ${info.title}` : 'Logs and events'}</h2>
        {all.length > 0 && !alone && <span className="rounded-full bg-warning/15 px-2.5 py-1 text-xs font-medium text-fg" title={`${fmtDateTime(loaded.from)} to ${fmtDateTime(loaded.to)}`}>{spanText(loaded.from, loaded.to)}</span>}
        {info?.live && (
          <Button size="sm" variant={follow ? 'primary' : 'outline'} aria-pressed={follow} title={follow ? 'Stop following' : 'Go to the newest line and keep up with it'}
            onClick={() => { if (follow) setFollow(false); else { setFollow(true); openAt(null) } }}>
            {follow ? <Icon.Pause size={13} /> : <Icon.Play size={13} />}{follow ? (stream.socket === 'lost' ? 'Connecting again' : 'Following') : 'Follow live'}
          </Button>
        )}
        <Download src={src} choice={choice} loaded={loaded} disabled={!active.length && !choice.events && !choice.changes} />
        <Button size="sm" variant="outline" disabled={!active.length || sending} why={sending ? 'Reading them' : 'Choose a container first'} onClick={toSummary} title="The same sources, classified on one timeline">
          {sending ? <Spin /> : <Icon.Logs size={13} />}Open in Log Summary
        </Button>
      </div>

      <div className="rounded-2xl border bg-surface px-3 py-2">
        <SourcesPanel info={info} keys={keys} off={off} names={names} colours={colours} states={states} events={events} changes={changes && canChanges}
          onToggle={toggle} onAdd={add} onRemove={remove} onEvents={setEvents} onChanges={setChanges} />
      </div>

      {(infoErr || stream.err || sent) && <p role="alert" className="rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-xs text-fg">{infoErr || stream.err || sent}</p>}
      {notes.length > 0 && <Notes list={notes} names={names} />}

      <div className="grid min-h-0 flex-1 gap-3 @4xl:grid-cols-[minmax(0,1fr)_20rem] @6xl:grid-cols-[minmax(0,1fr)_24rem]">
        <div className="flex h-[70vh] min-h-0 min-w-0 flex-col overflow-hidden rounded-2xl border bg-surface @4xl:h-auto">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 border-b px-3 py-2">
            <SearchBox search={search} busy={seeking} note={seekNote} from={() => (view.current ? nearestRow(rows, view.current() || 0) : -1)} />
            <span className="flex gap-1" role="group" aria-label="Level">
              {LEVELS.map((l) => <button key={l.id} type="button" aria-pressed={level === l.id} onClick={() => setLevel(l.id)} className={chip(level === l.id)}>{l.label}</button>)}
            </span>
            {search.query.trim() && <label className={tick}><input type="checkbox" checked={only} onChange={(e) => setOnly(e.target.checked)} /> only matches</label>}
            <label className={tick}><input type="checkbox" checked={wrap} onChange={(e) => setWrap(e.target.checked)} /> wrap</label>
            <label className={tick} title="The message first and its fields after it, instead of the line as it was written"><input type="checkbox" checked={json} onChange={(e) => setJson(e.target.checked)} /> read JSON lines as text</label>
            {(hasPrevious || previousOn) && (
              <label className={tick} title="The run before the last restart, for each container that has one"><input type="checkbox" checked={previousOn} onChange={(e) => setKeys((k) => withPrevious(k, known, e.target.checked))} /> previous runs</label>
            )}
            {(choice.events || choice.changes) && !info?.capture && (
              <label className={tick}>events and changes
                <select value={scope} onChange={(e) => setScope(e.target.value)} className={`${inputCls} py-0.5 text-xs`} style={{ width: 'auto' }}>{SCOPES.map(([id, label]) => <option key={id} value={id}>{label}</option>)}</select>
              </label>
            )}
            {muted && <button type="button" className="text-xs text-primary hover:underline" onClick={() => { setOff(new Set()); setEvents(true); setChanges(true) }}>Show every source</button>}
            {(reading || stream.busy) && <Spin />}
          </div>
          {untimed.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5 border-b px-3 py-1.5 text-xs text-muted">
              <span>These files carry no times, so each is read on its own:</span>
              {all.length > 0 && <button type="button" aria-pressed={!alone} onClick={() => setFile('')} className={chip(!alone)}>The stream</button>}
              {untimed.map((u) => <button key={u.src} type="button" aria-pressed={alone === u} onClick={() => setFile(u.src)} className={chip(alone === u)}>{names[u.src] || u.src} <span className="text-muted">{plural(u.total, 'line')}</span></button>)}
            </div>
          )}
          <div className="relative flex min-h-0 flex-1 flex-col">
            <LogRows rows={rows} json={json} wrap={wrap} find={search.find} names={names} colours={colours} sel={sel?.id || ''} currentId={search.current} onSelect={pick}
              stick={follow && stick} onStick={(v) => setStick(v)} jump={jump} onTop={() => !alone && stream.more(-1)} onEnd={() => !alone && !follow && stream.more(1)} viewRef={view} empty={empty} label="One stream, in time order" />
            {follow && !stick && (
              <button type="button" onClick={() => setStick(true)} className="absolute bottom-3 left-1/2 -translate-x-1/2 rounded-full border bg-surface px-3 py-1.5 text-xs text-fg shadow-lg hover:bg-surface2">
                <Icon.Chevron size={12} className="mr-1 inline" />To the newest line
              </button>
            )}
          </div>
          <div className="flex flex-wrap gap-x-3 border-t px-3 py-1.5 text-[11px] text-muted">
            <span role="status">{alone ? plural(alone.total, 'line') : `${plural(rows.length, 'line')} here`}{alone?.cut ? ', not all of them' : ''}.</span>
            {!alone && stream.loaded && all.length > 0 && <span>{stream.busy === 'older' ? 'Reading earlier lines…' : stream.older ? 'Earlier lines load as you scroll up.' : 'There is nothing earlier.'}</span>}
            {!alone && stream.full && <span>This is as many as the page holds, so the far end is let go as you read on.</span>}
            {stream.clocks?.text && <span title={(stream.clocks.rows || []).map((r) => `${names[r.src] || r.src || r.node}: ${r.ms} ms (${r.about}, ${r.basis})`).join('\n')}>{stream.clocks.text}</span>}
            <span className="ml-auto">{timeZoneMode() === 'utc' ? 'Times are UTC' : 'Times are local'}</span>
          </div>
        </div>

        <aside className="flex min-h-0 min-w-0 flex-col gap-3 @4xl:overflow-auto" aria-label="The picked line and the events">
          <div className="shrink-0 overflow-hidden rounded-2xl border bg-surface">
            <LogDetail row={sel} name={names[sel?.src] || sel?.src} colour={colours[sel?.src]} src={src} canGo={!!goBoard} onGo={goBoard} onOnly={onlyThis}
              onSelect={ctx?.select ? (uid) => ctx.select(uid) : null} onAround={(r) => setAsk({ t: r.t, uid: r.uid, seq: r.seq, n: Date.now() })}
              onClose={() => setSel(null)} code={!!op?.code && (op.sources || []).includes(sel?.src)} />
          </div>
          {info?.events !== false && (
            <div className="shrink-0 overflow-hidden rounded-2xl border bg-surface">
              <div className="border-b px-3 py-2">
                <h3 className="text-sm font-semibold text-fg">Events, grouped</h3>
                <p className="text-[11px] text-muted">{scope === 'all' ? 'Every event of the cluster.' : spaces ? `Every event of ${spaces.split(',').join(' and ')}.` : 'Every event.'}{grouped?.to > 0 ? ` ${spanText(grouped.from, grouped.to)}.` : ''}{grouped?.warnings ? ` ${plural(grouped.warnings, 'warning')}.` : ''}</p>
              </div>
              <EventsTable data={grouped} onSelect={ctx?.select ? (uid) => ctx.select(uid) : null}
                onAt={(t) => { setEvents(true); setFollow(false); openAt(t, { pick: true }) }} />
            </div>
          )}
          {hand.length > 0 && (
            <div className="shrink-0 rounded-2xl border bg-surface px-3 py-2">
              <div className="flex items-center gap-2"><h3 className="text-sm font-semibold text-fg">By hand</h3><span className="ml-auto"><CopyText text={hand.join('\n')} title="Copy the commands" label="Copy" /></span></div>
              <pre className="mt-1 max-h-40 overflow-auto whitespace-pre-wrap font-mono text-[11px] leading-[17px] text-muted [overflow-wrap:anywhere]">{hand.join('\n')}</pre>
            </div>
          )}
        </aside>
      </div>
      </div>
    </section>
  )
}

function Notes({ list, names }) {
  const [all, setAll] = useState(false)
  const shown = all ? list : list.slice(0, 2)
  return (
    <ul className="space-y-0.5 px-1 text-xs text-muted">
      {shown.map((n, i) => <li key={i} className="flex gap-1.5"><Icon.StatusInfo size={13} className="mt-0.5 shrink-0" /><span>{n.src && names[n.src] ? `${names[n.src]}: ` : ''}{inZone(n.text)}</span></li>)}
      {list.length > 2 && <li><button type="button" className="text-primary hover:underline" onClick={() => setAll(!all)}>{all ? 'Fewer' : `${list.length - 2} more`}</button></li>}
    </ul>
  )
}

// Download takes the lines on screen, or everything there is, with the same sources and filters.
function Download({ src, choice, loaded, disabled }) {
  const [open, setOpen] = useState(false)
  const ref = useRef(null)
  useOutside(ref, open, () => setOpen(false))
  const item = 'block rounded-lg px-2.5 py-1.5 text-xs text-fg hover:bg-surface2'
  return (
    <span ref={ref} className="relative" onKeyDown={(e) => { if (open && e.key === 'Escape') { e.stopPropagation(); setOpen(false) } }}>
      <Button size="sm" variant="outline" disabled={disabled} why="Choose a source first" aria-expanded={open} onClick={() => setOpen(!open)}><Icon.File size={13} />Download</Button>
      {open && (
        <span className={`absolute right-0 top-9 z-30 w-64 rounded-2xl border bg-surface p-1.5 shadow-xl`} onClick={() => setOpen(false)}>
          {loaded.from && <a className={item} href={k8sLogsApi.downloadURL(src, choice, loaded)} download>What is loaded here ({spanText(loaded.from, loaded.to)})</a>}
          <a className={item} href={k8sLogsApi.downloadURL(src, choice)} download>Everything these sources have</a>
        </span>
      )}
    </span>
  )
}

