// CoreViews.jsx — one open core as tabs (spec section 9): Overview, Waits, Sessions, Locks,
// Engine, Cluster (when a Galera reader applies), Server, Stack, By hand. Everything but the
// Stack renders from the readers' API; the Stack is today's gdb session, passed in as it is.

import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { pageTabs, pageTab } from '../ui.jsx'
import { usePolling } from '../../lib/usePolling.jsx'
import {
  mergeReaders, normEnvelope, viewsFor, readersOfView, groupByEngine, busyReaders, coreNow, VIEWS, CLUSTER_ORDER, clusterSummary,
} from '../../lib/coreModel.js'
import { Overview } from './Overview.jsx'
import { WaitTree } from './Waits.jsx'
import { ReaderBlock } from './Sections.jsx'
import { ByHandView } from './ByHand.jsx'
import { SessionsPage, LockQueues, plainEnvs } from './SessionsLocks.jsx'
import { CompareFlow, MembersFlow } from './Compare.jsx'
import { Button } from '../ui.jsx'
import { SendToCase, coreCaseChoices } from './SendToCase.jsx'

// useCoreData: the registry, this core's readers (polled while any is queued or running), the
// envelopes of the readers a tab shows, the wait graph and the verdict (re-read each time
// another reader finishes, since both are built from what has run).
export function useCoreData(api, coreId) {
  const [registry, setRegistry] = useState(null)
  const [states, setStates] = useState(null)
  const [readersErr, setReadersErr] = useState('')
  const [envs, setEnvs] = useState({}) // rid -> { at, env } | { at, error }
  const [waits, setWaits] = useState(null)
  const [verdict, setVerdict] = useState(null)
  const [verdictErr, setVerdictErr] = useState('')
  const asked = useRef(new Map()) // rid -> at fetched

  useEffect(() => {
    let live = true
    // for the open core (re-test N-8: By hand showed mongodb-thin/BUILD_ID without it)
    api.registry(coreId).then((r) => { if (live) setRegistry(r || { readers: [] }) }).catch(() => { if (live) setRegistry({ readers: [] }) })
    return () => { live = false }
  }, [api, coreId])

  const loadReaders = useCallback(() => {
    if (!coreId) return Promise.resolve()
    return api.readers(coreId)
      .then((r) => { setStates(r || { readers: [] }); setReadersErr('') })
      .catch((e) => setReadersErr(e.status === 404 ? 'No reader has run on this core yet.' : `The readers' states could not be read: ${e.message}`))
  }, [api, coreId])

  useEffect(() => {
    setStates(null); setEnvs({}); setWaits(null); setVerdict(null); setVerdictErr(''); setReadersErr('')
    asked.current = new Map()
    loadReaders()
  }, [loadReaders])

  const readers = useMemo(() => mergeReaders(registry, states), [registry, states])
  const busy = busyReaders(readers)
  usePolling(loadReaders, 1500, { enabled: !!coreId && busy })

  // The graph and the verdict follow the count of finished readers.
  const doneKey = readers.filter((r) => r.state === 'done').map((r) => `${r.id}@${r.at || ''}`).join(',')
  useEffect(() => {
    if (!coreId) return undefined
    let live = true
    api.waits(coreId).then((w) => { if (live) setWaits(w || { nodes: [], edges: [], roots: [] }) }).catch(() => { if (live) setWaits({ nodes: [], edges: [], roots: [] }) })
    api.verdict(coreId).then((v) => { if (live) { setVerdict(v || null); setVerdictErr('') } })
      .catch((e) => { if (live) { setVerdict(null); setVerdictErr(e.status === 404 ? '' : e.message) } })
    return () => { live = false }
  }, [api, coreId, doneKey])

  // ensure(rids): fetch the envelopes of these readers when they are done and not fetched at
  // this result's time yet.
  const ensure = useCallback((list) => {
    for (const r of list) {
      // a reader that failed or is off still stored what it read before it stopped (P: the Locks
      // tab hid postgres.locks' PGPROC table): its envelope is shown too
      if (r.state !== 'done' && r.state !== 'failed' && r.state !== 'off') continue
      const at = r.at || 'x'
      if (asked.current.get(r.id) === at) continue
      asked.current.set(r.id, at)
      api.envelope(coreId, r.id)
        .then((raw) => setEnvs((p) => ({ ...p, [r.id]: { at, env: normEnvelope(raw) } })))
        .catch((e) => setEnvs((p) => ({ ...p, [r.id]: r.state !== 'done' && e.status === 404 ? { at } : { at, error: e.status === 404 ? 'no result is stored for this reader yet: run it again' : e.message } })))
    }
  }, [api, coreId])

  const run = useCallback((rid) => api.run(coreId, rid).then(loadReaders).catch((e) => setReadersErr(e.message)), [api, coreId, loadReaders])
  const readAll = useCallback(() => api.runSet(coreId, 'all').then(loadReaders).catch((e) => setReadersErr(e.message)), [api, coreId, loadReaders])

  return { registry, readers, readersErr, envs, ensure, waits, verdict, verdictErr, run, readAll, reload: loadReaders }
}

// CoreTabs: the page's section tabs (ui.jsx pageTabs), arrow keys between them.
export function CoreTabs({ views, view, onView, counts = {} }) {
  const onKey = (e, i) => {
    if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft' && e.key !== 'Home' && e.key !== 'End') return
    e.preventDefault()
    const n = e.key === 'Home' ? 0 : e.key === 'End' ? views.length - 1 : (i + (e.key === 'ArrowRight' ? 1 : views.length - 1)) % views.length
    onView(views[n].id)
    e.currentTarget.parentElement.querySelectorAll('[role="tab"]')[n]?.focus()
  }
  return (
    <div role="tablist" aria-label="Views of this core" className={pageTabs}>
      {views.map((v, i) => (
        <button key={v.id} type="button" role="tab" id={`core-tab-${v.id}`} aria-selected={view === v.id} aria-controls="core-tabpanel"
          tabIndex={view === v.id ? 0 : -1} onClick={() => onView(v.id)} onKeyDown={(e) => onKey(e, i)} className={pageTab(view === v.id)}>
          {v.label}{counts[v.id] ? <span className="text-[11px] font-normal text-muted"> · {counts[v.id]}</span> : null}
        </button>
      ))}
    </div>
  )
}

// linkTarget: an item's link as the place to go to, or null when it names no reader or root (an
// old link, or the verdict's: the view alone). section is a number, or null for the whole reader.
export function linkTarget(l) {
  if (!l || (!l.reader && !l.root)) return null
  const section = Number.isInteger(l.section) && l.section >= 0 ? l.section : null
  return { reader: l.reader || '', section: l.root ? null : section, root: l.root || '', n: l.n ?? 0 }
}

// ReaderTab: the readers of one view, grouped by engine where there is more than one (Engine:
// InnoDB, PostgreSQL, MongoDB, Valkey).
function ReaderTab({ view, data, ctx, focusRid, target, onReached, empty, before }) {
  const list = useMemo(() => {
    const l = readersOfView(data.readers, view)
    if (view !== 'cluster') return l
    const at = (r) => { const i = CLUSTER_ORDER.indexOf(r.id); return i < 0 ? CLUSTER_ORDER.length : i }
    return [...l].sort((a, b) => at(a) - at(b))
  }, [data.readers, view])
  useEffect(() => { data.ensure(list) }, [list, data.ensure]) // eslint-disable-line react-hooks/exhaustive-deps
  const groups = groupByEngine(list)
  return (
    <div className="space-y-3">
      {before}
      {list.length === 0 && empty && <p className="rounded-xl border bg-surface px-4 py-3 text-xs text-muted">{empty}</p>}
      {groups.map((g) => (
        <div key={g.engine} className="space-y-3">
          {groups.length > 1 && <h2 className="pt-1 text-xs font-semibold uppercase tracking-wide text-muted">{g.label}</h2>}
          {g.readers.map((r) => (
            <ReaderBlock key={r.id} reader={r} env={data.envs[r.id]?.env} error={data.envs[r.id]?.error}
              ctx={ctx} onRun={data.run} focus={focusRid === r.id}
              target={target?.reader === r.id && !target.root ? target : null} onReached={onReached} />
          ))}
        </div>
      ))}
    </div>
  )
}

// ClusterSummary: the cluster's state in one line and this node's view of each peer (spec 9.5).
const PEER_TONE = { danger: 'border-danger/40 bg-danger/10', warning: 'border-warning/40 bg-warning/10', success: 'border-success/30', info: 'border-primary/30 bg-primary/5' }
export function ClusterSummary({ envs, onEvidence }) {
  const plain = Object.fromEntries(Object.entries(envs || {}).map(([k, v]) => [k, v?.env]))
  const { line, peers } = clusterSummary(plain)
  if (!line && !peers.length) return null
  return (
    <section aria-label="The cluster, as this node saw it" className="ui-card space-y-3 rounded-xl border bg-surface p-4">
      {line && (
        <p className="text-sm text-fg">
          <button type="button" onClick={() => onEvidence?.('galera.view')} className="text-left underline decoration-dotted hover:text-primary">{line}</button>
        </p>
      )}
      {peers.length > 0 && (
        <ul className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3" aria-label="Peers">
          {peers.map((p) => (
            <li key={`${p.peer}-${p.address}`} className={`rounded-lg border px-3 py-2 text-xs ${PEER_TONE[p.tone] || ''}`}>
              <div className="font-semibold text-fg">{p.peer}{p.self ? ' (this node)' : ''}</div>
              {p.address && <div className="font-mono text-[11px] text-muted">{p.address}</div>}
              {!p.self && <div className="text-muted">link: <span className="text-fg">{p.link || '–'}</span>{p.last_heard ? <> · heard {p.last_heard}</> : null}</div>}
              {p.flags && <div className="text-muted">{p.flags}</div>}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

// SessionsLocksData: the session page and the lock queues need both tabs' readers (a session's
// locks; a queue's holders by name): it fetches them, then draws one of the two.
function SessionsLocksData({ data, kind, now, ...props }) {
  const list = useMemo(() => [...readersOfView(data.readers, 'sessions'), ...readersOfView(data.readers, 'locks')], [data.readers])
  useEffect(() => { data.ensure(list) }, [list, data.ensure]) // eslint-disable-line react-hooks/exhaustive-deps
  const envs = useMemo(() => plainEnvs(data.envs), [data.envs])
  const graph = data.waits
  if (kind === 'sessions') return <SessionsPage envs={envs} graph={graph} verdict={data.verdict} now={now} {...props} />
  const galera = data.readers.some((r) => r.engine === 'galera' && r.applies)
  const engine = data.readers.some((r) => r.engine === 'valkey' && r.applies) ? 'valkey' : galera ? 'galera' : ''
  return <LockQueues envs={envs} graph={graph} now={now} engine={engine} {...props} />
}

const EMPTY = {
  sessions: 'No sessions reader applies to this core, or none has run: the Overview’s Readers list runs them.',
  locks: 'No lock reader has run on this core.',
  engine: 'No engine reader has run on this core (InnoDB; PostgreSQL WAL and workers; MongoDB WiredTiger; Valkey persistence).',
  cluster: 'No cluster reader has run on this core.',
  server: 'No server reader has run on this core (status, settings, plugins, memory, digests, the error log).',
}

// CoreWorkspace: the tabs and what is under them.
//   ctx: { api, binary, coreName, threads, onThread(lwp) }  stack: the Stack tab's content
//   server: today's one-pass server state, kept under the Server tab
//   onOpenCore(id): open another core (the Compare view's "Open the earlier core")
//   focus: { reader, section, root, n } — the place an investigation's item links to (its
//     caseLink): the view that shows it is opened, then the reader block, the one section or the
//     wait root is scrolled to and lit. n is new on each click, so the same link works twice.
//     Taken once (onFocusTaken), and only for this core.
export function CoreWorkspace({ opens, api, coreId, view, onView, ctx, stack, server, head, onOpenCore, focus, onFocusTaken }) {
  const data = useCoreData(api, coreId)
  const [comparing, setComparing] = useState(false)
  const engine = data.readers.find((r) => r.engine && r.engine !== 'any' && r.applies !== false)?.engine
  const views = viewsFor(data.readers)
  const [focusRid, setFocusRid] = useState('')
  const [selected, setSelected] = useState(null)
  const [handRid, setHandRid] = useState('')
  const [lockFocus, setLockFocus] = useState('') // the Locks tab's queue to show (from a session's Holds/Wants)

  useEffect(() => { if (!views.some((v) => v.id === view)) onView('overview') }, [views.length]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { if (!focusRid) return undefined; const t = setTimeout(() => setFocusRid(''), 2500); return () => clearTimeout(t) }, [focusRid])

  // An investigation's link: held until its place is on screen (the readers and the envelope load
  // after the page opens), then lit for a few seconds. Picking a tab by hand drops it.
  const [target, setTarget] = useState(null)
  useEffect(() => {
    if (!focus) return
    const t = focus.core && focus.core !== coreId ? null : linkTarget(focus)
    if (t) setTarget(t)
    onFocusTaken?.()
  }, [focus?.n, coreId]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!target || target.viewed) return
    if (target.root) { onView('waits'); setTarget((t) => t && { ...t, viewed: true }); return }
    if (!data.registry || !data.readers.length) return // wait for the list: it says the reader's tab
    const r = data.readers.find((x) => x.id === target.reader)
    if (r) {
      const v = tabs.has(r.view) && r.view !== 'stack' && r.view !== 'byhand' ? r.view : 'overview'
      onView(v === 'cluster' && !views.some((x) => x.id === 'cluster') ? 'overview' : v)
    }
    setTarget((t) => t && { ...t, viewed: true, missing: !r })
  }, [target, data.registry, data.readers]) // eslint-disable-line react-hooks/exhaustive-deps
  const reached = useCallback(() => setTarget((t) => (t && !t.reached ? { ...t, reached: true } : t)), [])
  useEffect(() => {
    if (!target?.reached) return undefined
    const t = setTimeout(() => setTarget(null), 4000)
    return () => clearTimeout(t)
  }, [target?.reached, target?.n])
  const pickView = (v) => { setTarget(null); onView(v) }

  const tabs = new Set(VIEWS.map((v) => v.id))
  const goEvidence = useCallback((rid) => {
    if (rid === 'waits') { onView('waits'); return }
    const r = data.readers.find((x) => x.id === rid)
    const v = r && tabs.has(r.view) && r.view !== 'stack' ? r.view : 'overview'
    onView(v === 'cluster' && !views.some((x) => x.id === 'cluster') ? 'overview' : v)
    setFocusRid(rid)
  }, [data.readers, views]) // eslint-disable-line react-hooks/exhaustive-deps

  const openRef = useCallback((ref) => {
    if (ref.kind === 'session') { setSelected(ref.id); onView('sessions'); return }
    if (ref.lwp) ctx.onThread?.(ref.lwp)
  }, [ctx]) // eslint-disable-line react-hooks/exhaustive-deps

  // The Query Runner run's sessions, by connection id, with their card's label (coreqrlink.go).
  const runConns = useMemo(() => {
    const m = {}
    for (const c of data.verdict?.takenBy?.cards || []) for (const id of c.conns || []) m[String(id)] = c.label || c.id
    return m
  }, [data.verdict])
  // coreApi and coreId: a reader's Reveal and "Send to an investigation" (SendToCase.jsx)
  const fullCtx = { ...ctx, selected, runConns, coreApi: api, coreId }
  const rootAction = api.toCase ? (r) => <SendToCase api={api} coreId={coreId} what={{ roots: [r.id] }} label="Send to an investigation" variant="ghost" /> : undefined
  const sessions = data.readers.find((r) => r.view === 'sessions' && r.state === 'done' && /\d+ sessions?/.test(r.summary || ''))
  const counts = { sessions: sessions ? (/(\d+) sessions?/.exec(sessions.summary) || [])[1] : '' }
  const now = coreNow(data.verdict?.time)

  return (
    <div className="space-y-3">
      {head}
      {comparing === 'members' && api.compareMembers ? (
        <MembersFlow api={api} coreId={coreId} engine={engine} onBack={() => setComparing(false)}
          onOpen={onOpenCore ? (id) => { setComparing(false); if (id !== coreId) onOpenCore(id) } : undefined} />
      ) : comparing && api.compare ? (
        <CompareFlow api={api} coreId={coreId} engine={engine} onBack={() => setComparing(false)}
          onOpen={onOpenCore ? (id) => { setComparing(false); if (id !== coreId) onOpenCore(id) } : undefined} />
      ) : (
        <>
        {(api.compare || api.toCase) && (
          <div className="flex justify-end gap-2">
            {api.compare && <Button size="sm" variant="outline" onClick={() => setComparing('core')}>Compare with another core</Button>}
            <SendToCase api={api} coreId={coreId} variant="primary"
              choices={coreCaseChoices({ verdict: data.verdict, waits: data.waits, readers: data.readers })} />
          </div>
        )}
        <CoreTabs views={views} view={view} onView={pickView} counts={counts} />
        {target?.missing && (
          <p role="status" className="rounded-lg border bg-surface px-3 py-2 text-xs text-muted">
            The investigation's item came from the reader <span className="font-mono text-fg">{target.reader}</span>, which does not apply to this core here: shown is the view it was sent from.
          </p>
        )}
        <div id="core-tabpanel" role="tabpanel" aria-labelledby={`core-tab-${view}`} className="min-w-0">
          {view === 'overview' && (
            <Overview verdict={data.verdict} verdictErr={data.verdictErr} waits={data.waits} readers={data.readers} readersErr={data.readersErr}
              onEvidence={goEvidence} onRun={data.run} onReadAll={data.readAll} onOpen={openRef} onWaits={() => onView('waits')}
              onByHand={(rid) => { setHandRid(rid); onView('byhand') }}
              extra={<ReaderTab view="overview" data={data} ctx={fullCtx} focusRid={focusRid} target={target} onReached={reached} empty="" />} />
          )}
          {view === 'waits' && (
            <ReaderTab view="waits" data={data} ctx={fullCtx} focusRid={focusRid} target={target} onReached={reached} empty=""
              before={(
                <section aria-label="Who waits on whom" className="ui-card rounded-xl border bg-surface p-4">
                  <WaitTree graph={data.waits} now={now} onOpen={openRef} onEvidence={goEvidence} rootAction={rootAction}
                    focusRoot={target?.root || ''} onReached={reached} />
                </section>
              )} />
          )}
          {view === 'sessions' && (
            <ReaderTab view="sessions" data={data} ctx={fullCtx} focusRid={focusRid} target={target} onReached={reached} empty={EMPTY.sessions}
              before={<SessionsLocksData opens={opens} data={data} kind="sessions" now={now} selected={selected}
                onSelect={(ref, id) => setSelected(ref.startsWith('session:') ? String(id) : ref)}
                onQueue={(k) => { setLockFocus(k); onView('locks') }} onThread={ctx.onThread} />} />
          )}
          {view === 'locks' && (
            <ReaderTab view="locks" data={data} ctx={fullCtx} focusRid={focusRid} target={target} onReached={reached} empty=""
              before={<SessionsLocksData opens={opens} data={data} kind="locks" now={now} focusKey={lockFocus}
                onSession={(ref) => { setSelected(ref.startsWith('session:') ? ref.slice(8) : ref); onView('sessions') }} />} />
          )}
          {view === 'engine' && (
            <ReaderTab view="engine" data={data} ctx={fullCtx} focusRid={focusRid} target={target} onReached={reached} empty={EMPTY.engine} />
          )}
          {view === 'cluster' && (
            <ReaderTab view="cluster" data={data} ctx={fullCtx} focusRid={focusRid} target={target} onReached={reached} empty={EMPTY.cluster}
              before={(
              <>
                {api.compareMembers && (
                  <div className="flex justify-end">
                    <Button size="sm" variant="outline" onClick={() => setComparing('members')}>Compare members…</Button>
                  </div>
                )}
                <ClusterSummary envs={data.envs} onEvidence={goEvidence} />
              </>
            )} />
          )}
          {view === 'server' && (
            <ReaderTab view="server" data={data} ctx={fullCtx} focusRid={focusRid} target={target} onReached={reached} empty={EMPTY.server}
              before={server} />
          )}
          {view === 'stack' && stack}
          {view === 'byhand' && (
            <ByHandView registry={data.registry} api={api} reader={handRid} binary={ctx.binary} core={ctx.coreName}
              engine={data.readers.find((r) => r.engine !== 'any')?.engine} />
          )}
        </div>
        </>
      )}
    </div>
  )
}
