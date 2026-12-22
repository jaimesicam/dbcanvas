// What can be done with the statement a session runs now: explain it, or open it in a tab. A MongoDB
// operation has its command as extended JSON (commandDoc); a Valkey client has the name of its last
// command only, unless it is an Explorer tab's.
import { mongoStatement } from './dbxOpen.js'

const PLANNED = ['find', 'aggregate', 'count', 'distinct', 'update', 'delete', 'findAndModify']
const idle = (s) => /^(sleep|idle|idle in transaction.*)$/i.test(s.command || '')

// canExplain: whether to offer it. a.explainable says that the engine has plans at all.
export function canExplain(a, s) {
  if (!a.explainable || !s.statement || idle(s)) return false
  const name = /^\{"([^"]+)"/.exec(s.commandDoc || '')
  return !name || PLANNED.includes(name[1])
}

// explainAsk is what the server is asked to explain. Without the document it reads the operation
// again by its id.
export const explainAsk = (s, engine) => ({ statement: (engine === 'mongodb' ? s.commandDoc : s.statement) || '', database: s.db || '' })

const n = (v) => Number(v).toLocaleString('en-US')

// runningPlan is the plan the server says a MongoDB operation uses, and what it has read by it.
export function runningPlan(s) {
  if (!s.planSummary) return ''
  const read = [s.keysExamined != null && `${n(s.keysExamined)} keys`, s.docsExamined != null && `${n(s.docsExamined)} documents`].filter(Boolean)
  return s.planSummary + (read.length ? `, ${read.join(' and ')} read so far` : '')
}

// openable is a session's statement as a tab's text, or why there is none.
export function openable(s, engine) {
  if (engine === 'valkey') return s.nameOnly ? { why: "Valkey keeps only the name of a client's last command, not its arguments, so there is no text to open." } : { text: s.statement, database: s.db || '' }
  if (engine !== 'mongodb') return { text: s.statement, database: s.db || '' }
  if (!s.commandDoc) return { why: 'The server gives only a part of this command, so there is no text to open.' }
  const m = mongoStatement(s.commandDoc, { ns: s.db || '' })
  return m.text ? { text: m.text, database: m.database } : { why: 'This operation has no text to open.' }
}
