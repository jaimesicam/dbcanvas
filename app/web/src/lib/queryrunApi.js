// Query Runner API wrapper. Same conventions as lib/datagenApi.js: same-origin JSON,
// cookies ride along, throws Error with .status on non-2xx. A 400 from a run start also
// carries .problems: [{ card, field, message, warning }], addressed to a card's field.

async function request(method, path, body, { text = false } = {}) {
  const opts = { method, headers: { 'Content-Type': 'application/json' }, credentials: 'same-origin' }
  if (body !== undefined) opts.body = JSON.stringify(body)
  const res = await fetch(path, opts)
  const raw = await res.text()
  let data = null
  if (raw && !text) {
    try { data = JSON.parse(raw) } catch { data = null }
  }
  if (!res.ok) {
    const err = new Error((data && data.error) || (raw && raw.length < 300 ? raw : '') || `Request failed (${res.status})`)
    err.status = res.status
    if (data && Array.isArray(data.problems)) err.problems = data.problems
    throw err
  }
  return text ? raw : data
}

const enc = encodeURIComponent

export const queryrunApi = {
  targets: () => request('GET', '/api/queryrun/targets'),
  // start takes a v2 run: { scenario, cards, cleanupSQL, expect }.
  start: (run) => request('POST', '/api/queryrun/runs', { v: 2, ...run }),
  running: () => request('GET', '/api/queryrun/runs?state=running'),
  runs: () => request('GET', '/api/queryrun/runs'),
  status: (id, since = 0) => request('GET', `/api/queryrun/runs/${id}${since ? `?since=${since}` : ''}`),
  stop: (id) => request('POST', `/api/queryrun/runs/${id}/stop`),
  kill: (id, card, session) => request('POST', `/api/queryrun/runs/${id}/kill`, { card, session }),
  statements: (id, { card, from, to, cls } = {}) => {
    const q = new URLSearchParams()
    if (card) q.set('card', card)
    if (from != null) q.set('from', String(Math.max(0, Math.floor(from))))
    if (to != null) q.set('to', String(Math.ceil(to)))
    if (cls) q.set('class', cls)
    return request('GET', `/api/queryrun/runs/${id}/statements?${q}`)
  },
  gateTest: (stackId, nodeId, gate) => request('POST', '/api/queryrun/gate-test', { stackId, nodeId, gate }),
  // The accounts a card can connect as on a server: names, never passwords.
  accounts: (stackId, nodeId) => request('GET', `/api/queryrun/accounts?${new URLSearchParams({ stackId, nodeId })}`),
  history: () => request('GET', '/api/queryrun/history'),
  scenarios: () => request('GET', '/api/queryrun/scenarios'),
  scenario: (name) => request('GET', `/api/queryrun/scenarios/${enc(name)}`),
  saveScenario: (sc) => request('POST', '/api/queryrun/scenarios', sc),
  deleteScenario: (name) => request('DELETE', `/api/queryrun/scenarios/${enc(name)}`),
  duplicateScenario: (name) => request('POST', `/api/queryrun/scenarios/${enc(name)}/duplicate`),
  reportURL: (id, from, to) => `/api/queryrun/runs/${id}/report.md${from != null ? `?from=${Math.floor(from * 1000)}&to=${Math.ceil(to * 1000)}` : ''}`,
  evidence: (id, params = {}) => {
    const q = new URLSearchParams()
    for (const [k, v] of Object.entries(params)) if (v != null && v !== '') q.set(k, String(v))
    return request('GET', `/api/queryrun/runs/${id}/evidence${q.toString() ? `?${q}` : ''}`)
  },
  evidenceSnapshot: (id, body = {}) => request('POST', `/api/queryrun/runs/${id}/evidence/snapshot`, body),
  evidenceCase: (id, title = '') => request('POST', `/api/queryrun/runs/${id}/evidence/case`, { title }),
  // take is stacks, a live core (gcore) or a fatal core (abort, with the server's name as confirm).
  take: (id, req) => request('POST', `/api/queryrun/runs/${id}/take`, req),
  takes: (id) => request('GET', `/api/queryrun/runs/${id}/takes`),
  nodeNeeds: (stackId, nodeId) => request('POST', '/api/queryrun/nodes/needs', { stackId: Number(stackId), nodeId }),
  prepareSlowDisk: (stackId, nodeId, confirm, sizeGB = 10) => request('POST', '/api/queryrun/nodes/prepare-slow-disk', { stackId: Number(stackId), nodeId, confirm, sizeGB: Number(sizeGB) }),
  undoSlowDisk: (stackId, nodeId, confirm) => request('POST', '/api/queryrun/nodes/undo-slow-disk', { stackId: Number(stackId), nodeId, confirm }),
}

// targetKey is a server's key in the picker. A Kubernetes node id has colons of its own
// (k8s:<frame>/<svc>), so the key is only ever split on the first one (splitTargetKey).
export const targetKey = (t) => `${t.stackId}:${t.nodeId}`

export function splitTargetKey(key) {
  const i = String(key || '').indexOf(':')
  if (i < 0) return { stackId: 0, nodeId: '' }
  return { stackId: Number(key.slice(0, i)), nodeId: key.slice(i + 1) }
}
