import { request } from '../../../lib/dbxApi.js'

const at = (id) => `/api/dbexplorer/connections/${encodeURIComponent(id)}`

export const schemaApi = {
  catalog: (id, p) => request('GET', `${at(id)}/catalog?${new URLSearchParams(p)}`),
  find: (id, p) => request('GET', `${at(id)}/find?${new URLSearchParams(p)}`),
  compare: (left, right) => request('POST', '/api/dbexplorer/compare', { left, right }),
}

export const errText = (e) => (e && (e.display || e.message)) || 'it did not answer'
