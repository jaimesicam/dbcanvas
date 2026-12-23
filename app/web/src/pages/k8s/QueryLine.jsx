import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Help } from '../../components/Tooltip.jsx'
import { HELP } from '../../lib/help.js'
import { inputCls } from '../../components/ui.jsx'
import { TONE_LABEL, countKinds, countTones } from '../../lib/k8sStates.js'
import { matcher, parseQuery, setTerm, termOf, toggleKind, toggleTone } from '../../lib/k8sBoard.js'
import { ToneDot } from './Card.jsx'
import { Menu, MenuRule, menuItem } from './Menu.jsx'

// QueryLine: the one place that says what is on the board. The tone chips and the namespace picker
// write it; it can be typed, saved per cluster and carried in the address.

const SAVED = 'dbcanvas.k8s.queries'
export function loadQueries(src) {
  try { const v = JSON.parse(localStorage.getItem(SAVED) || '{}')[src]; return Array.isArray(v) ? v.filter((q) => typeof q === 'string') : [] } catch { return [] }
}
export function saveQueries(src, list) {
  try {
    const all = JSON.parse(localStorage.getItem(SAVED) || '{}') || {}
    if (list.length) all[src] = list.slice(0, 30)
    else delete all[src]
    localStorage.setItem(SAVED, JSON.stringify(all))
  } catch { /* storage off: they last as long as the page */ }
}

const chip = (on) => `inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 py-1 text-xs ${on ? 'border-primary bg-primary/15 font-medium text-primary' : 'border-border bg-surface text-muted hover:bg-surface2 hover:text-fg'}`

export default function QueryLine({ ctx, inputRef }) {
  const { query, setQuery, model, now, src } = ctx
  const parsed = useMemo(() => parseQuery(query), [query])
  // Each chip counts what it would show: the rest of the line applies, the tones do not.
  const counts = useMemo(() => { const f = matcher(parsed, model, now, 'tone'); return countTones(model.objects.filter((o) => f(o) && !ctx.isHidden(o))) }, [parsed, model, now, ctx.isHidden]) // eslint-disable-line react-hooks/exhaustive-deps
  const [saved, setSaved] = useState(() => loadQueries(src))
  const [of, setOf] = useState(src)
  if (of !== src) { setOf(src); setSaved(loadQueries(src)) }
  const [menu, setMenu] = useState(null)
  const starRef = useRef(null)
  const keep = (list) => { setSaved(list); saveQueries(src, list) }
  const tones = termOf(parsed, 'tone')
  const q = query.trim()
  const ns = termOf(parsed, 'namespace')
  const oneNs = ns.length === 1 ? (ctx.board?.namespaces || []).find((x) => x.toLowerCase() === ns[0]) || '' : ''
  const total = Object.values(counts).reduce((a, b) => a + b, 0)

  return (
    <div className="flex flex-col gap-1">
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative flex min-w-64 flex-1 items-center">
          <Icon.Search size={14} className="pointer-events-none absolute left-2.5 text-muted" />
          <input ref={inputRef} type="text" spellCheck={false} autoComplete="off" aria-label="Query" aria-invalid={parsed.errors.length > 0} aria-describedby="k8s-query-note"
            className={`${inputCls} w-full py-1.5 pl-8 pr-20 font-mono text-xs ${parsed.errors.length ? 'border-danger' : ''}`}
            placeholder="namespace:pxc kind:pod tone:warn restarts>3, or any words" value={query}
            onChange={(e) => setQuery(e.target.value)} onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); if (query) setQuery(''); else e.currentTarget.blur() } }} />
          <span className="absolute right-1.5 flex items-center gap-0.5">
            {query && <button type="button" title="Clear the query" aria-label="Clear the query" onClick={() => { setQuery(''); inputRef?.current?.focus() }} className="rounded p-1 text-muted hover:text-fg"><Icon.Close size={12} /></button>}
            <button ref={starRef} type="button" aria-haspopup="menu" aria-expanded={!!menu} title="Saved queries for this cluster" aria-label="Saved queries"
              onClick={() => { const r = starRef.current.getBoundingClientRect(); setMenu(menu ? null : { x: r.right - 220, y: r.bottom + 4 }) }}
              className={`flex items-center gap-0.5 rounded p-1 text-[11px] hover:text-fg ${saved.includes(q) && q ? 'text-primary' : 'text-muted'}`}><Star on={saved.includes(q) && !!q} />{saved.length > 0 && saved.length}</button>
            <Help text={HELP.k8sQuery} />
          </span>
        </div>
        {(ctx.board?.namespaces || []).length > 1 && (
          <select aria-label="Namespace" className={`${inputCls} w-auto max-w-44 py-1.5 text-xs`} value={oneNs} onChange={(e) => setQuery(setTerm(query, 'namespace', e.target.value))}>
            <option value="">{ns.length && !oneNs ? 'As the query says' : 'All namespaces'}</option>
            {ctx.board.namespaces.map((x) => <option key={x} value={x}>{x}</option>)}
          </select>
        )}
        <div role="group" aria-label="Show by state" className="flex flex-wrap items-center gap-1.5">
          <button type="button" aria-pressed={!tones.length} className={chip(!tones.length)} onClick={() => setQuery(setTerm(query, 'tone', []))}>{`All ${total}`}</button>
          {['bad', 'warn', 'ok', 'done', 'gone'].filter((t) => counts[t] > 0 || tones.includes(t) || (t !== 'done' && t !== 'gone')).map((t) => (
            <button key={t} type="button" aria-pressed={tones.includes(t)} className={chip(tones.includes(t))} title={`${tones.includes(t) ? 'Do not ask for' : 'Show only'} ${TONE_LABEL[t].toLowerCase()} objects. Several can be on.`} onClick={() => setQuery(toggleTone(query, t))}>
              <ToneDot tone={t} />{`${TONE_LABEL[t]} ${counts[t]}`}
            </button>
          ))}
        </div>
      </div>
      <div id="k8s-query-note" role="status" className={parsed.errors.length ? 'text-xs text-danger' : 'sr-only'}>{parsed.errors.join(' ')}</div>
      {menu && (
        <Menu {...menu} label="Saved queries" onClose={() => setMenu(null)}>
          {saved.map((s) => (
            <div key={s} className="flex items-center">
              <button type="button" role="menuitem" className={menuItem} onClick={() => { setQuery(s); setMenu(null) }}><span className="truncate font-mono">{s}</span></button>
              <button type="button" title="Forget it" aria-label={`Forget ${s}`} onClick={() => keep(saved.filter((x) => x !== s))} className="shrink-0 rounded p-1 text-muted hover:text-danger"><Icon.Close size={12} /></button>
            </div>
          ))}
          {saved.length === 0 && <div className="px-2.5 py-1.5 text-xs text-muted">None saved for this cluster.</div>}
          <MenuRule />
          <button type="button" role="menuitem" className={menuItem} disabled={!q || saved.includes(q) || parsed.errors.length > 0} onClick={() => { keep([q, ...saved]); setMenu(null) }}><Star />Save this query</button>
        </Menu>
      )}
    </div>
  )
}

const Star = ({ on }) => (
  <svg width="13" height="13" viewBox="0 0 24 24" fill={on ? 'currentColor' : 'none'} stroke="currentColor" strokeWidth="1.8" strokeLinejoin="round" aria-hidden="true"><path d="m12 3.5 2.6 5.4 5.9.8-4.3 4.1 1 5.9L12 16.9l-5.2 2.8 1-5.9-4.3-4.1 5.9-.8z" /></svg>
)

// KindChips filters by kind, the way the state chips do by state: they write the query line, so they
// work in every view. The kinds on the board come first; the folded ones are counted and listed on
// request, so forty kinds of a capture do not take four rows.
export function KindChips({ ctx }) {
  const [all, setAll] = useState(false)
  const kinds = ctx.board?.kinds || []
  const { query, setQuery, model, now } = ctx
  const parsed = useMemo(() => parseQuery(query), [query])
  const picked = useMemo(() => new Set(termOf(parsed, 'kind')), [parsed])
  // Each chip counts what it would show: the rest of the line applies, the kinds do not.
  const counts = useMemo(() => { const f = matcher(parsed, model, now, 'kind'); return countKinds(model.objects.filter(f)) }, [parsed, model, now])
  const line = useRef(null)
  const [more, setMore] = useState(false) // chips past the right end of the line
  useEffect(() => {
    const el = line.current
    if (!el) { setMore(false); return undefined }
    const look = () => setMore(el.scrollLeft + el.clientWidth < el.scrollWidth - 2)
    look()
    const ro = new ResizeObserver(look)
    ro.observe(el)
    el.addEventListener('scroll', look, { passive: true })
    return () => { ro.disconnect(); el.removeEventListener('scroll', look) }
  }, [all, kinds, ctx.hidden])
  if (!kinds.length) return null
  const isOn = (k) => picked.has(k.toLowerCase())
  const on = kinds.filter((k) => !ctx.hidden.has(k) || isOn(k))
  const off = kinds.filter((k) => ctx.hidden.has(k) && !isOn(k))
  const btn = (k, hid) => (
    <button key={k} type="button" aria-pressed={isOn(k)} title={`${isOn(k) ? 'Do not ask for' : 'Show only'} ${k} objects. Several can be on. Shift-click ${hid ? 'keeps this kind on the board' : 'folds this kind away'}.`}
      onClick={(e) => (e.shiftKey ? ctx.toggleKind(k) : setQuery(toggleKind(query, k)))}
      className={`whitespace-nowrap rounded-full border px-2 py-0.5 text-[11px] ${isOn(k) ? 'border-primary bg-primary/15 font-medium text-primary' : hid ? 'border-dashed text-muted hover:bg-surface2' : `border-border bg-surface hover:bg-surface2 ${counts.get(k) ? 'text-fg' : 'text-muted'}`}`}>{`${k} ${counts.get(k) ?? 0}`}</button>
  )
  return (
    <div role="group" aria-label="Kinds" className={`flex min-w-0 items-center gap-1 ${all ? 'flex-wrap' : ''}`}>
      {picked.size > 0 && <button type="button" onClick={() => setQuery(setTerm(query, 'kind', []))} className="shrink-0 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] text-primary hover:underline">All kinds</button>}
      {/* One line: the board needs the height more. What does not fit scrolls. */}
      {all ? on.map((k) => btn(k, false)) : <div ref={line} className={`flex min-w-0 items-center gap-1 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden ${more ? '[mask-image:linear-gradient(to_right,#000_calc(100%-2rem),transparent)]' : ''}`}>{on.map((k) => btn(k, false))}</div>}
      {all && off.map((k) => btn(k, true))}
      {(off.length > 0 || more || all) && <button type="button" aria-expanded={all} onClick={() => setAll((v) => !v)} className="shrink-0 whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] text-primary hover:underline">{all ? 'One line' : off.length > 0 ? `${off.length} folded` : 'All of them'}</button>}
      {all && off.length > 0 && <button type="button" onClick={ctx.showAllKinds} className="whitespace-nowrap rounded-full px-2 py-0.5 text-[11px] text-primary hover:underline">Unfold them all</button>}
      {ctx.moreKinds}
    </div>
  )
}
