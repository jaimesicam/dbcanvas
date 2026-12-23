import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Panel } from '../../components/DebugPanel.jsx'
import { inputCls } from '../../components/ui.jsx'
import { cutMatches } from '../../lib/k8sLogs.js'
import { searchRe, baseName, dirName } from '../../lib/opdFind.js'
import { useSourceApi, useDeps, useLoad, LongList, moveIn, Failed, Choice } from './findBits.jsx'

// SearchPane: text or a regular expression, in the operator's code or in its dependencies', by file.
// The arrows walk the hits from the field itself, Enter opens one.
//
//   ctx, q (what to look for, from elsewhere), focus (a number: a new one puts the cursor in the field)

const ROW = 22
const kept = new Map() // the last search of each operator, while the page lives

// inView cuts the start of a line whose hit would be out of sight in a narrow column.
export function inView(text, re) {
  if (!re) return text
  const at = text.search(new RegExp(re.source, re.flags.replace('g', '')))
  return at > 14 ? `…${text.slice(at - 10)}` : text
}

export default function SearchPane({ ctx, q: asked, focus = 0, className = 'min-h-[260px] flex-1' }) {
  const src = ctx.src
  const api = useSourceApi(ctx)
  const [s, setS] = useState(() => ({ q: '', re: false, where: 'own', ...kept.get(src), ...(asked ? { q: asked } : {}) }))
  const [shut, setShut] = useState(() => new Set())
  const [at, setAt] = useState(0)
  const [opened, setOpened] = useState('')
  const field = useRef(null)
  useEffect(() => { kept.set(src, s) }, [src, s])
  useEffect(() => { if (asked) setS((x) => ({ ...x, q: asked })) }, [asked])
  useEffect(() => { field.current?.focus(); field.current?.select() }, [focus])

  const q = s.q.trim() ? s.q : ''
  const { re, why } = useMemo(() => searchRe(q, s.re), [q, s.re])
  const short = q.trim().length === 1
  const r = useLoad(api && q && !short && !why ? () => api.search(q, { re: s.re, where: s.where }) : null, [api, q, s.re, s.where, why], { wait: 220, fresh: `${src} ${s.where}` })
  useEffect(() => { setAt(0); setShut(new Set()); setOpened('') }, [q, s.re, s.where, src])

  const deps = useDeps(ctx, r.retry)
  const files = r.data?.files || []
  const rows = useMemo(() => files.flatMap((f) => [
    { id: f.path, path: f.path, count: f.hits.length, head: true, open: !shut.has(f.path) },
    ...(shut.has(f.path) ? [] : f.hits.map((h, i) => ({ ...h, id: `${f.path}:${h.line}:${i}`, path: f.path }))),
  ]), [r.data, shut]) // eslint-disable-line react-hooks/exhaustive-deps
  const cur = Math.min(at, rows.length - 1)
  const fold = (path, to) => setShut((x) => { const n = new Set(x); if (to) n.add(path); else n.delete(path); return n })
  const act = (i) => {
    const row = rows[i]
    if (!row) return
    setAt(i)
    if (row.head) fold(row.path, row.open); else { setOpened(row.id); ctx.goto({ file: row.path, line: row.line }) }
  }
  // Up and down go from hit to hit; the file names are for the mouse and for Left and Right.
  const walk = (dir) => { let i = cur; do i += dir; while (rows[i]?.head && rows[i].open); return rows[i] ? i : cur }
  const key = (e) => {
    if (!rows.length || e.ctrlKey || e.metaKey) return
    const inField = e.target === field.current
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); setAt(cur === 0 && e.key === 'ArrowDown' && rows[0].head && rows[0].open ? 1 : walk(e.key === 'ArrowDown' ? 1 : -1)) }
    else if (e.key === 'Enter' && !e.nativeEvent?.isComposing) { e.preventDefault(); act(cur === 0 && rows[0].open ? 1 : cur) }
    else if (e.key === 'PageDown' || e.key === 'PageUp' || (!inField && (e.key === 'Home' || e.key === 'End'))) { e.preventDefault(); setAt(moveIn(e.key, cur, rows.length)) }
    else if (!inField && e.key === 'ArrowLeft') { e.preventDefault(); const p = rows[cur].path; fold(p, true); setAt(rows.findIndex((x) => x.id === p)) }
    else if (!inField && e.key === 'ArrowRight') { e.preventDefault(); fold(rows[cur].path, false) }
  }

  const draw = (row, i) => (row.head ? (
    <div key={row.id} id={`hit-${i}`} role="treeitem" aria-level={1} aria-expanded={row.open} aria-selected={i === cur} onClick={() => act(i)} title={row.path} style={{ height: ROW }}
      className={`flex cursor-pointer items-center gap-1 px-2 text-[11px] ${i === cur ? 'bg-surface2' : 'hover:bg-surface2'}`}>
      <Icon.Chevron size={12} className={`shrink-0 text-muted transition-transform ${row.open ? '' : '-rotate-90'}`} />
      <span className="shrink-0 font-mono font-semibold text-fg">{baseName(row.path)}</span>
      <span className="min-w-0 truncate font-mono text-[10px] text-muted">{dirName(row.path)}</span>
      <span className="ml-auto shrink-0 pl-1 text-[10px] text-muted">{row.count}</span>
    </div>
  ) : (
    <div key={row.id} id={`hit-${i}`} role="treeitem" aria-level={2} aria-selected={i === cur} onClick={() => act(i)} title={row.text.trim()} style={{ height: ROW }}
      className={`flex cursor-pointer items-center gap-2 pl-6 pr-2 font-mono text-[11px] ${i === cur ? 'bg-primary/15' : 'hover:bg-surface2'}`}>
      <span className={`w-9 shrink-0 text-right text-[10px] ${opened === row.id ? 'font-semibold text-primary' : 'text-muted'}`}>{row.line}</span>
      <span className="min-w-0 truncate whitespace-pre text-fg">{cutMatches(inView(row.text.trim(), re), { re }).map((p, k) => (p.hit ? <mark key={k} className="rounded-sm bg-warning/35 text-fg">{p.text}</mark> : p.text))}</span>
    </div>
  ))

  const n = r.data?.shown || 0
  const says = why ? `Not a regular expression: ${why}` : short ? 'Type at least two characters.' : !q ? '' : r.busy ? 'Searching…'
    : r.data ? (n ? `${r.data.cut ? `The first ${n.toLocaleString('en')}` : n.toLocaleString('en')} ${n === 1 ? 'hit' : 'hits'} in ${files.length.toLocaleString('en')} ${files.length === 1 ? 'file' : 'files'}${r.data.cut ? '. Narrow the search to see the rest.' : ''}` : 'Nothing found.') : ''
  return (
    <Panel id="search" title="Search in source" className={className} bodyClass="flex min-h-0 flex-1 flex-col">
      <div onKeyDown={key} className="flex min-h-0 flex-1 flex-col">
        <div className="shrink-0 space-y-1.5 border-b px-3 py-2">
          <div className="flex items-center gap-1.5">
            <input ref={field} aria-label="Search in source" aria-controls="opd-hits" aria-activedescendant={rows.length ? `hit-${cur}` : undefined} className={`${inputCls} h-7 !py-0 font-mono !text-xs`} value={s.q}
              placeholder={s.re ? 'errors\\.Wrap.*pod' : 'Text in the source'} onChange={(e) => setS({ ...s, q: e.target.value })} />
            <button type="button" aria-pressed={s.re} aria-label="Regular expression" title="Regular expression (Go’s own kind). Text is found in any case, an expression as it is written." onClick={() => setS({ ...s, re: !s.re })}
              className={`h-7 shrink-0 rounded-lg border px-2 font-mono text-xs ${s.re ? 'border-primary bg-primary/15 font-semibold text-primary' : 'text-muted hover:text-fg'}`}>.*</button>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Choice label="Where to search" value={s.where} onChange={(where) => setS({ ...s, where })} options={[['own', 'Operator', 'The operator’s own code'], ['deps', 'Dependencies', 'Its libraries and the Go library']]} />
            <span role="status" className={`min-w-0 text-[11px] ${why ? 'text-danger' : 'text-muted'}`}>{says}</span>
          </div>
        </div>
        {deps.missing(r.error) ? <p role="status" className="px-3 py-2 text-xs text-muted">{deps.says} {!deps.adding && <button type="button" onClick={deps.add} className="text-primary hover:underline">{deps.word}</button>}</p>
          : r.error ? <Failed what="The search failed:" error={r.error} onRetry={r.retry} />
          : rows.length > 0 ? <LongList rows={rows} rowH={ROW} draw={draw} at={cur} className="py-1 outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary/40" box={{ id: 'opd-hits', role: 'tree', 'aria-label': 'Hits by file', tabIndex: 0, 'aria-activedescendant': `hit-${cur}` }} />
            : !q && <p className="px-3 py-3 text-xs text-muted">Find a message, a field or a call. ↑ and ↓ walk the hits, Enter opens one.</p>}
      </div>
    </Panel>
  )
}
