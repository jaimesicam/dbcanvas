import { useSyncExternalStore } from 'react'

// terminalFont.js — the size of the text in terminals, set from a terminal window's top bar
// (dock/Dock.jsx). One size for every terminal in this browser, kept in localStorage: it suits
// the screen in front of the user more than the account. Cluster Cadet's terminals
// (clustercadet/web/static/term.js) read and write the same key, so a change in either one
// reaches the other through the storage event.

export const TERM_FONT_KEY = 'dbcanvas-term-font-size'
export const TERM_FONT_DEFAULT = 13
export const TERM_FONT_SIZES = [10, 11, 12, 13, 14, 15, 16, 18, 20, 22, 24]
const MIN = TERM_FONT_SIZES[0]
const MAX = TERM_FONT_SIZES[TERM_FONT_SIZES.length - 1]

// clampFontSize is a stored or asked-for size made a usable one: a whole number in range, the
// default for anything unreadable.
export function clampFontSize(v) {
  const n = Math.round(Number(v))
  if (!Number.isFinite(n) || n <= 0) return TERM_FONT_DEFAULT
  return Math.max(MIN, Math.min(MAX, n))
}

// stepFontSize is the next size in the list, up (dir 1) or down (dir -1), from any size.
export function stepFontSize(size, dir) {
  const n = clampFontSize(size)
  if (dir > 0) return TERM_FONT_SIZES.find((s) => s > n) ?? MAX
  return [...TERM_FONT_SIZES].reverse().find((s) => s < n) ?? MIN
}

export function readTermFontSize() {
  try { return clampFontSize(globalThis.localStorage?.getItem(TERM_FONT_KEY) ?? TERM_FONT_DEFAULT) } catch { return TERM_FONT_DEFAULT }
}

const listeners = new Set()
let current = null
const get = () => (current ??= readTermFontSize())
const notify = () => { for (const f of listeners) f() }

export function setTermFontSize(v) {
  const n = clampFontSize(v)
  if (n === get()) return
  current = n
  try {
    if (n === TERM_FONT_DEFAULT) globalThis.localStorage?.removeItem(TERM_FONT_KEY)
    else globalThis.localStorage?.setItem(TERM_FONT_KEY, String(n))
  } catch { /* private mode: this page keeps it until reload */ }
  notify()
}

// A change made in another document of this origin (the Cluster Cadet page, another tab).
if (typeof window !== 'undefined') {
  window.addEventListener('storage', (e) => {
    if (e.key !== TERM_FONT_KEY && e.key !== null) return
    const n = readTermFontSize()
    if (n !== current) { current = n; notify() }
  })
}

export function subscribeTermFontSize(f) {
  listeners.add(f)
  return () => listeners.delete(f)
}

// useTermFontSize is the size now; the component redraws when it changes.
export function useTermFontSize() {
  return useSyncExternalStore(subscribeTermFontSize, get, () => TERM_FONT_DEFAULT)
}
