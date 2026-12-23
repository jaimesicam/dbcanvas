import { request } from './api.js'

// k8sApi.js: what the Kubernetes States page asks the server. One block per part of the page. `src`
// names the source: live:<stack>/<frame>, dump:<id>, rec:<id>, kc:<id>.

const BASE = '/api/k8sstates'
const url = (path, params) => {
  const q = Object.entries(params).filter(([, v]) => v !== undefined && v !== null && v !== '').map(([k, v]) => `${k}=${encodeURIComponent(v)}`).join('&')
  return `${BASE}/${path}${q ? `?${q}` : ''}`
}

// ---- nodes: use, and what fits (app/k8susage.go, app/k8sfit.go)
async function nodesGet(path, params, signal) {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== null && v !== '') q.set(k, v)
  const res = await fetch(`/api/k8sstates/${path}?${q}`, { credentials: 'same-origin', signal })
  let data = null
  try { data = JSON.parse(await res.text()) } catch { /* an error page */ }
  if (!res.ok || !data) throw new Error(data?.error || `Request failed (${res.status})`)
  return data
}

// k8sFit: could this pod run on each node? { pod, node, lead, nodes: [{ node, short, here, fits,
// tests: [{ key, label, ok, unknown, text }] }], fixes, scheduler: { message, at, agrees, text } }
export const k8sFit = ({ src, uid, at }, signal) => nodesGet('fit', { src, uid, at }, signal)

// k8sUsageHistory: { points: [{ t, cpu, mem, volUsed, volCap }], now: usage, note }
export const k8sUsageHistory = ({ src, uid, from, to }, signal) => nodesGet('usage', { src, uid, from, to }, signal)
// ---- end of nodes

// ---- the board
export const k8sBoardApi = {
  board: (src, at) => request('GET', url('board', { src, at })),
  object: (src, uid, at) => request('GET', url('object', { src, uid, at })),
  entries: (src, { from, to, uid, kind, quiet } = {}) => request('GET', url('entries', { src, from, to, uid, kind, quiet: quiet ? 1 : '' })),
  socketURL: (src) => `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}${url('ws', { src })}`,
}

// ---- sources: what there is to look at, clusters by kubeconfig, kept and uploaded captures
export const k8sSourcesApi = {
  list: () => request('GET', url('sources', {})),
  recordings: () => request('GET', url('recordings', {})).then((r) => r?.recordings || []),
  contexts: (kubeconfig) => request('POST', url('clusters/contexts', {}), { kubeconfig }),
  addCluster: (body) => request('POST', url('clusters', {}), body),
  updateCluster: (id, body) => request('PUT', url(`clusters/${id}`, {}), body),
  checkCluster: (id) => request('POST', url(`clusters/${id}/check`, {})),
  removeCluster: (id) => request('DELETE', url(`clusters/${id}`, {})),
  noteCapture: (id, note) => request('POST', `/api/k8sdumps/${id}/note`, { note }),
  removeCapture: (id) => request('DELETE', `/api/k8sdumps/${id}`),
}
// ---- end of sources

// ---- time: diffs, history, bookmarks, recordings, compare
const upload = async (path, file) => {
  const form = new FormData()
  form.append('file', file)
  const res = await fetch(`${BASE}/${path}`, { method: 'POST', body: form, credentials: 'same-origin' })
  const data = await res.json().catch(() => null)
  if (!res.ok) throw Object.assign(new Error(data?.error || `Request failed (${res.status})`), { status: res.status })
  return data
}
export const k8sTimeApi = {
  entry: (src, seq) => request('GET', url('entry', { src, seq })),
  history: (src, uid) => request('GET', url('history', { src, uid })),
  summary: (src, { from, to, n } = {}) => request('GET', url('summary', { src, from, to, n })),
  away: (src, since) => request('GET', url('away', { src, since })),
  bookmark: (src, at, text) => request('POST', url('bookmark', { src }), { at: at || 0, text }),
  note: (src, { uid, at, text }) => request('POST', url('note', { src }), { uid, at: at || 0, text }),
  forget: (src, seq) => request('DELETE', url('entry', { src, seq })),
  recordings: () => request('GET', url('recordings', {})).then((r) => r?.recordings || []),
  keep: (body) => request('POST', url('recordings', {}), body),
  rename: (id, name) => request('PATCH', `${BASE}/recordings/${encodeURIComponent(id)}`, { name }),
  remove: (id) => request('DELETE', `${BASE}/recordings/${encodeURIComponent(id)}`),
  exportURL: (id) => `${BASE}/recordings/${encodeURIComponent(id)}/export`,
  importFile: (file) => upload('recordings/import', file),
  compare: ({ a, aAt, b, bAt }) => request('GET', url('compare', { a, aAt: aAt || '', b, bAt: bAt || '' })),
  evidence: (src, body) => request('POST', url('evidence', { src }), body),
}

// ---- logs and events
// A choice is { sources, events, changes, quiet, scope, uids, level, q }; streamParams is it as
// the endpoints read it. level is the lowest one wanted, 'all' for every line.
// A row's time has decimals and the endpoints read whole milliseconds; a cursor is text and stays.
const whole = (v) => (typeof v === 'number' ? Math.floor(v) : v)
const wholeAll = (o) => Object.fromEntries(Object.entries(o || {}).map(([k, v]) => [k, whole(v)]))
const streamParams = (src, c, more) => ({
  src, sources: (c.sources || []).join(','), events: c.events ? 1 : '', changes: c.changes ? 1 : '', quiet: c.quiet ? 1 : '',
  scope: c.scope, uids: (c.uids || []).join(','), level: c.level === 'all' ? '' : c.level, q: c.q, ...wholeAll(more),
})
export const k8sLogsApi = {
  sources: (src, { uid, at, seq } = {}) => request('GET', url('logsources', { src, uid, at: whole(at), seq })),
  // page: one of { around }, { from, to }, { before }, { after }, or nothing for the newest.
  stream: (src, choice, page = {}) => request('GET', url('stream', streamParams(src, choice, page))),
  socketURL: (src, choice, after) => `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}${url('stream/ws', streamParams(src, choice, { after }))}`,
  downloadURL: (src, choice, range = {}) => url('stream/download', streamParams(src, choice, range)),
  toLogSummary: (src, body) => request('POST', url('stream/logsummary', { src }), body),
  code: (src, source, text) => request('GET', url('logcode', { src, source, text })),
  events: (src, { ns, uid, at, from, to, buckets } = {}) => request('GET', url('events', { src, ns: Array.isArray(ns) ? ns.join(',') : ns, uid, ...wholeAll({ at, from, to }), buckets })),
}
// ---- end of logs and events
// ---- why
export const k8sWhy = (src, uid, at) => request('GET', url('why', { src, uid, at }))

// k8sLogTail is the last lines of the log a reading names: { lines } or { note } when there are
// none to be had. A stack's cluster is asked directly; every other source has the stream.
export async function k8sLogTail(src, log, n, at) {
  const live = /^live:(\d+)\/(.+)$/.exec(src || '')
  let r
  if (live && !at) {
    const q = `namespace=${encodeURIComponent(log.namespace)}&name=${encodeURIComponent(log.pod)}&container=${encodeURIComponent(log.container)}&tail=${n}${log.previous ? '&previous=1' : ''}`
    r = await request('GET', `/api/stacks/${live[1]}/frames/${live[2]}/k3d/states/logs?${q}`)
    const lines = (r?.text || '').split('\n').filter(Boolean)
    return { lines: lines.slice(-n), note: lines.length ? '' : r?.error || r?.note || '' }
  }
  r = await request('GET', url('stream', { src, sources: `${log.namespace}/${log.pod}/${log.container}${log.previous ? ':previous' : ''}`, limit: n, around: at }))
  const rows = r?.rows?.length ? r.rows : r?.untimed?.[0]?.rows || []
  return { lines: rows.slice(-n).map((x) => x.text || ''), note: rows.length ? '' : (r?.sources || []).map((s) => s.note).filter(Boolean)[0] || '' }
}
// ---- end of why
// ---- hand-offs
export const k8sHandoffApi = {
  facts: (src) => request('GET', url('handoff', { src })),
}
// ---- end of hand-offs

// ---- operations: tell me when, and what the labs expect (app/k8salarms.go, app/k8slabs.go)
export const k8sTellApi = {
  // list: { alarms: [{ id, text, kind, when, then, repeat, createdAt, firedAt, firedText }] }
  list: (src) => request('GET', url('alarms', { src })),
  add: (src, spec) => request('POST', url('alarms', { src }), spec),
  remove: (id) => request('DELETE', url('alarms', { id })),
  // expected: { expected: [{ app, lab, expect, text, seen, since }] }
  expected: (src) => request('GET', url('expected', { src })),
}
// ---- end of operations
