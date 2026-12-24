// opsCompare.js: what Compare and the strip of captures work out of the server's answers (app/opscompare.go,
// app/opsseen.go). Pure functions.

// compareChips are the kinds of difference there are, with how many: [['', 'All', 12], ['Pod', 'Pod', 3], …].
export function compareChips(rows = []) {
  const n = new Map()
  for (const r of rows) n.set(r.cat, (n.get(r.cat) || 0) + 1)
  return [['', 'All', rows.length], ...[...n].map(([c, k]) => [c, c, k])]
}

// shownRows is the table under a chip, a word and "only settings".
export function shownRows(rows = [], { cat = '', find = '' } = {}) {
  const w = find.trim().toLowerCase()
  return rows.filter((r) => (!cat || r.cat === cat) && (!w || [r.obj.kind, r.obj.name, r.field, r.in, r.a, r.b].some((x) => String(x || '').toLowerCase().includes(w))))
}

// valueText is a side of a row: "none" for what is not there.
export const valueText = (v) => (v === '' || v === undefined || v === null ? 'none' : v)

// sidesOf orders the picker's two sides: the earlier capture is always before, unless it is swapped.
export function sidesOf(a, b, swapped) {
  const [x, y] = (a?.at || 0) <= (b?.at || 0) ? [a, b] : [b, a]
  return swapped ? [y, x] : [x, y]
}

// severityTone maps a problem to its dot.
export const severityTone = (s) => ({ critical: 'bad', warning: 'warn' }[s] || 'none')

const cell = (s) => String(valueText(s)).replace(/\|/g, '\\|').replace(/\s*\n\s*/g, ' ')

// compareText is the comparison as Markdown, for a case. zone writes the server's times in the page's zone.
export function compareText(r, zone = (t) => t, name = (s) => s.name) {
  const out = ['## What changed between two captures', '', `- Before: ${name(r.a)}`, `- After: ${name(r.b)}`, `- ${r.line}`, '', zone(r.plain), '']
  for (const [title, l] of [['New', r.new], ['Still there', r.still], ['Gone', r.gone]]) {
    if (!l.length) continue
    out.push(`**${title}**`, '', ...l.map((p) => `- ${p.title} (${p.severity}). ${zone(p.detail)}`), '')
  }
  if (r.rows.length) {
    out.push('| Kind | Object | Field | Before | After |', '| --- | --- | --- | --- | --- |')
    for (const x of r.rows.slice(0, 60)) out.push(`| ${x.cat} | ${cell(`${x.obj.kind} ${x.obj.name}`)} | ${cell(x.field)}${x.first ? ' (first)' : ''} | ${cell(x.a)} | ${cell(x.b)} |`)
    const more = r.rows.length - 60 + (r.left || 0)
    if (more > 0) out.push('', `and ${more} more differences.`)
    if (r.firstSay) out.push('', zone(r.firstSay).replace(/^The highlighted rows? (is|are) /, (_, v) => (v === 'is' ? 'The row marked "first" is ' : 'The rows marked "first" are ')))
  }
  return `${out.join('\n').trim()}\n`
}
