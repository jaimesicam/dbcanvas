// lanes.js — the stack canvas arranged by role. Nodes stand in vertical lanes ordered by
// dependency, left to right, so most connections run one way across the canvas:
//
//   Access & Infra · Identity & Secrets · Apps & Clients · Proxies & HA · Data · Storage & Backup · Observability
//
// A cluster is one unit of its lane, its members stacked inside it. A unit the user dragged is
// pinned: it stays where it was dropped, and the rest flow round it. Everything here is pure —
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
  supportsim: 'apps', pgvectorsim: 'apps', stocksim: 'apps', ledgersim: 'apps', perfsim: 'apps', pagerpanic: 'apps', mclusteradmin: 'apps',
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

const overlaps = (a, b, pad = 12) => a.x < b.x + b.w + pad && a.x + a.w + pad > b.x && a.y < b.y + b.h + pad && a.y + a.h + pad > b.y

// layoutLanes places units: [{ key, lane, w, h, x, y, pinned }]. It returns { pos: key → { x, y },
// lanes: [{ id, label, color, x, w, top, bottom }] } — the lanes in use, left to right, with their
// extent (what the canvas draws behind them and routes connections round).
//
// A free unit keeps its order in its lane (by where it is now, top to bottom), so a re-layout does
// not shuffle a stack someone has read. A pinned unit keeps its position; a free one that would
// land on it moves down past it.
export function layoutLanes(units, { x0 = 0, y0 = 0 } = {}) {
  const pos = {}
  const pinned = units.filter((u) => u.pinned)
  for (const u of pinned) pos[u.key] = { x: u.x, y: u.y }
  const lanes = []
  let x = x0
  for (const lane of LANES) {
    const mine = units.filter((u) => u.lane === lane.id)
    if (!mine.length) continue
    const free = mine.filter((u) => !u.pinned).sort((a, b) => (a.y - b.y) || (a.x - b.x) || String(a.key).localeCompare(String(b.key)))
    const cols = []
    for (let i = 0; i < free.length; i += PER_COLUMN) cols.push(free.slice(i, i + PER_COLUMN))
    let cx = x
    let bottom = y0 + LANE_TOP
    for (const col of cols) {
      const w = Math.max(...col.map((u) => u.w))
      let y = y0 + LANE_TOP
      for (const u of col) {
        let r = { x: cx, y, w: u.w, h: u.h }
        // Past any pinned unit it would land on, however many there are in a row.
        for (let guard = 0; guard < 50; guard++) {
          const hit = pinned.find((p) => overlaps(r, { x: p.x, y: p.y, w: p.w, h: p.h }))
          if (!hit) break
          r = { ...r, y: hit.y + hit.h + UNIT_GAP }
        }
        pos[u.key] = { x: r.x, y: r.y }
        y = r.y + u.h + UNIT_GAP
        bottom = Math.max(bottom, r.y + u.h)
      }
      cx += w + COL_GAP
    }
    const colsW = cols.length ? cx - COL_GAP - x : 0
    // The lane's extent also covers its pinned units, wherever they were dropped.
    const mp = mine.filter((u) => u.pinned)
    const left = Math.min(x, ...mp.map((u) => u.x))
    const right = Math.max(x + colsW, ...mp.map((u) => u.x + u.w))
    for (const u of mp) bottom = Math.max(bottom, u.y + u.h)
    lanes.push({ ...lane, x: left, w: Math.max(right - left, 120), top: y0, bottom })
    x = Math.max(x + colsW, right) + LANE_GAP
  }
  return { pos, lanes }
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
