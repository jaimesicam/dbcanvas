// The Explorer's tokenizer: one pass over a text, for the colours, the completion, the parameters
// and the formatter, so they agree about what is a string and what is a comment. It never fails:
// a string that is not closed runs to the end of the text.
//
// A token is {t, s, e}: its type and where it starts and ends. Blanks are the gaps between.
//   kw word str id num com var param op punct regex cmd

const KEYWORDS = `ADD AFTER AGAINST ALL ALTER ALWAYS ANALYZE AND ANY AS ASC ASOF AUTO_INCREMENT BEFORE BEGIN BETWEEN BIGINT BINARY
BLOB BOOLEAN BOTH BY CALL CASCADE CASE CAST CHANGE CHAR CHARACTER CHECK CHECKPOINT CLUSTER COALESCE COLLATE COLUMN COMMENT COMMIT
COMMITTED CONCURRENTLY CONFLICT CONSTRAINT CREATE CROSS CURRENT CURRENT_DATE CURRENT_TIMESTAMP CURRENT_USER DATABASE DATABASES DATE DATETIME
DEALLOCATE DECIMAL DECLARE DEFAULT DEFINER DELETE DESC DESCRIBE DISTINCT DO DOUBLE DROP DUPLICATE ELSE END ENGINE EVENT EXCEPT EXECUTE EXISTS EXPLAIN
EXTENSION FALSE FETCH FINAL FIRST FLOAT FLUSH FOLLOWING FOR FORCE FOREIGN FORMAT FROM FULL FUNCTION GENERATED GLOBAL GRANT GROUP HAVING IF IGNORE ILIKE
IN INDEX INNER INSERT INT INTEGER INTERSECT INTERVAL INTO IS ISOLATION JOIN JSON JSONB KEY KEYS KILL LANGUAGE LAST LATERAL LEADING LEFT LEVEL LIKE LIMIT LOCAL
LOCK LOCKED LONGTEXT MATERIALIZED MERGE MODIFY NATURAL NOT NOWAIT NULL NULLS NUMERIC OF OFFSET ON ONLY OPTIMIZE OR ORDER OUTER OVER PARTITION PERSIST
PRECEDING PREPARE PREWHERE PRIMARY PROCEDURE PROCESSLIST RANGE READ RECURSIVE REFERENCES REGEXP REINDEX RELEASE RENAME REPEATABLE REPLACE RESET RESTRICT
RETURNING RETURNS REVOKE RIGHT RLIKE ROLLBACK ROW ROWS SAVEPOINT SCHEMA SCHEMAS SELECT SERIALIZABLE SESSION SET SETTINGS SHARE SHOW SIMILAR SKIP SMALLINT START
STATUS STORED STRAIGHT_JOIN TABLE TABLES TEMP TEMPORARY TEXT THEN TIME TIMESTAMP TINYINT TO TRAILING TRANSACTION TRIGGER TRUE TRUNCATE UNBOUNDED UNCOMMITTED
UNION UNIQUE UNLOCK UNSIGNED UPDATE USE USING VACUUM VALUES VARCHAR VARIABLES VERBOSE VIEW VIRTUAL WHEN WHERE WINDOW WITH WITHIN WITHOUT WRITE`.split(/\s+/)
export const SQL_KEYWORDS = new Set(KEYWORDS)

const isWord = (c) => c !== undefined && /[A-Za-z0-9_$\u0080-\uffff]/.test(c)
const isStart = (c) => c !== undefined && /[A-Za-z_\u0080-\uffff]/.test(c)
const isDigit = (c) => c >= '0' && c <= '9'

// quoted is where a quoted run that starts at i ends.
function quoted(s, i, { backslash, double = true, line = false } = {}) {
  const q = s[i]
  let j = i + 1
  for (; j < s.length; j += 1) {
    if (s[j] === '\\' && backslash) { j += 1; continue }
    if (line && s[j] === '\n') return j
    if (s[j] !== q) continue
    if (double && s[j + 1] === q) { j += 1; continue }
    return j + 1
  }
  return s.length
}
const numberEnd = (s, i) => {
  const m = /^(?:0[xX][0-9a-fA-F]+|(?:\d[\d_]*)?(?:\.\d+)?(?:[eE][+-]?\d+)?)/.exec(s.slice(i, i + 80))
  return i + Math.max(1, m ? m[0].length : 1)
}
const lineEnd = (s, i) => { const j = s.indexOf('\n', i); return j < 0 ? s.length : j }

function sqlTokens(s, engine) {
  const pg = engine === 'postgres'
  const my = engine === 'mysql'
  const out = []
  const add = (t, from, to) => { out.push({ t, s: from, e: to }); return to }
  let i = 0
  while (i < s.length) {
    const c = s[i]
    const d = s[i + 1]
    if (/\s/.test(c)) { i += 1; continue }
    if (c === '-' && d === '-' && (!my || s[i + 2] === undefined || /\s/.test(s[i + 2]))) { i = add('com', i, lineEnd(s, i)); continue }
    if (c === '#' && !pg && (my || /\s/.test(d || ' '))) { i = add('com', i, lineEnd(s, i)); continue }
    if (c === '/' && d === '*') {
      let j = i + 2
      for (let depth = 1; j < s.length && depth; j += 1) {
        if (s[j] === '*' && s[j + 1] === '/') { depth -= 1; j += 1 } else if (pg && s[j] === '/' && s[j + 1] === '*') { depth += 1; j += 1 }
      }
      i = add('com', i, j); continue
    }
    if (c === "'") { i = add('str', i, quoted(s, i, { backslash: !pg })); continue }
    if (pg && (c === 'e' || c === 'E') && d === "'") { i = add('str', i, quoted(s, i + 1, { backslash: true })); continue }
    if (c === '"') { i = add(my ? 'str' : 'id', i, quoted(s, i, { backslash: !pg })); continue }
    if (c === '`' && !pg) { i = add('id', i, quoted(s, i, {})); continue }
    if (c === '$' && !my) {
      const m = /^\$[A-Za-z0-9_]*\$/.exec(s.slice(i, i + 70))
      if (m) {
        const j = s.indexOf(m[0], i + m[0].length)
        i = add('str', i, j < 0 ? s.length : j + m[0].length); continue
      }
    }
    if (c === '@' && !pg) {
      const m = /^@@?[A-Za-z0-9_$.]*/.exec(s.slice(i, i + 200))
      i = add('var', i, i + m[0].length); continue
    }
    if (c === ':') {
      // :name, and neither ::cast nor := nor the : of a slice, a label or {name:Type}.
      const p = s[i - 1]
      if (d === ':') { i = add('op', i, i + 2); continue }
      if (isStart(d) && p !== ':' && !isWord(p) && p !== '[' && p !== ']' && p !== '"' && p !== '`') {
        const m = /^[A-Za-z_][A-Za-z0-9_]*/.exec(s.slice(i + 1, i + 200))
        if (m) { i = add('param', i, i + 1 + m[0].length); continue }
      }
    }
    if (isDigit(c) || (c === '.' && isDigit(d) && !isWord(s[i - 1]))) { i = add('num', i, numberEnd(s, i)); continue }
    if (isStart(c) || c === '$') {
      let j = i + 1
      while (j < s.length && isWord(s[j])) j += 1
      const after = s[i - 1] === '.'
      i = add(!after && SQL_KEYWORDS.has(s.slice(i, j).toUpperCase()) ? 'kw' : 'word', i, j); continue
    }
    if ('(),;.[]{}'.includes(c)) { i = add('punct', i, i + 1); continue }
    let j = i + 1
    while (j < s.length && '=<>!|&+*/%^~?-#@'.includes(s[j]) && '=<>!|&-#@?~:'.includes(c)
      && !(s[j] === '-' && s[j + 1] === '-') && !(s[j] === '/' && s[j + 1] === '*') && !(s[j] === '-' && c !== '<' && c !== '-') && !(s[j] === '@' && c !== '<' && c !== '@') && !(s[j] === '#' && !pg)) j += 1
    i = add('op', i, j)
  }
  return out
}

const PARAM = /^:[A-Za-z_][A-Za-z0-9_]*/
const JS_WORDS = new Set(['true', 'false', 'null', 'undefined', 'new', 'use', 'show'])
function mongoTokens(s) {
  const out = []
  const add = (t, from, to) => { out.push({ t, s: from, e: to }); return to }
  let i = 0
  while (i < s.length) {
    const c = s[i]
    if (/\s/.test(c)) { i += 1; continue }
    if (c === '/' && s[i + 1] === '/') { i = add('com', i, lineEnd(s, i)); continue }
    if (c === '/' && s[i + 1] === '*') { const j = s.indexOf('*/', i + 2); i = add('com', i, j < 0 ? s.length : j + 2); continue }
    if (c === '"' || c === "'" || c === '`') { i = add('str', i, quoted(s, i, { backslash: true, double: false, line: c !== '`' })); continue }
    const last = out[out.length - 1]
    if (c === '/' && (!last || (last.t === 'punct' && '([{,'.includes(s[last.s])) || (last.t === 'op' && s[last.s] === ':'))) {
      const m = /^\/(?:\\.|\[(?:\\.|[^\]\n])*\]|[^/\n\\[])+\/[a-z]*/.exec(s.slice(i))
      if (m) { i = add('regex', i, i + m[0].length); continue }
    }
    if (c === ':' && isStart(s[i + 1])) {
      // :name where a value stands. After a word it is the colon of {a:b}.
      const before = out.findLast((k) => k.t !== 'com')
      const m = before && ':,[('.includes(s[before.s]) && before.e - before.s === 1 ? PARAM.exec(s.slice(i, i + 200)) : null
      if (m) { i = add('param', i, i + m[0].length); continue }
    }
    if (isDigit(c)) { i = add('num', i, numberEnd(s, i)); continue }
    if (isStart(c) || c === '$') {
      let j = i + 1
      while (j < s.length && isWord(s[j])) j += 1
      const w = s.slice(i, j)
      i = add(w[0] === '$' ? 'var' : JS_WORDS.has(w) && s[i - 1] !== '.' ? 'kw' : 'word', i, j); continue
    }
    i = add('()[]{},;.'.includes(c) ? 'punct' : 'op', i, i + 1)
  }
  return out
}

// Valkey: a command a line, its first word (or two, for CONFIG GET and the like) the command.
const CONTAINERS = new Set('ACL CLIENT CLUSTER COMMAND CONFIG DEBUG FUNCTION LATENCY MEMORY MODULE OBJECT PUBSUB SCRIPT SLOWLOG XGROUP XINFO COMMANDLOG'.split(' '))
function valkeyTokens(s) {
  const out = []
  const add = (t, from, to) => { out.push({ t, s: from, e: to }); return to }
  let i = 0
  let n = 0 // words read on this line
  let first = ''
  while (i < s.length) {
    const c = s[i]
    if (c === '\n') { n = 0; first = ''; i += 1; continue }
    if (/\s/.test(c)) { i += 1; continue }
    if (n === 0 && (c === '#' || s.startsWith('//', i))) { i = add('com', i, lineEnd(s, i)); continue }
    if (c === '"' || c === "'") { n += 1; i = add('str', i, quoted(s, i, { backslash: true, double: false })); continue }
    let j = i
    while (j < s.length && !/[\s"']/.test(s[j])) j += 1
    const w = s.slice(i, j)
    if (n === 0) first = w.toUpperCase()
    const whole = (i === 0 || /\s/.test(s[i - 1])) && (j === s.length || /\s/.test(s[j]))
    // :name is a parameter when it is a whole argument: user:1 and "x":a are not.
    add(n > 0 && whole && /^:[A-Za-z_][A-Za-z0-9_]*$/.test(w) ? 'param' : n === 0 || (n === 1 && CONTAINERS.has(first)) ? 'kw' : /^-?\d+(\.\d+)?$/.test(w) ? 'num' : 'word', i, j)
    n += 1
    i = j
  }
  return out
}

export function tokenize(text, engine) {
  if (engine === 'mongodb') return mongoTokens(text)
  if (engine === 'valkey') return valkeyTokens(text)
  return sqlTokens(text, engine)
}

// tokenAt is the token an offset is inside of or at the end of: the one being typed.
export function tokenAt(tokens, at) {
  let lo = 0
  let hi = tokens.length - 1
  while (lo <= hi) {
    const mid = (lo + hi) >> 1
    if (tokens[mid].e < at) lo = mid + 1
    else if (tokens[mid].s >= at) hi = mid - 1
    else return tokens[mid]
  }
  return null
}

// matchBracket finds the partner of the bracket beside the caret: [open, close] offsets, or null.
// One with no partner is [offset, -1].
const PAIRS = { '(': ')', '[': ']', '{': '}' }
const BACK = { ')': '(', ']': '[', '}': '{' }
export function matchBracket(text, tokens, caret) {
  const isB = (k) => k && k.t === 'punct' && (PAIRS[text[k.s]] || BACK[text[k.s]])
  let i = tokens.findIndex((k) => k.s === caret && isB(k))
  if (i < 0) i = tokens.findIndex((k) => k.e === caret && isB(k))
  if (i < 0) return null
  const c = text[tokens[i].s]
  const step = PAIRS[c] ? 1 : -1
  const other = PAIRS[c] || BACK[c]
  let depth = 0
  for (let j = i; j >= 0 && j < tokens.length; j += step) {
    if (tokens[j].t !== 'punct') continue
    const x = text[tokens[j].s]
    if (x === c) depth += 1
    else if (x === other) depth -= 1
    if (depth === 0) return step > 0 ? [tokens[i].s, tokens[j].s] : [tokens[j].s, tokens[i].s]
  }
  return [tokens[i].s, -1]
}

// mongoStatements finds the statements of shell text as the server reads them: one ends at a ; or
// at the end of a line that the next does not carry on with a dot or a bracket.
export function mongoStatements(text) {
  const toks = mongoTokens(text)
  const out = []
  let depth = 0
  let start = -1
  let end = 0
  const flush = () => { if (start >= 0) out.push({ start, end }); start = -1 }
  for (const k of toks) {
    if (k.t === 'com') continue
    const c = text[k.s]
    if (depth === 0 && k.t === 'punct' && c === ';') { flush(); continue }
    if (depth === 0 && start >= 0 && text.slice(end, k.s).includes('\n') && !(k.t === 'punct' && '.(['.includes(c))) flush()
    if (start < 0) start = k.s
    if (k.t === 'punct') {
      if (PAIRS[c]) depth += 1
      else if (BACK[c]) depth = Math.max(0, depth - 1)
    }
    end = k.e
  }
  if (depth > 0) end = text.length // still being typed
  flush()
  return out
}

// valkeyStatements: one command a line, a quote carrying it over the end of the line.
export function valkeyStatements(text) {
  const out = []
  let cur = null
  for (const k of valkeyTokens(text)) {
    if (k.t === 'com') continue
    if (cur && !text.slice(cur.end, k.s).includes('\n')) cur.end = k.e
    else { cur = { start: k.s, end: k.e }; out.push(cur) }
  }
  return out
}
