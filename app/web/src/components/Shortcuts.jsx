import { useEffect, useRef } from 'react'
import { Icon } from './Icons.jsx'
import { explorerKeys } from '../lib/dbxKeys.js'
import { k8sShortcuts } from '../lib/k8sKeys.js'
import { opdShortcuts } from '../lib/opdKeys.js'
import { opsShortcuts } from '../lib/opsKeys.js'

// Shortcuts.jsx — the keyboard shortcut sheet, opened with "?" anywhere outside a text field.
// It lists the shortcuts the app actually has; a shortcut added in a page belongs here too,
// or nobody finds it. The Database Explorer's are its own table (lib/dbxKeys.js), which its handlers read.

const MOD = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || '') ? '⌘' : 'Ctrl'

export const SHORTCUTS = [
  { area: 'Everywhere', keys: [
    [[MOD, 'K'], 'Search pages, stacks, nodes and templates'],
    [['?'], 'This list of shortcuts'],
    [['Esc'], 'Close the menu or dialog that is open'],
    [['Shift', 'click'], 'On the rail or a Diagnose tab: open the page in the second pane'],
  ] },
  { area: 'Stacks canvas', keys: [
    [[MOD, 'Z'], 'Undo a change to the design'],
    [[MOD, 'Shift', 'Z'], 'Redo'],
    [[MOD, 'F'], 'Find a node, type or cluster on the canvas'],
    [['Delete'], 'Delete the selected nodes, link or cluster'],
    [['Esc'], 'Clear the selection, or close Find'],
  ] },
  ...explorerKeys(),
  ...k8sShortcuts(),
  ...opsShortcuts(),
  ...opdShortcuts(),
  { area: 'Scratchboard', keys: [
    [[MOD, 'Z'], 'Bring back a closed card, cleared board or removed arrow'],
    [['Delete'], 'Close the card in front'],
  ] },
  { area: 'Windows (terminals, files, web pages)', keys: [
    [['Ctrl', 'PgDn'], 'Next tab in the window you are typing in'],
    [['Ctrl', 'PgUp'], 'Previous tab'],
    [['Ctrl', 'Shift', ']'], 'Next tab (where the browser keeps Ctrl+PgDn)'],
    [['Ctrl', 'Shift', '['], 'Previous tab'],
    [['Enter'], 'On a tab: show it and type in it'],
  ] },
  { area: 'Kanban', keys: [
    [[MOD, 'Enter'], 'Save the card you are editing'],
  ] },
]

// typingIn reports whether a key press belongs to a field: "?" typed into a search box is a
// question mark, not a request for this sheet.
export function typingIn(el) {
  if (!el || !(el instanceof Element)) return false
  return !!el.closest('input, textarea, select, [contenteditable=""], [contenteditable="true"], .xterm')
}

// areas: only those that start with one of these, for a page's own list of its shortcuts.
export function ShortcutSheet({ onClose, areas }) {
  const closeRef = useRef(null)
  useEffect(() => {
    closeRef.current?.focus()
    const key = (e) => { if (e.key === 'Escape') onClose() }
    addEventListener('keydown', key)
    return () => removeEventListener('keydown', key)
  }, [onClose])
  return (
    <div className="fixed inset-0 z-[90] flex items-center justify-center bg-black/40 p-4" onMouseDown={onClose}>
      <div role="dialog" aria-modal="true" aria-labelledby="shortcuts-title" onMouseDown={(e) => e.stopPropagation()}
        className="max-h-[85vh] w-full max-w-lg overflow-auto rounded-[20px] border bg-surface p-5 shadow-2xl">
        <div className="mb-3 flex items-center gap-2">
          <h2 id="shortcuts-title" className="flex-1 text-base font-semibold">Keyboard shortcuts</h2>
          <button ref={closeRef} type="button" aria-label="Close" onClick={onClose} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Close size={14} /></button>
        </div>
        {SHORTCUTS.filter((g) => !areas || areas.some((a) => g.area.startsWith(a))).map((g) => (
          <section key={g.area} aria-label={g.area} className="mb-3 last:mb-0">
            <h3 className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-muted">{g.area}</h3>
            <dl className="divide-y rounded-lg border">
              {g.keys.map(([keys, what]) => (
                <div key={keys.join('+') + what} className="flex items-center justify-between gap-3 px-3 py-1.5 text-sm">
                  <dt className="min-w-0 text-fg">{what}</dt>
                  <dd className="flex shrink-0 gap-1">
                    {keys.map((k, i) => (k === 'or' || k === 'then' ? <span key={i} className="self-center text-[11px] text-muted">{k}</span> : <kbd key={i} className="rounded-md border bg-surface2 px-1.5 py-0.5 font-mono text-[11px]">{k}</kbd>))}
                  </dd>
                </div>
              ))}
            </dl>
          </section>
        ))}
      </div>
    </div>
  )
}
