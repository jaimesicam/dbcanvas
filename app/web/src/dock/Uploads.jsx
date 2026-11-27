import { createContext, useCallback, useContext, useRef, useState } from 'react'
import { DockPanel } from './Dock.jsx'
import { Icon } from '../components/Icons.jsx'
import { Button } from '../components/ui.jsx'
import { stackApi } from '../lib/stackApi.js'
import { fmtBytes } from '../lib/dashApi.js'
import { useFiles } from './Files.jsx'

// Uploads.jsx — files copied onto a node (dropped on its card, or "Upload files…" in its menu),
// each as a tab of a window of its stack that shows the copy's progress and how it ended. It lives above
// the pages, like the file managers, so leaving the stack does not lose a copy that is running.
//
// A copy has two halves, and they differ in kind:
//   uploading  — bytes on the wire: a real percentage, and safe to cancel (the server has not
//                finished reading the body, so nothing is written into the node yet).
//   extracting — the body is in and the server is unpacking it into the node. There is no
//                percentage, and stopping now would leave a partial copy, so Cancel is withdrawn.

const UploadsCtx = createContext(null)
// Outside the provider (a render check) a copy does nothing.
export const useUploads = () => useContext(UploadsCtx) || { startUpload: () => {} }

// UPLOAD_DEST is where a dropped file lands: every node has it and anyone may write there. Files
// (the file manager) moves it on from there.
export const UPLOAD_DEST = '/tmp'

// uploadSummary is the line a copy shows, in words: "Copying 2 files to pg-01:/tmp · 1.4 of 2.1 MB".
export function uploadSummary(u) {
  const files = `${u.count} file${u.count === 1 ? '' : 's'}`
  const where = `${u.label}:${u.dest}`
  if (u.phase === 'uploading') return `Copying ${files} to ${where}${u.wire ? ` · ${fmtBytes(u.sent)} of ${fmtBytes(u.wire)}` : ''}`
  if (u.phase === 'extracting') return `Unpacking ${files} on ${where}`
  if (u.phase === 'done') return `Copied ${files} to ${where}`
  if (u.phase === 'cancelled') return `Cancelled: nothing was written to ${u.label}`
  return `Copy to ${where} failed: ${u.message || 'unknown error'}`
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
    setList((l) => [...l, { id, stackId, nodeId, label, dest, count: files.length, total, phase: 'uploading', sent: 0, wire: 0 }])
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
      {list.map((u) => <UploadTab key={u.id} u={u} onCancel={() => aborts.current.get(u.id)?.abort()} onClose={() => close(u.id)} />)}
    </UploadsCtx.Provider>
  )
}

const STATUS = { uploading: 'connecting', extracting: 'connecting', done: 'connected', cancelled: 'closed', error: 'error' }

function UploadTab({ u, onCancel, onClose }) {
  const { openFiles } = useFiles()
  const live = u.phase === 'uploading' || u.phase === 'extracting'
  const pct = u.wire > 0 ? Math.min(100, Math.round((u.sent / u.wire) * 100)) : 0
  return (
    <DockPanel id={u.id} title={`Upload · ${u.label}`} icon={<Icon.Upload size={12} />} status={STATUS[u.phase]} stackId={u.stackId}
      onClose={onClose} canClose={!live} closeTitle="Cancel the copy first, or wait for it to finish">
      <div className="flex h-full flex-col gap-3 overflow-auto p-4 text-sm" data-upload={u.phase}>
        <div className="font-medium">{uploadSummary(u)}</div>
        {live && (
          <div className="h-1.5 w-full max-w-xl overflow-hidden rounded-full bg-surface2" role="progressbar" aria-label="Copy progress"
            aria-valuemin={0} aria-valuemax={100} aria-valuenow={u.phase === 'uploading' ? pct : undefined}>
            {u.phase === 'uploading'
              ? <div className="h-full rounded-full bg-primary transition-[width] duration-150" style={{ width: `${pct}%` }} />
              : <div className="h-full w-1/3 animate-pulse rounded-full bg-primary" />}
          </div>
        )}
        {u.phase === 'extracting' && <p className="text-xs text-muted">Too late to cancel: stopping now would leave a partial copy.</p>}
        <div className="flex gap-2">
          {u.phase === 'uploading' && <Button size="sm" variant="ghost" onClick={onCancel}>Cancel</Button>}
          {u.phase === 'done' && (
            <Button size="sm" variant="outline" onClick={() => openFiles({ stackId: u.stackId, nodeId: u.nodeId, nodeLabel: u.label, path: u.dest })}>
              Open {u.dest} in Files
            </Button>
          )}
          {!live && <Button size="sm" variant="ghost" onClick={onClose}>Close</Button>}
        </div>
      </div>
    </DockPanel>
  )
}
