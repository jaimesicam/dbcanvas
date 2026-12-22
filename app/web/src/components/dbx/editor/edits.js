// The editor's line edits, as text in and text out: {from, to, text, start, end} is what to put
// where, and the selection afterwards.

// block is the whole lines a selection touches. One that ends at the start of a line does not
// touch that line.
function block(text, s, e) {
  const from = text.lastIndexOf('\n', s - 1) + 1
  const last = e > s && text[e - 1] === '\n' ? e - 1 : e
  const to = text.indexOf('\n', last)
  return { from, to: to < 0 ? text.length : to }
}

function lines(text, s, e, change) {
  const b = block(text, s, e)
  const old = text.slice(b.from, b.to)
  const out = old.split('\n').map(change).join('\n')
  const first = out.split('\n')[0].length - old.split('\n')[0].length
  // A caret stays on its character; a selection covers the lines it changed.
  return s === e
    ? { ...b, text: out, start: Math.max(b.from, s + first), end: Math.max(b.from, s + first) }
    : { ...b, text: out, start: b.from, end: b.from + out.length }
}

export function toggleComment(text, s, e, mark) {
  const b = block(text, s, e)
  const body = text.slice(b.from, b.to).split('\n')
  const full = body.filter((l) => l.trim())
  const on = full.length > 0 && full.every((l) => l.trimStart().startsWith(mark))
  if (on) return lines(text, s, e, (l) => l.replace(new RegExp(`^(\\s*)${mark.replace(/[/#-]/g, '\\$&')} ?`), '$1'))
  const pad = Math.min(...(full.length ? full : ['']).map((l) => l.length - l.trimStart().length))
  return lines(text, s, e, (l) => (l.trim() || body.length === 1 ? `${l.slice(0, pad)}${mark} ${l.slice(pad)}` : l))
}

export const indent = (text, s, e) => lines(text, s, e, (l) => (l ? `  ${l}` : l))
export const outdent = (text, s, e) => lines(text, s, e, (l) => l.replace(/^( {1,2}|\t)/, ''))

// newline keeps the indentation of the line, and adds a step after an opening bracket.
export function newline(text, s, e) {
  const line = text.slice(text.lastIndexOf('\n', s - 1) + 1, s)
  const pad = /^[ \t]*/.exec(line)[0]
  const opens = /[([{]\s*$/.test(line)
  const closes = /^\s*[)\]}]/.test(text.slice(e).split('\n')[0])
  const put = `\n${pad}${opens ? '  ' : ''}`
  return { from: s, to: e, text: opens && closes ? `${put}\n${pad}` : put, start: s + put.length, end: s + put.length }
}

export function findAll(text, q, matchCase) {
  if (!q) return []
  const hay = matchCase ? text : text.toLowerCase()
  const need = matchCase ? q : q.toLowerCase()
  // Lower case can be longer than what was typed (İ): then only an exact search is safe.
  if (hay.length !== text.length) return findAll(text, q, true)
  const out = []
  for (let i = hay.indexOf(need); i >= 0 && out.length < 5000; i = hay.indexOf(need, i + need.length)) out.push([i, i + need.length])
  return out
}

export function replaceAll(text, found, by) {
  let out = ''
  let at = 0
  for (const [s, e] of found) { out += text.slice(at, s) + by; at = e }
  return out + text.slice(at)
}

// The grid of the text: a character's column on its line, as wide as it is drawn, and back.
const WIDE = /[\u1100-\u115f\u2e80-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe6f\uff00-\uff60\uffe0-\uffe6]|[\ud83c-\ud83e]/
const step = (c, col) => (c === '\t' ? 2 - (col % 2) : /[\udc00-\udfff]/.test(c) ? 0 : WIDE.test(c) ? 2 : 1)
export function columnOf(line, i) {
  let col = 0
  for (let k = 0; k < i && k < line.length; k += 1) col += step(line[k], col)
  return col
}
export function indexAt(line, col) {
  let c = 0
  for (let k = 0; k < line.length; k += 1) {
    c += step(line[k], c)
    if (c > col) return k
  }
  return line.length
}
export function lineOf(starts, at) {
  let lo = 0
  let hi = starts.length - 1
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1
    if (starts[mid] <= at) lo = mid
    else hi = mid - 1
  }
  return lo
}
export function lineStarts(text) {
  const out = [0]
  for (let i = text.indexOf('\n'); i >= 0; i = text.indexOf('\n', i + 1)) out.push(i + 1)
  return out
}
