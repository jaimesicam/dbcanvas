// opdLink.js: the Operator debugger's address, and the ways into it from other pages. Pure functions.
//
//   #diagnose/k8s-debugger?src=live:3/f1&tab=passes&pass=…&stop=4&snapshot=…&frame=2&file=pkg/…&line=209
//
// src is the operator, tab one of TABS. pass, stop and snapshot open that one; frame is a frame of the
// stop's stack; file and line a place in the source. &at= is when the stop was, in ms: each session
// counts its stops from 1, so a link says which one it means. &log= is a line of an operator log to
// find the code of. stack=…&frame=… in place of src is accepted too.

export const TABS = [['passes', 'Passes'], ['step', 'Step'], ['goroutines', 'Goroutines'], ['effects', 'Effects'], ['recipes', 'Recipes'], ['byhand', 'By hand']]
export const OPD_PATH = '#diagnose/k8s-debugger'

// A source and a path stay readable: the characters a query allows are not escaped.
const enc = (v) => encodeURIComponent(v).replace(/%(2F|3A|40)/g, (m) => decodeURIComponent(m))
const dec = (v) => { try { return decodeURIComponent(v.replace(/\+/g, ' ')) } catch { return v } }
const whole = (v) => (/^\d+$/.test(v || '') ? Number(v) : undefined)

// encodeOpdLink writes the address of a place; what is not given is left out, and so is the tab it
// opens on anyway.
export function encodeOpdLink({ src = '', tab = '', pass = '', stop = 0, at = 0, snapshot = '', frame, file = '', line = 0, log = '' } = {}) {
  const q = [src && `src=${enc(src)}`, tab && tab !== 'passes' && `tab=${tab}`, pass && `pass=${enc(pass)}`, stop > 0 && `stop=${stop}`, stop > 0 && at > 0 && `at=${at}`, snapshot && `snapshot=${enc(snapshot)}`,
    frame > 0 && `frame=${frame}`, file && `file=${enc(file)}`, file && line > 0 && `line=${line}`, log && `log=${enc(log)}`].filter(Boolean)
  return `${OPD_PATH}${q.length ? `?${q.join('&')}` : ''}`
}

// decodeOpdLink reads one, null when the address is not this page's. The tab follows from what is
// named when it is not said.
export function decodeOpdLink(hash) {
  const [path, query = ''] = String(hash || '').split('?')
  if (path !== OPD_PATH && path !== '#operator-debugger') return null
  const p = {}
  for (const kv of query.split('&')) { const i = kv.indexOf('='); if (i > 0) p[kv.slice(0, i)] = dec(kv.slice(i + 1)) }
  const src = p.src || (whole(p.stack) && p.frame ? `live:${p.stack}/${p.frame}` : '')
  const out = { src }
  for (const k of ['pass', 'snapshot', 'file', 'log']) if (p[k]) out[k] = p[k]
  for (const k of ['stop', 'line', 'at']) if (whole(p[k])) out[k] = whole(p[k])
  if (p.src && whole(p.frame) !== undefined) out.frame = whole(p.frame)
  const tab = TABS.some(([id]) => id === p.tab) ? p.tab : ''
  out.tab = tab || (out.snapshot ? 'goroutines' : out.pass ? 'passes' : out.stop || out.file ? 'step' : '')
  return out
}

// readTarget reads what other pages leave under "dbcanvas.debugTarget": "<stack>/<frame>", a source,
// or JSON { target | src, object: { kind, ns, name }, at, by, log, operator,
// file, line }: operator picks a running one of that kind when no source is named.
export function readTarget(raw) {
  const text = String(raw || '')
  if (!text) return null
  let h = { target: text }
  if (text.startsWith('{')) { try { h = JSON.parse(text) } catch { return null } }
  const t = h.src || h.target || ''
  const src = /^(live|kc):/.test(t) ? t : /^\d+\/.+/.test(t) ? `live:${t}` : ''
  if (!src && !h.log) return null
  return { src, object: h.object?.kind && h.object.name ? h.object : null, at: Number(h.at) || 0, by: h.by || '', log: h.log || '', operator: h.operator || '', file: h.file || '', line: Number(h.line) || 0 }
}

const WRITES = new Set(['Create', 'Update', 'Patch', 'Delete', 'StatusUpdate', 'StatusPatch', 'Apply'])
const SLACK = 1500 // ms: the journal samples, and a write is seen a little after it was made

// passThatWrote finds the pass behind a change: one whose traced call wrote the object, else one that
// says so in its log, else the ones that ran at that moment. { pass, how: 'traced' | 'said' | 'near' }.
export function passThatWrote(passes, object, at) {
  if (!object?.name || !(at > 0)) return null
  const end = (p) => p.start + Math.max(0, p.durMs || 0)
  const off = (p) => (at < p.start ? p.start - at : Math.max(0, at - end(p)))
  const near = (passes || []).filter((p) => p.start && off(p) <= SLACK).sort((a, b) => off(a) - off(b))
  const ns = object.ns || object.namespace || ''
  const traced = near.find((p) => (p.calls || []).some((c) => WRITES.has(c.verb) && !c.noop && c.kind === object.kind && c.name === object.name && (!ns || !c.ns || c.ns === ns)))
  if (traced) return { pass: traced, how: 'traced' }
  const word = new RegExp(`(^|[^\\w.-])${object.name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}($|[^\\w.-])`)
  const said = near.find((p) => p.class === 'changes' && word.test(p.did || '') && (p.did || '').toLowerCase().includes(object.kind.toLowerCase()))
  if (said) return { pass: said, how: said.how === 'traced' ? 'traced' : 'said' } // a list leaves the calls out
  const own = near.find((p) => p.kind === object.kind && p.object === `${ns}/${object.name}`)
  const p = own || near.find((x) => x.class === 'changes') || near[0]
  return p ? { pass: p, how: 'near' } : null
}

// touchedKeys finds, among the objects of a Kubernetes board, the ones the operator has just read or
// written (GET /api/opdebug/touched), for the board to light. null when there are none.
export function touchedKeys(objects, touched) {
  const want = new Set((touched || []).map((o) => `${o.kind}/${o.ns || ''}/${o.name}`))
  if (!want.size) return null
  const keys = (objects || []).filter((o) => !o.gone && want.has(`${o.kind}/${o.namespace || ''}/${o.name}`)).map((o) => o.key)
  return keys.length ? new Set(keys) : null
}

// touchedText says what the light means.
export function touchedText(n, stopped) {
  return `${n} lit: the operator read or wrote ${n === 1 ? 'it' : 'them'} ${stopped ? 'before it stopped' : 'just now'}`
}
