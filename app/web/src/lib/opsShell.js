import { MONTHS, fmtDateTime, fmtShort, fmtTime, parts, timeZoneMode } from './time.js'

// opsShell.js: what Operator Summary's page works out from a report (app/opstypes.go). Pure functions.

// matcher(report, filters) → (ref, severity?) → does it pass the filter chips.
//
// A pod filter keeps the pod, the workload it belongs to, the node it is on and the claims named after
// it. A node filter keeps the node, its pods and what those belong to. A namespace leaves
// objects without one (nodes, volumes) in. ref may be a list: one that passes is enough.
export function matcher(report, filters = {}) {
  const { ns = '', node = '', pod = '', severity = '' } = filters
  if (!ns && !node && !pod && !severity) return () => true
  const on = new Map() // pod → { node, part, ns }
  for (const n of report?.nodes || []) for (const p of n.pods || []) on.set(p.obj.name, { node: n.name, part: p.part || '', ns: p.obj.ns || '' })
  const lit = node || pod ? { pods: new Set(), parts: new Set(), nodes: new Set() } : null
  if (lit) {
    for (const [name, at] of on) {
      if ((pod && name !== pod) || (node && at.node !== node)) continue
      lit.pods.add(name)
      if (at.part) lit.parts.add(at.part)
      if (at.node) lit.nodes.add(at.node)
    }
    if (pod && !node) lit.pods.add(pod)
    if (node && !pod) lit.nodes.add(node)
  }
  const one = (r) => {
    if (!r) return false
    if (ns && r.ns && r.ns !== ns) return false
    if (!lit) return true
    if (r.kind === 'Pod') return lit.pods.has(r.name) || (!!node && !pod && r.node === node)
    if (r.kind === 'Node') return lit.nodes.has(r.name)
    if (r.kind === 'PersistentVolumeClaim') return [...lit.pods].some((p) => r.name === p || r.name.endsWith(`-${p}`))
    return lit.parts.has(r.name) || lit.parts.has(`${r.kind}/${r.name}`)
  }
  return (ref, sev) => {
    if (severity && sev !== undefined && sev !== severity) return false
    if (!ns && !lit) return true
    return Array.isArray(ref) ? ref.some(one) : one(ref)
  }
}

// whole fills in what the server left out, so that no part of the page has to ask whether a list is there.
export function whole(r) {
  const l = (v) => v || []
  return { ...r, account: r.account || {}, coverage: r.coverage || {}, counts: r.counts || {}, clusters: l(r.clusters), tiles: l(r.tiles), findings: l(r.findings), folds: l(r.folds), missing: l(r.missing),
    nodes: l(r.nodes).map((n) => ({ ...n, pods: l(n.pods) })), problems: l(r.problems).map((p) => ({ ...p, steps: l(p.steps).map((s) => ({ ...s, evidence: l(s.evidence) })) })), ...(r.db ? { db: { ...r.db, members: l(r.db.members) } } : {}) }
}

export const refKey = (o) => (o ? `${o.kind}/${o.ns || ''}/${o.name}` : '')

// objsOf is every object a problem touches, once.
export function objsOf(p) {
  const out = new Map()
  for (const o of [p?.obj, ...(p?.objs || []), ...(p?.steps || []).map((s) => s.obj)]) if (o) out.set(refKey(o), o)
  return [...out.values()]
}

// shownProblems is the list on screen: not set aside, passing the chips.
export const shownProblems = (report, matches) => (report?.problems || []).filter((p) => !p.aside && matches(objsOf(p), p.severity))

export const evidenceOf = (p) => (p?.steps || []).flatMap((s, i) => (s.evidence || []).map((e) => ({ ...e, step: i })))

export const plural = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`

// clusterText is what the picker says: "pxc/cluster1 · 1 of 2 clusters".
export function clusterText(report) {
  const l = report?.clusters || []
  if (!l.length) return ''
  const i = l.findIndex((c) => c.id === report.cluster)
  if (i < 0) return l.length === 1 ? l[0].label : `All ${l.length} clusters`
  return l.length === 1 ? l[0].label : `${l[i].label} · ${i + 1} of ${l.length} clusters`
}

export const captureName = (r) => r?.dump?.note || r?.dump?.fileName || r?.dump?.cluster || r?.name || 'This capture'

// ago says how long before the capture something was: the capture is the page's "now".
export function ago(ms, now) {
  if (!ms || !now) return ''
  const s = Math.round((now - ms) / 1000)
  if (Math.abs(s) < 5) return 'at the capture'
  const a = Math.abs(s)
  const t = a < 90 ? `${a} s` : a < 5400 ? `${Math.round(a / 60)} min` : a < 172800 ? `${Math.round(a / 3600)} h` : `${Math.round(a / 86400)} days`
  return `${t} ${s < 0 ? 'after' : 'before'} the capture`
}

// sinceText is a problem's time: "since 13:12, still happening at the capture".
export function sinceText(p, now, fmt) {
  const same = (a, b) => fmt.date(a) === fmt.date(b)
  const at = (t) => (same(t, now) ? fmt.time(t, { seconds: false }) : fmt.short(t))
  if (p.sinceHow && !p.since) return p.sinceHow
  if (p.stake === 'a deadline' && p.since > now) return `on ${fmt.short(p.since)}`
  if (!p.since) return p.now ? 'still happening at the capture' : 'over at the capture'
  return `since ${at(p.since)}, ${p.now ? 'still happening at the capture' : 'over at the capture'}`
}

export const bytes = (n) => {
  if (!(n > 0)) return ''
  const u = ['B', 'KiB', 'MiB', 'GiB']
  const i = Math.min(3, Math.floor(Math.log2(n) / 10))
  const v = n / 1024 ** i
  return `${v >= 10 || i === 0 ? Math.round(v) : v.toFixed(1)} ${u[i]}`
}

// commandsOf is every command of a problem's next steps, to paste as one.
export const commandsOf = (p) => (p?.next || []).filter((n) => n.cmd).map((n) => `# ${n.title}\n${n.cmd}`).join('\n\n')

// asksText is the request for whoever runs the cluster where the server has not written one.
export function asksText(asks) {
  const l = (asks || []).filter((a) => a.cmd)
  if (!l.length) return ''
  return ['To go on we need a little more from the cluster. These commands only read:', '', ...l.flatMap((a, i) => [`${i + 1}. ${a.what}${a.cost ? ` (${a.cost})` : ''}`, '', ...a.cmd.split('\n').map((c) => `    ${c}`), ''])].join('\n').trimEnd()
}

// zoned is a sentence of the server with its UTC times in the zone the page shows. The server writes "13:12
// UTC" for the day of the capture (at) and "19 Dec 02:00 UTC" for another one.
const SAID = /(?:(\d{1,2}) ([A-Z][a-z]{2}) (?:(\d{4}) )?|(\d{4}-\d\d-\d\d)[ T])?(\d\d):(\d\d)(?::(\d\d)(?:\.\d+)?)?(?: UTC|Z)\b/g
export function zoned(text, at) {
  if (!text || timeZoneMode() === 'utc') return text
  const now = new Date(at || Date.now())
  return String(text).replace(SAID, (all, day, mon, year, iso, h, m, s) => {
    const mo = mon ? MONTHS.indexOf(mon) : 0
    if (mo < 0) return all
    const d = iso ? new Date(`${iso}T${h}:${m}:${s || '00'}Z`) : new Date(Date.UTC(year ? Number(year) : now.getUTCFullYear(), mon ? mo : now.getUTCMonth(), day ? Number(day) : now.getUTCDate(), h, m, s || 0))
    if (Number.isNaN(d.getTime())) return all
    // In January, "19 Dec" is last year's.
    if (mon && !year && d - now > 200 * 864e5) d.setUTCFullYear(d.getUTCFullYear() - 1)
    const a = parts(d), b = parts(now)
    if (a.y === b.y && a.mo === b.mo && a.d === b.d) return fmtTime(d, { seconds: !!s })
    return iso || year ? fmtDateTime(d, { seconds: !!s }) : fmtShort(d, { seconds: !!s })
  })
}
