import { useEffect, useMemo, useState } from 'react'
import { Card } from './ui.jsx'
import TimeChart from './TimeChart.jsx'
import { stalkApi } from '../lib/stalkApi.js'
import { fmtTime } from '../lib/time.js'

// The Status tab: every status variable of the capture in one table.
//
// The charts show the fifty variables somebody decided to chart. A capture holds several
// hundred, once a second, and the one that explains a stall is often not among the fifty.
// Here nothing is chosen in advance: select a stretch of time and the table is ordered by
// how different each variable was inside it from outside it.

const COUNTERS = new Set(['rate', 'event', 'mark', 'own', 'peak', 'pos'])
const FAMILIES = [
  ['', 'every family'], ['Com_', 'Com_ (statements)'], ['Innodb_', 'Innodb_'], ['wsrep_', 'wsrep_ (Galera)'],
  ['Handler_', 'Handler_'], ['Performance_schema_', 'Performance_schema_'], ['Mysqlx_', 'Mysqlx_'],
  ['Ssl_', 'Ssl_'], ['Threads_|Connection|Aborted_|Max_used', 'connections and threads'],
  ['Binlog_|Replica_|Slave_|Rpl_|Gr_|group_replication', 'binary log and replication'],
]
const FILTERS = [
  ['moved', 'Moved'], ['all', 'All'], ['events', 'Events and markers'],
  ['unknown', 'Not in the catalogue'], ['unexpected', 'Not zero where zero is expected'],
]

let cataloguePromise = null
function useCatalogue() {
  const [cat, setCat] = useState(null)
  useEffect(() => {
    if (!cataloguePromise) cataloguePromise = stalkApi.catalogue().catch(() => null)
    let live = true
    cataloguePromise.then((c) => { if (live) setCat(c) })
    return () => { live = false }
  }, [])
  return cat
}

export function compactNumber(x) {
  if (x === null || x === undefined || Number.isNaN(x)) return '—'
  const a = Math.abs(x)
  if (a >= 1e12) return (x / 1e12).toFixed(1) + 'T'
  if (a >= 1e9) return (x / 1e9).toFixed(1) + 'G'
  if (a >= 1e6) return (x / 1e6).toFixed(1) + 'M'
  if (a >= 1e4) return (x / 1e3).toFixed(0) + 'k'
  if (a >= 1e3) return (x / 1e3).toFixed(1) + 'k'
  if (Number.isInteger(x)) return String(x)
  if (a < 0.01 && a > 0) return x.toExponential(1)
  return x.toFixed(a < 10 ? 2 : 1)
}

const median = (xs) => {
  if (!xs.length) return null
  const s = [...xs].sort((a, b) => a - b)
  return s.length % 2 ? s[(s.length - 1) / 2] : (s[s.length / 2 - 1] + s[s.length / 2]) / 2
}
const mean = (xs) => (xs.length ? xs.reduce((a, b) => a + b, 0) / xs.length : null)
const sd = (xs) => {
  if (xs.length < 2) return 0
  const m = mean(xs)
  return Math.sqrt(xs.reduce((a, b) => a + (b - m) * (b - m), 0) / xs.length)
}

// readVar turns one variable of the table into what the tab shows of it: its values per
// sample, its rate per second where it is a counter, and its figures over the capture.
function readVar(v, table, voidSet) {
  const n = table.t.length
  const text = !v.v && v.k === undefined && (v.s || []).length > 0
  const counter = COUNTERS.has(v.c)
  const at = (i) => (v.k !== undefined ? v.k : v.v ? v.v[i] : null)
  const out = { name: v.n, cls: v.c, unknown: !!v.u, text, counter, at, n }
  if (text) {
    out.runs = v.s
    out.start = v.s[0][2]
    out.end = v.s[v.s.length - 1][2]
    out.moved = v.s.length > 1
    out.changes = v.s.slice(1).map((r) => r[0])
    return out
  }
  let first = null, last = null, lo = Infinity, hi = -Infinity
  for (let i = 0; i < n; i++) {
    const x = at(i)
    if (x === null || x === undefined) continue
    if (first === null) first = x
    last = x
    if (x < lo) lo = x
    if (x > hi) hi = x
  }
  out.start = first
  out.end = last
  out.lo = lo
  out.hi = hi
  // series: what a sparkline and a ranking read. A counter's is its rate per second.
  const series = new Array(n).fill(null)
  if (counter) {
    let total = 0
    for (let i = 1; i < n; i++) {
      const a = at(i - 1), b = at(i)
      if (a === null || b === null || a === undefined || b === undefined || b < a) continue
      if (voidSet.has(i)) { continue }
      const dt = Math.max(table.t[i] - table.t[i - 1], 1)
      series[i] = (b - a) / dt
      total += b - a
    }
    const rates = series.filter((x) => x !== null)
    out.change = total
    out.median = median(rates)
    out.peak = rates.length ? Math.max(...rates) : null
    out.moved = total > 0
  } else {
    for (let i = 0; i < n; i++) { const x = at(i); series[i] = x === undefined ? null : x }
    out.change = first !== null && last !== null ? last - first : null
    out.median = median(series.filter((x) => x !== null))
    out.peak = hi === -Infinity ? null : hi
    out.moved = hi > lo
  }
  out.series = series
  return out
}

// score says how different a variable was inside the window from outside it: the distance
// between the two means, in units of how much it varies outside (so a counter that is
// always noisy does not outrank one that only moved in the window).
function scoreIn(r, table, win) {
  if (!win) return { score: 0 }
  const inside = [], outside = []
  if (r.text) {
    // A text that is different in most samples is a moving value (a timestamp), not a state.
    if ((r.changes || []).length > r.n / 3) return { score: 0 }
    const hit = (r.changes || []).some((i) => table.t[i] >= win[0] && table.t[i] <= win[1])
    return { score: hit ? 1e9 : 0, changedIn: hit }
  }
  for (let i = 0; i < r.n; i++) {
    const x = r.series[i]
    if (x === null) continue
    if (table.t[i] >= win[0] && table.t[i] <= win[1]) inside.push(x)
    else outside.push(x)
  }
  if (!inside.length || !outside.length) return { score: 0 }
  const mi = mean(inside), mo = mean(outside)
  const spread = sd(outside) + 0.02 * (Math.abs(mi) + Math.abs(mo)) + 1e-9
  return { score: Math.abs(mi - mo) / spread, inMean: mi, outMean: mo }
}

function Spark({ r, table, win }) {
  if (r.text || !r.series) return null
  const W = 132, H = 22
  const pts = []
  let lo = Infinity, hi = -Infinity
  for (const x of r.series) { if (x !== null) { if (x < lo) lo = x; if (x > hi) hi = x } }
  if (lo === Infinity) return null
  const t0 = table.t[0], t1 = table.t[table.t.length - 1] || t0 + 1
  const X = (t) => ((t - t0) / Math.max(t1 - t0, 1)) * (W - 2) + 1
  const Y = (x) => (hi === lo ? H / 2 : H - 2 - ((x - lo) / (hi - lo)) * (H - 4))
  let d = '', pen = false
  r.series.forEach((x, i) => {
    if (x === null) { pen = false; return }
    d += (pen ? 'L' : 'M') + X(table.t[i]).toFixed(1) + ' ' + Y(x).toFixed(1)
    pen = true
    pts.push(x)
  })
  return (
    <svg width={W} height={H} className="block" role="img" aria-label={`${r.name} over the capture`}>
      {win && <rect x={X(Math.max(win[0], t0))} y={0} width={Math.max(X(Math.min(win[1], t1)) - X(Math.max(win[0], t0)), 1)} height={H} className="fill-primary/15" />}
      <path d={d} fill="none" stroke="currentColor" strokeWidth="1.2" className={hi === lo ? 'text-muted/50' : 'text-primary'} />
    </svg>
  )
}

const CLASS_TONE = {
  event: 'border-warning/50 text-warning', mark: 'border-warning/50 text-warning',
  rate: 'border-border text-muted', own: 'border-border text-muted/70', level: 'border-border text-muted',
}

// statusLane is one variable as a chart: its rate per second if it is a counter, its value
// otherwise. For the lanes pinned from this tab onto the charts.
export function statusLane(table, name) {
  const v = table?.vars?.find((x) => x.n === name)
  if (!v) return null
  const r = readVar(v, table, new Set(table.void || []))
  if (r.text) return null
  return { counter: r.counter, points: r.series.map((x, i) => (x === null ? null : { t: table.t[i], v: { x } })).filter(Boolean) }
}

export default function StatusTab({ table, baseline, focus, pinned: pinnedProp, onPinned, defaultSort = 'name' }) {
  const cat = useCatalogue()
  const [filter, setFilter] = useState('moved')
  const [family, setFamily] = useState('')
  const [q, setQ] = useState('')
  const [win, setWin] = useState(null)
  const [pinnedOwn, setPinnedOwn] = useState([])
  const pinned = pinnedProp || pinnedOwn
  const setPinned = (f) => { const next = typeof f === 'function' ? f(pinned) : f; (onPinned || setPinnedOwn)(next) }
  const [open, setOpen] = useState(null)
  const [limit, setLimit] = useState(150)
  const [sort, setSort] = useState(defaultSort)
  const [only, setOnly] = useState(null)

  // A finding's evidence opens the tab at its variables and its second.
  useEffect(() => {
    if (!focus || !table) return
    setOnly(focus.vars || null)
    setPinned((focus.vars || []).slice(0, 4))
    setFilter('all')
    if (focus.t) setWin([focus.t - 5, focus.t + 5])
  }, [focus, table])

  const voidSet = useMemo(() => new Set(table?.void || []), [table])
  const rows = useMemo(() => (table ? table.vars.map((v) => readVar(v, table, voidSet)) : []), [table, voidSet])
  const base = useMemo(() => {
    if (!baseline) return null
    const vs = new Set(baseline.void || [])
    const m = new Map()
    for (const v of baseline.vars) m.set(v.n, readVar(v, baseline, vs))
    return m
  }, [baseline])
  const scored = useMemo(() => rows.map((r) => ({ r, ...scoreIn(r, table, win) })), [rows, table, win])

  if (!table) return <div className="rounded-xl border bg-surface px-4 py-6 text-sm text-muted">This capture has no per-second status file (<span className="font-mono">-mysqladmin</span>).</div>

  const famRe = family ? new RegExp('^(' + family + ')') : null
  const needle = q.trim().toLowerCase()
  const noteOf = (name) => cat?.variables?.[name]?.note || cat?.variables?.[cat?.aliases?.[name]]?.note || ''
  const diffOf = (r) => {
    const b = base?.get(r.name)
    if (!b || r.text || b.text) return null
    const x = r.median ?? 0, y = b.median ?? 0
    return { now: x, then: y, ratio: (Math.abs(x) + 1e-9) / (Math.abs(y) + 1e-9), gap: Math.abs(x - y) / (Math.abs(x) + Math.abs(y) + 1) }
  }
  let list = scored.filter(({ r }) => {
    if (only && !only.includes(r.name)) return false
    if (famRe && !famRe.test(r.name)) return false
    if (needle && !r.name.toLowerCase().includes(needle) && !noteOf(r.name).toLowerCase().includes(needle)) return false
    switch (filter) {
      case 'moved': return r.moved
      case 'events': return (r.cls === 'event' || r.cls === 'mark') && r.moved
      case 'unknown': return r.unknown
      case 'unexpected': return (r.cls === 'none' && (r.text ? r.end !== '' : (r.hi || 0) !== 0)) || (r.cls === 'event' && !r.text && (r.end || 0) > 0)
      default: return true
    }
  })
  if (win) list = [...list].sort((a, b) => b.score - a.score)
  else if (sort === 'diff' && base) list = [...list].sort((a, b) => (diffOf(b.r)?.gap || 0) - (diffOf(a.r)?.gap || 0))
  else if (sort === 'peak') list = [...list].sort((a, b) => (b.r.peak || 0) - (a.r.peak || 0))
  else if (sort === 'change') list = [...list].sort((a, b) => Math.abs(b.r.change || 0) - Math.abs(a.r.change || 0))

  const overview = rows.find((r) => r.name === 'Questions') || rows.find((r) => r.counter && r.moved)
  const lanePoints = (r) => r.series.map((x, i) => (x === null ? null : { t: table.t[i], v: { x } })).filter(Boolean)
  const togglePin = (name) => setPinned((p) => (p.includes(name) ? p.filter((x) => x !== name) : [...p, name].slice(-6)))
  const counts = { all: rows.length, moved: rows.filter((r) => r.moved).length, unknown: rows.filter((r) => r.unknown).length }

  return (
    <div className="space-y-4">
      <Card title="Every status variable"
        subtitle={`${counts.all} variables × ${table.t.length} samples · ${counts.moved} moved during the capture${counts.unknown ? ' · ' + counts.unknown + ' not in the catalogue' : ''}`}>
        <div className="space-y-3 p-3 text-xs">
          {overview && (
            <div>
              <div className="mb-1 flex flex-wrap items-center gap-2 text-[11px] text-muted">
                <span>Drag across the chart to select a stretch of time: the table is then ordered by what was most different inside it.</span>
                {win && (
                  <>
                    <span className="rounded border border-primary/60 px-1.5 py-0.5 text-fg">{fmtTime(win[0] * 1000)} – {fmtTime(win[1] * 1000)}</span>
                    <button type="button" className="underline decoration-dotted" onClick={() => setWin(null)}>clear the window</button>
                  </>
                )}
              </div>
              <TimeChart points={lanePoints(overview)} unit="/s" height={96} onZoom={(a, b) => setWin([Math.round(a), Math.round(b)])}
                lines={[{ key: 'x', label: overview.name + ' /s', color: 0 }]} />
            </div>
          )}
          {pinned.length > 0 && (
            <div className="grid gap-2 lg:grid-cols-2">
              {pinned.map((name) => {
                const r = rows.find((x) => x.name === name)
                if (!r || r.text) return null
                return (
                  <div key={name} className="rounded border border-border p-2">
                    <div className="mb-1 flex items-center gap-2 text-[11px]">
                      <span className="font-mono text-fg">{name}</span>
                      <span className="text-muted">{r.counter ? 'per second' : 'value'}</span>
                      <button type="button" className="ml-auto text-muted underline decoration-dotted" onClick={() => togglePin(name)}>unpin</button>
                    </div>
                    <TimeChart points={lanePoints(r)} unit={r.counter ? '/s' : ''} height={90} lines={[{ key: 'x', label: name, color: 4 }]} />
                  </div>
                )
              })}
            </div>
          )}
          <div className="flex flex-wrap items-center gap-1.5">
            {FILTERS.map(([k, label]) => (
              <button key={k} type="button" onClick={() => { setFilter(k); setOnly(null) }}
                className={`rounded border px-2 py-0.5 ${filter === k && !only ? 'border-primary/60 text-fg' : 'border-border text-muted'}`}>{label}</button>
            ))}
            {only && <button type="button" onClick={() => setOnly(null)} className="rounded border border-primary/60 px-2 py-0.5 text-fg">from the evidence ✕</button>}
            <select value={family} onChange={(e) => setFamily(e.target.value)} className="rounded border border-border bg-surface px-1.5 py-0.5 text-muted" aria-label="Family">
              {FAMILIES.map(([k, label]) => <option key={k} value={k}>{label}</option>)}
            </select>
            <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="name or note…" aria-label="Find a variable"
              className="w-44 rounded border border-border bg-surface px-2 py-0.5 text-fg placeholder:text-muted/60" />
            {!win && (
              <span className="ml-auto flex items-center gap-1 text-muted">order by
                {[['name', 'name'], ['change', 'change'], ['peak', 'peak'], ...(base ? [['diff', 'difference from the baseline']] : [])].map(([k, label]) => (
                  <button key={k} type="button" onClick={() => setSort(k)} className={`rounded border px-1.5 py-0.5 ${sort === k ? 'border-primary/60 text-fg' : 'border-border'}`}>{label}</button>
                ))}
              </span>
            )}
          </div>
          <div className="overflow-x-auto">
            <table className="w-full text-left">
              <thead className="text-[11px] text-muted">
                <tr className="border-b border-border">
                  <th className="py-1 pr-2 font-medium">Variable</th>
                  <th className="py-1 pr-2 font-medium">Class</th>
                  <th className="py-1 pr-2 text-right font-medium">Start</th>
                  <th className="py-1 pr-2 text-right font-medium">End</th>
                  <th className="py-1 pr-2 text-right font-medium">Change</th>
                  <th className="py-1 pr-2 text-right font-medium" title="Counters: per second. Levels: the value.">Median</th>
                  <th className="py-1 pr-2 text-right font-medium">Peak</th>
                  {win && <th className="py-1 pr-2 text-right font-medium">In the window</th>}
                  {win && <th className="py-1 pr-2 text-right font-medium">Outside</th>}
                  {base && <th className="py-1 pr-2 text-right font-medium">Baseline</th>}
                  <th className="py-1 pr-2 font-medium">Over the capture</th>
                  <th className="py-1 font-medium">What it is</th>
                </tr>
              </thead>
              <tbody>
                {list.slice(0, limit).map(({ r, inMean, outMean, changedIn }) => {
                  const note = noteOf(r.name)
                  const d = diffOf(r)
                  const isOpen = open === r.name
                  const per = r.counter ? '/s' : ''
                  return (
                    <tr key={r.name} className="border-b border-border/40 align-top hover:bg-surface2/50">
                      <td className="whitespace-nowrap py-1 pr-2">
                        <button type="button" title="Pin as a lane above" onClick={() => togglePin(r.name)} className={`mr-1 ${pinned.includes(r.name) ? 'text-primary' : 'text-muted/50'}`} aria-label={`Pin ${r.name}`}>●</button>
                        <button type="button" className="whitespace-nowrap text-left font-mono text-fg" onClick={() => setOpen(isOpen ? null : r.name)}>{r.name}</button>
                      </td>
                      <td className="py-1 pr-2"><span title={cat?.classes?.[r.cls] || ''} className={`rounded border px-1 ${CLASS_TONE[r.cls] || 'border-border text-muted'}`}>{r.cls}{r.unknown ? '?' : ''}</span></td>
                      {r.text ? (
                        <td colSpan={5 + (win ? 2 : 0) + (base ? 1 : 0)} className="py-1 pr-2 font-mono text-muted">
                          {r.moved ? r.runs.map((x) => x[2] === '' ? '(empty)' : x[2]).join(' → ').slice(0, 260) : (r.end === '' ? '(empty)' : String(r.end).slice(0, 160))}
                          {changedIn && <span className="ml-2 rounded border border-warning/50 px-1 text-warning">changed in the window</span>}
                        </td>
                      ) : (
                        <>
                          <td className="py-1 pr-2 text-right font-mono">{compactNumber(r.start)}</td>
                          <td className="py-1 pr-2 text-right font-mono">{compactNumber(r.end)}</td>
                          <td className="py-1 pr-2 text-right font-mono">{r.change ? (r.change > 0 ? '+' : '') + compactNumber(r.change) : '0'}</td>
                          <td className="py-1 pr-2 text-right font-mono">{compactNumber(r.median)}{r.median !== null ? per : ''}</td>
                          <td className="py-1 pr-2 text-right font-mono">{compactNumber(r.peak)}{r.peak !== null ? per : ''}</td>
                          {win && <td className="py-1 pr-2 text-right font-mono text-fg">{compactNumber(inMean)}{inMean !== undefined ? per : ''}</td>}
                          {win && <td className="py-1 pr-2 text-right font-mono text-muted">{compactNumber(outMean)}{outMean !== undefined ? per : ''}</td>}
                          {base && <td className="py-1 pr-2 text-right font-mono text-muted">{d ? compactNumber(d.then) + per : '—'}</td>}
                        </>
                      )}
                      <td className="py-1 pr-2">{!r.text && <Spark r={r} table={table} win={win} />}</td>
                      <td className="py-1 text-muted">
                        {isOpen ? (
                          <div className="max-w-xl space-y-1">
                            <div>{note || (r.unknown ? 'Not in the catalogue: another version, a fork or a plugin. Kept, classified from its own samples, judged by no rule.' : '')}</div>
                            <div className="text-[11px]">Class <span className="text-fg">{r.cls}</span>: {cat?.classes?.[r.cls] || ''}.</div>
                          </div>
                        ) : (
                          <button type="button" className="max-w-xs truncate text-left" title={note} onClick={() => setOpen(r.name)}>{note ? note.slice(0, 90) + (note.length > 90 ? '…' : '') : r.unknown ? 'not in the catalogue' : ''}</button>
                        )}
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
          {list.length > limit && (
            <button type="button" className="text-[11px] text-muted underline decoration-dotted" onClick={() => setLimit(limit + 500)}>
              Showing {limit} of {list.length} · show more
            </button>
          )}
          {list.length === 0 && <div className="py-3 text-muted">No variable matches.</div>}
        </div>
      </Card>
    </div>
  )
}
