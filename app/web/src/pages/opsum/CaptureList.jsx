import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useDialog } from '../../components/Dialog.jsx'
import { Icon } from '../../components/Icons.jsx'
import { ShowInStates } from '../../components/ShowInStates.jsx'
import { Badge, Button, Field, inputCls } from '../../components/ui.jsx'
import { SORTS, count, dumpName, folded, listed, opsKeepApi as api, sizeText, uploadDump } from '../../lib/opsKeep.js'
import { Time } from '../../lib/time.js'
import { useLiveRefresh } from '../../lib/useRefresh.jsx'
import { Menu, MenuRule, menuItem } from '../k8s/Menu.jsx'
import Retention from './Retention.jsx'

// CaptureList: every kept capture, the place to drop one from elsewhere, the trash and how long
// captures stay. No capture has to be open.
//
//   onOpen(dump)          read one
//   onCompare(a, b)       read a beside b, the older one
//   current               the id of the capture that is open, if any

const SHOWN = 8

export default function CaptureList({ onOpen, onCompare, current = 0 }) {
  const [all, setAll] = useState(null)
  const [trash, setTrash] = useState([])
  const [error, setError] = useState('')
  const [said, setSaid] = useState(null) // { text, undo }
  const [dialog, ask] = useDialog()
  const reload = useCallback(async () => {
    try {
      const [a, t] = await Promise.all([api.dumps(), api.trash()])
      setAll(a); setTrash(t.trash || []); setError('')
    } catch (e) { setError(e.message) }
  }, [])
  useEffect(() => { reload() }, [reload])
  useLiveRefresh(reload)
  const act = async (fn) => { try { await fn(); await reload() } catch (e) { setError(e.message); return false } return true }
  const back = (d) => act(() => api.restore(d.id)).then((ok) => { if (ok) setSaid({ text: `${dumpName(d)} is back.${/^retention/.test(d.trashedWhy || '') ? ' It is kept for good from now on.' : ''}` }) })
  const remove = async (d) => {
    const yes = await ask.confirm({ title: `Delete ${dumpName(d)}?`, body: 'It goes to the trash, here and in Kubernetes States, and can be brought back for a day. Then its file is deleted, with the marks made on it.', confirmLabel: 'Delete', danger: true })
    if (yes && await act(() => api.remove(d.id))) setSaid({ text: `${dumpName(d)} is in the trash for a day.`, undo: d })
  }
  const purge = async (d) => {
    const yes = await ask.confirm({ title: `Delete ${dumpName(d)} for good?`, body: 'Its file is deleted now. It cannot be brought back.', confirmLabel: 'Delete for good', danger: true })
    if (yes && await act(() => api.purge(d.id))) setSaid({ text: `${dumpName(d)} is deleted.` })
  }
  return (
    <section aria-labelledby="ops-captures" className="ui-card rounded-xl border bg-surface">
      <div className="border-b px-4 py-3">
        <h2 id="ops-captures" className="text-sm font-semibold">Captures</h2>
        <p className="text-xs text-muted">Taken here, or brought from any cluster. They stay when the cluster is gone.</p>
      </div>
      <div className="space-y-3 p-4">
        <DropZone max={all?.uploadMax} onKept={(d, same, last) => { reload(); if (last) onOpen?.(d); else setSaid({ text: `${dumpName(d)} is kept${same ? ' already' : ''}.` }) }} />
        {said && <Said said={said} onUndo={back} onClose={() => setSaid(null)} />}
        {error && <Trouble text={error} onAgain={reload} />}
        {!all && !error && <p role="status" className="text-xs text-muted">Loading the captures…</p>}
        {all && <CaptureRows dumps={all.dumps || []} current={current} onOpen={onOpen} onCompare={onCompare} onRemove={remove} onEdit={(d, what) => act(() => api.edit(d.id, what))} />}
        {trash.length > 0 && <TrashList trash={trash} onBack={back} onPurge={purge} />}
        {all && <Retention setting={all.retention} bytes={all.bytes} free={all.free} n={all.dumps?.length || 0} onDone={reload} />}
      </div>
      {dialog}
    </section>
  )
}

function Trouble({ text, onAgain }) {
  return (
    <div role="alert" className="flex flex-wrap items-center gap-2 rounded-lg border border-danger/30 bg-danger/10 px-3 py-2 text-xs">
      <Icon.StatusCrit size={14} aria-hidden="true" className="shrink-0 text-danger" /><span className="min-w-0 flex-1">{text}</span>
      {onAgain && <Button size="sm" variant="outline" onClick={onAgain}>Try again</Button>}
    </div>
  )
}

export function Said({ said, onUndo, onClose }) {
  return (
    <div role="status" className="flex flex-wrap items-center gap-2 rounded-lg border bg-surface2/60 px-3 py-2 text-xs">
      <span className="min-w-0 flex-1">{said.text}</span>
      {said.undo && <Button size="sm" variant="outline" onClick={() => onUndo(said.undo)}>Undo</Button>}
      <button type="button" aria-label="Close this message" onClick={onClose} className="rounded p-1 text-muted hover:text-fg"><Icon.Close size={12} /></button>
    </div>
  )
}

// DropZone takes archives, one after another. onKept(dump, same, last): same is a file that was here already.
export function DropZone({ max, onKept, start = null }) {
  const [over, setOver] = useState(false)
  const [now, setNow] = useState(start) // { name, share, reading, left }
  const [failed, setFailed] = useState([])
  const file = useRef(null)
  const stop = useRef(null)
  useEffect(() => () => stop.current?.abort(), [])
  const send = async (list) => {
    const files = [...(list || [])]
    if (!files.length || now) return
    const wrong = []
    let kept = null
    setFailed([])
    for (const [i, f] of files.entries()) {
      const at = { name: f.name, size: f.size, share: 0, reading: false, left: files.length - i - 1 }
      if (max > 0 && f.size > max) { wrong.push(`${f.name} is ${sizeText(f.size)}. The most that can be uploaded is ${sizeText(max)}.`); continue }
      stop.current = new AbortController()
      setNow(at)
      try {
        const r = await uploadDump(f, { signal: stop.current.signal, onProgress: (share) => setNow({ ...at, share }), onSent: () => setNow({ ...at, share: 1, reading: true }) })
        if (kept) onKept(kept.dump, kept.same, false)
        kept = r
      } catch (e) {
        if (e.aborted) break
        wrong.push(`${f.name}: ${e.message}`)
      }
    }
    setNow(null); setFailed(wrong)
    if (file.current) file.current.value = ''
    if (kept) onKept(kept.dump, kept.same, files.length === 1)
  }
  const percent = Math.floor((now?.share || 0) * 100)
  return (
    <div onDragOver={(e) => { e.preventDefault(); setOver(true) }} onDragLeave={() => setOver(false)} onDrop={(e) => { e.preventDefault(); setOver(false); send(e.dataTransfer.files) }}
      className={`rounded-xl border-2 border-dashed px-4 py-4 text-center ${over ? 'border-primary bg-primary/5' : ''}`}>
      {now ? (
        <div className="mx-auto max-w-md space-y-1.5 text-xs">
          <p role="status">{now.reading ? `${now.name} has arrived. Reading it…` : `Uploading ${now.name}: ${percent} % of ${sizeText(now.size)}`}{now.left > 0 && `, ${now.left} more after it`}</p>
          <div role="progressbar" aria-label={`Upload of ${now.name}`} aria-valuemin={0} aria-valuemax={100} aria-valuenow={now.reading ? undefined : percent} className="h-1.5 overflow-hidden rounded-full bg-surface2">
            <div className={`h-full rounded-full bg-primary ${now.reading ? 'animate-pulse' : ''}`} style={{ width: `${percent}%` }} />
          </div>
          {!now.reading && <Button size="sm" variant="outline" onClick={() => stop.current?.abort()}>Cancel</Button>}
        </div>
      ) : (
        <>
          <p className="text-sm">Drop a <span className="font-mono">cluster-dump.tar.gz</span> here</p>
          <p className="mt-0.5 text-xs text-muted">What <span className="font-mono">pt-k8s-debug-collector</span> wrote, from this installation or a customer's cluster{max > 0 && `, up to ${sizeText(max)}`}. It is kept on this server only.</p>
          <input ref={file} type="file" multiple accept=".gz,.tgz" className="hidden" aria-label="Cluster-dump files" onChange={(e) => send(e.target.files)} />
          <Button size="sm" variant="outline" className="mt-2" onClick={() => file.current?.click()}><Icon.Upload size={14} />Choose a file</Button>
        </>
      )}
      {failed.length > 0 && <div className="mt-2 text-left"><Trouble text={failed.join(' ')} /></div>}
    </div>
  )
}

const small = 'text-xs'

export function CaptureRows({ dumps, current = 0, onOpen, onCompare, onRemove, onEdit, start = {} }) {
  const [q, setQ] = useState(start.q || '')
  const [sort, setSort] = useState('newest')
  const [more, setMore] = useState(false)
  const [opened, setOpened] = useState(() => new Set(start.opened || []))
  const [editing, setEditing] = useState(start.editing || 0)
  const [first, setFirst] = useState(start.first || null) // the one to compare
  const found = useMemo(() => listed(dumps, { q, sort }), [dumps, q, sort])
  const rows = useMemo(() => (q ? found.map((dump) => ({ dump })) : folded(found)), [found, q])
  const compare = (d) => {
    if (!first) { setFirst(d); return }
    setFirst(null)
    if (first.id === d.id) return
    const [older, newer] = Date.parse(first.capturedAt) <= Date.parse(d.capturedAt) ? [first, d] : [d, first]
    onCompare?.(newer, older)
  }
  if (!dumps.length) return <p className="py-3 text-center text-xs text-muted">No capture is kept yet. Drop one above, or take one of a running cluster.</p>
  const shown = more ? rows : rows.slice(0, SHOWN)
  const row = (d) => (
    <CaptureRow key={d.id} d={d} open={d.id === current} first={first} editing={editing === d.id} onOpen={onOpen} onCompare={onCompare && dumps.length > 1 ? compare : null}
      onRemove={onRemove} onEditing={(on) => setEditing(on ? d.id : 0)} onEdit={onEdit} />
  )
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-2">
        <label className="flex min-w-48 flex-1 items-center gap-1.5 rounded-lg border px-2.5 py-1.5 text-muted">
          <Icon.Search size={13} aria-hidden="true" />
          <input value={q} onChange={(e) => setQ(e.target.value)} aria-label="Find a capture" placeholder="Name, case, cluster, operator or stack" className="min-w-0 flex-1 bg-transparent text-xs text-fg outline-none" />
        </label>
        <label className="inline-flex items-center gap-1.5 text-xs text-muted">Sort
          <select value={sort} onChange={(e) => setSort(e.target.value)} className={`${inputCls} w-auto py-1 text-xs`}>{SORTS.map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
        </label>
        <span role="status" className="text-xs text-muted">{q ? `${found.length} of ${count(dumps.length, 'capture')}` : count(dumps.length, 'capture')}</span>
      </div>
      {first && (
        <div role="status" className="flex flex-wrap items-center gap-2 rounded-lg border border-primary/40 bg-primary/5 px-3 py-2 text-xs">
          <span className="min-w-0 flex-1">Pick the capture to compare <b className="font-semibold">{dumpName(first)}</b> of <Time at={first.capturedAt} format="short" /> with.</span>
          <Button size="sm" variant="outline" onClick={() => setFirst(null)}>Cancel</Button>
        </div>
      )}
      {!rows.length && <p className="py-3 text-center text-xs text-muted">No capture has all of these words.</p>}
      <ul className="divide-y rounded-lg border">
        {shown.map((r) => (r.dump ? row(r.dump) : (
          <SeriesRow key={`run-${r.run}`} run={r} open={opened.has(r.run)} onToggle={() => setOpened((s) => { const n = new Set(s); if (!n.delete(r.run)) n.add(r.run); return n })}>{r.dumps.map(row)}</SeriesRow>
        )))}
      </ul>
      {rows.length > SHOWN && <Button size="sm" variant="ghost" onClick={() => setMore(!more)}>{more ? 'Show fewer' : `Show all ${rows.length}`}</Button>}
    </div>
  )
}

function SeriesRow({ run, open, onToggle, children }) {
  const at = run.dumps.map((d) => d.capturedAt).sort()
  return (
    <li>
      <button type="button" aria-expanded={open} onClick={onToggle} className="flex w-full items-center gap-2 px-3 py-2 text-left text-xs hover:bg-surface2/60">
        <Icon.Chevron size={13} aria-hidden="true" className={`shrink-0 text-muted transition-transform ${open ? '' : '-rotate-90'}`} />
        <span className="min-w-0 flex-1"><span className="font-semibold">Series of {count(run.dumps.length, 'capture')}</span> of <span className="font-mono">{run.dumps[0].cluster}</span></span>
        <span className="text-muted"><Time at={at[0]} format="short" /> to <Time at={at[at.length - 1]} format="short" /></span>
      </button>
      {open && <ul className="divide-y border-t bg-surface2/30 pl-4">{children}</ul>}
    </li>
  )
}

function CaptureRow({ d, open, first, editing, onOpen, onCompare, onRemove, onEditing, onEdit }) {
  const [menu, setMenu] = useState(null)
  const other = d.note ? d.cluster : ''
  return (
    <li className={`px-3 py-2 ${open ? 'bg-primary/5' : ''}`}>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
        <div className={`min-w-0 flex-[1_1_260px] ${small}`}>
          <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            <button type="button" disabled={d.missing} onClick={() => onOpen?.(d)} className="min-w-0 text-left text-[13px] font-semibold text-fg [overflow-wrap:anywhere] enabled:hover:text-primary enabled:hover:underline">{dumpName(d)}</button>
            {open && <span className="text-[11px] font-semibold text-primary">Open now</span>}
            {d.caseRef && <Badge tone="primary">{d.caseRef}</Badge>}
            {d.keep && <span className="inline-flex items-center gap-1 text-[11px] text-muted"><Icon.Pin size={11} aria-hidden="true" />Kept for good</span>}
          </div>
          <div className="mt-0.5 flex flex-wrap gap-x-2 text-muted">
            <Time at={d.capturedAt} />{other && <span className="font-mono">{other}</span>}{d.operator && <span>{d.operator} operator</span>}<span>{sizeText(d.sizeBytes)}</span>
            {d.stackName && <span>{d.stackName}</span>}{d.uploadedAt && <span>uploaded{d.fileName && d.fileName !== dumpName(d) ? ` as ${d.fileName}` : ''}</span>}
          </div>
          {d.trigger && <div className="mt-0.5 text-muted">{d.runId ? d.trigger : <>Taken by itself: <span className="text-fg">{d.trigger}</span></>}</div>}
          {d.remark && !editing && <p className="mt-1 whitespace-pre-wrap [overflow-wrap:anywhere]">{d.remark}</p>}
          {d.missing && <p className="mt-0.5 text-danger">Its file is not on this server any more. It can only be deleted.</p>}
        </div>
        <div className="flex items-center gap-1.5">
          {!d.missing && (first && first.id !== d.id
            ? <Button size="sm" onClick={() => onCompare(d)}>Compare with this</Button>
            : <Button size="sm" variant="outline" onClick={() => onOpen?.(d)} aria-label={`Open ${dumpName(d)}`}>Open</Button>)}
          <button type="button" aria-haspopup="menu" aria-label={`More for ${dumpName(d)}`} title="Compare, download, rename, delete" onClick={(e) => { const r = e.currentTarget.getBoundingClientRect(); setMenu({ x: r.right - 210, y: r.bottom + 4 }) }}
            className="rounded-lg border px-2 py-1.5 text-xs font-semibold leading-none hover:bg-surface2">⋯</button>
        </div>
      </div>
      {editing && <EditCapture d={d} onSave={async (what) => { if (await onEdit(d, what) !== false) onEditing(false) }} onClose={() => onEditing(false)} />}
      {menu && <Menu {...menu} label={`What can be done with ${dumpName(d)}`} onClose={() => setMenu(null)}><CaptureActions d={d} onCompare={onCompare} onEditing={onEditing} onEdit={onEdit} onRemove={onRemove} onDone={() => setMenu(null)} /></Menu>}
    </li>
  )
}

export function CaptureActions({ d, onCompare, onEditing, onEdit, onRemove, onDone }) {
  const pick = (fn) => () => { onDone?.(); fn() }
  return (
    <>
      {!d.missing && onCompare && <button type="button" role="menuitem" className={menuItem} onClick={pick(() => onCompare(d))}><Icon.Both size={14} aria-hidden="true" />Compare with…</button>}
      {!d.missing && <span role="none" className={`${menuItem} [&_a]:!text-inherit [&_button]:!text-inherit [&_a]:!text-[length:inherit] [&_button]:!text-[length:inherit]`}><Icon.Kubernetes size={14} aria-hidden="true" /><ShowInStates src={`dump:${d.id}`} label="Open in Kubernetes States" /></span>}
      {!d.missing && <a role="menuitem" className={menuItem} href={api.downloadURL(d.id)} download onClick={() => onDone?.()}><Icon.File size={14} aria-hidden="true" />Download ({sizeText(d.sizeBytes)})</a>}
      <button type="button" role="menuitem" className={menuItem} onClick={pick(() => onEditing(true))}><Icon.Pencil size={14} aria-hidden="true" />Name, case and note</button>
      <button type="button" role="menuitem" className={menuItem} title="The setting that removes old captures passes it by" onClick={pick(() => onEdit(d, { keep: !d.keep }))}><Icon.Pin size={14} aria-hidden="true" />{d.keep ? 'Do not keep for good' : 'Keep for good'}</button>
      <MenuRule />
      <button type="button" role="menuitem" className={`${menuItem} text-danger`} onClick={pick(() => onRemove(d))}><Icon.Trash size={14} aria-hidden="true" />Delete…</button>
    </>
  )
}

export function EditCapture({ d, onSave, onClose }) {
  const [f, setF] = useState({ name: d.note || '', caseRef: d.caseRef || '', remark: d.remark || '' })
  const [busy, setBusy] = useState(false)
  const set = (k) => (e) => setF((x) => ({ ...x, [k]: e.target.value }))
  const save = async (e) => { e.preventDefault(); setBusy(true); try { await onSave(f) } finally { setBusy(false) } }
  return (
    <form onSubmit={save} onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); onClose() } }} className="mt-2 space-y-2 rounded-lg border bg-surface p-3">
      <div className="grid gap-2 sm:grid-cols-2">
        <Field label="Name"><input autoFocus className={inputCls} maxLength={300} value={f.name} onChange={set('name')} placeholder="Before the failover" /></Field>
        <Field label="Case"><input className={inputCls} maxLength={100} value={f.caseRef} onChange={set('caseRef')} placeholder="CS0012345" /></Field>
      </div>
      <Field label="Note"><textarea className={inputCls} rows={3} maxLength={4000} value={f.remark} onChange={set('remark')} placeholder="What the customer said, what was done just before" /></Field>
      <div className="flex justify-end gap-2"><Button size="sm" type="button" variant="outline" onClick={onClose}>Cancel</Button><Button size="sm" type="submit" disabled={busy}>Save</Button></div>
    </form>
  )
}

export function TrashList({ trash, onBack, onPurge, start = false }) {
  const [open, setOpen] = useState(start)
  return (
    <div className="rounded-lg border">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex w-full items-center gap-2 px-3 py-2 text-left text-xs hover:bg-surface2/60">
        <Icon.Chevron size={13} aria-hidden="true" className={`shrink-0 text-muted transition-transform ${open ? '' : '-rotate-90'}`} /><Icon.Trash size={13} aria-hidden="true" className="text-muted" />
        <span className="font-medium">In the trash: {trash.length}</span><span className="text-muted">Each is deleted a day after it went there.</span>
      </button>
      {open && (
        <ul className="divide-y border-t">
          {trash.map((d) => (
            <li key={d.id} className="flex flex-wrap items-center gap-2 px-3 py-2 text-xs">
              <span className="min-w-0 flex-1"><span className="font-medium">{dumpName(d)}</span> <span className="text-muted">of <Time at={d.capturedAt} format="short" />, {sizeText(d.sizeBytes)}. In the trash since <Time at={d.trashedAt} format="short" />, {d.trashedWhy || 'deleted'}.</span></span>
              <Button size="sm" variant="outline" onClick={() => onBack(d)} aria-label={`Bring ${dumpName(d)} back`}>Bring back</Button>
              <Button size="sm" variant="ghost" className="text-danger" onClick={() => onPurge(d)} aria-label={`Delete ${dumpName(d)} for good`}>Delete for good</Button>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

