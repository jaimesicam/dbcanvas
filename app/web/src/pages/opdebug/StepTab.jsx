import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Panel, PanelMaximize } from '../../components/DebugPanel.jsx'
import { ShortcutSheet, typingIn } from '../../components/Shortcuts.jsx'
import { opdCommands, opdKey } from '../../lib/opdKeys.js'
import { newAt } from '../../lib/opdMarkers.js'
import { readable } from '../../lib/opdShell.js'
import { PRESETS, closeTab, frameOf, frameToShow, gridOf, loadCols, moveDivider, openTab, presetOf, saveCols } from '../../lib/opdStep.js'
import MapPanel from './MapPanel.jsx'
import MarkersPane, { SkipList } from './MarkersPane.jsx'
import Outline from './Outline.jsx'
import PassCard from './PassCard.jsx'
import SearchPane from './SearchPane.jsx'
import SourcePane from './SourcePane.jsx'
import SourceTree from './SourceTree.jsx'
import StackPane from './StackPane.jsx'
import StopStrip from './StopStrip.jsx'
import ValuesPane from './ValuesPane.jsx'
import Watches from './Watches.jsx'
import { btn, link } from './stepParts.jsx'
import useMarkers from './useMarkers.js'

// StepTab is the debugger itself: where the pass is and what stops it (left), the source (middle), the
// stack and the values (right). The parts below get the page's ctx with what this tab knows added:
//
//   stop      the stop on screen: the one that lasts, an earlier one that was opened, or the last one
//             after the operator ran on. live says that it is the one that lasts
//   frame, setFrame(i)       the frame looked at
//   file, line, openFiles    what is open in the source
//   cursor, setCursor        the selected line, { file, line }
//   here                     where the frame stands, { file, line }
//   mk                       the markers and what is done to them (useMarkers)
//   run(action, args)        what a stepping button or its key does (lib/opdKeys.js)

const LEFT = [['pass', 'Pass'], ['map', 'Map'], ['files', 'Files'], ['search', 'Search'], ['outline', 'Outline']]
const NO_TABS = { open: [], used: [], active: '' }
// What was open is found again when the page comes back to this tab: by operator, for this visit.
const memory = new Map()
const memoryOf = (src) => { if (!memory.has(src)) memory.set(src, { tabs: NO_TABS, left: 'pass', placeN: 0, stopKey: '', inline: new Map() }); return memory.get(src) }

export default function StepTab({ ctx }) {
  // The release's source is on the cluster's node all the same: it can be read, and markers wait for a debug build.
  if (ctx.target && ctx.target.level !== 'step' && !readable(ctx.target)) {
    return <div className="max-w-2xl p-4 text-sm text-muted"><p className="font-medium text-fg">This operator can be watched, not stepped.</p><p className="mt-1">{ctx.target.why || 'It runs the release build. Stepping needs a debug build of the operator, with its source beside it.'}</p></div>
  }
  return <Step key={ctx.src} ctx={ctx} />
}

function Step({ ctx }) {
  const { src, state, call, send, notify, place, stopN = 0, visible = true } = ctx
  const status = state?.status || ''
  const mem = memoryOf(src)
  const driving = ctx.driving !== false
  const attached = status === 'running' || status === 'stopped'

  // ---- the stop on screen
  const now = status === 'stopped' ? state.stop : null
  const last = useRef(null)
  if (state?.stop) last.current = state.stop
  const wanted = stopN && stopN !== now?.n ? stopN : 0
  const [saved, setSaved] = useState(null)
  useEffect(() => {
    if (!wanted) return undefined
    let on = true
    call('stop', { n: wanted }).then((r) => { if (on) setSaved(r?.stop || r) }, (e) => { if (on) { notify?.(e.message, 'warn'); ctx.openStop?.(0) } })
    return () => { on = false }
  }, [wanted, call]) // eslint-disable-line react-hooks/exhaustive-deps
  const light = wanted ? (state?.stops || []).find((s) => s.n === wanted) : null
  const past = wanted ? (saved?.n === wanted ? saved : light || null) : null
  const stop = wanted ? past : now || last.current
  const live = !!now && !wanted
  const stopKey = stop ? `${stop.n}|${stop.at}|${(stop.frames || []).length > 1 ? 'f' : ''}` : ''
  const opening = useRef(null)
  const [sel, setSel] = useState(() => ({ key: place?.frame ? stopKey : '', i: place?.frame || 0 }))
  const frame = sel.key === stopKey && frameOf(stop, sel.i) ? sel.i : frameToShow(stop)
  const setFrame = useCallback((i) => {
    setSel({ key: stopKey, i })
    // Also when it is the one looked at already: the source may have been taken elsewhere since.
    const f = frameOf(stop, i)
    if (f?.hasSource && f.file) opening.current?.(f.file, f.line)
  }, [stopKey]) // eslint-disable-line react-hooks/exhaustive-deps
  const at = frameOf(stop, frame)
  const here = at?.hasSource && at.file ? { file: at.file, line: at.line } : null

  // ---- the files that are open
  const [tabs, setTabsRaw] = useState(mem.tabs)
  const setTabs = useCallback((f) => setTabsRaw((t) => { const next = f(t); mem.tabs = next; return next }), [mem])
  const [reveal, setReveal] = useState(null)
  // Nothing open yet: the main Reconcile, which is what most people come for.
  const main = [...(ctx.target?.controllers || []), ...(ctx.controllers || [])].find((c) => c.main && c.file)
  const start = main?.file || ctx.target?.startFile || ''
  const startLine = main?.file ? main.line || 0 : 0
  useEffect(() => {
    // The controllers can come after the name of the file: then the line is still to be found.
    const again = mem.auto && startLine > 0 && mem.tabs.open.length === 1 && mem.tabs.active === mem.auto
    if (!start || here || place?.file && !again || mem.tabs.open.length && !again) return
    mem.auto = startLine ? '' : start
    open(start, startLine)
  }, [start, startLine]) // eslint-disable-line react-hooks/exhaustive-deps
  const revealN = useRef(0)
  const open = useCallback((file, line) => {
    if (!file) return
    setTabs((t) => openTab(t, file))
    setReveal({ file, line: line || 0, n: ++revealN.current })
  }, [setTabs])
  opening.current = open
  const goto = useCallback(async (p) => {
    if (p.file) { open(p.file, p.line); return }
    if (!p.func) return
    try {
      const r = await ctx.api.funcs(p.func)
      const list = r?.funcs || r?.matches || (Array.isArray(r) ? r : [])
      const f = list.find((x) => x.spec === p.func) || list[0]
      if (!f) throw new Error(`${p.func} is not in the source.`)
      open(f.file, f.line)
    } catch (e) { notify?.(e.message, 'warn') }
  }, [open, ctx.api, notify])

  // The source follows the stop and the frame that is looked at…
  const frameKey = here ? `${stopKey}|${frame}|${here.line}` : ''
  // A link names a place of its own: the stop that is found on arrival does not take it away.
  const linked = useRef(!state && !!place?.file && mem.placeN !== place.n)
  useEffect(() => {
    if (!state) return
    if (frameKey && mem.stopKey !== frameKey) { mem.stopKey = frameKey; if (!linked.current) open(here.file, here.line) }
    if (status !== 'stopped' || frameKey) linked.current = false
  }, [frameKey, !state]) // eslint-disable-line react-hooks/exhaustive-deps
  // …and goes where another part of the page sends it.
  useEffect(() => { if (place?.n && mem.placeN !== place.n) { mem.placeN = place.n; goto(place) } }, [place?.n]) // eslint-disable-line react-hooks/exhaustive-deps
  // With nothing asked for, it opens on the Reconcile of the main controller.
  useEffect(() => {
    if (!state || tabs.active || frameKey || place?.n) return
    const cs = ctx.target?.controllers || []
    const c = cs.find((x) => x.main && x.file) || cs.find((x) => x.file)
    if (c) open(c.file, c.line)
  }, [ctx.target?.controllers, !state]) // eslint-disable-line react-hooks/exhaustive-deps
  const [cursor, setCursorRaw] = useState(null)
  const setCursor = useCallback((c) => setCursorRaw((was) => (was?.file === c?.file && was?.line === c?.line ? was : c)), [])
  useEffect(() => { if (cursor) ctx.setPlace?.({ file: cursor.file, line: cursor.line, frame }) }, [cursor, frame]) // eslint-disable-line react-hooks/exhaustive-deps

  // ---- values beside the lines, and how often each ran
  const [, redraw] = useState(0)
  useEffect(() => {
    if (!live || !here || mem.inline.has(frameKey)) return undefined
    let on = true
    call('inline', { frame }).then((r) => {
      mem.inline.set(frameKey, r?.lines || {})
      if (mem.inline.size > 200) mem.inline.delete(mem.inline.keys().next().value)
      if (on) redraw((n) => n + 1)
    }, () => { /* nothing beside the lines then */ })
    return () => { on = false }
  }, [frameKey, live]) // eslint-disable-line react-hooks/exhaustive-deps
  const inlineLines = here ? mem.inline.get(frameKey) : null
  const inline = useMemo(() => (inlineLines ? { file: here.file, lines: inlineLines } : null), [inlineLines]) // eslint-disable-line react-hooks/exhaustive-deps
  const [hits, setHits] = useState(null)
  useEffect(() => {
    if (!attached || !visible || ctx.level === 'watch') { setHits(null); return undefined }
    let on = true
    const read = () => call('hits').then((r) => { if (on) setHits({ files: r?.files || {}, inPass: !!r?.pass }) }, () => {})
    read()
    const t = status === 'running' ? setInterval(read, 5000) : null
    return () => { on = false; clearInterval(t) }
  }, [attached, visible, status, stopKey, ctx.level, call]) // eslint-disable-line react-hooks/exhaustive-deps

  // ---- moving
  const mk = useMarkers({ ...ctx, driving })
  const [busy, setBusy] = useState('')
  useEffect(() => { setBusy('') }, [status, stopKey])
  const [left, setLeftRaw] = useState(mem.left)
  const setLeft = useCallback((l) => { mem.left = l; setLeftRaw(l) }, [mem])
  const askLine = useRef(null)
  const [searchN, setSearchN] = useState(0)
  const [keysOpen, setKeysOpen] = useState(false)
  const command = async (id, cmd, args) => {
    if (wanted) ctx.openStop?.(0)
    setBusy(id)
    try { await call(cmd, args) } catch (e) { notify?.(e.message, 'danger') } finally { setBusy('') }
  }
  const run = (id, args) => {
    switch (id) {
      case 'continue': case 'pause': case 'next': case 'stepIn': case 'stepOut': return command(id, id)
      case 'toCursor': {
        const to = args || cursor
        if (!to?.line) return undefined
        if (status === 'stopped') return command(id, 'toCursor', { file: to.file, line: to.line })
        // It runs already: the next pass through the line is where it stops.
        return mk.put([newAt(to.file, to.line, 'once')]).then((ok) => { if (ok) notify?.(`It stops at line ${to.line} the next time it gets there.`, 'info') })
      }
      case 'toApi': return command(id, 'toNextCall', { group: 'api' })
      case 'toDb': return command(id, 'toNextCall', { group: 'db' })
      case 'finishRun': return command(id, 'finishPass', { stay: false })
      case 'finishStay': return command(id, 'finishPass', { stay: true })
      case 'file': return ctx.openFind?.('file')
      case 'func': return ctx.openFind?.('func')
      case 'line': return askLine.current?.()
      case 'search':
        setMax(null); setLeft('search'); setSearchN((n) => n + 1)
        return undefined
      default: return undefined
    }
  }
  const what = { status, pass: now?.pass, driving, line: cursor?.line }
  const does = useRef({})
  does.current = { run, what, busy }
  useEffect(() => {
    if (!visible) return undefined
    const key = (e) => {
      if (document.querySelector('[aria-modal="true"]')) return
      const id = opdKey(e, { typing: typingIn(e.target) })
      if (!id) return
      // Its keys are the debugger's while the tab is open, also when they cannot do anything now: F11
      // would make the window full screen instead of stepping.
      e.preventDefault()
      const allowed = opdCommands(does.current.what).some((c) => c.id === id)
      if (allowed && !(does.current.busy && id !== 'pause')) does.current.run(id)
    }
    addEventListener('keydown', key)
    return () => removeEventListener('keydown', key)
  }, [visible])
  // The head of the page has its own rows for Continue, Pause and Finish.
  const cmds = useMemo(() => opdCommands(what).filter((c) => !['continue', 'pause', 'finishRun'].includes(c.id)), [status, !!now?.pass, driving, !!cursor?.line]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => ctx.addCommands?.('step', [...cmds, { id: 'keys', label: 'Debugger: list of keys', icon: 'Help', find: 'keyboard shortcuts step' }],
    (id) => (id === 'keys' ? setKeysOpen(true) : does.current.run(id))), [cmds, ctx.addCommands]) // eslint-disable-line react-hooks/exhaustive-deps

  // ---- the layout
  const [edit, setEdit] = useState(null)
  const [max, setMax] = useState(null)
  useEffect(() => {
    if (!max) return undefined
    const esc = (e) => { if (e.key === 'Escape' && !e.defaultPrevented) setMax(null) }
    addEventListener('keydown', esc)
    return () => removeEventListener('keydown', esc)
  }, [max])
  const [cols, setColsRaw] = useState(loadCols)
  const setCols = (c) => { setColsRaw(c); saveCols(c) }

  const own = { ...ctx, driving, stop, live, frame, setFrame, here, goto, file: tabs.active, line: cursor?.file === tabs.active ? cursor?.line : 0, openFiles: tabs.open, cursor, setCursor, mk, run, busy, askLine }
  const driver = (state?.viewers || []).find((v) => v.id === state?.driver)
  return (
    <div className="flex h-full min-h-[460px] flex-col gap-2">
      <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
        {!driving && attached ? <span role="status"><span className="font-medium text-fg">{driver?.name || 'Somebody else'} is driving.</span> You see everything and change nothing. <button type="button" className={link} onClick={() => send('take')}>Take over</button></span>
          : ctx.target && ctx.target.level !== 'step' ? <span>The operator runs its release build: its source can be read, not stepped. Markers set here wait until it is debuggable. {ctx.target.canMake && <button type="button" className={link} onClick={() => ctx.openMake?.()}>Make debuggable…</button>}</span>
          : !attached ? <span>Not attached: the source can be read and markers set. <button type="button" className={link} disabled={status === 'attaching'} onClick={() => (ctx.attached ? ctx.attached(() => call('level', { level: 'step' })) : send('attach'))}>{status === 'attaching' ? 'Attaching…' : 'Attach and step'}</button></span>
            : wanted ? <span role="status">Stop {wanted} is over: its stack and values are as they were saved.</span>
              : ctx.level === 'trace' ? <span>Tracing: stops are armed in Step only. <button type="button" className={link} onClick={() => send('level', { level: 'step' })}>Go to Step</button></span> : null}
        <span className="ml-auto flex items-center gap-2">
          <span role="group" aria-label="Column widths" className="flex rounded-lg border p-0.5">
            {PRESETS.map((p) => <button key={p.id} type="button" aria-pressed={presetOf(cols) === p.id} title={p.what} onClick={() => setCols(p.cols)} className={`rounded-md px-2 py-0.5 text-[11px] ${presetOf(cols) === p.id ? 'bg-primary/15 font-medium text-primary' : 'text-muted hover:text-fg'}`}>{p.label}</button>)}
          </span>
          <button type="button" className={`${btn} h-6 border-transparent text-muted`} onClick={() => setKeysOpen(true)}><Icon.Key size={12} /> Keys</button>
        </span>
      </div>
      <PanelMaximize value={max} onChange={setMax}>
        <div className="relative grid min-h-0 flex-1 overflow-hidden" style={{ gridTemplateColumns: gridOf(cols), gridTemplateRows: 'minmax(0,1fr)' }}>
          <div className="flex min-h-0 min-w-0 flex-col gap-2">
            <div role="tablist" aria-label="Pass and source" className="flex shrink-0 flex-wrap gap-0.5">
              {LEFT.map(([id, label], i) => (
                <button key={id} type="button" role="tab" id={`opd-left-${id}`} aria-selected={left === id} aria-controls="opd-left" tabIndex={left === id ? 0 : -1} onClick={() => setLeft(id)}
                  onKeyDown={(e) => { const d = { ArrowRight: 1, ArrowLeft: -1 }[e.key]; if (d) { e.preventDefault(); const next = LEFT[(i + d + LEFT.length) % LEFT.length][0]; setLeft(next); document.getElementById(`opd-left-${next}`)?.focus() } }}
                  className={`flex-auto rounded-lg px-1 py-1 text-xs ${left === id ? 'bg-primary/15 font-medium text-primary' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>{label}</button>
              ))}
            </div>
            <div id="opd-left" role="tabpanel" aria-labelledby={`opd-left-${left}`} className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto">
              {left === 'pass' && <><PassCard ctx={own} /><MarkersPane ctx={own} /><SkipList ctx={own} /></>}
              {left === 'map' && <MapPanel ctx={own} controller={stop?.pass?.controller} />}
              {left === 'files' && <SourceTree ctx={own} file={tabs.active} />}
              {left === 'search' && <SearchPane ctx={own} focus={searchN} />}
              {left === 'outline' && <Outline ctx={own} file={tabs.active} line={own.line} />}
            </div>
          </div>
          <Divider name="Width of the left column" cols={cols} which={0} onChange={setCols} />
          <div className="flex min-h-0 min-w-0 flex-col gap-2">
            <SourcePane ctx={own} tabs={tabs} onTab={(p) => setTabs((t) => openTab(t, p))} onCloseTab={(p) => setTabs((t) => closeTab(t, p))} reveal={reveal} inline={inline} hits={hits} edit={edit} setEdit={setEdit} />
            <StopStrip ctx={own} />
          </div>
          <Divider name="Width of the source" cols={cols} which={1} onChange={setCols} />
          <div className="flex min-h-0 min-w-0 flex-col gap-2 overflow-y-auto">
            <StackPane ctx={own} className="max-h-[36%] min-h-[110px] shrink-0" />
            <ValuesPane ctx={own} frame={frame} stop={past || undefined} />
            <Watches ctx={own} frame={frame} stop={past || undefined} className="max-h-64 shrink-0" />
            <SincePane ctx={own} />
          </div>
        </div>
      </PanelMaximize>
      {keysOpen && <ShortcutSheet areas={['Operator debugger']} onClose={() => setKeysOpen(false)} />}
    </div>
  )
}

// Divider is the edge between two columns: dragged, or moved with the arrow keys. A double click puts
// the columns back.
export function Divider({ name, cols, which, onChange }) {
  const ref = useRef(null)
  const drag = useRef(null)
  const pct = which === 0 ? cols[0] : cols[0] + cols[1]
  const key = (e) => {
    const by = { ArrowLeft: -2, ArrowRight: 2, PageUp: -10, PageDown: 10, Home: -100, End: 100 }[e.key]
    if (!by || e.altKey || e.ctrlKey || e.metaKey) return
    e.preventDefault()
    onChange(moveDivider(cols, which, by))
  }
  return (
    <div ref={ref} role="separator" tabIndex={0} aria-orientation="vertical" aria-label={name} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(pct)} title="Drag, or use the arrow keys. Double click: back to Step" onKeyDown={key} onDoubleClick={() => onChange(PRESETS[1].cols)}
      onPointerDown={(e) => { if (e.button) return; e.preventDefault(); ref.current.focus(); ref.current.setPointerCapture(e.pointerId); drag.current = { x: e.clientX, cols, width: ref.current.parentElement.clientWidth - 20 } }}
      onPointerMove={(e) => { const d = drag.current; if (d) onChange(moveDivider(d.cols, which, ((e.clientX - d.x) / d.width) * 100)) }}
      onPointerUp={() => { drag.current = null }} onPointerCancel={() => { drag.current = null }}
      className="group flex cursor-col-resize touch-none items-center justify-center outline-none">
      <span aria-hidden="true" className="h-10 w-1 rounded-full bg-border transition-colors group-hover:bg-primary group-focus-visible:h-full group-focus-visible:bg-primary" />
    </div>
  )
}

const WRITES = new Set(['Create', 'Update', 'Patch', 'Delete', 'StatusUpdate', 'StatusPatch'])
const VERB = { StatusUpdate: 'Update status', StatusPatch: 'Patch status' }

// SincePane is what the operator read and wrote between the previous stop and this one.
export function SincePane({ ctx }) {
  const { stop } = ctx
  const calls = stop?.since || []
  const wrote = calls.filter((c) => c.group === 'api' && WRITES.has(c.verb) && !c.noop)
  if (!stop) return null
  const g = ctx.state?.groups || {}
  const none = !g.api && !g.db && !g.exec && !g.reads
  return (
    <Panel id="since" title="Since the last stop" className="max-h-48 shrink-0" bodyClass="overflow-auto px-3 py-2 text-xs"
      action={calls.length > 0 && <button type="button" className={link} onClick={() => ctx.setTab?.('effects')}>What was sent</button>}>
      {none && !calls.length ? <p className="text-muted">Its calls are not recorded. Switch on the Kubernetes API or the database calls under Map to see them here.</p> : (
        <>
          <ul className="space-y-0.5">
            {calls.map((c) => (
              <li key={c.id} className="flex min-w-0 items-baseline gap-1.5">
                <span className={`shrink-0 font-mono text-[11px] ${WRITES.has(c.verb) ? 'font-semibold text-fg' : 'text-muted'}`}>{c.group === 'db' ? 'SQL' : c.group === 'exec' ? 'Run' : VERB[c.verb] || c.verb}</span>
                {c.file ? <button type="button" onClick={() => ctx.goto({ file: c.file, line: c.line })} title={c.text || `${c.file}:${c.line}`} className="min-w-0 truncate text-left text-fg hover:underline">{callText(c)}</button> : <span className="min-w-0 truncate text-fg" title={c.text}>{callText(c)}</span>}
                {c.noop && <span className="shrink-0 text-muted">no change</span>}{c.err && <span className="shrink-0 text-danger" title={c.err}>failed</span>}
              </li>
            ))}
          </ul>
          {wrote.length === 0 && <p className="text-muted">{g.api ? 'Nothing was written to the cluster.' : 'Writes to the cluster are not recorded.'}</p>}
        </>
      )}
    </Panel>
  )
}
const callText = (c) => (c.group === 'api' ? !c.name && c.ns ? `${c.kind || ''} in ${c.ns}`.trim() : [c.kind, [c.ns, c.name].filter(Boolean).join('/')].filter(Boolean).join(' ') : [c.host, c.text].filter(Boolean).join(': '))
