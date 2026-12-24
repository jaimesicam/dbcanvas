// opsKeep.js: the captures that are kept, and the ones taken by themselves: calls and what the lists
// are made of. The server's side is app/opsarchive_keep.go, opswhen.go and opsseries.go.
import { opSummaryApi } from './opSummaryApi.js'

const BASE = '/api/opsummary/'

async function call(method, path, body) {
  let res
  try {
    res = await fetch(BASE + path, { method, credentials: 'same-origin', ...(body === undefined ? {} : { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }) })
  } catch { throw new Error('The DBCanvas server did not answer. Is it running, and is the network up?') }
  let data = null
  try { data = await res.json() } catch { /* the status says enough */ }
  if (!res.ok) throw new Error((data && data.error) || `Request failed (${res.status})`)
  return data
}

export const opsKeepApi = {
  dumps: () => call('GET', 'dumps'), // { dumps, trash, bytes, free, uploadMax, retention }
  edit: (id, what) => call('PUT', `dumps/${id}`, what), // { name, caseRef, remark, keep }, any of them
  remove: (id) => call('DELETE', `dumps/${id}`),
  trash: () => call('GET', 'trash'),
  restore: (id) => call('POST', `trash/${id}/restore`, {}),
  purge: (id) => call('DELETE', `trash/${id}`),
  retention: () => call('GET', 'retention'),
  setRetention: (s, tryIt) => call('PUT', `retention${tryIt ? '?try=1' : ''}`, s),
  when: () => call('GET', 'when'),
  addWhen: (w) => call('POST', 'when', w),
  removeWhen: (id) => call('DELETE', `when/${id}`),
  runs: () => call('GET', 'runs'),
  startRun: (r) => call('POST', 'runs', r),
  stopRun: (id) => call('POST', `runs/${id}/stop`, {}),
  clusters: opSummaryApi.clusters,
  downloadURL: opSummaryApi.downloadURL,
}

// uploadDump sends a file; onProgress(share from 0 to 1), and onSent when the server has it all and reads it.
export function uploadDump(file, { onProgress, onSent, signal } = {}) {
  return new Promise((resolve, reject) => {
    const form = new FormData()
    form.append('file', file)
    const xhr = new XMLHttpRequest()
    xhr.open('POST', `${BASE}dumps`)
    xhr.withCredentials = true
    xhr.upload.onprogress = (e) => { if (e.lengthComputable) onProgress?.(e.loaded / e.total) }
    xhr.upload.onload = () => onSent?.()
    xhr.onload = () => {
      let data = null
      try { data = JSON.parse(xhr.responseText) } catch { /* not JSON */ }
      if (xhr.status >= 200 && xhr.status < 300) resolve(data)
      else reject(new Error((data && data.error) || `The upload failed (${xhr.status}).`))
    }
    xhr.onerror = () => reject(new Error('The connection to the server was lost. Nothing of the file was kept.'))
    xhr.onabort = () => { const e = new Error('Cancelled'); e.aborted = true; reject(e) }
    signal?.addEventListener('abort', () => xhr.abort(), { once: true })
    xhr.send(form)
  })
}

export const count = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`

export function sizeText(n) {
  if (!(n > 0)) return '0 B'
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(u.length - 1, Math.floor(Math.log(n) / Math.log(1024)))
  const v = n / 1024 ** i
  return `${v >= 10 || i === 0 ? Math.round(v) : v.toFixed(1)} ${u[i]}`
}

export const dumpName = (d) => d?.note || d?.cluster || d?.fileName || 'Capture'

export const SORTS = [['newest', 'Newest first'], ['oldest', 'Oldest first'], ['name', 'Name'], ['cluster', 'Cluster'], ['case', 'Case'], ['size', 'Largest first']]

const text = (a, b) => String(a || '').localeCompare(String(b || ''), undefined, { numeric: true, sensitivity: 'base' })
const time = (d) => Date.parse(d.capturedAt) || 0

// listed are the captures as they are shown: every word of the search is somewhere in the row.
export function listed(dumps, { q = '', sort = 'newest' } = {}) {
  const words = q.toLowerCase().split(/\s+/).filter(Boolean)
  const l = (dumps || []).filter((d) => {
    const s = [d.note, d.caseRef, d.remark, d.cluster, d.operator, d.stackName, d.fileName, d.trigger, d.capturedAt, d.uploadedAt && 'uploaded', d.keep && 'kept for good'].filter(Boolean).join(' ').toLowerCase()
    return words.every((w) => s.includes(w))
  })
  const newest = (a, b) => time(b) - time(a) || b.id - a.id
  const by = {
    newest, oldest: (a, b) => -newest(a, b), size: (a, b) => b.sizeBytes - a.sizeBytes || newest(a, b),
    name: (a, b) => text(dumpName(a), dumpName(b)) || newest(a, b), cluster: (a, b) => text(a.cluster, b.cluster) || newest(a, b),
    case: (a, b) => !a.caseRef - !b.caseRef || text(a.caseRef, b.caseRef) || newest(a, b),
  }
  return l.sort(by[sort] || newest)
}

// folded puts the captures of one series under one row, at the place of its first: [{ dump }] or [{ run, dumps }].
export function folded(list) {
  const n = new Map()
  for (const d of list) if (d.runId) n.set(d.runId, (n.get(d.runId) || 0) + 1)
  const out = [], at = new Map()
  for (const d of list) {
    if (!(n.get(d.runId) > 2)) { out.push({ dump: d }); continue }
    if (!at.has(d.runId)) { at.set(d.runId, { run: d.runId, dumps: [] }); out.push(at.get(d.runId)) }
    at.get(d.runId).dumps.push(d)
  }
  return out
}

export function retentionText(r) {
  if (r?.mode === 'days') return `Captures older than ${count(r.days, 'day')} are removed.`
  if (r?.mode === 'size') return `The oldest captures are removed when all together take more than ${sizeText(r.bytes)}.`
  return 'Every capture is kept until somebody deletes it.'
}

export const spanText = (min) => (min >= 1440 && min % 1440 === 0 ? count(min / 1440, 'day') : min >= 60 && min % 60 === 0 ? count(min / 60, 'hour') : count(min, 'minute'))

// runText is where a series stands.
export function runText(r) {
  const head = `Every ${spanText(r.every)}`
  const more = [r.failed && `${r.failed} failed`, r.skipped && `${r.skipped} left out`].filter(Boolean).join(', ')
  if (!r.endedAt) return `${head}: ${r.n} of ${r.of} taken${more ? `, ${more}` : ''}.`
  const why = { done: '', stopped: ' Stopped by hand.' }[r.endWhy] ?? ` It ended because ${r.endWhy}.`
  return `${head}: ${count(r.n, 'capture')} taken${more ? `, ${more}` : ''}.${why}`
}

export const runCount = (every, hours) => (every > 0 && hours > 0 ? Math.floor(Math.round(hours * 60) / every) + 1 : 0)
export const srcOfCluster = (c) => `live:${c.stackId}/${c.frameId}`
