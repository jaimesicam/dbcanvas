import { sendHandoff, nudgeHandoff } from './handoff.js'
import { pageAddress, stackSection } from './route.js'

// stackNav.js — opening Database Stacks on something from anywhere else (⌘K, a notification,
// a node's page).

// openStackInDesigner opens Database Stacks on a stack, by its address (#stacks/6, or
// #stacks/6/<node> to select and centre a node): the address is what the page follows, so a
// link, Back and this all arrive the same way. onOpen shows the page, for a caller whose
// page is not on screen yet.
export function openStackInDesigner(onOpen, stackId, nodeId) {
  location.hash = pageAddress('stack-designer', stackSection(stackId, nodeId))
  onOpen?.('stack-designer')
}

// newStackFromTemplate opens Database Stacks' New stack dialog with a template chosen.
export function newStackFromTemplate(onOpen, templateId) {
  sendHandoff('dbcanvas.newFromTemplate', String(templateId))
  location.hash = pageAddress('stack-designer')
  onOpen('stack-designer')
  setTimeout(nudgeHandoff, 50)
}

// addNodeTo opens a stack's canvas with a node of a type added to it, selected, the way the
// Add node menu adds one: on the canvas only, so deploying it stays the person's call. The
// handoff is keyed by stack, so only that stack's canvas takes it.
export function addNodeTo(stackId, type) {
  sendHandoff(`dbcanvas.addNode.${stackId}`, String(type))
  location.hash = pageAddress('stack-designer', stackSection(stackId))
  setTimeout(nudgeHandoff, 50)
}
