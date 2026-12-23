// opdPass.js: one pass of an operator, as the pass view, the comparison and "What it wrote" draw it.
// Pure functions over opdPass and opdCall (app/opdtypes.go). Times in a pass are µs from its start.

// ---------------------------------------------------------------- words

const trim = (n, d) => n.toFixed(d).replace(/\.0+$/, '')
// opdUs is a length: "850 µs", "3.1 ms", "410 ms", "1.44 s", "2 min 5 s". Under 0 it is not known.
export function opdUs(us) {
  if (us == null || !Number.isFinite(us) || us < 0) return ''
  if (us < 1000) return `${Math.round(us)} µs`
  const ms = us / 1000
  if (ms < 9.95) return `${trim(ms, 1)} ms`
  if (ms < 999.5) return `${Math.round(ms)} ms`
  const s = ms / 1000
  if (s < 59.95) return `${s < 9.995 ? s.toFixed(2) : s.toFixed(1)} s`
  const whole = Math.round(s)
  return `${Math.floor(whole / 60)} min${whole % 60 ? ` ${whole % 60} s` : ''}`
}
export const opdMs = (ms) => (ms == null || ms < 0 ? '' : opdUs(ms * 1000))
const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`

const SHORT = { PerconaXtraDBCluster: 'pxc', PerconaServerMySQL: 'ps', PerconaServerMongoDB: 'psmdb', PerconaPGCluster: 'pg' }
export const opdKind = (kind) => SHORT[kind] || String(kind || '').toLowerCase()

export const OPD_GROUPS = {
  step: { word: 'step', color: 'var(--primary)' },
  api: { word: 'Kubernetes API', color: 'var(--info)' },
  db: { word: 'database', color: 'var(--fg)' },
  exec: { word: 'command in a pod', color: 'var(--node-5)' },
}
export const opdColor = (group) => (OPD_GROUPS[group] || OPD_GROUPS.step).color

const READS = new Set(['Get', 'List', 'Watch'])
export const opdIsWrite = (c) => c?.group === 'api' && !READS.has(c.verb)
const onStatus = (verb) => /^Status/.test(verb || '')

// opdCallVerb is what a call did to its object, in kubectl's words.
export function opdCallVerb(c) {
  if (c.group === 'db') return 'SQL'
  if (c.group === 'exec') return 'RUN'
  return String(c.verb || '').replace(/^Status/, '').toUpperCase()
}
// A MongoDB client that knows several members picks one by itself.
const hostWords = (h) => {
  const l = String(h || '').split(',')
  return l.length > 1 ? `the ${l.length} members of ${l[0].split(/[.:]/)[0].replace(/-\d+$/, '')}` : l[0]
}
export function opdCallObject(c) {
  if (c.group !== 'api') return hostWords(c.host) || (c.name ? c.name : '')
  return [opdKind(c.kind), c.name].filter(Boolean).join('/')
}
// opdCallName is a call in one line: "UPDATE statefulset/cluster1-pxc", "SQL on cluster1-pxc-0".
export function opdCallName(c) {
  const what = opdCallObject(c)
  if (c.group === 'db') return `${c.kind === 'mongo' || /^\s*([\w-]+: )?[{]/.test(c.text || '') ? 'Command' : 'SQL'}${what ? ` on ${what}` : ''}`
  if (c.group === 'exec') return `RUN${what ? ` in ${what}` : ''}`
  return `${opdCallVerb(c)} ${what}${onStatus(c.verb) ? ' (status)' : ''}`.trim()
}

const cut = (s, n) => (s.length > n ? `${s.slice(0, n - 1)}…` : s)
const oneLine = (s) => String(s || '').replace(/\s+/g, ' ').trim()

// opdCallNote says what is worth knowing of a call without opening it.
export function opdCallNote(c) {
  if (c.err) return cut(oneLine(c.err), 160)
  if (c.group !== 'api') return cut(oneLine(c.text), 160)
  if (!opdIsWrite(c)) return ''
  if (c.noop) return 'sent unchanged'
  const ch = opdDiffChanges(opdCallDiff(c))
  if (!ch.length) return c.verb === 'Create' ? 'new' : ''
  const more = ch.length > 1 ? `, and ${ch.length - 1} more` : ''
  return `${cut(changeWords(ch[0]), 110)}${more}`
}
const lastKey = (k) => k.split('/').pop()
function changeWords(c) {
  const short = (v) => cut(v, 28)
  if (c.was && c.now) return `${lastKey(c.key)} ${short(c.was)} → ${short(c.now)}`
  return c.now ? `${lastKey(c.key)} set to ${short(c.now)}` : c.was ? `${lastKey(c.key)} ${short(c.was)} removed` : `${lastKey(c.key)} ${c.op === '+' ? 'added' : 'removed'}`
}

// ---------------------------------------------------------------- diffs

const lines = (text) => (text ? String(text).replace(/\n$/, '').split('\n') : [])

// opdLineDiff compares two texts line by line (Myers), whole: [{op, text}].
export function opdLineDiff(before, after) {
  const a = lines(before), b = lines(after)
  let s = 0
  while (s < a.length && s < b.length && a[s] === b[s]) s++
  let e = 0
  while (e < a.length - s && e < b.length - s && a[a.length - 1 - e] === b[b.length - 1 - e]) e++
  const mid = myers(a.slice(s, a.length - e), b.slice(s, b.length - e))
  const same = (l) => l.map((text) => ({ op: ' ', text }))
  return [...same(a.slice(0, s)), ...mid, ...same(a.slice(a.length - e))]
}
const MOST_EDITS = 1200
function myers(a, b) {
  const del = (l) => l.map((text) => ({ op: '-', text })), add = (l) => l.map((text) => ({ op: '+', text }))
  if (!a.length || !b.length) return [...del(a), ...add(b)]
  const max = Math.min(a.length + b.length, MOST_EDITS)
  const v = new Map([[1, 0]])
  const trace = []
  for (let d = 0; d <= max; d++) {
    trace.push(new Map(v))
    for (let k = -d; k <= d; k += 2) {
      let x = k === -d || (k !== d && (v.get(k - 1) ?? -1) < (v.get(k + 1) ?? -1)) ? v.get(k + 1) ?? 0 : (v.get(k - 1) ?? 0) + 1
      while (x < a.length && x - k < b.length && a[x] === b[x - k]) x++
      v.set(k, x)
      if (x >= a.length && x - k >= b.length) return back(a, b, trace, d)
    }
  }
  return [...del(a), ...add(b)] // too different to be worth lining up
}
function back(a, b, trace, last) {
  const out = []
  let x = a.length, y = b.length
  for (let d = last; d >= 0; d--) {
    const v = trace[d], k = x - y
    const down = k === -d || (k !== d && (v.get(k - 1) ?? -1) < (v.get(k + 1) ?? -1))
    const pk = down ? k + 1 : k - 1
    const px = d === 0 ? 0 : v.get(pk) ?? 0, py = d === 0 ? 0 : px - pk
    while (x > px && y > py) { out.push({ op: ' ', text: a[x - 1] }); x--; y-- }
    if (d === 0) break
    if (down) out.push({ op: '+', text: b[--y] })
    else out.push({ op: '-', text: a[--x] })
  }
  return out.reverse()
}

// opdWholeDiff puts the lines that a server's diff left out back in, from the object as it was, so
// that a fold can be opened. When they do not fit together the diff stays as it came.
export function opdWholeDiff(diff, before) {
  if (!before) return diff
  const was = before.replace(/\n$/, '').split('\n')
  const out = []
  let at = 0
  for (const l of diff) {
    if (l.op === '@') {
      const n = Number(/^(\d+) lines? the same$/.exec(l.text)?.[1])
      if (!n || at + n > was.length) return diff
      for (const end = at + n; at < end; at++) out.push({ op: ' ', text: was[at] })
      continue
    }
    if (l.op !== '+' && was[at++] !== l.text) return diff
    out.push(l)
  }
  for (; at < was.length; at++) out.push({ op: ' ', text: was[at] })
  return out
}

// opdCallDiff is a write's diff, as the server made it: it knows what the API server filled in by
// itself and what could not be read (then the call has a text), which the two objects do not show.
const diffs = new WeakMap()
export function opdCallDiff(c) {
  if (!c) return []
  if (diffs.has(c)) return diffs.get(c)
  const d = c.diff?.length ? opdWholeDiff(c.diff, c.before) : c.text ? [] : c.before && c.sent ? opdLineDiff(c.before, c.sent) : c.sent && c.verb === 'Create' ? opdLineDiff('', c.sent) : []
  diffs.set(c, d)
  return d
}

// opdFoldDiff keeps the lines that differ and `around` beside them. A fold says where in the object
// the next lines are: { fold, lines, path }.
export function opdFoldDiff(diff, around = 2) {
  const d = diff || []
  const keep = new Uint8Array(d.length)
  d.forEach((l, i) => { if (l.op !== ' ') for (let j = Math.max(0, i - around); j <= Math.min(d.length - 1, i + around); j++) keep[j] = 1 })
  const out = []
  for (let i = 0; i < d.length;) {
    if (keep[i]) { out.push({ ...d[i], i }); i++; continue }
    let j = i
    while (j < d.length && !keep[j]) j++
    // A fold of one line would take the room of the line.
    if (j - i === 1) out.push({ ...d[i], i })
    else out.push({ fold: j - i, i, lines: d.slice(i, j), path: j < d.length ? opdYamlPath(d, j) : [] })
    i = j
  }
  return out
}

const indentOf = (t) => t.length - t.trimStart().length
const keyOf = (t) => /^\s*(?:- )*("[^"]*"|'[^']*'|[^\s:#][^:]*?):(?:\s|$)/.exec(t)?.[1]?.replace(/^["']|["']$/g, '') || ''
// opdYamlPath is the keys above a line of a YAML diff.
export function opdYamlPath(d, i) {
  const path = []
  let depth = indentOf(d[i]?.text || '')
  for (let j = i - 1; j >= 0 && depth > 0; j--) {
    const l = d[j]
    if (l.op === '@') break // the lines between two hunks are not here
    if (!l.text.trim()) continue
    const n = indentOf(l.text)
    if (n < depth) { depth = n; const k = keyOf(l.text); if (k) path.unshift(k) }
  }
  return path
}

// opdDiffChanges reads a diff as changes: { key, was, now, op }, a removed and an added line of the
// same key as one.
export function opdDiffChanges(diff) {
  const out = []
  for (let i = 0; i < (diff || []).length;) {
    if (diff[i].op !== '-' && diff[i].op !== '+') { i++; continue }
    const block = []
    while (i < diff.length && (diff[i].op === '-' || diff[i].op === '+')) block.push(diff[i++])
    const read = (l) => { const k = keyOf(l.text); return { key: k || l.text.trim().replace(/^- /, ''), val: k ? l.text.slice(l.text.indexOf(':', l.text.indexOf(k) + k.length) + 1).trim().replace(/^"(.*)"$/, '$1') : '', indent: indentOf(l.text), op: l.op } }
    const adds = block.filter((l) => l.op === '+').map(read)
    for (const r of block.filter((l) => l.op === '-').map(read)) {
      const n = adds.findIndex((x) => x.key === r.key && x.indent === r.indent)
      const now = n < 0 ? null : adds.splice(n, 1)[0]
      out.push({ key: r.key, was: r.val, now: now?.val || '', op: now ? '~' : '-' })
    }
    for (const x of adds) out.push({ key: x.key, was: '', now: x.val, op: '+' })
  }
  return out
}
export function opdDiffCounts(diff) {
  let add = 0, del = 0, same = 0
  for (const l of diff || []) { if (l.op === '+') add++; else if (l.op === '-') del++; else if (l.op === ' ') same++ }
  return { add, del, same }
}

// ---------------------------------------------------------------- the waterfall

const endOf = (x, total) => x.endUs ?? (x.durUs >= 0 ? x.startUs + x.durUs : Math.max(total, x.startUs))

// opdEnds is where each step and call of a pass ended. In a pass that is over, one without an end lost
// its marker on the way (the budget took it off): a call then is a moment, a step goes on to the next
// one beside it. Taken to the end of the pass they would claim time that was not theirs.
export function opdEnds(p, total) {
  const ends = new Map()
  if (!(p?.durMs >= 0)) return ends
  for (const c of p.calls || []) if (c.durUs < 0) ends.set(c, c.startUs)
  const steps = p.steps || []
  steps.forEach((s, i) => { if (s.durUs < 0) ends.set(s, steps.slice(i + 1).find((x) => (x.depth || 0) <= (s.depth || 0))?.startUs ?? total) })
  return ends
}

// opdTotalUs is the length of a pass; of one that still runs, as far as it is known.
export function opdTotalUs(p) {
  if (!p) return 0
  const seen = [...(p.steps || []), ...(p.calls || [])].reduce((m, x) => Math.max(m, x.startUs + Math.max(0, x.durUs)), 0)
  return p.durMs >= 0 ? Math.max(p.durMs * 1000, seen) : seen
}

// opdTree nests a pass: steps by their depth, each call under the step it was made in.
export function opdTree(p) {
  const total = opdTotalUs(p)
  const ends = opdEnds(p, total)
  const node = (x) => ({ ...x, endUs: ends.get(x.src), kids: [] })
  const steps = (p?.steps || []).map((s, i) => node({ type: 'step', key: `s${i}`, group: 'step', src: s, name: s.name || s.func || s.step, startUs: s.startUs, durUs: s.durUs, err: s.err || '' }))
    .sort((a, b) => a.startUs - b.startUs || a.src.depth - b.src.depth)
  const roots = []
  const open = []
  for (const s of steps) {
    while (open.length && open[open.length - 1].src.depth >= s.src.depth) open.pop()
    ;(open.length ? open[open.length - 1].kids : roots).push(s)
    open.push(s)
  }
  const inside = (s, t) => s.startUs <= t && t <= endOf(s, total)
  ;(p?.calls || []).forEach((c, i) => {
    const n = node({ type: 'call', key: c.id ? `c${c.id}` : `c#${i}`, group: c.group, src: c, name: opdCallName(c), startUs: c.startUs, durUs: c.durUs, err: c.err || '' })
    const deepest = (l) => l.reduce((m, s) => (!m || s.src.depth > m.src.depth || (s.src.depth === m.src.depth && s.startUs >= m.startUs) ? s : m), null)
    const named = c.step ? steps.filter((s) => s.src.step === c.step && s.startUs <= c.startUs) : []
    const home = deepest(named.filter((s) => inside(s, c.startUs))) || named[named.length - 1] || deepest(steps.filter((s) => inside(s, c.startUs)))
    ;(home ? home.kids : roots).push(n)
  })
  const sort = (l) => { l.sort((a, b) => a.startUs - b.startUs); l.forEach((n) => sort(n.kids)) }
  sort(roots)
  return { total, roots }
}

// opdWaterfall is the rows of a pass on a scale: { total, from, to, rows }. A row is a step, a call or
// a gap: time no marker accounts for, shown when it is worth a row. view is { from, to } in µs;
// scale is the length of the longer pass, when two are drawn on one.
export function opdWaterfall(p, { view = null, gaps = true, closed = null, scale = 0 } = {}) {
  const { total, roots } = opdTree(p)
  const from = view?.from || 0
  const to = Math.max(from + 1, view?.to || Math.max(scale, total))
  const span = to - from
  const worth = Math.max(1000, span * 0.03)
  const rows = []
  const put = (n, depth) => {
    const end = endOf(n, total)
    const l = Math.max(from, Math.min(to, n.startUs)), r = Math.max(l, Math.min(to, end))
    rows.push({
      key: n.key, type: n.type, group: n.group, depth, name: n.name, note: n.type === 'call' ? opdCallNote(n.src) : n.type === 'step' ? stepNote(n.src) : n.note,
      startUs: n.startUs, durUs: n.durUs, running: n.durUs < 0 && !(p.durMs >= 0), lost: n.durUs < 0 && p.durMs >= 0, err: n.err, src: n.src, kids: n.kids?.length || 0, open: !closed?.has(n.key),
      left: ((l - from) / span) * 100, width: ((r - l) / span) * 100, out: n.startUs >= to || end < from ? (n.startUs >= to ? 'after' : 'before') : '',
    })
  }
  const gap = (a, b, depth, key, where) => {
    if (!gaps || b - a < worth || a >= to || b <= from) return
    put({ type: 'gap', key, group: 'gap', name: 'Between markers', note: where, startUs: a, durUs: b - a, err: '', kids: [] }, depth)
  }
  const walk = (list, a, b, depth, key, where) => {
    let at = a
    for (const n of list) {
      gap(at, Math.min(n.startUs, b), depth, `g${key}:${n.key}`, where)
      put(n, depth)
      if (n.kids.length && !closed?.has(n.key)) walk(n.kids, n.startUs, endOf(n, total), depth + 1, n.key, `code of ${n.name} that no marker covers`)
      at = Math.max(at, endOf(n, total))
    }
    if (list.length) gap(at, b, depth, `g${key}:end`, where)
  }
  walk(roots, 0, total, 0, '', 'code of the pass that no marker covers')
  return { total, from, to, rows }
}
function stepNote(s) {
  if (s.err) return cut(oneLine(s.err), 160)
  if (s.values?.length) return cut(s.values.map((v) => `${v.name} = ${oneLine(v.value)}`).join(', '), 160)
  return ''
}

// opdSplit is where the time of a pass went, each moment counted once: a call counts for its kind, the
// rest of a step for the step (the operator's own code, or a call that was not recorded), what is left for
// neither.
export function opdSplit(p) {
  const total = opdTotalUs(p)
  if (!(total > 0)) return []
  const ends = opdEnds(p, total)
  const end = (x) => ends.get(x) ?? endOf(x, total)
  const spans = [
    ...(p.calls || []).map((c) => ({ a: c.startUs, b: end(c), what: c.group, rank: { exec: 3, db: 3, api: 2 }[c.group] || 2 })),
    ...(p.steps || []).map((s) => ({ a: s.startUs, b: end(s), what: 'step', rank: 1 })),
  ]
  const cuts = [...new Set([0, total, ...spans.flatMap((s) => [s.a, s.b])])].filter((t) => t >= 0 && t <= total).sort((x, y) => x - y)
  const sum = { db: 0, exec: 0, api: 0, step: 0, none: 0 }
  for (let i = 1; i < cuts.length; i++) {
    const a = cuts[i - 1], b = cuts[i]
    let best = null
    for (const s of spans) if (s.a <= a && s.b >= b && (!best || s.rank > best.rank)) best = s
    sum[best ? best.what : 'none'] += b - a
  }
  const label = { db: 'waiting for the database', exec: 'running commands in pods', api: 'waiting for the Kubernetes API', step: 'in steps, outside any recorded call', none: 'outside every marked step' }
  return Object.entries(sum).filter(([, us]) => us > 0).map(([id, us]) => ({ id, us, pct: (us / total) * 100, label: label[id] })).sort((x, y) => y.us - x.us)
}
export function opdSplitText(p) {
  const s = opdSplit(p).filter((x) => x.pct >= 1).slice(0, 3)
  if (!s.length) return ''
  const t = s.map((x) => `${opdUs(x.us)} (${Math.round(x.pct)} %) ${x.label}`)
  return `${t.length > 1 ? `${t.slice(0, -1).join(', ')} and ${t[t.length - 1]}` : t[0]}.`
}

// opdTicks are round marks on a scale.
export function opdTicks(from, to, n = 6) {
  const raw = (to - from) / n
  if (!(raw > 0)) return []
  const p = 10 ** Math.floor(Math.log10(raw))
  const step = Math.max(1, [1, 2, 5, 10].map((m) => m * p).find((x) => x >= raw))
  const out = []
  for (let t = Math.ceil(from / step) * step; t <= to; t += step) out.push(t)
  return out
}
// opdZoom changes a view around a moment and keeps it inside the pass; the whole pass is null.
export function opdZoom(view, total, by, around) {
  const v = view || { from: 0, to: total }
  const span = Math.min(total, Math.max(Math.min(200, total), (v.to - v.from) / by))
  if (span >= total) return null
  const c = around ?? (v.from + v.to) / 2
  const share = Math.min(1, Math.max(0, (c - v.from) / (v.to - v.from)))
  return opdPan({ from: c - span * share, to: c - span * share + span }, total, 0)
}
export function opdPan(view, total, share) {
  if (!view) return null
  const span = view.to - view.from
  const from = Math.max(0, Math.min(total - span, view.from + span * share))
  return { from, to: from + span }
}
export function opdZoomTo(row, total) {
  const span = Math.max(row.durUs < 0 ? total - row.startUs : row.durUs, Math.min(200, total)) * 1.2
  return span >= total ? null : opdPan({ from: row.startUs - span / 12, to: row.startUs - span / 12 + span }, total, 0)
}

// ---------------------------------------------------------------- the pass in words

export const opdTraced = (p) => p?.how === 'traced'
export const opdHowWord = { traced: 'traced', read: 'read from the API server', inferred: 'inferred' }
export const opdHowHelp = {
  traced: 'Read from the operator while it ran.',
  read: 'Read from the API server.',
  inferred: 'Worked out from what happened just before. It can be wrong.',
}
const objectName = (o) => String(o || '').split('/').pop()

// opdStory is what happened: the server's account, or what is known when it has none.
export function opdStory(p) {
  if (!p) return ''
  if (p.story) return p.story
  const did = p.err ? 'It ended with an error' : p.did || 'What it did is not known'
  const why = p.why?.text ? ` ${p.why.how === 'inferred' ? 'It probably ran because' : 'It ran because'}: ${p.why.text}.` : ''
  return `${did.replace(/\.$/, '')}.${why}`
}

// opdKnownFrom says what a pass that was not traced is known from.
export function opdKnownFrom(p) {
  if (opdTraced(p)) return ''
  return p?.how === 'metrics'
    ? "This pass is known from the operator's own counters only: that it ran, how long it took and how it ended. It wrote nothing to its log."
    : "This pass is known from the operator's log. Its steps and its calls were not recorded, because nothing was tracing it."
}

// opdCost is what the markers cost the pass.
export function opdCost(p) {
  if (!opdTraced(p)) return ''
  const n = p.markers || 0
  const by = n ? ` by ${plural(n, 'marker')}` : ' by the markers'
  return p.pausedUs > 0 ? `The operator was paused for ${opdUs(p.pausedUs)} in total${by}.` : 'What the markers cost this pass was not measured.'
}
export const OPD_DEBUG_BUILD = 'Times are of a debug build, which is slower than the released one.'

// opdSiblings are the other passes of the same controller and object, newest first.
export function opdSiblings(p, list) {
  const seen = new Set([p?.id])
  return (list || []).filter((x) => x.controller === p?.controller && x.object === p?.object && !seen.has(x.id) && seen.add(x.id)).sort((a, b) => b.start - a.start)
}
export function opdNeighbours(p, list) {
  const l = opdSiblings(p, list)
  return { earlier: l.find((x) => x.start < p.start || (x.start === p.start && x.id < p.id)) || null, later: [...l].reverse().find((x) => x.start > p.start || (x.start === p.start && x.id > p.id)) || null }
}
// opdOfferPasses orders the other passes for the picker: the one before this first, then the traced
// ones; those that were not traced have nothing to compare step by step.
export function opdOfferPasses(p, list) {
  const l = opdSiblings(p, list)
  const before = opdTraced(p) ? l.find((x) => x.start < p.start && opdTraced(x)) : null
  return [...(before ? [before] : []), ...l.filter((x) => x !== before && opdTraced(x)), ...l.filter((x) => !opdTraced(x))]
}

// ---------------------------------------------------------------- markers and commands

// opdStopMarker turns a row of a pass into a stop for the same object: the marker that is there with
// its kind changed, or a new one at the line that made the call.
export function opdStopMarker(row, pass, markers) {
  const s = row?.src
  if (!s || row.type === 'gap') return null
  const base = { kind: 'stop', object: pass.object, off: false }
  if (row.type === 'step') {
    if (!s.func && !(s.file && s.line)) return null
    const id = s.marker || (s.func ? `fn:${s.func}` : `src:${s.file}:${s.line}`)
    const m = (markers || []).find((x) => x.id === id)
    return { ...(m || { id, func: s.func || '', ...(s.func ? {} : { file: s.file, line: s.line }), step: s.step || '' }), ...base, label: m?.label || row.name, group: '' }
  }
  if (!(s.file && s.line)) return null
  const id = `src:${s.file}:${s.line}`
  const m = (markers || []).find((x) => x.id === id)
  return { ...(m || { id, file: s.file, line: s.line, step: s.step || '' }), ...base, label: m?.label || row.name, group: '' }
}
export const opdHasStop = (marker, markers) => !!marker && (markers || []).some((m) => m.id === marker.id && m.kind === 'stop' && !m.off && (!m.object || m.object === marker.object))

// opdKubectl is what a pass wrote, as commands, in order.
export const opdKubectl = (p) => (p?.calls || []).filter((c) => c.kubectl && opdIsWrite(c) && !c.noop).map((c) => c.kubectl).join('\n')
export const opdPlace = (x) => (x?.file ? `${x.file}${x.line ? `:${x.line}` : ''}` : '')

// opdStatesRef is the object a call is about, for Kubernetes States.
export function opdStatesRef(c) {
  return c?.group === 'api' && c.kind && c.name && !/List$/.test(c.kind) ? { kind: c.kind, ns: c.ns || '', name: c.name } : null
}

// opdSinceStart is a log line's time in its pass: "+0.64 s".
export const opdSinceStart = (at, p) => (at >= p.start ? `+${at - p.start < 10 ? `${at - p.start} ms` : `${((at - p.start) / 1000).toFixed(2)} s`}` : `${((at - p.start) / 1000).toFixed(2)} s`)

// ---------------------------------------------------------------- two passes

export const OPD_DIFF_KINDS = [['step', 'Steps'], ['call', 'Calls'], ['value', 'Values'], ['result', 'Result'], ['log', 'Log lines'], ['time', 'Time']]
export function opdDiffGroups(rows, { timeless = false } = {}) {
  const known = new Set(OPD_DIFF_KINDS.map(([id]) => id))
  const out = OPD_DIFF_KINDS.map(([id, label]) => ({ id, label, rows: (rows || []).filter((r) => r.what === id) }))
  const rest = (rows || []).filter((r) => !known.has(r.what))
  if (rest.length) out.push({ id: 'other', label: 'Other', rows: rest })
  return out.filter((g) => g.rows.length && !(timeless && g.id === 'time'))
}

// opdPairRows lines two waterfalls up row by row: the same step or call at the same turn is one pair,
// { a, b }, either null.
export function opdPairRows(ra, rb) {
  const id = (r) => `${r.depth}|${r.type}|${r.type === 'step' ? r.src.step || r.name : r.name}`
  const a = ra.filter((r) => r.type !== 'gap'), b = rb.filter((r) => r.type !== 'gap')
  const d = opdLineDiff(a.map(id).join('\n'), b.map(id).join('\n'))
  let i = 0, j = 0
  return d.map((l) => (l.op === '-' ? { a: a[i++], b: null } : l.op === '+' ? { a: null, b: b[j++] } : { a: a[i++], b: b[j++] }))
}

// ---------------------------------------------------------------- what it wrote, across passes

// opdEffects is every call of the passes, newest first, one row each: { key, pass, call }. full holds
// passes read whole, by id; a pass in a list may come without its calls.
export function opdEffects(passes, full) {
  const out = []
  const seen = new Set()
  for (const light of passes || []) {
    const p = full?.get(light.id) || light
    if (seen.has(p.id)) continue
    seen.add(p.id)
    ;(p.calls || []).forEach((c, i) => out.push({ key: `${p.id}/${c.id || i}`, pass: p, call: c, at: c.start || p.start + c.startUs / 1000 }))
  }
  return out.sort((x, y) => y.at - x.at || (x.key < y.key ? 1 : -1))
}
// opdUnread are the traced passes whose calls are not here yet, newest first.
export const opdUnread = (passes, full) => (passes || []).filter((p) => opdTraced(p) && p.durMs >= 0 && !p.calls?.length && !full?.has(p.id) && p.class !== 'quiet')

// opdRunning are the traced passes that have not returned: their calls are read again while they come.
export const opdRunning = (passes) => (passes || []).filter((p) => opdTraced(p) && p.durMs < 0).slice(0, 4)

export function opdFilterEffects(rows, { group = 'writes', kind = '', verb = '', q = '', since = 0, noop = true } = {}) {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean)
  return rows.filter(({ call: c, pass, at }) => {
    if (group === 'writes' ? !opdIsWrite(c) : group === 'reads' ? c.group !== 'api' || opdIsWrite(c) : group !== 'all' && c.group !== group) return false
    if (since && at < since) return false
    if (kind && c.kind !== kind) return false
    if (verb && c.verb !== verb) return false
    if (!noop && c.noop) return false
    if (!words.length) return true
    const text = `${opdCallName(c)} ${c.ns || ''} ${c.text || ''} ${c.err || ''} ${pass?.object || ''}`.toLowerCase()
    return words.every((w) => text.includes(w))
  })
}
export function opdEffectChoices(rows) {
  const tally = (get) => { const m = new Map(); for (const r of rows) { const v = get(r.call); if (v) m.set(v, (m.get(v) || 0) + 1) } return [...m].sort((a, b) => b[1] - a[1] || (a[0] < b[0] ? -1 : 1)) }
  return { kinds: tally((c) => c.kind), verbs: tally((c) => c.verb) }
}

// opdSinceStop is what the operator did since the last stop: { from, rows, stop, says }. While it is
// stopped the stop brings the list itself; once it runs, it is what was recorded after it was let go.
export function opdSinceStop(state, rows) {
  const now = state?.stop
  const list = now ? now.since || [] : null
  const past = [...(state?.stops || [])].sort((a, b) => b.n - a.n)
  const last = now || past[0]
  if (!last) return { stop: null, rows: [], from: 0, says: 'The operator has not been stopped in this session.' }
  const from = now ? 0 : last.until || last.at
  const got = now ? list.map((c, i) => ({ key: `since/${i}`, pass: null, call: c, at: c.start })).sort((x, y) => y.at - x.at) : (rows || []).filter((r) => r.at >= from)
  const w = got.filter((r) => opdIsWrite(r.call)), kept = w.filter((r) => r.call.noop).length
  const since = now ? (now.n > 1 ? `Between stop ${now.n - 1} and stop ${now.n}` : 'Up to this first stop') : `Since stop ${last.n}`
  const says = w.length ? `${since} the operator made ${plural(w.length, 'write')}${kept === w.length ? `, ${kept === 1 ? 'which' : 'all of which'} changed nothing` : kept ? `, ${kept} of which changed nothing` : ''}.` : `${since} the operator wrote nothing.`
  const count = (g) => got.filter((r) => r.call.group === g).length
  const reads = got.length - w.length - count('db') - count('exec')
  const also = [reads > 0 && plural(reads, 'read'), count('db') > 0 && plural(count('db'), 'database call'), count('exec') > 0 && plural(count('exec'), 'command') + ' in pods'].filter(Boolean)
  return { stop: last, rows: got, from, says: also.length ? `${says} It also made ${also.join(', ').replace(/, ([^,]*)$/, ' and $1')}.` : says }
}
