import { useCallback, useEffect, useRef, useState } from 'react'
import { Button, ConfirmButton, EmptyState, inputCls } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { fmtShort, fmtTime, useTimeZone } from '../../lib/time.js'
import { k8sTimeApi } from '../../lib/k8sApi.js'
import { count, lasting, sizeText } from '../../lib/k8sTime.js'
import { Problem, Window } from './timeParts.jsx'

// Recordings: the ones that were kept: open, rename, export, import, delete.
// Props: { ctx, onOpen(src), onClose }.
export default function Recordings({ ctx, onOpen, onClose }) {
  const [list, setList] = useState(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState('')
  const file = useRef(null)
  const load = useCallback(() => k8sTimeApi.recordings().then((l) => { setList(l); setErr('') }).catch((e) => { setList((l) => l || []); setErr(e.message) }), [])
  useEffect(() => { load() }, [load])
  const run = async (what, f) => { setBusy(what); setErr(''); try { await f() } catch (e) { setErr(e.message) } finally { setBusy('') } }
  const open = (src) => { onClose?.(); onOpen?.(src) }
  return (
    <Window title="Recordings" sub="What was kept of a cluster's changes, to open again like a capture." wide onClose={onClose}>
      <RecordingsList list={list} open={ctx?.src} busy={busy} onOpen={open}
        onRename={(r, name) => run('rename', async () => { const n = await k8sTimeApi.rename(r.id, name); setList((l) => l.map((x) => (x.id === r.id ? n : x))) })}
        onRemove={(r) => run('delete', async () => { await k8sTimeApi.remove(r.id); setList((l) => l.filter((x) => x.id !== r.id)) })} />
      <div className="mt-3 flex flex-wrap items-center gap-3 border-t pt-3 text-xs text-muted">
        <input ref={file} type="file" aria-label="A recording exported from DBCanvas" accept=".gz,.tgz,.tar.gz,application/gzip" className="hidden"
          onChange={(e) => { const f = e.target.files?.[0]; e.target.value = ''; if (f) run('import', async () => { const r = await k8sTimeApi.importFile(f); setList((l) => [r, ...(l || [])]) }) }} />
        <Button size="sm" variant="outline" disabled={!!busy} onClick={() => file.current?.click()}><Icon.Upload size={13} />{busy === 'import' ? 'Reading the file…' : 'Import a recording'}</Button>
        <span>A file that somebody exported from their DBCanvas. To keep the one being made now, use Keep this recording on the recorder.</span>
        <Problem>{err}</Problem>
      </div>
    </Window>
  )
}

export function RecordingsList({ list, open, busy, onOpen, onRename, onRemove }) {
  useTimeZone()
  if (!list) return <p role="status" className="py-4 text-sm text-muted">Reading the list…</p>
  if (!list.length) return <EmptyState icon={<Icon.Record size={18} />} title="No recording is kept yet" text="While a cluster is watched its changes are recorded for a while. Keep this recording, on the recorder under the board, keeps them for good." />
  return (
    <ul className="divide-y">
      {list.map((r) => <Item key={r.id} r={r} here={r.src === open} busy={!!busy} onOpen={onOpen} onRename={onRename} onRemove={onRemove} />)}
    </ul>
  )
}

function Item({ r, here, busy, onOpen, onRename, onRemove }) {
  const [name, setName] = useState(null) // while it is edited
  const save = () => { const n = name.trim(); setName(null); if (n && n !== r.name) onRename(r, n) }
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2 text-xs">
      <div className="min-w-60 flex-1">
        {name === null
          ? <div className="flex items-center gap-1 text-sm font-medium text-fg"><span className="truncate">{r.name}</span>{here && <span className="rounded-full bg-primary/15 px-2 text-[11px] font-normal text-primary">open</span>}
            <button type="button" aria-label={`Rename ${r.name}`} title="Rename" onClick={() => setName(r.name)} className="rounded p-0.5 text-muted hover:bg-surface2 hover:text-fg"><Icon.Pencil size={12} /></button></div>
          : <input aria-label="Name" autoFocus maxLength={120} className={`${inputCls} py-1 text-xs`} value={name} onChange={(e) => setName(e.target.value)} onBlur={save}
            onKeyDown={(e) => { if (e.key === 'Enter') save(); else if (e.key === 'Escape') { e.stopPropagation(); setName(null) } }} />}
        <div className="text-muted">{[r.label !== r.name && r.label, `${fmtShort(r.from)} to ${fmtTime(r.to, { seconds: false })}`, lasting((r.to || 0) - (r.from || 0)), count(r.entries || 0, 'change'), r.bookmarks > 0 && count(r.bookmarks, 'bookmark'), sizeText(r.sizeBytes), r.createdBy && `kept by ${r.createdBy}`].filter(Boolean).join(' · ')}</div>
      </div>
      <Button size="sm" disabled={here || busy} onClick={() => onOpen(r.src)}>Open</Button>
      <a href={k8sTimeApi.exportURL(r.id)} download className="ui-btn inline-flex items-center gap-1 rounded-lg border px-2.5 py-1.5 text-xs font-medium text-fg hover:bg-surface2">Export</a>
      <ConfirmButton size="sm" variant="outline" disabled={here || busy} why={here ? 'It is open. Go to another source first' : undefined} confirmLabel="Delete for good?" onConfirm={() => onRemove(r)}>Delete</ConfirmButton>
    </li>
  )
}
