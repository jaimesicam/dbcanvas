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
