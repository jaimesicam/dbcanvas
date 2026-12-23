import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Panel } from '../../components/DebugPanel.jsx'
import { inputCls } from '../../components/ui.jsx'
import { buildTree, flatten, foldersOf, filterFiles, pinned, markersIn, readRecent, addRecent, baseName, dirName, placeOf } from '../../lib/opdFind.js'
import { useSourceApi, useDeps, useLoad, LongList, moveIn } from './findBits.jsx'

// SourceTree: the operator's files as folders, and its dependencies' under a second root. Above them,
// always in view, the file it is stopped in, the files with markers and the ones opened last.
//
//   ctx, file      file: the one that is open (the page's own place when not given)
//   onOpen(path, line)   instead of ctx.goto

const ROW = 24
const NONE = [] // one and the same, or the effects below would run at every drawing
const OWN = 'root:own'
const DEPS = 'root:deps'
const kept = new Map() // the folders open in each operator's tree, while the page lives

const SECTION = { stop: 'Stopped here', markers: 'With markers', recent: 'Recent' }

const Counts = ({ m }) => (m ? (
  <span className="ml-auto flex shrink-0 gap-1.5 pl-1 font-sans text-[10px]" aria-label={[m.stops ? `${m.stops} stop${m.stops > 1 ? 's' : ''}` : '', m.traces ? `${m.traces} trace${m.traces > 1 ? 's' : ''}` : ''].filter(Boolean).join(', ')}>
    {m.stops > 0 && <span className="text-danger" title="Stops in this file">● {m.stops}</span>}
    {m.traces > 0 && <span className="text-primary" title="Traces in this file">◇ {m.traces}</span>}
  </span>) : null)

// Pins is the part above the tree.
export function Pins({ list, file, onOpen, onLeave }) {
  if (!list.length) return null
  const key = (e) => {
    const all = [...e.currentTarget.querySelectorAll('button')]
    const i = all.indexOf(document.activeElement)
    if (e.key === 'ArrowDown' && i === all.length - 1) { e.preventDefault(); onLeave?.(); return }
    const to = moveIn(e.key, i, all.length)
    if (to >= 0) { e.preventDefault(); all[to].focus() }
  }
  return (
    <div onKeyDown={key} role="group" aria-label="Files at hand" className="max-h-[40%] shrink-0 overflow-auto border-b pb-1.5">
      {list.map((p, i) => (
        <div key={p.file}>
          {(i === 0 || list[i - 1].section !== p.section) && <p className="px-3 pb-0.5 pt-1.5 text-[10px] font-semibold uppercase tracking-wide text-muted">{SECTION[p.section]}</p>}
          <button type="button" onClick={() => onOpen(p.file, p.line)} title={p.file} aria-current={p.file === file ? 'true' : undefined}
            className={`flex h-6 w-full items-center gap-1.5 px-3 text-left font-mono text-[11px] ${p.file === file ? 'bg-primary/15 text-primary' : 'text-fg hover:bg-surface2'}`}>
            {p.section === 'stop' && <span aria-hidden="true" className="text-warning">▶</span>}
            <span className="shrink-0">{baseName(p.file)}{p.section === 'stop' && p.line ? `:${p.line}` : ''}</span>
            <span className="min-w-0 truncate text-[10px] text-muted">{dirName(p.file)}</span>
            {p.section === 'markers' && <Counts m={p} />}
          </button>
        </div>
      ))}
    </div>
  )
}

export default function SourceTree({ ctx, file: fileProp, onOpen, className = 'min-h-[260px] flex-1' }) {
  const src = ctx.src
  const file = fileProp ?? ctx.file ?? ctx.place?.file ?? ''
  const api = useSourceApi(ctx)
  const [q, setQ] = useState('')
  const [open, setOpen] = useState(() => kept.get(src) || new Set([OWN]))
  const [sel, setSel] = useState('')
  const [center, setCenter] = useState(0)
  const [recent, setRecent] = useState(() => readRecent(src))
  const box = useRef(null)
  const field = useRef(null)
  const was = useRef(src)
  if (was.current !== src) { was.current = src; setOpen(kept.get(src) || new Set([OWN])); setQ(''); setSel(''); setRecent(readRecent(src)) }
  useEffect(() => { kept.set(src, open) }, [src, open])

  const wantDeps = open.has(DEPS)
  const own = useLoad(api && (() => api.files()), [api], { fresh: src })
  const deps = useLoad(api && wantDeps ? () => api.files('deps') : null, [api, wantDeps], { fresh: src })
  const add = useDeps(ctx, deps.retry)
  const ownFiles = own.data || ctx.files || NONE
  const depFiles = deps.data || NONE
  const filtering = !!q.trim()
  const ownShown = useMemo(() => filterFiles(ownFiles, q), [ownFiles, q])
  const depShown = useMemo(() => filterFiles(depFiles, q), [depFiles, q])
  const ownTree = useMemo(() => buildTree(ownShown), [ownShown])
  const depTree = useMemo(() => buildTree(depShown), [depShown])

  // A filter opens every folder; more than a screenful of hits stays readable because only what is in view is drawn.
  const [shut, setShut] = useState(() => new Set())
  useEffect(() => { setShut(new Set()) }, [q])
  const isOpen = (id) => (filtering ? !shut.has(id) : open.has(id))
  const rows = useMemo(() => {
    const out = [{ id: OWN, root: true, dir: true, name: ctx.target?.operatorVer ? `Operator ${ctx.target.operatorVer}` : 'Operator', open: isOpen(OWN), depth: 0, files: ownShown.length }]
    if (isOpen(OWN)) {
      if (own.busy && !ownFiles.length) out.push({ id: 'n1', note: 'Reading the list of files…', depth: 1 })
      else if (own.error) out.push({ id: 'n1', note: `The files could not be listed: ${own.error}`, bad: true, retry: own.retry, depth: 1 })
      else if (!ownShown.length) out.push({ id: 'n1', note: filtering ? 'No file of the operator matches.' : 'No source files.', depth: 1 })
      out.push(...flatten(ownTree, isOpen, 1, OWN))
    }
    const dOpen = wantDeps && isOpen(DEPS)
    out.push({ id: DEPS, root: true, dir: true, name: 'Dependencies and the Go library', open: dOpen, depth: 0, files: wantDeps && deps.data ? depShown.length : undefined })
    if (dOpen) {
      if (deps.busy && !depFiles.length) out.push({ id: 'n2', note: 'Reading the list of files…', depth: 1 })
      else if (add.missing(deps.error)) out.push({ id: 'n2', note: add.says, retry: add.adding ? undefined : add.add, word: add.word, depth: 1 })
      else if (deps.error) out.push({ id: 'n2', note: deps.error, bad: true, retry: deps.retry, depth: 1 })
      else if (!depShown.length) out.push({ id: 'n2', note: filtering ? 'No file of a dependency matches.' : 'Their source was not kept when this operator was built.', depth: 1 })
      out.push(...flatten(depTree, isOpen, 1, DEPS))
    }
    return out
  }, [ownTree, depTree, open, shut, filtering, own.busy, own.error, deps.busy, deps.error, deps.data, wantDeps, add.adding, ctx.target?.operatorVer]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => { if (file) { setRecent(addRecent(src, file)); setSel(file) } }, [src, file])
  // Show the file that is open: its folders open, and the row in view. Once for each file, when the list
  // that holds it is there: a list that arrives later must not pull the reader back.
  const shownFor = useRef('')
  useEffect(() => {
    if (!file || shownFor.current === `${src} ${file}`) return
    const dep = placeOf(file).root !== 'own'
    if (dep && !wantDeps) return // not opened just for this: the list is long
    const trail = foldersOf(buildTree(dep ? depFiles : ownFiles), file)
    if (!trail) return
    shownFor.current = `${src} ${file}`
    setOpen((o) => { const all = [dep ? DEPS : OWN, ...trail]; return all.every((id) => o.has(id)) ? o : new Set([...o, ...all]) })
    setCenter((n) => n + 1)
  }, [src, file, ownFiles, depFiles, wantDeps])

  const markers = ctx.state?.markers
  const counts = useMemo(() => markersIn(markers), [markers])
  const pins = useMemo(() => pinned({ stop: ctx.state?.stop, markers, recent }), [ctx.state?.stop, markers, recent])
  const go = (path, line) => (onOpen ? onOpen(path, line) : ctx.goto({ file: path, line }))
  const toggle = (id, on) => {
    if (id === DEPS && !wantDeps) { setOpen((o) => new Set([...o, DEPS])); return }
    const flip = (s, add) => { const n = new Set(s); if (add) n.add(id); else n.delete(id); return n }
    if (filtering) setShut((s) => flip(s, !on)); else setOpen((o) => flip(o, on))
  }

  const at = Math.max(0, rows.findIndex((r) => r.id === sel))
  const act = (r) => { if (r.note) { r.retry?.(); return } setSel(r.id); if (r.dir) toggle(r.id, !r.open); else go(r.path) }
  const key = (e) => {
    const r = rows[at]
    const to = moveIn(e.key, at, rows.length, Math.max(1, Math.floor((box.current?.clientHeight || 300) / ROW) - 1))
    if (e.ctrlKey || e.metaKey || e.altKey) return
    if (to >= 0) { e.preventDefault(); setSel(rows[to].id) }
    else if (e.key === 'ArrowRight' && r.dir) { e.preventDefault(); if (!r.open) toggle(r.id, true); else if (rows[at + 1]?.depth > r.depth) setSel(rows[at + 1].id) }
    else if (e.key === 'ArrowLeft') { e.preventDefault(); if (r.dir && r.open) toggle(r.id, false); else if (r.parent) setSel(r.parent) }
    else if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); act(r) }
    else if (e.key === '/') { e.preventDefault(); field.current?.focus() }
  }
  const draw = (r, i) => (
    <div key={r.id} id={`tree-${i}`} role="treeitem" aria-level={r.depth + 1} aria-expanded={r.dir ? r.open : undefined} aria-selected={i === at} onClick={() => act(r)}
      title={r.note || r.path || r.name} style={{ height: ROW, paddingLeft: 10 + r.depth * 12 }}
      className={`flex cursor-pointer select-none items-center gap-1 pr-3 text-[11px] ${r.root ? 'font-semibold' : 'font-mono'} ${r.path && r.path === file ? 'bg-primary/15 text-primary' : r.note ? `font-sans ${r.bad ? 'text-danger' : 'text-muted'}` : r.dir ? 'text-fg hover:bg-surface2' : 'text-muted hover:bg-surface2 hover:text-fg'} ${i === at ? 'group-focus-visible:outline group-focus-visible:outline-2 group-focus-visible:-outline-offset-2 group-focus-visible:outline-primary' : ''}`}>
      {r.dir ? <Icon.Chevron size={12} className={`shrink-0 text-muted transition-transform ${r.open ? '' : '-rotate-90'}`} /> : !r.note && <span className="w-3 shrink-0" />}
      <span className="truncate">{r.name || r.note}</span>
      {r.retry && <span className="shrink-0 text-primary">{r.word || 'Try again'}</span>}
      {r.root && r.files !== undefined && <span className="ml-auto shrink-0 pl-2 text-[10px] font-normal text-muted">{r.files.toLocaleString('en')}</span>}
      {r.path && <Counts m={counts[r.path]} />}
    </div>
  )

  return (
    <Panel id="files" title="Files" className={className} bodyClass="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 items-center gap-1 border-b px-3 py-2">
        <input ref={field} aria-label="Filter files" className={`${inputCls} h-7 !py-0 !text-xs`} placeholder="Filter files, for example pxc upgrade" value={q} onChange={(e) => setQ(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Escape' && q) { e.stopPropagation(); setQ('') }
            if (e.key === 'ArrowDown') { e.preventDefault(); box.current?.focus() }
            if (e.key === 'Enter' && filtering) { const f = rows.find((r) => r.path); if (f) act(f) }
          }} />
        {q && <button type="button" aria-label="Clear the filter" onClick={() => { setQ(''); field.current?.focus() }} className="shrink-0 rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Close size={12} /></button>}
      </div>
      {!filtering && <Pins list={pins} file={file} onOpen={go} onLeave={() => box.current?.focus()} />}
      <LongList rows={rows} rowH={ROW} draw={draw} at={at} center={center} boxRef={box} className="group py-1 outline-none"
        box={{ role: 'tree', 'aria-label': 'Source files', tabIndex: 0, 'aria-activedescendant': `tree-${at}`, onKeyDown: key }} />
      {filtering && !wantDeps && <p className="shrink-0 border-t px-3 py-1.5 text-[11px] text-muted">Only the operator’s files. <button type="button" className="text-primary hover:underline" onClick={() => toggle(DEPS, true)}>Look in its dependencies too</button></p>}
    </Panel>
  )
}
