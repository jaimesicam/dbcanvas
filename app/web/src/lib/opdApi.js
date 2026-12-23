import { request } from './api.js'

// opdApi.js: what the Operator debugger asks the server over HTTP. `src` names the operator as
// Kubernetes States names a cluster: live:<stack>/<frame> or kc:<id>. The session itself, stops,
// markers and values, runs over the socket (pages/opdebug/useSession.js).

const BASE = '/api/opdebug'

// opdUrl builds an address, leaving out what is not given.
export function opdUrl(path, params = {}) {
  const q = Object.entries(params).filter(([, v]) => v !== undefined && v !== null && v !== '' && v !== false)
    .map(([k, v]) => `${k}=${encodeURIComponent(v === true ? 1 : v)}`).join('&')
  return `${BASE}/${path}${q ? `?${q}` : ''}`
}

// The reports and the marker sets are text, not JSON.
async function text(url) {
  const res = await fetch(url, { credentials: 'same-origin' })
  const body = await res.text()
  if (res.ok) return body
  let said = ''
  try { said = JSON.parse(body).error } catch { /* an error page */ }
  throw Object.assign(new Error(said || `Request failed (${res.status})`), { status: res.status })
}

export const opdTargets = () => request('GET', opdUrl('targets')).then((r) => r?.targets || [])

export function opdSocketURL(src, name = '') {
  return `${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}${opdUrl('ws', { src, name })}`
}

// opdApi is every route of one operator. Each answers a promise of the JSON the server sent, the
// reports and exportMarkers one of text.
export function opdApi(src) {
  const get = (path, params) => request('GET', opdUrl(path, { src, ...params }))
  const post = (path, body) => request('POST', opdUrl(path, { src }), { src, ...body })
  return {
    src,
    // passes: { n, class, controller, object, all, before } → { passes, tiles, errors, loops, controllers, state }
    passes: (q = {}) => get('passes', q),
    pass: (id) => get('pass', { id }),
    comparePasses: (a, b) => get('pass/compare', { a, b }),
    passReport: (id) => text(opdUrl('pass/report', { src, id })),
    stopReport: (n) => text(opdUrl('stop/report', { src, n })),
    sessionReport: () => text(opdUrl('session/report', { src })),
    keepPass: (id, on = true) => post('pass/keep', { id, on }),
    // toCase: { ids | stop | snapshot, caseId | title }
    toCase: (body) => post('pass/case', body),
    kept: () => get('kept'),
    touched: () => get('touched'),
    forget: (id) => request('DELETE', opdUrl('kept', { src, id })),

    files: (where) => get('source/files', { where }),
    file: (path) => get('source/file', { path }),
    // search: { re, where: 'own' | 'deps' }
    search: (q, { re, where } = {}) => get('source/search', { q, re, where }),
    outline: (path) => get('source/outline', { path }),
    funcs: (q) => get('source/funcs', { q }),
    def: (path, line, col) => get('source/def', { path, line, col }),
    callers: (func) => get('source/callers', { func }),
    map: () => get('source/map'),
    skipList: () => get('source/skip'),
    fromLog: (line) => post('source/fromlog', { line }),
    versions: () => get('source/versions'),
    otherVersion: (version, func) => get('source/other', { version, func }),

    actions: () => get('do'),
    previewAction: (action, args = {}) => post('do/preview', { action, args }),
    runAction: (action, args = {}) => post('do/run', { action, args }),

    recipes: () => get('recipes'),
    // recipeOutcome: { recipe, verdict: { tone, says, rows: [{ tone, text, pass, call, at }] } }, read from what came since then
    recipeOutcome: (id, since, until) => get('recipes', { id, since, until }),
    runRecipe: (id, args = {}) => post('recipes/run', { id, args }),
    exportMarkers: () => text(opdUrl('markers/export', { src })),
    importMarkers: (yaml) => post('markers/import', { yaml }),

    make: () => post('make', {}),
    unmake: () => post('unmake', {}),
    makeProgress: () => get('make'),

    snapshots: () => get('snapshots'),
    snapshot: (id) => get('snapshot', { id }),
    takeSnapshot: () => post('snapshot', {}),
  }
}
