import { useCallback, useEffect, useRef, useState } from 'react'
import { Badge, Button, inputCls } from '../../ui.jsx'
import { DbxGrid } from '../../DbxGrid.jsx'
import { dbxApi, fmtDuration, fmtNumber } from '../../../lib/dbxApi.js'
import { errText, membersApi } from './lib.js'
import { Choice, MemberGrid } from './MemberGrid.jsx'
import { Queries } from '../Queries.jsx'
import { SendEvidence } from '../Evidence.jsx'
import { dataGrid } from '../../../lib/dbxKeep.js'

export const Msg = ({ tone = 'text-muted', children }) => <p className={`p-6 text-center text-sm ${tone}`}>{children}</p>

// useRead calls fn and keeps its last answer; a later call wins over an earlier one.
function useRead(fn) {
  const [st, setSt] = useState({ busy: false, data: null, error: '' })
  const seq = useRef(0)
  const read = useCallback(async () => {
    seq.current += 1
    const mine = seq.current
    setSt((s) => ({ ...s, busy: true, error: '' }))
    try {
      const data = await fn()
      if (mine === seq.current) setSt({ busy: false, data: data.error ? null : data, error: errText(data.error) })
    } catch (e) { if (mine === seq.current) setSt({ busy: false, data: null, error: e.message }) }
  }, [fn])
  const reset = useCallback(() => { seq.current += 1; setSt({ busy: false, data: null, error: '' }) }, [])
  return [st, read, reset]
}

const Spread = ({ d }) => <span className="ml-auto" title="How far apart the members were read">read within {fmtDuration(d.spreadMs)}</span>

// StateView draws what the page has already read for the member chips.
export function StateView({ state, conn }) {
  const { cluster, rows, readings = [] } = state
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Readings readings={readings} members={cluster.members} />
      <div className="min-h-0 flex-1">
        <MemberGrid members={cluster.members} rows={rows || []} first="State" all missing="–"
          keep={{ conn, title: 'Cluster state', notes: readings.map((r) => `${r.member >= 0 ? `${(cluster.members[r.member] || {}).label}: ` : ''}${r.text}`) }}><Spread d={state} /></MemberGrid>
      </div>
      <Asked d={state} />
    </div>
  )
}

// Asked is the statements behind a comparison, under it.
const Asked = ({ d }) => <div className="shrink-0 border-t px-3 py-1.5 empty:hidden"><Queries list={d.queries} more={d.queriesMore} /></div>

export function Readings({ readings, members }) {
  if (!readings.length) return null
  const tone = { danger: 'text-danger', warning: 'text-warning', info: 'text-muted' }
  return (
    <ul className="max-h-40 shrink-0 space-y-1 overflow-auto border-b px-3 py-2 text-xs">
      {readings.map((r, i) => (
        <li key={i}><span className={tone[r.tone] || ''}>{r.member >= 0 ? <b>{(members[r.member] || {}).label}: </b> : null}{r.text}</span> <span className="text-muted">From {[r.row, ...(r.with || [])].join(' and ')}.</span></li>
      ))}
    </ul>
  )
}

// SideView reads one comparison as soon as it is opened: settings, accounts.
export function SideView({ conn, ids, what, first }) {
  const fn = useCallback(() => membersApi.read(conn.id, what, { ids }), [conn.id, what, ids])
  const [st, read] = useRead(fn)
  useEffect(() => { read() }, [read])
  if (st.error) return <Msg tone="text-danger">{st.error}</Msg>
  if (!st.data) return <Msg>Reading every member…</Msg>
  return <Table d={st.data} first={first} busy={st.busy} read={read} conn={conn} title={{ users: 'Users and grants', proxyusers: 'Accounts of the proxy' }[what] || 'Settings'} noted={what === 'settings' ? 'Not as in the file' : what === 'proxyusers' ? 'Problems' : ''} />
}

// FilesRead says where each member's configuration was read, or why it was not.
function FilesRead({ d }) {
  const files = d.files || []
  if (!files.length) return null
  const line = (f) => f.why || (f.files || []).join(', ') || 'not read'
  const bad = files.some((f) => f.why)
  return (
    <details className="shrink-0 border-b px-3 py-1.5 text-xs text-muted" open={bad}>
      <summary className="cursor-pointer">{bad ? 'Some configuration files could not be read, so their settings are not held against them.' : 'Held against the configuration files. A setting that is not as its file has it says so.'}</summary>
      <ul className="mt-1 space-y-0.5">
        {files.map((f, i) => <li key={i}><b className="font-medium">{(d.cluster.members[i] || {}).label}</b>: <span className={f.why ? '' : 'font-mono'}>{line(f)}</span></li>)}
      </ul>
    </details>
  )
}

function Table({ d, first, busy, read, empty, all, noted, conn, title, database }) {
  return (
    <div className="flex h-full min-h-0 flex-col">
      {d.note && <p className="shrink-0 border-b px-3 py-1.5 text-xs text-muted">{d.note}</p>}
      <FilesRead d={d} />
      <div className="min-h-0 flex-1">
        <MemberGrid members={d.cluster.members} rows={d.rows || []} first={first} empty={empty} all={all} noted={noted} keep={{ conn, title: title || first, database, notes: [d.note] }}>
          {read && <Button size="sm" variant="subtle" disabled={busy} why="Reading…" onClick={read}>{busy ? 'Reading…' : 'Read again'}</Button>}
          <Spread d={d} />
        </MemberGrid>
      </div>
      <Asked d={d} />
    </div>
  )
}

// ScopePicker picks a database, and a table where one is needed, as the first member lists them.
function ScopePicker({ conn, member, scope, setScope, table }) {
  const [dbs, setDbs] = useState([])
  const [schemas, setSchemas] = useState([])
  const [tables, setTables] = useState([])
  const id = member && member.id
  const pg = conn.engine === 'postgres'
  useEffect(() => {
    let on = true
    if (id) dbxApi.databases(id).then((d) => on && setDbs(d.nodes || [])).catch(() => on && setDbs([]))
    return () => { on = false }
  }, [id])
  useEffect(() => {
    let on = true
    setSchemas([])
    if (id && table && pg && scope.database) dbxApi.schemas(id, scope.database).then((d) => on && setSchemas(d.nodes || [])).catch(() => {})
    return () => { on = false }
  }, [id, table, pg, scope.database])
  useEffect(() => {
    let on = true
    setTables([])
    if (id && table && scope.database && (!pg || scope.schema)) {
      dbxApi.objects(id, { database: scope.database, schema: scope.schema, folder: 'Tables' }).then((d) => on && setTables(d.nodes || [])).catch(() => {})
    }
    return () => { on = false }
  }, [id, table, pg, scope.database, scope.schema])
  const cls = `${inputCls} w-auto max-w-[220px] py-1 text-xs`
  const opt = (list, cur) => (cur && !list.some((x) => x.name === cur) ? [{ id: cur, name: cur }, ...list] : list)
  return (
    <>
      <select aria-label="Database to compare" value={scope.database} onChange={(e) => setScope({ database: e.target.value, schema: pg ? 'public' : '', name: '' })} className={cls}>
        <option value="">Database…</option>
        {opt(dbs, scope.database).map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
      </select>
      {table && pg && (
        <select aria-label="Schema to compare" value={scope.schema} onChange={(e) => setScope({ ...scope, schema: e.target.value, name: '' })} className={cls}>
          <option value="">Schema…</option>
          {opt(schemas, scope.schema).map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
        </select>
      )}
      {table && (
        <select aria-label="Table to compare" value={scope.name} onChange={(e) => setScope({ ...scope, name: e.target.value })} className={cls}>
          <option value="">Table…</option>
          {opt(tables, scope.name).map((d) => <option key={d.id} value={d.name}>{d.name}</option>)}
        </select>
      )}
    </>
  )
}

const Bar = ({ children }) => <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-2 text-xs text-muted">{children}</div>

export function SchemaCompare({ conn, ids, member, scope, setScope }) {
  const fn = useCallback(() => membersApi.read(conn.id, 'schema', { ids, database: scope.database }), [conn.id, ids, scope.database])
  const [st, read, reset] = useRead(fn)
  useEffect(() => { reset() }, [fn, reset])
  const same = st.data ? st.data.same || 0 : 0
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Bar>
        <ScopePicker conn={conn} member={member} scope={scope} setScope={setScope} />
        <Button size="sm" disabled={!scope.database || st.busy} why={st.busy ? 'Reading…' : 'Pick a database first.'} onClick={read}>{st.busy ? 'Comparing…' : 'Compare the definitions'}</Button>
        <span>Every table, view, routine and the rest, read from each member as Schema, Compare reads them.</span>
      </Bar>
      {st.error && <Msg tone="text-danger">{st.error}</Msg>}
      {st.data && <div className="min-h-0 flex-1"><Table d={{ ...st.data, note: [`${fmtNumber(same)} ${same === 1 ? 'object is' : 'objects are'} the same on every member read.`, st.data.note].filter(Boolean).join(' ') }} first="Object" empty="No differences." conn={conn} title={`The definitions in ${scope.database}`} database={scope.database} /></div>}
    </div>
  )
}

export function CountsCompare({ conn, ids, member, scope, setScope }) {
  const [exact, setExact] = useState(false)
  const fn = useCallback(() => membersApi.read(conn.id, 'counts', { ids, database: scope.database, exact }), [conn.id, ids, scope.database, exact])
  const [st, read, reset] = useRead(fn)
  useEffect(() => { reset() }, [fn, reset])
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Bar>
        <ScopePicker conn={conn} member={member} scope={scope} setScope={setScope} />
        <Choice label="How to count" value={exact ? 'exact' : 'estimate'} onChange={(v) => setExact(v === 'exact')} options={[['estimate', 'Estimates'], ['exact', 'Count every row']]} />
        <Button size="sm" disabled={!scope.database || st.busy} why={st.busy ? 'Reading…' : 'Pick a database first.'} onClick={read}>{st.busy ? 'Reading…' : 'Read the counts'}</Button>
        <span>{exact ? 'Reads every table of the database in full, on every member.' : "The servers' own estimates, which cost nothing."}</span>
      </Bar>
      {st.error && <Msg tone="text-danger">{st.error}</Msg>}
      {st.data && <div className="min-h-0 flex-1"><Table d={st.data} first="Table" all={!exact} empty="Every table has the same number of rows on every member read." conn={conn} title={`Row counts of ${scope.database}`} database={scope.database} /></div>}
    </div>
  )
}

export function DataCompare({ conn, cluster, ids, member, scope, setScope }) {
  const [seconds, setSeconds] = useState(60)
  const kv = conn.engine === 'valkey'
  const fn = useCallback(() => (kv ? membersApi.read(conn.id, 'key', { ids, database: scope.database || '0', name: scope.name }) : membersApi.read(conn.id, 'data', { ids, ...scope, seconds })), [conn.id, kv, ids, scope, seconds])
  const [st, read, reset] = useRead(fn)
  useEffect(() => { reset() }, [fn, reset])
  // The members of one shard hold the same rows; those of several do not.
  const ticked = cluster.members.filter((m) => ids.split(',').includes(m.id) && !m.router && !m.config)
  if (cluster.sharded && !kv && (new Set(ticked.map((m) => m.set)).size !== 1 || !ticked[0].set)) return <Msg>Each shard holds different rows, so there is nothing to compare between them. Tick the members of one shard only to compare those.</Msg>
  if (kv) return <KeyCompare st={st} read={read} scope={scope} setScope={setScope} />
  const docs = conn.engine === 'mongodb'
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Bar>
        <ScopePicker conn={conn} member={member} scope={scope} setScope={setScope} table />
        <select aria-label="Time limit" value={seconds} onChange={(e) => setSeconds(Number(e.target.value))} className={`${inputCls} w-auto py-1 text-xs`}>
          {[30, 60, 120, 240].map((s) => <option key={s} value={s}>for up to {s} s</option>)}
        </select>
        <Button size="sm" disabled={!scope.database || !scope.name || st.busy} why={st.busy ? 'Comparing…' : 'Pick a table first.'} onClick={read}>{st.busy ? 'Comparing…' : 'Compare the rows'}</Button>
        <span>{docs ? "Each server hashes the collection (dbHash), which can hold writes to it back meanwhile. Where the hashes differ, the documents are read in ranges of _id. Nothing is written." : 'Reads the whole table on every member, in ranges of its primary key, with pauses between them. A read-only transaction is open on each member while it runs. Nothing is written.'}</span>
      </Bar>
      {st.error && <Msg tone="text-danger">{st.error}</Msg>}
      {st.busy && !st.data && <Msg>Comparing. This can take as long as the time limit.</Msg>}
      {st.data && <div className="min-h-0 flex-1"><DataResult d={st.data} keep={() => dataGrid({ conn, d: st.data, scope })} /></div>}
    </div>
  )
}

// KeyCompare: one key of Valkey on every member that holds it.
function KeyCompare({ st, read, scope, setScope }) {
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Bar>
        <input aria-label="Database number" value={scope.database} onChange={(e) => setScope({ ...scope, database: e.target.value.replace(/\D/g, '') })} placeholder="0" title="The database's number" className={`${inputCls} w-12 py-1 text-xs`} />
        <input aria-label="Key to compare" value={scope.name} onChange={(e) => setScope({ ...scope, name: e.target.value })} onKeyDown={(e) => { if (e.key === 'Enter' && scope.name) read() }} placeholder="A key" className={`${inputCls} w-64 py-1 text-xs`} />
        <Button size="sm" disabled={!scope.name || st.busy} why={st.busy ? 'Reading…' : 'Name a key first.'} onClick={read}>{st.busy ? 'Reading…' : 'Compare the key'}</Button>
        <span>Its type, expiry, size and content, on every member that holds it.</span>
      </Bar>
      {st.error && <Msg tone="text-danger">{st.error}</Msg>}
      {st.data && <div className="min-h-0 flex-1"><Table d={st.data} first="Key" all title={`The key ${scope.name}`} database={scope.database} /></div>}
    </div>
  )
}

export function DataResult({ d, keep }) {
  const failed = d.cluster.members.filter((m) => m.error)
  const part = d.stopped ? `Stopped before the end of the table${d.upTo ? `, after ${d.key.join(', ')} = ${d.upTo}` : ''}. ${d.stopped}` : ''
  const read = d.cluster.members.length - failed.length
  const verdict = !d.ranges || read < 2 ? null : d.differ
    ? <Badge tone="warning">{d.differ} of {d.ranges} ranges differ</Badge>
    : <Badge tone="success">{d.stopped ? 'the same so far' : 'the same'}</Badge>
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="shrink-0 space-y-1 border-b px-3 py-2 text-xs text-muted">
        <p className="flex flex-wrap items-center gap-2">{verdict}
          <span>{d.whole ? `The whole collection on ${read} members, in ${fmtDuration(d.ms)}.` : `${fmtNumber(d.read)} rows in ${fmtNumber(d.ranges)} ${d.ranges === 1 ? 'range' : 'ranges'} on ${read} members, in ${fmtDuration(d.ms)}.`}</span>
          {keep && <SendEvidence title="Is the data the same?" cells={() => [keep()]} />}</p>
        {part && <p className="text-warning">{part}</p>}
        <p>{d.note}{d.settled ? ` ${d.settled} ${d.settled === 1 ? 'range' : 'ranges'} differed at first and agreed when read again.` : ''}</p>
        {failed.map((m) => <p key={m.id} className="text-danger">{m.label}: {errText(m.error)}</p>)}
      </div>
      {d.rows.length > 0 && (
        <div className="min-h-0 flex-1">
          <MemberGrid members={d.cluster.members} rows={d.rows} first="Row" all missing="no such row" keep={keep ? null : undefined}>
            {d.more && <span>More rows differ than are listed.</span>}
          </MemberGrid>
        </div>
      )}
      <Asked d={d} />
    </div>
  )
}

const KEY_COLS = [{ name: 'key', semanticType: 'string' }, { name: 'type', semanticType: 'string' }, { name: 'ttl', semanticType: 'string' }, { name: 'member', semanticType: 'string' }]

export function KeysView({ conn, ids }) {
  const [match, setMatch] = useState('')
  const [type, setType] = useState('')
  const fn = useCallback(() => membersApi.read(conn.id, 'keys', { ids, match, type }), [conn.id, ids, match, type])
  const [st, read] = useRead(fn)
  const failed = st.data ? st.data.cluster.members.filter((m) => m.error) : []
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Bar>
        <input aria-label="Key pattern" value={match} onChange={(e) => setMatch(e.target.value)} onKeyDown={(e) => { if (e.key === 'Enter') read() }}
          placeholder="users: or *:cart" className={`${inputCls} w-56 py-1 text-xs`} />
        <select aria-label="Key type" value={type} onChange={(e) => setType(e.target.value)} className={`${inputCls} w-auto py-1 text-xs`}>
          <option value="">any type</option>
          {['string', 'list', 'set', 'zset', 'hash', 'stream'].map((t) => <option key={t} value={t}>{t}</option>)}
        </select>
        <Button size="sm" disabled={st.busy} why="Reading…" onClick={read}>{st.busy ? 'Reading…' : 'Find keys'}</Button>
        <span>Read with SCAN from every primary at once, about 200 keys from each.</span>
      </Bar>
      {st.error && <Msg tone="text-danger">{st.error}</Msg>}
      {st.data && (
        <>
          {failed.map((m) => <p key={m.id} className="shrink-0 border-b px-3 py-1 text-xs text-danger">{m.label}: {errText(m.error)}</p>)}
          {st.data.more.length > 0 && <p className="shrink-0 border-b px-3 py-1 text-xs text-muted">{st.data.more.join(', ')} may hold more keys than are listed. A narrower pattern finds the rest.</p>}
          <div className="min-h-0 flex-1"><DbxGrid columns={KEY_COLS} rows={st.data.keys.map((k) => [k.key, k.type, k.ttl || null, k.member])} name="keys" engine="valkey" keepMode="members" emptyLabel="No keys found." /></div>
          <Asked d={st.data} />
        </>
      )}
    </div>
  )
}
