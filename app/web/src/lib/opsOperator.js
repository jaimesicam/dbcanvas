// opsOperator.js: what the Operator tab works out from GET /api/opsummary/operator. Pure functions.

export const LEVELS = { error: ['bad', 'Error'], warn: ['warn', 'Warning'], info: ['none', 'Information'], debug: ['none', 'Debug'] }
export const levelOf = (l) => LEVELS[l] || LEVELS.info
const SEVERITY = { error: 'critical', warn: 'warning', info: 'note', debug: 'note' }

// Start-up and library chatter: true, and rarely what somebody looks for.
const loud = (g) => g.level === 'error' || g.level === 'warn'

// VIEWS: which messages the list shows.
export const VIEWS = [['notable', 'Errors, warnings and what keeps coming back'], ['errors', 'Errors and warnings'], ['all', 'Every message']]
const IN = { notable: (g) => loud(g) || (g.ongoing && g.count >= 5), errors: loud, all: () => true }
export const SORTS = [['worst', 'Worst first'], ['count', 'Most often'], ['last', 'Newest first'], ['first', 'In the order they began']]
const BY = { count: (a, b) => b.count - a.count, last: (a, b) => (b.last || 0) - (a.last || 0), first: (a, b) => (a.first || 0) - (b.first || 0) }

// shownGroups are the messages on screen: the view, the words looked for, the chips of the page.
export function shownGroups(groups, { view = 'notable', sort = 'worst', text = '' } = {}, matches = () => true) {
  const q = text.trim().toLowerCase()
  const has = (g) => !q || [g.message, g.obj?.name, g.controller, g.sample].some((s) => (s || '').toLowerCase().includes(q))
  const out = (groups || []).filter((g) => (IN[view] || IN.all)(g) && has(g) && matches(g.obj || null, SEVERITY[g.level]))
  return BY[sort] ? [...out].sort(BY[sort]) : out // the server sends the worst first
}

// The object's own name stands beside the message; in it, its place is marked.
export const messageParts = (text) => String(text || '').split(/(<name>|<n>|<id>|<address>|<time>)/).filter(Boolean).map((t) => ({ t, gap: /^<\w+>$/.test(t) }))
export const GAPS = { '<name>': 'the name of the object', '<n>': 'a number', '<id>': 'an id', '<address>': 'an address', '<time>': 'a time' }

// barsOf are heights in percent, 0 for none; the least is still seen.
export function barsOf(bars) {
  const top = Math.max(1, ...(bars || []))
  return (bars || []).map((n) => (n > 0 ? Math.max(12, Math.round((n / top) * 100)) : 0))
}

export const seriesName = (p) => (p.controller || '').replace(/-controller$/, '')

// releaseText names what the source was read from.
export const releaseText = (c) => (c?.version ? `release ${c.version}` : c?.commit ? `commit ${c.commit.slice(0, 12)}` : '')

// operatorNames tells the operators of a capture apart: by name, with the namespace when two share it.
export function operatorNames(ops) {
  return (ops || []).map((o) => {
    const twins = ops.filter((x) => x.label === o.label)
    const where = o.obj?.ns || o.deploy?.ns || ''
    if (twins.length < 2) return o.label
    const same = twins.filter((x) => (x.obj?.ns || x.deploy?.ns || '') === where).length > 1
    return `${o.label} · ${same ? o.obj?.name || where : where}`
  })
}
