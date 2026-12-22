import { sendToScratchboard } from '../lib/scratch/bus.js'
import { Time } from '../lib/time.js'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../components/Icons.jsx'
import { Badge, Button, ConfirmButton, inputCls, EngineChip } from '../components/ui.jsx'
import { Help } from '../components/Tooltip.jsx'
import { ShortcutSheet } from '../components/Shortcuts.jsx'
import { useDialog } from '../components/Dialog.jsx'
import { DbxGrid, ValueViewer } from '../components/DbxGrid.jsx'
import { DbxChart } from '../components/DbxChart.jsx'
import { ActivityPane } from '../components/dbx/ActivityPane.jsx'
import { SchemaPane } from '../components/dbx/SchemaPane.jsx'
import { FindDialog } from '../components/dbx/schema/Find.jsx'
import { arrange, connKind, isEntry, liveRoleOf, roleText, tabEdge } from '../components/dbx/schema/connections.js'
import { setLayout, useLayout } from '../components/dbx/schema/useLayout.js'
import { useRoles } from '../components/dbx/schema/useRoles.js'
import { MembersPane } from '../components/dbx/MembersPane.jsx'
import { WhoAnswered } from '../components/dbx/members/WhoAnswered.jsx'
import { whoText } from '../components/dbx/members/lib.js'
import { ChecksPane } from '../components/dbx/ChecksPane.jsx'
import { NotebookPane } from '../components/dbx/NotebookPane.jsx'
import { HistoryPane } from '../components/dbx/HistoryPane.jsx'
import { CodeEditor } from '../components/dbx/CodeEditor.jsx'
import { errorSpot } from '../components/dbx/editor/mark.js'
import { changesSchema, forgetNames } from '../components/dbx/editor/source.js'
import { MongoEditor, PipelineView } from '../components/dbx/MongoEditor.jsx'
import { ValkeyEditor } from '../components/dbx/ValkeyEditor.jsx'
import { ParamsForm } from '../components/dbx/ParamsForm.jsx'
import { applyParams, missingParams } from '../lib/dbxParams.js'
import { destructiveText } from '../lib/dbxComplete.js'
import { collectionText, mongoText } from '../lib/dbxMongo.js'
import { SessionBar } from '../components/dbx/SessionBar.jsx'
import { WaitPanel, WaitSummary, ErrorHelp } from '../components/dbx/WaitPanel.jsx'
import { MeasureBar, CostView, PlanTools } from '../components/dbx/MeasureBar.jsx'
import { JsonNode } from '../components/dbx/JsonTree.jsx'
import { ResultSet } from '../components/dbx/ResultSet.jsx'
import { LoopDialog, LoopHandoff, tabSources } from '../components/dbx/LoopHandoff.jsx'
import { SplitView } from '../components/dbx/SplitView.jsx'
import { connForRunner, loopReason, readTab, stepEnd, stepStart } from '../lib/dbxLoop.js'
import { useHandoff } from '../lib/handoff.js'
import { useKeptTabs } from '../lib/dbxTabs.js'
import { ResultActions } from '../components/dbx/ResultActions.jsx'
import { ExplainView as PlanView } from '../components/scratch/ExplainCard.jsx'
import { parseExplain } from '../lib/scratch/explain.js'
import { useRefreshOnVisible } from '../lib/useRefresh.jsx'
import { getSharedTarget, onSharedTarget, setSharedTarget } from '../lib/sharedTarget.js'
import {
  ENGINE_LABEL, KIND_ICON, cellText, copyText, dbxApi, fmtBytes, fmtDuration,
  fmtNumber, formatSQL, isDestructiveSQL, isNull, prettyJson, statementAt,
} from '../lib/dbxApi.js'
import { clientText, stripVertical } from '../lib/dbxText.js'

// Database Explorer — browse and query the databases DBCanvas deployed.
//
// The layout is an IDE's because the work is an IDE's: a tree of what exists on the
// left, tabs of what you are doing on the right, and a result pane under the editor.
// Both splits drag, because "how much of the screen is the result" is a question that
// changes several times a minute and has no good default.
//
// Nothing on this page holds a credential. A connection is an id the server gave us;
// every request sends that id back and the server re-resolves it against the caller's
// own stacks. There is no host, user or password field anywhere in this file, and no
// response it reads has one in it.
//
// See docs/DATABASE_EXPLORER.md. The Query Runner (#queryrun) is the other half of
// the pair and stays what it is — concurrency, gating, workload — with an
// "Loop it in Query Runner" hand-off from the editor here.

const DEFAULT_LIMIT = 500
const LIMITS = [100, 500, 1000, 5000, 10000, 50000]

// PAGES are the Explorer's pages. Query holds the tabs; the others read the connection of the tab
// in use, and all take the same props (components/dbx/ActivityPane.jsx lists them).
const PAGES = [
  { id: 'query', label: 'Query' },
  { id: 'activity', label: 'Activity', Pane: ActivityPane },
  { id: 'schema', label: 'Schema', Pane: SchemaPane },
  { id: 'members', label: 'Across members', Pane: MembersPane },
  { id: 'checks', label: 'Checks', Pane: ChecksPane },
  { id: 'notebook', label: 'Notebook', Pane: NotebookPane },
  { id: 'history', label: 'History', Pane: HistoryPane },
]

let tabSeq = 0
const newTab = (patch = {}) => {
  tabSeq += 1
  return {
    key: `q${tabSeq}`,
    title: `Query ${tabSeq}`,
    connectionId: '',
    database: '',
    schema: '',
    sql: '',
    // What MongoDB's builder holds; the shell text it writes is in command, as Valkey's is.
    mongo: { collection: '', operation: 'find', filter: '{}', projection: '', sort: '', pipeline: '[\n  { "$match": {} }\n]', skip: 0 },
    command: '',
    limit: DEFAULT_LIMIT,
    result: null,
    // The last Explain, kept apart from the last result: asking for a plan does not throw the rows
    // away, and the Explain view never has rows to mistake for a plan.
    explain: null,
    running: false,
    queryId: '',
    view: 'results',
    // armed lifts a connection's read-only policy for this tab only, and only where
    // the owner has allowed it at all. Per tab and not per connection: the
    // whole point is that arming is a deliberate act you can see, next to the editor
    // you are about to press Run in.
    armed: false,
    // The values of the statement's :name parameters, and the types picked for them
    // (components/dbx/ParamsForm.jsx); askParams is the run that waits for a missing one.
    params: {},
    paramTypes: {},
    askParams: null,
    // ran: the text the last result is of, for where its error points (editor/mark.js).
    ran: null,
    // runAs: the account this tab connects as, when not the connection's own (components/dbx/AccessView.jsx).
    runAs: '',
    // The server connection this tab holds (app/dexsession.go), opened by its first run. sessionOff
    // says why there is none (a route that cannot hold one); sessionEnded why the last one ended.
    session: null,
    sessionOff: '',
    sessionEnded: '',
    // What this tab ran, in order (lib/dbxLoop.js stepStart). split and splitOf join two tabs side
    // by side: the first names the second, and the second the first (components/dbx/SplitView.jsx).
    steps: [],
    split: '', splitOf: '', splitAt: 0,
    offer: null, // what came with it from the Query Runner: {setup, note, title}
    // measure: read what each run cost. options: extra request fields other tools set.
    measure: false,
    options: {},
    // How the rows are read (grid, records, transposed; '' picks by the result), and whether the last
    // run ended in \G or \gx, which is Records for that run only.
    rowsView: '',
    vertical: false,
    // What the page wrote the statement from (a table, its filter and order), the foreign keys
    // followed to get here, the edits not applied yet, and a result kept to compare with.
    shape: null,
    trail: [],
    staged: null,
    pinned: null,
    object: null, // when the tab was opened from an object: {ref, detail}
    ...patch,
  }
}

export default function DatabaseExplorer() {
  const [conns, setConns] = useState(null)
  const [connErr, setConnErr] = useState('')
  const [pmmWarning, setPmmWarning] = useState('')
  const [tabs, setTabs] = useState(() => [newTab()])
  const [active, setActive] = useState(() => 'q1')
  const layout = useLayout()
  const [viewer, setViewer] = useState(null)
  const [saved, setSaved] = useState([])
  const [side, setSide] = useState('tree') // tree | saved
  const [editRow, setEditRow] = useState(null)
  const [toast, setToast] = useState('')
  const [page, setPage] = useState('query')
  // What "Every member" in the editor hands to the Across members page, which runs it once.
  const [memberAsk, setMemberAsk] = useState(null)
  const [finding, setFinding] = useState(false)
  const [keysOpen, setKeysOpen] = useState(false)
  const rootRef = useRef(null)

  const tab = tabs.find((t) => t.key === active) || tabs[0]
  const patchTab = useCallback((key, patch) => {
    setTabs((ts) => ts.map((t) => (t.key === key ? { ...t, ...(typeof patch === 'function' ? patch(t) : patch) } : t)))
  }, [])

  useKeptTabs({ tabs, active, setTabs, setActive, newTab })

  const flatConns = useMemo(() => {
    const out = []
    for (const s of conns || []) for (const g of s.groups || []) for (const c of g.connections || []) out.push(c)
    return out
  }, [conns])
  const conn = flatConns.find((c) => c.id === tab.connectionId) || null
  const roles = useRoles(flatConns, conn && conn.stackId)

  const load = useCallback(async () => {
    try {
      const d = await dbxApi.connections()
      setConns(d.stacks || [])
      setPmmWarning(d.pmmWarning || '')
      setConnErr('')
    } catch (e) {
      setConnErr(e.message)
      setConns([])
    }
  }, [])

  useEffect(() => { load() }, [load])
  // A stack deployed, stopped or destroyed while another page was on screen.
  useRefreshOnVisible(load)

  // "Query in Explorer" on a node (the canvas's node menu, ⌘K): that node's own connection is
  // shown, in a tab of its own when the one on screen has work in it. Held until the
  // connections have loaded, and looked for again when they change.
  const [wanted, setWanted] = useState(null)
  useEffect(() => onSharedTarget((shared, { follow } = {}) => { if (follow && shared) setWanted(shared) }), [])
  const pickRef = useRef(null)
  useEffect(() => {
    if (!wanted || conns === null) return
    const c = flatConns.find((x) => Number(x.stackId) === Number(wanted.stackId) && String(x.nodeId) === String(wanted.nodeId) && connKind(x) === 'node')
      || flatConns.find((x) => Number(x.stackId) === Number(wanted.stackId) && String(x.nodeId) === String(wanted.nodeId))
    if (c && pickRef.current) pickRef.current(c)
    setWanted(null)
  }, [wanted, conns, flatConns])

  // Refresh re-reads the connections AND everything expanded under them. Each tree node
  // fetches its children once, on first expand, and keeps what it got — including an
  // error — so re-reading only the connection list left a failed node failed until the
  // page was reloaded. treeGen goes into the connection nodes' keys, so they remount and
  // fetch again; which nodes are open is held by ConnectionTree, which does not remount,
  // so everything expanded stays expanded.
  const [treeGen, setTreeGen] = useState(0)
  const refreshAll = useCallback(() => { forgetNames(); setTreeGen((g) => g + 1); return load() }, [load])
  rereadConnections.current = refreshAll
  useEffect(() => {
    dbxApi.saved().then(setSaved).catch(() => {})
  }, [])

  // "Open in Database Explorer" from a node panel elsewhere in the app.
  useHandoff('dbx-open', (raw) => {
    try {
      const h = JSON.parse(raw)
      if (h.connectionId) {
        const t = openTab({ connectionId: h.connectionId, database: h.database || '', sql: h.sql || '', ...(h.title ? { title: h.title } : {}) })
        // "View the rows": the sender wants them read, not only typed. Run once the connections
        // are in (run() needs the connection's engine), and re-read the tree for what is new.
        if (h.run && h.sql) { setAutoRun(t); refreshAll() }
      }
    } catch { /* a malformed hand-off is not worth an error banner */ }
  })

  // A card or a statement of a run, sent by the Query Runner: in a tab of its own, not armed and not
  // run. Its server is looked up among the connections, so it waits for those.
  const [fromRunner, setFromRunner] = useState(null)
  useHandoff('dex-open', (raw) => { const h = readTab(raw); if (h) setFromRunner(h) })
  useEffect(() => {
    if (!fromRunner || conns === null) return
    const h = fromRunner
    const c = connForRunner(flatConns, h)
    setFromRunner(null)
    if (!c) say('That server is not among the connections right now.')
    if (h.sql || h.setup) {
      openTab({ connectionId: c ? c.id : '', database: h.database || '', sql: h.sql || '', title: h.title || (c ? c.label : 'From the Query Runner'),
        offer: { setup: h.setup || '', note: h.note || '', title: h.title || '' } })
    } else if (c) pickConnection(c)
    if (c && PAGES.some((p) => p.id === h.page)) setPage(h.page)
  }, [fromRunner, conns, flatConns]) // eslint-disable-line react-hooks/exhaustive-deps

  const say = (m) => { setToast(m); setTimeout(() => setToast(''), 2500) }

  // A click on a connection in the tree. A tab that is still empty takes the connection; a tab
  // with work in it is left alone, and the connection gets (or returns to) a tab of its own:
  // a statement written for one server is never left one keystroke from running on another.
  const pickConnection = (c) => {
    // The other tools start on the node picked here, as this page starts on theirs.
    if (connKind(c) === 'node' && c.nodeId) setSharedTarget({ stackId: c.stackId, nodeId: c.nodeId, label: c.label, engine: c.engine })
    if (tab.connectionId === c.id) return
    const empty = !tab.object && !tab.result && !tab.explain && !(tab.sql || '').trim() && !(tab.command || '').trim()
    if (!tab.connectionId || empty) {
      patchTab(tab.key, { connectionId: c.id, runAs: '', database: '', schema: '', result: null, explain: null, armed: false, shape: null, trail: [], staged: null, pinned: null, title: c.label })
      return
    }
    const mine = tabs.find((t) => t.connectionId === c.id && !t.object)
    if (mine) setActive(mine.key)
    else openTab({ connectionId: c.id, title: c.label })
  }
  pickRef.current = pickConnection
  // A tab that has no connection yet starts on the node picked last in any tool.
  useEffect(() => {
    const shared = getSharedTarget()
    if (tab.connectionId || !shared) return
    const c = flatConns.find((x) => connKind(x) === 'node' && Number(x.stackId) === shared.stackId && String(x.nodeId) === shared.nodeId)
    if (c) patchTab(tab.key, { connectionId: c.id, title: c.label })
  }, [flatConns, tab.key]) // eslint-disable-line react-hooks/exhaustive-deps

  // ⌘P finds an object from any page of the Explorer. Only while the Explorer is the page on
  // screen: every page opened stays mounted. TabBody has the keys that act on a tab.
  useEffect(() => {
    const onKey = (e) => {
      if (!modKey(e) || e.shiftKey || e.altKey || e.key.toLowerCase() !== 'p' || !onScreen(rootRef.current)) return
      e.preventDefault()
      setFinding(true)
    }
    addEventListener('keydown', onKey)
    return () => removeEventListener('keydown', onKey)
  }, [])

  const openTab = (patch) => {
    const t = newTab(patch)
    setTabs((ts) => [...ts, t])
    setActive(t.key)
    setPage('query')
    return t
  }
  const closeTab = (key) => {
    const gone = tabs.find((t) => t.key === key)
    // A split is one tab in the strip, so both its sessions go.
    const pair = gone && gone.split ? tabs.find((t) => t.key === gone.split) : null
    for (const t of [gone, pair]) if (t && t.session) dbxApi.sessionClose(t.session.id).catch(() => {})
    setTabs((ts) => {
      const next = ts.filter((t) => t.key !== key && t.key !== (pair && pair.key))
      const list = next.length ? next : [newTab()]
      if (key === active || (pair && pair.key === active)) setActive(list[Math.max(0, ts.findIndex((t) => t.key === key) - 1)]?.key || list[0].key)
      return list
    })
  }

  // The tab the strip shows for the one in use, and the one beside it when it is split.
  const root = (tab.splitOf && tabs.find((t) => t.key === tab.splitOf)) || tab
  const beside = root.split ? tabs.find((t) => t.key === root.split) : null
  const splitTab = (t) => {
    const b = newTab({ connectionId: t.connectionId, database: t.database, schema: t.schema, title: t.title, splitOf: t.key })
    setTabs((ts) => ts.flatMap((x) => (x.key === t.key ? [{ ...x, split: b.key, splitAt: Date.now() }, b] : [x])))
  }
  const unsplit = () => { patchTab(root.key, { split: '' }); if (beside) patchTab(beside.key, { splitOf: '' }) }


  // sessionFor returns the tab's session, opening one when it has none. PostgreSQL's connection is
  // in one database, so another database is another session.
  const sessionFor = useCallback(async (t) => {
    if (!t.runAs && t.sessionOff && t.sessionOffFor === t.connectionId) return {}
    const s = t.session
    if (s && s.connectionId === t.connectionId && (s.runAs || '') === (t.runAs || '') && !(s.engine === 'postgres' && t.database && s.database !== t.database) && !!s.unlocked === !!t.armed) return { session: s }
    // A session is never replaced without a word: the bar says why this one was.
    if (s && s.connectionId === t.connectionId) patchTab(t.key, { sessionEnded: `${!!s.unlocked !== !!t.armed ? 'writes were armed or disarmed' : (s.runAs || '') !== (t.runAs || '') ? 'the tab changed account' : `the tab moved to database ${t.database}`}${s.tx && s.tx.state !== 'none' ? ', and its open transaction was rolled back' : ''}` })
    if (s) dbxApi.sessionClose(s.id).catch(() => {})
    const d = await dbxApi.sessionOpen({ connectionId: t.connectionId, database: t.database, allowWrites: !!t.armed, runAs: t.runAs })
    // Never fall back to a run without a session: it would run as the usual account.
    if (d.unavailable && t.runAs) return { error: { message: d.unavailable, display: `Not run as ${t.runAs}: ${d.unavailable}` } }
    if (d.unavailable) { patchTab(t.key, { session: null, sessionOff: d.unavailable, sessionOffFor: t.connectionId }); return {} }
    if (d.error) return { error: d.error }
    patchTab(t.key, { session: d.session, sessionOff: '' })
    return { session: d.session }
  }, [patchTab])

  // run submits the current tab. The engine decides the shape of the request; the
  // server decides everything else, including the ceiling.
  const run = useCallback(async (t, override) => {
    if (!t.connectionId) { say('Pick a connection first.'); return }
    const c = flatConns.find((x) => x.id === t.connectionId)
    const engine = c ? c.engine : 'mysql'
    const queryId = `q-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    const req = {
      connectionId: t.connectionId, queryId, database: t.database, schema: t.schema,
      limit: Number(t.limit) || DEFAULT_LIMIT, explain: !!(override && override.explain),
      ...t.options, ...((override && override.options) || {}),
      // Only ever sent when the tab was armed. The server checks the administrator
      // setting as well, so this alone cannot unlock anything.
      allowWrites: !!(t.armed && c && c.unlockable),
    }
    const typed = (override && override.sql) || (engine === 'mongodb' || engine === 'valkey' ? t.command : t.sql) || ''
    const params = (override && override.params) || t.params
    let values = null
    if (engine === 'mongodb') {
      req.command = typed.trim() ? typed : t.mongo.collection || t.mongo.operation === 'command' ? mongoText(t.mongo) : ''
    } else if (engine === 'valkey') {
      req.command = typed
    } else {
      req.sql = typed
      if (!(override && override.asWritten)) {
        if (missingParams(typed, params, t.paramTypes, engine).length) {
          patchTab(t.key, { askParams: { sql: typed, override: override || {} } })
          return
        }
        req.sql = applyParams(typed, params, { engine, types: t.paramTypes })
        values = params
      }
    }
    if (!(req.sql || req.command || '').trim()) { say('Nothing to run.'); return }
    const slot = override && override.explain ? 'explain' : 'result'
    const full = (engine === 'mongodb' || engine === 'valkey' ? t.command : t.sql) || ''
    const ran = { engine, text: typed, full, at: (override && override.at) ?? Math.max(0, full.indexOf(typed)), values, types: t.paramTypes }
    // The clients' vertical terminators are theirs and not the server's.
    const v = stripVertical(req.sql, engine)
    if (req.sql) req.sql = v.sql
    patchTab(t.key, {
      askParams: null, ...(slot === 'result' ? { ran, ranSql: req.sql || req.command, vertical: v.vertical } : {}),
      running: true, runningSince: Date.now(), queryId, sessionEnded: '', view: slot === 'explain' ? 'explain' : 'results',
    })
    try {
      // The tab's own connection, opened by its first run. Where none can be held each run is a
      // connection of its own, as the session bar says.
      const ses = await sessionFor(t)
      if (ses.error) { patchTab(t.key, { running: false, queryId: '', [slot]: { engine, error: ses.error } }); return }
      if (ses.session) req.sessionId = ses.session.id
      if (!req.explain) patchTab(t.key, (x) => ({ steps: stepStart(x.steps, queryId, req.sql || req.command) }))
      const res = await dbxApi.query(req)
      if (changesSchema(req.sql || req.command)) forgetNames(t.connectionId)
      patchTab(t.key, (x) => ({
        running: false, [slot]: res, queryId: '', steps: stepEnd(x.steps, queryId, res),
        ...(res.session ? { session: res.sessionEnded ? null : res.session } : {}),
        ...(res.sessionEnded ? { session: null, sessionEnded: (res.session && res.session.closed) || (res.error && res.error.message) || 'it ended' } : {}),
      }))
      return res
    } catch (e) {
      patchTab(t.key, (x) => ({ running: false, queryId: '', steps: stepEnd(x.steps, queryId, { error: e }), [slot]: { engine, error: { engine, message: e.message, display: e.message } } }))
    }
  }, [flatConns, patchTab, sessionFor])

  const [autoRun, setAutoRun] = useState(null)
  useEffect(() => {
    if (!autoRun || conns === null) return
    if (flatConns.some((c) => c.id === autoRun.connectionId)) run(autoRun)
    setAutoRun(null)
  }, [autoRun, conns, flatConns, run])

  const cancel = async (t) => {
    if (!t.queryId) return
    await dbxApi.cancel(t.queryId).catch(() => {})
  }

  // Opening an object: one call that both describes it and fetches its first page,
  // which is what a click on a table should cost.
  const openObject = async (c, ref, arm = '') => {
    const t = openTab({
      connectionId: c.id, database: ref.database, schema: ref.schema,
      title: ref.name, object: { ref, detail: null }, view: 'overview',
    })
    try {
      const [detail, data] = await Promise.all([
        dbxApi.object(c.id, { database: ref.database, schema: ref.schema, name: ref.name, kind: ref.kind, allowWrites: arm }),
        dbxApi.viewData(c.id, { database: ref.database, schema: ref.schema, name: ref.name, kind: ref.kind, limit: DEFAULT_LIMIT, allowWrites: arm }),
      ])
      patchTab(t.key, {
        object: { ref, detail: detail && detail.error ? null : detail, error: detail && detail.error },
        result: data.result,
        sql: data.request && data.request.sql ? data.request.sql : '',
        mongo: data.request && data.request.mongo && data.request.mongo.collection
          ? { ...t.mongo, collection: data.request.mongo.collection, operation: data.request.mongo.operation || 'find', filter: '{}' }
          : t.mongo,
        command: c.engine === 'valkey' ? `GET ${ref.name}` : c.engine === 'mongodb' ? `${collectionText(ref.name)}.find({})` : '',
      })
    } catch (e) {
      patchTab(t.key, { object: { ref, detail: null, error: { message: e.message, display: e.message } } })
    }
  }

  // Re-describe a tab's object after its arm changes: whether a row can be edited is
  // part of what the server says about an object, and on an armed connection the
  // answer differs. A re-fetch rather than a local flag, because the identity rule
  // behind it is the server's to apply.
  const redescribe = useCallback(async (t) => {
    if (!t.object || !t.connectionId) return
    const ref = t.object.ref
    try {
      const detail = await dbxApi.object(t.connectionId, {
        database: ref.database, schema: ref.schema, name: ref.name, kind: ref.kind,
        allowWrites: t.armed ? '1' : '',
      })
      if (!detail.error) patchTab(t.key, { object: { ...t.object, detail } })
    } catch { /* the banner already said what the connection is */ }
  }, [patchTab])

  const tabBody = (tab) => (
    <TabBody
      key={tab.key}
      tab={tab} conn={flatConns.find((c) => c.id === tab.connectionId) || null} conns={flatConns}
      patch={(p) => patchTab(tab.key, p)}
      onArmChange={(armed) => redescribe({ ...tab, armed })}
      onRun={(o) => run(tab, o)}
      onEveryMember={(sql) => { setActive(tab.key); setMemberAsk({ sql }); setPage('members') }}
      onCancel={() => cancel(tab)}
      ensureSession={() => sessionFor(tab)}
      onOpenValue={setViewer}
      onOpenName={(ref) => openObject(flatConns.find((c) => c.id === tab.connectionId), ref, tab.armed ? '1' : '')}
      onSave={async (q) => { await dbxApi.save(q); dbxApi.saved().then(setSaved); say('Saved.') }}
      onEditRow={setEditRow}
      onSplit={beside ? undefined : () => splitTab(tab)}
      goPage={setPage} openTab={openTab}
      say={say}
    />
  )

  const Pane = (PAGES.find((p) => p.id === page) || {}).Pane

  return (
    <div ref={rootRef} className="flex h-full min-h-0 flex-col gap-0 overflow-hidden rounded-xl border bg-surface">
      <Header
        onFind={() => setFinding(true)} onKeys={() => setKeysOpen(true)}
        conn={conn}
        onRefresh={refreshAll}
        side={side}
        setSide={setSide}
        page={page} setPage={setPage}
      />
      {connErr && (
        <div className="flex items-center gap-2 border-b border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">
          <Icon.Bell size={15} /> Could not load connections: {connErr}
        </div>
      )}

      <div className="flex min-h-0 flex-1">
        <div className="flex min-h-0 shrink-0 flex-col border-r" style={{ width: layout.treeW }}>
          {side === 'tree' && (
            <ConnectionTree
              gen={treeGen}
              stacks={conns} pmmWarning={pmmWarning}
              onRefresh={load}
              onPickConnection={pickConnection}
              onOpenObject={openObject}
              onNewQuery={(c, database, schema) => openTab({ connectionId: c.id, database: database || '', schema: schema || '', title: `${c.label}` })}
              activeConnId={tab.connectionId}
              roles={roles}
              onUseHere={(c) => patchTab(tab.key, { connectionId: c.id, runAs: '', database: '', schema: '', result: null, explain: null, armed: false, shape: null, trail: [], staged: null, pinned: null, title: c.label })}
            />
          )}
          {side === 'saved' && (
            <SavedPanel
              items={saved}
              onOpen={(q) => openTab({ sql: q.statement, command: q.statement, database: q.database || '', title: q.name })}
              onDelete={async (id) => { await dbxApi.deleteSaved(id); dbxApi.saved().then(setSaved) }}
            />
          )}
        </div>

        <Splitter onDrag={(dx) => setLayout((l) => ({ treeW: l.treeW + dx }))} />

        <div className="flex min-h-0 min-w-0 flex-1 flex-col">
          {Pane && (
            <div className="min-h-0 flex-1 overflow-hidden">
              <Pane conn={conn} conns={flatConns} stacks={conns} tab={tab} openTab={openTab} openObject={openObject}
                runTab={(t) => setAutoRun(t)} goPage={setPage} ask={memberAsk} say={say} onOpenValue={setViewer} />
            </div>
          )}
          {!Pane && <TabStrip tabs={tabs} active={root.key} setActive={setActive} onClose={closeTab} conns={flatConns} roles={roles}
            // On the connection in use, which is what a second statement is nearly always for.
            onNew={() => openTab(conn ? { connectionId: conn.id, database: tab.database, schema: tab.schema } : {})} />}
          {!Pane && !beside && tabBody(tab)}
          {!Pane && beside && (
            <SplitView key={root.key} a={root} b={beside} focus={tab.key} onFocus={setActive} render={tabBody}
              connA={flatConns.find((c) => c.id === root.connectionId) || null} connB={flatConns.find((c) => c.id === beside.connectionId) || null}
              onClear={() => patchTab(root.key, { splitAt: Date.now() })} onClose={unsplit} />
          )}
        </div>
      </div>

      <ValueViewer open={viewer} onClose={() => setViewer(null)} />
      {editRow && (
        <RowEditor
          state={editRow}
          onClose={() => setEditRow(null)}
          onDone={(msg) => { setEditRow(null); say(msg); run(tab) }}
        />
      )}
      {finding && <FindDialog conn={conn} conns={flatConns} openObject={openObject} onClose={() => setFinding(false)} />}
      {keysOpen && <ShortcutSheet areas={['Database Explorer']} onClose={() => setKeysOpen(false)} />}
      {toast && (
        <div className="pointer-events-none fixed bottom-6 left-1/2 z-50 -translate-x-1/2 rounded-lg border bg-surface px-3 py-2 text-sm shadow-lg">
          {toast}
        </div>
      )}
    </div>
  )
}

// The key that goes with a letter in a shortcut: ⌘ on a Mac, where Ctrl and a letter move the
// caret, and Ctrl elsewhere.
const IS_MAC = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || '')
const modKey = (e) => !e.defaultPrevented && (IS_MAC ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey)
const MOD = IS_MAC ? '⌘' : 'Ctrl+'
const onScreen = (el) => !!el && el.getClientRects().length > 0

function Header({ conn, onRefresh, side, setSide, page, setPage, onFind, onKeys }) {
  const pill = (id, label, icon) => (
    <button
      onClick={() => setSide(id)}
      className={`flex items-center gap-1 rounded-md px-2 py-1 text-xs ${side === id ? 'bg-primary/15 text-primary' : 'text-muted hover:bg-surface2'}`}
    >
      {icon}{label}
    </button>
  )
  return (
    <div className="flex flex-wrap items-center gap-2 border-b px-3 py-2">
      <Icon.Database size={16} className="text-primary" />
      <span className="text-sm font-semibold">Database Explorer</span>
      <div className="flex items-center gap-0.5" role="tablist" aria-label="Pages">
        {PAGES.map((p) => (
          <button key={p.id} role="tab" aria-selected={page === p.id} onClick={() => setPage(p.id)}
            className={`rounded-md px-2 py-1 text-xs ${page === p.id ? 'bg-primary/15 font-medium text-primary' : 'text-muted hover:bg-surface2'}`}>
            {p.label}
          </button>
        ))}
      </div>
      <div className="flex-1" />
      {/* On Query the tab names the connection; the other pages read it without showing the tab. */}
      {conn && page !== 'query' && <Breadcrumbs conn={conn} />}
      <button type="button" onClick={onFind} className="flex items-center gap-1 rounded-md border px-2 py-1 text-xs text-muted hover:bg-surface2" title={`Find a table, a column, a routine or a key by name (${MOD}P)`}>
        <Icon.Search size={12} /> Find <span className="opacity-60">{MOD}P</span>
      </button>
      <div className="flex items-center gap-1 rounded-lg border p-0.5">
        {pill('tree', 'Connections', <Icon.Stacks size={12} />)}
        {pill('saved', 'Saved', <Icon.Pin size={12} />)}
      </div>
      <button onClick={onRefresh} className="rounded-md border px-2 py-1 text-xs hover:bg-surface2" title="Re-read the connections, and everything expanded under them">
        <Icon.Refresh size={12} className="inline" /> Refresh
      </button>
      <button type="button" onClick={onKeys} aria-label="Keyboard shortcuts" title="Keyboard shortcuts" className="rounded-md border p-1.5 text-muted hover:bg-surface2"><Icon.Help size={12} /></button>
    </div>
  )
}

function Breadcrumbs({ conn }) {
  return (
    <div className="flex min-w-0 items-center gap-1.5 text-xs text-muted">
      <span className="truncate">{conn.stackName}</span>
      <Icon.Chevron size={11} className="-rotate-90" />
      <span className="truncate text-fg">{conn.label}</span>
      <Badge tone={conn.readOnly ? 'warning' : 'muted'}>{ENGINE_LABEL[conn.engine] || conn.engine}</Badge>
      {conn.readOnly && <Badge tone="warning">read only</Badge>}
      {conn.transport === 'exec' && (
        <span title="This database listens on loopback inside its container, so DBCanvas runs its client in there rather than dialling it.">
          <Badge tone="accent">in-container</Badge>
        </span>
      )}
    </div>
  )
}

// Splitter is a drag handle between two panes. Pointer events rather than mouse, so
// it works on a trackpad and a touchscreen alike.
function Splitter({ onDrag, horizontal = false }) {
  const last = useRef(null)
  const down = (e) => {
    e.preventDefault()
    last.current = horizontal ? e.clientY : e.clientX
    const move = (ev) => {
      const now = horizontal ? ev.clientY : ev.clientX
      onDrag(now - last.current)
      last.current = now
    }
    const up = () => { removeEventListener('pointermove', move); removeEventListener('pointerup', up) }
    addEventListener('pointermove', move)
    addEventListener('pointerup', up)
  }
  return (
    <div
      onPointerDown={down}
      className={horizontal
        ? 'h-1.5 shrink-0 cursor-row-resize bg-border/40 hover:bg-primary/40'
        : 'w-1.5 shrink-0 cursor-col-resize bg-border/40 hover:bg-primary/40'}
    />
  )
}

// ------------------------------------------------------------------ the tree

function ConnectionTree({ gen, stacks, pmmWarning, onPickConnection, onOpenObject, onNewQuery, onUseHere, activeConnId, onRefresh, roles }) {
  const [open, setOpen] = useState(() => new Set())
  const [filter, setFilter] = useState('')
  const toggle = (id) => setOpen((o) => {
    const n = new Set(o)
    if (n.has(id)) n.delete(id); else n.add(id)
    return n
  })

  if (stacks === null) return <TreeSkeleton />
  if (!stacks.length) {
    return (
      <div className="p-6 text-center text-sm text-muted">
        <Icon.Database size={22} className="mx-auto mb-2 opacity-40" />
        <p className="font-medium text-fg">No running databases</p>
        <p className="mt-1">Deploy a stack from <a href="#stacks" className="font-medium text-primary hover:underline">Stacks</a> and its databases appear here, each as soon as it is ready. No credentials to enter.</p>
      </div>
    )
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="border-b p-2">
        <div className="relative flex items-center">
          <Icon.Search size={13} className="pointer-events-none absolute left-2 text-muted" />
          <input aria-label="Filter connections"
            value={filter} onChange={(e) => setFilter(e.target.value)}
            placeholder="Filter connections…"
            className="ui-input w-full rounded-md border bg-bg py-1 pl-7 pr-2 text-xs outline-none focus:border-primary"
          />
        </div>
      </div>
      <div className="min-h-0 flex-1 overflow-auto p-1 text-sm">
        {stacks.map((s) => (
          <div key={s.stackId} className="mb-1">
            <Row
              depth={0} icon="Stacks" label={s.stackName} badge={`${s.connections}`}
              badgeTitle={`${s.connections} connection${s.connections === 1 ? '' : 's'}`}
              open={!open.has(`s${s.stackId}`)} onToggle={() => toggle(`s${s.stackId}`)}
            />
            {!open.has(`s${s.stackId}`) && s.groups
              .map((g) => ({ ...g, sections: arrange(g.connections.filter((c) => !filter || c.label.toLowerCase().includes(filter.toLowerCase()))) }))
              .filter((g) => g.sections.length)
              .map((g) => (
                <div key={g.name}>
                  <Row depth={1} label={g.name} plain />
                  {g.sections.map((sec) => (
                    <div key={sec.id}>
                      {sec.label && <Row depth={2} label={sec.label} detail={sec.hint} sub />}
                      {sec.conns.map((c) => (
                        <ConnectionNode
                          key={`${c.id}@${gen}`} conn={c} depth={2} open={open} toggle={toggle}
                          label={sec.id.startsWith('m-') ? c.label.slice(sec.id.length + 1) : c.label} live={liveRoleOf(c, roles)}
                          onPick={onPickConnection} onOpenObject={onOpenObject} onNewQuery={onNewQuery} onUseHere={onUseHere}
                          active={c.id === activeConnId} pmmWarning={pmmWarning} onRefresh={onRefresh}
                        />
                      ))}
                    </div>
                  ))}
                </div>
              ))}
          </div>
        ))}
      </div>
    </div>
  )
}

function TreeSkeleton() {
  return (
    <div className="space-y-2 p-3">
      {[0, 1, 2, 3, 4, 5].map((i) => (
        <div key={i} className="h-5 animate-pulse rounded bg-surface2" style={{ width: `${90 - i * 9}%`, marginLeft: (i % 3) * 12 }} />
      ))}
    </div>
  )
}

// Row is one line of the tree. `plain` is a line that is not a thing to open: an engine heading
// over the connections of that engine. `note` is a "Loading…" line while a level is read. Neither
// gets an icon, so neither reads as one more connection in the list; a heading is small capitals,
// a note is in sentence case. `sub` is a heading under an engine: the entry points, a cluster's members.
function Row({ depth = 0, icon, label, detail, badge, badgeTitle, badgeTone = 'text-muted', open, onToggle, onClick, onContext, active, plain, note, sub, tone }) {
  const Ico = Icon[icon] || Icon.File
  if (sub) return <div title={detail} className="truncate px-1.5 pb-0.5 pt-1 text-[11px] text-muted" style={{ paddingLeft: 6 + depth * 12 }}>{label}</div>
  if (plain || note) {
    return (
      <div role={note ? 'status' : undefined}
        className={`px-1.5 ${note ? 'py-1 text-[11px] italic text-muted' : 'pb-0.5 pt-1.5 text-[10px] font-semibold uppercase tracking-wide text-muted'}`}
        style={{ paddingLeft: 6 + depth * 12 + (note ? 17 : 0) }}>
        {label}
      </div>
    )
  }
  return (
    <div
      onClick={onClick || onToggle}
      onContextMenu={onContext}
      className={`group flex cursor-pointer items-center gap-1.5 rounded px-1.5 py-1 ${
        active ? 'bg-primary/15 text-primary' : 'hover:bg-surface2'
      }`}
      style={{ paddingLeft: 6 + depth * 12 }}
      title={detail || label}
    >
      {/* One direction per state everywhere in the tree: right while shut, down while open. */}
      {onToggle ? (
        <span className={`shrink-0 text-muted transition-transform ${open ? '' : '-rotate-90'}`}><Icon.Chevron size={11} /></span>
      ) : <span className="w-[11px] shrink-0" />}
      <Ico size={13} className={`shrink-0 ${tone || 'text-muted'}`} />
      <span className="min-w-0 flex-1 truncate">{label}</span>
      {badge && <span title={badgeTitle} className={`shrink-0 text-[10px] tabular-nums ${badgeTone}`}>{badge}</span>}
    </div>
  )
}

// ExposeControl gives a ClusterIP database an address the Query Runner and the
// Benchmark can dial, and takes it away again.
//
// It is in the tree rather than in a settings page because that is where the reason
// for it appears: the connection says it has no address outside the cluster, and this
// is the answer sitting next to the sentence. Nothing the operator owns is touched —
// a second Service is created beside its own — which is why removing it is safe and
// why the label says what it does.
function ExposeControl({ conn, onDone }) {
  const [busy, setBusy] = useState(false)
  const [msg, setMsg] = useState('')
  const exposed = !!conn.exposedBy

  const act = async () => {
    setBusy(true); setMsg('')
    try {
      const r = exposed ? await dbxApi.unexpose(conn.id) : await dbxApi.expose(conn.id)
      setMsg(r.message || 'done')
      if (onDone) onDone()
    } catch (e) {
      setMsg(e.message)
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <button
        onClick={act}
        disabled={busy}
        title={exposed
          ? `Remove ${conn.exposedBy}, the Service DBCanvas added. The operator's own Service is untouched either way.`
          : 'Add a Service beside the operator\u2019s own so the Query Runner and Benchmark can reach this database. Reversible, and it does not modify anything the operator owns.'}
        className={`rounded border px-1.5 py-0.5 text-[10px] disabled:opacity-50 ${
          exposed ? 'border-success/40 text-success hover:bg-success/10' : 'hover:bg-surface2'}`}
      >
        {busy ? 'Working\u2026' : exposed ? 'Exposed \u2014 remove' : 'Expose for tools'}
      </button>
      {msg && <span className="basis-full text-[10px] leading-snug text-muted">{msg}</span>}
    </>
  )
}

function ConnectionNode({ conn, label, live, depth, open, toggle, onPick, onOpenObject, onNewQuery, onUseHere, active, pmmWarning, onRefresh }) {
  const role = roleText(conn, live)
  const entry = isEntry(conn)
  const id = `c${conn.id}`
  const expanded = open.has(id)
  const [dbs, setDbs] = useState(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    if (!expanded || dbs) return
    setErr('')
    dbxApi.databases(conn.id)
      .then((d) => { if (d.error) setErr(d.error.display || d.error.message); else setDbs(d.nodes || []) })
      .catch((e) => setErr(e.message))
  }, [expanded, dbs, conn.id])

  return (
    <div>
      <Row
        depth={depth} icon={conn.engine === 'valkey' ? 'Key' : 'Database'}
        label={label || conn.label}
        detail={conn.note || conn.host}
        badge={[role.text, entry && conn.preferred ? '★' : ''].filter(Boolean).join(' ')}
        badgeTitle={[role.title, entry && conn.preferred ? '★ is what an application would connect to.' : ''].filter(Boolean).join('\n')}
        badgeTone={role.tone}
        open={expanded}
        onToggle={() => { toggle(id); onPick(conn) }}
        active={active}
        tone={conn.readOnly ? 'text-warning' : conn.preferred ? 'text-primary' : 'text-muted'}
      />
      {expanded && (
        <div>
          <div className="px-2 py-1" style={{ paddingLeft: 6 + (depth + 1) * 12 }}>
            <div className="flex flex-wrap items-center gap-1 text-[10px] text-muted">
              <span className="font-mono">{conn.host}:{conn.port}</span>
              {conn.user && <span>· as {conn.user}</span>}
              {conn.version && <span>· {conn.version}</span>}
            </div>
            {conn.note && <p className="mt-0.5 text-[10px] leading-snug text-muted">{conn.note}</p>}
            {conn.readOnly && (
              <div className="mt-1 rounded border border-warning/40 bg-warning/10 p-1.5 text-[10px] leading-snug text-warning">
                <b>{conn.product}</b> — {conn.warning || pmmWarning}
              </div>
            )}
            <div className="mt-1 flex flex-wrap items-center gap-1">
              <button
                onClick={() => onNewQuery(conn)}
                className="rounded border px-1.5 py-0.5 text-[10px] hover:bg-surface2"
              >
                New query
              </button>
              {onUseHere && !active && (
                <button type="button" onClick={() => onUseHere(conn)} className="rounded border px-1.5 py-0.5 text-[10px] hover:bg-surface2"
                  title="Move the tab in use to this connection. Its statement stays, its result goes.">
                  Use in this tab
                </button>
              )}
              {(conn.exposable || conn.exposedBy) && <ExposeControl conn={conn} onDone={onRefresh} />}
            </div>
          </div>
          {err && <div className="px-2 py-1 text-[11px] text-danger" style={{ paddingLeft: 6 + (depth + 1) * 12 }}>{err}</div>}
          {dbs === null && !err && <Row depth={depth + 1} label="Loading…" note />}
          {(dbs || []).map((d) => (
            <DatabaseNode
              key={d.id} conn={conn} db={d} depth={depth + 1} open={open} toggle={toggle}
              onOpenObject={onOpenObject} onNewQuery={onNewQuery}
            />
          ))}
        </div>
      )}
    </div>
  )
}

function DatabaseNode({ conn, db, depth, open, toggle, onOpenObject, onNewQuery }) {
  const id = `c${conn.id}:d${db.id}`
  const expanded = open.has(id)
  const [kids, setKids] = useState(null)
  const [err, setErr] = useState('')
  const hasSchemas = conn.capabilities && conn.capabilities.schemas

  useEffect(() => {
    if (!expanded || kids) return
    setErr('')
    const p = hasSchemas
      ? dbxApi.schemas(conn.id, db.id).then((d) => ({ kind: 'schema', nodes: d.nodes || [], error: d.error }))
      : dbxApi.objects(conn.id, { database: db.id }).then((d) => ({ kind: 'object', nodes: d.nodes || [], folders: d.folders, cursor: d.cursor, more: d.more, error: d.error }))
    p.then((d) => { if (d.error) setErr(d.error.display || d.error.message); else setKids(d) }).catch((e) => setErr(e.message))
  }, [expanded, kids, conn.id, db.id, hasSchemas])

  return (
    <div>
      <Row
        depth={depth} icon={KIND_ICON[db.kind] || 'Database'} label={db.name}
        badge={db.rows != null ? fmtNumber(Number(db.rows)) : db.bytes != null ? fmtBytes(db.bytes) : ''}
        detail={db.detail} open={expanded} onToggle={() => toggle(id)}
        tone={db.system ? 'text-muted/60' : 'text-muted'}
      />
      {expanded && (
        <div>
          {err && <div className="px-2 py-1 text-[11px] text-danger" style={{ paddingLeft: 6 + (depth + 1) * 12 }}>{err}</div>}
          {!kids && !err && <Row depth={depth + 1} label="Loading…" note />}
          {kids && kids.kind === 'schema' && kids.nodes.map((s) => (
            <SchemaNode key={s.id} conn={conn} db={db} schema={s} depth={depth + 1} open={open} toggle={toggle} onOpenObject={onOpenObject} />
          ))}
          {kids && kids.kind === 'object' && (
            <ObjectList
              conn={conn} database={db.id} schema="" page={kids} depth={depth + 1}
              open={open} toggle={toggle} onOpenObject={onOpenObject}
            />
          )}
        </div>
      )}
    </div>
  )
}

function SchemaNode({ conn, db, schema, depth, open, toggle, onOpenObject }) {
  const id = `c${conn.id}:d${db.id}:s${schema.id}`
  const expanded = open.has(id)
  const [page, setPage] = useState(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    if (!expanded || page) return
    setErr('')
    dbxApi.objects(conn.id, { database: db.id, schema: schema.id })
      .then((d) => { if (d.error) setErr(d.error.display || d.error.message); else setPage(d) })
      .catch((e) => setErr(e.message))
  }, [expanded, page, conn.id, db.id, schema.id])
  return (
    <div>
      <Row depth={depth} icon="Folder" label={schema.name} detail={schema.detail} open={expanded}
        onToggle={() => toggle(id)} tone={schema.system ? 'text-muted/60' : 'text-muted'} />
      {expanded && (
        <div>
          {err && <div className="px-2 py-1 text-[11px] text-danger" style={{ paddingLeft: 6 + (depth + 1) * 12 }}>{err}</div>}
          {!page && !err && <Row depth={depth + 1} label="Loading…" note />}
          {page && (
            <ObjectList conn={conn} database={db.id} schema={schema.id} page={page} depth={depth + 1}
              open={open} toggle={toggle} onOpenObject={onOpenObject} />
          )}
        </div>
      )}
    </div>
  )
}

// ObjectList groups a listing under its folders and, for Valkey, keeps a SCAN cursor
// so "more keys" is a button rather than a promise the page cannot keep.
function ObjectList({ conn, database, schema, page, depth, open, toggle, onOpenObject }) {
  const [extra, setExtra] = useState([])
  const [cursor, setCursor] = useState(page.cursor || '')
  const [more, setMore] = useState(!!page.more)
  const [busy, setBusy] = useState(false)
  const [filter, setFilter] = useState('')
  const isValkey = conn.engine === 'valkey'

  const nodes = [...(page.nodes || []), ...extra]
  const folders = page.folders && page.folders.length ? page.folders : [...new Set(nodes.map((n) => n.folder || 'Objects'))]
  const byFolder = folders.map((f) => ({ f, items: nodes.filter((n) => (n.folder || 'Objects') === f) })).filter((g) => g.items.length)

  const loadMore = async () => {
    setBusy(true)
    try {
      const d = await dbxApi.objects(conn.id, { database, schema, cursor, filter })
      setExtra((x) => [...x, ...(d.nodes || [])])
      setCursor(d.cursor || '')
      setMore(!!d.more)
    } finally { setBusy(false) }
  }

  const search = async (term) => {
    setFilter(term)
    setBusy(true)
    try {
      const d = await dbxApi.objects(conn.id, { database, schema, filter: term })
      setExtra([])
      setCursor(d.cursor || '')
      setMore(!!d.more)
      page.nodes = d.nodes || [] // eslint-disable-line no-param-reassign
    } finally { setBusy(false) }
  }

  return (
    <div>
      {isValkey && (
        <div className="px-2 py-1" style={{ paddingLeft: 6 + depth * 12 }}>
          <input aria-label="Key prefix"
            defaultValue=""
            onKeyDown={(e) => { if (e.key === 'Enter') search(e.currentTarget.value) }}
            placeholder="key prefix, e.g. users: — Enter to SCAN"
            className="ui-input w-full rounded border bg-bg px-2 py-1 text-[11px] outline-none focus:border-primary"
          />
          <p className="mt-0.5 text-[10px] leading-snug text-muted">
            Browsed with <b>SCAN</b>, never <code>KEYS</code> — the keyspace is paged, not loaded.
          </p>
        </div>
      )}
      {byFolder.map(({ f, items }) => {
        const fid = `c${conn.id}:d${database}:s${schema}:f${f}`
        const shut = open.has(fid)
        return (
          <div key={f}>
            <Row depth={depth} icon="Folder" label={f} badge={String(items.length)} open={!shut} onToggle={() => toggle(fid)} />
            {!shut && items.map((n) => (
              <Row
                key={`${n.folder}-${n.id}`} depth={depth + 1} icon={KIND_ICON[n.kind] || 'Table'}
                label={n.name}
                detail={[n.detail, n.badge, n.rows != null ? `~${fmtNumber(Number(n.rows))} rows` : '', n.bytes != null ? fmtBytes(n.bytes) : '']
                  .filter(Boolean).join(' · ')}
                badge={n.rows != null ? `~${fmtNumber(Number(n.rows))}` : n.badge || ''}
                onClick={() => onOpenObject(conn, { database, schema, name: n.name, kind: n.kind })}
                tone={n.system ? 'text-muted/60' : 'text-muted'}
              />
            ))}
          </div>
        )
      })}
      {!nodes.length && <div className="px-2 py-2 text-[11px] text-muted" style={{ paddingLeft: 6 + depth * 12 }}>Nothing here.</div>}
      {more && (
        <div className="px-2 py-1" style={{ paddingLeft: 6 + depth * 12 }}>
          <button onClick={loadMore} disabled={busy} className="rounded border px-2 py-0.5 text-[10px] hover:bg-surface2 disabled:opacity-50">
            {busy ? 'Scanning…' : 'Load more'}
          </button>
        </div>
      )}
    </div>
  )
}

// ------------------------------------------------------------------ tabs

// TabStrip names each tab's connection, and its edge says what a statement typed there reaches.
function TabStrip({ tabs, active, setActive, onClose, onNew, conns = [], roles }) {
  return (
    <div className="flex items-center gap-0.5 overflow-x-auto border-b bg-surface2/50 px-1 py-1">
      {tabs.filter((t) => !t.splitOf).map((t) => {
        const c = conns.find((x) => x.id === t.connectionId)
        const edge = tabEdge(t, c, liveRoleOf(c, roles))
        return (
        <div
          key={t.key}
          onClick={() => setActive(t.key)}
          title={c ? [`${c.stackName} · ${c.label} (${ENGINE_LABEL[c.engine] || c.engine})`, edge && edge.text, c.transport === 'exec' ? 'Reached by running its client inside the container' : ''].filter(Boolean).join('\n') : 'No connection yet'}
          style={{ borderLeft: `3px solid ${edge ? edge.color : 'transparent'}` }}
          className={`group flex shrink-0 cursor-pointer items-center gap-1.5 rounded-md px-2.5 py-1 text-xs ${
            t.key === active ? 'bg-surface font-medium shadow-sm' : 'text-muted hover:bg-surface/60'
          }`}
        >
          {t.running && <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-primary" />}
          {t.split && <Icon.Split size={11} className="shrink-0" />}
          <span className="max-w-[160px] truncate">{t.title}</span>
          {[t, tabs.find((x) => x.key === t.split)].some((x) => x && x.session && x.session.tx && x.session.tx.state !== 'none') && (
            <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-warning" role="img" aria-label="A transaction is open" title="A transaction is open" />
          )}
          {c && c.label !== t.title && <span className="max-w-[140px] truncate text-[10px] font-normal text-muted">{c.label}</span>}
          {edge && <span className="sr-only">{edge.text}</span>}
          <button aria-label={`Close ${t.title}`}
            onClick={(e) => { e.stopPropagation(); onClose(t.key) }}
            className="opacity-0 transition group-hover:opacity-100 hover:text-danger"
          >
            <Icon.Close size={11} />
          </button>
        </div>
        )
      })}
      <button onClick={onNew} className="shrink-0 rounded-md px-2 py-1 text-muted hover:bg-surface" title="New query tab">
        <Icon.Plus size={13} />
      </button>
    </div>
  )
}

function TabBody({ tab, conn, conns, patch, onRun, onCancel, onOpenValue, onSave, onEditRow, say, onArmChange, onSplit, onEveryMember, onOpenName, goPage, openTab, ensureSession }) {
  const engine = conn ? conn.engine : ''
  const caps = (conn && conn.capabilities) || {}
  const res = tab.result
  // What is selected in the SQL editor, for Explain: the bar's button cannot see the textarea.
  const selRef = useRef(null)
  const { beside, editorH, editorW } = useLayout()
  // The Run button asks before a destructive statement, as the keyboard shortcut does.
  const [confirm, setConfirm] = useState(null)
  const runFromBar = (o) => {
    if (!o && engine !== 'mongodb' && engine !== 'valkey' && isDestructiveSQL(tab.sql || '')) {
      setConfirm({ sql: tab.sql })
      return
    }
    if (!o && destructiveText(tab.command || '', engine)) { setConfirm({ sql: tab.command }); return }
    onRun(o)
  }
  // The MongoDB and Valkey editors run through the same question.
  const runText = (o) => {
    const sql = (o && o.sql) || tab.command || ''
    if (destructiveText(sql, engine)) setConfirm({ ...o, sql })
    else onRun(o)
  }

  const everyMember = () => onEveryMember(engine === 'mongodb' || engine === 'valkey' ? tab.command : (selRef.current ? selRef.current() : '') || tab.sql)

  // ⌘E asks for the plan and ⌘. cancels, wherever the caret is. With two tab bodies on the page,
  // the keys go to the one the caret is in, or else to the first.
  const bodyRef = useRef(null)
  const keys = useRef(null)
  keys.current = (e) => {
    if (!modKey(e) || e.shiftKey || e.altKey || !onScreen(bodyRef.current)) return
    const all = [...document.querySelectorAll('[data-dbx-tab]')]
    if ((all.find((el) => el.contains(document.activeElement)) || all[0]) !== bodyRef.current) return
    if (e.key === '.' && tab.running) { e.preventDefault(); onCancel() }
    if (e.key.toLowerCase() === 'e' && caps.explain) {
      e.preventDefault() // the browser's own is its search box, which nobody means here
      const sel = selRef.current ? selRef.current() : ''
      if (!tab.running && (sel || (tab.sql || '').trim() || (engine === 'mongodb' && ((tab.command || '').trim() || tab.mongo?.collection)))) onRun(sel ? { explain: true, sql: sel } : { explain: true })
    }
  }
  useEffect(() => {
    const onKey = (e) => keys.current(e)
    addEventListener('keydown', onKey)
    return () => removeEventListener('keydown', onKey)
  }, [])

  const sets = (res && res.sets) || []
  const primary = sets.find((s) => s.columns && s.columns.length) || sets[0] || null

  const views = [
    { id: 'results', label: 'Results' },
    ...(tab.object ? [{ id: 'overview', label: 'Overview' }, { id: 'columns', label: 'Columns' }, { id: 'indexes', label: 'Indexes' }, { id: 'ddl', label: 'DDL' }] : []),
    ...(engine === 'mongodb' ? [{ id: 'documents', label: 'Documents' }, { id: 'json', label: 'Raw JSON' }, { id: 'stages', label: 'Stages' }] : []),
    ...(caps.charts ? [{ id: 'chart', label: 'Chart' }] : []),
    ...(caps.explain ? [{ id: 'explain', label: 'Explain' }] : []),
    ...(res && res.extra && res.extra.cost ? [{ id: 'cost', label: 'Cost' }] : []),
    { id: 'messages', label: 'Messages' },
  ]

  return (
    <div ref={bodyRef} data-dbx-tab="" className="relative flex min-h-0 min-w-0 flex-1 flex-col"
      onKeyDownCapture={(e) => {
        // ⌘⌥⏎ in any editor: the statement on every member of the cluster.
        if (!(e.metaKey || e.ctrlKey) || !e.altKey || e.key !== 'Enter' || !conn) return
        e.preventDefault()
        e.stopPropagation()
        everyMember()
      }}>
      <QueryBar onEveryMember={everyMember} tab={tab} conn={conn} patch={patch} onRun={runFromBar} onCancel={onCancel} onSave={onSave} say={say} selRef={selRef} />
      <SessionBar tab={tab} conn={conn} patch={patch} onRun={onRun} say={say} onSplit={onSplit} />
      {conn && conn.readOnly && <ReadOnlyBanner tab={tab} conn={conn} patch={patch} onArmChange={onArmChange} />}
      <div className={`flex min-h-0 flex-1 ${beside ? '' : 'flex-col'}`}>
      <div className={`shrink-0 overflow-auto ${beside ? '' : 'border-b'}`} style={beside ? { width: editorW, maxWidth: '70%' } : { height: editorH }}>
        {engine === 'mongodb'
          ? <MongoEditor tab={tab} conn={conn} patch={patch} onRun={runText} selRef={selRef} />
          : engine === 'valkey'
            ? <ValkeyEditor tab={tab} conn={conn} patch={patch} onRun={runText} selRef={selRef} />
            : <SqlEditor tab={tab} conn={conn} patch={patch} onRun={onRun} onOpenName={onOpenName} selRef={selRef} readOnly={!!(conn && conn.readOnly && !tab.armed)} />}
      </div>
      <Splitter horizontal={!beside} onDrag={(d) => setLayout((l) => (beside ? { editorW: l.editorW + d } : { editorH: l.editorH + d }))} />
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
      <ParamsForm tab={tab} conn={conn} patch={patch} onRun={onRun} />

      <div className="flex shrink-0 flex-wrap items-center gap-1 border-b bg-surface2/40 px-2 py-1">
        {views.map((v) => (
          <button
            key={v.id}
            onClick={() => patch({ view: v.id })}
            className={`rounded px-2 py-1 text-xs ${tab.view === v.id ? 'bg-surface font-medium shadow-sm' : 'text-muted hover:bg-surface/60'}`}
          >
            {v.label}
          </button>
        ))}
        <div className="flex-1" />
        {tab.view === 'explain'
          ? tab.explain && <ResultSummary res={tab.explain} plan />
          : res && <ResultSummary res={res} />}
        <ResultActions tab={tab} conn={conn} say={say} />
        <button type="button" onClick={() => setLayout({ beside: !beside })} aria-pressed={beside} aria-label="Editor beside the result"
          title={beside ? 'Put the editor above the result' : 'Put the editor beside the result'} className="rounded p-1 text-muted hover:bg-surface hover:text-fg">
          <Icon.Split size={13} className={beside ? 'rotate-90' : ''} />
        </button>
      </div>

      <div className="min-h-0 flex-1 overflow-hidden">
        <ResultBody
          tab={tab} conn={conn} res={res} primary={primary} sets={sets}
          onOpenValue={onOpenValue} onEditRow={onEditRow} patch={patch} onRun={onRun}
          onCancel={onCancel} goPage={goPage} openTab={openTab} conns={conns} ensureSession={ensureSession} say={say}
        />
      </div>
      </div>
      </div>
      {confirm && (
        <Confirm
          title="Run this statement?"
          body={confirm.sql}
          note="This changes data or schema."
          onCancel={() => setConfirm(null)}
          onConfirm={() => { const o = confirm; setConfirm(null); onRun(o) }}
        />
      )}
    </div>
  )
}

function ResultSummary({ res, plan }) {
  if (res.error) return <span className="text-xs text-danger">error · {fmtDuration(res.error.elapsedMs || res.durationMs)}</span>
  // A plan's "rows" are lines of JSON or of text: only the time means anything.
  if (plan) {
    const n = (res.sets || []).length
    return <span className="text-xs tabular-nums text-muted">{fmtDuration(res.durationMs)}{n > 1 ? ` · ${n} plans` : ''}</span>
  }
  const rows = (res.sets || []).reduce((a, s) => a + (s.rowCount || 0), 0)
  const aff = (res.sets || []).reduce((a, s) => a + (s.affectedRows || 0), 0)
  return (
    <span className="flex shrink-0 items-center gap-2 whitespace-nowrap text-xs text-muted">
      <span className="tabular-nums">{fmtDuration(res.durationMs)}</span>
      {rows > 0 && <span>· {fmtNumber(rows)} rows</span>}
      {aff > 0 && <span>· {fmtNumber(aff)} affected</span>}
      {(res.sets || []).some((s) => s.truncated) && <Badge tone="warning">truncated</Badge>}
      <WhoAnswered who={res.extra && res.extra.who} />
      {res.unlocked && <Badge tone="danger">ran with writes armed</Badge>}
    </span>
  )
}

// ReadOnlyBanner is the standing statement that this connection is PMM's own, and —
// where the owner has unlocked it — the control that arms this tab for writes.
//
// It stays on screen while the tab is armed rather than fading, and it is red rather
// than amber, because an armed tab is a state you should not be able to forget you
// are in. Disarming is one click and needs no confirmation; arming needs two.
function ReadOnlyBanner({ tab, conn, patch, onArmChange }) {
  const [confirming, setConfirming] = useState(false)
  useEffect(() => {
    if (!confirming) return undefined
    const t = setTimeout(() => setConfirming(false), 5000)
    return () => clearTimeout(t)
  }, [confirming])

  const armed = !!tab.armed && conn.unlockable
  return (
    <div className={`flex flex-wrap items-center gap-2 border-b px-3 py-1.5 text-xs ${
      armed ? 'border-danger/40 bg-danger/10 text-danger' : 'bg-warning/5 text-warning'}`}>
      <Icon.StatusWarn size={14} className="shrink-0" />
      <span className="font-semibold">{armed ? 'WRITES ARMED' : conn.product}</span>
      <span className="min-w-0 flex-1 text-muted">
        {armed
          ? 'This tab can write to PMM\u2019s internal database. Modifying PMM internal data may corrupt or break the PMM installation.'
          : conn.warning}
      </span>
      {conn.unlockable ? (
        armed ? (
          <Button size="sm" variant="subtle" onClick={() => { patch({ armed: false }); if (onArmChange) onArmChange(false) }}>Disarm</Button>
        ) : confirming ? (
          <Button size="sm" variant="danger" onClick={() => { patch({ armed: true }); setConfirming(false); if (onArmChange) onArmChange(true) }}>
            Yes \u2014 allow writes in this tab
          </Button>
        ) : (
          <Button size="sm" variant="outline" onClick={() => setConfirming(true)}>Arm writes\u2026</Button>
        )
      ) : (
        <span className="shrink-0 text-muted" title="Allow this in Settings \u2192 Writes to internal databases.">
          read-only \u2014 unlock it in Settings
        </span>
      )}
    </div>
  )
}

function QueryBar({ tab, conn, patch, onRun, onCancel, onSave, say, selRef, onEveryMember }) {
  const caps = (conn && conn.capabilities) || {}
  const [dialog, ask] = useDialog()
  const [loop, setLoop] = useState(null) // Repeat's way to the Query Runner
  return (
    <div className="flex flex-wrap items-center gap-2 border-b px-2 py-1.5">
      {dialog}
      {!conn && <span className="text-xs text-muted">{tab.connectionId ? 'This tab’s connection is not running.' : 'Pick a connection in the list on the left.'}</span>}
      <DatabasePicker tab={tab} conn={conn} patch={patch} />
      <select
        value={tab.limit}
        onChange={(e) => patch({ limit: Number(e.target.value) })}
        className={`${inputCls} w-auto max-w-[120px] py-1 text-xs`}
        aria-label="Rows per result"
        title="The server caps every result at this many rows. Nothing here ever fetches a whole table."
      >
        {LIMITS.map((n) => <option key={n} value={n}>{fmtNumber(n)} rows</option>)}
      </select>
      <MeasureBar tab={tab} conn={conn} patch={patch} onRun={onRun} say={say} selRef={selRef}
        onLoop={conn && !loopReason(conn) ? (runs) => setLoop({ runs, sources: tabSources(tab, conn, selRef) }) : undefined} />
      {loop && <LoopDialog tab={tab} conn={conn} sources={loop.sources} runs={loop.runs} onClose={() => setLoop(null)} />}
      <div className="flex-1" />
      {tab.running ? (
        <Button size="sm" variant="danger" onClick={onCancel}><Icon.Pause size={12} /> Cancel</Button>
      ) : (
        <Button size="sm" variant="primary" onClick={() => onRun()} disabled={!tab.connectionId} why="Pick a connection first, in the list on the left.">
          <Icon.Play size={12} /> Run
          <span className="ml-1 opacity-60">⌘⏎</span>
        </Button>
      )}
      {caps.explain && !tab.running && conn?.engine === 'mongodb' && (
        <Button size="sm" variant="subtle"
          disabled={!tab.connectionId || !((tab.command || '').trim() || tab.mongo?.collection)}
          why={!tab.connectionId ? 'Pick a connection first.' : 'Write a statement to explain first.'}
          title="Ask MongoDB how it would run the selected statement, or every statement in the editor (explain, queryPlanner). Nothing is run."
          onClick={() => {
            const sel = selRef && selRef.current ? selRef.current() : ''
            onRun(sel ? { explain: true, sql: sel } : { explain: true })
          }}>
          Explain
        </Button>
      )}
      {caps.explain && !tab.running && conn?.engine !== 'mongodb' && (
        <Button size="sm" variant="subtle" disabled={!tab.connectionId || !(tab.sql || '').trim()}
          why={!tab.connectionId ? 'Pick a connection first.' : 'Write a statement to explain first.'}
          title="Ask the database for the plan of the selected text, or of every statement in the editor. The statement itself is not run."
          onClick={() => {
            const sel = selRef && selRef.current ? selRef.current() : ''
            onRun(sel ? { explain: true, sql: sel } : { explain: true })
          }}>
          Explain
        </Button>
      )}
      {conn && conn.engine !== 'clickhouse' && !tab.running && (
        <Button size="sm" variant="subtle" onClick={onEveryMember} title="Run the selected text, or the whole editor, on every member of this connection's cluster (⌘⌥⏎)">Every member</Button>
      )}
      <button
        onClick={async () => {
          const name = await ask.prompt({
            title: 'Save this query', label: 'Name', placeholder: 'e.g. Slow orders by customer',
            body: 'It will be listed under Saved in the sidebar.',
            defaultValue: tab.title && tab.title !== (conn && conn.label) ? tab.title : '',
          })
          if (name) onSave({ name, engine: conn ? conn.engine : '', statement: tab.sql || tab.command, database: tab.database })
        }}
        className="rounded-md border px-2 py-1 text-xs hover:bg-surface2"
      >
        Save
      </button>
      <LoopHandoff tab={tab} conn={conn} selRef={selRef} say={say} />
    </div>
  )
}

function DatabasePicker({ tab, conn, patch }) {
  const [dbs, setDbs] = useState([])
  const [schemas, setSchemas] = useState([])
  useEffect(() => {
    if (!tab.connectionId) { setDbs([]); return }
    dbxApi.databases(tab.connectionId).then((d) => setDbs(d.nodes || [])).catch(() => setDbs([]))
  }, [tab.connectionId])
  useEffect(() => {
    if (!tab.connectionId || !tab.database || !(conn && conn.capabilities && conn.capabilities.schemas)) { setSchemas([]); return }
    dbxApi.schemas(tab.connectionId, tab.database).then((d) => setSchemas(d.nodes || [])).catch(() => setSchemas([]))
  }, [tab.connectionId, tab.database, conn])
  return (
    <>
      <select aria-label="Database" value={tab.database} onChange={(e) => patch({ database: e.target.value, schema: '' })} className={`${inputCls} w-auto max-w-[200px] py-1 text-xs`}>
        <option value="">Database…</option>
        {dbs.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
      </select>
      {schemas.length > 0 && (
        <select aria-label="Schema" value={tab.schema} onChange={(e) => patch({ schema: e.target.value })} className={`${inputCls} w-auto max-w-[180px] py-1 text-xs`}>
          <option value="">Schema…</option>
          {schemas.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
        </select>
      )}
    </>
  )
}

// ------------------------------------------------------------------ editors

function SqlEditor({ tab, conn, patch, onRun, readOnly, selRef, onOpenName }) {
  const api = useRef(null)
  const [confirm, setConfirm] = useState(null)
  // The bar's Explain reads the selection through this, and the hand-off the statement at the cursor.
  if (selRef) {
    selRef.current = () => (api.current ? api.current.selection().text.trim() : '')
    selRef.current.at = () => (api.current ? statementAt(tab.sql, api.current.selection().start) : '')
  }

  const engine = conn ? conn.engine : 'mysql'
  // at is where the text starts in the editor, for an error's position.
  const start = (sql, at) => {
    if (!sql.trim()) return
    // A destructive statement is never run on a keystroke. This is not a security
    // control — a lab database is meant to be written to — it is the difference
    // between running a DROP and running one on purpose.
    if (isDestructiveSQL(sql)) { setConfirm({ sql, at }); return }
    onRun({ sql, at })
  }
  const submit = (selectionOnly) => {
    if (!selectionOnly || !api.current) { start(tab.sql, 0); return }
    const sel = api.current.selection()
    if (sel.text.trim()) { start(sel.text, sel.start); return }
    const sql = statementAt(tab.sql, sel.start)
    start(sql, Math.max(0, tab.sql.lastIndexOf(sql, sel.start)))
  }

  const onKey = (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
      e.preventDefault()
      submit(e.shiftKey)
    }
  }

  return (
    <div className="relative h-full">
      <CodeEditor ariaLabel="SQL query" api={api} language={engine}
        conn={conn} database={tab.database} schema={tab.schema}
        value={tab.sql} onChange={(sql) => patch({ sql })} onKeyDown={onKey}
        mark={errorSpot(tab, tab.sql)} onRunStatement={start} onOpenName={onOpenName}
        placeholder={readOnly
          ? 'SELECT … — this connection is read-only, and the database refuses writes on it as well.'
          : 'SELECT * FROM …   ⌘/Ctrl+Enter to run · ⌘/Ctrl+Shift+Enter to run the selection, or the statement at the cursor'}
      />
      <div className="absolute bottom-2 right-3 flex gap-1">
        <button onClick={() => { const sql = formatSQL(tab.sql, engine); if (api.current) api.current.replace(sql); else patch({ sql }) }} title="Lay the statements out. Only spaces and line ends change." className="rounded border bg-surface/90 px-1.5 py-0.5 text-[10px] hover:bg-surface2">Format</button>
        <button onClick={() => { if (api.current) api.current.replace(''); else patch({ sql: '' }) }} className="rounded border bg-surface/90 px-1.5 py-0.5 text-[10px] hover:bg-surface2">Clear</button>
      </div>
      {confirm && (
        <Confirm
          title="Run this statement?"
          body={confirm.sql}
          note="This changes data or schema. DBCanvas will not run it on a keystroke alone."
          onCancel={() => setConfirm(null)}
          onConfirm={() => { const o = confirm; setConfirm(null); onRun(o) }}
        />
      )}
    </div>
  )
}

function Confirm({ title, body, note, onCancel, onConfirm }) {
  return (
    <div className="absolute inset-0 z-30 flex items-center justify-center bg-black/30 p-4">
      <div className="w-full max-w-lg rounded-xl border bg-surface p-4 shadow-2xl">
        <h3 className="text-sm font-semibold">{title}</h3>
        {note && <p className="mt-1 text-xs text-muted">{note}</p>}
        <pre className="mt-3 max-h-40 overflow-auto rounded-md border bg-bg p-2 font-mono text-xs">{body}</pre>
        <div className="mt-3 flex justify-end gap-2">
          <Button size="sm" variant="subtle" onClick={onCancel}>Cancel</Button>
          <Button size="sm" variant="danger" onClick={onConfirm}>Run it</Button>
        </div>
      </div>
    </div>
  )
}

// ------------------------------------------------------------------ results

// COUNTS: a statement that answers with a number of rows, 0 included.
const COUNTS = /^\s*(?:(?:\/\*[\s\S]*?\*\/|--[^\n]*\n|#[^\n]*\n)\s*)*(?:insert|update|delete|replace|merge)\b/i

function ResultBody({ tab, conn, res, primary, sets, onOpenValue, onEditRow, patch, onRun, onCancel, goPage, openTab, conns, ensureSession, say }) {
  const detail = tab.object && tab.object.detail

  if (tab.view === 'overview' && tab.object) return <Overview tab={tab} conn={conn} detail={detail} error={tab.object.error} />
  if (tab.view === 'columns' && tab.object) return <ColumnsView detail={detail} />
  if (tab.view === 'indexes' && tab.object) return <IndexesView detail={detail} />
  if (tab.view === 'ddl' && tab.object) return <DDLView detail={detail} />

  // The Explain view reads the last Explain and nothing else: rows are never shown as a plan.
  if (tab.view === 'explain') return <ExplainTab tab={tab} conn={conn} patch={patch} onRun={onRun} say={say} />
  if (tab.view === 'stages' && conn && conn.engine === 'mongodb') return <PipelineView tab={tab} conn={conn} />
  if (tab.running && tab.session) return <WaitPanel tab={tab} conn={conn} onCancel={onCancel} goPage={goPage} patch={patch} />

  if (!res) {
    return (
      <div className="flex h-full flex-col items-center justify-center gap-2 p-8 text-center text-sm text-muted">
        <Icon.Table size={22} className="opacity-40" />
        <p>Run something, or click a table in the tree to see its data.</p>
      </div>
    )
  }
  if (res.error) {
    const panel = <ErrorPanel err={res.error}><ErrorHelp tab={tab} conn={conn} conns={conns} err={res.error} res={res} goPage={goPage} openTab={openTab} /></ErrorPanel>
    if (!sets.length) return panel
    // The statements before the one that failed ran, and what they returned stands.
    return (
      <div className="flex h-full min-h-0 flex-col">
        <div className="max-h-[50%] shrink-0 overflow-auto border-b">{panel}</div>
        <div className="shrink-0 border-b bg-surface2/40 px-3 py-1 text-xs text-muted">
          {sets.length === 1 ? 'The statement before it ran:' : `The ${sets.length} statements before it ran:`}
        </div>
        <div className="min-h-0 flex-1">
          <ResultBody tab={tab} conn={conn} res={{ ...res, error: null, failed: res.error }} primary={primary} sets={sets} onOpenValue={onOpenValue}
            onEditRow={onEditRow} patch={patch} onRun={onRun} ensureSession={ensureSession} say={say} />
        </div>
      </div>
    )
  }

  if (tab.view === 'cost') return <CostView tab={tab} conn={conn} res={res} />
  if (tab.view === 'messages') return <MessagesView res={res} />
  if (tab.view === 'json' || tab.view === 'documents') {
    return <DocumentsView sets={sets} raw={tab.view === 'json'} />
  }
  if (tab.view === 'chart') {
    return <DbxChart columns={(primary && primary.columns) || []} rows={(primary && primary.rows) || []} name={tab.title}
      kept={tab.chart} onSpec={(chart) => patch({ chart })} />
  }
  return (
    <div className={`flex h-full min-h-0 flex-col ${sets.length > 1 ? 'overflow-auto' : ''}`}>
      <WaitSummary res={res} tab={tab} />
      {sets.map((s, i) => (
        // Several results scroll as a list, each headed by its statement and tall enough to read.
        <div key={i} className={sets.length > 1 ? `flex flex-1 flex-col border-b ${s.columns && s.columns.length ? 'min-h-72' : 'shrink-0 grow-0'}` : 'flex min-h-0 flex-1 flex-col'}>
          {sets.length > 1 && (
            <div className="shrink-0 truncate border-b bg-surface2/40 px-3 py-1 text-xs text-muted" title={s.statement}>
              <span className="mr-2 tabular-nums">{i + 1} of {sets.length}</span><code>{(s.statement || '').replace(/\s+/g, ' ').slice(0, 300)}</code>
            </div>
          )}
          <div className="min-h-0 flex-1">
          {s.columns && s.columns.length ? (
            <ResultSet tab={tab} conn={conn} set={s} index={i} only={sets.length === 1} res={res} detail={detail}
              patch={patch} onRun={onRun} onOpenValue={onOpenValue} onEditRow={onEditRow} ensureSession={ensureSession} say={say} />
          ) : (
            <div className="p-4 text-sm text-muted">
              {s.affectedRows || COUNTS.test(s.statement || '') ? `${fmtNumber(s.affectedRows || 0)} ${s.affectedRows === 1 ? 'row' : 'rows'} affected.` : (s.message || 'Statement completed with no result set.')}
              {s.insertId ? ` Last insert id ${s.insertId}.` : ''}
            </div>
          )}
          </div>
        </div>
      ))}
      {!sets.length && <div className="p-4 text-sm text-muted">No result.</div>}
    </div>
  )
}

// rereadConnections is the page's "read the connections again", for an error that says the
// connection is gone: the panel is drawn deep in a tab and offers the way out itself.
const rereadConnections = { current: null }

function ErrorPanel({ err, children }) {
  const gone = /connection not found|may have been stopped or removed/i.test(String(err.display || err.message || ''))
  return (
    <div className="h-full overflow-auto p-4">
      <div className="rounded-lg border border-danger/40 bg-danger/5 p-3">
        <div className="flex flex-wrap items-center gap-2">
          <Badge tone="danger">{ENGINE_LABEL[err.engine] || err.engine}</Badge>
          {err.code && <Badge tone="muted">code {err.code}</Badge>}
          {err.sqlState && <Badge tone="muted">SQLSTATE {err.sqlState}</Badge>}
          {err.name && <Badge tone="muted">{err.name}</Badge>}
          {err.elapsedMs != null && <span className="text-xs text-muted">{fmtDuration(err.elapsedMs)}</span>}
        </div>
        <pre className="mt-2 whitespace-pre-wrap break-words font-mono text-[13px] text-danger">{err.display || err.message}</pre>
        {err.position > 0 && <p className="mt-1 text-xs text-muted">{`at character ${err.position} of the statement`}</p>}
        {err.detail && <p className="mt-2 text-xs text-muted"><b>Detail:</b> {err.detail}</p>}
        {err.hint && <p className="mt-1 text-xs text-muted"><b>Hint:</b> {err.hint}</p>}
        {gone && (
          <div className="mt-3 flex flex-wrap items-center gap-2 text-xs text-muted">
            <span>The node this tab was on is not running. Start it from its stack, then run this again.</span>
            <Button size="sm" variant="subtle" onClick={() => rereadConnections.current && rereadConnections.current()}>Read the connections again</Button>
            <Button size="sm" variant="subtle" onClick={() => { location.hash = 'stacks' }}>Open Stacks</Button>
          </div>
        )}
      </div>
      {children}
    </div>
  )
}

function MessagesView({ res }) {
  const lines = []
  if (res.durationMs != null) lines.push(`Completed in ${fmtDuration(res.durationMs)}.`)
  for (const s of res.sets || []) {
    if (s.statement) lines.push(`> ${s.statement}`)
    if (s.rowCount) lines.push(`  ${fmtNumber(s.rowCount)} rows returned${s.truncated ? ' (truncated at the result limit)' : ''}.`)
    if (s.affectedRows) lines.push(`  ${fmtNumber(s.affectedRows)} rows affected.`)
    if (s.message) lines.push(`  ${s.message}`)
  }
  for (const w of res.warnings || []) lines.push(`! ${w}`)
  const who = res.extra && res.extra.who
  if (who) lines.push(`${whoText(who)}${who.server ? `: ${who.server}` : ''}.`, `  ${who.how}`)
  if (res.readOnly) lines.push('This connection is read-only; the database refuses writes on it as well as DBCanvas.')
  return <pre className="h-full overflow-auto p-4 font-mono text-xs leading-relaxed">{lines.join('\n') || 'Nothing to report.'}</pre>
}

// planText is a plan as text, the way a person would paste it: a JSON or TREE plan as it is, a
// tabular one as tab-separated rows under its column names.
export function planText(set) {
  if (!set) return ''
  if (set.payload) return typeof set.payload === 'string' ? set.payload : JSON.stringify(set.payload, null, 2)
  const rows = set.rows || []
  // One cell is the plan whole: FORMAT=TREE, EXPLAIN ANALYZE, a JSON plan as text.
  if (rows.length === 1 && rows[0].length === 1) return String(rows[0][0] ?? '')
  const cols = (set.columns || []).map((c) => c.name)
  // PostgreSQL's text plan is one QUERY PLAN column, a line per row.
  if (cols.length === 1) return [cols[0], ...rows.map((r) => String(r[0] ?? ''))].join('\n')
  // A tabular EXPLAIN goes as the mysql client prints it, | bordered: the form the EXPLAIN
  // reader recognises (tab-separated, it is just text).
  const cell = (v) => (v == null ? 'NULL' : String(v).replace(/\|/g, '/'))
  return [cols, ...rows.map((r) => r.map(cell))].map((r) => `| ${r.join(' | ')} |`).join('\n')
}

// typedExplain: the statement was already an EXPLAIN (or DESCRIBE), so it went as written.
const typedExplain = (stmt) => /^\s*(EXPLAIN|DESCRIBE|DESC)\b/i.test(stmt || '')
// explainRuns: an EXPLAIN ANALYZE, in either spelling. That one executes the statement.
const explainRuns = (stmt) => /^\s*EXPLAIN\s*(\([^)]*\bANALYZE\b[^)]*\)|ANALYZE\b)/i.test(stmt || '')
// explainTitle names a plan by its statement, without the EXPLAIN it may already start with.
export const explainTitle = (stmt) => {
  const q = String(stmt || '').replace(/\s+/g, ' ').trim().replace(/^EXPLAIN\s*(\([^)]*\)\s*)?((ANALYZE|VERBOSE|FORMAT\s*=\s*\w+)\s+)*/i, '')
  return q ? `EXPLAIN ${q.length > 60 ? `${q.slice(0, 59)}…` : q}` : 'EXPLAIN'
}

// ExplainTab is the Explain view: the last plan asked for on this tab, one pane per statement.
function ExplainTab({ tab, conn, patch, onRun, say }) {
  const res = tab.explain
  if (tab.running && !res) return <div className="p-6 text-sm text-muted">Asking the database for the plan…</div>
  if (!res) {
    const can = !!tab.connectionId && (!!(tab.sql || '').trim() || (!!tab.mongo?.collection && ['find', 'aggregate'].includes(tab.mongo?.operation || 'find')))
    return (
      <div className="flex h-full flex-col items-center justify-center gap-3 p-8 text-center text-sm text-muted">
        <p>No plan yet. <b>Explain</b> asks the database how it would run the statement, without running it.</p>
        <Button size="sm" variant="primary" disabled={!can} why="Write a statement to explain first."
          onClick={() => onRun({ explain: true })}>Explain</Button>
      </div>
    )
  }
  if (res.error) return <ErrorPanel err={res.error} />
  const sets = res.sets || []
  if (!sets.length) return <div className="p-6 text-sm text-muted">The database returned no plan.</div>
  return (
    <div className="flex h-full min-h-0 flex-col overflow-auto">
      <PlanTools tab={tab} conn={conn} patch={patch} onRun={onRun} say={say} />
      {sets.map((s, i) => (
        <div key={i} className={sets.length > 1 ? 'shrink-0 border-b' : 'min-h-0 flex-1'}>
          <ExplainPane set={s} many={sets.length > 1} />
        </div>
      ))}
    </div>
  )
}

// ExplainPane draws one plan: read (the tree and what in it is worth a look, from the same reader
// as Scratchboard's EXPLAIN card) or as the database returned it. A plan the reader does not
// know is shown raw, with the reason.
function ExplainPane({ set, many }) {
  const text = useMemo(() => planText(set), [set])
  const parsed = useMemo(() => (text.trim() ? parseExplain(text) : { error: 'No plan returned.' }), [text])
  const readable = !parsed.error
  const [raw, setRaw] = useState(false)
  const [focus, setFocus] = useState(null)
  const showRaw = raw || !readable
  const stmt = String(set.statement || '')
  // Handed over in memory (lib/scratch/bus.js), never through browser storage, like everything
  // else that goes onto the board. `back` is where the board's "Back" returns to.
  const toScratch = () => sendToScratchboard({ type: 'explain', title: explainTitle(stmt), input: text, back: { hash: 'database-explorer', label: 'Back to the query' } })
  const cols = set.columns || []
  return (
    <div className={`flex min-h-0 flex-col ${many ? '' : 'h-full'}`}>
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-1.5 text-xs text-muted">
        <span className="min-w-0 flex-1">
          {many && <code className="mr-2 text-fg">{stmt.replace(/\s+/g, ' ').slice(0, 80)}</code>}
          {set.message ? <span className="text-warning">{set.message}</span> : explainRuns(stmt)
            ? <span className="text-warning">Sent as written: <b>EXPLAIN ANALYZE</b> ran the statement to measure it.</span>
            : typedExplain(stmt)
              ? <span>Sent as written. The statement itself was not run.</span>
              : <span>The plan only: the statement itself was not run.</span>}
        </span>
        <div className="inline-flex overflow-hidden rounded-md border" role="group" aria-label="How to show the plan">
          <button type="button" disabled={!readable} aria-pressed={!showRaw} onClick={() => setRaw(false)}
            title={readable ? 'The plan as a tree, with what is worth a look' : parsed.error}
            className={`px-2 py-0.5 ${!showRaw ? 'bg-surface2 font-medium text-fg' : ''} ${readable ? '' : 'opacity-50'}`}>Plan</button>
          <button type="button" aria-pressed={showRaw} onClick={() => setRaw(true)}
            className={`border-l px-2 py-0.5 ${showRaw ? 'bg-surface2 font-medium text-fg' : ''}`}>Raw</button>
        </div>
        <Button size="sm" variant="subtle" onClick={toScratch} title="Keep this plan on the Scratchboard, to compare it with another or to share it">Send to Scratchboard</Button>
      </div>
      <div className={`min-h-0 ${many ? '' : 'flex-1'} overflow-auto`}>
        {!showRaw && <div className="p-3"><PlanView res={parsed} focus={focus} onFocus={(id) => setFocus((f) => (f === id ? null : id))} /></div>}
        {showRaw && !readable && <div className="border-b px-3 py-1.5 text-xs text-muted">Shown as the database returned it: {parsed.error}.</div>}
        {showRaw && (set.payload
          ? <pre className="p-3 font-mono text-xs leading-relaxed">{prettyJson(typeof set.payload === 'string' ? set.payload : JSON.stringify(set.payload))}</pre>
          // A text plan is one column, a line per row: text, with its indentation, not a grid.
          : cols.length === 1
            ? <pre className="p-3 font-mono text-xs leading-relaxed">{(set.rows || []).map((r) => String(r[0] ?? '')).join('\n') || 'No plan returned.'}</pre>
            : <div className={many ? 'h-64' : 'h-full'}><DbxGrid columns={cols} rows={set.rows || []} name="explain" emptyLabel="No plan returned." /></div>)}
      </div>
    </div>
  )
}

function DocumentsView({ sets, raw }) {
  const docs = sets.flatMap((s) => s.documents || [])
  if (!docs.length) return <div className="p-6 text-sm text-muted">This result has no documents.</div>
  if (raw) {
    return (
      <pre className="h-full overflow-auto p-4 font-mono text-xs leading-relaxed">
        {prettyJson(`[${docs.map((d) => (typeof d === 'string' ? d : JSON.stringify(d))).join(',')}]`)}
      </pre>
    )
  }
  return (
    <div className="h-full overflow-auto p-2">
      {docs.map((d, i) => <DocumentCard key={i} index={i} doc={d} />)}
    </div>
  )
}

function DocumentCard({ index, doc }) {
  const value = useMemo(() => {
    try { return typeof doc === 'string' ? JSON.parse(doc) : doc } catch { return doc }
  }, [doc])
  return (
    <div className="mb-1.5 rounded-lg border bg-bg">
      <div className="flex items-center justify-between border-b px-2 py-1 text-[11px] text-muted">
        <span>#{index + 1}</span>
        <button onClick={() => copyText(typeof doc === 'string' ? doc : JSON.stringify(doc))} className="hover:text-fg" title="Copy this document">
          <Icon.Copy size={11} />
        </button>
      </div>
      <div className="p-2 font-mono text-xs">
        <JsonNode value={value} name={null} depth={0} defaultOpen />
      </div>
    </div>
  )
}

// ------------------------------------------------------------------ object views

function Overview({ tab, conn, detail, error }) {
  if (error) return <ErrorPanel err={error} />
  if (!detail) return <div className="p-6 text-sm text-muted">Reading the object…</div>
  const ref = tab.object.ref
  return (
    <div className="h-full overflow-auto p-4">
      <div className="mb-4 flex flex-wrap items-center gap-2">
        <Icon.Table size={18} className="text-primary" />
        <h2 className="text-base font-semibold">{ref.name}</h2>
        <Badge tone="muted">{ref.kind}</Badge>
        {conn && <span className="text-xs text-muted">{ref.database}{ref.schema ? `.${ref.schema}` : ''} · {conn.label}</span>}
      </div>
      <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Stat label="Rows (estimate)" value={detail.rowEstimate != null ? `~${fmtNumber(Number(detail.rowEstimate))}` : '—'}
          help="An estimate from the server's own statistics. Counting every row to draw a panel is what this feature deliberately does not do." />
        <Stat label="Size" value={detail.bytes != null ? fmtBytes(detail.bytes) : '—'} />
        <Stat label="Columns" value={detail.columns ? detail.columns.length : 0} />
        <Stat label="Primary key" value={detail.primaryKey && detail.primaryKey.length ? detail.primaryKey.join(', ') : 'none'} />
      </div>
      {detail.props && detail.props.length > 0 && (
        <div className="mt-4 rounded-lg border">
          {detail.props.map((p) => (
            <div key={p.label} className="flex items-start justify-between gap-4 border-b px-3 py-1.5 text-sm last:border-b-0">
              <span className="text-muted">{p.label}</span>
              <span className="text-right font-mono text-xs">{p.value}</span>
            </div>
          ))}
        </div>
      )}
      {detail.foreignKeys && detail.foreignKeys.length > 0 && (
        <Section title="Foreign keys">
          {detail.foreignKeys.map((f) => (
            <div key={f.name} className="border-b px-3 py-1.5 text-xs last:border-b-0">
              <span className="font-medium">{f.name}</span>
              <span className="text-muted"> ({f.columns.join(', ')}) → {f.refSchema ? `${f.refSchema}.` : ''}{f.refTable} ({f.refColumns.join(', ')})</span>
              {(f.onUpdate || f.onDelete) && <span className="text-muted"> · ON UPDATE {f.onUpdate || 'NO ACTION'} / ON DELETE {f.onDelete || 'NO ACTION'}</span>}
            </div>
          ))}
        </Section>
      )}
      {detail.constraints && detail.constraints.length > 0 && (
        <Section title="Constraints">
          {detail.constraints.map((c) => (
            <div key={c.name} className="border-b px-3 py-1.5 text-xs last:border-b-0">
              <span className="font-medium">{c.name}</span> <Badge tone="muted">{c.type}</Badge>
              <div className="font-mono text-[11px] text-muted">{c.definition}</div>
            </div>
          ))}
        </Section>
      )}
      {detail.triggers && detail.triggers.length > 0 && (
        <Section title="Triggers">
          {detail.triggers.map((t) => (
            <div key={t.id} className="border-b px-3 py-1.5 text-xs last:border-b-0">
              <span className="font-medium">{t.name}</span>
              <div className="font-mono text-[11px] text-muted">{t.detail}</div>
            </div>
          ))}
        </Section>
      )}
      {!detail.editable && detail.editReason && (
        <p className="mt-4 rounded-lg border border-warning/40 bg-warning/5 p-2 text-xs text-warning">
          <b>Rows cannot be edited here.</b> {detail.editReason}
        </p>
      )}
    </div>
  )
}

function Section({ title, children }) {
  return (
    <div className="mt-4">
      <h3 className="mb-1 text-xs font-semibold uppercase tracking-wide text-muted">{title}</h3>
      <div className="rounded-lg border">{children}</div>
    </div>
  )
}

function Stat({ label, value, help }) {
  return (
    <div className="rounded-lg border bg-bg p-3">
      <div className="flex items-center gap-1 text-[11px] uppercase tracking-wide text-muted">
        {label}{help && <Help text={help} />}
      </div>
      <div className="mt-0.5 truncate text-lg font-semibold tabular-nums">{value}</div>
    </div>
  )
}

function ColumnsView({ detail }) {
  if (!detail || !detail.columns) return <div className="p-6 text-sm text-muted">No column information.</div>
  const columns = [
    { name: '#', semanticType: 'integer' }, { name: 'name', semanticType: 'string' },
    { name: 'type', semanticType: 'string' }, { name: 'nullable', semanticType: 'boolean' },
    { name: 'key', semanticType: 'string' }, { name: 'default', semanticType: 'string' },
    { name: 'extra', semanticType: 'string' }, { name: 'comment', semanticType: 'string' },
  ]
  const rows = detail.columns.map((c, i) => [i + 1, c.name, c.type, c.nullable, c.key || '', c.default || '', c.extra || '', c.comment || ''])
  return <DbxGrid columns={columns} rows={rows} name="columns" />
}

function IndexesView({ detail }) {
  if (!detail || !detail.indexes || !detail.indexes.length) return <div className="p-6 text-sm text-muted">No indexes.</div>
  const columns = [
    { name: 'name', semanticType: 'string' }, { name: 'columns', semanticType: 'string' },
    { name: 'unique', semanticType: 'boolean' }, { name: 'primary', semanticType: 'boolean' },
    { name: 'type', semanticType: 'string' }, { name: 'size', semanticType: 'string' },
    { name: 'partial', semanticType: 'string' },
  ]
  const rows = detail.indexes.map((x) => [x.name, (x.columns || []).join(', '), x.unique, x.primary, x.type || '', x.size != null ? fmtBytes(x.size) : '', x.partial || ''])
  return <DbxGrid columns={columns} rows={rows} name="indexes" />
}

function DDLView({ detail }) {
  const [copied, setCopied] = useState(false)
  if (!detail || !detail.ddl) return <div className="p-6 text-sm text-muted">This database does not expose a definition for this object.</div>
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex items-center gap-2 border-b px-3 py-1.5 text-xs text-muted">
        <span>The object&apos;s definition.</span>
        <div className="flex-1" />
        <button
          onClick={async () => { setCopied(await copyText(detail.ddl)); setTimeout(() => setCopied(false), 1500) }}
          className="rounded border px-2 py-0.5 hover:bg-surface2"
        >
          <Icon.Copy size={11} className="inline" /> {copied ? 'Copied' : 'Copy'}
        </button>
      </div>
      <pre className="min-h-0 flex-1 overflow-auto p-3 font-mono text-xs leading-relaxed">{highlightSQL(detail.ddl)}</pre>
    </div>
  )
}

// highlightSQL is a deliberately small tokeniser: keywords, strings, numbers and
// comments. Enough to make a CREATE TABLE readable, and small enough that a weird
// dialect cannot make it render nonsense.
const SQL_KEYWORDS = /\b(CREATE|TABLE|VIEW|MATERIALIZED|INDEX|UNIQUE|PRIMARY|FOREIGN|KEY|REFERENCES|NOT|NULL|DEFAULT|CONSTRAINT|CHECK|ENGINE|CHARSET|COLLATE|AUTO_INCREMENT|GENERATED|ALWAYS|AS|STORED|SELECT|FROM|WHERE|ORDER|BY|GROUP|PARTITION|SETTINGS|ON|UPDATE|DELETE|CASCADE|RESTRICT|ACTION|WITH|AND|OR|IN|IS)\b/gi
function highlightSQL(sql) {
  const out = []
  let i = 0
  const text = String(sql)
  const push = (s, cls) => out.push(cls ? <span key={out.length} className={cls}>{s}</span> : s)
  const re = /(--[^\n]*|\/\*[\s\S]*?\*\/)|('(?:[^']|'')*')|(`[^`]*`|"[^"]*")|(\b\d+(?:\.\d+)?\b)/g
  let m = re.exec(text)
  while (m) {
    if (m.index > i) pushKeywords(text.slice(i, m.index), push)
    if (m[1]) push(m[1], 'text-muted italic')
    else if (m[2]) push(m[2], 'text-success')
    else if (m[3]) push(m[3], 'text-fg')
    else push(m[4], 'text-accent')
    i = m.index + m[0].length
    m = re.exec(text)
  }
  if (i < text.length) pushKeywords(text.slice(i), push)
  return out
}
function pushKeywords(chunk, push) {
  let last = 0
  let m = SQL_KEYWORDS.exec(chunk)
  while (m) {
    if (m.index > last) push(chunk.slice(last, m.index))
    push(m[0], 'font-semibold text-primary')
    last = m.index + m[0].length
    m = SQL_KEYWORDS.exec(chunk)
  }
  SQL_KEYWORDS.lastIndex = 0
  if (last < chunk.length) push(chunk.slice(last))
}

// ------------------------------------------------------------------ row editing

// RowEditor is the insert/edit/delete dialog. Nothing it does happens without the
// statement being shown first: the server builds the mutation and hands back exactly
// what it would run, and only a second, explicit click executes it.
//
// With state.stage the row joins the tab's staged changes instead (components/dbx/ResultSet.jsx),
// where it is shown as a statement with the others before anything is written.
function RowEditor({ state, onClose, onDone }) {
  const { mode, tab, conn, detail, row, columns, stage } = state
  const cols = (detail && detail.columns) || []
  const [values, setValues] = useState(() => {
    const v = {}
    if (mode === 'update' && row && columns) {
      columns.forEach((c, i) => { v[c.name] = clientText(row[i], c, conn.engine) ?? '' })
    }
    return v
  })
  const [nulls, setNulls] = useState(() => {
    const n = {}
    if (mode === 'update' && row && columns) columns.forEach((c, i) => { n[c.name] = isNull(row[i]) })
    return n
  })
  const [preview, setPreview] = useState('')
  const [err, setErr] = useState(null)
  const [busy, setBusy] = useState(false)

  const identity = useMemo(() => {
    const out = {}
    if (!row || !columns) return out
    const keys = (detail && detail.primaryKey && detail.primaryKey.length)
      ? detail.primaryKey
      : ((detail && detail.indexes) || []).filter((x) => x.unique).flatMap((x) => x.columns).slice(0, 4)
    for (const k of keys) {
      const i = columns.findIndex((c) => c.name === k)
      if (i >= 0) out[k] = isNull(row[i]) ? null : coerce(row[i])
    }
    return out
  }, [row, columns, detail])

  const touched = (c) => values[c.name] !== undefined || nulls[c.name]
  const add = () => {
    stage(Object.fromEntries(cols.filter(touched).map((c) => [c.name, nulls[c.name] ? null : values[c.name]])))
    onClose()
  }

  const payload = (wantPreview) => ({
    connectionId: conn.id, database: tab.database, schema: tab.schema,
    allowWrites: !!(tab.armed && conn.unlockable),
    object: tab.object ? tab.object.ref.name : '',
    op: mode === 'delete' ? 'delete' : mode,
    values: mode === 'delete' ? undefined : Object.fromEntries(
      cols.filter((c) => values[c.name] !== undefined || nulls[c.name])
        .map((c) => [c.name, nulls[c.name] ? null : coerce(values[c.name])]),
    ),
    identity,
    preview: wantPreview,
    confirm: !wantPreview,
  })

  const doPreview = async () => {
    setBusy(true); setErr(null)
    try {
      const r = await dbxApi.mutate(payload(true))
      if (r.error) setErr(r.error); else setPreview(r.preview)
    } catch (e) { setErr({ message: e.message, display: e.message }) } finally { setBusy(false) }
  }
  useEffect(() => { if (!stage) doPreview() }, []) // eslint-disable-line react-hooks/exhaustive-deps

  const apply = async () => {
    setBusy(true); setErr(null)
    try {
      const r = await dbxApi.mutate(payload(false))
      if (r.error) { setErr(r.error); return }
      onDone(`${fmtNumber(r.affectedRows)} ${r.affectedRows === 1 ? 'row' : 'rows'} ${mode === 'delete' ? 'deleted' : mode === 'insert' ? 'inserted' : 'updated'}.`)
    } catch (e) { setErr({ message: e.message, display: e.message }) } finally { setBusy(false) }
  }

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div className="flex max-h-[85vh] w-full max-w-2xl flex-col rounded-xl border bg-surface shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <div className="flex items-center justify-between border-b px-4 py-2.5">
          <h3 className="text-sm font-semibold">
            {mode === 'insert' ? 'Insert row' : mode === 'update' ? 'Edit row' : 'Delete row'}
            <span className="ml-2 font-normal text-muted">{tab.object ? tab.object.ref.name : ''}</span>
          </h3>
          <Button aria-label="Close" size="sm" variant="ghost" onClick={onClose}><Icon.Close size={14} /></Button>
        </div>
        <div className="min-h-0 flex-1 overflow-auto p-4">
          {mode !== 'delete' && (
            <div className="space-y-2">
              {cols.map((c) => (
                <div key={c.name} className="flex items-center gap-2">
                  <span className="w-40 shrink-0 truncate text-xs" title={`${c.name} ${c.type}`}>
                    {c.name}<span className="ml-1 text-muted">{c.type}</span>
                  </span>
                  <input aria-label={`Value of ${c.name}`}
                    value={nulls[c.name] ? '' : (values[c.name] ?? '')}
                    disabled={nulls[c.name]}
                    onChange={(e) => { setValues((v) => ({ ...v, [c.name]: e.target.value })); setPreview('') }}
                    className={`${inputCls} py-1 font-mono text-xs disabled:opacity-40`}
                    placeholder={c.default || ''}
                  />
                  <label className="flex shrink-0 items-center gap-1 text-[11px] text-muted" title="Write SQL NULL, which is not the same as an empty string.">
                    <input type="checkbox" checked={!!nulls[c.name]} disabled={!c.nullable}
                      onChange={(e) => { setNulls((n) => ({ ...n, [c.name]: e.target.checked })); setPreview('') }} />
                    NULL
                  </label>
                </div>
              ))}
            </div>
          )}
          {stage && <p className="mt-4 text-xs text-muted">{mode === 'insert' ? 'A column left empty takes its default. ' : ''}The row joins the staged changes. Nothing is written until you review and apply them.</p>}
          {!stage && <div className="mt-4">
            <div className="mb-1 flex items-center gap-2 text-xs font-medium text-muted">
              Statement to run
              <button onClick={doPreview} disabled={busy} className="rounded border px-1.5 py-0.5 text-[10px] hover:bg-surface2">Refresh</button>
            </div>
            <pre className="max-h-40 overflow-auto rounded-md border bg-bg p-2 font-mono text-xs">{preview || (busy ? 'Building…' : '—')}</pre>
            <p className="mt-1 text-[11px] text-muted">
              Values are bound as parameters; the statement above shows them inline only so it can be read.
            </p>
          </div>}
          {err && (
            <div className="mt-3 rounded-lg border border-danger/40 bg-danger/5 p-2 text-xs text-danger">
              {err.display || err.message}
              {err.hint && <div className="mt-1 text-muted">{err.hint}</div>}
            </div>
          )}
        </div>
        <div className="flex items-center justify-end gap-2 border-t px-4 py-2.5">
          <Button size="sm" variant="subtle" onClick={onClose}>Cancel</Button>
          {stage ? (
            <Button size="sm" onClick={add} disabled={!cols.some(touched)} why="Fill in at least one column.">Stage {mode === 'insert' ? 'the new row' : 'the changes'}</Button>
          ) : mode === 'delete' ? (
            <ConfirmButton size="sm" variant="danger" onConfirm={apply} confirmLabel="Really delete?">Delete row</ConfirmButton>
          ) : (
            <Button size="sm" variant="primary" onClick={apply} disabled={busy || !preview}>
              {mode === 'insert' ? 'Insert' : 'Save changes'}
            </Button>
          )}
        </div>
      </div>
    </div>
  )
}

// coerce turns a text field back into the JSON value the server binds. A blank is an
// empty string, not NULL — NULL is the checkbox, which is the only way the two can
// stay distinguishable in a text input.
function coerce(v) {
  if (v === null || v === undefined) return null
  if (typeof v === 'object') return v
  const s = String(v)
  if (s.trim() === '') return ''
  if (/^-?\d+$/.test(s.trim())) return Number(s)
  if (/^-?\d*\.\d+$/.test(s.trim())) return Number(s)
  if (s === 'true') return true
  if (s === 'false') return false
  return s
}

// ------------------------------------------------------------------ side panels

function SavedPanel({ items, onOpen, onDelete }) {
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="border-b px-2 py-1.5 text-xs font-medium">Saved queries</div>
      <div className="min-h-0 flex-1 overflow-auto">
        {!items.length && <p className="p-4 text-xs text-muted">Nothing saved. Press <b>Save</b> above an editor to keep a query.</p>}
        {items.map((q) => (
          <div key={q.id} className="group border-b px-2 py-1.5 text-xs hover:bg-surface2/60">
            <div className="flex items-center gap-2">
              <button onClick={() => onOpen(q)} className="min-w-0 flex-1 truncate text-left font-medium hover:underline">{q.name}</button>
              <EngineChip engine={q.engine}>{ENGINE_LABEL[q.engine] || q.engine}</EngineChip>
              <button aria-label={`Delete the saved query ${q.name}`} onClick={() => onDelete(q.id)} className="opacity-0 hover:text-danger group-hover:opacity-100"><Icon.Trash size={11} /></button>
            </div>
            {q.description && <p className="mt-0.5 text-[11px] text-muted">{q.description}</p>}
            <div className="mt-0.5 line-clamp-2 break-words font-mono text-[11px] text-muted">{q.statement}</div>
          </div>
        ))}
      </div>
    </div>
  )
}

export {
  ConnectionTree, DatabasePicker, SavedPanel, Overview, ColumnsView,
  IndexesView, DDLView, ErrorPanel, MessagesView, DocumentsView, JsonNode, RowEditor,
  ResultBody, SqlEditor, MongoEditor, ValkeyEditor, TabStrip, highlightSQL, coerce, ReadOnlyBanner,
  connKind,
}
