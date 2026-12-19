// Pure helpers for the reading views of the Packets page (Ladder, Waterfall, Map, the
// chain panel, recipes, expectations, Try it and Compare). No React and no fetch here, so
// the smoke test can check every number the views draw against fixed JSON from the
// endpoints in pktview.go, pktchain.go, pktpath.go, pktrecipe.go and pktexpect.go.

// --- numbers -----------------------------------------------------------------

const nf = (n, d) => Number(n).toLocaleString('en-US', { minimumFractionDigits: d, maximumFractionDigits: d })

// pktMs writes a duration given in milliseconds: "0.06 ms", "3.6 ms", "1,811.5 ms",
// "12.4 s". Under 0.01 ms it says so rather than printing zeros.
export function pktMs(ms) {
  const v = Number(ms)
  if (!Number.isFinite(v)) return '—'
  const a = Math.abs(v)
  if (a === 0) return '0 ms'
  if (a < 0.01) return '<0.01 ms'
  if (a < 1) return `${nf(v, 2)} ms`
  if (a < 10000) return `${nf(v, 1)} ms`
  return `${nf(v / 1000, 1)} s`
}

// pktAt is a moment as milliseconds after t0 (both epoch seconds): "1,811.1".
export function pktAt(t, t0) {
  if (!t || !t0) return ''
  return nf((t - t0) * 1000, 1)
}

// pktTicks are round values for an axis of spanMs milliseconds, about `want` of them.
export function pktTicks(spanMs, want = 6) {
  const span = Number(spanMs)
  if (!(span > 0)) return [0]
  const raw = span / Math.max(1, want)
  const mag = Math.pow(10, Math.floor(Math.log10(raw)))
  const step = [1, 2, 2.5, 5, 10].map((m) => m * mag).find((s) => s >= raw) || 10 * mag
  const out = []
  for (let v = 0; v <= span + step * 1e-9; v += step) out.push(Number(v.toFixed(6)))
  return out
}

// pktTickLabel writes an axis value in ms, switching to seconds past ten seconds.
export const pktTickLabel = (ms) => (ms >= 10000 ? `${nf(ms / 1000, ms % 1000 ? 1 : 0)} s` : `${nf(ms, ms % 1 ? 1 : 0)} ms`)

// --- colours and words -------------------------------------------------------
//
// Colour is never the only signal: every outcome and severity also has a mark and a word.

const DB_PROTOS = ['MySQL', 'PostgreSQL', 'MongoDB', 'Valkey', 'Galera', 'Patroni', 'etcd']

export function pktProtoColor(proto) {
  const p = String(proto || '')
  if (DB_PROTOS.some((k) => p.startsWith(k))) return 'var(--primary)'
  if (p.startsWith('LDAP') || p.startsWith('Kerberos')) return 'var(--info)'
  if (p.startsWith('TLS')) return 'var(--warning)'
  return 'var(--muted)'
}

// Host colours for "where the time went": the node palette, in order of first use.
export const PKT_HOST_COLORS = ['var(--node-1)', 'var(--node-2)', 'var(--node-3)', 'var(--node-4)', 'var(--node-5)', 'var(--accent)', 'var(--info)']

export function pktOutcome(outcome) {
  switch (outcome) {
    case 'ok': return { tone: 'success', mark: '✓', word: 'OK', error: false }
    case 'answered': return { tone: 'success', mark: '✓', word: 'answered', error: false }
    case 'error': return { tone: 'danger', mark: '✕', word: 'error', error: true }
    case 'noanswer': return { tone: 'warning', mark: '!', word: 'no answer', error: true }
    case 'encrypted': return { tone: 'muted', mark: '▣', word: 'encrypted', error: false }
    case 'open': return { tone: 'muted', mark: '…', word: 'still open', error: false }
    default: return { tone: 'muted', mark: '', word: outcome || '', error: false }
  }
}

export function pktSeverity(sev) {
  switch (sev) {
    case 'error': return { tone: 'danger', mark: '✕', word: 'Error' }
    case 'warning': return { tone: 'warning', mark: '!', word: 'Warning' }
    default: return { tone: 'muted', mark: 'i', word: 'Note' }
  }
}

export function pktExpectState(state) {
  switch (state) {
    case 'pass': return { tone: 'success', mark: '✓', word: 'pass' }
    case 'fail': return { tone: 'danger', mark: '✕', word: 'fail' }
    default: return { tone: 'muted', mark: '?', word: 'unknown' }
  }
}

// pktShareLabel says what one bucket of "where the time went" is.
export function pktShareLabel(b) {
  switch (b?.kind) {
    case 'waiting': return `waiting on ${b.host}`
    case 'inside': return `inside ${b.host}`
    case 'transit': return `in transit ${b.host} → ${b.peer || '?'}`
    default: return b?.host ? `not accounted for (${b.host})` : 'not accounted for'
  }
}

// --- the Ladder ------------------------------------------------------------------

// pktLadderKey is a row's identity, stable across reloads of the same level.
export const pktLadderKey = (r) => `${r.kind}:${r.chain}:${r.exchange}:${r.message}:${r.frame || 0}:${r.folded || 0}`

// pktLanePos is the centre of each lifeline, in percent of the lanes' width.
export function pktLanePos(lifelines) {
  const n = Math.max(1, (lifelines || []).length)
  const pos = {}
  ;(lifelines || []).forEach((l, i) => { pos[l.ip] = ((i + 0.5) / n) * 100 })
  return pos
}

// pktArrow is where a row's arrow is drawn: from the sender's lifeline to the receiver's.
// A row between two addresses of one host (or with an end not drawn) is a short stub to
// the right of its lifeline, marked self.
export function pktArrow(row, pos) {
  const a = pos[row.fromIp]
  const b = pos[row.toIp]
  if (a === undefined && b === undefined) return { left: 0, width: 0, right: true, self: true, labelLeft: 1, labelMax: 98 }
  if (a === undefined || b === undefined || a === b) {
    const x = a ?? b
    return { left: x, width: 4, right: true, self: true, labelLeft: x + 1, labelMax: Math.max(10, 99 - x) }
  }
  const lo = Math.min(a, b)
  const hi = Math.max(a, b)
  return { left: lo, width: hi - lo, right: b > a, self: false, labelLeft: lo + 1, labelMax: Math.max(10, 99 - lo) }
}

// pktLadderT0 is the time the Ladder counts from: the capture's first frame, else the
// earliest row.
export function pktLadderT0(rows, firstTs) {
  if (firstTs) return firstTs
  let t0 = 0
  for (const r of rows || []) if (r.t && (!t0 || r.t < t0)) t0 = r.t
  return t0
}

// pktWeakText is the tooltip of a weak link: the rule, why, and every exchange it could
// have belonged to. ex is the exchange the row is (from /exchanges), byId indexes them.
export function pktWeakText(ex, byId) {
  if (!ex?.link) return 'Weak link: the parent is a guess.'
  const l = ex.link
  const cands = (l.candidates || []).map((id) => {
    const c = byId?.[id]
    return c ? `#${id} ${c.label}` : `#${id}`
  })
  return [`Weak link (${l.rule}): ${l.why}`, cands.length ? `Candidates: ${cands.join('; ')}` : ''].filter(Boolean).join('\n')
}

// pktRowFrames is the frame to show in the detail panel for a row, -1 for none.
export function pktRowFrame(r) {
  if (r?.kind === 'frame' && r.frame) return r.frame
  const f = r?.frames || []
  return f.length ? f[0] : -1
}

// --- the Waterfall -------------------------------------------------------------------

// pktWaterfall lays chains and their exchanges on one time axis. chains are /chains rows,
// exRows the /ladder?level=exchange rows (a chain's exchanges depth first).
export function pktWaterfall(chains, exRows) {
  const by = new Map()
  for (const r of exRows || []) {
    if (!by.has(r.chain)) by.set(r.chain, [])
    by.get(r.chain).push(r)
  }
  let t0 = Infinity
  let t1 = -Infinity
  for (const c of chains || []) { t0 = Math.min(t0, c.start); t1 = Math.max(t1, c.end) }
  for (const r of exRows || []) { if (r.t) t0 = Math.min(t0, r.t); if (r.end) t1 = Math.max(t1, r.end) }
  if (!Number.isFinite(t0) || !(t1 > t0)) { t0 = 0; t1 = 1 }
  const span = t1 - t0
  const bar = (s, e) => ({
    left: Math.max(0, ((s - t0) / span) * 100),
    width: Math.max(0, (((e || s) - s) / span) * 100),
  })
  const rows = []
  for (const c of chains || []) {
    rows.push({ kind: 'chain', key: `c${c.id}`, chain: c.id, label: c.label, proto: c.proto, outcome: c.outcome,
      durMs: c.durMs, depth: 0, findings: c.findings || 0, errors: c.errors || 0, ...bar(c.start, c.end) })
    for (const r of by.get(c.id) || []) {
      if (r.exchange === c.root && r.depth === 0) continue
      rows.push({ kind: 'exchange', key: `x${r.exchange}:${r.folded || 0}`, chain: c.id, exchange: r.exchange, label: r.label,
        proto: r.proto, outcome: r.outcome, durMs: r.durMs, depth: Math.max(1, r.depth), weak: !!r.weak, frames: r.frames,
        from: r.from, to: r.to, ...bar(r.t, r.end) })
    }
  }
  return { t0, t1, spanMs: span * 1000, rows }
}

// --- the Map -------------------------------------------------------------------------

// pktMapModel is the Map's graph: one node per host (tapped or not), one edge per pair of
// hosts that talked (/overview lanes), each node placed on an ellipse in path order.
export function pktMapModel(cap, lanes, lifelines, w = 640, h = 300) {
  const nodes = []
  const seen = new Map()
  const tapOf = {}
  for (const t of cap?.taps || []) for (const ip of t.addresses || []) tapOf[ip] = t
  const add = (ip, name) => {
    if (!ip || seen.has(ip)) return
    const host = (cap?.hosts || []).find((x) => x.ip === ip)
    const tap = tapOf[ip] || (host?.tap ? (cap?.taps || []).find((t) => t.id === host.tap) : null)
    const n = { ip, name: name || host?.name || ip, tapped: !!tap, tap: tap?.id || '', frames: host?.frames || 0 }
    seen.set(ip, n)
    nodes.push(n)
  }
  for (const l of lifelines || []) add(l.ip, l.name)
  for (const ln of lanes || []) { add(ln.a, ln.aName); add(ln.b, ln.bName) }
  const n = nodes.length
  const cx = w / 2
  const cy = h / 2
  const rx = w / 2 - 90
  const ry = h / 2 - 40
  nodes.forEach((nd, i) => {
    if (n === 1) { nd.x = cx; nd.y = cy; return }
    if (n === 2) { nd.x = i ? cx + rx : cx - rx; nd.y = cy; return }
    const a = Math.PI + (i / n) * 2 * Math.PI
    nd.x = Math.round(cx + rx * Math.cos(a))
    nd.y = Math.round(cy + ry * Math.sin(a))
  })
  const max = Math.max(1, ...(lanes || []).map((l) => l.exchanges || 0))
  const edges = (lanes || []).map((l) => {
    const a = seen.get(l.a)
    const b = seen.get(l.b)
    return {
      key: `${l.a}|${l.b}`, a: l.a, b: l.b, aName: a?.name || l.aName || l.a, bName: b?.name || l.bName || l.b,
      exchanges: l.exchanges || 0, errors: l.errors || 0, protos: l.protos || {},
      x1: a?.x, y1: a?.y, x2: b?.x, y2: b?.y,
      width: 1.5 + 6 * ((l.exchanges || 0) / max),
    }
  })
  return { nodes, edges, w, h }
}

const quoteTok = (s) => (/[\s"]/.test(s) ? `"${String(s).replace(/"/g, '')}"` : s)

// pktEdgeFilter is the filter for one pair of hosts: both ends named.
export const pktEdgeFilter = (e) => `host:${quoteTok(e.aName || e.a)} host:${quoteTok(e.bName || e.b)}`

// pktProtoText writes a lane's protocols, most used first: "LDAP 12 · DNS 8".
export const pktProtoText = (protos) => Object.entries(protos || {})
  .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
  .map(([k, v]) => `${k} ${v}`).join(' · ')

// --- the chain panel -------------------------------------------------------------------

// pktTreeRows flattens a chain's tree (/chains/{cid}) depth first, with each exchange's
// depth below the chain's root.
export function pktTreeRows(tree) {
  const list = tree || []
  const byId = new Map(list.map((x) => [x.id, x]))
  const out = []
  const walk = (x, d, seen) => {
    if (!x || seen.has(x.id)) return
    seen.add(x.id)
    out.push({ ...x, level: d })
    for (const c of x.children || []) walk(byId.get(c), d + 1, seen)
  }
  const seen = new Set()
  for (const x of list) if (x.parent < 0 || !byId.has(x.parent)) walk(x, 0, seen)
  for (const x of list) if (!seen.has(x.id)) walk(x, 0, seen)
  return out
}

// pktPredict says what a chain would take with a delay added on some hosts, from its round
// trips: each round trip between a delayed host and another one carries the delay once.
// delays is {host: ms}.
export function pktPredict(detail, delays) {
  const base = Number(detail?.time?.totalMs) || 0
  const lines = []
  let added = 0
  for (const rt of detail?.roundTrips || []) {
    let ms = 0
    for (const h of [rt.a, rt.b]) ms += Number(delays?.[h]) || 0
    if (!ms) continue
    const adds = (rt.sequential || 0) * ms
    added += adds
    lines.push({ a: rt.a, b: rt.b, sequential: rt.sequential || 0, ms, adds })
  }
  return { base, added, predicted: base + added, lines }
}

// pktChainHosts are the hosts a what-if delay can be put on.
export const pktChainHosts = (detail) => detail?.chain?.hosts || []

// --- recipes, paths and the action --------------------------------------------------------

// pktPathSelection turns a proposed path (/paths) into the path form's selection: every
// tap with its role and its computed filter (pathFilter), the person's own filter empty.
export function pktPathSelection(plan) {
  return (plan?.taps || []).map((t) => ({
    key: `${t.stackId}:${t.nodeId}`, filter: '', allPorts: false, pathFilter: t.filter || '', role: t.role || '',
    // A Patroni member is proposed on every interface ('any'): its etcd is on loopback.
    iface: t.iface || '',
  }))
}

// pktTapsBody is the start body's taps for a path selection.
export function pktTapsBody(sel) {
  return (sel || []).map((t) => {
    const [stackId, ...rest] = String(t.key).split(':')
    const tap = { stackId: Number(stackId), nodeId: rest.join(':'), iface: t.iface || '', filter: t.filter || '', allPorts: !!t.allPorts }
    if (t.pathFilter) tap.pathFilter = t.pathFilter
    if (t.role) tap.role = t.role
    return tap
  })
}

const roleIs = (t, role) => {
  const want = role === 'database' ? 'server' : role
  return t.role === want || (t.alsoRoles || []).includes(want)
}

// pktRoleTap is the tap of a plan in a role (client, server, proxy…), "database" being the
// recipes' word for the server.
export const pktRoleTap = (plan, role) => (plan?.taps || []).find((t) => roleIs(t, role)) || null

// pktRecipeAction drafts the action of a recipe on a proposed path: the node it runs on
// (action.at, else the client), what it connects to (action.target, else the proxy when the
// path has one, else the server), and the engine's statement, command and database.
export function pktRecipeAction(recipe, plan) {
  const a = recipe?.action
  if (!a || !a.kind || a.kind === 'none') return null
  const at = pktRoleTap(plan, a.at || 'client')
  const target = pktRoleTap(plan, a.target || (pktRoleTap(plan, 'proxy') ? 'proxy' : 'server'))
  const engine = target?.engine || pktRoleTap(plan, 'server')?.engine || ''
  const per = (one, many) => (many && many[engine]) || one || ''
  return {
    kind: a.kind,
    nodeKey: at ? `${at.stackId}:${at.nodeId}` : '',
    nodeLabel: at?.label || '',
    targetKey: target ? `${target.stackId}:${target.nodeId}` : '',
    targetLabel: target?.label || '',
    engine,
    user: a.user || '',
    tls: !!a.tls,
    auth: a.auth || '',
    statement: per(a.statement, a.statements),
    command: per(a.command, a.commands),
    database: per(a.database, a.databases),
    follow: !!a.follow,
    timeoutS: a.timeoutS || 0,
    delayMs: a.delayMs || 0,
    stopAfterMs: a.stopAfterMs || 0,
    disruptive: !!a.disruptive,
  }
}

// pktActionBody is the start body's action for a draft. The password is added only here,
// from the field, and the draft never holds it.
export function pktActionBody(d, password, confirm) {
  if (!d || !d.kind || d.kind === 'none' || !d.nodeKey) return null
  const ref = (key) => {
    const [stackId, ...rest] = String(key).split(':')
    return { stackId: Number(stackId), nodeId: rest.join(':') }
  }
  const body = { kind: d.kind, node: ref(d.nodeKey), tls: !!d.tls }
  if (d.targetKey && d.kind !== 'command') body.target = ref(d.targetKey)
  for (const k of ['engine', 'user', 'auth', 'database']) if (d[k]) body[k] = d[k]
  if (d.kind === 'statement' && d.statement) body.statement = d.statement
  if (d.kind === 'command' && d.command) body.command = d.command
  for (const k of ['timeoutS', 'delayMs', 'stopAfterMs']) if (Number(d[k]) > 0) body[k] = Number(d[k])
  if (d.follow) body.follow = true
  if (d.disruptive) { body.disruptive = true; body.confirm = String(confirm || '').trim() }
  if (password) body.password = password
  return body
}

// pktRecipePathText is a recipe's path in one line: "client → server · directory, dns".
export const pktRecipePathText = (r) =>
  `${r.from || r.path?.from || '?'} → ${r.to || r.path?.to || '?'}${(r.include || r.path?.include || []).length ? ` · ${(r.include || r.path?.include).join(', ')}` : ''}`

// --- Try it and Compare ---------------------------------------------------------------

// pktTryItNodes are the nodes of a capture a delay can be put on: its taps on stack nodes.
export const pktTryItNodes = (cap) => (cap?.taps || []).filter((t) => t.stackId && t.nodeId)

// pktMainChain is the chain a comparison is about: the first login, else the longest.
export function pktMainChain(chains) {
  const list = (chains || []).filter((c) => !c.folded)
  return list.find((c) => c.kind === 'login') ||
    list.slice().sort((a, b) => (b.durMs || 0) - (a.durMs || 0))[0] || null
}

const exKey = (x) => `${x.proto}|${x.label}`

// pktAlign lines up two chains' exchanges (tree order, connections left out) by protocol
// and label, as the longest common sequence; an exchange in one only is paired with null.
export function pktAlign(treeA, treeB) {
  const A = pktTreeRows(treeA).filter((x) => x.kind !== 'connection').slice(0, 400)
  const B = pktTreeRows(treeB).filter((x) => x.kind !== 'connection').slice(0, 400)
  const n = A.length
  const m = B.length
  const L = Array.from({ length: n + 1 }, () => new Array(m + 1).fill(0))
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      L[i][j] = exKey(A[i]) === exKey(B[j]) ? L[i + 1][j + 1] + 1 : Math.max(L[i + 1][j], L[i][j + 1])
    }
  }
  const out = []
  let i = 0
  let j = 0
  while (i < n && j < m) {
    if (exKey(A[i]) === exKey(B[j])) { out.push({ a: A[i], b: B[j] }); i++; j++ } else if (L[i + 1][j] >= L[i][j + 1]) { out.push({ a: A[i], b: null }); i++ } else { out.push({ a: null, b: B[j] }); j++ }
  }
  while (i < n) out.push({ a: A[i++], b: null })
  while (j < m) out.push({ a: null, b: B[j++] })
  return out
}

// pktCompare is the side by side of a capture and its Try it repeat: before is the chain
// detail without the delay, after the one with it, tryIt the repeat's tryIt record.
export function pktCompare(before, after, tryIt) {
  const delay = tryIt?.delayMs || 0
  const node = tryIt?.node || ''
  const pred = pktPredict(before, node ? { [node]: delay } : {})
  const withMs = Number(after?.time?.totalMs) || 0
  const pairs = new Map()
  const pairKey = (rt) => [rt.a, rt.b].sort().join(' and ')
  for (const rt of before?.roundTrips || []) pairs.set(pairKey(rt), { pair: pairKey(rt), before: rt.sequential, after: null, addsPerMs: rt.addsPerMs })
  for (const rt of after?.roundTrips || []) {
    const k = pairKey(rt)
    const p = pairs.get(k) || { pair: k, before: null, addsPerMs: rt.addsPerMs }
    p.after = rt.sequential
    pairs.set(k, p)
  }
  const shares = (d) => (d?.time?.buckets || []).map((b) => ({ label: pktShareLabel(b), ms: b.ms, pct: b.pct, host: b.host, kind: b.kind }))
  const rows = pktAlign(before?.tree, after?.tree).map(({ a, b }) => {
    const da = a ? a.durMs : null
    const db = b ? b.durMs : null
    const grew = da !== null && db !== null && db - da > Math.max(1, da * 0.5)
    return { a, b, label: (a || b).label, proto: (a || b).proto, level: (a || b).level, before: da, after: db, grew }
  })
  const maxDelta = Math.max(1, ...rows.map((r) => (r.after ?? 0) - (r.before ?? 0)))
  for (const r of rows) r.share = r.before !== null && r.after !== null ? Math.max(0, (r.after - r.before) / maxDelta) : 0
  return {
    node, delay,
    without: pred.base,
    predicted: pred.predicted,
    roundTripsOnNode: pred.lines.reduce((n, l) => n + l.sequential, 0),
    with: withMs,
    overPct: pred.predicted > 0 && withMs ? ((withMs - pred.predicted) / pred.predicted) * 100 : null,
    pairs: [...pairs.values()],
    sharesBefore: shares(before),
    sharesAfter: shares(after),
    gapBefore: before?.time?.clientGap?.ms || 0,
    gapAfter: after?.time?.clientGap?.ms || 0,
    rows,
  }
}

// pktCompareOrder says which of two linked captures is the repeat with the delay: the one
// with a tryIt record.
export function pktCompareOrder(cap, other) {
  if (cap?.tryIt) return { before: other, after: cap }
  return { before: cap, after: other }
}

// pktActionProblem says why an action cannot start yet, '' when it can. labelOf names a
// node key, for the disruptive action's confirmation (the name of the node it acts on).
export function pktActionProblem(d, confirm, labelOf) {
  if (!d || !d.kind || d.kind === 'none') return ''
  if (!d.nodeKey) return 'Pick the node the action runs on'
  if (d.kind !== 'command' && !d.targetKey) return 'Pick the server or proxy the action connects to'
  if (d.kind === 'statement' && !String(d.statement || '').trim()) return 'Write the statement to run'
  if (d.kind === 'command' && !String(d.command || '').trim()) return 'Write the command to run'
  if (d.disruptive) {
    const want = labelOf ? labelOf(d.kind === 'command' ? d.nodeKey : d.targetKey) : ''
    if (String(confirm || '').trim() !== want) return `Type ${want} to confirm the action`
  }
  return ''
}

// pktLabelText is a label without the protocol in front when it is drawn after the
// protocol already: "LDAP bind cn=admin" under LDAP reads "bind cn=admin".
export function pktLabelText(proto, label) {
  const p = String(proto || '')
  const l = String(label || '')
  return p && l.startsWith(`${p} `) ? l.slice(p.length + 1) : l
}
