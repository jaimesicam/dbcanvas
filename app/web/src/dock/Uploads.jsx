import { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Icon } from '../components/Icons.jsx'
import { Button } from '../components/ui.jsx'
import { stackApi } from '../lib/stackApi.js'
import { fmtBytes } from '../lib/dashApi.js'
import { useFiles } from './Files.jsx'
import { useDock, inScope, addressOf } from './Dock.jsx'

// Uploads.jsx — files copied onto a node (dropped on its card, or "Upload files…" in its menu),
// each a small card in the bottom-right corner that shows the copy's progress and how it ended,
// the way a browser shows its downloads. It lives above the pages, like the file managers, so
// leaving the stack does not lose a copy that is running.
//
// A copy has two halves, and they differ in kind:
//   uploading  — bytes on the wire: a real percentage, and safe to cancel (the server has not
//                finished reading the body, so nothing is written into the node yet).
//   extracting — the body is in and the server is unpacking it into the node. There is no
//                percentage, and stopping now would leave a partial copy, so Cancel is withdrawn.
// A finished or cancelled copy's card goes by itself after a few seconds (not while the pointer
// is on it); a failed one stays until it is closed.

const UploadsCtx = createContext(null)
// Outside the provider (a render check) a copy does nothing.
export const useUploads = () => useContext(UploadsCtx) || { startUpload: () => {} }

// UPLOAD_DEST is where a dropped file lands: every node has it and anyone may write there. Files
// (the file manager) moves it on from there.
export const UPLOAD_DEST = '/tmp'

// copyWhat names what is being copied: the file ("notes.txt"), the folder ("logs/ (12 files)"), or
// how many ("3 files").
export function copyWhat(paths) {
  const n = paths.length
  if (n === 1) return paths[0].split('/').pop()
  const tops = [...new Set(paths.map((p) => p.split('/')[0]))]
  if (tops.length === 1 && paths[0].includes('/')) return `${tops[0]}/ (${n} files)`
  return `${n} files`
}

// uploadSummary is the line a copy shows, in words: "Copying notes.txt to pg-01:/tmp".
export function uploadSummary(u) {
  const files = u.what || `${u.count} file${u.count === 1 ? '' : 's'}`
  const where = `${u.label}:${u.dest}`
  if (u.phase === 'uploading') return `Copying ${files} to ${where}`
  if (u.phase === 'extracting') return `Unpacking ${files} on ${where}`
  if (u.phase === 'done') return `Copied ${files} to ${where}`
  if (u.phase === 'cancelled') return `Cancelled: nothing was written to ${u.label}`
  return `Copy to ${where} failed`
}

// uploadDetail is the quieter line under it: how far, how big, or why it failed.
export function uploadDetail(u) {
  if (u.phase === 'uploading') {
    if (!u.wire) return 'Starting…'
    return `${Math.min(100, Math.round((u.sent / u.wire) * 100))}% · ${fmtBytes(u.sent)} of ${fmtBytes(u.wire)}`
  }
  if (u.phase === 'extracting') return 'Writing it on the node. Too late to cancel: stopping now would leave a partial copy.'
  if (u.phase === 'done') return fmtBytes(u.total)
  if (u.phase === 'cancelled') return u.what
  return u.message || 'unknown error'
}

export function UploadsProvider({ children }) {
  const [list, setList] = useState([]) // [{ id, stackId, nodeId, label, dest, count, total, phase, sent, wire, message }]
  const aborts = useRef(new Map())
  const seq = useRef(0)
  const patch = (id, p) => setList((l) => l.map((u) => (u.id === id ? { ...u, ...(typeof p === 'function' ? p(u) : p) } : u)))

  // startUpload copies files ([{ path, file }]) into a node, and opens its tab in a window.
  const startUpload = useCallback(async ({ stackId, nodeId, label, files, dest = UPLOAD_DEST }) => {
    const id = `upload:${stackId}:${nodeId}:${++seq.current}`
    const total = files.reduce((n, f) => n + f.file.size, 0)
    const what = copyWhat(files.map((f) => f.path))
    setList((l) => [...l, { id, stackId, nodeId, label, dest, what, count: files.length, total, phase: 'uploading', sent: 0, wire: 0 }])
    const ctrl = new AbortController()
    aborts.current.set(id, ctrl)
    try {
      const r = await stackApi.nodeUpload(stackId, nodeId, dest, files, {
        signal: ctrl.signal,
        onProgress: (sent, wire) => patch(id, (u) => (u.phase === 'uploading' ? { sent, wire } : {})),
        onSent: () => patch(id, (u) => (u.phase === 'uploading' ? { phase: 'extracting' } : {})),
      })
      patch(id, (u) => ({ phase: 'done', count: r?.files?.length ?? u.count }))
    } catch (err) {
      patch(id, { phase: err.aborted ? 'cancelled' : 'error', message: err.message })
    } finally {
      aborts.current.delete(id)
    }
  }, [])

  const close = (id) => setList((l) => l.filter((u) => u.id !== id))
  return (
    <UploadsCtx.Provider value={{ startUpload }}>
      {children}
      {list.length > 0 && typeof document !== 'undefined' && createPortal(
        <div role="region" aria-label="Copies to nodes" data-uploads=""
          className="fixed right-4 bottom-4 z-[60] flex w-[22rem] max-w-[calc(100vw-2rem)] flex-col gap-2">
          {list.map((u) => <UploadCard key={u.id} u={u} onCancel={() => aborts.current.get(u.id)?.abort()} onClose={() => close(u.id)} />)}
        </div>,
        document.body,
      )}
    </UploadsCtx.Provider>
  )
}

const HIDE_AFTER = 6000

export function UploadCard({ u, onCancel, onClose }) {
  const { openFiles } = useFiles()
  const dock = useDock()
  const [hover, setHover] = useState(false)
  const live = u.phase === 'uploading' || u.phase === 'extracting'
  const pct = u.wire > 0 ? Math.min(100, Math.round((u.sent / u.wire) * 100)) : 0
  const ended = u.phase === 'done' || u.phase === 'cancelled'

  useEffect(() => {
    if (!ended || hover) return undefined
    const t = setTimeout(onClose, HIDE_AFTER)
    return () => clearTimeout(t)
  }, [ended, hover]) // eslint-disable-line react-hooks/exhaustive-deps

  // The file manager belongs to the node's stack: from elsewhere, go there first.
  const showFiles = () => {
    const at = { page: 'stack-designer', stackId: u.stackId }
    if (dock && !inScope(at, dock.scope)) location.hash = addressOf(at)
    openFiles({ stackId: u.stackId, nodeId: u.nodeId, nodeLabel: u.label, path: u.dest })
    onClose()
  }

  const tone = u.phase === 'done' ? 'text-success' : u.phase === 'error' ? 'text-danger' : u.phase === 'cancelled' ? 'text-muted' : 'text-primary'
  const icon = u.phase === 'done' ? <Icon.Check size={16} /> : u.phase === 'error' || u.phase === 'cancelled' ? <Icon.Close size={16} /> : <Icon.Upload size={16} />
  return (
    <div data-upload={u.phase} role="status" onPointerEnter={() => setHover(true)} onPointerLeave={() => setHover(false)}
      className="flex gap-3 rounded-xl border bg-surface p-3 text-sm shadow-lg">
      <div className={`mt-0.5 shrink-0 ${tone}`}>{icon}</div>
      <div className="min-w-0 flex-1 space-y-1.5">
        <div className="font-medium break-words text-fg">{uploadSummary(u)}</div>
        <div className={`text-xs break-words ${u.phase === 'error' ? 'text-danger' : 'text-muted'}`}>{uploadDetail(u)}</div>
        {live && (
          <div className="h-1.5 w-full overflow-hidden rounded-full bg-surface2" role="progressbar" aria-label="Copy progress"
            aria-valuemin={0} aria-valuemax={100} aria-valuenow={u.phase === 'uploading' ? pct : undefined}>
            {u.phase === 'uploading'
              ? <div className="h-full rounded-full bg-primary transition-[width] duration-150" style={{ width: `${pct}%` }} />
              : <div className="h-full w-1/3 animate-pulse rounded-full bg-primary" />}
          </div>
        )}
        {(u.phase === 'uploading' || u.phase === 'done') && (
          <div className="flex gap-2 pt-0.5">
            {u.phase === 'uploading' && <Button size="sm" variant="outline" onClick={onCancel}>Cancel</Button>}
            {u.phase === 'done' && <Button size="sm" variant="outline" onClick={showFiles}>Show in Files</Button>}
          </div>
        )}
      </div>
      {!live && (
        <button type="button" onClick={onClose} aria-label="Dismiss" title="Dismiss"
          className="-mt-1 -mr-1 flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-muted hover:bg-fg/[0.07] hover:text-fg">
          <Icon.Close size={13} />
        </button>
      )}
    </div>
  )
}
