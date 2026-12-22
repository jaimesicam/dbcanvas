// Across members: the calls, and how the members' answers to one statement are lined up. The
// comparisons the server makes (settings, schema) arrive lined up; a result only it has seen as
// rows is matched here.
import { cellNumber, cellText, isNull, isNumericCol, request } from '../../../lib/dbxApi.js'

const at = (cid, what, p) => {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(p || {})) if (v !== undefined && v !== null && v !== '' && v !== false) q.set(k, v === true ? '1' : v)
  const s = q.toString()
  return `/api/dbexplorer/connections/${encodeURIComponent(cid)}/members${what}${s ? `?${s}` : ''}`
}
export const membersApi = {
  members: (cid, p) => request('GET', at(cid, '', p)),
  read: (cid, what, p) => request('GET', at(cid, `/${what}`, p)),
  run: (body) => request('POST', '/api/dbexplorer/members/run', body),
  check: (body) => request('POST', '/api/dbexplorer/members/check', body),
}

export const errText = (e) => (e && (e.display || e.message)) || ''

// setsOf are a member's result sets that have rows to show.
const setsOf = (m) => ((m.result && m.result.sets) || []).filter((s) => s.columns && s.columns.length)
export const setCount = (runs) => Math.max(0, ...runs.map((m) => setsOf(m).length))
const setAt = (m, i) => setsOf(m)[i] || null

const mark = (v) => (isNull(v) ? '\u0000null' : `=${cellText(v)}`)

// oddCells are the positions whose value is not the one most members have; all of them when no
// value has a majority. The server's own comparisons use the same rule (dexOdd).
export function oddCells(cells, ok) {
  const n = new Map()
  let read = 0
  cells.forEach((c, i) => { if (ok[i]) { n.set(mark(c), (n.get(mark(c)) || 0) + 1); read += 1 } })
  if (n.size < 2) return []
  return cells.map((_, i) => i).filter((i) => ok[i] && n.get(mark(cells[i])) * 2 <= read)
}

// alignRuns puts the members' rows for one statement beside each other: a row per value, a column
// per member. Rows are matched by the shortest run of leading columns that names a row once on
// every member, and by their position when there is none. how says which.
export function alignRuns(runs, index = 0) {
  const sets = runs.map((m) => setAt(m, index))
  const ok = runs.map((m, i) => !(m.result && m.result.error) && !!sets[i])
  const columns = []
  for (const s of sets) for (const c of (s && s.columns) || []) if (!columns.includes(c.name)) columns.push(c.name)
  if (!columns.length) return null
  const pos = sets.map((s) => columns.map((n) => (s ? s.columns.findIndex((c) => c.name === n) : -1)))
  const val = (i, row, c) => (pos[i][c] < 0 ? undefined : row[pos[i][c]])
  const most = Math.max(0, ...sets.map((s) => (s && s.rows ? s.rows.length : 0)))
  let keys = 0
  let how = 'one'
  if (most > 1) {
    how = 'position'
    for (let k = 1; k < columns.length && k <= 4; k += 1) {
      const once = sets.every((s, i) => !s || new Set(s.rows.map((r) => columns.slice(0, k).map((_, c) => mark(val(i, r, c))).join('\u0001'))).size === s.rows.length)
      if (once) { keys = k; how = 'key'; break }
    }
  }
  const byName = new Map()
  sets.forEach((s, i) => {
    for (const [n, r] of ((s && s.rows) || []).entries()) {
      const name = how === 'key' ? columns.slice(0, keys).map((_, c) => cellText(val(i, r, c))).join(' · ') : how === 'position' ? `row ${n + 1}` : ''
      if (!byName.has(name)) byName.set(name, runs.map(() => null))
      byName.get(name)[i] = r
    }
  })
  const rows = []
  const single = columns.length - keys === 1
  for (const [name, rs] of byName) {
    for (let c = keys; c < columns.length; c += 1) {
      const cells = rs.map((r, i) => (r ? val(i, r, c) : undefined))
      const odd = oddCells(cells.map((v) => (v === undefined ? '\u0000none' : v)), ok)
      rows.push({
        name: name || columns[c], sub: name && !single ? columns[c] : '',
        cells, odd, differs: odd.length > 0,
      })
    }
  }
  return { rows, how, keys: columns.slice(0, keys), ok, truncated: sets.some((s) => s && s.truncated) }
}

// mergeRuns is one result of all the members' rows, each with the member it came from. total is the
// sum where every member returned one number (a count per shard).
export function mergeRuns(runs, index = 0) {
  const sets = runs.map((m) => setAt(m, index))
  const columns = [{ name: 'member', semanticType: 'string' }]
  for (const s of sets) for (const c of (s && s.columns) || []) if (!columns.slice(1).some((x) => x.name === c.name)) columns.push(c)
  const rows = []
  sets.forEach((s, i) => {
    if (!s) return
    const p = columns.slice(1).map((c) => s.columns.findIndex((x) => x.name === c.name))
    for (const r of s.rows || []) rows.push([runs[i].label, ...p.map((k) => (k < 0 ? null : r[k]))])
  })
  let total = null
  const one = sets.filter(Boolean)
  if (columns.length === 2 && isNumericCol(columns[1]) && one.length > 1 && one.every((s) => (s.rows || []).length === 1)) {
    total = rows.reduce((a, r) => a + (cellNumber(r[1]) || 0), 0)
  }
  return { columns, rows, total, truncated: sets.some((s) => s && s.truncated) }
}

export const planText = (set) => {
  if (!set) return ''
  if (set.payload) return typeof set.payload === 'string' ? set.payload : JSON.stringify(set.payload)
  return (set.rows || []).map((r) => cellText(r[0])).join('\n')
}

// planGroups puts members with the same plan together. Costs and row estimates come from each
// server's own statistics, so numbers are not part of what makes two plans the same.
export function planGroups(runs) {
  const groups = []
  for (const m of runs) {
    const text = planText(m.result && m.result.sets && m.result.sets[0])
    if (!text) continue
    const shape = text.replace(/"?-?\d+(\.\d+)?([eE][+-]?\d+)?[KMG]?"?/g, '#').replace(/\s+/g, ' ')
    const g = groups.find((x) => x.shape === shape)
    if (g) g.labels.push(m.label); else groups.push({ shape, text, labels: [m.label] })
  }
  return groups
}

// whoText says in one line which server answered (res.extra.who, app/dexwho.go).
export function whoText(w) {
  if (!w) return ''
  const extra = [w.role, w.lag && w.role !== 'primary' ? w.lag : ''].filter(Boolean).join(', ')
  return `${w.guess ? 'Probably answered by' : 'Answered by'} ${w.label}${extra ? ` (${extra})` : ''}`
}
