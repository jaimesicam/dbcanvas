// Showing an object in the connections tree: which nodes have to be open for it to be seen. The
// tree keeps the ids of what was clicked: a connection, a database and a schema are open when
// theirs is there, a stack and a folder of objects are shut.
import { createContext } from 'react'

// Reveal is what the tree should show: {connectionId, stackId, database, schema, name, kind, at}.
export const Reveal = createContext(null)

const listId = (r) => `c${r.connectionId}:d${r.database}:s${r.schema || ''}`

export function openTo(open, r) {
  const next = new Set([...open].filter((id) => id !== `s${r.stackId}` && !id.startsWith(`${listId(r)}:f`)))
  next.add(`c${r.connectionId}`)
  if (r.database) next.add(`c${r.connectionId}:d${r.database}`)
  if (r.schema) next.add(listId(r))
  return next
}

export const holdsRevealed = (r, connectionId, database, schema) => !!r && r.connectionId === connectionId && r.database === database && (r.schema || '') === (schema || '')
// A table, a view and a collection cannot share a name; a function and a table can.
const group = (kind) => (['function', 'procedure', 'trigger', 'sequence'].includes(kind) ? kind : 'data')
export const isRevealed = (r, n) => n.name === r.name && group(n.kind) === group(r.kind)
