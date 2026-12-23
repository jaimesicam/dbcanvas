import { useCallback, useEffect, useRef, useState } from 'react'
import { Badge } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { fmtDateTime, fmtTime } from '../../lib/time.js'
import { paneId } from '../../lib/k8sStates.js'
import { agoText } from '../../lib/k8sBoard.js'
import { k8sBoardApi } from '../../lib/k8sApi.js'
import { PropRow, NoteChips, TONE_BADGE, TONE_CARD, Watchers, MenuButton, toneOf, warningsOf } from './Card.jsx'
import { CopyButton, Spinner } from './bits.jsx'
import RoleLine from './RoleLine.jsx'
import { tellMe } from './TellMe.jsx'
import Sparkline from './Sparkline.jsx'
import WhyTab from './WhyTab.jsx'
import LogPane from './LogPane.jsx'
import HistoryTab from './HistoryTab.jsx'
import Related from './Related.jsx'
import NotesOf from './NotesOf.jsx'

// Pane.jsx: an object opened. The selected one and the pinned ones stand in a drawer over the
// board's right edge; a pinned one can be torn off into a row under the board or its own window.

// viewsFor is the tabs an object has: only a pod has logs, only a recording has history.
export function viewsFor(obj, { time = true } = {}) {
  return [{ id: 'why', label: 'Why' }, { id: 'state', label: 'State' }, ...(obj?.kind === 'Pod' ? [{ id: 'logs', label: 'Logs' }] : []),
    { id: 'yaml', label: 'YAML' }, ...(time ? [{ id: 'history', label: 'History' }] : []), { id: 'related', label: 'Related' }]
}

// StateBody is what the card says, in full.
export function StateBody({ obj, now, ctx }) {
  const n = warningsOf(obj)
  const events = obj.events || []
  return (
    <div className="min-h-0 flex-1 overflow-auto">
      {ctx?.src && (obj.kind === 'Pod' || obj.kind === 'Node') && !obj.gone && <Sparkline ctx={ctx} uid={obj.key} />}
      <div className="space-y-0.5 px-2 py-2">
        {(obj.props || []).map((p) => (ctx?.live && !ctx.at && !obj.gone
          ? (
            <div key={p.key} className="group/prop flex items-center gap-1">
              <div className="min-w-0 flex-1"><PropRow obj={obj} prop={p} now={now} wide /></div>
              <button type="button" title={`Tell me when ${p.key} changes`} aria-label={`Tell me when ${p.key} changes`} onClick={() => tellMe({ obj, key: p.key })}
                className="shrink-0 rounded p-0.5 text-muted opacity-0 hover:bg-surface2 hover:text-fg focus-visible:opacity-100 group-hover/prop:opacity-100"><Icon.Bell size={12} /></button>
            </div>
          ) : <PropRow key={p.key} obj={obj} prop={p} now={now} wide />))}
        {obj.createdAt && <PropRow obj={obj} prop={{ key: 'Created', value: `${fmtDateTime(obj.createdAt)}, ${agoText(now - Date.parse(obj.createdAt))} ago` }} now={now} wide />}
        {(obj.props || []).length === 0 && <div className="px-1 text-xs text-muted">It reports nothing about itself.</div>}
      </div>
      {events.length > 0 && (
        <div className="border-t px-3 py-2">
          <div className="mb-1 flex items-baseline gap-2 text-[11px] text-muted"><span className="font-semibold">Recent warnings</span>
            {n > events.length && <span>{`${events.length} of ${n}`}</span>}
            {ctx?.openLogs && <button type="button" className="ml-auto text-primary hover:underline" onClick={() => ctx.openLogs({ uid: obj.key, t: Date.parse(events[0].at || '') || null })}>All its events</button>}</div>
          <ul className="space-y-1">
            {events.map((e, i) => (
              <li key={`${e.reason}-${i}`} className="text-xs leading-snug">
                <span className="font-medium text-warning">{e.reason}</span>
                {e.count > 1 && <span className="text-muted">{` ×${e.count}`}</span>}
                {e.at && <span className="text-muted" title={fmtDateTime(e.at)}>{` · ${agoText(now - Date.parse(e.at))} ago`}</span>}
                <div className="break-words text-muted">{e.message}</div>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  )
}

// YamlBody is the object itself, secret values left out. Read-only: the editors that write
// (cr.yaml, Secrets and ConfigMaps) try a change against the API server first.
export function YamlBody({ obj, src, at }) {
  const [yaml, setYaml] = useState('')
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [follow, setFollow] = useState(false)
  const load = useCallback(async () => {
    if (!src) return
    setBusy(true)
    try {
      // One that is gone is read as it was just before.
      const r = await k8sBoardApi.object(src, obj.uid, at || (obj.gone ? obj.gone - 1 : 0))
      setYaml(r.yaml || '')
      setErr('')
    } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }, [src, obj.uid, obj.gone, at])
  useEffect(() => { load() }, [load])
  // Off by default: a manifest that reloads takes the reader's place with it.
  const loadRef = useRef(load)
  loadRef.current = load
  useEffect(() => { if (follow && obj.updatedAt) loadRef.current() }, [follow, obj.updatedAt])
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex items-center gap-2 border-b px-2 py-1">
        <label className="flex items-center gap-1 text-[11px] text-muted" title="Read it again when the object changes">
          <input type="checkbox" checked={follow} onChange={(e) => setFollow(e.target.checked)} /> follow
        </label>
        <span className="text-[11px] text-muted">read-only</span>
        <div className="ml-auto flex items-center gap-1">
          {busy && <Spinner />}
          <button type="button" title="Read it again now" aria-label="Read it again now" onClick={load} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Refresh size={13} /></button>
          <CopyButton text={yaml} title="Copy the YAML" />
        </div>
      </div>
      <div className="min-h-0 flex-1 overflow-auto bg-bg px-2 py-1 font-mono text-[11px] leading-relaxed text-fg">
        {err && <div className="whitespace-pre-wrap text-warning">{err}</div>}
        {!err && yaml === '' && <div className="text-muted">{busy ? 'Reading…' : 'Nothing to show.'}</div>}
        {yaml !== '' && <pre className="whitespace-pre">{yaml}</pre>}
      </div>
    </div>
  )
}

const tool = 'rounded p-1 text-muted hover:bg-surface2 hover:text-fg'

// StatePane is one pane: an object, seen one of six ways, pinned or not.
//   place   'drawer' | 'row' | 'full' | 'window'
export function StatePane({ ctx = {}, obj, view, log, now, api, pinned, place = 'drawer', fill, onView, onPin, onPlace, onMax, onWindow, onClose, onDismiss, onMenu }) {
  if (!obj) return null
  const views = viewsFor(obj, { time: ctx.hasTime !== false })
  const shown = views.some((v) => v.id === view) ? view : 'state'
  const pane = { key: obj.key, view: shown }
  const tone = toneOf(obj)
  const tabKey = (e) => {
    const d = { ArrowRight: 1, ArrowLeft: -1 }[e.key]
    if (!d) return
    e.preventDefault(); e.stopPropagation()
    const next = views[(views.findIndex((v) => v.id === shown) + d + views.length) % views.length]
    onView(pane, { key: obj.key, view: next.id })
    const list = e.currentTarget
    requestAnimationFrame(() => list.querySelector('[aria-selected="true"]')?.focus())
  }
  return (
    <section aria-label={`${obj.kind} ${obj.name}`} data-pane={paneId(pane)}
      className={`flex min-h-0 flex-col overflow-hidden rounded-xl border bg-surface shadow-sm ${TONE_CARD[tone].includes('danger') ? 'border-danger/60' : TONE_CARD[tone].includes('warning') ? 'border-warning/60' : ''} ${fill ? 'h-full' : 'h-[26rem] shrink-0'}`}>
      <header className="flex shrink-0 items-start justify-between gap-2 px-3 pt-2">
        <div className="min-w-0">
          <div className="flex items-center gap-2 text-[11px] text-muted"><span>{`${obj.kind}${obj.namespace ? ` · ${obj.namespace}` : ''}`}</span><Watchers who={ctx.watching?.get(obj.key)} /></div>
          <div className={`break-all text-[14px] font-semibold leading-tight ${obj.gone ? 'text-muted line-through' : ''}`}>{obj.name}</div>
          <div className="mt-1 flex flex-wrap items-center gap-1.5">
            <Badge tone={TONE_BADGE[tone]}>{obj.gone ? `deleted ${fmtTime(obj.gone)}` : obj.summary}</Badge>
            {obj.owner && <span className="text-[11px] text-muted">{obj.owner}</span>}
          </div>
          {ctx.model?.roles?.[obj.key] && <RoleLine role={ctx.model.roles[obj.key]} />}
        </div>
        <div className="flex shrink-0 items-center gap-0.5">
          <button type="button" title={pinned ? 'Unpin this pane (p)' : 'Pin this pane: it stays while you look at other cards (p)'} aria-pressed={!!pinned} onClick={() => onPin(pane)} className={`rounded p-1 hover:bg-surface2 ${pinned ? 'text-primary' : 'text-muted'}`}><Icon.Pin size={14} /></button>
          {onPlace && pinned && (
            <button type="button" title={place === 'row' ? 'Put it back in the drawer' : 'Move it to a row under the board'} onClick={() => onPlace(pane, place === 'row' ? 'drawer' : 'row')} className={tool}>{place === 'row' ? <Icon.DockIn size={14} /> : <Icon.Both size={14} />}</button>
          )}
          {onWindow && <button type="button" title="Open it in a window of its own" onClick={() => onWindow(pane)} className={tool}><Icon.PopOut size={14} /></button>}
          {onMax && <button type="button" title={place === 'full' ? 'Back to the board (Esc)' : 'Fill the page with this pane'} onClick={() => onMax(place === 'full' ? null : pane)} className={tool}>{place === 'full' ? <Icon.Minimize size={14} /> : <Icon.Maximize size={14} />}</button>}
          {obj.gone && <button type="button" title="Dismiss this deleted object" onClick={() => onDismiss(obj.key)} className={tool}><Icon.Trash size={14} /></button>}
          <MenuButton obj={obj} onMenu={onMenu} size={14} />
          {onClose && <button type="button" title="Close (Esc)" aria-label="Close" onClick={onClose} className={tool}><Icon.Close size={14} /></button>}
        </div>
      </header>
      {shown !== 'related' && <NoteChips obj={obj} notes={(ctx.model?.notes?.[obj.key] || []).filter((n) => shown !== 'why' || n.kind !== 'reason')} onOpen={ctx.open} className="px-3 pt-1.5" />}
      <div role="tablist" aria-label={`Views of ${obj.name}`} onKeyDown={tabKey} className="flex shrink-0 items-center gap-0.5 overflow-x-auto border-b px-2 pt-1.5">
        {views.map((v) => (
          <button key={v.id} type="button" role="tab" aria-selected={shown === v.id} tabIndex={shown === v.id ? 0 : -1} onClick={() => onView(pane, { key: obj.key, view: v.id })}
            className={`-mb-px whitespace-nowrap border-b-2 px-2 pb-1.5 text-xs ${shown === v.id ? 'border-primary font-semibold text-primary' : 'border-transparent text-muted hover:text-fg'}`}>{v.label}</button>
        ))}
      </div>
      <NotesOf ctx={ctx} uid={obj.key} />
      {shown === 'why' && <WhyTab ctx={ctx} obj={obj} />}
      {shown === 'state' && <StateBody obj={obj} now={now} ctx={ctx} />}
      {shown === 'logs' && <LogPane ctx={ctx} obj={obj} log={log} api={api} tick={ctx.updatedAt || 0} />}
      {shown === 'yaml' && <YamlBody obj={obj} src={ctx.src} at={ctx.at} />}
      {shown === 'history' && <HistoryTab ctx={ctx} obj={obj} />}
      {shown === 'related' && ctx.model && <Related ctx={ctx} obj={obj} />}
      {obj.gone && shown === 'state' && <div className="shrink-0 border-t px-3 py-1.5 text-[11px] text-muted">Gone from the cluster. This is the last it said. It stays until you dismiss it.</div>}
    </section>
  )
}

export const DRAWER_MIN = 320
export const DRAWER_MAX = 1100

// Drawer stands over the board's right edge. Its handle drags it wider; the button on the handle
// folds it away and brings it back, and the board under it never moves.
export function Drawer({ width, open, count, onWidth, onOpen, children }) {
  const drag = useRef(null)
  useEffect(() => {
    const move = (e) => { if (drag.current) onWidth(clampDrawer(drag.current.w - (e.clientX - drag.current.x))) }
    const up = () => { drag.current = null }
    addEventListener('pointermove', move)
    addEventListener('pointerup', up)
    return () => { removeEventListener('pointermove', move); removeEventListener('pointerup', up) }
  }, [onWidth])
  if (!open) {
    return (
      <button type="button" onClick={() => onOpen(true)} title="Show the panes" className="absolute right-0 top-1/2 z-20 flex -translate-y-1/2 flex-col items-center gap-1 rounded-l-xl border border-r-0 bg-surface px-1.5 py-3 text-xs text-muted shadow-lg hover:text-fg">
        <Icon.Chevron size={14} className="rotate-90" /><span className="[writing-mode:vertical-rl]">{count === 1 ? '1 pane' : `${count} panes`}</span>
      </button>
    )
  }
  return (
    <aside aria-label="Open objects" className="absolute inset-y-0 right-0 z-20 flex max-w-full motion-safe:animate-fade-in" style={{ width }}>
      <div role="separator" aria-orientation="vertical" aria-label="Width of the panes" aria-valuenow={Math.round(width)} aria-valuemin={DRAWER_MIN} aria-valuemax={DRAWER_MAX} tabIndex={0}
        onPointerDown={(e) => { if (!e.target.closest('button')) { e.preventDefault(); drag.current = { x: e.clientX, w: width } } }}
        onKeyDown={(e) => { const d = { ArrowLeft: 40, ArrowRight: -40 }[e.key]; if (d) { e.preventDefault(); e.stopPropagation(); onWidth(clampDrawer(width + d)) } }}
        className="group relative flex w-3 shrink-0 cursor-col-resize items-center justify-center rounded-l-lg border-y border-l bg-surface2 hover:bg-primary/20 focus-visible:bg-primary/30 focus-visible:outline-none">
        <span aria-hidden="true" className="h-10 w-1 rounded-full bg-muted/50 group-hover:bg-primary" />
        <button type="button" onClick={() => onOpen(false)} title="Fold the panes away" aria-label="Fold the panes away" className="absolute -left-3 top-3 flex h-6 w-6 items-center justify-center rounded-full border bg-surface text-muted shadow hover:text-fg"><Icon.Chevron size={12} className="-rotate-90" /></button>
      </div>
      <div className="flex min-w-0 flex-1 flex-col gap-2 overflow-y-auto border-y border-r bg-bg p-2 shadow-2xl">{children}</div>
    </aside>
  )
}

const clampDrawer = (w) => Math.min(DRAWER_MAX, Math.max(DRAWER_MIN, w))
