// What the editor completes: where the caret is, what belongs there, and in what order. Reading
// the text (completionContext) is pure; the names come through `source`, which the editor caches
// per connection (components/dbx/editor/source.js).
//
// An option is {label, insert, kind, detail, info, from, to, caret, select}: the text it puts between
// from and to, and what of it is selected then. A context is null where nothing should be offered, a string or a comment.
import { splitStatements } from './dbxSplit.js'
import { mongoStatements, tokenAt, tokenize } from './dbxTokens.js'
import { METHOD_DOCS, OPERATOR_DOCS, STAGE_DOCS } from './dbxMongoDocs.js'

const unquote = (s) => (/^[`"]/.test(s) ? s.slice(1, s.length > 1 && s.endsWith(s[0]) ? -1 : undefined).replaceAll(s[0] + s[0], s[0]) : s)

// ------------------------------------------------------------------ SQL

const TABLE_AFTER = new Set(['FROM', 'JOIN', 'INTO', 'UPDATE', 'TABLE', 'TRUNCATE', 'DESCRIBE', 'DESC', 'STRAIGHT_JOIN', 'REFERENCES', 'VIEW'])
const NOT_ALIAS = new Set(['ON', 'USING', 'WHERE', 'SET', 'JOIN', 'LEFT', 'RIGHT', 'INNER', 'CROSS', 'FULL', 'NATURAL', 'GROUP', 'ORDER', 'LIMIT', 'HAVING', 'UNION',
  'VALUES', 'SELECT', 'FORCE', 'USE', 'IGNORE', 'PARTITION', 'FOR', 'WINDOW', 'EXCEPT', 'INTERSECT', 'RETURNING', 'OFFSET', 'FETCH', 'LOCK', 'STRAIGHT_JOIN', 'FINAL', 'PREWHERE', 'SETTINGS', 'LATERAL'])

// tablesIn is every table a statement reads or writes: {schema, name, alias}. What a WITH names is
// {name, alias, derived: true}: it can be completed and has no columns to look up. named adds the
// ones the statement defines and does not use yet.
export function tablesIn(text, tokens, named = false) {
  const toks = tokens.filter((k) => k.t !== 'com')
  const v = (i) => (toks[i] ? text.slice(toks[i].s, toks[i].e) : '')
  const u = (i) => (toks[i] && toks[i].t !== 'str' && toks[i].t !== 'id' ? v(i).toUpperCase() : '')
  const name = (i) => !!toks[i] && (toks[i].t === 'word' || toks[i].t === 'id' || (toks[i].t === 'kw' && !NOT_ALIAS.has(u(i))))
  const derived = new Map()
  toks.forEach((k, i) => {
    if (name(i) && u(i + 1) === 'AS' && v(i + 2) === '(' && (u(i - 1) === 'WITH' || u(i - 1) === 'RECURSIVE' || v(i - 1) === ',')) derived.set(unquote(v(i)).toLowerCase(), unquote(v(i)))
  })
  const out = []
  for (let i = 0; i < toks.length; i += 1) {
    const w = u(i)
    if (!['FROM', 'JOIN', 'INTO', 'UPDATE', 'STRAIGHT_JOIN', 'TABLE'].includes(w) || toks[i].t !== 'kw') continue
    if (w === 'UPDATE' && ['FOR', 'ON', 'KEY', 'DO'].includes(u(i - 1))) continue
    let j = i + 1
    for (;;) {
      while (['ONLY', 'IGNORE', 'IF', 'NOT', 'EXISTS', 'LATERAL'].includes(u(j))) j += 1
      if (v(j) === '(') { // a derived table: its own FROM is met on its own; skip to its alias
        let d = 0
        do { if (v(j) === '(') d += 1; if (v(j) === ')') d -= 1; j += 1 } while (j < toks.length && d > 0)
        if (u(j) === 'AS') j += 1
        if (name(j)) { out.push({ schema: '', name: unquote(v(j)), alias: unquote(v(j)), derived: true }); j += 1 }
      } else if (name(j) && toks[j].t !== 'kw') {
        const parts = [unquote(v(j))]
        j += 1
        while (v(j) === '.' && toks[j + 1]) { if (name(j + 1)) parts.push(unquote(v(j + 1))); j += 2 }
        const t = { schema: parts.length > 1 ? parts[parts.length - 2] : '', name: parts[parts.length - 1], alias: '' }
        if (derived.has(t.name.toLowerCase()) && !t.schema) t.derived = true
        if (u(j) === 'AS') j += 1
        if (name(j) && (toks[j].t !== 'kw')) { t.alias = unquote(v(j)); j += 1 }
        out.push(t)
      } else break
      if (w === 'INTO' || w === 'TABLE' || v(j) !== ',') break
      j += 1
    }
  }
  if (named) for (const [k, n] of derived) if (!out.some((t) => t.name.toLowerCase() === k)) out.push({ schema: '', name: n, alias: '', derived: true })
  return out.filter((t, i) => out.findIndex((o) => o.name === t.name && o.alias === t.alias && o.schema === t.schema) === i)
}

// stretchAt is the statement at the caret, or what lies between two of them: a comment, or nothing yet.
function stretchAt(text, caret, engine) {
  const all = splitStatements(text, engine)
  const b = all.find((x) => caret >= x.start && caret <= x.end)
  if (b) return b
  const before = all.filter((x) => x.end <= caret).pop()
  const after = all.find((x) => x.start > caret)
  return { start: before ? Math.min(caret, before.end + (before.own ? 0 : before.delim.length)) : 0, end: after ? after.start : text.length }
}

export function sqlContext(text, caret, engine) {
  const b = stretchAt(text, caret, engine)
  const src = text.slice(b.start, b.end)
  const at = caret - b.start
  const tokens = tokenize(src, engine)
  const v = (k) => (k ? src.slice(k.s, k.e) : '')
  const u = (k) => (k && k.t !== 'str' && k.t !== 'id' ? v(k).toUpperCase() : '')
  let cur = tokenAt(tokens, at)
  if (cur && (cur.t === 'op' || cur.t === 'punct')) cur = null
  const before = tokens.filter((k) => k.t !== 'com' && k.e <= (cur ? cur.s : at))
  const back = (n) => before[before.length - n]
  // A quote being typed runs to the end of the statement: read the tables as if it closed here.
  const open = cur && (cur.t === 'id' || cur.t === 'str') && at < cur.e ? src.slice(0, at) + src[cur.s] + src.slice(at) : src
  const tables = open !== src && cur.e === src.length ? tablesIn(open, tokenize(open, engine)) : tablesIn(src, tokens)
  const to = cur && cur.t === 'id' && src[at] === src[cur.s] ? caret + 1 : caret
  const base = (kind, from, prefix, more) => ({ kind, prefix, from: b.start + from, to, tables: kind === 'table' ? tablesIn(src, tokens, true) : tables, ...more })

  if (cur && cur.t === 'com') return null
  if (cur && cur.t === 'num') return null
  // The one place names go inside quotes: SHOW STATUS LIKE 'Thr…'.
  if (cur && cur.t === 'str') {
    const verb = u(before[0])
    const closed = cur.e - cur.s > 1 && at === cur.e && src[cur.e - 1] === src[cur.s]
    if (closed) return null
    const inside = { quoted: true }
    const prefix = src.slice(cur.s + 1, at).replace(/^%|%$/g, '')
    if (verb === 'SHOW' && u(back(1)) === 'LIKE') {
      const what = before.map(u)
      if (what.includes('STATUS') && !what.includes('TABLE')) return base('status', cur.s + 1, prefix, inside)
      if (what.includes('VARIABLES')) return base('variables', cur.s + 1, prefix, inside)
      if (what.includes('TABLES')) return base('table', cur.s + 1, prefix, inside)
    }
    if (engine === 'postgres' && v(back(1)) === '(' && /^(current_setting|set_config)$/i.test(v(back(2)))) return base('variables', cur.s + 1, prefix, inside)
    return null
  }
  if (cur && cur.t === 'var') {
    const m = /^@@(?:(?:global|session|local|persist)\.)?/i.exec(v(cur))
    return m ? base('variables', cur.s + Math.min(m[0].length, at - cur.s), src.slice(cur.s + m[0].length, at)) : null
  }
  if (cur && cur.t === 'param') return null
  const from = cur ? cur.s : at
  const prefix = cur ? src.slice(from, at).replace(/^[`"]/, '') : ''
  const q = { quote: cur && cur.t === 'id' }
  if (v(back(1)) === '.') {
    const owner = back(2)
    if (!owner || !['word', 'id', 'kw'].includes(owner.t)) return null
    const qualifier = unquote(v(owner))
    // After FROM a name with a dot is a schema's table; elsewhere it is a table's column, or a
    // schema's table when no table here has that name.
    let i = before.length - 3
    while (i > 0 && (v(before[i]) === '.' || ['word', 'id'].includes(before[i].t))) i -= 1
    return base('member', from, prefix, { ...q, qualifier, inFrom: TABLE_AFTER.has(u(before[i])) || (v(before[i]) === ',' && listOf(before.slice(0, i), u) === 'FROM') })
  }
  const last = back(1)
  const lw = u(last)
  if (!last) return base('start', from, prefix, q)
  if (lw === 'USE') return base('database', from, prefix, q)
  if (engine === 'postgres' && before.length === 1 && (lw === 'SHOW' || lw === 'SET' || lw === 'RESET')) return base('variables', from, prefix)
  if (engine === 'mysql' && u(before[0]) === 'SET' && (['GLOBAL', 'SESSION', 'PERSIST', 'SET'].includes(lw))) return base('variables', from, prefix)
  if (TABLE_AFTER.has(lw) && !(lw === 'UPDATE' && ['FOR', 'KEY'].includes(u(back(2)))) && !(lw === 'DESC' && before.length > 1) && !(lw === 'FROM' && u(before[0]) === 'SHOW' && !/COLUMNS|FIELDS|INDEX|INDEXES|KEYS/.test(u(back(2))))) return base('table', from, prefix, q)
  if (lw === 'FROM' && u(before[0]) === 'SHOW') return base('database', from, prefix, q)
  if (v(last) === ',' && listOf(before, u) === 'FROM') return base('table', from, prefix, q)
  // Straight after a table's name an alias is being typed, or the next clause's keyword.
  return base('expr', from, prefix, q)
}

// listOf is the clause a comma belongs to, at its own bracket level.
function listOf(before, u) {
  let depth = 0
  for (let i = before.length - 1; i >= 0; i -= 1) {
    const w = u(before[i])
    if (w === ')') depth += 1
    if (w === '(') { if (!depth) return ''; depth -= 1 }
    if (!depth && ['FROM', 'SELECT', 'WHERE', 'ON', 'SET', 'BY', 'VALUES', 'USING', 'HAVING'].includes(w)) return w
  }
  return ''
}

const PLAIN = { postgres: /^[a-z_][a-z0-9_$]*$/, mysql: /^[A-Za-z_$][A-Za-z0-9_$]*$/, clickhouse: /^[A-Za-z_][A-Za-z0-9_]*$/ }
// What to quote where the server does not list its reserved words (MariaDB, MySQL 5.7).
const RESERVED = new Set(`ADD ALL ALTER AND AS ASC BETWEEN BY CASE CHECK COLUMN CONSTRAINT CREATE CROSS CURRENT_USER DATABASE DEFAULT DELETE DESC DESCRIBE DISTINCT DROP ELSE
EXISTS EXPLAIN FOR FOREIGN FROM GRANT GROUP HAVING IN INDEX INNER INSERT INTERVAL INTO IS JOIN KEY KEYS KILL LEFT LIKE LIMIT LOCK MATCH NOT NULL ON OR ORDER OUTER OVER PARTITION
PRIMARY PROCEDURE RANGE RANK READ REFERENCES RENAME REPLACE RIGHT ROW ROWS SCHEMA SELECT SET SHOW TABLE THEN TO TRIGGER UNION UNIQUE UPDATE USE USING VALUES WHEN WHERE WINDOW WITH WRITE`.split(/\s+/))
// quoteName quotes a name only where the engine needs it.
export function quoteName(name, engine, force, reserved) {
  const plain = (PLAIN[engine] || PLAIN.mysql).test(name)
  const word = (reserved || RESERVED).has(name.toUpperCase())
  if (plain && !word && !force) return name
  const q = engine === 'mysql' ? '`' : '"'
  return q + name.replaceAll(q, q + q) + q
}

// rank keeps what matches and puts the best first: a name that starts with the text, then one with
// a word that does, then one that has it anywhere. A group's order decides between equals.
export function rank(options, prefix, max = 60) {
  const p = prefix.toLowerCase()
  const score = (o) => {
    const l = o.label.toLowerCase()
    if (!p) return 0
    if (l.startsWith(p)) return l === p ? 0 : 1
    const i = l.indexOf(p)
    if (i < 0) return -1
    return /[_.$ -]/.test(l[i - 1]) ? 2 : 3
  }
  const seen = new Set()
  return options.map((o, i) => ({ o, i, s: score(o) })).filter((x) => x.s >= 0)
    .sort((a, b) => a.s - b.s || (a.o.group || 0) - (b.o.group || 0) || a.i - b.i)
    .map((x) => x.o).filter((o) => { const k = `${o.kind === 'function' ? '()' : ''}${o.label.toLowerCase()}`; if (seen.has(k)) return false; seen.add(k); return true })
    .slice(0, max)
}

const FUNCTIONS = `COUNT SUM AVG MIN MAX ABS CEIL FLOOR ROUND MOD POWER COALESCE NULLIF GREATEST LEAST CONCAT CONCAT_WS LENGTH LOWER UPPER TRIM
REPLACE SUBSTRING NOW CURRENT_TIMESTAMP EXTRACT CAST ROW_NUMBER RANK DENSE_RANK LAG LEAD FIRST_VALUE LAST_VALUE NTILE`.split(/\s+/)
const STARTERS = ['SELECT', 'INSERT INTO', 'UPDATE', 'DELETE FROM', 'WITH', 'SHOW', 'EXPLAIN', 'CREATE TABLE', 'ALTER TABLE', 'CREATE INDEX', 'DROP TABLE', 'BEGIN', 'COMMIT', 'ROLLBACK', 'SET', 'ANALYZE TABLE', 'TRUNCATE TABLE']

const tableDetail = (t) => [t.kind === 'view' ? 'view' : 'table', t.schema].filter(Boolean).join(' in ')
const colDetail = (c) => [c.detail, c.key].filter(Boolean).join(', ')

async function sqlOptions(ctx, { engine, database, schema, source }) {
  const lower = ctx.prefix && ctx.prefix === ctx.prefix.toLowerCase()
  const words = ctx.quoted || ctx.quote ? { keywords: [], functions: [], reserved: null } : await source.words(database)
  const name = (n) => (ctx.quoted ? n : quoteName(n, engine, ctx.quote, words.reserved))
  const table = (t, group) => ({ label: t.name, kind: t.kind, detail: tableDetail(t), group, info: t.info,
    insert: engine === 'postgres' && t.schema && t.schema !== 'public' && t.schema !== schema && !ctx.qualifier && !ctx.quoted ? `${name(t.schema)}.${name(t.name)}` : name(t.name) })
  const column = (c, group) => ({ label: c.name, kind: 'column', detail: colDetail(c), info: c.table, insert: name(c.name), group })
  const keyword = (list, group) => list.map((k) => ({ label: lower ? k.toLowerCase() : k, insert: lower ? k.toLowerCase() : k, kind: 'keyword', group }))
  const database_ = async (group) => (await source.databases()).map((d) => ({ label: d, kind: 'database', insert: name(d), group }))
  const columnsOf = async (t, group) => (await source.columns(database, t.schema, t.name)).map((c) => column({ ...c, table: t.alias || t.name }, group))
  // Schemas stand where databases do on PostgreSQL: a name before a table's is one.
  const spaces = async (group) => (engine === 'postgres'
    ? (await source.schemas(database)).map((d) => ({ label: d, kind: 'schema', insert: name(d), group })) : database_(group))

  switch (ctx.kind) {
    case 'status': case 'variables': {
      const list = await source[ctx.kind](database)
      return list.map((x) => ({ label: x.name, insert: x.name, kind: x.kind, detail: x.value, info: x.info }))
    }
    case 'database': return engine === 'postgres' ? [] : database_(0)
    case 'start': return [...keyword(STARTERS, 0), ...keyword(words.keywords.filter((k) => !STARTERS.includes(k)), 5)]
    case 'member': {
      const q = ctx.qualifier.toLowerCase()
      const own = ctx.tables.filter((t) => (t.alias || t.name).toLowerCase() === q || t.name.toLowerCase() === q)
      if (!ctx.inFrom && own.length) return own[0].derived ? [] : columnsOf(own[0], 0)
      const list = await source.tables(engine === 'postgres' ? database : ctx.qualifier, engine === 'postgres' ? ctx.qualifier : '', ctx.prefix)
      return list.map((t) => table({ ...t, schema: '' }, 0))
    }
    case 'table': {
      const [list, dbs] = await Promise.all([source.tables(database, engine === 'postgres' ? schema : '', ctx.prefix), ctx.quoted ? [] : spaces(2)])
      return [...ctx.tables.filter((t) => t.derived).map((t) => ({ label: t.name, kind: 'table', detail: 'defined above', insert: name(t.name), group: 0 })),
        ...list.map((t) => table(t, 1)), ...dbs]
    }
    default: {
      const real = ctx.tables.filter((t) => !t.derived).slice(0, 8)
      const cols = (await Promise.all(real.map((t) => columnsOf(t, 0)))).flat()
      const fns = (words.functions.length ? words.functions : FUNCTIONS.map((n) => ({ name: n }))).map((f) => {
        const l = lower ? f.name.toLowerCase() : f.name
        return { label: l, insert: `${l}()`, caret: -1, kind: 'function', detail: f.detail, group: 3 }
      })
      return [...cols,
        ...ctx.tables.map((t) => ({ label: t.alias || t.name, kind: 'table', detail: t.alias && t.alias !== t.name ? t.name : 'in this statement', insert: name(t.alias || t.name), group: 1 })),
        ...keyword(words.keywords, 2), ...fns]
    }
  }
}

// ------------------------------------------------------------------ MongoDB

const list = (s) => s.trim().split(/\s+/)
export const MONGO_METHODS = list('find findOne aggregate countDocuments estimatedDocumentCount distinct insertOne insertMany updateOne updateMany replaceOne deleteOne deleteMany findOneAndUpdate findOneAndReplace findOneAndDelete getIndexes createIndex dropIndex hideIndex unhideIndex stats validate drop explain')
export const MONGO_CURSOR = list('sort limit skip projection hint collation maxTimeMS allowDiskUse count explain toArray')
export const MONGO_DB = list('getCollection getSiblingDB runCommand adminCommand getCollectionNames getCollectionInfos createCollection createView aggregate stats serverStatus hello currentOp killOp getProfilingStatus setProfilingLevel version dropDatabase')
export const MONGO_STAGES = list('$match $group $project $sort $limit $skip $unwind $lookup $addFields $set $unset $count $facet $bucket $bucketAuto $sortByCount $replaceRoot $replaceWith $sample $graphLookup $unionWith $setWindowFields $densify $fill $geoNear $indexStats $collStats $currentOp $out $merge')
export const MONGO_OPS = list(`$eq $ne $gt $gte $lt $lte $in $nin $and $or $nor $not $exists $type $expr $regex $options $elemMatch $all $size $mod $jsonSchema $text $search $where
$set $unset $inc $mul $rename $setOnInsert $min $max $currentDate $push $addToSet $pull $pop $each $position $slice $bit
$sum $avg $first $last $stdDevPop $stdDevSamp $cond $ifNull $switch $add $subtract $multiply $divide $round $abs $ceil $floor $concat $substrCP $toLower $toUpper $trim $split $strLenCP
$arrayElemAt $filter $map $reduce $concatArrays $isArray $dateToString $dateTrunc $dateDiff $dateAdd $year $month $dayOfMonth $hour $toInt $toLong $toDouble $toString $toDate $toObjectId $mergeObjects $objectToArray $arrayToObject`)
const MONGO_VALUES = ['ObjectId("")', 'ISODate("")', 'new Date()', 'NumberLong("")', 'NumberDecimal("")', 'UUID("")', 'true', 'false', 'null']

// collectionIn is the collection a statement is about, and where its name is written.
function collectionIn(src) {
  const m = /^db\s*(?:\.\s*getSiblingDB\([^)]*\)\s*)?(?:\.\s*getCollection\(\s*["']([^"']+)["']\s*\)|\[\s*["']([^"']+)["']\s*\]|\.\s*([\w$.]+?)(?=\s*\.\s*[\w$]+\s*\(|\s*\.\s*[\w$]*$|$))/.exec(src)
  const name = m ? m[1] || m[2] || m[3] : ''
  const s = m ? m[0].lastIndexOf(name) : -1
  return { name, s, e: s + name.length }
}

export function mongoContext(text, caret) {
  // The blank after the last word still belongs to the statement on this line.
  const near = mongoStatements(text).filter((x) => caret >= x.start && (caret <= x.end || !text.slice(x.end, caret).trim() && !text.slice(x.end, caret).includes('\n'))).pop()
  const b = near ? { start: near.start, end: Math.max(near.end, caret) } : { start: caret, end: caret }
  const src = text.slice(b.start, b.end)
  const at = caret - b.start
  const tokens = tokenize(src, 'mongodb')
  let cur = tokenAt(tokens, at)
  if (cur && (cur.t === 'op' || cur.t === 'punct')) cur = null
  if (cur && ['com', 'num', 'regex'].includes(cur.t)) return null
  const before = tokens.filter((k) => k.t !== 'com' && k.e <= (cur ? cur.s : at))
  const v = (k) => (k ? src.slice(k.s, k.e) : '')
  const collection = collectionIn(src).name
  let depth = 0
  for (const k of before) { if (k.t === 'punct') { const c = v(k); if ('([{'.includes(c)) depth += 1; else if (')]}'.includes(c)) depth -= 1 } }
  const base = (kind, from, prefix, more) => ({ kind, prefix, from: b.start + from, to: caret, collection, ...more })
  const from = cur ? cur.s : at
  const prefix = cur ? src.slice(from, at) : ''
  if (depth <= 0) {
    if (v(before[before.length - 1]) === '.') {
      const chain = before.slice(0, -1)
      if (chain.length === 1 && v(chain[0]) === 'db') return base('db', from, prefix)
      return base(v(chain[chain.length - 1]) === ')' && !/getCollection|getSiblingDB/.test(v(chain[chain.length - 4])) ? 'cursor' : 'method', from, prefix)
    }
    return before.length ? null : base('root', from, prefix)
  }
  const pipeline = /\.\s*aggregate\s*\(/.test(src)
  const prev = v(before[before.length - 1])
  if (cur && cur.t === 'str') {
    // "$field" as a value, "a.b" as a key, distinct("field").
    const inner = src.slice(cur.s + 1, at)
    if (inner[0] === '$') return base('field', cur.s + 2, inner.slice(1), { quoted: true })
    return prev === '{' || prev === ',' || /distinct$/.test(v(before[before.length - 2])) ? base('field', cur.s + 1, inner, { quoted: true }) : null
  }
  if (prefix[0] === '$') return base('operator', from, prefix, { pipeline })
  if (prev === '{' || prev === ',') return base('key', from, prefix, { pipeline })
  if (prev === ':' || prev === '[' || prev === '(') return base('value', from, prefix, { pipeline })
  return null
}

const BARE = /^[A-Za-z_$][\w$]*$/
async function mongoOptions(ctx, { database, source }) {
  const names = (arr, kind, group, insert = (x) => x, caret) => arr.map((l) => ({ label: l, insert: insert(l), kind, group, caret, info: (kind === 'keyword' ? STAGE_DOCS[l] : '') || OPERATOR_DOCS[l] || METHOD_DOCS[l] }))
  const call = (x) => `${x}()`
  const fields = async (group) => (ctx.collection && database ? await source.fields(database, ctx.collection) : [])
    .map((f) => ({ label: f.name, kind: 'column', detail: f.detail, info: f.info, group, insert: ctx.quoted ? f.name : `${BARE.test(f.name) ? f.name : `"${f.name}"`}: ` }))
  switch (ctx.kind) {
    case 'root': return [...names(['db.'], 'keyword', 0), ...names(['use ', 'show dbs', 'show collections', 'rs.status()'], 'keyword', 1)]
    case 'db': {
      const colls = database ? await source.tables(database, '', ctx.prefix) : []
      return [...colls.map((c) => ({ label: c.name, kind: c.kind === 'view' ? 'view' : 'table', group: 0, detail: c.rows != null ? `about ${c.rows} documents` : '',
        insert: /^[A-Za-z_][\w.$]*$/.test(c.name) ? c.name : `getCollection("${c.name}")` })), ...names(MONGO_DB, 'function', 1, call, -1)]
    }
    case 'method': return names(MONGO_METHODS, 'function', 0, call, -1)
    case 'cursor': return names(MONGO_CURSOR, 'function', 0, call, -1)
    case 'operator': return [...(ctx.pipeline ? names(MONGO_STAGES, 'keyword', 0, (x) => `${x}: `) : []), ...names(MONGO_OPS.filter((x) => !ctx.pipeline || !MONGO_STAGES.includes(x)), 'function', 1, (x) => `${x}: `)]
    case 'field': return fields(0)
    case 'key': return [...await fields(0), ...(ctx.prefix ? [] : ctx.pipeline ? names(MONGO_STAGES, 'keyword', 1, (x) => `${x}: `) : names(MONGO_OPS.slice(0, 21), 'function', 1, (x) => `${x}: `))]
    default: return names(MONGO_VALUES, 'keyword', 0, undefined, undefined).map((o) => (o.label.endsWith('("")') ? { ...o, caret: -2 } : o))
  }
}

// ------------------------------------------------------------------ Valkey

// valkeyContext also says which command the line is, for the help under the editor.
export function valkeyContext(text, caret) {
  const start = text.lastIndexOf('\n', caret - 1) + 1
  const line = text.slice(start, caret)
  if (/^\s*(#|\/\/)/.test(line)) return null
  const rest = text.slice(start).split('\n')[0]
  const words = rest.trim().split(/\s+/).filter(Boolean).map((w) => w.toUpperCase())
  const typed = line.replace(/^\s+/, '')
  const parts = typed.split(/\s+/)
  const prefix = parts[parts.length - 1] || ''
  return { kind: parts.length === 1 ? 'command' : 'argument', index: parts.length - 1, first: parts[0].toUpperCase(), words, prefix, from: caret - prefix.length, to: caret }
}

// commandDoc finds the help of a line: CONFIG GET before CONFIG.
export const commandDoc = (commands, words) => (words && words.length
  ? commands.find((c) => c.name === `${words[0]} ${words[1] || ''}`.trim()) || commands.find((c) => c.name === words[0]) : null) || null

async function valkeyOptions(ctx, { database, source }) {
  const commands = await source.commands()
  const lower = ctx.prefix && ctx.prefix === ctx.prefix.toLowerCase()
  const say = (s) => (lower ? s.toLowerCase() : s)
  if (ctx.kind === 'command') {
    return commands.filter((c) => !c.name.includes(' ') && c.name !== 'KEYS').map((c) => ({ label: say(c.name), insert: `${say(c.name)} `, kind: 'command', detail: c.info }))
  }
  const doc = commands.find((c) => c.name === ctx.first)
  if (ctx.index === 1 && doc && doc.subs && doc.subs.length) {
    return doc.subs.map((s) => ({ label: say(s), insert: `${say(s)} `, kind: 'command', detail: (commands.find((c) => c.name === `${ctx.first} ${s}`) || {}).info }))
  }
  const own = commandDoc(commands, ctx.words)
  if (!own || !/\bkey\b/.test(own.detail || '')) return []
  const many = /\[key …\]/.test(own.detail)
  if (ctx.index > (own.name.includes(' ') ? 2 : 1) && !many) return []
  const keys = await source.keys(database, ctx.prefix.replace(/^["']/, ''))
  return keys.map((k) => ({ label: k.name, kind: 'key', detail: k.detail, insert: /[\s"'\\]/.test(k.name) ? `"${k.name.replace(/(["\\])/g, '\\$1')}"` : k.name }))
}

// ------------------------------------------------------------------ both

export function completionContext(text, caret, engine) {
  if (engine === 'mongodb') return mongoContext(text, caret)
  if (engine === 'valkey') return valkeyContext(text, caret)
  return sqlContext(text, caret, engine)
}

// phraseAt is the words typed at the start of a statement, which is where a snippet, a check or a
// saved query goes in: {from, text}, or null elsewhere.
function phraseAt(text, caret, engine) {
  let from = caret
  if (engine === 'valkey') from = text.lastIndexOf('\n', caret - 1) + 1
  else {
    const list = engine === 'mongodb' ? mongoStatements(text).map((b) => ({ code: b.start, end: b.end })) : splitStatements(text, engine)
    const b = list.find((x) => caret > x.code && (caret <= x.end || (engine === 'mongodb' && /^[ \t]+$/.test(text.slice(x.end, caret)))))
    if (b) from = b.code
  }
  const said = text.slice(from, caret)
  const rest = text.slice(caret).split('\n')[0].trim()
  return /^[\w-]*(?: [\w-]+)* ?$/.test(said) && said.length < 80 && (!rest || rest === ';') ? { from, text: said } : null
}

// complete is the options at the caret, best first. opts: {engine, database, schema, source}.
export async function complete(text, caret, opts) {
  const ctx = completionContext(text, caret, opts.engine)
  const said = opts.source.library ? phraseAt(text, caret, opts.engine) : null
  const several = !!said && said.text.trim().includes(' ')
  if (!ctx && !several) return []
  const kept = said && (several || said.from === ctx.from) ? (await opts.source.library(opts.engine)).map((o) => ({ ...o, group: 1 })) : []
  const at = (list, from, to) => list.map((o) => ({ ...o, from, to }))
  const named = several ? at(rank(kept, said.text.trimEnd()), said.from, caret) : []
  if (!ctx) return named
  const options = await (opts.engine === 'mongodb' ? mongoOptions : opts.engine === 'valkey' ? valkeyOptions : sqlOptions)(ctx, opts)
  const p = ctx.kind === 'argument' ? ctx.prefix.replace(/^["']/, '') : ctx.prefix
  const out = [...named, ...at(rank(several ? options : [...options, ...kept], p, p || !kept.length ? 60 : 250), ctx.from, ctx.to)]
  // A word that is already whole is not offered back.
  return out.length === 1 && out[0].insert.trim() === ctx.prefix ? [] : out
}

// ------------------------------------------------------------------ hover

// describeAt is what the name at an offset is: {title, lines: [[label, value]], text, open}, or null.
export async function describeAt(text, at, { engine, database, schema, source }) {
  if (engine === 'mongodb') return describeMongo(text, at, { database, source })
  if (engine === 'valkey') return describeValkey(text, at, { database, source })
  const b = splitStatements(text, engine).find((x) => at >= x.start && at <= x.end)
  if (!b) return null
  const src = text.slice(b.start, b.end)
  const tokens = tokenize(src, engine).filter((k) => k.t !== 'com')
  const i = tokens.findIndex((k) => at - b.start >= k.s && at - b.start < k.e)
  const k = tokens[i]
  if (!k || !['word', 'id', 'var', 'kw', 'str'].includes(k.t)) return null
  const raw = src.slice(k.s, k.e)
  const variable = async (n) => {
    let x = (await source.variables(database)).find((y) => y.name.toLowerCase() === n.toLowerCase())
    // MySQL lists its variables without saying which can change: it is asked about this one.
    if (x && !x.dynamic && source.variable) x = { ...x, ...Object.fromEntries(Object.entries(await source.variable(x.name) || {}).filter(([key, v]) => ['dynamic', 'info'].includes(key) && v)) }
    return x ? { title: x.name, kind: 'variable', text: x.info, lines: [['Value', x.value === '' ? 'empty' : x.value], ['Scope', x.scope], ['Can change while running', x.dynamic]].filter((l) => l[1]) } : null
  }
  if (k.t === 'str') { // SHOW STATUS LIKE 'Threads_running'
    if (!/^SHOW$/i.test(src.slice(tokens[0].s, tokens[0].e)) || !i || !/^LIKE$/i.test(src.slice(tokens[i - 1].s, tokens[i - 1].e))) return null
    const x = /\bSTATUS\b/i.test(src) ? (await source.status(database)).find((y) => y.name.toLowerCase() === raw.slice(1, -1).toLowerCase()) : null
    return x ? { title: x.name, kind: 'status value', lines: [['Value', x.value === '' ? 'empty' : x.value]] } : variable(raw.slice(1, -1))
  }
  if (k.t === 'var') return raw.startsWith('@@') ? variable(raw.replace(/^@@((global|session|local|persist)\.)?/i, '')) : null
  if (/^(SHOW|SET|RESET)$/i.test(src.slice(tokens[0].s, tokens[0].e)) && k.t !== 'kw') { const x = await variable(raw); if (x) return x }
  const isCall = tokens[i + 1] && src[tokens[i + 1].s] === '('
  if (k.t === 'kw' && !isCall) return null
  const name = unquote(raw)
  const same = (a, z) => (a || '').toLowerCase() === (z || '').toLowerCase()
  const tables = tablesIn(src, tokens)
  const dotted = i > 1 && src[tokens[i - 1].s] === '.'
  const owner = dotted ? unquote(src.slice(tokens[i - 2].s, tokens[i - 2].e)) : ''
  if (isCall && !tables.some((t) => same(t.name, name))) {
    const f = await source.func(database, name)
    if (f.length) return { title: f[0].name, kind: 'function', text: f[0].info, code: f.map((x) => x.detail).join('\n') }
    // One of the database's own: the server's help does not have it.
    const own = (await source.words(database)).functions.find((x) => x.detail && same(x.name, name))
    const called = i > 0 && /^CALL$/i.test(src.slice(tokens[0].s, tokens[0].e)) ? 'procedure' : 'function'
    return own ? { title: own.name, kind: called, code: own.detail, open: engine === 'mysql' && !owner ? { name: own.name, database, schema: '', kind: called } : undefined } : null
  }
  const tbl = tables.find((t) => !t.derived && (same(t.name, name) || same(t.alias, name)) && (!owner || same(t.schema, owner)))
  if (tbl) {
    const db = engine === 'postgres' ? database : tbl.schema || database
    const found = (await source.tables(db, engine === 'postgres' ? tbl.schema || schema : '', tbl.name)).find((t) => same(t.name, tbl.name))
    const cols = await source.columns(database, tbl.schema, tbl.name)
    if (!found && !cols.length) return null
    return { title: tbl.name, kind: found ? found.kind : 'table', text: found && found.info, rows: found && found.rows, bytes: found && found.bytes, columns: cols,
      open: { name: tbl.name, database: db, schema: engine === 'postgres' ? (found && found.schema) || tbl.schema || 'public' : '', kind: found ? found.kind : 'table' } }
  }
  const real = tables.filter((t) => !t.derived && (!owner || same(t.alias, owner) || same(t.name, owner))).slice(0, 8)
  for (const t of real) {
    // One at a time: the first table that has it is the answer.
    // eslint-disable-next-line no-await-in-loop
    const c = (await source.columns(database, t.schema, t.name)).find((x) => same(x.name, name))
    if (c) return { title: `${t.name}.${c.name}`, kind: 'column', text: c.info, lines: [['Type', c.detail], ['Index', c.key || 'none starts with it']] }
  }
  if (tokens[i + 1] && src[tokens[i + 1].s] === '.') {
    const list = engine === 'postgres' ? await source.schemas(database) : await source.databases()
    if (list.some((d) => same(d, name))) return { title: name, kind: engine === 'postgres' ? 'schema' : 'database' }
  }
  return null
}

async function describeMongo(text, at, { database, source }) {
  const all = mongoStatements(text)
  const b = all.find((x) => at >= x.start && at < x.end)
  if (!b) return null
  const src = text.slice(b.start, b.end)
  const off = at - b.start
  // The database the statement is on: its own, the one an earlier `use` picked, or the tab's.
  const used = all.filter((x) => x.end <= b.start).map((x) => /^use\s+["']?([^\s"';]+)/.exec(text.slice(x.start, x.end))).filter(Boolean).pop()
  const db = (/^db\s*\.\s*getSiblingDB\(\s*["']([^"']+)/.exec(src) || used || [])[1] || database
  const coll = collectionIn(src)
  const fields = coll.name && db ? () => source.fields(db, coll.name) : async () => []
  if (coll.name && off >= coll.s && off < coll.e) {
    const found = db ? (await source.tables(db, '', coll.name)).find((t) => t.name === coll.name) : null
    const has = await fields()
    if (!found && !has.length) return null
    return { title: coll.name, kind: found ? found.kind : 'collection', unit: 'documents', rows: found && found.rows, columns: has,
      text: has.length ? 'Its fields, from a sample of its documents:' : 'No document was found to read its fields from.',
      open: { name: coll.name, database: db, schema: '', kind: found ? found.kind : 'collection' } }
  }
  const tokens = tokenize(src, 'mongodb').filter((k) => k.t !== 'com')
  const i = tokens.findIndex((k) => off >= k.s && off < k.e)
  const k = tokens[i]
  if (!k || !['word', 'var', 'str', 'kw'].includes(k.t)) return null
  const v = (n) => (tokens[n] ? src.slice(tokens[n].s, tokens[n].e) : '')
  const plain = (n) => (tokens[n].t === 'str' ? v(n).slice(1, -1) : v(n))
  const name = plain(i)
  if (name[0] === '$' && v(i + 1) === ':') {
    // $set and a few others are a stage in a pipeline and an operator elsewhere.
    const stage = /\.\s*aggregate\s*\(/.test(src) && STAGE_DOCS[name]
    return stage || OPERATOR_DOCS[name] || STAGE_DOCS[name] ? { title: name, kind: stage || !OPERATOR_DOCS[name] ? 'stage' : 'operator', text: stage || OPERATOR_DOCS[name] || STAGE_DOCS[name] } : null
  }
  if (v(i + 1) === '(' && v(i - 1) === '.' && METHOD_DOCS[name]) {
    const m = /^(\(.*?\)) (.*)$/.exec(METHOD_DOCS[name])
    return { title: name, kind: 'method', code: m ? `${name}${m[1]}` : name, text: m ? m[2] : METHOD_DOCS[name] }
  }
  // A field: a key, "$field" as a value, or distinct("field"). A key inside another's document has
  // that one's name before it.
  const value = k.t === 'str' && name[0] === '$' && name[1] !== '$'
  if (!value && v(i + 1) !== ':' && !(k.t === 'str' && /distinct$/.test(v(i - 2)))) return null
  const path = []
  for (let n = i - 1, depth = 0; n >= 0 && !value; n -= 1) {
    if (tokens[n].t !== 'punct') continue
    if ('}])'.includes(v(n))) depth += 1
    else if ('{[('.includes(v(n))) {
      if (depth) depth -= 1
      else if (v(n) === '{' && v(n - 1) === ':' && plain(n - 2)[0] !== '$') path.unshift(plain(n - 2))
    }
  }
  const own = value ? name.slice(1) : name
  const list = await fields()
  const f = list.find((x) => x.name === [...path, own].join('.')) || list.find((x) => x.name === own)
  return f ? { title: `${coll.name}.${f.name}`, kind: 'field', lines: [['Type', f.detail], ['Seen', f.info], ['Index', f.key || 'none starts with it']].filter((l) => l[1]) } : null
}

async function describeValkey(text, at, { database, source }) {
  const all = tokenize(text, 'valkey')
  const i = all.findIndex((k) => at >= k.s && at < k.e)
  if (i < 0 || all[i].t === 'com') return null
  let first = i
  while (first > 0 && all[first - 1].t !== 'com' && !text.slice(all[first - 1].e, all[first].s).includes('\n')) first -= 1
  const v = (n) => { const w = all[n] ? text.slice(all[n].s, all[n].e) : ''; return all[n] && all[n].t === 'str' ? w.slice(1, -1) : w }
  const doc = commandDoc(await source.commands(), [v(first), v(first + 1)].map((w) => w.toUpperCase()))
  if (!doc) return null
  const n = i - first - (doc.name.includes(' ') ? 1 : 0)
  if (n <= 0) return commandCard(doc)
  const word = v(i)
  if (/\bkey\b/.test(doc.detail || '') && (n === 1 || /\[key …\]/.test(doc.detail))) {
    const key = (await source.keys(database, word)).find((x) => x.name === word)
    if (key) return { title: key.name, kind: 'key', lines: [['Type', key.detail]].filter((l) => l[1]), open: { name: key.name, database, schema: '', kind: 'key' } }
  }
  // An option of the command, such as NX: the command's help says where it goes.
  return /^[A-Z]+$/.test(word.toUpperCase()) && new RegExp(`\\b${word.toUpperCase()}\\b`).test(doc.detail || '') ? commandCard(doc) : null
}

export const commandCard = (doc) => ({ title: doc.name, kind: 'command', text: doc.info, code: doc.detail, lines: [['Cost', doc.complexity], ['Since', doc.since]].filter((l) => l[1]) })

// destructiveText says a submission would remove something, for the engines isDestructiveSQL does
// not read. Asked about before it runs, like a DROP.
const MONGO_REMOVES = /\.\s*(drop|dropDatabase|deleteMany|deleteOne|remove|findOneAndDelete|dropIndex|dropIndexes)\s*\(|\b(drop|dropDatabase|shutdown)["']?\s*:/
const VALKEY_REMOVES = new Set(['FLUSHALL', 'FLUSHDB', 'SHUTDOWN', 'DEL', 'UNLINK'])
export function destructiveText(text, engine) {
  if (engine === 'mongodb') return tokenize(text, engine).some((k) => k.t === 'com') ? MONGO_REMOVES.test(stripComments(text, engine)) : MONGO_REMOVES.test(text)
  if (engine === 'valkey') return tokenize(text, engine).some((k) => k.t === 'kw' && VALKEY_REMOVES.has(text.slice(k.s, k.e).toUpperCase()))
  return false
}
function stripComments(text, engine) {
  let out = ''
  let at = 0
  for (const k of tokenize(text, engine)) if (k.t === 'com') { out += text.slice(at, k.s); at = k.e }
  return out + text.slice(at)
}
