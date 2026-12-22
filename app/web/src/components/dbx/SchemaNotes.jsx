// SchemaNotes: what is worth a look in a schema, each with why and the statement that would change
// it (app/dexnotes.go). Nothing here runs such a statement: it opens in a query tab, not run.
//
// Takes the props every page of the Explorer gets (see ChecksPane.jsx).
import { useEffect, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Button, EmptyState, inputCls } from '../ui.jsx'
import { copyText, dbxApi, request } from '../../lib/dbxApi.js'
import { tabFor } from './ChecksPane.jsx'

const notesApi = (id, database, schema) => request('GET',
  `/api/dbexplorer/connections/${encodeURIComponent(id)}/schemanotes?${new URLSearchParams({ database, schema })}`)

// usePlace is the database (and, for PostgreSQL, the schema) a schema view is about: the tab's to
// begin with, and any other of the connection's.
export function usePlace(conn, tab) {
  const mine = !!conn && !!tab && tab.connectionId === conn.id
  const [database, setDatabase] = useState(mine ? tab.database || '' : '')
  const [schema, setSchema] = useState(mine ? tab.schema || '' : '')
  const [databases, setDatabases] = useState([])
  const [schemas, setSchemas] = useState([])
  const [err, setErr] = useState('')
  const id = conn ? conn.id : ''
  const pg = !!conn && conn.engine === 'postgres'
  useEffect(() => { setDatabase(mine ? tab.database || '' : ''); setSchema(mine ? tab.schema || '' : '') }, [id, mine && tab.database, mine && tab.schema]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    let live = true
    setDatabases([]); setErr('')
    if (id) {
      dbxApi.databases(id).then((d) => {
        if (!live) return
        if (d.error) { setErr(d.error.display || d.error.message); return }
        const list = (d.nodes || []).filter((n) => !n.system).map((n) => ({ value: n.id || n.name, label: n.name }))
        setDatabases(list)
        setDatabase((x) => x || (list[0] ? list[0].value : ''))
      }).catch((e) => live && setErr(e.message))
    }
    return () => { live = false }
  }, [id])
  useEffect(() => {
    let live = true
    setSchemas([])
    if (id && pg && database) dbxApi.schemas(id, database).then((d) => live && setSchemas((d.nodes || []).filter((n) => !n.system).map((n) => n.name))).catch(() => {})
    return () => { live = false }
  }, [id, pg, database])
  return { database, setDatabase: (d) => { setDatabase(d); setSchema('') }, schema, setSchema, databases, schemas, pg, err }
}

export function PlacePicker({ place: p, anySchema = true }) {
  const known = p.databases.some((d) => d.value === p.database)
  return (
    <>
      <select aria-label="Database" className={`${inputCls} text-xs`} value={p.database} onChange={(e) => p.setDatabase(e.target.value)}>
        {!known && <option value={p.database}>{p.database || 'Pick a database'}</option>}
        {p.databases.map((d) => <option key={d.value} value={d.value}>{d.label}</option>)}
      </select>
      {p.pg && (
        <select aria-label="Schema" className={`${inputCls} text-xs`} value={p.schema} onChange={(e) => p.setSchema(e.target.value)}>
          <option value="">{anySchema ? 'Every schema' : 'public'}</option>
          {p.schemas.filter((s) => anySchema || s !== 'public').map((s) => <option key={s} value={s}>{s}</option>)}
        </select>
      )}
    </>
  )
}

export function SchemaNotes({ conn, tab, openTab, openObject, say }) {
  const place = usePlace(conn, tab)
  const [state, setState] = useState(null) // null | {running} | {error} | {groups, server}
  const id = conn ? conn.id : ''
  useEffect(() => { setState(null) }, [id, place.database, place.schema])

  if (!conn) return <EmptyState icon={<Icon.Search size={18} />} title="Pick a connection" text="Its tables and indexes are looked over for what is unusual." />

  const look = async () => {
    setState({ running: true })
    try {
      const d = await notesApi(id, place.database, place.schema)
      setState(d.error ? { error: d.error.display || d.error.message } : d)
    } catch (e) { setState({ error: e.message }) }
  }
  const sampled = conn.engine === 'mongodb' || conn.engine === 'valkey'
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex flex-wrap items-center gap-2 border-b px-3 py-2">
        <PlacePicker place={place} />
        <Button size="sm" disabled={!place.database || (state && state.running)} why={place.database ? 'It is running' : 'Pick a database first'} onClick={look}>
          {state && state.running ? 'Looking…' : state && state.groups ? 'Look again' : 'Look it over'}
        </Button>
        <span className="text-xs text-muted">{sampled ? 'Reads a sample of the data as well as the catalogue.' : 'Reads the catalogue only, not the rows.'}</span>
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        {place.err && <div className="p-3 text-xs text-danger">{place.err}</div>}
        {state === null && <EmptyState icon={<Icon.Search size={18} />} title="What is worth a look here" text="Tables without a primary key, indexes nobody reads, keys running out and the like, each with the reason and the statement that would change it. Nothing is changed." />}
        {state && state.running && <div role="status" className="p-4 text-xs text-muted">Looking…</div>}
        {state && state.error && <div className="p-4 text-xs text-danger">{state.error}</div>}
        {state && state.groups && <NoteGroups groups={state.groups} engine={conn.engine} conn={conn} openTab={openTab} openObject={openObject} say={say} />}
      </div>
    </div>
  )
}

export function NoteGroups({ groups, engine, conn, openTab, openObject, say }) {
  const found = groups.filter((g) => g.notes.length)
  const clean = groups.filter((g) => !g.notes.length && !g.skipped)
  const skipped = groups.filter((g) => g.skipped)
  return (
    <div className="space-y-3 p-3">
      {!found.length && <div className="text-sm">{clean.length ? 'Nothing found by the checks that ran.' : 'No check could run here.'}</div>}
      {found.map((g) => <Group key={g.id} g={g} engine={engine} conn={conn} openTab={openTab} openObject={openObject} say={say} />)}
      {clean.length > 0 && <div className="text-xs text-muted">Looked for and not found: {clean.map((g) => g.title.toLowerCase()).join(', ')}.</div>}
      {skipped.map((g) => <div key={g.id} className="text-xs text-muted"><span className="font-medium">{g.title}</span> was not looked at. {g.skipped}</div>)}
    </div>
  )
}

function Group({ g, engine, conn, openTab, openObject, say }) {
  const [query, setQuery] = useState(false)
  const single = !/^(SCAN 0|\{"aggregate": "<)/.test(g.statement) // the others take several commands
  // MongoDB's is shell text, which a query tab may not read: it is copied instead.
  const shell = engine === 'mongodb'
  return (
    <section className="rounded-lg border">
      <div className="border-b px-3 py-2">
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-sm font-semibold">{g.title}</span>
          <span className="text-xs tabular-nums text-muted">{g.count}{g.more ? ' or more' : ''}</span>
          <div className="flex-1" />
          <button className="text-xs text-primary hover:underline" aria-expanded={query} onClick={() => setQuery((v) => !v)}>Show the query</button>
        </div>
        <p className="mt-1 text-xs text-muted">{g.why}</p>
        {query && (
          <div className="mt-2">
            <pre className="max-h-48 overflow-auto rounded-md bg-surface2 p-2 font-mono text-[11px]">{g.statement}</pre>
            {single && <button className="mt-1 text-xs text-primary hover:underline" onClick={() => openTab(tabFor(engine, conn.id, g.database, g.title, g.statement))}>Open in a query tab</button>}
          </div>
        )}
      </div>
      <ul className="divide-y">
        {g.notes.map((n, i) => (
          <li key={i} className="px-3 py-2 text-xs">
            <div className="flex flex-wrap items-start gap-2">
              <span className="min-w-0 flex-1">{n.text}</span>
              {n.object && <button className="text-primary hover:underline" onClick={() => openObject(conn, n.object)}>Open {n.object.name}</button>}
            </div>
            {n.fix && (
              <div className="mt-1 flex items-start gap-2">
                <code className="min-w-0 flex-1 whitespace-pre-wrap break-all rounded bg-surface2 px-1.5 py-1 font-mono text-[11px]">{n.fix}</code>
                <button className="shrink-0 py-1 text-muted hover:text-fg" onClick={async () => { await copyText(n.fix); say('Copied.') }}>Copy</button>
                {!shell && <button className="shrink-0 py-1 text-primary hover:underline" title="Opens in a query tab. It is not run."
                  onClick={() => openTab(tabFor(engine, conn.id, g.database, g.title, n.fix))}>Open, not run</button>}
              </div>
            )}
          </li>
        ))}
      </ul>
      {g.count > g.notes.length && <div className="border-t px-3 py-1.5 text-xs text-muted">The first {g.notes.length} are shown.</div>}
      {g.fixNote && <div className="border-t px-3 py-1.5 text-xs text-muted">{g.fixNote}</div>}
    </section>
  )
}
