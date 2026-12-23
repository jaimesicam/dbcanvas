import { request } from './api.js'

// opdSnapApi.js: the snapshots of an operator's goroutines (app/opdsnap*.go, app/opdkeep*.go).
const enc = encodeURIComponent
export const opdSnapApi = {
  list: (src) => request('GET', `/api/opdebug/snapshots?src=${enc(src)}`).then((r) => r?.snapshots || (Array.isArray(r) ? r : [])),
  get: (src, id) => request('GET', `/api/opdebug/snapshot?src=${enc(src)}&id=${enc(id)}`).then((r) => r?.snapshot || r),
  take: (src) => request('POST', '/api/opdebug/snapshot', { src }).then((r) => r?.snapshot || r),
  keep: (src, id, on) => request('POST', '/api/opdebug/pass/keep', { src, snapshot: id, on }),
  toCase: (src, id, where) => request('POST', '/api/opdebug/pass/case', { src, snapshot: id, ...where }),
}
