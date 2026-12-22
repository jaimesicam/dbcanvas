// What the MongoDB builder's fields say, as the shell would write it.
const NAME = /^[A-Za-z_][\w$]*(\.[A-Za-z_][\w$]*)*$/

export const collectionText = (name) => (NAME.test(name) ? `db.${name}` : `db.getCollection(${JSON.stringify(name)})`)

const has = (s) => !!(s || '').trim() && !/^\{\s*\}$/.test(s.trim())

export function mongoText(m) {
  const op = m.operation || 'find'
  if (op === 'command') return `db.runCommand(${(m.filter || '').trim() || '{}'})`
  const c = collectionText((m.collection || '').trim())
  const filter = (m.filter || '').trim() || '{}'
  if (op === 'aggregate') return `${c}.aggregate(${(m.pipeline || '').trim() || '[]'})`
  if (op === 'count') return `${c}.countDocuments(${filter})`
  if (op === 'distinct') return `${c}.distinct(${JSON.stringify((m.field || '').trim())}${has(m.filter) ? `, ${filter}` : ''})`
  if (op === 'indexes') return `${c}.getIndexes()`
  if (op === 'stats') return `${c}.stats()`
  return `${c}.find(${filter}${has(m.projection) ? `, ${m.projection.trim()}` : ''})${has(m.sort) ? `.sort(${m.sort.trim()})` : ''}${Number(m.skip) > 0 ? `.skip(${Number(m.skip)})` : ''}`
}
