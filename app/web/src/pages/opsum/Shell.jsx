import { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { AuthContext } from '../../auth/AuthProvider.jsx'
import { StatesSource } from '../../components/ShowInStates.jsx'
import { typingIn } from '../../components/Shortcuts.jsx'
import { nudgeHandoff, sendHandoff, useHandoff } from '../../lib/handoff.js'
import { statesAddress } from '../../lib/k8sHandoff.js'
import { opsApi } from '../../lib/opsApi.js'
import { opsCommands, opsKey } from '../../lib/opsKeys.js'
import { NOWHERE, OPS_PATH, TABS, decodeOpsLink, dumpId, encodeOpsLink, readOpen, srcOf } from '../../lib/opsLink.js'
import { ago, matcher, shownProblems, whole, zoned } from '../../lib/opsShell.js'
import { setPageCommands } from '../../lib/pageCommands.js'
import { fmtDate, fmtDateTime, fmtShort, fmtTime, timeHover, useTimeZone } from '../../lib/time.js'
import { usePageVisible } from '../../lib/usePolling.jsx'
import { useRefresh } from '../../lib/useRefresh.jsx'
import Notices, { useNotices } from '../opdebug/Notices.jsx'
import Chips from './Chips.jsx'
import Header, { TabRow } from './Header.jsx'
import Landing from './Landing.jsx'
import Overview from './Overview.jsx'
import ProblemView from './ProblemView.jsx'
import Reading from './Reading.jsx'
import { Failed } from './bits.jsx'
import { CompareView, CopyDialog, Drawer, TAB_PARTS } from './parts.jsx'
import { forgetTabs } from './useTab.js'

// Shell: Operator Summary's frame. It holds which capture, cluster, tab, problem, object and moment are
// on screen (all of it in the address, lib/opsLink.js) and hands every part one object, ctx:
//
//   src, dump          "dump:12" and 12; '' and 0 with no capture open
//   report             opsReport (app/opstypes.go), null until it came
//   cluster, setCluster(id)   the picked cluster's id, or "all"
//   api                lib/opsApi.js bound to src and cluster; api.get(name, params) for any endpoint
//   tab, setTab(id)    lib/opsLink.js TABS. Tabs stay mounted once opened: a part that listens to the
//                      window asks whether ctx.tab is its own and ctx.problem is null
//   filters            { ns, node, pod, severity }, '' for none. setFilter(key, value): the same value
//                      again takes it away. clearFilters()
//   matches(ref, severity)   does an object, or one of a list, pass the chips
//   openObject(ref), openFile(path, line)   beside the page. closeDrawer()
//   openProblem(id, step), problem   the open opsProblem, null for none. step: the step looked at
//   openTime(ms), time               the timeline at a moment. time: the one asked for, 0 for none
//   openStates(ref, tab)             the same object in Kubernetes States
//   openCapture(id, place)           another capture. openCaptures(): the list of them
//   openCompare(src)                 this capture beside another; without one it is asked
//   openCopy(problem)                Deploy a copy, for a problem or as it is
//   openLogs(ms)                     the capture's logs in Log Summary
//   copy(text, said), notify(text, tone, { label, run })   tone: info | ok | warn | danger
//   copyNote(problem)                a case note onto the clipboard
//   me                               the reader's name
//   reload()                         asks for the report and the tabs anew
//   openDebugger({ log, object, operator, at })   the Operator debugger, on the cluster of the capture
//                      when DBCanvas runs it, else on any operator of that kind
//   fmt        { dateTime, time, short, date, hover, ago(ms) }, in the page's zone; inZone(text): a sentence of
//              the server with its "13:12 UTC" in the page's zone

const go2 = (hash) => { location.hash = hash; setTimeout(nudgeHandoff, 50) }
const linkNow = () => (typeof location === 'undefined' ? null : decodeOpsLink(location.hash))
const nameOf = (u) => `${u?.firstName || ''} ${u?.lastName || ''}`.trim() || u?.username || u?.email || ''
const CLEAR = { ns: '', node: '', pod: '', severity: '' }
const SHUT = { obj: null, file: '', line: 0 }

export default function Shell() {
  useTimeZone()
  const visible = usePageVisible()
  const me = nameOf(useContext(AuthContext)?.user)
  const [place, setPlace] = useState(() => linkNow() || NOWHERE)
  const [notices, notify, dropNotice] = useNotices()
  const [got, setGot] = useState({ src: '', report: null, error: '' })
  const [reading, setReading] = useState(0) // when the reading began, 0 when it is over
  const [reads, setReads] = useState(0)
  const [selected, setSelected] = useState('')
  const [copyOf, setCopyOf] = useState(null) // { problem } while Deploy a copy is open
  const [seen, setSeen] = useState(['overview'])
  const root = useRef(null)

  // ---- where the page stands. A place that is gone to is a step of the browser's Back; a filter is not.
  const pushes = useRef(false)
  const go = useCallback((patch, push = true) => {
    if (push) pushes.current = true
    setPlace((was) => ({ ...was, ...(typeof patch === 'function' ? patch(was) : patch) }))
  }, [])
  const address = encodeOpsLink(place)
  useEffect(() => {
    if (!visible || typeof location === 'undefined') return undefined
    // After the application, which writes the page's bare address on arrival (App.jsx).
    const t = setTimeout(() => {
      if (!location.hash.startsWith(OPS_PATH) || location.hash === address) { pushes.current = false; return }
      const push = pushes.current && location.hash.includes('?')
      pushes.current = false
      history[push ? 'pushState' : 'replaceState'](null, '', address)
    }, 60)
    return () => clearTimeout(t)
  }, [visible, address])
  useEffect(() => {
    // Back and Forward, a pasted address, a link of another page.
    const onHash = () => { const l = linkNow(); if (l && encodeOpsLink(l) !== encodeOpsLink(placeRef.current)) { pushes.current = false; setPlace(l) } }
    addEventListener('hashchange', onHash)
    return () => removeEventListener('hashchange', onHash)
  }, [])
  const placeRef = useRef(place)
  placeRef.current = place

  const { src, cluster, tab } = place
  useEffect(() => { setSeen((l) => (l.includes(tab) ? l : [...l, tab])) }, [tab])
  useEffect(() => { setSeen([placeRef.current.tab]); setSelected('') }, [src])

  // ---- the report
  const api = useMemo(() => opsApi(src, cluster), [src, cluster])
  useEffect(() => {
    if (!src) { setGot({ src: '', report: null, error: '' }); setReading(0); return undefined }
    const stop = new AbortController()
    setReading(Date.now())
    setGot((g) => (g.src === src ? { ...g, error: '' } : { src, report: null, error: '' }))
    api.read(stop.signal)
      .then((report) => { if (!stop.signal.aborted) setGot({ src, report: whole(report), error: '' }) })
      .catch((e) => { if (!stop.signal.aborted) setGot((g) => ({ ...g, error: e.message })) })
      .finally(() => { if (!stop.signal.aborted) setReading(0) })
    return () => stop.abort()
  }, [src, api, reads])
  const report = got.src === src ? got.report : null
  const reload = useCallback(() => { forgetTabs(); setReads((n) => n + 1) }, [])
  // A capture does not change by itself: the top bar's Refresh asks anew, coming back to the page does not.
  useRefresh(reload)

  // ---- the ways around
  const setTab = useCallback((t) => { if (TABS.some(([id]) => id === t)) go({ tab: t, problem: '', step: 0, vs: '', at: 0 }) }, [go])
  const setCluster = useCallback((id) => go({ cluster: id || 'all', problem: '', step: 0, ...CLEAR }), [go])
  const setFilter = useCallback((k, v) => go((was) => ({ [k]: was[k] === v ? '' : v || '' }), false), [go])
  const clearFilters = useCallback(() => go(CLEAR, false), [go])
  const openObject = useCallback((ref) => { if (ref?.kind && ref.name) go({ ...SHUT, obj: { kind: ref.kind, ns: ref.ns || '', name: ref.name, ...(ref.container ? { container: ref.container } : {}) } }) }, [go])
  const openFile = useCallback((file, line = 0) => { if (file) go({ ...SHUT, file, line: line || 0 }) }, [go])
  const closeDrawer = useCallback(() => go(SHUT), [go])
  const openProblem = useCallback((id, step = 0) => { go({ problem: id || '', step, vs: '', ...SHUT }); if (id) setSelected(id) }, [go])
  const setStep = useCallback((step) => go({ step }, false), [go])
  const openTime = useCallback((ms) => go({ tab: 'timeline', problem: '', step: 0, vs: '', at: Math.round(ms || 0), ...SHUT }), [go])
  const openStates = useCallback((ref, t = '') => go2(statesAddress({ src, ...ref, tab: t })), [src])
  const openCapture = useCallback((id, more) => { const s = srcOf(id); if (s) go({ ...NOWHERE, ...more, src: s }) }, [go])
  const openCaptures = useCallback(() => go(NOWHERE), [go])
  const openCompare = useCallback((other) => go({ vs: srcOf(other) || 'ask', problem: '', step: 0, ...SHUT }), [go])
  const openCopy = useCallback((problem = null) => setCopyOf({ problem: problem?.id ? problem : null }), [])
  const openLogs = useCallback((ms) => {
    api.logs().then(({ id }) => {
      sendHandoff('ls.bundle', ms ? JSON.stringify({ id, at: ms }) : id)
      go2('diagnose/logs')
    }).catch((e) => notify(e.message, 'warn'))
  }, [api, notify])

  const openDebugger = useCallback((what = {}) => {
    const d = report?.dump
    sendHandoff('dbcanvas.debugTarget', JSON.stringify({ ...(d?.stackId && d.frameId ? { target: `${d.stackId}/${d.frameId}` } : {}), ...what }))
    go2('diagnose/k8s-debugger')
  }, [report?.dump])

  const copy = useCallback(async (text, said = 'Copied.') => {
    try { await navigator.clipboard.writeText(text); notify(said, 'ok'); return true } catch { notify('The browser did not allow copying. Select the text and copy it by hand.', 'warn'); return false }
  }, [notify])
  const copyNote = useCallback(async (problem) => {
    try { const r = await api.note(problem ? { problem: problem.id } : {}); await copy(r?.text || '', problem ? 'The problem is copied as a case note.' : 'The account is copied as a case note.') } catch (e) { notify(`Not copied: ${e.message}`, 'danger') }
  }, [api, copy, notify])

  // ---- what other pages send: a capture's id, or a place in it (lib/opsLink.js readOpen)
  useHandoff('op.dump', (raw) => { const p = readOpen(raw); if (p) go(p) })

  const filters = useMemo(() => ({ ns: place.ns, node: place.node, pod: place.pod, severity: place.severity }), [place.ns, place.node, place.pod, place.severity])
  const matches = useMemo(() => matcher(report, filters), [report, filters])
  const problem = useMemo(() => (place.problem && report?.problems.find((p) => p.id === place.problem)) || null, [report, place.problem])
  const at = report?.capturedAt || 0
  const zone = useTimeZone()
  const fmt = useMemo(() => ({ dateTime: fmtDateTime, time: fmtTime, short: fmtShort, date: fmtDate, hover: timeHover, inZone: (text) => zoned(text, at), ago: (ms) => ago(ms, at) }), [at, zone]) // eslint-disable-line react-hooks/exhaustive-deps

  const ctx = {
    src, dump: dumpId(src), report, api, reads, reload, me, fmt,
    cluster: report?.cluster || cluster || 'all', setCluster, tab, setTab, filters, setFilter, clearFilters, matches,
    openObject, openFile, closeDrawer, openProblem, problem, step: place.step, setStep, openTime, time: place.at, openStates,
    openCapture, openCaptures, openCompare, openCopy, openLogs, openDebugger, copy, copyNote, notify, selected, setSelected,
  }

  // ---- the keyboard, and ⌘K
  const shown = useMemo(() => shownProblems(report, matches), [report, matches])
  const chosen = problem || shown.find((p) => p.id === selected) || null
  const step = (by) => {
    if (!shown.length) return
    const i = shown.findIndex((p) => p.id === (problem?.id || selected))
    const next = shown[i < 0 ? (by > 0 ? 0 : shown.length - 1) : Math.max(0, Math.min(shown.length - 1, i + by))]
    if (problem) { if (next.id !== problem.id) openProblem(next.id) } else {
      setSelected(next.id)
      if (tab !== 'overview') setTab('overview')
      setTimeout(() => root.current?.querySelector(`[data-problem="${CSS.escape(next.id)}"]`)?.focus(), 30)
    }
  }
  const runs = {
    next: () => step(1), prev: () => step(-1),
    open: () => chosen && openProblem(chosen.id),
    evidence: () => { if (!chosen) return; if (!problem) openProblem(chosen.id); setTimeout(() => { const el = root.current?.querySelector('#ops-evidence'); el?.scrollIntoView({ block: 'start', behavior: 'smooth' }); el?.focus({ preventScroll: true }) }, 60) },
    timeline: () => chosen && openTime(chosen.since || at),
    copy: () => chosen && copyNote(chosen),
    search: () => root.current?.querySelector('[data-ops-search]')?.focus(),
    back: () => (place.obj || place.file ? closeDrawer() : problem ? openProblem('') : place.vs ? go({ vs: '' }) : undefined),
  }
  const runsRef = useRef(runs)
  runsRef.current = runs
  const open = !!report
  useEffect(() => {
    if (!visible || !open) return undefined
    const onKey = (e) => {
      const id = opsKey(e)
      if (!id || typingIn(e.target) || document.querySelector('[aria-modal="true"], [role="menu"]')) return
      // Enter on a button or a link is that button's.
      if (id === 'open' && e.target?.closest?.('button, a, summary, [role="button"]')) return
      e.preventDefault()
      runsRef.current[id]()
    }
    addEventListener('keydown', onKey)
    return () => removeEventListener('keydown', onKey)
  }, [visible, open])
  useEffect(() => {
    if (!visible || !open) { setPageCommands(OPS_PATH, []); return undefined }
    const tabs = TABS.filter(([id]) => id !== tab).map(([id, label]) => ({ id: `tab-${id}`, label: `Summary: ${label}`, icon: 'Arrow', find: 'operator summary tab open go' }))
    const more = [
      { id: 'compare', label: 'Summary: compare with another capture', icon: 'Both', find: 'diff difference' }, { id: 'deploy', label: 'Summary: deploy a copy', icon: 'Stacks', find: 'reproduce try stack file' },
      { id: 'captures', label: 'Summary: all captures', icon: 'Package', find: 'open upload cluster-dump list' }, { id: 'link', label: 'Summary: copy a link to this place', icon: 'Link', find: 'share address url' },
    ]
    setPageCommands(OPS_PATH, [...opsCommands({ problem: !!chosen }), ...tabs, ...more], (id) => {
      if (id.startsWith('tab-')) setTab(id.slice(4))
      else if (id === 'compare') openCompare()
      else if (id === 'deploy') openCopy(problem)
      else if (id === 'captures') openCaptures()
      else if (id === 'link') copy(`${location.origin}${location.pathname}${encodeOpsLink(placeRef.current)}`, 'The link is copied. It opens this same place.')
      else runsRef.current[id]?.()
    })
    return () => setPageCommands(OPS_PATH, [])
  }, [visible, open, tab, !!chosen, problem]) // eslint-disable-line react-hooks/exhaustive-deps

  // A page that is gone to starts at its top; the tab that is come back to keeps its place.
  const view = place.vs ? 'compare' : place.problem ? 'problem' : 'tabs'
  const was = useRef(view)
  useEffect(() => {
    const from = was.current
    was.current = view
    if (view !== 'tabs') root.current?.scrollIntoView?.({ block: 'start' })
    // Back from a problem: at its card again.
    else if (from === 'problem' && tab === 'overview' && selected) {
      const el = root.current?.querySelector(`[data-problem="${CSS.escape(selected)}"]`)
      el?.focus({ preventScroll: true })
      el?.closest('article')?.scrollIntoView({ block: 'nearest' })
    }
  }, [view, place.problem]) // eslint-disable-line react-hooks/exhaustive-deps

  const item = place.file ? { type: 'file', path: place.file, line: place.line } : place.obj ? { type: 'object', obj: place.obj } : null
  return (
    <StatesSource value={src ? { src } : null}>
      <div ref={root} className="relative space-y-3.5 overflow-x-clip">
        {!src && <Landing ctx={ctx} />}
        {src && !report && <Reading ctx={ctx} since={reading} error={got.error} />}
        {report && (
          <>
            {view !== 'problem' && <Header ctx={ctx} busy={reading > 0} />}
            {got.error && <Failed error={got.error} onAgain={reload} />}
            {view === 'compare' && <CompareView key={`${src}|${place.vs}`} ctx={ctx} a={src} b={place.vs === 'ask' ? '' : place.vs} onPick={openCompare} onClose={() => go({ vs: '' })} />}
            {view === 'problem' && <ProblemView key={place.problem} ctx={ctx} id={place.problem} />}
            <div hidden={view !== 'tabs'} className="space-y-3.5">
              <TabRow ctx={ctx} />
              <Chips ctx={ctx} />
              {seen.map((id) => {
                const Part = id === 'overview' ? Overview : TAB_PARTS[id]
                return <div key={`${src}|${id}`} role="tabpanel" id={`ops-panel-${id}`} aria-labelledby={`ops-tab-${id}`} hidden={id !== tab}><Part ctx={ctx} /></div>
              })}
            </div>
            {visible && item && <Drawer ctx={ctx} item={item} onClose={closeDrawer} wait={null} />}
            {visible && copyOf && <CopyDialog ctx={ctx} problem={copyOf.problem} onClose={() => setCopyOf(null)} wait={null} />}
          </>
        )}
        <Notices list={notices} onDrop={dropNotice} />
      </div>
    </StatesSource>
  )
}
