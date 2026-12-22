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
import { useSession } from '../../session/SessionProvider.jsx'
import { usePolling } from '../../lib/usePolling.jsx'
import { useDialog } from '../Dialog.jsx'
import { sendHandoff } from '../../lib/handoff.js'
import { sendToScratchboard } from '../../lib/scratch/bus.js'
import { casesApi } from '../../lib/casesApi.js'
import { ENGINE_LABEL, download, isDestructiveSQL } from '../../lib/dbxApi.js'
import { WATCH_EVERY, WATCH_FOR, connName, isRunnable, moveCell, mongoRequest, toConnection, newCell, notebook, notebookApi, useNotebook } from '../../lib/dbxNotebook.js'
import { NotebookCell } from './NotebookCell.jsx'
import { destructiveText } from '../../lib/dbxComplete.js'
import { writeVerb } from './measure/lib.js'

const slug = (t) => t.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'notebook'
// changes: running the cell would drop, delete or change something. A measured write is rolled
// back, and still locks what it touches.
export const changes = (c) => (c.kind === 'run' ? ((c.spec && c.spec.cards) || []).some((k) => !k.skip && [k.setupSQL, k.sql, k.teardownSQL].some((s) => isDestructiveSQL(s || '', ((c.servers || {})[k.id] || {}).engine || c.engine)))
  : c.kind !== 'query' || (c.explain && !c.measured) ? false
    : c.measured ? !!writeVerb(c.text)
      : ['mongodb', 'valkey'].includes(c.engine) ? destructiveText(c.text || '', c.engine) : isDestructiveSQL(c.text || '', c.engine))

// How often the page asks whether somebody else saved the notebook on screen.
const LOOK_MS = 4000

export function NotebookPane({ conn, conns = [], tab, openTab, say, onOpenValue }) {
  const st = useNotebook()
  const { nb } = st
  const [dialog, ask] = useDialog()
  const [where, setWhere] = useState('') // where else to run it: s:<stack> or c:<connection>
  const [timings, setTimings] = useState(false)
  const [withLab, setWithLab] = useState(false)
  const file = useRef(null)
  // A guest of a shared session who is not driving reads the notebook as it is saved, and saves nothing.
  const session = useSession()
  const watching = session.isGuest && !session.isDriver
  useEffect(() => { notebook.watch(watching) }, [watching])
  useEffect(() => { notebook.start(); return () => { notebook.flush() } }, [])
  usePolling(() => { notebook.look() }, LOOK_MS)

  const doing = (fn) => async (...a) => { try { await fn(...a) } catch (e) { say(e.message) } }
  const cells = (nb && nb.cells) || []
  const setCells = (f) => notebook.change((n) => ({ cells: f(n.cells) }))
  const here = () => (conn ? { connectionId: conn.id, connection: connName(conn), engine: conn.engine, database: (tab && tab.database) || '' } : {})
  const add = (kind) => {
    const lastRun = [...cells].reverse().find((c) => ['query', 'check', 'watch'].includes(c.kind))
    const on = lastRun ? { connectionId: lastRun.connectionId, connection: lastRun.connection, engine: lastRun.engine, database: lastRun.database } : here()
    const drawn = [...cells].reverse().find((c) => c.kind === 'query' || c.kind === 'check')
    const c = {
      note: () => newCell('note'), query: () => newCell('query', on), check: () => newCell('check', on),
      plan: () => newCell('query', { ...on, explain: true }), watch: () => newCell('watch', { ...on, everyS: WATCH_EVERY, forS: WATCH_FOR }),
      chart: () => newCell('chart', { chart: { from: drawn ? drawn.id : '' } }),
      run: () => newCell('run', ['mysql', 'postgres'].includes(on.engine) ? { connectionId: on.connectionId, connection: on.connection, engine: on.engine } : {}),
    }[kind]()
    setCells((cs) => [...cs, c])
  }
  // The first connection given to a cell goes to the others that have none: a notebook that ships
  // is pointed at a server once.
  const change = (cell, p) => setCells((cs) => cs.map((x) => {
    if (x.id === cell.id) return { ...x, ...p }
    return p.connectionId && !cell.connectionId && !x.connectionId && x.kind === cell.kind && x.engine === (p.engine || cell.engine)
      ? { ...x, connectionId: p.connectionId, connection: p.connection } : x
  }))

  const run = async (ids, opts) => {
    const risky = cells.filter((c) => (!ids || ids.includes(c.id)) && changes(c))
    if (risky.length && !await ask.confirm({
      title: ids && ids.length === 1 ? 'Run this cell?' : ids ? `Run ${ids.length} cells?` : 'Run every cell?', confirmLabel: 'Run', danger: true,
      body: risky.length === 1 ? 'One cell drops, deletes or changes something.' : `${risky.length} cells drop, delete or change something.`,
    })) return
    await notebook.flush()
    const end = await notebook.run(ids, conns, opts)
    const several = !ids || ids.length > 1
    if (several && end && end.why === 'failed') say('Stopped at the first cell that failed.')
    if (several && end && end.why === 'checks') say('Every cell ran. Some checks failed.')
  }
  const runElsewhere = doing(async () => {
    if (where.startsWith('c:')) {
      const c = conns.find((x) => x.id === where.slice(2))
      if (!c) { say('That connection is not running.'); return }
      const to = toConnection(cells, c)
      if (!to.ids.length) { say(`No cell here runs on ${ENGINE_LABEL[c.engine] || c.engine}.`); return }
      if (to.skipped) say(`${to.skipped} ${to.skipped === 1 ? 'cell is' : 'cells are'} for another engine and ${to.skipped === 1 ? 'is' : 'are'} not run.`)
      await run(to.ids, { map: to.map })
      return
    }
    const d = await notebookApi.targets(nb, Number(where.slice(2)))
    const asks = cells.filter(isRunnable).flatMap((c) => [
      ...(c.kind === 'run' && !c.connectionId ? [] : [{ id: c.connectionId || `:${c.engine}`, name: c.connection || c.engine || 'a cell without a connection' }]),
      ...Object.values(c.servers || {}).map((s) => ({ id: s.connectionId, name: s.connection || s.connectionId }))])
    const none = [...new Set(asks.filter((a) => !(d.targets || {})[a.id]).map((a) => a.name))]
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

  // ships lists the notebooks that come with DBCanvas. One is opened as a copy.
  const ships = (cls) => st.builtins.length > 0 && (
    <select aria-label="Notebooks that ship with DBCanvas" value="" onChange={(e) => doing(() => notebook.copyBuiltin(e.target.value, conn, (tab && tab.database) || ''))()} className={`${inputCls} w-auto py-1 text-xs ${cls}`}
      title="Checks in the order a person looks, for each engine. You get a copy of your own, set to the open tab's server when it is of that engine.">
      <option value="">Health checks…</option>
      {st.builtins.map((b) => <option key={b.id} value={b.id}>{b.title.replace(/^Health checks, /, '')}</option>)}
    </select>
  )
  const look = watching && <p role="status" className="border-b bg-primary/5 px-3 py-1.5 text-xs text-muted">You are watching this session. The notebook follows what is saved. Ask for control in the session panel to change or run it.</p>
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
          action={!watching && <div className="flex gap-2"><Button size="sm" onClick={doing(() => notebook.create({ title: 'Notebook' }))}>New notebook</Button><Button size="sm" variant="subtle" onClick={() => file.current.click()}>Import a file</Button>{ships('')}</div>} />
      </div>
    )
  }
  const working = st.all || !!st.busy
  const runnable = cells.some(isRunnable)
  const stacks = [...new Map(conns.map((c) => [c.stackId, c.stackName]))]
  const open = st.held.filter((s) => s.tx && s.tx.state !== 'none')
  return (
    <div className="flex h-full min-h-0 flex-col">
      {dialog}{picker}{look}
      <div className="flex flex-wrap items-center gap-2 border-b px-3 py-1.5 text-xs">
        <select aria-label="Notebook" value={nb.id} onChange={(e) => notebook.open(e.target.value)} className={`${inputCls} w-auto max-w-[200px] py-1 text-xs`}>
          {st.list.map((n) => <option key={n.id} value={n.id} disabled={!!n.problem}>{n.id === nb.id ? nb.title : n.title}{n.problem ? ' (does not read)' : ''}</option>)}
        </select>
        <input aria-label="Notebook title" readOnly={watching} value={nb.title} onChange={(e) => notebook.change({ title: e.target.value })} className={`${inputCls} w-48 py-1 text-xs`} />
        {!watching && (
          <>
            <Button size="sm" variant="subtle" onClick={doing(() => notebook.create({ title: 'Notebook' }))}><Icon.Plus size={12} /> New</Button>
            <Button size="sm" variant="subtle" onClick={() => file.current.click()}>Import</Button>
            {ships('')}
            <ConfirmButton size="sm" variant="ghost" confirmLabel="Delete it?" onConfirm={doing(notebook.remove)}>Delete</ConfirmButton>
          </>
        )}
        <span role="status" className="text-muted">{{ saved: 'Saved', pending: 'Saving…', saving: 'Saving…' }[st.save] || ''}</span>
        <div className="flex-1" />
        <label className="flex items-center gap-1 text-muted" title="Times are this machine's, so an export leaves them out."><input type="checkbox" checked={timings} onChange={(e) => setTimings(e.target.checked)} /> Timings</label>
        <label className="flex items-center gap-1 text-muted" title="Add the stack file that makes this lab again."><input type="checkbox" checked={withLab} onChange={(e) => setWithLab(e.target.checked)} /> Stack file</label>
        <select aria-label="Export or send" value="" onChange={(e) => send[e.target.value] && send[e.target.value]()} className={`${inputCls} w-auto py-1 text-xs`}
          title="Passwords are masked, and addresses and hosts from outside the stack are replaced.">
          <option value="">Export…</option>
          <option value="md">Markdown</option><option value="html">One HTML file</option><option value="json">Notebook file</option>
          {!watching && <option value="case">New investigation</option>}<option value="board">Scratchboard</option>
        </select>
      </div>
      {!watching && <div className="flex flex-wrap items-center gap-2 border-b bg-surface2/40 px-3 py-1.5 text-xs">
        {working
          ? <Button size="sm" variant="danger" onClick={notebook.stop}><Icon.Pause size={12} /> Stop</Button>
          : <Button size="sm" onClick={() => run(null)} disabled={!runnable} why="Add a statement first."><Icon.Play size={12} /> Run all</Button>}
        <select aria-label="Another stack or connection" value={where} onChange={(e) => setWhere(e.target.value)} className={`${inputCls} w-auto max-w-[220px] py-1 text-xs`}>
          <option value="">On another stack or connection…</option>
          <optgroup label="A stack, each cell on its own kind of server">{stacks.map(([id, name]) => <option key={id} value={`s:${id}`}>{name}</option>)}</optgroup>
          {stacks.map(([id, name]) => (
            <optgroup key={id} label={`One connection of ${name}`}>
              {conns.filter((c) => c.stackId === id).map((c) => <option key={c.id} value={`c:${c.id}`}>{c.label} · {ENGINE_LABEL[c.engine] || c.engine}</option>)}
            </optgroup>
          ))}
        </select>
        {where && <Button size="sm" variant="subtle" disabled={working || !runnable} why={working ? 'Wait for the run to end.' : 'Add a statement first.'} onClick={runElsewhere} title={where[0] === 'c' ? 'Every cell of its engine on that connection, beside the results kept here' : 'The same cells on that stack, beside the results kept here'}>Run there</Button>}
        <div className="flex-1" />
        {st.held.length > 0 && (
          <span className={open.length ? 'text-warning' : 'text-muted'}>
            {st.held.length === 1 ? 'One connection held' : `${st.held.length} connections held`}{open.length ? ', with a transaction open' : ''}
            <button className="ml-2 text-primary hover:underline disabled:opacity-50" disabled={working} onClick={notebook.closeSessions} title="An open transaction is rolled back">Close</button>
          </span>
        )}
      </div>}
      {st.both.length > 0 && (
        <div role="alert" className="space-y-1 border-b border-warning/40 bg-warning/10 px-3 py-1.5 text-xs">
          {st.both.map((b) => (
            <div key={b.id} className="flex flex-wrap items-center gap-2">
              <span>{b.theirs ? `You and somebody else both changed cell ${cells.findIndex((c) => c.id === b.id) + 1}. Yours is kept.` : `Somebody else deleted cell ${cells.findIndex((c) => c.id === b.id) + 1}, which you had changed. It is kept.`}</span>
              {b.theirs && (b.theirs.text || '') !== '' && <code className="min-w-0 max-w-[24rem] truncate" title={b.theirs.text}>Theirs: {b.theirs.text}</code>}
              <Button size="sm" variant="subtle" onClick={() => notebook.settle(b.id, true)}>{b.theirs ? 'Take theirs' : 'Delete it too'}</Button>
              <Button size="sm" variant="subtle" onClick={() => notebook.settle(b.id, false)}>Keep mine</Button>
            </div>
          ))}
        </div>
      )}
      {(st.save === 'gone' || st.save === 'error') && (
        <div role="alert" className="flex flex-wrap items-center gap-2 border-b border-danger/40 bg-danger/10 px-3 py-1.5 text-xs text-danger">
          {st.save === 'gone' ? 'Somebody deleted this notebook. What is here is not saved.' : `Not saved: ${st.message}.`}
          {st.save === 'gone'
            ? <Button size="sm" variant="subtle" onClick={doing(notebook.copy)}>Save it as a new one</Button>
            : <Button size="sm" variant="subtle" onClick={() => notebook.change({})}>Try again</Button>}
        </div>
      )}
      <div className="min-h-0 flex-1 space-y-3 overflow-auto p-3">
        {!cells.length && <p className="py-6 text-center text-sm text-muted">Empty. Add a note or a statement below, or press Add to notebook over a result.</p>}
        {cells.map((c, i) => (
          <NotebookCell key={c.id} cell={c} index={i} cells={cells} conns={conns} busy={st.busy === c.id} live={st.live[c.id]} readOnly={watching} waiting={working} error={st.errors[c.id]}
            patch={(p) => change(c, p)}
            onRun={() => run([c.id])}
            onMove={(by) => setCells((cs) => moveCell(cs, c.id, by))}
            onDuplicate={() => setCells((cs) => cs.flatMap((x) => (x.id === c.id ? [x, { ...x, ...newCell(x.kind) }] : [x])))}
            onDelete={() => setCells((cs) => cs.filter((x) => x.id !== c.id))}
            onOpenTab={() => openTab({ title: c.title || c.connection || 'Notebook', ...cellTab(c) })}
            onOpenValue={onOpenValue} say={say} />
        ))}
        {!watching && <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
          Add
          {[['query', 'Statement'], ['note', 'Note'], ['watch', 'Watch'], ['plan', 'Plan'], ['chart', 'Chart'], ['check', 'Check'], ['run', 'Query Runner run']].map(([k, l]) => <Button key={k} size="sm" variant="subtle" onClick={() => add(k)}>{l}</Button>)}
        </div>}
      </div>
    </div>
  )
}

// cellTab is a query cell as a tab's fields.
export function cellTab(c) {
  const t = { connectionId: c.connectionId || '', database: c.database || '', schema: c.schema || '', ...(c.params ? { params: c.params, paramTypes: c.paramTypes || {} } : {}) }
  if (c.engine === 'valkey') return { ...t, command: c.text }
  const q = c.engine === 'mongodb' ? mongoRequest(c.text) : null
  if (!q) return { ...t, [c.engine === 'mongodb' ? 'command' : 'sql']: c.text }
  const s = (v, d) => (v === undefined ? d : typeof v === 'string' ? v : JSON.stringify(v, null, 2))
  return { ...t, mongo: { collection: q.collection || '', operation: q.operation || 'find', filter: s(q.filter, '{}'), projection: s(q.projection, ''), sort: s(q.sort, ''), pipeline: s(q.pipeline, '[]'), skip: q.skip || 0 } }
}
