// Notifications API. Same-origin JSON; cookies ride along. Live updates arrive over the
// SSE stream at /api/notifications/stream (see NotificationBell in App.jsx).
import { nudgeHandoff, sendHandoff } from './handoff.js'

async function request(method, path, body) {
  const opts = { method, headers: { 'Content-Type': 'application/json' }, credentials: 'same-origin' }
  if (body !== undefined) opts.body = JSON.stringify(body)
  const res = await fetch(path, opts)
  const text = await res.text()
  let data = null
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = null
    }
  }
  if (!res.ok) {
    const err = new Error((data && data.error) || `Request failed (${res.status})`)
    err.status = res.status
    throw err
  }
  return data
}

export const notifApi = {
  list: () => request('GET', '/api/notifications'),
  markRead: (id) => request('POST', `/api/notifications/${id}/read`),
  markAll: () => request('POST', '/api/notifications/read-all'),
}

// notifStack is the stack a notification opens, or 0: one about a stack ("Deployment
// complete", an alert) opens that stack, not the stack list. Data-generation notices carry a
// stack too, but belong to the Data Generator (see the bell's routeFor).
export function notifStack(n) {
  if (!n?.stackId || (n.type || '').startsWith('datagen')) return 0
  return n.stackId
}

// notifDump is the kept cluster-dump a notification is about, for Operator Summary: its id, 0 for none.
export const notifDump = (n) => Number(/^dump:(\d+)$/.exec(n?.jobId || '')?.[1] || 0)

// openNotifDump opens it there and says whether it did.
export function openNotifDump(n) {
  const id = notifDump(n)
  if (!id) return false
  sendHandoff('op.dump', String(id))
  location.hash = 'diagnose/k8s-dump'
  nudgeHandoff()
  return true
}

// withNotification is the bell's list after a notification arrives on the live stream: the new
// one first, and without what it replaces — a deploy's result takes the place of that stack's
// "Deployment started" (app/notifications.go Replaces), so one deploy is one entry. Returns the
// list and how the unread count changes: plus the new one, minus the unread it removed.
export function withNotification(items, n, max = 50) {
  const gone = n.replaces ? items.filter((x) => x.type === n.replaces && x.stackId === n.stackId) : []
  const kept = gone.length ? items.filter((x) => !gone.includes(x)) : items
  return { items: [n, ...kept].slice(0, max), unread: 1 - gone.filter((x) => !x.readAt).length }
}

// severityTone maps a notification severity to a UI tone / dot color.
export const SEVERITY_TONE = {
  info: 'muted',
  success: 'primary',
  warning: 'warning',
  error: 'danger',
}

// relTime renders a compact relative time ("12m ago"); lib/time.js has it, with the exact time
// on hover (<Time relative>).
export { relativeText as relTime } from './time.js'
