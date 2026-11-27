// Notifications API. Same-origin JSON; cookies ride along. Live updates arrive over the
// SSE stream at /api/notifications/stream (see NotificationBell in App.jsx).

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
