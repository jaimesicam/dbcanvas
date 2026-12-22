// TableMembers: the table (or collection, or key) of a tab, on every member of the cluster: its
// definition, how many rows, and whether the data is the same. Nothing is read until it is asked.
import { useEffect, useState } from 'react'
import { Badge, Button } from '../../ui.jsx'
import { fmtDuration, fmtNumber } from '../../../lib/dbxApi.js'
import { errText, membersApi } from './lib.js'
import { Queries } from '../Queries.jsx'
import { MemberGrid } from './MemberGrid.jsx'

const step = async (fn, set, key) => {
  set((s) => ({ ...s, [key]: { busy: true } }))
  let r
  try { const d = await fn(); r = d.error ? { error: errText(d.error) } : { d } } catch (e) { r = { error: e.message } }
  set((s) => ({ ...s, [key]: r }))
}

export function TableMembers({ conn, objectRef: ref, goPage }) {
  const [cluster, setCluster] = useState(null)
  const [out, setOut] = useState({})
  const kv = conn && conn.engine === 'valkey'
  useEffect(() => {
    let on = true
    setCluster(null); setOut({})
    if (conn && conn.engine !== 'clickhouse') membersApi.members(conn.id, { brief: true }).then((d) => on && setCluster(d.cluster)).catch(() => {})
    return () => { on = false }
  }, [conn && conn.id, ref.name, ref.database, ref.schema]) // eslint-disable-line react-hooks/exhaustive-deps
  const members = ((cluster && cluster.members) || []).filter((m) => !m.router && !m.config)
  if (members.length < 2 || !['table', 'collection', 'key'].includes(ref.kind || 'table')) return null
  const p = { database: ref.database, schema: ref.schema, name: ref.name }
  const sharded = cluster.sharded && !kv
  const run = () => {
    if (kv) { step(() => membersApi.read(conn.id, 'key', p), setOut, 'key'); return }
    step(() => membersApi.read(conn.id, 'schema', p), setOut, 'schema')
    step(() => membersApi.read(conn.id, 'counts', { ...p, exact: true }), setOut, 'counts')
  }
  const busy = Object.values(out).some((x) => x.busy)
  return <TableMembersView members={members} out={out} busy={busy} kv={kv} sharded={sharded} onRun={run}
    onData={() => step(() => membersApi.read(conn.id, 'data', { ...p, seconds: 60 }), setOut, 'data')} onMore={goPage && (() => goPage('members'))} />
}

const Line = ({ title, x, children }) => (
  <div className="border-b px-3 py-2 text-xs last:border-b-0">
    <div className="mb-1 font-medium">{title}</div>
    {!x ? <span className="text-muted">Not read yet.</span> : x.busy ? <span role="status" className="text-muted">Reading every member…</span> : x.error ? <span className="text-danger">{x.error}</span> : <>{children(x.d)}{x.d && <div className="mt-1"><Queries list={x.d.queries} more={x.d.queriesMore} /></div>}</>}
  </div>
)

export function TableMembersView({ members, out, busy, kv, sharded, onRun, onData, onMore }) {
  const grid = (d, first) => <div className="mt-1 h-64 rounded border"><MemberGrid members={d.cluster.members} rows={d.rows} first={first} all={first !== 'Part'} /></div>
  const differs = (d) => (d.rows || []).some((r) => r.differs && !r.expected)
  return (
    <div className="mt-4">
      <div className="mb-1 flex flex-wrap items-center gap-2">
        <h3 className="text-xs font-semibold text-muted">On every member</h3>
        <span className="text-xs text-muted">{members.map((m) => m.label).join(', ')}</span>
        <span className="flex-1" />
        <Button size="sm" variant="outline" disabled={busy} why="Reading…" onClick={onRun} title={kv ? 'Read this key on every member' : 'Compare the definition, and count the rows on every member. Counting reads the whole table.'}>Compare</Button>
        {onMore && <Button size="sm" variant="ghost" onClick={onMore}>Open Across members</Button>}
      </div>
      <div className="rounded-lg border">
        {kv ? (
          <Line title="The key" x={out.key}>
            {(d) => <><Badge tone={differs(d) ? 'warning' : 'success'}>{differs(d) ? 'differs' : 'the same'}</Badge> <span className="text-muted">{d.note}</span>{grid(d, 'Key')}</>}
          </Line>
        ) : (
          <>
            <Line title="Definition" x={out.schema}>
              {(d) => (d.cluster.members.filter((m) => !m.error).length < 2
                ? <span className="text-danger">Fewer than two members could be read.{d.cluster.members.filter((m) => m.error).map((m) => ` ${m.label}: ${errText(m.error)}`)}</span>
                : <>
                  {d.rows.length ? <Badge tone="warning">differs</Badge> : !d.same ? <Badge tone="warning">not fully read</Badge> : <Badge tone="success">the same</Badge>}
                  {d.cluster.members.filter((m) => m.error).map((m) => <span key={m.id} className="ml-2 text-danger">{m.label}: {errText(m.error)}</span>)}
                  {d.note && <p className="mt-1 text-muted">{d.note}</p>}
                  {d.rows.length > 0 && grid(d, 'Part')}
                </>)}
            </Line>
            <Line title="Rows" x={out.counts}>
              {(d) => (
                <>
                  <span className="flex flex-wrap gap-x-4 gap-y-1">
                    {d.cluster.members.map((m, i) => <span key={m.id}>{m.label} <b className="tabular-nums">{m.error ? 'not read' : (d.rows[0] || { cells: [] }).cells[i] == null ? 'no such table' : fmtNumber(Number(d.rows[0].cells[i]))}</b></span>)}
                    {d.rows[0] && <Badge tone={differs(d) ? 'warning' : 'success'}>{sharded ? 'each shard has its own' : differs(d) ? 'differs' : 'the same'}</Badge>}
                  </span>
                  <p className="mt-1 text-muted">{d.note}</p>
                </>
              )}
            </Line>
            <Line title="Is the data the same?" x={sharded ? { error: 'Each shard holds its own rows. The members of one shard can be compared on the Across members page.' } : out.data || {}}>
              {(d) => (!d ? (
                <span className="flex flex-wrap items-center gap-2">
                  <Button size="sm" variant="outline" onClick={onData}>Compare the rows</Button>
                  <span className="text-muted">Reads the whole table on every member, for up to 60 s. Nothing is written.</span>
                </span>
              ) : (
                <>
                  <span className="flex flex-wrap items-center gap-2">
                    <Badge tone={d.differ ? 'warning' : 'success'}>{d.differ ? `${d.differ} of ${d.ranges} ranges differ` : d.stopped ? 'the same so far' : 'the same'}</Badge>
                    {!d.whole && <span>{fmtNumber(d.read)} rows, in {fmtDuration(d.ms)}.</span>}
                    <Button size="sm" variant="ghost" onClick={onData}>Again</Button>
                  </span>
                  {d.stopped && <p className="mt-1 text-warning">{d.stopped}</p>}
                  <p className="mt-1 text-muted">{d.note}</p>
                  {d.rows.length > 0 && grid(d, 'Row')}
                </>
              ))}
            </Line>
          </>
        )}
      </div>
    </div>
  )
}
