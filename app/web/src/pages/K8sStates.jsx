import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Button } from '../components/ui.jsx'
import { Icon } from '../components/Icons.jsx'
import { Help } from '../components/Tooltip.jsx'
import { typingIn } from '../components/Shortcuts.jsx'
import { HELP } from '../lib/help.js'
import { fmtDateTime, timeZoneMode, useTimeZone } from '../lib/time.js'
import { usePageVisible } from '../lib/usePolling.jsx'
import { encodeOpdLink, touchedText } from '../lib/opdLink.js'
import useTouched from './k8s/useTouched.js'
import { useLiveRefresh } from '../lib/useRefresh.jsx'
import { useHandoff } from '../lib/handoff.js'
import { setPageCommands } from '../lib/pageCommands.js'
import { k3dApi, k8sArchiveApi } from '../lib/stackApi.js'
import { HIGHLIGHT_MS, SOURCE_LIVE, countKinds, isFresh, isLive, movePaneView, paneId, parseSourceId, parseTargetKey, samePane, sourceId, targetKey } from '../lib/k8sStates.js'
import { agoText, annotationsOf, decodeLink, encodeLink, firstTab, matcher, modelOf, nearestCard, ownerBands, ownersOf, parseQuery, plural, relatedOf, resolveObject, setTerm, termOf } from '../lib/k8sBoard.js'
import { k8sCommands, k8sKey } from '../lib/k8sKeys.js'
import { hiddenByDefault } from '../lib/k8sKinds.js'
import useBoard from './k8s/useBoard.js'
import useSources from './k8s/useSources.js'
import SourcePicker from './k8s/SourcePicker.jsx'
import AddCluster from './k8s/AddCluster.jsx'
import MoreKinds from './k8s/MoreKinds.jsx'
import QueryLine, { KindChips } from './k8s/QueryLine.jsx'
import OwnersView from './k8s/OwnersView.jsx'
import KindsView from './k8s/KindsView.jsx'
import NodesView from './k8s/NodesView.jsx'
import TableView from './k8s/TableView.jsx'
import LogsView from './k8s/LogsView.jsx'
import JournalView from './k8s/JournalView.jsx'
import Operations from './k8s/Operations.jsx'
import TellMe, { tellMe } from './k8s/TellMe.jsx'
import Strip from './k8s/Strip.jsx'
import ReplayBanner from './k8s/ReplayBanner.jsx'
import WhileAway from './k8s/WhileAway.jsx'
import Compare from './k8s/Compare.jsx'
import Recordings from './k8s/Recordings.jsx'
import NoteEditor from './k8s/NoteEditor.jsx'
import HandOffs, { BoardHandOffs } from './k8s/HandOffs.jsx'
import Minimap from './k8s/Minimap.jsx'
import { CaptureFiles } from './k8s/CaptureFiles.jsx'
import { Drawer, StatePane } from './k8s/Pane.jsx'
import { Menu, MenuRule, menuItem } from './k8s/Menu.jsx'
import { Dots, warningsOf } from './k8s/Card.jsx'
import { WORDS } from './k8s/bits.jsx'

// Kubernetes States: a board of what a cluster is doing, kept open while something happens.
//
// This file is the shell: which source, view, query, object and moment are on screen, and the
// frame they stand in. What a board means is worked out in lib/k8sBoard.js, where it comes from
// is k8s/useBoard.js, and every view and pane is a file of pages/k8s/ given one object, `ctx`.
//
// The address says all of it (lib/k8sBoard.js encodeLink), so a link opens what its sender saw.

const VIEW_TABS = [['owners', 'Owners'], ['kinds', 'Kinds'], ['nodes', 'Nodes'], ['table', 'Table']]
const MORE_TABS = [['logs', 'Logs and events'], ['changes', 'Changes']]
const DENSITIES = [['comfortable', 'Comfortable'], ['compact', 'Compact'], ['rows', 'Rows']]

const PREFS = 'dbcanvas.k8s.view'
function loadPrefs() {
  const d = { density: 'comfortable', stack: true, minimap: true, drawer: 0 }
  try { return { ...d, ...JSON.parse(localStorage.getItem(PREFS) || '{}') } } catch { return d }
}
const drawerDefault = () => (typeof window === 'undefined' ? 420 : Math.round(Math.min(560, Math.max(380, innerWidth * 0.34))))
const linkNow = () => (typeof location === 'undefined' ? null : decodeLink(location.hash))
const NONE = new Set()

export default function K8sStates() {
  const visible = usePageVisible()
  useTimeZone()
  const [link] = useState(linkNow)
  const sources = useSources()
  const [src, setSrcRaw] = useState(link?.src || '')
  const [picked, setView] = useState(link?.view || '') // '' until somebody picks: Owners, when there are any
  const [query, setQuery] = useState(link?.q || '')
  const [at, setAt] = useState(link?.at || null)
  const [solo] = useState(!!link?.solo)
  const [want, setWant] = useState(link?.o ? { o: link.o, tab: link.tab } : null) // an object asked for before its board came
  const [sel, setSel] = useState(null)     // { key, view }: the one pane that is not pinned
  const [pins, setPins] = useState([])     // [{ key, view, place: 'drawer' | 'row' }]
  const [maxed, setMaxed] = useState(null)
  const [full, setFull] = useState(false)
  const [drawerOpen, setDrawerOpen] = useState(true)
  const [prefs, setPrefsRaw] = useState(loadPrefs)
  const [hidden, setHidden] = useState(NONE)
  const [seenKinds, setSeenKinds] = useState(NONE)
  const [openFolds, setOpenFolds] = useState(NONE)
  const [shutFolds, setShutFolds] = useState(NONE) // the ones closed while a kind is asked for
  const [hover, setHover] = useState('')
  const [menu, setMenu] = useState(null)   // { type: 'object' | 'more' | 'view', uid, x, y }
  const [dialog, setDialog] = useState(link?.cmp ? 'compare' : '') // compare | recordings | cluster
  const [versus, setVersus] = useState(link?.cmp ? { a: link.cmp, b: link.src } : null) // the two an address asked to compare
  const [noteOn, setNoteOn] = useState(null)
  const [filesOpen, setFilesOpen] = useState(false)
  const [said, setSaid] = useState('')
  const [logsAt, setLogsAt] = useState(null)
  const [other, setOther] = useState(null) // { state, label }: a board put up by Compare
  const [clock, setClock] = useState(() => Date.now())

  const queryRef = useRef(null)
  const boardRef = useRef(null)
  const scrollRef = useRef(null)
  const contentRef = useRef(null)
  const surface = useRef(null) // a view that moves its own board: { reset, fit, reveal }
  const fileRef = useRef(null)
  const pinsBySrc = useRef({})

  const setPrefs = useCallback((p) => setPrefsRaw((v) => {
    const next = { ...v, ...p }
    try { localStorage.setItem(PREFS, JSON.stringify(next)) } catch { /* storage off */ }
    return next
  }), [])
  const notify = useCallback((t) => setSaid(t), [])
  useEffect(() => { if (!said) return undefined; const t = setTimeout(() => setSaid(''), 8000); return () => clearTimeout(t) }, [said])

  // ---- the source
  const source = useMemo(() => parseSourceId(src), [src])
  const live = isLive(source)
  const hasTime = live || source?.kind === 'rec'
  // Another moment is another board: a comparison on it goes.
  const goTo = useCallback((ms) => { setOther(null); setAt(ms ? Math.round(ms) : null) }, [])
  const goLive = useCallback(() => goTo(null), [goTo])
  const feed = useBoard(src, { live, at, goTo })
  const state = other?.state || feed.state
  const board = state.board
  const api = useMemo(() => {
    if (source?.kind === SOURCE_LIVE) return k3dApi(source.stackId, source.frameId)
    if (source?.kind === 'dump') return k8sArchiveApi({ dump: source.id })
    if (source?.kind === 'upload') return k8sArchiveApi({ upload: source.id })
    return null
  }, [source])

  const pinsRef = useRef(pins)
  pinsRef.current = pins
  const srcRef = useRef(src)
  srcRef.current = src
  // Another source is another board. Its panes, folds and moment are not this one's; the pins wait
  // for their source to come back, and the page says so.
  const setSrc = useCallback((next, keep = {}) => {
    if (!next || next === srcRef.current) return
    const mine = pinsRef.current
    if (srcRef.current) pinsBySrc.current[srcRef.current] = mine
    const back = pinsBySrc.current[next] || []
    setPins(back)
    setSel(null); setMaxed(null); setFilesOpen(false); setOther(null); setOpenFolds(NONE); setHover(''); setLogsAt(null)
    setAt(keep.at || null)
    if (!keep.link) { setQuery((q) => setTerm(q, 'namespace', [])); setWant(null) }
    setSrcRaw(next)
    if (mine.length) notify(`${plural(mine.length, 'pinned pane')} belonged to the source you left. ${mine.length === 1 ? 'It comes' : 'They come'} back with it.`)
  }, [notify])

  // Opens on a live cluster when there is one.
  useEffect(() => {
    if (src || !sources.targets) return
    if (sources.targets[0]) setSrc(sourceId(SOURCE_LIVE, targetKey(sources.targets[0])), { link: true, at })
  }, [src, sources.targets, setSrc, at])
  // A recording or capture made since the lists were read: read them again for its name.
  const listed = useMemo(() => !/^(rec|dump):/.test(src) || !sources.targets || [...sources.recordings, ...sources.dumps, ...sources.uploads].some((x) => (x.src || `dump:${x.id}`) === src), [src, sources])
  const { reload: reloadSources } = sources
  useEffect(() => { if (!listed) reloadSources() }, [src]) // eslint-disable-line react-hooks/exhaustive-deps
  // "Watch Kubernetes states" in a cluster's own panel hands over the cluster.
  useHandoff('dbcanvas.statesTarget', (raw) => { if (parseTargetKey(raw)) { setSrc(sourceId(SOURCE_LIVE, raw)); setMaxed(null) } })
  useLiveRefresh(() => { if (!live || feed.status.state === 'reconnecting' || feed.error) feed.reload(); return sources.reload() })

  useEffect(() => { if (feed.refused) notify(feed.refused.text) }, [feed.refused, notify])

  // ---- the model
  const entries = feed.entries
  const model = useMemo(() => modelOf(state, entries), [state, entries])
  const annotations = useMemo(() => annotationsOf(entries), [entries])
  const lit = useMemo(() => !at && model.objects.some((o) => isFresh(o, clock) || Object.values(o.changed || {}).some((c) => clock - c.at < HIGHLIGHT_MS)), [model, clock, at])
  useEffect(() => { setClock(Date.now()) }, [state])
  useEffect(() => { const t = setInterval(() => setClock(Date.now()), lit ? 1000 : 15000); return () => clearInterval(t) }, [lit])
  // A capture is as old as it was when it was taken.
  const boardAt = Date.parse(board?.at || '')
  const now = at || (live || Number.isNaN(boardAt) ? clock : boardAt)

  useEffect(() => {
    if (!board?.kinds?.length) return
    setSeenKinds((seen) => { setHidden((h) => hiddenByDefault(board.kinds, seen, h).hidden); return hiddenByDefault(board.kinds, seen).seen })
  }, [board?.kinds])

  const parsed = useMemo(() => parseQuery(query), [query])
  const timed = parsed.terms.some((t) => t.field === 'age' || t.field === 'changed')
  const at5 = timed ? Math.floor(now / 5000) * 5000 : 0
  const match = useMemo(() => matcher(parsed, model, at5), [parsed, model, at5])
  // A kind the query asks for by name is shown whether or not it is folded.
  const named = useMemo(() => new Set(termOf(parsed, 'kind')), [parsed])
  const isHidden = useCallback((o) => hidden.has(o.kind) && !named.has(o.kind.toLowerCase()), [hidden, named])
  const shown = useMemo(() => model.objects.filter((o) => match(o) && !isHidden(o)), [model, match, isHidden])
  const inFolded = useMemo(() => (parsed.terms.length ? model.objects.filter((o) => match(o) && isHidden(o)).length : 0), [model, match, isHidden, parsed])
  // Asked for a kind, the folds stand open: what was asked for is what is shown. Pressing one still closes it.
  const folds = useMemo(() => (named.size ? { has: (id) => !shutFolds.has(id) } : openFolds), [named, openFolds, shutFolds])
  const byKind = named.size > 0
  useEffect(() => { setShutFolds(NONE) }, [named])
  const owners = useMemo(() => ownerBands(model, { shown: match, open: folds }), [model, match, folds])
  const anyOwners = useMemo(() => owners.bands.length > 0 || (parsed.terms.length > 0 && ownerBands(model).bands.length > 0), [owners, model, parsed])
  const view = picked || (board && !anyOwners ? 'kinds' : 'owners')
  const kindCounts = useMemo(() => countKinds(model.objects), [model])

  // ---- objects
  const objOf = useCallback((k) => model.byKey.get(k) || null, [model])
  const modelRef = useRef(model)
  modelRef.current = model
  // log: { container, previous }, which log the Logs tab opens on.
  const open = useCallback((uid, tab, log) => {
    const o = modelRef.current.byKey.get(uid)
    if (!o) { notify('That object is not on the board at this moment.'); return }
    setSel((s) => (s?.key === uid && !tab ? s : { key: uid, view: tab || firstTab(o), log: log?.container ? { ...log, n: Date.now() } : undefined }))
    setDrawerOpen(true)
    setHover('')
  }, [notify])
  const close = useCallback(() => setSel(null), [])

  // An object asked for by the address, once its board is here.
  useEffect(() => {
    if (!want || !board || feed.loading || feed.of !== src) return
    const uid = resolveObject(model, want.o)
    if (uid) { open(uid, want.tab); if (solo) setMaxed({ key: uid, view: want.tab || firstTab(model.byKey.get(uid)) }) } else notify(`${want.o} is not on the board at this moment.`)
    setWant(null)
  }, [want, board, model, feed.loading, feed.of, src, open, notify, solo])

  const togglePin = useCallback((pane) => setPins((p) => (p.some((x) => samePane(x, pane)) ? p.filter((x) => !samePane(x, pane)) : [...p, { key: pane.key, view: pane.view, place: 'drawer' }])), [])
  // A card's pin is its pane as it is open, or as it would open. Pressed again it lets them all go.
  const pinCard = useCallback((uid) => setPins((p) => {
    if (p.some((x) => x.key === uid)) return p.filter((x) => x.key !== uid)
    const o = modelRef.current.byKey.get(uid)
    return o ? [...p, { key: uid, view: firstTab(o), place: 'drawer' }] : p
  }), [])
  const changeView = useCallback((from, to) => {
    setPins((p) => movePaneView(p.map((x) => ({ ...x })), from, to).map((x) => (samePane(x, to) ? { ...x, place: x.place || p.find((y) => samePane(y, from))?.place || 'drawer' } : x)))
    setSel((s) => (s && samePane(s, from) ? to : s))
    setMaxed((m) => (m && samePane(m, from) ? to : m))
  }, [])
  const placePane = useCallback((pane, place) => setPins((p) => p.map((x) => (samePane(x, pane) ? { ...x, place } : x))), [])
  const drop = useCallback((keys) => {
    setPins((p) => p.filter((x) => !keys(x.key)))
    setSel((s) => (s && keys(s.key) ? null : s))
    setMaxed((m) => (m && keys(m.key) ? null : m))
  }, [])
  const { dismiss: feedDismiss, dismissAll: feedDismissAll, send } = feed
  const dismiss = useCallback((uid) => { feedDismiss(uid); drop((k) => k === uid) }, [feedDismiss, drop])
  const dismissAll = useCallback(() => { const m = modelRef.current; drop((k) => !!m.byKey.get(k)?.gone); feedDismissAll() }, [feedDismissAll, drop])
  // The stream needs the room: the panes fold, and stay a press away.
  const openLogs = useCallback((v) => { setLogsAt(v || null); setView('logs'); setMaxed(null); setDrawerOpen(false) }, [])
  const toWindow = useCallback((pane) => {
    const u = `${location.pathname}${encodeLink({ src, o: pane.key, tab: pane.view, at, solo: true })}`
    if (!window.open(u, `k8s-${paneId(pane)}`, 'popup,width=760,height=720')) notify('The browser did not open the window. Allow pop-ups for DBCanvas and try again.')
  }, [src, at, notify])

  const cardHandlers = useMemo(() => ({ onOpen: open, onPin: pinCard, onDismiss: dismiss, onHover: setHover, onNote: open, onMenu: (uid, x, y) => setMenu({ type: 'object', uid, x, y }) }), [open, pinCard, dismiss])
  const lineHandlers = useMemo(() => ({ onOpen: cardHandlers.onOpen, onHover: cardHandlers.onHover, onMenu: cardHandlers.onMenu }), [cardHandlers])

  const related = useMemo(() => (sel && model.byKey.has(sel.key) ? relatedOf(model.graph, sel.key) : null), [model, sel])
  const touched = useTouched(src, model.objects, live && !at && !other)
  const hoverRelated = useMemo(() => (hover && model.byKey.has(hover) ? relatedOf(model.graph, hover) : touched?.keys || null), [model, hover, touched?.keys])
  const others = useMemo(() => (feed.viewers || []).filter((v) => v.id !== feed.you), [feed.viewers, feed.you])
  const watching = useMemo(() => { const m = new Map(); for (const v of others) if (v.uid) m.set(v.uid, [...(m.get(v.uid) || []), v]); return m }, [others])
  const pinned = useMemo(() => new Set(pins.map((p) => p.key)), [pins])
  useEffect(() => { send({ cmd: 'look', uid: sel?.key || '', view }) }, [send, sel?.key, view, feed.you])

  const toggleKind = useCallback((k) => setHidden((s) => { const n = new Set(s); if (n.has(k)) n.delete(k); else n.add(k); return n }), [])
  const toggleFold = useCallback((id) => (byKind ? setShutFolds : setOpenFolds)((s) => { const n = new Set(s); if (n.has(id)) n.delete(id); else n.add(id); return n }), [byKind])
  const showBoard = useCallback((s, label = '') => setOther(s ? { state: s, label } : null), [])

  const ctx = {
    src, source, live, hasTime, board, at, now, model, sel, select: open, open, close, hover, setHover, query, setQuery, view, setView, density: prefs.density,
    goTo, goLive, api, entries, recording: feed.recording, notify, replay: feed.replay, status: feed.status, updatedAt: feed.updatedAt, send, viewers: feed.viewers, you: feed.you,
    others: feed.others, extra: feed.extra, feed, logsAt, setLogsAt: openLogs, openLogs, showBoard, comparing: !!other, leaveFull: () => setFull(false),
    shown, owners, related, hoverRelated, touched, annotations, watching, pinned, cardHandlers, lineHandlers, hidden, isHidden, toggleKind, showAllKinds: () => setHidden(new Set()), kindCounts,
    openFolds: folds, toggleFold, byKind, stack: prefs.stack, minimap: prefs.minimap, dismiss, dismissAll, surface, addNote: (uid) => setNoteOn(uid),
  }
  ctx.moreKinds = <MoreKinds ctx={ctx} />

  // ---- the address
  const wrote = useRef('')
  const address = encodeLink({ src, view: picked, q: query.trim(), o: want?.o || sel?.key, tab: want?.tab || sel?.view, at, solo })
  useEffect(() => {
    if (!visible || typeof location === 'undefined') return undefined
    // After the shell, which writes the page's bare address on arrival (App.jsx).
    const t = setTimeout(() => {
      if (!/^#(diagnose\/k8s(\?|$)|k8s-states)/.test(location.hash) || location.hash === address || !src) return
      wrote.current = address
      history.replaceState(null, '', address)
    }, 60)
    return () => clearTimeout(t)
  }, [visible, address, src])
  useEffect(() => {
    const on = () => {
      const l = linkNow()
      if (!l || location.hash === wrote.current) return
      if (l.src) setSrc(l.src, { at: l.at, link: true })
      if (l.view) setView(l.view)
      if (l.src || l.q !== undefined) setQuery(l.q || '')
      setAt(l.at || null)
      if (l.o) setWant({ o: l.o, tab: l.tab })
      if (l.cmp) { setVersus({ a: l.cmp, b: l.src }); setDialog('compare') }
    }
    addEventListener('hashchange', on)
    return () => removeEventListener('hashchange', on)
  }, [setSrc])

  // ---- the keyboard
  const inDrawer = pins.filter((p) => p.place !== 'row' && model.byKey.has(p.key)).map((p) => ({ ...p, pinned: true }))
  if (sel && model.byKey.has(sel.key) && !pins.some((p) => samePane(p, sel))) inDrawer.unshift({ ...sel, pinned: false })
  // A log line needs more room than a list of properties.
  const drawerW = prefs.drawer || (inDrawer.some((p) => p.view === 'logs') ? Math.max(drawerDefault(), 640) : drawerDefault())
  const row = pins.filter((p) => p.place === 'row' && model.byKey.has(p.key))
  const showFiles = filesOpen && (source?.kind === 'dump' || source?.kind === 'upload')
  const drawer = inDrawer.length > 0 || showFiles
  const covered = drawer && drawerOpen ? drawerW : 0

  ctx.covered = covered

  const reveal = useCallback((el) => {
    if (!el) return
    if (surface.current?.reveal) { surface.current.reveal(el, covered); return }
    el.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    const b = scrollRef.current
    if (!b) return
    const over = el.getBoundingClientRect().right - (b.getBoundingClientRect().right - covered - 8)
    if (over > 0) b.scrollLeft += Math.min(over, el.getBoundingClientRect().left - b.getBoundingClientRect().left - 8)
  }, [covered])
  const cardEl = (uid) => [...(boardRef.current?.querySelectorAll('[data-k8s-card]') || [])].find((n) => n.dataset.k8sCard === uid)
  // The card just opened comes out from under the drawer.
  useLayoutEffect(() => { if (sel) reveal(cardEl(sel.key)) }, [sel?.key, covered > 0]) // eslint-disable-line react-hooks/exhaustive-deps

  const act = (id, key = '') => {
    const focused = document.activeElement?.closest?.('[data-k8s-card]')?.dataset.k8sCard
    const uid = objOf(focused)?.key || sel?.key
    if (id === 'move') {
      const nodes = [...(boardRef.current?.querySelectorAll('[data-k8s-card]') || [])]
      if (!nodes.length) return false
      const rects = nodes.map((n) => { const r = n.getBoundingClientRect(); return { key: n.dataset.k8sCard, x: r.left, y: r.top, w: r.width, h: r.height } })
      const el = cardEl(nearestCard(rects, focused || sel?.key, key))
      el?.focus({ preventScroll: true })
      reveal(el)
    } else if (id === 'query') { queryRef.current?.focus(); queryRef.current?.select() } else if (id.startsWith('view.')) { setView(id.slice(5)); setMaxed(null) } else if (id === 'prev' || id === 'next' || id === 'play') {
      if (!hasTime) { notify('A capture is one moment: there is nothing before or after it.'); return true }
      if (id === 'play') feed.replay?.toggle?.()
      else feed.replay?.[id]?.()
    } else if (id === 'close') {
      if (maxed && !solo) setMaxed(null)
      else if (full) setFull(false)
      else if (sel) { const el = cardEl(sel.key); setSel(null); el?.focus({ preventScroll: true }) } else return false
    } else if (!uid) return false
    else if (id === 'open') open(uid)
    else if (id === 'pin') { const p = sel?.key === uid ? sel : null; if (p) togglePin(p); else pinCard(uid) } else if (id.startsWith('tab.')) {
      const tab = id.slice(4)
      if (tab === 'logs' && objOf(uid)?.kind !== 'Pod') { openLogs({ uid, t: at }); return true }
      open(uid, tab)
      if (maxed?.key === uid) setMaxed({ key: uid, view: tab })
    }
    return true
  }
  const actRef = useRef(act)
  actRef.current = act
  const chord = useRef({ key: '', t: 0 })
  useEffect(() => {
    if (!visible) return undefined
    const on = (e) => {
      if (e.defaultPrevented || typingIn(e.target) || document.querySelector('[role="dialog"], [role="menu"]')) return
      const hit = k8sKey(e, Date.now() - chord.current.t < 1500 ? chord.current.key : '') || k8sKey(e)
      chord.current = { key: hit?.wait || '', t: Date.now() }
      if (!hit?.id) return
      // Enter and Space on a button are that button's, and the arrows of a slider its own.
      const card = e.target.closest?.('[data-k8s-card]')
      if ((hit.id === 'open' || hit.id === 'play') && e.target.closest?.('button, a, summary, [role="slider"], [role="tab"]')) return
      if (hit.id === 'move' && !card && e.target !== document.body && !boardRef.current?.contains(e.target)) return
      if (actRef.current(hit.id, hit.key)) e.preventDefault()
    }
    addEventListener('keydown', on)
    return () => removeEventListener('keydown', on)
  }, [visible])

  const selObj = objOf(sel?.key)
  const selName = selObj?.name || ''
  useEffect(() => {
    if (!visible || !src) { setPageCommands('#diagnose/k8s', []); return undefined }
    const cmds = [...k8sCommands({ obj: selName ? { name: selName } : null, time: hasTime }),
      { id: 'compare', label: 'States: compare two moments, captures or clusters', icon: 'Both', find: 'kubernetes diff' },
      { id: 'recordings', label: 'States: recordings', icon: 'Record', find: 'kubernetes keep export' },
      { id: 'full', label: 'States: fill the window', icon: 'Maximize', find: 'kubernetes full screen' },
      { id: 'link', label: 'States: copy a link to this view', icon: 'Link', find: 'kubernetes share address url' }]
    setPageCommands('#diagnose/k8s', cmds, (c) => {
      if (c === 'compare' || c === 'recordings') setDialog(c)
      else if (c === 'full') setFull(true)
      else if (c === 'link') copyLink()
      else actRef.current(c.replace('-', '.'))
    })
    return () => setPageCommands('#diagnose/k8s', [])
  }, [visible, src, selName, hasTime]) // eslint-disable-line react-hooks/exhaustive-deps

  const copyLink = async (part) => {
    try { await navigator.clipboard.writeText(`${location.origin}${location.pathname}${part ? encodeLink({ src, view: picked, at, ...part }) : address}`); notify('The link is copied.') } catch { notify('The browser did not allow copying. The address bar has the link.') }
  }

  // The page fades in with a transform, and that would hold a fixed box inside the page.
  const rootRef = useRef(null)
  useLayoutEffect(() => { if (full) { const p = rootRef.current?.closest('.animate-fade-in'); if (p) p.style.animation = 'none' } }, [full])

  // ---- drawing
  const nothing = sources.targets !== null && !sources.targets.length && !sources.dumps.length && !sources.uploads.length && !sources.clusters.length && !sources.recordings.length && !src
  const upload = async (file) => { const s = await sources.upload(file); if (s) setSrc(s) }
  const warnings = useMemo(() => shown.reduce((n, o) => n + (o.gone ? 0 : warningsOf(o)), 0), [shown])
  const gone = useMemo(() => model.objects.filter((o) => o.gone).length, [model])
  const scrolls = view !== 'kinds' && view !== 'logs' && view !== 'changes'
  const mapped = scrolls && view !== 'table' && !!board && prefs.minimap // the map has a gutter of its own, so it covers no card
  const boardView = view !== 'logs' && view !== 'changes'
  const maxedObj = objOf(maxed?.key)
  const paneOf = (p, place, fill) => (
    <StatePane key={`${place}:${paneId(p)}`} ctx={ctx} obj={objOf(p.key)} view={p.view} log={p.log} now={now} api={api} pinned={pins.some((x) => samePane(x, p))} place={place} fill={fill}
      onView={changeView} onPin={togglePin} onPlace={place === 'full' ? undefined : placePane} onWindow={solo ? undefined : toWindow} onMax={solo ? undefined : setMaxed} onDismiss={dismiss} onMenu={cardHandlers.onMenu}
      onClose={place === 'full' ? (solo ? undefined : () => setMaxed(null)) : p.pinned || place === 'row' ? undefined : close} />
  )
  const fileInput = <input ref={fileRef} type="file" aria-label="A cluster-dump archive" accept=".gz,.tgz,.tar.gz,application/gzip" className="hidden" onChange={(e) => { upload(e.target.files?.[0]); e.target.value = '' }} />
  const menuAt = (type) => (e) => { const r = e.currentTarget.getBoundingClientRect(); setMenu(menu?.type === type ? null : { type, x: r.right - 220, y: r.bottom + 4 }) }

  // A pane in a window of its own: over the application, which this window has no use for.
  if (solo && typeof document !== 'undefined') {
    return createPortal(
      <div className="fixed inset-0 z-50 flex flex-col gap-2 bg-bg p-2">
        <div className="flex items-center gap-2 text-xs text-muted"><Status ctx={ctx} /><ReplayBanner ctx={ctx} /></div>
        {maxedObj ? <div className="min-h-0 flex-1">{paneOf(maxed, 'full', true)}</div>
          : <p className="p-6 text-center text-sm text-muted">{feed.error || said || (feed.loading || want ? 'Reading the cluster…' : 'That object is not in the cluster at this moment.')}</p>}
        <ObjectMenu {...{ menu, setMenu, ctx, copyLink, solo }} />
      </div>, document.body)
  }

  return (
    <div ref={rootRef} className={full ? 'fixed inset-0 z-50 flex flex-col gap-2 bg-bg p-3' : 'flex h-full min-h-[40rem] flex-col gap-2'}>
      <div className="flex shrink-0 flex-col gap-2">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          {!nothing && <SourcePicker sources={sources} value={src} onPick={setSrc} label={feed.label} onAdd={() => setDialog('cluster')} onUpload={() => fileRef.current?.click()} />}
          {!nothing && src && <Status ctx={ctx} others={others} />}
          <Help text={HELP.k8sStates} />
          {!nothing && (
            <div className="ml-auto flex flex-wrap items-center gap-2">
              <Tabs tabs={VIEW_TABS} view={view} onPick={(v) => { setView(v); setMaxed(null) }} label="View" />
              <Tabs tabs={MORE_TABS} view={view} onPick={(v) => { setView(v); setMaxed(null) }} label="Records" />
              {src && <TellMe ctx={ctx} />}
              {src && <BoardHandOffs ctx={ctx} />}
              <Button size="sm" variant="outline" title="Compare two moments, captures or clusters" onClick={() => setDialog('compare')}><Icon.Both size={13} /><span className={WORDS}>Compare…</span></Button>
              <div role="group" aria-label="The board on screen" className="flex items-center rounded-lg border bg-surface">
                {view === 'kinds' && <IconButton title="Fit the board to the window" onClick={() => surface.current?.fit()}><Icon.Move size={15} /></IconButton>}
                {view === 'kinds' && <IconButton title="Back to full size, top left" onClick={() => surface.current?.reset()}><span className="text-[11px] font-semibold">1:1</span></IconButton>}
                <IconButton title="Density, stacks and map" menu open={menu?.type === 'view'} onClick={menuAt('view')}><Icon.Sliders size={15} /></IconButton>
                <IconButton title={full ? 'Leave full screen (Esc)' : 'Fill the window'} onClick={() => setFull((f) => !f)}>{full ? <Icon.Minimize size={15} /> : <Icon.Maximize size={15} />}</IconButton>
                <IconButton title="Upload, recordings and more" menu open={menu?.type === 'more'} onClick={menuAt('more')}><Dots size={15} /></IconButton>
              </div>
            </div>
          )}
          {fileInput}
        </div>
        {!nothing && src && boardView && (
          <>
            <QueryLine ctx={ctx} inputRef={queryRef} />
            <div className="flex items-center gap-x-3">
              <KindChips ctx={ctx} />
              <div className="ml-auto flex shrink-0 items-center gap-x-3 whitespace-nowrap text-[11px] text-muted">
                {inFolded > 0 && view !== 'owners' && <button type="button" className="text-primary hover:underline" onClick={() => setHidden(new Set())}>{`${inFolded} more in folded kinds`}</button>}
                {warnings > 0 && <button type="button" className="text-warning hover:underline" title="Open Logs and events" onClick={() => openLogs(null)}>{`${plural(warnings, 'warning event')} in this view`}</button>}
                {gone > 0 && view !== 'owners' && <button type="button" className="text-primary hover:underline" onClick={dismissAll}>{`Dismiss ${gone} deleted`}</button>}
              </div>
            </div>
          </>
        )}
      </div>

      {(feed.error || sources.error) && <div role="alert" className="rounded-xl border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">{feed.error || sources.error}</div>}
      {sources.busy && <div role="status" className="text-xs text-muted">{sources.busy}</div>}
      {board?.warnings?.length > 0 && <div className="rounded-xl border border-warning/40 bg-warning/10 px-3 py-1.5 text-xs text-warning">{board.warnings.join(' ')}</div>}
      <div role="status" className={said ? 'flex items-center gap-2 rounded-xl border bg-surface px-3 py-1.5 text-xs' : 'sr-only'}>{said}{said && <button type="button" aria-label="Close this message" onClick={() => setSaid('')} className="ml-auto text-muted hover:text-fg"><Icon.Close size={12} /></button>}</div>
      {src && hasTime && !at && <WhileAway ctx={ctx} />}
      <ReplayBanner ctx={ctx} />
      {other && (
        <div className="flex items-center gap-3 rounded-xl border border-primary/40 bg-primary/10 px-3 py-1.5 text-xs"><span>{other.label || 'Comparing'}</span>
          <Button size="sm" variant="outline" className="ml-auto" onClick={() => setOther(null)}>Close the comparison</Button></div>
      )}

      {maxedObj ? <div className="min-h-0 flex-1">{paneOf(maxed, 'full', true)}</div> : (
        <>
          {view === 'kinds' && src && !other && <div className="max-h-[32vh] shrink-0 overflow-auto empty:hidden"><Operations ctx={ctx} /></div>}
          <div ref={boardRef} className={`relative flex-1 overflow-hidden rounded-2xl ${row.length ? 'min-h-48' : 'min-h-0'} ${view === 'kinds' || nothing || !board ? 'border bg-bg' : ''}`}>
            {nothing ? <Nothing busy={sources.busy} onUpload={() => fileRef.current?.click()} onAdd={() => setDialog('cluster')} />
              : !board && boardView ? <p className="absolute inset-0 flex items-center justify-center px-6 text-center text-sm text-muted">{!src ? 'Pick a source above, or upload a pt-k8s-debug-collector cluster-dump.' : feed.error ? 'There is no board to show.' : live ? 'Reading the cluster…' : 'Reading the capture…'}</p>
                : view === 'kinds' ? <>
                  <KindsView ctx={ctx} />
                  {!shown.length && <Empty ctx={ctx} />}
                </>
                  : (
                    <div ref={scrollRef} className={scrolls ? 'absolute inset-0 overflow-auto' : 'absolute inset-0 flex flex-col overflow-hidden'}>
                      {scrolls ? (
                        <div className="flex" style={{ width: covered ? `calc(100% + ${covered}px)` : '100%' }}>
                          <div ref={contentRef} className={`flex min-w-0 flex-1 flex-col gap-3 pb-2 ${mapped ? 'pr-12' : ''}`}>
                            {!other && <Operations ctx={ctx} />}
                            {view === 'owners' && (owners.bands.length || owners.loose.length || owners.folds.length ? <OwnersView ctx={ctx} /> : <Empty ctx={ctx} />)}
                            {view === 'nodes' && <NodesView ctx={ctx} />}
                            {view === 'table' && (shown.length ? <TableView ctx={ctx} /> : <Empty ctx={ctx} />)}
                            {board.metricsNote && view === 'owners' && <p className="px-1 text-[11px] text-muted">{board.metricsNote}</p>}
                          </div>
                          {/* Room to bring what the drawer covers into sight. */}
                          {covered > 0 && <div aria-hidden="true" className="shrink-0" style={{ width: covered }} />}
                        </div>
                      ) : <div className="min-h-0 flex-1" style={{ marginRight: covered }}>{view === 'logs' ? <LogsView ctx={ctx} /> : <JournalView ctx={ctx} />}</div>}
                    </div>
                  )}
            {mapped && !covered && <Minimap gutter box={scrollRef} content={contentRef} version={[view, model, shown, sel?.key, prefs.density, folds, covered]} onGo={(x, y) => { const b = scrollRef.current; b.scrollTo(x - b.clientWidth / 2, y - b.clientHeight / 2) }} />}
            {drawer && (
              <Drawer width={drawerW} open={drawerOpen} count={inDrawer.length + (showFiles ? 1 : 0)} onOpen={setDrawerOpen} onWidth={(w) => setPrefs({ drawer: w })}>
                {showFiles && <CaptureFiles source={source} onClose={() => setFilesOpen(false)} />}
                {inDrawer.map((p) => paneOf(p, 'drawer', inDrawer.length === 1 && !showFiles))}
              </Drawer>
            )}
          </div>
          {row.length > 0 && <TornRow height={prefs.row || 280} onHeight={(h) => setPrefs({ row: h })}>{row.map((p) => <div key={paneId(p)} className="h-full min-w-80 flex-1">{paneOf({ ...p, pinned: true }, 'row', true)}</div>)}</TornRow>}
        </>
      )}
      {src && hasTime && <div className="shrink-0 empty:hidden"><Strip ctx={ctx} /></div>}

      <HoverCard ctx={ctx} find={cardEl} off={!!menu} />
      <ObjectMenu {...{ menu, setMenu, ctx, copyLink }} />
      {menu?.type === 'view' && (
        <Menu {...menu} label="How the board is drawn" onClose={() => setMenu(null)}>
          {DENSITIES.map(([id, label]) => <Check key={id} on={prefs.density === id} onClick={() => setPrefs({ density: id })}>{label}</Check>)}
          <MenuRule />
          <Check on={prefs.stack} onClick={() => setPrefs({ stack: !prefs.stack })}>Stack healthy pods that are alike</Check>
          <Check on={prefs.minimap} onClick={() => setPrefs({ minimap: !prefs.minimap })}>Map of a large board</Check>
        </Menu>
      )}
      {menu?.type === 'more' && (
        <Menu {...menu} label="More" onClose={() => setMenu(null)}>
          {[['Upload', 'Upload a cluster-dump', () => fileRef.current?.click()], ['Kubernetes', 'Add a cluster by its kubeconfig', () => setDialog('cluster')], ['Record', 'Recordings', () => setDialog('recordings')],
            ...(source?.kind === 'dump' || source?.kind === 'upload' ? [['Folder', 'All files of this capture', () => { setFilesOpen(true); setDrawerOpen(true) }]] : []),
            ['Link', 'Copy a link to this view', () => copyLink()], ['Refresh', live ? 'Connect again' : 'Read it again', () => feed.reload()]].map(([icon, label, run]) => {
            const I = Icon[icon]
            return <button key={label} type="button" role="menuitem" className={menuItem} onClick={() => { setMenu(null); run() }}><I size={14} />{label}</button>
          })}
        </Menu>
      )}
      {dialog === 'compare' && <Compare key={versus ? `${versus.a}|${versus.b}` : ''} ctx={ctx} sources={sources} start={versus} onClose={() => { setDialog(''); setVersus(null) }} />}
      {dialog === 'recordings' && <Recordings ctx={ctx} onOpen={setSrc} onClose={() => { setDialog(''); sources.reload() }} />}
      {dialog === 'cluster' && <AddCluster onAdded={(s) => { setDialog(''); sources.reload(); setSrc(s) }} onClose={() => setDialog('')} />}
      {noteOn && <NoteEditor ctx={ctx} uid={noteOn} onClose={() => setNoteOn(null)} />}
    </div>
  )
}

function IconButton({ title, menu, open, onClick, children }) {
  return <button type="button" title={title} aria-label={title} aria-haspopup={menu ? 'menu' : undefined} aria-expanded={menu ? !!open : undefined} onClick={onClick} className="flex h-8 w-8 items-center justify-center rounded-lg text-muted hover:bg-surface2 hover:text-fg">{children}</button>
}

const Check = ({ on, onClick, children }) => (
  <button type="button" role="menuitem" aria-current={on || undefined} className={menuItem} onClick={onClick}><span className="w-3.5 text-primary">{on && <Icon.Check size={14} />}</span>{children}</button>
)

function Tabs({ tabs, view, onPick, label }) {
  return (
    <div role="group" aria-label={label} className="flex items-center gap-0.5 rounded-lg border bg-surface p-0.5">
      {tabs.map(([id, text]) => (
        <button key={id} type="button" aria-pressed={view === id} onClick={() => onPick(id)}
          className={`h-7 whitespace-nowrap rounded-md px-2.5 text-xs ${view === id ? 'bg-primary font-semibold text-primary-fg' : 'text-muted hover:bg-surface2 hover:text-fg'}`}>{text}</button>
      ))}
    </div>
  )
}

const STATUS = { watching: ['bg-success', 'watching'], sampling: ['bg-warning', 'sampling'], reconnecting: ['bg-danger', 'reconnecting'] }

// Status is how fresh the board is, and who else is looking at it.
function Status({ ctx, others = [] }) {
  const { status, updatedAt, recording, board, live, source } = ctx
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => { if (!live) return undefined; const t = setInterval(() => setNow(Date.now()), 1000); return () => clearInterval(t) }, [live])
  if (!live) {
    const word = source?.kind === 'rec' ? 'recording' : 'capture'
    return <span className="text-xs text-muted">{board?.at ? `${word} · ${fmtDateTime(board.at)}${timeZoneMode() === 'utc' ? '' : ' local time'}` : word}</span>
  }
  const [dot, word] = STATUS[status.state] || ['bg-muted', 'connecting']
  const kept = recording?.from ? agoText(now - recording.from) : ''
  return (
    <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
      <span className="inline-flex items-center gap-1.5" title={[status.text, updatedAt && `Last message ${fmtDateTime(updatedAt)}`].filter(Boolean).join('\n') || undefined}>
        <span className={`h-2 w-2 rounded-full ${dot}`} />
        {word}{updatedAt > 0 && status.state === 'watching' && <span className="max-xl:hidden">{`· updated ${agoText(now - updatedAt)} ago`}</span>}{status.state === 'reconnecting' && status.since ? ` for ${agoText(now - status.since)}` : ''}{kept && <span className="max-xl:hidden">{`· recording ${kept}`}</span>}
      </span>
      {ctx.touched && (
        <button type="button" title="Open the Operator debugger" className="inline-flex items-center gap-1 text-primary hover:underline"
          onClick={() => { location.hash = encodeOpdLink({ src: ctx.src, tab: ctx.touched.stopped ? 'step' : 'effects' }).slice(1) }}>
          <Icon.Bug size={13} />{touchedText(ctx.touched.keys.size, ctx.touched.stopped)}
        </button>
      )}
      {others.length > 0 && (
        <span className="inline-flex items-center gap-1" title={others.map((v) => { const o = ctx.model.byKey.get(v.uid); return `${v.user}${o ? ` is on ${o.name}` : ''}` }).join('\n')}>
          <Icon.Users size={13} />{others.length <= 2 ? [...new Set(others.map((v) => v.user))].join(', ') : plural(others.length, 'other viewer')}
        </span>
      )}
    </span>
  )
}

function Empty({ ctx }) {
  return (
    <div className="flex flex-col items-center gap-2 px-6 py-10 text-center text-sm text-muted">
      {ctx.query.trim() ? 'Nothing matches the query.' : 'There is nothing on this board.'}
      {ctx.query.trim() && <Button size="sm" variant="outline" onClick={() => ctx.setQuery('')}>Clear the query</Button>}
    </div>
  )
}

function Nothing({ busy, onUpload, onAdd }) {
  return (
    <div className="absolute inset-0 flex flex-col items-center justify-center gap-3 px-6 text-center">
      <div className="text-sm font-medium text-fg">Nothing to watch yet</div>
      <p className="max-w-md text-sm text-muted">The board reads a Kubernetes cluster deployed from a stack, a cluster you add by its kubeconfig, or a pt-k8s-debug-collector cluster-dump from this computer.</p>
      <div className="flex flex-wrap items-center justify-center gap-2">
        <Button size="sm" onClick={() => { location.hash = 'stacks' }}><Icon.Stacks size={14} /> Open Stacks</Button>
        <Button size="sm" variant="outline" onClick={onAdd}><Icon.Plus size={14} /> Add a cluster</Button>
        <Button size="sm" variant="outline" disabled={!!busy} onClick={onUpload}><Icon.Upload size={14} /> {busy || 'Upload a cluster-dump'}</Button>
      </div>
    </div>
  )
}

// TornRow holds the panes torn off the drawer, side by side under the board.
function TornRow({ height, onHeight, children }) {
  const drag = useRef(null)
  const set = (h) => onHeight(Math.min(700, Math.max(160, h)))
  return (
    <div className="flex min-h-36 shrink flex-col" style={{ height }}>
      <div role="separator" aria-orientation="horizontal" aria-label="Height of the row" aria-valuenow={height} aria-valuemin={160} aria-valuemax={700} tabIndex={0}
        onPointerDown={(e) => { drag.current = { y: e.clientY, h: height }; e.currentTarget.setPointerCapture(e.pointerId) }}
        onPointerMove={(e) => { if (drag.current) set(drag.current.h - (e.clientY - drag.current.y)) }} onPointerUp={() => { drag.current = null }}
        onKeyDown={(e) => { const d = { ArrowUp: 40, ArrowDown: -40 }[e.key]; if (d) { e.preventDefault(); e.stopPropagation(); set(height + d) } }}
        className="mb-1 h-1.5 cursor-row-resize rounded bg-surface2 hover:bg-primary/40 focus-visible:bg-primary/40 focus-visible:outline-none" />
      <div className="flex min-h-0 flex-1 gap-2 overflow-x-auto">{children}</div>
    </div>
  )
}

// HoverCard is two lines about the card under the pointer, without opening it.
function HoverCard({ ctx, find, off }) {
  const [at, setAt] = useState(null)
  const { hover, model } = ctx
  useEffect(() => {
    setAt(null)
    if (!hover || off) return undefined
    const t = setTimeout(() => {
      const r = find(hover)?.getBoundingClientRect()
      if (r) setAt({ left: Math.max(8, Math.min(r.left, innerWidth - 360)), ...(r.bottom + 70 > innerHeight ? { bottom: innerHeight - r.top + 6 } : { top: r.bottom + 6 }) })
    }, 450)
    return () => clearTimeout(t)
  }, [hover, off]) // eslint-disable-line react-hooks/exhaustive-deps
  const o = model.byKey.get(hover)
  if (!at || !o) return null
  const [first, second] = hoverLines(o, model)
  return createPortal(
    <div role="tooltip" style={at} className="pointer-events-none fixed z-[70] max-w-[350px] rounded-xl border bg-surface px-3 py-2 text-xs shadow-xl">
      <div className="font-medium">{first}</div>
      <div className="text-muted">{second}</div>
    </div>, document.body)
}

// hoverLines is what the hover says: what it is and says, then what it belongs to and why.
export function hoverLines(o, model) {
  const owner = model.byKey.get(ownersOf(model, o.key).at(-1))
  const why = (model.notes[o.key] || []).find((n) => n.kind === 'because' || n.kind === 'stuck' || n.kind === 'reason')
  const n = warningsOf(o)
  const parts = [owner && `part of ${owner.name}`, o.node && `on ${o.node}`, why?.text, n > 0 && plural(n, 'warning event')].filter(Boolean)
  return [`${o.kind} ${o.name}: ${o.gone ? 'deleted' : o.summary}`, parts.join(' · ') || (o.namespace ? `in ${o.namespace}` : 'belongs to the whole cluster')]
}

// ObjectMenu is a card's or a pane's menu: open it one way or another, narrow the board to it,
// then the pages it can be handed to.
function ObjectMenu({ menu, setMenu, ctx, copyLink, solo }) {
  if (menu?.type !== 'object') return null
  const o = ctx.model.byKey.get(menu.uid)
  if (!o) return null
  const done = () => setMenu(null)
  const item = (icon, label, run) => { const I = Icon[icon]; return <button key={label} type="button" role="menuitem" className={menuItem} onClick={() => { done(); run() }}><I size={14} />{label}</button> }
  return (
    <Menu x={menu.x} y={menu.y} label={`${o.kind} ${o.name}`} onClose={done}>
      <div className="truncate px-2.5 pb-1 pt-0.5 text-[11px] text-muted">{o.name}</div>
      {!solo && item('Eye', 'Open', () => ctx.open(o.key))}
      {!solo && o.kind === 'Pod' && item('Logs', 'Logs', () => ctx.open(o.key, 'logs'))}
      {!solo && item('Timeline', 'Logs and events around it', () => ctx.openLogs({ uid: o.key, t: ctx.at }))}
      {!solo && item('Pin', ctx.pinned.has(o.key) ? 'Unpin' : 'Pin', () => ctx.cardHandlers.onPin(o.key))}
      {!solo && item('Search', o.kind === 'Node' ? 'Show only its pods' : 'Show only this and what it owns', () => ctx.setQuery(o.kind === 'Node' ? `node:${o.name}` : `owner:${o.name}${o.namespace ? ` namespace:${o.namespace}` : ''}`))}
      {!solo && ctx.live && !ctx.at && !o.gone && item('Bell', 'Tell me when…', () => tellMe({ obj: o }))}
      {ctx.hasTime && item('Chat', 'Add a note', () => ctx.addNote(o.key))}
      {item('Link', 'Copy a link to it', () => copyLink({ o: o.key }))}
      <HandOffs ctx={ctx} obj={o} onDone={done} />
      {o.gone && !solo && <><MenuRule />{item('Trash', 'Dismiss', () => ctx.dismiss(o.key))}</>}
    </Menu>
  )
}
