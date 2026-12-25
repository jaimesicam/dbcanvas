// coreApi.js — every request the Core dump page makes about readers, waits, the verdict and
// taking a core (spec section 14; corebuild CONTRACT.md). The live gdb session (the Stack tab)
// stays in gdbApi.js: it is a WebSocket and its frames are unchanged.
//
// One module so that a change to a path or a shape is one edit. The shapes the page relies
// on are written beside each call; normalise* in coreModel.js absorbs the small differences
// between the contract and the spec (took_ms vs tookMs, an envelope wrapped in {data}).
//
// Fixtures: with localStorage['dbcanvas.coreFixtures'] = '1' the page reads coreFixtures.js
// instead of the server, so the views can be worked on without a core or a running API.

import { FIXTURE_API } from './coreFixtures.js'

async function request(method, path, body) {
  const opts = { method, headers: { 'Content-Type': 'application/json' }, credentials: 'same-origin' }
  if (body !== undefined) opts.body = JSON.stringify(body)
  const res = await fetch(path, opts)
  let data = null
  const text = await res.text()
  if (text) {
    try { data = JSON.parse(text) } catch { data = text }
  }
  if (!res.ok) {
    const err = new Error((data && data.error) || `Request failed (${res.status})`)
    err.status = res.status
    err.data = data
    throw err
  }
  return data
}

const enc = encodeURIComponent

// coreKey is the {core} of /api/gdb/cores/{core}/… for a core opened in a gdb session on an
// analysis client: the client's stack and node and the core's file name. A core listed by
// GET /api/gdb/cores carries its own `id`, which is used as it is.
// Same form as the server's ids (<stackId>~<nodeId>~<core file>), so a core opened in a session
// and the same core picked from the list are one core to the page.
export const coreKey = (stackId, nodeId, name) => (name ? `${stackId}~${nodeId}~${name}` : '')

export const kitUrl = (engine) => `/api/gdb/kit?engine=${enc(engine || 'any')}`
export const scriptUrl = (rid) => `/api/gdb/readers/${enc(rid)}/script`

export const httpCoreApi = {
  // GET /api/gdb/cores → { cores: [{ id, name, engine, product, version, build, size, signal,
  //   node, stackId, nodeId, nodeKind: vm|container, how: crash|live, at, binary,
  //   client?: 'hidden' (read on the stack's hidden analysis client; node is the core's own node),
  //   state: new|preparing|ready|limited|failed, progress?, why?, warnings?,
  //   steps?: [{ id, title, text, state: done|running|todo|failed|warn }],
  //   verdict?: { class, line }, readers: { done, total } }],
  //   nodes: [{ stackId, nodeId, label, stackName, engine, nodeKind, cluster?, can: { live, abort: { ok, why } } }],
  //   errors? }
  cores: () => request('GET', '/api/gdb/cores'),
  // POST /api/gdb/cores/take {stackId, nodeId, kind: live|abort, confirm} → 202 { id?, job? };
  // a refusal is a 4xx whose `error` says why (a container whose core would land outside it).
  take: (body) => request('POST', '/api/gdb/cores/take', body),
  // POST /api/gdb/cores/arm {stackId, nodeId} → { armed, message }: wait for the next crash
  // (corearm.go); DELETE puts back what arming changed → { restored: [...] }.
  arm: (body) => request('POST', '/api/gdb/cores/arm', body),
  disarm: (body) => request('DELETE', `/api/gdb/cores/arm?stackId=${enc(body.stackId)}&nodeId=${enc(body.nodeId)}`),
  // POST /api/gdb/cores/{id}/analyse [{withTypes}] → 202; progress comes back on the core's
  // `steps`. withTypes: build MongoDB's reduced debug file (a large download) so type readers run.
  analyse: (core, opts) => request('POST', `/api/gdb/cores/${enc(core)}/analyse`, opts?.withTypes ? { withTypes: true } : undefined),

  // GET /api/gdb/readers → { readers: [{ id, title, engine, products, needs, cost, versions:
  //   { verified, read }, after, view, question?, how?, absent?, sample? }] }
  // With a core: each reader also carries that core's by-hand paths (typeDonor, debugDir).
  registry: (core) => request('GET', core ? `/api/gdb/readers?core=${enc(core)}` : '/api/gdb/readers'),
  // GET /api/gdb/readers/{rid}/script → the stand-alone script (text/x-python, or {script}).
  script: (rid) => request('GET', scriptUrl(rid)).then((r) => (typeof r === 'string' ? r : r?.script || '')),

  // GET /api/gdb/cores/{core}/readers → { engine?, readers: [{ id, state: idle|queued|running|done|failed,
  //   cost, needs, took_ms, at, applies?, why?, summary?, progress? }] }
  readers: (core) => request('GET', `/api/gdb/cores/${enc(core)}/readers`),
  // POST …/readers/{rid} → 202; POST …/readers?set=cheap|all → 202
  run: (core, rid) => request('POST', `/api/gdb/cores/${enc(core)}/readers/${enc(rid)}`),
  runSet: (core, set) => request('POST', `/api/gdb/cores/${enc(core)}/readers?set=${enc(set)}`),
  // GET …/readers/{rid} → the stored envelope { reader, v, ok, took_ms, sections, fields, graph,
  //   time, facts, notes, errors }
  envelope: (core, rid) => request('GET', `/api/gdb/cores/${enc(core)}/readers/${enc(rid)}`),

  // GET …/waits → { nodes, edges, roots: [{ id, behind }], filters?: { kinds, tables, sessions }, cycles? }
  waits: (core) => request('GET', `/api/gdb/cores/${enc(core)}/waits`),
  // GET …/verdict → { class, paragraph: [{ text, evidence? }], time: { now_lower, now_upper,
  //   sources: [{ bound, ts, source }], events?: [{ ts, label, evidence? }] }, tiles: [{ label, value, sub?, tone?, evidence? }],
  //   previous?: string }
  verdict: (core) => request('GET', `/api/gdb/cores/${enc(core)}/verdict`),

  // Upload a core (coreUpload.js sends the pieces): GET /api/gdb/uploads → { uploads, limit,
  //   unpackedLimit }; GET …/{id} → { id, state: receiving|queued|unpacking|checking|placing|done|failed,
  //   step, progress, error, received, names, core, coreId, check: { buildIdMatch, missing, warnings … },
  //   build: { product, version, os, osVersion, arch, coreDir, libDir }, notes, masked };
  //   DELETE …/{id} cancels one or removes the uploaded core and its readers' results.
  uploads: () => request('GET', '/api/gdb/uploads'),
  upload: (id) => request('GET', `/api/gdb/uploads/${enc(id)}`),
  // PATCH /api/gdb/uploads/{id} { product, version, os, osVersion } ('' = as detected) → the upload,
  // with `fit`: { ok, standIn?, server?, client?, text? }, whether an analysis client can be built.
  correctUpload: (id, build) => request('PATCH', `/api/gdb/uploads/${enc(id)}`, build),
  removeUpload: (id) => request('DELETE', `/api/gdb/uploads/${enc(id)}`),
  // GET …/compare?with={other} → { a, b: { id, name, node, source, engine, version, buildId, pid, at },
  //   sameBuild, sameServer, sameProcess, swapped?, between_s, summary: [{ text, evidence?, tone? }],
  //   readers: [{ id, changes: [{ kind, what, subject, label, a, b, delta?, per_s?, text }], more? }],
  //   roots: { persisting, new, resolved: [{ id, label, a?, b?, significant, text }] }, onlyA, onlyB }
  // POST …/readers/{rid}/reveal {field: ref} → { field, label, value, showS } (admin only; audited;
  //   spec 12). The page shows the value for showS seconds and keeps it nowhere.
  reveal: (core, rid, field) => request('POST', `/api/gdb/cores/${enc(core)}/readers/${enc(rid)}/reveal`, { field }),
  // POST …/investigation { caseId (0: new), title?, node?, verdict, sections: [{ reader, section? }], roots }
  //   → { caseId, added, skipped }: evidence items linking back to this core's view.
  toCase: (core, body) => request('POST', `/api/gdb/cores/${enc(core)}/investigation`, body),
  compare: (core, other) => request('GET', `/api/gdb/cores/${enc(core)}/compare?with=${enc(other)}`),
  // GET /api/gdb/compare?cores=a,b,c → Galera members at one moment: { members: [{ core, name, uuid,
  //   seqno, safe_to_bootstrap, file_seqno, last_committed, last_applied, position, position_from,
  //   view_status, view_conf_id, view_size, peers: [{ peer, self, link, last_heard, flags }], missing }],
  //   peers: [names], answer: { text, node, core, seqno, equal }, warnings, spread_s }
  compareMembers: (cores) => request('GET', `/api/gdb/compare?cores=${cores.map(enc).join(',')}`),

  // The hidden analysis clients Analyse builds (corehelper_remove.go): GET /api/gdb/clients →
  //   { clients: [{ stackId, stackName, nodeId, label, container, key, state: building|ready|failed|removed,
  //   step, why, removed, memoryMB, proxy, cores, created, lastUsed, readers }] };
  //   DELETE …/nodes/{nid}/coreclient[?dropCache=1] removes one (409 while readers run on it);
  //   POST …/coreclient/rebuild[?dropCache=1] → 202, a new one is built.
  // GET /api/gdb/memory → { settingGB, envGB, hostGB, maxGB, auto: { mysql, mongodb, other }, lowGB, waiting }
  //   (corememory.go), beside the setting coreClientMemoryGB.
  memory: () => request('GET', '/api/gdb/memory'),
  clients: () => request('GET', '/api/gdb/clients').then((r) => r?.clients || []),
  removeClient: (stackId, nodeId, dropCache) =>
    request('DELETE', `/api/stacks/${enc(stackId)}/nodes/${enc(nodeId)}/coreclient${dropCache ? '?dropCache=1' : ''}`),
  rebuildClient: (stackId, nodeId, dropCache) =>
    request('POST', `/api/stacks/${enc(stackId)}/nodes/${enc(nodeId)}/coreclient/rebuild${dropCache ? '?dropCache=1' : ''}`),
}

// coreApi is what the page uses: the server, or the fixtures while developing.
export function coreApi() {
  try {
    if (typeof localStorage !== 'undefined' && localStorage.getItem('dbcanvas.coreFixtures') === '1') return FIXTURE_API
  } catch { /* storage refused: the server it is */ }
  return httpCoreApi
}
