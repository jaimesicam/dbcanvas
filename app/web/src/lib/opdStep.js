// opdStep.js: what the Step tab works out before it draws: the columns, the lines of a file on screen,
// the expression under the pointer, the frame to show for a stop, the steps of the pass.
import { shortFunc, baseName } from './opdMarkers.js'

// ---------------------------------------------------------------- columns

export const PRESETS = [
  { id: 'read', label: 'Read', what: 'The source wide', cols: [18, 60, 22] },
  { id: 'step', label: 'Step', what: 'Source and values alike', cols: [18, 41, 41] },
  { id: 'values', label: 'Values', what: 'The values wide', cols: [16, 33, 51] },
]
const LEAST = [12, 24, 14]
const COLS_KEY = 'dbcanvas.opd.columns'

// moveDivider gives the share `by` (percent) to the column left of a divider (0 or 1) from the one right
// of it. Neither gets narrower than it can be read.
export function moveDivider(cols, which, by) {
  const a = which, b = which + 1, sum = cols[a] + cols[b]
  const left = Math.min(sum - LEAST[b], Math.max(LEAST[a], cols[a] + by))
  const next = [...cols]
  next[a] = Math.round(left * 10) / 10
  next[b] = Math.round((sum - next[a]) * 10) / 10
  return next
}
export const presetOf = (cols) => PRESETS.find((p) => p.cols.every((c, i) => Math.abs(c - cols[i]) < 0.5))?.id || ''
export const gridOf = (cols) => `minmax(216px, ${cols[0]}fr) 10px minmax(330px, ${cols[1]}fr) 10px minmax(230px, ${cols[2]}fr)`
export function loadCols() {
  try {
    const c = JSON.parse(localStorage.getItem(COLS_KEY))
    if (Array.isArray(c) && c.length === 3 && c.every((n, i) => Number.isFinite(n) && n >= LEAST[i]) && Math.abs(c[0] + c[1] + c[2] - 100) < 1) return c
  } catch { /* the first visit */ }
  return PRESETS[1].cols
}
export const saveCols = (cols) => { try { localStorage.setItem(COLS_KEY, JSON.stringify(cols)) } catch { /* this visit only */ } }

// ---------------------------------------------------------------- the lines on screen

export const LINE_H = 20
// linesOnScreen is the part of a file that is drawn: [from, to), counted from 0.
export function linesOnScreen(count, top, height, over = 12) {
  const from = Math.max(0, Math.min(count, Math.floor(top / LINE_H) - over))
  return [from, Math.min(count, Math.ceil((top + height) / LINE_H) + over)]
}
// scrollFor is the scroll position that shows a line: where it is now when the line is on screen already
// (with two lines to spare), else a third down.
export function scrollFor(line, top, height, count) {
  const y = (line - 1) * LINE_H
  if (y >= top + 2 * LINE_H && y <= top + height - 3 * LINE_H) return top
  return Math.max(0, Math.min(count * LINE_H - height, y - Math.floor(height / 3)))
}
// widest is the length of the longest line in columns, a tab being four.
export function widest(content) {
  let max = 0
  for (const l of String(content || '').split('\n')) {
    let n = l.length
    for (let i = 0; i < l.length && l[i] === '\t'; i++) n += 3
    if (n > max) max = n
  }
  return max
}
export const countText = (n) => (n < 1000 ? String(n) : n < 10000 ? `${(n / 1000).toFixed(1)}k` : n < 1e6 ? `${Math.round(n / 1000)}k` : `${(n / 1e6).toFixed(1)}M`)

// ---------------------------------------------------------------- the names of a line

// namesIn lists the names of a line, first come first, for the line's menu: the keyboard's way to what
// the pointer does. file is goFile's answer (lib/opdGo.js), n counts from 1.
export function namesIn(file, n) {
  const out = new Map()
  for (const [cls, text, col] of file?.lines[n - 1] || []) {
    if (cls === 'c' || cls === 's') continue
    for (const m of text.matchAll(/[A-Za-z_][A-Za-z0-9_]*/g)) {
      const e = file.exprAt(n, col + m.index)
      if (e && !['literal', 'builtin', 'key', 'label'].includes(e.kind) && !out.has(e.expr)) out.set(e.expr, e)
    }
  }
  return [...out.values()]
}

// ---------------------------------------------------------------- stops

// frameToShow is the frame a stop opens on: where it stopped, or for a stop that can be anywhere (a
// pause, a panic, the next call to the cluster) the first frame of the operator's own code.
export function frameToShow(stop) {
  const frames = stop?.frames || []
  const own = frames.find((f) => f.own && f.hasSource)
  if ((['pause', 'panic', 'snapshot'].includes(stop?.reason) || stop?.marker?.startsWith('temp:')) && own) return own.i
  return (frames.find((f) => f.hasSource) || frames[0])?.i ?? 0
}
export const frameOf = (stop, i) => (stop?.frames || []).find((f) => f.i === i) || null

// foldFrames groups the stack: the operator's own frames one by one, each run of others as one fold.
export function foldFrames(frames) {
  const out = []
  for (const f of frames || []) {
    const last = out[out.length - 1]
    if (f.own) out.push({ own: true, frame: f })
    else if (last && !last.own) last.frames.push(f)
    else out.push({ own: false, frames: [f] })
  }
  return out
}

// moduleOf names where a frame that is not the operator's comes from: "controller-runtime", "Go library".
export function moduleOf(f) {
  const file = String(f?.file || '')
  if (file.startsWith('std:')) return 'Go library'
  const mod = /^mod:(.+?)@/.exec(file)?.[1] || ''
  const parts = mod.split('/')
  if (mod) return /^v\d+$/.test(parts[parts.length - 1]) ? parts[parts.length - 2] : parts[parts.length - 1]
  return String(f?.name || '').split('.')[0] === 'runtime' ? 'Go library' : 'dependency'
}
export const modulesOf = (frames) => [...new Set(frames.map(moduleOf))].join(', ')

export const REASONS = {
  marker: 'at a marker', step: 'after a step', pause: 'you paused it', panic: 'it panicked', watch: 'a value changed', snapshot: 'for a snapshot',
}
export const reasonWords = (stop) => REASONS[stop?.reason] || stop?.reason || ''
export function stopPlace(stop) {
  const f = frameOf(stop, frameToShow(stop))
  return f ? `${shortFunc(f.name)}:${f.line}` : 'no place'
}

// ---------------------------------------------------------------- this pass

// passSteps is the pass against the reconcile map: what ran and for how long, where it is, what is to
// come. A step before this one that no marker timed is "before". Steps that are not on the map keep
// their place by time.
export function passSteps(card, controller) {
  const runs = (card?.steps || []).filter((r) => !r.depth)
  const byStep = new Map(runs.map((r) => [r.step, r]))
  const map = controller?.steps || []
  const known = new Set(map.map((s) => s.id))
  const here = card?.here || ''
  const at = map.findIndex((s) => s.id === here || s.steps?.some((k) => k.id === here))
  const rows = map.map((s, i) => {
    const run = byStep.get(s.id)
    const state = i === at ? 'here' : run && run.durUs >= 0 ? 'done' : run ? 'here' : at >= 0 && i < at ? 'before' : 'todo'
    return { id: s.id, name: s.name, state, durUs: run?.durUs ?? -1, err: run?.err || '', file: run?.file || s.file, line: run?.line || s.line, func: s.func }
  })
  const others = runs.filter((r) => !known.has(r.step)).map((r) => ({ id: r.step, name: r.name, state: r.durUs >= 0 ? 'done' : 'here', durUs: r.durUs, err: r.err || '', file: r.file, line: r.line, func: r.func }))
  if (!map.length) return others
  // A step that is not on the map goes after the one that ran before it.
  const left = new Map(others.filter((o) => !map.some((s) => s.name === o.name)).map((o) => [o.id, o]))
  let after = -1
  for (const r of runs) {
    const o = left.get(r.step)
    if (o) { left.delete(r.step); rows.splice(after + 1, 0, o); after += 1 } else { const i = rows.findIndex((x) => x.id === r.step); if (i >= 0) after = i }
  }
  return rows
}
export const STEP_WORD = { done: 'done', here: 'you are here', todo: 'still to come', before: 'before this one, not timed' }

export function usText(us) {
  if (us == null || us < 0) return ''
  if (us < 1000) return `${Math.round(us)} µs`
  if (us < 1e6) return `${us < 10000 ? (us / 1000).toFixed(1) : Math.round(us / 1000)} ms`
  return `${(us / 1e6).toFixed(us < 1e7 ? 1 : 0)} s`
}
export const howWord = (how) => ({ traced: 'traced', read: 'read from the API server', inferred: 'inferred' }[how] || '')

// ---------------------------------------------------------------- open files

// tabNames are the names on the tabs: the file, with its folder where two are called the same.
export function tabNames(paths) {
  const seen = new Map()
  for (const p of paths) seen.set(baseName(p), (seen.get(baseName(p)) || 0) + 1)
  return paths.map((p) => (seen.get(baseName(p)) > 1 ? p.split(/[/:]/).slice(-2).join('/') : baseName(p)))
}
export const MAX_TABS = 12
// openTab adds a file to the tabs. Over the limit, the one that has not been looked at for longest goes.
export function openTab(tabs, path) {
  if (!path) return tabs
  const used = [path, ...tabs.used.filter((p) => p !== path)]
  let open = tabs.open.includes(path) ? tabs.open : [...tabs.open, path]
  while (open.length > MAX_TABS) { const old = [...used].reverse().find((p) => open.includes(p)); open = open.filter((p) => p !== old); used.splice(used.indexOf(old), 1) }
  return { open, used, active: path }
}
export function closeTab(tabs, path) {
  const i = tabs.open.indexOf(path)
  const open = tabs.open.filter((p) => p !== path)
  const used = tabs.used.filter((p) => p !== path)
  return { open, used, active: tabs.active !== path ? tabs.active : used[0] || open[Math.min(i, open.length - 1)] || '' }
}
