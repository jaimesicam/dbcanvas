// Finding your way in an operator's source: the requests, the fuzzy match, the tree, and what a
// pasted log line holds. Everything here but `sourceApi`, `placeMarker` and the recent list is a pure function.

// ---------------------------------------------------------------- requests

import { readable } from './opdShell.js'

const seen = new Map() // answers that stay the same while the operator keeps its version
const CACHE = 80

// sourceApi wraps the source routes of lib/opdApi.js: each answer in one shape, and what cannot
// change is asked for once. `version` is the operator's: another build is other code.
export function sourceApi(api, version = '') {
  const once = (key, ask) => {
    const k = `${api.src}|${version}|${key}`
    if (!seen.has(k)) {
      if (seen.size >= CACHE) seen.delete(seen.keys().next().value)
      const p = ask()
      seen.set(k, p)
      p.catch(() => { if (seen.get(k) === p) seen.delete(k) }) // asked again next time
    }
    return seen.get(k)
  }
  return {
    files: (where = '') => once(`files ${where}`, () => api.files(where || undefined).then(filesOf)),
    outline: (path) => once(`outline ${path}`, () => api.outline(path).then((r) => outlineOf(r, path))),
    callers: (func) => once(`callers ${func}`, () => api.callers(func).then(callersOf)),
    other: (v, func) => once(`other ${v} ${func}`, () => api.otherVersion(v, func).then(otherOf)),
    versions: () => api.versions().then(versionsOf),
    search: (q, o) => api.search(q, o).then(hitsOf),
    funcs: (q) => api.funcs(q).then((r) => listOf(r, 'funcs').map(funcOf).filter((f) => f.name)),
    fromLog: (line) => api.fromLog(line).then(matchesOf),
  }
}

// ---- the answers, in one shape whatever is left out of them
const listOf = (r, ...keys) => {
  if (Array.isArray(r)) return r
  for (const k of keys) if (Array.isArray(r?.[k])) return r[k]
  return []
}
export const filesOf = (r) => listOf(r, 'files').map((f) => (typeof f === 'string' ? f : f?.path || f?.file)).filter(Boolean)
export function funcOf(f) {
  if (typeof f === 'string') f = { spec: f }
  f = f?.func && typeof f.func === 'object' ? { ...f, ...f.func } : f || {}
  const spec = f.spec || (typeof f.func === 'string' ? f.func : '')
  return { ...f, spec, name: f.name || spec.split('.').pop() || '', file: f.file || '', line: f.line || 0 }
}
export function outlineOf(r, path = '') {
  const imports = Array.isArray(r?.imports)
    ? Object.fromEntries(r.imports.map((x) => (typeof x === 'string' ? null : [x.name || x.alias, x.path])).filter((x) => x?.[0])) : r?.imports || {}
  return { ...r, imports, funcs: listOf(r, 'funcs', 'functions').map((f) => ({ ...funcOf(f), file: f.file || path })), types: listOf(r?.types), consts: listOf(r?.consts) }
}
export const callersOf = (r) => ({ callers: listOf(r?.callers).map(funcOf), calls: listOf(r?.calls || r?.callees).map(funcOf) })
export function versionsOf(r) {
  return { current: r?.current || '', versions: listOf(r, 'versions').map((v) => (typeof v === 'string' ? { version: v, have: true } : { ...v, have: v.have !== false })) }
}
export const otherOf = (r) => ({ ...r, a: r?.a || r?.current || null, b: r?.b || r?.other || null, changedIn: listOf(r?.changedIn) })
export const matchesOf = (r) => ({ ...r, matches: listOf(r, 'matches').map((m) => ({ ...m, func: typeof m.func === 'string' ? m.func : m.func?.spec || '' })), pass: r?.pass || null })

// hitsOf is a search's answer as files with their lines, whether it came grouped or flat.
export function hitsOf(r) {
  const groups = new Map()
  const add = (path, h) => { if (!groups.has(path)) groups.set(path, []); groups.get(path).push({ line: h.line, text: h.text ?? '', col: h.col, func: typeof h.func === 'string' ? h.func : '' }) }
  for (const g of listOf(r, 'files', 'groups', 'hits')) {
    const path = g.path || g.file
    const inside = g.hits || g.lines || g.matches
    if (Array.isArray(inside)) inside.forEach((h) => add(path, h)); else add(path, g)
  }
  const files = [...groups].map(([path, hits]) => ({ path, hits }))
  const shown = files.reduce((k, f) => k + f.hits.length, 0)
  return { files, total: Math.max(r?.total || 0, shown), shown, cut: !!(r?.cut || r?.truncated || r?.more || (r?.total || 0) > shown) }
}

// ---------------------------------------------------------------- names

// placeOf splits a file as the debugger names it: the operator's own, a module's, or the Go library's.
export function placeOf(file) {
  const f = String(file || '')
  if (f.startsWith('std:')) return { root: 'std', module: 'Go library', path: f.slice(4) }
  if (f.startsWith('mod:')) {
    const m = /^mod:(.*?@[^/]+)\/?(.*)$/.exec(f)
    return m ? { root: 'mod', module: m[1], path: m[2] } : { root: 'mod', module: '', path: f.slice(4) }
  }
  return { root: 'own', module: '', path: f }
}
export const baseName = (file) => placeOf(file).path.split('/').pop()
export const dirName = (file) => { const p = placeOf(file); const d = p.path.split('/').slice(0, -1).join('/'); return p.root === 'own' ? d : [p.module, d].filter(Boolean).join('/') }
// shortSpec: pxc.(*ReconcilePerconaXtraDBCluster).deploy → (*ReconcilePerconaXtraDBCluster).deploy
export const recvOf = (spec) => /\(\*?([^)[]+)/.exec(String(spec || '').split('/').pop())?.[1] || ''

// ---------------------------------------------------------------- fuzzy

const edge = (text, i) => i === 0 || /[/_.\-:() *@]/.test(text[i - 1]) || (/[A-Z]/.test(text[i]) && !/[A-Z]/.test(text[i - 1]))

// fuzzy finds the letters of q in text in their order and gives the best placing: letters at the
// start of a word, in a row, and in the last part of a path count most. null when they are not all there.
export function fuzzy(q, text, from = 0) {
  const raw = String(q || '').replace(/\s+/g, '')
  if (!raw) return { score: 0, hits: [] }
  const s = String(text || '')
  const Q = raw.toLowerCase()
  const S = s.toLowerCase()
  const n = Q.length
  const m = S.length
  // Out quickly when it cannot match.
  for (let i = 0, j = 0; j < n; j++) { i = S.indexOf(Q[j], i) + 1; if (!i) return null }
  // best[j][i]: the best score with letter j of q at place i of text.
  const NO = -1e9
  let prev = null
  const back = []
  for (let j = 0; j < n; j++) {
    const cur = new Float64Array(m).fill(NO)
    const link = new Int32Array(m).fill(-1)
    let top = NO
    let topAt = -1
    for (let i = j; i < m; i++) {
      if (j && i > 0 && prev[i - 1] > NO) {
        // A letter skipped costs a little, so near ones win.
        const x = prev[i - 1] + (i - 1) * 0.05
        if (x > top) { top = x; topAt = i - 1 }
      }
      if (S[i] !== Q[j]) continue
      let gain = 1 + (edge(s, i) ? 8 : 0) + (s[i] === raw[j] ? 0.5 : 0) + (i >= from ? 2 : 0)
      if (!j) { cur[i] = gain; continue }
      const row = prev[i - 1] > NO && i > 0 ? prev[i - 1] + 6 : NO
      const jump = topAt >= 0 ? top - i * 0.05 - 1 : NO
      if (row >= jump) { if (row > NO) { cur[i] = row + gain; link[i] = i - 1 } } else { cur[i] = jump + gain; link[i] = topAt }
    }
    back.push(link)
    prev = cur
  }
  let at = -1
  for (let i = 0; i < m; i++) if (prev[i] > NO && (at < 0 || prev[i] > prev[at])) at = i
  if (at < 0) return null
  const score = prev[at] - m * 0.02 + (S.slice(from) === Q ? 30 : 0) + (S.startsWith(Q, from) ? 10 : 0)
  const hits = []
  for (let j = n - 1, i = at; j >= 0; j--) { hits.unshift(i); i = back[j][i] }
  return { score, hits }
}

// rank sorts a list by how well textOf(item) matches; a boost puts recent things first among equals.
export function rank(q, list, textOf, { limit = 100, from = () => 0, boost = () => 0 } = {}) {
  const out = []
  list.forEach((item, i) => {
    const text = textOf(item)
    const m = fuzzy(q, text, from(text))
    if (m) out.push({ item, hits: m.hits, score: m.score + boost(item), i })
  })
  out.sort((a, b) => b.score - a.score || a.i - b.i)
  return out.slice(0, limit)
}
export const rankFiles = (q, files, recent = [], limit = 100) => rank(q, files, (f) => f, {
  limit, from: (f) => f.lastIndexOf('/') + 1, boost: (f) => { const k = recent.indexOf(f); return (k < 0 ? 0 : 6 - Math.min(5, k)) - (/_test\.go$|zz_generated/.test(f) ? 6 : 0) },
})
const funcText = (f) => `${f.recv ? `${String(f.recv).replace(/[()*]/g, '')}.` : ''}${f.name}`
export const rankFuncs = (q, funcs, limit = 100) => rank(q, funcs, funcText, { limit, from: (t) => t.lastIndexOf('.') + 1, boost: (f) => (/zz_generated/.test(f.file) ? -12 : 0) })
export const funcLabel = funcText

// lineAsk reads "upgrade.go:209" or ":209": what was typed, and the line at its end.
export function lineAsk(q) {
  const m = /^(.*?):(\d*)$/.exec(String(q || '').trim())
  return m ? { q: m[1], line: Number(m[2]) || 0 } : { q: String(q || '').trim(), line: 0 }
}

// pieces cuts a text at the places a match lit: [{text, hit}].
export function pieces(text, hits) {
  const set = new Set(hits)
  const out = []
  for (let i = 0; i < text.length; i++) {
    const hit = set.has(i)
    if (out.length && out[out.length - 1].hit === hit) out[out.length - 1].text += text[i]; else out.push({ text: text[i], hit })
  }
  return out
}

// ---------------------------------------------------------------- the tree

const byName = (a, b) => (a.kids ? 0 : 1) - (b.kids ? 0 : 1) || (a.name < b.name ? -1 : a.name > b.name ? 1 : 0)

// buildTree makes folders of paths. A folder that holds one folder and nothing else is one row
// with it ("pkg/controller"), and a module with its version is one folder, however many slashes it has.
//   node = { id, name, path, kids?, files }     path: of a file, as given; id: unique, also between roots
export function buildTree(files) {
  const root = { id: '', name: '', kids: new Map(), files: 0 }
  for (const f of files) {
    const p = placeOf(f)
    const parts = p.path.split('/').filter(Boolean)
    if (p.root !== 'own') parts.unshift(p.module || 'Modules')
    let at = root
    at.files += 1
    parts.forEach((name, i) => {
      if (i === parts.length - 1) { at.kids.set(`f:${name}`, { id: f, name, path: f }); return }
      const id = `${at.id}${name}/`
      let next = at.kids.get(`d:${name}`)
      if (!next) { next = { id: p.root === 'own' || at.id ? id : `${p.root}:${id}`, name, kids: new Map(), files: 0 }; at.kids.set(`d:${name}`, next) }
      next.files += 1
      at = next
    })
  }
  const finish = (node, top) => {
    let kids = [...node.kids.values()].map((k) => (k.kids ? finish(k) : k))
    if (!top && kids.length === 1 && kids[0].kids) return { ...kids[0], name: `${node.name}/${kids[0].name}` }
    kids = kids.sort(byName)
    return { ...node, kids }
  }
  return finish(root, true)
}

// flatten is the rows to draw: a folder's own row, and what is in it while it is open.
export function flatten(node, isOpen, depth = 0, parent = '', out = []) {
  for (const k of node.kids || []) {
    const open = k.kids ? !!isOpen(k.id) : undefined
    out.push({ id: k.id, name: k.name, path: k.path, dir: !!k.kids, open, depth, parent, files: k.files })
    if (open) flatten(k, isOpen, depth + 1, k.id, out)
  }
  return out
}

// foldersOf is every folder a file is in, as ids of the tree: what to open to show it.
export function foldersOf(node, file, trail = []) {
  for (const k of node.kids || []) {
    if (k.path === file && !k.kids) return trail
    if (k.kids) { const t = foldersOf(k, file, [...trail, k.id]); if (t) return t }
  }
  return null
}

// filterFiles keeps the files that hold every word, wherever in the path it is.
export function filterFiles(files, q) {
  const words = String(q || '').toLowerCase().split(/\s+/).filter(Boolean)
  return words.length ? files.filter((f) => { const s = f.toLowerCase(); return words.every((w) => s.includes(w)) }) : files
}

// pinned is what stands above the tree: where it stopped, the files with markers, the recent ones.
// A file is listed once, at the first place it belongs to.
export function pinned({ stop, markers = [], recent = [], limit = 6 }) {
  const out = []
  const have = new Set()
  const add = (section, file, extra) => { if (file && !have.has(file)) { have.add(file); out.push({ section, file, ...extra }) } }
  const top = stop?.frames?.find((f) => f.own && f.hasSource !== false && f.file) || stop?.frames?.find((f) => f.hasSource && f.file)
  if (top) add('stop', top.file, { line: top.line })
  const by = new Map()
  for (const m of markers) {
    const file = m.atFile || m.file
    if (!file) continue
    if (!by.has(file)) by.set(file, { stops: 0, traces: 0, line: 0 })
    const c = by.get(file)
    if (m.kind === 'trace') c.traces += 1; else c.stops += 1
    const line = m.atLine || m.line || 0
    if (line && (!c.line || line < c.line)) c.line = line
  }
  // Tracing a whole pass marks many files; the ones with stops come first.
  const files = [...by].sort((a, b) => (b[1].stops ? 1 : 0) - (a[1].stops ? 1 : 0) || (a[0] < b[0] ? -1 : 1))
  for (const [file, c] of files.slice(0, 12)) add('markers', file, c)
  let k = 0
  for (const f of recent) { if (k >= limit) break; if (!have.has(f)) { add('recent', f); k += 1 } }
  return out
}
// markersIn counts the markers of each file, for the tree's own rows.
export function markersIn(markers = []) {
  const out = {}
  for (const m of markers) {
    const f = m.atFile || m.file
    if (f) { out[f] = out[f] || { stops: 0, traces: 0 }; out[f][m.kind === 'trace' ? 'traces' : 'stops'] += 1 }
  }
  return out
}

// windowOf is which rows of a long list are in view.
export function windowOf(count, top, height, rowH, over = 8) {
  const from = Math.max(0, Math.floor(top / rowH) - over)
  return { from: Math.min(from, count), to: Math.min(count, Math.ceil((top + height) / rowH) + over) }
}

// ---- recent files, kept in this browser per operator
const KEY = 'dbcanvas.opdebug.recent.'
export function readRecent(src) { try { const v = JSON.parse(localStorage.getItem(KEY + src) || '[]'); return Array.isArray(v) ? v.filter((x) => typeof x === 'string') : [] } catch { return [] } }
export const withRecent = (list, file) => (file ? [file, ...list.filter((f) => f !== file)].slice(0, 20) : list)
export function addRecent(src, file) {
  const next = withRecent(readRecent(src), file)
  try { localStorage.setItem(KEY + src, JSON.stringify(next)) } catch { /* no storage */ }
  return next
}

// ---------------------------------------------------------------- outline

const bare = (r) => String(r || '').replace(/[()*]/g, '').replace(/\[.*$/, '')
// outlineRows lists a file's types with their methods under them, then its other functions, in the order of the file.
export function outlineRows(outline, q = '') {
  const want = String(q).toLowerCase().trim()
  const funcs = outline?.funcs || []
  const types = outline?.types || []
  const ok = (name) => !want || name.toLowerCase().includes(want)
  const rows = []
  const known = new Set(types.map((t) => t.name))
  const method = (f, depth) => ({ kind: f.recv ? 'method' : 'func', name: f.name, line: f.line, end: f.end, depth, func: f })
  const groups = new Map()
  for (const f of funcs) if (f.recv) { const r = bare(f.recv); if (!groups.has(r)) groups.set(r, []); groups.get(r).push(f) }
  const tops = [
    ...types.map((t) => ({ line: t.line || 0, type: t, methods: groups.get(t.name) || [] })),
    // The type of these methods is in another file of the package.
    ...[...groups].filter(([r]) => !known.has(r)).map(([r, ms]) => ({ line: ms[0].line, type: { name: r, elsewhere: true }, methods: ms })),
    ...funcs.filter((f) => !f.recv).map((f) => ({ line: f.line, func: f })),
  ].sort((a, b) => a.line - b.line)
  for (const t of tops) {
    if (t.func) { if (ok(t.func.name)) rows.push(method(t.func, 0)); continue }
    const self = ok(t.type.name)
    const ms = t.methods.filter((f) => self || ok(f.name))
    if (!self && !ms.length) continue
    rows.push({ kind: 'type', name: t.type.name, line: t.type.line || 0, end: t.type.end, of: t.type.kind || '', elsewhere: !!t.type.elsewhere, depth: 0 })
    ms.forEach((f) => rows.push(method(f, 1)))
  }
  return rows
}
// funcAt is the function a line is in.
export function funcAt(funcs, line) {
  let best = null
  for (const f of funcs || []) if (f.line <= line && (!f.end || line <= f.end) && (!best || f.line > best.line)) best = f
  return best
}

// ---------------------------------------------------------------- search

// searchRe is what lights the matches; null when a regular expression is not one, with why.
export function searchRe(q, re) {
  if (!q) return { re: null }
  try {
    // Go's own flags at the front of a pattern, which JavaScript does not take.
    const flags = re ? /^\(\?([ims]+)\)/.exec(q) : null
    const body = flags ? q.slice(flags[0].length) : q
    const sensitive = re ? !flags?.[1].includes('i') : false
    return { re: new RegExp(re ? body : q.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), sensitive ? 'g' : 'gi') }
  } catch (e) { return { re: null, why: String(e.message).replace(/^Invalid regular expression: /, '') } }
}

// ---------------------------------------------------------------- log lines

const UUID = /[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}/i
// readLine takes out of a pasted line what the page says about it: its message, error, level, object and reconcileID.
// It reads the operators' console form (tabs, JSON at the end), zap's and Postgres operator's text form, and JSON lines.
export function readLine(text) {
  // kubectl's own prefix, "[pod/…]", and a stack trace under the line.
  const line = String(text || '').split('\n').map((s) => s.trim()).find(Boolean)?.replace(/^\[[^\]]*\]\s*/, '') || ''
  const out = { line, level: '', msg: '', err: '', id: '', controller: '', object: '' }
  if (!line) return out
  let kv = null
  const open = line.indexOf('{')
  if (open >= 0) try { kv = JSON.parse(line.slice(open)) } catch { /* cut off, or not JSON */ }
  const head = (open === 0 ? '' : open > 0 ? line.slice(0, open) : line).trim()
  const str = (v) => (typeof v === 'string' ? v : v === undefined || v === null ? '' : JSON.stringify(v))
  const pair = (k) => { const m = new RegExp(`(?:^|\\s)${k}=(?:"((?:[^"\\\\]|\\\\.)*)"|(\\S+))`).exec(line); return m ? (m[1] ?? m[2]) : '' }
  if (kv && open === 0) { out.level = str(kv.level || kv.severity); out.msg = str(kv.msg || kv.message) } else if (/(?:^|\s)msg=/.test(line)) { out.level = pair('level'); out.msg = pair('msg') } else {
    const cells = head.split('\t').map((s) => s.trim()).filter(Boolean)
    const at = cells.findIndex((c) => /^(debug|info|warn|warning|error|dpanic|panic|fatal)$/i.test(c))
    if (at >= 0) { out.level = cells[at]; out.msg = cells[cells.length - 1] === cells[at] ? '' : cells[cells.length - 1] } else {
      const m = /^(?:\S*\d{2}:\d{2}:\d{2}\S*\s+)?(?:(DEBUG|INFO|WARN|WARNING|ERROR)\s+)?(.*)$/.exec(head)
      out.level = m?.[1] || ''
      out.msg = m?.[2] || head
    }
  }
  out.level = out.level.toLowerCase().replace('warning', 'warn')
  out.err = str(kv?.error || kv?.err) || pair('error')
  out.id = str(kv?.reconcileID) || pair('reconcileID') || (/reconcileID\W+/i.test(line) ? UUID.exec(line.slice(line.search(/reconcileID/i)))?.[0] || '' : '')
  out.controller = str(kv?.controller) || pair('controller')
  // The name may be there twice; the first one is the object. JSON.parse keeps the last, so read it from the text.
  const name = /"name":\s*"([^"]+)"/.exec(line)?.[1] || pair('name')
  const ns = str(kv?.namespace) || /"namespace":\s*"([^"]+)"/.exec(line)?.[1] || pair('namespace')
  if (name && out.controller) out.object = ns ? `${ns}/${name}` : name
  return out
}
// howSure says a score in words. The server gives 0 to 1 (or 0 to 100).
export function howSure(score) {
  const s = score > 1 ? score / 100 : Number(score) || 0
  return { pct: Math.round(s * 100), word: s >= 0.9 ? 'exact text' : s >= 0.6 ? 'close' : 'a guess', tone: s >= 0.9 ? 'success' : s >= 0.6 ? 'accent' : 'muted' }
}

// ---------------------------------------------------------------- markers

export const funcMarker = (kind, f) => ({ id: `fn:${f.spec}`, kind, func: f.spec, label: f.name })
export const lineMarker = (kind, file, line, label = '') => ({ id: `src:${file}:${line}`, kind, file, line, ...(label ? { label } : {}) })
const LEVELS = ['watch', 'trace', 'step']
// placeMarker puts a marker down, attached first when nobody is. A stop needs the Step level and a trace the Trace level, so the level is raised first when it is lower.
export async function placeMarker(ctx, marker, what = '') {
  const need = marker.kind === 'trace' ? 'trace' : 'step'
  try {
    if (['watching', 'detached'].includes(ctx.state?.status)) await ctx.call('attach')
    if (LEVELS.indexOf(ctx.state?.level || ctx.level || 'watch') < LEVELS.indexOf(need)) await ctx.call('level', { level: need })
    await ctx.call('markers', { set: [marker] })
    ctx.notify?.(marker.kind === 'trace' ? `Tracing ${what || marker.func || 'it'}: every time it is reached is recorded, and it runs on.`
      : `It stops at ${what || marker.func || 'it'} the next time it is reached.`, 'ok')
    return true
  } catch (e) { ctx.notify?.(e.message, 'danger'); return false }
}
// whyNoMarkers says why markers cannot be placed now, or ''.
export function whyNoMarkers(ctx) {
  // On a release build whose source is there they wait for the debug build.
  if (ctx.target && ctx.target.level === 'watch' && !readable(ctx.target)) return 'This operator does not run under a debugger, so it can only be watched.'
  if (ctx.driving === false) return 'Somebody else is driving. Take over to place markers.'
  return ''
}

// ---------------------------------------------------------------- versions

// sideBySide turns the difference of two texts into rows of two cells, a changed line beside what it became.
//   ops from scratch/diff.js; rows: { a, b, kind: same|changed|gone|new, atA, atB }
export function sideBySide(ops) {
  const rows = []
  let gone = []
  let fresh = []
  const flush = () => {
    for (let i = 0; i < Math.max(gone.length, fresh.length); i++) {
      const a = gone[i]
      const b = fresh[i]
      rows.push({ kind: a && b ? 'changed' : a ? 'gone' : 'new', a: a?.text, b: b?.text, atA: a?.a, atB: b?.b })
    }
    gone = []; fresh = []
  }
  for (const o of ops) {
    if (o.op === '-') gone.push(o)
    else if (o.op === '+') fresh.push(o)
    else { flush(); rows.push({ kind: 'same', a: o.text, b: o.text, atA: o.a, atB: o.b }) }
  }
  flush()
  return rows
}
// wordDiff marks what differs inside a changed line: the pieces of each side.
export function wordDiff(a, b) {
  const cut = (s) => String(s).match(/[A-Za-z0-9_]+|\s+|[^A-Za-z0-9_\s]/g) || []
  const A = cut(a)
  const B = cut(b)
  if (A.length * B.length > 40000) return { a: [{ text: a, hit: true }], b: [{ text: b, hit: true }] }
  const L = Array.from({ length: A.length + 1 }, () => new Uint16Array(B.length + 1))
  for (let i = A.length - 1; i >= 0; i--) for (let j = B.length - 1; j >= 0; j--) L[i][j] = A[i] === B[j] ? L[i + 1][j + 1] + 1 : Math.max(L[i + 1][j], L[i][j + 1])
  const out = { a: [], b: [] }
  const put = (side, text, hit) => { const l = out[side]; if (l.length && l[l.length - 1].hit === hit) l[l.length - 1].text += text; else l.push({ text, hit }) }
  let i = 0
  let j = 0
  while (i < A.length || j < B.length) {
    if (i < A.length && j < B.length && A[i] === B[j]) { put('a', A[i], false); put('b', B[j], false); i += 1; j += 1 }
    else if (j >= B.length || (i < A.length && L[i + 1][j] >= L[i][j + 1])) { put('a', A[i], true); i += 1 } else { put('b', B[j], true); j += 1 }
  }
  return out
}
// foldSame hides long runs of lines that did not change, keeping `around` lines beside each change.
export function foldSame(rows, around = 3) {
  const keep = new Uint8Array(rows.length)
  rows.forEach((r, i) => { if (r.kind !== 'same') for (let j = Math.max(0, i - around); j <= Math.min(rows.length - 1, i + around); j++) keep[j] = 1 })
  const out = []
  for (let i = 0; i < rows.length;) {
    if (keep[i]) { out.push(rows[i]); i += 1; continue }
    let j = i
    while (j < rows.length && !keep[j]) j += 1
    if (j - i > 2) out.push({ kind: 'fold', count: j - i, at: i }); else out.push(...rows.slice(i, j))
    i = j
  }
  return out
}
// compareVersions orders releases, the newest first.
// changeWords says in which releases a function changed. Only the releases at hand were compared, so
// a gap before one of them leaves open which release in the gap it was. versions: [{ version, have }].
export function changeWords(changedIn, versions = [], want = '') {
  const list = [...versions].sort((a, b) => byVersion(b.version, a.version))
  const say = changedIn.map((v) => {
    const i = list.findIndex((x) => x.version === v)
    if (i < 1) return `in ${v}`
    let j = i - 1
    while (j > 0 && !list[j].have && list[j].version !== want) j--
    return j === i - 1 ? `in ${v}` : `after ${list[j].version}, in ${v} at the latest`
  })
  return say.length > 1 ? `${say.slice(0, -1).join(', ')} and ${say[say.length - 1]}` : say[0] || ''
}

export function byVersion(a, b) {
  const p = (v) => String(v).replace(/^v/, '').split(/[.-]/).map((x) => (/^\d+$/.test(x) ? Number(x) : -1))
  const x = p(a)
  const y = p(b)
  for (let i = 0; i < Math.max(x.length, y.length); i++) if ((x[i] || 0) !== (y[i] || 0)) return (y[i] || 0) - (x[i] || 0)
  return 0
}
