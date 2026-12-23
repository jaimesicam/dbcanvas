import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { inputCls } from '../../components/ui.jsx'
import { finder, matchRows, stepMatch } from '../../lib/k8sLogs.js'

// Small parts the stream and the pane's Logs tab share.

export const tick = 'inline-flex items-center gap-1.5 whitespace-nowrap text-xs text-muted'
export const chip = (on) => `inline-flex h-7 items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 text-xs transition ${on ? 'border-primary/40 bg-primary/12 text-fg' : 'bg-surface text-muted hover:text-fg'}`
export const small = 'inline-flex h-7 items-center gap-1.5 whitespace-nowrap rounded-lg border bg-surface px-2.5 text-xs text-fg hover:bg-surface2 disabled:opacity-50'

export function Spin({ label = 'Reading' }) {
  return <span role="status" aria-label={label} className="h-3 w-3 shrink-0 animate-spin rounded-full border-2 border-surface2 border-t-primary" />
}

export function CopyText({ text, title = 'Copy', label = '' }) {
  const [done, setDone] = useState(false)
  useEffect(() => {
    if (!done) return undefined
    const t = setTimeout(() => setDone(false), 1200)
    return () => clearTimeout(t)
  }, [done])
  return (
    <button type="button" title={title} aria-label={title} disabled={!text} className={label ? small : 'shrink-0 rounded p-1 text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40'}
      onClick={async () => { try { await navigator.clipboard.writeText(text); setDone(true) } catch { /* no clipboard here */ } }}>
      {done ? <Icon.Check size={13} /> : <Icon.Copy size={13} />}{label && (done ? 'Copied' : label)}
    </button>
  )
}

// useSearch is a search over the rows on screen: what it finds, which one is current, and the
// steps between them. beyond(dir) is asked when there is no further one on screen.
export function useSearch(rows, json, { onRow, beyond }) {
  const [query, setQuery] = useState('')
  const [current, setCurrent] = useState('')
  const find = useMemo(() => finder(query), [query])
  const hits = useMemo(() => matchRows(rows, find, json), [rows, find, json])
  const at = current ? hits.findIndex((i) => rows[i].id === current) : -1
  const step = (dir, from) => {
    if (!find?.re) return
    const here = at >= 0 ? hits[at] : from >= 0 ? from - (dir > 0 ? 1 : -1) : dir > 0 ? -1 : rows.length
    const next = stepMatch(hits, here, dir)
    if (next < 0) {
      if (beyond) { beyond(dir); return }
      if (!hits.length) return
      const round = dir > 0 ? hits[0] : hits[hits.length - 1]
      setCurrent(rows[round].id); onRow?.(rows[round], round)
      return
    }
    setCurrent(rows[next].id)
    onRow?.(rows[next], next)
  }
  return { query, setQuery: (q) => { setQuery(q); setCurrent('') }, find, hits, at, current: at >= 0 ? current : '', setCurrent, step }
}

export function SearchBox({ search, busy, note, inputRef, from, className = 'w-56' }) {
  const own = useRef(null)
  const ref = inputRef || own
  const { query, setQuery, find, hits, at, step } = search
  const go = (dir) => step(dir, from?.() ?? -1)
  return (
    <div className="flex items-center gap-1">
      <span className="relative">
        <Icon.Search size={13} className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 text-muted" />
        <input ref={ref} type="search" value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search" aria-label="Search the lines"
          title="Plain words, or /a regular expression/. Enter goes to the next match, Shift+Enter to the one before."
          onKeyDown={(e) => {
            if (e.key === 'Enter') { e.preventDefault(); go(e.shiftKey ? -1 : 1) }
            if (e.key === 'Escape' && query) { e.preventDefault(); e.stopPropagation(); setQuery('') }
          }}
          className={`${inputCls} ${className} py-1 pl-7 pr-2 font-mono text-xs`} />
      </span>
      {query.trim() && (
        <>
          <span role="status" className={`whitespace-nowrap text-[11px] ${find?.bad ? 'text-danger' : 'text-muted'}`}>
            {find?.bad ? 'Not a valid expression' : note || (at >= 0 ? `${at + 1} of ${hits.length.toLocaleString('en-US')}` : hits.length ? `${hits.length.toLocaleString('en-US')} here` : 'None here')}
          </span>
          {busy && <Spin label="Searching" />}
          <button type="button" title="Match before (Shift+Enter)" aria-label="Match before" disabled={!find?.re} onClick={() => go(-1)} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40"><Icon.Chevron size={13} style={{ transform: 'rotate(180deg)' }} /></button>
          <button type="button" title="Next match (Enter)" aria-label="Next match" disabled={!find?.re} onClick={() => go(1)} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40"><Icon.Chevron size={13} /></button>
        </>
      )}
    </div>
  )
}

// useInView moves a popover sideways until all of it is in the window.
export function useInView(open) {
  const ref = useRef(null)
  useLayoutEffect(() => {
    const el = ref.current
    if (!open || !el) return
    el.style.transform = ''
    const r = el.getBoundingClientRect()
    const by = Math.max(8 - r.left, Math.min(0, document.documentElement.clientWidth - 8 - r.right))
    if (by) el.style.transform = `translateX(${by}px)`
  }, [open])
  return ref
}

// usePersisted is a reading preference this browser remembers.
export function usePersisted(key, initial) {
  const [v, setV] = useState(() => { try { const s = localStorage.getItem(key); return s === null ? initial : JSON.parse(s) } catch { return initial } })
  return [v, (x) => { setV(x); try { localStorage.setItem(key, JSON.stringify(x)) } catch { /* private mode */ } }]
}

// useOutside closes a popover on a press outside it.
export function useOutside(ref, open, close) {
  useEffect(() => {
    if (!open) return undefined
    const down = (e) => { if (!ref.current?.contains(e.target)) close() }
    addEventListener('pointerdown', down, true)
    return () => removeEventListener('pointerdown', down, true)
  }, [open]) // eslint-disable-line react-hooks/exhaustive-deps
}
