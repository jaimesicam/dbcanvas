// The SQL formatter. It moves blanks and nothing else: every token, comment and letter case is the
// writer's, and a text whose tokens would come out differently is given back as it was.
//
// A clause starts a line. What follows it stays on that line while it fits, and otherwise gets a
// line per item (a comma in a list, an AND in a condition). A subquery is indented inside its
// parentheses. Procedures and triggers are left alone: their bodies are programs, not statements.
import { tokenize } from './dbxTokens.js'

const WIDTH = 88
const STEP = 2

// The words that start a clause, longest first where one begins another.
const CLAUSES = [
  'WITH RECURSIVE', 'WITH', 'SELECT', 'FROM', 'PREWHERE', 'WHERE', 'GROUP BY', 'HAVING', 'WINDOW', 'ORDER BY', 'LIMIT', 'OFFSET', 'FETCH',
  'FOR UPDATE', 'FOR SHARE', 'LOCK IN SHARE MODE', 'UNION ALL', 'UNION DISTINCT', 'UNION', 'INTERSECT', 'EXCEPT',
  'NATURAL JOIN', 'NATURAL LEFT JOIN', 'INNER JOIN', 'LEFT OUTER JOIN', 'LEFT JOIN', 'RIGHT OUTER JOIN', 'RIGHT JOIN', 'FULL OUTER JOIN',
  'FULL JOIN', 'CROSS JOIN', 'STRAIGHT_JOIN', 'JOIN',
  'INSERT INTO', 'INSERT IGNORE INTO', 'REPLACE INTO', 'VALUES', 'UPDATE', 'SET', 'DELETE FROM', 'USING', 'RETURNING',
  'ON CONFLICT', 'ON DUPLICATE KEY UPDATE', 'SETTINGS', 'FORMAT',
].map((c) => c.split(' ')).sort((a, b) => b.length - a.length)
const LISTS = new Set(['SELECT', 'GROUP BY', 'ORDER BY', 'SET', 'VALUES', 'RETURNING', 'WITH', 'WITH RECURSIVE', 'FROM', 'ON DUPLICATE KEY UPDATE', 'WINDOW'])
const CONDS = new Set(['WHERE', 'HAVING', 'PREWHERE'])
const JOINS = /JOIN$/
const SPACED = new Set(['=', '<', '>', '<=', '>=', '<>', '!=', ':='])

const isLine = (t) => t.t === 'com' && (t.v.startsWith('--') || t.v.startsWith('#'))
const up = (t) => (t && t.t !== 'str' && t.t !== 'id' && t.v ? t.v.toUpperCase() : '')

// parse groups tokens into a tree: a group is {t: '(', kids}.
function tree(toks) {
  const root = { kids: [] }
  const stack = [root]
  for (const k of toks) {
    const top = stack[stack.length - 1]
    if (k.t === 'punct' && k.v === '(') {
      const g = { t: '(', v: '(', gap: k.gap, kids: [] }
      top.kids.push(g)
      stack.push(g)
    } else if (k.t === 'punct' && k.v === ')') {
      if (stack.length === 1) return null
      stack.pop().closed = true
    } else top.kids.push(k)
  }
  return stack.length === 1 ? root : null
}

// space: is there one between two neighbours on a line. Mostly what was typed: "count (" and
// "count(" are different things to MySQL.
function space(a, b) {
  if (!a) return false
  if (b.v === ',' || b.v === ';' || b.v === '.' || a.v === '.') return a.v === ',' // a . b is written a.b
  if (a.v === ',') return true
  if (b.t === 'op' && SPACED.has(b.v)) return true
  if (a.t === 'op' && SPACED.has(a.v)) return true
  return b.gap
}

function inline(nodes) {
  let s = ''
  let prev = null
  for (const n of nodes) {
    if (space(prev, n)) s += ' '
    s += n.t === '(' ? `(${inline(n.kids)})` : n.v
    prev = n
  }
  return s
}
const hasLine = (nodes) => nodes.some((n) => (n.t === '(' ? hasLine(n.kids) : isLine(n) || (n.t === 'com' && n.v.includes('\n'))))
const isQuery = (nodes) => { const f = nodes.find((n) => n.t !== 'com'); return ['SELECT', 'WITH', 'VALUES'].includes(up(f)) || (f && f.t === '(' && isQuery(f.kids)) }
const hasQuery = (nodes) => nodes.some((n) => n.t === '(' && (isQuery(n.kids) || hasQuery(n.kids)))
const fits = (nodes, col) => !hasLine(nodes) && !hasQuery(nodes) && col + inline(nodes).length <= WIDTH

// clauses cuts a level into [{name, head, body}].
function clauses(nodes) {
  const out = [{ name: '', head: [], body: [] }]
  let depth = 0 // CASE … END
  for (let i = 0; i < nodes.length; i += 1) {
    const w = up(nodes[i])
    if (w === 'CASE') depth += 1
    if (w === 'END' && depth) depth -= 1
    const c = !depth && nodes[i].t !== 'com' && nodes[i].t !== '(' && CLAUSES.find((words) => words.every((x, k) => up(nodes[i + k]) === x))
    const before = up(nodes[i - 1])
    const name = c ? c.join(' ') : ''
    const cur = out[out.length - 1]
    const no = !c
      // LEFT(x, 1) and VALUES(col) are functions; "IS DISTINCT FROM", "FOR UPDATE OF", "WITH TIES",
      // "UPDATE" after FOR or ON, "SET" in "CHARACTER SET" and "FROM" in "SHOW COLUMNS FROM" are not clauses.
      || (name === 'VALUES' && nodes[i + 1] && nodes[i + 1].t === '(' && !nodes[i + 1].gap && cur.name.startsWith('ON DUPLICATE'))
      || (name === 'SET' && !['UPDATE', ''].includes(out[0].name || out[1]?.name || '') && !out.some((x) => x.name === 'UPDATE' || x.name === 'ON CONFLICT'))
      || (name === 'SET' && ['CHARACTER', 'DEFAULT', 'ON'].includes(before))
      || (name === 'UPDATE' && ['ON', 'FOR', 'KEY', 'DO', 'BEFORE', 'AFTER', 'OR'].includes(before))
      || (name === 'FROM' && before === 'DISTINCT' && ['WHERE', 'HAVING', 'PREWHERE'].includes(cur.name))
      || (name === 'WITH' && out.length > 1)
      || (name === 'USING' && !out.some((x) => x.name === 'DELETE FROM'))
      || ((name === 'FORMAT' || name === 'SETTINGS') && !out.some((x) => x.name === 'SELECT' || x.name === 'INSERT INTO'))
      || (name === 'WINDOW' && nodes[i + 1] && nodes[i + 1].t === '(')
      || (name === 'OFFSET' && cur.name === 'LIMIT')
      || (name === 'FETCH' && !out.some((x) => x.name === 'SELECT'))
    if (no) { cur.body.push(nodes[i]); continue }
    out.push({ name, head: nodes.slice(i, i + c.length), body: [] })
    i += c.length - 1
  }
  return out.filter((c) => c.name || c.body.length)
}

// cut splits a clause's body at its commas, or before its ANDs and ORs. A comment after a comma, on
// the comma's own line, stays with what it is about.
function cut(nodes, by) {
  const out = [[]]
  let between = false
  let kase = 0
  for (let i = 0; i < nodes.length; i += 1) {
    const n = nodes[i]
    const w = up(n)
    if (w === 'CASE') kase += 1
    if (w === 'END' && kase) kase -= 1
    if (w === 'BETWEEN') between = true
    if (by === ',' && n.v === ',' && n.t === 'punct') {
      out[out.length - 1].push(n)
      if (nodes[i + 1] && isLine(nodes[i + 1]) && !nodes[i + 1].line) { out[out.length - 1].push(nodes[i + 1]); i += 1 }
      out.push([])
    } else if (by === 'and' && !kase && (w === 'AND' || w === 'OR') && out[out.length - 1].length) {
      if (w === 'AND' && between) { between = false; out[out.length - 1].push(n) } else out.push([n])
    } else out[out.length - 1].push(n)
  }
  return out.filter((x) => x.length)
}

const pad = (n) => ' '.repeat(n)

// layout writes nodes from column col of a line that is already begun; further lines are at indent.
function layout(nodes, indent, col) {
  if (fits(nodes, col)) return inline(nodes)
  let s = ''
  let here = col
  let prev = null
  let fresh = false // a line comment ended the line
  const nl = (n) => { s = `${s.replace(/ +$/, '')}\n${pad(n)}`; here = n; prev = null; fresh = false }
  const put = (t) => { s += t; const j = t.lastIndexOf('\n'); here = j < 0 ? here + t.length : t.length - j - 1 }
  let kase = 0
  const wide = !fits(nodes, col)
  for (const n of nodes) {
    if (fresh) nl(indent)
    const w = up(n)
    if (kase && wide && (w === 'WHEN' || w === 'ELSE')) nl(indent + STEP * kase)
    else if (kase && wide && w === 'END') nl(indent + STEP * (kase - 1))
    if (space(prev, n)) put(' ')
    if (n.t === '(') {
      if (isQuery(n.kids)) {
        put(`(\n${pad(indent + STEP)}${query(n.kids, indent + STEP)}`)
        nl(indent)
        put(')')
      } else if (fits(n.kids, here + 1)) put(`(${inline(n.kids)})`)
      else {
        const parts = cut(n.kids, ',')
        const list = parts.length > 1 ? parts : cut(n.kids, 'and')
        put('(')
        for (const p of list) { nl(indent + STEP); put(layout(p, indent + STEP, indent + STEP)) }
        nl(indent)
        put(')')
      }
    } else {
      put(n.v)
      fresh = isLine(n)
    }
    if (w === 'CASE') kase += 1
    if (w === 'END' && kase) kase -= 1
    prev = n
  }
  return s
}

const endsInLine = (nodes) => { const l = nodes[nodes.length - 1]; return !!l && isLine(l) }

// query lays out one level's clauses. A clause's own first line is at indent.
function query(nodes, indent) {
  const out = []
  for (const c of clauses(nodes)) {
    const head = inline(c.head)
    if (!c.body.length) { out.push(head); continue }
    if (!c.name) { out.push(layout(c.body, indent, indent)); continue }
    const by = LISTS.has(c.name) ? ',' : CONDS.has(c.name) ? 'and' : ''
    const parts = by ? cut(c.body, by) : [c.body]
    const one = fits(c.body, indent + head.length + 1)
    if (parts.length < 2 || (one && (by === ',' || parts.length < 3 && indent + head.length + inline(c.body).length < 60))) {
      let body = c.body
      let tail = ''
      // A join's condition goes under it when the two do not fit one line.
      if (JOINS.test(c.name) && !one) {
        const on = body.findIndex((n) => up(n) === 'ON')
        if (on > 0) {
          const conds = cut(body.slice(on + 1), 'and')
          tail = `\n${pad(indent + STEP)}ON `.replace('ON', body[on].v)
            + conds.map((p) => layout(p, indent + STEP * 2, indent + STEP * 2)).join(`\n${pad(indent + STEP * 2)}`)
          body = body.slice(0, on)
        }
      }
      out.push(`${head}${body[0].gap || body[0].t !== '(' ? ' ' : ''}${layout(body, indent, indent + head.length + 1)}${tail}`)
      continue
    }
    const inner = indent + STEP
    if (by === 'and') {
      out.push(`${head} ${parts.map((p) => layout(p, inner, inner)).join(`\n${pad(inner)}`)}`)
    } else {
      out.push(`${head}\n${parts.map((p) => pad(inner) + layout(p, inner, inner)).join('\n')}`)
    }
  }
  return out.join(`\n${pad(indent)}`)
}

const PROGRAM = /^CREATE\s+(OR\s+REPLACE\s+)?(DEFINER\s*=\s*\S+\s+)?(AGGREGATE\s+)?(PROCEDURE|FUNCTION|TRIGGER|EVENT|PACKAGE)\b|^DELIMITER\b|^DO\s*\$/i

export function formatSQL(sql, engine = 'mysql') {
  if (!sql || !sql.trim()) return sql
  const lex = (text) => tokenize(text, engine).map((k) => ({ t: k.t, v: text.slice(k.s, k.e), s: k.s, e: k.e }))
  const toks = lex(sql)
  toks.forEach((k, i) => {
    const between = i ? sql.slice(toks[i - 1].e, k.s) : ''
    k.gap = between.length > 0
    k.line = between.includes('\n') // it began its own line
  })
  const out = []
  let cur = []
  for (let i = 0; i <= toks.length; i += 1) {
    const k = toks[i]
    if (k && !(k.t === 'punct' && k.v === ';')) { cur.push(k); continue }
    if (!cur.length) { if (k) out.push(';'); continue }
    // Comments before a statement keep their own lines.
    const lead = []
    while (cur.length && cur[0].t === 'com' && (isLine(cur[0]) || (cur[1] && cur[1].line))) lead.push(cur.shift().v)
    const src = cur.length ? sql.slice(cur[0].s, cur[cur.length - 1].e) : ''
    if (PROGRAM.test(src)) {
      // The ; inside a body are its own, so everything from here on is as it was.
      const rest = sql.slice(cur[0].s).trim()
      out.push([...lead, rest].join('\n'))
      cur = []
      break
    }
    const t = cur.length ? tree(cur) : { kids: [] }
    if (!t) return sql // brackets that do not match: there is nothing sure to lay out
    // SHOW … FROM and GRANT … ON have the words of clauses and not their meaning.
    const flat = ['SHOW', 'GRANT', 'REVOKE', 'KILL', 'CALL', 'DESCRIBE', 'DESC', 'USE'].includes(up(cur[0]))
    const body = !cur.length ? '' : flat ? layout(t.kids, 0, 0) : query(t.kids, 0)
    const semi = k ? (endsInLine(cur) ? '\n;' : ';') : ''
    out.push([...lead, body].filter(Boolean).join('\n') + semi)
    cur = []
  }
  const text = out.join('\n\n').replace(/[ \t]+$/gm, '')
  const same = lex(text)
  const spot = (list) => list.map((k) => (k.t === 'com' || k.t === 'str' ? k.v.replace(/[ \t]+$/gm, '') : k.v)).join('\u0001')
  return spot(same) === spot(toks) ? text : sql
}
