// What a table's Overview says beyond its catalogue entry: the schema notes that are about it, and its
// place among the tables it references and is referenced by. members/TableMembers.jsx has the same
// table on every member.
import { useEffect, useMemo, useState } from 'react'
import { Button } from '../ui.jsx'
import { request } from '../../lib/dbxApi.js'
import { Queries } from './Queries.jsx'
import { Scene } from './schema/Picture.jsx'
import { errText, schemaApi } from './schema/api.js'
import { layoutSchema, neighbourhood } from './schema/layout.js'
import { NoteGroups } from './SchemaNotes.jsx'
import { showInPicture } from './SchemaPane.jsx'

const NOTED = { mysql: 'table', postgres: 'table', mongodb: 'collection', valkey: 'key' }
const MOST = 14 // tables a small picture holds

const Part = ({ title, action, children }) => (
  <section className="mt-4" aria-label={title}>
    <div className="mb-1 flex items-center gap-3"><h3 className="text-xs font-semibold text-muted">{title}</h3>{action}</div>
    {children}
  </section>
)

export function ObjectExtras({ objRef: given, conn, runAs = '', openTab, openObject, goPage, say }) {
  if (!conn || NOTED[conn.engine] !== given.kind) return null
  const objRef = conn.engine === 'postgres' && !given.schema ? { ...given, schema: 'public' } : given
  const at = [conn.id, objRef.database, objRef.schema, objRef.name].join('/')
  return (
    <>
      <TableNotes key={`n${at}${runAs}`} objRef={objRef} conn={conn} runAs={runAs} openTab={openTab} openObject={openObject} say={say} />
      {conn.engine !== 'valkey' && <Neighbours key={`p${at}${runAs}`} objRef={objRef} conn={conn} runAs={runAs} openObject={openObject} goPage={goPage} say={say} />}
    </>
  )
}

// useAsked reads once when it is told to, or at once.
function useAsked(read, atOnce) {
  const [state, setState] = useState(atOnce ? { busy: true } : null)
  const [go, setGo] = useState(atOnce ? 1 : 0)
  useEffect(() => {
    if (!go) return undefined
    let live = true
    setState({ busy: true })
    read().then((d) => live && setState(d.error ? { error: errText(d.error) } : { d })).catch((e) => live && setState({ error: e.message }))
    return () => { live = false }
  }, [go]) // eslint-disable-line react-hooks/exhaustive-deps
  return [state, () => setGo((n) => n + 1)]
}

export function TableNotes({ objRef, conn, runAs = '', openTab, openObject, say, initial = null }) {
  // The catalogue answers at once. MongoDB and Valkey are read by samples, which is asked for.
  const [state, look] = useAsked(() => request('GET', `/api/dbexplorer/connections/${encodeURIComponent(conn.id)}/schemanotes?${new URLSearchParams({ database: objRef.database, schema: objRef.schema || '', table: objRef.name, ...(runAs ? { runAs } : {}) })}`),
    !initial && ['mysql', 'postgres'].includes(conn.engine))
  const s = initial ? { d: initial } : state
  const groups = s && s.d ? s.d.groups.filter((g) => g.notes.length) : []
  return (
    <Part title="Worth a look" action={s && s.d ? <button type="button" className="text-xs text-primary hover:underline" onClick={look}>Look again</button> : null}>
      {!s && <Button size="sm" variant="subtle" onClick={look} title="Reads a sample of the data as well as the catalogue">Look it over</Button>}
      {s && s.busy && <p role="status" className="text-xs text-muted">Looking…</p>}
      {s && s.error && <p className="text-xs text-danger">{s.error}</p>}
      {s && s.d && !groups.length && <p className="text-xs text-muted">Nothing found about this {objRef.kind} by the {s.d.groups.filter((g) => !g.skipped).length} checks that ran.</p>}
      {groups.length > 0 && <div className="-mx-3"><NoteGroups groups={groups} engine={conn.engine} conn={conn} openTab={openTab} openObject={openObject} say={say} /></div>}
    </Part>
  )
}

// near is the part of the catalogue a small picture shows: the table, and what is one step away.
export function near(cat, id) {
  const all = neighbourhood(id, cat.refs, 1)
  const keep = new Set([id, ...[...all].filter((x) => x !== id).slice(0, MOST - 1)])
  return { tables: cat.tables.filter((t) => keep.has(t.id)), refs: cat.refs.filter((r) => keep.has(r.from) && keep.has(r.to) && (r.from === id || r.to === id)), more: all.size - keep.size }
}

export function Neighbours({ objRef, conn, runAs = '', openObject, goPage, say, initial = null }) {
  const [state, look] = useAsked(() => schemaApi.catalog(conn.id, { database: objRef.database, schema: objRef.schema || '', focus: objRef.name, ...(runAs ? { runAs } : {}) }), !initial && conn.engine !== 'mongodb')
  const s = initial ? { d: initial } : state
  const cat = s && s.d
  const got = useMemo(() => (cat ? near(cat, objRef.name) : null), [cat, objRef.name])
  const lay = useMemo(() => (got && got.refs.length ? layoutSchema(got.tables, got.refs, 'names') : null), [got])
  const whole = () => { showInPicture(conn, { database: objRef.database, schema: objRef.schema || '' }, objRef.name); goPage('schema') }
  const guess = !!got && got.refs.some((r) => r.guess)
  return (
    <Part title="Its place in the picture" action={cat ? <button type="button" className="text-xs text-primary hover:underline" onClick={whole}>Open in the picture</button> : null}>
      {!s && <Button size="sm" variant="subtle" onClick={look} title="Reads a sample of every collection, and guesses references from field names">Draw what it relates to</Button>}
      {s && s.busy && <p role="status" className="text-xs text-muted">Reading…</p>}
      {s && s.error && <p className="text-xs text-danger">{s.error}</p>}
      {got && !lay && <p className="text-xs text-muted">{conn.engine === 'mongodb' ? 'No field here looks like a reference, and none elsewhere looks like one to it.' : 'No foreign key leads to or from this table.'}</p>}
      {lay && (
        <div className="overflow-auto rounded-lg border bg-bg p-3">
          <svg width={Math.min(lay.w + 4, 900)} viewBox={`-2 -2 ${lay.w + 4} ${lay.h + 4}`} style={{ maxWidth: '100%', maxHeight: 280 }} role="group" aria-label={`${objRef.name} and the ${got.tables.length - 1} tables around it`}>
            <Scene lay={lay} sel={objRef.name} near={null} onSelect={(id) => { const t = got.tables.find((x) => x.id === id); if (t && !t.outside && id !== objRef.name) openObject(conn, { database: objRef.database, schema: t.schema || objRef.schema || '', name: t.name, kind: t.kind }) }} onOpen={() => {}} onFocus={() => {}} />
          </svg>
          <p className="mt-1 text-[11px] text-muted">Click a table to open it. The arrow points at the table referenced.{guess ? ' Dashed lines are guesses from field names.' : ''}{got.more > 0 ? ` ${got.more} more are in the whole picture.` : ''}</p>
        </div>
      )}
      {cat && <div className="mt-1"><Queries list={cat.queries} more={cat.queriesMore} conn={conn} database={objRef.database} say={say} /></div>}
    </Part>
  )
}
