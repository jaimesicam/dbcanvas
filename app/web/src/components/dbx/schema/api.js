import { request } from '../../../lib/dbxApi.js'

const at = (id) => `/api/dbexplorer/connections/${encodeURIComponent(id)}`

export const schemaApi = {
  catalog: (id, p) => request('GET', `${at(id)}/catalog?${new URLSearchParams(p)}`),
  find: (id, p) => request('GET', `${at(id)}/find?${new URLSearchParams(p)}`),
  compare: (left, right) => request('POST', '/api/dbexplorer/compare', { left, right }),
  // Saved schema snapshots (app/dexcompare_snapshot.go).
  snapshots: () => request('GET', '/api/dbexplorer/snapshots'),
  saveSnapshot: (p) => request('POST', '/api/dbexplorer/snapshots', p),
  nameSnapshot: (id, name) => request('POST', `/api/dbexplorer/snapshots/${encodeURIComponent(id)}`, { name }),
  dropSnapshot: (id) => request('DELETE', `/api/dbexplorer/snapshots/${encodeURIComponent(id)}`),
}

export const errText = (e) => (e && (e.display || e.message)) || 'it did not answer'
