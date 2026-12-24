import { useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { inputCls } from '../../components/ui.jsx'
import { count, firstOpen, foldersOf, n0, sizeText, treeRows } from '../../lib/opsFind.js'
import { LongList, moveIn } from '../opdebug/findBits.jsx'
import { FileView, WhatFile } from './FileDrawer.jsx'
import { Loaded, Nothing, Panel, Pick, linkCls } from './bits.jsx'
import useTab from './useTab.js'

// FilesTab: the archive as it is: its tree with sizes, what read each file and why one was not read, and
// a viewer beside it.

const H = 26

export function Tree({ rows, at, onAt, onToggle, onOpen, picked }) {
  const box = useRef(null)
  const key = (e) => {
    const r = rows[at]
    const to = moveIn(e.key, at, rows.length)
    if (to >= 0) { e.preventDefault(); onAt(to); return }
    if (!r) return
    if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); if (r.dir) onToggle(r.id); else onOpen(r.file) }
    if (e.key === 'ArrowRight' && r.dir) { e.preventDefault(); if (!r.open) onToggle(r.id); else onAt(Math.min(rows.length - 1, at + 1)) }
    if (e.key === 'ArrowLeft') {
      e.preventDefault()
      if (r.dir && r.open) { onToggle(r.id); return }
      for (let i = at - 1; i >= 0; i--) if (rows[i].depth < r.depth) { onAt(i); break }
    }
  }
  return (
    <LongList rows={rows} rowH={H} at={at} boxRef={box} className="outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-primary/40"
      box={{ role: 'tree', 'aria-label': 'Files of the archive', tabIndex: 0, onKeyDown: key, 'aria-activedescendant': rows[at] ? `ops-file-${at}` : undefined }}
      draw={(r, i) => (
        <div key={r.id} id={`ops-file-${i}`} role="treeitem" aria-level={r.depth + 1} aria-expanded={r.dir ? r.open : undefined} aria-selected={r.id === picked} onClick={() => { onAt(i); if (r.dir) onToggle(r.id); else onOpen(r.file) }}
          title={r.dir ? `${r.id}: ${count(r.files, 'file')}, ${sizeText(r.size)}` : `${r.file.what}. ${r.file.by.length ? `Read by ${r.file.by.join(', ')}` : `Not read. ${r.file.why || ''}`}`}
          className={`flex cursor-pointer items-center gap-1.5 pr-3 text-xs ${r.id === picked ? 'bg-primary/12' : i === at ? 'bg-surface2' : 'hover:bg-surface2/60'}`} style={{ height: H, paddingLeft: 10 + r.depth * 14 }}>
          {r.dir ? <Icon.Chevron size={11} aria-hidden="true" className={`shrink-0 text-muted ${r.open ? '' : '-rotate-90'}`} /> : <span className="w-[11px] shrink-0" />}
          {r.dir ? <Icon.Folder size={13} aria-hidden="true" className="shrink-0 text-muted" /> : <Icon.File size={13} aria-hidden="true" className="shrink-0 text-muted" />}
          <span className={`min-w-0 flex-1 truncate ${r.dir ? 'font-medium' : ''} ${!r.dir && !r.file.by.length ? 'text-muted' : ''}`}>{r.name}</span>
          <span className="shrink-0 text-[11px] text-muted">{r.dir ? (r.unread ? `${n0(r.unread)} of ${n0(r.files)} not read` : count(r.files, 'file')) : r.file.by.length ? '' : 'not read'}</span>
          <span className="w-14 shrink-0 text-right text-[11px] tabular-nums text-muted">{sizeText(r.size)}</span>
        </div>
      )} />
  )
}

export function FilesView({ ctx, data, start = {} }) {
  const [q, setQ] = useState(start.q || '')
  const [only, setOnly] = useState(start.only || '')
  const [open, setOpen] = useState(() => firstOpen(data.files))
  const [file, setFile] = useState(start.file || null)
  const [at, setAt] = useState(0)
  const { rows, total, size } = useMemo(() => treeRows(data.files, open, { q, only }), [data.files, open, q, only])
  const toggle = (id) => setOpen((s) => { const n = new Set(s); if (!n.delete(id)) n.add(id); return n })
  const pick = (f) => { setFile(f); setOpen((s) => new Set([...s, ...foldersOf(f.path)])) }
  return (
    <Panel pad={false} title="Files of the archive" sub={`${count(data.files.length, 'file')}, ${sizeText(data.bytes)}. ${n0(data.read)} were read by this page, ${n0(data.unread)} were not: each says why. Every one can be opened and searched.`}>
      <div className="grid lg:grid-cols-[minmax(340px,2fr)_3fr]">
        <div className="flex h-[min(70vh,760px)] min-h-80 min-w-0 flex-col lg:border-r">
          <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-2">
            <input type="search" value={q} onChange={(e) => { setQ(e.target.value); setAt(0) }} onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); if (q) setQ(''); else e.currentTarget.blur() } }} aria-label="Filter the files" placeholder="Filter by name or content kind" className={`${inputCls} min-w-0 flex-1 py-1 text-xs`} />
            <Pick label="Show" value={only} options={[['', 'all files'], ['read', 'those read'], ['unread', 'those not read']]} onChange={(v) => { setOnly(v); setAt(0) }} />
          </div>
          {rows.length ? <Tree rows={rows} at={Math.min(at, rows.length - 1)} onAt={setAt} onToggle={toggle} onOpen={pick} picked={file?.path} /> : <Nothing>No file matches.</Nothing>}
          {(q || only) && <p className="shrink-0 border-t px-3 py-1.5 text-[11px] text-muted" role="status">{count(total, 'file')}, {sizeText(size)}</p>}
        </div>
        <div className="flex h-[min(70vh,760px)] min-h-80 min-w-0 flex-col border-t lg:border-t-0">
          {!file ? <Nothing>Pick a file to read it here. The search field above looks through all of them.</Nothing> : (
            <>
              <div className="shrink-0 border-b px-3 py-2">
                <div className="flex items-baseline gap-3"><h3 className="min-w-0 flex-1 font-mono text-[11px] font-semibold [overflow-wrap:anywhere]">{file.path}</h3><button type="button" className={`${linkCls} shrink-0 text-xs`} onClick={() => ctx.openFile(file.path)}>Open beside the page</button></div>
                <WhatFile ctx={ctx} file={file} />
              </div>
              <FileView key={file.path} ctx={ctx} path={file.path} />
            </>
          )}
        </div>
      </div>
    </Panel>
  )
}

export default function FilesTab({ ctx }) {
  const tab = useTab(ctx, 'files')
  return <Loaded tab={tab} what="the list of files">{(data) => <FilesView ctx={ctx} data={data} />}</Loaded>
}
