import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../components/Icons.jsx'
import { Button, inputCls } from '../components/ui.jsx'
import { StatusPill } from '../components/StatusPill.jsx'
import { RunCompare } from '../components/RunHistory.jsx'
import { useDialog } from '../components/Dialog.jsx'
import { queryrunApi, targetKey, splitTargetKey } from '../lib/queryrunApi.js'
import { usePolling, usePageVisible } from '../lib/usePolling.jsx'
import { useLiveRefresh } from '../lib/useRefresh.jsx'
import { nudgeHandoff, sendHandoff, useHandoff } from '../lib/handoff.js'
import { addCards, cardToTab, readCards, statementToTab } from '../lib/dbxLoop.js'
import { addToNotebook, notebookApi, runCellOf } from '../lib/dbxNotebook.js'
import { WatchIn } from '../components/queryrun/WatchIn.jsx'
import { getSharedTarget } from '../lib/sharedTarget.js'
import { fmtTime } from '../lib/time.js'
import {
  newCard, newCardId, emptyScenario, normalizeScenario, normalizeCard, scenarioToRequest, scenarioToFile,
  exportYAML, importYAML, validate, blocking, plan, colorOf, fmtS, fmtN, fmtMs, fmtClock, clip,
  startSentence, mergeSeconds, mergeSegments, sumSeconds, OUTCOME_TONE, outcomeLabel, STATE_WORD, FAULT_KINDS,
} from '../components/queryrun/model.js'
import { Axis, LiveLane, PlanLane, SessionStrips, Charts, Patterns, useWidth, LANE_H, LEFT_W } from '../components/queryrun/Timeline.jsx'
import { CardEditor } from '../components/queryrun/CardEditor.jsx'
import { Drawer } from '../components/queryrun/Drawer.jsx'
import { Gallery, HistoryPanel, ExpectPanel, qrHistoryRun, QR_METRICS, expectWords } from '../components/queryrun/Panels.jsx'
import { EvidenceSection, mergeEvidence } from '../components/queryrun/Evidence.jsx'
import { FaultsPanel, serverName } from '../components/queryrun/Faults.jsx'

// Query Runner — experiments on sessions, in order, on one timeline. Each card is a group of
// sessions (its threads), each holding its own connection, running a Setup, a Body each
// iteration and a Teardown, with rules for when it starts, when it runs and when it stops. The
// page is one grid whose rows are the cards: the card's summary on the left, its lane on a time
// axis shared by every row on the right — its plan before a run, what its sessions did during
// and after one. The charts and the drawer sit under the grid on the same axis.
// See docs/QUERY_RUNNER.md and app/queryrun_engine.go.

export { qrHistoryRun }

const isField = (el) => el && (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA' || el.tagName === 'SELECT' || el.isContentEditable)

// mergeView folds a poll's card views into those held: seconds and segments arrive from
// `since` on, everything else is current.
function mergeViews(held, run, since) {
  const out = { ...held }
  const cutMs = Math.max(0, since - 1) * 1000
  for (const c of run.cards || []) {
    const prev = held[c.id] || {}
    out[c.id] = {
      ...prev, ...c,
      seconds: since ? mergeSeconds(prev.seconds, c.seconds || []) : (c.seconds || []),
      segments: since ? mergeSegments(prev.segments, c.segments || [], cutMs) : (c.segments || []),
      results: c.results?.length ? c.results : prev.results,
    }
  }
  return out
}

function viewsOf(run) {
  const out = {}
  for (const c of run?.cards || []) out[c.id] = c
  return out
}

// cardsOfRun is the cards a run was made of: its scenario, or for a first-version run its queries.
function cardsOfRun(run) {
  if (run?.scenarioSpec?.cards?.length) return normalizeScenario(run.scenarioSpec).cards
  if (run?.spec?.length) return normalizeScenario({ cards: run.spec }).cards
  if (run?.cards?.length) return run.cards.map((c, i) => normalizeCard({ id: c.id, label: c.label, stackId: c.stackId, nodeId: c.nodeId, database: c.database, sql: c.sql, threads: c.threads }, i))
  return (run?.queries || []).map((q, i) => normalizeCard({ id: `q${i + 1}`, label: q.label ? `Query ${i + 1}` : undefined, stackId: q.stackId, nodeId: q.nodeId, database: q.database, sql: q.sql }, i))
}

function scenarioOfRun(run) {
  if (run?.scenarioSpec) return normalizeScenario(run.scenarioSpec)
  return normalizeScenario({ name: run?.scenario || 'Untitled scenario', cards: cardsOfRun(run), cleanupSQL: run?.cleanupSQL, expect: run?.expect })
}

// longestWait is a card's longest wait (to start, at its gate), from its segments.
function longestWait(view) {
  let best = null
  ;(view?.segments || []).forEach((l, i) => (l || []).forEach((s) => {
    if ((s.s === 'waiting' || s.s === 'gated' || s.s === 'blocked') && s.b && (!best || s.b - s.a > best.seg.b - best.seg.a)) best = { session: i + 1, seg: s }
  }))
  return best
}

// laneSummary is a lane in words, for a screen reader and the row under the card's name.
function laneSummary(card, view) {
  if (!view) return ''
  const t = sumSeconds(view.seconds)
  const w = longestWait(view)
  const parts = [`${card.label || card.id}: ${view.status}${view.why ? ` (${view.why})` : ''}`]
  // "waited 7.9 s for ALTER" / "waited 4.5 s on the server (Waiting for table metadata lock)"
  if (w) {
    const why = (w.seg.why || '').replace(/^waiting(: | for )/, '').replace(/^gated: /, '')
    const what = w.seg.s === 'blocked' ? `on the server${why ? ` (${why})` : ''}` : w.seg.s === 'waiting' && why ? `for ${why.replace(/ to (start|finish)$/, '').replace(/ running ≥ .*$/, '')}` : STATE_WORD[w.seg.s]
    parts.push(`waited ${fmtMs(w.seg.b - w.seg.a)} ${what}`)
  }
  parts.push(`ran ${fmtN(t.completed)} times`)
  if (t.failed) parts.push(`${fmtN(t.failed)} failed`)
  if (t.completed) parts.push(`p95 ${fmtMs(t.p95)}`)
  return parts.join(', ')
}

export default function QueryRunner() {
  const [targets, setTargets] = useState(null)
  const [scenarios, setScenarios] = useState([])
  const [history, setHistory] = useState([])
  const [draft, setDraftState] = useState(null) // null = the gallery
  const [openId, setOpenId] = useState(null)
  const [openRule, setOpenRule] = useState(null)
  const [startPreset, setStartPreset] = useState(null)
  const [runId, setRunId] = useState(null)
  const [run, setRun] = useState(null)
  const [views, setViews] = useState({})
  const [evid, setEvid] = useState(null)
  const [runCards, setRunCards] = useState([])
  const [tab, setTab] = useState('draft') // 'draft' | 'run'
  const [past, setPast] = useState(false)
  const [compare, setCompare] = useState(null)
  const [hover, setHover] = useState(null)
  const [range, setRange] = useState(null)
  const [sel, setSel] = useState(null)
  const [asTable, setAsTable] = useState(false)
  const [serverProblems, setServerProblems] = useState([])
  const [showProblems, setShowProblems] = useState(false)
  const [showHistory, setShowHistory] = useState(false)
  const [menu, setMenu] = useState(false)
  const [cleanupOpen, setCleanupOpen] = useState(false)
  const [faultsOpen, setFaultsOpen] = useState(false)
  const [toast, setToast] = useState(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [dismissedLeft, setDismissedLeft] = useState({})
  const [dragT, setDragT] = useState(null)
  const sinceRef = useRef(0)
  const undoRef = useRef(null)
  const fileRef = useRef(null)
  const laneRef = useRef(null)
  const laneW = useWidth(laneRef, 700)
  const [dialog, ask] = useDialog()
  const visible = usePageVisible()

  const setDraft = useCallback((f) => {
    setDraftState((d) => (typeof f === 'function' ? f(d) : f))
    setServerProblems([])
  }, [])

  const flash = (text, action) => {
    setToast({ text, action, at: Date.now() })
  }
  useEffect(() => {
    if (!toast) return undefined
    const t = setTimeout(() => setToast((x) => (x === toast ? null : x)), toast.action ? 10000 : 4000)
    return () => clearTimeout(t)
  }, [toast])

  // ---- loading ----

  const loadTargets = () => queryrunApi.targets().then((t) => setTargets(Array.isArray(t) ? t : [])).catch((e) => {
    setErr(`Could not load servers: ${e.message}`)
    setTargets([])
  })
  const loadScenarios = () => queryrunApi.scenarios().then((s) => setScenarios(Array.isArray(s) ? s : [])).catch(() => setScenarios([]))
  const loadHistory = () => queryrunApi.history().then((h) => setHistory(Array.isArray(h) ? h : [])).catch(() => {})
  useEffect(() => {
    loadTargets()
    loadScenarios()
    loadHistory()
    // Reattach to a run that is still going (a reload, another tab).
    queryrunApi.running().then((list) => {
      const r = Array.isArray(list) ? list[0] : null
      if (!r) return
      const sc = normalizeScenario({ name: r.scenario || 'Untitled scenario', cards: r.spec || [], cleanupSQL: r.cleanupSQL, expect: r.expect })
      setDraftState(sc)
      setRunCards(sc.cards)
      attach(r.id)
      flash(`Reattached to the run started ${fmtTime(r.start, { seconds: false })}`)
    }).catch(() => {})
  }, [])
  useLiveRefresh(() => Promise.all([loadTargets(), loadScenarios(), loadHistory()]))

  const lastServer = useMemo(() => {
    const c = [...(draft?.cards || [])].reverse().find((x) => x.stackId && x.nodeId)
    if (c) return `${c.stackId}:${c.nodeId}`
    const s = getSharedTarget()
    if (s && (targets || []).some((t) => String(t.stackId) === String(s.stackId) && t.nodeId === s.nodeId)) return `${s.stackId}:${s.nodeId}`
    const first = (targets || [])[0]
    return first ? targetKey(first) : ''
  }, [draft?.cards, targets])

  // ---- the hand-off from the Explorer ----

  const [handed, setHanded] = useState(null)
  const [arrived, setArrived] = useState(null) // where the last cards came from, until dismissed
  const receive = (key) => (raw) => {
    const h = readCards(key, raw)
    if (h?.unread) setErr('These cards were sent by a newer page than this one. Reload DBCanvas and send them again.')
    else if (h) setHanded(h)
  }
  useHandoff('qr-cards', receive('qr-cards'))
  useHandoff('qr-sql', receive('qr-sql'))
  // A finished run, asked for by a notebook's cell.
  useHandoff('qr-run', (id) => { historyView({ id }) })
  // Filled in and nothing started: the servers are matched once the targets are in.
  useEffect(() => {
    if (!handed || targets === null) return
    const r = addCards(draft, handed, targets)
    setDraft(r.draft)
    setOpenId(r.added[0]?.id || null)
    setTab('draft')
    setPast(false)
    setHanded(null)
    if (handed.from) setArrived({ from: handed.from, notes: handed.notes || [], labels: r.added.map((c) => c.label), proxies: r.proxies, asked: r.draft.cards.length - r.added.length })
    if (r.left > 0) setErr(`A scenario holds 16 cards: ${r.left} ${r.left === 1 ? 'was' : 'were'} left out.`)
    else if (r.missing.length) setErr(`${r.missing.join(' and ')}: that server is not one the Query Runner can reach right now. Pick a server for ${r.missing.length === 1 ? 'it' : 'them'}.`)
  }, [handed, targets])

  // The other way: a card, or a statement of a run, in an Explorer tab. Nothing runs there either.
  const explore = (h) => {
    sendHandoff('dex-open', JSON.stringify(h))
    location.hash = 'database-explorer'
    nudgeHandoff()
  }
  const exploreStatement = (id, s, opts) => {
    const c = cards.find((x) => x.id === id)
    if (c) explore(statementToTab(c, s, { engine: views?.[id]?.engine || '', ...opts }))
  }
  // A finished run becomes a cell of the open notebook, or of the newest one.
  const keepRun = async () => {
    try {
      // Its cards go with it, so that Run all starts them again.
      const [full, seen] = await Promise.all([notebookApi.queryRun(runId), notebookApi.runView(runId)])
      const to = await addToNotebook({ ...runCellOf({ ...run, ...full, scenarioSpec: full.scenarioSpec || run.scenarioSpec }), run: seen })
      flash(`Added to the notebook ${to.title}.`)
    } catch (e) { setErr(e.message) }
  }
  const exploreCard = (c) => (c.stackId && c.nodeId ? () => explore(cardToTab(c)) : null)

  // ---- running ----

  const attach = (id) => {
    sinceRef.current = 0
    setRunId(id)
    setRun({ id, phase: 'starting', status: 'running', cards: [] })
    setViews({})
    setEvid(null)
    setTab('run')
    setPast(false)
    setSel(null)
    setRange(null)
  }

  const live = !!run && run.phase !== 'finished' && !past
  usePolling(async () => {
    if (!runId) return
    try {
      const since = sinceRef.current
      const r = await queryrunApi.status(runId, since)
      setRun(r)
      setViews((h) => mergeViews(h, r, since))
      setEvid((h) => mergeEvidence(h, r.evidence, since))
      const lens = (r.cards || []).filter((c) => c.seconds).map((c) => (since ? Math.max(since - 1, 0) : 0) + c.seconds.length)
      if (lens.length) sinceRef.current = Math.max(0, Math.min(...lens))
      if (r.phase === 'finished') loadHistory()
    } catch (e) {
      if (e.status === 404) { setRun((x) => ({ ...x, phase: 'finished', outcome: 'failed', message: 'The run is gone (DBCanvas restarted?)' })) }
    }
  }, 800, { enabled: !!runId && live })

  // When a run finishes, the drawer opens on its most notable event: the first error class, else the longest wait.
  const finishedRef = useRef(null)
  useEffect(() => {
    if (!run || run.phase !== 'finished' || past || finishedRef.current === run.id) return
    finishedRef.current = run.id
    const cards = run.cards || []
    const withErr = cards.find((c) => c.errors?.length)
    if (withErr) {
      const first = (withErr.seconds || []).find((s) => s.failed > 0)
      setSel({ kind: 'error', card: withErr.id, t: first ? first.t : 0 })
      return
    }
    let best = null
    for (const c of cards) {
      const w = longestWait(views[c.id] || c)
      if (w && (!best || w.seg.b - w.seg.a > best.w.seg.b - best.w.seg.a)) best = { c, w }
    }
    if (best && best.w.seg.b - best.w.seg.a > 300) setSel({ kind: 'segment', card: best.c.id, session: best.w.session, seg: best.w.seg })
  }, [run?.phase, run?.id])

  const problems = useMemo(() => {
    if (!draft) return []
    const own = validate(draft)
    return [...own, ...serverProblems.filter((s) => !own.some((o) => o.card === s.card && o.field === s.field))]
  }, [draft, serverProblems])
  const blockers = blocking(problems)

  async function doRun() {
    if (!draft || live || busy) return
    setShowProblems(true)
    if (blockers.length) {
      const first = blockers.find((p) => p.card)
      if (first) setOpenId(first.card)
      if (blockers.some((p) => /^(faults|evidence)/.test(p.field))) setFaultsOpen(true)
      return
    }
    // A fault is applied only with the server's name typed for this run (never kept).
    const labelOfCard = (id) => { const c = draft.cards.find((x) => x.id === id); return c ? serverName(targets, c) : '' }
    const confirms = {}
    for (const f of draft.faults || []) {
      const name = labelOfCard(f.node)
      if (!name || confirms[name] !== undefined) continue
      const what = [...new Set((draft.faults || []).filter((g) => labelOfCard(g.node) === name).map((g) => FAULT_KINDS[g.kind] || g.kind))].join(', ')
      const typed = await ask.prompt({ title: `Faults on ${name}`, body: `This run will ${what} on ${name}, and undo it after its hold, at Stop, at the run's end, or by the watchdog on the node. Type the server's name, ${name}, to confirm it for this run.`, label: 'Server name', confirmLabel: 'Run with the faults' })
      if (!typed) return
      confirms[name] = typed.trim()
    }
    setBusy(true)
    setErr('')
    try {
      const res = await queryrunApi.start(scenarioToRequest(draft, confirms, labelOfCard))
      setServerProblems((res.warnings || []).filter((w) => w.warning))
      setRunCards(draft.cards.map((c) => ({ ...c })))
      finishedRef.current = null
      attach(res.runId)
      setOpenId(null)
      setCompare((c) => c)
    } catch (e) {
      if (e.problems) {
        setServerProblems(e.problems)
        if (e.problems.some((p) => /^(faults|evidence)/.test(p.field || ''))) setFaultsOpen(true)
        const first = e.problems.find((p) => p.card && !p.warning)
        if (first) setOpenId(first.card)
      } else setErr(e.message)
    } finally { setBusy(false) }
  }

  async function doStop() {
    if (!runId || !live) return
    try {
      const r = await queryrunApi.stop(runId)
      setRun((x) => ({ ...x, ...r, cards: x?.cards || r.cards }))
    } catch (e) { setErr(e.message) }
  }

  // ---- editing ----

  const updateCard = (id, patch) => setDraft((d) => ({ ...d, cards: d.cards.map((c) => (c.id === id ? { ...c, ...patch } : c)) }))
  const addCard = () => setDraft((d) => {
    const base = d || emptyScenario()
    if (base.cards.length >= 16) { flash('At most 16 cards'); return base }
    const { stackId, nodeId } = splitTargetKey(lastServer)
    const c = newCard(base.cards.length + 1, { stackId, nodeId, database: base.cards[base.cards.length - 1]?.database || '' })
    setOpenId(c.id)
    setTab('draft')
    return { ...base, cards: [...base.cards, c] }
  })
  const remember = (msg) => { undoRef.current = { cards: draft.cards, msg }; flash(msg, 'Undo') }
  const removeCard = (id) => {
    remember(`Removed ${draft.cards.find((c) => c.id === id)?.label || 'the card'}`)
    setDraft((d) => ({ ...d, cards: d.cards.filter((c) => c.id !== id).map((c) => ({
      ...c,
      start: c.start?.card === id ? { kind: '' } : c.start,
      stop: c.stop?.afterCard === id ? { ...c.stop, afterCard: '' } : c.stop,
    })) }))
    if (openId === id) setOpenId(null)
  }
  const duplicateCard = (id) => setDraft((d) => {
    const i = d.cards.findIndex((c) => c.id === id)
    if (i < 0 || d.cards.length >= 16) return d
    const src = d.cards[i]
    let label = `${src.label || 'Query'} copy`
    for (let n = 2; d.cards.some((c) => c.label === label); n++) label = `${src.label || 'Query'} copy ${n}`
    const c = { ...JSON.parse(JSON.stringify(src)), id: newCardId(), label }
    setOpenId(c.id)
    return { ...d, cards: [...d.cards.slice(0, i + 1), c, ...d.cards.slice(i + 1)] }
  })
  const moveCard = (id, to) => {
    remember('Reordered the cards')
    setDraft((d) => {
      const from = d.cards.findIndex((c) => c.id === id)
      if (from < 0 || to < 0 || to >= d.cards.length || from === to) return d
      const cards = [...d.cards]
      const [c] = cards.splice(from, 1)
      cards.splice(to, 0, c)
      return { ...d, cards }
    })
  }
  const undo = () => {
    const u = undoRef.current
    if (!u) return
    undoRef.current = null
    setDraft((d) => ({ ...d, cards: u.cards }))
    setToast(null)
  }

  const loadScenario = (sc, server) => {
    const s = normalizeScenario(JSON.parse(JSON.stringify(sc)))
    if (server) {
      const { stackId, nodeId } = splitTargetKey(server)
      s.cards = s.cards.map((c) => ({ ...c, stackId, nodeId }))
    }
    delete s.preset
    setDraft(s)
    setTab('draft')
    setPast(false)
    setOpenId(null)
    setShowProblems(false)
  }

  async function saveScenario() {
    const name = await ask.prompt({ title: 'Save scenario', label: 'Name', defaultValue: draft.name && draft.name !== 'Untitled scenario' ? draft.name : '' })
    if (!name) return
    const presetClash = scenarios.some((s) => s.preset && s.name === name)
    if (presetClash) { setErr(`"${name}" is a preset's name, and presets are read-only. Pick another name.`); return }
    try {
      await queryrunApi.saveScenario(scenarioToFile({ ...draft, name }))
      setDraft((d) => ({ ...d, name }))
      loadScenarios()
      flash(`Saved "${name}"`)
    } catch (e) { setErr(`Could not save: ${e.message}`) }
  }

  const exportFile = async () => {
    const blob = new Blob([await exportYAML(draft)], { type: 'application/yaml' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = `${(draft.name || 'scenario').replace(/[^\w.-]+/g, '-').toLowerCase()}.yaml`
    a.click()
    setTimeout(() => URL.revokeObjectURL(a.href), 1000)
  }
  const importFile = (file) => {
    if (!file) return
    file.text().then(importYAML).then((sc) => { loadScenario(sc, ''); flash(`Imported "${file.name}"`) })
      .catch((e) => setErr(`Could not import ${file.name}: ${e.message}`))
  }

  const addExpect = (line) => {
    setDraft((d) => ({ ...d, expect: [...(d?.expect || []), line] }))
    flash(`Expectation added: ${expectWords(line)}`)
  }

  // ---- history ----

  const historyRows = useMemo(() => history.map(qrHistoryRun), [history])
  const fullRun = async (r) => {
    const full = await queryrunApi.status(r.id, 0)
    if (!full.scenarioSpec) {
      // A run still in memory answers without its scenario; the run list has it.
      const list = await queryrunApi.runs().catch(() => [])
      const m = (list || []).find((x) => x.id === r.id)
      if (m) full.spec = m.spec
    }
    return full
  }
  const historyLoad = async (r, andRun = false) => {
    try {
      const full = await fullRun(r)
      loadScenario(scenarioOfRun(full.scenarioSpec || full.spec ? full : r.raw), '')
      setShowHistory(false)
      if (andRun) setTimeout(() => document.dispatchEvent(new CustomEvent('qr:run')), 50)
    } catch (e) { setErr(e.message) }
  }
  const historyView = async (r) => {
    try {
      const full = await fullRun(r)
      setRunId(full.id)
      setRun(full)
      setViews(viewsOf(full))
      setEvid(full.evidence || null)
      setRunCards(cardsOfRun(full))
      setPast(true)
      setTab('run')
      setSel(null)
      setRange(null)
      setShowHistory(false)
    } catch (e) { setErr(e.message) }
  }
  const historyCompare = async (r) => {
    if (compare?.id === r.id) { setCompare(null); return }
    try {
      const full = await fullRun(r)
      const byLabel = {}
      for (const c of full.cards || []) { byLabel[c.label] = c; byLabel[c.id] = c }
      setCompare({ id: r.id, row: qrHistoryRun(full), views: byLabel, title: full.scenario || r.title, at: full.start })
      setShowHistory(false)
    } catch (e) { setErr(e.message) }
  }
  useEffect(() => {
    const h = () => doRun()
    document.addEventListener('qr:run', h)
    return () => document.removeEventListener('qr:run', h)
  })

  // ---- what the grid shows ----

  const showRun = tab === 'run' && !!run
  const cards = showRun ? (runCards.length ? runCards : cardsOfRun(run)) : (draft?.cards || [])
  const readOnly = showRun
  const thePlan = useMemo(() => plan(draft?.cards || []), [draft?.cards])
  const nowS = run?.nowMs != null ? run.nowMs / 1000 : 0
  const total = useMemo(() => {
    if (showRun) {
      let end = nowS
      if (live) for (const p of plan(cards).values()) end = Math.max(end, Math.min(p.end, nowS + 20))
      if (compare) for (const v of Object.values(compare.views)) end = Math.max(end, (v.endedMs || 0) / 1000)
      return Math.max(5, Math.ceil(end * 1.04))
    }
    let end = 0
    for (const p of thePlan.values()) end = Math.max(end, p.unbounded && !p.endWhy.startsWith('stops') ? Math.min(p.end, p.start + Math.max(10, p.limit / 3)) : p.end)
    return Math.max(10, Math.ceil(end * 1.08))
  }, [showRun, nowS, live, thePlan, compare, cards])
  const domain = range ? [range[0], range[1]] : [0, total]
  const leftOpen = (run?.cards || []).flatMap((c) => (c.left || []).filter((l) => !l.ended && !dismissedLeft[`${c.id}/${l.session}`]).map((l) => ({ ...l, cardId: c.id })))

  // ---- pointer gestures ----

  const onRangeDrag = (e, x) => {
    if (e.button !== 0) return
    const svg = e.currentTarget.ownerSVGElement || e.currentTarget
    const left = svg.getBoundingClientRect().left
    const t0 = x.inv(e.clientX - left)
    let t1 = t0
    const move = (ev) => { t1 = x.inv(ev.clientX - left); setRange([Math.max(0, Math.min(t0, t1)), Math.max(t0, t1)]) }
    const up = () => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', up)
      if (Math.abs(t1 - t0) < 0.2) { setRange(null); return }
      const a = Math.max(0, Math.min(t0, t1))
      const b = Math.max(t0, t1)
      setRange([a, b])
      setSel({ kind: 'range', from: a, to: b })
    }
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', up)
  }

  const onStartDrag = (card) => (e, x) => {
    if (readOnly || e.button !== 0) return
    e.stopPropagation()
    const svg = e.currentTarget.ownerSVGElement
    const left = svg.getBoundingClientRect().left
    const snap = (t) => Math.max(0, Math.round(t * 10) / 10)
    const move = (ev) => setDragT({ id: card.id, t: snap(x.inv(ev.clientX - left)) })
    const up = (ev) => {
      window.removeEventListener('pointermove', move)
      window.removeEventListener('pointerup', up)
      setDragT(null)
      const row = document.elementFromPoint(ev.clientX, ev.clientY)?.closest?.('[data-card-row]')
      const other = row?.getAttribute('data-card-row')
      if (other && other !== card.id) {
        setOpenId(card.id)
        setStartPreset({ kind: 'card', card: other, event: 'starts' })
        setOpenRule('start')
        return
      }
      const t = snap(x.inv(ev.clientX - left))
      updateCard(card.id, { start: t > 0 ? { kind: 'delay', delayMs: Math.round(t * 1000) } : { kind: '' } })
    }
    window.addEventListener('pointermove', move)
    window.addEventListener('pointerup', up)
  }

  // ---- keyboard (spec 8.9) ----

  useEffect(() => {
    if (!visible) return undefined
    const onKey = (e) => {
      if (e.defaultPrevented) return // an editor or a row already handled it
      const mod = e.metaKey || e.ctrlKey
      const inField = isField(document.activeElement)
      if (mod && e.key === 'Enter') { e.preventDefault(); if (tab === 'draft' || !live) doRun(); return }
      if (mod && e.key === '.') { e.preventDefault(); doStop(); return }
      if (mod && (e.key === 'd' || e.key === 'D') && openId && !readOnly) { e.preventDefault(); duplicateCard(openId); return }
      if (mod && (e.key === 'z' || e.key === 'Z') && !inField && undoRef.current) { e.preventDefault(); undo(); return }
      if (inField || mod || e.altKey) return
      const list = cards
      const i = list.findIndex((c) => c.id === openId)
      if (e.key === 'n' || e.key === 'N') { e.preventDefault(); if (!draft) { setDraft(emptyScenario()); setTimeout(addCard, 0) } else addCard() }
      else if (e.key === 'j' || e.key === 'J') { if (list.length) setOpenId(list[Math.min(list.length - 1, i + 1)].id) }
      else if (e.key === 'k' || e.key === 'K') { if (list.length) setOpenId(list[Math.max(0, i - 1)].id) }
      else if (e.key === 'Escape') {
        if (openRule) setOpenRule(null)
        else if (range) { setRange(null); setSel(null) }
        else if (openId) setOpenId(null)
        else if (sel) setSel(null)
      } else if (e.key === 'Enter' && !openId && list.length) setOpenId(list[0].id)
      else if ((e.key === 'ArrowLeft' || e.key === 'ArrowRight') && showRun) {
        e.preventDefault()
        const dir = e.key === 'ArrowRight' ? 1 : -1
        const cur = hover ?? (dir > 0 ? domain[0] - 1 : domain[1])
        if (e.shiftKey) {
          const events = new Set()
          for (const v of Object.values(views)) {
            if (v.startedMs != null) events.add(v.startedMs / 1000)
            if (v.endedMs != null) events.add(v.endedMs / 1000)
            for (const s of v.seconds || []) if (s.failed) events.add(s.t)
          }
          const sorted = [...events].sort((a, b) => a - b)
          const next = dir > 0 ? sorted.find((t) => t > cur + 0.01) : [...sorted].reverse().find((t) => t < cur - 0.01)
          if (next != null) setHover(next)
        } else setHover(Math.min(domain[1], Math.max(domain[0], Math.floor(cur) + dir + 0.5)))
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  // ---- render ----

  const runStatus = run ? (run.phase === 'starting' ? 'starting' : run.phase === 'finished' ? run.outcome || run.status : 'running') : null
  const checks = run?.expectations || []
  const problemsFor = (id) => (showProblems || serverProblems.length ? problems : problems.filter((p) => p.field !== 'server' && p.field !== 'sql')).filter((p) => p.card === id)
  const runTitle = blockers.length
    ? `Fix ${blockers.length} ${blockers.length === 1 ? 'problem' : 'problems'} to run:\n${blockers.slice(0, 6).map((p) => `${p.card ? `${draft.cards.find((c) => c.id === p.card)?.label || p.card} · ` : ''}${p.message}`).join('\n')}`
    : live ? 'A run is going; this draft runs when it ends' : 'Run (⌘/Ctrl+Enter)'

  if (!draft && !run) {
    return (
      <div className="space-y-4">
        <PageTitle onImport={() => fileRef.current?.click()} onHistory={() => setShowHistory(true)} />
        {err && <ErrBar text={err} onClose={() => setErr('')} />}
        <Gallery presets={scenarios.filter((s) => s.preset)} saved={scenarios.filter((s) => !s.preset)} targets={targets} lastServer={lastServer}
          onLoad={loadScenario} onEmpty={() => { setDraft(emptyScenario()); setTimeout(addCard, 0) }} onImport={() => fileRef.current?.click()} />
        <input ref={fileRef} type="file" accept=".yaml,.yml,.json" className="hidden" onChange={(e) => { importFile(e.target.files?.[0]); e.target.value = '' }} />
        {showHistory && <HistoryPanel runs={historyRows} onClose={() => setShowHistory(false)} onLoad={(r) => historyLoad(r)} onRunAgain={(r) => historyLoad(r, true)} onView={historyView} onCompare={historyCompare} />}
        {dialog}
        <Toast toast={toast} onAction={undo} onClose={() => setToast(null)} />
      </div>
    )
  }

  return (
    <div className="space-y-3" onDragOver={(e) => e.preventDefault()}>
      <Patterns />
      <input ref={fileRef} type="file" accept=".yaml,.yml,.json" className="hidden" onChange={(e) => { importFile(e.target.files?.[0]); e.target.value = '' }} />

      {/* The run bar. */}
      <div className="flex h-12 flex-nowrap items-center gap-2 rounded-lg border bg-surface px-3" aria-label="Run bar" role="toolbar">
        <div className="relative flex min-w-0 shrink items-center gap-1">
          {draft && !readOnly ? (
            <input aria-label="Scenario name" value={draft.name} onChange={(e) => setDraft((d) => ({ ...d, name: e.target.value }))}
              className="w-44 min-w-0 truncate rounded-md border border-transparent bg-transparent px-1.5 py-1 text-sm font-semibold hover:border-border focus:border-primary focus:outline-none xl:w-56" />
          ) : <span className="max-w-[11rem] truncate px-1.5 text-sm font-semibold xl:max-w-[14rem]" title={run?.scenario || draft?.name || 'Run'}>{run?.scenario || draft?.name || 'Run'}</span>}
          <button type="button" aria-label="Scenario menu" aria-expanded={menu} onClick={() => setMenu((m) => !m)} className="rounded px-1.5 py-1 text-muted hover:bg-surface2">▾</button>
          {menu && (
            <ScenarioMenu onClose={() => setMenu(false)} scenarios={scenarios}
              onNew={() => { setDraft(emptyScenario()); setRun(null); setRunId(null); setTab('draft'); setTimeout(addCard, 0) }}
              onGallery={() => { setDraft(null); setRun(null); setRunId(null); setTab('draft'); setPast(false) }}
              onLoad={(sc) => loadScenario(sc, lastServer)} onImport={() => fileRef.current?.click()} onExport={exportFile}
              onCleanup={() => setCleanupOpen(true)} onFaults={() => { setFaultsOpen(true); setTab('draft') }} onDelete={async (sc) => {
                if (await ask.confirm({ title: `Delete "${sc.name}"?`, body: 'The scenario file is removed. Runs made from it stay in History.', confirmLabel: 'Delete', danger: true })) {
                  queryrunApi.deleteScenario(sc.name).then(loadScenarios).catch((e) => setErr(e.message))
                }
              }} canExport={!!draft} />
          )}
        </div>
        {run && draft && (live || past || tab === 'run') && (
          <div role="tablist" aria-label="Run or draft" className="flex shrink-0 items-center gap-0.5 rounded-lg border p-0.5 text-xs">
            <button type="button" role="tab" aria-selected={tab === 'run'} onClick={() => setTab('run')} className={`rounded-md px-2 py-0.5 ${tab === 'run' ? 'bg-primary/15 font-semibold text-primary' : 'text-muted'}`}>{past ? 'Past run' : live ? 'Run' : 'Last run'}</button>
            <button type="button" role="tab" aria-selected={tab === 'draft'} onClick={() => setTab('draft')} className={`rounded-md px-2 py-0.5 ${tab === 'draft' ? 'bg-primary/15 font-semibold text-primary' : 'text-muted'}`}>{live ? 'Draft · next run' : 'Draft'}</button>
          </div>
        )}
        {live ? (
          <Button variant="danger" size="sm" className="shrink-0" onClick={doStop} title="Stop (⌘/Ctrl+.)" aria-keyshortcuts="Meta+. Control+.">■ Stop <kbd className="ml-1 hidden font-mono text-[10px] opacity-70 xl:inline">⌘.</kbd></Button>
        ) : (
          <Button size="sm" className="shrink-0" onClick={doRun} disabled={!draft || busy || blockers.length > 0} why={runTitle} title={runTitle} aria-keyshortcuts="Meta+Enter Control+Enter">
            ▶ {run && !past ? 'Run again' : 'Run'} <kbd className="ml-1 hidden font-mono text-[10px] opacity-70 xl:inline">⌘↵</kbd>
          </Button>
        )}
        {!live && draft && blockers.length > 0 && (
          <button type="button" className="shrink-0 whitespace-nowrap text-xs text-danger hover:underline" onClick={() => { setShowProblems(true); setOpenId(blockers.find((p) => p.card)?.card || null); setTab('draft') }}>
            Fix {blockers.length} {blockers.length === 1 ? 'problem' : 'problems'}<span className="hidden xl:inline"> to run</span>
          </button>
        )}
        {run && (
          <>
            <span className="shrink-0 font-mono text-sm tabular-nums" aria-label="Run clock">{fmtClock(run.nowMs)}</span>
            <span className="shrink-0"><StatusPill tone={OUTCOME_TONE[runStatus] || 'muted'} label={outcomeLabel(runStatus)} /></span>
            {checks.length > 0 && (
              <span className={`shrink-0 whitespace-nowrap text-xs ${checks.every((c) => c.pass) ? 'text-success' : 'text-danger'}`}
                aria-label={`Expected: ${checks.filter((c) => c.pass).length} of ${checks.length} seen`} title={`Expected: ${checks.filter((c) => c.pass).length} of ${checks.length} seen`}>
                {checks.every((c) => c.pass) ? '✓' : '✗'} {checks.filter((c) => c.pass).length}/{checks.length}<span className="hidden xl:inline"> expected</span>
              </span>
            )}
            {live && tab === 'run' && <Button size="sm" variant="subtle" className="shrink-0 whitespace-nowrap" onClick={() => setTab('draft')}>Edit<span className="hidden xl:inline">&nbsp;for next run</span></Button>}
            {live && <WatchIn cards={cards} targets={targets} onWatch={explore} />}
          </>
        )}
        <span className="ml-auto flex shrink-0 items-center gap-0.5 xl:gap-1.5">
          {/* Labels show from 1280 px; below, the icons carry the names. */}
          <Button size="sm" variant="ghost" onClick={() => setShowHistory(true)} aria-label="History" title="History"><Icon.Timeline size={14} /><span className="hidden xl:inline"> History</span></Button>
          {draft && <Button size="sm" variant="ghost" onClick={saveScenario} aria-label="Save scenario" title="Save scenario"><Icon.Disk size={14} /><span className="hidden xl:inline"> Save</span></Button>}
          {run?.phase === 'finished' && runId && run.outcome !== 'failed' && tab === 'run' && <Button size="sm" variant="ghost" onClick={keepRun} aria-label="Add this run to a notebook" title="Add this run to the Database Explorer's open notebook, or to the newest one, with its figures by card"><Icon.Text size={14} /><span className="hidden 2xl:inline"> Add this run to a notebook</span></Button>}
          {run && runId && <Button size="sm" variant="ghost" onClick={() => window.open(queryrunApi.reportURL(runId, range?.[0], range?.[1]), '_blank')} aria-label={range ? 'Report of the selected range' : 'Report'} title={range ? 'Markdown report of the selected range' : 'Markdown report of the run'}><Icon.File size={14} /><span className="hidden xl:inline"> Report</span></Button>}
        </span>
      </div>

      {err && <ErrBar text={err} onClose={() => setErr('')} />}
      {arrived && draft && !showRun && <Arrived info={arrived} onClose={() => setArrived(null)} />}
      {run?.phase === 'starting' && (
        <div className="rounded-lg border border-info/40 bg-info/5 px-3 py-2 text-xs" role="status">
          <p className="font-medium">Connecting {cards.filter((c) => !c.skip).reduce((a, c) => a + (Number(c.threads) || 0), 0)} sessions…</p>
          <ol className="mt-1 list-inside list-decimal text-muted">{(run.steps || []).map((s, i) => <li key={i}>{s}</li>)}</ol>
        </div>
      )}
      {run?.phase === 'finished' && run.outcome === 'failed' && run.message && (
        <ErrBar text={`The run did not start: ${run.message}`} />
      )}
      {(run?.warnings || []).length > 0 && tab === 'run' && (
        <div className="rounded-lg border border-warning/40 bg-warning/10 px-3 py-1.5 text-xs text-warning">{run.warnings.map((w) => w.message).join(' · ')}</div>
      )}
      {past && run && (
        <div className="flex flex-wrap items-center gap-2 rounded-lg border bg-surface2/60 px-3 py-1.5 text-xs">
          <span>Run of {fmtTime(run.start, { seconds: false })}{run.scenario ? ` · ${run.scenario}` : ''} · read-only</span>
          <Button size="sm" variant="subtle" onClick={() => { loadScenario(scenarioOfRun(run), '') }}>Load into editor</Button>
          <Button size="sm" variant="subtle" onClick={() => { loadScenario(scenarioOfRun(run), ''); setTimeout(() => document.dispatchEvent(new CustomEvent('qr:run')), 50) }}>Run again</Button>
          <Button size="sm" variant="subtle" onClick={() => setShowHistory(true)}>Compare with…</Button>
        </div>
      )}
      {leftOpen.map((l) => (
        <div key={`${l.cardId}/${l.session}`} role="alert" className="flex flex-wrap items-center gap-2 rounded-lg border border-warning/50 bg-warning/10 px-3 py-1.5 text-xs">
          <span><code className="font-mono">{clip(l.sql, 60)}</code> is still running on {l.server} (id {l.serverId}), left by {l.label}.</span>
          <Button size="sm" variant="danger" onClick={() => queryrunApi.kill(runId, l.cardId, l.session).then(() => flash('Kill sent')).catch((e) => setErr(e.message))}>Kill it</Button>
          <Button size="sm" variant="subtle" onClick={() => setDismissedLeft((d) => ({ ...d, [`${l.cardId}/${l.session}`]: true }))}>Leave it</Button>
        </div>
      ))}
      {compare && (
        <div className="flex flex-wrap items-center gap-2 rounded-lg border border-primary/30 bg-primary/5 px-3 py-1.5 text-xs">
          <span>Comparing with <b>{compare.title}</b> of {fmtTime(compare.at, { seconds: false })}: its lanes are outlined, its series dashed.</span>
          <Button size="sm" variant="subtle" onClick={() => setCompare(null)}>Stop comparing</Button>
        </div>
      )}

      {/* The grid: cards and lanes on one axis. */}
      <div role="table" aria-label="Cards and their lanes" className="overflow-hidden rounded-lg border bg-surface">
        <div role="row" className="flex items-end border-b">
          <div role="columnheader" className="w-[300px] shrink-0 px-3 py-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted">
            Card {readOnly && <span className="font-normal normal-case">· read-only{live ? ' while running' : ''}</span>}
          </div>
          <div role="columnheader" ref={laneRef} className="min-w-0 flex-1 pr-3">
            <Axis domain={domain} width={laneW - 12} now={showRun && live ? nowS : null} label="" onRangeDrag={showRun ? onRangeDrag : undefined} />
          </div>
        </div>
        {cards.map((c, i) => {
          const v = views[c.id]
          const probs = showRun ? [] : problemsFor(c.id)
          const nErr = probs.filter((p) => !p.warning).length
          const open = openId === c.id
          const p = thePlan.get(c.id)
          const previewP = dragT?.id === c.id && p ? { ...p, start: dragT.t, end: dragT.t + (p.end - p.start), startWhy: `+${fmtMs(dragT.t * 1000)}` } : p
          const summary = showRun ? laneSummary(c, v) : `${c.label || c.id}: ${startSentence(c, cards)}`
          return (
            <div key={c.id} role="row" data-card-row={c.id} className={`border-b last:border-0 ${c.skip ? 'opacity-55' : ''}`}
              onDrop={(e) => { const id = e.dataTransfer.getData('text/qr-card'); if (id && id !== c.id) { e.preventDefault(); moveCard(id, i) } }}>
              <div className="flex items-stretch" style={{ minHeight: LANE_H }}>
                <div role="rowheader" className={`flex w-[300px] shrink-0 cursor-pointer items-center gap-2 px-3 ${open ? 'bg-primary/5' : 'hover:bg-surface2/60'}`}
                  onClick={() => { setOpenId(open ? null : c.id); setOpenRule(null); setStartPreset(null) }}
                  onKeyDown={(e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); setOpenId(open ? null : c.id) } }}
                  tabIndex={0} aria-expanded={open}
                  aria-label={`${c.label || c.id}${showRun && v ? `, ${outcomeLabel(v.status)}` : ''}${nErr ? `, ${nErr} ${nErr === 1 ? 'problem' : 'problems'}` : ''}, ${open ? 'open' : 'closed'}`}>
                  {!readOnly && (
                    <span aria-hidden="true" draggable className="cursor-grab select-none text-muted" title="Drag to reorder (order is for reading; start rules decide timing)"
                      onClick={(e) => e.stopPropagation()}
                      onDragStart={(e) => { e.dataTransfer.setData('text/qr-card', c.id); e.dataTransfer.effectAllowed = 'move' }}>⋮⋮</span>
                  )}
                  <span className="h-2.5 w-2.5 shrink-0 rounded-full" style={{ background: colorOf(i) }} aria-hidden="true" />
                  <span className="min-w-0 flex-1">
                    <span className="flex items-center gap-1.5">
                      <span className="truncate text-sm font-semibold">{c.label || c.id}</span>
                      {c.skip && <span className="text-[10px] text-muted">skipped</span>}
                      {nErr > 0 && <span className="inline-flex items-center gap-0.5 text-[10px] font-semibold text-danger" title={probs.map((x) => x.message).join('\n')}><span className="h-1.5 w-1.5 rounded-full bg-danger" />{nErr}</span>}
                    </span>
                    <span className="block truncate text-[11px] text-muted">
                      {showRun && v ? <RowLive card={c} view={v} /> : <>{serverLabel(targets, c)} · {c.threads}×{Number(c.count) > 0 ? c.count : '∞'} · {startSentence(c, cards)}</>}
                    </span>
                  </span>
                  {showRun && v && <StatusPill tone={OUTCOME_TONE[v.status] || 'muted'} label={outcomeLabel(v.status)} title={v.why || ''} />}
                </div>
                <div role="cell" className="min-w-0 flex-1 pr-3 focus:outline-none focus-visible:ring-2 focus-visible:ring-primary/50" aria-label={summary}
                  tabIndex={showRun ? 0 : -1} title={showRun ? '← → move one second; Shift jumps to events' : undefined}>
                  {showRun
                    ? <LiveLane card={c} idx={i} view={v} domain={domain} width={laneW - 12} now={nowS} threads={Number(c.threads)}
                        ghost={compare?.views?.[c.label] || compare?.views?.[c.id]} hover={hover} onHover={setHover} onPick={setSel} onRangeDrag={onRangeDrag} label={summary} />
                    : <PlanLane card={c} idx={i} p={c.skip ? null : previewP} domain={domain} width={laneW - 12} onDragStart={onStartDrag(c)} label={summary} problem={nErr > 0} />}
                </div>
              </div>
              {open && showRun && v && (
                <div className="border-t bg-surface2/40 px-3 py-2">
                  <div className="flex items-start gap-3">
                    <div className="w-[288px] shrink-0 space-y-1 text-[11px]">
                      <p className="font-mono text-muted">{clip(c.sql, 140)}</p>
                      <p>{laneSummary(c, v)}</p>
                      {(v.notes || []).map((n, k) => <p key={k} className="text-warning">{n}</p>)}
                      <button type="button" className="text-primary hover:underline" onClick={() => { setTab('draft'); setOpenId(c.id) }}>Edit this card for the next run</button>
                      {exploreCard(c) && <button type="button" className="block text-primary hover:underline" onClick={exploreCard(c)}>Open in Database Explorer</button>}
                    </div>
                    <div className="min-w-0 flex-1"><SessionStrips view={v} idx={i} domain={domain} width={laneW - 12 - 300} now={nowS} onPick={setSel} /></div>
                  </div>
                  {(v.results || []).length > 0 && <Results results={v.results} />}
                </div>
              )}
              {open && !showRun && draft && (
                <CardEditor card={c} cards={cards} targets={targets} problems={problemsFor(c.id)} readOnly={false}
                  onChange={(patch) => updateCard(c.id, patch)} onRun={doRun} onDuplicate={() => duplicateCard(c.id)} onRemove={() => removeCard(c.id)}
                  onExplore={exploreCard(c)} onSkip={() => updateCard(c.id, { skip: !c.skip })} openRule={openRule} setOpenRule={(r) => { setOpenRule(r); if (!r) setStartPreset(null) }} lastServer={lastServer}
                  startPreset={startPreset} />
              )}
            </div>
          )
        })}
        {!showRun && draft && (
          <div role="row" className="border-t text-xs"><div role="cell" className="flex items-center gap-2 px-3 py-2">
            <Button size="sm" variant="subtle" className="shrink-0 whitespace-nowrap" onClick={addCard} disabled={draft.cards.length >= 16}><Icon.Plus size={13} /> Add card <kbd className="ml-1 font-mono text-[10px] text-muted" aria-hidden="true">N</kbd></Button>
            <Button size="sm" variant="ghost" className="shrink-0 whitespace-nowrap" onClick={() => { setDraft(null); setRun(null); setRunId(null) }}>Presets</Button>
            <Button size="sm" variant="ghost" className="shrink-0 whitespace-nowrap" onClick={() => setFaultsOpen((o) => !o)} aria-expanded={faultsOpen || draft.faults?.length > 0}>
              Faults and evidence{draft.faults?.length ? ` (${draft.faults.length})` : ''}
            </Button>
            <span className="ml-auto min-w-0 text-muted">Dashed lines are start rules. Drag a start mark to set a delay; drop it on another card to start after that card.</span>
          </div></div>
        )}
      </div>

      {/* Charts and drawer, on the same axis. */}
      <div className="rounded-lg border bg-surface">
        {showRun ? (
          <div className="py-2 pr-3">
            <Charts cards={cards} views={views} ghosts={compare?.views} domain={domain} width={laneW - 12} now={live ? nowS : null}
              hover={hover} onHover={setHover} onRangeDrag={onRangeDrag} range={range} asTable={asTable} onToggleTable={() => setAsTable((x) => !x)} />
          </div>
        ) : (
          <p className="px-3 py-3 text-xs text-muted">Completed per second, latency and errors appear here, on the lanes' time axis, when the run starts.</p>
        )}
        {hover != null && showRun && <HoverLine cards={cards} views={views} t={hover} />}
        {showRun && <Drawer runId={past ? null : runId} sel={sel} cards={cards} views={views} onClose={() => { setSel(null); setRange(null) }} onExpect={addExpect} onExplore={exploreStatement} />}
      </div>

      {compare && run && (
        <div className="rounded-lg border bg-surface p-3">
          <RunCompare a={compare.row} b={qrHistoryRun(run)} metrics={QR_METRICS} />
        </div>
      )}

      {showRun && run?.phase === 'finished'
        ? <ExpectPanel results={checks} onWhy={(r) => {
            const c = cards.find((x) => x.label === r.card || x.id === r.card)
            const w = c && longestWait(views[c.id])
            if (w) setSel({ kind: 'segment', card: c.id, session: w.session, seg: w.seg })
            else if (c) setSel({ kind: 'second', card: c.id, t: 0 })
          }} />
        : <ExpectPanel draft lines={draft?.expect} onRemove={(i) => setDraft((d) => ({ ...d, expect: d.expect.filter((_, j) => j !== i) }))} />}

      {showRun && runId && (
        <EvidenceSection runId={runId} run={run} evidence={evid} inMemory={!run?.saved} live={live}
          domain={domain} width={laneW - 12} hover={hover} onHover={setHover} cards={cards} views={views}
          onError={setErr} onFlash={(t) => flash(t)} ask={ask} />
      )}
      {draft && !showRun && (draft.faults?.length > 0 || draft.evidence || faultsOpen) && (
        <FaultsPanel draft={draft} setDraft={setDraft} targets={targets} problems={problems.filter((p) => p.field.startsWith('faults') || p.field.startsWith('evidence'))} />
      )}

      {draft && (draft.cleanupSQL || cleanupOpen) && (
        <section aria-label="Cleanup" className="rounded-lg border bg-surface p-3">
          <h3 className="mb-1 text-xs font-semibold">Cleanup · run once after the run, on the first card's server</h3>
          <textarea aria-label="Cleanup SQL" value={draft.cleanupSQL || ''} onChange={(e) => setDraft((d) => ({ ...d, cleanupSQL: e.target.value }))}
            rows={2} spellCheck={false} className={`${inputCls} font-mono text-xs`} placeholder="ALTER TABLE t DROP COLUMN x" />
          {draft.note && <p className="mt-2 text-xs text-muted"><b>What you will see:</b> {draft.note}</p>}
        </section>
      )}
      {draft && !draft.cleanupSQL && !cleanupOpen && draft.note && <p className="text-xs text-muted"><b>What you will see:</b> {draft.note}</p>}

      {showHistory && (
        <HistoryPanel runs={historyRows} currentId={runId} comparingId={compare?.id} onClose={() => setShowHistory(false)}
          onLoad={(r) => historyLoad(r)} onRunAgain={(r) => historyLoad(r, true)} onView={historyView} onCompare={historyCompare} />
      )}
      {dialog}
      <Toast toast={toast} onAction={undo} onClose={() => setToast(null)} />
    </div>
  )
}

// Arrived says where cards came from and that nothing has started.
export function Arrived({ info, onClose }) {
  const n = info.labels.length
  return (
    <div role="status" className="flex items-start gap-2 rounded-lg border border-primary/30 bg-primary/5 px-3 py-1.5 text-xs">
      <div className="min-w-0 flex-1">
        <p><b className="font-medium">{info.labels.join(', ')}</b> came from the {info.from}{info.asked ? `, added to the ${info.asked} ${info.asked === 1 ? 'card' : 'cards'} already here` : ''}. Nothing has started: check {n === 1 ? 'it' : 'them'}, then press Run.</p>
        {info.proxies.length > 0 && <p className="mt-0.5 text-warning">{info.proxies.join(', ')} {info.proxies.length === 1 ? 'goes' : 'go'} through a proxy: cutting a statement closes the proxy's connection, and the statement may still run on the server behind it.</p>}
        {info.notes.length > 0 && <ul className="mt-0.5 list-inside list-disc text-muted">{info.notes.map((x) => <li key={x}>{x}</li>)}</ul>}
      </div>
      <button type="button" onClick={onClose} aria-label="Dismiss" className="rounded px-1.5 text-muted hover:bg-surface2">✕</button>
    </div>
  )
}

function serverLabel(targets, c) {
  const t = (targets || []).find((x) => String(x.stackId) === String(c.stackId) && x.nodeId === c.nodeId)
  return t ? t.label : c.nodeId ? clip(c.nodeId, 16) : 'no server'
}

function RowLive({ card, view }) {
  const t = sumSeconds(view.seconds)
  const w = longestWait(view)
  const n = view.threads || card.threads
  if (view.status === 'waiting' || view.status === 'pending') return <>{view.why || 'waiting to start'}</>
  if (view.status === 'not started' || view.status === 'skipped') return <>{view.why || view.status}</>
  return (
    <>
      {n} {Number(n) === 1 ? 'session' : 'sessions'} · {fmtN(t.completed)} runs{t.completed ? ` · p95 ${fmtMs(t.p95)}` : ''}
      {t.failed ? <span className="text-danger"> · {fmtN(t.failed)} failed</span> : null}
      {w && w.seg.b - w.seg.a > 500 ? ` · waited ${fmtMs(w.seg.b - w.seg.a)}` : ''}
    </>
  )
}

function HoverLine({ cards, views, t }) {
  const s = Math.floor(t)
  const rows = cards.map((c) => ({ c, p: (views[c.id]?.seconds || []).find((x) => x.t === s) })).filter((r) => r.p)
  if (!rows.length) return null
  return (
    <div className="border-t px-3 py-1 text-[11px] text-muted" aria-live="polite">
      <span className="font-medium text-fg">{s}–{s + 1} s</span>{' '}
      {rows.map(({ c, p }) => `${c.label}: ${fmtN(p.completed)} done${p.failed ? `, ${fmtN(p.failed)} failed` : ''}${p.running ? `, ${p.running} running` : ''}${p.waiting ? `, ${p.waiting} waiting` : ''}${p.gated ? `, ${p.gated} gated` : ''}`).join(' · ')}
    </div>
  )
}

function Results({ results }) {
  return (
    <div className="mt-2 max-h-48 overflow-auto rounded border bg-bg p-2">
      <p className="mb-1 text-[11px] font-semibold">Kept results</p>
      {results.slice(0, 12).map((r, i) => (
        <div key={i} className="mb-2 text-[11px]">
          <p className="font-mono text-muted">session {r.session} · run {r.iteration} · {clip(r.sql, 80)}{r.rowsAffected != null ? ` · ${fmtN(r.rowsAffected)} rows affected` : ''}</p>
          {r.columns?.length > 0 && (
            <table className="font-mono">
              <thead><tr>{r.columns.map((c) => <th key={c} scope="col" className="pr-3 text-left text-muted">{c}</th>)}</tr></thead>
              <tbody>{(r.rows || []).slice(0, 10).map((row, j) => <tr key={j}>{row.map((v, k) => <td key={k} className="pr-3">{clip(v, 40)}</td>)}</tr>)}</tbody>
            </table>
          )}
          {r.more && <p className="text-muted">more rows not kept</p>}
        </div>
      ))}
    </div>
  )
}

function PageTitle({ onImport, onHistory }) {
  return (
    <div className="flex flex-wrap items-center justify-end gap-3">
      <Button size="sm" variant="outline" onClick={onImport}>Import scenario</Button>
      <Button size="sm" variant="outline" onClick={onHistory}><Icon.Timeline size={14} /> History</Button>
    </div>
  )
}

function ErrBar({ text, onClose }) {
  return (
    <div role="alert" className="flex items-center gap-2 rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">
      <Icon.Bell size={16} /> <span className="min-w-0 flex-1">{text}</span>
      {onClose && <button type="button" onClick={onClose} aria-label="Dismiss" className="rounded px-1 hover:bg-danger/10">✕</button>}
    </div>
  )
}

function Toast({ toast, onAction, onClose }) {
  if (!toast) return null
  return (
    <div role="status" className="fixed bottom-4 left-1/2 z-50 flex -translate-x-1/2 items-center gap-3 rounded-lg bg-fg px-4 py-2 text-sm text-bg shadow-lg">
      <span>{toast.text}</span>
      {toast.action && <button type="button" className="font-semibold underline" onClick={onAction}>{toast.action}</button>}
      <button type="button" aria-label="Dismiss" onClick={onClose} className="opacity-70">✕</button>
    </div>
  )
}

function ScenarioMenu({ onClose, scenarios, onNew, onGallery, onLoad, onImport, onExport, onCleanup, onFaults, onDelete, canExport }) {
  const ref = useRef(null)
  useEffect(() => {
    const close = (e) => { if (ref.current && !ref.current.contains(e.target)) onClose() }
    const t = setTimeout(() => document.addEventListener('pointerdown', close), 0)
    return () => { clearTimeout(t); document.removeEventListener('pointerdown', close) }
  }, [])
  const item = 'block w-full rounded px-2 py-1 text-left text-sm hover:bg-surface2'
  const go = (f) => () => { onClose(); f() }
  const saved = scenarios.filter((s) => !s.preset)
  const presets = scenarios.filter((s) => s.preset)
  return (
    <div ref={ref} role="menu" className="absolute left-0 top-full z-40 mt-1 max-h-[70vh] w-72 overflow-auto rounded-lg border bg-surface p-1.5 shadow-lg" onKeyDown={(e) => e.key === 'Escape' && onClose()}>
      <button type="button" role="menuitem" className={item} onClick={go(onNew)}>New, from empty</button>
      <button type="button" role="menuitem" className={item} onClick={go(onGallery)}>Presets…</button>
      <button type="button" role="menuitem" className={item} onClick={go(onImport)}>Import YAML…</button>
      <button type="button" role="menuitem" className={item} onClick={go(onExport)} disabled={!canExport}>Export YAML</button>
      <button type="button" role="menuitem" className={item} onClick={go(onCleanup)} disabled={!canExport}>Cleanup statement…</button>
      <button type="button" role="menuitem" className={item} onClick={go(onFaults)} disabled={!canExport}>Faults and evidence…</button>
      {saved.length > 0 && <p className="mt-1 border-t px-2 pt-1.5 text-[10px] font-semibold uppercase tracking-wide text-muted">Saved</p>}
      {saved.map((s) => (
        <div key={s.name} className="flex items-center">
          <button type="button" role="menuitem" className={item} onClick={go(() => onLoad(s))}>{s.title || s.name}</button>
          <button type="button" aria-label={`Delete ${s.name}`} className="rounded px-1.5 text-muted hover:text-danger" onClick={go(() => onDelete(s))}>✕</button>
        </div>
      ))}
      {presets.length > 0 && <p className="mt-1 border-t px-2 pt-1.5 text-[10px] font-semibold uppercase tracking-wide text-muted">Presets</p>}
      {presets.map((s) => <button key={s.name} type="button" role="menuitem" className={item} onClick={go(() => onLoad(s))}>{s.title || s.name}</button>)}
    </div>
  )
}
