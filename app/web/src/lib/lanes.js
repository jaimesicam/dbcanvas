// lanes.js — the stack canvas arranged by role. Nodes stand in vertical lanes ordered by
// dependency, left to right, so most connections run one way across the canvas:
//
//   Access & Infra · Identity & Secrets · Apps & Clients · Proxies & HA · Data · Storage & Backup · Observability
//
// A cluster is one unit of its lane, its members stacked inside it. A unit the user dragged is
// pinned, which fixes only its order in its own lane (it drops into the slot nearest where it was
// let go); no unit ever has a place of its own on the canvas, so a lane never stretches across
// another. Everything here is pure —
// positions in, positions out — so the editor can run it whenever a card's size changes (Live
// makes cards taller) and the tests can check it without a browser.

export const LANES = [
  { id: 'access', label: 'Access & Infra', color: '#64748B' },
  { id: 'identity', label: 'Identity & Secrets', color: '#B83280' },
  { id: 'apps', label: 'Apps & Clients', color: '#DB2777' },
  { id: 'proxies', label: 'Proxies & HA', color: '#7A5AF8' },
  { id: 'data', label: 'Data', color: '#1E7FA8' },
  { id: 'storage', label: 'Storage & Backup', color: '#0E9FB0' },
  { id: 'observability', label: 'Observability', color: '#D97706' },
]
const LANE_OF = {
  intranet: 'access', vnc: 'access', linuxclient: 'access', repository: 'access',
  keycloak: 'identity', sambaad: 'identity', openbao: 'identity',
  stocksim: 'apps', perfsim: 'apps', pagerpanic: 'apps', clustercadet: 'apps', mclusteradmin: 'apps',
  proxysql: 'proxies', haproxy: 'proxies', pgbouncer: 'proxies', orchestrator: 'proxies',
  seaweedfs: 'storage', ceph: 'storage',
  pmm: 'observability', pmm2: 'observability',
}
// laneOf is a node or cluster type's lane; every database, cluster and Kubernetes type is Data.
export const laneOf = (type) => LANE_OF[type] || 'data'
export const laneIndex = (id) => LANES.findIndex((l) => l.id === id)

export const LANE_TOP = 56 // room for the lane's label above its first unit
export const LANE_GAP = 96 // between lanes: the channel connections run down
const UNIT_GAP = 44 // between units in a lane: room for the chips under a card
const COL_GAP = 40 // between the sub-columns of a wrapped lane
export const PER_COLUMN = 4 // a lane with more units than this wraps into another column
// A lane taller than this wraps too: about what a browser window shows of the canvas at 100%.
// Two clusters with their Live strips, one under the other, are taller than any window, and a
// stack fitted to that height is drawn too small to read; side by side they fit at full size.
export const LANE_MAX_H = 640

// laneColumns splits a lane's units, in order, into its sub-columns: a new one after PER_COLUMN
// units, or when the next unit would take the column past LANE_MAX_H.
export function laneColumns(units) {
  const cols = []
  let col = []
  let h = 0
  for (const u of units) {
    const next = h + (col.length ? UNIT_GAP : 0) + u.h
    if (col.length && (col.length >= PER_COLUMN || next > LANE_MAX_H)) { cols.push(col); col = []; h = 0 }
    h += (col.length ? UNIT_GAP : 0) + u.h
    col.push(u)
  }
  if (col.length) cols.push(col)
  return cols
}

// layoutLanes places units: [{ key, lane, type, w, h, x, y, pinned }]. It returns { pos: key → { x, y },
// lanes: [{ id, label, color, x, w, top, bottom }] } — the lanes in use, left to right, with their
// extent (what the canvas draws behind them and routes connections round).
//
// A lane's units stand by type, then in the order they are listed (see laneOrder) — except that
// a unit linked to units of another lane (links:
// [[key, key]], the drawn connections) stands level with them: the Data lane keeps its order, and
// each lane out from it, either side, is ordered by where its links land in the lane before it, so
// the lines between two lanes do not cross. A pinned unit (one the user dragged) keeps the order
// it was dropped in instead.
export function layoutLanes(units, { x0 = 0, y0 = 0, links = [] } = {}) {
  const pos = {}
  const order = laneOrder(units, links)
  const lanes = []
  let x = x0
  for (const lane of LANES) {
    const mine = units.filter((u) => u.lane === lane.id)
    if (!mine.length) continue
    const free = order.get(lane.id)
    const cols = laneColumns(free)
    let cx = x
    let bottom = y0 + LANE_TOP
    for (const col of cols) {
      const w = Math.max(...col.map((u) => u.w))
      let y = y0 + LANE_TOP
      for (const u of col) {
        pos[u.key] = { x: cx, y }
        bottom = Math.max(bottom, y + u.h)
        y += u.h + UNIT_GAP
      }
      cx += w + COL_GAP
    }
    const colsW = cols.length ? cx - COL_GAP - x : 0
    lanes.push({ ...lane, x, w: Math.max(colsW, 120), top: y0, bottom })
    x += colsW + LANE_GAP
  }
  return { pos, lanes }
}

// TYPE_RANK orders the types within a lane: the order LANE_OF lists them (Intranet before VNC,
// PMM before PMM 2). Every Data type ranks the same, so there the stack's own order decides.
const TYPE_RANK = new Map(Object.keys(LANE_OF).map((t, i) => [t, i + 1]))
const typeRank = (t) => TYPE_RANK.get(t) || 0

// laneOrder is each lane's units in the order they stand, top to bottom (see layoutLanes). The
// order does not depend on where the cards are now: by type, then the order the units are listed
// in (the order they were added), then by links — so a fresh stack and a tidied one come out the
// same. A pinned unit (dragged by hand) goes in where it was dropped, among the others.
function laneOrder(units, links) {
  const byPlace = (a, b) => (a.y - b.y) || (a.x - b.x) || String(a.key).localeCompare(String(b.key))
  const idx = new Map(units.map((u, i) => [u.key, i]))
  const canon = (a, b) => (typeRank(a.type) - typeRank(b.type)) || (idx.get(a.key) - idx.get(b.key))
  const out = new Map()
  for (const lane of LANES) {
    const mine = units.filter((u) => u.lane === lane.id)
    const list = mine.filter((u) => !u.pinned).sort(canon)
    for (const p of mine.filter((u) => u.pinned).sort(byPlace)) {
      const at = list.findIndex((u) => u.y > p.y)
      list.splice(at < 0 ? list.length : at, 0, p)
    }
    out.set(lane.id, list)
  }
  const near = new Map()
  for (const [a, b] of links) {
    if (a === b) continue
    if (!near.has(a)) near.set(a, [])
    if (!near.has(b)) near.set(b, [])
    near.get(a).push(b)
    near.get(b).push(a)
  }
  const used = LANES.map((l) => l.id).filter((id) => out.get(id).length)
  // A stack with nothing on it yet has no lane to start from.
  if (!used.length) return out
  const anchor = used.includes('data') ? used.indexOf('data') : 0
  // Where a unit stands in its lane, 0 (top) to 1 (bottom), once its lane is ordered.
  const rank = new Map()
  const rankLane = (id) => {
    const list = out.get(id)
    list.forEach((u, i) => rank.set(u.key, list.length > 1 ? i / (list.length - 1) : 0.5))
  }
  rankLane(used[anchor])
  const sortBy = (id, prev) => {
    const list = out.get(id)
    const own = new Map(list.map((u, i) => [u.key, list.length > 1 ? i / (list.length - 1) : 0.5]))
    const keyOf = (u) => {
      if (u.pinned) return own.get(u.key) // dropped there by hand: its order stands
      const there = (near.get(u.key) || []).filter((k) => rank.has(k) && units.find((v) => v.key === k)?.lane === prev)
      return there.length ? there.reduce((s, k) => s + rank.get(k), 0) / there.length : own.get(u.key)
    }
    const keyed = list.map((u) => ({ u, k: keyOf(u), o: own.get(u.key) }))
    keyed.sort((a, b) => (a.k - b.k) || (a.o - b.o))
    out.set(id, keyed.map((x) => x.u))
    rankLane(id)
  }
  for (let i = anchor + 1; i < used.length; i++) sortBy(used[i], used[i - 1])
  for (let i = anchor - 1; i >= 0; i--) sortBy(used[i], used[i + 1])
  return out
}

// laneAt is the lane whose band holds x, or the nearest one.
export function laneAt(lanes, x) {
  let best = null
  let bd = Infinity
  for (const l of lanes) {
    const d = x < l.x ? l.x - x : x > l.x + l.w ? x - (l.x + l.w) : 0
    if (d < bd) { bd = d; best = l }
  }
  return best
}

// routeEdge is an orthogonal path between two units' rectangles that never runs under a card:
// out of the side facing the other, down the channel between lanes, and in. A connection that
// would cross a lane in between goes over the lanes instead, through the channel above them
// (slot spreads several such connections apart). Returns the points; roundedPath draws them.
// (Two units of one lane that face each other can be joined straight instead: straightBetween.)
export function routeEdge(a, b, lanes, slot = 0) {
  const la = laneAt(lanes, a.x + a.w / 2)
  const lb = laneAt(lanes, b.x + b.w / 2)
  const ia = lanes.indexOf(la)
  const ib = lanes.indexOf(lb)
  const ay = a.y + a.h / 2
  const by = b.y + b.h / 2
  // Over the lanes means above their bands and name pills, not through them.
  const top = Math.min(...lanes.map((l) => l.top)) - 14 - slot * 10
  if (ia === ib || ia < 0 || ib < 0) {
    // Same lane: out of the right side, down the channel beside the lane, back in.
    const cx = (la ? la.x + la.w : Math.max(a.x + a.w, b.x + b.w)) + 24 + slot * 8
    return [{ x: a.x + a.w, y: ay }, { x: cx, y: ay }, { x: cx, y: by }, { x: b.x + b.w, y: by }]
  }
  const right = ia < ib
  const from = right ? { x: a.x + a.w, y: ay } : { x: a.x, y: ay }
  const to = right ? { x: b.x, y: by } : { x: b.x + b.w, y: by }
  // The channel just past the source's lane, and just before the target's.
  const gapOut = right ? la.x + la.w + LANE_GAP / 2 + slot * 6 : la.x - LANE_GAP / 2 - slot * 6
  const gapIn = right ? lb.x - LANE_GAP / 2 - slot * 6 : lb.x + lb.w + LANE_GAP / 2 + slot * 6
  if (Math.abs(ia - ib) === 1) {
    const cx = (gapOut + gapIn) / 2
    return [from, { x: cx, y: ay }, { x: cx, y: by }, to]
  }
  return [from, { x: gapOut, y: ay }, { x: gapOut, y: top }, { x: gapIn, y: top }, { x: gapIn, y: by }, to]
}

// straightBetween is a straight segment from a to b across the gap between them, when they overlap
// enough on the other axis and nothing in obstacles (the other units, not a or b) is in the way;
// else null.
export function straightBetween(a, b, obstacles = []) {
  const clear = (seg) => !obstacles.some((o) => seg.x0 < o.x + o.w && seg.x1 > o.x && seg.y0 < o.y + o.h && seg.y1 > o.y)
  const ox0 = Math.max(a.x, b.x), ox1 = Math.min(a.x + a.w, b.x + b.w)
  if (ox1 - ox0 >= 40) {
    const x = (ox0 + ox1) / 2
    const [up, down] = a.y < b.y ? [a, b] : [b, a]
    const y0 = up.y + up.h, y1 = down.y
    if (y1 - y0 >= 24 && clear({ x0: x - 1, x1: x + 1, y0, y1 })) {
      return a === up ? [{ x, y: y0 }, { x, y: y1 }] : [{ x, y: a.y }, { x, y: b.y + b.h }]
    }
  }
  const oy0 = Math.max(a.y, b.y), oy1 = Math.min(a.y + a.h, b.y + b.h)
  if (oy1 - oy0 >= 24) {
    const y = (oy0 + oy1) / 2
    const [l, r] = a.x < b.x ? [a, b] : [b, a]
    const x0 = l.x + l.w, x1 = r.x
    if (x1 - x0 >= 24 && clear({ x0, x1, y0: y - 1, y1: y + 1 })) {
      return a === l ? [{ x: x0, y }, { x: x1, y }] : [{ x: a.x, y }, { x: b.x + b.w, y }]
    }
  }
  return null
}

// roundedPath draws points as an SVG path with rounded corners.
export function roundedPath(pts, r = 10) {
  if (pts.length < 2) return ''
  let d = `M${pts[0].x} ${pts[0].y}`
  for (let i = 1; i < pts.length - 1; i++) {
    const p = pts[i], prev = pts[i - 1], next = pts[i + 1]
    const inLen = Math.hypot(p.x - prev.x, p.y - prev.y)
    const outLen = Math.hypot(next.x - p.x, next.y - p.y)
    const k = Math.min(r, inLen / 2, outLen / 2)
    if (!k) { d += ` L${p.x} ${p.y}`; continue }
    const a = { x: p.x - ((p.x - prev.x) / inLen) * k, y: p.y - ((p.y - prev.y) / inLen) * k }
    const b = { x: p.x + ((next.x - p.x) / outLen) * k, y: p.y + ((next.y - p.y) / outLen) * k }
    d += ` L${a.x} ${a.y} Q${p.x} ${p.y} ${b.x} ${b.y}`
  }
  const last = pts[pts.length - 1]
  return `${d} L${last.x} ${last.y}`
}

// labelPoint is where a connection's label pill goes: the middle of its longest segment.
export function labelPoint(pts) {
  let best = null
  let bl = -1
  for (let i = 1; i < pts.length; i++) {
    const l = Math.hypot(pts[i].x - pts[i - 1].x, pts[i].y - pts[i - 1].y)
    if (l > bl) { bl = l; best = { x: (pts[i].x + pts[i - 1].x) / 2, y: (pts[i].y + pts[i - 1].y) / 2 } }
  }
  return best
}

// edgeState is a connection's deploy state, from its two ends' deployment records: 'design' on a
// stack that was never deployed, 'failed' when either end failed, 'ready' when both run and
// neither is still being configured, 'configuring' while one is, else 'waiting'.
export function edgeState(da, db, deployed) {
  if (!deployed) return 'design'
  if (da?.state === 'error' || db?.state === 'error') return 'failed'
  // A running node is configuring only while marked so; one still provisioning, while its phase says it.
  const conf = (d) => !!d?.progress?.configuring || (d?.state === 'provisioning' && /configur/i.test(d?.progress?.phase || ''))
  if (conf(da) || conf(db)) return 'configuring'
  if (da?.state === 'running' && db?.state === 'running') return 'ready'
  return 'waiting'
}

// ------------------------------------------------------------ routing round the cards

// The router (routeConnections) draws every connection as an orthogonal line that never passes
// through a card it does not join. Lanes that wrap into several columns, and a lane skipped on
// the way, used to send a line straight through whatever stood in between; this one finds its
// way through the gaps instead:
//
//   - The free space is a sparse grid: lines CLEAR away from every unit's sides (a unit is a
//     free node, or a cluster with whatever hangs under it), the channel above the lanes, the
//     one below, and the points where connections leave and arrive.
//   - Each connection is the cheapest path on it, every bend costing BEND (so a line takes a
//     few long runs rather than a staircase), from a side of one end to a side of the other. A
//     cluster member leaves from its left or right side, out through its cluster's side; a free
//     node or a cluster may use any side, the one facing the other end costing least.
//   - Lines of different ends that run along the same stretch are then set apart (TRACK apart),
//     so they do not lie on top of each other; lines from one end to several (a client and its
//     databases) keep a shared trunk.
//   - A label goes on the longest stretch where its pill touches no card and no other label.
//
// Pure, like the rest of this file: rectangles in, points out.

const CLEAR = 14 // how far a line keeps from a card
const BEND = 36 // what a bend costs, in pixels of length
const TRACK = 6 // between two lines set apart on one stretch
const MAX_TRACKS = 5 // so the outermost stays CLEAR - 2 * TRACK from a card

// laneLabelRects is where each lane's name pill stands (StackDesigner draws it 12px into the
// lane's box, which starts LANE_BOX_PAD left of the lane): lines go round it too.
export function laneLabelRects(lanes, pad = 12) {
  return lanes.map((l) => ({ x: l.x - pad + 12, y: l.top + 12, w: Math.min(l.w + pad, l.label.length * 6.6 + 36), h: 20 }))
}

// endSides is where a connection may leave an end: its sides, each with the point on the end
// and the point CLEAR outside its unit. end: { rect, unit } — the card (a member's own card, or
// the node or cluster) and the unit it stands in (the cluster with its tables, or the same).
function endSides(end) {
  const r = end.rect, u = end.unit || end.rect
  const member = r.x > u.x + 0.5 || r.x + r.w < u.x + u.w - 0.5 || r.y > u.y + 0.5
  const cy = r.y + r.h / 2, cx = r.x + r.w / 2
  const sides = [
    { side: 'l', at: { x: r.x, y: cy }, out: { x: u.x - CLEAR, y: cy }, axis: 'h' },
    { side: 'r', at: { x: r.x + r.w, y: cy }, out: { x: u.x + u.w + CLEAR, y: cy }, axis: 'h' },
  ]
  if (!member) {
    sides.push({ side: 't', at: { x: cx, y: u.y }, out: { x: cx, y: u.y - CLEAR }, axis: 'v' })
    // A cluster with tables under it: the line leaves from under the tables.
    sides.push({ side: 'b', at: { x: cx, y: u.y + u.h }, out: { x: cx, y: u.y + u.h + CLEAR }, axis: 'v' })
  }
  return sides
}

// sidePenalty: the side facing the other end is free, one across costs a little, the far side more.
function sidePenalty(side, from, to) {
  const dx = to.x - from.x, dy = to.y - from.y
  const facing = Math.abs(dx) >= Math.abs(dy) ? (dx >= 0 ? 'r' : 'l') : (dy >= 0 ? 'b' : 't')
  if (side === facing) return 0
  const opposite = { l: 'r', r: 'l', t: 'b', b: 't' }[facing]
  return side === opposite ? 4 * BEND : BEND
}

// MinHeap of [cost, id].
class Heap {
  constructor() { this.a = [] }
  get size() { return this.a.length }
  push(c, id) {
    const a = this.a
    a.push([c, id])
    let i = a.length - 1
    while (i > 0) {
      const p = (i - 1) >> 1
      if (a[p][0] <= a[i][0]) break
      ;[a[p], a[i]] = [a[i], a[p]]
      i = p
    }
  }
  pop() {
    const a = this.a
    const top = a[0]
    const last = a.pop()
    if (a.length) {
      a[0] = last
      let i = 0
      for (;;) {
        const l = 2 * i + 1, r = l + 1
        let m = i
        if (l < a.length && a[l][0] < a[m][0]) m = l
        if (r < a.length && a[r][0] < a[m][0]) m = r
        if (m === i) break
        ;[a[m], a[i]] = [a[i], a[m]]
        i = m
      }
    }
    return top
  }
}

// buildGrid is the free space: the x and y lines, and which steps between neighbouring points
// are open (a step is closed when it runs into a card, kept CLEAR - 1 round).
function buildGrid(obstacles, extraX, extraY, top, bottom) {
  const xs = new Set(extraX.map(Math.round)), ys = new Set(extraY.map(Math.round))
  for (const o of obstacles) {
    xs.add(Math.round(o.x - CLEAR)); xs.add(Math.round(o.x + o.w + CLEAR))
    ys.add(Math.round(o.y - CLEAR)); ys.add(Math.round(o.y + o.h + CLEAR))
  }
  ys.add(Math.round(top)); ys.add(Math.round(bottom))
  const X = [...xs].sort((a, b) => a - b), Y = [...ys].sort((a, b) => a - b)
  // A gap wider than two clearances gets a line down its middle too, so a line through a
  // channel runs in it, not hugging one side.
  const mids = (V, horiz) => {
    const out = []
    for (let i = 1; i < V.length; i++) {
      const a = V[i - 1], b = V[i]
      if (b - a < 3 * CLEAR) continue
      const m = Math.round((a + b) / 2)
      // Only where the middle is free of every card along some of its length.
      out.push(m)
    }
    return out
  }
  const X2 = [...new Set([...X, ...mids(X)])].sort((a, b) => a - b)
  const Y2 = [...new Set([...Y, ...mids(Y)])].sort((a, b) => a - b)
  const c = CLEAR - 1
  const nx = X2.length, ny = Y2.length
  const free = new Uint8Array(nx * ny).fill(1)
  const hOpen = new Uint8Array(nx * ny).fill(1), vOpen = new Uint8Array(nx * ny).fill(1)
  // Each card, kept CLEAR - 1 round, closes the points inside it and the steps that enter it:
  // found by binary search on the sorted lines, so the cost is the cards' area on the grid, not
  // every point against every card.
  const lower = (V, v) => { let lo = 0, hi = V.length; while (lo < hi) { const m = (lo + hi) >> 1; if (V[m] <= v) lo = m + 1; else hi = m } return lo } // first index with V > v
  const upper = (V, v) => { let lo = 0, hi = V.length; while (lo < hi) { const m = (lo + hi) >> 1; if (V[m] < v) lo = m + 1; else hi = m } return lo } // first index with V >= v
  for (const o of obstacles) {
    const x0 = o.x - c, x1 = o.x + o.w + c, y0 = o.y - c, y1 = o.y + o.h + c
    const i0 = lower(X2, x0), i1 = upper(X2, x1) // grid x strictly inside: i0 .. i1-1
    const j0 = lower(Y2, y0), j1 = upper(Y2, y1)
    for (let j = j0; j < j1; j++) {
      for (let i = i0; i < i1; i++) free[j * nx + i] = 0
      // A horizontal step that crosses the card's x span on this row, from either side.
      for (let i = Math.max(0, i0 - 1); i < Math.min(nx - 1, i1); i++) hOpen[j * nx + i] = 0
    }
    for (let i = i0; i < i1; i++) {
      for (let j = Math.max(0, j0 - 1); j < Math.min(ny - 1, j1); j++) vOpen[j * nx + i] = 0
    }
  }
  // A step is open only between two free points.
  for (let j = 0; j < ny; j++) for (let i = 0; i < nx; i++) {
    const k = j * nx + i
    if (i + 1 >= nx || !free[k] || !free[k + 1]) hOpen[k] = 0
    if (j + 1 >= ny || !free[k] || !free[k + nx]) vOpen[k] = 0
  }
  return { X: X2, Y: Y2, nx, ny, free, hOpen, vOpen }
}

// findPath is the cheapest path on the grid from any start to any goal (both grid points with
// the axis the line arrives or leaves along), or null. work holds the arrays one routing pass
// shares between its paths (a stamp says which entries this search wrote).
function findPath(g, starts, goals, work) {
  const { X, Y, nx, hOpen, vOpen } = g
  const { dist, prev, seen } = work
  const stamp = ++work.stamp
  const goalCost = new Map(goals.map((gl) => [gl.k * 2 + gl.ax, gl.cost]))
  const gx = goals.map((gl) => X[gl.k % nx]), gy = goals.map((gl) => Y[(gl.k / nx) | 0])
  const h = (k) => {
    const x = X[k % nx], y = Y[(k / nx) | 0]
    let best = Infinity
    for (let q = 0; q < gx.length; q++) { const v = Math.abs(gx[q] - x) + Math.abs(gy[q] - y); if (v < best) best = v }
    return best
  }
  const heap = new Heap()
  const relax = (id2, c, from, k2) => {
    if (seen[id2] !== stamp || c < dist[id2]) { seen[id2] = stamp; dist[id2] = c; prev[id2] = from; heap.push(c + h(k2), id2) }
  }
  for (const s of starts) relax(s.k * 2 + s.ax, s.cost, -1, s.k)
  let best = Infinity, bestId = -1
  while (heap.size) {
    const [f, id] = heap.pop()
    if (f >= best) break
    const d = dist[id]
    const k = id >> 1, ax = id & 1
    if (f - h(k) > d + 1e-6) continue // a stale entry
    const gc = goalCost.get(id)
    if (gc !== undefined && d + gc < best) { best = d + gc; bestId = id }
    const i = k % nx
    if (i + 1 < nx && hOpen[k]) relax((k + 1) * 2, d + X[i + 1] - X[i] + (ax ? BEND : 0), id, k + 1)
    if (i > 0 && hOpen[k - 1]) relax((k - 1) * 2, d + X[i] - X[i - 1] + (ax ? BEND : 0), id, k - 1)
    const j = (k / nx) | 0
    if (vOpen[k] && j + 1 < Y.length) relax((k + nx) * 2 + 1, d + Y[j + 1] - Y[j] + (ax ? 0 : BEND), id, k + nx)
    if (j > 0 && vOpen[k - nx]) relax((k - nx) * 2 + 1, d + Y[j] - Y[j - 1] + (ax ? 0 : BEND), id, k - nx)
  }
  if (bestId < 0) return null
  const pts = []
  for (let id = bestId; id >= 0; id = prev[id]) {
    const k = id >> 1
    pts.push({ x: X[k % nx], y: Y[(k / nx) | 0] })
  }
  return pts.reverse()
}

// simplify drops repeated and collinear points.
function simplify(pts) {
  const out = []
  for (const p of pts) {
    const last = out[out.length - 1]
    if (last && last.x === p.x && last.y === p.y) continue
    if (out.length >= 2) {
      const a = out[out.length - 2]
      if ((a.x === last.x && last.x === p.x) || (a.y === last.y && last.y === p.y)) { out[out.length - 1] = p; continue }
    }
    out.push(p)
  }
  return out
}

// segmentCrosses: an orthogonal segment against a rectangle, its own ends left out.
export function segmentCrosses(a, b, r, pad = 1) {
  const x1 = Math.min(a.x, b.x), x2 = Math.max(a.x, b.x), y1 = Math.min(a.y, b.y), y2 = Math.max(a.y, b.y)
  return x1 < r.x + r.w - pad && x2 > r.x + pad && y1 < r.y + r.h - pad && y2 > r.y + pad
}

// routeConnections routes every connection: conns [{ id, a: { rect, unit, key }, b: {…} }] — each
// end's card, the unit it stands in, and that unit's key; obstacles [{ key, x, y, w, h }] — every
// unit (and anything else a line must not cross: the lanes' name pills, with no key). Returns
// Map id → points, each line in the order its connection was given.
export function routeConnections(conns, obstacles, { top, bottom } = {}) {
  const out = new Map()
  if (!conns.length) return out
  const tops = obstacles.map((o) => o.y), bottoms = obstacles.map((o) => o.y + o.h)
  const above = top ?? Math.min(...tops) - 3 * CLEAR
  const below = bottom ?? Math.max(...bottoms) + 3 * CLEAR
  const ends = conns.map((c) => ({ c, sa: endSides(c.a), sb: endSides(c.b) }))
  const extraX = [], extraY = []
  for (const e of ends) for (const s of [...e.sa, ...e.sb]) { extraX.push(s.out.x); extraY.push(s.out.y) }
  const g = buildGrid(obstacles, extraX, extraY, above, below)
  const at = (p) => {
    const i = g.X.indexOf(Math.round(p.x)), j = g.Y.indexOf(Math.round(p.y))
    return i < 0 || j < 0 ? -1 : j * g.nx + i
  }
  const center = (r) => ({ x: r.x + r.w / 2, y: r.y + r.h / 2 })
  const size = g.nx * g.ny * 2
  const work = { dist: new Float64Array(size), prev: new Int32Array(size), seen: new Uint32Array(size), stamp: 0 }
  const routed = []
  for (const { c, sa, sb } of ends) {
    const ca = center(c.a.rect), cb = center(c.b.rect)
    const starts = [], goals = []
    for (const s of sa) {
      const k = at(s.out)
      if (k >= 0 && g.free[k]) starts.push({ k, ax: s.axis === 'h' ? 0 : 1, cost: sidePenalty(s.side, ca, cb), s })
    }
    for (const s of sb) {
      const k = at(s.out)
      if (k >= 0 && g.free[k]) goals.push({ k, ax: s.axis === 'h' ? 0 : 1, cost: sidePenalty(s.side, cb, ca), s })
    }
    // Arriving along the other axis costs a bend, so a goal is offered both ways.
    const goalsBoth = goals.flatMap((gl) => [gl, { ...gl, ax: 1 - gl.ax, cost: gl.cost + BEND }])
    const startsBoth = starts.flatMap((st) => [st, { ...st, ax: 1 - st.ax, cost: st.cost + BEND }])
    const path = starts.length && goals.length ? findPath(g, startsBoth, goalsBoth, work) : null
    if (!path) { routed.push({ c, pts: null }); continue }
    const first = path[0], last = path[path.length - 1]
    const s0 = starts.find((st) => st.s.out.x === first.x && st.s.out.y === first.y)?.s || sa[0]
    const s1 = goals.find((gl) => gl.s.out.x === last.x && gl.s.out.y === last.y)?.s || sb[0]
    routed.push({ c, pts: simplify([s0.at, ...path, s1.at]) })
  }
  spreadTracks(routed)
  for (const r of routed) out.set(r.c.id, r.pts)
  return out
}

// spreadTracks sets apart lines that run along the same stretch: on each grid line, segments of
// different connections that overlap take tracks TRACK apart, centred on it — except lines that
// share an end, which may share the stretch (a trunk). A line's first and last segments, into
// its cards, stay where they are.
function spreadTracks(routed) {
  const runs = new Map() // "h:y" or "v:x" → [{ r, i, lo, hi }]
  for (const r of routed) {
    if (!r.pts) continue
    for (let i = 1; i + 2 < r.pts.length; i++) {
      const a = r.pts[i], b = r.pts[i + 1]
      const key = a.y === b.y ? `h:${a.y}` : `v:${a.x}`
      const [lo, hi] = a.y === b.y ? [Math.min(a.x, b.x), Math.max(a.x, b.x)] : [Math.min(a.y, b.y), Math.max(a.y, b.y)]
      if (!runs.has(key)) runs.set(key, [])
      runs.get(key).push({ r, i, lo, hi })
    }
  }
  const shares = (p, q) => p.r.c.a.key === q.r.c.a.key || p.r.c.b.key === q.r.c.b.key
  for (const [key, segs] of runs) {
    if (segs.length < 2) continue
    segs.sort((p, q) => p.lo - q.lo || p.hi - q.hi)
    // Each segment takes the lowest track no overlapping segment of another end holds.
    const track = new Map()
    for (const s of segs) {
      const busy = new Set()
      for (const [o, t] of track) if (o.lo < s.hi && s.lo < o.hi && !shares(o, s)) busy.add(t)
      const same = [...track].find(([o]) => shares(o, s) && o.lo < s.hi && s.lo < o.hi)
      let t = same ? same[1] : 0
      while (busy.has(t) && t < MAX_TRACKS) t++
      track.set(s, Math.min(t, MAX_TRACKS - 1))
    }
    const n = Math.max(...track.values()) + 1
    if (n < 2) continue
    for (const [s, t] of track) {
      const off = (t - (n - 1) / 2) * TRACK
      const a = s.r.pts[s.i], b = s.r.pts[s.i + 1]
      if (key[0] === 'h') { a.y += off; b.y += off } else { a.x += off; b.x += off }
    }
  }
}

// labelSpot is where a label pill of width w goes on a line: the middle of the longest segment
// where the pill touches no obstacle and no label already placed (taken), else the longest
// segment's middle. A pill is 18 high.
export function labelSpot(pts, w, obstacles, taken = []) {
  const pill = (p) => ({ x: p.x - w / 2, y: p.y - 9, w, h: 18 })
  const hit = (a, b) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h
  const cands = []
  for (let i = 1; i < pts.length; i++) {
    const a = pts[i - 1], b = pts[i]
    const len = Math.hypot(b.x - a.x, b.y - a.y)
    const horiz = a.y === b.y
    // A pill fits along a horizontal run as long as it, across a vertical one anywhere.
    if (horiz && len < w + 16) continue
    cands.push({ len, p: { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 } })
  }
  cands.sort((p, q) => q.len - p.len)
  for (const c of cands) {
    const r = pill(c.p)
    if (!obstacles.some((o) => hit(r, o)) && !taken.some((t) => hit(r, t))) return c.p
  }
  return labelPoint(pts)
}
