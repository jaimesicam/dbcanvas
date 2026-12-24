// opsKeys.js: the keyboard of Operator Summary, one table. The page asks it what a key press means
// (opsKey); the list behind "?" and the ⌘K entries are written from it.

export const KEYS = [
  { id: 'next', on: ['j'], what: 'Next problem' },
  { id: 'prev', on: ['k'], what: 'Previous problem' },
  { id: 'open', on: ['Enter'], what: 'Open the problem', here: true },
  { id: 'evidence', on: ['e'], what: 'Its evidence', needs: 'problem', icon: 'Eye' },
  { id: 'timeline', on: ['t'], what: 'The timeline when it started', needs: 'problem', icon: 'Timeline' },
  { id: 'copy', on: ['c'], what: 'Copy it as a case note', needs: 'problem', icon: 'Copy' },
  { id: 'search', on: ['/'], what: 'Search the capture', icon: 'Search' },
  { id: 'back', on: ['Escape'], what: 'Close what is open: the drawer, then the problem', here: true },
]

// opsKey is the action of a key press, or ''.
export function opsKey(e) {
  if (e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented) return ''
  return KEYS.find((k) => k.on.includes(e.key))?.id || ''
}

const CAP = { Escape: 'Esc' }
// opsShortcuts is the page's part of the shortcut sheet (components/Shortcuts.jsx).
export const opsShortcuts = () => [{ area: 'Operator Summary', keys: KEYS.map((k) => [k.on.map((c) => CAP[c] || c), k.what]) }]

// opsCommands is the page's part of ⌘K. problem says that one is open or selected.
export const opsCommands = ({ problem = false } = {}) => KEYS.filter((k) => !k.here && (k.needs !== 'problem' || problem))
  .map((k) => ({ id: k.id, label: `Summary: ${k.what[0].toLowerCase()}${k.what.slice(1)}`, hint: k.on[0], icon: k.icon || 'Arrow', find: `operator summary cluster-dump ${k.id}` }))
