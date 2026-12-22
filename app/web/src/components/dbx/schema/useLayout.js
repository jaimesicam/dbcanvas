// useLayout: how the Explorer is divided, kept in the browser: the list's width, the editor's
// height when it is above the result and its width when it is beside it, and whether MongoDB's builder
// is open.
import { useSyncExternalStore } from 'react'

const KEY = 'dbcanvas-dbx-layout'
export const LAYOUT = { treeW: 300, beside: false, editorH: 220, editorW: 560, builder: true }
const LIMITS = { treeW: [200, 620], editorH: [90, 640], editorW: [240, 1600] }

// readLayout keeps what is a number within its limits, so a value from another version or another
// screen cannot leave a pane that cannot be found again.
export function readLayout(text) {
  let v = {}
  try { v = JSON.parse(text || '{}') || {} } catch { /* as if nothing was kept */ }
  const out = { ...LAYOUT, beside: v.beside === true, builder: v.builder !== false }
  for (const [k, [lo, hi]] of Object.entries(LIMITS)) if (Number.isFinite(v[k])) out[k] = Math.min(hi, Math.max(lo, v[k]))
  return out
}

let now = null
const listeners = new Set()
const get = () => {
  if (!now) { let t = ''; try { t = localStorage.getItem(KEY) } catch { /* storage off */ } now = readLayout(t) }
  return now
}
let saving = 0
export function setLayout(patch) {
  const next = readLayout(JSON.stringify({ ...get(), ...(typeof patch === 'function' ? patch(get()) : patch) }))
  now = next
  listeners.forEach((f) => f())
  // A drag is many changes a second and one thing to keep.
  clearTimeout(saving)
  saving = setTimeout(() => { try { localStorage.setItem(KEY, JSON.stringify(next)) } catch { /* not kept */ } }, 300)
}
const subscribe = (f) => { listeners.add(f); return () => listeners.delete(f) }
export const useLayout = () => useSyncExternalStore(subscribe, get, () => LAYOUT)
