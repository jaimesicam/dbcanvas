// opsFind.js: what the Objects and Files tabs, the drawer and the search work out from the server's
// answers (app/opsobject.go, app/opssearch.go). Pure functions, but for the pages of a file it keeps.

export const n0 = (n) => Number(n || 0).toLocaleString('en-US')
export const count = (n, one, many = `${one}s`) => `${n0(n)} ${n === 1 ? one : many}`
export const refText = (o) => (o ? `${o.kind} ${o.ns ? `${o.ns}/` : ''}${o.name}` : '')
export const sameRef = (a, b) => !!a && !!b && a.kind === b.kind && (a.ns || '') === (b.ns || '') && a.name === b.name

export function sizeText(b) {
  if (!(b > 0)) return '0 B'
  const u = ['B', 'KB', 'MB', 'GB']
  let i = 0
  while (b >= 1024 && i < 3) { b /= 1024; i++ }
  return `${b < 10 && i ? b.toFixed(1) : Math.round(b)} ${u[i]}`
}

// ageText is how old something was at the capture: "3 h", "12 days". least: its creation was not kept, and
// this is how far back the capture speaks of it.
export function ageText(created, at, least = false) {
  if (!created || !at) return ''
  const s = Math.max(0, Math.round((at - created) / 1000))
  const t = s < 90 ? `${s} s` : s < 5400 ? `${Math.round(s / 60)} min` : s < 172800 ? `${Math.round(s / 3600)} h` : `${Math.round(s / 86400)} days`
  return least ? `${t} or more` : t
}

// pluralKind: "Pods", "StorageClasses", "NetworkPolicies".
export const pluralKind = (k) => (k.endsWith('s') ? `${k}es` : /[^aeiou]y$/.test(k) ? `${k.slice(0, -1)}ies` : `${k}s`)

// ---------------------------------------------------------------- the table of objects

const RANK = { bad: 0, warn: 1, good: 2, done: 3, none: 4 }
const SEV = { critical: 0, warning: 1, note: 2 }
const text = (a, b) => String(a || '').localeCompare(String(b || ''), 'en', { numeric: true })
// Each column's order. What is worst, oldest or named comes first when it is asked for.
export const COLUMNS = {
  kind: (a, b) => text(a.obj.kind, b.obj.kind),
  name: (a, b) => text(a.obj.name, b.obj.name),
  state: (a, b) => RANK[a.tone] - RANK[b.tone] || text(a.state, b.state),
  node: (a, b) => (!a.node - !b.node) || text(a.node, b.node),
  age: (a, b) => (!a.created - !b.created) || a.created - b.created,
  problem: (a, b) => (!a.problem - !b.problem) || (SEV[a.severity] ?? 3) - (SEV[b.severity] ?? 3) || text(a.problem, b.problem),
}
export function sortRows(rows, by, down = false) {
  const f = COLUMNS[by]
  if (!f) return rows // the server's order: what a cluster is made of first
  const l = [...rows].sort(f)
  return down ? l.reverse() : l
}

export function filterRows(rows, { q = '', kind = '', system = false, matches = () => true } = {}) {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean)
  return rows.filter((r) => {
    if (kind && r.obj.kind !== kind) return false
    if (r.system && !system && r.fold) return false // Kubernetes' own is shown when it is in trouble
    if (!matches({ ...r.obj, node: r.node }, r.severity || '')) return false
    if (!words.length) return true
    const all = `${r.obj.kind} ${r.obj.ns || ''}/${r.obj.name} ${r.state} ${r.node || ''} ${r.note || ''} ${r.problem || ''} ${(r.images || []).join(' ')}`.toLowerCase()
    return words.every((w) => all.includes(w))
  })
}

// groupRows: [{ id, label, rows, folded }] in the order the rows come. folded are the healthy ones.
export function groupRows(rows, by) {
  const groups = new Map()
  for (const r of rows) {
    const id = by === 'kind' ? r.obj.kind : by === 'ns' ? r.obj.ns || '' : by === 'node' ? r.node || '' : ''
    if (!groups.has(id)) {
      const label = by === 'kind' ? pluralKind(id) : by === 'ns' ? id || 'Without a namespace' : by === 'node' ? id || 'On no node' : ''
      groups.set(id, { id, label, rows: [], folded: [] })
    }
    groups.get(id)[r.fold ? 'folded' : 'rows'].push(r)
  }
  return [...groups.values()]
}

export function kindsOf(rows) {
  const m = new Map()
  for (const r of rows) m.set(r.obj.kind, (m.get(r.obj.kind) || 0) + 1)
  return [...m].sort((a, b) => text(a[0], b[0]))
}

// ---------------------------------------------------------------- the tree of files

// treeRows is the tree as the rows on screen: [{ id, name, depth, dir, open, size, files, unread, file }].
// Folders first, then files, by name. While something is looked for, every folder with a hit is open.
export function treeRows(files, open, { q = '', only = '' } = {}) {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean)
  const shown = files.filter((f) => (!only || (only === 'read') === f.by.length > 0) && words.every((w) => `${f.path} ${f.what}`.toLowerCase().includes(w)))
  const root = { dirs: new Map(), files: [], size: 0, n: 0, unread: 0 }
  for (const f of shown) {
    const parts = f.path.split('/')
    let at = root
    const add = (d) => { d.size += f.size; d.n++; if (!f.by.length) d.unread++ }
    add(root)
    for (const p of parts.slice(0, -1)) {
      if (!at.dirs.has(p)) at.dirs.set(p, { dirs: new Map(), files: [], size: 0, n: 0, unread: 0 })
      at = at.dirs.get(p)
      add(at)
    }
    at.files.push(f)
  }
  const out = []
  const walk = (d, path, depth) => {
    for (const [name, sub] of [...d.dirs].sort((a, b) => text(a[0], b[0]))) {
      const id = path + name
      const isOpen = words.length > 0 || open.has(id)
      out.push({ id, name, depth, dir: true, open: isOpen, size: sub.size, files: sub.n, unread: sub.unread })
      if (isOpen) walk(sub, `${id}/`, depth + 1)
    }
    for (const f of [...d.files].sort((a, b) => text(a.path, b.path))) out.push({ id: f.path, name: f.path.split('/').pop(), depth, size: f.size, file: f })
  }
  walk(root, '', 0)
  return { rows: out, total: shown.length, size: root.size }
}
// foldersOf are the folders a file is in, to open the tree on it.
export const foldersOf = (path) => path.split('/').slice(0, -1).map((_, i, l) => l.slice(0, i + 1).join('/'))
// firstOpen: the folders open at first: those with a database in them, not Kubernetes' own.
export function firstOpen(files) {
  const dirs = new Set(files.filter((f) => f.kind === 'log' && f.by.length).map((f) => f.path.split('/')[0]))
  return dirs.size ? dirs : new Set(files.map((f) => f.path.split('/')[0]).slice(0, 1))
}

// ---------------------------------------------------------------- a file by its lines

export const PAGE = 400
export const LINE = 18
// pagesFor are the pages a window of lines needs. Lines count from 1.
export function pagesFor(from, to, lines) {
  const a = Math.floor((Math.max(1, from) - 1) / PAGE), b = Math.floor((Math.max(1, Math.min(to, lines || to)) - 1) / PAGE)
  return Array.from({ length: Math.max(0, b - a + 1) }, (_, i) => a + i)
}
// topFor is where to scroll so that a line is seen: as it is when it is in view, else a third down.
export function topFor(line, first, top, height, total) {
  const y = (line - first) * LINE
  if (y >= top + LINE && y <= top + height - 3 * LINE) return top
  return Math.max(0, Math.min(Math.max(0, total * LINE - height), y - Math.floor(height / 3 / LINE) * LINE))
}
// nextHit is the hit after (or before) a line, around the end.
export function nextHit(hits, line, by = 1) {
  if (!hits?.length) return 0
  if (by > 0) return hits.find((n) => n > line) ?? hits[0]
  return [...hits].reverse().find((n) => n < line) ?? hits[hits.length - 1]
}

// wordsOf reads a query as the server does: words, and phrases in quotes.
export function wordsOf(q) {
  const out = []
  String(q || '').split('"').forEach((part, i) => { if (i % 2) { if (part.trim()) out.push(part.toLowerCase()) } else out.push(...part.toLowerCase().split(/\s+/).filter(Boolean)) })
  return out
}
// pieces cuts a text where the words are: [{ t, hit }].
export function pieces(t, words) {
  const s = String(t ?? '')
  const list = (words || []).filter(Boolean).map((w) => w.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).sort((a, b) => b.length - a.length)
  if (!s || !list.length) return [{ t: s, hit: false }]
  return s.split(new RegExp(`(${list.join('|')})`, 'gi')).map((x, i) => ({ t: x, hit: i % 2 === 1 })).filter((x) => x.t)
}

// What was looked for when a file was opened from the search: the file opens with it.
let asked = { path: '', q: '', at: 0 }
export function rememberFind(path, q) { asked = { path, q, at: Date.now() } }
export const findFor = (path) => (asked.path === path && Date.now() - asked.at < 1500 ? asked.q : '')

// Pages kept across drawers: a capture does not change.
const pages = new Map()
export const pageKey = (src, path, page) => `${src}|${path}|${page}`
export const pageOf = (k) => pages.get(k)
export function keepPage(k, v) { pages.delete(k); pages.set(k, v); if (pages.size > 150) pages.delete(pages.keys().next().value) }

// ---------------------------------------------------------------- the drawer

// stackWith is the drawer's stack after another thing is opened in it. Going back to the one below (the
// browser's Back) takes the top off; the same thing again, at another line, replaces it.
export const itemKey = (i) => (!i ? '' : i.type === 'file' ? `file:${i.path}` : `object:${refText(i.obj)}`)
export function stackWith(stack, item) {
  const k = itemKey(item), top = stack[stack.length - 1]
  if (top && itemKey(top) === k) return [...stack.slice(0, -1), { ...item, n: (top.n || 0) + 1 }]
  const i = stack.length - 2
  if (i >= 0 && itemKey(stack[i]) === k) return [...stack.slice(0, i), { ...item, n: (stack[i].n || 0) + (item.line !== stack[i].line || item.obj?.container !== stack[i].obj?.container ? 1 : 0) }]
  return [...stack, { ...item, n: 1 }].slice(-8)
}
export const itemName = (i) => (i.type === 'file' ? i.path.split('/').pop() : i.obj.name)
