// Go source for the debugger's source pane: the colours, and what is under the pointer.
//
// It reads the whole file once into tokens with their
// places, then says what each identifier is: a type, a function, the receiver, a constant, a
// package. It is not a type checker. It knows Go's scoping rules well enough to tell a variable
// from the package of the same name, and takes the rest from the outline of the file.
//
//   goFile(src, outline) → { lines, tokens, exprAt(line, col) }
//   lines[i]             → [[class, text, col], …]; joined, the texts are the line itself
//   exprAt(line, col)    → the identifier at a place, with the whole expression that names it
//
// A line counts from 1. A col counts from 0, in characters (a tab is one).

const KEYWORDS = new Set(['break', 'case', 'chan', 'const', 'continue', 'default', 'defer', 'else', 'fallthrough', 'for', 'func', 'go',
  'goto', 'if', 'import', 'interface', 'map', 'package', 'range', 'return', 'select', 'struct', 'switch', 'type', 'var'])
const TYPES = new Set(['any', 'bool', 'byte', 'comparable', 'complex64', 'complex128', 'error', 'float32', 'float64', 'int', 'int8', 'int16',
  'int32', 'int64', 'rune', 'string', 'uint', 'uint8', 'uint16', 'uint32', 'uint64', 'uintptr'])
const LITERALS = new Set(['nil', 'true', 'false', 'iota'])
const BUILTINS = new Set(['append', 'cap', 'clear', 'close', 'complex', 'copy', 'delete', 'imag', 'len', 'make', 'max', 'min', 'new',
  'panic', 'print', 'println', 'real', 'recover'])

// The classes, for both themes. What a mix says: the hue for telling apart, the text colour for contrast.
export const GO_CLS = {
  c: 'text-muted italic',
  s: 'text-status-ok',
  k: 'text-primary',
  l: 'text-[color-mix(in_srgb,var(--node-5)_60%,var(--fg))]',
  n: 'text-[color-mix(in_srgb,var(--node-5)_60%,var(--fg))]',
  o: 'text-[color-mix(in_srgb,var(--node-5)_60%,var(--fg))]',
  t: 'text-info',
  f: 'font-semibold text-fg',
  r: 'italic text-[color-mix(in_srgb,var(--node-3)_60%,var(--fg))]',
  q: 'text-[color-mix(in_srgb,var(--node-1)_60%,var(--fg))]',
  '': '',
}

const isStart = (c) => c !== undefined && /[A-Za-z_\u0080-\uffff]/.test(c)
const isWord = (c) => c !== undefined && /[A-Za-z0-9_\u0080-\uffff]/.test(c)
const isDigit = (c) => c >= '0' && c <= '9'
const NUMBER = /(?:0[xXbBoO][0-9a-fA-F_]+|(?:\d[\d_]*)?\.?\d[\d_]*\.?(?:[eE][+-]?\d+)?)i?/y
const OPS = ['<<=', '>>=', '&^=', '...', ':=', '&&', '||', '<-', '++', '--', '==', '!=', '<=', '>=', '+=', '-=', '*=', '/=', '%=', '&=', '|=', '^=', '<<', '>>', '&^']

// goTokens is the text cut into {k, s, e}: id, kw, str, num, com, or op. Blanks are the gaps.
export function goTokens(src) {
  const s = String(src ?? '')
  const out = []
  const add = (k, a, b) => { out.push({ k, s: a, e: b, v: s.slice(a, b) }); return b }
  let i = 0
  while (i < s.length) {
    const c = s[i]
    if (c === ' ' || c === '\t' || c === '\n' || c === '\r') { i += 1; continue }
    if (c === '/' && s[i + 1] === '/') { const j = s.indexOf('\n', i); i = add('com', i, j < 0 ? s.length : j); continue }
    if (c === '/' && s[i + 1] === '*') { const j = s.indexOf('*/', i + 2); i = add('com', i, j < 0 ? s.length : j + 2); continue }
    if (c === '`') { const j = s.indexOf('`', i + 1); i = add('str', i, j < 0 ? s.length : j + 1); continue }
    if (c === '"' || c === "'") {
      let j = i + 1
      while (j < s.length && s[j] !== c && s[j] !== '\n') j += s[j] === '\\' ? 2 : 1
      i = add('str', i, Math.min(s.length, s[j] === c ? j + 1 : j))
      continue
    }
    if (isStart(c)) {
      let j = i + 1
      while (isWord(s[j])) j += 1
      i = add(KEYWORDS.has(s.slice(i, j)) ? 'kw' : 'id', i, j)
      continue
    }
    if (isDigit(c) || (c === '.' && isDigit(s[i + 1] || ''))) {
      NUMBER.lastIndex = i
      const m = NUMBER.exec(s)
      i = add('num', i, i + Math.max(1, m ? m[0].length : 1))
      continue
    }
    const op = OPS.find((o) => s.startsWith(o, i))
    i = add('op', i, i + (op ? op.length : 1))
  }
  return out
}

// importName is what a file calls an import that has no alias.
export function importName(path) {
  const parts = String(path || '').split('/')
  let last = parts.pop() || ''
  if (/^v\d+$/.test(last) && parts.length) last = parts.pop()
  return last.replace(/\.v\d+$/, '').replace(/^go-/, '').replace(/[-.]go$/, '').replace(/-/g, '')
}

const OPEN = { '(': ')', '[': ']', '{': '}' }
const CLOSE = new Set([')', ']', '}'])
const isCapital = (v) => v[0] !== v[0].toLowerCase()
const names = (list) => (Array.isArray(list) ? list : []).map((x) => (typeof x === 'string' ? x : x?.name)).filter(Boolean)

// read walks the tokens once or twice and gives each identifier its class in t.c.
function read(src, outline) {
  const all = goTokens(src)
  const T = all.filter((t) => t.k !== 'com')
  const n = T.length
  const v = (i) => T[i]?.v
  const match = new Int32Array(n).fill(-1)
  const parent = new Int32Array(n).fill(-1)
  const stack = []
  for (let i = 0; i < n; i++) {
    T[i].i = i
    if (T[i].k !== 'op') { parent[i] = stack.length ? stack[stack.length - 1] : -1; continue }
    if (CLOSE.has(v(i))) {
      const o = stack.pop()
      if (o !== undefined) { match[o] = i; match[i] = o }
    }
    parent[i] = stack.length ? stack[stack.length - 1] : -1
    if (OPEN[v(i)]) stack.push(i)
  }
  const endOf = (i) => (i >= 0 && match[i] >= 0 ? match[i] : n)
  const newline = (i) => i > 0 && T[i] && src.slice(T[i - 1].e, T[i].s).includes('\n')

  const imports = new Map(Object.entries(outline?.imports && !Array.isArray(outline.imports) ? outline.imports : {}))
  const types = new Set(names(outline?.types))
  const consts = new Set(names(outline?.consts))
  const funcs = new Set((outline?.funcs || []).filter((f) => !f.recv).map((f) => f.name))
  const inType = new Uint8Array(n)      // a place where only a type can stand
  const field = new Uint8Array(n)       // the name of a field, or a method in an interface
  const header = new Set()              // the "{" that opens a block, not a literal
  const struct = new Set()              // the "{" of a struct or an interface
  const scopes = new Map()              // name → [{from, to, at, recv}]
  const declare = (i, from, to, extra) => {
    const name = v(i)
    if (T[i]?.k !== 'id' || name === '_') return
    if (!scopes.has(name)) scopes.set(name, [])
    scopes.get(name).push({ from, to, at: i, ...extra })
  }
  const mark = (a, b) => { for (let i = a; i < b; i++) inType[i] = 1 }

  // typeEnd is where a type that starts at i ends (the first token after it).
  const typeEnd = (i) => {
    for (; i < n;) {
      const x = v(i)
      if (x === '*' || x === '<-' || x === 'chan' || x === '...') { i += 1; continue }
      if (x === '[') { i = endOf(i) + 1; continue }
      if (x === 'map') { i = endOf(i + 1) + 1; continue }
      if (x === 'struct' || x === 'interface') return endOf(i + 1) + 1
      if (x === 'func') return signature(i + 1, null)
      if (x === '(') return endOf(i) + 1
      if (T[i].k === 'id') {
        i += 1
        if (v(i) === '.' && T[i + 1]?.k === 'id') i += 2
        if (v(i) === '[' && !newline(i)) i = endOf(i) + 1
      }
      return i
    }
    return n
  }
  // params reads one list in brackets; found gets the index of every name in it.
  const params = (open, found) => {
    const close = endOf(open)
    const items = []
    let from = open + 1
    for (let i = open + 1; i < close; i++) {
      if (OPEN[v(i)]) { i = endOf(i); continue }
      if (v(i) === ',') { items.push([from, i]); from = i + 1 }
    }
    if (from < close) items.push([from, close])
    const named = items.some(([a, b]) => T[a]?.k === 'id' && b > a + 1 && v(a + 1) !== '.' && !(v(a + 1) === '[' && endOf(a + 1) === b - 1 && b > a + 2 && v(open) !== '['))
    for (const [a, b] of items) {
      if (named) { if (v(open) === '[') T[a].generic = true; found?.push(a); mark(a + 1, b) } else mark(a, b)
    }
    return close + 1
  }
  // signature reads the parameters and results that start at i, and returns where they end.
  const signature = (i, found) => {
    if (v(i) === '[') i = params(i, found)
    if (v(i) !== '(') return i
    i = params(i, found)
    if (newline(i) || i >= n) return i
    if (v(i) === '(') return params(i, found)
    if (T[i].k === 'id' || ['*', '[', 'map', 'chan', 'func', 'struct', 'interface', '<-'].includes(v(i))) {
      const e = typeEnd(i)
      mark(i, e)
      return e
    }
    return i
  }

  // ---- blocks and declarations
  for (let i = 0; i < n; i++) {
    const t = T[i]
    if (t.k === 'kw') {
      if (t.v === 'import') {
        const one = v(i + 1) !== '('
        const end = one ? i + 4 : endOf(i + 1)
        for (let j = one ? i + 1 : i + 2; j < Math.min(end, n); j++) {
          if (one && newline(j)) break
          if (T[j].k !== 'str') continue
          const path = T[j].v.slice(1, -1)
          const prev = T[j - 1]
          const alias = prev?.k === 'id' && !newline(j) ? prev.v : v(j - 1) === '.' ? '.' : ''
          if (alias) { T[j - 1].c = 'q'; imports.set(alias, path) } else if (![...imports.values()].includes(path)) imports.set(importName(path), path)
        }
        i = Math.max(i, one ? i : end)
        continue
      }
      if (t.v === 'package' && T[i + 1]) { T[i + 1].c = 'q'; continue }
      if (t.v === 'func') {
        const found = []
        let j = i + 1
        let recv = -1
        const top = parent[i] === -1
        if (top && v(j) === '(') { const r = []; j = params(j, r); if (r.length) recv = r[0] }
        if (top && T[j]?.k === 'id') { T[j].c = 'f'; T[j].decl = 'func'; j += 1 }
        const e = signature(j, found)
        if (v(e) === '{') {
          header.add(e)
          const to = endOf(e)
          if (recv >= 0) declare(recv, i, to, { recv: true })
          for (const p of found) declare(p, i, to, T[p].generic ? { type: true } : undefined)
        }
        for (const p of found) T[p].param = true
        continue
      }
      if (t.v === 'struct' || t.v === 'interface') {
        if (v(i + 1) !== '{') continue
        struct.add(i + 1)
        const end = endOf(i + 1)
        for (let j = i + 2; j < end; j++) {
          if (!newline(j) && v(j - 1) !== '{' && v(j - 1) !== ';') continue
          // One line: names and a type, a method, or an embedded type.
          let last = j
          while (last + 1 < end && !newline(last + 1)) last = OPEN[v(last)] ? Math.min(end - 1, endOf(last)) : last + 1
          if (T[j].k === 'id' && v(j + 1) === '(') { field[j] = 1; T[j].c = 'f'; signature(j + 1, null) } else {
            let k = j
            if (T[j].k === 'id' && last > j && v(j + 1) !== '.' && T[j + 1].k !== 'str') {
              field[k] = 1; k += 1
              while (v(k) === ',' && T[k + 1]?.k === 'id') { field[k + 1] = 1; k += 2 }
            }
            for (let x = k; x <= last; x++) if (T[x].k === 'id') inType[x] = 1
          }
          // A struct in this struct is read by its own turn of the outer loop.
          j = last
        }
        continue
      }
      if (['if', 'for', 'switch', 'select'].includes(t.v)) {
        let b = i + 1
        while (b < n && v(b) !== '{') b = v(b) === 'func' ? (() => { const e = signature(b + 1, null); return v(e) === '{' ? endOf(e) + 1 : e })()
          : (v(b) === 'struct' || v(b) === 'interface') && v(b + 1) === '{' ? endOf(b + 1) + 1 : v(b) === '(' || v(b) === '[' ? endOf(b) + 1 : b + 1
        if (b >= n) continue
        header.add(b)
        let end = endOf(b)
        // The names of an if live through its else branches.
        while (v(end + 1) === 'else') {
          let q = end + 2
          while (q < n && v(q) !== '{') q = v(q) === '(' || v(q) === '[' ? endOf(q) + 1 : q + 1
          if (q >= n) break
          header.add(q)
          end = endOf(q)
        }
        t.header = [b, end]
        continue
      }
      if (t.v === 'else' && v(i + 1) === '{') header.add(i + 1)
      if (t.v === 'type' || t.v === 'const' || t.v === 'var') {
        const group = v(i + 1) === '('
        const end = group ? endOf(i + 1) : n
        const to = parent[i] < 0 ? -1 : endOf(parent[i])
        for (let j = group ? i + 2 : i + 1; j < end; j++) {
          if (group && j > i + 2 && !newline(j) && v(j - 1) !== ';') { if (OPEN[v(j)]) j = Math.min(end, endOf(j)); continue }
          if (T[j].k !== 'id') { if (group) continue; break }
          const ids = [j]
          let k = j + 1
          while (v(k) === ',' && T[k + 1]?.k === 'id') { ids.push(k + 1); k += 2 }
          for (const d of ids) {
            T[d].decl = t.v
            if (t.v === 'type') { T[d].c = 't'; if (to < 0) types.add(v(d)); else declare(d, d, to, { type: true }) }
            else if (t.v === 'const') { T[d].c = 'o'; if (to < 0) consts.add(v(d)); else declare(d, d, to, { konst: true }) }
            else if (to >= 0) declare(d, d, to)
          }
          if (t.v === 'type') {
            if (v(k) === '[' && T[k + 1]?.k === 'id' && endOf(k) > k + 2) k = params(k, null)
            if (v(k) === '=') k += 1
            const e = typeEnd(k)
            if (T[k]?.k === 'id' || v(k) === '*' || v(k) === '[' || v(k) === 'map') mark(k, e)
          } else if (v(k) !== '=' && k < n && !newline(k)) mark(k, typeEnd(k))
          if (!group) break
          j = k - 1
        }
      }
      if (t.v === 'map') mark(i + 1, typeEnd(i))
      continue
    }
    if (t.v === ':=') {
      // The names on the left, and how long they live: the block they are in, or the block that
      // the statement they belong to opens.
      const ids = []
      let j = i - 1
      while (T[j]?.k === 'id') { ids.push(j); if (v(j - 1) !== ',') break; j -= 2 }
      const first = ids[ids.length - 1]
      let to = parent[i] < 0 ? n : endOf(parent[i])
      for (let h = first - 1; h > parent[i] && h >= 0; h--) {
        if (T[h].header) { if (T[h].header[0] > i) to = T[h].header[1]; break }
        if (v(h) === '}' && match[h] >= 0) { h = match[h]; continue }
        if (newline(h + 1) && v(h) !== ',' && v(h) !== '(') break
      }
      for (const d of ids) { T[d].decl = 'var'; declare(d, d, to) }
      continue
    }
    if (t.v === '[' && T[i + 1] && (v(i + 1) === ']' || (T[i + 1].k === 'num' && match[i] === i + 2)) && (T[i + 2]?.k === 'id' || T[i + 3]?.k === 'id' || ['*', 'map', '['].includes(v(endOf(i) + 1)))) {
      const before = T[i - 1]
      if (before && (before.k === 'id' || CLOSE.has(before.v)) && !newline(i) && before.v !== ')') continue
      mark(endOf(i) + 1, typeEnd(endOf(i) + 1))
    }
    // new(T), make(T, …)
    if (t.k === 'id' && (t.v === 'new' || t.v === 'make') && v(i + 1) === '(' && v(i - 1) !== '.') mark(i + 2, typeEnd(i + 2))
    // x.(T)
    if (t.v === '.' && v(i + 1) === '(' && v(i + 2) !== 'type') mark(i + 2, endOf(i + 1))
  }

  const local = (i) => {
    let best = null
    for (const d of scopes.get(v(i)) || []) if (d.from <= i && i <= d.to && (!best || d.at > best.at)) best = d
    return best
  }

  // isKey: "Name:" in a literal of a struct, where the name is a field and not a value.
  const isKey = (i) => {
    if (v(i + 1) !== ':' || (v(i - 1) !== '{' && v(i - 1) !== ',')) return false
    const o = parent[i]
    if (o < 0 || v(o) !== '{' || header.has(o)) return false
    let j = o - 1
    while (j >= 0) {
      if (v(j) === ']') { j = match[j] - 1; if (v(j) === 'map') return false; continue }
      if (T[j].k === 'id' || v(j) === '.' || v(j) === '*') { if (newline(j)) break; j -= 1; continue }
      break
    }
    if (v(j) === 'map') return false
    return isCapital(v(i)) || !local(i)
  }

  // ---- what each identifier is
  for (let i = 0; i < n; i++) {
    const t = T[i]
    if (t.k !== 'id') continue
    const next = v(i + 1)
    const prev = v(i - 1)
    if (field[i]) { t.kind = 'field'; t.c = t.c || ''; continue }
    if (prev === '.' && !(T[i - 2]?.k !== 'id' && ![')', ']', '}'].includes(v(i - 2)))) {
      const q = T[i - 2]
      t.of = q
      if (q?.kind === 'package') {
        t.kind = 'member'
        const literal = next === '{' && !header.has(i + 1)
        if (inType[i] || literal) t.c = 't'
        else if (next === '(' || (next === '[' && v(endOf(i + 1) + 1) === '(')) t.c = 'f'
        else t.c = isCapital(t.v) ? 'o' : ''
      } else { t.kind = next === '(' ? 'method' : 'field'; t.c = next === '(' ? 'f' : '' }
      continue
    }
    if (t.c === 'q') { t.kind = 'package'; continue }
    if (isKey(i)) { t.kind = 'key'; t.c = ''; continue }
    const d = local(i)
    // Where only a type can stand, a variable of that name is not meant: "labels labels.Set".
    if (d && (!inType[i] || d.type)) {
      t.local = d
      t.kind = d.recv ? 'receiver' : d.type ? 'type' : d.konst ? 'const' : 'local'
      t.c = d.recv ? 'r' : d.type ? 't' : d.konst ? 'o' : next === '(' ? 'f' : ''
      continue
    }
    if (t.decl === 'func') { t.kind = 'func'; continue }
    if (imports.has(t.v) && next === '.') { t.kind = 'package'; t.c = 'q'; t.path = imports.get(t.v); continue }
    if (t.param) { t.kind = 'param'; t.c = ''; continue }
    if (LITERALS.has(t.v)) { t.kind = 'literal'; t.c = 'l'; continue }
    if (TYPES.has(t.v)) { t.kind = 'type'; t.c = 't'; continue }
    if (consts.has(t.v)) { t.kind = 'const'; t.c = 'o'; continue }
    if (inType[i] || types.has(t.v) || (next === '{' && !header.has(i + 1) && isCapital(t.v))) { t.kind = 'type'; t.c = 't'; continue }
    if (next === '(' || (funcs.has(t.v) && t.v !== '_') || BUILTINS.has(t.v)) { t.kind = BUILTINS.has(t.v) ? 'builtin' : 'func'; t.c = 'f'; continue }
    if (next === ':' && (newline(i) || prev === '{') && v(i + 1) === ':') { t.kind = 'label'; t.c = ''; continue }
    t.kind = 'var'
    t.c = t.c || ''
  }
  return { all, T, match }
}

const CLASS_OF = { com: 'c', str: 's', num: 'n', kw: 'k' }

export function goFile(source, outline) {
  const src = String(source ?? '')
  const { all, T, match } = read(src, outline)
  const starts = [0]
  for (let i = src.indexOf('\n'); i >= 0; i = src.indexOf('\n', i + 1)) starts.push(i + 1)

  // ---- the lines
  const lines = starts.map(() => [])
  let row = 0
  const put = (cls, from, to) => {
    while (from < to) {
      while (row + 1 < starts.length && starts[row + 1] <= from) row += 1
      const end = row + 1 < starts.length ? starts[row + 1] - 1 : src.length
      const stop = Math.min(to, end)
      if (stop > from) {
        const line = lines[row]
        const last = line[line.length - 1]
        if (last && !cls && !last[0]) last[1] += src.slice(from, stop)
        else line.push([cls, src.slice(from, stop), from - starts[row]])
      }
      from = stop === end ? stop + 1 : stop
    }
  }
  let at = 0
  for (const t of all) {
    if (t.s > at) put('', at, t.s)
    put(CLASS_OF[t.k] ?? (t.c || ''), t.s, t.e)
    at = t.e
  }
  if (at < src.length) put('', at, src.length)

  const place = (offset) => {
    let lo = 0
    let hi = starts.length - 1
    while (lo < hi) { const mid = (lo + hi + 1) >> 1; if (starts[mid] <= offset) lo = mid; else hi = mid - 1 }
    return { line: lo + 1, col: offset - starts[lo] }
  }

  // chain walks left from an identifier over ".x", "[i]" and "(…)" to where its expression starts.
  const chain = (i) => {
    let j = i
    let calls = false
    while (T[j - 1]?.v === '.') {
      let k = j - 2
      let ok = false
      while (k >= 0) {
        const x = T[k]
        if (x.k === 'op' && (x.v === ']' || x.v === ')') && match[k] >= 0) {
          if (x.v === ')') calls = calls || T[match[k] - 1]?.k === 'id' || CLOSE.has(T[match[k] - 1]?.v) || T[match[k] - 1]?.v === '.'
          const o = match[k]
          // "(a.b).c": the bracket itself is where it starts.
          const before = T[o - 1]
          if (x.v === ')' && !(before && (before.k === 'id' || before.v === ')' || before.v === ']' || before.v === '.' || before.v === '}'))) { j = o; ok = false; k = -2; break }
          if (x.v === ')' && before.v === '.') { j = o - 1; ok = true; k = -3; break } // x.(T).y
          k = o - 1
          continue
        }
        if (x.k === 'id') { j = k; ok = true }
        break
      }
      if (!ok) break
      if (k === -3) { // step over the "." of the assertion and go on from what is before it
        const b = T[j - 1]
        if (b?.k === 'id') j -= 1
        else break
      }
    }
    return { from: j, calls }
  }

  // exprAt says what the identifier at a place is:
  //   name    the identifier                   kind   package member field method key receiver local param const type func builtin var label literal
  //   expr    what names it, "cr.Spec.PXC"     value  true when a debugger can evaluate expr without running code
  //   col,end its columns on the line          decl   where a name of this function was declared: {line, col}
  //   path    the import path of its package   call   true when it is called here
  //   byteCol its first column as a compiler counts it: from 1, in bytes
  const exprAt = (line, col) => {
    if (!(line >= 1 && line <= starts.length) || col < 0) return null
    const off = starts[line - 1] + col
    if (line < starts.length && off >= starts[line]) return null
    let lo = 0
    let hi = T.length - 1
    while (lo < hi) { const mid = (lo + hi + 1) >> 1; if (T[mid].s <= off) lo = mid; else hi = mid - 1 }
    const t = T[lo]
    if (!t || t.k !== 'id' || off < t.s || off >= t.e) return null
    const { from, calls } = chain(lo)
    // An expression over several lines is one line again; what is in a string stays as it is.
    let expr = ''
    for (let i = from; i <= lo; i++) {
      const gap = i > from && T[i].s > T[i - 1].e
      expr += (gap && !['.'].includes(T[i].v) && T[i - 1].v !== '.' ? ' ' : '') + T[i].v
    }
    const root = T[from]
    const call = T[lo + 1]?.v === '('
    const start = place(t.s)
    const lineText = src.slice(starts[line - 1], t.s)
    const kind = t.kind || 'var'
    const path = kind === 'package' ? t.path : t.of?.kind === 'package' ? t.of.path : undefined
    const value = !calls && !call && !['package', 'key', 'type', 'func', 'method', 'builtin', 'label', 'literal'].includes(kind) && t.c !== 't' && t.c !== 'f'
      && !t.decl?.startsWith?.('type') && !(kind === 'field' && !t.of) && !(kind === 'param')
    const d = t.local?.at
    return {
      name: t.v, expr: kind === 'key' ? t.v : expr, kind, value, call,
      line: start.line, col: start.col, end: start.col + (t.e - t.s),
      byteCol: new TextEncoder().encode(lineText).length + 1,
      ...(path ? { path } : {}),
      ...(root.v !== t.v || from !== lo ? { root: root.v } : {}),
      ...(d !== undefined ? { decl: { line: place(T[d].s).line, col: place(T[d].s).col } } : {}),
      ...(t.decl ? { declares: t.decl } : {}),
    }
  }
  return { lines, tokens: all, exprAt }
}

// exprAt of the file read last, for a caller that has only its text.
let last = { src: null, outline: null, file: null }
export function exprAt(source, line, col, outline = null) {
  if (last.src !== source || last.outline !== outline) last = { src: source, outline, file: goFile(source, outline) }
  return last.file.exprAt(line, col)
}

// shortFrameName trims a Go symbol to what fits in a stack list: the package and the
// function, without the module path nobody reads twice.
//
// The bracket is the part that has to go first. A generic frame comes back as
// `controller.(*Controller[go.shape.struct { k8s.io/apimachinery/pkg/types.NamespacedName }]).Reconcile`
// — the type argument contains slashes of its own, so trimming at the last slash before
// removing it leaves `types.NamespacedName }]).Reconcile`, which names nothing.
export function shortFrameName(name) {
  let s = String(name || '')
  // Drop [...] type arguments, innermost first, so nested ones go too.
  for (let guard = 0; guard < 8 && s.includes('['); guard++) {
    const next = s.replace(/\[[^[\]]*\]/g, '')
    if (next === s) break
    s = next
  }
  const slash = s.lastIndexOf('/')
  return slash === -1 ? s : s.slice(slash + 1)
}
