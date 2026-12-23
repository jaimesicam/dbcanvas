// The keyboard of Kubernetes States: one table. The page asks it what a key press means
// (k8sKey), and the shortcut sheet and the ⌘K commands are written from it.
//
//   id: the action. on: the keys, a pair being pressed one after the other. what: what it does.
//   needs: 'object' for a key that acts on the selected or focused card, 'time' for one that needs
//   a recording. sheet: false keeps it out of the list (the pair is listed once).

export const KEYS = [
  { id: 'move', on: [['←'], ['→'], ['↑'], ['↓']], what: 'Move between cards' },
  { id: 'open', on: [['Enter']], what: 'Open the card', needs: 'object' },
  { id: 'tab.why', on: [['w']], what: 'Why it is not healthy', needs: 'object' },
  { id: 'tab.logs', on: [['l']], what: 'Its logs', needs: 'object' },
  { id: 'tab.yaml', on: [['y']], what: 'Its YAML', needs: 'object' },
  { id: 'tab.history', on: [['h']], what: 'Its history', needs: 'object' },
  { id: 'tab.related', on: [['r']], what: 'What it is related to', needs: 'object' },
  { id: 'pin', on: [['p']], what: 'Pin its pane, or unpin it', needs: 'object' },
  { id: 'query', on: [['/']], what: 'Go to the query line' },
  { id: 'prev', on: [['[']], what: 'Previous change', needs: 'time' },
  { id: 'next', on: [[']']], what: 'Next change', needs: 'time' },
  { id: 'play', on: [['Space']], what: 'Play or pause the replay', needs: 'time' },
  { id: 'view.owners', on: [['g', 'o']], what: 'Owners view' },
  { id: 'view.kinds', on: [['g', 'k']], what: 'Kinds view' },
  { id: 'view.nodes', on: [['g', 'n']], what: 'Nodes view' },
  { id: 'view.table', on: [['g', 't']], what: 'Table view' },
  { id: 'view.logs', on: [['g', 'l']], what: 'Logs and events' },
  { id: 'view.changes', on: [['g', 'c']], what: 'Changes' },
  { id: 'close', on: [['Esc']], what: 'Close what is open: the menu, the full pane, the pane' },
]

const NAMED = { ArrowLeft: '←', ArrowRight: '→', ArrowUp: '↑', ArrowDown: '↓', ' ': 'Space', Escape: 'Esc' }
export const keyName = (e) => NAMED[e.key] || (e.key.length === 1 ? e.key.toLowerCase() : e.key)

// k8sKey reads one key press. `before` is a first key still waiting for its second. It answers
// { id } for an action, { wait } for the first key of a pair, or null.
export function k8sKey(e, before = '') {
  if (e.metaKey || e.ctrlKey || e.altKey) return null
  const k = keyName(e)
  for (const { id, on } of KEYS) {
    for (const keys of on) {
      if (before ? keys.length === 2 && keys[0] === before && keys[1] === k : keys.length === 1 && keys[0] === k) return { id, key: k }
    }
  }
  if (!before && KEYS.some(({ on }) => on.some((keys) => keys.length === 2 && keys[0] === k))) return { wait: k }
  return null
}

// k8sShortcuts is the page's part of the shortcut sheet (components/Shortcuts.jsx).
export function k8sShortcuts() {
  return [{ area: 'Kubernetes States', keys: KEYS.map(({ on, what }) => [
    on.length > 1 ? on.map((k) => k[0]) : on[0].length === 2 ? [on[0][0], 'then', on[0][1]] : on[0], what]) }]
}

const ICON = { 'tab.logs': 'Logs', 'tab.yaml': 'Code', 'tab.related': 'Link', 'tab.history': 'Timeline', 'tab.why': 'Help', pin: 'Pin', query: 'Search', play: 'Play', open: 'Eye' }

// k8sCommands is the page's part of ⌘K. `obj` is the object the keys act on, or null; `time` says
// there is a recording to step through.
export function k8sCommands({ obj = null, time = false } = {}) {
  return KEYS.filter((k) => k.id !== 'move' && k.id !== 'close' && (k.needs !== 'object' || obj) && (k.needs !== 'time' || time))
    .map(({ id, on, what, needs }) => ({ id: id.replace('.', '-'), label: `States: ${needs === 'object' ? `${obj.name}: ${what[0].toLowerCase()}${what.slice(1)}` : what}`,
      hint: on[0].join(' then '), icon: ICON[id] || 'K8sStates', find: `kubernetes board ${id}` }))
}
