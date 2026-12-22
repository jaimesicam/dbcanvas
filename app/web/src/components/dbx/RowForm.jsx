// RowForm fills in a new row, or changes several columns of one, as a form. What it gives joins the
// tab's staged changes, where it is shown as a statement with the others before anything is written.
import { useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Button, inputCls } from '../ui.jsx'
import { isBinary, isNull } from '../../lib/dbxApi.js'
import { clientText } from '../../lib/dbxText.js'
import { editKind } from '../../lib/dbxEdit.js'
import { CellBody, OddEdit } from './CellParts.jsx'
import { computed } from './Staging.jsx'

export function RowForm({ state, onClose }) {
  const { mode, tab, conn, detail, row, columns, stage } = state
  const made = new Set(computed(detail, conn.engine))
  const cols = ((detail && detail.columns) || []).filter((c) => !made.has(c.name))
  const at = (name) => (row && columns ? columns.findIndex((c) => c.name === name) : -1)
  // Text for a column that is text, the value itself for bytes, bits and shapes, null for NULL.
  const [values, setValues] = useState(() => Object.fromEntries(cols.filter((c) => mode === 'update' && at(c.name) >= 0).map((c) => {
    const v = row[at(c.name)]
    return [c.name, isNull(v) ? null : isBinary(v) ? v : clientText(v, columns[at(c.name)], conn.engine)]
  })))
  const [open, setOpen] = useState('')
  const put = (name, v) => setValues((s) => ({ ...s, [name]: v }))
  const clear = (name) => setValues((s) => { const n = { ...s }; delete n[name]; return n })
  const some = Object.keys(values).length > 0
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div role="dialog" aria-label={mode === 'insert' ? 'New row' : 'Edit row'} className="flex max-h-[85vh] w-full max-w-2xl flex-col rounded-xl border bg-surface shadow-2xl" onMouseDown={(e) => e.stopPropagation()}>
        <div className="flex items-center justify-between border-b px-4 py-2.5">
          <h3 className="text-sm font-semibold">{mode === 'insert' ? 'New row' : 'Edit row'}<span className="ml-2 font-normal text-muted">{tab.object ? tab.object.ref.name : ''}</span></h3>
          <Button aria-label="Close" size="sm" variant="ghost" onClick={onClose}><Icon.Close size={14} /></Button>
        </div>
        <div className="min-h-0 flex-1 space-y-2 overflow-auto p-4">
          {cols.map((c) => {
            const v = values[c.name]
            const kind = editKind(c.type, conn.engine, v)
            const i = at(c.name)
            const col = i >= 0 ? columns[i] : { name: c.name, databaseType: c.type }
            return (
              <div key={c.name} className="flex items-start gap-2">
                <span className="w-40 shrink-0 truncate pt-1 text-xs" title={`${c.name} ${c.type}`}>{c.name}<span className="block truncate text-[10px] text-muted">{c.type}</span></span>
                <div className="min-w-0 flex-1">
                  {kind === 'text' ? (
                    <input aria-label={c.name} value={v ?? ''} disabled={v === null} placeholder={v === null ? 'NULL' : c.default || ''} onChange={(e) => put(c.name, e.target.value)} className={`${inputCls} py-1 font-mono text-xs disabled:opacity-40`} />
                  ) : open === c.name ? (
                    <OddEdit kind={kind} value={v} type={c.type} col={col} nullable={false} onCancel={() => setOpen('')} onSave={(x) => { put(c.name, x); setOpen('') }} />
                  ) : (
                    <button type="button" disabled={v === null} onClick={() => setOpen(c.name)} className="w-full truncate rounded-md border bg-bg px-2 py-1 text-left font-mono text-xs hover:bg-surface2 disabled:opacity-40">
                      {v === undefined ? <span className="font-sans text-muted">{{ hex: 'Type bytes or pick a file…', bits: 'Type the bits…', wkt: 'Type the shape…' }[kind]}</span> : <CellBody value={v} col={col} engine={conn.engine} />}
                    </button>
                  )}
                </div>
                <label className="flex shrink-0 items-center gap-1 pt-1 text-[11px] text-muted" title="NULL is not the same as empty text.">
                  <input type="checkbox" checked={v === null} disabled={!c.nullable} onChange={(e) => (e.target.checked ? put(c.name, null) : clear(c.name))} /> NULL
                </label>
              </div>
            )
          })}
          <p className="pt-2 text-xs text-muted">{mode === 'insert' ? 'A column left empty takes its default. ' : ''}The row joins the staged changes. Nothing is written until you review and apply them.</p>
        </div>
        <div className="flex items-center justify-end gap-2 border-t px-4 py-2.5">
          <Button size="sm" variant="subtle" onClick={onClose}>Cancel</Button>
          <Button size="sm" onClick={() => { stage(values); onClose() }} disabled={!some} why="Fill in at least one column.">Stage {mode === 'insert' ? 'the new row' : 'the changes'}</Button>
        </div>
      </div>
    </div>
  )
}
