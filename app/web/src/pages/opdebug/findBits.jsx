import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../../components/Icons.jsx'
import { usePageVisible } from '../../lib/usePolling.jsx'
import { sourceApi, pieces, placeMarker, whyNoMarkers, windowOf } from '../../lib/opdFind.js'

// What the panels that find code share: a request with its three states, a long list, a dialog, and
// the two things to do with a place in the code.

export const useSourceApi = (ctx) => useMemo(() => (ctx.api ? sourceApi(ctx.api, ctx.target?.operatorVer || '') : null), [ctx.api, ctx.target?.operatorVer])

// useLoad runs ask() when a dependency changes. The last answer stays on screen while the next is
// on its way (`busy`), unless `fresh` says that it is about something else. ask null: nothing to ask.
export function useLoad(ask, deps, { wait = 0, fresh = '' } = {}) {
  const [v, setV] = useState({ data: null, error: '', busy: !!ask, fresh })
  const [again, setAgain] = useState(0)
  useEffect(() => {
    if (!ask) { setV({ data: null, error: '', busy: false, fresh }); return undefined }
    let live = true
    setV((x) => ({ data: x.fresh === fresh ? x.data : null, error: '', busy: true, fresh }))
    const t = setTimeout(() => {
      Promise.resolve().then(ask).then((data) => { if (live) setV({ data, error: '', busy: false, fresh }) })
        .catch((e) => { if (live) setV({ data: null, error: e.message, busy: false, fresh }) })
    }, wait)
    return () => { live = false; clearTimeout(t) }
  }, [...deps, again]) // eslint-disable-line react-hooks/exhaustive-deps
  // For the one drawing after `fresh` changes, what is held is still about the last thing.
  const now = v.fresh === fresh ? v : { data: null, error: '', busy: !!ask }
  return { ...now, retry: useCallback(() => setAgain((n) => n + 1), []) }
}

export const Failed = ({ error, what, onRetry }) => (
  <p role="alert" className="px-3 py-2 text-xs text-danger">{what} {error} {onRetry && <button type="button" onClick={onRetry} className="ml-1 text-primary hover:underline">Try again</button>}</p>
)

// useDeps adds the source of the operator's dependencies to a cluster that was made debuggable before
// it was kept there. The operator is not restarted for it. missing(error) says whether that is why.
export function useDeps(ctx, done) {
  const [adding, setAdding] = useState(false)
  const end = useRef(done)
  end.current = done
  const live = useRef(true)
  useEffect(() => { live.current = true; return () => { live.current = false } }, [])
  const missing = (error) => /dependencies is not on this cluster/.test(error || '')
  const add = async () => {
    if (ctx.target?.level !== 'step') { ctx.openMake?.(); return }
    setAdding(true)
    try {
      let m = await ctx.api.make()
      while (live.current && m?.making) { await new Promise((r) => { setTimeout(r, 2000) }); m = await ctx.api.makeProgress() }
      if (m?.status === 'failed') throw new Error(m.error || 'The source could not be added.')
      if (live.current) end.current?.()
    } catch (e) { ctx.notify?.(e.message, 'danger') } finally { if (live.current) setAdding(false) }
  }
  return { missing, add, adding, says: adding ? 'Adding the source of its dependencies. The operator runs on…' : 'The source of its dependencies is not on this cluster yet.', word: ctx.target?.level === 'step' ? 'Add it' : 'Make debuggable' }
}

export const Lit = ({ text, hits }) => pieces(text, hits).map((p, i) => (p.hit ? <mark key={i} className="bg-transparent font-semibold text-primary underline decoration-primary/50 underline-offset-2">{p.text}</mark> : <span key={i}>{p.text}</span>))

const small = 'inline-flex h-6 shrink-0 items-center gap-1 rounded-md px-1.5 text-[11px] text-muted transition hover:bg-surface2 hover:text-fg disabled:opacity-40 disabled:hover:bg-transparent'
export const smallBtn = small

// PlaceButtons: trace a place, or stop there.
export function PlaceButtons({ ctx, marker, name, words = 'it', tab = 0, short = false }) {
  const [busy, setBusy] = useState(false)
  const why = whyNoMarkers(ctx)
  const put = async (e, kind) => { e.stopPropagation(); setBusy(true); try { await placeMarker(ctx, marker(kind), name) } finally { setBusy(false) } }
  return (
    <span className="inline-flex shrink-0">
      <button type="button" tabIndex={tab} disabled={busy || !!why} onClick={(e) => put(e, 'trace')} className={small} aria-label={`Trace ${name}`}
        title={why || `Trace ${words}: record every time it is reached, and let the operator run on`}><span aria-hidden="true" className="text-primary">◇</span>{short ? 'Trace' : 'Trace here'}</button>
      <button type="button" tabIndex={tab} disabled={busy || !!why} onClick={(e) => put(e, 'stop')} className={small} aria-label={`Stop at ${name}`}
        title={why || `Stop at ${words}: the operator halts there, and manages nothing until you continue`}><span aria-hidden="true" className="text-danger">●</span>{short ? 'Stop' : 'Stop here'}</button>
    </span>
  )
}

// LongList draws the rows in view of a long list with rows of one height.
//   rows, rowH, draw(row, i)     the row's own element carries its role
//   at                           the row to keep in view; it scrolls only when that changes
//   box                          the props of the scroller (role, onKeyDown, …)
export function LongList({ rows, rowH, draw, at = -1, center = 0, box = {}, className = '', boxRef }) {
  const own = useRef(null)
  const ref = boxRef || own
  const [view, setView] = useState({ top: 0, height: 600 })
  useLayoutEffect(() => {
    const el = ref.current
    const read = () => setView((v) => (v.height === el.clientHeight ? v : { ...v, height: el.clientHeight }))
    read()
    const ro = new ResizeObserver(read)
    ro.observe(el)
    return () => ro.disconnect()
  }, [ref])
  useLayoutEffect(() => {
    const el = ref.current
    if (!el || at < 0 || !el.clientHeight) return
    const y = at * rowH
    if (y < el.scrollTop) el.scrollTop = y
    else if (y + rowH > el.scrollTop + el.clientHeight) el.scrollTop = y + rowH - el.clientHeight
  }, [at, rowH, ref])
  // Something asked for this row (a file was opened elsewhere): bring it to the middle when it is out of view.
  useLayoutEffect(() => {
    const el = ref.current
    if (!el || !center || at < 0) return
    const y = at * rowH
    if (y < el.scrollTop + rowH || y > el.scrollTop + el.clientHeight - 2 * rowH) el.scrollTop = y - el.clientHeight / 2
  }, [center]) // eslint-disable-line react-hooks/exhaustive-deps
  const { from, to } = windowOf(rows.length, view.top, view.height, rowH)
  return (
    <div ref={ref} {...box} onScroll={(e) => { const top = e.currentTarget.scrollTop; setView((v) => ({ ...v, top })) }} className={`min-h-0 flex-1 overflow-auto ${className}`}>
      <div role="presentation" style={{ height: rows.length * rowH, position: 'relative' }}>
        <div role="presentation" style={{ transform: `translateY(${from * rowH}px)` }}>{rows.slice(from, to).map((r, i) => draw(r, from + i))}</div>
      </div>
    </div>
  )
}

// moveIn is where a key of a list goes: arrows, a page, the ends. -1 when the key is not one of them.
export function moveIn(key, at, count, page = 12) {
  const to = { ArrowDown: at + 1, ArrowUp: at - 1, PageDown: at + page, PageUp: at - page, Home: 0, End: count - 1 }[key]
  return to === undefined || !count ? -1 : Math.max(0, Math.min(count - 1, to))
}

// Overlay is a dialog over the page. Escape or a press outside closes it, Tab stays inside, and the
// focus goes back to where it was.
// A page that is left stays mounted: its dialog must not lie over the next one.
export function Overlay(props) {
  return usePageVisible() ? <OverlayBox {...props} /> : null
}

function OverlayBox({ label, onClose, wide = 'max-w-2xl', children, top = 'pt-[10vh]' }) {
  const ref = useRef(null)
  const close = useRef(onClose)
  close.current = onClose
  useEffect(() => {
    const back = document.activeElement
    if (!ref.current?.contains(back)) (ref.current?.querySelector('[data-first]') || ref.current)?.focus()
    const key = (e) => {
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close.current() }
      if (e.key !== 'Tab') return
      const all = [...ref.current.querySelectorAll('button, input, select, textarea, a[href], [tabindex="0"]')].filter((x) => !x.disabled && x.tabIndex >= 0 && x.offsetParent)
      if (!all.length) return
      const first = all[0]
      const last = all[all.length - 1]
      if (!ref.current.contains(document.activeElement) || (e.shiftKey && document.activeElement === first)) { e.preventDefault(); last.focus() } else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus() }
    }
    addEventListener('keydown', key, true)
    return () => { removeEventListener('keydown', key, true); back?.focus?.({ preventScroll: true }) }
  }, [])
  const box = (
    <div className={`fixed inset-0 z-[60] flex items-start justify-center bg-black/40 px-4 ${top}`} onMouseDown={(e) => { if (e.target === e.currentTarget) onClose() }}>
      <div ref={ref} role="dialog" aria-modal="true" aria-label={label} tabIndex={-1} className={`flex max-h-[80vh] w-full flex-col overflow-hidden rounded-2xl border bg-surface shadow-2xl outline-none ${wide}`}>{children}</div>
    </div>
  )
  return typeof document === 'undefined' ? box : createPortal(box, document.body)
}

export const CloseButton = ({ onClose }) => <button type="button" aria-label="Close" title="Close (Esc)" onClick={onClose} className="shrink-0 rounded-md p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Close size={14} /></button>

// Choice is a small set of buttons where one is on.
export function Choice({ label, value, onChange, options }) {
  return (
    <span role="group" aria-label={label} className="inline-flex shrink-0 rounded-lg border bg-bg p-0.5">
      {options.map(([id, text, title]) => (
        <button key={id} type="button" aria-pressed={value === id} title={title} onClick={() => onChange(id)}
          className={`h-6 rounded-md px-2 text-[11px] ${value === id ? 'bg-primary/15 font-semibold text-primary' : 'text-muted hover:text-fg'}`}>{text}</button>
      ))}
    </span>
  )
}
export const Key = ({ children }) => <kbd className="rounded border bg-surface2 px-1 font-sans text-[10px] text-muted">{children}</kbd>
