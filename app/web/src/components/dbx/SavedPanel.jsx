// Saved queries: a list in folders, the dialog that saves or changes one, and the way from one to a
// check of your own (ChecksPane.jsx takes the draft).
import { useMemo, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../Icons.jsx'
import { Button, ConfirmButton, EngineChip, inputCls } from '../ui.jsx'
import { ENGINE_LABEL } from '../../lib/dbxApi.js'
import { applyParams, paramLiteral, paramsIn } from '../../lib/dbxParams.js'
import { stripVertical } from '../../lib/dbxText.js'

// savedTab is a saved query as a tab's fields, on the connection in use when it is of its engine.
export function savedTab(q, conn) {
  const on = conn && conn.engine === q.engine
  return {
    ...(q.engine === 'mongodb' || q.engine === 'valkey' ? { command: q.statement } : { sql: q.statement }),
    connectionId: on ? conn.id : '', database: q.database || '', schema: q.schema || '', title: q.name,
    ...(q.params ? { params: q.params } : {}), ...(q.paramTypes ? { paramTypes: q.paramTypes } : {}),
  }
}

// savedDraft is what a tab saves: its statement, and the values of the parameters in it.
export function savedDraft(tab, conn) {
  const engine = conn ? conn.engine : ''
  const statement = (engine === 'mongodb' || engine === 'valkey' ? tab.command : tab.sql) || tab.sql || tab.command || ''
  const names = paramsIn(statement, engine)
  const pick = (from) => Object.fromEntries(names.filter((n) => (from || {})[n] !== undefined).map((n) => [n, from[n]]))
  return {
    name: tab.title && !/^Query \d+$/.test(tab.title) && tab.title !== (conn && conn.label) ? tab.title : '', folder: '', description: '',
    engine, statement, database: tab.database || '', schema: tab.schema || '',
    ...(names.length ? { params: pick(tab.params), paramTypes: pick(tab.paramTypes) } : {}),
  }
}

// checkDraft is a saved query as the start of a check: the question is its description, and a
// parameter becomes its value, as a check asks for none.
export function checkDraft(q) {
  const sql = q.engine !== 'mongodb' && q.engine !== 'valkey'
  const text = applyParams(q.statement, q.params, { engine: q.engine, types: q.paramTypes })
  return {
    title: q.name, answers: q.description || '', category: '', database: q.database || '', look: '', engine: q.engine || 'mysql',
    statement: sql ? stripVertical(text, q.engine).sql.trim().replace(/;$/, '') : text,
  }
}

// folders groups a list by folder, those without one first.
export function folders(items, term = '') {
  const words = term.toLowerCase().split(/\s+/).filter(Boolean)
  const out = new Map()
  for (const q of items || []) {
    const hay = `${q.name} ${q.folder || ''} ${q.description || ''} ${q.statement}`.toLowerCase()
    if (!words.every((w) => hay.includes(w))) continue
    const f = q.folder || ''
    if (!out.has(f)) out.set(f, [])
    out.get(f).push(q)
  }
  return [...out].sort(([a], [b]) => a.localeCompare(b, undefined, { sensitivity: 'base' }))
}

export function SavedPanel({ items, onOpen, onDelete, onEdit, onPromote }) {
  const [term, setTerm] = useState('')
  const [shut, setShut] = useState(() => new Set())
  const groups = useMemo(() => folders(items, term), [items, term])
  const toggle = (f) => setShut((s) => { const n = new Set(s); if (n.has(f)) n.delete(f); else n.add(f); return n })
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="space-y-1.5 border-b px-2 py-1.5">
        <div className="text-xs font-medium">Saved queries</div>
        {items.length > 5 && <input type="search" aria-label="Search the saved queries" value={term} onChange={(e) => setTerm(e.target.value)} placeholder="Search" className={`${inputCls} w-full py-0.5 text-xs`} />}
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        {!items.length && <p className="p-4 text-xs text-muted">Nothing saved. Press <b>Save</b> above an editor to keep a query.</p>}
        {items.length > 0 && !groups.length && <p className="p-4 text-xs text-muted">No saved query matches.</p>}
        {groups.map(([f, list]) => (
          <div key={f || '/'}>
            {f && (
              <button type="button" aria-expanded={!shut.has(f)} onClick={() => toggle(f)} className="flex w-full items-center gap-1.5 border-b bg-surface2/40 px-2 py-1 text-left text-xs hover:bg-surface2">
                <Icon.Chevron size={11} className={`shrink-0 text-muted transition-transform ${shut.has(f) ? '-rotate-90' : ''}`} /><Icon.Folder size={12} className="shrink-0 text-muted" />
                <span className="min-w-0 flex-1 truncate font-medium">{f.replace(/\//g, ' / ')}</span><span className="tabular-nums text-muted">{list.length}</span>
              </button>
            )}
            {!shut.has(f) && list.map((q) => (
              <div key={q.id} className={`group border-b py-1.5 pr-2 text-xs hover:bg-surface2/60 ${f ? 'pl-5' : 'pl-2'}`}>
                <div className="flex items-center gap-2">
                  <button onClick={() => onOpen(q)} className="min-w-0 flex-1 truncate text-left font-medium hover:underline" title="Open in a tab">{q.name}</button>
                  <EngineChip engine={q.engine}>{ENGINE_LABEL[q.engine] || q.engine}</EngineChip>
                </div>
                {q.description && <p className="mt-0.5 text-[11px] text-muted">{q.description}</p>}
                <div className="mt-0.5 line-clamp-2 break-words font-mono text-[11px] text-muted">{q.statement}</div>
                {q.params && Object.keys(q.params).length > 0 && (
                  <div className="mt-0.5 truncate font-mono text-[11px] text-muted">{Object.entries(q.params).map(([k, v]) => `:${k} = ${paramLiteral(v, (q.paramTypes || {})[k], q.engine)}`).join(', ')}</div>
                )}
                <div className="mt-1 flex flex-wrap items-center gap-1 opacity-0 focus-within:opacity-100 group-hover:opacity-100">
                  {onEdit && <Button size="sm" variant="ghost" onClick={() => onEdit(q)}>Edit</Button>}
                  {onPromote && <Button size="sm" variant="ghost" onClick={() => onPromote(q)} disabled={!['mysql', 'postgres', 'mongodb', 'valkey'].includes(q.engine)} why="Checks are for MySQL, PostgreSQL, MongoDB and Valkey."
                    title="Make a check of it: give it the question it answers and when a row is worth a look">Promote to a check</Button>}
                  <ConfirmButton size="sm" variant="ghost" confirmLabel="Delete it?" onConfirm={() => onDelete(q.id)} aria-label={`Delete the saved query ${q.name}`}>Delete</ConfirmButton>
                </div>
              </div>
            ))}
          </div>
        ))}
      </div>
    </div>
  )
}

// SaveDialog names a query and says where it goes. onSave gets the query; it may throw.
export function SaveDialog({ query, saved = [], onSave, onClose }) {
  const [q, setQ] = useState(query)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const set = (k) => (e) => setQ((x) => ({ ...x, [k]: e.target.value }))
  const known = [...new Set(saved.map((s) => s.folder).filter(Boolean))]
  const names = paramsIn(q.statement, q.engine)
  const why = !(q.name || '').trim() ? 'Give it a name.' : !(q.statement || '').trim() ? 'There is no statement.' : ''
  const save = async (e) => {
    e.preventDefault()
    if (why || busy) return
    setBusy(true); setErr('')
    try { await onSave({ ...q, name: q.name.trim() }); onClose() } catch (x) { setErr(x.message); setBusy(false) }
  }
  const box = (
    <div className="fixed inset-0 z-[9400] flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <form role="dialog" aria-modal="true" aria-label={q.id ? 'Change this saved query' : 'Save this query'} onSubmit={save} onMouseDown={(e) => e.stopPropagation()}
        onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); onClose() } }}
        className="flex max-h-[85vh] w-full max-w-lg flex-col gap-3 overflow-auto rounded-2xl border bg-surface p-5 text-sm shadow-xl">
        <h2 className="text-base font-semibold">{q.id ? 'Change this saved query' : 'Save this query'}</h2>
        <label className="block text-xs"><span className="mb-0.5 block font-medium">Name</span>
          <input autoFocus className={`${inputCls} w-full`} maxLength={200} value={q.name || ''} onChange={set('name')} placeholder="Slow orders by customer" /></label>
        <label className="block text-xs"><span className="mb-0.5 block font-medium">Folder</span>
          <input list="dbx-saved-folders" className={`${inputCls} w-full`} value={q.folder || ''} onChange={set('folder')} placeholder="None" />
          <datalist id="dbx-saved-folders">{known.map((f) => <option key={f} value={f} />)}</datalist>
          <span className="text-muted">A / makes one inside another: Shop/Orders.</span></label>
        <label className="block text-xs"><span className="mb-0.5 block font-medium">What it is for</span>
          <input className={`${inputCls} w-full`} maxLength={500} value={q.description || ''} onChange={set('description')} /></label>
        <label className="block text-xs"><span className="mb-0.5 block font-medium">Statement</span>
          <textarea className={`${inputCls} h-32 w-full font-mono text-xs`} spellCheck={false} value={q.statement || ''} onChange={set('statement')} /></label>
        {names.length > 0 && (
          <fieldset className="text-xs">
            <legend className="mb-0.5 font-medium">Parameters</legend>
            <p className="mb-1 text-muted">Kept with the query. A tab opened from it starts with these.</p>
            <div className="flex flex-wrap gap-2">
              {names.map((n) => (
                <label key={n} className="flex items-center gap-1"><span className="font-mono text-warning">:{n}</span>
                  <input aria-label={`Value of ${n}`} value={(q.params || {})[n] ?? ''} onChange={(e) => setQ((x) => ({ ...x, params: { ...x.params, [n]: e.target.value } }))} className={`${inputCls} w-28 py-0.5 font-mono text-xs`} /></label>
              ))}
            </div>
          </fieldset>
        )}
        {err && <p role="alert" className="text-xs text-danger">Not saved: {err}</p>}
        <div className="flex justify-end gap-2">
          <Button size="sm" variant="outline" type="button" onClick={onClose}>Cancel</Button>
          <Button size="sm" type="submit" disabled={!!why || busy} why={why || 'Saving.'}>Save</Button>
        </div>
      </form>
    </div>
  )
  return typeof document === 'undefined' ? box : createPortal(box, document.body)
}
