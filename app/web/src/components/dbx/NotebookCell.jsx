// One cell of a notebook: its text or statement, where it runs, and what it returned.
import { clientText } from '../../lib/dbxText.js'
import { useEffect, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Badge, Button, inputCls } from '../ui.jsx'
import { Time } from '../../lib/time.js'
import { Markdown } from '../../lib/scratch/markdown.jsx'
import { DbxChart } from '../DbxChart.jsx'
import { CodeEditor } from './CodeEditor.jsx'
import { ENGINE_LABEL, cellDisplay, cellText, columnsKey, dbxApi, fmtDuration, fmtNumber, isNull, isTruncated, request } from '../../lib/dbxApi.js'
import { chartOf, connName, notebookApi, runSummary } from '../../lib/dbxNotebook.js'

const KIND = { note: 'Note', query: 'Statement', chart: 'Chart', check: 'Check', run: 'Query Runner run', kept: 'Kept' }
const SHOWN = 10

function Tool({ icon, label, ...rest }) {
  const I = Icon[icon]
  return <button aria-label={label} title={label} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40" {...rest}><I size={12} /></button>
}

// ConnSelect is a cell's connection. One that is not running stays named, and says so.
function ConnSelect({ cell, conns, onChange }) {
  const here = conns.some((c) => c.id === cell.connectionId)
  const stacks = [...new Set(conns.map((c) => c.stackName))]
  return (
    <select aria-label="Connection" value={cell.connectionId || ''} className={`${inputCls} w-auto max-w-[260px] py-0.5 text-xs`}
      onChange={(e) => {
        const c = conns.find((x) => x.id === e.target.value)
        if (c) onChange({ connectionId: c.id, connection: connName(c), engine: c.engine })
      }}>
      <option value="">Connection…</option>
      {!here && cell.connectionId && <option value={cell.connectionId}>{cell.connection || cell.connectionId} (not running)</option>}
      {stacks.map((s) => (
        <optgroup key={s} label={s}>
          {conns.filter((c) => c.stackName === s).map((c) => <option key={c.id} value={c.id}>{c.label} · {ENGINE_LABEL[c.engine] || c.engine}</option>)}
        </optgroup>
      ))}
    </select>
  )
}

export function KeptSet({ set, engine, onOpenValue }) {
  const [all, setAll] = useState(false)
  const rows = set.rows || []
  if (!set.columns || !set.columns.length) {
    return <p className="px-3 py-2 text-xs text-muted">{set.affectedRows ? `${fmtNumber(set.affectedRows)} ${set.affectedRows === 1 ? 'row' : 'rows'} changed.` : set.message || 'Done, with no result.'}</p>
  }
  // One column of text is a plan or a status page: shown as it was printed.
  if (set.columns.length === 1 && (set.kind === 'explain' || (rows.length === 1 && String(cellText(rows[0][0])).includes('\n')))) {
    return <pre className="max-h-80 overflow-auto px-3 py-2 font-mono text-[11px]">{rows.map((r) => cellText(r[0])).join('\n')}</pre>
  }
  const shown = all ? rows : rows.slice(0, SHOWN)
  return (
    <div>
      <div className="max-h-96 overflow-auto">
        <table className="text-xs">
          <thead><tr>{set.columns.map((c, i) => <th key={i} className="sticky top-0 border-b bg-surface2 px-2 py-1 text-left font-medium">{c.name}</th>)}</tr></thead>
          <tbody>
            {shown.map((r, i) => (
              <tr key={i} className="border-b last:border-0">
                {r.map((v, j) => (
                  <td key={j} onDoubleClick={() => onOpenValue && onOpenValue({ value: v, col: set.columns[j] })}
                    title={isTruncated(v) ? 'Double-click to read it whole' : undefined}
                    className={`max-w-[360px] truncate px-2 py-0.5 font-mono ${isNull(v) ? 'text-muted' : ''} ${typeof v === 'number' ? 'text-right tabular-nums' : ''}`}>{/date/.test((set.columns[j] || {}).semanticType) && !isNull(v) ? clientText(v, set.columns[j], engine) : cellDisplay(v)}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p className="px-3 py-1 text-[11px] text-muted">
        {rows.length ? `${fmtNumber(set.rowCount || rows.length)} ${(set.rowCount || rows.length) === 1 ? 'row' : 'rows'}` : 'No rows'}
        {(set.rowCount || 0) > rows.length ? `, the first ${rows.length} kept` : ''}
        {rows.length > SHOWN && <button className="ml-2 text-primary hover:underline" onClick={() => setAll(!all)}>{all ? 'Show fewer' : `Show ${rows.length}`}</button>}
      </p>
    </div>
  )
}

export function KeptResult({ r, onOpenValue, title }) {
  return (
    <div className="min-w-0 flex-1 rounded-md border bg-bg">
      <div className="flex flex-wrap items-center gap-x-2 border-b bg-surface2/40 px-3 py-1 text-[11px] text-muted">
        {title && <b className="text-fg">{title}</b>}
        {r.connection && <span className="text-fg">{r.connection}</span>}
        {(r.product || r.version) && <span>{[r.product, r.version].filter(Boolean).join(' ')}</span>}
        {r.server && <span title="How the server that answered calls itself">{r.server}</span>}
        {r.at && <Time at={r.at} />}
        {r.connection && <span className="tabular-nums">{fmtDuration(r.durationMs)}</span>}
      </div>
      {(r.sets || []).map((s, i) => (
        <div key={i} className="border-b last:border-0">
          {r.sets.length > 1 && s.statement && <pre className="truncate px-3 pt-1 font-mono text-[11px] text-muted" title={s.statement}>{s.statement}</pre>}
          <KeptSet set={s} engine={r.engine} onOpenValue={onOpenValue} />
        </div>
      ))}
      {r.error && <pre className="whitespace-pre-wrap px-3 py-2 font-mono text-xs text-danger">{r.error.display || r.error.message}</pre>}
      {(r.warnings || []).map((w, i) => <p key={i} className="px-3 py-1 text-xs text-warning">{w}</p>)}
    </div>
  )
}

function NoteCell({ cell, patch }) {
  const [edit, setEdit] = useState(!cell.text)
  if (!edit) {
    return (
      <div onDoubleClick={() => setEdit(true)} className="space-y-2 px-3 py-2 text-sm" title="Double-click to edit">
        <Markdown text={cell.text} />
        <Button size="sm" variant="ghost" onClick={() => setEdit(true)}>Edit</Button>
      </div>
    )
  }
  return (
    <div className="p-2">
      <textarea aria-label="Note" autoFocus={!cell.text} value={cell.text || ''} onChange={(e) => patch({ text: e.target.value })}
        rows={Math.min(24, Math.max(4, (cell.text || '').split('\n').length + 1))} placeholder="Text, in Markdown"
        className="ui-input w-full rounded-md border bg-bg p-2 font-mono text-xs outline-none focus:border-primary" />
      <Button size="sm" variant="subtle" disabled={!(cell.text || '').trim()} why="Write something first." onClick={() => setEdit(false)}>Done</Button>
    </div>
  )
}

function QueryCell({ cell, conns, patch, onRun }) {
  const conn = conns.find((c) => c.id === cell.connectionId)
  const engine = cell.engine || (conn && conn.engine) || ''
  const text = cell.text || ''
  return (
    <>
      <div className="flex flex-wrap items-center gap-2 px-3 py-1.5">
        <ConnSelect cell={cell} conns={conns} onChange={patch} />
        <input aria-label="Database" value={cell.database || ''} onChange={(e) => patch({ database: e.target.value })}
          placeholder={engine === 'valkey' ? 'Database number' : 'Database'} className={`${inputCls} w-36 py-0.5 text-xs`} />
        {['mysql', 'postgres', 'mongodb'].includes(engine) && (
          <label className="flex items-center gap-1 text-xs text-muted"><input type="checkbox" checked={!!cell.explain} onChange={(e) => patch({ explain: e.target.checked })} /> Plan only</label>
        )}
      </div>
      <div className="mx-3 mb-2 overflow-hidden rounded-md border" style={{ height: Math.min(360, Math.max(64, text.split('\n').length * 22 + 28)) }}>
        <CodeEditor ariaLabel="Statement" language={engine || 'mysql'} conn={conn || null} database={cell.database} schema={cell.schema}
          value={text} onChange={(t) => patch({ text: t })}
          onKeyDown={(e) => { if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') { e.preventDefault(); onRun() } }}
          placeholder={engine === 'mongodb' ? '{ "collection": "orders", "operation": "find", "filter": {} }' : engine === 'valkey' ? 'GET user:1' : 'SELECT …'} />
      </div>
    </>
  )
}

function CheckCell({ cell, conns, patch }) {
  const [list, setList] = useState(null)
  const [err, setErr] = useState('')
  useEffect(() => {
    if (!cell.connectionId) { setList([]); return }
    let on = true
    request('GET', `/api/dbexplorer/checks?connectionId=${encodeURIComponent(cell.connectionId)}`)
      .then((d) => { if (on) { setList(Array.isArray(d) ? d : d.checks || []); setErr('') } })
      .catch((e) => { if (on) { setList([]); setErr(e.message) } })
    return () => { on = false }
  }, [cell.connectionId])
  const known = (list || []).find((c) => c.id === cell.ref)
  return (
    <>
      <div className="flex flex-wrap items-center gap-2 px-3 py-1.5">
        <ConnSelect cell={cell} conns={conns} onChange={patch} />
        <select aria-label="Check" value={cell.ref || ''} className={`${inputCls} w-auto max-w-[320px] py-0.5 text-xs`}
          onChange={(e) => { const c = (list || []).find((x) => x.id === e.target.value); patch({ ref: e.target.value, title: c ? c.title : '', text: '', result: undefined, other: undefined }) }}>
          <option value="">{list === null ? 'Reading the checks…' : 'Check…'}</option>
          {cell.ref && !known && <option value={cell.ref}>{cell.title || cell.ref}</option>}
          {(list || []).map((c) => <option key={c.id} value={c.id}>{c.title}</option>)}
        </select>
        <input aria-label="Database" value={cell.database || ''} onChange={(e) => patch({ database: e.target.value })} placeholder="Database" className={`${inputCls} w-36 py-0.5 text-xs`} />
        {err && <span className="text-xs text-danger">{err}</span>}
      </div>
      {cell.text && <pre className="mx-3 mb-2 max-h-40 overflow-auto rounded-md border bg-bg p-2 font-mono text-[11px]">{cell.text}</pre>}
    </>
  )
}

function ChartCell({ cell, cells, patch }) {
  const at = cells.findIndex((c) => c.id === cell.id)
  const from = cells.find((c) => c.id === (cell.chart && cell.chart.from))
  const set = from && from.result && (from.result.sets || []).find((s) => s.columns && s.columns.length)
  const sources = cells.map((c, i) => ({ c, i })).filter(({ c }) => c.kind === 'query' || c.kind === 'check')
  return (
    <>
      <div className="flex items-center gap-2 px-3 py-1.5 text-xs text-muted">
        Draws the result of
        <select aria-label="Cell to draw" value={from ? from.id : ''} className={`${inputCls} w-auto py-0.5 text-xs`}
          onChange={(e) => patch({ chart: chartOf({ chart: { from: e.target.value } }, cells) })}>
          <option value="">a cell…</option>
          {sources.map(({ c, i }) => <option key={c.id} value={c.id}>{i + 1}. {(c.title || (c.text || '').replace(/\s+/g, ' ')).slice(0, 50) || KIND[c.kind]}</option>)}
        </select>
      </div>
      {set ? (
        <div className="mx-3 mb-3 h-80 overflow-hidden rounded-md border">
          <DbxChart key={`${from.id}${columnsKey(set.columns)}`} columns={set.columns} rows={set.rows || []} name={cell.title || `cell-${at + 1}`} kept={cell.chart && cell.chart.spec}
            onSpec={(spec) => patch({ chart: chartOf({ chart: { from: from.id, spec } }, cells) })} />
        </div>
      ) : <p className="px-3 pb-3 text-xs text-muted">{from ? 'Run that cell first: there is no result to draw yet.' : 'Pick the cell whose result it draws.'}</p>}
    </>
  )
}

export function RunTable({ run }) {
  return (
    <div className="mx-3 mb-3 overflow-auto rounded-md border bg-bg">
      <div className="flex flex-wrap items-center gap-2 border-b bg-surface2/40 px-3 py-1 text-[11px] text-muted">
        {run.scenario && <b className="text-fg">{run.scenario}</b>}
        <Badge tone={run.outcome === 'done' ? 'success' : run.outcome === 'failed' ? 'danger' : 'warning'}>{run.outcome}</Badge>
        {run.start && <Time at={run.start} />}
        <span>{fmtDuration(run.durationMs)}</span>
      </div>
      <table className="w-full text-xs">
        <thead><tr className="text-left text-muted">{['Card', 'Server', 'Sessions', 'Runs', 'Failed', 'p50', 'p95', 'Errors'].map((h) => <th key={h} className="px-2 py-1 font-medium">{h}</th>)}</tr></thead>
        <tbody>
          {(run.cards || []).map((c, i) => (
            <tr key={i} className="border-t">
              <td className="px-2 py-1" title={c.sql}>{c.label}</td><td className="px-2 py-1">{c.server}</td>
              <td className="px-2 py-1 tabular-nums">{c.sessions}</td><td className="px-2 py-1 tabular-nums">{fmtNumber(c.completed)}</td>
              <td className={`px-2 py-1 tabular-nums ${c.failed ? 'text-danger' : ''}`}>{fmtNumber(c.failed)}</td>
              <td className="px-2 py-1 tabular-nums">{fmtDuration(c.p50Ms)}</td><td className="px-2 py-1 tabular-nums">{fmtDuration(c.p95Ms)}</td>
              <td className="px-2 py-1">{c.errors}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {(run.expect || []).map((e, i) => <p key={i} className={`border-t px-3 py-1 text-xs ${e.startsWith('Failed') ? 'text-danger' : 'text-muted'}`}>{e}</p>)}
    </div>
  )
}

function RunCell({ cell, patch, say }) {
  const [runs, setRuns] = useState(null)
  useEffect(() => { notebookApi.queryRuns().then((d) => setRuns(d || [])).catch(() => setRuns([])) }, [])
  const pick = async (id) => {
    patch({ ref: id, run: undefined })
    if (!id) return
    try { patch({ ref: id, run: runSummary(await notebookApi.queryRun(id)) }) } catch (e) { say(e.message) }
  }
  const known = (runs || []).some((r) => r.id === cell.ref)
  return (
    <>
      <div className="flex items-center gap-2 px-3 py-1.5">
        <select aria-label="Query Runner run" value={cell.ref || ''} onChange={(e) => pick(e.target.value)} className={`${inputCls} w-auto max-w-[420px] py-0.5 text-xs`}>
          <option value="">{runs === null ? 'Reading the runs…' : runs.length ? 'Run…' : 'The Query Runner has no finished runs'}</option>
          {cell.ref && !known && <option value={cell.ref}>{(cell.run && cell.run.scenario) || cell.ref}</option>}
          {(runs || []).map((r) => <option key={r.id} value={r.id}>{[r.scenario || `Run ${r.id}`, r.start ? r.start.slice(0, 16).replace('T', ' ') : '', r.outcome || r.status].filter(Boolean).join(' · ')}</option>)}
        </select>
        <button className="text-xs text-primary hover:underline" onClick={() => { location.hash = 'queryrun' }}>Open the Query Runner</button>
      </div>
      {cell.run && <RunTable run={cell.run} />}
    </>
  )
}

export function NotebookCell({ cell, index, cells, conns, busy, waiting, error, patch, onRun, onMove, onDuplicate, onDelete, onOpenTab, onOpenValue, say }) {
  const runs = ['query', 'check', 'run'].includes(cell.kind)
  return (
    <section aria-label={`Cell ${index + 1}`} className={`rounded-lg border bg-surface ${busy ? 'border-primary' : error || (cell.result && cell.result.error) ? 'border-danger/50' : ''}`}>
      <div className="flex items-center gap-1.5 border-b px-2 py-1 text-xs">
        <span className="w-5 text-right tabular-nums text-muted">{index + 1}</span>
        <Badge tone={runs ? 'primary' : 'muted'}>{KIND[cell.kind]}</Badge>
        {cell.kind === 'kept' && cell.from && <span className="text-muted">from {cell.from}</span>}
        <input aria-label="Cell title" value={cell.title || ''} onChange={(e) => patch({ title: e.target.value })} placeholder="Title"
          className="min-w-0 flex-1 bg-transparent px-1 outline-none placeholder:text-muted/60" />
        {busy && <span role="status" className="text-primary">Running…</span>}
        {runs && <Button size="sm" variant="subtle" onClick={onRun} disabled={waiting} why="Another cell is running.">{cell.kind === 'run' ? 'Read again' : 'Run'}</Button>}
        {cell.kind === 'query' && <Tool icon="PopOut" label="Open in a tab" onClick={onOpenTab} />}
        <span className="flex">
          <span className="rotate-90"><Tool icon="ArrowLeft" label="Move up" disabled={index === 0} onClick={() => onMove(-1)} /></span>
          <span className="-rotate-90"><Tool icon="ArrowLeft" label="Move down" disabled={index === cells.length - 1} onClick={() => onMove(1)} /></span>
        </span>
        <Tool icon="Copy" label="Duplicate" onClick={onDuplicate} />
        <Tool icon="Trash" label="Delete the cell" onClick={onDelete} />
      </div>
      {cell.kind === 'note' && <NoteCell cell={cell} patch={patch} />}
      {cell.kind === 'query' && <QueryCell cell={cell} conns={conns} patch={patch} onRun={onRun} />}
      {cell.kind === 'check' && <CheckCell cell={cell} conns={conns} patch={patch} />}
      {cell.kind === 'chart' && <ChartCell cell={cell} cells={cells} patch={patch} />}
      {cell.kind === 'run' && <RunCell cell={cell} patch={patch} say={say} />}
      {cell.kind === 'kept' && cell.text && <pre className="m-3 max-h-80 overflow-auto rounded-md border bg-bg p-2 font-mono text-[11px]">{cell.text}</pre>}
      {error && <p role="alert" className="px-3 pb-2 text-xs text-danger">{error}</p>}
      {(cell.result || cell.other) && cell.kind !== 'chart' && (
        <div className={`flex flex-wrap gap-2 px-3 pb-3 ${busy ? 'opacity-50' : ''}`}>
          {cell.result && <KeptResult r={cell.result} onOpenValue={onOpenValue} title={cell.other ? 'Kept' : ''} />}
          {cell.other && (
            <div className="flex min-w-0 flex-1 items-start gap-1">
              <KeptResult r={cell.other} onOpenValue={onOpenValue} title="On the other stack" />
              <Tool icon="Close" label="Remove this result" onClick={() => patch({ other: undefined })} />
            </div>
          )}
        </div>
      )}
    </section>
  )
}
