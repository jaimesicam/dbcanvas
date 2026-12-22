// Where one statement ends and the next begins: the server's rules (app/dexsplit.go, which says
// what they are), so that a run mark, the statement at the cursor and the server mean the same
// text. Both run app/testdata/dexsplit.json: change one, change the other.

const TAG = /\$(?:[A-Za-z_\u0080-\uffff][\w\u0080-\uffff]*)?\$/y
const ENDS = { mysql: /\\[Gg]/y, postgres: /\\(?:gx|g|x)(?=\s|;|$)/y, '': /\\(?:gx|x|[Gg])(?=\s|;|$)/y }
const DELIMITER = /DELIMITER[ \t]+(\S+)/iy
const WORD = /[\w$\u0080-\uffff]/
const isWord = (c) => c !== undefined && WORD.test(c)
const at = (re, s, i) => { re.lastIndex = i; return re.exec(s) }

function quotedEnd(s, i, escapes) {
  const q = s[i]
  for (let j = i + 1; j < s.length; j += 1) {
    if (escapes && s[j] === '\\') j += 1
    else if (s[j] === q) { if (s[j + 1] === q) j += 1; else return j + 1 }
  }
  return s.length
}

function commentEnd(s, i, nested) {
  for (let depth = 0; i < s.length;) {
    if (s.startsWith('/*', i) && (nested || !depth)) { depth += 1; i += 2 } else if (s.startsWith('*/', i)) {
      i += 2
      depth -= 1
      if (!depth) return i
    } else i += 1
  }
  return s.length
}

// A PostgreSQL statement that may hold semicolons of its own: CREATE FUNCTION … BEGIN ATOMIC … END,
// and the bracketed actions of CREATE RULE.
function routine(on) {
  const words = []
  let parens = 0
  let depth = 0
  const creates = (what) => words[0] === 'CREATE' && (words[1] === what || (words[1] === 'OR' && words[2] === 'REPLACE' && words[3] === what))
  return {
    word(w) {
      if (!on) return
      const u = w.toUpperCase()
      if (words.length < 4) words.push(u)
      if (parens || !(creates('FUNCTION') || creates('PROCEDURE'))) return
      if (u === 'BEGIN' || (u === 'CASE' && depth)) depth += 1
      else if (u === 'END' && depth) depth -= 1
    },
    bracket(c) { if (c === '(') parens += 1; else if (c === ')' && parens) parens -= 1 },
    inside: () => on && (depth > 0 || (parens > 0 && creates('RULE'))),
  }
}

// splitStatements is [{start, end, code, stop, delim, own}]. start to end is the fragment, up to its
// delimiter, or with its own terminator (\G, \gx) on it; code is its first character that is not a
// comment, stop where its text ends without the terminator, own that terminator, and delim the
// delimiter in force. onOwn(offset, terminator) also hears of a terminator with nothing before it.
export function splitStatements(sql, engine = '', onOwn = null) {
  const s = sql || ''
  const out = []
  const my = engine === 'mysql' || !engine
  const pg = engine === 'postgres'
  const ends = ENDS[engine] || ENDS['']
  let [start, code, delim, body] = [0, -1, ';', routine(pg)]
  const flush = (end, next, own = '') => {
    if (code >= 0 && s.slice(start, end).trim()) out.push({ start, end: end + own.length, code, stop: end, delim, own })
    start = next
    code = -1
    body = routine(pg)
  }
  const see = (i) => { if (code < 0) code = i }
  const lineEnd = (i) => { const j = s.indexOf('\n', i); return j < 0 ? s.length : j }
  const freshLine = (i) => { const l = i ? s.lastIndexOf('\n', i - 1) + 1 : 0; return start <= l && !s.slice(l, i).trim() }
  for (let i = 0; i < s.length;) {
    const c = s[i]
    if (my && (c === 'd' || c === 'D') && at(DELIMITER, s, i) && freshLine(i)) {
      const next = Math.min(s.length, lineEnd(i) + 1)
      const to = at(DELIMITER, s, i)[1]
      flush(i, next)
      delim = to
      i = next
    } else if (s.startsWith(delim, i) && !(delim === ';' && body.inside())) {
      flush(i, i + delim.length)
      i += delim.length
    } else if (c === "'" || c === '"' || (c === '`' && !pg)) {
      see(i)
      // PostgreSQL reads a backslash as itself, but for the E'' form.
      i = quotedEnd(s, i, c !== '`' && (!pg || (c === "'" && /[eE]/.test(s[i - 1] || '') && !isWord(s[i - 2]))))
    } else if (c === '$' && engine !== 'mysql' && !isWord(s[i - 1]) && at(TAG, s, i)) {
      see(i)
      const tag = at(TAG, s, i)[0]
      const j = s.indexOf(tag, i + tag.length)
      if (j >= 0) i = j + tag.length
      else i = engine ? s.length : i + tag.length
    } else if (c === '-' && s[i + 1] === '-' && (engine !== 'mysql' || i + 2 === s.length || s[i + 2] <= ' ')) i = lineEnd(i)
    else if (c === '#' && !pg && (engine === 'mysql' || /[ \t]/.test(s[i + 1] || ''))) i = lineEnd(i)
    else if (c === '/' && s[i + 1] === '*') {
      if (my && (s[i + 2] === '!' || s.startsWith('M!', i + 2))) see(i) // MySQL runs what is in this one
      i = commentEnd(s, i, pg)
    } else if (c === '\\' && at(ends, s, i)) {
      const own = at(ends, s, i)[0]
      if (onOwn) onOwn(i, own)
      flush(i, i + own.length, own)
      i += own.length
    } else if (isWord(c)) {
      see(i)
      let j = i + 1
      while (j < s.length && isWord(s[j]) && !(delim !== ';' && s.startsWith(delim, j))) j += 1
      body.word(s.slice(i, j))
      i = j
    } else {
      if (c > ' ') see(i)
      body.bracket(c)
      i += 1
    }
  }
  flush(s.length, s.length)
  return out
}

// statementRange is the statement an offset is in, or the one before it when it is in none:
// {start, end, code, delim}, without the blanks around it.
export function statementRange(sql, caret, engine) {
  const s = sql || ''
  const all = splitStatements(s, engine)
  const b = all.find((x) => caret >= x.start && caret <= x.end) || all.filter((x) => x.start <= caret).pop() || all[0]
  if (!b) return null
  const raw = s.slice(b.start, b.end)
  return { ...b, start: b.start + raw.length - raw.trimStart().length, end: b.start + raw.trimEnd().length }
}

export function statementAt(sql, caret, engine) {
  const b = statementRange(sql, caret, engine)
  return b ? sql.slice(b.start, b.end) : ''
}

// delimiterAfter is the delimiter in force at the end of a text that has DELIMITER lines, and '' for
// one that has none.
export function delimiterAfter(sql, engine) {
  if (engine !== 'mysql' || !/^[ \t]*DELIMITER[ \t]/im.test(sql)) return ''
  return splitStatements(`${sql}\n;x`, engine).pop().delim // that of a statement put there
}

// pieceOf is a part of a script as text that means the same on its own: one that was written under
// a DELIMITER line takes that line with it. at is where the text starts in the script, so that an
// error's position still lands on the right character (it can be before 0).
export function pieceOf(sql, start, end, engine) {
  const s = sql || ''
  const text = s.slice(start, end)
  const from = start + text.length - text.trimStart().length
  if (!text.trim()) return { sql: '', at: from }
  const delim = delimiterAfter(s.slice(0, from), engine) || ';'
  const head = delim === ';' ? '' : `DELIMITER ${delim}\n`
  return { sql: head + text.trim(), at: from - head.length }
}
