// ResultSet: one result set of a tab, with everything that can be done from its rows: read more
// of them, sort and narrow them on the server, follow a foreign key, stage edits, pin and compare,
// export. DbxGrid draws the rows; this decides what they are rows of.
import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Badge, Button, inputCls } from '../ui.jsx'
import { DbxGrid } from '../DbxGrid.jsx'
import { cellText, dbxApi, fmtBytes, fmtDuration, fmtNumber, isBinary, isNull, request } from '../../lib/dbxApi.js'
import {
  FILTER_OPS, columnSummary, compareResults, conditionText, keyColumns, pastedRows,
  quoteIdent, readsTable, rowIdentity, shapeSQL, sqlLiteral, stageCell, stageInsert,
} from '../../lib/dbxText.js'
import { tokenize } from '../../lib/dbxTokens.js'
import { mergeDocs, mongoLit, mongoShapeable, mongoSummary, typedLit } from '../../lib/dbxMongoShape.js'
import { DocDialog, KeyAddDialog, KeyMenu, StagedBar, computed, textOf, useStaging } from './Staging.jsx'
import { Queries } from './Queries.jsx'
import { Box, Pre, Problem, errText } from './ResultParts.jsx'

export { computed }
export const resultsApi = {
  more: (req) => request('POST', '/api/dbexplorer/more', req),
  count: (req) => request('POST', '/api/dbexplorer/count', req),
  references: (req) => request('POST', '/api/dbexplorer/references', req),
  exportNew: (req) => request('POST', '/api/dbexplorer/exports', req),
  exportGet: (id) => request('GET', `/api/dbexplorer/exports/${id}`),
  exportStop: (id) => request('DELETE', `/api/dbexplorer/exports/${id}`),
}

// The most rows a page holds. Past it a browser tab is the wrong place, and the export is offered.
const MAX_LOADED = 100000
const SQL_ENGINES = ['mysql', 'postgres']
const READS = /^\s*(SELECT|WITH|TABLE|VALUES|SHOW)\b/i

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
  if (!stmt || (!SQL_ENGINES.includes(engine) && engine !== 'mongodb')) return null
  if (tab.shape && tab.shape.sql.trim() === stmt) return tab.shape.shape
  if (engine === 'mongodb') return mongoShapeable(stmt) ? { mongo: stmt, where: [], order: [] } : null
  if (readsTable(stmt, ref, engine) && !/\b(WHERE|ORDER\s+BY|OFFSET)\b/i.test(stmt)) return { ref, where: [], order: [] }
  return /^\s*(SELECT|WITH|TABLE|VALUES)\b/i.test(stmt) ? { sql: stmt, where: [], order: [] } : null
}

// whyNotServer is why the header's sort and the filter cannot be the server's for a result, '' when
// they can.
export function whyNotServer(set, engine, shape, only) {
  if (shape && !shape.sql) return ''
  if (!only) return 'This run had several statements. Run one alone to sort or filter it on the server.'
  if (engine === 'valkey') return 'A Valkey command cannot be asked to sort or filter what it returns.'
  if (engine === 'clickhouse') return 'ClickHouse statements are not rewritten here. Add ORDER BY and WHERE in the editor.'
  if (engine === 'mongodb') return 'Only a find, or an aggregate without $out and $merge, can be rewritten.'
  if (!shape) {
    const verb = tokenize(set.statement || '', engine).find((k) => k.t !== 'com')
    return `${verb ? set.statement.slice(verb.s, verb.e).toUpperCase() : 'This statement'} cannot be rewritten: only a SELECT can be asked for its rows in another order.`
  }
  const words = tokenize(shape.sql, engine).filter((k) => k.t === 'kw').map((k) => shape.sql.slice(k.s, k.e).toUpperCase())
  if (words[0] === 'WITH' && words.some((w) => ['INSERT', 'UPDATE', 'DELETE', 'MERGE'].includes(w))) return 'This statement changes data, so it is not run again.'
  const names = set.columns.map((c) => (engine === 'mysql' ? c.name.toLowerCase() : c.name))
  const twice = names.find((n, i) => names.indexOf(n) !== i)
  return twice !== undefined ? `Two columns are called ${twice}. Name them apart with AS to sort or filter on the server.` : ''
}

// anyColumn is the filter box as a condition: the text in any column that reads as text.
const NOT_TEXT = /blob|binary|bytea|geometry|geography|point|polygon|linestring|vector|^bit/i
export function anyColumn(set, engine, text) {
  const cols = (set.columns || []).filter((c) => (engine === 'mongodb' ? c.semanticType !== 'document' : c.semanticType !== 'binary' && !NOT_TEXT.test(c.databaseType || '')))
  if (!text || !cols.length) return null
  return { op: 'any', text, names: cols.map((c) => c.name), ...(engine === 'mongodb' ? { plain: cols.filter((c) => !['string', 'array'].includes(c.semanticType)).map((c) => c.name) } : {}) }
}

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
  const st = useStaging({ tab, conn, set, detail, ofTable, patch })

  const runShape = (next) => {
    const sql = shapeSQL(engine, next, { limit: next.ref ? tab.limit : 0 })
    patch({ shape: { sql, shape: next }, ...(next.ref ? { sql } : next.mongo && tab.object ? { command: sql } : {}) })
    return onRun({ sql })
  }

  // ---- more rows

  const mongo = engine === 'mongodb' && readsDocs(set.statement)
  // The view of a key, opened from the list: what the console returned is what its command said.
  const key = engine === 'valkey' && ref && !set.statement ? ref.name : ''
  const limit = Number(tab.limit) || 500
  const full = set.truncated || (!!shape && !!shape.ref && !set.atEnd && rows.length > 0 && rows.length % limit === 0)
  const readable = mongo || !!key || (engine !== 'mongodb' && engine !== 'valkey' && READS.test(set.statement || ''))
  const kept = set.more || null // {id, how, note, total}: the cursor the last page came from
  const put = (next) => patch({ result: { ...tab.result, sets: tab.result.sets.map((s, i) => (i === index ? { ...s, ...next } : s)) } })
  const reading = (have) => {
    const base = { connectionId: tab.connectionId, runAs: tab.runAs || undefined, database: tab.database, schema: tab.schema, limit, have, cursor: kept ? kept.id : '', queryId: `more-${Date.now()}` }
    if (mongo) return { ...base, command: set.statement }
    if (key) return { ...base, key, mongo: { collection: key } }
    if (!shape || !shape.ref) return { ...base, sql: set.statement }
    // Without an order a server may return the pages of a table in any, so where the statement has
    // to be run again it is in the order of the key.
    const order = shape.order.length ? shape.order : keyColumns(detail).map((name) => ({ name, dir: 'asc' }))
    return { ...base, sql: shapeSQL(engine, shape), again: shapeSQL(engine, { ...shape, order }, { limit: have + limit + 1 }) }
  }
  const asking = async (fn) => {
    setBusy(true)
    try {
      const ses = await ensureSession()
      if (ses.error) { say(errText(ses.error)); return }
      const r = await fn(ses.session ? ses.session.id : '')
      if (r.session) patch({ session: r.sessionEnded ? null : r.session })
      if (r.error) say(errText(r.error)); else return r
    } catch (e) { say(e.message) } finally { setBusy(false) }
  }
  const loadMore = async () => {
    const r = await asking((sessionId) => resultsApi.more({ ...reading(rows.length), sessionId }))
    if (!r) return
    const got = r.sets[0]
    const m = r.extra.more
    const merged = mongo && m.from ? mergeDocs(set, { ...got, rows: got.rows || [] }) : null
    if (!merged && (got.rows || []).length && got.columns.length !== set.columns.length && !mongo) { say('The statement now returns other columns. Run it again.'); return }
    const all = merged ? merged.rows : m.from ? [...rows, ...(got.rows || [])] : got.rows || []
    put({
      ...(merged || (m.from ? {} : { columns: got.columns && got.columns.length ? got.columns : set.columns, ...(got.documents ? { documents: got.documents } : {}) })),
      rows: all, rowCount: all.length, truncated: got.truncated, atEnd: !got.truncated, more: { id: m.id || '', how: m.how, note: m.note, total: m.total ?? (kept ? kept.total : null) },
    })
  }
  const count = async () => {
    const r = await asking((sessionId) => resultsApi.count({ ...reading(rows.length), sessionId }))
    if (r) put({ more: { ...(kept || { id: '', how: '', note: '' }), total: r.rows, counted: r.queries } })
  }
  const guess = detail && detail.rowEstimate != null && Number(detail.rowEstimate) >= rows.length
    && (key ? !['string', 'stream'].includes(st.type) : shape && !shape.where.length && (shape.ref || (mongo && tab.object && /\.find\(\s*(\{\s*\})?\s*\)$/.test(set.statement.trim().replace(/;$/, ''))))) ? Number(detail.rowEstimate) : null
  const total = kept && kept.total != null ? Number(kept.total) : null
  const n0 = (v) => Number(v).toLocaleString('en')
  const more = full && readable && rows.length < MAX_LOADED ? {
    label: `Next ${fmtNumber(limit)} rows`, busy, onClick: loadMore,
    title: kept && kept.id ? kept.note : key ? 'Reads on in the key.' : 'Reads on from one run of the statement where the server can keep it open, and runs it again for each page where it cannot. It then says which.',
  } : null
  const howMany = (more || total !== null) && rows.length > 0 ? (
    <span className="flex items-center gap-2 text-xs text-muted">
      {total !== null ? <span className="tabular-nums" title={kept.counted && kept.counted.length ? `Counted with: ${kept.counted[0].text}` : undefined}>of {n0(total)}</span> : guess !== null ? <span className="tabular-nums" title={key ? 'Counted by the server.' : 'The server\u2019s estimate, not a count.'}>of {key ? '' : 'about '}{n0(guess)}</span> : null}
      {more && total === null && !key && engine !== 'clickhouse' && <button className="text-primary hover:underline disabled:opacity-50" disabled={busy} onClick={count} title="Runs the statement to count what it returns">Count</button>}
      {kept && kept.how && <span title={kept.note}>{kept.how === 'again' ? 'run again for each page' : kept.how === 'open' ? 'kept open on a second connection' : kept.how === 'scan' ? 'read on in the key' : 'from one cursor'}</span>}
    </span>
  ) : null

  // ---- staged edits

  const { stage, staged, setStaged } = st
  const reload = async () => {
    if (!key) { onRun({ sql: set.statement }); return }
    try {
      const at = { database: ref.database, schema: '', name: key, kind: 'key', allowWrites: tab.armed ? '1' : '' }
      const [d, v] = await Promise.all([dbxApi.object(tab.connectionId, at), dbxApi.viewData(tab.connectionId, { ...at, limit })])
      patch({ object: { ref, detail: d.error ? null : d, error: d.error }, result: v.result })
    } catch (e) { say(e.message) }
  }
  const openRowForm = (m, row) => {
    if (st.kind === 'mongo') { setDialog({ kind: 'doc', identity: row ? stage.identity(row) : null }); return }
    if (st.kind === 'key') { setDialog({ kind: 'keyAdd' }); return }
    onEditRow({
      mode: m, tab, conn, detail, row, columns: set.columns,
      stage: (values) => {
        if (m === 'insert') { setStaged(stageInsert(staged, values)); return }
        const id = rowIdentity(detail, set.columns, row, engine)
        setStaged(set.columns.reduce((l, c, i) => (c.name in values ? stageCell(l, id, c.name, values[c.name], isBinary(row[i]) ? row[i] : textOf(row[i], c, engine)) : l), staged))
      },
    })
  }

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
      dbxApi.object(tab.connectionId, { database: next.database, schema: next.schema, name: next.name, kind: 'table', allowWrites: tab.armed ? '1' : '', runAs: tab.runAs || '' }).catch((e) => ({ error: { message: e.message } })),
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

  const why = useMemo(() => whyNotServer(set, engine, shape, only), [set, engine, shape, only])
  const canShape = !why && !!shape && !tab.running
  const guard = (fn) => (...a) => (staged.length ? say('Apply or discard the staged changes first.') : fn(...a))
  const serverSort = canShape ? guard((i, dir) => runShape({ ...shape, order: dir ? [{ name: set.columns[i].name, dir }] : [] })) : null
  const litOf = (value, col) => (mongo ? mongoLit(/^(document|array)$/.test(col.semanticType) ? JSON.parse(value) : value) : sqlLiteral(value, col, engine))
  const filterByValue = canShape ? guard(({ col, value }) => runShape({
    ...shape, where: [...shape.where, isNull(value) ? { name: col.name, op: 'null' } : { name: col.name, op: '=', lit: litOf(value, col), text: textOf(value, col, engine).slice(0, 60) }],
  })) : null
  const addWhere = (w) => {
    setNarrow(false)
    const i = set.columns.findIndex((c) => c.name === w.name)
    const lit = mongo && w.text !== undefined && w.op !== 'like' ? { lit: typedLit(w.text, set.columns[i], (rows.find((r) => !isNull(r[i])) || [])[i]) } : {}
    guard(runShape)({ ...shape, where: [...shape.where, { ...w, ...lit }] })
  }

  const asked = shape ? shape.where.find((w) => w.op === 'any') : null
  const server = {
    on: tab.rowsOn === 'server', why, order: (shape && shape.order[0]) || null, term: asked ? asked.text : '',
    onSwitch: (on) => patch({ rowsOn: on ? 'server' : '' }), onSort: (i, dir) => serverSort && serverSort(i, dir),
    onFilter: guard((text) => {
      const w = anyColumn(set, engine, text)
      return runShape({ ...shape, where: [...shape.where.filter((x) => x.op !== 'any'), ...(w ? [w] : [])] })
    }),
  }
  const grid = (
    <DbxGrid server={server}
      columns={set.columns} rows={rows} truncated={set.truncated} rowLimit={rows.length} engine={engine}
      name={tab.title} table={ref ? ref.name : ''}
      mode={mode} onMode={(m) => patch({ rowsView: m, vertical: false })}
      editable={!!stage} stage={stage} link={link} howMany={howMany} insertLabel={{ mongo: 'Document', key: 'Add' }[st.kind] || 'Row'}
      onReferences={ofTable && SQL_ENGINES.includes(engine) ? (row) => setDialog({ kind: 'references', row }) : null}
      onServerSort={serverSort} onFilterByValue={filterByValue}
      onSummary={(i) => setDialog({ kind: 'summary', i })}
      more={more} onExport={canExport(conn, tab, set) ? () => setDialog({ kind: 'export' }) : null}
      onOpenValue={onOpenValue}
      onInsertRow={st.kind === 'key' && st.type === 'string' ? null : () => openRowForm('insert')}
      onPasteRows={st.kind === 'sql' ? () => setDialog({ kind: 'paste' }) : null}
      onEditRow={st.kind === 'key' ? null : (row) => openRowForm('update', row)}
      footerExtra={(
        <>
          {st.kind === 'key' && <KeyMenu st={st} detail={detail} />}
          {detail && !detail.editable && detail.editReason && <span className="text-[11px] text-muted" title={detail.editReason}>rows cannot be edited</span>}
          {detail && detail.editable && ref && SQL_ENGINES.includes(engine) && !ofTable && (
            <span className="text-[11px] text-muted" title={`Rows can be edited when the statement is SELECT * FROM ${ref.name}, with a WHERE or an ORDER BY if you like.`}>not rows of {ref.name}</span>
          )}
          {canShape && <button onClick={() => setNarrow((v) => !v)} aria-expanded={narrow} className="rounded-md border px-2 py-1 text-xs hover:bg-surface2" title="Narrow the rows on the server, not only the ones fetched">Where</button>}
          {!tab.pinned && index === 0 && <button onClick={() => patch({ pinned: { set, title: tab.title }, pinnedStatement: '' })} className="rounded-md border px-2 py-1 text-xs hover:bg-surface2" title="Keep this result beside the next one, to compare them"><Icon.Pin size={11} className="inline" /> Pin</button>}
        </>
      )}
    />
  )

  return (
    <div className="flex h-full min-h-0 flex-col">
      {index === 0 && tab.trail && tab.trail.length > 0 && <Trail tab={tab} patch={patch} here={crumbLabel(tab, shape)} blocked={staged.length > 0} say={say} />}
      {shape && (narrow || shape.where.length > 0 || shape.order.length > 0) && (
        <ShapeBar columns={set.columns} shape={shape} adding={narrow} onAdd={addWhere} onShape={guard(runShape)} />
      )}
      {kept && kept.counted && kept.counted.length > 0 && <div className="shrink-0 border-b px-3 py-1"><Queries list={kept.counted} say={say} label="Show the query of the count" /></div>}
      <StagedBar st={st} tab={tab} conn={conn} patch={patch} ensureSession={ensureSession} say={say} onWritten={reload} />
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

      {dialog && dialog.kind === 'doc' && <DocDialog st={st} tab={tab} conn={conn} identity={dialog.identity} ensureSession={ensureSession} onClose={() => setDialog(null)} />}
      {dialog && dialog.kind === 'keyAdd' && <KeyAddDialog st={st} onClose={() => setDialog(null)} />}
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
    resultsApi.references({ connectionId: tab.connectionId, runAs: tab.runAs || undefined, database: refTo.database, schema: refTo.schema, name: refTo.name, row: values })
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
      {d && <div className="mt-3"><Queries list={d.queries} more={d.queriesMore} /></div>}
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
        connectionId: tab.connectionId, runAs: tab.runAs || undefined, sessionId: ses.session ? ses.session.id : '', database: tab.database, sql, format, table,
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
  const mongo = !!shape && !!shape.mongo
  const sql = mongo ? mongoSummary(shape, col.name) : shape ? `SELECT COUNT(*) AS n, COUNT(${c}) AS filled, COUNT(DISTINCT ${c}) AS distinct_values, MIN(${c}) AS lowest, MAX(${c}) AS highest\n${shapeSQL(engine, { ...shape, order: [] }).replace(/^SELECT \* /, '')}` : ''
  const live = useRef(true)
  useEffect(() => { live.current = true; return () => { live.current = false } }, [])
  const measure = async () => {
    setAll({ busy: true })
    try {
      const ses = await ensureSession()
      const r = ses.error ? { error: ses.error } : await dbxApi.query({ connectionId: tab.connectionId, runAs: tab.runAs || undefined, sessionId: ses.session ? ses.session.id : '', database: tab.database, ...(mongo ? { command: sql } : { sql }), limit: 1 })
      if (!live.current) return
      if (r.error) setAll({ error: errText(r.error) })
      else if (mongo) {
        const d = r.sets[0].documents[0]
        const g = d.all[0] || { n: 0, filled: 0, lowest: null, highest: null }
        const c = { name: col.name, semanticType: 'unknown' }
        const v = (x) => (x && typeof x === 'object' ? JSON.stringify(x) : x)
        setAll({ row: [g.n, g.filled, (d.values[0] || { n: 0 }).n, v(g.lowest), v(g.highest)], columns: [c, c, c, c, c] })
      } else setAll({ row: r.sets[0].rows[0], columns: r.sets[0].columns })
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
            <Button size="sm" variant="subtle" disabled={!!(all && all.busy) || tab.running} why="The tab is running a statement." onClick={measure}>{shape.ref ? 'Read the whole table' : mongo ? 'Read every document' : 'Read the whole result'}</Button>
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
