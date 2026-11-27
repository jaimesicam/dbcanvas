import { sendHandoff, nudgeHandoff } from './handoff.js'

// stackNav.js — opening Database Stacks on something from anywhere else (⌘K, a notification,
// the Dashboard). The page reads a handoff (lib/handoff.js) when it is shown; the nudge covers
// the page being on screen already, when there is no showing to read it on.

// openStackInDesigner opens Database Stacks on a stack. With a nodeId the editor selects that
// node and centres it ("<stack>/<node>").
export function openStackInDesigner(onOpen, stackId, nodeId) {
  sendHandoff('dbcanvas.openStack', nodeId ? `${stackId}/${nodeId}` : String(stackId))
  onOpen('stack-designer')
  setTimeout(nudgeHandoff, 50)
}

// newStackFromTemplate opens Database Stacks' New stack dialog with a template chosen.
export function newStackFromTemplate(onOpen, templateId) {
  sendHandoff('dbcanvas.newFromTemplate', String(templateId))
  onOpen('stack-designer')
  setTimeout(nudgeHandoff, 50)
}
