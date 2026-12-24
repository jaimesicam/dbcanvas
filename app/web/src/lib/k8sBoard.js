import { mergeObject, mergeStates, emptyModel, tombstone, toneRank, SECONDARY_KINDS, parseSourceId } from './k8sStates.js'
import { NOT_FOLLOWED } from './k8sKinds.js'

// k8sBoard.js: what the Kubernetes States page works out about a board, away from the drawing.
//
//   mergeBoard / mergeDelta   the server's boards and changes folded into the page's state
//   graphOf, relatedOf        what belongs to what
//   ownerBands                the Owners view: bands, lanes, stacks and folds
//   parseQuery, matcher       the query line
//   tableRows, toCSV          the Table view
//   encodeLink, decodeLink    the address
//
// Everything here is a pure function of its arguments.

// ---------------------------------------------------------------- state

// EXTRAS are the parts of a board beside its objects. A delta carries only those that changed,
// and then whole.
export const EXTRAS = ['at', 'source', 'operator', 'clusterNamespace', 'namespaces', 'kinds', 'edges', 'notes', 'roles', 'usage',
  'metricsAt', 'metricsNote', 'nodes', 'risks', 'volumes', 'operations', 'warnings']

export const emptyState = () => ({ ...emptyModel(), board: null, graph: graphOf([]) })

// keepEdges adds to the new relations the old ones of an object that is gone: a deleted pod
// stays in its workload's lane until it is dismissed.
function keepEdges(prev, next, byKey) {
  const has = new Set(next.map((e) => `${e.from} ${e.type} ${e.to}`))
  const old = (prev || []).filter((e) => (byKey.get(e.from)?.gone || byKey.get(e.to)?.gone) && byKey.has(e.from) && byKey.has(e.to)
    && !has.has(`${e.from} ${e.type} ${e.to}`))
  return old.length ? [...next, ...old] : next
}

function withBoard(state, prev, extras) {
  const board = { ...(prev?.board || {}), ...extras }
  const edges = extras.edges || prev?.board?.edges || []
  board.edges = keepEdges(prev?.board?.edges, edges, state.byKey)
  board.objects = state.objects
  const graph = prev?.board?.edges === board.edges ? prev.graph : graphOf(board.edges)
  return { ...state, board, graph }
}

const pickExtras = (msg) => Object.fromEntries(EXTRAS.filter((k) => msg[k] !== undefined).map((k) => [k, msg[k]]))

// mergeBoard folds a whole board into the state. The first one is not news, so nothing on it is
// lit; a later one (after the stream was lost and read again) shows what changed meanwhile.
export function mergeBoard(prev, board, now = Date.now()) {
  const first = !prev?.board
  let state = mergeStates(prev, { objects: board?.objects || [], capturedAt: board?.at || '' }, now)
  if (first) {
    const objects = state.objects.map((o) => ({ ...o, firstSeen: 0, updatedAt: 0 }))
    state = { ...state, objects, byKey: new Map(objects.map((o) => [o.key, o])) }
  }
  return withBoard(state, prev, pickExtras(board || {}))
}

// mergeDelta folds one change message into the state. An object keeps its place; a new one goes
// after the last of its kind that sorts before it.
export function mergeDelta(prev, msg, now = Date.now()) {
  if (!prev?.board) return prev
  const byKey = new Map(prev.byKey)
  let objects = prev.objects
  const added = []
  const touched = new Set()
  for (const o of msg.objects || []) {
    const was = byKey.get(o.uid)
    byKey.set(o.uid, mergeObject(was, o, now))
    touched.add(o.uid)
    if (!was) added.push(o.uid)
  }
  // A kind the reader switched off leaves without a tombstone: its objects are still there.
  const off = new Set((msg.entries || []).filter((e) => e.op === 'del' && e.text === NOT_FOLLOWED).map((e) => e.uid))
  for (const uid of off) byKey.delete(uid)
  if (off.size) objects = objects.filter((o) => !off.has(o.key))
  for (const uid of msg.gone || []) {
    const was = byKey.get(uid)
    if (!was) continue
    byKey.set(uid, tombstone(was, now))
    touched.add(uid)
  }
  if (touched.size) objects = objects.map((o) => (touched.has(o.key) ? byKey.get(o.key) : o))
  for (const uid of added) objects = insertObject(objects, byKey.get(uid))
  const state = { objects, byKey, capturedAt: msg.at || prev.capturedAt, samples: prev.samples + 1 }
  return withBoard(state, prev, pickExtras(msg))
}

function insertObject(objects, o) {
  const at = (x) => `${x.namespace || ''}/${x.name}`
  let last = -1
  for (let i = 0; i < objects.length; i++) {
    if (objects[i].kind !== o.kind) continue
    if (last < 0 || at(objects[i]) <= at(o)) last = at(objects[i]) <= at(o) ? i + 1 : i
  }
  const i = last < 0 ? objects.length : last
  return [...objects.slice(0, i), o, ...objects.slice(i)]
}

// afterDismiss keeps the board in step when a tombstone is dismissed (lib/k8sStates.js).
export const afterDismiss = (prev, next) => (next === prev ? prev : { ...prev, ...next, board: prev.board && { ...prev.board, objects: next.objects } })

// modelOf is what the views read: the objects, how they relate, and what is said beside them.
// changedAt is when each object last changed, from the journal and from what this page saw.
export function modelOf(state, entries) {
  const changedAt = new Map()
  for (const e of entries || []) {
    if (!e.uid || e.quiet || (e.op !== 'add' && e.op !== 'mod' && e.op !== 'del')) continue
    if (e.t > (changedAt.get(e.uid) || 0)) changedAt.set(e.uid, e.t)
  }
  for (const o of state.objects) if (o.updatedAt > (changedAt.get(o.key) || 0)) changedAt.set(o.key, o.updatedAt)
  const b = state.board || {}
  return { objects: state.objects, byKey: state.byKey, graph: state.graph || graphOf([]), changedAt,
    notes: b.notes || {}, roles: b.roles || {}, usage: b.usage || {} }
}

// annotationsOf is the notes somebody pinned to each object, newest last.
export function annotationsOf(entries) {
  const out = new Map()
  for (const e of entries || []) {
    if (e.op !== 'note' || !e.uid) continue
    out.set(e.uid, [...(out.get(e.uid) || []), e])
  }
  return out
}

// ---------------------------------------------------------------- relations

export function graphOf(edges) {
  const out = new Map()
  const into = new Map()
  const push = (m, k, v) => { const l = m.get(k); if (l) l.push(v); else m.set(k, [v]) }
  for (const e of edges || []) {
    push(out, e.from, { uid: e.to, type: e.type })
    push(into, e.to, { uid: e.from, type: e.type })
  }
  return { out, into }
}

const linked = (map, uid, ...types) => (map.get(uid) || []).filter((e) => types.includes(e.type)).map((e) => e.uid)

// relatedOf is everything an object depends on and everything that depends on it, itself
// included. A pod's node is related to it; the other pods of that node are not.
const DEPENDS = new Set(['owns', 'runs on', 'mounts', 'uses', 'selects', 'serves', 'manages'])
export function relatedOf(graph, uid) {
  const all = new Set([uid])
  for (const [forward, back] of [[graph.out, graph.into], [graph.into, graph.out]]) {
    const seen = new Set([uid])
    const todo = [uid]
    while (todo.length) {
      const at = todo.pop()
      for (const e of forward.get(at) || []) if (DEPENDS.has(e.type) && !seen.has(e.uid)) { seen.add(e.uid); todo.push(e.uid) }
      // A Job depends on nothing of the backup it was made for; the backup depends on the Job.
      for (const e of back.get(at) || []) if (!DEPENDS.has(e.type) && !seen.has(e.uid)) { seen.add(e.uid); todo.push(e.uid) }
    }
    for (const k of seen) all.add(k)
  }
  return all
}

// ownersOf is an object's owners, nearest first, up to the root.
export function ownersOf(model, uid) {
  const out = []
  const seen = new Set([uid])
  for (let at = parentOf(model, uid); at && !seen.has(at); at = parentOf(model, at)) {
    seen.add(at)
    out.push(at)
  }
  return out
}

// parentOf is what an object belongs under: its owner, the backup a Job was made for, or the
// cluster a backup is of. A node owns the pods of its own manifests; that is not belonging.
function parentOf(model, uid) {
  const { graph, byKey } = model
  const owner = linked(graph.into, uid, 'owns').find((k) => byKey.has(k) && byKey.get(k).kind !== 'Node')
  if (owner) return owner
  const o = byKey.get(uid)
  if (o?.ownerUid && byKey.has(o.ownerUid) && byKey.get(o.ownerUid).kind !== 'Node') return o.ownerUid
  return linked(graph.out, uid, 'made by', 'acts on').find((k) => byKey.has(k)) || ''
}

// RELATIONS are the Related tab's groups: [heading, which way, relation].
const RELATIONS = [
  ['Owns', 'out', 'owns'], ['Made by', 'out', 'made by'], ['Made this', 'into', 'made by'], ['Is of', 'out', 'acts on'],
  ['Backups and restores', 'into', 'acts on'], ['Managed by', 'into', 'manages'], ['Manages', 'out', 'manages'],
  ['Runs on', 'out', 'runs on'], ['Pods here', 'into', 'runs on'], ['Mounts', 'out', 'mounts'], ['Mounted by', 'into', 'mounts'],
  ['Uses', 'out', 'uses'], ['Used by', 'into', 'uses'], ['Serves', 'out', 'serves'], ['Selects, not serving', 'out', 'selects'],
  ['Served by', 'into', 'serves'], ['Selected by', 'into', 'selects'],
]

// relationsOf is the Related tab: the owners up to the root, then each kind of relation.
export function relationsOf(model, uid) {
  const { graph, byKey } = model
  const get = (list) => list.map((k) => byKey.get(k)).filter(Boolean)
  const groups = []
  const owners = get(ownersOf(model, uid))
  if (owners.length) groups.push({ title: 'Belongs to', objects: owners })
  const above = new Set(owners.map((o) => o.key))
  for (const [title, way, type] of RELATIONS) {
    let list = linked(way === 'out' ? graph.out : graph.into, uid, type)
    // Serving says selected already.
    if (type === 'selects') { const s = new Set(linked(way === 'out' ? graph.out : graph.into, uid, 'serves')); list = list.filter((k) => !s.has(k)) }
    if (type === 'made by' && way === 'out') list = list.filter((k) => !above.has(k))
    if (type === 'acts on' && way === 'out') list = list.filter((k) => !above.has(k))
    const objects = get(list)
    if (objects.length) {
      groups.push({ title: titleFor(title, byKey.get(uid)?.kind, objects[0].kind), objects: sortByTone(objects) })
    }
  }
  return groups
}

// titleFor words the relations that read differently for one kind.
function titleFor(title, kind, other) {
  if (title === 'Selects, not serving' && kind !== 'Service') return 'Selects'
  if (title === 'Mounts' && other === 'Node') return 'Lives on'
  if (title === 'Mounted by' && kind === 'Node') return 'Volumes that live here'
  return title
}

const sortByTone = (list) => list.map((o, i) => [o, i]).sort((a, b) => toneRank(toneKey(b[0])) - toneRank(toneKey(a[0])) || a[1] - b[1]).map(([o]) => o)

export const toneKey = (o) => (o.gone ? 'gone' : o.tone || 'ok')
export const alarmed = (o) => o.gone || o.tone === 'bad' || o.tone === 'warn'

// ---------------------------------------------------------------- kinds

export const WORKLOADS = new Set(['StatefulSet', 'Deployment', 'DaemonSet', 'ReplicaSet', 'ReplicationController', 'CronJob', 'Job'])
const BUILTIN = new Set([...WORKLOADS, ...SECONDARY_KINDS, 'Pod', 'Node', 'Service', 'PersistentVolumeClaim', 'PersistentVolume',
  'PodDisruptionBudget', 'Ingress', 'HorizontalPodAutoscaler', 'VolumeSnapshot', 'VolumeSnapshotContent', 'VolumeSnapshotClass',
  'Certificate', 'CertificateRequest', 'Issuer', 'ClusterIssuer', 'Order', 'Challenge',
  'ValidatingAdmissionPolicy', 'ValidatingAdmissionPolicyBinding', 'FlowSchema', 'PriorityLevelConfiguration', 'CSIStorageCapacity'])
export const isCustom = (o) => !BUILTIN.has(o.kind)

// SYSTEM namespaces hold what the cluster runs for itself.
const SYSTEM = /^(kube-.*|local-path-storage|cert-manager|metallb-system|ingress-nginx|calico-.*|tigera-operator|longhorn-system|rook-ceph|gatekeeper-system|cattle-.*)$/
export const isSystem = (ns) => SYSTEM.test(ns || '')

// plural is a count with its noun: "1 pod", "3 pods".
export const plural = (n, one, many = `${one}s`) => `${n} ${n === 1 ? one : many}`
export const kindPlural = (kind, n) => (n === 1 ? kind : /(s|x|ch|sh)$/.test(kind) ? `${kind}es` : /[^aeiou]y$/.test(kind) ? `${kind.slice(0, -1)}ies` : `${kind}s`)

// ---------------------------------------------------------------- the Owners view

const ordinal = (name) => { const m = /-(\d+)$/.exec(name); return m ? Number(m[1]) : -1 }

// lowestFirst says whether an owner's operator restarts these pods from the lowest number up. Seen in
// the lab: those for MySQL and PostgreSQL do, everything else goes down. k8soperations.go has the same rule.
export const lowestFirst = (root, pods) => /^(PerconaPGCluster|PostgresCluster)$/.test(root?.kind || '')
  || (isCustom(root) && ['database', 'mysql'].includes(pods[0]?.labels?.['app.kubernetes.io/component']))

// restartOrder puts a workload's pods in the order they are restarted: the highest number first,
// as a StatefulSet does, or the lowest where the operator goes up. Percona's and CloudNativePG's
// operators leave the writer for last.
export function restartOrder(pods, { roles = {}, writerLast = false, up = false } = {}) {
  const late = (o) => (writerLast && roles[o.key]?.writer && !o.gone ? 1 : 0)
  return [...pods].sort((a, b) => late(a) - late(b) || (up ? ordinal(a.name) - ordinal(b.name) : ordinal(b.name) - ordinal(a.name)) || a.name.localeCompare(b.name) || (a.gone ? 1 : 0) - (b.gone ? 1 : 0))
}

// revisionMarks says, while a workload's pods are not all of its newest revision, which pods are new
// and which is next in the order given. {} when they all are. A StatefulSet names its newest
// revision (target) before the first pod is replaced; elsewhere it is that of the youngest pod.
export function revisionMarks(pods, target = '') {
  const live = pods.filter((p) => !p.gone && p.revision)
  if (new Set([...live.map((p) => p.revision), ...(target && live.length ? [target] : [])]).size < 2) return {}
  const newest = target || live.reduce((a, b) => ((b.createdAt || '') > (a.createdAt || '') ? b : a)).revision
  const marks = {}
  let next = true
  for (const p of live) {
    if (p.revision === newest) marks[p.key] = 'new'
    else { marks[p.key] = next ? 'next' : 'old'; next = false }
  }
  return marks
}

// stackPods joins the healthy pods of one workload that say the same into one card, where the
// first of them stands. A pod that differs in anything the card shows stands alone, and so does
// one in `apart` (the selected one).
export function stackPods(pods, { roles = {}, notes = {}, apart = new Set(), marks = {} } = {}) {
  const alike = (p) => (p.gone || p.tone !== 'ok' || notes[p.key]?.length || apart.has(p.key) || Object.keys(marks).length ? ''
    : [p.summary, p.revision || '', roles[p.key]?.text || '', !!roles[p.key]?.writer, p.restarts || 0].join('\u0000'))
  const groups = new Map()
  const out = []
  for (const p of pods) {
    const k = alike(p)
    const g = k && groups.get(k)
    if (g) { g.pods.push(p); continue }
    const item = { pods: [p] }
    if (k) groups.set(k, item)
    out.push(item)
  }
  return out.map((g) => (g.pods.length > 1 ? { stack: true, key: `stack:${g.pods[0].key}`, pods: g.pods, pod: g.pods[0] } : { key: g.pods[0].key, pod: g.pods[0], pods: g.pods }))
}

// laneOf is a workload with what stands beside its pods: claims, Services, budget.
function laneOf(model, obj, pods, extra = {}) {
  const { graph, byKey } = model
  const side = []
  const seen = new Set()
  const add = (k) => { const o = byKey.get(k); if (o && !seen.has(k)) { seen.add(k); side.push(o) } }
  for (const p of pods) for (const k of linked(graph.out, p.key, 'mounts')) if (byKey.get(k)?.kind === 'PersistentVolumeClaim') add(k)
  if (obj) for (const k of linked(graph.out, obj.key, 'owns')) if (byKey.get(k)?.kind === 'PersistentVolumeClaim') add(k)
  for (const kind of ['Service', 'PodDisruptionBudget']) {
    for (const p of pods) for (const k of linked(graph.into, p.key, 'serves', 'selects')) if (byKey.get(k)?.kind === kind) add(k)
    if (obj) for (const k of linked(graph.out, obj.key, 'owns')) if (byKey.get(k)?.kind === kind) add(k)
  }
  return { key: obj?.key || extra.key, obj, pods, side, jobs: [], ...extra }
}

// KEEP_FINISHED is how many finished backups and Jobs of an owner stay in sight.
const KEEP_FINISHED = 2

// ownerBands lays the Owners view out.
//
//   bands   [{ key, root, title, inner, lanes, finished, side, counts, system }]
//   loose   amber, red or deleted objects that belong under none of them
//   folds   [{ id, namespace, tone, objects, note }], everything else, counted
//
// `shown` says whether an object passes the query and the kind chips; a band or lane stays for
// context as long as anything in it does. `open` holds the ids of the folds that are open.
export function ownerBands(model, { shown = () => true, open = new Set() } = {}) {
  const { objects, byKey, graph } = model
  const parent = new Map()
  const kids = new Map()
  for (const o of objects) {
    const p = parentOf(model, o.key)
    if (!p) continue
    parent.set(o.key, p)
    if (kids.has(p)) kids.get(p).push(o)
    else kids.set(p, [o])
  }
  const under = (key, seen = new Set()) => {
    const out = []
    for (const o of kids.get(key) || []) {
      if (seen.has(o.key)) continue
      seen.add(o.key)
      out.push(o, ...under(o.key, seen))
    }
    return out
  }
  // A custom resource heads a band when something came of it, or an operator answers for it.
  const heads = (o) => {
    if (parent.has(o.key)) return false
    if (WORKLOADS.has(o.kind)) return true
    return isCustom(o) && (linked(graph.into, o.key, 'manages').length > 0
      || under(o.key).some((x) => x.kind === 'Pod' || WORKLOADS.has(x.kind)))
  }
  const placed = new Set()
  const bands = []
  const roots = objects.filter(heads)

  // An operator that answers for one cluster stands in that cluster's band.
  const guest = new Map()
  for (const o of roots) {
    const managed = linked(graph.out, o.key, 'manages').filter((k) => byKey.has(k) && !parent.has(k) && roots.some((r) => r.key === k))
    if (managed.length === 1) guest.set(o.key, managed[0])
  }

  for (const root of roots) {
    if (guest.has(root.key)) continue
    const custom = isCustom(root)
    const all = [root, ...under(root.key)]
    for (const [k, host] of guest) if (host === root.key) all.push(byKey.get(k), ...under(k))
    const writerLast = custom && /^(Percona|Cluster$)/.test(root.kind)
    const podsUnder = (key) => under(key).filter((x) => x.kind === 'Pod')
    const lanes = []
    const taken = new Set()
    const take = (o, extra) => {
      const mine = podsUnder(o.key)
      const pods = restartOrder(mine, { roles: model.roles, writerLast, up: lowestFirst(root, mine) })
      const lane = laneOf(model, o, pods, extra)
      lane.jobs = o.kind === 'Job' ? [] : under(o.key).filter((x) => x.kind === 'Job')
      lanes.push(lane)
      for (const x of [o, ...under(o.key)]) taken.add(x.key)
    }
    for (const o of all) {
      if (taken.has(o.key)) continue
      if (WORKLOADS.has(o.kind)) take(o)
      // A backup or a restore is a lane with its Job in it.
      else if (o !== root && linked(graph.out, o.key, 'acts on').length) take(o)
    }
    // A cluster that owns its pods itself, as CloudNativePG's does.
    const own = all.filter((o) => o.kind === 'Pod' && !taken.has(o.key))
    if (own.length) {
      lanes.unshift(laneOf(model, null, restartOrder(own, { roles: model.roles, writerLast, up: lowestFirst(root, own) }), { key: `pods:${root.key}`, title: root.name, kind: 'Pods' }))
      own.forEach((o) => taken.add(o.key))
    }
    const inLanes = new Set(lanes.flatMap((l) => l.side.map((o) => o.key)))
    const rest = all.filter((o) => o !== root && !taken.has(o.key) && !inLanes.has(o.key))
    const inner = rest.filter((o) => isCustom(o))
    const side = rest.filter((o) => ['PersistentVolumeClaim', 'Service', 'PodDisruptionBudget'].includes(o.kind))
    const members = [...new Map([...all, ...lanes.flatMap((l) => l.side)].map((o) => [o.key, o])).values()]
    bands.push({ key: root.key, root, inner, lanes, side, members, namespace: root.namespace, system: isSystem(root.namespace) })
  }

  // Pods nobody owns, one band per namespace.
  const bare = new Map()
  for (const o of objects) if (o.kind === 'Pod' && !parent.has(o.key)) { if (bare.has(o.namespace)) bare.get(o.namespace).push(o); else bare.set(o.namespace, [o]) }
  for (const [ns, pods] of bare) {
    const lane = laneOf(model, null, pods, { key: `bare:${ns}`, title: ns, kind: 'Pods' })
    bands.push({ key: `bare:${ns}`, root: null, title: ns, inner: [], lanes: [lane], side: [], members: [...pods, ...lane.side], namespace: ns, system: isSystem(ns) })
  }

  // Custom resources first, then workloads, then bare pods; the cluster's own last.
  const order = (b) => (b.system ? 4 : 0) + (!b.root ? 2 : isCustom(b.root) ? 0 : 1)
  bands.sort((a, b) => order(a) - order(b))

  const inSight = []
  const folded = []
  for (const b of bands) {
    if (!b.members.some(shown)) continue
    // The cluster's own namespaces fold, except what is wrong in them.
    if (b.system && !b.members.some((o) => alarmed(o) && shown(o)) && !open.has(foldId(b.namespace, 'system'))) { folded.push(b); continue }
    b.members.forEach((o) => placed.add(o.key))
    inSight.push(foldFinished(trimBand(b, shown), open))
  }
  for (const b of folded) b.members.forEach((o) => placed.add(o.key))

  const loose = []
  const left = []
  for (const o of objects) {
    if (placed.has(o.key) || !shown(o)) continue
    // An EndpointSlice repeats its Service, which is placed.
    if (alarmed(o) && !placed.has(parent.get(o.key))) loose.push(o)
    else left.push(o)
  }
  // A system namespace is one line, whatever is in it. Opened, its workloads are bands above and
  // the line holds the rest.
  const system = new Map()
  const into = (ns, list) => system.set(ns, [...(system.get(ns) || []), ...list])
  for (const b of bands) if (b.system && b.members.some(shown)) into(b.namespace, folded.includes(b) ? b.members.filter(shown) : [])
  for (const f of foldsOf(left.filter((o) => isSystem(o.namespace) && !alarmed(o)))) into(f.namespace, f.objects)
  const folds = [...system].map(([ns, list]) => ({ id: foldId(ns, 'system'), namespace: ns, tone: 'system', objects: [...new Map(list.map((o) => [o.key, o])).values()] }))
    .filter((f) => f.objects.length || open.has(f.id))
  return { bands: inSight, loose, folds: [...folds, ...foldsOf(left.filter((o) => !isSystem(o.namespace) || alarmed(o)))] }
}

export const foldId = (ns, tone) => `${ns || ''}:${tone}`

// foldsOf counts objects per namespace and tone, as the folded lines say them.
export function foldsOf(objects) {
  const groups = new Map()
  for (const o of objects) {
    const id = foldId(o.namespace, toneKey(o))
    if (!groups.has(id)) groups.set(id, { id, namespace: o.namespace || '', tone: toneKey(o), objects: [] })
    groups.get(id).objects.push(o)
  }
  return [...groups.values()].sort((a, b) => a.namespace.localeCompare(b.namespace) || toneRank(b.tone) - toneRank(a.tone))
}

// kindCounts is a fold's content in words: "3 Services, 2 Leases, 1 StorageClass".
export function kindCountsText(objects, cap = 4) {
  const counts = new Map()
  for (const o of objects) counts.set(o.kind, (counts.get(o.kind) || 0) + 1)
  const list = [...counts].sort((a, b) => b[1] - a[1])
  const head = list.slice(0, cap).map(([k, n]) => `${n} ${kindPlural(k, n)}`)
  const more = list.slice(cap).reduce((n, [, c]) => n + c, 0)
  return head.join(', ') + (more ? ` and ${more} more` : '')
}

// trimBand leaves out of a band what the query excludes. Workloads with something left stay.
function trimBand(b, shown) {
  const lanes = b.lanes.map((l) => {
    const pods = l.pods.filter(shown)
    const side = l.side.filter(shown)
    const self = l.obj ? shown(l.obj) || l.jobs.some(shown) : false
    return self || pods.length || side.length ? { ...l, pods, side, faint: l.obj ? !self : false, away: l.pods.length - pods.length } : null
  }).filter(Boolean)
  return { ...b, lanes, side: b.side.filter(shown), inner: b.inner.filter(shown), faint: !!b.root && !shown(b.root) }
}

// foldFinished keeps the newest finished backups and Jobs of an owner and folds the rest.
function foldFinished(b, open) {
  const isRun = (l) => l.obj && (l.obj.kind === 'Job' || (isCustom(l.obj) && l.obj.key !== b.root?.key))
  const ended = b.lanes.filter((l) => isRun(l) && !alarmed(l.obj) && !l.pods.some((p) => alarmed(p) || p.tone === 'ok'))
  const id = `${b.key}:finished`
  if (ended.length <= KEEP_FINISHED + 1 || open.has(id)) return { ...b, finished: null }
  const old = new Set([...ended].sort((x, y) => (y.obj.createdAt || '').localeCompare(x.obj.createdAt || '')).slice(KEEP_FINISHED).map((l) => l.key))
  return { ...b, lanes: b.lanes.filter((l) => !old.has(l.key)), finished: { id, n: old.size, objects: ended.filter((l) => old.has(l.key)).map((l) => l.obj) } }
}

// bandCounts is what a band's root owns, in words.
export function bandCounts(b) {
  const n = (f) => b.members.filter((o) => !o.gone && f(o)).length
  const parts = []
  const w = n((o) => WORKLOADS.has(o.kind) && o.kind !== 'ReplicaSet' && o.kind !== 'Job' && o !== b.root)
  const p = n((o) => o.kind === 'Pod')
  const c = n((o) => o.kind === 'PersistentVolumeClaim')
  if (w) parts.push(plural(w, 'workload'))
  if (p) parts.push(plural(p, 'pod'))
  if (c) parts.push(plural(c, 'claim'))
  return parts.join(', ')
}

// rootFacts is a custom resource's status in one line: "pxc 2 of 3, haproxy 3 of 3", then the
// properties that are neither counts nor plumbing.
export function rootFacts(obj, cap = 5) {
  const props = new Map((obj?.props || []).map((p) => [p.key, p]))
  const out = []
  const used = new Set()
  for (const [k, p] of props) {
    const m = /^(.*?)\.?(ready|readyInstances)$/i.exec(k)
    if (!m) continue
    const of = props.get(m[1] ? `${m[1]}.size` : 'size') || (m[2] !== 'ready' && props.get('instances'))
    if (!of) continue
    used.add(k); used.add(of.key)
    if (m[1]) out.push({ text: `${m[1]} ${p.value} of ${of.value}`, tone: Number(p.value) < Number(of.value) ? 'warn' : '' })
    else if (m[2] !== 'ready') out.push({ text: `${p.value} of ${of.value} ready`, tone: Number(p.value) < Number(of.value) ? 'warn' : '' })
    const status = props.get(`${m[1]}.status`)
    if (status) used.add(status.key)
  }
  for (const [k, p] of props) {
    if (used.has(k) || /selector|label|hash|secret|certificate|timestamp|^(state|phase|size|ready)$/i.test(k) || String(p.value).length > 60 || /^\d{4}-\d\d-\d\dT/.test(p.value)) continue
    out.push({ text: `${k} ${p.value}`, tone: p.tone === 'bad' || p.tone === 'warn' ? p.tone : '' })
  }
  return out.slice(0, cap)
}

// sideText is one line beside a lane's pods.
export function sideText(o, model) {
  if (o.kind === 'PersistentVolumeClaim') {
    const u = model.usage[o.key]
    const full = u?.volCap ? `, ${Math.round((100 * u.volUsed) / u.volCap)}% used` : ''
    return `${o.name} ${o.gone ? 'deleted' : o.summary}${full}`
  }
  if (o.kind === 'Service') {
    const out = model.graph.out.get(o.key) || []
    const n = out.filter((e) => e.type === 'serves').length
    return out.length || n ? `Service ${o.name}: ${plural(n, 'endpoint')}` : `Service ${o.name}`
  }
  if (o.kind === 'PodDisruptionBudget') {
    const p = (o.props || []).find((x) => x.key === 'Disruptions allowed')
    return p ? `Budget: ${plural(Number(p.value), 'disruption')} allowed` : `Budget ${o.name}`
  }
  return `${o.kind} ${o.name}`
}

// foldColumn is a column of the Kinds view: past `limit` objects, the healthy and finished ones
// fold into a line per namespace and tone. A group of fewer than four is not worth a line.
export function foldColumn(objects, open = new Set(), { limit = 12, keep = new Set(), kind = '' } = {}) {
  if (objects.length <= limit) return { cards: objects, folds: [] }
  const quiet = foldsOf(objects.filter((o) => !alarmed(o) && !keep.has(o.key))).filter((f) => f.objects.length >= 4)
    .map((f) => ({ ...f, id: `${kind}:${f.id}` }))
  const hidden = new Set(quiet.filter((f) => !open.has(f.id)).flatMap((f) => f.objects.map((o) => o.key)))
  return { cards: objects.filter((o) => !hidden.has(o.key)), folds: quiet.map((f) => ({ ...f, open: open.has(f.id) })) }
}

// ---------------------------------------------------------------- the query line
//
//   namespace:pxc kind:pod tone:warn node:node-b owner:cluster1-pxc label:app=haproxy
//   restarts>3 changed<10m age>1d name:pxc "any words" -kind:service crashloop

const KIND_ALIAS = {
  po: 'pod', sts: 'statefulset', deploy: 'deployment', ds: 'daemonset', rs: 'replicaset', cj: 'cronjob', no: 'node', ns: 'namespace',
  pvc: 'persistentvolumeclaim', claim: 'persistentvolumeclaim', pv: 'persistentvolume', volume: 'persistentvolume', svc: 'service',
  pdb: 'poddisruptionbudget', budget: 'poddisruptionbudget', cm: 'configmap', ep: 'endpointslice', netpol: 'networkpolicy', sc: 'storageclass',
}
const TONE_ALIAS = {
  bad: 'bad', broken: 'bad', red: 'bad', warn: 'warn', warning: 'warn', changing: 'warn', amber: 'warn', ok: 'ok', healthy: 'ok', green: 'ok',
  done: 'done', finished: 'done', grey: 'done', gone: 'gone', deleted: 'gone',
}
const FIELD_ALIAS = { ns: 'namespace', k: 'kind', status: 'tone', l: 'label', labels: 'label', n: 'name', restart: 'restarts' }
export const QUERY_FIELDS = ['namespace', 'kind', 'tone', 'node', 'owner', 'label', 'name', 'restarts', 'changed', 'age']
const UNIT = { s: 1e3, m: 60e3, h: 3600e3, d: 86400e3, w: 7 * 86400e3 }

export function parseDuration(s) {
  const parts = [...String(s).matchAll(/(\d+(?:\.\d+)?)([smhdw])/gi)]
  if (!parts.length || parts.map((m) => m[0]).join('') !== s) return null
  return parts.reduce((n, m) => n + Number(m[1]) * UNIT[m[2].toLowerCase()], 0)
}

// tokens splits a query at spaces outside quotes: [{ raw, text, quoted }].
function tokens(text) {
  const out = []
  let cur = null
  let quote = false
  for (const ch of text) {
    if (ch === '"') { cur = cur || { raw: '', text: '', quoted: false }; if (!cur.text) cur.quoted = true; cur.raw += ch; quote = !quote; continue }
    if (!quote && /\s/.test(ch)) { if (cur) out.push(cur); cur = null; continue }
    cur = cur || { raw: '', text: '', quoted: false }
    cur.raw += ch; cur.text += ch
  }
  if (cur) out.push(cur)
  return { list: out, open: quote }
}

// parseQuery reads the line: { terms: [{ field, op, value, not, raw }], errors: [text] }. A term
// that cannot be read is an error and is left out; the rest still applies.
export function parseQuery(text) {
  const { list, open } = tokens(String(text || ''))
  const terms = []
  const errors = []
  if (open) errors.push('A quote is not closed.')
  for (const t of list) {
    const not = t.raw.startsWith('-') && t.raw.length > 1
    const raw = not ? t.raw.slice(1) : t.raw
    const body = not ? t.text.slice(1) : t.text
    const m = raw.startsWith('"') ? null : /^([a-z]+)(:|>=|<=|>|<|=)(.*)$/is.exec(body)
    if (!m) { if (body) terms.push({ field: 'any', op: ':', value: body.toLowerCase(), not, raw: t.raw }); continue }
    const field = FIELD_ALIAS[m[1].toLowerCase()] || m[1].toLowerCase()
    const [, , op, value] = m
    if (!QUERY_FIELDS.includes(field)) {
      errors.push(`"${m[1]}" is not a field. Fields: ${QUERY_FIELDS.join(', ')}. Put quotes round words to search for them as they are.`)
      continue
    }
    if (value === '') { errors.push(`${field}${op} needs a value.`); continue }
    const add = (v) => terms.push({ field, op, value: v, not, raw: t.raw })
    if (field === 'restarts') {
      if (!/^\d+$/.test(value)) { errors.push(`restarts takes a number, as in restarts>3.`); continue }
      add(Number(value))
    } else if (field === 'age' || field === 'changed') {
      const ms = parseDuration(value)
      if (ms === null) { errors.push(`${field} takes a time, as in ${field === 'age' ? 'age>1d' : 'changed<10m'} (s, m, h, d or w).`); continue }
      if (op === ':' || op === '=') { errors.push(`${field} takes < or >, as in ${field === 'age' ? 'age>1d' : 'changed<10m'}.`); continue }
      add(ms)
    } else if (op !== ':' && op !== '=') {
      errors.push(`${field} takes a colon, as in ${field}:${field === 'tone' ? 'warn' : value}.`)
    } else if (field === 'tone') {
      const tones = value.toLowerCase().split(',').filter(Boolean)
      const wrong = tones.find((x) => !TONE_ALIAS[x])
      if (wrong) { errors.push(`"${wrong}" is not a tone. Tones: bad, warn, ok, done, gone.`); continue }
      add(tones.map((x) => TONE_ALIAS[x]))
    } else if (field === 'label') {
      const i = value.indexOf('=')
      add(i < 0 ? { key: value, value: null } : { key: value.slice(0, i), value: value.slice(i + 1) })
    } else add(value.toLowerCase().split(',').filter(Boolean).map((v) => (field === 'kind' ? KIND_ALIAS[v] || v : v)))
  }
  return { terms, errors }
}

// glob matches a whole value; * stands for anything.
function glob(pattern, value) {
  if (!pattern.includes('*')) return pattern === value
  return new RegExp(`^${pattern.split('*').map((s) => s.replace(/[.+?^${}()|[\]\\]/g, '\\$&')).join('.*')}$`).test(value)
}

const compare = (op, a, b) => (op === '>' ? a > b : op === '<' ? a < b : op === '>=' ? a >= b : op === '<=' ? a <= b : a === b)

const text = (o) => [o.name, o.kind, o.namespace, o.summary, o.owner, o.node, ...(o.props || []).map((p) => `${p.key} ${p.value}`)].filter(Boolean).join('\n').toLowerCase()

function matchTerm(o, t, model, now) {
  switch (t.field) {
    case 'any': return text(o).includes(t.value)
    case 'namespace': return t.value.some((v) => glob(v, (o.namespace || '').toLowerCase()))
    case 'kind': return t.value.some((v) => glob(v, o.kind.toLowerCase()) || `${o.kind.toLowerCase()}s` === v)
    case 'tone': return t.value.includes(toneKey(o))
    case 'name': return t.value.some((v) => (v.includes('*') ? glob(v, o.name.toLowerCase()) : o.name.toLowerCase().includes(v)))
    // The end of a name counts too: the page calls k3d-lab-agent-0 agent-0.
    case 'node': { const n = (o.kind === 'Node' ? o.name : o.node || '').toLowerCase(); return t.value.some((v) => glob(v, n) || n.endsWith(`-${v}`)) }
    // The owner itself is part of what it owns: owner:cluster1 is the cluster with all of it.
    case 'owner': return t.value.some((v) => [o.key, ...ownersOf(model, o.key)].some((k) => glob(v, (model.byKey.get(k)?.name || '').toLowerCase()))
      || glob(v, (o.owner || '').split('/').pop().toLowerCase()))
    case 'label': { const v = o.labels?.[t.value.key]; return v !== undefined && (t.value.value === null || glob(t.value.value, v)) }
    case 'restarts': return o.kind === 'Pod' && compare(t.op === ':' ? '=' : t.op, o.restarts || 0, t.value)
    case 'age': { const at = Date.parse(o.createdAt || ''); return !Number.isNaN(at) && compare(t.op, now - at, t.value) }
    case 'changed': { const at = model.changedAt?.get(o.key) || Date.parse(o.createdAt || ''); return !!at && compare(t.op, now - at, t.value) }
    default: return true
  }
}

// matcher is the query as a test of one object. skip leaves out the terms of one field: the tone
// chips count what each would show, so they count without the tone term.
export function matcher(query, model, now, skip = '') {
  const terms = query.terms.filter((t) => t.field !== skip)
  if (!terms.length) return () => true
  return (o) => terms.every((t) => matchTerm(o, t, model, now) !== t.not)
}

const quoteValue = (v) => (/\s/.test(v) ? `"${v}"` : v)

// setTerm is the query text with one field's term set, or taken out when values is empty. The
// chips and the pickers write the line, so there is one place that says what is shown.
export function setTerm(q, field, values) {
  const keep = tokens(String(q || '')).list.map((t) => t.raw).filter((raw) => {
    const m = /^([a-z]+)[:=]/i.exec(raw)
    return !m || (FIELD_ALIAS[m[1].toLowerCase()] || m[1].toLowerCase()) !== field
  })
  const list = (Array.isArray(values) ? values : [values]).filter(Boolean)
  if (list.length) keep.push(`${field}:${list.map(quoteValue).join(',')}`)
  return keep.join(' ')
}

// termOf is what the line says about a field now ([] when it says nothing).
export function termOf(query, field) {
  return query.terms.filter((t) => t.field === field && !t.not).flatMap((t) => (Array.isArray(t.value) ? t.value : [t.value]))
}

// toggleTone is what a tone chip does.
export function toggleTone(q, tone) {
  const on = termOf(parseQuery(q), 'tone')
  return setTerm(q, 'tone', on.includes(tone) ? on.filter((t) => t !== tone) : [...on, tone])
}

// toggleKind is what a kind chip does.
export function toggleKind(q, kind) {
  const on = termOf(parseQuery(q), 'kind')
  const k = kind.toLowerCase()
  return setTerm(q, 'kind', on.includes(k) ? on.filter((x) => x !== k) : [...on, k])
}

// ---------------------------------------------------------------- the Table view

export const TABLE_COLUMNS = [
  ['tone', 'State'], ['kind', 'Kind'], ['name', 'Name'], ['namespace', 'Namespace'], ['summary', 'Says'], ['node', 'Node'], ['owner', 'Owner'],
  ['restarts', 'Restarts'], ['age', 'Age'], ['changed', 'Last change'],
]

export function tableRows(objects, model, now) {
  return objects.map((o) => {
    const owner = ownersOf(model, o.key).map((k) => model.byKey.get(k))[0]
    const born = Date.parse(o.createdAt || '')
    return { key: o.key, obj: o, tone: toneKey(o), kind: o.kind, name: o.name, namespace: o.namespace || '', summary: o.gone ? 'deleted' : o.summary || '',
      node: o.node || '', owner: owner?.name || (o.owner || '').split('/').pop() || '', ownerUid: owner?.key || '', restarts: o.kind === 'Pod' ? o.restarts || 0 : null,
      age: Number.isNaN(born) ? null : Math.max(0, now - born), changed: model.changedAt.get(o.key) || null }
  })
}

// sortRows sorts by a column; empty values stay last either way, and equal ones keep their order.
export function sortRows(rows, by, desc = false) {
  if (!by) return rows
  const empty = (v) => v === null || v === ''
  const val = (r) => (by === 'tone' ? toneRank(r.tone) : r[by])
  return rows.map((r, i) => [r, i]).sort(([a, i], [b, j]) => {
    const x = val(a), y = val(b)
    if (empty(x) || empty(y)) return empty(x) - empty(y) || i - j
    const c = typeof x === 'number' ? x - y : String(x).localeCompare(String(y), undefined, { numeric: true })
    return (desc ? -c : c) || i - j
  }).map(([r]) => r)
}

const cell = (v) => {
  let s = v === null || v === undefined ? '' : String(v)
  if (/^[=+\-@\t\r]/.test(s)) s = `'${s}` // a spreadsheet would run it
  return /[",\n\r]/.test(s) ? `"${s.replaceAll('"', '""')}"` : s
}

export function toCSV(rows) {
  const iso = (ms) => (ms ? new Date(ms).toISOString() : '')
  const head = ['kind', 'name', 'namespace', 'tone', 'says', 'node', 'owner', 'restarts', 'created', 'last change']
  return [head, ...rows.map((r) => [r.kind, r.name, r.namespace, r.tone, r.summary, r.node, r.owner, r.restarts, r.obj.createdAt || '', iso(r.changed)])]
    .map((l) => l.map(cell).join(',')).join('\r\n') + '\r\n'
}

// ---------------------------------------------------------------- time in words

// agoText is a length of time: "8 s", "4 min", "3 h", "2 d".
export function agoText(ms) {
  const s = Math.max(0, Math.round(ms / 1000))
  if (s < 60) return `${s} s`
  if (s < 3600) return `${Math.floor(s / 60)} min`
  if (s < 2 * 86400) return `${Math.floor(s / 3600)} h`
  return `${Math.floor(s / 86400)} d`
}

// ---------------------------------------------------------------- the address

export const VIEWS = ['owners', 'kinds', 'nodes', 'table', 'logs', 'changes']
export const TABS = ['why', 'state', 'logs', 'yaml', 'history', 'related']
const enc = (v) => encodeURIComponent(v).replaceAll('%3A', ':').replaceAll('%2F', '/')

// encodeLink writes the page's address: the cluster, the view, the query, the object and its
// tab, and the moment. What is at its default is left out.
export function encodeLink({ src, view, q, o, tab, at, solo } = {}) {
  const parts = []
  if (src) parts.push(`c=${enc(src)}`)
  if (view && VIEWS.includes(view)) parts.push(`view=${view}`)
  if (q) parts.push(`q=${enc(q)}`)
  if (o) parts.push(`o=${enc(o)}`)
  if (o && tab) parts.push(`tab=${tab}`)
  if (at) parts.push(`at=${Math.round(at)}`)
  if (solo) parts.push('solo=1')
  return `#diagnose/k8s${parts.length ? `?${parts.join('&')}` : ''}`
}

// decodeLink reads it back, dropping what is not an address of this page. null for an address
// of another page, or of this one with nothing said.
export function decodeLink(hash) {
  const [path, query] = String(hash || '').replace(/^#/, '').split(/\?(.*)/s)
  if (path !== 'diagnose/k8s' && path !== 'k8s-states') return null
  const p = {}
  for (const part of (query || '').split('&')) {
    const i = part.indexOf('=')
    if (i < 1) continue
    try { p[part.slice(0, i)] = decodeURIComponent(part.slice(i + 1).replaceAll('+', ' ')) } catch { /* not ours */ }
  }
  const out = {}
  if (p.c && parseSourceId(p.c)) out.src = p.c
  if (VIEWS.includes(p.view)) out.view = p.view
  if (p.q) out.q = p.q
  if (p.o) out.o = p.o
  if (p.o && TABS.includes(p.tab)) out.tab = p.tab
  if (/^\d{12,14}$/.test(p.at || '')) out.at = Number(p.at)
  if (p.solo === '1') out.solo = true
  if (p.cmp && parseSourceId(p.cmp)) out.cmp = p.cmp // another source, to compare this one with
  return Object.keys(out).length ? out : null
}

// firstTab is the tab an object opens on: why it is not healthy, else what it says.
export const firstTab = (o) => (o && alarmed(o) && !o.gone ? 'why' : 'state')

// resolveObject finds an object by its uid or by its address, kind/namespace/name (nothing
// between the slashes for one without a namespace). '' when it is not on the board.
export function resolveObject(model, ref) {
  if (!ref || model.byKey.has(ref)) return ref || ''
  const parts = String(ref).toLowerCase().split('/')
  if (parts.length < 2) return ''
  const [kind, name] = [KIND_ALIAS[parts[0]] || parts[0], parts.at(-1)]
  const ns = parts.length > 2 ? parts[1] : null
  const all = model.objects.filter((o) => o.kind.toLowerCase() === kind && o.name.toLowerCase() === name && (ns === null || (o.namespace || '') === ns))
  return (all.find((o) => !o.gone) || all[0])?.key || ''
}

// nearestCard is where an arrow key leads: of the cards in that direction, the closest, one
// straight ahead before one to the side. rects: [{ key, x, y, w, h }].
export function nearestCard(rects, from, dir) {
  const at = rects.find((r) => r.key === from)
  if (!at) return rects[0]?.key || ''
  const flat = dir === '←' || dir === '→'
  const sign = dir === '→' || dir === '↓' ? 1 : -1
  let best = null
  for (const r of rects) {
    if (r === at) continue
    const [a0, a1, b0, b1] = flat ? [at.x, at.w, r.x, r.w] : [at.y, at.h, r.y, r.h]
    const ahead = sign > 0 ? b0 - (a0 + a1) : a0 - (b0 + b1)
    if (ahead < -Math.min(a1, b1) / 2) continue
    const [c0, c1, d0, d1] = flat ? [at.y, at.h, r.y, r.h] : [at.x, at.w, r.x, r.w]
    const aside = Math.max(0, c0 - (d0 + d1), d0 - (c0 + c1))
    const off = Math.abs(d0 + d1 / 2 - (c0 + c1 / 2))
    const score = Math.max(0, ahead) + aside * 4 + off * 0.2
    if (!best || score < best.score) best = { key: r.key, score }
  }
  return best?.key || from
}
