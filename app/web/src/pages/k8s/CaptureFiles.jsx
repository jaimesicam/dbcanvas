import { useEffect, useMemo, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { k8sArchiveFiles } from '../../lib/stackApi.js'
import { plural } from '../../lib/k8sBoard.js'
import { CopyButton, boxCls } from './bits.jsx'

// CaptureFiles is the archive itself, browsable: every file pt-k8s-debug-collector wrote,
// what it is, and what it belongs to. It exists so the honest answer to "is there anything in
// this capture the board is not showing me" is no — the board draws the objects, and this is
// everything else the collector kept: the per-container logs, pt-mysql-summary's output, the
// innobackup and pgBackRest backup logs, the decoded TLS certificates, and errors.txt.
export function CaptureFiles({ source, onClose }) {
  const [tree, setTree] = useState(null)
  const [err, setErr] = useState('')
  const [open, setOpen] = useState(null)   // { path, text, truncated }
  const [filter, setFilter] = useState('')
  const api = useMemo(
    () => (source?.kind === 'dump' ? k8sArchiveFiles({ dump: source.id })
      : source?.kind === 'upload' ? k8sArchiveFiles({ upload: source.id }) : null),
    [source],
  )

  useEffect(() => {
    if (!api) return
    let alive = true
    api.list().then((r) => alive && setTree(r)).catch((e) => alive && setErr(e.message))
    return () => { alive = false }
  }, [api])

  const files = useMemo(() => {
    const q = filter.trim().toLowerCase()
    const all = tree?.files || []
    return q ? all.filter((f) => f.path.toLowerCase().includes(q)) : all
  }, [tree, filter])

  return (
    <div className="flex max-h-[32rem] min-h-0 flex-col rounded-xl border bg-surface">
      <div className="flex shrink-0 items-center justify-between gap-2 border-b px-3 py-2">
        <div className="min-w-0">
          <div className="text-xs font-semibold text-fg">Capture files</div>
          <div className="truncate text-[11px] text-muted">
            {tree ? `${plural(tree.files.length, 'file')}${tree.collectorErrors ? ` · ${plural(tree.collectorErrors, 'collection error')}` : ''}` : 'reading…'}
          </div>
        </div>
        <button title="Close" onClick={onClose} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg">
          <Icon.Close size={14} />
        </button>
      </div>
      <div className="shrink-0 border-b px-2 py-1">
        <input aria-label="Filter files" className={`${boxCls} w-full`} placeholder="Filter files" value={filter}
          onChange={(e) => setFilter(e.target.value)} />
      </div>
      {err && <div className="px-3 py-2 text-xs text-danger">{err}</div>}
      {!open && (
        <div className="min-h-0 flex-1 overflow-auto">
          {files.map((f) => (
            <button key={f.path} onClick={() => api.read(f.path).then(setOpen).catch((e) => setErr(e.message))}
              className="flex w-full items-baseline justify-between gap-2 px-3 py-1 text-left hover:bg-surface2">
              <span className="truncate font-mono text-[11px] text-fg">{f.path}</span>
              <span className="shrink-0 text-[10px] text-muted">{`${f.kind} · ${sizeLabel(f.size)}`}</span>
            </button>
          ))}
          {tree && files.length === 0 && <div className="px-3 py-2 text-xs text-muted">Nothing matches.</div>}
        </div>
      )}
      {open && (
        <div className="flex min-h-0 flex-1 flex-col">
          <div className="flex shrink-0 items-center gap-2 border-b px-2 py-1">
            <button onClick={() => setOpen(null)} className="rounded px-2 py-0.5 text-[11px] text-muted hover:bg-surface2">← files</button>
            <span className="truncate font-mono text-[11px] text-fg">{open.path}</span>
            <div className="ml-auto"><CopyButton text={open.text} title="Copy the file" /></div>
          </div>
          <div className="min-h-0 flex-1 overflow-auto bg-bg px-2 py-1 font-mono text-[11px] leading-relaxed text-fg">
            {open.truncated && <div className="pb-1 text-muted">The oldest lines are left out.</div>}
            <pre className="whitespace-pre-wrap break-all">{open.text || '(empty)'}</pre>
          </div>
        </div>
      )}
    </div>
  )
}

// sizeLabel keeps a file list readable: bytes for the small ones, KiB/MiB above that.
export function sizeLabel(n) {
  if (!(n > 0)) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${Math.round(n / 1024)} KiB`
  return `${(n / 1024 / 1024).toFixed(1)} MiB`
}
