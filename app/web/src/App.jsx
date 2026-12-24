import { Fragment, memo, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useAuth } from './auth/AuthProvider.jsx'
import { PageVisibleProvider } from './lib/usePolling.jsx'
import { RefreshProvider, runAll } from './lib/useRefresh.jsx'
import { hashPage, pageAddress, returnAddress, isCanonicalHash, DIAGNOSE_PAGES, rememberDiagnosePage, hashTarget, withTarget } from './lib/route.js'
import { EMBEDDED, loadSplit, saveSplit, clampRatio, paneSrc } from './lib/panes.js'
import DiagnoseTabs from './components/DiagnoseTabs.jsx'
import PageHead from './components/PageHead.jsx'
import { useTheme, THEMES } from './theme/ThemeProvider.jsx'
import { SettingsProvider, useSettings } from './settings/SettingsProvider.jsx'
import { Icon } from './components/Icons.jsx'
import { DockerNotice, DOCKER_EVENT } from './components/DockerNotice.jsx'
import { followNotifications } from './lib/notifStream.js'
import { Button } from './components/ui.jsx'
import { TerminalProvider } from './terminal/TerminalProvider.jsx'
import { SessionProvider, useSession } from './session/SessionProvider.jsx'
import SessionPanel from './components/SessionPanel.jsx'
import ShareDialog from './components/ShareDialog.jsx'
import { MirrorRecorder, MirrorView } from './session/Mirror.jsx'
import { WorkspaceDrawing } from './session/DrawLayer.jsx'
import { BrowserProvider } from './browser/BrowserProvider.jsx'
import { DockProvider, DockArea, DockMenu, useDock, useDockExtra } from './dock/Dock.jsx'
import { FilesProvider } from './dock/Files.jsx'
import { UploadsProvider } from './dock/Uploads.jsx'
import { pageMeta, NotFoundPage } from './components/NotFound.jsx'
import { IconRail, Breadcrumb, CrumbProvider, Presence, crumbsFor } from './components/Shell.jsx'
import { openStackInDesigner, newStackFromTemplate } from './lib/stackNav.js'
import { searchItems, stackNodes, GROUPS } from './lib/search.js'
import { paletteCommands } from './lib/commands.js'
import { pageCommandsFor, runPageCommand, onPageCommands } from './lib/pageCommands.js'
import { CARD_TYPES } from './components/scratch/Cards.jsx'
import { sendToScratchboard } from './lib/scratch/bus.js'
import { stackApi, templateApi } from './lib/stackApi.js'
import { getSharedTarget, setSharedTarget, investigate } from './lib/sharedTarget.js'
import { NODE_TOOLS, toolAddress } from './lib/nodeTools.js'
import { engineOf } from './lib/engines.js'
import { Avatar, fullName } from './components/Avatar.jsx'
import { ProfileDialog } from './components/ProfileFields.jsx'
import { notifApi, notifStack, openNotifDump, withNotification } from './lib/notifApi.js'
import { Time } from './lib/time.js'
import WhatsNew, { useWhatsNew } from './components/WhatsNew.jsx'
import { ShortcutSheet, typingIn } from './components/Shortcuts.jsx'
import { UpdateCheckButton } from './components/UpdateCheck.jsx'

import OperatorSummary from './pages/OperatorSummary.jsx'
import K8sStates from './pages/K8sStates.jsx'
import StackDesigner from './pages/StackDesigner.jsx'
import DataGenerator from './pages/DataGenerator.jsx'
import QueryRunner from './pages/QueryRunner.jsx'
import DatabaseExplorer from './pages/DatabaseExplorer.jsx'
import Benchmark from './pages/Benchmark.jsx'
import PacketInspector from './pages/PacketInspector.jsx'
import OperatorDebugger from './pages/OperatorDebugger.jsx'
import CoreDumpAnalyzer from './pages/CoreDumpAnalyzer.jsx'
import SampleCode from './pages/SampleCode.jsx'
import StalkSummary from './pages/StalkSummary.jsx'
import CaseAnalysis from './pages/CaseAnalysis.jsx'
import LogSummary from './pages/LogSummary.jsx'
import FTDCSummary from './pages/FTDCSummary.jsx'
import Settings from './pages/Settings.jsx'
import Api from './pages/Api.jsx'
import Profile from './pages/Profile.jsx'
import Kanban from './pages/Kanban.jsx'
import Scratchboard from './pages/Scratchboard.jsx'
import { showExperimental, visible } from './lib/experimental.js'

// Pages that draw their own title (an h1): the rest get PageHead from their NAV entry, so every
// page has exactly one. The Diagnose tools share the workspace's (components/DiagnoseTabs.jsx).
const OWN_TITLE = new Set(['stack-designer', ...DIAGNOSE_PAGES])

// The page a plain link to DBCanvas opens on: the stacks, which are what most visits are for.
export const HOME_PAGE = 'stack-designer'

// Exported for the smoke suite: the tags on these entries are what an installation
// with EXPERIMENTAL off never sees, and a tag is easy to lose in an edit.
export const NAV = [
  // fill: the canvas takes the main area's height. bare: it draws to the edges, with no
  // padding round it — a diagram wants all the room there is.
  { id: 'stack-designer', label: 'Database Stacks', icon: 'Stacks', page: StackDesigner, fill: true, bare: true, hint: 'Design & deploy stacks' },
  // fill: a board is columns side by side, as tall as the window (pages/Kanban.jsx).
  { id: 'kanban', label: 'Kanban', icon: 'Kanban', page: Kanban, fill: true, hint: 'Boards of cards — plan and track the work' },
  // fill: a canvas, as tall as the window. Nothing on it is saved — see pages/Scratchboard.jsx.
  { id: 'scratchboard', label: 'Scratchboard', icon: 'Pencil', page: Scratchboard, fill: true, hint: 'A disposable canvas for notes, conversions and inspecting what you paste — certificates, Secrets, JSON/YAML, GTID sets, timestamps. Temporary unless you choose to keep a board' },
  { id: 'data-generator', label: 'Data Generator', icon: 'Table', page: DataGenerator, short: 'Fill a table with realistic test data', hint: 'Generate test data for stack tables' },
  // Beside the Query Runner deliberately, and doing the opposite job: that page runs
  // one statement many times to see what contention does, this one runs many
  // statements once to see what the data says. fill: an IDE layout wants the height
  // of the workspace rather than the height of its own content — see <main> below.
  { id: 'database-explorer', label: 'Database Explorer', icon: 'Explorer', page: DatabaseExplorer, fill: true, hint: 'Browse schemas, collections and keys; run SQL, MongoDB queries and Valkey commands; inspect results as tables, documents or charts' },
  { id: 'queryrun', label: 'Query Runner', icon: 'Database', page: QueryRunner, short: 'Run sessions against each other and watch who waits for whom', hint: 'Contention experiments: sessions, start and stop rules, a timeline' },
  { id: 'benchmark', label: 'Benchmark', icon: 'Monitor', page: Benchmark, short: 'OLTP and OLAP throughput and latency', hint: 'OLTP/OLAP/RW/RO throughput + latency' },
  { id: 'sample-code', label: 'Sample Client Code', icon: 'Terminal', page: SampleCode, short: 'Runnable client code for a deployment', hint: 'Runnable client code for a deployment on your canvas — pick an endpoint, a language and a driver, and DBCanvas installs what it needs and runs it' },
  { id: 'packet-inspector', label: 'Packet Inspector', icon: 'Packet', page: PacketInspector, short: 'tcpdump on a node, decoded', hint: 'tcpdump on a database node, decoded packet by packet — MySQL, PostgreSQL, MongoDB, Valkey' },
  // fill: a workspace of panes, with its own log strip at the foot.
  { id: 'operator-debugger', label: 'Operator Debugger', icon: 'Bug', page: OperatorDebugger, fill: true, short: 'What an operator does, pass by pass', hint: 'What a Kubernetes operator does with a cluster, pass by pass, and why: watch it, trace it, or step through its code' },
  { id: 'core-dump', label: 'Core Dump Analyzer', icon: 'CoreDump', page: CoreDumpAnalyzer, short: 'Threads and stacks from a core dump', hint: "Read a crashed server's core dump — threads, stack and arguments, without touching the server" },
  // A case: every piece of evidence about one incident, from every node, on one board and one clock.
  { id: 'case-analysis', label: 'Investigations', icon: 'Folder', page: CaseAnalysis, short: 'All the evidence about one incident', hint: 'Every piece of evidence about one incident — captures, logs and dumps from every node — on one board and one clock' },
  { id: 'stalk-summary', label: 'Stalk Summary', icon: 'Trigger', page: StalkSummary, short: 'Charts from a pt-stalk archive', hint: 'Charts from a pt-stalk archive' },
  { id: 'log-summary', label: 'Log Summary', icon: 'Logs', page: LogSummary, short: 'Several nodes\' logs on one timeline', hint: "Several nodes' logs on one timeline — the good, the warning and the bad" },
  { id: 'ftdc-summary', label: 'MongoDB Diagnosis', icon: 'Timeline', page: FTDCSummary, short: 'Diagnostic data and logs, read together', hint: "MongoDB's diagnostic.data (FTDC) and logs, for one process or a whole cluster: what happened, what caused what, and every metric to check it against" },
  { id: 'operator-summary', label: 'Operator Summary', icon: 'Kubernetes', page: OperatorSummary, short: 'A cluster-dump, distilled', hint: 'A pt-k8s-debug-collector cluster-dump, distilled — what is not running, and what the operator says about it' },
  // Beside Operator Summary deliberately: that page reads a capture of a cluster after the
  // fact, this one watches a live one. Same subject, opposite tense.
  // fill: this page is a board with a rail beside it, so it wants the height of the
  // workspace rather than the height of its own content — see <main> below.
  { id: 'k8s-states', label: 'Kubernetes States', icon: 'K8sStates', page: K8sStates, short: 'Every object in a cluster, live', fill: true, hint: 'A live board of every object in a Kubernetes cluster — red for what is broken, lit for what just changed' },
  { id: 'api', label: 'API', icon: 'Code', page: Api, hint: 'Every endpoint, and the tokens that authenticate against them' },
  // You: name and avatar (what a shared session's guests see), and API tokens. Settings is how the app behaves.
  { id: 'profile', label: 'Profile', icon: 'User', page: Profile, hint: 'Your name, avatar and API tokens' },
  { id: 'settings', label: 'Settings', icon: 'Settings', page: Settings, hint: 'How DBCanvas looks and behaves for you, and how this installation is run' },
]

// App mounts the providers and Workspace is what lives inside them. They are two
// components rather than one because a component cannot use a context it renders itself.
export default function App({ onSessionEnded }) {
  // SessionProvider sits above the terminals: in a shared session a terminal is the
  // session's, not this browser's (terminal/TerminalProvider.jsx).
  return (
    <SettingsProvider>
      <SessionProvider>
        {/* The working surfaces — terminals, node web UIs, file managers — are tabs of the
            dock under the page (dock/Dock.jsx), listed in the top bar. Nothing floats. */}
        <DockProvider>
          <TerminalProvider>
            {/* Node web UIs, through this port (browser/BrowserProvider.jsx). */}
            <BrowserProvider>
              <FilesProvider>
                {/* Copies onto nodes, each a card in the corner with its progress (dock/Uploads.jsx). */}
                <UploadsProvider>
                  <Workspace onSessionEnded={onSessionEnded} />
                </UploadsProvider>
              </FilesProvider>
            </BrowserProvider>
          </TerminalProvider>
        </DockProvider>
      </SessionProvider>
    </SettingsProvider>
  )
}

// A shared-session guest acts as the host but never reaches the host's account: these
// pages are the host's own (their settings, their API tokens, their profile), and the
// server refuses what they would do (app/share.go), so they are not offered.
const GUEST_HIDDEN = new Set(['settings', 'api', 'profile'])

// openPage is the one navigation rule: show the page, and keep it. A page is opened once and
// reused; the list is the pages opened so far, in the order they were
// first opened, so every one stays mounted — its scroll position, filters and work in flight
// survive going elsewhere — and there is never a second copy of one. Exported for the render
// checks.
export function openPage(opened, id) {
  return opened.includes(id) ? opened : [...opened, id]
}

function Workspace({ onSessionEnded }) {
  const { user, logout, guest } = useAuth()
  const session = useSession()
  const { settings, save: saveSettings, system } = useSettings()
  // One filtered list, and everything downstream reads it: the rail, the breadcrumb, the
  // pages that mount, and the command palette. A hidden page is therefore not reachable by
  // #hash either — it is a not-found page — which is the point of hiding it.
  const nav = visible(NAV, showExperimental(system))
    .filter((n) => !guest || !GUEST_HIDDEN.has(n.id))

  const dock = useDock()
  const [active, setActive] = useState(() => hashPage() || HOME_PAGE)
  const [opened, setOpened] = useState(() => [hashPage() || HOME_PAGE])
  const [paletteOpen, setPaletteOpen] = useState(false)
  // What each page says it has open, for the breadcrumb (components/Shell.jsx useCrumbs).
  const [own, setOwn] = useState({})
  const crumbSetters = useRef({})
  const crumbSetterFor = (id) => (crumbSetters.current[id] ??= (v) => setOwn((o) => ({ ...o, [id]: v })))

  const open = useCallback((id) => {
    setOpened((o) => openPage(o, id))
    setActive(id)
  }, [])

  // The second pane (lib/panes.js): DBCanvas again, in a frame beside this one, on a page of
  // its own. This app only places it; what it shows is its own business. Not in the pane
  // itself, and not for a guest, whose access is this tab's session.
  const canSplit = !EMBEDDED && !guest
  const [split, setSplit] = useState(() => (canSplit ? loadSplit() : { on: false, address: '', ratio: 50 }))
  const frame = useRef(null)
  const paneHash = () => { try { return frame.current?.contentWindow?.location.hash || '' } catch { return '' } }
  useEffect(() => { if (canSplit) saveSplit(split) }, [split, canSplit])
  // Where the pane is goes into what a reload restores: noted as it navigates, and once more
  // as this tab goes away (a stack's selected node rewrites the address without an event).
  useEffect(() => {
    if (!canSplit || !split.on) return undefined
    const bye = () => saveSplit({ ...split, address: paneHash() || split.address })
    addEventListener('pagehide', bye)
    return () => removeEventListener('pagehide', bye)
  }, [split, canSplit])
  // openPane opens the pane at an address, or sends the open pane there.
  const openPane = useCallback((address) => {
    const w = frame.current?.contentWindow
    if (w && panesOn.current) { try { w.location.hash = address; return } catch { /* not loaded yet: opened below */ } }
    setSplit((v) => ({ ...v, on: true, address }))
  }, [])
  const panesOn = useRef(split.on)
  panesOn.current = split.on
  const splitClose = useCallback(() => setSplit((v) => ({ ...v, on: false, address: '' })), [])
  // The pane's own Close button asks its parent, which is this app.
  useEffect(() => {
    if (!canSplit) return undefined
    addEventListener('dbcanvas:pane-close', splitClose)
    return () => removeEventListener('dbcanvas:pane-close', splitClose)
  }, [canSplit, splitClose])
  const [dragging, setDragging] = useState(false)
  const rowRef = useRef(null)

  // Refresh. Each page registers what "read it again" means for it (see lib/useRefresh.jsx);
  // the top bar shows one button, for the page on screen. The sets live in a ref because
  // registering is not a render; regs is only there so the button appears and disappears as
  // pages register and withdraw.
  const refreshers = useRef({})
  const registerFns = useRef({})
  const [, setRegs] = useState(0)
  const [refreshing, setRefreshing] = useState({})
  const registerFor = (key) => {
    if (!registerFns.current[key]) {
      registerFns.current[key] = (fn) => {
        const set = (refreshers.current[key] ??= new Set())
        set.add(fn)
        setRegs((n) => n + 1)
        return () => {
          set.delete(fn)
          setRegs((n) => n + 1)
        }
      }
    }
    return registerFns.current[key]
  }
  const refreshPage = useCallback(async (key) => {
    const fns = refreshers.current[key]
    if (!fns?.size) return
    setRefreshing((r) => ({ ...r, [key]: true }))
    await runAll(fns)
    setRefreshing((r) => {
      const { [key]: _, ...rest } = r
      return rest
    })
  }, [])

  // Follow mode (session/SessionProvider.jsx). The driver says which page they are on;
  // everyone following goes there.
  useEffect(() => { if (active) session.publishFollow({ page: active }) }, [active]) // eslint-disable-line react-hooks/exhaustive-deps
  const followPage = session.following ? session.follow?.page : null
  useEffect(() => {
    if (followPage && followPage !== active && nav.some((n) => n.id === followPage)) open(followPage)
  }, [followPage]) // eslint-disable-line react-hooks/exhaustive-deps

  // When the driver changes something on the server, the page on screen re-reads it,
  // through the same Refresh its button runs. Debounced: a deploy is several writes.
  useEffect(() => {
    let t = null
    const on = () => {
      clearTimeout(t)
      t = setTimeout(() => refreshPage(active), 400)
    }
    addEventListener('dbcanvas:invalidate', on)
    return () => { clearTimeout(t); removeEventListener('dbcanvas:invalidate', on) }
  }, [active, refreshPage])

  // A Pager Panic page asked for its stack (BrowserProvider passes it on).
  useEffect(() => {
    const on = (e) => { if (e.detail) openStackInDesigner(open, e.detail) }
    addEventListener('dbcanvas:open-stack', on)
    return () => removeEventListener('dbcanvas:open-stack', on)
  }, [open])

  // A guest's session ending hands the tab back to the closed screen.
  useEffect(() => {
    if (guest && session.ended && onSessionEnded) onSessionEnded(session.ended)
  }, [guest, session.ended, onSessionEnded])
  const [panelOpen, setPanelOpen] = useState(true)
  const [shareOpen, setShareOpen] = useState(false)
  // The shared session is the app's, not the pane's: one panel, one recorder.
  const showPanel = !EMBEDDED && (session.active || (session.ended && session.isHost))
  useEffect(() => { if (session.active) setPanelOpen(true) }, [session.active])

  // The hash carries the page on screen, so links work and a refresh comes back to it.
  // Coming back to a page lands where it was left (#stacks/6, not #stacks, which would close
  // the stack): left holds each page's address as of leaving it.
  const left = useRef({})
  const leave = (hash) => {
    const was = hash && hashPage(hash)
    if (was) left.current[was] = returnAddress(was, hash)
  }
  useEffect(() => {
    if (active && hashPage() !== active) { leave(location.hash); location.hash = left.current[active] || pageAddress(active) }
    // An old spelling of the page on screen (#log-summary for #diagnose/logs) is rewritten in
    // place: the same page, so no new history entry.
    else if (active && !isCanonicalHash(active)) history.replaceState(null, '', withTarget(pageAddress(active), hashTarget()))
    rememberDiagnosePage(active)
  }, [active])
  // An address that names a node (?target=, lib/route.js) picks it in every tool, the way
  // Investigate does: on load, and on every change of address. Investigate has already set it,
  // with its name and engine; a pasted link has only the ids, so those are read from the stack.
  useEffect(() => {
    const apply = () => {
      const t = hashTarget()
      if (!t) return
      const cur = getSharedTarget()
      const same = cur && cur.stackId === t.stackId && cur.nodeId === t.nodeId
      if (!same) setSharedTarget(t, { follow: true })
      if (same && cur.engine) return
      stackApi.get(t.stackId).then((s) => {
        const n = (s?.design?.nodes || []).find((x) => x.id === t.nodeId)
        const now = getSharedTarget()
        if (n && now?.stackId === t.stackId && now?.nodeId === t.nodeId) setSharedTarget({ ...t, label: n.label || n.id, engine: engineOf(n.type) || undefined })
      }).catch(() => {})
    }
    apply()
    addEventListener('hashchange', apply)
    return () => removeEventListener('hashchange', apply)
  }, [])
  // A hash that names the page on screen is the effect above writing it — the browser fires
  // hashchange for our own write too — so it is not navigation.
  const activeRef = useRef(active)
  activeRef.current = active
  useEffect(() => {
    const onHash = (e) => {
      const at = e?.oldURL ? e.oldURL.indexOf('#') : -1
      if (at >= 0) leave(e.oldURL.slice(at))
      const id = hashPage() || HOME_PAGE
      if (id !== activeRef.current) open(id)
    }
    addEventListener('hashchange', onHash)
    return () => removeEventListener('hashchange', onHash)
  }, [open]) // eslint-disable-line react-hooks/exhaustive-deps

  // "?" outside a text field opens the shortcut sheet (components/Shortcuts.jsx).
  const [shortcutsOpen, setShortcutsOpen] = useState(false)
  useEffect(() => {
    const onKey = (e) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        setPaletteOpen((v) => !v)
      } else if (e.key === 'Escape') {
        setPaletteOpen(false)
      } else if (e.key === '?' && !e.metaKey && !e.ctrlKey && !e.altKey && !typingIn(e.target)) {
        e.preventDefault()
        setShortcutsOpen(true)
      }
    }
    addEventListener('keydown', onKey)
    return () => removeEventListener('keydown', onKey)
  }, [])

  // Where the user is, for the working windows: a working surface belongs to the page — and on Database
  // Stacks the stack — it was opened from, and shows only there.
  const openStack = active === 'stack-designer' ? own['stack-designer']?.stack ?? null : null
  useLayoutEffect(() => { dock?.setScope({ page: active, stackId: openStack?.id ?? null }) }, [active, openStack?.id, dock])
  // The stacks seen this visit, by id, so the top bar's list can say whose surfaces they are.
  const stackNames = useRef({})
  if (openStack) stackNames.current[openStack.id] = openStack.name
  const placeLabel = (p) => (p.page === 'stack-designer'
    ? `Stacks / ${stackNames.current[p.stackId] || (p.stackId != null ? `#${p.stackId}` : 'list')}`
    : pageMeta(nav, p.page).label)

  // The hidden session panel comes back from the top bar's list.
  useDockExtra('session', showPanel && !panelOpen ? {
    label: session.unread > 0 ? `Session (${session.unread > 99 ? '99+' : session.unread})` : 'Session',
    icon: <Icon.Chat size={14} />, title: 'Show the shared session', active: false, onClick: () => setPanelOpen(true),
  } : null)

  // Release notes open by themselves once after an upgrade (the server decides), wherever you
  // land; the account menu opens them on request.
  const whatsNew = useWhatsNew()

  const crumbs = crumbsFor(nav, active, own[active] || {})
  const canRefresh = !!refreshers.current[active]?.size

  // ⌘K's commands (lib/commands.js). One about the open stack is sent to its canvas, which runs
  // it as its own toolbar would and says why when it cannot (pages/StackDesigner.jsx).
  const canShare = !guest && !session.active
  // A page's own commands (lib/pageCommands.js), listed first while it is on screen.
  const [, setPageCmdTick] = useState(0)
  useEffect(() => onPageCommands(() => setPageCmdTick((n) => n + 1)), [])
  const commands = [
    ...(paletteOpen ? pageCommandsFor(location.hash) : []),
    ...paletteCommands({ stack: openStack, theme: settings.theme, canShare, canRefresh, whatsNew: !!whatsNew.data, split: !canSplit ? '' : split.on ? 'on' : 'off' }),
  ]
  const runCommand = (id) => {
    if (id.startsWith('page:')) runPageCommand(id)
    else if (id.startsWith('stack.')) { if (openStack) dispatchEvent(new CustomEvent('dbcanvas:stack-command', { detail: { stackId: openStack.id, cmd: id.slice(6) } })) }
    else if (id === 'new-stack') newStackFromTemplate(open, '')
    else if (id.startsWith('theme.')) saveSettings({ theme: id.slice(6) }).catch(() => {})
    else if (id === 'refresh') refreshPage(active)
    else if (id === 'split.open') openPane(location.hash)
    else if (id === 'split.close') splitClose()
    else if (id === 'share') setShareOpen(true)
    else if (id === 'shortcuts') setShortcutsOpen(true)
    else if (id === 'whats-new') whatsNew.showAll()
  }

  // A page's address for the second pane: where it was left, or where it is now.
  const paneAddress = (id) => (id === active ? location.hash : left.current[id] || pageAddress(id))
  return (
    <div ref={rowRef} className="flex h-full text-fg">
    {/* This app. With the pane open it is the left part of the window, and what it pins to the
        window's edges — dialogs, the session panel, notices — pins to its own instead. */}
    <div className="relative flex h-full min-w-0 flex-1" style={split.on && canSplit ? { contain: 'layout' } : undefined}>
      {/* A rail button goes back to its page as it was left — the stack that was open is still
          open. Pressed for the page already on screen it goes to that page's first screen
          (#stacks is the list), by the address, which the page follows. Shift or Alt opens the
          page in the second pane instead. */}
      <IconRail nav={nav} active={active} onOpen={(id, e) => {
        if (canSplit && e && (e.shiftKey || e.altKey)) openPane(paneAddress(id))
        else if (id === active) location.hash = pageAddress(id)
        else open(id)
      }} />
      <div className="flex min-w-0 flex-1 flex-col">
        <TopBar
          crumbs={crumbs}
          onRefresh={canRefresh ? () => refreshPage(active) : null}
          refreshing={!!refreshing[active]}
          split={canSplit ? { on: split.on, onOpen: () => openPane(location.hash), onClose: splitClose } : null}
          embedded={EMBEDDED}
          onSearch={() => setPaletteOpen(true)}
          user={user}
          onLogout={logout}
          onProfile={() => open('profile')}
          onWhatsNew={whatsNew.data ? whatsNew.showAll : null}
          onShortcuts={() => setShortcutsOpen(true)}
          guest={guest}
          session={session}
          shareOff={!system.allowGuestSessions}
          onShare={guest || EMBEDDED ? null : session.active ? () => setPanelOpen(true) : () => setShareOpen(true)}
          placeLabel={placeLabel}
        />
        {!EMBEDDED && <DockerNotice />}
        {!EMBEDDED && <DefaultSecretsNotice names={system?.defaultSecrets} />}
        {/* The page, and over it the working windows (dock/Dock.jsx): they stay inside it. */}
        <div className="relative flex min-h-0 flex-1 flex-col">
        <main className="relative min-h-0 flex-1 overflow-auto">
          {/* Every page opened so far stays mounted and is hidden rather than unmounted, so
              it keeps its scroll position, its filters and its in-flight view.
              PageVisibleProvider is what stops a hidden one from polling. */}
          {opened.map((id) => {
            const meta = pageMeta(nav, id)
            const on = id === active
            return (
              // A page opts into filling the main area with `fill` on its NAV entry, and into
              // drawing to its edges with `bare`. Only opt-in: `h-full` is an exact height, so
              // imposing it on every page would cap the long ones instead of letting <main>
              // scroll them. A host-only page is an empty box in the mirror (session/Mirror.jsx).
              <div key={id} className={`${on ? 'animate-fade-in' : 'hidden'}${meta.fill ? ' h-full' : ''}${meta.bare ? '' : ' p-5'}`} aria-hidden={!on}
                data-mirror-private={GUEST_HIDDEN.has(id) ? '' : undefined}>
                <PageVisibleProvider visible={on}>
                  <RefreshProvider register={registerFor(id)}>
                    <CrumbProvider value={crumbSetterFor(id)}>
                      {meta.notFound ? <NotFoundPage id={id} nav={nav} />
                        : DIAGNOSE_PAGES.includes(id)
                          // A Diagnose tool is a tab of one workspace: the shared head, then the
                          // tool. A tool that fills the main area fills what the head leaves.
                          ? (
                            <div className={meta.fill ? 'flex h-full flex-col' : ''}>
                              <DiagnoseTabs active={id} nav={nav} onOpen={open} onOpenBeside={canSplit ? (to) => openPane(paneAddress(to)) : null} />
                              <div className={meta.fill ? 'min-h-0 flex-1' : ''}><PageBody Page={meta.page} /></div>
                            </div>
                          )
                          : OWN_TITLE.has(id) ? <PageBody Page={meta.page} />
                            : (
                              <div className={meta.fill ? 'flex h-full flex-col' : ''}>
                                <PageHead title={meta.label} subtitle={meta.short || meta.hint} srOnly={meta.fill} />
                                <div className={meta.fill ? 'min-h-0 flex-1' : ''}><PageBody Page={meta.page} /></div>
                              </div>
                            )}
                    </CrumbProvider>
                  </RefreshProvider>
                </PageVisibleProvider>
              </div>
            )
          })}
        </main>
        <DockArea />
        </div>
      </div>

      {!guest && !EMBEDDED && <ProfilePrompt user={user} />}
      {!guest && !EMBEDDED && <WhatsNew data={whatsNew.data} open={whatsNew.open} onClose={whatsNew.close} acknowledging={whatsNew.acknowledging} />}
      {showPanel && panelOpen && <SessionPanel onClose={() => setPanelOpen(false)} />}
      {!EMBEDDED && <MirrorRecorder />}
      {!EMBEDDED && <MirrorView right={showPanel && panelOpen ? '22rem' : 0} onShowPanel={showPanel && !panelOpen ? () => setPanelOpen(true) : null} />}
      {!EMBEDDED && <WorkspaceDrawing right={showPanel && panelOpen ? 352 : 0} />}
      {shortcutsOpen && <ShortcutSheet onClose={() => setShortcutsOpen(false)} />}
      {shareOpen && <ShareDialog stack={own[active]?.stack || null} onClose={() => setShareOpen(false)} />}
      {paletteOpen && (
        <CommandPalette
          items={nav}
          commands={commands}
          onClose={() => setPaletteOpen(false)}
          onPick={(id) => {
            open(id)
            setPaletteOpen(false)
          }}
          onPickItem={(row) => {
            if (row.kind === 'command') runCommand(row.id)
            else if (row.kind === 'nodetool') {
              // The node, in every tool, and the tool's page on it (the node menu's "Work with it").
              const tool = NODE_TOOLS.find((x) => x.id === row.tool)
              const t = { stackId: row.stackId, nodeId: row.nodeId, label: row.nodeLabel, engine: engineOf(row.nodeType) || undefined }
              if (tool) { investigate(t); location.hash = toolAddress(tool, t) }
            }
            else if (row.kind === 'inspector') { sendToScratchboard({ type: row.type, input: '' }); open('scratchboard') }
            else if (row.kind === 'template') newStackFromTemplate(open, row.templateId)
            else openStackInDesigner(open, row.stackId, row.kind === 'node' ? row.nodeId : undefined)
            setPaletteOpen(false)
          }}
        />
      )}
    </div>
      {split.on && canSplit && (
        <>
          {/* The line between the two: drag it, or use the arrow keys; a double click evens them.
              While it is dragged the pane does not take the pointer, or the drag would end at
              its edge. */}
          <div role="separator" aria-orientation="vertical" aria-label="Resize the two panes" tabIndex={0}
            aria-valuenow={Math.round(split.ratio)} aria-valuemin={25} aria-valuemax={75}
            title="Drag to resize · double-click for equal halves"
            className="relative z-[47] w-[6px] shrink-0 cursor-col-resize touch-none border-x bg-surface2 hover:bg-primary/50 focus:bg-primary/50 focus:outline-none max-md:hidden"
            onPointerDown={(e) => { e.preventDefault(); e.currentTarget.setPointerCapture(e.pointerId); setDragging(true) }}
            onPointerMove={(e) => {
              if (!e.currentTarget.hasPointerCapture(e.pointerId) || !rowRef.current) return
              const r = rowRef.current.getBoundingClientRect()
              if (r.width > 0) setSplit((v) => ({ ...v, ratio: clampRatio(((e.clientX - r.left) / r.width) * 100) }))
            }}
            onPointerUp={() => setDragging(false)} onPointerCancel={() => setDragging(false)} onLostPointerCapture={() => setDragging(false)}
            onDoubleClick={() => setSplit((v) => ({ ...v, ratio: 50 }))}
            onKeyDown={(e) => {
              const d = { ArrowLeft: -2, ArrowRight: 2 }[e.key]
              if (d) { e.preventDefault(); setSplit((v) => ({ ...v, ratio: clampRatio(v.ratio + d) })) }
            }} />
          <PaneFrame refEl={frame} address={split.address} width={100 - split.ratio} inert={dragging}
            onAddress={(address) => setSplit((v) => (v.on && v.address !== address ? { ...v, address } : v))} />
        </>
      )}
    </div>
  )
}

// PaneFrame is the second pane: this app again, in a frame (lib/panes.js). Its address is
// read once — it navigates by itself from then on, and a new src would reload it — and what
// it navigates to is told to onAddress, for the reload that brings the split back.
function PaneFrame({ refEl, address, width, inert, onAddress }) {
  const [src] = useState(() => paneSrc(address))
  const told = useRef(onAddress)
  told.current = onAddress
  const watch = (e) => {
    try {
      const w = e.currentTarget.contentWindow
      const tell = () => told.current(w.location.hash)
      w.addEventListener('hashchange', tell)
      tell()
    } catch { /* not ours to read: the split still works, it just reopens where it started */ }
  }
  return (
    <iframe ref={refEl} src={src} title="Second pane" onLoad={watch}
      className="h-full min-w-0 shrink-0 grow-0 border-0 bg-bg max-md:hidden"
      style={{ flexBasis: `calc(${width}% - 3px)`, pointerEvents: inert ? 'none' : undefined }} />
  )
}

// PageBody renders a page once per change of its own, not once per change of the shell's.
// Pages take no props, so a page switch, a refresh spinner or a notice in Workspace has
// nothing to tell the pages mounted behind it — and re-rendering them anyway re-ran any
// effect keyed on a fresh closure.
const PageBody = memo(function PageBody({ Page }) {
  return <Page />
})

// DefaultSecretsNotice says that some node passwords are at a published example
// value (doctor.go). They are normally generated
// on first run (dbcanvas passwords); an example value comes from env: in config.yaml.
// Dismissing hides it for this browser session; it is back on the next one until they change.
export function DefaultSecretsNotice({ names }) {
  const key = 'dbcanvas.defaultSecretsDismissed'
  const sig = (names || []).join(',')
  const [hidden, setHidden] = useState(() => {
    try { return typeof sessionStorage !== 'undefined' && sessionStorage.getItem(key) === sig } catch { return false }
  })
  if (!names || names.length === 0 || hidden) return null
  const dismiss = () => {
    setHidden(true)
    try { sessionStorage.setItem(key, sig) } catch { /* not kept */ }
  }
  return (
    <div role="status" className="flex shrink-0 items-start gap-2 border-b border-warning/30 bg-warning/10 px-3 py-2 text-xs text-warning">
      <span className="mt-px shrink-0"><Icon.StatusWarn size={14} /></span>
      <span className="min-w-0">
        {names.length} {names.length === 1 ? 'password is' : 'passwords are'} still at a published example value,
        which anybody can read: <span className="font-mono" title={names.join(', ')}>{names.length > 4 ? `${names.slice(0, 4).join(', ')} and ${names.length - 4} more` : names.join(', ')}</span>.
        Remove {names.length === 1 ? 'it' : 'them'} from <span className="font-mono">env:</span> in <span className="font-mono">~/.dbcanvas/config.yaml</span> to use the generated ones, then run <span className="font-mono">dbcanvas stop</span>.
        Stacks deployed before keep their old passwords.
      </span>
      <button onClick={dismiss} title="Hide until the next session" className="ml-auto shrink-0 rounded px-1.5 hover:bg-warning/20">✕</button>
    </div>
  )
}

// TopBar is the 52 px bar over the main area: the breadcrumb, the
// page's Refresh, the ⌘K command bar in the middle, then who is in the session, Share,
// notifications and the account. Above the page and its windows, so its menus
// open over both.
function TopBar({ crumbs, onRefresh, refreshing, onSearch, user, onLogout, onProfile, onWhatsNew, onShortcuts, guest, session, onShare, shareOff, placeLabel, split, embedded }) {
  return (
    <header data-app-header className="relative flex h-[52px] shrink-0 items-center gap-3.5 border-b bg-surface/70 px-4 backdrop-blur-xl" style={{ zIndex: 50 }}>
      <Breadcrumb crumbs={crumbs} />
      {onRefresh && (
        <button type="button" onClick={onRefresh} disabled={refreshing} aria-label="Refresh this page"
          title="Re-read this page's data from the server — its filters, selections and inputs stay as they are"
          className="flex shrink-0 items-center justify-center rounded-lg p-1.5 text-muted hover:bg-surface2 hover:text-fg disabled:opacity-60">
          <Icon.Refresh size={15} className={refreshing ? 'animate-spin' : ''} />
        </button>
      )}
      {/* The second pane (lib/panes.js): DBCanvas again beside this one, opened on the page on
          screen. Not on a narrow window. */}
      {split && (
        <button type="button" onClick={split.on ? split.onClose : split.onOpen} aria-pressed={split.on} data-split-button
          aria-label={split.on ? 'Close the second pane' : 'Open a second pane'}
          title={split.on ? 'Close the second pane' : 'Split: open a second pane on this page. Each pane goes its own way from there. Shift-click a page on the rail to open that one instead.'}
          className={`flex shrink-0 items-center justify-center rounded-lg p-1.5 hover:bg-surface2 max-md:hidden ${split.on ? 'text-primary' : 'text-muted hover:text-fg'}`}>
          <Icon.Split size={15} />
        </button>
      )}
      <div className="flex min-w-0 flex-1 justify-center">
        <button type="button" onClick={onSearch} aria-label="Search or run a command (⌘K)"
          className="flex h-[34px] w-full max-w-[380px] items-center gap-2.5 rounded-[10px] border bg-fg/[0.03] px-3 text-[13px] text-muted hover:text-fg">
          <Icon.Search size={14} />
          <span className="hidden truncate sm:inline">Search or run a command</span>
          <kbd className="ml-auto hidden rounded-md border px-1.5 font-mono text-[11px] sm:inline">⌘K</kbd>
        </button>
      </div>
      <div className="flex shrink-0 items-center gap-2.5">
        {session?.active && <Presence presence={session.presence} />}
        {session?.active && (
          // Who is driving, always in view: in a shared session that is the one fact
          // everybody needs before they click anything.
          <span className={`hidden items-center gap-1.5 rounded-full px-2.5 py-1 text-xs lg:flex ${
            session.isDriver ? 'bg-success/15 text-success' : 'bg-primary/15 text-primary'}`}>
            {guest ? `Guest of ${session.presence?.host?.name || 'the host'} · ` : ''}
            {session.isDriver ? 'you have control' : `${session.controllerName || '…'} has control`}
          </span>
        )}
        {onShare && (
          // A session covers the whole workspace, so it starts from here, on any page. While one
          // is running the button shows its panel. It is the bar's one filled button only while
          // it can do what it says: with shared sessions turned off it is an outline, and its
          // dialog is where they are turned on.
          <button type="button" onClick={onShare} data-share-button={shareOff && !session?.active ? 'off' : 'on'}
            title={session?.active ? 'Show the shared session' : shareOff ? 'Shared sessions are turned off — turn them on from here' : 'Share a live session of your workspace'}
            className={shareOff && !session?.active
              ? 'flex h-8 items-center gap-1.5 rounded-[9px] border px-3 text-[13px] font-medium text-muted hover:bg-surface2 hover:text-fg'
              : 'ui-btn flex h-8 items-center gap-1.5 rounded-[9px] bg-primary px-3 text-[13px] font-semibold text-primary-fg'}>
            <Icon.Share size={14} /> <span className="hidden sm:inline">{session?.active ? 'Sharing' : 'Share'}</span>
          </button>
        )}
        <DockMenu labelOf={placeLabel} />
        {!guest && !embedded && <NotificationBell />}
        {embedded
          // The pane has no account menu or bell: those are the app's, beside it. It has a way
          // to close itself.
          ? <button type="button" aria-label="Close this pane" title="Close this pane" data-pane-close
              onClick={() => window.parent.dispatchEvent(new CustomEvent('dbcanvas:pane-close'))}
              className="flex items-center justify-center rounded-lg p-1.5 text-muted hover:bg-surface2 hover:text-fg">
              <Icon.Close size={15} />
            </button>
          : guest
          ? <span className="flex items-center gap-2 rounded-lg border px-2.5 py-1 text-sm" title={guest.email}>
              <Avatar avatar={guest.avatar} name={guest.name} size={24} />
              <span className="hidden sm:inline">{guest.name}</span>
            </span>
          : <AccountMenu user={user} onLogout={onLogout} onProfile={onProfile} onWhatsNew={onWhatsNew} onShortcuts={onShortcuts} />}
      </div>
    </header>
  )
}

// useOutsideClose closes a top-bar menu on a press outside it, on Escape, and on any
// navigation: a menu left open over the next page is a menu about the last one.
function useOutsideClose(open, setOpen) {
  const ref = useRef(null)
  useEffect(() => {
    if (!open) return
    const onClick = (e) => {
      if (ref.current && !ref.current.contains(e.target)) setOpen(false)
    }
    const onKey = (e) => { if (e.key === 'Escape') setOpen(false) }
    const away = () => setOpen(false)
    addEventListener('pointerdown', onClick, true)
    addEventListener('keydown', onKey)
    addEventListener('hashchange', away)
    return () => {
      removeEventListener('pointerdown', onClick, true)
      removeEventListener('keydown', onKey)
      removeEventListener('hashchange', away)
    }
  }, [open, setOpen])
  return ref
}

function NotificationBell() {
  const [items, setItems] = useState([])
  const [unread, setUnread] = useState(0)
  const [open, setOpen] = useState(false)
  const ref = useOutsideClose(open, setOpen)
  const itemsRef = useRef(items)
  itemsRef.current = items

  useEffect(() => {
    notifApi.list().then((d) => { setItems(d.items || []); setUnread(d.unread || 0) }).catch(() => {})
  }, [])

  // Live push. The tabs of one browser share a stream (lib/notifStream.js).
  useEffect(() => followNotifications((data) => {
    try {
      const n = JSON.parse(data)
      // Docker stopped or came back: the banner asks again now rather than at its next poll.
      if ((n.type || '').startsWith('docker.') && typeof window !== 'undefined') window.dispatchEvent(new Event(DOCKER_EVENT))
      // The list is read through a ref so the count changes by what this one message did.
      const next = withNotification(itemsRef.current, n)
      itemsRef.current = next.items
      setItems(next.items)
      setUnread((u) => Math.max(0, u + next.unread))
    } catch { /* ignore heartbeats */ }
  }), [])

  const markAll = async () => {
    setUnread(0)
    setItems((prev) => prev.map((n) => (n.readAt ? n : { ...n, readAt: 'now' })))
    await notifApi.markAll().catch(() => {})
  }

  const routeFor = (n) => {
    if ((n.type || '').startsWith('datagen')) return 'data-generator'
    return 'stack-designer'
  }
  const clickItem = async (n) => {
    if (!n.readAt) {
      setUnread((u) => Math.max(0, u - 1))
      setItems((prev) => prev.map((x) => (x.id === n.id ? { ...x, readAt: 'now' } : x)))
      notifApi.markRead(n.id).catch(() => {})
    }
    const stackId = notifStack(n)
    if (openNotifDump(n)) { setOpen(false); return }
    if (stackId) openStackInDesigner((page) => { location.hash = page }, stackId)
    else location.hash = routeFor(n)
    setOpen(false)
  }

  return (
    <div className="relative" ref={ref}>
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-label={unread > 0 ? `Notifications, ${unread} unread` : 'Notifications'}
        aria-expanded={open}
        className="relative flex h-8 w-8 items-center justify-center rounded-[9px] border bg-fg/[0.03] text-fg hover:bg-surface2"
      >
        <Icon.Bell size={15} />
        {unread > 0 && (
          <span aria-hidden="true" className="absolute -right-1 -top-1 flex h-4 min-w-4 items-center justify-center rounded-full bg-danger px-1 text-[10px] font-bold text-white">
            {unread > 99 ? '99+' : unread}
          </span>
        )}
      </button>
      {open && (
        <div data-mirror-private className="absolute right-0 z-30 mt-2 w-80 overflow-hidden rounded-lg border bg-surface shadow-2xl">
          <div className="flex items-center justify-between border-b px-3 py-2">
            <span className="text-sm font-semibold">Notifications</span>
            <button onClick={markAll} className="text-xs text-muted hover:text-fg" disabled={unread === 0}>
              Mark all read
            </button>
          </div>
          <div className="max-h-96 overflow-y-auto">
            {items.length === 0 && <div className="px-3 py-8 text-center text-sm text-muted">No notifications yet</div>}
            {items.map((n) => (
              <button
                key={n.id}
                onClick={() => clickItem(n)}
                className={`flex w-full items-start gap-2.5 border-b px-3 py-2.5 text-left last:border-0 hover:bg-surface2 ${n.readAt ? 'opacity-60' : ''}`}
              >
                <span className={`mt-1.5 h-2 w-2 shrink-0 rounded-full ${dotColor(n.severity)}`} />
                <span className="min-w-0 flex-1">
                  <span className="flex items-center justify-between gap-2">
                    <span className="truncate text-sm font-medium">{n.title}</span>
                    <Time at={n.createdAt} relative className="shrink-0 text-[11px] text-muted" />
                  </span>
                  {n.body && <span className="mt-0.5 block break-words text-xs text-muted">{n.body}</span>}
                </span>
              </button>
            ))}
          </div>
          {/* The list scrolls; say so, since a row cut at the edge is the only other sign. */}
          {items.length > 5 && (
            // The badge counts every unread notification; the list holds the latest fifty. Said
            // together, so "226" on the bell and "50 notifications" here are not two answers.
            <div className="border-t px-3 py-1.5 text-center text-[11px] text-muted">
              The latest {items.length} · scroll for older
              {unread > items.filter((n) => !n.readAt).length ? ` · ${unread} unread in all` : ''}
            </div>
          )}
        </div>
      )}
    </div>
  )
}

function dotColor(sev) {
  return { info: 'bg-muted', success: 'bg-primary', warning: 'bg-warning', error: 'bg-danger' }[sev] || 'bg-muted'
}

// AccountMenu is the avatar's menu: who is signed in, the theme, the Profile page and Sign out,
// and about DBCanvas itself — what's new, whether there is a newer release, the licences.
// The theme saves as the account's preference (Settings → Theme), applied first so the UI does
// not wait on the network; a failed save is not worth interrupting for — Settings reports it.
export function AccountMenu({ user, onLogout, onProfile, onWhatsNew, onShortcuts }) {
  const [open, setOpen] = useState(false)
  const ref = useOutsideClose(open, setOpen)
  const { theme, setTheme } = useTheme()
  const { save } = useSettings()
  const pickTheme = (id) => {
    setTheme(id)
    save({ theme: id }).catch(() => { /* applied locally; Settings surfaces failures */ })
  }
  return (
    <div className="relative" ref={ref}>
      <button type="button" onClick={() => setOpen((v) => !v)} aria-label={`Account: ${fullName(user)}`} aria-expanded={open}
        className="flex h-[30px] w-[30px] items-center justify-center rounded-full">
        <Avatar avatar={user?.avatar} name={fullName(user)} size={30} />
      </button>
      {open && (
        <div data-mirror-private className="absolute right-0 z-20 mt-2 w-64 rounded-[14px] border bg-surface/95 p-2 shadow-xl backdrop-blur-xl">
          <div className="flex items-center gap-2.5 px-1 pb-2">
            <Avatar avatar={user?.avatar} name={fullName(user)} size={36} />
            <div className="min-w-0 flex-1">
              <div className="truncate text-sm font-medium">{fullName(user)}</div>
              <div className="truncate text-xs text-muted">{user?.username}</div>
            </div>
          </div>
          <div role="group" aria-label="Theme" className="mb-2 grid grid-cols-3 gap-1 rounded-lg bg-surface2 p-1">
            {THEMES.map((t) => (
              <button key={t.id} type="button" aria-pressed={theme === t.id} onClick={() => pickTheme(t.id)}
                className={`rounded-md px-2 py-1 text-xs font-medium ${theme === t.id ? 'bg-surface text-fg shadow-sm' : 'text-muted hover:text-fg'}`}>
                {t.label}
              </button>
            ))}
          </div>
          <Button variant="subtle" size="sm" className="mb-1 w-full" onClick={() => { setOpen(false); onProfile() }}>
            <Icon.User size={16} /> Profile
          </Button>
          <Button variant="subtle" size="sm" className="w-full" onClick={onLogout}>
            <Icon.Logout size={16} /> Sign out
          </Button>
          <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1.5 border-t px-1 pt-2 text-xs text-muted">
            {onWhatsNew && <button type="button" onClick={() => { setOpen(false); onWhatsNew() }} className="hover:text-fg">What's new</button>}
            {onShortcuts && <button type="button" onClick={() => { setOpen(false); onShortcuts() }} className="hover:text-fg">Keyboard shortcuts <kbd className="font-mono">?</kbd></button>}
            {/* The licence, its no-warranty notice and the source (app/licenses.go). */}
            <a href="/licenses/" target="_blank" rel="noreferrer" className="hover:text-fg"
              title="DBCanvas is free software under the GPL-3.0. Licences of everything it bundles, and its source.">Licences</a>
            <UpdateCheckButton />
          </div>
        </div>
      )}
    </div>
  )
}

// ProfilePrompt asks for a name, email and avatar (app/profile.go) until they are filled
// in or the account says "Later". Later is kept on the account (settings.profileLater,
// app/settings.go), not in the browser: a browser-session flag brought the dialog back on
// every new session. It waits for the account's settings, so it never flashes up before
// they say it was dismissed.
export function profilePromptDue(user, settings, loaded) {
  return !!(user && loaded && !settings?.profileLater && !(user.firstName && user.email))
}

function ProfilePrompt({ user }) {
  const { setUser } = useAuth()
  const { settings, save, loaded } = useSettings()
  const [closed, setClosed] = useState(false)
  const saved = useRef(false) // ProfileDialog closes after a save too; that is not "Later"
  if (closed || !profilePromptDue(user, settings, loaded)) return null
  const later = () => {
    setClosed(true)
    if (saved.current) return
    save({ profileLater: true }).catch(() => { /* asked again next time; nothing else to do */ })
  }
  return <ProfileDialog user={user} firstTime onSaved={(u) => { saved.current = true; setUser(u) }} onClose={later} />
}

// CommandPalette is ⌘K: pages by name, and the stacks, their nodes and the deployment templates
// by theirs (lib/search.js). The lists are read when it opens — a stack's nodes from its design —
// so what it finds is current; pages are there at once and the rest join as they arrive. Enter
// or a click opens the highlighted row: a page, a stack, a node (its stack, with the node
// selected), or a template (New stack with it chosen). Arrow keys move the highlight.
// INSPECTORS are Scratchboard's card types as ⌘K lists them.
const INSPECTORS = Object.entries(CARD_TYPES).map(([type, t]) => ({ type, label: t.label, family: t.family, icon: t.icon }))

export function CommandPalette({ items, commands = [], onClose, onPick, onPickItem }) {
  const [q, setQ] = useState('')
  const [data, setData] = useState({ stacks: [], nodes: [], templates: [] })
  // What is still being read: stacks and templates first, then the nodes on those stacks. Until
  // both are in, an empty answer is not yet "no matches".
  const [loading, setLoading] = useState(true)
  const [at, setAt] = useState(0)
  useEffect(() => {
    let alive = true
    ;(async () => {
      const [stacks, templates] = await Promise.all([
        stackApi.list().catch(() => []), templateApi.list().catch(() => []),
      ])
      const list = Array.isArray(stacks) ? stacks : []
      if (!alive) return
      setData((d) => ({ ...d, stacks: list, templates: Array.isArray(templates) ? templates : [] }))
      // Designs are read for the first 40 stacks: enough for any one person's lab, and a bound
      // on how many requests one keystroke-to-be costs.
      const full = await Promise.all(list.slice(0, 40).map((s) => stackApi.get(s.id).catch(() => null)))
      if (alive) { setData((d) => ({ ...d, nodes: stackNodes(full.filter(Boolean)) })); setLoading(false) }
    })()
    return () => { alive = false }
  }, [])
  const rows = searchItems(q, { nav: items, ...data, inspectors: INSPECTORS, commands })
  const cur = Math.min(at, Math.max(0, rows.length - 1))
  const pick = (row) => (row.kind === 'page' ? onPick(row.id) : onPickItem?.(row))
  const listRef = useRef(null)
  useEffect(() => { listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView?.({ block: 'nearest' }) }, [cur])

  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center bg-black/40 pt-[12vh]" onMouseDown={onClose}>
      <div
        className="w-full max-w-xl overflow-hidden rounded-xl border bg-surface shadow-2xl"
        onMouseDown={(e) => e.stopPropagation()}
      >
        <div className="flex items-center gap-2 border-b px-3">
          <Icon.Search size={18} className="shrink-0" />
          <input
            autoFocus
            value={q}
            onChange={(e) => { setQ(e.target.value); setAt(0) }}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && rows[cur]) { e.preventDefault(); pick(rows[cur]) } // or the same press picks in the menu it opens
              else if (e.key === 'ArrowDown') { e.preventDefault(); setAt(Math.min(cur + 1, rows.length - 1)) }
              else if (e.key === 'ArrowUp') { e.preventDefault(); setAt(Math.max(cur - 1, 0)) }
            }}
            placeholder="Run a command, or jump to a page, stack, node or template…"
            aria-label="Run a command, or search pages, Diagnose tabs, Scratchboard inspectors, stacks, nodes and templates"
            className="w-full bg-transparent py-3 text-sm outline-none placeholder:text-muted"
          />
        </div>
        <div ref={listRef} className="max-h-96 overflow-y-auto p-1" role="listbox">
          {rows.length === 0 && (
            <div className="px-3 py-6 text-center text-sm text-muted" role="status">
              {loading ? 'Looking through your stacks and nodes…' : 'No matches'}
            </div>
          )}
          {rows.map((r, i) => {
            const Ico = Icon[r.icon] || Icon.Dashboard
            return (
              <Fragment key={r.key}>
                {(i === 0 || rows[i - 1].kind !== r.kind) && (
                  <div role="presentation" className="px-3 pb-1 pt-2 text-[10px] font-semibold uppercase tracking-wide text-muted">{GROUPS[r.kind] || ''}</div>
                )}
                {/* The name keeps its width and the hint gives way: a long hint used to squeeze
                    the name, and the icon with it, out of the row. */}
                <button
                  role="option"
                  aria-selected={i === cur}
                  onMouseEnter={() => setAt(i)}
                  onClick={() => pick(r)}
                  className={`flex w-full items-center gap-3 rounded-lg px-3 py-2 text-left text-sm ${i === cur ? 'bg-surface2' : ''}`}
                >
                  <Ico size={18} className="shrink-0" />
                  <span className="max-w-[60%] shrink-0 truncate font-medium">{r.label}</span>
                  <span className="ml-auto min-w-0 truncate text-xs text-muted">{r.hint}</span>
                </button>
              </Fragment>
            )
          })}
          {loading && rows.length > 0 && q.trim() && <div className="px-3 py-2 text-xs text-muted" role="status">Still reading stacks and nodes…</div>}
        </div>
        <div className="flex items-center gap-3 border-t px-3 py-1.5 text-[11px] text-muted">
          <span><kbd className="font-mono">↑↓</kbd> move</span><span><kbd className="font-mono">↵</kbd> {rows[cur]?.kind === 'command' ? 'run' : 'open'}</span><span className="ml-auto"><kbd className="font-mono">esc</kbd> close</span>
        </div>
      </div>
    </div>
  )
}
