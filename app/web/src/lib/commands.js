// commands.js — what ⌘K does, as distinct from what it opens (lib/search.js lists both). Pure:
// the list depends only on what is on screen, so it can be tested without a browser; App.jsx
// runs the one picked. A command on the open stack is the same control the stack's toolbar has,
// with the same refusals — the canvas answers, so a command that cannot run says why there.

// paletteCommands returns [{ id, label, hint, icon, find, here }]. `here` marks the commands
// about what is on screen: they are listed before anything is typed.
//   stack     the stack open on screen, { id, name }, or null
//   theme     the account's choice: 'light', 'dark' or 'system'
//   canShare  a session can be started from here (not a guest, none running)
//   canRefresh the page on screen has something to re-read
//   split     another page is beside this one (lib/panes.js)
export function paletteCommands({ stack = null, theme = 'dark', canShare = false, canRefresh = false, whatsNew = false, split = false } = {}) {
  const out = []
  if (stack) {
    const n = stack.name
    out.push(
      { id: 'stack.deploy', label: `Deploy ${n}`, hint: 'Validates first, then shows what changes', icon: 'Arrow', find: 'redeploy apply start up', here: true },
      { id: 'stack.validate', label: `Validate ${n}`, hint: 'Check the design without deploying', icon: 'Check', find: 'check issues errors', here: true },
      { id: 'stack.add', label: 'Add a node', hint: `To ${n}`, icon: 'Plus', find: 'new node cluster insert', here: true },
      { id: 'stack.health', label: 'Health and history', hint: `Alerts, timeline and trends of ${n}`, icon: 'Pulse', find: 'alerts timeline trends rules', here: true },
      { id: 'stack.table', label: 'Show the stack as a table', hint: '', icon: 'Table', find: 'view layout list rows' },
      { id: 'stack.canvas', label: 'Show the stack as a canvas', hint: '', icon: 'Nodes', find: 'view layout diagram' },
      { id: 'stack.fit', label: 'Fit the stack to the window', hint: '', icon: 'Move', find: 'zoom reset view centre center' },
      { id: 'stack.destroy', label: `Destroy ${n}…`, hint: 'Asks first', icon: 'Trash', find: 'tear down remove stop delete', here: true },
    )
  }
  out.push({ id: 'new-stack', label: 'New stack', hint: 'From a template or an empty canvas', icon: 'Plus', find: 'create add stack template' })
  for (const [id, word] of [['light', 'light'], ['dark', 'dark'], ['system', 'system']]) {
    if (id !== theme) out.push({ id: `theme.${id}`, label: id === 'system' ? 'Theme: follow this computer' : `Theme: ${word}`, hint: 'Appearance', icon: 'Sun', find: 'appearance mode switch colour color' })
  }
  if (split) {
    out.push(
      { id: 'split.close', label: 'Close the other pane', hint: 'Keeps the page you are in', icon: 'Split', find: 'split side by side unsplit single one pane', here: true },
      { id: 'split.swap', label: 'Swap the panes', hint: 'Left becomes right', icon: 'SwapSides', find: 'split side by side exchange move left right' },
    )
  } else {
    out.push({ id: 'split.open', label: 'Split: show another page beside this one', hint: 'Two pages side by side', icon: 'Split', find: 'side by side two panes windows tile beside' })
  }
  if (canRefresh) out.push({ id: 'refresh', label: 'Refresh this page', hint: 'Re-read its data from the server', icon: 'Refresh', find: 'reload' })
  if (canShare) out.push({ id: 'share', label: 'Share a live session', hint: 'Guests join through a link', icon: 'Share', find: 'guest invite collaborate' })
  out.push({ id: 'shortcuts', label: 'Keyboard shortcuts', hint: 'Also the ? key', icon: 'Help', find: 'keys help hotkeys' })
  if (whatsNew) out.push({ id: 'whats-new', label: 'What’s new', hint: 'Release notes', icon: 'Sparkles', find: 'changelog version release notes' })
  return out
}
