// Where: which database (and, in PostgreSQL, which schema) of a connection a page reads.
import { useEffect, useState } from 'react'
import { dbxApi } from '../../../lib/dbxApi.js'
import { inputCls } from '../../ui.jsx'
import { errText } from './api.js'

const cls = `${inputCls} w-auto max-w-[220px] py-1 text-xs`

// firstDatabase is where to start: the one the tab is in, or the first a person made.
export const firstDatabase = (list, want) => {
  const has = (list || []).find((d) => d.id === want)
  return (has || (list || []).find((d) => !d.system) || (list || [])[0] || { id: '' }).id
}

// useDatabases lists a connection's databases, and says when they cannot be read.
export function useDatabases(connId) {
  const [got, setGot] = useState({ id: '', list: null, error: '' })
  useEffect(() => {
    if (!connId) return undefined
    let on = true
    dbxApi.databases(connId)
      .then((d) => on && setGot({ id: connId, list: d.nodes || [], error: d.error ? errText(d.error) : '' }))
      .catch((e) => on && setGot({ id: connId, list: [], error: e.message }))
    return () => { on = false }
  }, [connId])
  return got.id === connId ? got : { list: null, error: '' }
}

// Where. value: {database, schema}; schema '' is every schema.
export function Where({ conn, value, onChange, label = '', want = '' }) {
  const { list, error } = useDatabases(conn && conn.id)
  const [schemas, setSchemas] = useState([])
  const hasSchemas = !!(conn && conn.capabilities && conn.capabilities.schemas)
  useEffect(() => {
    if (!list || list.some((d) => d.id === value.database)) return
    const database = firstDatabase(list, want)
    if (database !== value.database) onChange({ database, schema: '' })
  }, [list]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    setSchemas([])
    if (!hasSchemas || !value.database) return undefined
    let on = true
    dbxApi.schemas(conn.id, value.database).then((d) => on && setSchemas((d.nodes || []).filter((s) => !s.system))).catch(() => {})
    return () => { on = false }
  }, [conn && conn.id, value.database, hasSchemas]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!conn) return null
  if (error) return <span className="text-xs text-danger">Could not read the databases: {error}</span>
  return (
    <>
      <select aria-label={`${label} database`.trim()} className={cls} value={value.database} disabled={!list} onChange={(e) => onChange({ database: e.target.value, schema: '' })}>
        {!list && <option value="">Loading…</option>}
        {list && !list.length && <option value="">No databases</option>}
        {(list || []).map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
      </select>
      {hasSchemas && (
        <select aria-label={`${label} schema`.trim()} className={cls} value={value.schema} onChange={(e) => onChange({ ...value, schema: e.target.value })}>
          <option value="">All schemas</option>
          {schemas.map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
        </select>
      )}
    </>
  )
}
