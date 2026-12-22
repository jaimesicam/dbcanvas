import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Button } from '../ui.jsx'
import { errText, membersApi } from './members/lib.js'
import { RunView } from './members/RunView.jsx'
import { ActivityPane } from './ActivityPane.jsx'
import { CountsCompare, DataCompare, KeysView, Msg, SchemaCompare, SideView, StateView } from './members/CompareViews.jsx'

// Members: one statement on every member of the cluster, and the comparisons that are asked for
// most: state, settings, accounts, schema, row counts, the rows themselves.
//
// Props, the same for every page of the Explorer (pages/DatabaseExplorer.jsx, PAGES):
//   conn, conns   the connection of the tab in use (or null), and all of them
//   tab           that tab: database, schema, sql, session
//   openTab(p)    a new query tab with these fields; the page switches to Query
//   openObject(conn, ref)  an object's own tab
//   runTab(tab)   run a tab returned by openTab
//   goPage(id)    another page of the Explorer
//   say(text)     a toast
//   onOpenValue   the value viewer
// and here also:
//   ask           { sql, taken }: what "Every member" in the editor sent, run once
export function MembersPane({ conn, tab, ask, openTab, onOpenValue, say }) {
  if (!conn) return <Msg>Pick a connection on the left. The members of its cluster are compared here.</Msg>
  if (conn.engine === 'clickhouse') return <Msg>This connection is not part of a cluster.</Msg>
  return <Members key={conn.id} conn={conn} tab={tab} ask={ask} openTab={openTab} onOpenValue={onOpenValue} say={say} />
}

const viewsFor = (engine, cluster) => [
  ['run', 'Run a statement'], ['state', 'Cluster state'], ['activity', 'Activity'], ['settings', 'Settings'], ['users', 'Users and grants'],
  ...(cluster.proxies ? [['proxyusers', "The proxy's users"]] : []),
  ...(engine === 'valkey' ? [['keys', 'Keys'], ['data', 'Is a key the same?']] : [['schema', 'Schema'], ['counts', 'Row counts'], ['data', 'Is the data the same?']]),
]

function Members({ conn, tab, ask, openTab, onOpenValue, say }) {
  const [cluster, setCluster] = useState(null)
  const [state, setState] = useState(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const [off, setOff] = useState(null) // ids not ticked
  const [view, setView] = useState(ask && !ask.taken ? 'run' : 'state')
  const [scope, setScope] = useState({ database: tab.database || '', schema: conn.engine === 'postgres' ? tab.schema || 'public' : '', name: '' })
  // The linked members that are ticked, as one text: it decides what is read again.
  const linkedOn = ((cluster && cluster.linked) || []).filter((m) => off && !off.has(m.id)).map((m) => m.id).join(',')
  const alive = useRef(true)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  useEffect(() => { if (ask && !ask.taken) setView('run') }, [ask])

  // The names come from the design at once; what the servers say follows.
  const load = useCallback(async () => {
    setBusy(true); setErr('')
    try {
      const b = await membersApi.members(conn.id, { brief: true })
      if (!alive.current) return
      setCluster(b.cluster)
      // A router holds no data of its own, a config server only metadata, and a linked member is of
      // another cluster: each is left out until it is ticked.
      setOff((o) => o || new Set([...b.cluster.members.filter((m) => m.router || m.config), ...(b.cluster.linked || [])].map((m) => m.id)))
      if (b.cluster.members.length) {
        // Members of a linked cluster are read once they are ticked.
        const ids = linkedOn ? [...b.cluster.members.map((m) => m.id), ...linkedOn.split(',')].join(',') : ''
        const s = await membersApi.members(conn.id, { ids })
        if (alive.current) { setState(s); setCluster({ ...b.cluster, members: s.cluster.members.filter((m) => !m.linked), linked: (b.cluster.linked || []).map((m) => s.cluster.members.find((x) => x.id === m.id) || m) }) }
      }
    } catch (e) { if (alive.current) setErr(e.message) }
    if (alive.current) setBusy(false)
  }, [conn.id, linkedOn])
  useEffect(() => { load() }, [load])

  const members = useMemo(() => (cluster ? [...cluster.members, ...(cluster.linked || [])].filter((m) => !off.has(m.id)) : []), [cluster, off])
  const ids = members.map((m) => m.id).join(',')
  const data = members.find((m) => !m.router && !m.config && !m.error) || members[0]
  if (err && !cluster) return <Msg tone="text-danger">{err}</Msg>
  if (!cluster) return <Msg>Finding the members…</Msg>
  if (!cluster.members.length) return <Msg>{cluster.why}</Msg>
  const toggle = (id) => setOff((o) => { const n = new Set(o); if (n.has(id)) n.delete(id); else n.add(id); return n })
  const need = <Msg>Tick at least one member.</Msg>
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="shrink-0 space-y-2 border-b px-3 py-2">
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span className="text-sm font-semibold">{cluster.name || conn.label}</span>
          <span className="text-muted">{cluster.product}</span>
          {cluster.why && <span className="text-muted">{cluster.why}</span>}
          <span className="flex-1" />
          <Button size="sm" variant="subtle" disabled={busy} why="Reading the members…" onClick={load}><Icon.Refresh size={12} /> {busy ? 'Reading…' : 'Read again'}</Button>
        </div>
        {err && <p className="text-xs text-danger">{err}</p>}
        <div className="flex flex-wrap gap-2">
          {cluster.members.map((m) => <MemberChip key={m.id} m={m} on={!off.has(m.id)} busy={busy} onToggle={() => toggle(m.id)} onOpen={() => openTab({ connectionId: m.id, database: tab.database, title: m.label })} />)}
          {(cluster.linked || []).length > 0 && <span className="self-center text-xs text-muted">Linked by replication:</span>}
          {(cluster.linked || []).map((m) => <MemberChip key={m.id} m={m} on={!off.has(m.id)} busy={busy && !off.has(m.id)} onToggle={() => toggle(m.id)} onOpen={() => openTab({ connectionId: m.id, database: tab.database, title: m.label })} />)}
          {(cluster.absent || []).map((m) => <span key={m.label} className="self-center text-xs text-muted">{m.label}: {m.why}</span>)}
        </div>
        <div className="flex flex-wrap gap-0.5" role="tablist" aria-label="What to compare">
          {viewsFor(conn.engine, cluster).map(([id, label]) => (
            <button key={id} role="tab" aria-selected={view === id} onClick={() => setView(id)}
              className={`rounded-md px-2 py-1 text-xs ${view === id ? 'bg-primary/15 font-medium text-primary' : 'text-muted hover:bg-surface2'}`}>{label}</button>
          ))}
        </div>
      </div>
      <div className="min-h-0 flex-1 overflow-hidden">
        {/* The statement and its answers stay while another comparison is looked at. */}
        <div className={view === 'run' ? 'h-full' : 'hidden'}><RunView conn={conn} cluster={cluster} members={members} tab={tab} ask={ask} onOpenValue={onOpenValue} /></div>
        {view === 'state' && (state ? <StateView state={state} conn={conn} /> : <Msg>{busy ? 'Reading every member…' : 'The members could not be read.'}</Msg>)}
        {tab.runAs && view !== 'run' && <p className="border-b px-3 py-1 text-xs text-muted">Read as {conn.user || 'the usual account'}, not as {tab.runAs}: these comparisons need what the usual account may see. Run a statement uses {tab.runAs}.</p>}
        {!members.length && view !== 'run' && view !== 'state' && need}
        {members.length > 0 && view === 'settings' && <SideView key={ids} conn={conn} ids={ids} what="settings" first="Setting" />}
        {members.length > 0 && view === 'users' && <SideView key={ids} conn={conn} ids={ids} what="users" first="Account" />}
        {members.length > 0 && view === 'proxyusers' && <SideView key={ids} conn={conn} ids={ids} what="proxyusers" first="User" />}
        {members.length > 0 && view === 'activity' && <ActivityPane conn={conn} tab={tab} openTab={openTab} say={say || (() => {})} acrossIds={ids} />}
        {members.length > 0 && view === 'schema' && <SchemaCompare conn={conn} ids={ids} member={data} scope={scope} setScope={setScope} />}
        {members.length > 0 && view === 'counts' && <CountsCompare conn={conn} ids={ids} member={data} scope={scope} setScope={setScope} />}
        {members.length > 0 && view === 'data' && <DataCompare conn={conn} cluster={cluster} ids={ids} member={data} scope={scope} setScope={setScope} />}
        {members.length > 0 && view === 'keys' && <KeysView conn={conn} ids={ids} />}
      </div>
    </div>
  )
}

export function MemberChip({ m, on, busy, onToggle, onOpen }) {
  return (
    <div className={`flex items-center gap-2 rounded-lg border px-2 py-1 text-xs ${on ? '' : 'opacity-60'}`} title={[m.host, m.linked].filter(Boolean).join(': ')}>
      <label className="flex cursor-pointer items-center gap-1.5">
        <input type="checkbox" checked={on} onChange={onToggle} />
        <span className="font-medium">{m.label}</span>
      </label>
      {m.set && <span className="text-muted">{m.set}</span>}
      {m.config && !m.role && <span className="text-muted">config server</span>}
      {m.linked && <span className="text-muted">{m.linked}</span>}
      {m.error
        ? <span className="text-danger" title={errText(m.error)}>not read</span>
        : m.role
          ? <span className="text-muted">{m.role}{m.lag && <span className={m.behind ? 'text-warning' : ''}> · {m.lag}</span>}</span>
          : busy && <span className="text-muted">reading…</span>}
      {!m.hidden && <button type="button" onClick={onOpen} className="text-muted hover:text-primary" title={`Open a query tab on ${m.label}`} aria-label={`Open a query tab on ${m.label}`}><Icon.Plus size={12} /></button>}
    </div>
  )
}
