// The members of a connection's cluster, for what runs on all of them from another page: Watch, a
// check, Activity.
import { useEffect, useState } from 'react'
import { errText, membersApi } from './lib.js'
import { applyParams } from '../../../lib/dbxParams.js'
import { watchTable } from '../measure/lib.js'

// submissionFor is a tab's place with a statement in the field its engine reads, its parameters
// filled in with the tab's values.
export function submissionFor(conn, tab, typed) {
  const text = applyParams(typed, tab.params, { engine: conn.engine, types: tab.paramTypes })
  return {
    connectionId: conn.id, database: tab.database, schema: tab.schema, limit: Number(tab.limit) || 500, runAs: tab.runAs || '',
    ...(conn.engine === 'mongodb' || conn.engine === 'valkey' ? { command: text } : { sql: text }),
  }
}

// watchRuns is one reading of every member as a table: a line per member, the lines that answer the
// same question next to each other.
export function watchRuns(runs) {
  const tables = runs.map((r) => (r.result && r.result.error ? null : watchTable(r.result)))
  const columns = ['member']
  for (const t of tables) for (const c of (t && t.columns) || []) if (!columns.includes(c)) columns.push(c)
  const rows = []
  tables.forEach((t, i) => {
    if (!t) return
    t.rows.forEach((r, n) => rows.push({ n, name: t.rows.length > 1 ? String(r[0]) : '', cells: [runs[i].label, ...columns.slice(1).map((c) => { const k = t.columns.indexOf(c); return k < 0 ? null : r[k] })] }))
  })
  const order = new Map()
  for (const r of rows) if (!order.has(r.name)) order.set(r.name, order.size)
  rows.sort((a, b) => order.get(a.name) - order.get(b.name))
  return { columns, rows: rows.map((r) => r.cells), keys: rows.map((r) => `${r.cells[0]}\u0000${r.name}`) }
}

// sampleMembers takes one reading for Watch.
export async function sampleMembers(conn, tab, text, members) {
  const r = await membersApi.run({ ...submissionFor(conn, tab, text), watch: true, ...(members ? { members } : {}) })
  if (r.confirm) throw new Error(`Only a statement that reads can be watched${r.word ? `: ${r.word} changes something` : ''}.`)
  const failed = r.members.filter((m) => m.result && m.result.error)
  if (failed.length === r.members.length) throw new Error(errText(failed[0].result.error))
  return { table: watchRuns(r.members), at: r.at, note: failed.length ? `${failed.map((m) => m.label).join(', ')} could not be read: ${errText(failed[0].result.error)}` : '' }
}

// useAcross finds the members when they are wanted. null until then, and where there is no cluster.
export function useAcross(conn, tab, wanted) {
  const [cluster, setCluster] = useState(null)
  const id = conn && conn.engine !== 'clickhouse' ? conn.id : ''
  useEffect(() => {
    let on = true
    setCluster(null)
    if (wanted && id) membersApi.members(id, { brief: true }).then((d) => on && setCluster(d.cluster)).catch(() => {})
    return () => { on = false }
  }, [id, wanted])
  if (!cluster || (cluster.members || []).length < 2) return null
  const list = cluster.members.filter((m) => !m.router && !m.config)
  return { cluster, members: list.length, sample: (text) => sampleMembers(conn, tab, text, list.map((m) => m.id)) }
}
