// Helpers for captures with several taps (pkttaps.go, pktmerge.go on the server).
//
// A capture records at one or more taps: a node, or an uploaded file. A capture of one
// node is a capture with one tap and reads exactly as it always has; everything here only
// adds to it — host names for bare addresses, where a frame was seen, how each tap's
// clock was put on the capture's, and what a path capture will cost. Pure functions, so
// the smoke test can check them without a server.

// The server's limits for a capture (pktcap.go, pktdecode.go). A path capture divides
// the decode budget and the size budget evenly between its taps.
export const PKT_MAX_TAPS = 8
export const PKT_MIN_PATH_TAPS = 2
export const PKT_MAX_DECODE = 400000
export const PKT_MAX_TAP_PACKETS = 100000
export const PKT_MAX_BYTES = 192 * 1024 * 1024

// pktHostOf is the address part of "ip:port" as the decoder writes it, the whole string
// for a frame with no port. The same rule as pktHostOf in Go (the last colon is the
// port's), so the result is the key the server's hosts list uses.
export function pktHostOf(addr) {
  const s = String(addr || '')
  const i = s.lastIndexOf(':')
  return i < 0 ? s : s.slice(0, i)
}

// pktPortOf is the port of "ip:port", '' when there is none.
export function pktPortOf(addr) {
  const s = String(addr || '')
  const h = pktHostOf(s)
  return h.length < s.length ? s.slice(h.length + 1) : ''
}

// pktHostMap indexes a capture's hosts by address.
export function pktHostMap(hosts) {
  const m = {}
  for (const h of hosts || []) if (h && h.ip) m[h.ip] = h
  return m
}

// pktNameAddr writes "ip:port" with the host's node name in place of the address when the
// address is a node of a stack: "ps-01:3306". The port stays, because it says which
// conversation the frame belongs to. An address nobody named is left as it is.
export function pktNameAddr(addr, hostMap) {
  if (!addr) return addr
  const ip = pktHostOf(addr)
  const h = hostMap && hostMap[ip]
  if (!h || !h.name) return addr
  const port = pktPortOf(addr)
  return port ? `${h.name}:${port}` : h.name
}

// pktTapLabels maps a capture's tap ids to their labels.
export function pktTapLabels(taps) {
  const m = {}
  for (const t of taps || []) m[t.id] = t.label || t.id
  return m
}

// pktIsMultiTap says whether a capture recorded at more than one place. A tap that was
// skipped (it could not start) still counts: the capture was asked as a path.
export const pktIsMultiTap = (cap) => (cap?.taps?.length || 0) > 1

// pktDuration writes a duration given in microseconds in the unit that reads best:
// "5 µs", "1.4 ms", "2.5 s". Signed when asked, for clock offsets.
export function pktDuration(us, signed = false) {
  if (us === null || us === undefined || !Number.isFinite(Number(us))) return '—'
  const v = Number(us)
  const a = Math.abs(v)
  const sign = signed ? (v < 0 ? '−' : '+') : (v < 0 ? '−' : '')
  let body
  if (a < 1000) body = `${a < 10 ? Number(a.toFixed(1)) : Math.round(a)} µs`
  else if (a < 1e6) body = `${Number((a / 1000).toFixed(a < 1e4 ? 2 : 1))} ms`
  else body = `${Number((a / 1e6).toFixed(a < 1e7 ? 2 : 1))} s`
  return sign + body
}

// pktSeenText is the Seen at column of a capture of several taps: which taps recorded the
// frame, in the order it reached them, and the transit between the sender's tap and the
// receiver's when both recorded it.
//
//   "ps-01 → intranet-01 +5 µs"   both ends tapped
//   "ps-02 → ps-01 · intranet-01"  three sightings, no transit (no sender's tap)
//   "only at ps-01"                one sighting
//
// '' for a frame of a capture with one tap, which has no such column.
export function pktSeenText(p, labels) {
  const name = (id) => (labels && labels[id]) || id
  const seen = (p?.seen || []).slice().sort((a, b) => a.ts - b.ts)
  if (seen.length >= 2) {
    const path = seen.map((s) => name(s.tap)).join(' → ')
    return p.transitUs !== null && p.transitUs !== undefined
      ? `${path} ${pktDuration(p.transitUs, true)}`
      : path
  }
  const only = seen[0]?.tap || p?.tap
  return only ? `only at ${name(only)}` : ''
}

// pktClockText says in one line how a tap's clock was put on the capture's (6.6 of the
// spec): taps on one Docker host share a clock, a VM or a file gets an offset estimated
// from frames both taps saw, and with no common frame nothing can be said.
export function pktClockText(clock) {
  const c = clock || {}
  switch (c.how) {
    case 'reference':
      return 'reference clock'
    case 'shared':
      return 'shared clock'
    case 'matched': {
      const bound = c.boundUs ? ` ± ${pktDuration(c.boundUs)}` : ''
      const frames = c.frames ? ` from ${c.frames.toLocaleString()} frame${c.frames === 1 ? '' : 's'}` : ''
      return `offset ${pktDuration(c.offsetUs || 0, true)}${bound}${frames}`
    }
    case 'none':
      return 'no common frames: clock not aligned'
    default:
      return c.how ? String(c.how) : 'clock unknown'
  }
}

// pktPathBudget is what each tap of a path capture may record, as the server works it out
// (handlePktStart): the decode budget of 400,000 frames is divided between the taps, no
// tap records more than 100,000 or more than asked, and the 192 MB size budget is divided
// too. The first tap to reach its limit ends the capture on every tap.
export function pktPathBudget(n, asked) {
  const taps = Math.max(1, Number(n) || 1)
  const clamp = (v, lo, hi) => Math.min(hi, Math.max(lo, v))
  const want = clamp(Number(asked) || 50000, 100, PKT_MAX_TAP_PACKETS)
  let per = want
  if (taps > 1) per = Math.min(want, clamp(Math.floor(PKT_MAX_DECODE / taps), 100, PKT_MAX_TAP_PACKETS))
  return { taps, packets: per, bytes: Math.floor(PKT_MAX_BYTES / taps), lowered: per < want }
}

// pktGroupTaps is the list a tap can be put on, from /api/pktinspect/taps, ordered
// as the page lists it: by stack, database nodes first (in the order the server gives
// them, which is the old list's), then every other running node by label.
export function pktGroupTaps(list) {
  const stacks = new Map()
  for (const t of list || []) {
    const k = t.stackName || String(t.stackId)
    if (!stacks.has(k)) stacks.set(k, { stackId: t.stackId, stackName: t.stackName || `stack ${t.stackId}`, nodes: [] })
    stacks.get(k).nodes.push(t)
  }
  return [...stacks.values()].map((g) => ({
    ...g,
    nodes: g.nodes
      .map((t, i) => ({ t, i }))
      .sort((a, b) => (a.t.database === b.t.database
        ? (a.t.database ? a.i - b.i : String(a.t.label || a.t.nodeId).localeCompare(String(b.t.label || b.t.nodeId)))
        : a.t.database ? -1 : 1))
      .map((x) => x.t),
  }))
}

// pktTargetsAsTaps turns the old /targets list (database nodes only) into the /taps
// shape, for a server that does not have /taps yet.
export const pktTargetsAsTaps = (list) => (list || []).map((t) => ({ ...t, database: true }))

// pktPeersToPath is the selection "Capture again with these tapped" opens the path form
// with: the tap's own node first, then every ticked peer that is a node of a stack, each
// once. Peers that are not nodes (an address outside every stack) cannot be tapped.
export function pktPeersToPath(tap, peers, ticked) {
  const keys = []
  const add = (stackId, nodeId) => {
    if (!stackId || !nodeId) return
    const k = `${stackId}:${nodeId}`
    if (!keys.includes(k)) keys.push(k)
  }
  if (tap) add(tap.stackId, tap.nodeId)
  for (const p of peers || []) {
    if (ticked && ticked[p.ip]) add(p.stackId, p.nodeId)
  }
  return keys.slice(0, PKT_MAX_TAPS)
}

// pktTapStateTone is a Badge tone for a tap's state.
export const pktTapStateTone = (state) => ({
  starting: 'primary', capturing: 'primary', decoding: 'primary', ready: 'success',
  error: 'danger', skipped: 'warning',
}[state] || 'muted')

// pktProtosText writes a peer's protocols, most used first: "MySQL 3 · DNS 12".
export function pktProtosText(protos) {
  return Object.entries(protos || {})
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
    .map(([k, v]) => `${k} ${Number(v).toLocaleString()}`)
    .join(' · ')
}

// pktStartFailedTaps recognises the server's refusal of a path capture with taps that
// could not start, so the page can offer to start without them (skipFailed).
export const pktStartFailedTaps = (err) =>
  !!err && err.status === 502 && /could not start every tap/.test(err.message || '')
