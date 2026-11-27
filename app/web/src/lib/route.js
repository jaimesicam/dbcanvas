// route.js — the address. The URL hash is "<page>" or "<page>/<section>": the page picks what
// the main area shows, and the section is the page's own to read (Settings opens on one of its
// tabs with #settings/access; a stack is #stacks/6, a node on it #stacks/6/<node id>).
// Routing looks at the page only, so a section never names a page that does not exist.

const currentHash = () => (typeof location === 'undefined' ? '' : location.hash)

// A page's address can be shorter than its id: #stacks is Database Stacks. The id stays
// what the code calls it; both spellings route there, and the short one is what is written.
// #dashboard is an old address: the Stacks page took its place as where DBCanvas opens.
const ALIAS = { stacks: 'stack-designer', dashboard: 'stack-designer' }
const ADDRESS = { 'stack-designer': 'stacks' }

export function hashPage(hash = currentHash()) {
  const p = hash.replace(/^#/, '').split('/')[0]
  return ALIAS[p] || p
}

export function hashSection(hash = currentHash()) {
  const [, ...rest] = hash.replace(/^#/, '').split('/')
  return rest.join('/')
}

// pageAddress is the hash a page is written as, with an optional section: ("stack-designer",
// "6") → "#stacks/6".
export function pageAddress(id, section = '') {
  const base = ADDRESS[id] || id
  return `#${section ? `${base}/${section}` : base}`
}

// stackAddress and parseStackSection are the stack page's section: a stack, and optionally
// the node selected on it. A node id is encoded, so one with a slash or a space survives.
export function stackSection(stackId, nodeId) {
  if (stackId == null) return ''
  return nodeId ? `${stackId}/${encodeURIComponent(nodeId)}` : String(stackId)
}
export function parseStackSection(section) {
  const [sid, ...rest] = String(section || '').split('/')
  const stackId = Number(sid)
  if (!Number.isInteger(stackId) || stackId <= 0) return { stackId: null, nodeId: null }
  const node = rest.join('/')
  return { stackId, nodeId: node ? decodeURIComponent(node) : null }
}
