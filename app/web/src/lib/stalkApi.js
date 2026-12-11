// Stalk Summary API — parse a pt-stalk archive (uploaded or from a node) into a chart model.

async function toJSON(res) {
  const text = await res.text()
  let data = null
  if (text) { try { data = JSON.parse(text) } catch { data = null } }
  if (!res.ok) {
    const err = new Error((data && data.error) || `Request failed (${res.status})`)
    err.status = res.status
    throw err
  }
  return data
}

export const stalkApi = {
  // The catalogue of status variables: class and note per variable (asked for once).
  catalogue: async () => toJSON(await fetch('/api/stalksummary/catalogue', { credentials: 'same-origin' })),
  // MySQL/PXC nodes that could have a pt-stalk capture (reuses the Query Runner targets).
  nodes: async () => {
    const all = await toJSON(await fetch('/api/queryrun/targets', { credentials: 'same-origin' }))
    return (all || []).filter((t) => t.engine === 'mysql')
  },
  upload: async (file) => {
    const fd = new FormData()
    fd.append('file', file)
    return toJSON(await fetch('/api/stalksummary/upload', { method: 'POST', body: fd, credentials: 'same-origin' }))
  },
  // A capture is a job on the server: it keeps running, is kept as an archive and raises a
  // notification when it ends, whether or not this page is still open.
  captureStatus: async (stackId, nodeId) =>
    toJSON(await fetch(`/api/stacks/${stackId}/nodes/${nodeId}/ptstalk`, { credentials: 'same-origin' })),
  captureStart: async (stackId, nodeId) =>
    toJSON(await fetch(`/api/stacks/${stackId}/nodes/${nodeId}/ptstalk`, { method: 'POST', credentials: 'same-origin' })),
  fromNode: async (stackId, nodeId) =>
    toJSON(await fetch(`/api/stacks/${stackId}/nodes/${nodeId}/stalksummary`, { method: 'POST', credentials: 'same-origin' })),

  // Kept captures. Each finished pt-stalk run is copied into dbcanvas's own
  // storage under its capture time, so a node has a history to compare across
  // rather than only its most recent run.
  archives: async () =>
    (await toJSON(await fetch('/api/ptstalk/archives', { credentials: 'same-origin' })))?.archives || [],
  fromArchive: async (id) =>
    toJSON(await fetch(`/api/stalksummary/archive/${id}`, { method: 'POST', credentials: 'same-origin' })),
  compare: async (archiveIds) =>
    toJSON(await fetch('/api/stalksummary/compare', {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ archiveIds }),
    })),
  setNote: async (id, note) =>
    toJSON(await fetch(`/api/ptstalk/archives/${id}/note`, {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ note }),
    })),
  removeArchive: async (id) =>
    toJSON(await fetch(`/api/ptstalk/archives/${id}`, { method: 'DELETE', credentials: 'same-origin' })),
}
