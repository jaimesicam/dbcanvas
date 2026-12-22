// Where completion gets its names: the connection's own catalogue, one list at a time, kept for a
// few minutes per connection. A list is asked for when the caret is somewhere that needs it, so a
// large schema costs nothing until then; one the server had to cut is asked for again with what
// has been typed.
import { dbxApi } from '../../../lib/dbxApi.js'
import { SQL_KEYWORDS } from '../../../lib/dbxTokens.js'

const KEEP = 5 * 60 * 1000
const KEEP_FAILED = 30 * 1000
const MOST = 300 // lists kept, over all connections
const cache = new Map()

function keep(id, key, load, ttl = KEEP) {
  const k = `${id}\u0000${key}`
  const hit = cache.get(k)
  if (hit && hit.until > Date.now()) return hit.value
  const entry = { until: Date.now() + ttl }
  // What cannot be read completes nothing, and is not asked for on every key press.
  entry.value = load().then((d) => {
    if (d.error) entry.until = Date.now() + KEEP_FAILED
    return d
  }).catch(() => { entry.until = Date.now() + KEEP_FAILED; return {} })
  cache.delete(k)
  cache.set(k, entry)
  if (cache.size > MOST) cache.delete(cache.keys().next().value)
  return entry.value
}

// forgetNames drops what is kept of a connection: after a statement that changes the schema, or
// when the tree is read again. No id is every connection.
export function forgetNames(id) {
  for (const k of [...cache.keys()]) if (!id || k.startsWith(`${id}\u0000`)) cache.delete(k)
}

export const changesSchema = (text) => /\b(create|alter|drop|rename|truncate|comment\s+on|createCollection|createView|renameCollection)\b/i.test(text || '')

export function nameSource(id, api = dbxApi) {
  const ask = async (p, ttl) => (await keep(id, JSON.stringify(p), () => api.suggest(id, p), ttl)) || {}
  const items = async (p, ttl) => (await ask(p, ttl)).items || []
  const nodes = async (key, load) => (((await keep(id, key, load)) || {}).nodes || []).map((n) => n.name)
  return {
    databases: () => nodes('databases', () => api.databases(id)),
    schemas: (database) => (database ? nodes(`schemas ${database}`, () => api.schemas(id, database)) : Promise.resolve([])),
    tables: async (database, schema, typed) => {
      const all = await ask({ what: 'tables', database, schema })
      if (!all.truncated || !typed || typed.length < 2) return all.items || []
      return items({ what: 'tables', database, schema, q: typed.toLowerCase() })
    },
    columns: (database, schema, table) => items({ what: 'columns', database, schema, table }),
    words: async (database) => {
      const list = await items({ what: 'words', database })
      const own = list.filter((x) => x.kind === 'keyword').map((x) => x.name)
      return {
        keywords: own.length ? own : [...SQL_KEYWORDS],
        functions: list.filter((x) => x.kind === 'function'),
        reserved: list.some((x) => x.reserved) ? new Set(list.filter((x) => x.reserved).map((x) => x.name.toUpperCase())) : null,
      }
    },
    func: (database, name) => items({ what: 'function', database, q: name }),
    variables: (database) => items({ what: 'variables', database }),
    status: (database) => items({ what: 'status', database }),
    fields: (database, table) => items({ what: 'fields', database, table }),
    keys: (database, typed) => items({ what: 'keys', database, q: typed }, 15 * 1000),
    commands: () => items({ what: 'commands' }),
  }
}
