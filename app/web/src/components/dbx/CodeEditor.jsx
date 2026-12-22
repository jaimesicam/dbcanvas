// CodeEditor: the Explorer's text editor. It is a real textarea with a coloured copy of its text
// drawn exactly under it, so undo, selection, input methods, spell checkers and screen readers are
// the browser's own; the textarea's letters are transparent and its caret is not. Edits the editor
// makes itself go through the browser's insertText, which keeps them in the same undo list.
// There is one caret: a textarea has no more.
//
//   value, onChange(text), onKeyDown(e), placeholder, ariaLabel, language, conn, database, schema
//   api (a ref): {selection(): {start, end, text}, focus(), insert(text), replace(text)}
//   mark: {offset, message, line} | null   where an error points; line: only the line is known
//   onRunStatement(text, offset)   shows a run mark beside each statement
//   onOpenName({name, database, schema, kind})   a name's card can open it
//   onCaret(offset)
import { useCallback, useEffect, useId, useImperativeHandle, useMemo, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { splitStatements } from '../../lib/dbxApi.js'
import { matchBracket, mongoStatements, tokenize, valkeyStatements } from '../../lib/dbxTokens.js'
import { complete, completionContext, describeAt } from '../../lib/dbxComplete.js'
import { nameSource } from './editor/source.js'
import { CompletionList, NameCard } from './editor/Popups.jsx'
import { FindBar } from './editor/FindBar.jsx'
import { columnOf, findAll, indent, indexAt, lineOf, lineStarts, newline, outdent, replaceAll, toggleComment } from './editor/edits.js'

const LINE = 20
const PAD = 8
const FONT = 'font-mono text-[13px] leading-[20px] [tab-size:2] [font-variant-ligatures:none]'
// Past this a text is shown without colour, so that typing in it stays quick.
const COLOUR_MAX = 300000

const TONE = {
  kw: 'text-primary', str: 'text-success', num: 'text-accent', com: 'text-muted italic', var: 'text-info', param: 'text-warning',
  regex: 'text-warning', op: 'text-muted', punct: 'text-muted', fn: 'text-info',
}
const COMMENT = { mongodb: '//', valkey: '#' }

export const statementsOf = (text, language) => {
  if (language === 'mongodb') return mongoStatements(text)
  if (language === 'valkey') return valkeyStatements(text)
  return splitStatements(text).map((b) => {
    // The run mark goes beside the statement's own first line, not the blank or the note above it.
    const first = tokenize(text.slice(b.start, b.end), language).find((k) => k.t !== 'com')
    return first ? { start: b.start + first.s, end: b.start + text.slice(b.start, b.end).trimEnd().length } : null
  }).filter(Boolean)
}

// paint cuts a line into spans: a token's colour, with what is marked on top of it.
export function paint(text, from, to, tokens, marks) {
  const cuts = new Set([from, to])
  const on = tokens.filter((k) => k.e > from && k.s < to)
  const over = marks.filter((m) => m.e > from && m.s < to)
  for (const r of [...on, ...over]) { cuts.add(Math.max(from, r.s)); cuts.add(Math.min(to, r.e)) }
  const at = [...cuts].sort((a, b) => a - b)
  const out = []
  for (let i = 0; i + 1 < at.length; i += 1) {
    const k = on.find((x) => x.s <= at[i] && x.e >= at[i + 1])
    const tone = k ? (k.t === 'word' && text[k.e] === '(' ? TONE.fn : TONE[k.t]) : ''
    const cls = [tone, ...over.filter((m) => m.s <= at[i] && m.e >= at[i + 1]).map((m) => m.cls)].filter(Boolean).join(' ')
    out.push(<span key={at[i]} className={cls || undefined}>{text.slice(at[i], at[i + 1])}</span>)
  }
  return out
}

const typesName = /[\w$@."'`]/

export function CodeEditor({ value: given, onChange, onKeyDown, placeholder, ariaLabel, api, language = 'mysql', conn, database = '', schema = '', mark, onRunStatement, onOpenName, onCaret }) {
  const value = given || ''
  const ref = useRef(null)
  const width = useRef(7.8)
  const listId = useId()
  const [view, setView] = useState({ top: 0, left: 0, h: 600 })
  const [sel, setSel] = useState({ s: 0, e: 0 })
  const [focused, setFocused] = useState(false)
  const [comp, setComp] = useState(null) // {items, index, at}
  const [find, setFind] = useState(null) // {q, by, matchCase, at, asked}
  const [card, setCard] = useState(null) // {card, at}

  const connId = conn ? conn.id : ''
  const names = useMemo(() => (connId ? nameSource(connId) : null), [connId])
  const opts = useMemo(() => ({ engine: language, database, schema, source: names }), [language, database, schema, names])

  const starts = useMemo(() => lineStarts(value), [value])
  const tokens = useMemo(() => (value.length > COLOUR_MAX ? [] : tokenize(value, language)), [value, language])
  const statements = useMemo(() => (onRunStatement ? statementsOf(value, language) : []), [value, language, !!onRunStatement]) // eslint-disable-line react-hooks/exhaustive-deps
  const found = useMemo(() => (find ? findAll(value, find.q, find.matchCase) : []), [value, find && find.q, find && find.matchCase]) // eslint-disable-line react-hooks/exhaustive-deps
  const foundAt = find ? Math.min(find.at, Math.max(0, found.length - 1)) : 0

  // The width of a letter, for where the lists open and what the mouse is over.
  useEffect(() => {
    const el = ref.current
    if (!el) return undefined
    const measure = () => {
      const c = document.createElement('canvas').getContext('2d')
      if (!c) return
      const st = getComputedStyle(el)
      c.font = `${st.fontSize} ${st.fontFamily}`
      width.current = c.measureText('0'.repeat(50)).width / 50 || 7.8
    }
    measure()
    if (document.fonts && document.fonts.ready) document.fonts.ready.then(measure)
    const size = new ResizeObserver(() => setView((v) => ({ ...v, h: el.clientHeight })))
    size.observe(el)
    return () => size.disconnect()
  }, [])

  const readSel = () => {
    const el = ref.current
    if (!el) return
    setSel((o) => (o.s === el.selectionStart && o.e === el.selectionEnd ? o : { s: el.selectionStart, e: el.selectionEnd }))
    if (onCaret) onCaret(el.selectionStart)
  }

  // put replaces a range the way typing does, so the browser can undo it.
  const put = useCallback((from, to, text, start, end) => {
    const el = ref.current
    if (!el) return
    el.focus()
    el.setSelectionRange(from, to)
    const ok = from === to && !text ? true : document.execCommand(text ? 'insertText' : 'delete', false, text)
    if (!ok) { // a browser without insertText in a textarea: the edit is made, without its undo
      el.setRangeText(text, from, to, 'end')
      onChange(el.value)
    }
    const s = start ?? from + text.length
    el.setSelectionRange(s, end ?? s)
    readSel()
  }, [onChange]) // eslint-disable-line react-hooks/exhaustive-deps
  const edit = (x) => put(x.from, x.to, x.text, x.start, x.end)

  useImperativeHandle(api, () => ({
    selection: () => {
      const el = ref.current
      return el ? { start: el.selectionStart, end: el.selectionEnd, text: el.value.slice(el.selectionStart, el.selectionEnd) } : { start: 0, end: 0, text: '' }
    },
    focus: () => ref.current && ref.current.focus(),
    insert: (text) => { const el = ref.current; if (el) put(el.selectionStart, el.selectionEnd, text) },
    replace: (text) => { const el = ref.current; if (el && text !== el.value) put(0, el.value.length, text) },
  }), [put])

  // Where an offset is on the screen, and which offset a point is over.
  const pointOf = (at) => {
    const el = ref.current
    const box = el.getBoundingClientRect()
    const line = lineOf(starts, at)
    const from = starts[line]
    return { x: box.left + PAD + columnOf(el.value.slice(from, at), at - from) * width.current - el.scrollLeft, y: box.top + PAD + line * LINE - el.scrollTop, line: LINE }
  }
  const offsetAt = (e) => {
    const el = ref.current
    const box = el.getBoundingClientRect()
    const line = Math.floor((e.clientY - box.top - PAD + el.scrollTop) / LINE)
    if (line < 0 || line >= starts.length) return -1
    const text = value.slice(starts[line], line + 1 < starts.length ? starts[line + 1] - 1 : value.length)
    const col = (e.clientX - box.left - PAD + el.scrollLeft) / width.current
    if (col < 0 || col >= columnOf(text, text.length)) return -1
    return starts[line] + indexAt(text, col)
  }
  const show = (at) => {
    const el = ref.current
    const y = lineOf(starts, at) * LINE
    if (y < el.scrollTop) el.scrollTop = Math.max(0, y - LINE)
    else if (y + LINE + PAD * 2 > el.scrollTop + el.clientHeight) el.scrollTop = y + LINE * 2 + PAD - el.clientHeight
    const x = (at - starts[lineOf(starts, at)]) * width.current
    if (x < el.scrollLeft || x > el.scrollLeft + el.clientWidth - 40) el.scrollLeft = Math.max(0, x - 80)
  }

  // ---- completion
  const turn = useRef(0)
  const timer = useRef(null)
  const closeComp = () => { turn.current += 1; clearTimeout(timer.current); setComp(null) }
  const suggest = async (asked) => {
    const el = ref.current
    if (!el || !names || el.selectionStart !== el.selectionEnd) return
    turn.current += 1
    const mine = turn.current
    const at = el.selectionStart
    const text = el.value
    const ctx = completionContext(text, at, language)
    // Unasked, a list opens on a letter, or where only a name can follow.
    if (!ctx || (!asked && !ctx.prefix && !['member', 'variables', 'table', 'db', 'method', 'cursor'].includes(ctx.kind))) { setComp(null); return }
    const items = await complete(text, at, opts).catch(() => [])
    if (mine !== turn.current || !ref.current || ref.current.selectionStart !== at || ref.current.value !== text) return
    setComp(items.length ? { items, index: 0, at: pointOf(items[0].from) } : null)
  }
  const pick = (o) => {
    closeComp()
    const end = o.from + o.insert.length + (o.caret || 0)
    put(o.from, o.to, o.insert, end)
    if (/[. ]$/.test(o.insert) && language !== 'mongodb') timer.current = setTimeout(() => suggest(false), 60)
  }
  useEffect(() => () => { turn.current += 1; clearTimeout(timer.current) }, [])

  // ---- hover
  const hover = useRef({ timer: null, at: -1, turn: 0 })
  const dropCard = () => { clearTimeout(hover.current.timer); hover.current.at = -1; hover.current.turn += 1; setCard(null) }
  const leaveCard = () => { clearTimeout(hover.current.timer); hover.current.timer = setTimeout(dropCard, 250) }
  const describe = (at) => (names && at >= 0 ? describeAt(value, at, opts).catch(() => null) : Promise.resolve(null))
  const move = (e) => {
    if (e.buttons || !names) return
    const at = offsetAt(e)
    const h = hover.current
    if (at === h.at) return
    h.at = at
    h.turn += 1
    const mine = h.turn
    clearTimeout(h.timer)
    if (at < 0) { leaveCard(); return }
    const where = { x: e.clientX, y: e.currentTarget.getBoundingClientRect().top + PAD + lineOf(starts, at) * LINE - e.currentTarget.scrollTop, line: LINE }
    h.timer = setTimeout(async () => {
      const c = await describe(at)
      if (mine === hover.current.turn) setCard(c ? { card: c, at: where } : null)
    }, 450)
  }
  useEffect(() => () => { clearTimeout(hover.current.timer); hover.current.turn += 1 }, [])
  const click = async (e) => {
    if (!(e.metaKey || e.ctrlKey) || !onOpenName) return
    const c = await describe(offsetAt(e))
    if (c && c.open) { dropCard(); onOpenName(c.open) }
  }

  // ---- find
  const stepFind = (d) => {
    if (!found.length) return
    const at = (foundAt + d + found.length) % found.length
    setFind((f) => ({ ...f, at }))
    show(found[at][0])
  }
  const openFind = () => {
    const el = ref.current
    const picked = value.slice(el.selectionStart, el.selectionEnd)
    const q = picked && !picked.includes('\n') ? picked : (find && find.q) || ''
    const hits = findAll(value, q, find && find.matchCase)
    setFind((f) => ({ by: '', matchCase: false, ...f, q, at: Math.max(0, hits.findIndex((m) => m[1] >= el.selectionStart)), asked: Date.now() }))
  }
  const closeFind = () => {
    const m = found[foundAt]
    setFind(null)
    if (ref.current) { ref.current.focus(); if (m) ref.current.setSelectionRange(m[0], m[1]); readSel() }
  }
  // Replacing goes through the textarea to be undoable, which takes the focus: it is given back.
  const inFind = (f) => { const had = document.activeElement; f(); if (had && had !== ref.current) had.focus() }

  // ---- keys
  const leaving = useRef(false) // Escape, then Tab moves on: a keyboard is never trapped here
  const keys = (e) => {
    if (e.nativeEvent && e.nativeEvent.isComposing) return
    const el = e.currentTarget
    const mod = e.metaKey || e.ctrlKey
    dropCard()
    if (comp) {
      const n = comp.items.length
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault()
        setComp((c) => c && { ...c, index: (c.index + (e.key === 'ArrowDown' ? 1 : n - 1)) % n })
        return
      }
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closeComp(); return }
      if ((e.key === 'Enter' || e.key === 'Tab') && !mod && !e.shiftKey) {
        const o = comp.items[comp.index]
        const typed = el.value.slice(o.from, o.to)
        // A word that is already typed whole: Enter is then the end of the line.
        if (e.key === 'Tab' || typed !== o.insert) { e.preventDefault(); pick(o); return }
      }
      if (e.key.startsWith('Arrow') || e.key === 'Home' || e.key === 'End' || e.key === 'Enter') closeComp()
    }
    const [s, t, text] = [el.selectionStart, el.selectionEnd, el.value]
    if (e.ctrlKey && (e.key === ' ' || e.code === 'Space')) { e.preventDefault(); suggest(true); return }
    if (mod && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'f') { e.preventDefault(); openFind(); return }
    if (mod && e.key === '/') { e.preventDefault(); edit(toggleComment(text, s, t, COMMENT[language] || '--')); return }
    if (e.key === 'Escape') { if (find) { e.preventDefault(); closeFind() } leaving.current = true; return }
    if (e.key === 'Tab' && !mod && !e.altKey) {
      if (leaving.current) { leaving.current = false; return }
      e.preventDefault()
      if (e.shiftKey) edit(outdent(text, s, t))
      else if (s === t) put(s, t, '  ')
      else edit(indent(text, s, t))
      return
    }
    if (e.key !== 'Shift') leaving.current = false
    if (e.key === 'Enter' && !mod && !e.shiftKey && !e.altKey) { e.preventDefault(); edit(newline(text, s, t)); show(s); return }
    if (mod && e.key === 'Enter') closeComp()
    if (onKeyDown) onKeyDown(e)
  }
  const typed = (e) => {
    onChange(e.target.value)
    const { inputType, data } = e.nativeEvent
    clearTimeout(timer.current)
    if ((inputType === 'insertText' && data && data.length === 1 && (typesName.test(data) || data === ' ')) || (comp && /^delete/.test(inputType || ''))) {
      timer.current = setTimeout(() => suggest(false), 90)
    } else closeComp()
  }

  // ---- drawing
  const first = Math.max(0, Math.floor((view.top - PAD) / LINE) - 4)
  const last = Math.min(starts.length, Math.ceil((view.top + view.h) / LINE) + 4)
  const [from, to] = [starts[first] || 0, last < starts.length ? starts[last] : value.length]
  const seen = useMemo(() => tokens.filter((k) => k.e > from && k.s < to), [tokens, from, to])
  const pair = useMemo(() => (focused && sel.s === sel.e ? matchBracket(value, tokens, sel.s) : null), [value, tokens, sel, focused])
  const error = mark && mark.offset >= 0 && mark.offset <= value.length ? mark : null
  const marks = []
  if (pair) for (const at of pair) if (at >= 0) marks.push({ s: at, e: at + 1, cls: pair[1] < 0 ? 'rounded-sm bg-danger/25' : 'rounded-sm bg-primary/25' })
  found.forEach((m, i) => { if (m[1] > from && m[0] < to) marks.push({ s: m[0], e: m[1], cls: i === foundAt ? 'bg-warning/50' : 'bg-warning/20' }) })
  if (error && !error.line) {
    const k = tokens.find((x) => x.e > error.offset)
    marks.push({ s: error.offset, e: k && k.s <= error.offset ? k.e : error.offset + 1, cls: 'underline decoration-danger decoration-wavy underline-offset-2' })
  }
  const errorLine = error ? lineOf(starts, error.offset) : -1
  const runAt = new Map()
  for (const b of statements) { const l = lineOf(starts, b.start); if (!runAt.has(l)) runAt.set(l, b) }
  const current = statements.find((b) => sel.s >= b.start && sel.s <= b.end)

  const lines = []
  for (let l = first; l < last; l += 1) {
    const end = l + 1 < starts.length ? starts[l + 1] - 1 : value.length
    lines.push(<div key={l} className="h-[20px] whitespace-pre">{paint(value, starts[l], end, seen, marks)}</div>)
  }

  return (
    <div className="flex h-full min-h-0 flex-col bg-bg">
      {find && (
        <FindBar find={find} count={found.length} current={foundAt} onStep={stepFind} onClose={closeFind}
          patch={(p) => setFind((f) => ({ ...f, at: 0, ...p }))}
          onReplace={() => { const m = found[foundAt]; if (m) inFind(() => put(m[0], m[1], find.by)) }}
          onReplaceAll={() => inFind(() => put(0, value.length, replaceAll(value, found, find.by)))} />
      )}
      <div className="flex min-h-0 flex-1">
        <div aria-hidden={onRunStatement ? undefined : true} className="relative shrink-0 overflow-hidden border-r bg-surface2/30 text-right font-mono text-[11px] tabular-nums text-muted"
          style={{ width: 26 + String(starts.length).length * 7 }}>
          <div className="absolute inset-x-0 top-0" style={{ transform: `translateY(${PAD + first * LINE - view.top}px)` }}>
            {lines.map((_, i) => {
              const l = first + i
              const b = runAt.get(l)
              return (
                <div key={l} className={`flex h-[20px] items-center justify-end gap-1 pr-1.5 ${l === errorLine ? 'bg-danger/15 text-danger' : ''}`} title={l === errorLine ? error.message : undefined}>
                  {b && (
                    <button tabIndex={-1} aria-label={`Run the statement on line ${l + 1}`} title="Run this statement"
                      onMouseDown={(e) => e.preventDefault()} onClick={() => onRunStatement(value.slice(b.start, b.end), b.start)}
                      className={`rounded p-0.5 hover:bg-primary/20 hover:text-primary ${b === current ? 'text-primary' : 'opacity-50'}`}>
                      <Icon.Play size={9} />
                    </button>
                  )}
                  <span>{l + 1}</span>
                </div>
              )
            })}
          </div>
        </div>
        <div className="relative min-w-0 flex-1 overflow-hidden">
          <div aria-hidden="true" className={`pointer-events-none absolute left-0 top-0 ${FONT}`}
            style={{ transform: `translate(${PAD - view.left}px, ${PAD + first * LINE - view.top}px)` }}>
            {lines}
          </div>
          <textarea ref={ref} aria-label={ariaLabel} value={value} placeholder={placeholder} wrap="off"
            spellCheck={false} autoComplete="off" autoCorrect="off" autoCapitalize="off"
            aria-autocomplete="list" aria-expanded={!!comp} aria-controls={comp ? listId : undefined} aria-activedescendant={comp ? `${listId}-${comp.index}` : undefined}
            onChange={typed} onKeyDown={keys} onSelect={readSel} onClick={click}
            onMouseMove={move} onMouseLeave={leaveCard} onMouseDown={() => { closeComp(); dropCard() }}
            onFocus={() => setFocused(true)} onBlur={() => { setFocused(false); closeComp() }}
            onScroll={(e) => { const el = e.currentTarget; setView({ top: el.scrollTop, left: el.scrollLeft, h: el.clientHeight }); setComp(null); dropCard() }}
            className={`absolute inset-0 h-full w-full resize-none overflow-auto whitespace-pre bg-transparent p-2 text-transparent caret-fg outline-none selection:bg-primary/25 selection:text-transparent placeholder:text-muted ${FONT}`} />
        </div>
      </div>
      {comp && <CompletionList id={listId} items={comp.items} index={comp.index} at={comp.at} onPick={pick} />}
      {card && <NameCard card={card.card} at={card.at} onEnter={() => clearTimeout(hover.current.timer)} onLeave={leaveCard}
        onOpen={onOpenName ? (o) => { dropCard(); onOpenName(o) } : null} />}
    </div>
  )
}
