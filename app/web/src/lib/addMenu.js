import { LANES, laneOf, laneIndex } from './lanes.js'

// addMenu.js — the one menu that adds a node to a stack: a right-click on the canvas and the
// canvas toolbar's Add both open it. Its entries are grouped by the lane each lands in (Access &
// Infra … Observability, lib/lanes.js), so the menu reads in the same order as the canvas.
//
// Recent entries come first, in a block of their own; the lanes under them never reorder, so the
// row you reached for last time is where it was. Typing filters the whole catalog at once. An
// entry that cannot be added now stays in the list, greyed, with its reason on the row ("Already
// on the canvas", "Add an Intranet node first") rather than only in a tooltip.

export const RECENT_SHOWN = 5

// addMenuSections shapes catalog entries ([{ label, role, type, group, aliases? }]) into sections
// [{ id, title, items }], each item carrying { disabled, reason } from state(item).
export function addMenuSections(items, { recent = [], query = '', state = () => ({}) } = {}) {
  const withState = (it) => ({ ...it, ...state(it) })
  const q = query.trim().toLowerCase()
  if (q) {
    const words = q.split(/\s+/)
    const text = (it) => `${it.label} ${it.role || ''} ${it.group || ''} ${it.type || ''} ${it.aliases || ''}`.toLowerCase()
    const hits = items.filter((it) => words.every((w) => text(it).includes(w)))
      .sort((a, b) => laneIndex(laneOf(a.type)) - laneIndex(laneOf(b.type)))
    return hits.length ? [{ id: 'matches', title: 'Matches', items: hits.map(withState) }] : []
  }
  const out = []
  const recents = recent.map((l) => items.find((it) => it.label === l)).filter(Boolean).slice(0, RECENT_SHOWN)
  if (recents.length) out.push({ id: 'recent', title: 'Recent', items: recents.map(withState) })
  for (const lane of LANES) {
    const mine = items.filter((it) => laneOf(it.type) === lane.id)
    if (mine.length) out.push({ id: lane.id, title: lane.label, color: lane.color, items: mine.map(withState) })
  }
  return out
}
