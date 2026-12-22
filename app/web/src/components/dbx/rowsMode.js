// How rows are read (Grid, Records, Transposed) on the pages that have no tab to keep it: what runs
// across members, a check, a plan. One choice for each kind of result, kept in the browser.
import { useState, useSyncExternalStore } from 'react'

const KEY = 'dbcanvas-dbx-rows'
const MODES = ['grid', 'records', 'transposed']

export function readModes(text) {
  let v = {}
  try { v = JSON.parse(text || '{}') || {} } catch { /* as if nothing was kept */ }
  return Object.fromEntries(Object.entries(v).filter(([, m]) => MODES.includes(m)))
}

let now = null
const subs = new Set()
const get = () => {
  if (!now) { let t = ''; try { t = localStorage.getItem(KEY) } catch { /* storage off */ } now = readModes(t) }
  return now
}
export function setRowsMode(what, mode) {
  now = readModes(JSON.stringify({ ...get(), [what]: mode }))
  try { localStorage.setItem(KEY, JSON.stringify(now)) } catch { /* not kept */ }
  subs.forEach((f) => f())
}
const NONE = {}
// useRowsMode is '' until somebody has chosen.
export const useRowsMode = (what) => useSyncExternalStore((f) => { subs.add(f); return () => subs.delete(f) }, get, () => now || NONE)[what] || ''

// useCellMode is the choice of one result of a notebook: it lasts as long as the page, and is not a
// part of the notebook, so it is neither saved nor exported.
const cellModes = new Map()
export function useCellMode(key) {
  const [mine, setMine] = useState('grid')
  const kept = useSyncExternalStore((f) => { subs.add(f); return () => subs.delete(f) }, () => cellModes.get(key), () => cellModes.get(key))
  if (!key) return [mine, setMine]
  return [kept || 'grid', (m) => setCellMode(key, m)]
}
export function setCellMode(key, mode) {
  cellModes.set(key, mode)
  subs.forEach((f) => f())
}
