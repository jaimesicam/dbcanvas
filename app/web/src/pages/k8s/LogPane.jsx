import { useEffect, useMemo, useRef, useState } from 'react'
import { inputCls } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { fmtTime, inZone } from '../../lib/time.js'
import { sortContainers, defaultContainer } from '../../lib/k8sStates.js'
import { k8sLogsApi } from '../../lib/k8sApi.js'
import { LEVELS, passesLevel, nearestRow, previousOf, textOf, clockOf, plural } from '../../lib/k8sLogs.js'
import { useStream } from './useStream.js'
import LogRows from './LogRows.jsx'
import { small, tick, Spin, CopyText, SearchBox, useSearch, usePersisted } from './LogBits.jsx'

// LogPane: the pane's Logs tab, one container of one pod. A pod is several logs, so it has a
// picker that leads with the unhealthy one and opens on it; a capture keeps files, so there the
// picker holds those. `previous run` is the only log a container that keeps crashing has anything
// in. "Open in the stream" shows the same lines among those of its siblings.
//
//   ctx   the page's: src, live, at, openLogs    obj   the pod
//   log   { container, previous, n }: which log to open on; a new n opens it again

export const TAILS = [200, 1000, 5000]
const field = `${inputCls} max-w-52 py-1 text-xs`

export default function LogPane({ ctx, obj, api, log }) {
  const src = ctx?.src || ''
  const uid = obj?.key || obj?.uid || ''
  const live = ctx?.live !== false && !api?.archive
  const at = ctx?.at || null
  const prefix = `${obj?.namespace || ''}/${obj?.name || ''}/`
  const [files, setFiles] = useState(null)        // a capture's, from the server
  const [note, setNote] = useState('')
  const [picked, setPicked] = useState(() => (log?.container ? prefix + log.container : ''))
  const [tail, setTail] = useState(1000)
  const [previous, setPrevious] = useState(!!log?.previous)
  const [follow, setFollow] = useState(true)
  const [stick, setStick] = useState(true)
  const [level, setLevel] = useState('all')
  const [wrap, setWrap] = usePersisted('dbcanvas.k8s.logs.wrap', true)
  const [json, setJson] = usePersisted('dbcanvas.k8s.logs.json', true)
  const [jump, setJump] = useState(null)
  const [sel, setSel] = useState(null)
  const view = useRef(null)
  const asked = useRef(log?.n)

  useEffect(() => {
    if (!log?.container || asked.current === log.n) return
    asked.current = log.n
    setPicked(prefix + log.container)
    setPrevious(!!log.previous)
  }, [log, prefix])

  useEffect(() => {
    if (live || !src || !uid) { setFiles(null); return undefined }
    let over = false
    k8sLogsApi.sources(src, { uid }).then((r) => {
      if (over) return
      setFiles((r?.groups || []).flatMap((g) => g.sources || []).filter((s) => s.uid === uid || s.src.startsWith(prefix)))
      setNote(r?.note || '')
    }, (e) => { if (!over) { setFiles([]); setNote(e.message) } })
    return () => { over = true }
  }, [live, src, uid, prefix])

  const options = useMemo(() => (live
    ? sortContainers(obj?.containers).map((c) => ({ src: prefix + c.name, label: `${c.init ? 'init: ' : ''}${c.name}${c.tone === 'bad' ? ' (failing)' : ''}`, previous: c.restarts > 0 }))
    : (files || []).map((s) => ({ src: s.src, label: s.container || s.label, main: s.main, previous: false }))),
  [live, obj?.containers, files, prefix])
  // The picked one, while the pod still has it: an operator deletes and makes pods again, and a
  // pinned pane outlives both its pod and its source.
  const open = options.find((o) => o.src === picked) || (live ? options.find((o) => o.src === prefix + defaultContainer(obj?.containers)) : options.find((o) => o.main)) || options[0]
  const canPrevious = live && options.some((o) => o.previous)
  const before = previous && open?.previous
  const source = open ? (before ? previousOf(open.src) : open.src) : ''
  const following = follow && live && !at && !before

  const choice = useMemo(() => ({ sources: source ? [source] : [], events: false, changes: false }), [source])
  const start = useMemo(() => ({ around: at, n: `${source} ${at || ''} ${tail}` }), [source, at, tail])
  const stream = useStream({ src, choice, start, follow: following, limit: tail, onFull: () => setFollow(false) })
  const { rows: timed, opened } = stream
  const alone = !timed.length && stream.untimed?.[0]
  const rows = useMemo(() => (alone ? alone.rows || [] : timed).filter((r) => passesLevel(r.level, level)), [timed, alone, level])
  const search = useSearch(rows, json, { onRow: (r) => { setStick(false); setJump((j) => ({ id: r.id, n: (j?.n || 0) + 1 })) } })

  useEffect(() => {
    if (!opened || !rows.length || (following && stick)) return
    const r = opened.around ? rows[nearestRow(rows, opened.around)] : rows[rows.length - 1]
    setJump((j) => ({ id: r.id, n: (j?.n || 0) + 1 }))
  }, [opened]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { setSel(null) }, [source])

  const notes = [note, ...(stream.notes || []).map((n) => n.text), ...(stream.sources || []).map((s) => s.note)].map((t) => inZone(t)).filter((t, i, a) => t && a.indexOf(t) === i)
  const last = timed[timed.length - 1]
  const reading = stream.busy === 'open' || (!live && !files && !!src)
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5 border-b px-2 py-1.5">
        <select className={field} style={{ width: 'auto' }} value={open?.src || ''} onChange={(e) => setPicked(e.target.value)} aria-label={live ? 'Container' : 'File'}
          title={live ? 'Each container of a pod has a log of its own' : 'What the capture kept for this pod'}>
          {!options.length && <option value="">{live ? 'no container yet' : files ? 'the capture kept none' : 'reading the capture'}</option>}
          {options.map((o) => <option key={o.src} value={o.src}>{o.label}</option>)}
        </select>
        <SearchBox search={search} className="w-40" from={() => (view.current ? nearestRow(rows, view.current() || 0) : -1)} />
        <select className={field} style={{ width: 'auto' }} value={level} onChange={(e) => setLevel(e.target.value)} aria-label="Level">{LEVELS.map((l) => <option key={l.id} value={l.id}>{l.id === 'all' ? 'All levels' : l.label}</option>)}</select>
        {live && <select className={field} style={{ width: 'auto' }} value={tail} onChange={(e) => setTail(Number(e.target.value))} aria-label="How many lines to start with">{TAILS.map((n) => <option key={n} value={n}>{n.toLocaleString('en-US')} lines</option>)}</select>}
        {live && !at && !before && <label className={tick} title="Keep up with what it writes"><input type="checkbox" checked={follow} onChange={(e) => { setFollow(e.target.checked); setStick(true) }} /> follow</label>}
        {canPrevious && <label className={tick} title={open?.previous ? 'The run before the last restart' : 'This container has not restarted'}><input type="checkbox" disabled={!open?.previous} checked={!!before} onChange={(e) => setPrevious(e.target.checked)} /> previous run</label>}
        <label className={tick}><input type="checkbox" checked={wrap} onChange={(e) => setWrap(e.target.checked)} /> wrap</label>
        <label className={tick} title="The message first and its fields after it, instead of the line as it was written"><input type="checkbox" checked={json} onChange={(e) => setJson(e.target.checked)} /> JSON as text</label>
        <span className="ml-auto flex items-center gap-1.5">
          {(reading || stream.busy) && <Spin />}
          <CopyText text={rows.length ? rows.map((r) => r.text).join('\n') : ''} title="Copy these lines" />
          {source && !alone && <a href={k8sLogsApi.downloadURL(src, choice)} download title="Download the whole log" aria-label="Download the whole log" className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.File size={13} /></a>}
          {ctx?.openLogs && <button type="button" className={small} title="The same lines in time order with those of its sibling pods, events and board changes" onClick={() => ctx.openLogs({ uid, t: sel?.t || at || null })}><Icon.Logs size={13} /> Open in the stream</button>}
        </span>
      </div>
      {stream.err && <p role="alert" className="border-b px-2 py-1.5 text-xs text-warning">{stream.err}</p>}
      {notes.length > 0 && <p className="border-b px-2 py-1.5 text-[11px] text-muted">{notes.join(' ')}</p>}
      <LogRows rows={rows} json={json} wrap={wrap} find={search.find} currentId={search.current} sel={sel?.id || ''} onSelect={(r) => { setSel(r); setStick(false) }} colours={{ [source]: 'transparent' }} jump={jump} viewRef={view}
        stick={following && stick} onStick={setStick} onTop={() => !alone && stream.more(-1)} onEnd={() => !alone && !following && stream.more(1)}
        empty={reading ? 'Reading…' : !options.length ? (live ? 'This pod has not started a container yet.' : 'The capture kept no log of this pod.') : level === 'all' ? 'It has written nothing.' : 'No line passes the filter.'} label={`Log of ${obj?.name || 'the pod'}`} />
      {sel && (
        <div className="max-h-40 shrink-0 overflow-auto border-t bg-surface2/50 px-2 py-1.5 text-[11px]">
          <div className="flex items-center gap-2 text-muted"><span className="font-semibold text-fg">{sel.approx ? 'One line, whole' : clockOf(sel.t)}</span>
            {ctx?.goTo && ctx.hasTime !== false && !sel.approx && <button type="button" className="text-primary hover:underline" onClick={() => ctx.goTo(Math.round(sel.t))}>Board at this moment</button>}
            <span className="ml-auto flex"><CopyText text={sel.text} title="Copy the line as it was written" /><button type="button" title="Close" aria-label="Close" onClick={() => setSel(null)} className="rounded p-1 hover:bg-surface2"><Icon.Close size={12} /></button></span></div>
          <p className="whitespace-pre-wrap font-mono text-fg [overflow-wrap:anywhere]">{sel.read?.label ? `${sel.read.label}. ` : ''}{sel.json ? textOf(sel, false) : sel.text}</p>
        </div>
      )}
      <div className="flex shrink-0 items-center justify-between gap-2 border-t px-2 py-1 text-[11px] text-muted">
        <span>{plural(rows.length, 'line')}{stream.busy === 'older' ? ', reading earlier ones' : stream.older ? '. Scroll up for earlier ones.' : ''}</span>
        <span>{following && stream.socket === 'lost' ? 'Connecting again' : following && !stick ? <button type="button" className="text-primary hover:underline" onClick={() => setStick(true)}>To the newest line</button> : last ? `last at ${fmtTime(last.t)}` : ''}</span>
      </div>
    </div>
  )
}
