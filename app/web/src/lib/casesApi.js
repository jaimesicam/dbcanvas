// Case Analysis API — cases, their evidence items, tagging and topology (cases.go).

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

const json = (method, body) => ({
  method, credentials: 'same-origin',
  headers: { 'Content-Type': 'application/json' },
  body: body === undefined ? undefined : JSON.stringify(body),
})

export const casesApi = {
  list: async () => toJSON(await fetch('/api/cases', { credentials: 'same-origin' })),
  create: async (title) => toJSON(await fetch('/api/cases', json('POST', { title }))),
  get: async (id) => toJSON(await fetch(`/api/cases/${id}`, { credentials: 'same-origin' })),
  update: async (id, patch) => toJSON(await fetch(`/api/cases/${id}`, json('POST', patch))),
  remove: async (id) => toJSON(await fetch(`/api/cases/${id}`, { method: 'DELETE', credentials: 'same-origin' })),
  // files: File[]; node: tag them there at once; paste: text.
  add: async (id, { files = [], node = '', tags = '', paste = '', name = '' }) => {
    const fd = new FormData()
    for (const f of files) fd.append('files', f)
    if (node) fd.append('node', node)
    if (tags) fd.append('tags', tags)
    if (paste) { fd.append('paste', paste); if (name) fd.append('name', name) }
    return toJSON(await fetch(`/api/cases/${id}/items`, { method: 'POST', body: fd, credentials: 'same-origin' }))
  },
  tag: async (id, iid, patch) => toJSON(await fetch(`/api/cases/${id}/items/${iid}/tag`, json('POST', patch))),
  removeItem: async (id, iid) => toJSON(await fetch(`/api/cases/${id}/items/${iid}`, { method: 'DELETE', credentials: 'same-origin' })),
  topology: async (id, op) => toJSON(await fetch(`/api/cases/${id}/topology`, json('POST', op))),
  logs: async (id, items) => toJSON(await fetch(`/api/cases/${id}/logsummary`, json('POST', { items }))),
  // text is an item's own bytes, read as text.
  text: async (id, iid) => {
    const res = await fetch(`/api/cases/${id}/items/${iid}/raw`, { credentials: 'same-origin' })
    if (!res.ok) throw new Error(`Request failed (${res.status})`)
    return res.text()
  },
  blob: async (id, iid) => {
    const res = await fetch(`/api/cases/${id}/items/${iid}/raw`, { credentials: 'same-origin' })
    if (!res.ok) throw new Error(`Request failed (${res.status})`)
    return res.blob()
  },
  rawUrl: (id, iid) => `/api/cases/${id}/items/${iid}/raw`,
  exportUrl: (id) => `/api/cases/${id}/export`,
  importCase: async (file) => {
    const fd = new FormData()
    fd.append('file', file)
    return toJSON(await fetch('/api/cases/import', { method: 'POST', body: fd, credentials: 'same-origin' }))
  },
  reading: async (id) => toJSON(await fetch(`/api/cases/${id}/reading`, { credentials: 'same-origin' })),
  reportUrl: (id, format, redact) => `/api/cases/${id}/report?format=${format}&redact=${redact ? 1 : 0}`,
}
