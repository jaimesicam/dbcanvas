// ResultSet: one result set of a tab, with everything that can be done from its rows: read more
// of them, sort and narrow them on the server, follow a foreign key, stage edits, pin and compare,
// export. DbxGrid draws the rows; this decides what they are rows of.
import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Badge, Button, inputCls } from '../ui.jsx'
import { DbxGrid } from '../DbxGrid.jsx'
import { cellText, dbxApi, fmtBytes, fmtDuration, fmtNumber, isBinary, isNull, request } from '../../lib/dbxApi.js'
import {
  FILTER_OPS, clientText, columnSummary, compareResults, conditionText, identityKey, keyColumns, pastedRows,
  quoteIdent, readsTable, rowIdentity, shapeSQL, sqlLiteral, stageCell, stageCounts, stageDelete, stageInsert, tableName,
} from '../../lib/dbxText.js'

export const resultsApi = {
  page: (req) => request('POST', '/api/dbexplorer/page', req),
  stage: (req) => request('POST', '/api/dbexplorer/stage', req),
  references: (req) => request('POST', '/api/dbexplorer/references', req),
  exportNew: (req) => request('POST', '/api/dbexplorer/exports', req),
  exportGet: (id) => request('GET', `/api/dbexplorer/exports/${id}`),
  exportStop: (id) => request('DELETE', `/api/dbexplorer/exports/${id}`),
}

// The most rows a page holds. Past it a browser tab is the wrong place, and the export is offered.
const MAX_DOCS = 50000 // what one MongoDB run may return
const MAX_LOADED = 100000
const SQL_ENGINES = ['mysql', 'postgres']
const errText = (e) => (e && (e.display || e.message)) || 'it failed'

// autoMode is how a result opens when the person has not said: one row is read vertically, as
// SHOW REPLICA STATUS is, unless it is one short value.
export function autoMode(set) {
  if (!set || (set.rows || []).length !== 1 || set.truncated) return 'grid'
  const cols = set.columns || []
  return cols.length > 1 || cellText(set.rows[0][0]).length > 80 ? 'records' : 'grid'
}

// shapeOf says what a set's rows are rows of: the shape the page wrote the statement from, the
// table when it is all of one, or the statement itself. null: not something that can be read again.
export function shapeOf(tab, set, engine, ref) {
  const stmt = (set.statement || '').trim()
  if (!SQL_ENGINES.includes(engine) || !stmt) return null
  if (tab.shape && tab.shape.sql.trim() === stmt) return tab.shape.shape
  if (readsTable(stmt, ref, engine) && !/\b(WHERE|ORDER\s+BY|OFFSET)\b/i.test(stmt)) return { ref, where: [], order: [] }
  return /^\s*(SELECT|WITH|TABLE|VALUES)\b/i.test(stmt) ? { sql: stmt, where: [], order: [] } : null
}

// computed are the columns a server fills in itself and refuses in an INSERT.
export const computed = (detail, engine) => ((detail && detail.columns) || [])
  .filter((c) => (engine === 'mysql' ? /\b(STORED|VIRTUAL|PERSISTENT)\s+GENERATED\b/i.test(c.extra || '') : c.extra === 'generated' && c.default))
  .map((c) => c.name)

export function ResultSet({ tab, conn, set, index, only, res, detail, patch, onRun, onOpenValue, onEditRow, ensureSession, say }) {
  const engine = conn ? conn.engine : ''
  const ref = tab.object ? tab.object.ref : null
  const rows = set.rows || []
  const [busy, setBusy] = useState(false)
  const [dialog, setDialog] = useState(null) // {kind, ...}
  const [narrow, setNarrow] = useState(false)

  const shape = useMemo(() => (only ? shapeOf(tab, set, engine, ref) : null), [only, tab, set, engine, ref])
  // A row of the table, and not of a join that has its columns: what editing and links rest on.
  const ofTable = !!detail && !!ref && readsTable(set.statement, ref, engine)
  const mode = tab.vertical ? 'records' : tab.rowsView || autoMode(set)

  const runShape = (next) => {
    const sql = shapeSQL(engine, next, { limit: next.ref ? tab.limit : 0 })
    patch({ shape: { sql, shape: next }, ...(next.ref ? { sql } : {}) })
    return onRun({ sql })
  }

  // ---- more rows

  const mongo = engine === 'mongodb' && readsDocs(set.statement)
  const limit = Number(tab.limit) || 500
  const full = set.truncated || (!!shape && !!shape.ref && !set.atEnd && rows.length > 0 && rows.length % limit === 0)
  const readable = mongo || (SQL_ENGINES.includes(engine) && /^\s*(SELECT|WITH|TABLE|VALUES|SHOW)\b/i.test(set.statement || ''))
  const put = (next) => patch({ result: { ...tab.result, sets: tab.result.sets.map((s, i) => (i === index ? { ...s, ...next } : s)) } })
  const loadMore = async () => {
    setBusy(true)
    try {
      const ses = conn.engine === 'mongodb' ? {} : await ensureSession()
      if (ses.error) { say(errText(ses.error)); return }
      const base = { connectionId: tab.connectionId, database: tab.database, schema: tab.schema, sessionId: ses.session ? ses.session.id : '', limit, queryId: `more-${Date.now()}` }
      let r
      let from = rows.length
      if (mongo) {
        // From the start again: the columns are the fields of all the documents shown, so a page
        // read on its own would have others.
        from = 0
        r = await dbxApi.query({ ...base, limit: rows.length + limit, command: set.statement })
      } else if (shape && shape.ref) {
        // Without an order a server may return the pages of a table in any, so the key gives one,
        // and the first page is read again in it.
        let s = shape
        if (!shape.order.length && keyColumns(detail).length) { s = { ...shape, order: keyColumns(detail).map((name) => ({ name, dir: 'asc' })) }; from = 0 }
        const n = from ? limit : rows.length + limit
        r = await dbxApi.query({ ...base, limit: n, sql: shapeSQL(engine, s, { limit: n, offset: from }) })
        if (!r.error && s !== shape) {
          const sql = shapeSQL(engine, s, { limit })
          patch({ sql, shape: { sql, shape: s } })
          r.sets[0].statement = sql
        }
      } else {
        r = await resultsApi.page({ ...base, sql: set.statement, offset: from })
      }
      if (r.session) patch({ session: r.sessionEnded ? null : r.session })
      if (r.error) { say(errText(r.error)); return }
      const got = r.sets[0]
      const same = !(got.rows || []).length || got.columns.length === set.columns.length
      if (!same) { say('The statement now returns other columns. Run it again.'); return }
      const next = from ? [...rows, ...(got.rows || [])] : got.rows
      put({
        rows: next, rowCount: next.length, truncated: got.truncated, atEnd: next.length < (from + (from ? limit : rows.length + limit)),
        ...(from ? {} : { statement: got.statement }),
        ...(set.documents ? { documents: [...set.documents, ...(got.documents || [])] } : {}),
      })
    } catch (e) { say(e.message) } finally { setBusy(false) }
  }
  const estimate = shape && shape.ref && !shape.where.length && detail && detail.rowEstimate != null ? Number(detail.rowEstimate) : null
  const more = full && readable && rows.length < (mongo ? MAX_DOCS : MAX_LOADED) ? {
    label: `Next ${fmtNumber(limit)} rows`, busy, onClick: loadMore,
    title: mongo ? 'Runs the statement again for more documents. Without a sort the server may return them in another order.'
      : shape && shape.ref ? `Reads on in the order of ${shape.order.length ? shape.order.map((o) => o.name).join(', ') : (keyColumns(detail).join(', ') || 'the server, which may change between pages')}.${estimate !== null ? ` The table has about ${fmtNumber(estimate)} rows.` : ''}`
        : 'Runs the statement again and skips the rows already here. Without an ORDER BY the server may return them in another order.',
  } : null

  // ---- staged edits

  const owner = ref ? tableName(engine, ref) : ''
  const staged = tab.staged && tab.staged.table === owner ? tab.staged.list : []
  const setStaged = (list) => patch({ staged: list.length ? { table: owner, list } : null })
  const canStage = ofTable && detail.editable && SQL_ENGINES.includes(engine)
  const stage = useMemo(() => {
    if (!canStage) return null
    const byKey = new Map(staged.map((x) => [x.key, x]))
    const infos = new Map(detail.columns.map((c) => [c.name, c]))
    const made = new Set(computed(detail, engine))
    const keyOf = (row) => identityKey(rowIdentity(detail, set.columns, row, engine))
    return {
      key: keyOf,
      change: (row) => (staged.length ? byKey.get(keyOf(row)) : null) || null,
      nullable: (i) => !!infos.get(set.columns[i].name)?.nullable,
      canEdit: (i, row) => infos.has(set.columns[i].name) && !made.has(set.columns[i].name) && !isBinary(row[i])
        && !/^(bit|geometry|binary|varbinary|bytea|\w*blob)$/i.test(set.columns[i].databaseType || '') && !!keyOf(row),
      edit: (row, i, text) => {
        const col = set.columns[i]
        setStaged(stageCell(staged, rowIdentity(detail, set.columns, row, engine), col.name, text, textOf(row[i], col, engine)))
      },
      remove: (row) => setStaged(stageDelete(staged, rowIdentity(detail, set.columns, row, engine))),
    }
  }, [canStage, staged, detail, set.columns, engine]) // eslint-disable-line react-hooks/exhaustive-deps
  const openRowForm = (m, row) => onEditRow({
    mode: m, tab, conn, detail, row, columns: set.columns,
    // Collected with the others; the form of an engine without staged edits applies by itself.
    ...(stage ? { stage: (values) => {
      if (m === 'insert') { setStaged(stageInsert(staged, values)); return }
      const id = rowIdentity(detail, set.columns, row, engine)
      setStaged(set.columns.reduce((l, c, i) => (c.name in values ? stageCell(l, id, c.name, values[c.name], textOf(row[i], c, engine)) : l), staged))
    } } : {}),
  })

  // ---- following a foreign key

  const openIn = async (next, where) => {
    if (tab.running) { say('Wait for the statement to finish first.'); return }
    if (staged.length) { say('Apply or discard the staged changes first.'); return }
    const crumb = { title: tab.title, label: crumbLabel(tab, shape), object: tab.object, sql: tab.sql, result: tab.result, shape: tab.shape, schema: tab.schema, rowsView: tab.rowsView, vertical: tab.vertical }
    const to = { ref: next, where, order: [] }
    const sql = shapeSQL(engine, to, { limit: tab.limit })
    patch({
      trail: [...(tab.trail || []), crumb].slice(-10), object: { ref: next, detail: null }, title: next.name, sql, schema: next.schema || tab.schema,
      shape: { sql, shape: to }, result: null, rowsView: '', vertical: false, view: 'results',
    })
    const [d] = await Promise.all([
      dbxApi.object(tab.connectionId, { database: next.database, schema: next.schema, name: next.name, kind: 'table', allowWrites: tab.armed ? '1' : '' }).catch((e) => ({ error: { message: e.message } })),
      onRun({ sql }),
    ])
    patch({ object: { ref: next, detail: d && d.error ? null : d, error: d && d.error } })
  }
  const target = (schema, name) => (engine === 'mysql' ? { database: schema || ref.database, schema: '', name, kind: 'table' } : { database: ref.database, schema: schema || 'public', name, kind: 'table' })
  const fks = (ofTable && detail.foreignKeys) || []
  const cond = (row, from, to) => {
    const out = []
    for (let k = 0; k < from.length; k += 1) {
      const i = set.columns.findIndex((c) => c.name === from[k])
      if (i < 0 || isNull(row[i])) return null
      out.push({ name: to[k], op: '=', lit: sqlLiteral(row[i], set.columns[i], engine), text: textOf(row[i], set.columns[i], engine) })
    }
    return out
  }
  const link = fks.length ? (row, i) => {
    const name = set.columns[i].name
    for (const f of fks) {
      const where = f.columns.includes(name) ? cond(row, f.columns, f.refColumns) : null
      if (where) return { title: `Go to the row of ${f.refTable} with ${where.map((w) => `${w.name} ${w.text}`).join(', ')}`, go: () => openIn(target(f.refSchema, f.refTable), where) }
    }
    return null
  } : null

  // ---- the server's sort and filter

  const canShape = !!shape && !tab.running
  const guard = (fn) => (...a) => (staged.length ? say('Apply or discard the staged changes first.') : fn(...a))
  const serverSort = canShape ? guard((i, dir) => runShape({ ...shape, order: [{ name: set.columns[i].name, dir }] })) : null
  const filterByValue = canShape ? guard(({ col, value }) => runShape({
    ...shape, where: [...shape.where, isNull(value) ? { name: col.name, op: 'null' } : { name: col.name, op: '=', lit: sqlLiteral(value, col, engine), text: textOf(value, col, engine).slice(0, 60) }],
  })) : null

  const grid = (
    <DbxGrid
      columns={set.columns} rows={rows} truncated={set.truncated} rowLimit={rows.length} engine={engine}
      name={tab.title} table={ref ? ref.name : ''}
      mode={mode} onMode={(m) => patch({ rowsView: m, vertical: false })}
      editable={!!(detail && detail.editable && (ofTable || !SQL_ENGINES.includes(engine)))} stage={stage} link={link}
      onReferences={ofTable && SQL_ENGINES.includes(engine) ? (row) => setDialog({ kind: 'references', row }) : null}
      onServerSort={serverSort} onFilterByValue={filterByValue}
      onSummary={(i) => setDialog({ kind: 'summary', i })}
      more={more} onExport={canExport(conn, tab, set) ? () => setDialog({ kind: 'export' }) : null}
      onOpenValue={onOpenValue}
      onInsertRow={() => openRowForm('insert')}
      onPasteRows={stage ? () => setDialog({ kind: 'paste' }) : null}
      onEditRow={(row) => openRowForm('update', row)}
      footerExtra={(
        <>
          {detail && !detail.editable && detail.editReason && <span className="text-[11px] text-muted" title={detail.editReason}>rows cannot be edited</span>}
          {detail && detail.editable && ref && SQL_ENGINES.includes(engine) && !ofTable && (
            <span className="text-[11px] text-muted" title={`Rows can be edited when the statement is SELECT * FROM ${ref.name}, with a WHERE or an ORDER BY if you like.`}>not rows of {ref.name}</span>
          )}
          {canShape && <button onClick={() => setNarrow((v) => !v)} aria-expanded={narrow} className="rounded-md border px-2 py-1 text-xs hover:bg-surface2" title="Narrow the rows on the server, not only the ones fetched">Where</button>}
          {!tab.pinned && index === 0 && <button onClick={() => patch({ pinned: { set, title: tab.title } })} className="rounded-md border px-2 py-1 text-xs hover:bg-surface2" title="Keep this result beside the next one, to compare them"><Icon.Pin size={11} className="inline" /> Pin</button>}
        </>
      )}
    />
  )

  return (
    <div className="flex h-full min-h-0 flex-col">
      {index === 0 && tab.trail && tab.trail.length > 0 && <Trail tab={tab} patch={patch} here={crumbLabel(tab, shape)} blocked={staged.length > 0} say={say} />}
      {shape && (narrow || shape.where.length > 0 || shape.order.length > 0) && (
        <ShapeBar columns={set.columns} shape={shape} adding={narrow} onAdd={(w) => { setNarrow(false); guard(runShape)({ ...shape, where: [...shape.where, w] }) }} onShape={guard(runShape)} />
      )}
      {staged.length > 0 && (
        <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-warning/40 bg-warning/10 px-3 py-1.5 text-xs">
          <span className="font-medium text-warning">{staged.length} {staged.length === 1 ? 'row' : 'rows'} staged</span>
          <span className="text-muted">{stageCounts(staged)}. Nothing is written until you apply.</span>
          <div className="flex-1" />
          <Button size="sm" variant="subtle" onClick={() => setStaged([])}>Discard</Button>
          <Button size="sm" onClick={() => setDialog({ kind: 'review' })}>Review and apply</Button>
        </div>
      )}
      {tab.pinned && index === 0 ? (
        <div className="flex min-h-0 flex-1">
          <div className="flex min-h-0 w-1/2 flex-col border-r">
            <div className="flex shrink-0 items-center gap-2 border-b bg-surface2/40 px-2 py-1 text-xs">
              <Icon.Pin size={11} className="text-primary" />
              <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-muted" title={tab.pinned.set.statement}>{tab.pinned.set.statement || tab.pinned.title}</span>
              <button className="text-primary hover:underline" onClick={() => setDialog({ kind: 'compare' })}>Compare</button>
              <button aria-label="Unpin" title="Unpin" className="text-muted hover:text-fg" onClick={() => patch({ pinned: null })}><Icon.Close size={11} /></button>
            </div>
            <div className="min-h-0 flex-1"><DbxGrid columns={tab.pinned.set.columns} rows={tab.pinned.set.rows || []} name="pinned" engine={engine} mode={tab.pinned.mode || mode} onMode={(m) => patch({ pinned: { ...tab.pinned, mode: m } })} onOpenValue={onOpenValue} /></div>
          </div>
          <div className="min-h-0 w-1/2">{grid}</div>
        </div>
      ) : <div className="min-h-0 flex-1">{grid}</div>}

      {dialog && dialog.kind === 'review' && (
        <ReviewDialog tab={tab} conn={conn} refTo={ref} list={staged} ensureSession={ensureSession} onClose={() => setDialog(null)}
          onDrop={(k) => { const l = staged.filter((x) => x.key !== k); setStaged(l); if (!l.length) setDialog(null) }}
          onSession={(s) => patch({ session: s })}
          onApplied={(r) => {
            setDialog(null)
            patch({ staged: null })
            say(`${r.affectedRows} ${r.affectedRows === 1 ? 'row' : 'rows'} written${r.open ? ', in the transaction this tab has open. Commit to keep them.' : ' and committed.'}`)
            onRun({ sql: set.statement })
          }} />
      )}
      {dialog && dialog.kind === 'paste' && (
        <PasteDialog detail={detail} skip={computed(detail, engine)} onClose={() => setDialog(null)}
          onAdd={(list) => { setStaged(list.reduce((l, v) => stageInsert(l, v), staged)); setDialog(null) }} />
      )}
      {dialog && dialog.kind === 'references' && (
        <ReferencesDialog tab={tab} engine={engine} refTo={ref} set={set} row={dialog.row} onClose={() => setDialog(null)}
          onOpen={(f) => {
            const where = cond(dialog.row, f.refColumns, f.columns)
            setDialog(null)
            if (where) openIn(target(f.schema, f.table), where)
          }} />
      )}
      {dialog && dialog.kind === 'export' && (
        <ExportDialog tab={tab} conn={conn} engine={engine} set={set} shape={shape} detail={detail} ensureSession={ensureSession} onClose={() => setDialog(null)} />
      )}
      {dialog && dialog.kind === 'summary' && (
        <SummaryDialog tab={tab} engine={engine} set={set} i={dialog.i} shape={shape} ensureSession={ensureSession} onClose={() => setDialog(null)} />
      )}
      {dialog && dialog.kind === 'compare' && tab.pinned && (
        <CompareDialog a={tab.pinned.set} b={set} engine={engine} detail={detail} onClose={() => setDialog(null)} />
      )}
    </div>
  )
}

const textOf = (v, col, engine) => (isNull(v) ? null : clientText(v, col, engine))

const canExport = (conn, tab, set) => !!conn && conn.transport !== 'exec' && (
  (SQL_ENGINES.includes(conn.engine) && /^\s*(SELECT|WITH|TABLE|VALUES|SHOW)\b/i.test(set.statement || ''))
  || (conn.engine === 'mongodb' && readsDocs(set.statement)))

// readsDocs: one find or aggregate in shell text, the statement of every MongoDB result.
const readsDocs = (text) => /^\s*db\.[\s\S]*\.(find|aggregate)\s*\(/.test(text || '')

function crumbLabel(tab, shape) {
  const w = shape && shape.where && shape.where.length ? ` (${shape.where.map(conditionText).join(', ')})` : ''
  return (tab.object ? tab.object.ref.name : tab.title) + w
}

// Trail is the way back along the foreign keys followed.
function Trail({ tab, patch, here, blocked, say }) {
  const back = (i) => {
    if (blocked) { say('Apply or discard the staged changes first.'); return }
    if (tab.running) { say('Wait for the statement to finish first.'); return }
    const { label, ...was } = tab.trail[i]
    patch({ ...was, trail: tab.trail.slice(0, i), view: 'results' })
  }
  return (
    <nav aria-label="Rows followed" className="flex shrink-0 flex-wrap items-center gap-1 border-b bg-surface2/40 px-3 py-1 text-xs">
      {tab.trail.map((t, i) => (
        <span key={i} className="flex items-center gap-1">
          <button onClick={() => back(i)} className="max-w-[18rem] truncate text-primary hover:underline" title={`Back to ${t.label}`}>{t.label}</button>
          <span className="text-muted">›</span>
        </span>
      ))}
      <span className="max-w-[24rem] truncate font-medium">{here}</span>
    </nav>
  )
}

function ShapeBar({ columns, shape, adding, onAdd, onShape }) {
  const [w, setW] = useState({ name: columns[0].name, op: '=', text: '' })
  const small = `${inputCls} w-auto py-0.5 text-xs`
  const chip = 'flex items-center gap-1 rounded-full border bg-surface px-2 py-0.5'
  const bare = w.op === 'null' || w.op === 'notnull'
  return (
    <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-1.5 text-xs">
      <span className="text-muted">On the server</span>
      {shape.where.map((x, i) => (
        <span key={i} className={chip}><span className="max-w-[20rem] truncate font-mono text-[11px]">{conditionText(x)}</span>
          <button aria-label={`Remove ${conditionText(x)}`} onClick={() => onShape({ ...shape, where: shape.where.filter((_, k) => k !== i) })}><Icon.Close size={10} /></button></span>
      ))}
      {shape.order.length > 0 && (
        <span className={chip}><span className="font-mono text-[11px]">order by {shape.order.map((o) => `${o.name}${o.dir === 'desc' ? ' desc' : ''}`).join(', ')}</span>
          <button aria-label="Remove the order" onClick={() => onShape({ ...shape, order: [] })}><Icon.Close size={10} /></button></span>
      )}
      {adding && (
        <form className="flex flex-wrap items-center gap-1" onSubmit={(e) => { e.preventDefault(); onAdd(bare ? { name: w.name, op: w.op } : w) }}>
          <select aria-label="Column" className={small} value={w.name} onChange={(e) => setW({ ...w, name: e.target.value })}>
            {columns.map((c, i) => <option key={i} value={c.name}>{c.name}</option>)}
          </select>
          <select aria-label="Condition" className={small} value={w.op} onChange={(e) => setW({ ...w, op: e.target.value })}>
            {FILTER_OPS.map((o) => <option key={o.id} value={o.id}>{o.label}</option>)}
          </select>
          {!bare && <input aria-label="Value" autoFocus className={small} value={w.text} onChange={(e) => setW({ ...w, text: e.target.value })} />}
          <Button size="sm" type="submit">Run</Button>
        </form>
      )}
    </div>
  )
}

// ------------------------------------------------------------------ dialogs

function Box({ title, sub, onClose, children, footer, wide }) {
  useEffect(() => {
    const key = (e) => { if (e.key === 'Escape') onClose() }
    addEventListener('keydown', key)
    return () => removeEventListener('keydown', key)
  }, [onClose])
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div role="dialog" aria-label={title} onMouseDown={(e) => e.stopPropagation()}
        className={`flex max-h-[85vh] w-full flex-col rounded-xl border bg-surface shadow-2xl ${wide ? 'max-w-4xl' : 'max-w-2xl'}`}>
        <div className="flex items-start justify-between gap-3 border-b px-4 py-2.5">
          <div className="min-w-0"><h3 className="text-sm font-semibold">{title}</h3>{sub && <p className="mt-0.5 text-xs text-muted">{sub}</p>}</div>
          <Button aria-label="Close" size="sm" variant="ghost" onClick={onClose}><Icon.Close size={14} /></Button>
        </div>
        <div className="min-h-0 flex-1 overflow-auto p-4 text-xs">{children}</div>
        {footer && <div className="flex items-center justify-end gap-2 border-t px-4 py-2.5">{footer}</div>}
      </div>
    </div>
  )
}
const Problem = ({ children }) => <div role="alert" className="mt-3 whitespace-pre-wrap rounded-lg border border-danger/40 bg-danger/5 p-2 text-xs text-danger">{children}</div>
const Pre = ({ children }) => <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-words rounded-md border bg-bg p-2 font-mono text-[11px]">{children}</pre>

export function ReviewDialog({ tab, conn, refTo, list, ensureSession, onClose, onDrop, onSession, onApplied, initial = null }) {
  const [state, setState] = useState(initial || { busy: true })
  const req = (preview, sessionId) => ({
    connectionId: tab.connectionId, sessionId, database: refTo.database, schema: refTo.schema, object: refTo.name, preview,
    allowWrites: !!(tab.armed && conn.unlockable),
    changes: list.map((x) => ({ op: x.op, values: x.values, identity: x.identity })),
  })
  const send = async (preview) => {
    setState((s) => ({ ...s, busy: true, error: null }))
    try {
      const ses = await ensureSession()
      if (ses.error || !ses.session) {
        setState({ error: { message: ses.error ? errText(ses.error) : 'Changes are applied in one transaction on a connection the tab holds, and this route cannot hold one.' } })
        return
      }
      const r = await resultsApi.stage(req(preview, ses.session.id))
      if (r.session) onSession(r.sessionEnded ? null : r.session)
      if (r.applied) { onApplied(r); return }
      setState((s) => ({ statements: r.statements && r.statements.length === list.length ? r.statements : s.statements, error: r.error, failed: r.failed, warnings: r.warnings, tried: !preview }))
    } catch (e) { setState((s) => ({ ...s, busy: false, error: { message: e.message } })) }
  }
  useEffect(() => { if (!initial) send(true) }, [list.length]) // eslint-disable-line react-hooks/exhaustive-deps
  const open = tab.session && tab.session.tx && tab.session.tx.state === 'open'
  return (
    <Box wide title="Review the changes" onClose={onClose}
      sub={open ? 'They go into the transaction this tab has open, and are kept when you commit it.' : 'All of them in one transaction, or none.'}
      footer={(
        <>
          <Button size="sm" variant="subtle" onClick={onClose}>Not yet</Button>
          <Button size="sm" disabled={state.busy || !state.statements} why={state.busy ? 'Reading the statements.' : 'The changes could not be written as statements.'} onClick={() => send(false)}>
            Apply {list.length} {list.length === 1 ? 'change' : 'changes'}
          </Button>
        </>
      )}>
      {state.error && (
        <Problem>{state.tried ? 'Nothing was written. ' : ''}{errText(state.error)}{state.error.detail ? `\n${state.error.detail}` : ''}{state.error.hint ? `\n${state.error.hint}` : ''}</Problem>
      )}
      <ol className="mt-1 space-y-1">
        {list.map((x, i) => (
          <li key={x.key} className={`flex items-start gap-2 rounded-md border p-2 ${state.failed === i + 1 ? 'border-danger/60 bg-danger/5' : ''}`}>
            <span className="w-6 shrink-0 text-right tabular-nums text-muted">{i + 1}</span>
            <code className="min-w-0 flex-1 whitespace-pre-wrap break-words font-mono text-[11px]">{state.statements ? state.statements[i] : `${x.op}…`}</code>
            <button aria-label={`Drop change ${i + 1}`} title="Drop this change" className="shrink-0 text-muted hover:text-danger" onClick={() => onDrop(x.key)}><Icon.Close size={12} /></button>
          </li>
        ))}
      </ol>
      {state.warnings && state.warnings.length > 0 && <p className="mt-3 text-warning">{state.warnings.join('\n')}</p>}
    </Box>
  )
}

export function PasteDialog({ detail, skip, onClose, onAdd, initial = '' }) {
  const [text, setText] = useState(initial)
  const got = useMemo(() => pastedRows(text, (detail.columns || []).filter((c) => !skip.includes(c.name))), [text, detail, skip])
  return (
    <Box title="Paste rows" onClose={onClose} sub="Copy the cells in a spreadsheet and paste them here. A first line with column names says which is which; an empty cell takes the column's default, and NULL is NULL."
      footer={<><Button size="sm" variant="subtle" onClick={onClose}>Cancel</Button><Button size="sm" disabled={!got.rows.length} why="Paste some rows first." onClick={() => onAdd(got.rows)}>Stage {fmtNumber(got.rows.length)} new {got.rows.length === 1 ? 'row' : 'rows'}</Button></>}>
      <textarea aria-label="Rows" autoFocus rows={8} value={text} onChange={(e) => setText(e.target.value)} spellCheck={false}
        className="ui-input w-full rounded-md border bg-bg p-2 font-mono text-xs outline-none focus:border-primary" />
      {got.error && <Problem>{got.error}</Problem>}
      {got.rows.length > 0 && <p className="mt-2 text-muted">{got.named ? 'Columns taken from the first line' : 'Columns in the order of the table'}: {got.columns.slice(0, 12).join(', ')}{got.columns.length > 12 ? '…' : ''}</p>}
    </Box>
  )
}

export function ReferencesDialog({ tab, engine, refTo, set, row, onClose, onOpen, initial = null }) {
  const [d, setD] = useState(initial)
  useEffect(() => {
    if (initial) return
    const values = Object.fromEntries(set.columns.map((c, i) => [c.name, isBinary(row[i]) ? row[i] : textOf(row[i], c, engine)]))
    resultsApi.references({ connectionId: tab.connectionId, database: refTo.database, schema: refTo.schema, name: refTo.name, row: values })
      .then(setD).catch((e) => setD({ error: { message: e.message } }))
  }, []) // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <Box title={`What points at this row of ${refTo.name}`} onClose={onClose} sub="From the foreign keys of other tables. Counted on another connection, so rows this tab has not committed are not in it.">
      {!d && <p className="text-muted">Counting…</p>}
      {d && d.error && <Problem>{errText(d.error)}</Problem>}
      {d && d.references && !d.references.length && <p className="text-muted">No foreign key points at this table.</p>}
      {d && (d.references || []).map((f) => (
        <button key={`${f.schema}.${f.table}.${f.name}`} disabled={!f.count} onClick={() => onOpen(f)}
          className="flex w-full items-center gap-3 border-b px-2 py-1.5 text-left last:border-b-0 enabled:hover:bg-surface2">
          <span className="min-w-0 flex-1">
            <span className="font-medium">{f.schema && f.schema !== (refTo.schema || refTo.database) ? `${f.schema}.` : ''}{f.table}</span>
            <span className="ml-2 text-muted">{f.columns.join(', ')}</span>
            {f.error && <span className="block text-warning">{f.error}</span>}
          </span>
          <span className="shrink-0 tabular-nums">{f.count != null ? `${Number(f.count).toLocaleString('en')}${f.more ? ' or more' : ''} ${f.count === 1 ? 'row' : 'rows'}` : 'not counted'}</span>
        </button>
      ))}
    </Box>
  )
}

export function ExportDialog({ tab, conn, engine, set, shape, detail, ensureSession, onClose, initial = null }) {
  const mongo = engine === 'mongodb'
  const [format, setFormat] = useState(mongo ? 'json' : 'csv')
  const [table, setTable] = useState(tab.object ? tab.object.ref.name : '')
  const [x, setX] = useState(initial)
  const [err, setErr] = useState('')
  const [starting, setStarting] = useState(false)
  // A table's page is limited; its export is not.
  const sql = mongo ? '' : shape && shape.ref ? shapeSQL(engine, shape) : set.statement
  const on = x && (x.state === 'running' || x.state === 'ready')
  useEffect(() => {
    if (!on) return undefined
    const t = setInterval(() => resultsApi.exportGet(x.id).then(setX).catch((e) => { setErr(e.message); setX(null) }), 1000)
    return () => clearInterval(t)
  }, [on, x && x.id]) // eslint-disable-line react-hooks/exhaustive-deps
  const start = async () => {
    setErr('')
    setStarting(true)
    try {
      const ses = mongo ? {} : await ensureSession()
      if (ses.error) { setErr(errText(ses.error)); return }
      const r = await resultsApi.exportNew({
        connectionId: tab.connectionId, sessionId: ses.session ? ses.session.id : '', database: tab.database, sql, format, table,
        skip: format === 'sql' ? computed(detail, engine) : [], name: tab.title,
        ...(mongo ? { command: set.statement } : {}),
      })
      setX(r)
      const a = document.createElement('a')
      a.href = `/api/dbexplorer/exports/${r.id}/file`
      a.download = ''
      document.body.appendChild(a)
      a.click()
      a.remove()
    } catch (e) { setErr(e.message) } finally { setStarting(false) }
  }
  return (
    <Box title="Export every row" onClose={onClose}
      sub={`Streamed from ${conn ? conn.label : 'the server'} to a file, past the limit of the page.${mongo ? '' : ' The tab is busy until it ends.'}`}
      footer={(
        <>
          <Button size="sm" variant="subtle" onClick={onClose}>Close</Button>
          {on ? <Button size="sm" variant="danger" onClick={() => resultsApi.exportStop(x.id).then(setX).catch((e) => setErr(e.message))}>Stop</Button>
            : <Button size="sm" onClick={start} disabled={starting || (format === 'sql' && !table.trim())} why="Name the table first.">Export</Button>}
        </>
      )}>
      <div className="flex flex-wrap items-center gap-4">
        {(mongo ? [['json', 'JSON']] : [['csv', 'CSV'], ['json', 'JSON'], ['sql', 'INSERT statements']]).map(([id, label]) => (
          <label key={id} className="flex items-center gap-1"><input type="radio" name="dbx-export" checked={format === id} onChange={() => setFormat(id)} /> {label}</label>
        ))}
        {format === 'sql' && <label className="flex items-center gap-1">into <input aria-label="Table" value={table} onChange={(e) => setTable(e.target.value)} placeholder="table name" className={`${inputCls} w-auto py-0.5 text-xs`} /></label>}
      </div>
      {sql && <div className="mt-3"><Pre>{sql}</Pre></div>}
      {err && <Problem>{err}</Problem>}
      {x && (
        <p role="status" className="mt-3 flex items-center gap-2">
          <Badge tone={{ done: 'success', failed: 'danger', stopped: 'warning' }[x.state] || 'primary'}>{{ ready: 'starting', running: 'writing', done: 'done', failed: 'failed', stopped: 'stopped' }[x.state]}</Badge>
          <span className="tabular-nums text-muted">{Number(x.rows).toLocaleString('en')} rows, {fmtBytes(x.bytes)}{x.durationMs ? `, ${fmtDuration(x.durationMs)}` : ''}</span>
        </p>
      )}
      {x && x.error && <Problem>{x.error}{'\n'}The file is not complete.</Problem>}
    </Box>
  )
}

export function SummaryDialog({ tab, engine, set, i, shape, ensureSession, onClose }) {
  const col = set.columns[i]
  const s = useMemo(() => columnSummary(set.rows || [], i, col, engine), [set, i, col, engine])
  const [all, setAll] = useState(null)
  const c = quoteIdent(engine, col.name)
  const sql = shape ? `SELECT COUNT(*) AS n, COUNT(${c}) AS filled, COUNT(DISTINCT ${c}) AS distinct_values, MIN(${c}) AS lowest, MAX(${c}) AS highest\n${shapeSQL(engine, { ...shape, order: [] }).replace(/^SELECT \* /, '')}` : ''
  const live = useRef(true)
  useEffect(() => { live.current = true; return () => { live.current = false } }, [])
  const measure = async () => {
    setAll({ busy: true })
    try {
      const ses = await ensureSession()
      const r = ses.error ? { error: ses.error } : await dbxApi.query({ connectionId: tab.connectionId, sessionId: ses.session ? ses.session.id : '', database: tab.database, sql, limit: 1 })
      if (live.current) setAll(r.error ? { error: errText(r.error) } : { row: r.sets[0].rows[0], columns: r.sets[0].columns })
    } catch (e) { if (live.current) setAll({ error: e.message }) }
  }
  const top = Math.max(1, ...s.bins.map((b) => b.n))
  const line = (label, v) => <div className="flex justify-between gap-4 border-b px-2 py-1 last:border-b-0"><span className="text-muted">{label}</span><span className="min-w-0 truncate text-right font-mono" title={String(v ?? '')}>{v ?? '—'}</span></div>
  const n = (v) => Number(cellText(v)).toLocaleString('en')
  return (
    <Box title={col.name} sub={`Over the ${fmtNumber(s.rows)} rows fetched`} onClose={onClose}>
      <div className="grid gap-4 sm:grid-cols-2">
        <div className="rounded-lg border">
          {line('Distinct values', n(s.distinct))}{line('NULL', n(s.nulls))}{line('Lowest', s.min)}{line('Highest', s.max)}
        </div>
        <div>
          {s.bins.length > 0 && (
            <div className="flex h-24 items-end gap-px" role="img" aria-label={`Histogram from ${s.min} to ${s.max}`}>
              {s.bins.map((b, k) => <div key={k} className="flex-1 bg-primary/60" style={{ height: `${(b.n / top) * 100}%`, minHeight: b.n ? 2 : 0 }} title={`from ${Number(b.from.toPrecision(6))}: ${b.n} rows`} />)}
            </div>
          )}
          {!s.bins.length && s.top.map(([t, k]) => <div key={t} className="flex justify-between gap-3 py-0.5"><span className="min-w-0 truncate font-mono">{t || 'empty text'}</span><span className="tabular-nums text-muted">{k}</span></div>)}
        </div>
      </div>
      {shape && (
        <div className="mt-4 border-t pt-3">
          <div className="flex items-center gap-3">
            <Button size="sm" variant="subtle" disabled={!!(all && all.busy) || tab.running} why="The tab is running a statement." onClick={measure}>{shape.ref ? 'Read the whole table' : 'Read the whole result'}</Button>
            <span className="text-muted">Runs this, which reads every row:</span>
          </div>
          <div className="mt-2"><Pre>{sql}</Pre></div>
          {all && all.busy && <p className="mt-2 text-muted">Reading…</p>}
          {all && all.error && <Problem>{all.error}</Problem>}
          {all && all.row && (
            <div className="mt-2 rounded-lg border">
              {line('Rows', n(all.row[0]))}{line('Distinct values', n(all.row[2]))}{line('NULL', n(Number(cellText(all.row[0])) - Number(cellText(all.row[1]))))}
              {line('Lowest', textOf(all.row[3], all.columns[3], engine))}{line('Highest', textOf(all.row[4], all.columns[4], engine))}
            </div>
          )}
        </div>
      )}
    </Box>
  )
}

export function CompareDialog({ a, b, engine, detail, onClose }) {
  const shared = a.columns.map((c) => c.name).filter((n) => b.columns.some((c) => c.name === n))
  const known = keyColumns(detail)
  const [keys, setKeys] = useState(() => (known.length && known.every((k) => shared.includes(k)) ? known : shared.slice(0, 1)))
  const d = useMemo(() => (keys.length ? compareResults(a, b, keys, engine) : null), [a, b, keys, engine])
  const list = (title, items) => items.length > 0 && (
    <div className="mt-3"><div className="mb-1 font-medium">{title}: {fmtNumber(items.length)}</div>
      <div className="max-h-32 overflow-auto rounded-md border p-2 font-mono text-[11px]">{items.slice(0, 200).map((k, i) => <div key={i}>{k.map((v) => v ?? 'NULL').join(', ')}</div>)}{items.length > 200 && <div className="text-muted">and {fmtNumber(items.length - 200)} more</div>}</div></div>
  )
  return (
    <Box wide title="The pinned result and this one" sub="Over the rows fetched in each. Rows are matched by the key chosen here." onClose={onClose}>
      {!shared.length ? <p className="text-muted">The two results have no column in common.</p> : (
        <div className="flex flex-wrap items-center gap-3">
          <span className="text-muted">Key</span>
          {shared.slice(0, 40).map((n) => (
            <label key={n} className="flex items-center gap-1"><input type="checkbox" checked={keys.includes(n)} onChange={() => setKeys((k) => (k.includes(n) ? k.filter((x) => x !== n) : [...k, n]))} />{n}</label>
          ))}
        </div>
      )}
      {!d && shared.length > 0 && <p className="mt-3 text-muted">Pick at least one column.</p>}
      {d && (
        <>
          <p className="mt-3">{fmtNumber(d.same)} rows are the same{d.changed.length ? `, ${fmtNumber(d.changed.length)} changed` : ''}{d.onlyA.length ? `, ${fmtNumber(d.onlyA.length)} only pinned` : ''}{d.onlyB.length ? `, ${fmtNumber(d.onlyB.length)} only here` : ''}.</p>
          {d.twice > 0 && <p className="mt-1 text-warning">{fmtNumber(d.twice)} rows repeat a key, and only the last of each is compared. Add a column to the key.</p>}
          {(a.truncated || b.truncated) && <p className="mt-1 text-warning">One of the results stops at the row limit, so a row only on one side may only not have been read.</p>}
          {d.unshared.length > 0 && <p className="mt-1 text-muted">Not in both, and not compared: {d.unshared.join(', ')}</p>}
          {d.changed.length > 0 && (
            <table className="mt-3 w-full text-left font-mono text-[11px]">
              <thead><tr className="border-b text-muted"><th className="p-1 font-medium">{keys.join(', ')}</th><th className="p-1 font-medium">Column</th><th className="p-1 font-medium">Pinned</th><th className="p-1 font-medium">Here</th></tr></thead>
              <tbody>
                {d.changed.slice(0, 200).flatMap((r, k) => r.cells.map((c, j) => (
                  <tr key={`${k}-${j}`} className="border-b border-border/40 align-top"><td className="p-1">{j === 0 ? r.key.map((v) => v ?? 'NULL').join(', ') : ''}</td><td className="p-1">{c.name}</td>
                    <td className="max-w-[18rem] break-words bg-danger/10 p-1">{(c.a ?? 'NULL').slice(0, 300)}</td><td className="max-w-[18rem] break-words bg-success/10 p-1">{(c.b ?? 'NULL').slice(0, 300)}</td></tr>
                )))}
              </tbody>
            </table>
          )}
          {d.changed.length > 200 && <p className="mt-1 text-muted">The first 200 changed rows are listed.</p>}
          {list('Only in the pinned result', d.onlyA)}
          {list('Only in this result', d.onlyB)}
        </>
      )}
    </Box>
  )
}
