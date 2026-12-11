// pageCommands.js — commands a page adds to ⌘K while it is on screen.
// A page registers a list and a runner under its address prefix; App.jsx lists them
// as "here" commands when the address matches and runs the one picked through the runner.
// Module state, not React context: the palette lives in App and the pages below it, and a
// page that unmounts takes its commands with it.

const pages = new Map() // prefix → { commands, run }
const listeners = new Set()

export function setPageCommands(prefix, commands, run) {
  if (!commands || commands.length === 0) pages.delete(prefix)
  else pages.set(prefix, { commands, run })
  listeners.forEach((f) => f())
}

// pageCommandsFor returns the commands for an address, ids prefixed with "page:".
export function pageCommandsFor(hash) {
  const out = []
  for (const [prefix, { commands }] of pages) {
    if (!hash.startsWith(prefix)) continue
    for (const c of commands) out.push({ icon: 'Arrow', hint: '', find: '', ...c, id: `page:${prefix}:${c.id}`, here: true })
  }
  return out
}

export function runPageCommand(id) {
  const m = /^page:(.*):([^:]*)$/.exec(id)
  if (!m) return false
  const p = pages.get(m[1])
  if (!p) return false
  p.run(m[2])
  return true
}

export function onPageCommands(f) {
  listeners.add(f)
  return () => listeners.delete(f)
}
