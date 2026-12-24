// route.js — the address. The URL hash is "<page>" or "<page>/<section>": the page picks what
// the main area shows, and the section is the page's own to read (Settings opens on one of its
// tabs with #settings/administration; a stack is #stacks/6, a node on it #stacks/6/<node id>).
// Routing looks at the page only, so a section never names a page that does not exist.

const currentHash = () => (typeof location === 'undefined' ? '' : location.hash)
// The address's path, without its query: "#diagnose/logs?target=6/pxc-1" → "diagnose/logs".
const pathOf = (hash) => hash.replace(/^#/, '').split('?')[0]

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
  ['log-summary', 'logs', 'Log Summary'],
  ['stalk-summary', 'pt-stalk', 'Stalk Summary'],
  ['ftdc-summary', 'ftdc', 'FTDC'],
  ['packet-inspector', 'packets', 'Packets'],
  ['core-dump', 'core-dump', 'Core dump'],
  ['case-analysis', 'analysis', 'Investigations', 'Investigations'],
  ['k8s-states', 'k8s', 'Kubernetes states', 'States'],
  ['operator-summary', 'k8s-dump', 'Operator Summary'],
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
  const [p, sub] = pathOf(hash).split('/')
  if (p === 'diagnose') return DIAGNOSE_BY_TAB[sub] || lastDiagnosePage()
  return ALIAS[p] || p
}

// isCanonicalHash says whether the address already spells the page the way pageAddress does,
// so an old spelling (#log-summary) can be rewritten in place without a new history entry.
export function isCanonicalHash(id, hash = currentHash()) {
  const want = ADDRESS[id]
  if (!want || !want.includes('/')) return true
  return pathOf(hash).startsWith(want)
}

export function hashSection(hash = currentHash()) {
  const [, ...rest] = pathOf(hash).split('/')
  return rest.join('/')
}

// A tool's address can name the node it is on: "#diagnose/logs?target=6/pxc-1". Investigate writes
// it, so Back and a copied link land on the same node; opening one picks that node (App.jsx).
// hashTarget reads it ({ stackId, nodeId } or null); withTarget adds it to an address.
export function hashTarget(hash = currentHash()) {
  const q = hash.replace(/^#/, '').split('?')[1]
  if (!q) return null
  // Read by hand rather than with URLSearchParams, which would decode the node id once more
  // than stackSection encoded it.
  const v = q.match(/(?:^|&)target=([^&]*)/)?.[1]
  if (!v) return null
  const { stackId, nodeId } = parseStackSection(v)
  return stackId && nodeId ? { stackId, nodeId } : null
}
export function withTarget(address, t) {
  const base = String(address).replace(/^#/, '').split('?')[0]
  return t?.stackId && t?.nodeId ? `#${base}?target=${stackSection(t.stackId, t.nodeId)}` : `#${base}`
}

// pageAddress is the hash a page is written as, with an optional section: ("stack-designer",
// "6") → "#stacks/6".
export function pageAddress(id, section = '') {
  const base = ADDRESS[id] || id
  return `#${section ? `${base}/${section}` : base}`
}

// returnAddress is where coming back to a page lands: the address it was left at, so the
// stack that was open is still open, rather than the page's first screen. Two things are not
// brought back: the node an address named (?target=, or a stack's selected node), because
// naming it again would pick it again over whatever was picked since. '' when the address is
// not this page's. Kubernetes States, Operator Summary and the Operator debugger keep their query: it is
// the page's own view of itself.
export function returnAddress(id, hash) {
  if (!hash || hashPage(hash) !== id) return ''
  if (id === 'stack-designer') {
    const { stackId } = parseStackSection(hashSection(hash))
    return pageAddress(id, stackSection(stackId))
  }
  if ((id === 'k8s-states' || id === 'operator-debugger' || id === 'operator-summary') && isCanonicalHash(id, hash) && !hashTarget(hash)) return hash
  return `#${pathOf(hash)}`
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
