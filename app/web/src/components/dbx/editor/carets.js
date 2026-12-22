// Several carets in one text. A range is {a, h}: where its selection was begun and where its caret
// is; the same offset is a bare caret. The last one made is the textarea's own, which the browser
// moves and scrolls to; the editor draws the others. Text in, text and ranges out: nothing here
// touches the page.
import { columnOf, indexAt, lineOf } from './edits.js'

export const lo = (r) => Math.min(r.a, r.h)
export const hi = (r) => Math.max(r.a, r.h)
const bare = (r) => r.a === r.h

// tidy drops the ranges that run into a later one; the last made always stays.
export function tidy(ranges) {
  const out = []
  for (const r of [...ranges].reverse()) {
    if (!out.some((o) => (bare(o) || bare(r) ? lo(r) <= hi(o) && hi(r) >= lo(o) : lo(r) < hi(o) && hi(r) > lo(o)))) out.push(r)
  }
  return out.reverse()
}

// editAll makes one edit at every caret and answers it as one replacement, so that one undo takes
// it back: {from, to, text, ranges}. change(range, i) is {from, to, text, start, end}, the form of
// edits.js. Deletions that run into each other become one.
export function editAll(text, ranges, change) {
  const list = ranges.map((r, i) => ({ i, ...change(r, i) })).sort((x, y) => x.from - y.from || x.to - y.to)
  const made = []
  const at = new Array(ranges.length)
  let shift = 0
  for (const x of list) {
    const p = made[made.length - 1]
    if (p && x.from < p.to) {
      if (!p.text && !x.text && x.to > p.to) { shift -= x.to - p.to; p.to = x.to }
      at[x.i] = { a: p.end, h: p.end }
      continue
    }
    at[x.i] = { a: x.start + shift, h: x.end + shift }
    made.push({ ...x, end: x.from + shift + x.text.length })
    shift += x.text.length - (x.to - x.from)
  }
  return joined(text, made, at)
}

function joined(text, made, ranges) {
  const from = made[0].from
  let out = ''
  let pos = from
  for (const x of made) { out += text.slice(pos, x.from) + x.text; pos = x.to }
  return { from, to: pos, text: out, ranges: tidy(ranges) }
}

// lineAll makes a line edit (indent, comment) once on each line that has a caret or a selection.
export function lineAll(text, ranges, change) {
  const made = []
  for (const r of [...ranges].sort((x, y) => lo(x) - lo(y))) {
    const x = change(text, lo(r), hi(r))
    const p = made[made.length - 1]
    if (p && x.from <= p.to) { if (x.to > p.to) made[made.length - 1] = change(text, p.from, x.to) } else made.push(x)
  }
  const move = (i) => {
    let shift = 0
    for (const x of made) {
      if (i < x.from) break
      if (i > x.to) { shift += x.text.length - (x.to - x.from); continue }
      const [was, is] = [text.slice(x.from, x.to).split('\n'), x.text.split('\n')]
      let [a, b, k] = [x.from, x.from + shift, 0]
      while (i > a + was[k].length) { a += was[k].length + 1; b += is[k].length + 1; k += 1 }
      return b + Math.max(0, i - a + is[k].length - was[k].length)
    }
    return i + shift
  }
  return joined(text, made, ranges.map((r) => ({ a: move(r.a), h: move(r.h) })))
}

export const insertAll = (text, ranges, put) => editAll(text, ranges, (r, i) => {
  const t = Array.isArray(put) ? put[i] : put
  const end = lo(r) + t.length
  return { from: lo(r), to: hi(r), text: t, start: end, end }
})

// pasteAll gives each caret its own line of what was copied from as many of them, in the order they
// stand in the text, and otherwise all of it.
export function pasteAll(text, ranges, clip) {
  const lines = clip.replace(/\r\n?/g, '\n').split('\n')
  if (lines.length !== ranges.length) return insertAll(text, ranges, lines.join('\n'))
  const order = ranges.map((r, i) => [lo(r), i]).sort((x, y) => x[0] - y[0])
  const mine = []
  order.forEach(([, i], n) => { mine[i] = lines[n] })
  return insertAll(text, ranges, mine)
}
export const copyAll = (text, ranges) => [...ranges].sort((x, y) => lo(x) - lo(y)).map((r) => text.slice(lo(r), hi(r))).join('\n')

const WORD = /[\p{L}\p{N}_$]/u
const low = (c) => c >= '\udc00' && c <= '\udfff'
const back = (t, i) => (i <= 0 ? 0 : i > 1 && low(t[i - 1]) ? i - 2 : i - 1)
const ahead = (t, i) => (i >= t.length ? t.length : i + 1 < t.length && low(t[i + 1]) ? i + 2 : i + 1)
const lineStart = (t, i) => (i ? t.lastIndexOf('\n', i - 1) + 1 : 0)
const lineEnd = (t, i) => { const j = t.indexOf('\n', i); return j < 0 ? t.length : j }
function wordBack(t, i) {
  let j = i
  while (j > 0 && !WORD.test(t[j - 1])) j -= 1
  while (j > 0 && WORD.test(t[j - 1])) j -= 1
  return j
}
function wordAhead(t, i) {
  let j = i
  while (j < t.length && !WORD.test(t[j])) j += 1
  while (j < t.length && WORD.test(t[j])) j += 1
  return j
}

// STEPS are the ways a caret moves and a deletion reaches.
const STEPS = {
  left: back, right: ahead, wordLeft: wordBack, wordRight: wordAhead, lineStart, lineEnd,
  // Home goes to the first letter of a line, and from there to its very start.
  home: (t, i) => { const s = lineStart(t, i); const f = s + /^[ \t]*/.exec(t.slice(s, i + 200))[0].length; return i === f ? s : Math.min(f, lineEnd(t, i)) },
}
const above = (t, starts, i, d) => {
  const l = lineOf(starts, i)
  const to = l + d
  if (to < 0) return 0
  if (to >= starts.length) return t.length
  return starts[to] + indexAt(t.slice(starts[to], lineEnd(t, starts[to])), columnOf(t.slice(starts[l], i), i - starts[l]))
}

// moveAll moves every caret; keep holds on to where the selections were begun.
export function moveAll(text, starts, ranges, how, keep) {
  return tidy(ranges.map((r) => {
    if (!keep && !bare(r) && (how === 'left' || how === 'right')) { const h = how === 'left' ? lo(r) : hi(r); return { a: h, h } }
    const h = how === 'up' || how === 'down' ? above(text, starts, r.h, how === 'up' ? -1 : 1) : STEPS[how](text, r.h)
    return { a: keep ? r.a : h, h }
  }))
}

export const deleteAll = (text, ranges, how) => editAll(text, ranges, (r) => {
  const to = bare(r) ? STEPS[how](text, r.h) : 0
  const [from, end] = bare(r) ? [Math.min(r.h, to), Math.max(r.h, to)] : [lo(r), hi(r)]
  return { from, to: end, text: '', start: from, end: from }
})

// addNext is ⌘D: a bare caret takes the word it is in; after that the next place with the same text
// is added, from the last one on and round to the start.
export function addNext(text, ranges) {
  const last = ranges[ranges.length - 1]
  if (bare(last)) {
    let [s, e] = [last.h, last.h]
    while (s > 0 && WORD.test(text[s - 1])) s -= 1
    while (e < text.length && WORD.test(text[e])) e += 1
    return s === e ? ranges : tidy([...ranges.slice(0, -1), { a: s, h: e }])
  }
  const what = text.slice(lo(last), hi(last))
  const taken = (i) => ranges.some((r) => i < hi(r) && i + what.length > lo(r))
  const look = (from, to) => {
    for (let i = text.indexOf(what, from); i >= 0 && i < to; i = text.indexOf(what, i + 1)) if (!taken(i)) return i
    return -1
  }
  let i = look(hi(last), text.length)
  if (i < 0) i = look(0, hi(last))
  return i < 0 ? ranges : [...ranges, { a: i, h: i + what.length }]
}

// addLine adds a caret on the line above the first (-1) or below the last (1).
export function addLine(text, starts, ranges, d) {
  const edge = ranges.reduce((m, r) => ((d < 0 ? r.h < m.h : r.h > m.h) ? r : m))
  const l = lineOf(starts, edge.h) + d
  if (l < 0 || l >= starts.length) return ranges
  const h = above(text, starts, edge.h, d)
  return [...ranges.filter((r) => r.h !== h), { a: h, h }]
}

// toggleAt is ⌥-click: a caret there, or gone from there when it was one. One always stays.
export function toggleAt(ranges, at) {
  const rest = ranges.filter((r) => !(at >= lo(r) && at <= hi(r)))
  if (rest.length === ranges.length) return [...ranges, { a: at, h: at }]
  return rest.length ? rest : ranges
}
