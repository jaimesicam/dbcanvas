// opsApi.js: Operator Summary's calls. opsApi(src, cluster) gives one function per endpoint of
// /api/opsummary/ for a capture and the picked cluster. Every part adds its own lines under its name.

const BASE = '/api/opsummary/'

async function answer(res) {
  const text = await res.text()
  let data = null
  if (text) { try { data = JSON.parse(text) } catch { data = null } }
  if (!res.ok) {
    const err = new Error((data && data.error) || (res.status === 401 ? 'You are signed out. Sign in again to go on.' : `The server did not answer as expected (${res.status}).`))
    err.status = res.status
    throw err
  }
  return data
}

// ask is fetch with the one failure that has no words of its own.
async function ask(url, init = {}) {
  let res
  try { res = await fetch(url, { credentials: 'same-origin', ...init }) } catch (e) {
    if (e?.name === 'AbortError') throw e
    throw new Error('The DBCanvas server did not answer. Is it running, and is the network up?')
  }
  return answer(res)
}

// opsUrl writes the address of an endpoint; what is empty is left out.
export function opsUrl(name, params = {}) {
  const q = Object.entries(params).filter(([, v]) => v !== undefined && v !== null && v !== '' && v !== false)
    .map(([k, v]) => `${k}=${encodeURIComponent(v === true ? 1 : v)}`)
  return `${BASE}${name}${q.length ? `?${q.join('&')}` : ''}`
}

export const opsPost = (name, body, method = 'POST') => ask(`${BASE}${name}`, { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body ?? {}) })
export const opsGet = (name, params, signal) => ask(opsUrl(name, params), signal ? { signal } : {})

export function opsApi(src, cluster = '') {
  const get = (name, params = {}, signal) => opsGet(name, { src, cluster, ...params }, signal)
  const post = (name, body = {}) => opsPost(name, { src, ...body })
  return {
    src,
    get, // any endpoint: get('timeline', { window: '24h' })
    post,
    url: (name, params = {}) => opsUrl(name, { src, cluster, ...params }), // for a link or a download

    // shell
    read: (signal) => get('read', {}, signal),
    problem: (id) => get('problem', { id }),
    logs: () => get('logs'), // gives the logs to Log Summary: { id }
    // account
    ask: () => get('ask'),
    mark: (sig, on, reason = '') => post('mark', { sig, on, reason }),
    // away
    note: (params = {}) => get('note', params),
    toCase: (body) => post('case', body),
    // still
    still: (live) => post('still', { cluster, live }),
    stillScript: () => get('still/script'),
    stillPaste: (text) => post('still/paste', { cluster, text }),
    // operator
    operatorCode: (group, signal) => get('operator/code', { group }, signal), // slow the first time: the release is fetched
  }
}
