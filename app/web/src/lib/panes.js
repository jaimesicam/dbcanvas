// panes.js — a second pane beside the app. The pane is DBCanvas again, in a frame of its own
// (the same address with ?pane=1): its own pages, its own address, its own working windows.
// Nothing is shared between the two but the account, so both can be on the same stack or the
// same capture, or on anything else, and neither follows the other.
//
// The split is this browser tab's: whether it is on, where the pane was, and how wide. A
// reload keeps it; a copied link opens the one page it names.

// EMBEDDED says this app is the one in the pane. It shows a slimmer top bar, has a button to
// close itself, and cannot split again.
export const EMBEDDED = typeof window !== 'undefined' && window.parent !== window && /[?&]pane=/.test(location.search)

const KEY = 'dbcanvas.split'

// clampRatio keeps the app between a quarter and three quarters of the width, so neither
// side can be dragged down to nothing.
export function clampRatio(r) {
  const n = Number(r)
  return Number.isFinite(n) ? Math.min(75, Math.max(25, n)) : 50
}

export function loadSplit() {
  try {
    const v = JSON.parse(sessionStorage.getItem(KEY) || 'null')
    if (v && typeof v === 'object') return { on: v.on === true, address: typeof v.address === 'string' ? v.address : '', ratio: clampRatio(v.ratio) }
  } catch { /* storage off, or not ours */ }
  return { on: false, address: '', ratio: 50 }
}

export function saveSplit(s) {
  try { sessionStorage.setItem(KEY, JSON.stringify({ on: !!s.on, address: s.address || '', ratio: clampRatio(s.ratio) })) } catch { /* storage off */ }
}

// paneSrc is the pane's frame address for a page address ("#stacks/6"): this app, marked as
// the pane.
export function paneSrc(address = '') {
  const hash = address && address !== '#' ? (address.startsWith('#') ? address : `#${address}`) : ''
  return `${typeof location === 'undefined' ? '/' : location.pathname}?pane=1${hash}`
}
