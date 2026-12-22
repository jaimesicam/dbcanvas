// Where completion gets its names: the connection's own catalogue, one list at a time, kept for a
// few minutes per connection. A list is asked for when the caret is somewhere that needs it, so a
// large schema costs nothing until then; one the server had to cut is asked for again with what
// has been typed.
import { dbxApi } from '../../../lib/dbxApi.js'
import { SQL_KEYWORDS } from '../../../lib/dbxTokens.js'
import { mongoText } from '../../../lib/dbxMongo.js'
import SNIPPETS from '../../../lib/dbxSnippets.json'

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

// forgetSaved: a query was saved or deleted, and is in, or out of, the next list.
export function forgetSaved() {
  for (const k of [...cache.keys()]) if (k.endsWith('\u0000saved')) cache.delete(k)
}

// What the completion list has besides names, as text to insert: snippets, the checks that this
// server can answer, and the saved queries. :name in one is asked for when it is run.
function piece(kind, label, insert, info, select) {
  const i = select ? insert.indexOf(select) : -1
  return { kind, label, insert, info, detail: kind === 'saved' ? 'saved query' : kind, ...(i >= 0 ? { select: [i, i + select.length] } : {}) }
}
const ended = (engine, text) => (['mongodb', 'valkey'].includes(engine) || /;\s*$/.test(text) ? text : `${text.trimEnd()};`)
function checkText(c) {
  if (c.engine !== 'mongodb') return ended(c.engine, c.statement)
  const text = mongoText({ operation: 'command', filter: c.statement })
  return c.database ? text.replace(/^db\./, `db.getSiblingDB(${JSON.stringify(c.database)}).`) : text
}
export function libraryOf(engine, saved, checks) {
  return [
    ...(saved || []).filter((q) => q.engine === engine && (q.statement || '').trim()).map((q) => piece('saved', q.name, q.statement, q.description || '')),
    ...SNIPPETS.filter((s) => s.engine === engine).map((s) => piece('snippet', s.label, s.text, s.info, s.select)),
    ...(checks || []).filter((c) => c.engine === engine && (c.statement || '').trim() && !c.why).map((c) => piece('check', c.title, checkText(c), c.answers)),
  ]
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
    variable: async (name) => (await items({ what: 'variable', q: name }))[0] || null,
    status: (database) => items({ what: 'status', database }),
    fields: (database, table) => items({ what: 'fields', database, table }),
    keys: (database, typed) => items({ what: 'keys', database, q: typed }, 15 * 1000),
    commands: () => items({ what: 'commands' }),
    library: async (engine) => {
      const [saved, checks] = await Promise.all([
        api.saved ? keep(id, 'saved', async () => ({ items: await api.saved() }), 60 * 1000) : {},
        api.checks ? keep(id, 'checks', () => api.checks(id), 60 * 1000) : {},
      ])
      return libraryOf(engine, saved.items, checks.checks)
    },
  }
}
