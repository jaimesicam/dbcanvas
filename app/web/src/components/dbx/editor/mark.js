// Where the last error, of a run or of an Explain, points in the text as it is now: {offset, message, line}, or null. What ran
// may have been a selection, with its :name parameters filled in, so the position is taken back
// through both. Once the text has been edited the place is no longer known, and nothing is marked.
import { paramOffset } from '../../../lib/dbxParams.js'
import { statementsOf } from '../CodeEditor.jsx'

export function errorSpot(tab, text) {
  const res = tab.marks === 'explain' ? tab.explain : tab.result
  const ran = tab.marks === 'explain' ? tab.explainRan : tab.ran
  const err = res && res.error
  if (!err || !ran || ran.full !== text || tab.running) return null
  const message = err.display || err.message
  const opts = { engine: ran.engine, types: ran.types }
  if (err.position > 0) return { offset: ran.at + (ran.values ? paramOffset(ran.text, ran.values, opts, err.position - 1) : err.position - 1), message }
  // Not told where: then which statement, the first that left no result.
  if (/^DBX_/.test(err.code || '')) return null
  const b = statementsOf(ran.text, ran.engine)[(res.sets || []).length]
  return b ? { offset: ran.at + b.start, message, line: true } : null
}
