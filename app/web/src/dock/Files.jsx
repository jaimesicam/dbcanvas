import { createContext, useCallback, useContext, useState } from 'react'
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
  const [open, setOpen] = useState([]) // [{ key, kind: 'node' | 'buckets', stackId, nodeId, nodeLabel, buckets }]
  // openFiles opens a file manager, or shows the one already open on that node.
  const openFiles = useCallback((f) => {
    const key = `${f.kind || 'node'}:${f.stackId}:${f.nodeId}`
    setOpen((o) => (o.some((x) => x.key === key) ? o : [...o, { ...f, kind: f.kind || 'node', key }]))
  }, [])
  const close = (key) => setOpen((o) => o.filter((x) => x.key !== key))
  return (
    <FilesCtx.Provider value={{ openFiles }}>
      {children}
      {open.map((f) => (f.kind === 'buckets'
        ? <SeaweedFileManager key={f.key} stackId={f.stackId} nodeId={f.nodeId} nodeLabel={f.nodeLabel} buckets={f.buckets} onClose={() => close(f.key)} />
        : <FileManager key={f.key} stackId={f.stackId} nodeId={f.nodeId} nodeLabel={f.nodeLabel} onClose={() => close(f.key)} />))}
    </FilesCtx.Provider>
  )
}
