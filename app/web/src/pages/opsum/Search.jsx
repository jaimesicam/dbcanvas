import { useEffect, useId, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { inputCls } from '../../components/ui.jsx'
import { count, n0, rememberFind } from '../../lib/opsFind.js'
import { Words } from './FileLines.jsx'
import { Tone, linkCls } from './bits.jsx'

// Search: one field over the names, the YAML, the events, the logs and the files of the capture. "/" comes
// here (data-ops-search). Results open under it, by the kind of what holds them; each line opens at its place.

// stops are the places the arrow keys go through: each hit, then each of its lines.
export function stopsOf(found) {
  const out = []
  for (const g of found?.groups || []) {
    g.hits.forEach((h, i) => {
      out.push({ id: `${g.id}|${i}`, hit: h })
      h.lines.forEach((l) => out.push({ id: `${g.id}|${i}|${l.n}`, hit: h, line: l.n }))
    })
    if (g.total > g.hits.length) out.push({ id: `${g.id}|more`, more: g.id })
  }
  return out
}

const short = (h) => (h.obj ? h.obj.name : h.file)

export function Results({ found, at, onAt, onOpen, onMore, waiting, error, uid }) {
  const box = useRef(null)
  useEffect(() => { if (at) box.current?.querySelector(`[id="${CSS.escape(`${uid}-${at}`)}"]`)?.scrollIntoView?.({ block: 'nearest' }) }, [at, uid])
  if (error) return <p role="alert" className="px-4 py-4 text-xs text-danger">{error}</p>
  if (!found) return <p role="status" className="px-4 py-4 text-xs text-muted">{waiting ? 'Looking…' : 'Words that stand on one line, or a phrase in quotes. "pod pxc-1" finds by kind and name.'}</p>
  const row = (id, on, cls, go, children) => <div key={id} id={`${uid}-${id}`} role="option" aria-selected={on} onMouseMove={() => { if (!on) onAt(id) }} onMouseDown={(e) => e.preventDefault()} onClick={go} className={`cursor-pointer px-4 ${on ? 'bg-primary/12' : ''} ${cls}`}>{children}</div>
  return (
    <div ref={box} aria-busy={waiting}>
      <p role="status" className="border-b px-4 py-2 text-[11px] text-muted">{found.total ? `${n0(found.total)} ${found.total === 1 ? 'place' : 'places'} in ${count(found.files, 'file')}` : `Nothing in ${count(found.files, 'file')} holds ${found.words.length > 1 ? 'all of these on one line' : 'this'}.`}{found.note ? ` ${found.note}` : ''}{waiting ? ' Looking further…' : ''}</p>
      <div role="listbox" id={`${uid}-list`} aria-label="Found">
        {found.groups.map((g) => (
          <div key={g.id} role="group" aria-label={g.label} className="border-b py-1.5 last:border-b-0">
            <p className="px-4 pb-0.5 text-[11px] font-semibold text-muted">{g.label} <span className="font-normal">{n0(g.total)}{g.lines > 0 ? `, ${count(g.lines, 'line')}` : ''}</span></p>
            {g.hits.map((h, i) => {
              const id = `${g.id}|${i}`
              return [
                row(id, at === id, 'flex items-baseline gap-2 py-1 text-xs', () => onOpen(h), <>
                  <span className="min-w-0 flex-1 truncate">{g.id === 'name' && <span className="text-muted">{h.obj.kind} </span>}{h.obj?.ns && <span className="text-muted">{h.obj.ns}/</span>}<b className="font-medium"><Words text={short(h)} words={found.words} /></b>{!g.id.startsWith('yaml') && g.id !== 'name' && h.what && <span className="text-muted"> {h.what}</span>}</span>
                  {h.state && h.state !== '—' && <Tone tone={h.tone}>{h.state}</Tone>}
                  {h.n > h.lines.length && <span className="shrink-0 text-[11px] text-muted">{count(h.n, 'line')}</span>}
                </>),
                ...h.lines.map((l) => row(`${id}|${l.n}`, at === `${id}|${l.n}`, 'flex gap-2 py-0.5 pl-7 font-mono text-[11px]', () => onOpen(h, l.n), <><span className="w-12 shrink-0 text-right text-muted">{l.n}</span><span className="truncate"><Words text={l.t} words={found.words} /></span></>)),
              ]
            })}
            {g.total > g.hits.length && row(`${g.id}|more`, at === `${g.id}|more`, 'py-1 text-xs', () => onMore(g.id), <span className={linkCls}>Show all {n0(g.total)}</span>)}
          </div>
        ))}
      </div>
    </div>
  )
}

export default function Search({ ctx }) {
  const uid = useId()
  const [q, setQ] = useState('')
  const [open, setOpen] = useState(false)
  const [got, setGot] = useState({ q: '', key: '', found: null, error: '' })
  const [group, setGroup] = useState('')
  const [at, setAt] = useState('')
  const box = useRef(null)
  const input = useRef(null)
  const want = q.trim()
  const key = `${ctx.src}|${ctx.cluster}|${want}|${group}`
  const warmed = useRef('')
  useEffect(() => { setGroup(''); setAt('') }, [want, ctx.src, ctx.cluster])
  useEffect(() => {
    if (!open || !want || got.key === key) return undefined
    const stop = new AbortController()
    const t = setTimeout(() => ctx.api.get('search', { q: want, group }, stop.signal)
      .then((found) => setGot({ q: want, key, found, error: '' }))
      .catch((e) => { if (!stop.signal.aborted) setGot({ q: want, key, found: null, error: e.message }) }), group ? 0 : 180)
    return () => { clearTimeout(t); stop.abort() }
  }, [key, open]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!open) return undefined
    const down = (e) => { if (!box.current?.contains(e.target)) setOpen(false) }
    addEventListener('pointerdown', down, true)
    return () => removeEventListener('pointerdown', down, true)
  }, [open])
  const found = want ? got.found : null
  const stops = useMemo(() => stopsOf(found), [found])

  // A line opens the file there. So does a log or a file, at its last hit; an object opens beside the page.
  const openHit = (h, line = 0) => {
    setOpen(false)
    if (!line && h.obj && !h.what) { ctx.openObject(h.obj); return }
    rememberFind(h.file, got.q)
    ctx.openFile(h.file, line || h.line)
  }
  const onFocus = () => {
    setOpen(true)
    if (warmed.current !== ctx.src && ctx.src) { warmed.current = ctx.src; ctx.api.get('search', { q: '' }).catch(() => { warmed.current = '' }) }
  }
  const onKey = (e) => {
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); if (open && want) setOpen(false); else if (q) setQ(''); else { setOpen(false); input.current?.blur() } return }
    const by = { ArrowDown: 1, ArrowUp: -1 }[e.key]
    if (by) {
      e.preventDefault()
      if (!open) { setOpen(true); return }
      if (!stops.length) return
      const i = stops.findIndex((s) => s.id === at)
      setAt(stops[i < 0 ? (by > 0 ? 0 : stops.length - 1) : (i + by + stops.length) % stops.length].id)
    }
    if (e.key === 'Enter') {
      e.preventDefault()
      if (!open) { setOpen(true); return }
      const s = stops.find((x) => x.id === at) || (got.q === want ? stops[0] : null)
      if (s?.more) setGroup(s.more); else if (s) openHit(s.hit, s.line)
    }
  }
  return (
    <div ref={box} className="relative" onBlur={(e) => { if (e.relatedTarget && !box.current?.contains(e.relatedTarget)) setOpen(false) }}>
      <Icon.Search size={13} aria-hidden="true" className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 text-muted" />
      <input ref={input} data-ops-search type="search" role="combobox" aria-expanded={open && !!want} aria-controls={`${uid}-list`} aria-activedescendant={at ? `${uid}-${at}` : undefined} aria-autocomplete="list"
        value={q} onChange={(e) => { setQ(e.target.value); setOpen(true) }} onFocus={onFocus} onClick={() => setOpen(true)} onKeyDown={onKey}
        aria-label="Search the capture" placeholder="Search objects, logs and YAML ( / )" className={`${inputCls} w-64 py-1 pl-7 text-xs`} />
      {open && (
        <div className="absolute right-0 top-full z-40 mt-1 max-h-[min(70vh,640px)] w-[min(760px,92vw)] overflow-y-auto rounded-xl border bg-surface shadow-2xl">
          {group && <button type="button" className={`${linkCls} px-4 pt-2 text-xs`} onMouseDown={(e) => e.preventDefault()} onClick={() => setGroup('')}>Back to everything found</button>}
          <Results found={found} at={at} onAt={setAt} onOpen={openHit} onMore={setGroup} waiting={!!want && got.key !== key} error={want ? got.error : ''} uid={uid} />
        </div>
      )}
    </div>
  )
}
