// MongoEditor: MongoDB shell text, with the builder that writes it beside it, and PipelineView,
// an aggregation run one more stage at a time. The text is what runs (tab.command, read on the
// server by app/dexsuggest_shell.go); the builder's fields are tab.mongo.
import { useEffect, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Button, inputCls } from '../ui.jsx'
import { dbxApi, fmtDuration, fmtNumber } from '../../lib/dbxApi.js'
import { mongoStatements } from '../../lib/dbxTokens.js'
import { applyParams, missingParams } from '../../lib/dbxParams.js'
import { mongoText } from '../../lib/dbxMongo.js'
import { CodeEditor } from './CodeEditor.jsx'
import { setLayout, useLayout } from './schema/useLayout.js'
import { keyIs } from '../../lib/dbxKeys.js'
import { nameSource } from './editor/source.js'
import { errorSpot } from './editor/mark.js'

const OPS = ['find', 'aggregate', 'count', 'distinct', 'indexes', 'stats', 'command']
const textOf = (tab) => tab.command || (tab.mongo && tab.mongo.collection ? mongoText(tab.mongo) : '')

export function MongoEditor({ tab, conn, patch, onRun, selRef, onOpenName }) {
  const api = useRef(null)
  const open = useLayout().builder
  const text = tab.command || ''
  if (selRef) {
    selRef.current = () => (api.current ? api.current.piece().sql : '')
    selRef.current.piece = () => (api.current ? api.current.piece() : { sql: '', at: 0 })
  }
  const onKey = (e) => {
    if (keyIs(e, 'run')) { e.preventDefault(); onRun() }
    if (keyIs(e, 'runAt')) { e.preventDefault(); const p = api.current.piece(true); if (p.sql) onRun(p) }
  }
  return (
    <div className="flex h-full min-h-0">
      <div className="relative min-w-0 flex-1">
        <CodeEditor ariaLabel="MongoDB shell statements" api={api} language="mongodb" conn={conn} database={tab.database}
          value={text} onChange={(command) => patch({ command })} onKeyDown={onKey} mark={errorSpot(tab, text)}
          onRunStatement={(sql, at) => onRun({ sql, at })} onOpenName={onOpenName}
          placeholder={'db.orders.find({status: "paid"}).sort({at: -1}).limit(20)\ndb.orders.aggregate([{$group: {_id: "$status", n: {$sum: 1}}}])\n\n⌘/Ctrl+Enter to run   ⌘/Ctrl+Shift+Enter to run the statement at the cursor'} />
        <button onClick={() => setLayout({ builder: !open })} aria-expanded={open} className="absolute bottom-2 right-3 rounded border bg-surface/90 px-1.5 py-0.5 text-[10px] hover:bg-surface2">
          {open ? 'Hide builder' : 'Builder'}
        </button>
      </div>
      {open && <Builder tab={tab} conn={conn} patch={patch} write={(t) => { if (api.current) api.current.replace(t) }} onRun={onRun} />}
    </div>
  )
}

function Builder({ tab, conn, patch, write, onRun }) {
  const m = tab.mongo
  const [colls, setColls] = useState([])
  useEffect(() => {
    if (!conn || !tab.database) { setColls([]); return undefined }
    let live = true
    nameSource(conn.id).tables(tab.database, '', '').then((l) => { if (live) setColls(l.map((x) => x.name)) })
    return () => { live = false }
  }, [conn && conn.id, tab.database]) // eslint-disable-line react-hooks/exhaustive-deps
  const set = (p) => patch({ mongo: { ...m, ...p } })
  const ready = m.operation === 'command' || !!(m.collection || '').trim()
  const go = () => { if (ready) write(mongoText(m)) }
  const area = (label, k, rows, placeholder, wide) => (
    <label className={`block ${wide ? 'col-span-2' : ''}`}>
      <span className="text-[10px] uppercase tracking-wide text-muted">{label}</span>
      <textarea value={m[k] || ''} onChange={(e) => set({ [k]: e.target.value })} rows={rows} spellCheck={false} placeholder={placeholder}
        className="ui-input w-full rounded-md border bg-bg p-1.5 font-mono text-xs outline-none focus:border-primary" />
    </label>
  )
  return (
    <div className="w-[340px] shrink-0 overflow-auto border-l bg-surface2/20 p-2 text-xs"
      onKeyDown={(e) => { if (keyIs(e, 'run') && ready) { e.preventDefault(); go(); onRun({ sql: mongoText(m), at: 0 }) } }}>
      <div className="mb-1.5 flex items-center gap-1.5">
        <input aria-label="Collection" list={`colls-${tab.key}`} value={m.collection} onChange={(e) => set({ collection: e.target.value })}
          placeholder="collection" disabled={m.operation === 'command'} className={`${inputCls} min-w-0 flex-1 py-1 text-xs`} />
        <datalist id={`colls-${tab.key}`}>{colls.map((c) => <option key={c} value={c} />)}</datalist>
        <Button size="sm" variant="subtle" onClick={go} disabled={!ready} why="Name a collection first." title="Put this statement in the editor, in place of what is there. Undo brings it back.">Write it</Button>
      </div>
      <div className="mb-1.5 flex flex-wrap gap-0.5 rounded-lg border p-0.5">
        {OPS.map((op) => (
          <button key={op} onClick={() => set({ operation: op })} aria-pressed={m.operation === op}
            className={`rounded px-1.5 py-0.5 text-[11px] ${m.operation === op ? 'bg-primary/15 text-primary' : 'text-muted hover:bg-surface2'}`}>{op}</button>
        ))}
      </div>
      {m.operation === 'aggregate' ? area('Pipeline', 'pipeline', 6)
        : m.operation === 'command' ? area('Command document', 'filter', 5, '{ serverStatus: 1 }')
          : ['indexes', 'stats'].includes(m.operation) ? null
            : (
              <div className="grid grid-cols-2 gap-1.5">
                {m.operation === 'distinct' && area('Field', 'field', 1, 'status', true)}
                {area('Filter', 'filter', 3, '{ status: "active" }', true)}
                {m.operation === 'find' && area('Projection', 'projection', 2, '{ _id: 0, name: 1 }')}
                {m.operation === 'find' && area('Sort', 'sort', 2, '{ createdAt: -1 }')}
              </div>
            )}
    </div>
  )
}

// PipelineView: what an aggregation has after each of its stages. Runs only when asked.
export function PipelineView({ tab, conn }) {
  const text = textOf(tab)
  const all = mongoStatements(text).map((b) => text.slice(b.start, b.end)).filter((s) => /\.\s*aggregate\s*\(/.test(s))
  const [which, setWhich] = useState(0)
  const [state, setState] = useState({})
  const live = useRef(true)
  useEffect(() => { live.current = true; return () => { live.current = false } }, [])
  const stmt = all[Math.min(which, all.length - 1)]
  const none = missingParams(stmt || '', tab.params, tab.paramTypes, 'mongodb')
  const go = async () => {
    setState({ busy: true })
    try {
      const d = await dbxApi.pipeline(conn.id, { database: tab.database, command: applyParams(stmt, tab.params, { engine: 'mongodb', types: tab.paramTypes }), runAs: tab.runAs || '' })
      if (live.current) setState({ of: stmt, stages: d.stages, error: d.error && (d.error.display || d.error.message) })
    } catch (e) {
      if (live.current) setState({ of: stmt, error: e.message })
    }
  }
  return (
    <div className="h-full overflow-auto p-3 text-xs">
      <div className="flex flex-wrap items-center gap-2">
        {all.length > 1 && (
          <select aria-label="Aggregation" value={which} onChange={(e) => setWhich(Number(e.target.value))} className={`${inputCls} w-auto max-w-[320px] py-1 text-xs`}>
            {all.map((s, i) => <option key={i} value={i}>{s.replace(/\s+/g, ' ').slice(0, 70)}</option>)}
          </select>
        )}
        <Button size="sm" variant="primary" onClick={go} disabled={!stmt || !conn || state.busy || none.length > 0} why={state.busy ? 'Running.' : none.length ? 'Give the parameters their values first.' : 'Write an aggregate first: db.orders.aggregate([…])'}>
          <Icon.Play size={12} /> {state.busy ? 'Running…' : 'Run stage by stage'}
        </Button>
        <span className="text-muted">Runs the pipeline once per stage, twice each: to count, and for five documents. $out and $merge are not run.</span>
      </div>
      {state.error && <p role="alert" className="mt-3 whitespace-pre-wrap font-mono text-danger">{state.error}</p>}
      {state.stages && state.of !== stmt && <p className="mt-3 text-warning">The text has changed since these stages ran.</p>}
      {state.stages && <Stages stages={state.stages} />}
    </div>
  )
}

export function Stages({ stages }) {
  if (!stages.length) return <p className="mt-3 text-muted">This pipeline has no stages.</p>
  return (
    <ol className="mt-3 space-y-2">
      {stages.map((s, i) => {
        const before = i ? stages[i - 1].count : null
        return (
          <li key={i} className="rounded-lg border">
            <div className="flex flex-wrap items-center gap-2 border-b bg-surface2/40 px-2 py-1">
              <span className="text-muted">{i + 1}</span>
              <span className="font-mono font-medium text-primary">{s.name}</span>
              <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-muted" title={s.text}>{s.text}</span>
              {s.count != null && (
                <span className="tabular-nums">
                  {fmtNumber(s.count)} document{s.count === 1 ? '' : 's'}
                  {before != null && before !== s.count && <span className="text-muted"> from {fmtNumber(before)}</span>}
                </span>
              )}
              {s.ms > 0 && <span className="tabular-nums text-muted">{fmtDuration(s.ms)}</span>}
            </div>
            {s.note && <p className="px-2 py-1.5 text-muted">{s.note}</p>}
            {s.error && <p role="alert" className="px-2 py-1.5 font-mono text-danger">{s.error.display || s.error.message}</p>}
            {(s.documents || []).length > 0 && (
              <div className="max-h-40 overflow-auto p-2 font-mono text-[11px]">
                {s.documents.map((d, k) => <div key={k} className="truncate" title={JSON.stringify(d, null, 2)}>{JSON.stringify(d)}</div>)}
              </div>
            )}
            {s.count === 0 && !s.error && <p className="px-2 py-1.5 text-muted">Nothing is left after this stage.</p>}
          </li>
        )
      })}
    </ol>
  )
}
