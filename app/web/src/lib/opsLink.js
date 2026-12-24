// opsLink.js: the address of a place in Operator Summary. Pure functions.
//
//   #diagnose/k8s-dump?src=dump:12&cluster=pxc/PerconaXtraDBCluster/cluster1&tab=objects&problem=…&step=2
//     &o=Pod/pxc/cluster1-pxc-1&file=pxc/pods.yaml&line=2340&at=1798009382140&vs=dump:13&ns=&node=&pod=&sev=
//
// src is the capture; without one the page shows the captures (written "?captures", so that the bare
// address can mean "where I was"). problem opens one, step a step of it. o is an object and file with line a file, in
// the drawer. at is a moment on the timeline, in ms. vs is the capture compared with, "ask"
// while it is being picked. The rest are the filter chips.

export const OPS_PATH = '#diagnose/k8s-dump'

export const TABS = [
  ['overview', 'Overview'], ['timeline', 'Timeline'], ['objects', 'Objects'], ['database', 'Database'], ['operator', 'Operator'],
  ['backups', 'Backups'], ['security', 'Security'], ['config', 'Configuration'], ['files', 'Files'],
]
const IS_TAB = new Set(TABS.map(([id]) => id))
export const FILTERS = ['ns', 'node', 'pod', 'severity']

export const NOWHERE = { src: '', cluster: '', tab: 'overview', problem: '', step: 0, obj: null, file: '', line: 0, at: 0, vs: '', ns: '', node: '', pod: '', severity: '' }

const enc = (v) => encodeURIComponent(v).replace(/%(2F|3A|40)/g, (m) => decodeURIComponent(m))
const dec = (v) => { try { return decodeURIComponent(v.replace(/\+/g, ' ')) } catch { return v } }
const whole = (v) => (/^\d+$/.test(v || '') ? Number(v) : 0)

// objText and objOf write and read an object: "Pod/pxc/cluster1-pxc-1", a Node as "Node//node-a".
// A container follows a "#".
export const objText = (o) => (o?.kind && o.name ? `${o.kind}/${o.ns || ''}/${o.name}${o.container ? `#${o.container}` : ''}` : '')
export function objOf(text) {
  const m = /^([^/]+)\/([^/]*)\/([^#]+)(?:#(.+))?$/.exec(text || '')
  return m ? { kind: m[1], ...(m[2] ? { ns: m[2] } : {}), name: m[3], ...(m[4] ? { container: m[4] } : {}) } : null
}

// srcOf reads a capture's name however it was given: 12, "12", "dump:12", "upload:12".
export function srcOf(v) {
  const m = /^(?:dump:|upload:)?(\d+)$/.exec(String(v ?? '').trim())
  return m ? `dump:${m[1]}` : ''
}
export const dumpId = (src) => whole(String(src || '').split(':')[1])

export function encodeOpsLink(place = {}) {
  const p = { ...NOWHERE, ...place }
  if (!p.src) return `${OPS_PATH}?captures`
  const q = [
    `src=${enc(p.src)}`, p.cluster && `cluster=${enc(p.cluster)}`, p.tab !== 'overview' && `tab=${p.tab}`,
    p.problem && `problem=${enc(p.problem)}`, p.problem && p.step > 0 && `step=${p.step}`,
    p.obj && `o=${enc(objText(p.obj))}`, p.file && `file=${enc(p.file)}`, p.file && p.line > 0 && `line=${p.line}`,
    p.at > 0 && `at=${Math.round(p.at)}`, p.vs && `vs=${enc(p.vs)}`,
    p.ns && `ns=${enc(p.ns)}`, p.node && `node=${enc(p.node)}`, p.pod && `pod=${enc(p.pod)}`, p.severity && `sev=${enc(p.severity)}`,
  ].filter(Boolean)
  return `${OPS_PATH}?${q.join('&')}`
}

// decodeOpsLink reads one: a whole place, or null when the address is not this page's or names nothing.
export function decodeOpsLink(hash) {
  const [path, query] = String(hash || '').split('?')
  if ((path !== OPS_PATH && path !== '#operator-summary') || !query) return null
  const p = {}
  for (const kv of query.split('&')) { const i = kv.indexOf('='); if (i > 0) p[kv.slice(0, i)] = dec(kv.slice(i + 1)); else if (kv) p[kv] = '' }
  const src = srcOf(p.src || p.c)
  if (!src) return 'captures' in p ? { ...NOWHERE } : null
  const at = whole(p.at)
  return {
    ...NOWHERE, src, cluster: p.cluster || '', tab: IS_TAB.has(p.tab) ? p.tab : at && !p.problem ? 'timeline' : 'overview',
    problem: p.problem || '', step: p.problem ? whole(p.step) : 0, obj: objOf(p.o), file: p.file || '', line: p.file ? whole(p.line) : 0,
    at, vs: p.vs === 'ask' ? 'ask' : srcOf(p.vs), ns: p.ns || '', node: p.node || '', pod: p.pod || '', severity: p.sev || '',
  }
}

// readOpen reads what other pages leave under "op.dump": a capture's id, or JSON { id | src, … } with
// anything of a place: { id: 12, problem, obj: { kind, ns, name }, tab, at }.
export function readOpen(raw) {
  const text = String(raw ?? '').trim()
  let h = { src: text }
  if (text.startsWith('{')) { try { h = JSON.parse(text) } catch { return null } }
  const src = srcOf(h.src || h.id)
  if (!src) return null
  const out = { ...NOWHERE, src }
  for (const k of ['cluster', 'problem', 'file', 'ns', 'node', 'pod', 'severity']) if (typeof h[k] === 'string') out[k] = h[k]
  if (h.obj?.kind && h.obj.name) out.obj = h.obj
  if (srcOf(h.vs)) out.vs = srcOf(h.vs)
  if (h.line > 0) out.line = h.line
  if (h.at > 0) out.at = h.at
  if (IS_TAB.has(h.tab)) out.tab = h.tab
  return out
}
