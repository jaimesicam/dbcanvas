// dbxKeep.js — what the Explorer's pages put in a notebook: each function makes the cell for
// "Add to notebook" on one of them (components/dbx/KeepButton.jsx). A cell that can run again (a
// check, a watch, a plan) is that kind of cell; the rest are kept as they were.
import { cellText, isNull } from './dbxApi.js'
import { KEPT_ROWS, checkResult, connName, newCell, snapshot } from './dbxNotebook.js'
import { alignRuns, errText, planGroups } from '../components/dbx/members/lib.js'
import { bareStatement, planMeasured, planOf } from '../components/dbx/measure/lib.js'
import { parseExplain } from './scratch/explain.js'
import { paramsIn } from './dbxParams.js'

const now = () => new Date().toISOString().replace(/\.\d+Z$/, 'Z')
const one = (s) => String(s || '').replace(/\s+/g, ' ').trim()

const kept = (from, conn, patch) => newCell('kept', { from, engine: (conn && conn.engine) || '', connectionId: (conn && conn.id) || '', connection: connName(conn), ...patch })

// table is a kept result from names and rows of plain values.
const table = (names, rows, total = rows.length) => ({
  kind: 'rows', columns: names.map((name) => ({ name, semanticType: 'string' })),
  rows: rows.slice(0, KEPT_ROWS).map((r) => r.map((v) => (v === undefined ? null : v))), rowCount: total, truncated: total > KEPT_ROWS,
})
const result = (conn, sets, patch = {}) => ({ at: now(), connection: connName(conn), product: (conn && conn.product) || '', version: (conn && conn.version) || '', durationMs: 0, sets, ...patch })

// memberGrid is a comparison of members: what differs, or every row, with the odd cells marked.
export function memberGrid({ conn, title, text = '', members, rows, first, missing = 'not there', all = false, notes = [], database = '' }) {
  const list = all ? rows : rows.filter((r) => r.differs)
  const extra = list.some((r) => r.differs && r.expected)
  const marks = []
  const data = list.map((r, i) => {
    if (i < KEPT_ROWS && !r.expected) for (const o of r.odd || []) marks.push([i, o + 1])
    return [
      [r.group, r.name, r.sub].filter(Boolean).join(' · '),
      ...r.cells.map((c, m) => {
        const note = r.notes && r.notes[m]
        const v = members[m] && members[m].error ? 'not read' : c === undefined || (c === null && missing !== 'null') ? missing : isNull(c) ? null : cellText(c)
        return note ? `${v} (${note})` : v
      }),
      ...(extra ? [r.expected && r.differs ? r.expected : ''] : []),
    ]
  })
  const names = [first, ...members.map((m) => `${m.label}${m.role ? ` (${m.role})` : ''}`), ...(extra ? ['Expected to differ'] : [])]
  const set = list.length ? table(names, data) : { kind: 'affected', message: 'No differences.' }
  return kept('Across members', conn, {
    title, text, database,
    result: result(conn, [set], { product: '', version: '', marks, warnings: [...notes, ...members.filter((m) => m.error).map((m) => `${m.label} was not read: ${errText(m.error)}`)].filter(Boolean) }),
  })
}

// runGrid is one statement's answers from every member, side by side.
export function runGrid({ conn, runs, pick = 0, sql = '', database = '' }) {
  const side = alignRuns(runs, pick)
  const members = runs.map((r) => ({ label: r.label, error: r.result && r.result.error }))
  const done = runs.map((r) => `${r.label}: ${(r.result && r.result.error) ? errText(r.result.error) : `${((r.result && r.result.sets) || []).reduce((a, s) => a + (s.affectedRows || 0), 0)} rows changed`}`)
  if (!side) return kept('Across members', conn, { title: 'On every member', text: sql, database, result: result(conn, [table(['Member', 'Result'], done.map((l) => [l.slice(0, l.indexOf(': ')), l.slice(l.indexOf(': ') + 2)]))], { product: '', version: '' }) })
  return memberGrid({ conn, title: 'On every member', text: sql, database, members, rows: side.rows, first: side.how === 'key' ? side.keys.join(' · ') : 'Value', all: true, missing: 'no such row' })
}

export const runPlans = ({ conn, runs, sql, database }) => kept('Across members', conn, {
  title: 'The plan on every member', text: sql, database, plans: planGroups(runs).map((g) => ({ label: g.labels.join(', '), text: g.text })),
})

// dataGrid is what a comparison of the rows themselves found.
export function dataGrid({ conn, d, scope }) {
  const name = [scope.schema && scope.schema !== scope.database ? scope.schema : '', scope.name].filter(Boolean).join('.')
  const verdict = d.differ ? `${d.differ} of ${d.ranges} ranges differ.` : d.stopped ? 'The same so far.' : 'The same on every member read.'
  return memberGrid({ conn, database: scope.database, title: `Is the data of ${name} the same?`, members: d.cluster.members, rows: d.rows || [], first: (d.key || []).length ? `Row (${d.key.join(', ')})` : 'Row', all: true, missing: 'no such row',
    notes: [d.whole ? verdict : `${verdict} ${d.read} rows were read in ${d.ranges} ranges.`, d.stopped ? `Stopped before the end of the table. ${d.stopped}` : '', d.note, d.more ? 'More rows differ than are listed.' : ''] })
}

// checkCell is a check with what it returned; it runs again as a check.
export const checkCell = ({ conn, check, out, database = '' }) => newCell('check', {
  ref: check.id, title: check.title, text: out.statement || check.statement || '', engine: conn.engine, connectionId: conn.id, connection: connName(conn), database,
  result: checkResult(out, conn, { database }),
})

const lockOf = (v, statement) => ({
  kind: v.kind, sentence: v.sentence || '', state: v.state || '', serverId: String(v.serverId || ''), elapsedMs: Math.round(v.elapsedMs || 0), waitMs: Math.round(v.waitMs || 0),
  thing: v.thing, holder: v.holder, others: v.others || 0, maybe: v.maybe, statement: one(statement),
})

// waitCell is the waiting panel's picture, while the statement runs or after it.
export const waitCell = ({ conn, tab, view, sentence }) => kept('Waiting', conn, {
  title: sentence || view.sentence, database: (tab && tab.database) || '', locks: [lockOf(view, (tab && (tab.ranSql || tab.sql)) || '')],
})

const KIND_OF = { row: 'a row lock', table: 'a table lock', metadata: 'a metadata lock', lock: 'a lock' }

// locksCell is Activity's "who blocks whom", a picture for each wait.
export function locksCell({ conn, d }) {
  const by = new Map((d.sessions || []).map((s) => [s.id, s]))
  const waits = d.waits || []
  const idle = (s) => /^sleep$|^idle/i.test(s.command || '')
  return kept('Activity', conn, {
    title: 'Who blocks whom', text: waits.length ? '' : 'No session waited for a lock.',
    locks: waits.slice(0, 50).map((w) => {
      const me = by.get(w.waiter) || {}
      const h = w.blocker ? by.get(w.blocker) || { id: w.blocker } : null
      return lockOf({
        kind: w.kind, serverId: w.waiter, waitMs: (w.waitSec || 0) * 1000, sentence: '',
        thing: { text: w.object ? `${KIND_OF[w.kind] || 'a lock'} on ${w.object}` : KIND_OF[w.kind] || 'a lock', index: w.index, data: w.data, mode: w.mode, held: w.blockerMode },
        holder: h && {
          id: String(h.id), user: h.user, host: h.host, db: h.db, idle: idle(h), idleS: idle(h) ? h.timeSec || 0 : 0, trxAgeS: h.trxAgeSec ?? undefined,
          statement: h.statement || (h.history || []).slice(-1)[0] || '', killable: false, waitsFor: waits.filter((x) => x.waiter === w.blocker && x.blocker).map((x) => x.blocker),
        },
      }, me.statement)
    }),
  })
}

// activityCell is the view of Activity on screen.
export function activityCell({ conn, d, view }) {
  if (view === 'blocking') return locksCell({ conn, d })
  if (view === 'ddl') {
    return kept('Activity', conn, { title: 'Schema changes', result: result(conn, [table(['Session', 'Statement', 'Phase', 'Done', 'Seconds', 'Sessions waiting for it'],
      (d.ddl || []).map((x) => [x.session, one(x.statement), x.phase || '', x.total ? `${Math.round((100 * (x.done || 0)) / x.total)}%` : '', Math.round(x.timeSec), (x.queue || []).join(', ')]))]) })
  }
  const list = (d.sessions || []).filter((s) => (view === 'trx' ? s.trxAgeSec != null : true))
  return kept('Activity', conn, {
    title: view === 'trx' ? 'Open transactions' : 'Sessions',
    result: result(conn, [table(['Session', 'Account', 'Client', 'Database', 'Doing', 'State', 'Seconds', ...(view === 'trx' ? ['Transaction open, s', 'Rows locked', 'Rows changed'] : []), 'Statement'],
      list.map((s) => [s.id, s.user || '', s.host || '', s.db || '', s.command || '', s.state || '', Math.round(s.timeSec || 0),
        ...(view === 'trx' ? [Math.round(s.trxAgeSec), s.trxRowsLocked ?? '', s.trxRowsModified ?? ''] : []), one(s.statement).slice(0, 500)]))],
    { warnings: view === 'trx' ? (d.held || []).map((h) => `${h.label}: ${h.value}${h.session ? `, session ${h.session}` : ''}. ${h.note || ''}`) : [] }),
  })
}

// planCell is the plan on the Explain tab: it asks again when it runs, and runs the statement for
// its numbers when this one was measured.
export function planCell({ tab, conn }) {
  const res = tab.explain
  const set = res && (res.sets || [])[0]
  // The text as typed, with its parameters, when there are any; else what the plan is of.
  const typed = tab.ran && tab.ran.text && paramsIn(tab.ran.text, conn.engine).length ? tab.ran.text : ''
  const text = (res && res.sets && res.sets.length ? [...new Set(res.sets.map((s) => bareStatement(s.statement)))].filter(Boolean).join(';\n') : '') || typed || bareStatement(tab.sql || tab.command || '')
  return newCell('query', {
    explain: true, ...(set && planMeasured(parseExplain(planOf(set))) ? { measured: true } : {}),
    text, engine: conn.engine, connectionId: conn.id, connection: connName(conn), database: tab.database || '', schema: tab.schema || '',
    ...(res ? { result: snapshot(res, conn, { database: tab.database }) } : {}),
  })
}

export const planPair = ({ conn, a, b, stmt = '', title = 'Two plans' }) => kept('Explain', conn, {
  title, text: stmt, plans: [a, b].map((p) => ({ label: p.label, text: p.text })),
})

// compareCell is a schema comparison: what differs, and the statements of the direction shown.
export function compareCell({ conn, res, script = '', name }) {
  const mark = { left: 'only on the left', right: 'only on the right', differs: 'differs', renamed: 'another name', order: 'another order' }
  const rows = res.diffs.flatMap((d) => (d.items && d.items.length
    ? d.items.map((i) => [d.kind, d.name, `${i.kind}${i.name && i.name !== i.kind ? ` ${i.name}` : ''}: ${mark[i.state] || i.state}`, i.left || '', i.right || ''])
    : [[d.kind, d.name, mark[d.state] || d.state, d.left || '', d.right || '']]))
  return kept('Schema', conn, {
    title: `${name(res.left)} compared with ${name(res.right)}`, text: script,
    result: result(null, [rows.length ? table(['Kind', 'Name', 'Difference', 'Left', 'Right'], rows) : { kind: 'affected', message: 'No difference found.' }], { warnings: res.notes || [] }),
  })
}

export const pictureCell = ({ conn, cat, text, svg }) => kept('Schema', conn, {
  title: `The tables of ${cat.schema || cat.database}`, database: cat.database, text, lang: 'mermaid', picture: svg,
})

export function costCell({ tab, conn, res, amount }) {
  const cost = res.extra.cost
  return kept('Cost', conn, {
    title: cost.headline, text: tab.ranSql || tab.sql || tab.command || '', database: tab.database || '',
    result: result(conn, [table(['', 'What', 'Amount'], (cost.groups || []).flatMap((g) => g.items.map((i) => [g.title, i.label, amount(i)])))],
      { durationMs: res.durationMs || 0, warnings: [...(res.warnings || []), ...(cost.notes || [])], server: (res.session && res.session.server) || '' }),
  })
}

export const repeatCell = ({ tab, conn, r, fmt }) => kept('Repeat', conn, {
  title: `${r.runs} runs, one after another`, text: tab.ranSql || tab.sql || tab.command || '', database: tab.database || '',
  result: result(conn, [table(['First run', 'Fastest', 'Median', 'p95', 'Slowest', 'Runs'], [[r.firstMs, r.minMs, r.medianMs, r.p95Ms, r.maxMs].map((v) => fmt(v)).concat(r.runs)])],
    { warnings: [r.runs > 1 ? 'The first run is kept out of the other figures.' : '', r.stopped ? `Stopped ${r.stopped} of ${r.asked} asked for.` : ''].filter(Boolean) }),
})

export const watchCell = ({ tab, conn, text, every, mins, watch }) => newCell('watch', {
  text, engine: conn.engine, connectionId: conn.id, connection: connName(conn), database: tab.database || '', schema: tab.schema || '',
  everyS: every, forS: Math.max(10, Math.min(1800, Math.round((watch && watch.tookS) || mins * 60))), ...(watch ? { watch } : {}),
})

// watchedMembers is a watch across members: its readings, kept as they were.
export const watchedMembers = ({ conn, sql, watch, database = '' }) => kept('Across members', conn, { title: 'Watched on every member', text: sql, database, watch })
