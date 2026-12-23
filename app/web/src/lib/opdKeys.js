// opdKeys.js: the keyboard of the Operator debugger's Step tab, one table. The page asks it what a key
// press means (opdKey); the buttons, the list behind "?" and the ⌘K entries are written from it.
//
//   id: the action. on: the combinations. what: what it does. needs: 'stopped' | 'running' | 'pass'
//   (stopped inside a reconcile) for what the operator has to be doing. short: the button's words.
// Mod is ⌘ on a Mac and Ctrl elsewhere.

const mac = () => typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || '')

export const KEYS = [
  { id: 'continue', on: ['F8'], label: 'Continue', what: 'Let the operator run on', needs: 'stopped', icon: 'Play', find: 'resume go run' },
  { id: 'pause', on: ['Shift+F8'], label: 'Pause', what: 'Stop the operator where it is', needs: 'running', icon: 'Pause', find: 'halt stop break' },
  { id: 'next', on: ['F10'], label: 'Over', what: 'Step over: run this line', needs: 'stopped', icon: 'StepOver', find: 'step next line' },
  { id: 'stepIn', on: ['F11'], label: 'Into', what: 'Step into the function this line calls', needs: 'stopped', icon: 'StepInto', find: 'step in' },
  { id: 'stepOut', on: ['Shift+F11'], label: 'Out', what: 'Step out: run to where this function returns', needs: 'stopped', icon: 'StepOut', find: 'step return' },
  { id: 'toCursor', on: ['Mod+F10', 'Alt+click'], label: 'To cursor', what: 'Run to the selected line', needs: 'attached', icon: 'Pointer', find: 'run to line' },
  { id: 'toApi', on: ['F9'], label: 'To the next API call', short: 'Next API call', what: 'Run to the next write to the Kubernetes API', needs: 'stopped', icon: 'Kubernetes', find: 'run create update patch delete' },
  { id: 'toDb', on: ['Shift+F9'], label: 'To the next database call', short: 'Next database call', what: 'Run to the next statement sent to a database', needs: 'stopped', icon: 'Database', find: 'run query sql' },
  { id: 'finishRun', on: ['Mod+F8'], label: 'Finish this pass, then run', short: 'Finish, then run', what: 'Run to the end of this pass, show what it returned, and let the operator run', needs: 'pass', icon: 'Check', find: 'finish leave return reconcile' },
  { id: 'finishStay', on: ['Mod+Shift+F8'], label: 'Finish this pass and stop', short: 'Finish and stop', what: 'Run to the end of this pass and stay stopped there', needs: 'pass', icon: 'Eye', find: 'finish return reconcile' },
  { id: 'file', on: ['Mod+P'], label: 'Go to a file', what: 'Go to a file', icon: 'File', find: 'open source quick' },
  { id: 'func', on: ['Mod+Shift+O'], label: 'Go to a function', what: 'Go to a function', icon: 'Code', find: 'open symbol quick' },
  { id: 'search', on: ['Mod+Shift+F'], label: 'Search in the source', what: 'Search in the source', icon: 'Search', find: 'find grep text' },
  { id: 'line', on: ['G'], label: 'Go to a line', what: 'Go to a line of this file: type its number', icon: 'Arrow', find: 'number jump' },
  { id: 'toggle', on: ['Enter'], what: 'On a line number: set a stop, or remove it', here: 'gutter' },
  { id: 'rule', on: ['Shift+Enter'], what: 'On a line number: open the rule of its marker', here: 'gutter' },
  { id: 'lines', on: ['ArrowUp', 'ArrowDown'], what: 'On a line number: the line above or below', here: 'gutter' },
  { id: 'menu', on: ['Shift+F10'], what: 'On a line number: everything that can be done there', here: 'gutter' },
  { id: 'definition', on: ['Mod+click'], what: 'On a name: go to where it is defined', here: 'gutter' },
  { id: 'watch', on: ['click'], what: 'On a name, while stopped: keep its value in the watches', here: 'gutter' },
]
const BY_ID = new Map(KEYS.map((k) => [k.id, k]))

function matches(e, combo) {
  const parts = combo.split('+')
  const key = parts.pop()
  if (key === 'click') return false
  const mod = mac() ? e.metaKey : e.ctrlKey
  const other = mac() ? e.ctrlKey : e.metaKey
  if (other || parts.includes('Mod') !== !!mod || parts.includes('Alt') !== !!e.altKey || parts.includes('Shift') !== !!e.shiftKey) return false
  return e.key === key || (key.length === 1 && String(e.key).toLowerCase() === key.toLowerCase())
}

// opdKey is the action of a key press, or ''. The keys of the gutter belong to the gutter. A key without
// Ctrl or ⌘ and without a function key is text inside a field: `typing` says that the focus is in one.
export function opdKey(e, { typing = false } = {}) {
  if (e.defaultPrevented) return ''
  const k = KEYS.find((x) => !x.here && x.on.some((c) => matches(e, c)))
  return !k || (typing && k.id === 'line') ? '' : k.id
}
export const gutterKey = (e) => KEYS.find((x) => x.here && x.on.some((c) => matches(e, c)))?.id || ''

const SIGN = { ArrowUp: '↑', ArrowDown: '↓' }
export const keyCaps = (combo) => combo.split('+').map((k) => (k === 'Mod' ? (mac() ? '⌘' : 'Ctrl') : mac() && k === 'Alt' ? '⌥' : mac() && k === 'Shift' ? '⇧' : SIGN[k] || k))
export const keyText = (id) => keyCaps(BY_ID.get(id).on[0]).join(mac() ? '' : '+')

// can says whether an action is possible now, and why not. now is { status, pass, driving, line }.
export function can(id, now) {
  const needs = BY_ID.get(id)?.needs
  if (!needs) return { ok: true }
  const attached = now.status === 'running' || now.status === 'stopped'
  if (!attached) return { ok: false, why: 'Attach to the operator first' }
  if (!now.driving) return { ok: false, why: 'Somebody else is driving: take over first' }
  if (needs === 'running') return now.status === 'running' ? { ok: true } : { ok: false, why: 'The operator is already stopped' }
  if (needs === 'attached') return now.line ? { ok: true } : { ok: false, why: 'Select a line of the source first' }
  if (now.status !== 'stopped') return { ok: false, why: 'The operator is running: stop it first' }
  if (needs === 'pass' && !now.pass) return { ok: false, why: 'It is not stopped inside a pass' }
  return { ok: true }
}

// opdShortcuts is the page's part of the shortcut sheet (components/Shortcuts.jsx).
export const opdShortcuts = () => [{ area: 'Operator debugger',
  keys: KEYS.map((k) => [k.on.flatMap((c, i) => [...(i ? ['or'] : []), ...keyCaps(c)]), k.what]) }]

// opdCommands is the page's part of ⌘K (lib/commands.js): what can be done now.
export const opdCommands = (now) => KEYS.filter((k) => !k.here && can(k.id, now).ok)
  .map((k) => ({ id: k.id, label: `Debugger: ${k.label}`, hint: keyCaps(k.on[0]).join(' '), icon: k.icon, find: `operator debugger ${k.find}` }))
