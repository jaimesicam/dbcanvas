import { sourceId, SOURCE_LIVE, targetKey } from './k8sStates.js'

// k8sSources.js: everything the board can be drawn from, as one list for the picker.

export function sizeText(n) {
  if (!(n > 0)) return ''
  if (n < 1024) return `${n} B`
  if (n < 1 << 20) return `${Math.round(n / 1024)} KB`
  if (n < 1 << 30) return `${(n / (1 << 20)).toFixed(1)} MB`
  return `${(n / (1 << 30)).toFixed(1)} GB`
}

export function lengthText(ms) {
  const m = Math.round(ms / 60000)
  if (m < 1) return `${Math.max(1, Math.round(ms / 1000))} s`
  if (m < 60) return `${m} min`
  return m % 60 ? `${Math.floor(m / 60)} h ${m % 60} min` : `${m / 60} h`
}

const OPERATORS = {
  pxc: 'Percona XtraDB Cluster', ps: 'Percona Server for MySQL', psmdb: 'Percona Server for MongoDB', pg: 'Percona PostgreSQL',
  cnpg: 'CloudNativePG', pgo: 'Crunchy PostgreSQL', everest: 'OpenEverest',
}
export const operatorName = (k) => OPERATORS[k] || k || ''

// sourceGroups lists every source under its heading: { title, items: [{ src, name, detail, at, end, size, note, kind, row }] }.
// kind says what can be done to it: live | cluster | capture | upload | recording.
export function sourceGroups({ targets, clusters, dumps, uploads, recordings } = {}) {
  const watching = (r) => (r ? `recording ${lengthText(r.to - r.from)}` : '')
  const join = (...parts) => parts.filter(Boolean).join(' · ')
  const capture = (kind) => (d) => ({
    src: sourceId('dump', d.id), kind, row: d, name: d.note || d.cluster || d.fileName || `Capture ${d.id}`, at: d.capturedAt, size: d.sizeBytes,
    detail: join(d.note && d.cluster, operatorName(d.operator), kind === 'upload' ? d.fileName !== d.cluster && d.fileName : d.stackName),
  })
  return [
    { title: 'Running clusters', items: (targets || []).map((t) => ({
      src: t.src || sourceId(SOURCE_LIVE, targetKey(t)), kind: 'live', row: t, name: `${t.stackName} · ${t.label}`,
      detail: join((t.operators?.length ? t.operators : [t.operator]).map(operatorName).filter(Boolean).join(', '), t.kind === 'kubeadm' && 'Kubeadm', watching(t.recording)), size: t.recording?.bytes,
    })) },
    { title: 'Clusters by kubeconfig', items: (clusters || []).map((c) => ({
      src: c.src, kind: 'cluster', row: c, name: c.name, detail: join(c.server.replace(/^https?:\/\//, ''), c.version, watching(c.recording)), size: c.recording?.bytes,
      warn: c.insecure ? 'Its certificate is not checked, as its kubeconfig asks.' : '',
    })) },
    { title: 'Captures', items: (dumps || []).filter((d) => !d.uploadedAt).map(capture('capture')) },
    { title: 'Uploaded captures', items: [...(uploads || []), ...(dumps || []).filter((d) => d.uploadedAt)].map(capture('upload')) },
    { title: 'Kept recordings', items: (recordings || []).map((r) => ({
      src: r.src || sourceId('rec', r.id), kind: 'recording', row: r, name: r.name || r.label, at: r.from, size: r.sizeBytes,
      detail: join(r.name && r.label, r.to > r.from && lengthText(r.to - r.from)),
    })) },
  ].filter((g) => g.items.length)
}

// findSource is one item by its src; "upload:7" is an older spelling of "dump:7".
export function findSource(groups, src) {
  const want = String(src || '').replace(/^upload:/, 'dump:')
  for (const g of groups) { const it = g.items.find((i) => i.src === want); if (it) return it }
  return null
}

export function filterSources(groups, query) {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean)
  if (!words.length) return groups
  return groups.map((g) => ({ ...g, items: g.items.filter((i) => {
    const text = `${g.title} ${i.name} ${i.detail} ${i.note || ''}`.toLowerCase()
    return words.every((w) => text.includes(w))
  }) })).filter((g) => g.items.length)
}

// accessText says what a cluster's access does not cover.
export function accessText(c) {
  if (!c?.cannot?.length) return 'Its access may list everything the board shows.'
  return `Its access may not list ${c.cannot.length > 1 ? `${c.cannot.slice(0, -1).join(', ')} or ${c.cannot.at(-1)}` : c.cannot[0]}, so the board goes without.`
}

// sentence makes one of the server's errors, which start small as Go's do, readable on its own.
export const sentence = (s) => { const t = String(s || '').trim(); return t ? `${t[0].toUpperCase()}${t.slice(1)}${/[.!?]$/.test(t) ? '' : '.'}` : '' }
