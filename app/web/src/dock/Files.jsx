import { createContext, useCallback, useContext, useRef, useState } from 'react'
import { useDock } from './Dock.jsx'
import FileManager from '../pages/FileManager.jsx'
import SeaweedFileManager from '../pages/SeaweedFileManager.jsx'

// Files.jsx — the file managers as working surfaces. They are opened from a stack's canvas or a
// node's panel, but they live here, above the pages, like the terminals: a file manager is a
// dock tab of its stack (dock/Dock.jsx) and stays open — listed in the top bar — when you leave
// the stack, rather than closing with the canvas that opened it.

const FilesCtx = createContext(null)
// Outside the provider (a render check) opening does nothing.
export const useFiles = () => useContext(FilesCtx) || { openFiles: () => {} }

export function FilesProvider({ children }) {
  const [open, setOpen] = useState([]) // [{ key, kind: 'node' | 'buckets', stackId, nodeId, nodeLabel, buckets, go }]
  const dock = useDock()
  const dockRef = useRef(dock)
  dockRef.current = dock
  const n = useRef(0)
  // openFiles opens a file manager, or shows the one already open on that node. path, when given,
  // is the directory to show (go changes on every call, so asking twice for /tmp goes there twice).
  const openFiles = useCallback((f) => {
    const kind = f.kind || 'node'
    const key = `${kind}:${f.stackId}:${f.nodeId}`
    const go = f.path ? { path: f.path, n: ++n.current } : null
    setOpen((o) => (o.some((x) => x.key === key)
      ? o.map((x) => (x.key === key && go ? { ...x, go } : x))
      : [...o, { ...f, kind, key, go }]))
    dockRef.current?.show(kind === 'buckets' ? `files:${f.stackId}:${f.nodeId}:buckets` : `files:${f.stackId}:${f.nodeId}`)
  }, [])
  const close = (key) => setOpen((o) => o.filter((x) => x.key !== key))
  return (
    <FilesCtx.Provider value={{ openFiles }}>
      {children}
      {open.map((f) => (f.kind === 'buckets'
        ? <SeaweedFileManager key={f.key} stackId={f.stackId} nodeId={f.nodeId} nodeLabel={f.nodeLabel} buckets={f.buckets} onClose={() => close(f.key)} />
        : <FileManager key={f.key} stackId={f.stackId} nodeId={f.nodeId} nodeLabel={f.nodeLabel} go={f.go} onClose={() => close(f.key)} />))}
    </FilesCtx.Provider>
  )
}
