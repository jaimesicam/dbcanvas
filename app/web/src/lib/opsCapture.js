import { opsGet, opsPost } from './opsApi.js'
import { operatorName, sentence } from './k8sSources.js'

// opsCapture.js: Capture now, without its page. The options as the form holds them, what the server is
// asked with, and the words for a job.

export const GIVEN = 'kubeconfig' // the source of a kubeconfig that is pasted for one capture

export const captureApi = {
  options: (params, signal) => opsGet('capture/options', params, signal),
  kubeconfig: (body) => opsPost('capture/kubeconfig', body),
  start: (body) => opsPost('capture', body),
  status: (job) => opsGet('capture', { job }),
}

// The form. ns is the text of the field; lines too, so that it can be empty.
export const FORM = { ns: '', resource: '', summaries: true, lines: '', extra: true }

export const namespacesOf = (text) => [...new Set(String(text || '').split(/[\s,]+/).filter(Boolean))]
export const toggleNamespace = (text, ns) => { const l = namespacesOf(text); return (l.includes(ns) ? l.filter((x) => x !== ns) : [...l, ns]).join(', ') }

// linesOf is the number of log lines: 0 for all of them, null when it is not a number.
export function linesOf(text) {
  const t = String(text ?? '').trim()
  if (!t) return 0
  return /^\d{1,9}$/.test(t) ? Number(t) : null
}

export function optionsOf(form) {
  return { namespaces: namespacesOf(form.ns), resource: form.resource, noSummaries: !form.summaries, logLines: linesOf(form.lines) ?? -1, noExtra: !form.extra }
}

// queryOf asks for the command these options make.
export function queryOf(src, form) {
  const o = optionsOf(form)
  return { src, clusters: 0, ns: o.namespaces.join(','), resource: o.resource, nosummaries: o.noSummaries ? 1 : '', lines: o.logLines || '', noextra: o.noExtra ? 1 : '' }
}

// optionsText is the folded options in a line: what differs from a whole capture.
export function optionsText(form) {
  const ns = namespacesOf(form.ns), lines = linesOf(form.lines)
  const out = [ns.length ? (ns.length > 3 ? `${ns.length} namespaces` : ns.join(', ')) : 'all namespaces']
  if (form.resource) out.push(form.resource === 'none' ? 'no custom resources asked for' : `resource ${form.resource}`)
  out.push(form.summaries ? 'with database summaries' : 'without database summaries')
  out.push(lines ? `last ${lines.toLocaleString('en-US')} lines of each log` : 'whole logs')
  return out.join(' · ')
}

export const kindWord = (kind) => ({ k3d: 'K3D', kubeadm: 'Kubeadm', kubeconfig: 'By kubeconfig' }[kind] || kind)

// clusterDetail is what stands beside a cluster's name.
export function clusterDetail(c) {
  return [(c.operators || []).map(operatorName).join(', '), kindWord(c.kind), (c.server || '').replace(/^https?:\/\//, '')].filter(Boolean).join(' · ')
}
export const clusterName = (c) => (c.stack ? `${c.stack} · ${c.label}` : c.label)

export function elapsed(started, now = Date.now()) {
  const s = Math.max(0, Math.round((now - Date.parse(started)) / 1000))
  if (!Number.isFinite(s)) return ''
  return s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${s % 60} s`
}

// jobSay is a job in words: { tone, head, text }. tone as in bits.jsx.
export function jobSay(job, now = Date.now()) {
  if (!job || job.status === 'idle') return null
  if (job.status === 'running') return { tone: 'change', head: 'Capturing', text: `${sentence(job.message || 'Starting')} Started ${elapsed(job.started, now)} ago.` }
  if (job.status === 'error') return { tone: 'bad', head: 'The capture failed', text: sentence(job.message || 'It did not say why') }
  const took = job.started && job.finished ? ` It took ${elapsed(job.started, Date.parse(job.finished))}.` : ''
  return { tone: job.warnings?.length ? 'warn' : 'good', head: 'The capture is kept', text: `${sentence(job.message)}${took}` }
}

export { operatorName, sentence }
