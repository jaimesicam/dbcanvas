// Query Runner — the scenario as the page holds it, and everything worked out from it
// without the server: defaults, the request sent to the server, client-side checks that
// mirror the server's (app/queryrun_model.go), the plan each lane draws before a run,
// rules read as sentences, and YAML import/export.

export const MAX_CARDS = 16
export const MAX_THREADS = 64
export const MAX_TIME_S = 3600

// Card colours: distinct in hue and in lightness, so a lane and its chart series pair up
// in greyscale too.
export const CARD_COLORS = ['#6246ea', '#0e8a5f', '#c2410c', '#2f7bea', '#a21caf', '#a15f00', '#0e7490', '#5d5a72']
export const colorOf = (i) => CARD_COLORS[i % CARD_COLORS.length]

let seq = 0
export const newCardId = () => `c${Date.now().toString(36)}${(seq++).toString(36)}`

export function newCard(n, base = {}) {
  return {
    id: newCardId(), label: `Query ${n}`, stackId: 0, nodeId: '', database: '', account: '',
    setupSQL: '', sql: 'SELECT 1', teardownSQL: '',
    txn: { mode: '', isolation: '', end: '' },
    threads: 1, count: 1, timeLimitS: 60,
    pace: { perS: 0, thinkMs: 0 },
    start: { kind: '' },
    gate: { enabled: false, on: 'text', pattern: '', condition: 'match', minAgeMs: 0, pollMs: 0, check: 'every' },
    stop: { gateCloses: false, afterCard: '', onError: false, errorPct: 0 },
    keepResults: 1, leaveRunning: false, skip: false,
    ...base,
  }
}

export function emptyScenario() {
  return { name: 'Untitled scenario', note: '', cards: [], cleanupSQL: '', expect: [], faults: [] }
}

const num = (v, d = 0) => {
  const n = Number(v)
  return Number.isFinite(n) ? n : d
}

// normalizeCard fills a card read from anywhere (a preset, an import, a saved run) with
// the defaults the editor expects, and gives it an id when it has none.
export function normalizeCard(c, i = 0) {
  const d = newCard(i + 1)
  const out = { ...d, ...c }
  out.id = c?.id && /^[A-Za-z0-9_-]{1,40}$/.test(c.id) ? c.id : d.id
  out.txn = { ...d.txn, ...(c?.txn || {}) }
  out.pace = { ...d.pace, ...(c?.pace || {}) }
  out.start = { ...d.start, ...(c?.start || {}) }
  out.gate = { ...d.gate, ...(c?.gate || {}) }
  if (out.gate.metric) out.gate.metric = { sql: '', op: '>', value: 0, ...out.gate.metric }
  out.stop = { ...d.stop, ...(c?.stop || {}) }
  if (c && c.label == null) out.label = `Query ${i + 1}`
  return out
}

export function normalizeScenario(sc) {
  const s = { ...emptyScenario(), ...(sc || {}) }
  // A listed scenario's name is its file's stem; its title is the name it gives itself.
  if (sc && sc.title) s.name = sc.title
  s.cards = (s.cards || []).map(normalizeCard)
  s.expect = Array.isArray(s.expect) ? s.expect : []
  s.faults = Array.isArray(s.faults) ? s.faults.map((f) => ({ ...f, confirm: undefined })) : []
  if (s.evidence && typeof s.evidence !== 'object') delete s.evidence
  return s
}

// cardToSpec is a card as the server reads it (qrCardSpec): numbers as numbers, and the
// empty parts left out.
export function cardToSpec(c) {
  const g = c.gate || {}
  const spec = {
    id: c.id, label: (c.label || '').trim(), stackId: num(c.stackId), nodeId: c.nodeId || '', database: c.database || '', account: c.account || '',
    setupSQL: c.setupSQL || '', sql: c.sql || '', teardownSQL: c.teardownSQL || '',
    threads: num(c.threads), count: num(c.count), timeLimitS: num(c.timeLimitS),
    keepResults: num(c.keepResults), leaveRunning: !!c.leaveRunning, skip: !!c.skip,
  }
  if (c.txn?.mode === 'iteration') spec.txn = { mode: 'iteration', isolation: c.txn.isolation || '', end: c.txn.end || '' }
  if (num(c.pace?.perS) > 0) spec.pace = { perS: num(c.pace.perS) }
  else if (num(c.pace?.thinkMs) > 0) spec.pace = { thinkMs: num(c.pace.thinkMs) }
  const st = c.start || {}
  if (st.kind === 'delay') spec.start = { kind: 'delay', delayMs: num(st.delayMs) }
  else if (st.kind === 'card') spec.start = { kind: 'card', card: st.card, event: st.event || 'starts', minRunningMs: num(st.minRunningMs) }
  else if (st.kind === 'gate') spec.start = { kind: 'gate' }
  if (g.enabled) {
    spec.gate = { enabled: true, on: g.on || 'text', condition: g.condition || 'match', check: g.check || 'every' }
    if (g.on === 'metric') spec.gate.metric = { sql: g.metric?.sql || '', op: g.metric?.op || '>', value: num(g.metric?.value) }
    else spec.gate.pattern = g.pattern || ''
    if (num(g.minAgeMs) > 0) spec.gate.minAgeMs = num(g.minAgeMs)
    if (num(g.pollMs) > 0) spec.gate.pollMs = num(g.pollMs)
  }
  const sp = c.stop || {}
  if (sp.gateCloses || sp.afterCard || sp.onError || num(sp.errorPct) > 0) {
    spec.stop = {}
    if (sp.gateCloses) spec.stop.gateCloses = true
    if (sp.afterCard) spec.stop.afterCard = sp.afterCard
    if (sp.onError) spec.stop.onError = true
    if (num(sp.errorPct) > 0) spec.stop.errorPct = num(sp.errorPct)
  }
  return spec
}

// FAULT_KINDS is what a fault does to its server's node (queryrun_faults.go).
export const FAULT_KINDS = {
  delay: 'slow the data disk',
  fsfreeze: 'freeze the data filesystem',
  dmsuspend: 'suspend the data disk',
  sigstop: 'stop the server process (SIGSTOP)',
}

// faultToSpec is a fault as the server reads it (qrFault); confirm is added per run.
export function faultToSpec(f) {
  const out = { kind: f.kind || 'sigstop', node: f.node || '', at: num(f.at), holdS: num(f.holdS) }
  if (out.kind === 'delay') { out.readMs = num(f.readMs); out.writeMs = num(f.writeMs) }
  if ((f.untilLog || '').trim()) out.untilLog = f.untilLog.trim()
  return out
}

// Evidence (queryrun_evidence.go): what a trigger can be, what can be taken besides the
// snapshot, and the sources each engine reads.
export const EV_TRIGGERS = {
  card: 'a card starts, finishes or gets its first error',
  counter: 'a status counter crosses a value',
  state: 'a session is seen in a state',
  log: 'the error log gets a line',
  every: 'every N seconds',
}
export const EV_EVENTS = { start: 'starts', finish: 'finishes', 'first-error': 'gets its first error' }
export const EV_OPS = ['>', '>=', '<', '<=', '=', '!=']
// abort is left out: it restarts the server, and is taken from the Evidence panel with
// the server's name typed for that one take.
export const EV_TAKES = { stacks: 'thread stacks (pauses the server briefly)', gcore: 'a live core (pauses it while written)' }
export const EV_SOURCES = {
  mysql: ['status', 'processlist', 'trx', 'locks', 'mdl', 'metrics', 'errorlog', 'errorfile', 'slowlog', 'statements', 'innodb'],
  postgres: ['activity', 'locks', 'database', 'statements', 'serverlog'],
}
const EV_NAME = /^[A-Za-z_][A-Za-z0-9_.]*$/

// newTrigger is a trigger of a kind, with the fields that kind reads; its example values are
// PostgreSQL's when every card runs on PostgreSQL.
export function newTrigger(on, cards = [], engine = 'mysql') {
  const pg = engine === 'postgres'
  switch (on) {
    case 'card': return { on, card: cards.find((c) => !c.skip)?.id || '', event: 'first-error' }
    case 'counter': return pg ? { on, counter: 'waiting_lock', op: '>', value: 5 } : { on, counter: 'Threads_running', op: '>', value: 20 }
    case 'state': return { on, state: pg ? 'Lock:relation' : 'Waiting for table metadata lock' }
    case 'log': return { on, logPattern: pg ? 'deadlock detected' : 'MY-012985' }
    default: return { on: 'every', everyS: 10 }
  }
}

// triggerToSpec keeps only the fields the trigger's kind reads (qrEvTrigger).
export function triggerToSpec(t) {
  switch (t.on) {
    case 'card': return { on: 'card', ...(t.card ? { card: t.card } : {}), event: t.event || 'first-error' }
    case 'counter': return { on: 'counter', counter: (t.counter || '').trim(), op: t.op || '>', value: num(t.value) }
    case 'state': return { on: 'state', state: t.state || '' }
    case 'log': return { on: 'log', logPattern: t.logPattern || '' }
    default: return { on: 'every', everyS: num(t.everyS) }
  }
}

// evidenceToSpec is the scenario's evidence settings, or undefined for the defaults.
export function evidenceToSpec(e) {
  if (!e) return undefined
  const out = {}
  if (e.off) out.off = true
  for (const k of ['sources', 'everySecond', 'take']) if (Array.isArray(e[k]) && e[k].length) out[k] = e[k]
  if (Array.isArray(e.triggers) && e.triggers.length) out.triggers = e.triggers.map(triggerToSpec)
  if (e.settings && Object.keys(e.settings).length) out.settings = e.settings
  return Object.keys(out).length ? out : undefined
}

// scenarioToRequest is a run: confirms, when given, are the server names typed for this
// run, by server label; every fault on that server carries it.
export function scenarioToRequest(sc, confirms = {}, labelOfCard = () => '') {
  const out = {
    scenario: sc.name || '', cards: sc.cards.map(cardToSpec),
    cleanupSQL: sc.cleanupSQL || '', expect: sc.expect || [],
  }
  const ev = evidenceToSpec(sc.evidence)
  if (ev) out.evidence = ev
  if (sc.faults?.length) out.faults = sc.faults.map((f) => ({ ...faultToSpec(f), confirm: confirms[labelOfCard(f.node)] || '' }))
  return out
}

// scenarioToFile is the scenario as it is saved and exported: the same as the request,
// with its note, engines and what it creates.
export function scenarioToFile(sc) {
  const out = { name: sc.name || 'Untitled scenario' }
  if (sc.note) out.note = sc.note
  if (sc.engines?.length) out.engines = sc.engines
  if (sc.creates) out.creates = sc.creates
  out.cards = sc.cards.map((c) => {
    const s = cardToSpec(c)
    // The server's ids stay; the defaults go, so a file reads as what was set.
    for (const k of ['setupSQL', 'teardownSQL', 'database', 'account']) if (!s[k]) delete s[k]
    if (!s.leaveRunning) delete s.leaveRunning
    if (!s.skip) delete s.skip
    return s
  })
  if (sc.cleanupSQL) out.cleanupSQL = sc.cleanupSQL
  if (sc.expect?.length) out.expect = sc.expect
  const ev = evidenceToSpec(sc.evidence)
  if (ev) out.evidence = ev
  // A fault's confirmation is typed for each run and never kept in a file.
  if (sc.faults?.length) out.faults = sc.faults.map(faultToSpec)
  return out
}

// The yaml package is loaded when a file is imported or exported, not with the page.
export async function exportYAML(sc) {
  const YAML = (await import('yaml')).default
  return YAML.stringify(scenarioToFile(sc))
}

export async function importYAML(text) {
  const YAML = (await import('yaml')).default
  const doc = YAML.parse(text)
  if (!doc || typeof doc !== 'object' || !Array.isArray(doc.cards)) throw new Error('not a scenario: it has no cards list')
  return normalizeScenario(doc)
}

// ---- checks ----

const PLACEHOLDER = /\{\{([^{}]*)\}\}/g
function placeholderProblem(text) {
  for (const m of String(text || '').matchAll(PLACEHOLDER)) {
    const f = m[1].trim().split(/\s+/)
    if (f.length === 1 && (f[0] === 'thread' || f[0] === 'iteration')) continue
    if (f.length === 3 && f[0] === 'rand' && /^-?\d+$/.test(f[1]) && /^-?\d+$/.test(f[2]) && Number(f[1]) <= Number(f[2])) continue
    return `unknown placeholder {{${m[1].trim()}}}: use {{thread}}, {{iteration}} or {{rand a b}}`
  }
  return ''
}

const SLEEP_LINE = /^\s*--\s*@sleep\s+(\S+)\s*$/
const DIRECTIVE = /^\s*--\s*@(\S+)/
function directiveProblem(text) {
  for (const line of String(text || '').split('\n')) {
    const s = line.match(SLEEP_LINE)
    if (s) {
      if (!/^\d+(\.\d+)?(ms|s|m)?$/.test(s[1])) return `-- @sleep ${s[1]}: not a duration (use 500ms, 2s or 1m)`
      continue
    }
    const d = line.match(DIRECTIVE)
    if (d && !d[1].startsWith('sleep')) return `unknown directive -- @${d[1]} (only -- @sleep is understood)`
  }
  return ''
}

// hasStatement is whether a script has anything but comments, blank lines and pauses.
export function hasStatement(text) {
  return String(text || '').split('\n').some((l) => {
    const t = l.trim()
    return t && !t.startsWith('--') && !t.startsWith('#') && !/^\/\*.*\*\/$/.test(t) && !/^DELIMITER\s/i.test(t)
  })
}

// sleepsMs is the total of a script's -- @sleep lines.
export function sleepsMs(text) {
  let ms = 0
  for (const line of String(text || '').split('\n')) {
    const s = line.match(SLEEP_LINE)
    if (!s) continue
    const m = s[1].match(/^(\d+(?:\.\d+)?)(ms|s|m)?$/)
    if (!m) continue
    const v = Number(m[1])
    ms += m[2] === 'ms' ? v : m[2] === 'm' ? v * 60000 : v * 1000
  }
  return ms
}

// startsAfter is the chain of cards a card starts after, for the cycle check.
export function wouldCycle(cards, cardId, afterId) {
  const byId = new Map(cards.map((c) => [c.id, c]))
  const seen = new Set([cardId])
  let cur = byId.get(afterId)
  while (cur) {
    if (seen.has(cur.id)) return true
    seen.add(cur.id)
    if (cur.start?.kind !== 'card') return false
    cur = byId.get(cur.start.card)
  }
  return false
}

// validate mirrors qrValidate: problems as { card, field, message, warning }.
export function validate(sc) {
  const p = []
  const add = (card, field, message, warning = false) => p.push({ card, field, message, warning })
  const cards = sc.cards || []
  if (!cards.length) add('', 'cards', 'add at least one card')
  if (cards.length > MAX_CARDS) add('', 'cards', `at most ${MAX_CARDS} cards (this has ${cards.length})`)
  if (cards.length && cards.every((c) => c.skip)) add('', 'cards', 'every card is skipped')
  const ids = new Set(cards.map((c) => c.id))
  const labels = new Map()
  for (const c of cards) {
    const l = (c.label || '').trim().toLowerCase()
    if (l) {
      if (labels.has(l)) add(c.id, 'label', `another card is labelled "${c.label.trim()}"`)
      labels.set(l, c.id)
      if (l.length > 40) add(c.id, 'label', 'at most 40 characters')
    }
    if (c.skip) continue
    if (!num(c.stackId) || !c.nodeId) add(c.id, 'server', 'choose a server')
    for (const [field, text] of [['setupSQL', c.setupSQL], ['sql', c.sql], ['teardownSQL', c.teardownSQL]]) {
      const d = directiveProblem(text) || placeholderProblem(text)
      if (d) add(c.id, field, d)
    }
    if (!hasStatement(c.sql)) add(c.id, 'sql', 'the Body needs at least one statement')
    const th = num(c.threads, NaN)
    if (!Number.isInteger(th) || th < 1 || th > MAX_THREADS) add(c.id, 'threads', `between 1 and ${MAX_THREADS} (got ${c.threads})`)
    const cnt = num(c.count, NaN)
    if (!Number.isInteger(cnt) || cnt < 0) add(c.id, 'count', `0 (until stopped) or more (got ${c.count})`)
    const tl = num(c.timeLimitS, NaN)
    if (!Number.isInteger(tl) || tl < 1 || tl > MAX_TIME_S) add(c.id, 'timeLimitS', `between 1 and ${MAX_TIME_S} seconds (got ${c.timeLimitS})`)
    if (num(c.pace?.perS) > 0 && num(c.pace?.thinkMs) > 0) add(c.id, 'pace', 'a target rate or a think time, not both')
    if (num(c.pace?.perS) < 0 || num(c.pace?.perS) > 100000) add(c.id, 'pace.perS', 'between 0 and 100000 per second')
    if (num(c.pace?.thinkMs) < 0 || num(c.pace?.thinkMs) > 600000) add(c.id, 'pace.thinkMs', 'between 0 and 600000 ms')
    const kr = num(c.keepResults, NaN)
    if (!Number.isInteger(kr) || kr < 0 || kr > 100) add(c.id, 'keepResults', 'between 0 and 100 iterations')
    const st = c.start || {}
    if (st.kind === 'delay' && (num(st.delayMs, -1) < 0 || num(st.delayMs) > MAX_TIME_S * 1000)) add(c.id, 'start.delayMs', `between 0 and ${MAX_TIME_S * 1000} ms`)
    if (st.kind === 'card') {
      if (!st.card) add(c.id, 'start.card', 'choose the card to start after')
      else if (!ids.has(st.card)) add(c.id, 'start.card', 'that card is gone')
      else if (st.card === c.id) add(c.id, 'start.card', 'a card cannot start after itself')
      else if (wouldCycle(cards, c.id, st.card)) add(c.id, 'start.card', `${labelOf(cards, st.card)} already starts after this card (a loop)`)
      else if (cards.find((x) => x.id === st.card)?.skip) add(c.id, 'start.card', `${labelOf(cards, st.card)} is skipped in this run, so this card will not start`, true)
      if (st.event === 'running' && num(st.minRunningMs, -1) < 0) add(c.id, 'start.minRunningMs', '0 or more ms')
    }
    if (st.kind === 'gate' && !c.gate?.enabled) add(c.id, 'start.kind', 'starts when its run condition opens, but it has none')
    const g = c.gate || {}
    if (g.enabled) {
      if (g.on === 'metric') {
        if (!(g.metric?.sql || '').trim()) add(c.id, 'gate.metric.sql', 'the SQL that returns one number')
      } else if (!(g.pattern || '').trim()) add(c.id, 'gate.pattern', 'a pattern is needed (an empty one matches everything)')
      else {
        try { new RegExp(g.pattern) } catch (e) { add(c.id, 'gate.pattern', `not a valid pattern: ${e.message}`) }
      }
      if (num(g.pollMs) !== 0 && (num(g.pollMs) < 100 || num(g.pollMs) > 60000)) add(c.id, 'gate.pollMs', 'between 100 and 60000 ms')
    }
    const sp = c.stop || {}
    if (sp.afterCard && !ids.has(sp.afterCard)) add(c.id, 'stop.afterCard', 'that card is gone')
    if (sp.afterCard === c.id) add(c.id, 'stop.afterCard', 'a card cannot stop after itself')
    if (sp.gateCloses && !g.enabled) add(c.id, 'stop.gateCloses', 'stops when its run condition closes, but it has none')
    if (num(sp.errorPct) < 0 || num(sp.errorPct) > 100) add(c.id, 'stop.errorPct', 'between 0 and 100')
  }
  ;(sc.faults || []).forEach((f, i) => {
    const field = `faults[${i}]`
    if (!FAULT_KINDS[f.kind]) add('', `${field}.kind`, 'delay, fsfreeze, dmsuspend or sigstop')
    if (!f.node) add('', `${field}.node`, 'the card whose server it applies to')
    else if (!ids.has(f.node)) add('', `${field}.node`, 'that card is gone')
    else if (cards.find((c) => c.id === f.node)?.skip) add('', `${field}.node`, `${labelOf(cards, f.node)} is skipped in this run`)
    const at = num(f.at, NaN)
    if (!(at >= 0 && at <= MAX_TIME_S)) add('', `${field}.at`, `between 0 and ${MAX_TIME_S} seconds from the run's start`)
    const hold = num(f.holdS, NaN)
    if (!(hold > 0 && hold <= 1800)) add('', `${field}.holdS`, 'between 0 and 1800 seconds')
    if (f.kind === 'delay') {
      const r = num(f.readMs); const w = num(f.writeMs)
      if (r < 0 || w < 0 || r > 10000 || w > 10000 || r + w === 0) add('', `${field}.writeMs`, 'a read or write delay between 1 and 10000 ms')
    }
  })
  // Evidence, as qrValidateEvidence reads it.
  const ev = sc.evidence || {}
  ;(ev.triggers || []).forEach((t, i) => {
    const field = `evidence.triggers[${i}]`
    const pattern = (v, what) => {
      if (!(v || '').trim()) { add('', field, `${what} needs a pattern`); return }
      try { new RegExp(v) } catch (e) { add('', field, `${what}: not a valid pattern (${e.message})`) }
    }
    switch (t.on) {
      case 'card':
        if (t.card && !ids.has(t.card)) add('', field, 'that card is gone')
        if (!EV_EVENTS[t.event]) add('', field, 'event is start, finish or first-error')
        break
      case 'counter':
        if (!(t.counter || '').trim() || !EV_OPS.includes(t.op) || !Number.isFinite(num(t.value, NaN))) add('', field, 'a counter, an operator (> >= < <= = !=) and a value')
        else if (!EV_NAME.test(t.counter.trim())) add('', field, `"${t.counter}" is not a status counter name`)
        break
      case 'state': pattern(t.state, 'the state'); break
      case 'log': pattern(t.logPattern, 'the log line'); break
      case 'every': {
        const n = num(t.everyS, NaN)
        if (!Number.isInteger(n) || n < 1 || n > 3600) add('', field, 'every 1 to 3600 seconds')
        break
      }
      default: add('', field, 'on is card, counter, state, log or every')
    }
  })
  for (const k of ev.take || []) if (!['snapshot', 'stacks', 'gcore', 'abort'].includes(k)) add('', 'evidence.take', `unknown "${k}" (snapshot, stacks, gcore or abort)`)
  for (const n of ev.everySecond || []) if (!EV_NAME.test(n)) add('', 'evidence.everySecond', `"${n}" is not a status counter name`)
  for (const name of Object.keys(ev.settings || {})) {
    const bare = name.replace(/^consumer\./, '').replace(/^instrument\./, '')
    if (!bare || (!EV_NAME.test(bare) && !name.startsWith('instrument.'))) add('', 'evidence.settings', `"${name}" is not a setting name`)
  }
  return p
}

export const blocking = (problems) => problems.filter((x) => !x.warning)

export function labelOf(cards, id) {
  const c = cards.find((x) => x.id === id)
  return c ? (c.label || '').trim() || id : id
}

// fieldProblems is the problems of one card's field (exact or below it: "gate" covers "gate.pattern").
export const fieldProblems = (problems, card, field) =>
  problems.filter((x) => x.card === card && (x.field === field || x.field.startsWith(`${field}.`)))

// ---- the plan ----

// plan works out, before a run, when each card should start and end (seconds from the run's
// start), and why — what the plan lanes draw. A time it cannot know (a gate, an unbounded
// count without a stop rule) ends at the card's time limit and says so.
export function plan(cards) {
  const byId = new Map(cards.map((c) => [c.id, c]))
  const out = new Map()
  const busy = new Set()
  const est = (c) => {
    if (out.has(c.id)) return out.get(c.id)
    if (busy.has(c.id)) return { start: 0, end: num(c.timeLimitS, 60), why: 'loop', unknownStart: true }
    busy.add(c.id)
    const st = c.start || {}
    let start = 0
    let startWhy = 'with the run'
    let unknownStart = false
    let dep = null
    if (st.kind === 'delay') { start = num(st.delayMs) / 1000; startWhy = `+${fmtMs(num(st.delayMs))}` }
    else if (st.kind === 'card' && byId.has(st.card)) {
      const o = est(byId.get(st.card))
      const ol = labelOf(cards, st.card)
      dep = { card: st.card, event: st.event || 'starts' }
      if (st.event === 'finishes') { start = o.end; startWhy = `after ${ol} finishes` }
      else if (st.event === 'running') { start = o.start + num(st.minRunningMs) / 1000; startWhy = `after ${ol} ≥ ${fmtMs(num(st.minRunningMs))}` }
      else { start = o.start; startWhy = `after ${ol} starts` }
      unknownStart = o.unknownStart
      dep.at = start
    } else if (st.kind === 'gate') { startWhy = 'when its run condition opens'; unknownStart = true }
    const limit = num(c.timeLimitS, 60)
    const sleeps = sleepsMs(c.sql) / 1000
    const count = num(c.count)
    let dur = limit
    let endWhy = `time limit ${limit} s`
    if (count > 0) {
      const per = Math.max(sleeps, 0.05)
      const iters = Math.ceil(count / Math.max(1, num(c.threads, 1)))
      dur = Math.min(limit, per * iters)
      endWhy = count === 1 ? (sleeps ? `about ${fmtS(dur)} (from @sleep)` : 'until it finishes') : `${count} runs`
    } else endWhy = 'until stopped'
    let end = start + dur
    const sp = c.stop || {}
    if (sp.afterCard && byId.has(sp.afterCard) && sp.afterCard !== c.id) {
      const o = est(byId.get(sp.afterCard))
      end = Math.min(start + limit, Math.max(start, o.end))
      endWhy = `stops when ${labelOf(cards, sp.afterCard)} finishes`
    } else if (sp.gateCloses) endWhy = 'stops when its run condition closes'
    const r = { start, end, startWhy, endWhy, unknownStart, dep, limit, unbounded: count === 0 && !sp.afterCard }
    busy.delete(c.id)
    out.set(c.id, r)
    return r
  }
  for (const c of cards) if (!c.skip) est(c)
  return out
}

// ---- words ----

export function fmtMs(ms) {
  if (ms == null || !isFinite(ms)) return '—'
  if (ms < 1000) return `${Math.round(ms)} ms`
  return fmtS(ms / 1000)
}
export function fmtS(s) {
  if (s == null || !isFinite(s)) return '—'
  if (s >= 60) return `${Math.floor(s / 60)} min ${Math.round(s % 60)} s`
  return `${s >= 10 ? Math.round(s) : Math.round(s * 10) / 10} s`
}
export const fmtN = (n) => (n == null || !isFinite(n) ? '—' : Math.round(n).toLocaleString('en-US'))
export function fmtClock(ms) {
  if (!(ms >= 0)) return '00:00.0'
  const s = ms / 1000
  const m = Math.floor(s / 60)
  return `${String(m).padStart(2, '0')}:${(s - m * 60).toFixed(1).padStart(4, '0')}`
}

export function startSentence(c, cards) {
  const st = c.start || {}
  if (st.kind === 'delay') return `after ${fmtMs(num(st.delayMs))}`
  if (st.kind === 'card') {
    const o = labelOf(cards, st.card)
    if (st.event === 'finishes') return `after ${o} finishes`
    if (st.event === 'running') return `after ${o} ≥ ${fmtMs(num(st.minRunningMs))}`
    return `after ${o} starts`
  }
  if (st.kind === 'gate') return 'when its run condition opens'
  return 'with the run'
}

export function gateSentence(c) {
  const g = c.gate || {}
  if (!g.enabled) return 'none'
  if (g.on === 'metric') return `while ${clip(g.metric?.sql || 'a metric', 28)} ${g.metric?.op || '>'} ${g.metric?.value ?? 0}`
  const what = g.on === 'state' ? `state ${clip(g.pattern, 22)}` : clip(g.pattern, 24)
  return g.condition === 'no_match' ? `while no ${what} runs` : `while ${what} runs`
}

export function stopSentence(c, cards) {
  const sp = c.stop || {}
  const parts = []
  if (sp.afterCard) parts.push(`when ${labelOf(cards, sp.afterCard)} finishes`)
  if (sp.gateCloses) parts.push('when its run condition closes')
  if (sp.onError) parts.push('on the first error')
  if (num(sp.errorPct) > 0) parts.push(`errors > ${sp.errorPct} %`)
  const count = num(c.count)
  const tail = count > 0 ? `after ${fmtN(count)} ${count === 1 ? 'run' : 'runs'} or ${num(c.timeLimitS)} s` : `after ${num(c.timeLimitS)} s`
  return parts.length ? `${parts.join(', ')}, or ${tail}` : tail
}

export function paceSentence(c) {
  if (num(c.pace?.perS) > 0) return `${c.pace.perS}/s`
  if (num(c.pace?.thinkMs) > 0) return `think ${fmtMs(num(c.pace.thinkMs))}`
  return 'no limit'
}

export const clip = (s, n) => {
  const t = String(s || '').replace(/\s+/g, ' ').trim()
  return t.length > n ? `${t.slice(0, n - 1)}…` : t
}

// labelFromSQL names a card after its first statement: "UPDATE orders".
export function labelFromSQL(sql) {
  const t = String(sql || '').replace(/\/\*[\s\S]*?\*\//g, ' ').replace(/--.*$/gm, ' ').replace(/\s+/g, ' ').trim()
  const m = t.match(/^(\w+)\s+(?:.*?\b(?:FROM|INTO|UPDATE|TABLE|JOIN)\s+)?([`"\w.]+)/i)
  if (!m) return clip(t, 20) || 'Query'
  const verb = m[1].toUpperCase()
  let table = m[2]
  if (verb === 'UPDATE' || verb === 'ALTER') {
    const u = t.match(/^(?:UPDATE|ALTER\s+TABLE)\s+([`"\w.]+)/i)
    if (u) table = u[1]
  }
  const fromM = t.match(/\b(?:FROM|INTO|TABLE)\s+([`"\w.]+)/i)
  if (fromM && verb !== 'UPDATE') table = fromM[1]
  return clip(`${verb} ${String(table).replace(/[`"]/g, '')}`, 40)
}

// ---- series ----

const BUCKETS_PER_DOUBLING = 8
// bucketMs is a latency bucket's upper bound in ms (app/queryrun_series.go).
export const bucketMs = (b) => (2 ** ((Number(b) + 1) / BUCKETS_PER_DOUBLING)) / 1000

export function histQuantile(h, q) {
  const keys = Object.keys(h || {}).map(Number).sort((a, b) => a - b)
  const n = keys.reduce((a, k) => a + h[k], 0)
  if (!n) return 0
  const target = Math.max(1, Math.ceil(q * n))
  let acc = 0
  for (const k of keys) {
    acc += h[k]
    if (acc >= target) return Math.round(bucketMs(k) * 100) / 100
  }
  return Math.round(bucketMs(keys[keys.length - 1]) * 100) / 100
}

// sumSeconds is qrSumSeconds: a card's figures over seconds [from, to].
export function sumSeconds(secs, from = 0, to = Infinity) {
  const t = { started: 0, completed: 0, failed: 0, cut: 0, errors: {}, gatedMs: 0, maxMs: 0 }
  const h = {}
  let n = 0
  for (const s of secs || []) {
    if (s.t < from || s.t > to) continue
    n++
    t.started += s.started || 0
    t.completed += s.completed || 0
    t.failed += s.failed || 0
    t.cut += s.cut || 0
    t.gatedMs += s.gatedMs || 0
    if ((s.maxMs || 0) > t.maxMs) t.maxMs = s.maxMs
    for (const [k, v] of Object.entries(s.lat || {})) h[k] = (h[k] || 0) + v
    for (const [k, v] of Object.entries(s.errors || {})) t.errors[k] = (t.errors[k] || 0) + v
  }
  t.p50 = histQuantile(h, 0.5)
  t.p95 = histQuantile(h, 0.95)
  t.p99 = histQuantile(h, 0.99)
  t.ratePerS = n ? t.completed / n : 0
  return t
}

// The second of the run in which a card's first error came. The card's own seconds are no use
// for it: while a run is polled, each answer brings only the newest ones.
export const firstErrorSecond = (card) => Math.floor(Math.min(...card.errors.map((e) => e.firstMs)) / 1000)

// mergeSeconds folds a poll's seconds into what is held: a second sent again replaces
// the copy held (the last one is still filling when it is first sent).
export function mergeSeconds(held, incoming) {
  if (!incoming?.length) return held || []
  const from = incoming[0].t
  return [...(held || []).filter((s) => s.t < from), ...incoming]
}

// mergeSegments folds a poll's segments into what is held. The server sends every segment
// that ends at or after cutMs or still lasts; those that ended before are final here.
export function mergeSegments(held, incoming, cutMs) {
  if (!incoming) return held || []
  const out = []
  const n = Math.max(held?.length || 0, incoming.length)
  for (let i = 0; i < n; i++) {
    const keep = (held?.[i] || []).filter((s) => s.b && s.b < cutMs)
    out.push([...keep, ...(incoming[i] || [])])
  }
  return out
}

export const STATE_WORD = {
  waiting: 'waiting to start', blocked: 'waiting on the server', gated: 'gated', running: 'running', sleep: 'paused', cut: 'cut', left: 'left running',
}

// Run and card outcomes as pills (components/StatusPill.jsx tones).
export const OUTCOME_TONE = {
  running: 'progress', starting: 'progress', done: 'success', 'done with errors': 'warning', failed: 'danger',
  stopped: 'warning', cut: 'warning', 'not started': 'muted', 'left running': 'warning', skipped: 'muted',
  waiting: 'info', pending: 'muted',
}
export const outcomeLabel = (s) => (s ? s[0].toUpperCase() + s.slice(1) : '')
