import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { useDialog } from '../../components/Dialog.jsx'
import { Time, fmtShort } from '../../lib/time.js'
import { k8sSourcesApi } from '../../lib/k8sApi.js'
import { sourceGroups, filterSources, findSource, sizeText, accessText } from '../../lib/k8sSources.js'
import AddCluster from './AddCluster.jsx'

const KIND_ICON = { live: Icon.Kubernetes, cluster: Icon.Key, capture: Icon.K8sStates || Icon.Kubernetes, upload: Icon.Upload, recording: Icon.Record }
const MANAGED = new Set(['cluster', 'capture', 'upload'])

// SourcePicker: which cluster, capture, upload or recording is on the board.
//
// Props: { sources, value, onPick(src), label, onAdd, onUpload }. `sources` is useSources()
// (useSources.js); label names a value that is in none of its lists, such as one opened from a
// link; onAdd and onUpload are offered at the end of the list when given.
export default function SourcePicker({ sources, value, onPick, label, onAdd, onUpload, defaultOpen = false }) {
  const [open, setOpen] = useState(defaultOpen)
  const [q, setQ] = useState('')
  const [at, setAt] = useState(0)
  const [more, setMore] = useState('') // the source whose actions are shown
  const [note, setNote] = useState('') // what an action answered
  const [editing, setEditing] = useState(null) // a cluster getting a new kubeconfig
  const [dialog, ask] = useDialog()
  const root = useRef(null)
  const button = useRef(null)
  const groups = useMemo(() => sourceGroups(sources), [sources])
  const shown = useMemo(() => filterSources(groups, q), [groups, q])
  const flat = shown.flatMap((g) => g.items)
  const chosen = findSource(groups, value)
  const loading = sources.targets === null
  const count = groups.reduce((n, g) => n + g.items.length, 0)

  const close = () => { setOpen(false); setQ(''); setMore(''); setNote('') }
  useEffect(() => {
    if (!open || dialog || editing) return undefined
    const away = (e) => { if (!root.current?.contains(e.target)) close() }
    addEventListener('pointerdown', away, true)
    return () => removeEventListener('pointerdown', away, true)
  }, [open, dialog, editing])
  useEffect(() => { setAt(0) }, [q])

  const pick = (it) => { if (!it) return; onPick(it.src); close(); button.current?.focus() }
  // Put on the list and not around it: the dialogs below would send it their keys too.
  const key = (e) => {
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close(); button.current?.focus() } else if (e.key === 'ArrowDown') { e.preventDefault(); setAt((i) => Math.min(flat.length - 1, i + 1)) } else if (e.key === 'ArrowUp') { e.preventDefault(); setAt((i) => Math.max(0, i - 1)) } else if (e.key === 'Enter' && e.target.tagName === 'INPUT') { e.preventDefault(); pick(flat[at]) }
    if (e.key !== 'Tab') e.stopPropagation()
  }
  const act = async (f) => {
    try { const said = await f(); setNote(said || ''); await sources.reload?.() } catch (e) { setNote(e.message) }
  }
  const isCluster = (it) => it.kind === 'cluster'
  const rename = async (it) => {
    const name = await ask.prompt(isCluster(it) ? { title: 'Rename the cluster', label: 'Name', defaultValue: it.row.name, maxLength: 80 }
      : { title: 'Name this capture', label: 'What it shows', placeholder: 'Before the failover', defaultValue: it.row.note, maxLength: 200 })
    if (name) act(() => (isCluster(it) ? k8sSourcesApi.updateCluster(it.row.id, { name }) : k8sSourcesApi.noteCapture(it.row.id, name)).then(() => ''))
  }
  const remove = async (it) => {
    const yes = await ask.confirm(isCluster(it)
      ? { title: `Remove ${it.name}?`, body: 'DBCanvas forgets its kubeconfig and its running recording. Nothing changes in the cluster, and recordings you kept stay.', confirmLabel: 'Remove', danger: true }
      : { title: `Delete ${it.name}?`, body: `The ${it.kind === 'upload' ? 'uploaded archive' : 'capture'} goes from here and from Operator Summary. It can be brought back there for a day; then its file is deleted.`, confirmLabel: 'Delete', danger: true })
    if (!yes) return
    await act(() => (isCluster(it) ? k8sSourcesApi.removeCluster(it.row.id) : k8sSourcesApi.removeCapture(it.row.id)).then(() => ''))
    if (it.src === chosen?.src) onPick('')
  }
  const check = (it) => {
    setNote(`Asking ${it.name}…`)
    act(() => k8sSourcesApi.checkCluster(it.row.id).then((r) => `${it.name} answers. ${accessText(r.cluster)}`))
  }
  const small = 'rounded-md border bg-surface px-2 py-1 text-[11px] font-medium hover:bg-surface2'
  const chosenName = chosen ? `${chosen.name}${chosen.at ? ` · ${fmtShort(chosen.at)}` : ''}` : value ? label || value : loading ? 'Loading…' : 'Pick a source'

  return (
    <div ref={root} className="relative">
      <button ref={button} type="button" aria-haspopup="dialog" aria-expanded={open} aria-label={`Source: ${chosenName}`} onClick={() => (open ? close() : setOpen(true))}
        title="A running cluster, a capture, an upload or a kept recording"
        className="ui-input flex max-w-80 items-center gap-2 rounded-lg border bg-bg px-2.5 py-1.5 text-left text-xs font-medium hover:bg-surface2">
        <SourceIcon kind={chosen?.kind} />
        <span className={`min-w-0 flex-1 truncate ${value ? 'text-fg' : 'text-muted'}`}>{chosenName}</span>
        <Icon.Chevron size={13} className="shrink-0 text-muted" />
      </button>
      {open && (
        <div role="dialog" aria-label="Pick a source" onKeyDown={key} className="absolute left-0 z-40 mt-1 w-[min(28rem,calc(100vw-2rem))] rounded-2xl border bg-surface p-1.5 shadow-xl">
          <label className="mb-1 flex items-center gap-2 rounded-lg border bg-bg px-2.5 py-1.5 text-muted">
            <Icon.Search size={13} />
            <input autoFocus value={q} onChange={(e) => setQ(e.target.value)} aria-label="Find a source" placeholder="Name, operator, stack or file" className="min-w-0 flex-1 bg-transparent text-xs text-fg outline-none" />
          </label>
          {note && <div role="status" className="mb-1 rounded-lg bg-surface2 px-2.5 py-1.5 text-xs">{note}</div>}
          <div className="max-h-[min(26rem,60vh)] overflow-auto">
            {!flat.length && <p className="px-2.5 py-3 text-xs text-muted">{loading ? 'Loading…' : count ? 'Nothing matches.' : 'No cluster is running and no capture is kept.'}</p>}
            {shown.map((g) => (
              <div key={g.title} role="group" aria-label={g.title}>
                <div className="px-2.5 pb-0.5 pt-1.5 text-[11px] font-semibold text-muted">{g.title}</div>
                {g.items.map((it) => {
                  const on = it.src === chosen?.src
                  return (
                    <div key={it.src} className={`rounded-lg ${flat[at] === it || more === it.src ? 'bg-surface2' : ''}`} onPointerEnter={() => setAt(flat.indexOf(it))}>
                      <div className="flex items-center">
                        <button type="button" aria-current={on || undefined} onClick={() => pick(it)} className="flex min-w-0 flex-1 items-center gap-2.5 px-2.5 py-1.5 text-left text-xs">
                          <SourceIcon kind={it.kind} />
                          <span className="min-w-0 flex-1">
                            <span className={`block truncate ${on ? 'font-semibold' : ''}`}>{it.name}</span>
                            <span className="block truncate text-[11px] text-muted">
                              {it.at ? <Time at={it.at} format="short" /> : null}{it.at && (it.detail || it.size) ? ' · ' : ''}{[it.detail, sizeText(it.size)].filter(Boolean).join(' · ')}
                            </span>
                          </span>
                          {it.warn && <span title={it.warn} className="shrink-0 text-warning"><Icon.StatusWarn size={13} /></span>}
                          {on && <Icon.Check size={13} className="shrink-0 text-primary" />}
                        </button>
                        {MANAGED.has(it.kind) && (
                          <button type="button" aria-expanded={more === it.src} aria-label={`What can be done with ${it.name}`} onClick={() => setMore((m) => (m === it.src ? '' : it.src))}
                            className="mr-1 rounded-md px-1.5 py-1 text-muted hover:bg-surface hover:text-fg"><Icon.Chevron size={12} className={more === it.src ? 'rotate-180' : ''} /></button>
                        )}
                      </div>
                      {more === it.src && (
                        <div className="flex flex-wrap items-center gap-1.5 px-2.5 pb-2 pl-9">
                          {isCluster(it) && <p className="w-full text-[11px] text-muted">{[it.warn, accessText(it.row)].filter(Boolean).join(' ')}</p>}
                          <button type="button" className={small} onClick={() => rename(it)}>{isCluster(it) ? 'Rename' : it.row.note ? 'Rename' : 'Name it'}</button>
                          {isCluster(it) && <button type="button" className={small} onClick={() => check(it)}>Test the connection</button>}
                          {isCluster(it) && <button type="button" className={small} onClick={() => setEditing(it.row)}>New kubeconfig</button>}
                          {!isCluster(it) && <a className={small} href={`/api/k8sdumps/${it.row.id}/download`} download>Download</a>}
                          <button type="button" className={`${small} text-danger`} onClick={() => remove(it)}>{isCluster(it) ? 'Remove' : 'Delete'}</button>
                        </div>
                      )}
                    </div>
                  )
                })}
              </div>
            ))}
          </div>
          {(onAdd || onUpload) && (
            <div className="mt-1 flex flex-wrap items-center gap-1.5 border-t px-1 pt-1.5">
              {onAdd && <button type="button" className={`${small} inline-flex items-center gap-1`} onClick={() => { close(); onAdd() }}><Icon.Plus size={12} /> Add a cluster</button>}
              {onUpload && <button type="button" className={`${small} inline-flex items-center gap-1`} onClick={() => { close(); onUpload() }}><Icon.Upload size={12} /> Upload a cluster-dump</button>}
              {sources.uploadedBytes > 0 && <span className="ml-auto pr-1 text-[11px] text-muted">{`Uploads use ${sizeText(sources.uploadedBytes)} of ${sizeText(sources.uploadLimitBytes)}`}</span>}
            </div>
          )}
        </div>
      )}
      {dialog}
      {editing && <AddCluster cluster={editing} onAdded={() => { setNote(`${editing.name} has its new kubeconfig.`); setEditing(null); sources.reload?.() }} onClose={() => setEditing(null)} />}
    </div>
  )
}

function SourceIcon({ kind }) {
  const I = KIND_ICON[kind] || Icon.Kubernetes
  return <I size={14} className="shrink-0 text-muted" />
}
