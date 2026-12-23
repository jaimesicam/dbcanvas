import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../../components/Icons.jsx'
import { MaxButton, MAXED_CLS, useMaximize } from '../../components/DebugPanel.jsx'
import { GO_CLS, goFile } from '../../lib/opdGo.js'
import { addWatch } from '../../lib/opdValues.js'
import { KEYS, can, gutterKey } from '../../lib/opdKeys.js'
import { fileOf, hitsWords, inGroup, lineOf, markersAt, newAt, ruleOf } from '../../lib/opdMarkers.js'
import { LINE_H, countText, linesOnScreen, namesIn, scrollFor, tabNames, widest } from '../../lib/opdStep.js'
import { Menu, MenuRule, menuItem } from '../k8s/Menu.jsx'
import RuleEditor from './RuleEditor.jsx'
import { Kbd, MarkerSign, btn, iconBtn, markerName } from './stepParts.jsx'

// SourcePane is the operator's source with the debugger on it: tabs of open files, the stepping buttons,
// the gutter with its markers and counts, the values beside the lines that ran, and what a name holds
// under the pointer.
//
//   ctx      the Step tab's: api, call, state, stop, live, frame, here, mk (useMarkers), run, cursor…
//   tabs     { open, active }; onTab(path), onCloseTab(path)
//   reveal   { file, line, n } the line to show; a new n shows it again
//   inline   { file, lines: { "212": [{ name, text }] } }
//   hits     { files: { file: { line: n } }, inPass }
//   edit     { marker, line, isNew } the rule open here, or null; setEdit(edit)
// Only the lines on screen are drawn, so a file of ten thousand lines scrolls like a short one.

const MARK_W = 88
const cache = new Map() // `${src}|${path}` → { path, content } | { error }
const STEPS = ['continue', 'pause', 'next', 'stepIn', 'stepOut', 'toCursor']
const RUNS = ['toApi', 'toDb', 'finishRun', 'finishStay']
const byId = new Map(KEYS.map((k) => [k.id, k]))

// useSource reads a file once and keeps it: the source of a release does not change.
export function useSource(ctx, path) {
  const key = `${ctx.src}|${path}`
  const [, redraw] = useState(0)
  const [again, setAgain] = useState(0)
  useEffect(() => {
    if (!path || !ctx.api || cache.has(key)) return undefined
    let live = true
    ctx.api.file(path).then((r) => { cache.set(key, { path, ...r }) }, (e) => { if (live) cache.set(key, { path, error: e.message }) }).then(() => { if (live) redraw((n) => n + 1) })
    return () => { live = false }
  }, [key, again]) // eslint-disable-line react-hooks/exhaustive-deps
  const got = path ? cache.get(key) || ctx.given?.[path] : null
  return { source: got || null, retry: () => { cache.delete(key); setAgain((n) => n + 1) } }
}

export default function SourcePane({ ctx, tabs, onTab, onCloseTab, reveal, inline, hits, edit, setEdit }) {
  const { state, stop, live, here, mk, driving } = ctx
  const path = tabs.active
  const { source, retry } = useSource(ctx, path)
  const content = source?.content
  const file = useMemo(() => (content == null ? null : goFile(content)), [content])
  const count = file ? file.lines.length : 0
  const wide = useMemo(() => widest(content), [content])
  const { maxed, toggle } = useMaximize('source')
  const box = useRef(null)
  const hereLine = here && here.file === path ? here.line : 0
  const first = reveal?.file === path ? reveal.line : hereLine
  const [view, setView] = useState(() => ({ top: first ? scrollFor(first, -1e6, 600, Math.max(count, first + 30)) : 0, h: 600 }))
  const [cursor, setCursor] = useState(first || 1)
  const focusLine = useRef(0)
  const [menu, setMenu] = useState(null)
  const [lineAsk, setLineAsk] = useState(false)
  const places = useRef(new Map()) // where each file was left
  const seen = useRef(0) // the last reveal that was shown

  // ---- scrolling

  const measure = useCallback(() => { const el = box.current; if (el) setView((v) => (v.top === el.scrollTop && v.h === el.clientHeight ? v : { top: el.scrollTop, h: el.clientHeight || v.h })) }, [])
  useEffect(() => {
    const el = box.current
    if (!el || typeof ResizeObserver === 'undefined') return undefined
    const o = new ResizeObserver(measure)
    o.observe(el)
    return () => o.disconnect()
  }, [measure])
  const show = useCallback((line, { focus = false } = {}) => {
    const el = box.current
    if (!el || !line) return
    const y = scrollFor(line, el.scrollTop, el.clientHeight, count)
    if (y !== el.scrollTop) el.scrollTop = y
    setCursor(line)
    if (focus) focusLine.current = line
    measure()
  }, [count, measure])

  // A file comes back where it was left; the line asked for wins.
  const shownFile = useRef('')
  useLayoutEffect(() => {
    if (!file || !box.current) return
    const fresh = shownFile.current !== path
    shownFile.current = path
    if (reveal?.file === path && reveal.line && seen.current !== reveal.n) {
      seen.current = reveal.n
      show(Math.min(reveal.line, count))
    } else if (fresh) { box.current.scrollTop = places.current.get(path) || 0; setCursor(Math.floor(box.current.scrollTop / LINE_H) + 1); measure() }
  }, [file, path, reveal, count, show, measure])
  useEffect(() => { ctx.setCursor?.(file ? { file: path, line: Math.min(cursor, count) } : null) }, [path, cursor, count, !!file]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!focusLine.current) return
    const b = box.current?.querySelector(`button[data-line="${focusLine.current}"]`)
    if (b) { focusLine.current = 0; b.focus({ preventScroll: true }) }
  }) // the line may be drawn only after the scroll

  // ---- what is on the lines

  const marks = useMemo(() => markersAt(mk.markers, path), [mk.markers, path])
  const vals = inline?.file === path ? inline.lines : null
  const ran = hits?.files?.[path]
  const atTop = ctx.frame === (stop?.frames?.[0]?.i ?? 0)
  const returned = live && hereLine && atTop ? stop?.returned : null
  const status = state?.status
  const canStop = mk.attached ? driving : true
  const canRun = can('toCursor', { status, driving, line: 1 }).ok

  const openRule = (line) => {
    const m = markersAt((mk.markers || []).filter((x) => !inGroup(x)), path).get(line)
    setEdit(m ? { marker: m, line } : { marker: newAt(path, line), line, isNew: true })
  }
  const onGutter = (e, line) => {
    setCursor(line)
    if (e.altKey) { if (canRun) ctx.run('toCursor', { file: path, line }) } else if (e.shiftKey) openRule(line)
    else if (canStop) mk.toggle(path, line)
  }
  const openMenu = (line, x, y) => { setCursor(line); setMenu({ line, x, y }) }
  const onKey = (e) => {
    const line = Number(e.target.dataset?.line)
    if (!line) return
    const step = { ArrowDown: 1, ArrowUp: -1, PageDown: 20, PageUp: -20 }[e.key]
    if (step && !e.altKey && !e.ctrlKey && !e.metaKey) { e.preventDefault(); show(Math.max(1, Math.min(count, line + step)), { focus: true }); return }
    if ((e.key === 'Home' || e.key === 'End') && !e.altKey) { e.preventDefault(); show(e.key === 'Home' ? 1 : count, { focus: true }); return }
    const id = gutterKey(e)
    if (id === 'rule') { e.preventDefault(); openRule(line) }
    if (id === 'menu' || e.key === 'ContextMenu') { e.preventDefault(); const r = e.target.getBoundingClientRect(); openMenu(line, r.right, r.bottom) }
  }

  // ---- names under the pointer

  const names = useNames({ ctx, file, path, live, status })
  const define = async (line, ex) => {
    try {
      const r = await ctx.api.def(path, line, ex.col)
      const d = r?.defs?.[0]
      if (!d?.file) throw new Error(r?.why || `No definition of ${ex.name} in the source.`)
      if (d.approx) ctx.notify?.(`${ex.name} was found by its name alone${r.defs.length > 1 ? `, in ${r.defs.length} places. This is the first` : ''}.`, 'info')
      ctx.goto({ file: d.file, line: d.line, func: d.func })
    } catch (e) {
      // A name of this function: the file itself knows.
      if (ex.decl) ctx.goto({ file: path, line: ex.decl.line }); else ctx.notify?.(e.message, 'warn')
    }
  }
  const onCode = (e, line) => {
    setCursor(line)
    if (e.altKey) { e.preventDefault(); if (canRun) ctx.run('toCursor', { file: path, line }); return }
    const ex = names.at(e, line)
    if (e.metaKey || e.ctrlKey) { if (ex) { e.preventDefault(); names.hide(); define(line, ex) } return }
    if (ex && live && String(getSelection() || '') === '') names.pin(ex)
  }
  // The lines keep the same functions while the pane redraws: only those that changed are drawn again.
  const acts = useRef({})
  acts.current = { onGutter, onCode, onMenu: openMenu, onMove: names.move }
  const on = useMemo(() => Object.fromEntries(['onGutter', 'onCode', 'onMenu', 'onMove'].map((k) => [k, (...a) => acts.current[k](...a)])), [])

  useEffect(() => {
    if (!ctx.askLine) return undefined
    ctx.askLine.current = () => { if (file) setLineAsk(true) }
    return () => { ctx.askLine.current = null }
  }, [file, ctx.askLine])

  const [from, to] = linesOnScreen(count, view.top, view.h)
  // One line of the gutter is in the tab order: the selected one, or the first on screen when that is away.
  const tabLine = cursor > from && cursor <= to ? cursor : Math.min(count, Math.floor(view.top / LINE_H) + 1)
  const editing = edit && fileOf(edit.marker) === path ? edit : null
  const ruleAt = editing ? (editing.line - 1) * LINE_H - view.top : 0
  const doneEditing = () => { setEdit(null); show(editing.line, { focus: true }) }

  return (
    <section aria-label="Source" className={`@container flex min-h-0 min-w-0 flex-1 flex-col rounded-xl border bg-surface ${maxed ? MAXED_CLS : ''}`}>
      <div className="flex shrink-0 items-center gap-1 border-b pr-2">
        <FileTabs tabs={tabs} onTab={(p) => { places.current.set(path, box.current?.scrollTop || 0); onTab(p) }} onClose={onCloseTab} markers={mk.markers} here={here} />
        {lineAsk ? <LineAsk count={count} onGo={(n) => { setLineAsk(false); if (n) show(Math.min(n, count), { focus: true }) }} />
          : <button type="button" className={`${iconBtn} w-auto px-1.5 font-mono text-[11px]`} disabled={!file} title="Go to a line (G)" aria-label={`Line ${cursor}. Go to a line`} onClick={() => setLineAsk(true)}>:{cursor}</button>}
        {toggle && <MaxButton maxed={maxed} onClick={toggle} />}
      </div>
      <Tools ctx={ctx} />
      <div className="relative min-h-0 flex-1">
        <div ref={box} onScroll={() => { measure(); names.hide() }} onKeyDown={onKey} onMouseLeave={names.hide} className="h-full overflow-auto font-mono text-[11px]" style={{ lineHeight: `${LINE_H}px`, tabSize: 4 }}>
          {!path && <p className="p-4 font-sans text-xs text-muted">No file is open. Pick one under Files, go to a function (<Kbd id="func" />), or stop the operator: the source opens where it stops.</p>}
          {path && !source && <p className="p-4 font-sans text-xs text-muted" role="status">Reading {path}…</p>}
          {source?.error && <div className="p-4 font-sans text-xs text-muted"><p>{path} cannot be read: {source.error}</p><button type="button" className={`${btn} mt-2`} onClick={retry}>Try again</button></div>}
          {file && (
            <div role="group" aria-label={`${path}, ${count} lines`} className="relative min-w-full" style={{ height: count * LINE_H, width: `calc(${wide + (vals ? 44 : 4)}ch + ${MARK_W}px)` }}>
              <div style={{ transform: `translateY(${from * LINE_H}px)` }}>
                {file.lines.slice(from, to).map((tokens, i) => {
                  const n = from + i + 1
                  return (
                    <Line key={n} n={n} tokens={tokens} marker={marks.get(n)} attached={mk.attached} isHere={n === hereLine} live={live} top={atTop}
                      cursor={n === cursor} tab={n === tabLine} vals={vals?.[n]} ran={ran?.[n]} inPass={hits?.inPass} returned={n === hereLine ? returned : null} locked={!canStop} {...on} />
                  )
                })}
              </div>
            </div>
          )}
        </div>
        {editing && (
          <div role="dialog" aria-label="Marker rule" className="absolute right-4 z-20 max-h-[calc(100%-12px)] w-80 max-w-[calc(100%-24px)] overflow-auto rounded-xl border bg-surface p-3 shadow-xl"
            style={ruleAt > view.h / 3 ? { bottom: 6 } : { top: Math.max(6, ruleAt + LINE_H + 4), maxHeight: view.h - Math.max(6, ruleAt + LINE_H + 4) - 6 }}>
            <p className="mb-2 text-sm font-semibold text-fg">{editing.isNew ? 'New marker' : 'Marker'} at line {editing.line}</p>
            <RuleEditor key={editing.marker.id + editing.line} marker={editing.marker} isNew={editing.isNew} object={stop?.pass?.object || ''} operator={ctx.target?.operator} disabled={!canStop}
              onSave={(m, old) => { mk.save(m, old); doneEditing() }} onRemove={() => { mk.remove([editing.marker.id]); doneEditing() }} onClose={doneEditing} />
          </div>
        )}
      </div>
      {menu && file && <LineMenu ctx={ctx} menu={menu} file={file} path={path} marker={marks.get(menu.line)} canStop={canStop} canRun={canRun} live={live}
        onClose={() => setMenu(null)} onRule={openRule} onDefine={define} onPin={names.pin} />}
      {names.tip}
    </section>
  )
}

// ---------------------------------------------------------------- one line

const inlineText = (v) => (v.name && v.name[0] !== '~' ? `${v.name} = ${v.text ?? v.value ?? ''}` : v.text ?? v.value ?? '')

export const Line = memo(function Line({ n, tokens, marker, attached, isHere, live, top, cursor, tab, vals, ran, inPass, returned, locked, onGutter, onCode, onMove, onMenu }) {
  const what = marker ? `${markerName(marker, attached)}: ${ruleOf(marker)}${marker.hits ? `, ${hitsWords(marker.hits)}` : ''}${marker.message ? `. ${marker.message}` : ''}` : ''
  const stops = marker && !inGroup(marker) && marker.kind !== 'trace'
  const times = `${ran === 1 ? 'ran once' : `ran ${ran} times`} ${inPass ? 'in this pass' : 'since its marker was set'}`
  return (
    <div className={`flex ${isHere ? (live ? 'bg-warning/20' : 'bg-surface2') : cursor ? 'bg-surface2/60' : 'hover:bg-surface2/40'}`} style={{ height: LINE_H }} aria-current={isHere ? 'step' : undefined}
      onContextMenu={(e) => { if (String(getSelection() || '')) return; e.preventDefault(); onMenu(n, e.clientX, e.clientY) }}>
      <button type="button" data-line={n} tabIndex={tab ? 0 : -1} aria-disabled={locked || undefined} aria-pressed={!!stops} onClick={(e) => onGutter(e, n)}
        aria-label={`Line ${n}${isHere ? (live ? ', stopped here' : ', it stopped here') : ''}, ${what || 'no marker'}${ran ? `, ${times}` : ''}`}
        title={what ? `${what}${locked ? '' : stops ? '. Click removes it, Shift+click opens its rule' : '. Click stops here'}` : locked ? undefined : 'Click: stop here. Shift+click: with a rule. Alt+click: run to here'}
        className={`group sticky left-0 z-10 flex shrink-0 select-none items-center border-r text-right ${isHere && live ? 'bg-[color-mix(in_srgb,var(--warning)_20%,var(--surface))]' : 'bg-surface'} ${locked ? 'cursor-default' : 'cursor-pointer'} text-muted hover:text-fg focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-primary`} style={{ width: MARK_W }}>
        <span className="flex w-4 shrink-0 justify-center">
          {marker ? <MarkerSign marker={marker} attached={attached} /> : !locked && <span aria-hidden="true" className="h-2 w-2 rounded-full bg-danger opacity-0 group-hover:opacity-40" />}
        </span>
        <span aria-hidden="true" className={`w-3 shrink-0 text-center ${live ? 'text-warning' : 'text-muted'}`}>{isHere ? (top ? '▶' : '▷') : ''}</span>
        <span className={`flex-1 pr-1 tabular-nums ${isHere ? 'font-semibold text-fg' : ''}`}>{n}</span>
        <span className="w-7 shrink-0 pr-1 text-[9px] tabular-nums" title={ran ? `This line ${times}` : undefined}>{ran ? `×${countText(ran)}` : ''}</span>
      </button>
      <span className="whitespace-pre pl-2 text-fg" onClick={(e) => onCode(e, n)} onMouseMove={(e) => onMove(e, n)}>
        <span data-code>{tokens.map(([cls, text], j) => (cls ? <span key={j} className={GO_CLS[cls] || ''}>{text}</span> : text))}</span>{' '}
      </span>
      {returned?.length > 0 && <span className="ml-2 max-w-[60ch] shrink-0 self-center truncate rounded bg-success/15 px-1.5 leading-4 text-fg" title={returned.map(inlineText).join('\n')}>returned {returned.map(inlineText).join(', ')}</span>}
      {vals?.length > 0 && <span className={`ml-2 max-w-[60ch] shrink-0 self-center truncate rounded px-1.5 leading-4 ${live ? 'bg-primary/10 text-primary' : 'bg-surface2 text-muted'}`} title={vals.map(inlineText).join('\n')}>{vals.map(inlineText).join(' · ')}</span>}
    </div>
  )
})

// ---------------------------------------------------------------- tabs and buttons

export function FileTabs({ tabs, onTab, onClose, markers, here }) {
  const names = tabNames(tabs.open)
  const row = useRef(null)
  useEffect(() => { row.current?.querySelector('[aria-selected="true"]')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' }) }, [tabs.active, tabs.open.length])
  const key = (e, i) => {
    const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key]
    if (step && tabs.open.length > 1) {
      e.preventDefault()
      const next = (i + step + tabs.open.length) % tabs.open.length
      onTab(tabs.open[next]); row.current?.querySelectorAll('[role="tab"]')[next]?.focus()
    }
    if (e.key === 'Delete') { e.preventDefault(); onClose(tabs.open[i]) }
  }
  if (!tabs.open.length) return <p className="flex-1 px-3 py-2 text-xs text-muted">No file open</p>
  return (
    <div ref={row} role="tablist" aria-label="Open files" className="flex min-w-0 flex-1 overflow-x-auto">
      {tabs.open.map((p, i) => {
        const on = p === tabs.active
        const n = (markers || []).filter((m) => fileOf(m) === p && lineOf(m) && !inGroup(m)).length
        return (
          <span key={p} role="presentation" className={`group flex shrink-0 items-center border-b-2 pl-2.5 pr-1 ${on ? 'border-primary text-fg' : 'border-transparent text-muted hover:text-fg'}`} onAuxClick={(e) => { if (e.button === 1) { e.preventDefault(); onClose(p) } }}>
            <button type="button" role="tab" aria-selected={on} tabIndex={on ? 0 : -1} title={p} onClick={() => onTab(p)} onKeyDown={(e) => key(e, i)} className={`flex items-center gap-1 py-1.5 font-mono text-[11px] ${on ? 'font-semibold' : ''}`}>
              {here?.file === p && <span className="text-warning" title="The stop is in this file"><span aria-hidden="true">▶</span><span className="sr-only">The stop is in </span></span>}
              {/^(mod|std):/.test(p) && <Icon.Package size={11} />}{names[i]}
              {n > 0 && <span className="rounded-full bg-danger/15 px-1 text-[9px] text-danger" title={`${n} ${n === 1 ? 'marker' : 'markers'} in this file`}>{n}</span>}
            </button>
            <button type="button" tabIndex={on ? 0 : -1} aria-label={`Close ${names[i]}`} onClick={() => onClose(p)} className={`ml-0.5 rounded p-0.5 text-muted hover:bg-surface2 hover:text-fg ${on ? '' : 'opacity-0 focus:opacity-100 group-hover:opacity-100'}`}><Icon.Close size={11} /></button>
          </span>
        )
      })}
    </div>
  )
}

// Tools is the row of stepping buttons. Each says its key; one that cannot be used says why.
export function Tools({ ctx }) {
  const now = { status: ctx.state?.status, pass: ctx.state?.stop?.pass, driving: ctx.driving, line: ctx.cursor?.line }
  const one = (id, named) => {
    const k = byId.get(id)
    const c = can(id, now)
    const Ico = Icon[k.icon]
    return (
      <button key={id} type="button" className={`${btn} border-transparent px-1.5 ${id === 'continue' && c.ok ? 'bg-primary/15 font-medium text-primary hover:bg-primary/25' : ''}`} disabled={!c.ok || !!ctx.busy}
        aria-label={k.label} title={c.ok ? k.what : `${k.what}. ${c.why}.`} onClick={() => ctx.run(id)}>
        <Ico size={13} /><span className={named ? 'sr-only @min-[430px]:not-sr-only' : 'sr-only @min-[560px]:not-sr-only'}>{k.short || k.label}</span><Kbd id={id} className="hidden @min-[640px]:inline" />
      </button>
    )
  }
  return (
    <div role="toolbar" aria-label="Move through the code" aria-busy={!!ctx.busy} className="flex shrink-0 flex-wrap items-center gap-x-0.5 gap-y-1 border-b px-1.5 py-1">
      {STEPS.map((id) => one(id, id === 'continue'))}
      {RUNS.map((id) => one(id, true))}
    </div>
  )
}

function LineAsk({ count, onGo }) {
  const [v, setV] = useState('')
  return (
    <form className="flex shrink-0 items-center gap-1" onSubmit={(e) => { e.preventDefault(); onGo(Number(v) || 0) }}>
      <input autoFocus inputMode="numeric" aria-label={`Go to a line, 1 to ${count}`} placeholder={`1 to ${count}`} value={v} onChange={(e) => setV(e.target.value.replace(/\D/g, ''))} onBlur={() => onGo(0)}
        onKeyDown={(e) => { if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); onGo(0) } }} className="ui-input h-6 w-24 rounded border bg-bg px-1.5 font-mono text-[11px] text-fg outline-none focus:border-primary" />
    </form>
  )
}

// ---------------------------------------------------------------- the menu of a line

function LineMenu({ ctx, menu, file, path, marker, canStop, canRun, live, onClose, onRule, onDefine, onPin }) {
  const { mk } = ctx
  const line = menu.line
  const hand = marker && !inGroup(marker) ? marker : null
  const names = namesIn(file, line)
  const values = live ? names.filter((x) => x.value).slice(0, 8) : []
  const defs = names.filter((x) => x.kind !== 'package' && !x.declares).filter((x, i, l) => l.findIndex((y) => y.name === x.name) === i).slice(0, 8)
  const item = (label, act, off, key) => <button type="button" role="menuitem" key={label} className={menuItem} disabled={off} onClick={() => { onClose(); act() }}><span className="min-w-0 flex-1 truncate">{label}</span>{key}</button>
  const set = (kind) => mk.put([{ ...(hand || newAt(path, line)), kind, off: false }])
  return (
    <Menu x={menu.x} y={menu.y} label={`Line ${line}`} onClose={onClose}>
      {(!hand || hand.kind !== 'stop') && item('Stop here', () => set('stop'), !canStop)}
      {(!hand || hand.kind !== 'trace') && item('Trace here, do not stop', () => set('trace'), !canStop)}
      {(!hand || hand.kind !== 'once') && item('Stop here once', () => set('once'), !canStop)}
      {item(hand ? 'Its rule…' : 'A marker with a rule…', () => onRule(line), !canStop && !hand, <Kbd id="rule" />)}
      {hand && item(hand.off ? 'Turn it on' : 'Turn it off', () => mk.put([{ ...hand, off: !hand.off }]), !canStop)}
      {hand && item('Remove it', () => mk.remove([hand.id]), !canStop)}
      <MenuRule />
      {item('Run to here', () => ctx.run('toCursor', { file: path, line }), !canRun, <Kbd id="toCursor" />)}
      {values.length > 0 && <MenuRule />}
      {values.map((x) => item(`Watch ${x.expr}`, () => onPin(x)))}
      {defs.length > 0 && <MenuRule />}
      {defs.map((x) => item(`Go to ${x.name}`, () => onDefine(line, x)))}
      <MenuRule />
      {item('Copy the place', () => navigator.clipboard?.writeText(`${path}:${line}`))}
    </Menu>
  )
}

// ---------------------------------------------------------------- the value under the pointer

const WAIT = 320

// colAt is the column of the letter under the pointer, -1 when it is beside the code.
function colAt(e) {
  const code = e.currentTarget.querySelector('[data-code]')
  let node, off
  if (document.caretPositionFromPoint) { const p = document.caretPositionFromPoint(e.clientX, e.clientY); node = p?.offsetNode; off = p?.offset }
  else if (document.caretRangeFromPoint) { const r = document.caretRangeFromPoint(e.clientX, e.clientY); node = r?.startContainer; off = r?.startOffset }
  if (!node || !code?.contains(node) || e.clientX > code.getBoundingClientRect().right) return -1
  const range = document.createRange()
  range.setStart(code, 0); range.setEnd(node, off)
  // The caret goes to the nearer side of a letter; the letter under the pointer is the one meant.
  const caret = document.createRange()
  caret.setStart(node, off); caret.collapse(true)
  return range.toString().length - (caret.getBoundingClientRect().left > e.clientX ? 1 : 0)
}

// useNames evaluates the name under the pointer after a moment, and keeps what it read for the stop.
function useNames({ ctx, file, path, live, status }) {
  const { call, notify, frame } = ctx
  const operator = ctx.target?.operator
  const [tip, setTip] = useState(null)
  const timer = useRef(null)
  const over = useRef('')
  const read = useRef({ key: '', got: new Map() })
  const stamp = `${ctx.src}|${ctx.stop?.n}|${frame}`
  if (read.current.key !== stamp) read.current = { key: stamp, got: new Map() }

  const evaluate = (expr) => {
    const { got } = read.current
    if (!got.has(expr)) got.set(expr, call('eval', { expr, frame }))
    return got.get(expr)
  }
  const hide = useCallback(() => { clearTimeout(timer.current); over.current = ''; setTip(null) }, [])
  useEffect(() => hide, [path, stamp, status, hide])
  useEffect(() => {
    if (!tip) return undefined
    const esc = (e) => { if (e.key === 'Escape') { e.stopPropagation(); hide() } }
    addEventListener('keydown', esc, true)
    return () => removeEventListener('keydown', esc, true)
  }, [tip, hide])

  const at = (e, line) => { const c = file ? colAt(e) : -1; return c < 0 ? null : file.exprAt(line, c) }
  const move = (e, line) => {
    if (!live || e.buttons) return
    const ex = at(e, line)
    const key = ex?.value ? `${line}:${ex.expr}` : ''
    if (key === over.current) return
    hide()
    if (!key) return
    over.current = key
    const row = e.currentTarget.getBoundingClientRect()
    const x = e.clientX
    timer.current = setTimeout(() => evaluate(ex.expr).then((v) => { if (over.current === key) setTip({ ex, v, x, y: row.bottom, above: row.top }) }, () => { /* no value here: say nothing */ }), WAIT)
  }
  const pin = (ex) => {
    if (!ex.value) return
    evaluate(ex.expr).then(() => { if (addWatch(operator, ex.expr) !== false) notify?.(`Watching ${ex.expr}`, 'info') }, (e) => notify?.(`${ex.expr}: ${e.message}`, 'warn'))
  }
  const up = tip && tip.y > innerHeight - 160
  return { at, move, hide, pin,
    tip: tip ? createPortal(
      <div role="tooltip" className="pointer-events-none fixed z-[80] max-w-md rounded-xl border bg-surface px-3 py-2 text-xs shadow-xl" style={{ left: Math.max(8, Math.min(tip.x, innerWidth - 460)), ...(up ? { bottom: innerHeight - tip.above + 4 } : { top: tip.y + 4 }) }}>
        <NameValue ex={tip.ex} v={tip.v} />
      </div>, document.body) : null }
}

export function NameValue({ ex, v }) {
  return (
    <>
      <p className="line-clamp-6 break-all font-mono text-[11px]"><span className="text-muted">{ex.expr}</span> <span className="text-fg">{v?.nil ? 'nil' : v?.text || v?.raw || 'empty'}</span></p>
      <p className="mt-0.5 break-all text-[11px] text-muted">{v?.type}{v?.secret ? ' · masked' : ''}{v?.changed ? ` · was ${v.was}` : ''}</p>
      <p className="mt-1 text-[11px] text-muted">Click to watch it</p>
    </>
  )
}
