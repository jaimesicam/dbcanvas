// canvasKeys.js — moving around the stack canvas from the keyboard. The canvas takes focus like
// any control (Tab reaches it); then the arrow keys move the selection to the nearest card in that
// direction, Enter opens its menu, [ and ] step through the selected node's connections, Escape
// goes from a cluster member to its cluster and from there to nothing, and Delete asks to delete.
//
// nextInDirection is the arrow-key move: among items ([{ id, x, y, w, h }]), the one nearest to
// from's centre on the side of dir ('left' | 'right' | 'up' | 'down'), counting a step across the
// direction twice as far as a step along it — so ↓ goes to the card below, not the one diagonally
// nearer. null when nothing lies that way.
export function nextInDirection(items, from, dir) {
  if (!from) return null
  const c = (r) => ({ x: r.x + r.w / 2, y: r.y + r.h / 2 })
  const o = c(from)
  let best = null
  let bestScore = Infinity
  for (const it of items) {
    if (it.id === from.id) continue
    const p = c(it)
    const dx = p.x - o.x
    const dy = p.y - o.y
    const along = dir === 'right' ? dx : dir === 'left' ? -dx : dir === 'down' ? dy : -dy
    const across = dir === 'left' || dir === 'right' ? Math.abs(dy) : Math.abs(dx)
    if (along <= 1) continue
    const score = along + 2 * across
    if (score < bestScore) { bestScore = score; best = it }
  }
  return best
}

// firstItem is where the keyboard starts on a canvas with nothing selected: the top-left card.
export function firstItem(items) {
  return items.slice().sort((a, b) => (a.x - b.x) || (a.y - b.y))[0] || null
}

// ARROWS maps the arrow keys to directions.
export const ARROWS = { ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down' }
