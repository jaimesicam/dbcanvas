// One cell of a notebook: its text or statement, where it runs, and what it returned.
import { clientText, toVertical } from '../../lib/dbxText.js'
import { useEffect, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Badge, Button, inputCls } from '../ui.jsx'
import { Time } from '../../lib/time.js'
import { Markdown } from '../../lib/scratch/markdown.jsx'
import { DbxChart } from '../DbxChart.jsx'
import { ColName, useZone } from './CellParts.jsx'
import { CodeEditor } from './CodeEditor.jsx'
import { ENGINE_LABEL, cellDisplay, cellText, columnsKey, copyText, dbxApi, fmtDuration, fmtNumber, isNull, isTruncated, request } from '../../lib/dbxApi.js'
import { WATCH_EVERY, WATCH_FOR, asResult, chartOf, connName, notebookApi, runCellOf } from '../../lib/dbxNotebook.js'
import { ParamsForm } from './ParamsForm.jsx'
import { RecordsView, RowsSwitch, TransposedView } from './RecordsView.jsx'
import { useCellMode } from './rowsMode.js'
import { KeptLocks, KeptPicture, KeptPlans, PlanSet, RunTable, WatchView } from './NotebookParts.jsx'

export { RunTable }

export const KIND = { note: 'Note', query: 'Statement', watch: 'Watch', chart: 'Chart', check: 'Check', run: 'Query Runner run', kept: 'Kept' }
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

export function KeptSet({ set, engine, marks = [], onOpenValue, viewKey = '' }) {
  const [all, setAll] = useState(false)
  const [mode, setMode] = useCellMode(viewKey)
  const [cur, setCur] = useState(0)
  const [picked, setPicked] = useState(() => new Set()) // the rows Transposed puts side by side
  const zone = useZone()
  const rows = set.rows || []
  if (set.kind === 'explain') return <PlanSet set={set} />
  if (!set.columns || !set.columns.length) {
    return <p className="px-3 py-2 text-xs text-muted">{set.affectedRows ? `${fmtNumber(set.affectedRows)} ${set.affectedRows === 1 ? 'row' : 'rows'} changed.` : set.message || 'Done, with no result.'}</p>
  }
  // One value of several lines is a status page: shown as it was printed.
  if (set.columns.length === 1 && rows.length === 1 && String(cellText(rows[0][0])).includes('\n')) {
    return <pre className="max-h-80 overflow-auto px-3 py-2 font-mono text-[11px]">{rows.map((r) => cellText(r[0])).join('\n')}</pre>
  }
  const odd = new Set(marks.map((m) => m.join()))
  const shown = all ? rows : rows.slice(0, SHOWN)
  const cols = set.columns.map((_, i) => i)
  const ctx = { columns: set.columns, engine, onOpenValue, marked: (row, i) => odd.size > 0 && odd.has(`${rows.indexOf(row)},${i}`) }
  const copy = (n) => copyText(toVertical({ engine, zone, columns: set.columns, rows: [rows[n]] }))
  const at = Math.min(cur, Math.max(0, rows.length - 1)) // run again, it can have fewer rows
  const pick = (n) => setPicked((p) => { const s = new Set(p); if (!s.delete(n)) s.add(n); return s })
  return (
    <div>
      {rows.length > 0 && <div className="px-3 py-1"><RowsSwitch mode={mode} onMode={setMode} /></div>}
      {rows.length > 0 && mode !== 'grid' && (
        <div className="flex max-h-96 flex-col">
          {mode === 'records'
            ? <RecordsView ctx={ctx} rows={rows} cols={cols} cur={at} setCur={setCur} picked={picked} onPick={pick} onCopy={copy} onLeave={() => setMode('grid')} />
            : <TransposedView ctx={ctx} rows={rows} cols={cols} cur={at} picked={picked} zone={zone} onCopy={copy} hint="The first rows, or those from the one you were on in Records. Tick rows there to pick others." />}
        </div>
      )}
      {(mode === 'grid' || !rows.length) && <div className="max-h-96 overflow-auto">
        <table className="text-xs">
          <thead><tr>{set.columns.map((c, i) => <th key={i} className="sticky top-0 border-b bg-surface2 px-2 py-1 text-left font-medium"><ColName col={c} engine={engine} /></th>)}</tr></thead>
          <tbody>
            {shown.map((r, i) => (
              <tr key={i} className="border-b last:border-0">
                {r.map((v, j) => (
                  <td key={j} onDoubleClick={() => onOpenValue && onOpenValue({ value: v, col: set.columns[j] })}
                    title={isTruncated(v) ? 'Double-click to read it whole' : undefined}
                    className={`max-w-[360px] truncate px-2 py-0.5 font-mono ${odd.has(`${i},${j}`) ? 'bg-warning/15' : ''} ${isNull(v) ? 'text-muted' : ''} ${typeof v === 'number' ? 'text-right tabular-nums' : ''}`}>{/date/.test((set.columns[j] || {}).semanticType) && !isNull(v) ? clientText(v, set.columns[j], engine, zone) : cellDisplay(v)}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>}
      <p className="px-3 py-1 text-[11px] text-muted">
        {rows.length ? `${fmtNumber(set.rowCount || rows.length)} ${(set.rowCount || rows.length) === 1 ? 'row' : 'rows'}` : 'No rows'}
        {(set.rowCount || 0) > rows.length ? `, the first ${rows.length} kept` : ''}
        {rows.length > SHOWN && mode === 'grid' && <button className="ml-2 text-primary hover:underline" onClick={() => setAll(!all)}>{all ? 'Show fewer' : `Show ${rows.length}`}</button>}
      </p>
    </div>
  )
}

const shortVersion = (v) => { const m = /\d+(?:\.\d+)+(?:-[\w.+~]+)*/.exec(String(v || '').replace(/^5\.5\.5-/, '')); return m ? m[0] : v }

// quiet: what is said beside the result is a note about it, not a warning of the server's.
export function KeptResult({ r, engine, quiet, onOpenValue, title, viewKey }) {
  return (
    <div className="min-w-0 flex-1 rounded-md border bg-bg">
      <div className="flex flex-wrap items-center gap-x-2 border-b bg-surface2/40 px-3 py-1 text-[11px] text-muted">
        {title && <b className="text-fg">{title}</b>}
        {r.connection && <span className="text-fg">{r.connection}</span>}
        {(r.product || r.version) && <span>{[r.product, shortVersion(r.version)].filter(Boolean).join(' ')}</span>}
        {r.server && <span title="How the server that answered calls itself">{r.server}</span>}
        {r.at && <Time at={r.at} />}
        {r.durationMs > 0 && <span className="tabular-nums">{fmtDuration(r.durationMs)}</span>}
      </div>
      {(r.sets || []).map((s, i) => (
        <div key={i} className="border-b last:border-0">
          {r.sets.length > 1 && s.statement && <pre className="truncate px-3 pt-1 font-mono text-[11px] text-muted" title={s.statement}>{s.statement}</pre>}
          <KeptSet set={s} engine={engine} marks={i === 0 ? r.marks || [] : []} onOpenValue={onOpenValue} viewKey={viewKey ? `${viewKey}/${i}` : ''} />
        </div>
      ))}
      {r.error && <pre className="whitespace-pre-wrap px-3 py-2 font-mono text-xs text-danger">{r.error.display || r.error.message}</pre>}
      {(r.warnings || []).map((w, i) => <p key={i} className={`px-3 py-1 text-xs ${quiet ? 'text-muted' : 'text-warning'}`}>{w}</p>)}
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

function Seconds({ label, value, max, onChange }) {
  return (
    <input type="number" min="1" max={max} aria-label={label} value={value} className={`${inputCls} w-16 py-0.5 text-xs`}
      onChange={(e) => onChange(Math.min(max, Math.max(1, Math.trunc(Number(e.target.value)) || 1)))} />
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
        {cell.kind === 'query' && ['mysql', 'postgres', 'mongodb'].includes(engine) && (
          <>
            <label className="flex items-center gap-1 text-xs text-muted" title="Ask for the plan. The statement is not run."><input type="checkbox" checked={!!cell.explain} onChange={(e) => patch({ explain: e.target.checked, measured: false })} /> Plan only</label>
            {cell.explain && <label className="flex items-center gap-1 text-xs text-muted" title="Run the statement, for the rows and the time of each step. A write is rolled back."><input type="checkbox" checked={!!cell.measured} onChange={(e) => patch({ measured: e.target.checked })} /> Measured</label>}
          </>
        )}
        {cell.kind === 'watch' && (
          <span className="flex items-center gap-1 text-xs text-muted">
            every <Seconds label="Seconds between readings" value={cell.everyS || WATCH_EVERY} max={300} onChange={(everyS) => patch({ everyS })} /> s
            for <Seconds label="Seconds in all" value={cell.forS || WATCH_FOR} max={1800} onChange={(forS) => patch({ forS })} /> s
          </span>
        )}
      </div>
      <div className="mx-3 mb-2 rounded-md border empty:hidden">
        <ParamsForm tab={{ sql: text, command: text, params: cell.params, paramTypes: cell.paramTypes, connectionId: cell.connectionId }} conn={{ engine }} patch={({ askParams, ...p }) => patch(p)} onRun={onRun} />
      </div>
      <div className="mx-3 mb-2 overflow-hidden rounded-md border" style={{ height: Math.min(360, Math.max(64, text.split('\n').length * 22 + 28)) }}>
        <CodeEditor ariaLabel="Statement" language={engine || 'mysql'} conn={conn || null} database={cell.database} schema={cell.schema}
          value={text} onChange={(t) => patch({ text: t })}
          onKeyDown={(e) => { if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') { e.preventDefault(); onRun() } }}
          placeholder={engine === 'mongodb' ? 'db.orders.find({})' : engine === 'valkey' ? 'GET user:1' : 'SELECT …'} />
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

// RunCell: a saved scenario, or the cards of a hand-off or of a finished run. Its cards that name no
// server go to the connection picked here.
function RunCell({ cell, conns, patch, say }) {
  const [runs, setRuns] = useState(null)
  const [scenarios, setScenarios] = useState(null)
  useEffect(() => {
    notebookApi.queryRuns().then((d) => setRuns(d || [])).catch(() => setRuns([]))
    notebookApi.scenarios().then((d) => setScenarios(d || [])).catch(() => setScenarios([]))
  }, [])
  const clear = { ref: '', run: undefined, result: undefined, other: undefined, spec: undefined, servers: undefined, scenario: '' }
  const pick = async (v) => {
    const id = v.slice(2)
    if (v[0] === 's') {
      const s = (scenarios || []).find((x) => x.name === id)
      patch({ ...clear, scenario: id, title: cell.title || (s ? s.title : '') })
      return
    }
    try {
      const [full, run] = await Promise.all([notebookApi.queryRun(id), notebookApi.runView(id)])
      const c = runCellOf(full)
      patch({ ...clear, ref: id, spec: c.spec, servers: c.servers, title: cell.title || c.title, run })
    } catch (e) { say(e.message) }
  }
  const at = cell.scenario ? `s:${cell.scenario}` : cell.spec ? 'cards' : cell.ref ? `r:${cell.ref}` : ''
  const chosen = (scenarios || []).find((s) => s.name === cell.scenario)
  const servers = cell.servers || {}
  const cards = (cell.spec && cell.spec.cards) || (chosen && chosen.cards) || []
  const open = cards.filter((c) => !c.skip && !(servers[c.id] && servers[c.id].connectionId) && !(c.stackId && c.nodeId))
  const engines = (chosen && chosen.engines) || []
  const usable = conns.filter((c) => (engines.length ? engines : ['mysql', 'postgres']).includes(c.engine))
  return (
    <>
      <div className="flex flex-wrap items-center gap-2 px-3 py-1.5 text-xs">
        <select aria-label="Scenario or run" value={at} onChange={(e) => e.target.value && pick(e.target.value)} className={`${inputCls} w-auto max-w-[420px] py-0.5 text-xs`}>
          <option value="">{runs === null || scenarios === null ? 'Reading the scenarios…' : 'Scenario or run…'}</option>
          {at === 'cards' && <option value="cards">{`The ${cards.length === 1 ? 'card' : `${cards.length} cards`} kept here`}</option>}
          {at[0] === 'r' && !(runs || []).some((r) => String(r.id) === String(cell.ref)) && <option value={at}>{(cell.run && cell.run.scenario) || `Run ${cell.ref}`}</option>}
          {cell.scenario && !chosen && <option value={at}>{cell.scenario}</option>}
          <optgroup label="Saved scenarios">{(scenarios || []).filter((s) => !s.problem).map((s) => <option key={s.name} value={`s:${s.name}`}>{s.title || s.name}</option>)}</optgroup>
          <optgroup label="Finished runs">{(runs || []).map((r) => <option key={r.id} value={`r:${r.id}`}>{[r.scenario || `Run ${r.id}`, r.start ? r.start.slice(0, 16).replace('T', ' ') : '', r.outcome || r.status].filter(Boolean).join(' · ')}</option>)}</optgroup>
        </select>
        {open.length > 0 && (
          <>
            <span className="text-muted">on</span>
            <ConnSelect cell={cell} conns={usable} onChange={patch} />
          </>
        )}
        <button className="text-primary hover:underline" onClick={() => { location.hash = 'queryrun' }}>Open the Query Runner</button>
      </div>
      {cards.length > 0 && (
        <details className="px-3 pb-2 text-xs">
          <summary className="cursor-pointer text-muted">{cards.map((c) => `${c.label || c.id}${servers[c.id] && servers[c.id].connection ? ` on ${servers[c.id].connection}` : ''}`).join(', ')}</summary>
          {chosen && chosen.creates && <p className="mt-1 text-muted">It creates {chosen.creates}.</p>}
          {cards.map((c) => <pre key={c.id} className="mt-1 max-h-40 overflow-auto rounded-md border bg-bg p-2 font-mono text-[11px]">{`-- ${c.label || c.id}: ${c.threads || 1} ${Number(c.threads) === 1 ? 'session' : 'sessions'}, ${c.count ? `${c.count} runs` : `for ${c.timeLimitS} s`}\n${[c.setupSQL, c.sql].filter(Boolean).join('\n')}`}</pre>)}
        </details>
      )}
    </>
  )
}

export function NotebookCell({ cell: kept, index, cells, conns, busy, live, waiting, readOnly, error, patch, onRun, onMove, onDuplicate, onDelete, onOpenTab, onOpenValue, say }) {
  const cell = live ? { ...kept, ...live } : kept // what a watch or a run has so far
  const runs = ['query', 'check', 'watch', 'run'].includes(cell.kind)
  const again = cell.kind === 'run' && !cell.spec && !cell.scenario // only an outcome: there is nothing to start
  return (
    <section aria-label={`Cell ${index + 1}`} className={`rounded-lg border bg-surface ${busy ? 'border-primary' : error || (cell.result && cell.result.error) ? 'border-danger/50' : ''}`}>
      {/* A guest who is watching reads it: nothing in it can be typed in or started. */}
      <fieldset disabled={!!readOnly} className="contents">
      <div className="flex items-center gap-1.5 border-b px-2 py-1 text-xs">
        <span className="w-5 text-right tabular-nums text-muted">{index + 1}</span>
        <Badge tone={runs ? 'primary' : 'muted'}>{cell.kind === 'query' && cell.explain ? 'Plan' : KIND[cell.kind]}</Badge>
        {cell.kind === 'kept' && cell.from && <span className="shrink-0 text-muted">from {cell.from}{!cell.result && cell.connection ? `, ${cell.connection}` : ''}</span>}
        <input aria-label="Cell title" value={cell.title || ''} onChange={(e) => patch({ title: e.target.value })} placeholder="Title"
          className="min-w-0 flex-1 bg-transparent px-1 outline-none placeholder:text-muted/60" />
        {busy && <span role="status" className="text-primary">Running…</span>}
        {runs && !readOnly && <Button size="sm" variant="subtle" onClick={onRun} disabled={waiting} why="Another cell is running.">{again ? 'Read again' : 'Run'}</Button>}
        {(cell.kind === 'query' || cell.kind === 'watch') && <Tool icon="PopOut" label="Open in a tab" onClick={onOpenTab} />}
        {!readOnly && <><span className="flex">
          <span className="rotate-90"><Tool icon="ArrowLeft" label="Move up" disabled={index === 0} onClick={() => onMove(-1)} /></span>
          <span className="-rotate-90"><Tool icon="ArrowLeft" label="Move down" disabled={index === cells.length - 1} onClick={() => onMove(1)} /></span>
        </span>
        <Tool icon="Copy" label="Duplicate" onClick={onDuplicate} />
        <Tool icon="Trash" label="Delete the cell" onClick={onDelete} /></>}
      </div>
      {cell.kind === 'note' && <NoteCell cell={cell} patch={patch} />}
      {(cell.kind === 'query' || cell.kind === 'watch') && <QueryCell cell={cell} conns={conns} patch={patch} onRun={onRun} />}
      {cell.kind === 'check' && <CheckCell cell={cell} conns={conns} patch={patch} />}
      {cell.kind === 'chart' && <ChartCell cell={cell} cells={cells} patch={patch} />}
      {cell.kind === 'run' && <RunCell cell={cell} conns={conns} patch={patch} say={say} />}
      </fieldset>
      {cell.kind === 'kept' && cell.picture && <KeptPicture svg={cell.picture} title={cell.title} />}
      {cell.kind === 'kept' && cell.locks && cell.locks.length > 0 && <KeptLocks locks={cell.locks} />}
      {cell.kind === 'kept' && cell.text && !cell.picture && <pre className="m-3 max-h-80 overflow-auto rounded-md border bg-bg p-2 font-mono text-[11px]">{cell.text}</pre>}
      {cell.plans && cell.plans.length > 0 && <KeptPlans plans={cell.plans} />}
      {cell.watch && <WatchView watch={cell.watch} live={!!live} />}
      {cell.kind === 'run' && cell.run && <RunTable run={cell.run} />}
      {error && <p role="alert" className="px-3 pb-2 text-xs text-danger">{error}</p>}
      {(cell.result || cell.other) && cell.kind !== 'chart' && (
        <div className={`flex flex-wrap gap-2 px-3 pb-3 ${cell.kind === 'kept' && !cell.text ? 'pt-3' : ''} ${busy ? 'opacity-50' : ''}`}>
          {cell.result && (cell.kind !== 'watch' || cell.other || cell.result.error || !cell.watch) && <KeptResult r={cell.kind === 'watch' && cell.watch && !cell.result.error ? asResult(cell) : cell.result} engine={cell.engine} quiet={cell.kind === 'kept'} onOpenValue={onOpenValue} title={cell.other ? 'Kept' : ''} viewKey={`${cell.id}/kept`} />}
          {cell.other && (
            <div className="flex min-w-0 flex-1 items-start gap-1">
              <KeptResult r={cell.other} engine={cell.engine} onOpenValue={onOpenValue} title="Run elsewhere" viewKey={`${cell.id}/other`} />
              {!readOnly && <Tool icon="Close" label="Remove this result" onClick={() => patch({ other: undefined })} />}
            </div>
          )}
        </div>
      )}
    </section>
  )
}
