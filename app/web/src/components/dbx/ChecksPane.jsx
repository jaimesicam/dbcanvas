// Checks: a catalogue of read-only questions, run on this server (app/dexchecks.go).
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
import { useCallback, useEffect, useMemo, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Badge, Button, ConfirmButton, EmptyState, inputCls } from '../ui.jsx'
import { DbxGrid } from '../DbxGrid.jsx'
import { useAcross } from './members/across.js'
import { errText, membersApi } from './members/lib.js'
import { ENGINE_LABEL, fmtDuration, request } from '../../lib/dbxApi.js'
import { checkCell } from '../../lib/dbxKeep.js'
import { KeepButton } from './KeepButton.jsx'

export const checksApi = {
  list: (connectionId) => request('GET', `/api/dbexplorer/checks${connectionId ? `?connectionId=${encodeURIComponent(connectionId)}` : ''}`),
  run: (p) => request('POST', '/api/dbexplorer/checks/run', p),
  save: (p) => request('POST', '/api/dbexplorer/checks', p),
  remove: (id) => request('DELETE', `/api/dbexplorer/checks/${encodeURIComponent(id)}`),
}

// findChecks filters by every word typed, over what a person would remember a check by, and keeps
// the categories in the order the catalogue has them.
export function findChecks(checks, term) {
  const words = (term || '').toLowerCase().split(/\s+/).filter(Boolean)
  const groups = []
  for (const c of checks || []) {
    const hay = `${c.title} ${c.answers} ${c.category} ${c.statement}`.toLowerCase()
    if (!words.every((w) => hay.includes(w))) continue
    let g = groups.find((x) => x.category === c.category)
    if (!g) { g = { category: c.category, items: [] }; groups.push(g) }
    g.items.push(c)
  }
  return groups
}

// withNotes puts the notes into the grid as its first column, so they stay beside their rows when
// the grid is sorted or filtered.
export function withNotes(set, notes) {
  if (!notes || !notes.length) return { columns: set.columns || [], rows: set.rows || [] }
  const by = new Map()
  for (const n of notes) by.set(n.row, by.has(n.row) ? `${by.get(n.row)} ${n.text}` : n.text)
  return {
    columns: [{ name: 'Worth a look', semanticType: 'string' }, ...(set.columns || [])],
    rows: (set.rows || []).map((r, i) => [by.has(i) ? by.get(i) : null, ...r]),
  }
}

// tabFor is a query tab with a statement in the field its engine reads.
export function tabFor(engine, connectionId, database, title, statement) {
  const t = { connectionId, database: database || '', title }
  if (engine === 'valkey') return { ...t, command: statement }
  if (engine === 'mongodb') {
    if (!/^\s*\{/.test(statement)) return { ...t, command: statement }
    return { ...t, mongo: { collection: '', operation: 'command', filter: statement, projection: '', sort: '', pipeline: '[]', skip: 0 } }
  }
  return { ...t, sql: statement }
}

// looksFrom reads the rules as typed: one a line, "when: note".
export function looksFrom(text) {
  return (text || '').split('\n').map((l) => l.trim()).filter(Boolean).map((l) => {
    const i = l.indexOf(': ')
    return i < 0 ? { when: l, note: 'Worth a look.' } : { when: l.slice(0, i).trim(), note: l.slice(i + 2).trim() }
  })
}

// checkDraft is a saved query on its way to becoming a check (SavedPanel.jsx); it is taken once.
export function ChecksPane({ conn, tab, openTab, say, onOpenValue, checkDraft }) {
  const [data, setData] = useState(null)
  const [err, setErr] = useState('')
  const [term, setTerm] = useState('')
  const [picked, setPicked] = useState('')
  const [edit, setEdit] = useState(null)
  const [out, setOut] = useState({}) // by check id: {running} or a result
  const id = conn ? conn.id : ''
  const across = useAcross(conn, tab || {}, !!conn)

  const load = useCallback(async () => {
    try {
      const d = await checksApi.list(id)
      if (d.error) { setErr(d.error.display || d.error.message); setData({ checks: [] }) } else { setErr(''); setData(d) }
    } catch (e) { setErr(e.message); setData({ checks: [] }) }
  }, [id])
  useEffect(() => { setData(null); setOut({}); setEdit(null); load() }, [load])

  useEffect(() => { if (checkDraft && !checkDraft.taken) { checkDraft.taken = true; setEdit(checkDraft.draft) } }, [checkDraft, load])

  const groups = useMemo(() => findChecks(data && data.checks, term), [data, term])
  const check = ((data && data.checks) || []).find((c) => c.id === picked) || null

  const run = async (c, scope, every) => {
    setPicked(c.id)
    setOut((o) => ({ ...o, [c.id]: { running: true } }))
    let r
    try {
      r = await (every ? membersApi.check : checksApi.run)({ connectionId: id, checkId: c.id, database: (tab && tab.connectionId === id && tab.database) || '', scope })
      if (r.error) r = { failed: r.error.display || r.error.message }
    } catch (e) { r = { failed: e.message } }
    setOut((o) => ({ ...o, [c.id]: r }))
  }

  const draft = () => setEdit({
    title: '', answers: '', category: '', database: '', look: '',
    engine: conn ? conn.engine : 'mysql',
    statement: (tab && (conn && conn.engine === 'valkey' ? tab.command : tab.sql)) || '',
  })

  return (
    <div className="flex h-full min-h-0">
      <div className="flex w-72 shrink-0 flex-col border-r">
        <div className="flex items-center gap-1.5 border-b p-2">
          <div className="relative flex min-w-0 flex-1 items-center">
            <Icon.Search size={13} className="pointer-events-none absolute left-2 text-muted" />
            <input aria-label="Search checks" value={term} onChange={(e) => setTerm(e.target.value)} placeholder="Search checks…"
              className="ui-input w-full rounded-md border bg-bg py-1 pl-7 pr-2 text-xs outline-none focus:border-primary" />
          </div>
          <Button size="sm" variant="outline" onClick={draft} title="Write a check of your own, starting from the open tab's statement"><Icon.Plus size={12} /> New</Button>
        </div>
        <div className="min-h-0 flex-1 overflow-auto p-1">
          {data === null && !err && <div role="status" className="p-3 text-xs text-muted">Loading…</div>}
          {data && groups.map((g) => (
            <div key={g.category} className="mb-1">
              <div className="px-2 pb-0.5 pt-2 text-[10px] font-semibold uppercase tracking-wide text-muted">{g.category}</div>
              {g.items.map((c) => {
                const o = out[c.id]
                return (
                  <button key={c.id} onClick={() => { setPicked(c.id); setEdit(null) }} title={c.answers}
                    className={`flex w-full items-center gap-1.5 rounded px-2 py-1 text-left text-xs ${picked === c.id && !edit ? 'bg-primary/15 text-primary' : 'hover:bg-surface2'} ${c.why ? 'opacity-60' : ''}`}>
                    <span className="min-w-0 flex-1 truncate">{c.title}</span>
                    {!conn && <span className="shrink-0 text-[10px] text-muted">{ENGINE_LABEL[c.engine] || c.engine}</span>}
                    {c.own && <span className="shrink-0 text-[10px] text-muted">yours</span>}
                    {o && o.running && <span className="shrink-0 text-[10px] text-muted">…</span>}
                    {o && o.notes && o.notes.length > 0 && <span className="shrink-0 text-[10px] font-medium text-warning" title="Rows worth a look">{o.notes.length}</span>}
                  </button>
                )
              })}
            </div>
          ))}
          {data && !groups.length && !err && (
            <div className="p-3 text-xs text-muted">{term ? 'No check matches.' : `There are no checks for ${conn ? ENGINE_LABEL[conn.engine] || conn.engine : 'this'}.`}</div>
          )}
        </div>
      </div>

      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        {err && <div className="border-b border-danger/40 bg-danger/10 px-3 py-2 text-xs text-danger">{err}</div>}
        {edit ? (
          <CheckForm key={edit.id || edit.title} draft={edit} onCancel={() => setEdit(null)}
            onSaved={async (c) => { setEdit(null); await load(); setPicked(c.id); say('Saved.') }} />
        ) : check ? (
          <CheckView key={check.id} check={check} conn={conn} tab={tab} out={out[check.id]} server={data.server}
            across={across} onRun={(scope, every) => run(check, scope, every)} openTab={openTab} onOpenValue={onOpenValue}
            onEdit={() => setEdit({ ...check, look: (check.look || []).map((l) => `${l.when}: ${l.note}`).join('\n') })}
            onDelete={async () => {
              try { await checksApi.remove(check.id); setPicked(''); load() } catch (e) { say(e.message) }
            }} />
        ) : (
          <EmptyState icon={<Icon.Check size={18} />} title={conn ? 'Pick a check' : 'Pick a connection to run a check'}
            text="Each check is a question with the statement that answers it. Checks only read. They run on this one server, or on every member of its cluster." />
        )}
      </div>
    </div>
  )
}

export function CheckView({ check: c, conn, tab, out, server, across, onRun, onEdit, onDelete, openTab, onOpenValue }) {
  const pgOrMy = conn && tab && tab.connectionId === conn.id
  const place = !pgOrMy ? '' : conn.engine === 'postgres' ? tab.schema : tab.database
  const [only, setOnly] = useState(false)
  const [help, setHelp] = useState(false)
  const running = !!(out && out.running)
  const res = out && out.result
  const set = res && res.sets && res.sets[0]
  const statement = (out && out.statement) || c.statement
  const why = !conn ? 'Pick a connection first' : c.why || (running ? 'It is running' : '')
  return (
    <>
      <div className="space-y-2 border-b p-3">
        <div className="flex flex-wrap items-start gap-2">
          <div className="min-w-0 flex-1">
            <div className="text-sm font-semibold">{c.title}</div>
            <div className="text-xs text-muted">{c.answers}</div>
          </div>
          {c.own && <Button size="sm" variant="ghost" onClick={onEdit}>Edit</Button>}
          {c.own && <ConfirmButton size="sm" variant="ghost" onConfirm={onDelete} confirmLabel="Delete it?">Delete</ConfirmButton>}
          <Button size="sm" variant="outline" disabled={!conn || c.several} why={!conn ? 'Pick a connection first' : 'It takes several commands, so there is no one statement to open'}
            onClick={() => openTab(tabFor(c.engine, conn.id, c.database || (pgOrMy && tab.database) || '', c.title, statement))}>Open in a query tab</Button>
          {across && <Button size="sm" variant="outline" disabled={!conn || running} why={running ? 'It is running' : 'Pick a connection first'} onClick={() => onRun(only ? place : '', true)} title="One result, with the member each row is from">Run on every member</Button>}
          <Button size="sm" disabled={!!why} why={why} onClick={() => onRun(only ? place : '')}><Icon.Play size={12} /> {running ? 'Running…' : 'Run'}</Button>
        </div>
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
          <Verified check={c} server={server} />
          {c.scoped && place && (
            <label className="flex items-center gap-1"><input type="checkbox" checked={only} onChange={(e) => setOnly(e.target.checked)} /> Only {place}</label>
          )}
          {(c.columns.length > 0 || c.look.length > 0) && (
            <button className="text-primary hover:underline" aria-expanded={help} onClick={() => setHelp((v) => !v)}>How to read it</button>
          )}
        </div>
        {c.why && <div className="rounded-md bg-surface2 px-2 py-1.5 text-xs">{c.why}</div>}
        {help && (
          <div className="grid gap-x-4 gap-y-1 text-xs sm:grid-cols-[max-content_1fr]">
            {c.columns.map((x) => [
              <span key={`${x.name}n`} className="font-mono text-[11px]">{x.name}</span>, <span key={x.name} className="text-muted">{x.means}</span>,
            ])}
            {c.look.map((l, i) => [
              <span key={`w${i}`} className="font-mono text-[11px] text-warning">{l.when || 'every row'}</span>, <span key={`l${i}`} className="text-muted">{l.note}</span>,
            ])}
          </div>
        )}
        <pre className="max-h-40 overflow-auto rounded-md bg-surface2 p-2 font-mono text-[11px] leading-relaxed">{statement}</pre>
      </div>
      <div className="flex min-h-0 flex-1 flex-col">
        {!out && <div className="p-4 text-xs text-muted">{c.why ? '' : 'Not run yet.'}</div>}
        {running && <div role="status" className="p-4 text-xs text-muted">Running…</div>}
        {out && out.failed && <div className="p-4 text-xs text-danger">{out.failed}</div>}
        {out && out.members && <MemberChecks list={out.members} />}
        {out && out.reason && <div className="px-3 pt-3 text-xs">{out.reason}</div>}
        {res && res.error && <div className="whitespace-pre-wrap p-3 font-mono text-xs text-danger">{res.error.display || res.error.message}</div>}
        {set && (
          <>
            <div className="border-b px-3 py-1.5 text-xs">
              {out.notes.length > 0
                ? <span className="text-warning">{countRows(out.notes)} of {set.rowCount} {set.rowCount === 1 ? 'row is' : 'rows are'} worth a look.</span>
                : <span className="text-muted">{set.rowCount ? 'Nothing here passes the check\'s own thresholds.' : 'No rows: there is nothing to report.'}</span>}
              <span className="ml-2 mr-2 text-muted">{fmtDuration(res.durationMs)}</span>
              {conn && <KeepButton cell={() => checkCell({ conn, check: c, out, database: (pgOrMy && tab.database) || '' })} />}
            </div>
            <div className="min-h-0 flex-1">
              <DbxGrid {...withNotes(set, out.notes)} truncated={set.truncated} rowLimit={res.limit} name={c.id.replace(/\W+/g, '-')} engine={c.engine} keepMode="checks" onOpenValue={onOpenValue} emptyLabel="No rows." />
            </div>
          </>
        )}
      </div>
    </>
  )
}

// MemberChecks: what each member made of the check, and why one has no answer.
export function MemberChecks({ list }) {
  return (
    <ul className="shrink-0 space-y-0.5 border-b px-3 py-1.5 text-xs">
      {list.map((m) => (
        <li key={m.id}><b className="font-medium">{m.label}</b> {m.error
          ? <span className="text-danger">{errText(m.error)}</span>
          : m.reason ? <span className="text-muted">{m.reason}</span>
            : <span className="text-muted">{m.rows} {m.rows === 1 ? 'row' : 'rows'}{m.notes ? <span className="text-warning">, {m.notes} worth a look</span> : ''}{m.verified ? '' : `. Not verified on ${m.server}`}</span>}</li>
      ))}
    </ul>
  )
}

const countRows = (notes) => new Set(notes.map((n) => n.row)).size

function Verified({ check: c, server }) {
  if (server && c.here) return <Badge tone="success">Verified on {server.label}</Badge>
  const on = c.verified.length ? `Verified on ${c.verified.join(', ')}` : 'Not verified on any version yet'
  if (!server || c.why) return <span>{on}</span>
  return <><Badge tone="warning">Not verified on {server.label}</Badge><span>{on}</span></>
}

const STATEMENT_HINT = {
  mongodb: 'A database command as JSON, such as {"serverStatus": 1}, or one statement as mongosh takes it. It may only read.',
  valkey: 'One command, such as INFO memory. It may only read.',
}

export function CheckForm({ draft, onCancel, onSaved }) {
  const [f, setF] = useState(draft)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const set = (k) => (e) => setF((x) => ({ ...x, [k]: e.target.value }))
  const save = async () => {
    setBusy(true); setErr('')
    try {
      onSaved(await checksApi.save({
        id: f.own ? f.id : '', title: f.title, engine: f.engine, answers: f.answers, category: f.category === 'Your own' ? '' : f.category,
        database: f.database, statement: f.statement, look: looksFrom(f.look), columns: f.columns || [], 
        verified: f.own && f.statement === draft.statement ? f.verified || [] : [],
      }))
    } catch (e) { setErr(e.message); setBusy(false) }
  }
  const row = (label, k, props = {}) => (
    <label className="block text-xs">
      <span className="mb-0.5 block font-medium">{label}</span>
      <input className={`${inputCls} w-full`} value={f[k] || ''} onChange={set(k)} {...props} />
    </label>
  )
  const missing = !(f.title || '').trim() || !(f.statement || '').trim()
  return (
    <div className="min-h-0 flex-1 space-y-3 overflow-auto p-4">
      <div className="text-sm font-semibold">{f.own ? 'Edit your check' : 'A check of your own'}</div>
      <div className="text-xs text-muted">Kept as a YAML file in the checks folder of DBCanvas's data folder.</div>
      <div className="grid gap-3 sm:grid-cols-2">
        {row('Title', 'title')}
        {row('The question it answers', 'answers')}
        {row('Category', 'category', { placeholder: 'Your own' })}
        <label className="block text-xs">
          <span className="mb-0.5 block font-medium">Engine</span>
          <select className={`${inputCls} w-full`} value={f.engine} onChange={set('engine')}>
            {['mysql', 'postgres', 'mongodb', 'valkey'].map((e) => <option key={e} value={e}>{ENGINE_LABEL[e]}</option>)}
          </select>
        </label>
        {row('Database', 'database', { placeholder: 'The open tab\'s' })}
      </div>
      <label className="block text-xs">
        <span className="mb-0.5 block font-medium">Statement</span>
        <textarea className={`${inputCls} h-40 w-full font-mono text-xs`} value={f.statement || ''} onChange={set('statement')} spellCheck={false} />
        <span className="text-muted">{STATEMENT_HINT[f.engine] || 'One statement. It may only read.'}</span>
      </label>
      <label className="block text-xs">
        <span className="mb-0.5 block font-medium">Worth a look when</span>
        <textarea className={`${inputCls} h-20 w-full font-mono text-xs`} value={f.look || ''} onChange={set('look')} spellCheck={false} placeholder={'seconds > 60 and state = idle: Open for {seconds} s.'} />
        <span className="text-muted">One a line: a column, one of &gt; &lt; &gt;= &lt;= = != ~ (contains), a value, then a colon and the note. {'{column}'} is replaced by the row's value.</span>
      </label>
      {err && <div className="text-xs text-danger">{err}</div>}
      <div className="flex gap-2">
        <Button size="sm" disabled={busy || missing} why={missing ? 'It needs a title and a statement' : 'Saving'} onClick={save}>Save</Button>
        <Button size="sm" variant="ghost" onClick={onCancel}>Cancel</Button>
      </div>
    </div>
  )
}
