// sharedTarget.js — the node a person is working on, shared by every tool's target picker
// (components/TargetPicker.jsx). Pick ps-01 in Benchmark and Data Generator, Query Runner, the
// Diagnose tabs and the rest start on ps-01 too, as long as they can use it. Kept for the browser
// session (sessionStorage), so a reload keeps it and a new window starts fresh.
//
// The value is { stackId, nodeId, label?, engine? }: stackId and nodeId identify the node in
// every tool's own target list; label and engine let a page say what it cannot do with it (the
// Diagnose tabs: FTDC reads MongoDB only).
const KEY = 'dbcanvas.target'
const listeners = new Set()
let current = null
try { current = JSON.parse(sessionStorage.getItem(KEY) || 'null') } catch { current = null }

export function getSharedTarget() {
  return current
}

// Listeners get (target, { follow }). follow is an explicit "look at this node now" (the node
// menu's Investigate): a tool that already has a node chosen switches to it as well.
export function setSharedTarget(t, { follow = false } = {}) {
  const next = t && t.stackId != null && t.nodeId
    ? { stackId: Number(t.stackId), nodeId: String(t.nodeId), ...(t.label ? { label: String(t.label) } : {}), ...(t.engine ? { engine: String(t.engine) } : {}) }
    : null
  if (!follow && JSON.stringify(next) === JSON.stringify(current)) return
  current = next
  try { next ? sessionStorage.setItem(KEY, JSON.stringify(next)) : sessionStorage.removeItem(KEY) } catch { /* storage off */ }
  for (const fn of listeners) fn(current, { follow })
}

// investigate is the node menu's Investigate: this node, in every tool, now.
export function investigate(t) {
  setSharedTarget(t, { follow: true })
}

export function onSharedTarget(fn) {
  listeners.add(fn)
  return () => listeners.delete(fn)
}

// sameNode says whether a picker target is the shared one.
export function isSharedTarget(t, shared = current) {
  return !!(shared && t && Number(t.stackId) === shared.stackId && String(t.node?.id ?? '') === shared.nodeId)
}
