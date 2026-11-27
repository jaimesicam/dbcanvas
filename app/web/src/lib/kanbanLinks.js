import { kanbanApi } from './kanbanApi.js'
import { sendHandoff, nudgeHandoff } from './handoff.js'
import { pageAddress, stackSection } from './route.js'

// kanbanLinks.js — what a Kanban card is about (app/kanban.go's KanbanLink): a stack, a node, a
// packet capture or a kept Scratchboard board, shown on the card as a chip that opens it.

export const LINK_KINDS = {
  stack: { noun: 'Stack', icon: 'Stacks' },
  node: { noun: 'Node', icon: 'Server' },
  capture: { noun: 'Capture', icon: 'Packet' },
  board: { noun: 'Scratchboard', icon: 'Grid' },
}

// linkAddress is the address a link opens, for the kinds that are one.
export function linkAddress(l) {
  if (l.kind === 'stack') return pageAddress('stack-designer', stackSection(l.ref))
  if (l.kind === 'node') {
    const [sid, ...node] = String(l.ref).split('/')
    return pageAddress('stack-designer', stackSection(sid, node.join('/')))
  }
  if (l.kind === 'capture') return pageAddress('packet-inspector')
  if (l.kind === 'board') return pageAddress('scratchboard')
  return ''
}

// openLink goes to what a link names. A capture and a board are opened on their page by a
// handoff, because their page has no address of its own for one of them.
export function openLink(l) {
  if (l.kind === 'capture') sendHandoff('pkt.open', String(l.ref))
  if (l.kind === 'board') sendHandoff('scratch.board', String(l.ref))
  const to = linkAddress(l)
  if (to) location.hash = to
  setTimeout(nudgeHandoff, 50)
}

// linkKey is a link's identity on a card: one link to each thing.
export const linkKey = (l) => `${l.kind}:${l.ref}`

// linkOptions is everything a card can link, grouped for a picker: stacks, their nodes, the
// captures and the kept Scratchboard boards. Each source is optional; one that failed to load
// is simply left out.
export function linkOptions({ stacks = [], captures = [], boards = [] } = {}) {
  const groups = []
  if (stacks.length) {
    groups.push({ label: 'Stacks', items: stacks.map((s) => ({ kind: 'stack', ref: String(s.id), label: s.name })) })
    for (const s of stacks) {
      const nodes = (s.design?.nodes || s.nodes?.list || []).filter((n) => n?.id && n.label)
      if (nodes.length) groups.push({ label: `Nodes on ${s.name}`, items: nodes.map((n) => ({ kind: 'node', ref: `${s.id}/${n.id}`, label: `${s.name} › ${n.label}` })) })
    }
  }
  if (captures.length) groups.push({ label: 'Packet captures', items: captures.map((c) => ({ kind: 'capture', ref: String(c.id), label: captureLabel(c) })) })
  if (boards.length) groups.push({ label: 'Scratchboard boards', items: boards.map((b) => ({ kind: 'board', ref: String(b.id), label: b.name || b.data?.name || `Board ${b.id}` })) })
  return groups
}

// captureLabel names a capture by where and when it was taken.
export function captureLabel(c) {
  const where = [c.stackName, c.label].filter(Boolean).join(' › ') || `Capture ${c.id}`
  const when = c.start ? String(c.start).slice(0, 16).replace('T', ' ') : ''
  return when ? `${where} · ${when}` : where
}

// newReproBoard makes a board for reproducing something on a stack: named after the stack,
// To do / Doing / Done, and a first card that links the stack. Kanban opens on it.
export async function newReproBoard(stack) {
  const b = await kanbanApi.createBoard(stack.name, ['To do', 'Doing', 'Done'])
  const full = await kanbanApi.board(b.id)
  const todo = full?.columns?.[0]
  if (todo) {
    await kanbanApi.addCard(todo.id, {
      title: `Reproduce on ${stack.name}`,
      links: [{ kind: 'stack', ref: String(stack.id), label: stack.name }],
    })
  }
  sendHandoff('kanban.open', String(b.id))
  location.hash = pageAddress('kanban')
  setTimeout(nudgeHandoff, 50)
  return b
}
