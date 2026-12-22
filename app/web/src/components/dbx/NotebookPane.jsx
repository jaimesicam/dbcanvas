// Notebook: text, statements and results on one page.
//
// Props, the same for every page of the Explorer (pages/DatabaseExplorer.jsx, PAGES):
//   conn, conns   the connection of the tab in use (or null), and all of them
//   tab           that tab: database, schema, sql, session
//   openTab(p)    a new query tab with these fields; the page switches to Query
//   openObject(conn, ref)  an object's own tab
//   runTab(tab)   run a tab returned by openTab
//   goPage(id)    another page of the Explorer
//   say(text)     a toast
//   onOpenValue   the value viewer
//
// The open notebook and what runs in it live in lib/dbxNotebook.js, so leaving this page neither
// stops a Run all nor loses an edit.
import { useEffect, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Button, ConfirmButton, EmptyState, inputCls } from '../ui.jsx'
import { useDialog } from '../Dialog.jsx'
import { sendHandoff } from '../../lib/handoff.js'
import { sendToScratchboard } from '../../lib/scratch/bus.js'
import { casesApi } from '../../lib/casesApi.js'
import { download, isDestructiveSQL, splitStatements } from '../../lib/dbxApi.js'
import { connName, moveCell, mongoRequest, newCell, notebook, notebookApi, useNotebook } from '../../lib/dbxNotebook.js'
import { NotebookCell } from './NotebookCell.jsx'

const slug = (t) => t.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'notebook'
const changes = (c) => c.kind === 'query' && !c.explain && !['mongodb', 'valkey'].includes(c.engine)
  && splitStatements(c.text || '').some((b) => isDestructiveSQL(c.text.slice(b.start, b.end)))

export function NotebookPane({ conn, conns = [], tab, openTab, say, onOpenValue }) {
  const st = useNotebook()
  const { nb } = st
  const [dialog, ask] = useDialog()
  const [stack, setStack] = useState('')
  const [timings, setTimings] = useState(false)
  const [withLab, setWithLab] = useState(false)
  const file = useRef(null)
  useEffect(() => { notebook.start(); return () => { notebook.flush() } }, [])

  const doing = (fn) => async (...a) => { try { await fn(...a) } catch (e) { say(e.message) } }
  const cells = (nb && nb.cells) || []
  const setCells = (f) => notebook.change((n) => ({ cells: f(n.cells) }))
  const here = () => (conn ? { connectionId: conn.id, connection: connName(conn), engine: conn.engine, database: (tab && tab.database) || '' } : {})
  const add = (kind, at = cells.length) => {
    const lastRun = [...cells.slice(0, at)].reverse().find((c) => c.kind === 'query' || c.kind === 'check')
    const c = newCell(kind, kind === 'query' || kind === 'check' ? (lastRun ? { connectionId: lastRun.connectionId, connection: lastRun.connection, engine: lastRun.engine, database: lastRun.database } : here())
      : kind === 'chart' ? { chart: { from: lastRun ? lastRun.id : '' } } : {})
    setCells((cs) => [...cs.slice(0, at), c, ...cs.slice(at)])
  }

  const run = async (ids, opts) => {
    const risky = cells.filter((c) => (!ids || ids.includes(c.id)) && changes(c))
    if (risky.length && !await ask.confirm({
      title: ids ? 'Run this cell?' : 'Run every cell?', confirmLabel: 'Run', danger: true,
      body: risky.length === 1 ? 'One cell drops, deletes or changes something.' : `${risky.length} cells drop, delete or change something.`,
    })) return
    await notebook.flush()
    const end = await notebook.run(ids, conns, opts)
    if (!ids && end && end.why === 'failed') say('Stopped at the first cell that failed.')
  }
  const runElsewhere = doing(async () => {
    const d = await notebookApi.targets(nb, Number(stack))
    const none = [...new Set(cells.filter((c) => c.connectionId && ['query', 'check'].includes(c.kind) && !(d.targets || {})[c.connectionId]).map((c) => c.connection || c.connectionId))]
    if (none.length) { say(`${d.stack} has nothing to stand in for ${none.join(', ')}.`); return }
    await run(null, { map: d.targets })
  })
  const text = (format) => notebookApi.export({ notebook: nb, format, timings, stackFile: withLab })
  const exportAs = doing(async (format) => {
    download(`${slug(nb.title)}.${format}`, await text(format), { html: 'text/html', md: 'text/markdown', json: 'application/json' }[format])
  })
  const importFile = doing(async (f) => {
    let body
    try { body = JSON.parse(await f.text()) } catch { throw new Error(`${f.name} is not a notebook file.`) }
    if (!Array.isArray(body.cells)) throw new Error(`${f.name} is not a notebook file.`)
    await notebook.create(body)
  })
  const toCase = doing(async () => {
    const md = await text('md')
    const c = await casesApi.create(nb.title)
    await casesApi.add(c.id, { files: [new File([md], `${slug(nb.title)}.md`, { type: 'text/markdown' })] })
    sendHandoff('case.open', String(c.id))
    location.hash = 'diagnose/analysis'
  })
  const send = {
    md: () => exportAs('md'), html: () => exportAs('html'), json: () => exportAs('json'), case: toCase,
    board: doing(async () => sendToScratchboard({ type: 'note', title: nb.title, input: await text('md'), back: { hash: 'database-explorer', label: 'Back to the notebook' } })),
  }

  const picker = (
    <input ref={file} type="file" accept=".json,application/json" className="hidden" aria-label="Notebook file"
      onChange={(e) => { const f = e.target.files[0]; e.target.value = ''; if (f) importFile(f) }} />
  )
  if (!st.list) return <p role="status" className="p-6 text-sm text-muted">Reading the notebooks…</p>
  if (!nb) {
    return (
      <div className="p-8">
        {picker}
        {st.message && <p role="alert" className="mb-3 text-sm text-danger">{st.message}</p>}
        <EmptyState icon={<Icon.Text size={22} />} title="No notebook yet"
          text="A notebook keeps notes, statements and what they returned on one page. Run it again on another stack, or export it as a write-up."
          action={<div className="flex gap-2"><Button size="sm" onClick={doing(() => notebook.create({ title: 'Notebook' }))}>New notebook</Button><Button size="sm" variant="subtle" onClick={() => file.current.click()}>Import a file</Button></div>} />
      </div>
    )
  }
  const working = st.all || !!st.busy
  const runnable = cells.some((c) => ['query', 'check', 'run'].includes(c.kind))
  const stacks = [...new Map(conns.map((c) => [c.stackId, c.stackName]))]
  const open = st.held.filter((s) => s.tx && s.tx.state !== 'none')
  return (
    <div className="flex h-full min-h-0 flex-col">
      {dialog}{picker}
      <div className="flex flex-wrap items-center gap-2 border-b px-3 py-1.5 text-xs">
        <select aria-label="Notebook" value={nb.id} onChange={(e) => notebook.open(e.target.value)} className={`${inputCls} w-auto max-w-[200px] py-1 text-xs`}>
          {st.list.map((n) => <option key={n.id} value={n.id} disabled={!!n.problem}>{n.id === nb.id ? nb.title : n.title}{n.problem ? ' (does not read)' : ''}</option>)}
        </select>
        <input aria-label="Notebook title" value={nb.title} onChange={(e) => notebook.change({ title: e.target.value })} className={`${inputCls} w-48 py-1 text-xs`} />
        <Button size="sm" variant="subtle" onClick={doing(() => notebook.create({ title: 'Notebook' }))}><Icon.Plus size={12} /> New</Button>
        <Button size="sm" variant="subtle" onClick={() => file.current.click()}>Import</Button>
        <ConfirmButton size="sm" variant="ghost" confirmLabel="Delete it?" onConfirm={doing(notebook.remove)}>Delete</ConfirmButton>
        <span role="status" className="text-muted">{{ saved: 'Saved', pending: 'Saving…', saving: 'Saving…' }[st.save] || ''}</span>
        <div className="flex-1" />
        <label className="flex items-center gap-1 text-muted" title="Times are this machine's, so an export leaves them out."><input type="checkbox" checked={timings} onChange={(e) => setTimings(e.target.checked)} /> Timings</label>
        <label className="flex items-center gap-1 text-muted" title="Add the stack file that makes this lab again."><input type="checkbox" checked={withLab} onChange={(e) => setWithLab(e.target.checked)} /> Stack file</label>
        <select aria-label="Export or send" value="" onChange={(e) => send[e.target.value] && send[e.target.value]()} className={`${inputCls} w-auto py-1 text-xs`}
          title="Passwords are masked, and addresses and hosts from outside the stack are replaced.">
          <option value="">Export…</option>
          <option value="md">Markdown</option><option value="html">One HTML file</option><option value="json">Notebook file</option>
          <option value="case">New investigation</option><option value="board">Scratchboard</option>
        </select>
      </div>
      <div className="flex flex-wrap items-center gap-2 border-b bg-surface2/40 px-3 py-1.5 text-xs">
        {working
          ? <Button size="sm" variant="danger" onClick={notebook.stop}><Icon.Pause size={12} /> Stop</Button>
          : <Button size="sm" onClick={() => run(null)} disabled={!runnable} why="Add a statement first."><Icon.Play size={12} /> Run all</Button>}
        <select aria-label="Another stack" value={stack} onChange={(e) => setStack(e.target.value)} className={`${inputCls} w-auto max-w-[180px] py-1 text-xs`}>
          <option value="">On another stack…</option>
          {stacks.map(([id, name]) => <option key={id} value={id}>{name}</option>)}
        </select>
        {stack && <Button size="sm" variant="subtle" disabled={working || !runnable} why="Wait for the run to end." onClick={runElsewhere} title="The same cells on that stack, beside the results kept here">Run there</Button>}
        <div className="flex-1" />
        {st.held.length > 0 && (
          <span className={open.length ? 'text-warning' : 'text-muted'}>
            {st.held.length === 1 ? 'One connection held' : `${st.held.length} connections held`}{open.length ? ', with a transaction open' : ''}
            <button className="ml-2 text-primary hover:underline disabled:opacity-50" disabled={working} onClick={notebook.closeSessions} title="An open transaction is rolled back">Close</button>
          </span>
        )}
      </div>
      {(st.save === 'conflict' || st.save === 'error') && (
        <div role="alert" className="flex flex-wrap items-center gap-2 border-b border-danger/40 bg-danger/10 px-3 py-1.5 text-xs text-danger">
          Not saved: {st.message}.
          {st.save === 'conflict'
            ? <><Button size="sm" variant="subtle" onClick={() => notebook.open(nb.id)}>Read it again</Button><Button size="sm" variant="subtle" onClick={doing(notebook.keepMine)}>Keep what is here</Button></>
            : <Button size="sm" variant="subtle" onClick={() => notebook.change({})}>Try again</Button>}
        </div>
      )}
      <div className="min-h-0 flex-1 space-y-3 overflow-auto p-3">
        {!cells.length && <p className="py-6 text-center text-sm text-muted">Empty. Add a note or a statement below, or press Add to notebook over a result.</p>}
        {cells.map((c, i) => (
          <NotebookCell key={c.id} cell={c} index={i} cells={cells} conns={conns} busy={st.busy === c.id} waiting={working} error={st.errors[c.id]}
            patch={(p) => setCells((cs) => cs.map((x) => (x.id === c.id ? { ...x, ...p } : x)))}
            onRun={() => run([c.id])}
            onMove={(by) => setCells((cs) => moveCell(cs, c.id, by))}
            onDuplicate={() => setCells((cs) => cs.flatMap((x) => (x.id === c.id ? [x, { ...x, ...newCell(x.kind) }] : [x])))}
            onDelete={() => setCells((cs) => cs.filter((x) => x.id !== c.id))}
            onOpenTab={() => openTab({ title: c.title || c.connection || 'Notebook', ...cellTab(c) })}
            onOpenValue={onOpenValue} say={say} />
        ))}
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
          Add
          {[['query', 'Statement'], ['note', 'Note'], ['chart', 'Chart'], ['check', 'Check'], ['run', 'Query Runner run']].map(([k, l]) => <Button key={k} size="sm" variant="subtle" onClick={() => add(k)}>{l}</Button>)}
        </div>
      </div>
    </div>
  )
}

// cellTab is a query cell as a tab's fields.
export function cellTab(c) {
  const t = { connectionId: c.connectionId || '', database: c.database || '', schema: c.schema || '' }
  if (c.engine === 'valkey') return { ...t, command: c.text }
  const q = c.engine === 'mongodb' ? mongoRequest(c.text) : null
  if (!q) return { ...t, [c.engine === 'mongodb' ? 'command' : 'sql']: c.text }
  const s = (v, d) => (v === undefined ? d : typeof v === 'string' ? v : JSON.stringify(v, null, 2))
  return { ...t, mongo: { collection: q.collection || '', operation: q.operation || 'find', filter: s(q.filter, '{}'), projection: s(q.projection, ''), sort: s(q.sort, ''), pipeline: s(q.pipeline, '[]'), skip: q.skip || 0 } }
}
