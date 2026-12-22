// History: everything that ran, searched and grouped.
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
import { useCallback, useEffect, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Badge, Button, ConfirmButton, EmptyState, inputCls } from '../ui.jsx'
import { Time } from '../../lib/time.js'
import { ENGINE_LABEL, NULL_MARK, copyText, dbxApi, fmtDuration, fmtNumber } from '../../lib/dbxApi.js'
import { addToNotebook, newCell } from '../../lib/dbxNotebook.js'
import { amount } from './measure/Cost.jsx'

const SLOW = [[0, 'Any time'], [100, 'Over 100 ms'], [1000, 'Over 1 s'], [10000, 'Over 10 s']]
const DAYS = [[0, 'All days'], [1, 'Last day'], [7, 'Last 7 days'], [30, 'Last 30 days']]

// Spark is a statement's last runs, oldest to newest.
export function Spark({ points, w = 90, h = 20 }) {
  if (!points || points.length < 2) return <span className="inline-block" style={{ width: w }} />
  const top = Math.max(...points.map((p) => p.ms)) || 1
  const xy = points.map((p, i) => `${((i * (w - 4)) / (points.length - 1) + 2).toFixed(1)},${(h - 2 - ((h - 4) * p.ms) / top).toFixed(1)}`)
  return (
    <svg width={w} height={h} role="img" aria-label={`The last ${points.length} runs, from ${fmtDuration(points[0].ms)} to ${fmtDuration(points[points.length - 1].ms)}`} className="text-primary">
      <polyline points={xy.join(' ')} fill="none" stroke="currentColor" strokeWidth="1.5" />
      <circle cx={xy[xy.length - 1].split(',')[0]} cy={xy[xy.length - 1].split(',')[1]} r="2" fill="currentColor" />
    </svg>
  )
}

// trendText reads a trend out: the newest run beside the one before it, when they differ enough
// to be more than noise.
export function trendText(points) {
  if (!points || points.length < 2) return ''
  const [was, now] = points.slice(-2).map((p) => p.ms)
  if (Math.abs(was - now) < 1 || Math.max(was, now) < 1.5 * Math.min(was, now)) return ''
  return `${fmtDuration(now)}, was ${fmtDuration(was)}`
}

const firstRow = (e) => (e.firstRow || []).map((c) => `${c.name}: ${c.value === null ? NULL_MARK : c.value}`).join(' · ')
// costLine is what a measured run cost, in its own words.
export const costLine = (e) => (e.cost && e.cost.headline) || ''
const outcome = (e) => (e.success ? [e.rowCount ? `${fmtNumber(e.rowCount)} ${e.rowCount === 1 ? 'row' : 'rows'}` : '', e.affectedRows ? `${fmtNumber(e.affectedRows)} changed` : ''].filter(Boolean).join(', ') || 'Done' : e.error || 'Failed')

const itemsOf = (e) => ((e.cost && e.cost.groups) || []).flatMap((g) => g.items.map((i) => ({ ...i, title: `${g.title}: ${i.label}` })))
const costItem = (e, title) => { const i = itemsOf(e).find((x) => x.title === title); return i ? amount(i) : '' }
// costItems are the figures that differ between two measured runs.
export const costItems = (x, y) => [...new Set([...itemsOf(x), ...itemsOf(y)].map((i) => i.title))].filter((n) => costItem(x, n) && costItem(y, n) && costItem(x, n) !== costItem(y, n))

function Entry({ e, picked, onPick, act }) {
  const cost = costLine(e)
  return (
    <tr className="border-t align-top hover:bg-surface2/50">
      <td className="px-2 py-1"><input type="checkbox" aria-label="Compare this run" checked={picked} onChange={onPick} /></td>
      <td className="whitespace-nowrap px-2 py-1 text-muted"><Time at={e.at} /></td>
      <td className="max-w-[180px] truncate px-2 py-1" title={e.connection}>{e.connection}{e.database ? `, ${e.database}` : ''}</td>
      <td className="max-w-[420px] px-2 py-1">
        <div className="line-clamp-2 break-words font-mono text-[11px]" title={e.statement}>{e.statement}</div>
        <div className={`truncate text-[11px] ${e.success ? 'text-muted' : 'text-danger'}`} title={e.success ? firstRow(e) : e.error}>{outcome(e)}{e.success && e.firstRow ? ` · ${firstRow(e)}` : ''}</div>
        {cost && <div className="truncate text-[11px] text-muted" title="What this run cost, as Measure read it">{cost}</div>}
      </td>
      <td className="whitespace-nowrap px-2 py-1 text-right tabular-nums">{fmtDuration(e.durationMs)}</td>
      <td className="whitespace-nowrap px-2 py-1 text-right">
        <button aria-label={e.pinned ? 'Unpin' : 'Pin'} title={e.pinned ? 'Unpin' : 'Pin: it stays when the history is cleared'} onClick={() => act.pin(e)} className={`p-1 ${e.pinned ? 'text-primary' : 'text-muted hover:text-fg'}`}><Icon.Pin size={12} /></button>
        <button aria-label="Open in a tab" title="Open in a tab" onClick={() => act.open(e)} className="p-1 text-muted hover:text-fg"><Icon.PopOut size={12} /></button>
        <button aria-label="Copy" title="Copy the statement" onClick={() => act.copy(e)} className="p-1 text-muted hover:text-fg"><Icon.Copy size={12} /></button>
        <button aria-label="Add to notebook" title="Add to notebook" onClick={() => act.keep(e)} className="p-1 text-muted hover:text-fg"><Icon.Text size={12} /></button>
        <button aria-label="Delete from the history" title="Delete from the history" onClick={() => act.remove(e)} className="p-1 text-muted hover:text-danger"><Icon.Trash size={12} /></button>
      </td>
    </tr>
  )
}

function Entries({ list, picked, toggle, act }) {
  return (
    <table className="w-full text-xs">
      <tbody>{list.map((e) => <Entry key={e.id} e={e} picked={picked.some((p) => p.id === e.id)} onPick={() => toggle(e)} act={act} />)}</tbody>
    </table>
  )
}

export function Compare({ a, b, onClose }) {
  // The older run on the left, so a difference reads as what changed.
  const [x, y] = a.id < b.id ? [a, b] : [b, a]
  const row = (label, f, cls = '') => {
    const [p, q] = [f(x), f(y)]
    return (
      <tr key={label} className="border-t align-top">
        <th scope="row" className="whitespace-nowrap px-3 py-1 text-left font-normal text-muted">{label}</th>
        {[p, q].map((v, i) => <td key={i} className={`px-3 py-1 ${cls} ${p !== q ? 'bg-warning/10' : ''}`}>{v || '–'}</td>)}
      </tr>
    )
  }
  const names = [...new Set([...(x.firstRow || []), ...(y.firstRow || [])].map((c) => c.name))]
  const val = (e, n) => { const c = (e.firstRow || []).find((v) => v.name === n); return c ? (c.value === null ? NULL_MARK : c.value) : '' }
  const faster = x.success && y.success && x.durationMs > 0 && y.durationMs > 0 ? x.durationMs / y.durationMs : 0
  return (
    <div className="border-b bg-surface" role="region" aria-label="Two runs compared">
      <div className="flex items-center gap-2 px-3 py-1.5 text-xs">
        <b>Two runs</b>
        {faster >= 1.5 && <Badge tone="success">{fmtNumber(Number(faster.toFixed(1)))} times faster</Badge>}
        {faster > 0 && faster <= 1 / 1.5 && <Badge tone="warning">{fmtNumber(Number((1 / faster).toFixed(1)))} times slower</Badge>}
        {x.digest !== y.digest && <Badge tone="muted">different statements</Badge>}
        <div className="flex-1" />
        <Button size="sm" variant="ghost" onClick={onClose}>Close</Button>
      </div>
      <div className="max-h-72 overflow-auto">
        <table className="w-full table-fixed text-xs">
          <colgroup><col style={{ width: 130 }} /><col /><col /></colgroup>
          <tbody>
            <tr className="border-t"><th scope="row" className="px-3 py-1 text-left font-normal text-muted">When</th>{[x, y].map((e) => <td key={e.id} className="px-3 py-1"><Time at={e.at} /></td>)}</tr>
            {row('Where', (e) => [e.connection, e.database].filter(Boolean).join(', '))}
            {row('Time', (e) => fmtDuration(e.durationMs), 'tabular-nums')}
            {row('Outcome', outcome)}
            {(costLine(x) || costLine(y)) && row('Cost', (e) => costLine(e) || 'Not measured')}
            {costItems(x, y).map((n) => row(n, (e) => costItem(e, n), 'tabular-nums'))}
            {row('Statement', (e) => e.statement, 'whitespace-pre-wrap break-words font-mono text-[11px]')}
            {names.map((n) => row(`First row: ${n}`, (e) => val(e, n), 'break-words font-mono text-[11px]'))}
          </tbody>
        </table>
      </div>
    </div>
  )
}

function Group({ g, filters, picked, toggle, act }) {
  const [open, setOpen] = useState(false)
  const [runs, setRuns] = useState(null)
  useEffect(() => {
    if (!open) return
    dbxApi.history({ ...filters, engine: g.engine, digest: g.digest, limit: 100 }).then(setRuns).catch(() => setRuns([g.last]))
  }, [open, g]) // eslint-disable-line react-hooks/exhaustive-deps
  const changed = trendText(g.trend)
  return (
    <div className="border-b">
      <div className="flex items-center gap-3 px-3 py-1.5 text-xs hover:bg-surface2/50">
        <button aria-expanded={open} aria-label="Its runs" onClick={() => setOpen(!open)} className={`shrink-0 text-muted transition-transform ${open ? '' : '-rotate-90'}`}><Icon.Chevron size={12} /></button>
        <button onClick={() => setOpen(!open)} className="min-w-0 flex-1 text-left">
          <div className="truncate font-mono text-[11px]" title={g.last.statement}>{g.last.statement.replace(/\s+/g, ' ')}</div>
          <div className="truncate text-[11px] text-muted">{g.last.connection} · <Time at={g.last.at} relative />{!g.last.success && <span className="text-danger"> · {g.last.error || 'Failed'}</span>}{costLine(g.last) ? ` · ${costLine(g.last)}` : ''}{g.last.success && firstRow(g.last) ? ` · ${firstRow(g.last)}` : ''}</div>
        </button>
        {g.failed > 0 && <Badge tone="danger">{g.failed} failed</Badge>}
        <span className="w-14 shrink-0 text-right tabular-nums" title="How many times it ran">{fmtNumber(g.count)}×</span>
        <span className="w-40 shrink-0 text-right tabular-nums">
          {g.count > g.failed ? <span title={`From ${fmtDuration(g.minMs)} to ${fmtDuration(g.maxMs)}`}>median {fmtDuration(g.medianMs)}</span> : <span className="text-muted">never finished</span>}
          {changed && <span className="block text-[11px] text-muted">{changed}</span>}
        </span>
        <Spark points={g.trend} />
        <Button size="sm" variant="subtle" onClick={() => act.open(g.last)}>Open</Button>
      </div>
      {open && <div className="bg-surface2/30 pl-6">{runs === null ? <p className="px-3 py-2 text-xs text-muted">Reading its runs…</p> : <Entries list={runs} picked={picked} toggle={toggle} act={act} />}</div>}
    </div>
  )
}

// entryTab is a history entry as a tab's fields.
export function entryTab(e) {
  const t = { connectionId: e.connectionId, database: e.database || '', schema: e.schema || '', title: e.connection.split(' · ').pop() || 'Query' }
  return e.engine === 'valkey' || e.engine === 'mongodb' ? { ...t, command: e.statement } : { ...t, sql: e.statement }
}

export function HistoryPane({ conn, conns = [], openTab, say }) {
  const [f, setF] = useState({ q: '', engine: '', connection: '', failed: '', pinned: '', slowMs: 0, days: 0 })
  const [grouped, setGrouped] = useState(true)
  const [data, setData] = useState(null)
  const [err, setErr] = useState('')
  const [picked, setPicked] = useState([])
  const set = (p) => setF((x) => ({ ...x, ...p }))
  const { days, ...rest } = f
  const filters = { ...rest, slowMs: f.slowMs || '', since: days ? new Date(Date.now() - days * 864e5).toISOString().slice(0, 19) + 'Z' : '' }

  const load = useCallback(() => {
    const ask = grouped ? dbxApi.historyGroups(filters) : dbxApi.history({ ...filters, limit: 500 })
    return ask.then((list) => { setData({ grouped, list: list || [] }); setErr('') }).catch((e) => setErr(e.message))
  }, [grouped, JSON.stringify(f)]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { const t = setTimeout(load, 200); return () => clearTimeout(t) }, [load])

  const doing = (fn) => async (...a) => { try { await fn(...a) } catch (e) { say(e.message) } }
  const act = {
    open: (e) => {
      if (e.masked) say('A password in this statement was masked: write it again before you run it.')
      else if (e.engine === 'mongodb') say('Opened as text. Check it before you run it.')
      openTab(entryTab(e))
    },
    copy: async (e) => say(await copyText(e.statement) ? 'Copied.' : 'The browser did not allow copying.'),
    pin: doing(async (e) => { await dbxApi.pinHistory(e.id, !e.pinned); await load() }),
    remove: doing(async (e) => { await dbxApi.deleteHistory(e.id); setPicked((p) => p.filter((x) => x.id !== e.id)); await load() }),
    keep: doing(async (e) => {
      const to = await addToNotebook(newCell('query', { text: e.statement, engine: e.engine, connectionId: e.connectionId, connection: e.connection, database: e.database, schema: e.schema }))
      say(`Added to ${to.title}.`)
    }),
  }
  const toggle = (e) => setPicked((p) => (p.some((x) => x.id === e.id) ? p.filter((x) => x.id !== e.id) : [...p.slice(-1), e]))
  const sel = `${inputCls} w-auto max-w-[200px] py-1 text-xs`
  const any = f.q || f.engine || f.connection || f.failed || f.pinned || f.slowMs || f.days
  const list = data && data.grouped === grouped ? data.list : null
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex flex-wrap items-center gap-2 border-b px-3 py-1.5 text-xs">
        <input type="search" aria-label="Search the history" value={f.q} onChange={(e) => set({ q: e.target.value })} placeholder="Search statements, connections, errors" className={`${inputCls} w-64 py-1 text-xs`} />
        <select aria-label="Engine" value={f.engine} onChange={(e) => set({ engine: e.target.value })} className={sel}>
          <option value="">Every engine</option>{Object.entries(ENGINE_LABEL).map(([k, l]) => <option key={k} value={k}>{l}</option>)}
        </select>
        <select aria-label="Connection" value={f.connection} onChange={(e) => set({ connection: e.target.value })} className={sel}>
          <option value="">Every connection</option>
          {conn && <option value={conn.id}>This tab's: {conn.label}</option>}
          {conns.filter((c) => !conn || c.id !== conn.id).map((c) => <option key={c.id} value={c.id}>{c.stackName} · {c.label}</option>)}
        </select>
        <select aria-label="Time taken" value={f.slowMs} onChange={(e) => set({ slowMs: Number(e.target.value) })} className={sel}>{SLOW.map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
        <select aria-label="Days" value={f.days} onChange={(e) => set({ days: Number(e.target.value) })} className={sel}>{DAYS.map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
        <label className="flex items-center gap-1"><input type="checkbox" checked={!!f.failed} onChange={(e) => set({ failed: e.target.checked ? '1' : '' })} /> Failed</label>
        <label className="flex items-center gap-1"><input type="checkbox" checked={!!f.pinned} onChange={(e) => set({ pinned: e.target.checked ? '1' : '' })} /> Pinned</label>
        <div className="flex-1" />
        <label className="flex items-center gap-1" title="Runs that differ only in their values are one statement"><input type="checkbox" checked={grouped} onChange={(e) => setGrouped(e.target.checked)} /> Group the same statement</label>
        <Button size="sm" variant="ghost" onClick={load}>Refresh</Button>
        <ConfirmButton size="sm" variant="ghost" confirmLabel="Clear it? Pinned runs stay" onConfirm={doing(async () => { await dbxApi.clearHistory(); setPicked([]); await load() })}>Clear</ConfirmButton>
      </div>
      {err && <p role="alert" className="border-b border-danger/40 bg-danger/10 px-3 py-1.5 text-xs text-danger">Could not read the history: {err}</p>}
      {picked.length === 1 && <p className="border-b bg-surface2/40 px-3 py-1 text-xs text-muted">One run picked. Pick another to compare them.</p>}
      {picked.length === 2 && <Compare a={picked[0]} b={picked[1]} onClose={() => setPicked([])} />}
      <div className="min-h-0 flex-1 overflow-auto">
        {!list && !err && <p role="status" className="p-6 text-sm text-muted">Reading the history…</p>}
        {list && !list.length && (any
          ? <EmptyState title="Nothing matches" text="No run fits this search and these filters." action={<Button size="sm" variant="subtle" onClick={() => setF({ q: '', engine: '', connection: '', failed: '', pinned: '', slowMs: 0, days: 0 })}>Clear the filters</Button>} />
          : <EmptyState icon={<Icon.Timeline size={20} />} title="No history yet" text="Every statement you run in the Explorer is listed here, with its time and its first row. Passwords are masked." />)}
        {list && (grouped
          ? list.map((g) => <Group key={`${g.engine}${g.digest}`} g={g} filters={filters} picked={picked} toggle={toggle} act={act} />)
          : <Entries list={list} picked={picked} toggle={toggle} act={act} />)}
      </div>
    </div>
  )
}
