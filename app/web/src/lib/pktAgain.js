// pktAgain.js — Capture again for a capture that kept the request that started it
// (cap.request, pktinspect.go): the same taps with their roles and path filters, the same
// recipe, and the same action. The request never holds the action's password or its
// confirmation, so an action that had a password (cap.action.passwordGiven) or changes the
// cluster is filled in and waits for them instead of starting.

const ref = (n) => (n && n.stackId && n.nodeId ? `${n.stackId}:${n.nodeId}` : '')

// pktAgainSelection is the path form's selection for the capture's taps, null when the
// capture kept no request or a tap is not on a stack node.
export function pktAgainSelection(cap) {
  const taps = cap?.request?.taps || []
  if (taps.length < 2 || taps.some((t) => !t.stackId || !t.nodeId)) return null
  return taps.map((t) => ({
    key: `${t.stackId}:${t.nodeId}`, filter: t.filter || '', allPorts: !!t.allPorts,
    pathFilter: t.pathFilter || '', role: t.role || '', iface: t.iface || '',
  }))
}

// pktAgainDraft is the action form's draft for the capture's action, null for none.
// needsPassword says the first run had a password, which has to be typed again.
export function pktAgainDraft(cap) {
  const a = cap?.request?.action
  if (!a || !a.kind || a.kind === 'none') return null
  const d = {
    kind: a.kind, nodeKey: ref(a.node), nodeLabel: cap.action?.node || '',
    targetKey: a.kind !== 'command' ? ref(a.target) : '', targetLabel: cap.action?.target || '',
    engine: a.engine || '', user: a.user || '', tls: !!a.tls, auth: a.auth || '',
    statement: a.statement || '', command: a.command || '', database: a.database || '',
    follow: !!a.follow, timeoutS: a.timeoutS || 0, delayMs: a.delayMs || 0, stopAfterMs: a.stopAfterMs || 0,
    disruptive: !!a.disruptive,
  }
  if (cap.action?.passwordGiven) d.needsPassword = true
  return d
}
