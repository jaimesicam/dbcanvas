// The Database Explorer's keyboard: one table. The handlers ask it whether a key press is theirs
// (keyIs), and the list behind the ? button is written from it (components/Shortcuts.jsx), so a
// shortcut cannot be in one and not in the other.
//
//   id: [combination, or several that do the same], what it does
// Mod is ⌘ on a Mac and Ctrl elsewhere. `then` is a key pressed after it. `click` is done with the
// mouse, and `app` is handled by the application's shell: neither has a key handler here.

const mac = () => typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || '')

export const KEYS = [
  { area: 'Database Explorer', keys: [
    { id: 'run', on: ['Mod+Enter'], what: 'Run the editor' },
    { id: 'runAt', on: ['Mod+Shift+Enter'], what: 'Run the selected text, or the statement at the cursor' },
    { id: 'runMembers', on: ['Mod+Alt+Enter'], what: 'Run it on every member of the cluster' },
    { id: 'explain', on: ['Mod+E'], what: 'Explain the selected text, or what is in the editor' },
    { id: 'cancel', on: ['Mod+.'], what: 'Cancel what is running' },
    { id: 'find', on: ['Mod+P'], what: 'Find a table, column, routine or key' },
    { id: 'palette', on: ['Mod+K'], what: 'Everything else: pages, stacks and nodes', app: true },
    { id: 'keys', on: ['?'], what: 'All shortcuts, outside a text field', app: true },
  ] },
  { area: 'Database Explorer: the editor', keys: [
    { id: 'complete', on: ['Ctrl+Space'], what: 'Complete a name, or insert a snippet, a check or a saved query' },
    { id: 'openName', on: ['Mod+click'], what: 'Open the table, collection or key under the pointer', click: true },
    { id: 'search', on: ['Mod+F'], what: 'Find and replace in the text' },
    { id: 'searchNext', on: ['Enter'], what: 'In Find: the next match' },
    { id: 'searchBack', on: ['Shift+Enter'], what: 'In Find: the previous match' },
    { id: 'comment', on: ['Mod+/'], what: 'Comment or uncomment the lines' },
    { id: 'indent', on: ['Tab'], what: 'Indent' },
    { id: 'outdent', on: ['Shift+Tab'], what: 'Indent less' },
    { id: 'nextSame', on: ['Mod+D'], what: 'Select the word, then add the next place it is in' },
    { id: 'caretAbove', on: ['Mod+Alt+ArrowUp'], what: 'Add a caret on the line above' },
    { id: 'caretBelow', on: ['Mod+Alt+ArrowDown'], what: 'Add a caret on the line below' },
    { id: 'caretAt', on: ['Alt+click'], what: 'Add a caret there, or remove it', click: true },
    { id: 'leave', on: ['Escape'], what: 'Close the list or Find, and go back to one caret' },
    { id: 'leaveTab', on: ['Escape'], then: 'Tab', what: 'Leave the editor with the keyboard' },
  ] },
  { area: 'Database Explorer: a result', keys: [
    { id: 'record', on: ['Space'], what: 'Show the row as a record' },
    { id: 'recordNext', on: ['J', 'ArrowDown'], what: 'Next record' },
    { id: 'recordBack', on: ['K', 'ArrowUp'], what: 'Previous record' },
    { id: 'recordFirst', on: ['Home'], what: 'First record' },
    { id: 'recordLast', on: ['End'], what: 'Last record' },
    { id: 'toGrid', on: ['Escape'], what: 'From the records back to the grid' },
    { id: 'cell', on: ['Enter'], what: 'Edit the cell, or open its value' },
    { id: 'extend', on: ['Shift+ArrowUp', 'Shift+ArrowDown', 'Shift+ArrowLeft', 'Shift+ArrowRight'], what: 'Select more cells' },
    { id: 'copyCell', on: ['Mod+C'], what: 'Copy the selected cells' },
    { id: 'copyRow', on: ['Mod+Shift+C'], what: 'Copy the row' },
  ] },
  { area: 'Database Explorer: the picture of the schema', keys: [
    { id: 'tablePick', on: ['Space'], what: 'Select the table' },
    { id: 'tableOpen', on: ['Enter'], what: 'Open the table' },
    { id: 'tableFocus', on: ['F'], what: 'Show only the table and what relates to it' },
  ] },
]

const BY_ID = new Map(KEYS.flatMap((g) => g.keys).map((k) => [k.id, k]))

function matches(e, combo) {
  const parts = combo.split('+')
  const key = parts.pop()
  const has = (m) => parts.includes(m)
  // Running is on ⌘⏎ and Ctrl⏎ alike, whatever the keyboard. A letter with Ctrl is a Mac's own.
  const either = key === 'Enter' && has('Mod')
  const mod = either ? e.metaKey || e.ctrlKey : mac() ? e.metaKey : e.ctrlKey
  const other = !either && (mac() ? e.ctrlKey : e.metaKey)
  const wantsCtrl = has('Ctrl') // Ctrl itself, on a Mac too
  if (wantsCtrl ? !e.ctrlKey || e.metaKey : has('Mod') !== !!mod || other) return false
  if (has('Alt') !== !!e.altKey) return false
  // A sign can need Shift on one keyboard and not on another.
  if ((key.length > 1 || /[A-Z]/.test(key)) && has('Shift') !== !!e.shiftKey) return false
  if (key === 'Space') return e.key === ' ' || e.code === 'Space'
  return e.key === key || (key.length === 1 && String(e.key).toLowerCase() === key.toLowerCase())
}

// keyIs says whether a key press is this shortcut. One that somebody else has taken is not.
export function keyIs(e, id) {
  const k = BY_ID.get(id)
  if (!k || k.click || k.app) throw new Error(`no such shortcut: ${id}`)
  return !e.defaultPrevented && k.on.some((c) => matches(e, c))
}

const SIGN = { ArrowUp: '↑', ArrowDown: '↓', ArrowLeft: '←', ArrowRight: '→', Escape: 'Esc' }
// keyCaps is a combination as the keys to draw.
export const keyCaps = (combo) => combo.split('+').map((k) => (k === 'Mod' ? (mac() ? '⌘' : 'Ctrl') : k === 'Alt' && mac() ? '⌥' : SIGN[k] || k))
export const keyText = (id) => keyCaps(BY_ID.get(id).on[0]).map((k) => (k === 'Enter' ? '⏎' : k)).join(mac() ? '' : '+')

// explorerKeys is the table as the list of shortcuts shows it.
export const explorerKeys = () => KEYS.map((g) => ({ area: g.area,
  keys: g.keys.map((k) => [[...k.on.flatMap((c, i) => [...(i ? ['or'] : []), ...keyCaps(c)]), ...(k.then ? ['then', ...keyCaps(k.then)] : [])], k.what]) }))
