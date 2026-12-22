// Find: an object, a column or code by name or text, across the databases of one connection or of
// many. Opened from Schema, and over any page of the Explorer with ⌘P (FindDialog).
import { useEffect, useRef, useState } from 'react'
import { Icon } from '../../Icons.jsx'
import { Badge, Button, inputCls } from '../../ui.jsx'
import { ENGINE_LABEL, KIND_ICON } from '../../../lib/dbxApi.js'
import { Queries } from '../Queries.jsx'
import { isEntry } from './connections.js'
import { errText, schemaApi } from './api.js'

const AT_ONCE = 3 // connections searched at the same time

const KINDS = [
  ['tables', 'Tables', ['table', 'collection']],
  ['views', 'Views', ['view', 'matview', 'dictionary']],
  ['columns', 'Columns', ['column', 'field']],
  ['code', 'Routines and triggers', ['function', 'procedure', 'trigger', 'event']],
  ['other', 'Indexes, constraints and sequences', ['index', 'constraint', 'sequence']],
  ['keys', 'Keys', ['key']],
]
export const groupHits = (hits) => KINDS.map(([id, label, kinds]) => ({ id, label, hits: hits.filter((h) => kinds.includes(h.kind)) })).filter((g) => g.hits.length)

// openRef is the object a hit opens: a column, an index or a trigger opens its table; code on its
// own opens nothing, it is read in place.
export function openRef(h, engine) {
  const at = { database: h.database, schema: h.schema || '' }
  if (h.table) return { ...at, name: h.table, kind: h.kind === 'field' || engine === 'mongodb' ? 'collection' : 'table' }
  if (['table', 'view', 'matview', 'collection', 'key', 'sequence'].includes(h.kind)) return { ...at, name: h.name, kind: h.kind }
  return null
}

// scopeConns is which connections a search asks.
export const scopeConns = (scope, conn, conns) => (scope === 'one' ? [conn].filter(Boolean) : scope === 'entry' ? conns.filter(isEntry) : conns)

export function FindPane({ conn, conns, openObject, onOpened, autoFocus = false }) {
  const [q, setQ] = useState('')
  const [scope, setScope] = useState(conn ? 'one' : 'entry')
  const [code, setCode] = useState(false)
  const [system, setSystem] = useState(false)
  const [got, setGot] = useState(null) // {term, list: [{conn, state, hits, more, notes, error}]}
  const run = useRef(0)
  const input = useRef(null)
  useEffect(() => { if (autoFocus) input.current?.focus() }, [autoFocus])

  const term = q.trim()
  const targets = scopeConns(conn ? scope : scope === 'one' ? 'entry' : scope, conn, conns)
  const search = async () => {
    if (term.length < 2 || !targets.length) return
    run.current += 1
    const mine = run.current
    setGot({ term, list: targets.map((c) => ({ conn: c, state: 'waiting' })) })
    const put = (i, v) => { if (run.current === mine) setGot((g) => ({ ...g, list: g.list.map((x, k) => (k === i ? { ...x, ...v } : x)) })) }
    let next = 0
    const worker = async () => {
      while (next < targets.length && run.current === mine) {
        const i = next
        next += 1
        put(i, { state: 'searching' })
        try {
          const d = await schemaApi.find(targets[i].id, { q: term, code: code ? '1' : '', system: system ? '1' : '' })
          put(i, d.error ? { state: 'failed', error: errText(d.error) } : { state: 'done', ...d })
        } catch (e) { put(i, { state: 'failed', error: e.message }) }
      }
    }
    await Promise.all(Array.from({ length: AT_ONCE }, worker))
  }
  // One connection is asked while typing; many only when told to.
  const live = !!conn && scope === 'one'
  const latest = useRef(search)
  latest.current = search
  useEffect(() => {
    if (!live || term.length < 2) { if (!term) { run.current += 1; setGot(null) } return undefined }
    const t = setTimeout(() => latest.current(), 350)
    return () => clearTimeout(t)
  }, [term, code, system, live, conn && conn.id]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => () => { run.current += 1 }, [])

  const open = (c, h) => {
    const ref = openRef(h, c.engine)
    if (!ref) return
    openObject(c, ref)
    onOpened?.()
  }
  return (
    <div className="flex h-full min-h-0 flex-col">
      <form className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-2 text-xs" onSubmit={(e) => { e.preventDefault(); search() }}>
        <input ref={input} aria-label="Find an object" value={q} onChange={(e) => setQ(e.target.value)} placeholder="Table, column, field, routine or key…" className={`${inputCls} w-64 py-1 text-xs`} />
        <select aria-label="Where to look" value={conn ? scope : scope === 'one' ? 'entry' : scope} onChange={(e) => { setScope(e.target.value); setGot(null) }} className={`${inputCls} w-auto max-w-[260px] py-1 text-xs`}>
          {conn && <option value="one">{conn.label}</option>}
          <option value="entry">Every entry point ({scopeConns('entry', conn, conns).length})</option>
          <option value="all">Every connection ({conns.length})</option>
        </select>
        <label className="flex items-center gap-1.5 text-muted" title="Also look inside routines, triggers, events and view definitions"><input type="checkbox" checked={code} onChange={(e) => setCode(e.target.checked)} /> In code</label>
        <label className="flex items-center gap-1.5 text-muted" title="Also look in the server's own databases and schemas"><input type="checkbox" checked={system} onChange={(e) => setSystem(e.target.checked)} /> System objects</label>
        <Button size="sm" type="submit" disabled={term.length < 2 || !targets.length} why={targets.length ? 'Type at least two characters.' : 'There is no connection to search.'}>Find</Button>
      </form>
      <div className="min-h-0 flex-1 overflow-auto p-3">
        {!got && <p className="text-xs text-muted">Looks in every database of the connection, for names that contain the text. The case of letters does not matter.</p>}
        {got && <FindResults got={got} open={open} />}
      </div>
    </div>
  )
}

export function FindResults({ got, open }) {
  const busy = got.list.filter((x) => x.state === 'waiting' || x.state === 'searching').length
  const total = got.list.reduce((n, x) => n + (x.hits || []).length, 0)
  const quiet = got.list.filter((x) => x.state === 'done' && !x.hits.length)
  const many = got.list.length > 1
  return (
    <div className="space-y-3 text-xs">
      <p role="status" className="text-muted">
        {busy ? `Searching${many ? `, ${busy} of ${got.list.length} connections to go` : ''}…` : total ? `${total} found for “${got.term}”.` : `Nothing holds “${got.term}”.`}
      </p>
      {got.list.filter((x) => x.error || (x.hits || []).length > 0 || (!many && (x.notes || []).length > 0)).map((x) => (
        <section key={x.conn.id} aria-label={x.conn.label}>
          {many && (
            <h3 className="mb-1 flex items-center gap-1.5 font-semibold">{x.conn.label} <span className="font-normal text-muted">{x.conn.stackName}</span> <Badge>{ENGINE_LABEL[x.conn.engine] || x.conn.engine}</Badge></h3>
          )}
          {x.error && <p className="text-danger">Could not search: {x.error}</p>}
          {groupHits(x.hits || []).map((g) => (
            <div key={g.id} className="mb-2">
              <h4 className="mb-0.5 text-[11px] font-semibold text-muted">{g.label}</h4>
              <ul>{g.hits.map((h, i) => <Hit key={i} h={h} term={got.term} open={() => open(x.conn, h)} />)}</ul>
            </div>
          ))}
          {x.more && <p className="text-muted">There is more than is listed. Type more of the name to narrow it.</p>}
          {(x.notes || []).map((n) => <p key={n} className="text-muted">{n}</p>)}
          <Queries list={x.queries} more={x.queriesMore} conn={x.conn} />
        </section>
      ))}
      {many && !busy && quiet.length > 0 && total > 0 && <p className="text-muted">Nothing on {quiet.map((x) => x.conn.label).join(', ')}.</p>}
    </div>
  )
}

function Marked({ text, term }) {
  const i = text.toLowerCase().indexOf(term.toLowerCase())
  if (i < 0) return text
  return <>{text.slice(0, i)}<mark className="rounded-sm bg-warning/30 text-inherit">{text.slice(i, i + term.length)}</mark>{text.slice(i + term.length)}</>
}

function Hit({ h, term, open }) {
  const [full, setFull] = useState(false)
  const Ico = Icon[KIND_ICON[h.kind]] || Icon[{ column: 'Text', field: 'Text', index: 'Key', constraint: 'Link', event: 'Timeline' }[h.kind]] || Icon.File
  const ref = openRef(h)
  return (
    <li className="rounded px-1.5 py-1 hover:bg-surface2/60">
      <div className="flex items-center gap-2">
        <Ico size={12} className="shrink-0 text-muted" />
        <button type="button" onClick={ref ? open : () => setFull(!full)} title={ref ? `Open ${ref.name}` : 'Show the code'} className="min-w-0 truncate text-left hover:underline">
          <span className="text-muted">{[h.database, h.schema, h.table].filter(Boolean).join('.')}.</span>
          <span className="font-medium"><Marked text={h.name} term={term} /></span>
        </button>
        <span className="min-w-0 truncate font-mono text-[10px] text-muted">{h.kind === 'column' || h.kind === 'field' || h.kind === 'constraint' ? h.detail : [h.kind, h.detail].filter(Boolean).join(' · ')}</span>
        <span className="flex-1" />
        {h.code && <button type="button" aria-expanded={full} onClick={() => setFull(!full)} className="shrink-0 text-primary hover:underline">{full ? 'Hide code' : 'Show code'}</button>}
      </div>
      {h.text && !full && <p className="ml-5 truncate font-mono text-[11px] text-muted">{h.line}: <Marked text={h.text} term={term} /></p>}
      {full && (
        <pre className="ml-5 mt-1 max-h-80 overflow-auto rounded-md border bg-bg p-2 font-mono text-[11px] leading-relaxed">
          {h.code.split('\n').map((ln, i) => <div key={i} className={i + 1 === h.line ? 'bg-warning/10' : ''}><Marked text={ln || ' '} term={term} /></div>)}
        </pre>
      )}
    </li>
  )
}

export function FindDialog({ onClose, ...props }) {
  const root = useRef(null)
  useEffect(() => {
    const back = document.activeElement
    return () => back?.focus?.()
  }, [])
  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center bg-black/40 p-4 pt-[10vh]" onMouseDown={onClose}>
      <div ref={root} role="dialog" aria-modal="true" aria-label="Find an object" onMouseDown={(e) => e.stopPropagation()}
        onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); onClose() } }}
        className="flex h-[65vh] w-full max-w-3xl flex-col overflow-hidden rounded-xl border bg-surface shadow-2xl">
        <div className="flex shrink-0 items-center justify-between px-3 pt-2.5">
          <h2 className="text-sm font-semibold">Find an object</h2>
          <button type="button" aria-label="Close" onClick={onClose} className="rounded p-1 text-muted hover:text-fg"><Icon.Close size={13} /></button>
        </div>
        <div className="min-h-0 flex-1"><FindPane {...props} autoFocus onOpened={onClose} /></div>
      </div>
    </div>
  )
}
