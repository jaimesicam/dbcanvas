import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button, pageTab, pageTabs } from '../../components/ui.jsx'
import { AuthContext } from '../../auth/AuthProvider.jsx'
import { useHandoff } from '../../lib/handoff.js'
import { debugPlan } from '../../lib/k8sHandoff.js'
import { opdApi, opdTargets } from '../../lib/opdApi.js'
import { OPD_HELP } from '../../lib/opdHelp.js'
import { OPD_PATH, TABS, decodeOpdLink, encodeOpdLink, passThatWrote, readTarget } from '../../lib/opdLink.js'
import { LEVELS, clock, costText, drivingOf, operatorName, targetName } from '../../lib/opdShell.js'
import { setPageCommands } from '../../lib/pageCommands.js'
import { fmtDateTime, fmtShort, fmtTime, useTimeZone } from '../../lib/time.js'
import { usePageVisible } from '../../lib/usePolling.jsx'
import { useLiveRefresh } from '../../lib/useRefresh.jsx'
import Arrival from './Arrival.jsx'
import Banner from './Banner.jsx'
import ByHandTab from './ByHandTab.jsx'
import DoMenu from './DoMenu.jsx'
import EffectsTab from './EffectsTab.jsx'
import Empty, { newStack } from './Empty.jsx'
import FromLog from './FromLog.jsx'
import GoroutinesTab from './GoroutinesTab.jsx'
import { LevelSwitch, NARROW, Status, TargetPicker, Viewers } from './Header.jsx'
import KeptPanel from './KeptPanel.jsx'
import LogPane from './LogPane.jsx'
import MakeDebuggable from './MakeDebuggable.jsx'
import Notices, { useNotices } from './Notices.jsx'
import OutMenu from './OutMenu.jsx'
import PassView from './PassView.jsx'
import PassesTab from './PassesTab.jsx'
import QuickOpen from './QuickOpen.jsx'
import RecipesTab from './RecipesTab.jsx'
import SessionMenu from './SessionMenu.jsx'
import Sheet from './Sheet.jsx'
import StepTab from './StepTab.jsx'
import useSession from './useSession.js'

// Shell: the Operator debugger's frame. It holds which operator, level, tab and place are on
// screen, and hands every part one object, ctx:
//
//   src, target, targets, setTarget(src), reloadTargets()
//   api        lib/opdApi.js bound to src
//   session    useSession's whole answer (conn, on(type, fn), reload, …)
//   state      the server's state, null until it came. level, driving: from it
//   call(cmd, args) → promise, rejects.  send(cmd, args): the same for a button, a refusal is told
//   attached(fn, level)   attaches when it has to, at that level, then runs fn. Without a level it is the
//              gentlest, trace: fn asks for step itself. attached() alone attaches at step
//   log, oplog, passes, tiles, errors, loops, controllers, loading, error
//   tab, setTab(id)      passes | step | goroutines | effects | recipes | byhand
//   pass, openPass(id)   the id of the pass that is open, '' for the list. closePass()
//   stopN, openStop(n)   the stop looked at, 0 for the one now
//   snapshotId, openSnapshot(id)
//   place, goto({ file, line, func, frame })   where the source stands; n counts, so the same place twice moves too
//   setPlace({ file, line, frame })   what Step shows now, for the address. Moves nothing
//   openFind(mode)       QuickOpen: 'file' | 'func' | 'text' | 'line'
//   openMake()           Make debuggable, or back to the release build when it is
//   openFromLog(line)    the code that wrote a line of an operator log
//   addCommands(id, commands, run) → remove   rows for ⌘K while the page is on screen
//   notify(text, tone, { label, run })   tone: info | ok | warn | danger
//   fmt        { time, dateTime, short, clock(ms), cost(µs) }
//
// What each mounted part gets: a tab { ctx }; PassView { ctx, id }; DoMenu { ctx }; KeptPanel,
// QuickOpen { ctx, mode, onClose }, FromLog { ctx, line, onClose }; MakeDebuggable { ctx, target,
// onDone, onClose }; OpLog in the log pane { ctx, embedded }.

const PARTS = { passes: PassesTab, step: StepTab, goroutines: GoroutinesTab, effects: EffectsTab, recipes: RecipesTab, byhand: ByHandTab }
const linkNow = () => (typeof location === 'undefined' ? null : decodeOpdLink(location.hash))
const fmt = { time: fmtTime, dateTime: fmtDateTime, short: fmtShort, clock, cost: costText }
const NOWHERE = { file: '', line: 0, func: '', frame: 0, n: 0 }
const nameOf = (u) => `${u?.firstName || ''} ${u?.lastName || ''}`.trim() || u?.username || u?.email || ''

export default function Shell() {
  useTimeZone()
  const visible = usePageVisible()
  const me = nameOf(useContext(AuthContext)?.user)
  const [link] = useState(linkNow)
  const [targets, setTargets] = useState(null)
  const [listErr, setListErr] = useState('')
  const [src, setSrcRaw] = useState(link?.src || '')
  const [tab, setTabRaw] = useState(link?.tab || 'passes')
  const [pass, setPass] = useState(link?.pass || '')
  const [stopN, setStopN] = useState(link?.at ? 0 : link?.stop || 0)
  const [stopAt, setStopAt] = useState(link?.stop && link.at ? { n: link.stop, at: link.at } : null) // a stop of a certain time, until it is found
  const [snapshotId, setSnapshotId] = useState(link?.snapshot || '')
  const [place, setPlaceRaw] = useState(link?.file ? { ...NOWHERE, file: link.file, line: link.line || 0, frame: link.frame || 0, n: 1 } : { ...NOWHERE, frame: link?.frame || 0 })
  const [about, setAbout] = useState(null)
  const [sheet, setSheet] = useState(link?.log ? { type: 'fromlog', line: link.log } : null) // fromlog | find | kept | make
  const [busy, setBusy] = useState('')
  const [notices, notify, dropNotice] = useNotices()
  const [full, setFull] = useState(false)
  const root = useRef(null)
  // The page fades in with a transform, and that would hold a fixed box inside the page.
  useLayoutEffect(() => { if (full) { const p = root.current?.closest('.animate-fade-in'); if (p) p.style.animation = 'none' } }, [full])

  // ---- the operator
  const target = useMemo(() => (targets || []).find((t) => t.src === src) || null, [targets, src])
  const loadTargets = useCallback(() => opdTargets().then((t) => { setTargets(t); setListErr('') }).catch((e) => { setListErr(e.message); setTargets((t) => t || []) }), [])
  useEffect(() => { loadTargets() }, [loadTargets])
  const srcRef = useRef(src)
  srcRef.current = src
  // Another operator is another session: what was open belongs to the one that was left.
  const moveTo = useCallback((next) => {
    if (!next || next === srcRef.current) return
    srcRef.current = next
    setPass(''); setStopN(0); setSnapshotId(''); setPlaceRaw(NOWHERE); setAbout(null)
    setSrcRaw(next)
  }, [])
  const setTarget = useCallback((next) => { setSheet(null); moveTo(next) }, [moveTo])
  // With nothing asked for, it opens on one that can be stepped; the others wait to be picked. A log
  // line brings the kind of its operator: any running one of that kind has the source.
  const [kind, setKind] = useState('')
  useEffect(() => {
    if (!targets?.length) return
    const step = targets.find((t) => t.level === 'step')
    if (kind) {
      setKind('')
      const now = targets.find((t) => t.src === srcRef.current)
      const same = now?.operator === kind ? now : targets.find((t) => t.operator === kind && t.level === 'step') || targets.find((t) => t.operator === kind)
      const to = same || now || step
      if (!same && kind !== 'any') notify('No operator of that kind is running, so its source is not here. The line is looked for in the one on screen.', 'warn')
      if (to) moveTo(to.src)
    } else if (!srcRef.current && step) moveTo(step.src)
  }, [kind, src, targets, moveTo, notify])

  const session = useSession(target ? src : '', { name: me, onNotice: notify })
  const { state, call, send, on } = session
  const level = state?.level || 'watch'
  const driving = drivingOf(state)
  const api = useMemo(() => opdApi(src), [src])
  useLiveRefresh(() => { session.reload(); return loadTargets() })
  // A session that breaks off may have lost its cluster: the list knows.
  useEffect(() => { if (session.conn === 'reconnecting') loadTargets() }, [session.conn, session.retryAt, loadTargets])
  // The operator the address names is not there: its stack may be coming up again.
  const gone = !!src && !!targets && !target
  useEffect(() => {
    if (!visible || !gone) return undefined
    const t = setInterval(loadTargets, 10000)
    return () => clearInterval(t)
  }, [visible, gone, loadTargets])
  // Its debug build came or went by somebody else's hand: the session is told first.
  const can = state?.canStep
  useEffect(() => { if (target && can !== undefined && can !== (target.level === 'step')) loadTargets() }, [can]) // eslint-disable-line react-hooks/exhaustive-deps
  // It is being made or put back: the list says when that is done.
  useEffect(() => {
    if (!visible || !targets?.some((t) => t.making)) return undefined
    const t = setInterval(loadTargets, 5000)
    return () => clearInterval(t)
  }, [visible, targets, loadTargets])

  // ---- where the page stands
  const setTab = useCallback((t) => { if (PARTS[t]) setTabRaw(t) }, [])
  const openPass = useCallback((id) => { setPass(id || ''); setTabRaw('passes') }, [])
  const closePass = useCallback(() => setPass(''), [])
  const openStop = useCallback((n) => { setStopN(n || 0); setTabRaw('step') }, [])
  const openSnapshot = useCallback((id) => { setSnapshotId(id || ''); setTabRaw('goroutines') }, [])
  const goTo = useCallback((p) => { setPlaceRaw((was) => ({ ...NOWHERE, ...p, n: was.n + 1 })); setTabRaw('step') }, [])
  const setPlace = useCallback((p) => setPlaceRaw((was) => {
    const next = { ...was, ...p, n: was.n }
    return next.file === was.file && next.line === was.line && next.frame === was.frame && next.func === was.func ? was : next
  }), [])
  const openFind = useCallback((mode = 'file') => setSheet({ type: 'find', mode }), [])
  // The sheet keeps what it was opened for: once the operator is made debuggable the list says so,
  // and the way back would take its place.
  const openMake = useCallback(() => setSheet({ type: 'make', back: target?.level === 'step' }), [target?.level])
  const openFromLog = useCallback((line = '') => setSheet({ type: 'fromlog', line }), [])

  // ---- commands of the head
  const stateRef = useRef(state)
  stateRef.current = state
  const attached = useCallback(async (fn, at = fn ? 'trace' : 'step') => {
    setBusy('attach')
    try {
      const st = stateRef.current?.status
      if (st !== 'running' && st !== 'stopped') await call('attach', { level: at })
      return await fn?.()
    } catch (e) { notify(e.message, 'danger'); return undefined } finally { setBusy('') }
  }, [call, notify])
  const setLevel = useCallback(async (l) => {
    if (l === 'watch') await send('level', { level: l })
    else await attached(() => call('level', { level: l }), l)
    if (l === 'step') setTabRaw('step')
  }, [attached, call, send])
  const wantSnapshot = useRef(false)
  const takeSnapshot = useCallback(async () => {
    wantSnapshot.current = true
    setBusy('snapshot')
    // From Watch the server attaches for the moment it takes, and leaves again.
    const r = await send('snapshot')
    setBusy('')
    if (r === undefined) wantSnapshot.current = false
    else if (r?.id && wantSnapshot.current) { wantSnapshot.current = false; openSnapshot(r.id) }
  }, [send, openSnapshot])
  const drivingRef = useRef(driving)
  drivingRef.current = driving
  const tabRef = useRef(tab)
  tabRef.current = tab
  useEffect(() => on('snapshot', (m) => {
    if (wantSnapshot.current) { wantSnapshot.current = false; openSnapshot(m.id); return }
    if (tabRef.current !== 'goroutines') notify(`A snapshot was taken. ${m.verdict || ''}`.trim(), 'info', { label: 'Show it', run: () => openSnapshot(m.id) })
  }), [on, openSnapshot, notify])
  // Whoever drives is taken to the stop; the others are told.
  useEffect(() => on('stop', (m) => {
    if (m.stop?.reason === 'snapshot' || m.stop?.until) return
    setStopN(0)
    if (tabRef.current === 'step') return
    if (drivingRef.current) setTabRaw('step')
    else notify('The operator is stopped.', 'warn', { label: 'Show where', run: () => openStop(0) })
  }), [on, notify, openStop])

  const bannerDoes = useMemo(() => ({
    more: () => send('more', { seconds: 300 }), finish: () => send('finishPass', { stay: false }), continue: () => send('continue'),
    attach: () => attached(), retrace: () => send('level', { level: 'trace' }), make: openMake,
    budget: async () => { if (await send('budget', { pct: Math.min(50, (stateRef.current?.trace?.budgetPct || 2) * 2) })) send('level', { level: 'trace' }) },
  }), [send, attached, openMake])

  // ---- what other pages send
  useHandoff('dbcanvas.debugTarget', (raw) => {
    const h = readTarget(raw)
    if (!h) return
    if (h.src) setTarget(h.src)
    if (h.log) { setSheet({ type: 'fromlog', line: h.log }); if (!h.src) setKind(h.operator || 'any') }
    if (h.file) goTo({ file: h.file, line: h.line })
    if (h.object) setAbout({ ...h, looking: h.at > 0 })
  })
  useEffect(() => {
    if (!about?.looking || !target || about.src !== src) return undefined
    let over = false
    api.passes({ all: true, before: about.at + 60000, n: 200 }).then((r) => r?.passes || [], () => []).then((list) => {
      if (over) return
      const found = passThatWrote(list, about.object, about.at)
      setAbout((a) => (a ? { ...a, looking: false, found } : a))
      if (found && found.how !== 'near') openPass(found.pass.id)
    })
    return () => { over = true }
  }, [about?.looking, about?.at, target, src]) // eslint-disable-line react-hooks/exhaustive-deps
  const plan = useMemo(() => (about ? planFor(about.object, target?.controllers) : null), [about, target])
  const planSet = !!plan && (state?.markers || []).some((m) => m.func === plan.preset.func && m.kind !== 'trace')
  const stopThere = () => attached(async () => {
    if (stateRef.current?.level !== 'step') await call('level', { level: 'step' })
    await call('markers', { set: [{ kind: 'stop', func: plan.preset.func, label: plan.preset.label }] })
  })

  // ---- the address
  // This session's stop when it is that one; the kept one, as it was read then, otherwise.
  useEffect(() => {
    if (!stopAt || !state) return
    setStopAt(null)
    if ((state.stops || []).some((s) => s.n === stopAt.n && s.at === stopAt.at)) setStopN(stopAt.n)
    else setSheet({ type: 'kept', open: `stop:${stopAt.n}@${stopAt.at}` })
  }, [stopAt, state])
  const address = encodeOpdLink({ src, tab, pass: tab === 'passes' ? pass : '', stop: tab === 'step' ? stopN : 0, at: (state?.stops || []).find((s) => s.n === stopN)?.at, snapshot: tab === 'goroutines' ? snapshotId : '',
    ...(tab === 'step' ? { frame: place.frame, file: place.file, line: place.line } : {}) })
  const wrote = useRef('')
  useEffect(() => {
    if (!visible || !src || typeof location === 'undefined') return undefined
    // After the application, which writes the page's bare address on arrival (App.jsx).
    const t = setTimeout(() => {
      if (!decodeOpdLink(location.hash) || location.hash === address) return
      wrote.current = address
      history.replaceState(null, '', address)
    }, 60)
    return () => clearTimeout(t)
  }, [visible, address, src])
  useEffect(() => {
    const onHash = () => {
      if (location.hash === wrote.current || !location.hash.includes('?')) return
      const l = linkNow()
      if (!l) return
      if (l.src) setTarget(l.src)
      if (l.tab) setTabRaw(l.tab)
      setPass(l.pass || ''); setStopN(l.at ? 0 : l.stop || 0); setStopAt(l.stop && l.at ? { n: l.stop, at: l.at } : null); setSnapshotId(l.snapshot || '')
      if (l.file || l.frame) setPlaceRaw((p) => ({ ...NOWHERE, file: l.file || '', line: l.line || 0, frame: l.frame || 0, n: p.n + 1 }))
      if (l.log) setSheet({ type: 'fromlog', line: l.log })
    }
    addEventListener('hashchange', onHash)
    return () => removeEventListener('hashchange', onHash)
  }, [setTarget])
  const copyLink = async () => {
    try { await navigator.clipboard.writeText(`${location.origin}${location.pathname}${address}`); notify('The link is copied. It opens this same place.', 'ok') } catch { notify('The browser did not allow copying. The address bar has the link.', 'warn') }
  }

  // ---- ⌘K
  const extra = useRef(new Map())
  const [commandsN, setCommandsN] = useState(0)
  const addCommands = useCallback((id, commands, run) => {
    extra.current.set(id, { commands, run })
    setCommandsN((n) => n + 1)
    return () => { extra.current.delete(id); setCommandsN((n) => n + 1) }
  }, [])
  const canStep = target?.level === 'step'
  const status = state?.status || ''
  const runs = useRef({})
  runs.current = {
    full: () => setFull((v) => !v),
    link: copyLink, snapshot: takeSnapshot, fromlog: () => openFromLog(), kept: () => setSheet({ type: 'kept' }), continue: bannerDoes.continue, more: bannerDoes.more, finish: bannerDoes.finish,
    pause: () => attached(() => call('pause')), attach: () => attached(), detach: () => send('detach'), take: () => send('take'), make: bannerDoes.make,
    ...Object.fromEntries(LEVELS.map((l) => [`level-${l.id}`, () => setLevel(l.id)])), ...Object.fromEntries(TABS.map(([id]) => [`tab-${id}`, () => setTab(id)])),
  }
  useEffect(() => {
    if (!visible || !target) { setPageCommands(OPD_PATH, []); return undefined }
    const own = shellCommands({ level, tab, canStep, canMake: target.canMake, status, driving, pass: !!state?.stop?.pass })
    const more = [...extra.current.entries()].flatMap(([id, x]) => x.commands.map((c) => ({ ...c, id: `${id}.${c.id}` })))
    setPageCommands(OPD_PATH, [...more, ...own], (id) => {
      if (runs.current[id]) { runs.current[id](); return }
      const i = id.indexOf('.')
      extra.current.get(id.slice(0, i))?.run(id.slice(i + 1))
    })
    return () => setPageCommands(OPD_PATH, [])
  }, [visible, target, level, tab, canStep, status, driving, !!state?.stop?.pass, commandsN]) // eslint-disable-line react-hooks/exhaustive-deps

  const ctx = {
    src, target, targets: targets || [], setTarget, reloadTargets: loadTargets, api, session, state, level, driving, call, send, attached,
    log: session.log, oplog: session.oplog, passes: session.passes, tiles: session.tiles, errors: session.errors, loops: session.loops, controllers: session.controllers, loading: session.loading, error: session.error,
    tab, setTab, pass, openPass, closePass, stopN, openStop, snapshotId, openSnapshot, takeSnapshot, place, file: place.file, goto: goTo, setPlace, openFind, openFromLog, openMake, addCommands, copyLink, notify, fmt, visible,
  }

  // ---- drawing
  if (targets === null) return <p role="status" className="p-2 text-sm text-muted">Looking for operators…</p>
  const closeSheet = () => setSheet(null)
  // The two that find code are dialogs of their own.
  const sheets = sheet && (sheet.type === 'fromlog' ? <FromLog ctx={ctx} line={sheet.line} onClose={closeSheet} /> : sheet.type === 'find' ? <QuickOpen ctx={ctx} mode={sheet.mode} onClose={closeSheet} /> : (
    <Sheet title={{ kept: 'Kept passes, stops and snapshots', make: sheet.back ? 'Back to the release build' : 'Make debuggable' }[sheet.type]} onClose={closeSheet}>
      {sheet.type === 'kept' && <KeptPanel ctx={ctx} open={sheet.open} onClose={closeSheet} />}
      {sheet.type === 'make' && <MakeDebuggable ctx={ctx} target={target} onClose={closeSheet} onDone={loadTargets} />}
    </Sheet>
  ))
  if (!target) {
    return (
      <div className="flex h-full min-h-0 flex-col gap-3">
        {src && targets.length > 0 && <div className="flex flex-wrap items-center gap-3"><TargetPicker targets={targets} value="" onChange={setTarget} onNew={newStack} /><p role="status" className="text-xs text-muted">The operator this address names is not running now. It opens here when it is, or pick another one.</p></div>}
        {sheet?.type === 'fromlog' && <p role="status" className="shrink-0 rounded-xl border bg-surface px-3 py-2 text-xs text-muted">To find the code of a log line, the source of a running operator is read. Start or pick one below{sheet.line ? <>; the line is kept: <span className="font-mono text-fg">{sheet.line.slice(0, 200)}</span></> : ''}.</p>}
        <Empty ctx={ctx} targets={targets} error={listErr} onWatch={setTarget} onReload={loadTargets} />
        <Notices list={notices} onDrop={dropNotice} />
      </div>
    )
  }
  const Part = PARTS[tab]
  const steppedByOther = status === 'stopped' && !driving
  return (
    <div ref={root} className={full ? 'fixed inset-0 z-50 flex min-w-0 flex-col gap-2.5 bg-bg p-3' : 'flex h-full min-h-[33rem] min-w-0 flex-col gap-2.5'}>
      {/* One line where there is room for one: what the status adds is cut short first. */}
      <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-2 min-[1180px]:flex-nowrap">
        <TargetPicker targets={targets} value={src} onChange={setTarget} onNew={newStack} />
        <LevelSwitch level={level} target={target} busy={busy === 'attach'} disabled={driving ? '' : 'Somebody else drives. Take over to change the level.'} onChange={setLevel} />
        <Status state={state} conn={session.conn} />
        <Viewers state={state} onTake={() => send('take')} />
        <span className="ml-auto flex flex-wrap items-center gap-2 min-[1180px]:shrink-0 min-[1180px]:flex-nowrap">
          <DoMenu ctx={ctx} />
          <Button size="sm" variant="outline" disabled={!canStep || steppedByOther || busy === 'snapshot'} onClick={takeSnapshot} title={OPD_HELP.take}
            why={!canStep ? 'A snapshot needs a debug build of the operator.' : steppedByOther ? 'Somebody else has it stopped.' : 'Taking one.'}><Icon.Record size={14} /> <span className={NARROW}>{busy === 'snapshot' ? 'Taking…' : 'Snapshot'}</span></Button>
          <OutMenu ctx={ctx} />
          <SessionMenu ctx={ctx} />
        </span>
      </div>
      <div role="tablist" aria-label="Operator debugger" className={`${pageTabs} shrink-0`}>
        {TABS.map(([id, label]) => (
          <button key={id} type="button" role="tab" id={`opd-tab-${id}`} aria-selected={tab === id} aria-controls="opd-panel" tabIndex={tab === id ? 0 : -1} className={pageTab(tab === id)}
            onClick={() => { if (id === 'passes' && tab === 'passes') closePass(); setTab(id) }} onKeyDown={walkTabs(id, setTab)}>
            {label}{id === 'step' && status === 'stopped' && <span className="ml-1 rounded bg-warning/15 px-1 text-[10px] text-warning">stopped</span>}
          </button>
        ))}
        <span className="ml-auto flex shrink-0 items-center gap-1 pb-1">
          <button type="button" className={quiet} onClick={() => openFromLog()} title="Paste a line of an operator log and open the code that wrote it"><Icon.Search size={13} /> From a log line</button>
          <button type="button" className={quiet} onClick={() => setSheet({ type: 'kept' })} title="Passes, stops and snapshots that were kept"><Icon.Pin size={13} /> Kept</button>
          <button type="button" className={quiet} onClick={copyLink} title="Copy a link to this place"><Icon.Link size={13} /> Link</button>
          <button type="button" className={quiet} aria-pressed={full} aria-label="Fill the window" onClick={() => setFull(!full)} title={full ? 'Back to its place in the page' : 'Fill the window with the debugger'}>{full ? <Icon.Minimize size={13} /> : <Icon.Maximize size={13} />}</button>
        </span>
      </div>
      <Banner state={state} target={target} level={level} driving={driving} on={bannerDoes} />
      {about && <Arrival about={about} target={target} plan={plan} set={planSet} canStep={canStep} busy={!!busy || !driving} onOpenPass={openPass} onStop={stopThere} onReconcile={() => send('reconcile')} onClose={() => setAbout(null)} />}
      <div id="opd-panel" role="tabpanel" aria-labelledby={`opd-tab-${tab}`} className={`relative min-w-0 flex-1 overflow-auto ${tab === 'step' ? 'min-h-[29rem]' : 'min-h-[14rem]'}`}>
        {tab === 'passes' && pass ? <PassView ctx={ctx} id={pass} /> : <Part ctx={ctx} />}
      </div>
      <LogPane ctx={ctx} />
      {sheets}
      <Notices list={notices} onDrop={dropNotice} />
    </div>
  )
}

const quiet = 'inline-flex items-center gap-1 whitespace-nowrap rounded-lg px-2 py-1 text-xs text-muted hover:bg-surface2 hover:text-fg'

// The arrow keys walk the tabs, as in any tab list.
const walkTabs = (id, setTab) => (e) => {
  const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key]
  if (!step) return
  e.preventDefault()
  const i = TABS.findIndex(([x]) => x === id)
  const next = TABS[(i + step + TABS.length) % TABS.length][0]
  setTab(next)
  document.getElementById(`opd-tab-${next}`)?.focus()
}

// planFor is the place in the operator's code that handles an object, from its reconcile map.
export function planFor(object, controllers) {
  const presets = []
  for (const c of controllers || []) {
    if (c.reconcile) presets.push({ label: c.main ? 'Reconcile' : `${c.label} Reconcile`, func: c.reconcile, hint: `every pass over a ${c.kind}`, kind: c.kind })
    for (const s of c.steps || []) if (s.func && !s.why) presets.push({ label: s.func.split('.').pop(), func: s.func, hint: s.hint || s.name })
  }
  const own = presets.find((p) => p.kind === object?.kind)
  const plan = own ? { preset: own } : debugPlan(object, { presets })
  return plan.preset ? plan : null
}

// shellCommands is what ⌘K offers of the head: only what can be done now.
export function shellCommands({ level = 'watch', tab = '', canStep = false, canMake = false, status = '', driving = true, pass = false } = {}) {
  const on = status === 'running' || status === 'stopped'
  const does = (id) => LEVELS.find((l) => l.id === id).short
  return [
    driving && status === 'stopped' && { id: 'continue', label: 'Debugger: continue', icon: 'Play', hint: 'F8', find: 'run resume go' },
    driving && status === 'stopped' && pass && { id: 'finish', label: 'Debugger: finish this pass, then run', icon: 'StepOut', find: 'reconcile return leave' },
    driving && status === 'stopped' && { id: 'more', label: 'Debugger: five minutes more', icon: 'Timeline', find: 'idle wait countdown' },
    driving && status === 'running' && { id: 'pause', label: 'Debugger: pause the operator', icon: 'Pause', find: 'halt stop break' },
    !driving && { id: 'take', label: 'Debugger: take over', icon: 'Users', find: 'drive control' },
    ...LEVELS.filter((l) => l.id !== level && driving && (canStep || l.id === 'watch')).map((l) => ({ id: `level-${l.id}`, label: `Debugger: ${l.label.toLowerCase()} the operator`, icon: l.id === 'watch' ? 'Eye' : l.id === 'trace' ? 'Pulse' : 'Bug', hint: does(l.id), find: 'level mode' })),
    canStep && (driving || status !== 'stopped') && { id: 'snapshot', label: 'Debugger: take a snapshot', icon: 'Record', hint: 'where is it stuck', find: 'goroutines stacks hang' },
    ...TABS.filter(([id]) => id !== tab).map(([id, label]) => ({ id: `tab-${id}`, label: `Debugger: ${label}`, icon: 'Arrow', find: 'tab open go' })),
    { id: 'fromlog', label: 'Debugger: find the code of a log line', icon: 'Search', find: 'paste message source' },
    { id: 'kept', label: 'Debugger: kept passes, stops and snapshots', icon: 'Pin', find: 'saved history' },
    { id: 'full', label: 'Debugger: fill the window, or go back', icon: 'Maximize', find: 'full screen maximize' },
    { id: 'link', label: 'Debugger: copy a link to this place', icon: 'Link', find: 'share address url' },
    canMake && !canStep && { id: 'make', label: 'Debugger: make this operator debuggable', icon: 'Bug', find: 'delve build' },
    canStep && driving && { id: 'make', label: 'Debugger: back to the release build', icon: 'Package', find: 'undo undebug remove delve' },
    canStep && driving && (on ? { id: 'detach', label: 'Debugger: detach', icon: 'Close', find: 'leave disconnect' } : { id: 'attach', label: 'Debugger: attach', icon: 'Link', find: 'connect delve' }),
  ].filter(Boolean)
}
