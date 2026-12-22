// layout.js: where each table of the schema picture goes. A layered drawing: a referenced table is
// left of the tables that reference it, a line that crosses several columns gets room of its own in
// each, and tables without references stand together at the end. Pure, so it is tested without a
// browser (smoke/dbx-schema.jsx).

export const DETAILS = [['names', 'Names'], ['keys', 'Keys'], ['all', 'All columns']]

const HEAD = 34 // name and size
const ROW = 15
const PAD = 6
const GAP_Y = 22
const GAP_X = 78
const LANE = 8 // the height a passing line keeps free
const LAYER_MAX = 16 // tables in one column before the ones nothing references move right
const ROWS_MAX = 40
const CHAR = 6.3

const cut = (s, n) => (s.length > n ? `${s.slice(0, n - 1)}…` : s)

// shortType is a type as it fits beside a name: an enum's values and a long type name are cut.
export const shortType = (t) => cut(String(t || '').replace(/^(enum|set)\(.*\)$/i, '$1(…)').replace(/^character varying/, 'varchar').replace(/^timestamp with(out)? time zone/, (_, o) => (o ? 'timestamp' : 'timestamptz')), 18)

// tableBox is a table's rows and size at one level of detail.
export function tableBox(t, detail, fkCols) {
  const cols = t.columns || []
  const shown = detail === 'names' ? [] : detail === 'keys' ? cols.filter((c) => c.pk || fkCols.has(c.name)) : cols
  const rows = shown.slice(0, ROWS_MAX).map((c) => ({ name: cut(c.name, 26), full: c.name, type: shortType(c.type), pk: !!c.pk, fk: fkCols.has(c.name), nullable: !!c.nullable }))
  const more = shown.length - rows.length
  const widest = Math.max(cut(t.name, 34).length * 7.2 + 24, 120, ...rows.map((r) => (r.name.length + r.type.length) * CHAR + 44))
  return { rows, more, w: Math.min(330, Math.round(widest)), h: HEAD + (rows.length ? rows.length * ROW + PAD : 0) + (more > 0 ? ROW : 0) }
}

// rowY is where a line meets a table: at the column's row when it is drawn, else at the head.
const rowY = (n, col) => {
  const i = n.rows.findIndex((r) => r.full === col)
  return i < 0 ? HEAD / 2 : HEAD + i * ROW + ROW / 2
}

// neighbourhood is a table and what is within `depth` references of it, in either direction.
export function neighbourhood(id, refs, depth) {
  const keep = new Set([id])
  for (let d = 0; d < depth; d += 1) {
    const at = new Set(keep)
    for (const r of refs) {
      if (at.has(r.from)) keep.add(r.to)
      if (at.has(r.to)) keep.add(r.from)
    }
  }
  return keep
}

export function layoutSchema(tables, refs, detail = 'keys') {
  const fk = new Map(tables.map((t) => [t.id, new Set()]))
  for (const r of refs) if (fk.has(r.from)) r.columns.forEach((c) => fk.get(r.from).add(c))
  const nodes = tables.map((t) => ({ id: t.id, t, ...tableBox(t, detail, fk.get(t.id)), x: 0, y: 0 }))
  const byId = new Map(nodes.map((n) => [n.id, n]))
  const links = refs.filter((r) => byId.has(r.from) && byId.has(r.to))

  // The connected parts, each laid out alone.
  const root = new Map(nodes.map((n) => [n.id, n.id]))
  const find = (a) => { let r = a; while (root.get(r) !== r) r = root.get(r); root.set(a, r); return r }
  for (const l of links) root.set(find(l.from), find(l.to))
  const parts = new Map()
  for (const n of nodes) { const r = find(n.id); if (!parts.has(r)) parts.set(r, []); parts.get(r).push(n) }

  const edges = []
  const boxes = []
  const single = []
  for (const list of parts.values()) {
    if (list.length === 1 && !links.some((l) => l.from === list[0].id)) single.push(list[0])
    else boxes.push(layoutPart(list, links.filter((l) => find(l.from) === find(list[0].id)), byId, edges))
  }
  boxes.sort((a, b) => b.w * b.h - a.w * a.h)

  // The parts are packed in rows, about twice as wide as high, the way a screen is.
  const area = boxes.reduce((s, b) => s + (b.w + 60) * (b.h + 50), 0)
  const wide = Math.max(900, Math.sqrt(area * 2), ...boxes.map((b) => b.w))
  let x = 0; let y = 0; let rowH = 0; let w = 0
  for (const b of boxes) {
    if (x > 0 && x + b.w > wide) { x = 0; y += rowH + 50; rowH = 0 }
    b.move(x, y)
    x += b.w + 60
    rowH = Math.max(rowH, b.h)
    w = Math.max(w, x - 60)
  }
  let h = y + rowH
  let aloneY = null
  if (single.length) {
    aloneY = boxes.length ? h + 60 : 24
    single.sort((a, b) => a.id.localeCompare(b.id))
    const room = Math.max(w, wide)
    let sx = 0; let sy = aloneY; let sh = 0
    for (const n of single) {
      if (sx > 0 && sx + n.w > room) { sx = 0; sy += sh + 18; sh = 0 }
      n.x = sx; n.y = sy
      sx += n.w + 18
      sh = Math.max(sh, n.h)
      w = Math.max(w, sx - 18)
    }
    h = sy + sh
  }
  for (const e of edges) e.path = drawPath(e.points)
  return { nodes, edges, w: Math.max(1, w), h: Math.max(1, h), aloneY: single.length && boxes.length ? aloneY : null }
}

function layoutPart(list, links, byId, edges) {
  const ids = new Set(list.map((n) => n.id))
  // One line in the ordering however many references join two tables.
  const kids = new Map(list.map((n) => [n.id, new Set()]))
  for (const l of links) if (l.from !== l.to && ids.has(l.from)) kids.get(l.to).add(l.from)

  // Turn the references that close a circle round, so there is a first column.
  const state = new Map()
  const down = new Map(list.map((n) => [n.id, new Set()]))
  const start = [...list].sort((a, b) => indegree(a.id, kids) - indegree(b.id, kids) || a.id.localeCompare(b.id))
  const order = []
  for (const s of start) {
    if (state.has(s.id)) continue
    const stack = [[s.id, [...kids.get(s.id)]]]
    state.set(s.id, 1)
    while (stack.length) {
      const [id, rest] = stack[stack.length - 1]
      const k = rest.shift()
      if (k === undefined) { state.set(id, 2); order.unshift(id); stack.pop(); continue }
      if (state.get(k) === 1) { down.get(k).add(id); continue }
      down.get(id).add(k)
      if (!state.has(k)) { state.set(k, 1); stack.push([k, [...kids.get(k)]]) }
    }
  }
  const rank = new Map(list.map((n) => [n.id, 0]))
  // Turned references can make `order` wrong for a few; settle by repeating, bounded.
  for (let pass = 0; pass < 6; pass += 1) {
    let moved = false
    for (const id of order) for (const k of down.get(id)) if (rank.get(k) <= rank.get(id)) { rank.set(k, rank.get(id) + 1); moved = true }
    if (!moved) break
  }
  const up = new Map(list.map((n) => [n.id, new Set()]))
  for (const [id, ks] of down) for (const k of ks) up.get(k).add(id)
  // A table nothing is left of stands next to the first one that needs it.
  for (const id of order) if (!up.get(id).size && down.get(id).size) rank.set(id, Math.max(0, Math.min(...[...down.get(id)].map((k) => rank.get(k))) - 1))
  // A column with too many tables sends the ones nothing depends on further right.
  for (let r = 0; r < 60; r += 1) {
    const here = list.filter((n) => rank.get(n.id) === r)
    if (!here.length) break
    here.filter((n) => !down.get(n.id).size).sort((a, b) => a.id.localeCompare(b.id)).slice(0, Math.max(0, here.length - LAYER_MAX)).forEach((n) => rank.set(n.id, r + 1))
  }

  // Columns, with a lane in every column a line passes.
  const layers = []
  const put = (r, item) => { while (layers.length <= r) layers.push([]); layers[r].push(item) }
  const items = new Map()
  for (const id of order) { const it = { id, n: byId.get(id), h: byId.get(id).h, l: [], r: [], y: 0 }; items.set(id, it); put(rank.get(id), it) }
  const lanes = new Map()
  for (const id of order) {
    for (const k of down.get(id)) {
      let prev = items.get(id)
      const lane = []
      for (let r = rank.get(id) + 1; r < rank.get(k); r += 1) {
        const it = { h: LANE, l: [prev], r: [], y: 0 }
        prev.r.push(it)
        put(r, it); lane.push(it)
        prev = it
      }
      prev.r.push(items.get(k)); items.get(k).l.push(prev)
      lanes.set(`${id}\u0000${k}`, lane)
    }
  }
  orderLayers(layers)
  placeY(layers)

  const colW = layers.map((l) => Math.max(0, ...l.map((i) => (i.n ? i.n.w : 0))))
  const xs = []
  let x = 0
  // Room for the lines grows with how many leave a column.
  layers.forEach((l, i) => { xs[i] = x; x += colW[i] + GAP_X + Math.min(60, l.reduce((s, it) => s + it.r.length, 0) * 3) })
  const top = Math.min(...layers.flat().map((i) => i.y))
  layers.forEach((l, i) => l.forEach((it) => {
    it.y -= top
    it.x = xs[i]
    it.cw = colW[i]
    if (it.n) { it.n.x = xs[i]; it.n.y = it.y }
  }))
  const mine = []
  for (const l of links) {
    if (!ids.has(l.from)) continue
    const a = byId.get(l.to); const b = byId.get(l.from) // a: referenced
    const ya = rowY(a, l.refColumns[0]); const yb = rowY(b, l.columns[0])
    let points
    if (a === b) {
      const right = a.x + a.w
      points = [[right, a.y + yb], [right + 26, a.y + yb], [right + 26, a.y + (ya === yb ? 6 : ya)], [right, a.y + (ya === yb ? 6 : ya)]]
      mine.push({ ref: l, points, self: true })
      continue
    }
    const fwd = lanes.get(`${l.to}\u0000${l.from}`)
    const lane = fwd || lanes.get(`${l.from}\u0000${l.to}`) || []
    const [p, q, yp, yq] = rank.get(l.to) < rank.get(l.from) ? [a, b, ya, yb] : [b, a, yb, ya]
    points = [[p.x + p.w, p.y + yp]]
    for (const it of lane) points.push([it.x, it.y + LANE / 2], [it.x + it.cw, it.y + LANE / 2])
    points.push([q.x, q.y + yq])
    if (p === b) points.reverse() // from the referenced table to the referencing one
    mine.push({ ref: l, points })
  }
  edges.push(...mine)
  return {
    w: Math.max(...list.map((n) => n.x + n.w)) + (mine.some((e) => e.self) ? 30 : 0),
    h: Math.max(...layers.flat().map((i) => i.y + i.h)),
    move(dx, dy) {
      for (const n of list) { n.x += dx; n.y += dy }
      for (const e of mine) e.points = e.points.map(([a, b]) => [a + dx, b + dy])
    },
  }
}

function indegree(id, kids) {
  let n = 0
  for (const ks of kids.values()) if (ks.has(id)) n += 1
  return n
}

function crossings(layers) {
  let n = 0
  for (const l of layers) {
    const at = new Map()
    l.forEach((it, i) => at.set(it, i))
    const ends = []
    l.forEach((it) => it.r.forEach((o) => ends.push([at.get(it), o.at])))
    for (let i = 0; i < ends.length; i += 1) for (let j = i + 1; j < ends.length; j += 1) if ((ends[i][0] - ends[j][0]) * (ends[i][1] - ends[j][1]) < 0) n += 1
  }
  return n
}

// orderLayers sorts each column by where its neighbours are, back and forth, and keeps the order
// with the fewest crossings.
function orderLayers(layers) {
  const number = () => layers.forEach((l) => l.forEach((it, i) => { it.at = i }))
  number()
  let best = layers.map((l) => [...l]); let least = crossings(layers)
  const small = layers.flat().length < 900
  for (let s = 0; s < (small ? 16 : 4) && least > 0; s += 1) {
    const right = s % 2 === 0
    const run = right ? layers.keys() : [...layers.keys()].reverse()
    for (const i of run) {
      const near = (it) => { const o = right ? it.l : it.r; return o.length ? o.reduce((a, b) => a + b.at, 0) / o.length : it.at }
      layers[i] = layers[i].map((it) => [near(it), it]).sort((a, b) => a[0] - b[0]).map(([, it]) => it)
      layers[i].forEach((it, k) => { it.at = k })
    }
    const c = crossings(layers)
    if (c < least) { least = c; best = layers.map((l) => [...l]) }
  }
  best.forEach((l, i) => { layers[i] = l })
  number()
}

// placeY puts each item level with its neighbours as far as the order and the gaps allow: the
// positions pushed down from the top and up from the bottom are both allowed, and so is their mean.
function placeY(layers) {
  const gap = (a, b) => (a.n && b.n ? GAP_Y : GAP_Y / 2)
  for (const l of layers) { let y = 0; l.forEach((it, i) => { it.y = y; y += it.h + (l[i + 1] ? gap(it, l[i + 1]) : 0) }) }
  for (let s = 0; s < 14; s += 1) {
    const right = s % 2 === 0
    for (const i of right ? layers.keys() : [...layers.keys()].reverse()) {
      const l = layers[i]
      const want = l.map((it) => {
        const o = right ? (it.l.length ? it.l : it.r) : (it.r.length ? it.r : it.l)
        return o.length ? o.reduce((a, b) => a + b.y + b.h / 2, 0) / o.length - it.h / 2 : it.y
      })
      const a = []; const b = []
      l.forEach((it, k) => { a[k] = k ? Math.max(want[k], a[k - 1] + l[k - 1].h + gap(l[k - 1], it)) : want[k] })
      for (let k = l.length - 1; k >= 0; k -= 1) b[k] = k < l.length - 1 ? Math.min(want[k], b[k + 1] - l[k].h - gap(l[k], l[k + 1])) : want[k]
      l.forEach((it, k) => { it.y = (a[k] + b[k]) / 2 })
    }
  }
}

const r1 = (n) => Math.round(n * 10) / 10

function drawPath(p) {
  let d = `M${r1(p[0][0])} ${r1(p[0][1])}`
  for (let i = 1; i < p.length; i += 1) {
    const [x0, y0] = p[i - 1]; const [x1, y1] = p[i]
    if (Math.abs(y0 - y1) < 0.6 || Math.abs(x0 - x1) < 0.6) { d += `L${r1(x1)} ${r1(y1)}`; continue }
    const m = (x0 + x1) / 2
    d += `C${r1(m)} ${r1(y0)} ${r1(m)} ${r1(y1)} ${r1(x1)} ${r1(y1)}`
  }
  return d
}

// ------------------------------------------------------------------ as text

const word = (s) => String(s || '').replace(/[^\w]+/g, '_').replace(/^_+|_+$/g, '') || 'x'

// mermaid is the picture as a Mermaid erDiagram, which GitHub, GitLab and most wikis draw.
export function mermaid(tables, refs, detail = 'keys') {
  const fk = new Map(tables.map((t) => [t.id, new Set()]))
  for (const r of refs) if (fk.has(r.from)) r.columns.forEach((c) => fk.get(r.from).add(c))
  const name = (id) => `"${id.replace(/"/g, "'")}"`
  const out = ['erDiagram']
  for (const t of tables) {
    const cols = detail === 'names' ? [] : (t.columns || []).filter((c) => detail === 'all' || c.pk || fk.get(t.id).has(c.name))
    if (!cols.length) { out.push(`  ${name(t.id)}`); continue }
    out.push(`  ${name(t.id)} {`)
    for (const c of cols) {
      const type = shortType(c.type)
      const col = word(c.name)
      const keys = [c.pk && 'PK', fk.get(t.id).has(c.name) && 'FK'].filter(Boolean).join(', ')
      out.push(`    ${word(type)} ${/^\d/.test(col) ? `c${col}` : col}${keys ? ` ${keys}` : ''}${col === c.name ? '' : ` "${c.name.replace(/"/g, "'")}"`}`)
    }
    out.push('  }')
  }
  const col = new Map(tables.map((t) => [t.id, new Map((t.columns || []).map((c) => [c.name, c]))]))
  for (const r of refs) {
    if (!fk.has(r.from) || !fk.has(r.to)) continue
    const optional = r.columns.some((c) => col.get(r.from).get(c)?.nullable)
    out.push(`  ${name(r.to)} ${optional ? '|o' : '||'}${r.guess ? '..' : '--'}${r.one ? 'o|' : 'o{'} ${name(r.from)} : "${r.columns.join(', ').replace(/"/g, "'")}${r.guess ? ' (guess)' : ''}"`)
  }
  return `${out.join('\n')}\n`
}
