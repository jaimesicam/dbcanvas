import { Fragment, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../components/Icons.jsx'
import { Button, Badge, Card, inputCls } from '../components/ui.jsx'
import { Panel, PanelMaximize, EventLog } from '../components/DebugPanel.jsx'
import {
  gdbApi, gdbNodeApi, nodeCoresApi, collectedCore, clientForCore, analysisClientProps, GDB_PRODUCT_LABEL, openGDBSession, GDB_STATUS_TONE, GDB_STATUS_TEXT,
  gdbTargetKey, shortFunc, libraryOf, sourceOf, isSystemFrame, formatBytes,
  canExpand, valueSummary, groupThreadStacks, threadStacksAsText,
  isIdleSession, LOG_PRIO, wsrepTone, formatStarted, lsnGap,
  accountOf, crashTimeRef, formatAge, serverVerdict, threadWaitInfo,
} from '../lib/gdbApi.js'
import { useHandoff, sendHandoff } from '../lib/handoff.js'
import { useDialog } from '../components/Dialog.jsx'
import { usePolling } from '../lib/usePolling.jsx'
import { TargetPicker, nodeTarget } from '../components/TargetPicker.jsx'
import { useLiveRefresh } from '../lib/useRefresh.jsx'
import { Time } from '../lib/time.js'
import { coreApi, coreKey } from '../lib/coreApi.js'
import { lwpThreads, VIEWS } from '../lib/coreModel.js'
import { CoresHome } from '../components/coredump/Open.jsx'
import { CoreWorkspace } from '../components/coredump/CoreViews.jsx'
import { OpenInExplorer } from '../components/dbx/OpenInExplorer.jsx'
import { ByHandStandalone } from '../components/coredump/ByHand.jsx'

// Core Dump Analyzer — read a mysqld core dump from another server, here.
//
// The workflow this replaces is one command and a wall of text:
//
//   gdb -ex "set solib-search-path <libs>" -ex "set sysroot <libs>" \
//       -ex "thread apply all bt" /usr/sbin/mysqld <core>
//
// Everything that command does, DBCanvas has already arranged: the core and the crashed host's
// libraries are mounted on a Linux Client node, the matching debug symbols are installed, and the
// node is one exec away. What it cannot do is the reading — sixty threads and four hundred frames
// scroll past in one go, with no way to ask a frame what it was holding.
//
// So the layout is the one a stack actually wants: which core (and *is it the right one*) and
// which thread on the left, that thread's frames in the middle, the selected frame's arguments and
// locals on the right. Three things here do not exist in the command line at all:
//
//   - **The verdict.** gdb prints a backtrace whether or not the libraries match the process and
//     whether or not the binary is the build that crashed. Both produce fiction that looks exactly
//     like fact. The core list carries the build-id comparison and the list of mapped objects that
//     could not be found, before any stack is on screen to be believed.
//   - **The summary.** The top frame is almost never the bug — a stack overflow surfaces inside
//     _int_malloc, an assertion inside abort. The banner names the first frame below the C library
//     and any recursion it found, which for the crash class people bring cores for *is* the answer.
//   - **Collapsed recursion.** Four hundred identical frames render as one row with a count. The
//     top and the bottom of a recursion are the interesting parts and both are otherwise offscreen.

// FRAME_WINDOW mirrors gdbFrameWindow in gdbsess.go — how many frames one request brings back.
const FRAME_WINDOW = 200

// FULL_WINDOW mirrors gdbFullVarsMax in gdbsess.go — how many frames `bt full` reads locals for.
// Locals are a round trip per frame and gdb is not fast at them, so the rest of the stack says it
// was not read rather than waiting for something that is not coming.
const FULL_WINDOW = 40

// FOLD_MIN is how many consecutive library/system frames it takes to be worth collapsing into a
// band — the libc/libstdc++ scaffolding a reader scrolls past to reach the frames that are theirs.
// Two, because the common shapes are two frames: every idle worker tops out in
// `__futex_abstimed_wait_common` + `pthread_cond_wait` before its own wait-wrapper, and every
// thread bottoms out in `start_thread` + `clone3` — folding both makes the own frames the headline.
// A lone system frame between two own frames (a run of one) is left inline; a band of one is silly.
const FOLD_MIN = 2

export default function CoreDumpAnalyzer() {
  const [targets, setTargets] = useState(null)
  const [key, setKey] = useState('')
  const [err, setErr] = useState('')

  const [state, setState] = useState(null)
  const [log, setLog] = useState([])
  const [cores, setCores] = useState([])
  const [frames, setFrames] = useState([])
  const [more, setMore] = useState(false)
  const [frameIdx, setFrameIdx] = useState(0)
  const [vars, setVars] = useState([])
  const [source, setSource] = useState(null)   // { lines, from, line, file, path, truncated } | { error }
  const [stackMode, setStackMode] = useState('thread') // 'thread' | 'all'
  const [stacks, setStacks] = useState(null)   // every thread's stack — `thread apply all bt`
  const [locals, setLocals] = useState(false)  // the `full` in `bt full`
  const [frameVars, setFrameVars] = useState({}) // frame level -> that frame's arguments and locals
  const [watch, setWatch] = useState('')
  const [watches, setWatches] = useState([])
  const [cmd, setCmd] = useState('')
  const [output, setOutput] = useState('')
  const [busy, setBusy] = useState('')
  const [maxPanel, setMaxPanel] = useState(null)
  // The open core's tab: overview | waits | sessions | locks | engine | cluster | server | stack | byhand.
  // The readers' views come from the readers API (components/coredump); Stack is the gdb session
  // below, unchanged; Server also keeps today's one-pass server state.
  const [view, setView] = useState('overview')
  // The cores list (GET /api/gdb/cores), a core picked from it, and whether the cores are shown
  // rather than the open core ("Back to cores"), or the By hand registry before any core.
  const capi = useMemo(() => coreApi(), [])
  const [home, setHome] = useState(null)
  const [homeErr, setHomeErr] = useState('')
  const [picked, setPicked] = useState(null)
  const [showHome, setShowHome] = useState(true)
  const [homeByHand, setHomeByHand] = useState(false)
  const [serverState, setServerState] = useState(null) // the server's own view, read from the core
  const [serverErr, setServerErr] = useState('')
  const [serverBusy, setServerBusy] = useState(false) // the one-pass read is in flight (its own flag,
  // not the shared `busy` — the stack panes' effects run while this view is open and their finally
  // would clear `busy` out from under the reading message)

  const sessionRef = useRef(null)
  const target = useMemo(
    () => (targets || []).find((t) => gdbTargetKey(t) === key) || null, [targets, key])
  // Keyed on the ids rather than the object, so a Refresh — a new targets list, the
  // same node in it — does not look like a new target and empty the core list.
  const api = useMemo(
    () => (target ? gdbNodeApi(target.stackId, target.nodeId) : null),
    [target?.stackId, target?.nodeId]) // eslint-disable-line react-hooks/exhaustive-deps

  // ---- targets ---------------------------------------------------------------

  const loadTargets = () => gdbApi.targets()
    .then(setTargets)
    .catch((e) => { setTargets([]); setErr(e.message) })
  useEffect(() => { loadTargets() }, [])

  // The node panel's "Open analyzer" button leaves the node it wants here, because
  // a hash route carries no parameters. Held as state rather than consumed inside
  // the fetch above: arriving at a tab that is already open re-runs neither the
  // fetch nor a mount effect.
  const [want, setWant] = useState('')
  const appliedWant = useRef(null)
  useHandoff('dbcanvas.gdbTarget', setWant)
  // A core to open by its id (<stackId>~<nodeId>~<core>): a Query Runner run's take links here.
  const openCoreById = (id) => {
    const [st, nid, ...rest] = String(id || '').split('~')
    if (!st || !nid || !rest.length) return
    setWant(`${st}/${nid}`)
    setPicked({ id, name: rest.join('~') }); setShowHome(false); setView('overview')
  }
  useHandoff('dbcanvas.openCore', openCoreById)
  // A database in a Kubernetes pod to take a core of (pages/k8s/HandOffs.jsx).
  const [podCore, setPodCore] = useState(null)
  useHandoff('dbcanvas.corePod', (raw) => {
    try { setPodCore(JSON.parse(raw)) } catch { return }
    setShowHome(true)
  })
  // An investigation's item sent from this page: its core, at the view it came from, and the
  // reader, section or wait root it holds (coreFocus → CoreWorkspace). An old link names the
  // view alone and opens just that.
  const [coreFocus, setCoreFocus] = useState(null)
  useHandoff('dbcanvas.openCoreAt', (raw) => {
    let o
    try { o = JSON.parse(raw) } catch { return /* not ours */ }
    if (!o?.core) return
    openCoreById(o.core)
    if (o.view) setView(VIEWS.some((v) => v.id === o.view) ? o.view : 'overview')
    setCoreFocus(o.reader || o.root ? { core: o.core, reader: o.reader || '', section: o.section, root: o.root || '', n: Date.now() } : null)
  })
  useEffect(() => {
    // targets is null until the fetch above lands, so this must not assume an array.
    // An effect that throws is caught by nothing: React unmounts the root and the
    // page goes blank, with the console the only clue. That is exactly what shipped
    // here and in the Operator Debugger when the selection moved out of the
    // fetch's .then() and into an effect of its own — see smoke/browser.jsx, which
    // mounts these pages in a real browser to catch it.
    //
    // A handoff is applied once; after that a new list (a Refresh) keeps the
    // selected node, and only snaps when that node has gone.
    if (!targets?.length) return
    const byKey = (k) => targets.find((t) => gdbTargetKey(t) === k)
    if (want !== appliedWant.current && byKey(want)) {
      appliedWant.current = want
      setKey(want)
      return
    }
    if (!byKey(key)) setKey(gdbTargetKey(byKey(want) || targets[0] || {}))
  }, [targets, want]) // eslint-disable-line react-hooks/exhaustive-deps

  // ---- the session -----------------------------------------------------------

  useEffect(() => {
    let live = true
    let timer = null

    function connect() {
      if (!live || !target) return
      const s = openGDBSession(target.stackId, target.nodeId, {
        state: (st) => { if (live) setState(st) },
        log: (line) => { if (live) setLog((prev) => [...prev.slice(-199), line]) },
        close: () => {
          if (!live) return
          setState((prev) => (prev ? { ...prev, status: 'idle' } : prev))
          timer = setTimeout(connect, 1500)
        },
      })
      sessionRef.current = s
    }

    sessionRef.current?.close()
    sessionRef.current = null
    setState(null); setLog([]); setFrames([]); setVars([]); setWatches([]); setOutput(''); setSource(null)
    setStacks(null); setFrameVars({}); setServerState(null); setServerErr('')
    if (!target) return undefined
    connect()

    return () => {
      live = false
      if (timer) clearTimeout(timer)
      sessionRef.current?.close()
      sessionRef.current = null
    }
  }, [target?.stackId, target?.nodeId]) // eslint-disable-line react-hooks/exhaustive-deps

  // ---- the core listing ------------------------------------------------------

  const loadCores = () => api?.cores()
    .then((r) => setCores(r.cores || []))
    .catch((e) => setErr(`Could not read ${target?.coreDir || 'the core directory'}: ${e.message}`))
  useEffect(() => {
    if (!api) return
    setCores([])
    loadCores()
  }, [api]) // eslint-disable-line react-hooks/exhaustive-deps
  // A client can be listed while its packages are still being installed: read its cores again when
  // its server binary is known or has changed, and when a core of it gets another state (ready).
  const clientStates = coreStatesOn(home?.cores, target)
  useEffect(() => { if (target?.binary) loadCores() }, [target?.binary, target?.buildId, clientStates]) // eslint-disable-line react-hooks/exhaustive-deps

  const loadHome = useCallback(() => capi.cores()
    .then((r) => { setHome(r || { cores: [] }); setHomeErr('') })
    .catch((e) => { setHome((p) => p || { cores: [] }); setHomeErr(e.status === 404 ? '' : `The cores could not be listed: ${e.message}`) }), [capi])
  useEffect(() => { loadHome() }, [loadHome])
  usePolling(loadHome, 3000, { enabled: !!home?.cores?.some((c) => c.state === 'preparing') })
  // A core collected, or an analysis client deployed, while the page is open appears without
  // "Look again" (B9, PXC 13): the list and the clients are read again every 15 s.
  usePolling(() => Promise.all([loadHome(), gdbApi.targets().then(setTargets).catch(() => {})]), 15000, { enabled: true })

  // Refresh re-reads the nodes and the core directory — a server that crashed
  // again since the page opened has left a new core there. The open core and the
  // session on it are left alone: a core file does not change.
  useLiveRefresh(() => Promise.all([loadTargets(), loadCores(), loadHome()]))

  const call = useCallback(async (c, label) => {
    const s = sessionRef.current
    if (!s) return null
    setBusy(label || c.cmd)
    setErr('')
    try {
      return await s.call(c)
    } catch (e) {
      setErr(e.message)
      return null
    } finally {
      setBusy('')
    }
  }, [])

  const status = state?.status || 'idle'
  const thread = state?.thread || ''

  // When a core opens, or the thread changes, fetch that thread's stack.
  const loadFrames = useCallback(async (tid, offset = 0) => {
    const r = await call({ cmd: 'backtrace', thread: tid, offset }, 'backtrace')
    if (!r) return
    const next = r.frames || []
    setFrames((prev) => (offset === 0 ? next : [...prev, ...next]))
    setMore(!!r.more)
    if (offset === 0) setFrameIdx(0)
    return next
  }, [call])

  // Open on the frame that crashed, not on frame 0.
  //
  // On a MySQL core frame 0 is always the crash handler — the server catches its own SIGSEGV — so
  // landing there shows a libc frame with no source and no arguments, which is the least useful
  // thing on the page. The analysis already knows which frame the program was actually in; this
  // just follows it, the same way a debugger follows a stop.
  const followed = useRef('')
  useEffect(() => {
    const culprit = state?.verdict?.culprit
    if (!culprit || frames.length === 0) return
    const key = `${state.core}/${state.thread}/${culprit.level}`
    if (followed.current === key) return
    const i = frames.findIndex((f) => f.level === culprit.level)
    if (i >= 0) { followed.current = key; setFrameIdx(i) }
  }, [state?.verdict?.culprit?.level, state?.core, state?.thread, frames.length]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (status !== 'ready' || !thread) { setFrames([]); return }
    setFrameVars({})
    loadFrames(thread, 0)
  }, [status, thread]) // eslint-disable-line react-hooks/exhaustive-deps

  // `thread apply all bt`, which is the command everybody runs first and the one this page had
  // no answer to: a stack for every thread, in one reply. It is a round trip per thread on the
  // server, so it is fetched when the view is opened rather than kept up to date — a core file
  // does not change, so once is enough.
  useEffect(() => { setStacks(null) }, [state?.core])
  useEffect(() => { if (state?.core) { setShowHome(false); setPicked(null); setHomeByHand(false) } }, [state?.core])

  // The server's own state, read from the core by one gdb pass — fetched the first time the Server
  // tab is opened on a given core, then cached (a core file does not change). Reset per core.
  //
  // The request belongs to the core, not to the tab: switching to Stack mid-read, or the status
  // blipping while a backtrace runs, must not drop the answer — that left the tab stuck on
  // "reading" and sent a second full read to queue behind the first. serverReq holds the core a
  // read is in flight for; an answer is kept only if that is still the open core.
  const serverReq = useRef('')
  useEffect(() => { setServerState(null); setServerErr(''); setServerBusy(false); serverReq.current = '' }, [state?.core])
  useEffect(() => {
    const core = state?.core
    if (view !== 'server' || status !== 'ready' || serverState || serverErr || !core) return
    if (serverReq.current === core) return
    serverReq.current = core
    setServerBusy(true)
    sessionRef.current?.call({ cmd: 'serverstate' })
      .then((r) => { if (serverReq.current === core) setServerState(r.serverState || {}) })
      .catch((e) => { if (serverReq.current === core) setServerErr(e.message) })
      .finally(() => { if (serverReq.current === core) { serverReq.current = ''; setServerBusy(false) } })
  }, [view, status, state?.core, serverState, serverErr]) // eslint-disable-line react-hooks/exhaustive-deps

  // Clicking a session or a transaction's thread opens that thread's stack: switch to the Stack
  // view and select it. This is why the extractor maps each running THD to its gdb thread number.
  const openThread = useCallback((gdbThreadNum) => {
    if (!gdbThreadNum) return
    setView('stack')
    call({ cmd: 'backtrace', thread: String(gdbThreadNum), offset: 0 }, 'backtrace')
      .then((r) => { if (r) { setFrames(r.frames || []); setMore(!!r.more); setFrameIdx(0) } })
  }, [call])

  useEffect(() => {
    if (stackMode !== 'all' || status !== 'ready' || stacks) return undefined
    let live = true
    setBusy('threads')
    sessionRef.current?.call({ cmd: 'threads' })
      .then((r) => { if (live) setStacks(r.stacks || []) })
      .catch((e) => { if (live) { setErr(e.message); setStacks([]) } })
      .finally(() => { if (live) setBusy('') })
    return () => { live = false }
  }, [stackMode, status, stacks, state?.core]) // eslint-disable-line react-hooks/exhaustive-deps

  // The `full` in `bt full`: every loaded frame's arguments and locals at once, so a stack can be
  // read without clicking thirty times to find which frame was holding the bad value.
  useEffect(() => {
    if (!locals || status !== 'ready' || !thread || frames.length === 0) return undefined
    let live = true
    const levels = frames.slice(0, FULL_WINDOW).map((f) => f.level)
    // In chunks, top down, rather than one request for forty frames. gdb reads locals one frame
    // at a time and takes a second or two over each, so a single request is three quarters of a
    // minute during which every row says "reading…" — while the frames anybody is looking at,
    // the ones at the top, were ready in the first two seconds.
    const CHUNK = 8
    ;(async () => {
      for (let i = 0; i < levels.length && live; i += CHUNK) {
        try {
          const r = await sessionRef.current?.call({ cmd: 'framevars', thread, levels: levels.slice(i, i + CHUNK) })
          if (!live) return
          setFrameVars((prev) => ({ ...prev, ...(r?.frames || {}) }))
        } catch {
          return // the session went away; the rows keep saying they are waiting, which they are
        }
      }
    })()
    return () => { live = false }
  }, [locals, status, thread, frames.length]) // eslint-disable-line react-hooks/exhaustive-deps

  // The selected frame's variables, and the watches, re-read whenever either moves.
  const selected = frames[frameIdx] || null
  useEffect(() => {
    if (status !== 'ready' || !thread || !selected) { setVars([]); return }
    let live = true
    // null while it is in flight, so the panel can tell "not read yet" from "this frame has
    // none" — two sentences that look identical as an empty list, and gdb takes seconds over a
    // frame the first time it is asked.
    setVars(null)
    sessionRef.current?.call({ cmd: 'variables', thread, frame: selected.level })
      .then((r) => { if (live) setVars(r.variables || []) })
      .catch(() => { if (live) setVars([]) })
    return () => { live = false }
  }, [status, thread, selected?.level]) // eslint-disable-line react-hooks/exhaustive-deps

  // The source of the selected frame — the whole file, not a window around the line. This is the
  // pane that turns "fts0que.cc:2815" from a coordinate into an explanation, and it only works
  // because the debugsource package installs to exactly the path the DWARF records.
  useEffect(() => {
    if (status !== 'ready' || !selected?.file || !selected?.line) { setSource(null); return }
    let live = true
    sessionRef.current?.call({ cmd: 'source', file: selected.file, line: selected.line })
      .then((r) => { if (live) setSource(r) })
      .catch((e) => { if (live) setSource({ error: e.message }) })
    return () => { live = false }
  }, [status, selected?.file, selected?.line]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    const s = sessionRef.current
    if (!s || status !== 'ready' || !selected || watches.length === 0) return
    let live = true
    Promise.all(watches.map((wv) => s.call({ cmd: 'evaluate', thread, frame: selected.level, expr: wv.expr })
      .then((r) => ({ expr: wv.expr, value: r.value }))
      .catch((e) => ({ expr: wv.expr, error: e.message }))))
      .then((next) => { if (live) setWatches(next) })
    return () => { live = false }
  }, [status, thread, selected?.level]) // eslint-disable-line react-hooks/exhaustive-deps

  // Watching an expression is also what a click on a variable does, so it is a callback rather
  // than an event handler on the one input that used to be the only way in.
  const addWatchExpr = useCallback((raw) => {
    const expr = (raw || '').trim()
    const s = sessionRef.current
    if (!expr || !s || !selected) return
    setWatches((prev) => [...prev.filter((wv) => wv.expr !== expr), { expr }])
    const settle = (v) => setWatches((prev) => prev.map((wv) => (wv.expr === expr ? v : wv)))
    s.call({ cmd: 'evaluate', thread, frame: selected.level, expr })
      .then((r) => settle({ expr, value: r?.value }))
      .catch((e) => settle({ expr, error: e.message }))
  }, [thread, selected?.level]) // eslint-disable-line react-hooks/exhaustive-deps

  const addWatch = () => {
    const expr = watch.trim()
    if (!expr) return
    setWatch('')
    addWatchExpr(expr)
  }

  // Opening a value: what is inside this struct, or what does this pointer point at. The reply is
  // the members and — crucially — the expression that reads each of them, so a member can itself
  // be opened, watched or evaluated without the page having to keep gdb handles alive.
  const expand = useCallback((expr, level) => {
    const s = sessionRef.current
    if (!s) return Promise.reject(new Error('the gdb session is not open'))
    const frame = level === undefined ? selected?.level : level
    if (frame === undefined || frame === null) return Promise.reject(new Error('no frame is selected'))
    return s.call({ cmd: 'children', thread, frame, expr }).then((r) => r.children || [])
  }, [thread, selected?.level]) // eslint-disable-line react-hooks/exhaustive-deps

  const runConsole = async () => {
    const text = cmd.trim()
    if (!text) return
    const r = await call({ cmd: 'console', text }, 'console')
    if (r) { setOutput(r.output || '(no output)'); setCmd('') }
  }

  // ---- render ----------------------------------------------------------------

  if (targets === null) return <div className="p-6 text-sm text-muted">Loading…</div>

  // The core the tabs are about: the one open in the gdb session, or one picked from the cores
  // list (whose readers can be read before, or without, a gdb session on it).
  const sessionCore = state?.status === 'ready' && state?.core ? state.core : ''
  const listed = sessionCore ? (home?.cores || []).find((c) => c.name === sessionCore &&
    (c.stackId == null || (String(c.stackId) === String(target?.stackId) && c.nodeId === target?.nodeId))) : null
  // The core a person clicked wins over whatever the gdb session has open (P-8, B9: clicking a
  // core showed the session's other core); the Stack tab's own core list clears the pick.
  const openCore = picked
    ? picked
    : sessionCore ? { id: listed?.id || coreKey(target?.stackId, target?.nodeId, sessionCore), name: sessionCore, binary: listed?.binary || state?.target?.binary || target?.binary } : null
  const sessionOnOpen = !!openCore && sessionCore === openCore.name
  const onCore = !!openCore && !showHome
  // Where a statement read from the core opens: the node it was taken from. A core on an analysis
  // client of its own names only the client, so the Explorer asks for a server.
  const cored = (home?.cores || []).find((c) => c.id === openCore?.id)
  const opens = { from: 'Core dump', name: cored?.client === 'hidden' ? cored.node : '', stackId: cored?.stackId, nodeId: cored?.sourceId || '' }
  const lwps = lwpThreads(state?.threads)
  const threadByLwp = (lwp) => {
    const id = sessionOnOpen ? lwps.get(Number(lwp)) : null
    if (id) { openThread(id); return }
    setView('stack')
    setErr(`LWP ${lwp} is not a thread of the core open in the gdb session${sessionCore ? '' : ': open the core on its analysis client first'}.`)
  }

  const errBanner = err && (
    <div className="flex items-start justify-between gap-3 rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-xs text-danger" role="alert">
      <span>{err}</span>
      <button aria-label="Dismiss" onClick={() => setErr('')} className="shrink-0 opacity-70 hover:opacity-100"><Icon.Close size={14} /></button>
    </div>
  )

  // The Stack tab: today's debugger, unchanged — the core list of the mounted directory, the
  // threads, the stack, the source, frame variables, Evaluate and the gdb console.
  const stackView = targets.length === 0 ? <NoTargets /> : (
    <div className="flex flex-col gap-3">
      <CrashSummary opens={opens} state={state} frames={frames} core={cores.find((c) => c.name === state?.core)}
        onExpand={expand} onWatch={addWatchExpr} />
      <GdbRecipe recipe={state?.recipe} />
      <PanelMaximize value={maxPanel} onChange={setMaxPanel}>
        <div className="relative grid h-[calc(100vh-17rem)] min-h-[560px] grid-cols-12 gap-3 overflow-hidden">
          <div className="col-span-3 flex min-h-0 flex-col gap-3 overflow-y-auto">
            <CoreList cores={cores} open={state?.core} busy={busy} target={target}
              onOpen={(name) => { setPicked(null); call({ cmd: 'open', core: name }, 'open') }} />
            <ThreadList threads={state?.threads || []} selected={thread} signal={state?.signal}
              signalThread={state?.signalThread}
              onSelect={(id) => call({ cmd: 'backtrace', thread: id, offset: 0 }, 'backtrace')
                .then((r) => { if (r) { setFrames(r.frames || []); setMore(!!r.more); setFrameIdx(0) } })} />
          </div>

          <div className="col-span-6 flex min-h-0 flex-col gap-3">
            <Backtrace
              frames={frames} selected={frameIdx} onSelect={setFrameIdx}
              more={more} busy={busy} state={state}
              onMore={() => loadFrames(thread, frames.length)}
              mode={stackMode} onMode={setStackMode}
              waitInfo={threadWaitInfo(serverState, thread)}
              stacks={stacks} locals={locals} onLocals={setLocals} frameVars={frameVars}
              onThread={(id) => {
                setStackMode('thread')
                call({ cmd: 'backtrace', thread: id, offset: 0 }, 'backtrace')
                  .then((r) => { if (r) { setFrames(r.frames || []); setMore(!!r.more); setFrameIdx(0) } })
              }} />
            <SourceView source={source} frame={selected} />
          </div>

          <div className="col-span-3 flex min-h-0 flex-col gap-3 overflow-y-auto">
            <FrameVars vars={vars} frame={selected} onExpand={expand} onWatch={addWatchExpr} />
            <EvaluateBox
              value={watch} onChange={setWatch} onAdd={addWatch}
              watches={watches} onRemove={(expr) => setWatches((p) => p.filter((wv) => wv.expr !== expr))} />
            <ConsoleBox
              value={cmd} onChange={setCmd} onRun={runConsole} output={output} busy={busy}
              allowShell={!!state?.allowShell}
              onAllowShell={(on) => sessionRef.current?.send({ cmd: 'allowShell', on })} />
            <EventLog lines={log} />
          </div>
        </div>
      </PanelMaximize>
    </div>
  )

  return (
    <div className="flex flex-col gap-3">
      <Header
        targets={targets} value={key} onChange={setKey}
        state={state} busy={busy}
        onClose={() => call({ cmd: 'close' }, 'close')}
        onRefresh={() => { if (status === 'error' || status === 'ended') call({ cmd: 'close' }, 'close'); loadHome(); loadTargets(); api?.cores().then((r) => setCores(r.cores || [])).catch((e) => setErr(e.message)) }}
      />

      {errBanner}

      {onCore ? (
        <CoreWorkspace
          key={openCore.id}
          opens={opens} api={capi} coreId={openCore.id} view={view} onView={setView} focus={coreFocus} onFocusTaken={() => setCoreFocus(null)}
          onOpenCore={(id) => { const c = (home?.cores || []).find((x) => x.id === id); if (c) { setPicked({ id: c.id, name: c.name, binary: c.binary }); setView('overview') } else openCoreById(id) }}
          ctx={{ api: capi, binary: openCore.binary, coreName: openCore.name, threads: sessionOnOpen ? state?.threads : undefined, onThread: threadByLwp }}
          head={(
            <nav aria-label="Breadcrumb" className="flex flex-wrap items-center gap-2 text-xs text-muted">
              <button type="button" onClick={() => setShowHome(true)} className="text-primary hover:underline">Cores</button>
              <span aria-hidden="true">/</span>
              <span className="font-mono text-fg">{openCore.name}</span>
              {!sessionOnOpen && <span>· not open in a gdb session: the Stack tab opens one from the mounted directory</span>}
            </nav>
          )}
          stack={stackView}
          server={sessionOnOpen ? <ServerStateView state={state} busy={serverBusy} data={serverState} error={serverErr} onThread={openThread} opens={opens} overview={cored?.verdict} /> : null}
        />
      ) : homeByHand ? (
        <div className="space-y-3">
          <nav aria-label="Breadcrumb" className="flex items-center gap-2 text-xs text-muted">
            <button type="button" onClick={() => setHomeByHand(false)} className="text-primary hover:underline">Cores</button>
            <span aria-hidden="true">/</span><span className="text-fg">By hand</span>
          </nav>
          <ByHandStandalone api={capi} />
        </div>
      ) : (
        <>
          {openCore && (
            <div className="flex flex-wrap items-center gap-2 rounded-lg border bg-surface px-3 py-2 text-xs">
              <span className="text-muted">Open:</span><span className="font-mono text-fg">{openCore.name}</span>
              <Button size="sm" variant="primary" className="ml-auto" onClick={() => setShowHome(false)}>Back to the core</Button>
            </div>
          )}
          <CoresHome pod={podCore} onPodDone={() => setPodCore(null)} data={home} error={homeErr} api={capi} openId={openCore?.id}
            onOpen={(c) => {
              // The Stack tab is the gdb session on the core's own analysis client.
              if (c.stackId != null && c.nodeId && `${c.stackId}/${c.nodeId}` !== key) setKey(`${c.stackId}/${c.nodeId}`)
              setPicked({ id: c.id, name: c.name, binary: c.binary }); setShowHome(false); setView('overview')
            }}
            onRefresh={loadHome} onByHand={() => setHomeByHand(true)} />
          <NodeCores targets={targets} onAnalysed={loadHome} onOpen={(t, coreName) => {
            setKey(gdbTargetKey(t)); loadTargets()
            // open the core the card is about, not the client's newest or last analysed one (P-8)
            const c = coreName && (home?.cores || []).find((x) => x.name === coreName && String(x.stackId) === String(t.stackId) && x.nodeId === t.nodeId)
            if (c) { setPicked({ id: c.id, name: c.name, binary: c.binary }); setShowHome(false); setView('overview') }
            else if (coreName) { setPicked({ id: coreKey(t.stackId, t.nodeId, coreName), name: coreName, binary: t.binary }); setShowHome(false); setView('overview') }
          }} />
          {targets.length > 0 && <p className="text-xs text-muted">Or open a core from an analysis client’s mounted directory:</p>}
          {stackView}
        </>
      )}
    </div>
  )
}

// ================================================================ server state
//
// What the server was *doing* when it died, read out of the core — the part a backtrace has no
// place for. A stack says where mysqld's own thread was; this says the sixty sessions and their
// queries, the transaction that held the lock everything else was queued behind, how far the
// binlog got, the last thing the error log recorded, and — on PXC — whether the node still thought
// it was in the Primary component. It is one gdb pass (gdbserver.go), so it is fetched once, the
// first time the tab is opened, and cached.

const TONE_CLS = {
  muted: 'text-muted',
  success: 'text-[color:var(--status-ok)]',
  warning: 'text-[color:var(--status-warn)]',
  danger: 'text-[color:var(--status-crit)]',
}
const DOT_CLS = {
  muted: 'bg-muted/50',
  success: 'bg-[color:var(--status-ok)]',
  warning: 'bg-[color:var(--status-warn)]',
  danger: 'bg-[color:var(--status-crit)]',
}

// ViewTabs switches the workspace between the stack (the debugger proper) and the server-state
// dashboard. Two modes rather than a fourth column because they answer different questions and
// each wants the whole width: the stack is "why did this thread fault", the dashboard is "what was
// the server in the middle of".
export function ViewTabs({ view, onView, hasServer }) {
  const Tab = ({ id, icon: Ico, children }) => (
    <button
      onClick={() => onView(id)}
      className={`flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-sm font-medium transition ${
        view === id ? 'bg-surface text-fg shadow-sm' : 'text-muted hover:text-fg'}`}>
      <Ico size={15} />{children}
    </button>
  )
  return (
    <div className="flex items-center gap-1 rounded-xl border bg-surface2 p-1">
      <Tab id="stack" icon={Icon.Nodes}>Stack</Tab>
      <Tab id="server" icon={Icon.Pulse}>Server state</Tab>
      {!hasServer && view === 'server' && (
        <span className="ml-1 text-xs text-muted">reading the core…</span>
      )}
    </div>
  )
}

// VERDICT_SKIN drives the band's border/background/accent off the verdict tone, so a partitioned
// node reads red the moment the tab opens and a clean crash reads neutral — the colour is the first
// thing seen, before any number.
const VERDICT_SKIN = {
  accent:  { box: 'border-accent/30 bg-accent/10', dot: 'bg-accent', head: 'text-fg' },
  warning: { box: 'border-[color:var(--status-warn)]/40 bg-[color:var(--status-warn)]/10', dot: 'bg-[color:var(--status-warn)]', head: 'text-[color:var(--status-warn)]' },
  danger:  { box: 'border-[color:var(--status-crit)]/40 bg-[color:var(--status-crit)]/10', dot: 'bg-[color:var(--status-crit)]', head: 'text-[color:var(--status-crit)]' },
  muted:   { box: 'border bg-surface2/50', dot: 'bg-muted/50', head: 'text-fg' },
}
const CHIP_CLS = {
  accent:  'border-accent/30 text-accent',
  warning: 'border-[color:var(--status-warn)]/40 text-[color:var(--status-warn)]',
  danger:  'border-[color:var(--status-crit)]/40 text-[color:var(--status-crit)]',
  muted:   'border-muted/30 text-muted',
}

// ServerVerdictBand is the one line that reads the whole tab for you. It states the shape the server
// was in — a lock pile-up, a partitioned PXC node, a genuine crash, or a quiet idle process — with a
// colour that matches, and a row of supporting chips (running / in-error / killed / history). It is
// the Server-state answer to the Stack tab's crash banner, and it turns "read five panels to find
// the story" into "read one line, then drill".
export function ServerVerdictBand({ verdict }) {
  if (!verdict) return null
  const skin = VERDICT_SKIN[verdict.tone] || VERDICT_SKIN.muted
  return (
    <div className={`rounded-lg border px-3 py-2 ${skin.box}`}>
      <div className="flex items-start gap-2">
        <span className={`mt-1.5 inline-block h-2 w-2 shrink-0 rounded-full ${skin.dot}`} />
        <div className="min-w-0 flex-1">
          <p className={`text-sm font-medium ${skin.head}`}>{verdict.headline}</p>
          {verdict.why && <p className="mt-0.5 text-[11px] leading-snug text-muted">{verdict.why}</p>}
          {verdict.chips?.length > 0 && (
            <div className="mt-1.5 flex flex-wrap gap-1.5">
              {verdict.chips.map((c, i) => (
                <span key={i} className={`inline-flex items-baseline gap-1 rounded-full border px-2 py-0.5 text-[11px] ${CHIP_CLS[c.tone] || CHIP_CLS.muted}`}>
                  <span className="font-medium">{c.label}</span>
                  {c.sub && <span className="font-mono opacity-70">{c.sub}</span>}
                </span>
              ))}
            </div>
          )}
        </div>
      </div>
    </div>
  )
}

// StatTile is one headline number of the server's state — binlog position, history length, uptime.
function StatTile({ label, value, sub, tone = 'muted' }) {
  return (
    <div className="rounded-xl border bg-surface px-3 py-2">
      <div className="text-[11px] uppercase tracking-wide text-muted">{label}</div>
      <div className={`truncate font-mono text-sm font-semibold ${TONE_CLS[tone] || 'text-fg'}`} title={value}>
        {value || '—'}
      </div>
      {sub && <div className="truncate text-[11px] text-muted" title={sub}>{sub}</div>}
    </div>
  )
}

// The gdb behind each Server-state section. Everything the extractor reads lives in `mysqld` (which
// has debug symbols), so each section is a handful of expressions a person can paste at the (gdb)
// prompt after launching with the recipe above ("Run this in your own terminal"). These mirror
// app/gdbserver_extract.py — the Python there resolves field offsets once for speed and loops in one
// pass, but the result of `thd["m_thread_id"]` and of the offset read is the same value.
const GDB_PREAMBLE = '# launch first — see "Run this in your own terminal" above — then at the (gdb) prompt:\n'
export const GDB_SNIPPETS = {
  meta: GDB_PREAMBLE +
    'p server_version                               # version string\n' +
    'p server_start_time                            # Unix seconds\n' +
    'p mysql_bin_log.log_file_name                  # current binlog file\n' +
    'p mysql_bin_log.atomic_binlog_end_pos._M_i     # binlog position\n' +
    'p trx_sys->rseg_history_len._M_i               # InnoDB history list length\n' +
    'p log_sys->flushed_to_disk_lsn._M_i            # redo flushed LSN\n' +
    'p log_sys->last_checkpoint_lsn._M_i            # checkpoint LSN (gap = flushed - checkpoint)',
  wsrep: GDB_PREAMBLE +
    '# all from mysqld globals — libgalera itself is stripped and carries none of this\n' +
    'p wsrep_ready\n' +
    'p wsrep_cluster_status\n' +
    'p wsrep_cluster_size\n' +
    'p wsrep_cluster_name\n' +
    'p wsrep_node_name\n' +
    'p wsrep_node_address\n' +
    'p wsrep_provider\n' +
    'p wsrep_cluster_address\n' +
    'p wsrep_sst_method',
  sessions: GDB_PREAMBLE +
    '# SHOW PROCESSLIST, walked out of Global_THD_manager::thd_manager->thd_list[0..7]\n' +
    '# (a Prealloced_array<THD*,60>: inline when m_inline_size >= 0, else m_ext).\n' +
    'python\n' +
    'THDpp = gdb.lookup_type("THD").pointer().pointer()\n' +
    'mgr = gdb.parse_and_eval("Global_THD_manager::thd_manager")\n' +
    'CMD = {0:"Sleep",3:"Query",14:"Ping",29:"Daemon"}   # enum_server_command\n' +
    'for b in range(8):\n' +
    '    arr = mgr["thd_list"][b]; isz = int(arr["m_inline_size"])\n' +
    '    if isz >= 0: n, base = isz, arr["m_buff"].address.cast(THDpp)\n' +
    '    else:        n, base = int(arr["m_ext"]["m_alloced_size"]), arr["m_ext"]["m_array_ptr"]\n' +
    '    for i in range(n):\n' +
    '        thd = base[i]\n' +
    '        if int(thd) == 0: continue\n' +
    '        sec = thd["m_security_ctx"]\n' +
    '        s = lambda S: S["m_ptr"].string(length=int(S["m_length"])) if int(S["m_ptr"]) else ""\n' +
    '        qp = thd["m_query_string"]\n' +
    '        q  = qp["str"].string(length=int(qp["length"])) if int(qp["str"]) else ""\n' +
    '        st = thd["m_proc_info"].string() if int(thd["m_proc_info"]) else ""\n' +
    '        print("id=%-4s cmd=%-7s %s@%s state=%r q=%r" % (int(thd["m_thread_id"]),\n' +
    '              CMD.get(int(thd["m_command"]), int(thd["m_command"])), s(sec["m_user"]), s(sec["m_host"]), st, q))\n' +
    'end',
  trx: GDB_PREAMBLE +
    '# active transactions + lock-wait graph, from trx_sys->rw_trx_list (a UT_LIST).\n' +
    '# wait_lock non-null => waiting; blocking_trx => the holder. (empty loop = none.)\n' +
    'python\n' +
    'cur = gdb.parse_and_eval("trx_sys->rw_trx_list")["first_element"]\n' +
    'while int(cur) != 0:\n' +
    '    t = cur\n' +
    '    wl = t["lock"]["wait_lock"]["_M_b"]["_M_p"]\n' +
    '    bt = t["lock"]["blocking_trx"]["_M_b"]["_M_p"]\n' +
    '    thd = t["mysql_thd"]; tid = int(thd["m_thread_id"]) if int(thd) else None\n' +
    '    print("trx id=%s state=%s rows=%s thd=%s waiting=%s blocked_by=%s" % (int(t["id"]),\n' +
    '          str(t["state"]["_M_i"]).replace("TRX_STATE_",""), int(t["undo_no"]), tid,\n' +
    '          int(wl)!=0, (int(bt["id"]) if int(bt) else None)))\n' +
    '    cur = t["trx_list"]["next"]\n' +
    'end',
  errorLog: GDB_PREAMBLE +
    '# performance_schema.error_log, walked from the ring buffer. ring_buffer_start/end/write are\n' +
    '# optimized out on release builds, so the walk is bounded by the event count, not the write ptr.\n' +
    'python\n' +
    'ET = gdb.lookup_type("log_sink_pfs_event"); hdr = ET.sizeof\n' +
    'e = int(gdb.parse_and_eval("ring_buffer_read"))\n' +
    'nev = int(gdb.parse_and_eval("log_sink_pfs_buffered_events"))\n' +
    'charp = gdb.lookup_type("char").pointer()\n' +
    'for _ in range(nev):\n' +
    '    ep = gdb.Value(e).cast(ET.pointer()); mlen = int(ep["m_message_length"])\n' +
    '    msg = gdb.Value(e + hdr).cast(charp).string(length=mlen, errors="replace")\n' +
    '    print("prio=%s code=%s %s" % (int(ep["m_prio"]), ep["m_error_code"].string(), msg))\n' +
    '    e += (hdr + mlen + 1 + 7) & ~7\n' +
    'end',
}

// GdbSnippet is a collapsed "how this section was read" disclosure under a Server-state section: the
// exact gdb for it, copied with one click. Mirrors GdbRecipe, smaller, and defaults closed because
// most of the time you are reading the values, not reproducing them.
export function GdbSnippet({ label, code, plural = false }) {
  const [open, setOpen] = useState(false)
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    try { await navigator.clipboard.writeText(code) } catch { /* clipboard refused; it is on screen */ }
    setCopied(true); setTimeout(() => setCopied(false), 1500)
  }
  return (
    <div className="-mt-1 rounded-xl border border-dashed bg-surface2/30">
      <div className="flex items-center justify-between px-3 py-1">
        <button onClick={() => setOpen((v) => !v)} className="flex items-center gap-1 font-mono text-[10px] text-muted hover:text-fg">
          <Icon.Chevron size={11} className={`transition-transform ${open ? '' : '-rotate-90'}`} />
          {`gdb — how ${label} ${plural ? 'were' : 'was'} read`}
        </button>
        {open && (
          <button onClick={copy} title="Copy the gdb commands" className="flex items-center gap-1 font-mono text-[10px] text-muted hover:text-fg">
            {copied ? <Icon.Check size={11} /> : <Icon.Copy size={11} />}{copied ? 'Copied' : 'Copy'}
          </button>
        )}
      </div>
      {open && <pre className="overflow-x-auto whitespace-pre px-3 pb-2 font-mono text-[10px] leading-[1.5] text-fg">{code}</pre>}
    </div>
  )
}

export function ServerStateView({ state, busy, data, error, onThread, opens, overview }) {
  if (state?.status !== 'ready') {
    return <Card className="p-6 text-sm text-muted">Open a core to read the server's state from it.</Card>
  }
  if (error) {
    return (
      <Card className="p-4 text-sm text-danger">
        The server state could not be read: {error}
        <div className="mt-1 text-xs text-muted">
          This needs the server's own debug symbols — the same ones the stack uses. If the stack resolves
          and this does not, the build is one the extractor does not recognise; tell us which.
        </div>
      </Card>
    )
  }
  if (!data) {
    return (
      <Card className="p-6 text-sm text-muted">
        {busy ? (
          <span className="flex items-center gap-2">
            <Icon.Refresh size={15} className="animate-spin" />
            Reading the server state from the core — one gdb pass over the whole process. On a large
            core the first read is a minute or two (every C++ type it touches loads its debug
            information once); it is cached after.
          </span>
        ) : 'Loading…'}
      </Card>
    )
  }

  const started = formatStarted(data.meta?.startTime)
  const gap = lsnGap(data.innodb)
  const binlog = data.binlog
  const running = (data.sessions || []).filter((s) => !isIdleSession(s))
  const verdict = serverVerdict(data, state, overview)
  const crashRef = crashTimeRef(data)

  return (
    <div className="flex min-h-0 flex-col gap-3 overflow-y-auto pr-1">
      <ServerVerdictBand verdict={verdict} />

      {/* headline tiles */}
      <div className="grid grid-cols-2 gap-2 md:grid-cols-4">
        <StatTile label="Server" value={data.meta?.version} sub={started ? `started ${started}` : (data.meta?.product === 'pxc' ? 'Percona XtraDB Cluster' : 'Percona Server')} />
        <StatTile label="Sessions" value={`${(data.sessions || []).length}`} sub={`${running.length} running, ${(data.sessions || []).length - running.length} idle`} />
        {binlog ? <StatTile label="Binlog" value={binlog.file?.replace(/^\.\//, '')} sub={binlog.position != null ? `position ${binlog.position.toLocaleString()}` : ''} />
          : <StatTile label="Binlog" value="off" />}
        <StatTile label="InnoDB history" value={data.innodb?.historyListLength != null ? data.innodb.historyListLength.toLocaleString() : '—'}
          sub={gap != null ? `redo since checkpoint ${formatBytes(gap)}` : ''} tone={data.innodb?.historyListLength > 100000 ? 'warning' : 'muted'} />
      </div>
      <GdbSnippet label="these tiles" plural code={GDB_SNIPPETS.meta} />

      {data.wsrep && <WsrepCard w={data.wsrep} />}
      {data.wsrep && <GdbSnippet label="the cluster card" code={GDB_SNIPPETS.wsrep} />}
      <LockWaits innodb={data.innodb} sessions={data.sessions || []} onThread={onThread} opens={opens} />
      <GdbSnippet label="InnoDB transactions" plural code={GDB_SNIPPETS.trx} />
      <Sessions sessions={data.sessions || []} crashRef={crashRef} onThread={onThread} opens={opens} />
      <GdbSnippet label="the sessions" plural code={GDB_SNIPPETS.sessions} />
      <ErrorLogView events={data.errorLog || []} />
      <GdbSnippet label="the error log" code={GDB_SNIPPETS.errorLog} />

      {data.notes?.length > 0 && (
        <div className="rounded-xl border bg-surface2/50 px-3 py-2 text-[11px] text-muted">
          {data.notes.map((n, i) => <div key={i} className="flex gap-1.5"><span className="opacity-60">·</span><span>{n}</span></div>)}
        </div>
      )}
    </div>
  )
}

// WsrepCard is the one panel a plain-MySQL core never has: the PXC member's own view of the
// cluster. "non-Primary" or ready=false on a crashed node is the whole story — it had already been
// partitioned off before it fell over — so the card goes red when the node's own view is the
// problem.
export function WsrepCard({ w }) {
  const tone = wsrepTone(w)
  return (
    <Panel id="wsrep" title="Galera / PXC cluster" className="shrink-0"
      action={<span className={`flex items-center gap-1.5 text-xs font-medium ${TONE_CLS[tone]}`}>
        <span className={`inline-block h-2 w-2 rounded-full ${DOT_CLS[tone]}`} />
        {w.clusterStatus || 'unknown'}{w.ready === false ? ' · not ready' : ''}
      </span>}>
      <div className="grid grid-cols-2 gap-x-4 gap-y-1 p-3 text-sm md:grid-cols-3">
        <Field label="This node" value={w.nodeName} />
        <Field label="Members at crash" value={w.clusterSize != null ? String(w.clusterSize) : '—'} />
        <Field label="Cluster" value={w.clusterName} />
        <Field label="Node address" value={w.nodeAddress} mono />
        <Field label="SST method" value={w.sstMethod} mono />
        <Field label="Provider" value={w.provider ? libraryOf(w.provider) : ''} mono title={w.provider} />
        <Field label="gcomm" value={w.clusterAddress} mono className="col-span-2 md:col-span-3" />
      </div>
    </Panel>
  )
}

function Field({ label, value, mono, title, className = '' }) {
  return (
    <div className={`min-w-0 ${className}`}>
      <div className="text-[11px] uppercase tracking-wide text-muted">{label}</div>
      <div className={`truncate ${mono ? 'font-mono text-xs' : 'text-sm'} text-fg`} title={title || value}>{value || '—'}</div>
    </div>
  )
}

// LockWaits draws the InnoDB lock-wait graph — the "stalled items". Each waiting transaction is
// shown as "this one ⟶ is blocked by ⟶ that one", with the SQL each was running pulled over from
// the processlist by thread id. This is the single most useful thing in the panel when a core is a
// pile-up rather than a crash: it names the one transaction everything else was queued behind.
export function LockWaits({ innodb, sessions, onThread, opens }) {
  const trx = innodb?.transactions || []
  const waiters = trx.filter((t) => t.waiting && t.blockedByTrx != null)
  const byId = Object.fromEntries(trx.map((t) => [t.id, t]))
  const queryFor = (threadId) => sessions.find((s) => s.threadId === threadId)?.query || ''

  if (trx.length === 0) {
    return <Panel id="locks" title="InnoDB transactions" className="shrink-0" bodyClass="p-3 text-sm text-muted">No active transactions.</Panel>
  }
  return (
    <Panel id="locks" title={`InnoDB transactions (${trx.length})`} className="shrink-0" bodyClass="p-3">
      {waiters.length === 0 ? (
        <p className="mb-2 text-sm text-[color:var(--status-ok)]">No lock waits — nothing was blocked.</p>
      ) : (
        <div className="mb-3 space-y-2">
          <p className="text-xs font-medium text-[color:var(--status-warn)]">{waiters.length} transaction(s) waiting on a lock:</p>
          {waiters.map((w) => {
            const holder = byId[w.blockedByTrx]
            return (
              <div key={w.id} className="rounded-lg border border-[color:var(--status-warn)]/30 bg-[color:var(--status-warn)]/5 p-2 text-sm">
                <TrxChip t={w} role="waiter" query={queryFor(w.threadId)} onThread={onThread} opens={opens} />
                <div className="my-1 ml-3 flex items-center gap-1 text-xs text-muted"><Icon.Arrow size={12} /> blocked by</div>
                {holder ? <TrxChip t={holder} role="holder" query={queryFor(holder.threadId)} onThread={onThread} opens={opens} />
                  : <div className="text-xs text-muted">trx {w.blockedByTrx} (not in the active list)</div>}
              </div>
            )
          })}
        </div>
      )}
      <table className="w-full text-left text-xs">
        <thead className="text-muted"><tr>
          <th className="py-1 pr-2 font-medium">Trx</th><th className="pr-2 font-medium">State</th>
          <th className="pr-2 font-medium">Rows</th><th className="pr-2 font-medium">Thread</th><th className="font-medium">Operation</th>
        </tr></thead>
        <tbody className="font-mono">
          {trx.map((t) => (
            <tr key={t.id} className="border-t">
              <td className="py-1 pr-2">{t.id}</td>
              <td className={`pr-2 ${t.waiting ? 'text-[color:var(--status-warn)]' : ''}`}>{t.state}{t.waiting ? ' (waiting)' : ''}</td>
              <td className="pr-2">{t.rowsModified ?? ''}</td>
              <td className="pr-2">{t.gdbThread ? <button className="text-accent hover:underline" onClick={() => onThread?.(t.gdbThread)}>{t.threadId}</button> : (t.threadId ?? '')}</td>
              <td className="truncate text-muted" title={t.op}>{t.op}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </Panel>
  )
}

function TrxChip({ t, role, query, onThread, opens }) {
  const color = role === 'waiter' ? 'var(--status-warn)' : 'var(--status-crit)'
  return (
    <div className="rounded border bg-surface p-1.5" style={{ borderColor: `color-mix(in srgb, ${color} 35%, transparent)` }}>
      <div className="flex items-center gap-2 text-xs">
        <span className="font-semibold" style={{ color }}>{role === 'waiter' ? 'waiting' : 'holding'}</span>
        <span className="font-mono text-muted">trx {t.id}</span>
        {t.threadId != null && (t.gdbThread
          ? <button className="font-mono text-accent hover:underline" onClick={() => onThread?.(t.gdbThread)}>thread {t.threadId}</button>
          : <span className="font-mono text-muted">thread {t.threadId}</span>)}
        {opens && <OpenInExplorer {...opens} className="ml-auto" engine="mysql" text={query} title={`Session ${t.threadId}`} />}
      </div>
      {query && <div className="mt-0.5 truncate font-mono text-xs text-fg" title={query}>{query}</div>}
    </div>
  )
}

// Sessions is SHOW PROCESSLIST reconstructed from the core, but with the two things the live
// processlist never carried onto a core before: the account each connection belongs to (user@host
// from the THD's security context) and how long it had been on its current command. Idle (sleeping)
// connections are dimmed so the handful that were running stand out; a running session whose stack
// we located is clickable through to it; and any row expands into a drawer with the detail that only
// exists per-session — the diagnostics area (the last error it raised), the full query, timing, and
// whether it was mid-transaction. That drawer is the point: it is where "which connection was this,
// and what had gone wrong with it" gets answered without leaving the tab.
export function Sessions({ sessions, crashRef, onThread, opens }) {
  const [showIdle, setShowIdle] = useState(false)
  const [open, setOpen] = useState(null)
  const shown = showIdle ? sessions : sessions.filter((s) => !isIdleSession(s))
  const idleCount = sessions.length - sessions.filter((s) => !isIdleSession(s)).length
  return (
    <Panel id="sessions" title={`Sessions (${sessions.length})`} className="shrink-0" bodyClass="p-0"
      action={idleCount > 0 && (
        <button className="text-xs text-muted hover:text-fg" onClick={() => setShowIdle((v) => !v)}>
          {showIdle ? 'hide' : 'show'} {idleCount} idle
        </button>
      )}>
      <div className="overflow-x-auto">
        <table className="w-full text-left text-xs">
          <thead className="sticky top-0 bg-surface text-muted"><tr>
            <th className="w-6" /><th className="px-2 py-1.5 font-medium">Id</th>
            <th className="pr-2 font-medium">Account</th><th className="pr-2 font-medium">Command</th>
            <th className="pr-2 font-medium">DB</th><th className="pr-2 font-medium">Age</th>
            <th className="pr-2 font-medium">State</th><th className="pr-2 font-medium">Query</th>
          </tr></thead>
          <tbody>
            {shown.length === 0 && <tr><td colSpan={8} className="px-2 py-3 text-muted">No sessions.</td></tr>}
            {shown.map((s, i) => {
              const idle = isIdleSession(s)
              const isOpen = open === i
              const account = accountOf(s)
              const age = crashRef && s.startTime ? formatAge(crashRef - s.startTime) : ''
              const hasDetail = account || s.lastErrno || s.query || s.startTime || s.queryId || s.inTrans
              return (
                <Fragment key={i}>
                  <tr
                    className={`border-t ${idle ? 'opacity-55' : ''} ${hasDetail ? 'cursor-pointer hover:bg-surface2/60' : ''} ${isOpen ? 'bg-surface2/60' : ''}`}
                    onClick={hasDetail ? () => setOpen(isOpen ? null : i) : undefined}>
                    <td className="pl-2 text-muted">{hasDetail && <Icon.Chevron size={12} className={`transition-transform ${isOpen ? 'rotate-90' : ''}`} />}</td>
                    <td className="px-2 py-1 font-mono">
                      {s.gdbThread
                        ? <button className="text-accent hover:underline" title="Open this session's stack" onClick={(e) => { e.stopPropagation(); onThread?.(s.gdbThread) }}>{s.threadId}</button>
                        : (s.threadId ?? '')}
                      {s.killed && <span className="ml-1 text-[color:var(--status-crit)]" title="killed">✕</span>}
                    </td>
                    <td className="max-w-[12rem] truncate pr-2 font-mono text-muted" title={account}>{account || '—'}</td>
                    <td className="pr-2">{s.command}{s.lastErrno ? <span className="ml-1 text-[color:var(--status-warn)]" title={`error ${s.lastErrno}`}>!</span> : null}</td>
                    <td className="pr-2 font-mono text-muted">{s.db}</td>
                    <td className="whitespace-nowrap pr-2 font-mono text-muted">{age}</td>
                    <td className="pr-2 text-muted">{s.state}</td>
                    <td className="max-w-[1px] truncate pr-2 font-mono" title={s.query}>{s.query}</td>
                  </tr>
                  {isOpen && <tr className="border-t bg-surface2/40"><td /><td colSpan={7} className="px-2 py-2"><SessionDetail s={s} account={account} age={age} onThread={onThread} opens={opens} /></td></tr>}
                </Fragment>
              )
            })}
          </tbody>
        </table>
      </div>
    </Panel>
  )
}

// SessionDetail is the drawer under a session row: everything about the connection that does not fit
// a table cell. The diagnostics area comes first when there is one, because a session that was
// sitting on an error is usually the one worth reading; then the account and timing, then the query
// in full.
function SessionDetail({ s, account, age, onThread, opens }) {
  return (
    <div className="space-y-2">
      {s.lastErrno != null && (
        <div className="rounded border border-[color:var(--status-warn)]/40 bg-[color:var(--status-warn)]/5 p-2">
          <div className="text-[10px] uppercase tracking-wide text-[color:var(--status-warn)]">Last error raised</div>
          <div className="mt-0.5 font-mono text-xs text-fg">
            <span className="text-[color:var(--status-warn)]">ERROR {s.lastErrno}{s.sqlState ? ` (${s.sqlState})` : ''}</span>
            {s.lastError ? `: ${s.lastError}` : ''}
          </div>
        </div>
      )}
      <div className="grid grid-cols-2 gap-x-4 gap-y-1 md:grid-cols-4">
        <Field label="Account" value={account} mono className="col-span-2" />
        <Field label="Connection id" value={s.threadId != null ? String(s.threadId) : ''} mono />
        <Field label="Query id" value={s.queryId != null ? String(s.queryId) : ''} mono />
        <Field label="Command" value={s.command} />
        <Field label="State" value={s.state} />
        <Field label="Running for" value={age} />
        <Field label="In transaction" value={s.inTrans ? 'yes' : (s.command ? 'no' : '')} />
        {s.startTime ? <Field label="Command started" value={formatStarted(s.startTime)} className="col-span-2" /> : null}
        <Field label="Database" value={s.db} mono />
        <Field label="Killed" value={s.killed ? 'yes' : 'no'} />
      </div>
      {s.query && (
        <div>
          <div className="flex items-baseline gap-2 text-[10px] uppercase tracking-wide text-muted">Query{opens && <OpenInExplorer {...opens} className="text-[11px] normal-case tracking-normal" engine="mysql" text={s.query} database={s.db} title={`Session ${s.threadId}`} />}</div>
          <pre className="mt-0.5 max-h-40 overflow-auto whitespace-pre-wrap break-all rounded bg-surface2 p-2 font-mono text-[11px] text-fg">{s.query}</pre>
        </div>
      )}
      {s.gdbThread && (
        <button className="inline-flex items-center gap-1 text-xs text-accent hover:underline" onClick={() => onThread?.(s.gdbThread)}>
          <Icon.Nodes size={12} /> Open this session's stack
        </button>
      )}
    </div>
  )
}

// ErrorLogView is performance_schema.error_log, read from the ring buffer in the core — the last
// things the server told itself before the signal, which on a real crash usually includes the
// crash handler's own first lines. Newest last, the way a log reads.
export function ErrorLogView({ events }) {
  if (!events.length) {
    return <Panel id="errorlog" title="Error log" className="shrink-0" bodyClass="p-3 text-sm text-muted">The error-log ring buffer was empty or not readable.</Panel>
  }
  return (
    <Panel id="errorlog" title={`Error log (${events.length})`} className="h-72" bodyClass="overflow-auto p-0">
      <table className="w-full text-left text-xs">
        <tbody className="font-mono">
          {events.map((e, i) => {
            const p = LOG_PRIO[e.prio] || { label: '', tone: 'muted' }
            return (
              <tr key={i} className="border-t align-top">
                <td className="whitespace-nowrap px-2 py-1 text-muted">{e.ts ? <Time at={e.ts / 1000} format="time" /> : ''}</td>
                <td className={`px-1 ${TONE_CLS[p.tone]}`}>{p.label}</td>
                <td className="px-1 text-muted">{e.subsys}</td>
                <td className="px-1 text-muted">{e.code}</td>
                <td className="py-1 pr-2 text-fg">{e.message}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </Panel>
  )
}

// ---------------------------------------------------------------- header

export function Header({ targets, value, onChange, state, busy, onClose, onRefresh }) {
  const status = state?.status || 'idle'
  return (
    <div className="flex flex-wrap items-center gap-3">
      <div>
        <p className="text-xs text-muted">
          Read a crashed server's core dump — threads, stack, arguments — without touching the server.
        </p>
      </div>
      {/* Nothing to pick from and nothing to act on: the controls stay away until there is. */}
      {targets?.length > 0 && <div className="ml-auto flex flex-wrap items-center gap-2">
        <select aria-label="Core dump" className={`${inputCls} w-72`} value={value} onChange={(e) => onChange(e.target.value)}>
          {(targets || []).map((t) => (
            <option key={`${t.stackId}/${t.nodeId}`} value={`${t.stackId}/${t.nodeId}`}>
              {t.stackName} · {t.label} · {(t.product || 'ps').toUpperCase()} {t.version || t.major}
            </option>
          ))}
        </select>
        <Badge tone={GDB_STATUS_TONE[status] || 'muted'}>{GDB_STATUS_TEXT[status] || status}</Badge>
        <Button variant="outline" size="sm" onClick={onRefresh} disabled={!!busy}>
          <Icon.Both size={14} /> Rescan
        </Button>
        <Button variant="outline" size="sm" disabled={!['ready', 'error', 'ended'].includes(status) || !!busy} onClick={onClose}>
          <Icon.Close size={14} /> Close core
        </Button>
      </div>}
    </div>
  )
}

// NodeCores is the in-app route to a core: one a node of your own stacks wrote.
//
// The analyzer reads a directory on the Docker host, which is right for a core that came from
// somewhere else and stays the way to read one. A crash reproduced here leaves its core inside
// the node instead, and getting it across used to be a search, an ldd and two copies made
// outside the app. This card is those steps: pick the node, see its cores, bring one over. The
// job runs on the server and says where it put the core and which build has to read it.
export function NodeCores({ targets, onOpen, onAnalysed }) {
  const [open, setOpen] = useState(false)
  const [nodes, setNodes] = useState([])
  const [sel, setSel] = useState('')
  const [info, setInfo] = useState(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [stackId, nodeId] = sel ? [Number(sel.split(':')[0]), sel.split(':').slice(1).join(':')] : [0, '']
  const api = useMemo(() => (sel ? nodeCoresApi(stackId, nodeId) : null), [sel]) // eslint-disable-line react-hooks/exhaustive-deps

  // The nodes a core can be taken of, every engine (the cores list's `nodes`).
  // …and the cores the analysis clients already have: a node's core that was brought over is
  // opened, not offered to be brought again.
  const [have, setHave] = useState([])
  useEffect(() => {
    if (open) coreApi().cores().then((r) => { setNodes((r?.nodes || []).filter((x) => !String(x.nodeId).includes('#'))); setHave(r?.cores || []) }).catch(() => {})
  }, [open, info?.collect?.status])
  const look = useCallback(async () => {
    if (!api) return
    try { setInfo(await api.list()); setErr('') } catch (e) { setErr(e.message); setInfo(null) }
  }, [api])
  useEffect(() => { setInfo(null); look() }, [look])
  const running = info?.collect?.status === 'running'
  usePolling(look, 2000, { enabled: open && running })

  const bring = async (path) => {
    setBusy(true); setErr('')
    try { await api.collect(path); await look() } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const where = collectedCore(info?.collect)
  const client = clientForCore(targets, where)
  // What the collections have left on the Docker host. Listed here, with a way to remove each,
  // because nothing else shows that they are there or frees the space.
  const [kept, setKept] = useState(null)
  const [dialog, ask] = useDialog()
  const loadKept = useCallback(() => gdbApi.collected().then(setKept).catch(() => setKept([])), [])
  useEffect(() => { if (open) loadKept() }, [open, loadKept, info?.collect?.status])
  const removeKept = async (k) => {
    const ok = await ask.confirm({
      title: `Remove ${k.name}?`,
      body: `The collected core, the server binary and its libraries (${formatBytes(k.bytes)}) are deleted from ${k.coreDir.replace(/\/cores$/, '')} on the Docker host. The core on the node itself is not touched.`,
      confirmLabel: 'Remove', danger: true,
    })
    if (!ok) return
    try { await gdbApi.removeCollected(k.name); await loadKept() } catch (e) { setErr(e.message) }
  }
  // Analyse without a deploy (spec G12): the stack's hidden analysis client for this build is
  // built, or reused, and the core prepared there; the Cores list shows the steps.
  const [analysing, setAnalysing] = useState('')
  useEffect(() => { setAnalysing('') }, [where?.id])
  const analyseHere = async () => {
    setAnalysing('asking'); setErr('')
    try { await coreApi().analyse(where.id); setAnalysing('started'); onAnalysed?.() } catch (e) { setErr(e.message); setAnalysing('') }
  }
  const addClient = () => {
    sendHandoff(`dbcanvas.addNode.${stackId}`, JSON.stringify({ type: 'linuxclient', extra: analysisClientProps(where) }))
    location.hash = `stacks/${stackId}`
  }

  return (
    <div className="rounded-xl border bg-surface">
      <button type="button" aria-expanded={open} onClick={() => setOpen((v) => !v)}
        className="flex w-full items-center gap-2 px-3 py-2 text-left text-sm">
        <Icon.Chevron size={13} className={`transition-transform ${open ? '' : '-rotate-90'}`} />
        <span className="font-medium">Analyse a core from one of your nodes</span>
        <span className="text-xs text-muted">for a crash reproduced here. A core from another server is still read from a host directory, below.</span>
      </button>
      {open && (
        <div className="space-y-3 border-t px-3 py-3 text-sm">
          <div className="flex flex-wrap items-end gap-2">
            <div className="min-w-64">
              <TargetPicker label="Database node" targets={nodes.map((n) => nodeTarget(n))} value={sel || null}
                onChange={(t) => setSel(t.key)} placeholder="Pick the node that crashed" empty="No running MySQL, PXC, PostgreSQL, MongoDB or Valkey node yet." />
            </div>
            <Button size="sm" variant="subtle" disabled={!sel} onClick={look}><Icon.Refresh size={14} /> Look again</Button>
          </div>
          {err && <p className="text-xs text-danger">{err}</p>}
          {sel && info && info.cores.length === 0 && (
            <p className="text-xs text-muted">
              No core file on this node.{info.engine === 'mysql' || !info.engine
                ? <> A MySQL server writes one only when it was started with <span className="font-mono">core_file</span>{' '}
                  (the node's <span className="font-medium text-fg">Keep core dumps</span> setting)</>
                : <> Take a core of it above, live or by abort</>}{info.vm ? '.' : <>, and this node is a container: it shares this
              machine's kernel, which decides where a crash core goes and usually writes none. A live core works here; for a fatal one, reproduce the crash on a VM node.</>}
            </p>
          )}
          {sel && info && info.cores.length > 0 && (
            <ul className="space-y-1.5">
              {info.cores.map((c) => {
                const got = collectedAs(c.path, have)
                const on = got && (targets || []).find((t) => String(t.stackId) === String(got.stackId) && t.nodeId === got.nodeId)
                return (
                  <li key={c.path} className="flex flex-wrap items-center gap-2 rounded-lg border px-2.5 py-1.5 text-xs">
                    <span className="min-w-0 break-all font-mono">{c.path}</span>
                    <span className="text-muted">{formatBytes(c.bytes)}</span>
                    <Time at={new Date(c.at * 1000).toISOString()} className="text-muted" />
                    {got ? (
                      <span className="ml-auto flex items-center gap-2">
                        <span className="text-muted">collected{got.node ? `, on ${got.node}` : ''}</span>
                        {on && <Button size="sm" variant="primary" onClick={() => onOpen(on, got.name)}>Open it</Button>}
                      </span>
                    ) : (
                      <Button size="sm" variant="primary" className="ml-auto" disabled={busy || running} onClick={() => bring(c.path)}
                        title={`Copies the core, the server binary and its libraries to ${info.mountRoot}/dbcanvas on the Docker host, where an analysis client can mount them.`}>
                        Bring it to the analyzer
                      </Button>
                    )}
                  </li>
                )
              })}
            </ul>
          )}
          {running && (
            <p className="text-xs text-muted" role="status">
              {info.collect.message || 'Working'}… It keeps running if you leave this page, and a notification says when it is done.
            </p>
          )}
          {info?.collect?.status === 'error' && <p className="text-xs text-danger">The core was not collected: {info.collect.message}</p>}
          {dialog}
          {kept && kept.length > 0 && (
            <div className="space-y-1.5">
              <div className="text-[11px] font-semibold uppercase tracking-wide text-muted">Collected cores on the Docker host</div>
              {kept.map((k) => (
                <div key={k.name} className="flex flex-wrap items-center gap-2 rounded-lg border px-2.5 py-1.5 text-xs">
                  <span className="font-mono">{k.name}</span>
                  <span className="text-muted">{formatBytes(k.bytes)}</span>
                  {k.mountedBy && <span className="text-muted">· mounted by {k.mountedBy}</span>}
                  <Button size="sm" variant="subtle" className="ml-auto" disabled={!!k.mountedBy} onClick={() => removeKept(k)}
                    title={k.mountedBy ? `Mounted by ${k.mountedBy}: remove or destroy that analysis client first` : 'Delete this collected core from the Docker host'}>
                    Remove
                  </Button>
                </div>
              ))}
            </div>
          )}
          {where && (
            <div className="space-y-2 rounded-lg bg-surface2 p-2.5 text-xs">
              <p>
                <span className="font-mono">{where.core}</span>{where.coreBytes ? ` (${formatBytes(where.coreBytes)})` : ''} is in{' '}
                <span className="font-mono">{where.coreDir}</span>, with the server binary and {where.libs || 'its'} libraries in{' '}
                <span className="font-mono">{where.libDir}</span>.
              </p>
              {client ? (
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-muted">{client.label} already mounts that directory.</span>
                  <Button size="sm" variant="primary" onClick={() => onOpen(client, where.core)}>Open it on {client.label}</Button>
                </div>
              ) : where.id ? (
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-muted">
                    <b className="text-fg">Analyse</b> builds an analysis client for {GDB_PRODUCT_LABEL[where.product] || 'Percona Server'}{' '}
                    {where.version || where.major || ''} on {where.os || 'the same OS'} {where.osVersion || ''}{where.arch ? ` (${where.arch})` : ''},
                    or reuses the one this stack has for that build: nothing to add to the stack, nothing to deploy. Its steps show in the Cores list above.
                  </span>
                  <Button size="sm" variant="primary" onClick={analyseHere} disabled={!!analysing}>
                    {analysing === 'started' ? 'Analysing: see the Cores list' : analysing ? 'Asking…' : 'Analyse'}
                  </Button>
                  <button type="button" onClick={addClient} className="text-xs text-primary hover:underline"
                    title="The old route: a Linux Client node you deploy and keep in the stack.">
                    or add a Linux Client to the stack
                  </button>
                </div>
              ) : (
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-muted">
                    It needs an analysis client built for the server that crashed: {GDB_PRODUCT_LABEL[where.product] || 'Percona Server'}{' '}
                    {where.version || where.major || 'latest'} on {where.os || 'the same OS'} {where.osVersion || ''}{where.arch ? ` (${where.arch})` : ''}.
                  </span>
                  <Button size="sm" variant="primary" onClick={addClient}
                    title="Adds a Linux Client to the stack with these directories and this build filled in. Deploy it, then come back here.">
                    Add the analysis client to the stack
                  </Button>
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  )
}

// coreStatesOn: the states of the cores on one analysis client, as one string that changes when a
// core there appears, goes or gets another state.
export function coreStatesOn(cores, target) {
  if (!target) return ''
  return (cores || []).filter((c) => String(c.stackId) === String(target.stackId) && c.nodeId === target.nodeId)
    .map((c) => `${c.name}=${c.state || ''}`).sort().join('|')
}

// collectedAs: the analyzer's core that a node's core file became when it was brought over (the
// collection keeps its name, less a .zst/.lz4/.xz/.gz suffix), or null.
export function collectedAs(path, cores) {
  const name = String(path || '').split('/').pop().replace(/\.(zst|lz4|xz|gz)$/, '')
  return (name && (cores || []).find((c) => c.name === name)) || null
}

export function NoTargets() {
  return (
    <Card title="Nothing to analyse yet">
      <div className="max-w-3xl space-y-2 text-sm text-muted">
        <p>
          A core taken of, or collected from, one of your nodes needs no client of yours:{' '}
          <span className="font-medium text-fg">Analyse</span> on the Cores list builds a hidden analysis client for its build,
          and the Stack tab opens on it. For a core from another server:
        </p>
        <p>
          A <span className="font-medium text-fg">Linux Client</span> node has to be deployed for
          core-dump analysis. In the Stacks designer, add one, tick{' '}
          <span className="font-medium text-fg">Use this client for core-dump analysis</span>, give it
          the host directory holding the core file and the host directory holding the crashed
          server's libraries, and pick the product and version that crashed.
        </p>
        <p>
          Both directories are mounted read-only, so an 800 MB core file is read where it lies rather
          than copied. Set the node's OS to the one the crashed server ran: the debug symbols are
          per-build, and an el8 build and an el9 build of one version do not share them.
        </p>
        <div>
          <Button size="sm" variant="outline" onClick={() => { location.hash = 'stacks' }}><Icon.Stacks size={14} /> Open Stacks</Button>
        </div>
      </div>
    </Card>
  )
}

// CrashSummary is the answer to "what killed it", above everything else on the page.
//
// It exists because the top frame is the wrong place to look and everybody looks there anyway. A
// stack overflow ends inside the allocator, an assertion inside abort, a double free inside libc —
// the frame that names the bug is the first one that belongs to the program. The verdict line next
// to it is the other half: a backtrace assembled from the wrong libraries is not a worse answer, it
// is a different program's answer.
export function CrashSummary({ opens, state, frames, core, onExpand, onWatch }) {
  if (!state || state.status === 'idle') return null
  if (state.status === 'loading') {
    return (
      <div className="rounded-lg border border-accent/30 bg-accent/10 px-3 py-2 text-[11px] leading-snug text-muted">
        <span className="font-medium text-fg">Reading the core file.</span> {state.detail || ''} A core
        is the size of the server's memory, so this takes a few seconds — gdb is mapping it, not copying it.
      </div>
    )
  }
  if (state.status === 'ended') {
    return (
      <div className="rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-[11px] leading-snug text-muted">
        <span className="font-medium text-fg">The gdb session{state.core ? <> on <span className="font-mono">{state.core}</span></> : ''} ended.</span> {state.detail}
        {state.outOfMemory && <> <a className="text-primary underline" href="#settings/administration">Open the setting</a></>}
      </div>
    )
  }
  if (state.status === 'error') {
    return (
      <div className="rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-[11px] leading-snug text-danger">
        <span className="font-medium">gdb could not read that core.</span> {state.detail}
      </div>
    )
  }

  const v = state.verdict
  const missing = core?.missing?.length || 0
  const untrustworthy = (core && !core.buildIdMatch && core.buildId) || missing > 0 || !!state.symbols

  return (
    <div className={`rounded-lg border px-3 py-2 text-[11px] leading-snug ${
      untrustworthy ? 'border-warning/40 bg-warning/10' : 'border-accent/30 bg-accent/10'}`}>
      {v ? (
        <>
          <p className="text-sm font-medium text-fg">{v.headline}</p>
          {v.why && <p className="mt-1 text-muted">{v.why}</p>}

          <CrashState state={v.state} fault={v.fault} onExpand={onExpand} onWatch={onWatch} />

          {v.query?.text && (
            <div className="mt-2">
              <p className="text-[10px] uppercase tracking-wide text-muted">
                The thread was running
                {v.query.length > v.query.text.length && <> — {v.query.length} bytes, truncated below</>}
                {opens && <OpenInExplorer {...opens} className="ml-2 normal-case tracking-normal" engine="mysql" text={v.query.text} cut={v.query.length > v.query.text.length} title="The thread that crashed" />}
              </p>
              <pre className="mt-1 max-h-24 overflow-auto whitespace-pre-wrap break-all rounded bg-surface2 p-2 font-mono text-[10px] text-fg">
                {v.query.text}
              </pre>
            </div>
          )}

          {v.trigger && (
            <div className="mt-2">
              <p className="text-[10px] uppercase tracking-wide text-muted">
                What set it off — <span className="font-mono normal-case">{v.trigger.name}</span> in{' '}
                <span className="font-mono normal-case">{shortFunc(v.trigger.func)}</span>, frame #{v.trigger.frame}
                {v.trigger.where && <> at <span className="font-mono normal-case">{v.trigger.where}</span></>}
                {v.trigger.extra && <> · <span className="font-mono normal-case">{v.trigger.extra}</span></>}
              </p>
              <pre className="mt-1 max-h-24 overflow-auto whitespace-pre-wrap break-all rounded bg-surface2 p-2 font-mono text-[10px] text-fg">
                {v.trigger.value}
              </pre>
            </div>
          )}

          {v.evidence?.length > 0 && (
            <ul className="mt-2 space-y-0.5 text-muted">
              {v.evidence.map((e, i) => (
                <li key={i} className="flex gap-1.5">
                  <span className="shrink-0 opacity-60">·</span>
                  <span>{e}</span>
                </li>
              ))}
            </ul>
          )}
        </>
      ) : (
        // No verdict yet, or the analysis could not run. Say what is known rather than nothing.
        <p className="text-sm font-medium text-fg">
          {state.signal || 'The process'}{state.signalText ? ` — ${state.signalText}` : ''} on thread{' '}
          <span className="font-mono">{state.signalThread || state.thread}</span> of {state.totalThreads}.
        </p>
      )}

      <p className="mt-2 border-t pt-1.5 text-muted">
        {state.symbols
          ? <span className="text-warning">{state.symbols}</span>
          : <span>Symbols resolved for {state.target?.binary || 'the executable'}
            {state.target?.binaryFrom === 'mounted' && ' — the copy taken off the crashed host'}.</span>}
        {state.target?.status && state.target.status !== 'ready' && (
          <span className="text-warning"> {state.target.status}.</span>
        )}
        {core && !core.buildIdMatch && core.buildId && state.target?.buildId && (
          <span className="text-danger"> The installed binary is a different build from the one that
            crashed — this backtrace is not trustworthy.</span>
        )}
        {missing > 0 && (
          <span className="text-warning"> {missing} mapped object{missing === 1 ? '' : 's'} could not be
            found in the mounted library directory.</span>
        )}
      </p>
    </div>
  )
}

// CrashState is the answer to "what was it evaluating, and what was in it".
//
// Everything above this in the banner reasons about frames: which one is the bug, what class of
// crash it is. This is the evidence underneath that reasoning, and it is the part a backtrace
// cannot carry at all — the line of code the program was on, and the values that line was reading,
// side by side.
//
// The fault line above it is the kernel's own record, out of the core's siginfo note: the address
// the program actually touched. A crash stack is full of plausible pointers and that address says
// which of them it was, which is the difference between "a null pointer somewhere in here" and
// "it dereferenced `thd`, which was 0x0".
//
// Every value is clickable for the same reason it is in the Frame panel: `this = 0x0` ends the
// question, but `entry = {…}` starts one.
export function CrashState({ state, fault, onExpand, onWatch }) {
  if (!state && !fault) return null
  const before = state?.before || []
  const firstLine = state ? state.line - before.length : 0
  return (
    <div className="mt-2 space-y-2">
      {fault && (
        <p className="text-muted">
          <span className="text-[10px] uppercase tracking-wide">The address it touched</span>{' '}
          <span className="font-mono text-fg">{fault.addr}</span>
          {fault.codeText && <> — {fault.codeText}</>}
          {fault.note && <>. {fault.note}</>}
          {fault.through && (
            <>. That is <span className="font-mono text-fg">{fault.through.name}</span>
              {' '}= <span className="font-mono text-fg">{fault.through.value}</span>
              {fault.through.offset > 0 && <> plus {fault.through.offset} bytes</>}
              , {fault.through.arg ? 'an argument of' : 'a local in'}{' '}
              <span className="font-mono">{shortFunc(fault.through.func)}</span> (frame #{fault.through.frame})
            </>
          )}
        </p>
      )}

      {state && (
        <div>
          <p className="text-[10px] uppercase tracking-wide text-muted">
            What it was evaluating — <span className="font-mono normal-case">{shortFunc(state.func)}</span>,
            frame #{state.frame}
            {state.file && <> at <span className="font-mono normal-case">{state.file.slice(state.file.lastIndexOf('/') + 1)}:{state.line}</span></>}
          </p>
          {state.text ? (
            <pre className="mt-1 overflow-x-auto rounded bg-surface2 p-2 font-mono text-[10px] leading-[1.5] text-muted">
              {before.map((ln, i) => (
                <div key={i}><span className="mr-2 select-none opacity-50">{firstLine + i}</span>{ln}</div>
              ))}
              <div className="text-fg"><span className="mr-2 select-none text-warning">{state.line}</span>{state.text}</div>
            </pre>
          ) : state.missing ? (
            <p className="mt-1 text-muted">{state.missing}</p>
          ) : null}
          {state.vars?.length > 0 && (
            <ul className="mt-1 space-y-0.5">
              {state.vars.map((v) => (
                <VarNode key={v.name} node={{ ...v, expr: v.expr || v.name }}
                  onExpand={onExpand} onWatch={onWatch} />
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  )
}

// GdbRecipe hands back the command line — the same session, in the operator's own terminal.
//
// This page is a better way to read a core than gdb's prompt right up to the moment it is not: a
// command it does not offer, a colleague who wants the session on their own screen, a ticket that
// has to record what was actually run. The recipe in every wiki is
//
//   gdb -ex "set solib-search-path <libs>" -ex "set sysroot <libs>" mysqld <core>
//
// and the gap between that and a session that resolves anything is exactly what DBCanvas worked
// out when it opened this core: which node, which binary, which core file, and the search path it
// found by walking the mounted library directory. So the line is built on the server
// (app/gdbcore.go) from those values rather than reconstructed here from a template — a recipe you
// retype from memory is a recipe that quietly reads a different set of libraries.
//
// Collapsed, because most of the time you are reading the page instead. Copy works either way:
// that is the button people actually came for.
export function GdbRecipe({ recipe }) {
  const [open, setOpen] = useState(false)
  const [copied, setCopied] = useState(false)
  if (!recipe) return null
  const copy = async () => {
    try { await navigator.clipboard.writeText(recipe) } catch { /* clipboard refused; the text is on screen */ }
    setCopied(true)
    setTimeout(() => setCopied(false), 1500)
  }
  return (
    <div className="rounded-lg border bg-surface px-3 py-2 text-[11px]">
      <div className="flex items-center gap-2">
        <button onClick={() => setOpen((v) => !v)} className="flex min-w-0 items-center gap-1.5 text-muted hover:text-fg">
          <Icon.Chevron size={13} className={`shrink-0 transition-transform ${open ? '' : '-rotate-90'}`} />
          <span className="font-medium text-fg">Run this in your own terminal</span>
          <span className="hidden truncate sm:inline">— the same gdb session, with this node's paths</span>
        </button>
        <button onClick={copy} title="Copy the command"
          className="ml-auto flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-muted transition hover:bg-surface2 hover:text-fg">
          {copied ? <Icon.Check size={13} /> : <Icon.Copy size={13} />}
          {copied ? 'Copied' : 'Copy'}
        </button>
      </div>
      {open && (
        <pre className="mt-2 overflow-x-auto whitespace-pre rounded bg-surface2 p-2 font-mono text-[10px] leading-[1.5] text-fg">{recipe}</pre>
      )}
    </div>
  )
}

// ---------------------------------------------------------------- left column

// CoreList is the pre-flight. Each row says what the file is and whether it can be believed, and
// those are different questions — a core opens fine against the wrong symbols.
export function CoreList({ cores, open, busy, target, onOpen }) {
  return (
    <Panel id="cores" title="Core files" className="shrink-0"
      action={<span className="font-mono text-[10px] text-muted">{target?.coreDir || ''}</span>}
      bodyClass="max-h-64 overflow-auto p-2">
      {(!cores || cores.length === 0) ? (
        <p className="px-1 py-2 text-[11px] text-muted">
          Nothing in the mounted directory. Copy the core file into it on the host — the mount is live.
        </p>
      ) : (
        <div className="space-y-1">
          {cores.map((c) => {
            const bad = target?.buildId && c.buildId && !c.buildIdMatch // no build id to compare with until the client is prepared
            const miss = c.missing?.length || 0
            return (
              <button key={c.name} onClick={() => onOpen(c.name)} disabled={!!busy}
                className={`block w-full rounded px-2 py-1.5 text-left transition disabled:opacity-50 ${
                  c.name === open ? 'bg-primary/15' : 'hover:bg-surface2'}`}>
                <span className={`block truncate font-mono text-[11px] ${c.name === open ? 'text-primary' : 'text-fg'}`}
                  title={c.name}>{c.name}</span>
                <span className="block text-[10px] text-muted">
                  {formatBytes(c.size)}
                  {c.executable && <> · {c.executable.slice(c.executable.lastIndexOf('/') + 1)}</>}
                  {c.signal && <> · {c.signal}</>}
                </span>
                {c.note && <span className="block text-[10px] text-muted">{c.note}</span>}
                {(bad || miss > 0) && (
                  <span className="mt-0.5 flex flex-wrap gap-1">
                    {bad && <Badge tone="danger">different build</Badge>}
                    {miss > 0 && <Badge tone="warning">{miss} object{miss === 1 ? '' : 's'} missing</Badge>}
                  </span>
                )}
              </button>
            )
          })}
        </div>
      )}
    </Panel>
  )
}

// ThreadList puts the signalled thread first and labels the rest by their top frame. Sixty threads
// named only "Thread 0x7f… (LWP 9756)" is a list nobody can read; what each one was *doing* is.
export function ThreadList({ threads, selected, signal, signalThread, onSelect }) {
  // The signalled thread is pinned to the top — it is the one anybody opened the core to read — and
  // selecting another thread only highlights it in place. The danger badge belongs to the thread
  // that crashed, never to whatever is currently selected.
  const ordered = useMemo(() => {
    const list = [...(threads || [])]
    list.sort((a, b) => (a.id === signalThread ? -1 : b.id === signalThread ? 1 : Number(a.id) - Number(b.id)))
    return list
  }, [threads, signalThread])
  return (
    <Panel id="threads" title={`Threads${threads?.length ? ` (${threads.length})` : ''}`}
      className="flex-1" bodyClass="min-h-0 flex-1 overflow-auto p-2">
      {(!threads || threads.length === 0) ? (
        <p className="px-1 py-2 text-[11px] text-muted">Open a core file to see its threads.</p>
      ) : (
        <div className="space-y-0.5">
          {ordered.map((t) => (
            <button key={t.id} onClick={() => onSelect(t.id)}
              className={`block w-full rounded px-2 py-1 text-left ${
                t.id === selected ? 'bg-primary/15 text-primary' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>
              <span className="flex items-baseline gap-1.5">
                <span className="shrink-0 font-mono text-[11px]">#{t.id}</span>
                {t.id === signalThread && signal && <Badge tone="danger">{signal}</Badge>}
                {t.name && <span className="truncate text-[10px]">{t.name}</span>}
              </span>
              <span className="block truncate font-mono text-[10px] opacity-80"
                title={t.frame?.func || t.target}>
                {t.frame ? shortFunc(t.frame.func) : t.target}
              </span>
            </button>
          ))}
        </div>
      )}
    </Panel>
  )
}

// ---------------------------------------------------------------- the stack

// Backtrace is the middle column: one row per frame, with a repeating cycle folded into a single
// row carrying its count. Frames in the C runtime are dimmed, because in a crash they are the
// scaffolding rather than the fault.
export function Backtrace({
  frames, selected, onSelect, more, busy, state, onMore,
  mode = 'thread', onMode, stacks, locals, onLocals, frameVars, onThread, waitInfo,
}) {
  const empty = !frames || frames.length === 0
  const all = mode === 'all'
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    try { await navigator.clipboard.writeText(threadStacksAsText(stacks || [])) } catch { /* on screen anyway */ }
    setCopied(true)
    setTimeout(() => setCopied(false), 1500)
  }

  // Readability controls — the whole point of the middle column on a real crash, where the three
  // frames that are yours sit under forty of libc and libstdc++. `fold` collapses runs of library
  // frames into one expandable band; `filter` narrows to frames whose function matches; the jump
  // buttons move between the frames that matter without scrolling. Folding stands down in full mode
  // (you asked to read every frame's state) and while filtering.
  const [fold, setFold] = useState(true)
  const [filter, setFilter] = useState('')
  const [expanded, setExpanded] = useState(() => new Set())
  const toggleBand = (key) => setExpanded((p) => { const n = new Set(p); n.has(key) ? n.delete(key) : n.add(key); return n })
  const q = filter.trim().toLowerCase()
  const filtering = q.length > 0
  const folding = fold && !locals && !filtering

  // The selected frame scrolls into view when selection moves (a jump, or following the culprit),
  // which is a no-op for an ordinary click on a frame already on screen.
  const selRef = useRef(null)
  useEffect(() => { selRef.current?.scrollIntoView({ block: 'nearest' }) }, [selected])

  const levelToIdx = (lvl) => frames.findIndex((f) => f.level === lvl)
  const culpritIdx = state?.verdict?.culprit ? levelToIdx(state.verdict.culprit.level) : -1
  const faultLvl = state?.verdict?.fault?.through?.frame
  const faultIdx = faultLvl != null ? levelToIdx(faultLvl) : -1
  const gotoOwn = (dir) => {
    for (let i = (selected ?? -1) + dir; i >= 0 && i < frames.length; i += dir) {
      if (!isSystemFrame(frames[i])) { onSelect(i); return }
    }
  }

  // items folds the frame list for display: each entry is either a frame (with its real array
  // index) or a collapsed band of consecutive library frames. The selected frame is never folded,
  // so a jump or the culprit is always visible; runs shorter than FOLD_MIN are not worth a band.
  const items = useMemo(() => {
    const list = (filtering
      ? frames.map((f, i) => ({ f, i })).filter(({ f }) => (f.func || '').toLowerCase().includes(q))
      : frames.map((f, i) => ({ f, i })))
    if (!folding) return list.map(({ f, i }) => ({ type: 'frame', f, i }))
    const out = []
    let run = []
    const flush = () => {
      if (!run.length) return
      const key = `b${run[0].i}`
      if (run.length >= FOLD_MIN && !expanded.has(key)) {
        out.push({ type: 'band', key, run: run.slice() })
      } else {
        if (run.length >= FOLD_MIN) out.push({ type: 'bandHead', key, count: run.length })
        run.forEach((x) => out.push({ type: 'frame', f: x.f, i: x.i }))
      }
      run = []
    }
    for (const { f, i } of list) {
      if (!isSystemFrame(f) || i === selected) { flush(); out.push({ type: 'frame', f, i }) }
      else run.push({ f, i })
    }
    flush()
    return out
  }, [frames, folding, filtering, q, expanded, selected])

  return (
    <Panel id="stack"
      title={all ? `Every thread${stacks ? ` (${stacks.length})` : ''}` : state?.core ? `Stack — thread ${state.thread}` : 'Stack'}
      className="min-h-0 flex-1"
      action={(
        <div className="flex items-center gap-2">
          {onMode && (
            <div className="flex overflow-hidden rounded border text-[10px]">
              {[['thread', 'This thread'], ['all', 'All threads']].map(([m, label]) => (
                <button key={m} onClick={() => onMode(m)}
                  className={`px-1.5 py-0.5 transition ${mode === m
                    ? 'bg-primary/15 font-medium text-primary' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>
                  {label}
                </button>
              ))}
            </div>
          )}
          {all ? (
            <button onClick={copy} title="Copy every stack as text, the way `thread apply all bt` prints it"
              className="flex items-center gap-1 rounded px-1 py-0.5 text-[10px] text-muted hover:bg-surface2 hover:text-fg">
              {copied ? <Icon.Check size={12} /> : <Icon.Copy size={12} />}{copied ? 'Copied' : 'Copy'}
            </button>
          ) : (
            <>
              {onLocals && (
                <button onClick={() => onLocals(!locals)}
                  title="Show every frame's arguments and locals, which is what `bt full` adds to `bt`"
                  className={`rounded border px-1.5 py-0.5 text-[10px] transition ${locals
                    ? 'border-primary/40 bg-primary/15 text-primary' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>
                  full
                </button>
              )}
              <span className="text-[10px] text-muted">{empty ? ''
                : state?.verdict?.depth ? `${frames.length} of ${state.verdict.depth} frames`
                : `${frames.length} frame${frames.length === 1 ? '' : 's'}`}</span>
            </>
          )}
        </div>
      )}
      bodyClass="min-h-0 flex-1 overflow-auto p-0">
      {all ? (
        <AllThreads stacks={stacks} selected={state?.thread} onThread={onThread} />
      ) : empty ? (
        <p className="p-3 text-[11px] text-muted">
          Pick a core file on the left. Its threads and their stacks appear once gdb has read it.
        </p>
      ) : (
        <div className="font-mono text-[11px]">
          <ThreadWaitBanner waitInfo={waitInfo} onThread={onThread} />
          {/* readability toolbar: filter, fold, and jumps to the frames that matter */}
          <div className="sticky top-0 z-10 flex flex-wrap items-center gap-x-3 gap-y-1 border-b bg-surface px-3 py-1.5 text-[10px]">
            <div className="flex items-center gap-1">
              <Icon.Search size={11} className="text-muted" />
              <input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="filter frames"
                className="w-28 bg-transparent text-fg placeholder:text-muted/70 focus:outline-none" />
              {filtering && <button onClick={() => setFilter('')} className="text-muted hover:text-fg" title="clear">✕</button>}
            </div>
            <button onClick={() => setFold((v) => !v)} disabled={locals || filtering}
              title={locals ? 'full mode shows every frame' : filtering ? 'not while filtering' : 'collapse runs of library frames'}
              className={`rounded border px-1.5 py-0.5 transition disabled:opacity-40 ${folding
                ? 'border-primary/40 bg-primary/15 text-primary' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>
              fold library
            </button>
            <div className="ml-auto flex items-center gap-1 text-muted">
              <span className="opacity-70">jump</span>
              {culpritIdx >= 0 && <JumpBtn onClick={() => onSelect(culpritIdx)} active={selected === culpritIdx} title="the frame that is the bug">culprit</JumpBtn>}
              {faultIdx >= 0 && faultIdx !== culpritIdx && <JumpBtn onClick={() => onSelect(faultIdx)} active={selected === faultIdx} title="the frame the faulting address came from">fault</JumpBtn>}
              <JumpBtn onClick={() => gotoOwn(-1)} title="previous own-code frame">▲ own</JumpBtn>
              <JumpBtn onClick={() => gotoOwn(1)} title="next own-code frame">▼ own</JumpBtn>
            </div>
          </div>

          {filtering && (
            <p className="border-b bg-surface2/40 px-3 py-1 text-[10px] text-muted">
              {items.length} of {frames.length} frames matching “{filter.trim()}”
            </p>
          )}

          {items.map((it) => {
            if (it.type === 'band') {
              const libs = [...new Set(it.run.map((x) => libraryOf(x.f.from)).filter(Boolean))]
              const a = it.run[0].f.level, b = it.run[it.run.length - 1].f.level
              return (
                <button key={it.key} onClick={() => toggleBand(it.key)}
                  className="flex w-full items-center gap-2 border-b bg-surface2/30 px-3 py-1 text-left text-muted hover:bg-surface2/60">
                  <span className="w-10 shrink-0" />
                  <Icon.Chevron size={11} className="shrink-0" />
                  <span className="min-w-0 flex-1 truncate italic">
                    {it.run.length} library frames
                    {libs.length > 0 && <span className="not-italic opacity-70"> · {libs.slice(0, 3).join(', ')}</span>}
                  </span>
                  <span className="shrink-0 text-[10px] opacity-70">#{a}–#{b}</span>
                </button>
              )
            }
            if (it.type === 'bandHead') {
              return (
                <button key={it.key} onClick={() => toggleBand(it.key)}
                  className="flex w-full items-center gap-2 border-b bg-surface2/30 px-3 py-0.5 text-left text-muted hover:bg-surface2/60">
                  <span className="w-10 shrink-0" />
                  <Icon.Chevron size={11} className="shrink-0 rotate-90" />
                  <span className="flex-1 italic">{it.count} library frames — hide</span>
                </button>
              )
            }
            const { f, i } = it
            const sys = isSystemFrame(f)
            return (
              <div key={`${f.level}-${i}`}>
                <button ref={i === selected ? selRef : null} onClick={() => onSelect(i)}
                  className={`flex w-full items-baseline gap-2 border-b px-3 py-1 text-left ${
                    i === selected ? 'bg-primary/10' : 'hover:bg-surface2/60'}`}>
                  <span className="w-10 shrink-0 tabular-nums text-muted">#{f.level}</span>
                  <span className={`min-w-0 flex-1 break-all ${sys ? 'text-muted' : 'text-fg'}`} title={f.func}>
                    {f.func || '??'}
                    {f.repeat > 1 && (
                      // The count shown is the *stack's*, not the window's, whenever the analysis
                      // has one — a pane holding 200 of 1,085 frames sees a cycle repeat 39 times
                      // and the whole stack sees it repeat 212, and two numbers on one screen that
                      // disagree is worse than either alone.
                      <span className="ml-2 rounded bg-warning/20 px-1 text-[10px] text-warning"
                        title={cycleTotal(state, f) !== f.repeat
                          ? `${f.repeat} times in the frames loaded here; ${cycleTotal(state, f)} in the whole stack`
                          : `${f.repeat} consecutive copies of this cycle`}>
                        ×{cycleTotal(state, f)}
                      </span>
                    )}
                  </span>
                  <span className="shrink-0 text-[10px] text-muted">{sourceOf(f)}</span>
                </button>
                {locals && (i < FULL_WINDOW
                  ? <FrameLocals vars={frameVars?.[String(f.level)]} />
                  : i === FULL_WINDOW
                    ? <p className="border-b px-3 py-1 pl-14 text-[10px] text-muted">
                        locals stop here — gdb reads them one frame at a time, so `full` covers the
                        first {FULL_WINDOW} frames. Select a frame to see all of its state.
                      </p>
                    : null)}
              </div>
            )
          })}
          {filtering && items.length === 0 && (
            <p className="px-3 py-3 text-[10px] text-muted">No frame matches “{filter.trim()}”.</p>
          )}
          {more && !filtering && (
            <div className="p-2">
              <Button variant="outline" size="sm" disabled={!!busy} onClick={onMore}>
                Load {FRAME_WINDOW} more frames
              </Button>
            </div>
          )}
        </div>
      )}
    </Panel>
  )
}

// JumpBtn is one of the backtrace toolbar's navigation chips — jump to the culprit, the fault
// frame, or the next/previous frame that belongs to the program rather than a system library.
function JumpBtn({ onClick, title, active, children }) {
  return (
    <button onClick={onClick} title={title}
      className={`rounded border px-1 py-0.5 transition ${active
        ? 'border-primary/40 bg-primary/15 text-primary' : 'border-transparent hover:bg-surface2 hover:text-fg'}`}>
      {children}
    </button>
  )
}

// ThreadWaitBanner is the one thing a debugger cannot do on its own: say that the thread you are
// reading was blocked on a lock another thread held, and name that thread. It reads the InnoDB
// lock-wait graph from the Server-state pass (so it appears once that has been read) and sits at the
// top of the stack — a thread parked in `lock_wait_suspend_thread` is a dead end on its own, and
// this turns it into "go look at thread N", one click away. It shows both directions: what this
// thread waited on, and what was queued behind it when it was the one holding the lock.
function ThreadWaitBanner({ waitInfo, onThread }) {
  if (!waitInfo) return null
  const { waitingOn, blocking } = waitInfo
  const Peer = ({ p }) => (
    p.thread
      ? <button onClick={() => onThread?.(String(p.thread))} className="font-mono text-accent hover:underline" title="open this thread's stack">thread {p.thread}</button>
      : <span className="font-mono text-muted">trx {p.trxId}</span>
  )
  return (
    <div className="space-y-1 border-b p-2 font-sans">
      {waitingOn && (
        <div className="rounded-md border border-[color:var(--status-warn)]/40 bg-[color:var(--status-warn)]/10 px-2.5 py-1.5 text-[11px] leading-snug">
          <span className="font-medium text-[color:var(--status-warn)]">Blocked.</span>{' '}
          This thread was waiting on a lock held by <Peer p={waitingOn} />
          {waitingOn.account && <span className="text-muted"> ({waitingOn.account})</span>}.
          {waitingOn.query && (
            <div className="mt-0.5 truncate font-mono text-[10px] text-muted" title={waitingOn.query}>
              holder was running: {waitingOn.query}
            </div>
          )}
        </div>
      )}
      {blocking.length > 0 && (
        <div className="rounded-md border border-[color:var(--status-crit)]/40 bg-[color:var(--status-crit)]/10 px-2.5 py-1.5 text-[11px] leading-snug">
          <span className="font-medium text-[color:var(--status-crit)]">
            Blocking {blocking.length} thread{blocking.length === 1 ? '' : 's'}.
          </span>{' '}
          Queued behind a lock this thread holds:{' '}
          {blocking.map((p, i) => (
            <span key={i}>{i > 0 && ', '}<Peer p={p} />{p.account && <span className="text-muted"> ({p.account})</span>}</span>
          ))}.
        </div>
      )}
    </div>
  )
}

// FrameLocals is the `full` of `bt full`, under the frame it belongs to.
//
// Values are clipped here rather than wrapped: this is the view you scroll to find which frame was
// holding the bad value, and one std::string printed in full is forty lines of allocator
// boilerplate between you and the next frame. The full text is in the row's title, and the panel
// on the right opens it properly.
export function FrameLocals({ vars }) {
  if (!vars) {
    return <p className="border-b px-3 py-1 pl-14 text-[10px] text-muted">reading this frame&apos;s locals…</p>
  }
  if (vars.length === 0) {
    return <p className="border-b px-3 py-1 pl-14 text-[10px] text-muted">no arguments or locals here</p>
  }
  return (
    <div className="space-y-0.5 border-b bg-surface2/40 px-3 py-1 pl-14 text-[10px]">
      {vars.map((v) => (
        <div key={v.name} className="flex gap-2">
          <span className="w-6 shrink-0 text-muted opacity-70">{v.arg ? 'arg' : 'var'}</span>
          <span className="shrink-0 text-fg">{v.name}</span>
          <span className="min-w-0 flex-1 truncate text-muted" title={v.value}>
            {valueSummary(v.value) ? `"${valueSummary(v.value)}"` : v.value}
          </span>
        </div>
      ))}
    </div>
  )
}

// AllThreads is `thread apply all bt`, folded.
//
// The command prints one stack per thread, which on a real core is sixty stacks and most of them
// are the same stack: every idle worker in a pool is parked in the same wait, printed over and
// over. So identical stacks are grouped into one entry with its threads listed next to it, the
// thread that took the signal comes first, and the biggest groups come next — because a group of
// forty threads all in the same place is itself a finding, and it is invisible in the wall of
// text the command produces.
export function AllThreads({ stacks, selected, onThread }) {
  const groups = useMemo(() => groupThreadStacks(stacks || []), [stacks])
  if (!stacks) {
    return (
      <p className="p-3 text-[11px] text-muted">
        Reading every thread&apos;s stack — one request per thread, so this takes a moment on a
        core with sixty of them.
      </p>
    )
  }
  if (stacks.length === 0) {
    return <p className="p-3 text-[11px] text-muted">Open a core file to see its threads.</p>
  }
  return (
    <div className="divide-y font-mono text-[11px]">
      {groups.map((g) => <ThreadGroup key={g.sig} group={g} selected={selected} onThread={onThread} />)}
    </div>
  )
}

export function ThreadGroup({ group, selected, onThread }) {
  // The signalled thread's stack is the one anybody opened this view to read, so it is the one
  // that starts open. The rest are a line each until asked for.
  const [open, setOpen] = useState(!!group.signal)
  const st = group.stack
  const frames = st.frames || []
  const top = frames.find((f) => !isSystemFrame(f)) || frames[0]
  return (
    <div className={group.signal ? 'bg-danger/5' : ''}>
      <button onClick={() => setOpen((v) => !v)}
        className="flex w-full items-baseline gap-2 px-3 py-1.5 text-left hover:bg-surface2/60">
        <Icon.Chevron size={12} className={`shrink-0 text-muted transition-transform ${open ? '' : '-rotate-90'}`} />
        <span className="shrink-0 tabular-nums text-muted">
          {group.threads.length === 1 ? `#${st.thread}` : `${group.threads.length}×`}
        </span>
        {group.signal && <Badge tone="danger">took the signal</Badge>}
        <span className="min-w-0 flex-1 truncate text-fg" title={top?.func}>{shortFunc(top?.func)}</span>
        <span className="shrink-0 text-[10px] text-muted">{st.depth || frames.length} frames</span>
      </button>
      {open && (
        <div className="bg-surface2/30 pb-1">
          <div className="flex flex-wrap gap-1 px-3 pb-1 pl-7">
            {group.threads.map((t) => (
              <button key={t.thread} onClick={() => onThread?.(t.thread)}
                title={`${t.target || ''}${t.name ? ` — ${t.name}` : ''} · read this thread's whole stack`}
                className={`rounded px-1.5 py-0.5 text-[10px] transition ${t.thread === selected
                  ? 'bg-primary/20 text-primary' : 'bg-surface text-muted hover:text-fg'}`}>
                #{t.thread}{t.name ? ` ${t.name}` : ''}
              </button>
            ))}
          </div>
          {frames.map((f, i) => (
            <div key={`${f.level}-${i}`} className="flex items-baseline gap-2 px-3 py-0.5 pl-7">
              <span className="w-8 shrink-0 tabular-nums text-muted">#{f.level}</span>
              <span className={`min-w-0 flex-1 truncate ${isSystemFrame(f) ? 'text-muted' : 'text-fg'}`}
                title={f.func}>
                {shortFunc(f.func)}
                {f.repeat > 1 && <span className="ml-2 rounded bg-warning/20 px-1 text-[10px] text-warning">×{f.repeat}</span>}
              </span>
              <span className="shrink-0 text-[10px] text-muted">{sourceOf(f)}</span>
            </div>
          ))}
          {st.more && (
            <p className="px-3 py-1 pl-7 text-[10px] text-muted">
              deeper frames not loaded — open this thread to read the rest of it
            </p>
          )}
          {st.error && <p className="px-3 py-1 pl-7 text-[10px] text-danger">{st.error}</p>}
        </div>
      )}
    </div>
  )
}

// cycleTotal is how many times this collapsed row's cycle runs in the whole stack, falling back to
// the count within the frames actually loaded when there is no analysis to ask.
function cycleTotal(state, frame) {
  const v = state?.verdict
  if (v?.repeats && v.cycle?.some((fn) => frame.func?.startsWith(fn))) return v.repeats
  return frame.repeat
}

// SourceView shows the code the selected frame is standing on — the WHOLE file, scrolled to the
// frame's line.
//
// This is the pane that answers "why", and it exists because a file and a line number are not an
// explanation on their own — `temptable/table.h:190` tells you nothing until you can see that the
// line is `return m_rows.size();` and the frame's `this` is 0x0. It needs the *-debugsource
// package, which installs the code to exactly the path the debug symbols record, so no path
// mapping is involved and a missing pane means a missing package.
//
// It used to show a window of twenty-nine lines around the frame, and scrolling stopped at the
// edges of it. That is the wrong shape for the question being asked: you scroll up to see what the
// function was handed, down to see what it does with it, and past both to the function above — and
// a pane that stops mid-file reads as broken rather than as bounded. The server sends the file
// (app/gdbcore.go), capped only by a size no source file reaches.
//
// Maximize it (the button in the header) to read it as a file rather than through a 16-line slot.
export function SourceView({ source, frame }) {
  const hasLoc = !!frame?.file && !!frame?.line
  // Reveal the line the frame is on. It is somewhere in the middle of a whole file now, so this
  // is the difference between a source pane and a source file: without it you get line 1 of
  // fts0que.cc and a scrollbar.
  const marker = useRef(null)
  useEffect(() => {
    const el = marker.current
    if (!el) return
    // scrollIntoView would be the obvious call and it is the wrong one: it scrolls *every*
    // scrollable ancestor, the window included, so clicking a frame quietly scrolled the page and
    // took the verdict — which is the thing worth reading — off the top of the screen. Only this
    // pane should move, so the scroll box is found and moved by hand.
    let box = el.parentElement
    while (box && !/auto|scroll/.test(getComputedStyle(box).overflowY)) box = box.parentElement
    if (!box) return
    box.scrollTop += el.getBoundingClientRect().top - box.getBoundingClientRect().top - box.clientHeight / 2
  }, [source?.file, source?.line, source?.from])
  const count = source?.lines?.length || 0
  return (
    <Panel id="source" title={hasLoc ? sourceOf(frame) : 'Source'} className="h-64 shrink-0"
      action={frame?.file && (
        // The path shown is where the file actually *is* on the node once it was found, because
        // that is the one somebody reading along in their own terminal can open. What the debug
        // information recorded — which is frequently not openable at all — stays in the tooltip.
        <span className="truncate font-mono text-[10px] text-muted" title={source?.path || frame.file}>
          {count > 0 && <span className="tabular-nums">{`${count.toLocaleString()} lines · `}</span>}
          {(source?.path || frame.file).replace(/^.*\/percona-server-[^/]*\//, '')}</span>
      )}
      bodyClass="min-h-0 flex-1 overflow-auto p-0">
      {!frame ? (
        // Nothing is selected yet: saying the frame "was compiled without debug information"
        // before there is a frame blamed a build for an empty page.
        <p className="p-3 text-[11px] text-muted">Pick a core, then a frame in the stack: its source is shown here.</p>
      ) : !hasLoc ? (
        <p className="p-3 text-[11px] text-muted">
          This frame has no source location{frame?.from ? <> — it is in <span className="font-mono">{libraryOf(frame.from)}</span>,
            which has no debug information on this node</> : ' — it was compiled without debug information'}.
          Pick a frame that shows a <span className="font-mono">file:line</span>.
        </p>
      ) : source?.error ? (
        // The path in the debug information is the *compiler's*, and it is usually not a path on
        // this node — see gdbSourceCandidates in app/gdbcore.go. When the search comes back empty
        // the reason is the useful part, so it is shown as prose rather than as a failure.
        <div className="space-y-1 p-3 text-[11px] text-muted">
          <p>{source.error}</p>
          <p className="break-all font-mono text-[10px] opacity-70">{frame.file}</p>
        </div>
      ) : !source?.lines ? (
        <p className="p-3 text-[11px] text-muted">Reading {sourceOf(frame)}…</p>
      ) : (
        <div className="font-mono text-[11px] leading-[1.45]">
          {source.lines.map((ln, i) => {
            const n = source.from + i
            const here = n === source.line
            return (
              // content-visibility lets the browser skip layout and paint for the lines that are
              // off screen, which is what makes a whole file cheap: the rows are one line each and
              // exactly 16px tall, so the intrinsic size is right and the scrollbar and
              // scrollIntoView both land where they would without it. Measured on a 40,000-line
              // file: 414ms to lay out without it, 132ms with.
              <div key={n} ref={here ? marker : null}
                className={`flex w-max min-w-full [content-visibility:auto] [contain-intrinsic-size:auto_16px] ${here ? 'bg-warning/20' : ''}`}>
                <span className={`sticky left-0 z-10 w-12 shrink-0 select-none border-r px-2 text-right ${
                  here ? 'bg-warning/20 font-semibold text-warning' : 'bg-surface text-muted'}`}>{n}</span>
                <pre className="whitespace-pre px-2 text-fg">{ln || ' '}</pre>
              </div>
            )
          })}
          {source.truncated && (
            <p className="border-t px-3 py-2 text-[11px] text-muted">
              This file is larger than the pane will read and is cut off here. Everything above is
              the file as it is on the node.
            </p>
          )}
        </div>
      )}
    </Panel>
  )
}

// ---------------------------------------------------------------- right column

// FrameVars is the selected frame's state, and every value in it can be opened.
//
// A printed value is where the panel used to stop, and it is where the question usually starts.
// `thd = 0x7f1c000a2e00` is not an answer — the answer is what is *in* that THD, and gdb has
// always been able to say: a variable object walks a value one level at a time, which is how a
// pointer becomes the object it points at and a struct becomes its fields. Each row here carries
// the expression that reads it, so opening a member, watching it, or pasting it into the console
// are the same click.
//
// Values are printed raw because gdb's Python pretty-printers are off (auto-load is how a mounted
// directory becomes code execution), so a std::string arrives as its allocator internals. The
// readable part — the quoted text inside — is pulled out and shown first; the rest stays, because
// on a crash stack the internals are sometimes exactly what is wrong.
export function FrameVars({ vars, frame, onExpand, onWatch }) {
  const args = (vars || []).filter((v) => v.arg)
  const locals = (vars || []).filter((v) => !v.arg)
  return (
    <Panel id="vars" title="Frame" className="shrink-0" bodyClass="max-h-72 overflow-auto p-3">
      {!frame ? (
        <p className="text-[11px] text-muted">No frame selected.</p>
      ) : (
        <div className="space-y-2 text-[11px]">
          <p className="break-all font-mono text-fg">{frame.func || '??'}</p>
          <p className="font-mono text-[10px] text-muted">
            {frame.addr}{sourceOf(frame) && <> · {sourceOf(frame)}</>}
            {frame.from && <> · {libraryOf(frame.from)}</>}
          </p>
          {vars === null ? (
            <p className="text-muted">Reading this frame&apos;s arguments and locals…</p>
          ) : vars.length === 0 ? (
            <p className="text-muted">
              No arguments or locals here. That is normal for a frame in a library, and for every
              frame when the executable has no separate debug symbols installed.
            </p>
          ) : null}
          <VarGroup label="Arguments" vars={args} onExpand={onExpand} onWatch={onWatch} />
          <VarGroup label="Locals" vars={locals} onExpand={onExpand} onWatch={onWatch} />
        </div>
      )}
    </Panel>
  )
}

export function VarGroup({ label, vars, onExpand, onWatch }) {
  if (!vars || vars.length === 0) return null
  return (
    <div>
      <p className="mb-1 text-[10px] uppercase tracking-wide text-muted">{label}</p>
      <ul className="space-y-0.5">
        {vars.map((v) => (
          <VarNode key={v.name} node={{ ...v, expr: v.expr || v.name }}
            onExpand={onExpand} onWatch={onWatch} />
        ))}
      </ul>
    </div>
  )
}

// VarNode is one value, and — when there is something inside it — the way in.
//
// Children are fetched on the first open and kept, because a core file is a dead process: what is
// in that struct cannot change while you are reading it, so re-reading on every toggle would be
// round trips for nothing.
export function VarNode({ node, depth = 0, onExpand, onWatch }) {
  const [open, setOpen] = useState(false)
  const [kids, setKids] = useState(null)
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const openable = !!node.expr && !!onExpand && (node.children > 0 || canExpand(node))

  const toggle = () => {
    if (!openable) return
    if (open) { setOpen(false); return }
    setOpen(true)
    if (kids || loading) return
    setLoading(true)
    setError('')
    Promise.resolve(onExpand(node.expr))
      .then((list) => setKids(list || []))
      // gdb's own message is the useful one here: "Cannot access memory at address 0x0" on a
      // crash stack is not a failed request, it is the diagnosis.
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false))
  }

  const text = valueSummary(node.value)
  return (
    <li>
      <div className="group flex items-start gap-1" style={{ paddingLeft: depth * 12 }}>
        <button onClick={toggle} disabled={!openable} aria-label={openable ? 'Open this value' : undefined}
          className={`mt-[3px] shrink-0 ${openable ? 'text-muted hover:text-fg' : 'cursor-default opacity-0'}`}>
          <Icon.Chevron size={11} className={`transition-transform ${open ? '' : '-rotate-90'}`} />
        </button>
        <button onClick={toggle} title={node.type || node.expr}
          className={`shrink-0 font-mono ${openable ? 'text-fg hover:text-primary' : 'cursor-default text-fg'}`}>
          {node.name}
        </button>
        <span className="min-w-0 flex-1 break-all font-mono text-muted" title={node.value}>
          {text && <span className="text-fg">&quot;{text}&quot;</span>}
          {text ? <span className="opacity-60"> {clipValue(node.value)}</span> : clipValue(node.value)}
        </span>
        {onWatch && node.expr && (
          <button onClick={() => onWatch(node.expr)} title="Watch this expression"
            className="shrink-0 text-muted opacity-0 transition group-hover:opacity-100 hover:text-primary">
            <Icon.Plus size={11} />
          </button>
        )}
      </div>
      {open && (
        <ul className="space-y-0.5">
          {loading && (
            // Not a spinner's worth of waiting: opening a value makes gdb read the whole type out
            // of a gigabyte of debug information, and the first one in a session is routinely
            // three quarters of a minute. Saying so is the difference between waiting and
            // clicking again.
            <li className="py-0.5 text-[10px] text-muted" style={{ paddingLeft: (depth + 1) * 12 }}>
              reading… gdb expands the whole type the first time it is asked, which is slow on a
              server binary
            </li>
          )}
          {error && <li className="py-0.5 text-[10px] text-danger" style={{ paddingLeft: (depth + 1) * 12 }}>{error}</li>}
          {kids && kids.length === 0 && !error && (
            <li className="py-0.5 text-[10px] text-muted" style={{ paddingLeft: (depth + 1) * 12 }}>
              nothing inside this one
            </li>
          )}
          {(kids || []).map((k, i) => (
            <VarNode key={`${k.name}-${i}`} node={k} depth={depth + 1} onExpand={onExpand} onWatch={onWatch} />
          ))}
        </ul>
      )}
    </li>
  )
}

// clipValue keeps one row one row. The whole value is in the title and one click away in the
// children; a std::string's 300 characters of allocator internals pushing the next variable off
// the panel is not a reason to scroll.
const VALUE_CLIP = 140
export function clipValue(v) {
  const value = v || ''
  return value.length > VALUE_CLIP ? `${value.slice(0, VALUE_CLIP)}…` : value
}

export function EvaluateBox({ value, onChange, onAdd, watches, onRemove }) {
  return (
    <Panel id="evaluate" title="Evaluate" className="shrink-0">
      <div className="flex gap-1">
        <input aria-label="Watch expression" className={inputCls} placeholder="node->type"
          value={value} onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => { if (e.key === 'Enter') onAdd() }} />
        <Button aria-label="Add the watch expression" size="sm" variant="outline" onClick={onAdd}><Icon.Plus size={14} /></Button>
      </div>
      <div className="mt-2 space-y-1">
        {(watches || []).map((wv) => (
          <div key={wv.expr} className="group flex items-start gap-2 text-[11px]">
            <span className="shrink-0 font-mono text-fg">{wv.expr}</span>
            <span className={`min-w-0 flex-1 whitespace-pre-wrap break-all font-mono ${wv.error ? 'text-danger' : 'text-muted'}`}>
              {wv.error || wv.value}</span>
            <button aria-label={`Stop watching ${wv.expr}`} onClick={() => onRemove(wv.expr)} className="shrink-0 text-muted opacity-0 group-hover:opacity-100 hover:text-danger">
              <Icon.Close size={12} />
            </button>
          </div>
        ))}
      </div>
      <p className="mt-2 text-[10px] text-muted">
        Expressions are read in the selected frame and re-read when you change frames. A core file is
        a dead process, so nothing here can run the program's code.
      </p>
    </Panel>
  )
}

// ConsoleBox is the escape hatch: anything the panels do not cover, said to gdb directly.
//
// The tick is not ceremony. gdb is a programmable debugger — `shell` is a root shell on the node,
// `python` is an interpreter, `source` loads a script — and none of those is part of reading a
// stack. They are refused until somebody says otherwise, and the session log records it when they
// are used.
export function ConsoleBox({ value, onChange, onRun, output, busy, allowShell, onAllowShell }) {
  return (
    <Panel id="console" title="gdb console" className="shrink-0">
      <div className="flex gap-1">
        <input aria-label="gdb command" className={`${inputCls} font-mono`} placeholder="info sharedlibrary"
          value={value} onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => { if (e.key === 'Enter') onRun() }} />
        <Button aria-label="Run" size="sm" variant="outline" disabled={!!busy} onClick={onRun}>
          <Icon.Play size={14} />
        </Button>
      </div>
      {output && (
        <pre className="mt-2 max-h-48 overflow-auto whitespace-pre-wrap break-all rounded bg-surface2 p-2 font-mono text-[10px] text-muted">
          {output}
        </pre>
      )}
      <label className="mt-2 flex items-start gap-2 text-[11px] text-muted">
        <input type="checkbox" className="mt-0.5" checked={!!allowShell}
          onChange={(e) => onAllowShell(e.target.checked)} />
        <span>
          Allow shell commands — <span className="font-mono">shell</span>,{' '}
          <span className="font-mono">python</span> and <span className="font-mono">source</span> then
          <span className="font-medium text-fg"> run as root</span> on this node.
        </span>
      </label>
    </Panel>
  )
}
