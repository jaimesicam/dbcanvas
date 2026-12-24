import { useEffect, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { inputCls } from '../../components/ui.jsx'
import { count, findFor, n0, nextHit, refText, sizeText, wordsOf } from '../../lib/opsFind.js'
import FileLines from './FileLines.jsx'
import { Failed, Nothing, ObjLink, Waiting, linkCls, mono } from './bits.jsx'
import useTab from './useTab.js'

// FileDrawer: a file of the archive as it was written, masked, by the lines in view.
//   { ctx, path, line, n, active }    in the drawer: opens at line; a new n shows it again
// FileView is the same without the drawer's frame, for the Files tab, an object's YAML and its logs.

export const tool = 'inline-flex h-7 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-lg border bg-surface px-2 text-xs text-fg hover:bg-surface2 disabled:opacity-50'

// readLines fetches lines whole, for the clipboard.
export async function readLines(api, path, from, to) {
  const out = []
  for (let at = from; at <= to;) {
    const r = await api.get('file', { path, from: at, n: Math.min(2000, to - at + 1), whole: true })
    if (!r.rows.length) break
    out.push(...r.rows.map((x) => x.t))
    at += r.rows.length
  }
  return out.join('\n')
}

export function useFind(ctx, path, first, last, start = '') {
  const [q, setQ] = useState(start)
  const [got, setGot] = useState({ q: '', hits: [], total: 0, error: '' })
  useEffect(() => {
    const want = q.trim()
    if (!want) { setGot({ q: '', hits: [], total: 0, error: '' }); return undefined }
    const stop = new AbortController()
    const t = setTimeout(() => ctx.api.get('file', { path, q: want, from: 1, n: 1, in: first, to: last }, stop.signal)
      .then((r) => setGot({ q: want, hits: r.hits || [], total: r.total || 0, more: r.more, error: '' }))
      .catch((e) => { if (!stop.signal.aborted) setGot({ q: want, hits: [], total: 0, error: e.message }) }), 220)
    return () => { clearTimeout(t); stop.abort() }
  }, [q, path, first, last, ctx.src]) // eslint-disable-line react-hooks/exhaustive-deps
  return { q, setQ, ...got, asked: got.q, waiting: q.trim() !== got.q }
}

export function FindBox({ find, line, onGo, what = 'this file' }) {
  const { q, setQ, hits, total, waiting, error } = find
  // Enter pressed while it still looks goes there once it has found.
  const asked = useRef(0)
  const go = (by) => { if (waiting) { asked.current = by; return } const n = nextHit(hits, line, by); if (n) onGo(n) }
  useEffect(() => { if (!waiting && asked.current) { const by = asked.current; asked.current = 0; go(by) } }, [waiting]) // eslint-disable-line react-hooks/exhaustive-deps
  const i = hits.indexOf(line)
  return (
    <span className="inline-flex items-center gap-1">
      <span className="relative">
        <Icon.Search size={13} aria-hidden="true" className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 text-muted" />
        <input type="search" value={q} onChange={(e) => setQ(e.target.value)} aria-label={`Find in ${what}`} placeholder="Find" title="Words that stand on one line, or a phrase in quotes. Enter goes to the next, Shift+Enter to the one before."
          onKeyDown={(e) => { if (e.key === 'Enter') { e.preventDefault(); go(e.shiftKey ? -1 : 1) } else if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); if (q) setQ(''); else e.currentTarget.blur() } }} className={`${inputCls} h-7 w-40 py-0 pl-7 pr-1.5 text-xs`} />
      </span>
      {q.trim() && <>
        <span role="status" className="whitespace-nowrap text-[11px] text-muted">{error || (waiting ? 'Looking…' : !total ? 'None' : i >= 0 && !find.more ? `${n0(i + 1)} of ${n0(total)}` : count(total, 'line'))}</span>
        <button type="button" className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40" disabled={!hits.length} title="The one before (Shift+Enter)" aria-label="The one before" onClick={() => go(-1)}><Icon.Chevron size={13} className="rotate-180" /></button>
        <button type="button" className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40" disabled={!hits.length} title="The next one (Enter)" aria-label="The next one" onClick={() => go(1)}><Icon.Chevron size={13} /></button>
      </>}
    </span>
  )
}

function GoTo({ first, last, onGo }) {
  const [v, setV] = useState('')
  return (
    <form onSubmit={(e) => { e.preventDefault(); const n = Number(v); if (n) onGo(Math.max(first, Math.min(last, n))); setV('') }}>
      <input inputMode="numeric" value={v} onChange={(e) => setV(e.target.value.replace(/\D/g, ''))} aria-label={`Go to a line, ${first} to ${last}`} placeholder="Line" className={`${inputCls} h-7 w-16 py-0 text-xs`} />
    </form>
  )
}

// The marked line in full: long lines of a log are cut in the list, and never wrap there.
function Marked({ ctx, path, range, lines }) {
  const [full, setFull] = useState({ key: '', text: '' })
  const [a, b] = range
  const key = `${path}:${a}`
  useEffect(() => {
    if (a !== b) return undefined
    let on = true
    ctx.api.get('file', { path, from: a, n: 1, whole: true }).then((r) => { if (on) setFull({ key, text: r.rows[0]?.t || '', said: r.rows[0]?.said }) }, () => {})
    return () => { on = false }
  }, [key, a === b]) // eslint-disable-line react-hooks/exhaustive-deps
  const n = b - a + 1
  const copy = async () => { try { await ctx.copy(n === 1 && full.key === key ? full.text : await readLines(ctx.api, path, a, b), n === 1 ? 'The line is copied.' : `${count(n, 'line')} copied.`) } catch (e) { ctx.notify(`Not copied: ${e.message}`, 'danger') } }
  return (
    <div className="shrink-0 border-t bg-surface px-3 py-2">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        <span className="font-medium">{n === 1 ? `Line ${n0(a)}` : `Lines ${n0(a)} to ${n0(b)}`}</span>
        <span className="text-muted">of {n0(lines)}{n === 1 && full.key === key && full.said ? ` · ${full.said}` : ''}</span>
        <span className="flex-1" />
        <button type="button" className={tool} onClick={copy}><Icon.Copy size={12} aria-hidden="true" />{n === 1 ? 'Copy the line' : 'Copy the lines'}</button>
        <button type="button" className={tool} title="The file's name and the line, for a note" onClick={() => ctx.copy(`${path}:${a}`, 'The place is copied.')}>Copy the place</button>
      </div>
      {n === 1 && full.key === key && full.text.length > 90 && <p tabIndex={0} aria-label="The whole line" className={`${mono} mt-1.5 max-h-28 overflow-y-auto whitespace-pre-wrap leading-[17px] [overflow-wrap:anywhere]`}>{full.text}</p>}
    </div>
  )
}

// FileView. first and last bound it to a part of the file (an object's YAML). at: { line, n }.
export function FileView({ ctx, path, at, first = 1, last = 0, what, extra, startAtEnd = false, given }) {
  const read = useTab(ctx, 'file', { path, from: 1, n: 1 })
  const head = given || (read.data?.path === path ? read.data : null)
  const end = last || head?.lines || 0
  const [go, setGo] = useState(() => (at?.line ? { line: at.line, n: 1 } : null))
  const [line, setLine] = useState(at?.line || 0)
  const [range, setRange] = useState(at?.line ? [at.line, at.line, at.line] : null)
  const [start] = useState(() => findFor(path))
  const find = useFind(ctx, path, first, last || 0, start)
  const to = (n) => { setGo((g) => ({ line: n, n: (g?.n || 0) + 1 })); setRange([n, n, n]) }
  const came = useRef(false)
  useEffect(() => {
    if (!came.current) { came.current = true; return }
    if (at?.line) to(at.line)
    const q = findFor(path)
    if (q) find.setQ(q)
  }, [at?.line, at?.n]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { if (!at?.line && startAtEnd && end) setGo({ line: end, n: 1 }) }, [startAtEnd, end]) // eslint-disable-line react-hooks/exhaustive-deps
  if (!head) return read.error ? <div className="p-3"><Failed error={read.error} onAgain={read.again} /></div> : <Waiting>Reading the file…</Waiting>
  if (head.binary) return <Nothing>This file is not text, so it is not shown here. It is in the archive, which can be downloaded from the capture&rsquo;s menu.</Nothing>
  if (!end) return <Nothing>This file is empty.</Nothing>
  const outline = first === 1 && !last ? head.objects : []
  const here = outline.filter((o) => o.line <= line && line <= o.end)[0]
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-b px-3 py-2">
        <FindBox find={find} line={line} onGo={to} what={what || path.split('/').pop()} />
        <GoTo first={first} last={end} onGo={to} />
        {head.error > 0 && first === 1 && <button type="button" className={tool} aria-pressed={line === head.error} title={`Line ${n0(head.error)}`} onClick={() => to(head.error)}><span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-danger" />Last error</button>}
        {end - first > 40 && <button type="button" className={tool} onClick={() => to(end)}>End</button>}
        {outline.length > 1 && (
          <select aria-label="Go to an object of this file" value={here ? outline.indexOf(here) : ''} onChange={(e) => to(outline[Number(e.target.value)].line)} className={`${inputCls} h-7 w-44 min-w-0 py-0 text-xs`}>
            {!here && <option value="">{count(outline.length, 'object')}…</option>}
            {outline.map((o, i) => <option key={i} value={i}>{o.obj.name}{o.tone === 'bad' ? ' (failing)' : o.tone === 'warn' ? ' (take note)' : ''}</option>)}
          </select>
        )}
        {here && <ObjLink ctx={ctx} obj={here.obj} className="text-xs">Open the object</ObjLink>}
        {extra}
      </div>
      <FileLines ctx={ctx} path={path} first={first} last={end} wide={head.wide} at={go} words={find.asked ? wordsOf(find.asked) : null} onLine={setLine} range={range} setRange={setRange} />
      {range && <Marked ctx={ctx} path={path} range={range} lines={head.lines} />}
    </div>
  )
}

// WhatFile is what a file holds and what read it, in a line or two.
export function WhatFile({ ctx, file }) {
  return (
    <p className="text-xs text-muted">
      {file.what ? `${file.what[0].toUpperCase()}${file.what.slice(1)}` : 'A file'} · {sizeText(file.size)}{file.lines > 0 ? ` · ${count(file.lines, 'line')}` : ''}
      {file.obj && <> · <ObjLink ctx={ctx} obj={file.obj} kind /></>}
      {' · '}{file.by?.length ? `read by ${file.by.join(', ')}` : `not read. ${file.why || ''}`}
    </p>
  )
}

export default function FileDrawer({ ctx, path, line, n = 1, given }) {
  const read = useTab(ctx, 'file', { path, from: 1, n: 1 })
  const file = given || (read.data?.path === path ? read.data : null)
  const dir = path.split('/').slice(0, -1).join('/')
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="shrink-0 border-b px-4 py-3">
        <h2 className="text-sm font-semibold [overflow-wrap:anywhere]">{dir && <span className="font-normal text-muted">{dir}/</span>}{path.split('/').pop()}</h2>
        {file && <WhatFile ctx={ctx} file={file} />}
        <button type="button" className={`${linkCls} mt-1 text-xs`} onClick={() => ctx.copy(line ? `${path}:${line}` : path, 'The path is copied.')}>Copy the path</button>
      </div>
      <FileView ctx={ctx} path={path} at={{ line, n }} given={given} />
    </div>
  )
}
