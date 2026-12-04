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
