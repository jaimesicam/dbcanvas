import { useSyncExternalStore } from 'react'
import { LEVELS, plural } from './opdShell.js'

// Operator debugger: the model of what is done to the operator from the page. Actions that make it
// reconcile, recipes and how one went, the same by hand, what is kept, and how far "Make debuggable" is.
//
// What the page reads of the server's answers (a field that is missing is left out of the page):
//   GET do          { actions: [{ id, label, says, why (not possible because), danger, undo, fields: [{ name, label,
//                   type: text|number|select|password|textarea, value, current, options, min, max, hint, optional }] }] }
//   POST do/preview { kubectl: [line], says, changes: [text], then: [what the operator will do], warn }
//   POST do/run     { says, kubectl, at (ms), undo: text or { says, kubectl, action, args } }
//   GET recipes     { recipes: [{ id, question, says, level: "watch + snapshot" | "trace" | "step", markers: [opdMarker],
//                   groups: ["api"], trigger: { action, args, says } or text, expect: [], unusual: [], versions, checked, why }] }
//   POST markers/import { added, skipped: [{ func, why }], warnings }
//   GET, POST make  { status: running|done|failed, undo (it is going back), phase, pct, startedAt, steps: [{ label, state }], log: [], error }
//   GET kept        { kept: [{ type, id, at, title, by, sizeBytes, pass | stop | snapshot }], bytes, recent, limits }

const list = (v) => (Array.isArray(v) ? v : v === undefined || v === null || v === '' ? [] : [v])
const str = (v) => (v === undefined || v === null ? '' : String(v))

// ---------------------------------------------------------------- make it reconcile

export const actionsOf = (data) => list(data?.actions).map((a) => {
  const why = str(a.why || a.whyNot)
  return {
    ...a, id: a.id, label: a.label || a.id, says: str(a.says || a.changes || a.hint), why,
    can: a.can ?? a.ok ?? !why, danger: !!(a.danger || a.disruptive), risk: typeof a.danger === 'string' ? a.danger : '', undo: str(a.undo),
    fields: list(a.fields || a.args).map(fieldOf),
  }
})

function fieldOf(f) {
  const name = f.name || f.id
  const type = f.type || f.kind || (list(f.options).length ? 'select' : 'text')
  const now = str(f.current ?? f.now)
  return {
    ...f, name, label: f.label || name, type: f.secret ? 'password' : type, now,
    value: str(f.value ?? f.default ?? (f.secret ? '' : now)), hint: str(f.hint || f.help), required: f.required ?? !f.optional,
    options: list(f.options).map((o) => (o && typeof o === 'object' ? { value: str(o.value), label: str(o.label || o.value) } : { value: str(o), label: str(o) })),
  }
}

export const startArgs = (action, given = {}) => Object.fromEntries((action?.fields || []).map((f) => [f.name, str(given?.[f.name] ?? f.value)]))

// argsWrong is why the fields cannot be sent yet, by field; {} when they can.
export function argsWrong(action, args) {
  const out = {}
  for (const f of action?.fields || []) {
    const v = str(args?.[f.name]).trim()
    if (!v) { if (f.required) out[f.name] = f.type === 'select' ? 'Pick one.' : 'Fill this in.'; continue }
    if (f.type !== 'number') continue
    const n = Number(v)
    if (!Number.isFinite(n)) out[f.name] = 'This has to be a number.'
    else if (f.min !== undefined && n < f.min) out[f.name] = `At least ${f.min}.`
    else if (f.max !== undefined && n > f.max) out[f.name] = `At most ${f.max}.`
  }
  return out
}

// sameAsNow: every field that has a present value still holds it, so the action would change nothing.
export const sameAsNow = (action, args) => {
  const known = (action?.fields || []).filter((f) => f.now && f.type !== 'password' && f.changes !== false)
  return known.length > 0 && known.length === (action?.fields || []).length && known.every((f) => str(args?.[f.name]).trim() === f.now)
}

const b64 = (s) => { try { return btoa(String.fromCharCode(...new TextEncoder().encode(s))) } catch { return '' } }

// hidePasswords takes a typed password out of the lines shown and remembered, plain and in base64.
export function hidePasswords(lines, action, args) {
  const words = (action?.fields || []).filter((f) => f.type === 'password').map((f) => str(args?.[f.name])).filter(Boolean)
  return list(lines).map((l) => words.reduce((s, w) => [w, b64(w)].filter(Boolean).reduce((t, x) => t.split(x).join('••••••'), s), str(l)))
}

export const previewOf = (r) => ({ kubectl: list(r?.kubectl).flatMap((k) => str(k).split('\n')).filter((x) => x.trim()), says: str(r?.says), changes: list(r?.changes).map(str), then: list(r?.then).map(str), warn: str(r?.warn || r?.warning) })

// resultOf is an action's outcome. undo is said, and is an action of its own when it can be run from here.
export function resultOf(r, action) {
  const u = r?.undo
  const o = u && typeof u === 'object' ? u : null
  return {
    says: str(r?.says || r?.did || r?.message) || `${action?.label || 'It'} was run.`,
    kubectl: previewOf(r).kubectl, then: previewOf(r).then,
    undo: { says: str(o ? o.says || o.text : u) || str(action?.undo), kubectl: list(o?.kubectl).map(str), action: o?.action || '', args: o?.args || {} },
    at: Number(r?.at) || 0,
  }
}

// passAfter is the pass an action most likely caused: the first that began after it and did something,
// or the first at all while none has. The clocks of the cluster and this browser differ a little, so a
// second of slack is allowed.
export function passAfter(passes, at) {
  const rows = list(passes).filter((p) => p.start >= at - 1000).sort((a, b) => a.start - b.start)
  return rows.find((p) => p.class !== 'quiet') || rows[0] || null
}

// ---------------------------------------------------------------- what was done, for By hand

const KEEP = 60
const done = new Map() // src → [{ at, label, kubectl }]
const seen = new Set()
const tell = () => seen.forEach((f) => f())
const listen = (f) => { seen.add(f); return () => seen.delete(f) }
const NONE = []

export function noteDone(src, entry) {
  if (!entry?.kubectl?.length) return
  done.set(src, [...(done.get(src) || []), entry].slice(-KEEP))
  tell()
}
export const doneOf = (src) => done.get(src) || NONE
export const useDone = (src) => useSyncExternalStore(listen, () => doneOf(src), () => doneOf(src))

// kubectlDone joins what this page ran with the kubectl lines other viewers and the server put in the
// session's log, in order, each once.
export function kubectlDone(mine, log) {
  const out = list(mine).map((d) => ({ at: d.at, label: d.label, lines: d.kubectl }))
  const have = new Set(out.flatMap((d) => d.lines))
  for (const l of list(log)) {
    const m = /(?:^|[\s:$])(kubectl\s.+)$/s.exec(str(l.text ?? l.msg ?? l))
    if (!m || have.has(m[1].trim())) continue
    have.add(m[1].trim())
    out.push({ at: Number(l.at) || Date.parse(l.at) || 0, label: l.by || l.name || 'Session log', lines: [m[1].trim()] })
  }
  return out.sort((a, b) => a.at - b.at)
}

// yamlOf takes a marker set as it comes: the YAML itself, or JSON that holds it.
export function yamlOf(text) {
  try { const j = JSON.parse(text); if (typeof j?.yaml === 'string') return j.yaml } catch { /* it is YAML */ }
  return str(text)
}

// ---------------------------------------------------------------- recipes

// verdictOf is the server's reading of a run: { tone, says, rows }, null while there is none.
export function verdictOf(r) {
  const v = r?.verdict
  return v?.says ? { tone: v.tone || 'quiet', says: str(v.says), rows: list(v.rows).filter((x) => x?.text) } : null
}

const RANK = LEVELS.map((l) => l.id)

// levelOf is the highest of a recipe's levels: "watch + snapshot" is watch, and takes a snapshot.
export function levelOf(text) {
  const words = list(text).join(' ').toLowerCase()
  return { level: [...RANK].reverse().find((l) => words.includes(l)) || 'watch', snapshot: words.includes('snapshot') }
}

const triggerOf = (t) => {
  if (!t) return null
  if (typeof t === 'string') return { action: '', args: {}, says: t }
  return { ...t, action: t.action || t.id || '', args: t.args || {}, says: str(t.says || t.label || t.text) }
}

export const recipesOf = (data) => list(data?.recipes || data).map((r) => {
  const l = levelOf(r.level || r.levels)
  const why = str(r.why || r.whyNot || r.problem)
  return {
    ...r, title: r.question || r.title || r.name || r.id, says: str(r.says || r.hint || r.note), level: l.level, snapshot: r.snapshot ?? l.snapshot,
    markers: list(r.markers), groups: Array.isArray(r.groups) ? Object.fromEntries(r.groups.map((g) => [g, true])) : r.groups || {}, trigger: triggerOf(r.trigger),
    expect: list(r.expect || r.expected).map(str), unusual: list(r.unusual).map(str), versions: list(r.versions || r.version).map(str).join(', '), checked: list(r.checked).map(str).join(', '),
    why, can: r.can ?? r.ok ?? !why,
  }
})

export const byLevel = (recipes) => LEVELS.map((l) => ({ ...l, rows: recipes.filter((r) => r.level === l.id) })).filter((g) => g.rows.length)

export const levelText = (r) => [LEVELS.find((l) => l.id === r.level)?.label, r.snapshot ? 'Snapshot' : ''].filter(Boolean).join(' + ')

// recipeBlocked is why a recipe cannot be run on this operator now; '' when it can.
export function recipeBlocked(r, { level = 'step', driving = true, driver = '' } = {}) {
  if (!r.can) return r.why || 'This recipe does not fit this operator.'
  const needs = r.level !== 'watch' || r.snapshot || r.markers.some((m) => !m.off)
  if (needs && level === 'watch') return 'This operator runs its release build. It can be watched, not traced: make it debuggable first.'
  if (needs && !driving) return `${driver || 'Somebody else'} is driving this session. Take over to set markers.`
  return ''
}

// shortFunc is a Delve function name as a person says it: "deploy", "Backup Reconcile" keeps its package.
export function shortFunc(spec) {
  const s = str(spec).replace(/\[[^\]]*\]/g, '')
  const m = /([\w-]+)\.\(\*?(\w+)\)\.(.+)$/.exec(s)
  if (m) return m[3] === 'Reconcile' ? `${m[1]} Reconcile` : m[3]
  return s.slice(s.lastIndexOf('/') + 1)
}

// markerText is a marker's rule in words.
export function markerText(m) {
  const where = m.watch ? `${m.watch} is written` : m.label || shortFunc(m.func) || `${str(m.file).split('/').pop()}:${m.line}`
  const verb = m.watch ? 'stop when' : m.kind === 'trace' ? 'read at' : m.kind === 'once' ? 'stop once at' : 'stop at'
  return [
    `${verb} ${where}${m.return ? ', where it returns' : ''}`, m.cond ? `when ${m.cond}` : '', m.object ? `only for ${m.object}` : '',
    m.hit ? `on hit ${str(m.hit).replace(/^==\s*/, '')}` : '',
  ].filter(Boolean).join(' · ')
}
export const KIND_MARK = { trace: '◇', stop: '●', once: '◐' }
export const KIND_WORD = { trace: 'trace', stop: 'stop', once: 'stop once' }

const keyOf = (m) => m.id || (m.watch ? `watch:${m.watch}` : m.func ? `fn:${m.func}${m.return ? ':return' : ''}` : `src:${m.file}:${m.line}`)

// placePlan is what a recipe changes in the session, and what puts it back: its markers, the ones of
// the user's own that it stands in for, the level and the groups.
export function placePlan(recipe, state) {
  const mine = recipe.markers.map((m) => ({ ...m, id: keyOf(m), group: m.group || `recipe:${recipe.id}` }))
  const ids = new Set(mine.map((m) => m.id))
  const now = state || {}
  const groups = Object.fromEntries(Object.entries(recipe.groups).filter(([g, on]) => !!now.groups?.[g] !== !!on))
  return {
    set: mine, groups, level: recipe.level !== 'watch' && now.level !== recipe.level ? recipe.level : '',
    back: {
      ids: [...ids], markers: list(now.markers).filter((m) => ids.has(m.id) && m.group !== `recipe:${recipe.id}`),
      groups: Object.fromEntries(Object.keys(groups).map((g) => [g, !!now.groups?.[g]])), level: recipe.level !== 'watch' && now.level !== recipe.level ? now.level || '' : '',
    },
  }
}

// leftOf is the markers of a run that are still in the session, wherever they were set from.
export const leftOf = (run, state) => list(state?.markers).filter((m) => m.group === `recipe:${run?.recipe?.id}` || (run?.back?.ids || []).includes(m.id))

// ---- the run itself, one per operator. It outlives the tab it was started from, and a reload.

const runs = new Map()
const RUN = 'dbcanvas.opdRecipe.'
export function runOf(src) {
  if (!runs.has(src)) {
    let r = null
    try { r = JSON.parse(sessionStorage.getItem(RUN + src)) } catch { /* none, or no storage */ }
    runs.set(src, r)
  }
  return runs.get(src)
}
export function setRun(src, run) {
  runs.set(src, run)
  try { run ? sessionStorage.setItem(RUN + src, JSON.stringify(run)) : sessionStorage.removeItem(RUN + src) } catch { /* private mode */ }
  tell()
}
export const patchRun = (src, more) => { const r = runOf(src); if (r) setRun(src, { ...r, ...more }) }
export const useRun = (src) => useSyncExternalStore(listen, () => runOf(src), () => runOf(src))

export const passesOf = (run, passes) => list(passes).filter((p) => p.start >= (run?.at || 0) - 1000 && (!run?.until || p.start <= run.until)).sort((a, b) => b.start - a.start)

const QUIET_MS = 30000
const RECENT_MS = 600000

// readRun reads what came of a recipe from the passes, the stop and the markers. It says what was seen,
// never that the recipe's question is answered: what to expect stands beside it.
export function readRun(run, { passes, state, errors, loops, now = Date.now() } = {}) {
  const rows = passesOf(run, passes)
  const lines = []
  const mine = leftOf(run, state)
  const lost = mine.filter((m) => !m.verified && !m.off)
  if (lost.length) lines.push({ tone: 'warn', text: `${plural(lost.length, 'marker')} could not be placed: ${lost.map((m) => `${m.label || shortFunc(m.func)}${m.message ? ` (${m.message})` : ''}`).join('; ')}.` })
  if (state?.trace?.tripped) lines.push({ tone: 'warn', text: 'The markers cost the operator too much time and were taken off. Passes after that are incomplete.' })
  const hits = mine.reduce((n, m) => n + (Number(m.hits) || 0), 0)
  const armed = mine.length - lost.length
  const long = now - (run?.triggeredAt || run?.at || now) > QUIET_MS

  const stop = state?.status === 'stopped' ? state.stop || {} : null
  const running = rows.filter((p) => p.durMs < 0)
  const bad = rows.filter((p) => p.class === 'errors' || p.err)
  const wrote = rows.filter((p) => p.class === 'changes' || p.writes > 0)
  const loop = list(loops).find((l) => rows.some((p) => !l.object || l.object === p.object))

  if (loop) lines.push({ tone: 'warn', text: str(loop.says || loop.text) || `${loop.object} is changed on every pass.` })
  if (bad.length) {
    const texts = [...new Set(bad.map((p) => p.err || p.did).filter(Boolean))]
    lines.push({ tone: 'danger', text: `${plural(bad.length, 'pass', 'passes')} ended in an error: ${texts.slice(0, 2).join(' · ')}${texts.length > 2 ? ` and ${texts.length - 2} more` : ''}`, pass: bad[0].id })
  } else if (!rows.length) {
    // An error of hours ago that has not come back is not what it does now.
    const e = list(errors).find((x) => !x.last || x.last > (run?.at || now) - RECENT_MS)
    if (e) lines.push({ tone: 'warn', text: `Before this run the operator was already failing: ${str(e.msg || e.text || e.message)}` })
  }
  if (wrote.length) {
    const did = [...new Set(wrote.map((p) => p.did).filter(Boolean))]
    lines.push({ tone: 'ok', text: `${plural(wrote.length, 'pass', 'passes')} changed something: ${did.slice(0, 3).join(' · ')}${did.length > 3 ? ` and ${did.length - 3} more` : ''}`, pass: wrote.at(-1).id })
  }
  if (armed && hits === 0 && rows.length && long) lines.push({ tone: 'quiet', text: 'None of its markers was reached: the operator did not get to that code in these passes.' })

  const n = plural(rows.length, 'pass', 'passes')
  const head = stop && (run?.recipe?.level === 'step' || mine.some((m) => m.id === stop.marker)) ? { tone: 'warn', title: `The operator is stopped${stop.frames?.[0]?.name ? ` in ${shortFunc(stop.frames[0].name)}` : ''}`, stop: stop.n }
    : bad.length && bad[0] === rows[0] ? { tone: 'danger', title: 'The last pass failed' }
      : !rows.length ? { tone: 'quiet', title: long ? 'No pass has come yet' : 'Waiting for the first pass', text: long ? 'Nothing made the operator work on this. Make it reconcile, or check that it runs.' : '' }
        : bad.length ? { tone: 'warn', title: `${n}, some with an error` }
          : wrote.length ? { tone: 'ok', title: `${n}, ${wrote.length} with a change` }
            : running.length === rows.length ? { tone: 'quiet', title: 'A pass is running' }
              : { tone: 'quiet', title: `${n}, nothing changed` }
  return { ...head, lines, passes: rows, running: running.length, hits }
}

// ---------------------------------------------------------------- by hand

function locOf(m, buildDir) {
  if (m.func && !m.return) return m.func
  const file = m.atFile || m.file
  const line = m.atLine || m.line
  if (!file || !line) return ''
  if (file.startsWith('mod:')) return `/go/pkg/mod/${file.slice(4)}:${line}`
  if (file.startsWith('std:')) return `/usr/local/go/src/${file.slice(4)}:${line}`
  return `${buildDir ? `${buildDir.replace(/\/$/, '')}/` : ''}${file}:${line}`
}

const hitArg = (h) => { const m = /^\s*(==|!=|>=|<=|>|<|%)?\s*(\d+)\s*$/.exec(str(h)); return m ? `${m[1] || '=='} ${m[2]}` : '' }

// dlvScript is the current markers as commands Delve takes (dlv connect … --init file).
// The names of the operator's requests and of the build's folders are those of the four Percona releases. A marker that
// Delve has no command for is there as a remark with the reason.
export function dlvScript(markers, target = {}) {
  const out = [`# ${target.operator || 'operator'} ${target.operatorVer || ''}`.trimEnd() + ', markers from DBCanvas']
  const on = list(markers).filter((m) => !m.off)
  on.forEach((m, i) => {
    out.push('', `# ${markerText(m)}`)
    if (m.watch) { out.push('# a value can be watched only while stopped where it exists; then:', `# watch -w ${m.watch}`); return }
    const loc = locOf(m, target.buildDir)
    if (!loc) { out.push(m.func ? `# place it at each return of the function: funcs ${shortFunc(m.func)}, then break <file>:<line>` : '# this marker names no place'); return }
    const name = `m${i + 1}` // Delve takes letters and digits
    out.push(`${m.kind === 'trace' ? 'trace' : 'break'} ${name} ${loc}`)
    const conds = [m.cond]
    if (m.object && /\.Reconcile$/.test(str(m.func))) {
      const [ns, n] = m.object.includes('/') ? m.object.split('/') : ['', m.object]
      // Each Reconcile names its request as its authors did.
      const req = /(^|\/)(ps|psbackup|psrestore|standalone_pgadmin|crunchybridgecluster)\.\(/.test(m.func) ? 'req' : 'request'
      conds.push(`${req}.NamespacedName.Name == ${JSON.stringify(n)}`, ns ? `${req}.NamespacedName.Namespace == ${JSON.stringify(ns)}` : '')
    } else if (m.object) out.push(`# DBCanvas keeps this to passes over ${m.object}; Delve alone stops for every object`)
    const c = conds.filter(Boolean)
    if (c.length) out.push(`condition ${name} ${c.length > 1 ? c.map((x) => `(${x})`).join(' && ') : c[0]}`)
    const hit = m.kind === 'once' ? '== 1' : hitArg(m.hit)
    if (hit) out.push(`condition -hitcount ${name} ${hit}`)
    for (const e of list(m.exprs)) out.push(`on ${name} print ${e}`)
  })
  if (!on.length) out.push('', '# no markers are set')
  return `${out.join('\n')}\n\ncontinue\n`
}

const sq = (s) => (/^[\w./:@=-]+$/.test(s) ? s : `'${str(s).replaceAll("'", "'\\''")}'`)

const DEPLOYMENT = { pxc: 'percona-xtradb-cluster-operator', ps: 'percona-server-mysql-operator', psmdb: 'percona-server-mongodb-operator', pg: 'percona-postgresql-operator' }
const PORT = 30400

// connectLines are the ways to reach the same Delve from a shell, markers.dlv being the script.
export function connectLines(t = {}) {
  const out = []
  const go = (addr) => `dlv connect ${addr} --init markers.dlv`
  if (t.hostPort > 0) out.push({ label: 'On the computer that runs DBCanvas', text: go(`127.0.0.1:${t.hostPort}`) })
  if (t.level !== 'watch' && DEPLOYMENT[t.operator]) {
    out.push({ label: 'Anywhere kubectl reaches this cluster', text: `kubectl port-forward -n ${sq(t.namespace || 'default')} svc/${DEPLOYMENT[t.operator]}-delve ${PORT}:40000 &\n${go(`127.0.0.1:${PORT}`)}` })
  }
  return out
}

// watchLines are Watch by hand: the operator's log, and the numbers of its passes.
export function watchLines(t = {}) {
  const d = DEPLOYMENT[t.operator]
  if (!d) return []
  const at = `-n ${sq(t.namespace || 'default')}`
  return [
    { label: 'The operator\u2019s log', text: `kubectl logs ${at} deploy/${d} -f --tail=100` },
    { label: 'Passes and errors so far, by controller', text: `kubectl port-forward ${at} deploy/${d} 8080:8080 &\ncurl -s http://127.0.0.1:8080/metrics | grep -E 'controller_runtime_reconcile_(total|errors_total)|workqueue_depth'` },
  ]
}

// ---------------------------------------------------------------- reports

export const reportName = (kind, id, target) => `operator-${[target?.cluster || target?.label || target?.operator, kind, kind === 'session' ? '' : id].map((x) => str(x).replace(/[^\w.-]+/g, '-')).filter(Boolean).join('-')}.md`

// mdParts splits Markdown into its tables, which the app's renderer leaves alone, and the text between.
export function mdParts(text) {
  const out = []
  let plain = []
  const flush = () => { if (plain.join('').trim()) out.push({ text: plain.join('\n') }); plain = [] }
  const cells = (l) => l.trim().replace(/^\||\|$/g, '').split(/(?<!\\)\|/).map((c) => c.trim().replaceAll('\\|', '|'))
  const rows = str(text).split('\n')
  let fence = ''
  for (let i = 0; i < rows.length; i++) {
    const f = /^\s*(```+|~~~+)/.exec(rows[i])?.[1]
    if (f) { fence = fence ? (rows[i].trim().startsWith(fence) ? '' : fence) : f; plain.push(rows[i]); continue }
    if (!fence && rows[i].includes('|') && /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/.test(rows[i + 1] || '')) {
      flush()
      const t = { head: cells(rows[i]), rows: [] }
      for (i += 2; i < rows.length && rows[i].trim() && rows[i].includes('|'); i++) t.rows.push(cells(rows[i]))
      i--
      out.push(t)
    } else plain.push(rows[i])
  }
  flush()
  return out
}

// ---------------------------------------------------------------- kept things

export const KEPT = {
  pass: { label: 'Passes', one: 'pass' },
  stop: { label: 'Stops', one: 'stop' },
  snapshot: { label: 'Snapshots', one: 'snapshot' },
}

// keptOf is what is on disk as rows, newest first, whether it comes as one list or three.
export function keptOf(data) {
  const rows = [
    ...list(data?.kept || data?.items).map((x) => ({ ...x, kind: x.what || x.type || x.kind || 'pass' })),
    ...list(data?.passes).map((x) => ({ x, ...x, kind: 'pass' })), ...list(data?.stops).map((x) => ({ x, ...x, kind: 'stop' })), ...list(data?.snapshots).map((x) => ({ x, ...x, kind: 'snapshot' })),
  ]
  return rows.filter((r) => KEPT[r.kind]).map((r) => {
    const x = r.x || r.pass || r.stop || r.snapshot || r
    const at = Number(r.at || x.at || x.start) || Date.parse(r.at || '') || 0
    const f = list(x.frames)[0]
    const title = r.title || r.name || {
      pass: () => [x.controller, x.object].filter(Boolean).join(' · ') || 'A pass',
      stop: () => (f ? `Stop ${x.n || ''} in ${shortFunc(f.name)}`.replace('  ', ' ') : `Stop ${x.n || ''}`.trim()),
      snapshot: () => `Snapshot of ${plural(x.total || 0, 'goroutine')}`,
    }[r.kind]()
    const says = { pass: () => [x.why?.text, x.did].filter(Boolean).join(': '), stop: () => x.detail || (f ? `${f.file}:${f.line}` : ''), snapshot: () => x.verdict }[r.kind]()
    return { id: str(r.id ?? x.id ?? (x.n && `stop-${x.n}`)), n: x.n, kind: r.kind, at, title, says: str(r.says || says), note: str(r.note), by: str(r.by || x.by), kept: r.kept ?? x.kept ?? false, bytes: Number(r.sizeBytes || r.bytes || r.size) || 0, tone: x.tone || '', x }
  }).sort((a, b) => b.at - a.at)
}

// keptSays is how much is on disk, and what of it goes by itself.
export function keptSays(d) {
  const r = d?.recent
  const l = d?.limits
  const own = d?.bytes > 0 ? `They take ${bytesText(d.bytes)}. ` : ''
  if (!l) return own.trim()
  return `${own}${r?.passes ? `${plural(r.passes, 'traced pass', 'traced passes')} more ${r.passes === 1 ? 'is' : 'are'} on disk (${bytesText(r.bytes)}); they` : 'Traced passes that are not kept'} go after ${l.days} days or over ${bytesText(l.bytes)}.`
}

export const bytesText = (n) => (n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : n >= 1024 ? `${Math.round(n / 1024)} kB` : `${n} B`)

// ---------------------------------------------------------------- make debuggable

const OK = ['done', 'ok', 'ready', 'listening', 'released']
const BAD = ['error', 'failed', 'reverted']

// progressOf is how far the build and the restart are: state is idle, running, done or failed.
export function progressOf(p) {
  const word = str(p?.status || p?.state).toLowerCase()
  const error = str(p?.error || (BAD.includes(word) ? p?.message : ''))
  const state = error || BAD.includes(word) ? 'failed' : p?.running || p?.making || ['running', 'making', 'building', 'undoing', 'started'].includes(word) ? 'running' : OK.includes(word) || p?.done === true ? 'done' : 'idle'
  const steps = list(p?.steps).map((s) => (typeof s === 'string' ? { label: s } : { ...s, label: s.label || s.name || s.text }))
  const at = steps.findIndex((s) => ['running', 'now', 'active'].includes(s.state || s.status))
  return {
    state, error, undo: !!(p?.undo || p?.what === 'unmake' || p?.kind === 'unmake'), phase: str(p?.phase || p?.step || p?.says), pct: Math.max(0, Math.min(100, Math.round(Number(p?.pct ?? p?.percent ?? 0)))),
    started: Number(p?.startedAt || p?.started) || Date.parse(p?.startedAt || p?.started || '') || 0,
    steps: steps.map((s, i) => {
      const w = s.state || s.status
      return { ...s, state: w ? (OK.includes(w) ? 'done' : BAD.includes(w) ? 'failed' : ['running', 'now', 'active'].includes(w) ? (state === 'failed' ? 'failed' : 'running') : 'waiting') : s.done ? 'done' : at >= 0 && i < at ? 'done' : state === 'done' ? 'done' : 'waiting' }
    }),
    log: list(p?.log || p?.lines).map((l) => str(l?.text ?? l)),
  }
}

// ---------------------------------------------------------------- a question another tab sends here

let wanted = ''
export const askRecipe = (id) => { wanted = id; tell() }
export const takeRecipe = () => { const w = wanted; wanted = ''; return w }
export const useAsked = () => useSyncExternalStore(listen, () => wanted, () => wanted)
