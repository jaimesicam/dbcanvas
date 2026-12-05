// panes.js — the main area's two panes. The shell shows one page, or two side by side: the
// focused one, which is the page the address, the breadcrumb and Refresh are about, and the
// one beside it. A page is in one pane at most, since each page is mounted once (App.jsx).
//
// The state is { active, other, activeLeft }: the focused page, the page beside it (null
// when there is no split) and which side the focused one is on. Every rule is a function
// from a state to the next, so the render checks can play them.

export const NO_SPLIT = { other: null, activeLeft: true }

// paneOpen is ordinary navigation: the focused pane shows the page. A page that is already
// beside it is not opened twice; the focus goes to it instead, and neither pane moves.
export function paneOpen(p, id) {
  if (!id || id === p.active) return p
  if (id === p.other) return { active: id, other: p.active, activeLeft: !p.activeLeft }
  return { ...p, active: id }
}

// paneBeside opens the page in the other pane and goes to it, splitting when there is one
// pane. The page that was focused stays on its side.
export function paneBeside(p, id) {
  if (!id || id === p.active) return p
  if (id === p.other) return paneOpen(p, id)
  return { active: id, other: p.active, activeLeft: p.other ? !p.activeLeft : false }
}

// paneClose ends the split, keeping the focused pane.
export function paneClose(p) {
  return p.other ? { active: p.active, ...NO_SPLIT } : p
}

// paneSwap exchanges the sides; the focus stays on its page.
export function paneSwap(p) {
  return p.other ? { ...p, activeLeft: !p.activeLeft } : p
}

// paneDrop takes a page out of the panes when it can no longer be shown (hidden by a
// setting, or not a guest's to see).
export function paneDrop(p, id) {
  return p.other === id ? paneClose(p) : p
}

// The split is this browser tab's: what is beside the page in the address, which side, and
// how wide. A reload keeps it; a copied link opens the one page it names.
const KEY = 'dbcanvas.panes'
export function loadSplit() {
  try {
    const v = JSON.parse(sessionStorage.getItem(KEY) || 'null')
    if (v && typeof v.other === 'string') return { other: v.other, activeLeft: v.activeLeft !== false, ratio: clampRatio(v.ratio), address: typeof v.address === 'string' ? v.address : '' }
  } catch { /* storage off, or not ours */ }
  return { ...NO_SPLIT, ratio: 50 }
}
export function saveSplit(p, ratio, address = '') {
  try {
    if (p.other) sessionStorage.setItem(KEY, JSON.stringify({ other: p.other, activeLeft: p.activeLeft, ratio, address }))
    else sessionStorage.removeItem(KEY)
  } catch { /* storage off */ }
}

// besideAddress is where the page beside the one in the address was left ('' when the page
// is not the one beside, or was left on its first screen). The address bar holds the focused
// page only, so after a reload this is how the other pane's page opens what it had open: a
// page reads it where it would have read the address.
export function besideAddress(id) {
  const v = loadSplit()
  return v.other === id ? v.address || '' : ''
}

// clampRatio keeps the left pane between a quarter and three quarters of the width, so
// neither pane can be dragged down to nothing.
export function clampRatio(r) {
  const n = Number(r)
  return Number.isFinite(n) ? Math.min(75, Math.max(25, n)) : 50
}
