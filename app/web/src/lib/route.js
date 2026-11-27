// route.js — the address. The URL hash is "<page>" or "<page>/<section>": the page picks what
// the main area shows, and the section is the page's own to read (Settings opens on one of its
// tabs with #settings/administration; a stack is #stacks/6, a node on it #stacks/6/<node id>).
// Routing looks at the page only, so a section never names a page that does not exist.

const currentHash = () => (typeof location === 'undefined' ? '' : location.hash)

// A page's address can be shorter than its id: #stacks is Database Stacks. The id stays
// what the code calls it; both spellings route there, and the short one is what is written.
// #dashboard is an old address: the Stacks page took its place as where DBCanvas opens.
const ALIAS = { stacks: 'stack-designer', dashboard: 'stack-designer' }
const ADDRESS = { 'stack-designer': 'stacks' }

// Diagnose is one workspace with a tab per tool, at #diagnose/<tab>. Each tab is still a page
// of its own, so it keeps its work while another tab is shown; the tools' old addresses
// (#log-summary, #k8s-states, …) still open them, and are rewritten to the new one.
// [page id, tab address, tab label]
export const DIAGNOSE_TABS = [
  ['log-summary', 'logs', 'Logs'],
  ['stalk-summary', 'pt-stalk', 'pt-stalk'],
  ['ftdc-summary', 'ftdc', 'FTDC'],
  ['packet-inspector', 'packets', 'Packets'],
  ['core-dump', 'core-dump', 'Core dump'],
  ['k8s-states', 'k8s', 'Kubernetes'],
  ['operator-summary', 'k8s-dump', 'Cluster dump'],
  ['operator-debugger', 'k8s-debugger', 'Operator debugger'],
]
export const DIAGNOSE_PAGES = DIAGNOSE_TABS.map(([id]) => id)
const DIAGNOSE_BY_TAB = Object.fromEntries(DIAGNOSE_TABS.map(([id, tab]) => [tab, id]))
for (const [id, tab] of DIAGNOSE_TABS) ADDRESS[id] = `diagnose/${tab}`

// The Diagnose tab #diagnose alone opens: the one used last in this browser, else Logs.
const LAST_DIAGNOSE = 'dbcanvas.diagnose.last'
export function lastDiagnosePage() {
  try {
    const id = sessionStorage.getItem(LAST_DIAGNOSE)
    if (DIAGNOSE_PAGES.includes(id)) return id
  } catch { /* storage off */ }
  return DIAGNOSE_PAGES[0]
}
export function rememberDiagnosePage(id) {
  if (!DIAGNOSE_PAGES.includes(id)) return
  try { sessionStorage.setItem(LAST_DIAGNOSE, id) } catch { /* storage off */ }
}

export function hashPage(hash = currentHash()) {
  const [p, sub] = hash.replace(/^#/, '').split('/')
  if (p === 'diagnose') return DIAGNOSE_BY_TAB[sub] || lastDiagnosePage()
  return ALIAS[p] || p
}

// isCanonicalHash says whether the address already spells the page the way pageAddress does,
// so an old spelling (#log-summary) can be rewritten in place without a new history entry.
export function isCanonicalHash(id, hash = currentHash()) {
  const want = ADDRESS[id]
  if (!want || !want.includes('/')) return true
  return hash.replace(/^#/, '').startsWith(want)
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
