// search.js — what ⌘K finds. Pages by name, and the things people name in their own words:
// the Diagnose tabs by their tab name, Scratchboard's inspectors, stacks, the nodes on them,
// and deployment templates. Pure, so the matching and the order can be tested without a
// browser; the palette (App.jsx CommandPalette) loads the lists.
import { DIAGNOSE_TABS } from './route.js'
import { nodeToolRows } from './nodeTools.js'

const PER_KIND = 8
const DIAGNOSE_TAB = Object.fromEntries(DIAGNOSE_TABS.map(([id, , label]) => [id, label]))

// searchText is everything an item can be found by, lower-cased.
const words = (q) => q.trim().toLowerCase().split(/\s+/).filter(Boolean)
const matches = (text, ws) => { const t = text.toLowerCase(); return ws.every((w) => t.includes(w)) }

// stackNodes flattens stacks with their designs into node entries: { stackId, stackName, id,
// label, type }. A stack whose design was not read contributes nothing.
export function stackNodes(stacks) {
  const out = []
  for (const s of stacks || []) {
    for (const n of s.design?.nodes || []) {
      out.push({ stackId: s.id, stackName: s.name, id: n.id, label: n.label || n.id, type: n.type || '' })
    }
  }
  return out
}

// GROUPS is the heading each kind of row sits under, in the order the rows come.
export const GROUPS = { command: 'Commands', page: 'Go to', inspector: 'Scratchboard', stack: 'Stacks', node: 'Nodes', nodetool: 'On these nodes', template: 'Templates' }

// searchItems returns the palette's rows for a query, in this order: commands, pages, Scratchboard
// inspectors, stacks, nodes, templates, at most PER_KIND of each but pages. With no query it is
// the commands for what is on screen (`here`), then every page. Each row is { kind, key, label,
// hint, icon } plus what opening it needs.
// A Diagnose tool is listed as its tab ("Diagnose › FTDC"), found by the tab's name as well as
// the tool's. inspectors are Scratchboard's card types: [{ type, label, family, icon }].
// commands are things the palette does rather than opens: [{ id, label, hint, icon, find, here }],
// found by their label and their `find` words.
export function searchItems(q, { nav = [], stacks = [], nodes = [], templates = [], inspectors = [], commands = [] } = {}) {
  const ws = words(q)
  const commandRows = commands
    .filter((c) => (ws.length ? matches(`${c.label} ${c.find || ''} command`, ws) : c.here))
    .slice(0, PER_KIND)
    .map((c) => ({ kind: 'command', key: `command:${c.id}`, id: c.id, label: c.label, hint: c.hint || '', icon: c.icon || 'Arrow' }))
  const pages = nav
    .map((n) => (DIAGNOSE_TAB[n.id]
      ? { ...n, label: `Diagnose › ${DIAGNOSE_TAB[n.id]}`, find: `${n.label} ${DIAGNOSE_TAB[n.id]} diagnose ${n.hint || ''}` }
      : { ...n, find: `${n.label} ${n.hint || ''}` }))
    .filter((n) => !ws.length || matches(n.find, ws))
    .map((n) => ({ kind: 'page', key: `page:${n.id}`, id: n.id, label: n.label, hint: n.hint || '', icon: n.icon }))
  if (!ws.length) return [...commandRows, ...pages]
  const inspectorRows = inspectors
    .filter((c) => matches(`${c.label} ${c.type} ${c.family || ''} scratchboard`, ws))
    .slice(0, PER_KIND)
    .map((c) => ({ kind: 'inspector', key: `inspector:${c.type}`, type: c.type, label: c.label, hint: `Scratchboard${c.family ? ` · ${c.family}` : ''} · a new card`, icon: c.icon || 'Grid' }))
  const stackRows = stacks
    .filter((s) => matches(`${s.name} stack`, ws))
    .slice(0, PER_KIND)
    .map((s) => ({ kind: 'stack', key: `stack:${s.id}`, stackId: s.id, label: s.name, hint: `Stack${s.status ? ` · ${s.status}` : ''}`, icon: 'Stacks' }))
  const foundNodes = nodes.filter((n) => matches(`${n.label} ${n.type} ${n.stackName}`, ws))
  // What can be done on the nodes found, not only where they are: "pg-01" also offers
  // "Query pg-01" (lib/nodeTools.js).
  const toolRows = nodeToolRows(foundNodes)
  const nodeRows = foundNodes
    .slice(0, PER_KIND)
    .map((n) => ({ kind: 'node', key: `node:${n.stackId}/${n.id}`, stackId: n.stackId, nodeId: n.id, label: n.label, hint: `Node · ${n.type} in ${n.stackName}`, icon: 'Server' }))
  const tplRows = templates
    .filter((t) => matches(`${t.name} ${t.description || ''} ${t.category || ''} template`, ws))
    .slice(0, PER_KIND)
    .map((t) => ({ kind: 'template', key: `template:${t.id}`, templateId: t.id, label: t.name, hint: `Template${t.category ? ` · ${t.category}` : ''} · new stack from it`, icon: 'Copy' }))
  return [...commandRows, ...pages, ...inspectorRows, ...stackRows, ...nodeRows, ...toolRows, ...tplRows]
}
