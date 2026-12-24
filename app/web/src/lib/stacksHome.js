// stacksHome.js — the rules behind the Stacks home page (pages/StackDesigner.jsx StackList), kept
// out of the component so they can be tested: what state a stack is in, the one action its row
// offers, how much of its lifetime is left, which filter it falls under, its load line, and what
// needs attention.
//
// A stack here is a row of GET /api/stacks?detail=1 ({ status, state, nodes: { total, running,
// error, warnings }, types, expiresAt, ttl, … }), its state worked out by the server; its overview is GET /api/stacks/overview's entry ({ load, alerts }).

import { ttlMs } from './ttl.js'

// stackState is a stack's state as the home page names it. live is whether its dot pulses: a
// deployed stack whose nodes are all up. The state is the server's (app/stackstate.go), the one the
// canvas and `dbcanvas ls` show too; the open alerts are added to it here.
export function stackState(s, ov) {
  const total = s.nodes?.total || 0
  const running = s.nodes?.running || 0
  switch (s.state) {
    case 'expired': return { kind: 'expired', label: 'Expired', tone: 'muted', live: false }
    case 'not deployed': return { kind: 'draft', label: 'Draft', tone: 'primary', live: false }
    case 'deploying': return { kind: 'deploying', label: 'Deploying', tone: 'progress', live: false }
    case 'failed': return { kind: 'attention', label: `${s.nodes?.error || 0} failed`, tone: 'danger', live: running > 0 }
    case 'configuring': return { kind: 'deploying', label: 'Configuring', tone: 'progress', live: false }
    case 'stopped': return { kind: 'partial', label: 'Stopped', tone: 'muted', live: false }
  }
  const issues = (ov?.alerts?.length || 0) + (s.nodes?.warnings || 0)
  if (issues) return { kind: 'attention', label: `${issues} issue${issues === 1 ? '' : 's'}`, tone: 'warning', live: running > 0 }
  if (running < total) return { kind: 'partial', label: `${running}/${total} running`, tone: 'info', live: false }
  return { kind: 'running', label: 'Running', tone: 'success', live: true }
}

// lifeLeft is how much of a stack's lifetime is left: { ms, frac } (frac 0–1 of its TTL), or null
// for one that never expires or is no longer deployed.
export function lifeLeft(s, now = Date.now()) {
  if (s.status !== 'deployed' || !s.expiresAt) return null
  const ms = Math.max(0, Date.parse(s.expiresAt) - now)
  const total = ttlMs(s.ttl) || ms || 1
  return { ms, frac: Math.max(0, Math.min(1, ms / total)) }
}

// Under a quarter of its lifetime left is "expiring soon": the ring turns amber and Extend is
// the row's action.
export const SOON_FRAC = 0.25

// lifeText is a remaining time in the largest two units: "3h 40m", "52m", "2d 4h".
export function lifeText(ms) {
  const m = Math.round(ms / 60e3)
  if (m < 60) return `${m}m`
  const h = Math.floor(m / 60)
  if (h < 48) return m % 60 ? `${h}h ${m % 60}m` : `${h}h`
  const d = Math.floor(h / 24)
  return h % 24 ? `${d}d ${h % 24}h` : `${d}d`
}

// rowAction is the one action a row offers, for the state it is in. An expired stack offers
// none on the row: what it can do — Redeploy, Delete — is in its ⋯ menu.
export function rowAction(s, state, life) {
  if (state.kind === 'expired') return null
  if (state.kind === 'draft') return (s.nodes?.total || 0) === 0 ? 'Design' : 'Deploy'
  if (state.kind === 'attention') return 'Investigate'
  if (life && life.frac < SOON_FRAC) return 'Extend'
  return 'Open'
}

// FILTERS are the chips over the list. soon is deployed with under a quarter of its life left.
// running has a node that runs, whatever became of the others.
export const isUp = (s) => s.status === 'deployed' && (s.nodes?.running || 0) > 0
export const FILTERS = [
  { id: 'all', label: 'All', test: () => true },
  { id: 'running', label: 'Running', test: isUp },
  { id: 'draft', label: 'Drafts', test: (s) => s.status === 'draft' },
  { id: 'attention', label: 'Needs attention', test: (s, st) => st.kind === 'attention' },
  { id: 'soon', label: 'Expiring soon', test: (s, st, life) => !!life && life.frac < SOON_FRAC },
]

// sparkPath is a load line as an SVG path in a w × h box. The scale is at least 100% (one
// core), so an idle stack draws flat along the bottom rather than as noise blown up to fill it.
export function sparkPath(load, w = 110, h = 26) {
  if (!load || load.length < 2) return ''
  const max = Math.max(100, ...load)
  const pad = 2
  const step = (w - pad * 2) / (load.length - 1)
  return load.map((v, i) => `${i ? 'L' : 'M'}${(pad + i * step).toFixed(1)} ${(h - pad - (v / max) * (h - pad * 2)).toFixed(1)}`).join(' ')
}

// attention is what the side column lists: each open alert, and each stack with failed nodes,
// newest alert first. { stackId, stack, title, meta, tone }.
export function attention(stacks, overview) {
  const out = []
  for (const s of stacks) {
    const ov = overview?.[s.id]
    for (const a of ov?.alerts || []) {
      out.push({ key: `a:${s.id}:${a.kind}:${a.nodeId}`, stackId: s.id, stack: s.name, title: a.title, meta: s.name, tone: a.severity === 'error' ? 'danger' : 'warning', at: a.openedAt || 0 })
    }
    if (s.status === 'deployed' && s.nodes?.error) {
      const n = s.nodes.error
      out.push({ key: `e:${s.id}`, stackId: s.id, stack: s.name, title: `${n} node${n === 1 ? '' : 's'} failed to deploy`, meta: s.name, tone: 'danger', at: 0 })
    }
    if (s.status === 'deployed' && s.nodes?.warnings) {
      const n = s.nodes.warnings
      out.push({ key: `w:${s.id}`, stackId: s.id, stack: s.name, title: `${n} node${n === 1 ? ' runs' : 's run'} without a part of ${n === 1 ? 'its' : 'their'} set-up`, meta: s.name, tone: 'warning', at: 0 })
    }
  }
  return out.sort((a, b) => b.at - a.at)
}

// describe is a stack's one line: what is on it, databases first ("Percona Server ×3 · ProxySQL
// · Intranet"), or "Empty canvas". labelOf names a node type.
export function describe(types, labelOf, isDb) {
  const list = Object.entries(types || {}).sort(([a, x], [b, y]) => (isDb(b) ? 1 : 0) - (isDb(a) ? 1 : 0) || y - x)
  if (!list.length) return 'Empty canvas'
  return list.slice(0, 4).map(([t, n]) => `${labelOf(t)}${n > 1 ? ` ×${n}` : ''}`).join(' · ') + (list.length > 4 ? ` · +${list.length - 4}` : '')
}
