// Stack Designer API wrapper. Same conventions as lib/api.js: same-origin JSON,
// cookies ride along, throws Error with .status on non-2xx.

import { TTL_PRESETS, ttlLabel } from './ttl.js'
import { markStackDeleting, markStackGone, clearStackGone, noteStackError, isStackGoneError } from './stackGone.js'

async function request(method, path, body) {
  const opts = {
    method,
    headers: { 'Content-Type': 'application/json' },
    credentials: 'same-origin',
  }
  if (body !== undefined) opts.body = JSON.stringify(body)

  const res = await fetch(path, opts)
  let data = null
  const text = await res.text()
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = null
    }
  }
  if (!res.ok) {
    const msg = (data && data.error) || `Request failed (${res.status})`
    const err = new Error(msg)
    err.status = res.status
    // The rest of the body, for an endpoint that explains its failure (a switchover's steps).
    err.data = data
    throw err
  }
  return data
}

// uploadForm posts a multipart body with progress and cancellation. XHR rather
// than fetch: fetch reports nothing about the *request* body's progress, and a
// gigabyte-scale copy with no progress bar is indistinguishable from a hang.
//
// Two callbacks, because the wire has two phases the user experiences
// differently. onProgress covers the upload itself, which is cancellable and
// has a percentage. onSent fires when the last byte is away and the server
// starts extracting the tar into the container — from here there is no
// percentage to report and no safe way to cancel (see UploadDialog).
//
// Same error contract as request(): rejects with an Error carrying .status, and
// .aborted set when the caller cancelled.
function uploadForm(path, form, { onProgress, onSent, signal } = {}) {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      const e = new Error('Cancelled'); e.aborted = true; return reject(e)
    }
    const xhr = new XMLHttpRequest()
    xhr.open('POST', path)
    xhr.withCredentials = true

    xhr.upload.onprogress = (ev) => {
      // ev.total is the whole multipart body, which is a little larger than the
      // files themselves (part headers and boundaries) — that is the honest
      // denominator for "how much is left to send".
      if (onProgress && ev.lengthComputable) onProgress(ev.loaded, ev.total)
    }
    xhr.upload.onload = () => { if (onSent) onSent() }

    const fail = (msg, status) => {
      const e = new Error(msg)
      if (status) e.status = status
      reject(e)
    }
    xhr.onload = () => {
      let data = null
      try { data = JSON.parse(xhr.responseText) } catch { /* non-JSON body */ }
      if (xhr.status >= 200 && xhr.status < 300) return resolve(data)
      fail((data && data.error) || `Request failed (${xhr.status})`, xhr.status)
    }
    xhr.onerror = () => fail('The connection to the server was lost.')
    xhr.ontimeout = () => fail('The upload timed out.')
    xhr.onabort = () => {
      const e = new Error('Cancelled'); e.aborted = true; reject(e)
    }
    signal?.addEventListener('abort', () => xhr.abort(), { once: true })
    xhr.send(form)
  })
}


// The quick lifetime choices; parseTTL in ttl.js reads any other one.
export const TTL_OPTIONS = TTL_PRESETS.map((id) => ({ id, label: ttlLabel(id) }))

// catalogURL is a catalogue route with its query: the parameters given, empty ones left out.
// arch (amd64, arm64) asks for one architecture's catalogue (app/versions.go, catalogArch);
// without it the server answers for its default, which is what a node on Automatic runs as.
function catalogURL(path, params) {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v) q.set(k, v)
  const s = q.toString()
  return s ? `${path}?${s}` : path
}

export const stackApi = {
  list: () => request('GET', '/api/stacks'),
  // listDetail adds each stack's owner, node counts and node types (the Database Stacks table).
  listDetail: () => request('GET', '/api/stacks?detail=1'),
  // overview is what the Stacks home page shows beside the list: each stack's last hour of load
  // and open alerts, and this machine's CPU, memory and disk (app/stacksoverview.go).
  overview: () => request('GET', '/api/stacks/overview'),
  // applyFile applies a stack file (YAML or JSON); dryRun answers with the plan and changes nothing.
  applyFile: (file, dryRun = false) => request('POST', '/api/stacks/apply', { file, dryRun }),
  // templateId seeds the new stack from a deployment template; the server reads
  // that template's design itself rather than taking a copy from here.
  // defaultName stands in for an empty name; the server numbers it to the first free one.
  create: (name, ttl, design, templateId, defaultName) => request('POST', '/api/stacks', { name, ttl, design, templateId, defaultName }),
  // A 404 or 410 here means the stack was deleted elsewhere; everything showing it is told (lib/stackGone.js).
  get: (id) => request('GET', `/api/stacks/${id}`).catch((e) => { noteStackError(id, e); throw e }),
  // live is the canvas's Live view: per running node, container figures plus the
  // replication role and data size its engine reports (app/livestate.go).
  live: (id) => request('GET', `/api/stacks/${id}/live`),
  // What the server's watcher recorded (app/livewatch.go): samples, the timeline and open alerts.
  history: (id, minutes = 60) => request('GET', `/api/stacks/${id}/history?minutes=${minutes}`),
  alerts: (id) => request('GET', `/api/stacks/${id}/alerts`),
  // Every account of the stack (app/stackpasswords.go). A Kubernetes cluster is only named in the
  // first answer; its accounts are read from the cluster itself, one request each.
  passwords: (id) => request('GET', `/api/stacks/${id}/passwords`),
  clusterPasswords: (id, frameId) => request('GET', `/api/stacks/${id}/passwords/clusters/${encodeURIComponent(frameId)}`),
  setAlertRules: (id, rules) => request('PUT', `/api/stacks/${id}/alert-rules`, rules),
  alertSummary: () => request('GET', '/api/alerts/summary'),
  // from 'now' counts the lifetime from this moment (which is how it is shortened); without it
  // the lifetime is added to what is left.
  extend: (id, by, from) => request('POST', `/api/stacks/${id}/extend`, from ? { by, from } : { by }),
  update: (id, name, design) => request('PUT', `/api/stacks/${id}`, { name, design }),
  // The stack stops being openable the moment its delete is sent, not at the next poll.
  remove: async (id) => {
    markStackDeleting(id)
    try {
      const r = await request('DELETE', `/api/stacks/${id}`)
      markStackGone(id)
      return r
    } catch (e) {
      if (isStackGoneError(e)) markStackGone(id)
      else clearStackGone(id)
      throw e
    }
  },
  setLabels: (id, labels) => request('PUT', `/api/stacks/${id}/labels`, { labels }),
  validate: (id) => request('POST', `/api/stacks/${id}/validate`),
  deploy: (id) => request('POST', `/api/stacks/${id}/deploy`),
  backupStatus: (id, fid) => request('GET', `/api/stacks/${id}/frames/${fid}/backup-status`),
  deployPreview: (id) => request('GET', `/api/stacks/${id}/deploy/preview`),
  destroy: (id) => request('POST', `/api/stacks/${id}/destroy`),
  getNode: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}`),
  nodeAction: (id, nid, action) => request('POST', `/api/stacks/${id}/nodes/${nid}/${action}`),
  // Switching a replicated cluster's primary (app/switchover.go).
  switchoverInfo: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/switchover`),
  promote: (id, nid) => request('POST', `/api/stacks/${id}/nodes/${nid}/promote`),
  // Rebuilding a replica from its primary (app/rebuild.go): the plan and the running job, and start.
  rebuildInfo: (id, nid, jobOnly) => request('GET', `/api/stacks/${id}/nodes/${nid}/rebuild${jobOnly ? '?job=1' : ''}`),
  rollingInfo: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/rolling-restart`),
  rollingRestart: (id, nid, switchover) => request('POST', `/api/stacks/${id}/nodes/${nid}/rolling-restart`, { switchover }),
  errorLog: (id, nid, lines = 100) => request('GET', `/api/stacks/${id}/nodes/${nid}/errorlog?lines=${lines}`),
  dbUsers: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/db-users`),
  dbUsersChange: (id, nid, body) => request('POST', `/api/stacks/${id}/nodes/${nid}/db-users`, body),
  drillInfo: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/drill`),
  drillStart: (id, nid, kind) => request('POST', `/api/stacks/${id}/nodes/${nid}/drill`, { kind }),
  drillEnd: (id) => request('DELETE', `/api/stacks/${id}/drill`),
  // What is running inside a node (app/activity.go).
  activity: (id, nid, withParts = '') => request('GET', `/api/stacks/${id}/nodes/${nid}/activity${withParts ? `?with=${withParts}` : ''}`),
  activityKill: (id, nid, session, mode) => request('POST', `/api/stacks/${id}/nodes/${nid}/activity/kill`, { session, mode }),
  activityExplain: (id, nid, session, statement, db) => request('POST', `/api/stacks/${id}/nodes/${nid}/activity/explain`, { session, statement, db }),
  activityDeep: (id, nid, minutes) => request('POST', `/api/stacks/${id}/nodes/${nid}/activity/deep`, { minutes }),
  deadlocks: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/deadlocks`),
  configDrift: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/config-drift`),
  rebuild: (id, nid) => request('POST', `/api/stacks/${id}/nodes/${nid}/rebuild`),
  // The `ssh -L` line that tunnels this node's published ports to the operator's
  // machine. Only meaningful when system.sshForwarding.enabled (app/sshforward.go).
  nodeSSHForward: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/sshforward`),
  // A Linux Client's ~/.kube/config: every K3D cluster in the stack merged into it, one context
  // each, and which one is current (app/linuxclient_kubeconfig.go).
  lcKubeconfig: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/kubeconfig`),
  lcKubeconfigCopy: (id, nid, context = '') => request('POST', `/api/stacks/${id}/nodes/${nid}/kubeconfig`, { context }),
  lcKubeContext: (id, nid, context) => request('PUT', `/api/stacks/${id}/nodes/${nid}/kubeconfig/context`, { context }),
  // Percona ClusterSync for MongoDB on a Linux Client (app/lcclustersync.go).
  pcsm: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/pcsm`),
  pcsmStart: (id, nid, body) => request('POST', `/api/stacks/${id}/nodes/${nid}/pcsm/start`, body),
  // action: pause | resume | resume-failed | finalize
  pcsmAction: (id, nid, action) => request('POST', `/api/stacks/${id}/nodes/${nid}/pcsm/${action}`),
  pcsmStop: (id, nid) => request('POST', `/api/stacks/${id}/nodes/${nid}/pcsm/stop`),
  pcsmCompare: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/pcsm/compare`),
  // Copy host files into a running node. `dest` is one of the directories the server allows (app/nodeupload.go);
  // `files` is [{ path, file }] where path is relative to dest. The relative
  // path travels as the multipart field name — Go strips directories from the
  // filename parameter, which would flatten a dropped folder.
  //
  // opts.onProgress(sent, total) reports bytes on the wire, and opts.onSent()
  // fires when the last one leaves — see uploadForm for why both matter.
  // opts.signal aborts the transfer.
  nodeUpload: (id, nid, dest, files, opts = {}) => {
    const fd = new FormData()
    fd.append('dest', dest)
    for (const { path, file } of files) fd.append(path, file, path.split('/').pop())
    return uploadForm(`/api/stacks/${id}/nodes/${nid}/upload`, fd, opts)
  },
  // Stock Market Sim: check a manually-entered database connection before
  // deploying with it. Returns { ok, message } — message is the sim binary's
  // own one-line verdict, shown to the user verbatim.
  stocksimTest: (id, nid, conn) => request('POST', `/api/stacks/${id}/nodes/${nid}/stocksim/test`, conn),
  perfsimTest: (id, nid, conn) => request('POST', `/api/stacks/${id}/nodes/${nid}/perfsim/test`, conn),
  // Pager Panic: play every task of the bank on the linked cluster, and read how it went.
  pagerpanicSelfTestStart: (id, nid, body) => request('POST', `/api/stacks/${id}/nodes/${nid}/pagerpanic/selftest`, body),
  pagerpanicSelfTest: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/pagerpanic/selftest`),
  // Cluster Cadet: play every lab of the content packs on the linked cluster.
  clustercadetSelfTestStart: (id, nid, body) => request('POST', `/api/stacks/${id}/nodes/${nid}/clustercadet/selftest`, body),
  clustercadetSelfTest: (id, nid) => request('GET', `/api/stacks/${id}/nodes/${nid}/clustercadet/selftest`),
  pmmCatalog: () => request('GET', '/api/catalog/pmm'),
  // PMM 2's releases — a fixed list served by app/pmm2.go, since an end-of-life product
  // has no new version for `dbcanvas versions update` to find.
  pmm2Catalog: () => request('GET', '/api/catalog/pmm2'),
  // What a Repository node can carry (OS releases, suggested repositories + versions, operators).
  repositoryCatalog: (arch) => request('GET', catalogURL('/api/catalog/repository', { arch })),
  pxcCatalog: (arch) => request('GET', catalogURL('/api/catalog/pxc', { arch })),
  // source: '' (Percona), 'upstream-admin' or 'upstream-native' (app/proxysqlsource.go).
  proxysqlCatalog: (source, arch) => request('GET', catalogURL('/api/catalog/proxysql', { source, arch })),
  valkeyCatalog: (arch) => request('GET', catalogURL('/api/catalog/valkey', { arch })),
  // source: 'percona' or 'pgdg' (app/haproxysource.go); the OS package has no catalogue.
  haproxyCatalog: (source, arch) => request('GET', catalogURL('/api/catalog/haproxy', { source, arch })),
  psCatalog: (arch) => request('GET', catalogURL('/api/catalog/ps', { arch })),
  orchestratorCatalog: (arch) => request('GET', catalogURL('/api/catalog/orchestrator', { arch })),
  mariadbCatalog: (arch) => request('GET', catalogURL('/api/catalog/mariadb', { arch })),
  mysqlceCatalog: (arch) => request('GET', catalogURL('/api/catalog/mysqlce', { arch })),
  // dist picks the distribution's catalogue: 'community' (MDB) or 'pgdg' (lib/distribution.js).
  psmdbCatalog: (dist, arch) => request('GET', catalogURL('/api/catalog/psmdb', { distribution: dist, arch })),
  ppgCatalog: (dist, arch) => request('GET', catalogURL('/api/catalog/ppg', { distribution: dist, arch })),
  spockCatalog: (arch) => request('GET', catalogURL('/api/catalog/spock', { arch })),
  imagesCatalog: (arch) => request('GET', catalogURL('/api/catalog/images', { arch })),
  pdpsCatalog: () => request('GET', '/api/catalog/pdps'),
  operatorsCatalog: () => request('GET', '/api/catalog/operators'),
  k3sCatalog: () => request('GET', '/api/catalog/k3s'),
  kubernetesCatalog: () => request('GET', '/api/catalog/kubernetes'),
}

// Deployment templates (app/templates.go). Ids are opaque strings: a decimal for a
// saved template, "builtin:<slug>" for one of the defaults that ship with the app.
export const templateApi = {
  list: () => request('GET', '/api/templates'),
  get: (id) => request('GET', `/api/templates/${encodeURIComponent(id)}`),
  create: (name, description, category, design) =>
    request('POST', '/api/templates', { name, description, category, design }),
  update: (id, name, description, category, design) =>
    request('PUT', `/api/templates/${encodeURIComponent(id)}`, { name, description, category, design }),
  remove: (id) => request('DELETE', `/api/templates/${encodeURIComponent(id)}`),
  // The export endpoint sets Content-Disposition, so a plain same-origin link is
  // the whole download — no blob juggling, and the cookie rides along.
  exportUrl: (id) => `/api/templates/${encodeURIComponent(id)}/export`,
  // A template file is small (a design document), so it is read here and posted as
  // JSON rather than as multipart — the server validates it either way.
  importFile: async (file) => {
    let doc
    try {
      doc = JSON.parse(await file.text())
    } catch {
      throw new Error('That file is not valid JSON.')
    }
    return request('POST', '/api/templates/import', doc)
  },
}

// TEMPLATE_BUILTIN_PREFIX marks the templates that ship with the app — they can be
// applied and exported, but never renamed, edited or deleted (app/templates.go).
export const TEMPLATE_BUILTIN_PREFIX = 'builtin:'
export const isBuiltinTemplate = (id) => String(id || '').startsWith(TEMPLATE_BUILTIN_PREFIX)

// Node File Manager (app/nodefs.go). `nid` is the design node id. Everything is
// scoped to one node except transfer(), which names the other end, and the
// stack-level node list the second pane picks from.
export function fsApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}/fs`
  return {
    list: (path) => request('GET', `${base}/list?path=${encodeURIComponent(path)}`),
    identities: () => request('GET', `${base}/identities`),
    mkdir: (path) => request('POST', `${base}/mkdir`, { path }),
    remove: (paths, recursive) => request('POST', `${base}/delete`, { paths, recursive }),
    rename: (path, to) => request('POST', `${base}/rename`, { path, to }),
    chmod: (paths, mode, recursive) => request('POST', `${base}/chmod`, { paths, mode, recursive }),
    chown: (paths, owner, group, recursive) => request('POST', `${base}/chown`, { paths, owner, group, recursive }),
    transfer: (paths, toNodeId, toPath) => request('POST', `${base}/transfer`, { paths, toNodeId, toPath }),
    // Editing a text file in place. read() hands back the mode/uid/gid and the
    // mtime; write() echoes them so a save preserves ownership and can refuse
    // to clobber a file that changed underneath the editor.
    read: (path) => request('GET', `${base}/read?path=${encodeURIComponent(path)}`),
    write: (body) => request('POST', `${base}/write`, body),
    upload: (dest, files, opts) => {
      const fd = new FormData()
      fd.append('dest', dest)
      for (const { path, file } of files) fd.append(path, file, path.split('/').pop())
      return uploadForm(`${base}/upload`, fd, opts || {})
    },
    // A plain href the browser GETs directly, so the session cookie rides along
    // and the file streams to disk without passing through JS.
    downloadURL: (paths) => `${base}/download?` + paths.map((p) => `path=${encodeURIComponent(p)}`).join('&'),
  }
}

// The stack's running nodes, for the file manager's second pane.
export const fsNodes = (id) => request('GET', `/api/stacks/${id}/fs/nodes`)

// PMM node management. `nid` is the design node id.
export function pmmApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}`
  return {
    certInfo: () => request('GET', `${base}/pmm/cert`),
    certGenerate: (value, unit) => request('POST', `${base}/pmm/cert`, { value, unit }),
  }
}

// Repository node management: add content to a running Repository, or re-sync what it carries.
// Both return 202 at once; progress is the node's config.sync, which the stack poll refreshes.
export function repositoryApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}/repository`
  return {
    add: (body) => request('POST', `${base}/add`, body),
    sync: () => request('POST', `${base}/sync`),
  }
}

// OpenBao node management. OpenBao seals itself on every restart, so the manager polls the live
// seal state and can replay the stored unseal keys (the keys themselves never leave the server).
export function openbaoApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}/openbao`
  return {
    status: () => request('GET', `${base}/status`),
    unseal: () => request('POST', `${base}/unseal`),
  }
}

// SeaweedFS node management — read-only browsing of the node's buckets. `path` is a folder inside
// the bucket, `after` the previous page's last entry (the filer pages by name, not by offset).
export function seaweedApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}/seaweed`
  return {
    objects: (bucket, path = '', after = '') =>
      request('GET', `${base}/objects?bucket=${encodeURIComponent(bucket)}` +
        `&path=${encodeURIComponent(path)}&after=${encodeURIComponent(after)}`),
    // A plain href the browser GETs directly, so the session cookie rides along and a
    // multi-gigabyte object streams to disk without passing through JS.
    downloadURL: (bucket, path) =>
      `${base}/download?bucket=${encodeURIComponent(bucket)}&path=${encodeURIComponent(path)}`,
    // Field names are each file's path relative to the folder, the convention the node
    // file manager's upload already uses — so a dropped folder keeps its shape as keys.
    upload: (bucket, path, files, opts) => {
      const fd = new FormData()
      fd.append('bucket', bucket)
      fd.append('path', path)
      for (const { path: rel, file } of files) fd.append(rel, file, rel.split('/').pop())
      return uploadForm(`${base}/upload`, fd, opts || {})
    },
    transfer: (bucket, paths, toNodeId, toBucket, toPath) =>
      request('POST', `${base}/transfer`, { bucket, paths, toNodeId, toBucket, toPath }),
    // `recursive` is the caller saying it knows a folder takes everything under it with it;
    // without it the server refuses a folder rather than emptying a backup repository.
    remove: (bucket, paths, recursive) => request('POST', `${base}/delete`, { bucket, paths, recursive }),
  }
}

// The stack's running SeaweedFS nodes and their buckets, for the bucket file manager's panes.
export const seaweedNodes = (id) => request('GET', `/api/stacks/${id}/seaweed/nodes`)

// All-in-One node management. Every action execs the container's own `aioctl`
// (see app/aio_mgmt.go), so these buttons and the CLI an operator runs in the
// node's terminal are the same implementation. `sel` is an instance name, a
// group (cluster) name, or "all" — the selectors aioctl itself accepts.
export function aioApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}/aio`
  return {
    instances: () => request('GET', `${base}/instances`),
    start: (sel) => request('POST', `${base}/instances/${encodeURIComponent(sel)}/start`),
    stop: (sel) => request('POST', `${base}/instances/${encodeURIComponent(sel)}/stop`),
    restart: (sel) => request('POST', `${base}/instances/${encodeURIComponent(sel)}/restart`),
    logs: (inst) => request('GET', `${base}/instances/${encodeURIComponent(inst)}/logs`),
  }
}

// A MySQL-family node's server certificate (PXC, Percona Server, MySQL, MariaDB,
// InnoDB Cluster): re-issued in place with the lifetime given; mysqld keeps running.
export function mysqlCertApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}`
  return {
    certInfo: () => request('GET', `${base}/mysql/cert`),
    certGenerate: (value, unit) => request('POST', `${base}/mysql/cert`, { value, unit }),
  }
}

// PXC / MySQL replication cluster (frame) management. `fid` is the design frame id.
export function frameApi(id, fid) {
  const base = `/api/stacks/${id}/frames/${fid}`
  return {
    // pmmNodeId "" turns monitoring off; a node id registers the cluster with that PMM server.
    setMonitoring: (pmmNodeId) => request('POST', `${base}/pmm`, { pmmNodeId }),
    // orchestratorNodeId "" clears the link; a node id seeds/refreshes topology discovery
    // against that Orchestrator node. Works for both "pxc" and "mysql" frames.
    setOrchestrator: (orchestratorNodeId) => request('POST', `${base}/orchestrator`, { orchestratorNodeId }),
  }
}

// Percona XtraBackup → SeaweedFS (app/mysqlbackup.go) for a standalone Percona Server node
// (scope 'nodes', tid = node id) or a Percona Server replication / PXC cluster (scope 'frames',
// tid = frame id).
export function xbApi(id, scope, tid) {
  const base = `/api/stacks/${id}/${scope}/${tid}/xb`
  return {
    // { type: 'full' | 'incremental' }
    backup: (type = 'full') => request('POST', `${base}/backup`, { type }),
    // The catalog, whether binary logs are shipped, and the point-in-time window.
    backups: () => request('GET', `${base}/backups`),
    // { mode: 'backup', name } | { mode: 'latest' } | { mode: 'time', time: RFC 3339 }
    restore: (body) => request('POST', `${base}/restore`, body),
    // Deletes the backup and every incremental built on it.
    remove: (name) => request('POST', `${base}/delete`, { name }),
  }
}

// Standalone PostgreSQL node management. `nid` is the design node id.
export function pgApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}`
  return {
    // Run an on-demand pgBackRest full backup.
    backup: () => request('POST', `${base}/pg/backup`),
    // The pgBackRest backup sets, and the earliest point a restore can reach.
    backups: () => request('GET', `${base}/pg/backups`),
    // Restore: { mode: 'latest' } | { mode: 'time', time: RFC 3339 } | { mode: 'backup', set: label }.
    restore: (body) => request('POST', `${base}/pg/restore`, body),
    // Re-issue the node's Intranet-CA server cert (overwrites in place, no restart).
    // Works for standalone PostgreSQL, Patroni, repmgr and Spock members.
    certInfo: () => request('GET', `${base}/pg/cert`),
    // Rotate the pg_tde principal key (app/pgtderotate.go).
    tdeRotate: () => request('POST', `${base}/pg/tde/rotate`),
    // pgbench against the node's pgbench data: { clients, seconds, readOnly }.
    pgbench: (body) => request('POST', `${base}/pg/pgbench`, body),
    certGenerate: (value, unit) => request('POST', `${base}/pg/cert`, { value, unit }),
  }
}

// PS MongoDB cluster/replica-set (frame) management. `fid` is the design frame id.
export function mongoApi(id, fid) {
  const base = `/api/stacks/${id}/frames/${fid}`
  return {
    // Run an on-demand Percona Backup for MongoDB (PBM) backup.
    pbmBackup: () => request('POST', `${base}/pbm/backup`),
  }
}

// K3D cluster (frame) management. `fid` is the design frame id. A copyable admin kubeconfig, plus
// Kubernetes RBAC users (a client-cert `User` bound to a built-in ClusterRole) for RBAC testing.
// The Kubernetes States board has three sources, and after the sample is fetched it does not
// care which: a live cluster (k3dApi(...).states), a pt-k8s-debug-collector capture kept by
// Diagnostics, or an archive uploaded from a host. The last two return the same shape from
// app/k3dstatesdump.go, so the page swaps the loader and nothing else changes.
//
// Captures are listed by the Operator Summary endpoint rather than a second one of our own:
// it is the same list — every kept cluster-dump the caller owns — and two endpoints answering
// that question would be two places to keep the ownership rule right.
export const k8sStateDumps = () =>
  request('GET', '/api/opsummary/dumps').then((r) => r?.dumps || [])
export const k8sStateFromDump = (did) => request('POST', `/api/k8sstates/dumps/${did}`)
export const k8sStateUpload = (file, opts) => {
  const form = new FormData()
  form.append('file', file)
  return uploadForm('/api/k8sstates/upload', form, opts)
}

// k8sArchiveApi has the same two methods the pane bodies call on a live cluster, pointed at
// an archive instead. `container` carries the FILE for an archive — a capture keeps one log
// per pod plus whatever it pulled off disk, so the picker's choices are files, and the reply
// lists them in `files`.
export function k8sArchiveApi(src) {
  const q = src?.upload ? `upload=${encodeURIComponent(src.upload)}` : `dump=${encodeURIComponent(src?.dump ?? '')}`
  return {
    // `archive` is how a pane knows which dialect it is speaking before it has asked anything.
    // A log pane opens on a live pod's worst CONTAINER, which is a name no capture has — so
    // without this it opened an archive by asking for "pxc", was told there is no such file,
    // and never got the list that would have shown it logs.txt, summary.txt and the rest.
    archive: true,
    stateLogs: ({ namespace, name, container }) => request('GET',
      `/api/k8sstates/archive/logs?${q}&namespace=${encodeURIComponent(namespace || '')}`
      + `&name=${encodeURIComponent(name)}${container ? `&file=${encodeURIComponent(container)}` : ''}`),
    stateManifest: ({ kind, namespace, name }) => request('GET',
      `/api/k8sstates/archive/manifest?${q}&kind=${encodeURIComponent(kind)}`
      + `&namespace=${encodeURIComponent(namespace || '')}&name=${encodeURIComponent(name)}`),
  }
}

// k8sArchiveFiles: the capture's own file tree, and any one file out of it. The board draws
// every object in the archive, so this is what makes the *rest* of it reachable too — the
// per-pod logs, pt-mysql-summary's output, the decoded TLS certificates, and errors.txt,
// which is the collector saying what it could not collect.
export function k8sArchiveFiles(src) {
  const q = src?.upload ? `upload=${encodeURIComponent(src.upload)}` : `dump=${encodeURIComponent(src?.dump ?? '')}`
  return {
    list: () => request('GET', `/api/k8sstates/archive/files?${q}`),
    read: (path) => request('GET', `/api/k8sstates/archive/files?${q}&path=${encodeURIComponent(path)}`),
  }
}

// k3dStateTargets: every running Kubernetes cluster the caller can watch, across their
// stacks. Unlike the debugger's target list there is no gate — watching a cluster is a read
// of its own API server, so anything that is up can be watched.
export const k3dStateTargets = () =>
  request('GET', '/api/k3d/states/targets').then((r) => r?.targets || [])

export function k3dApi(id, fid) {
  const base = `/api/stacks/${id}/frames/${fid}/k3d`
  return {
    kubeconfig: () => request('GET', `${base}/kubeconfig`),
    // The PSMDB operator's ClusterSync (app/k3dclustersync.go); action: pause | resume | finalize.
    clusterSync: () => request('GET', `${base}/clustersync`),
    clusterSyncMode: (action) => request('POST', `${base}/clustersync/${action}`),
    clusterSyncStart: (source) => request('POST', `${base}/clustersync/start`, { source }),
    clusterSyncStop: () => request('POST', `${base}/clustersync/stop`),
    users: () => request('GET', `${base}/users`),
    userCreate: (body) => request('POST', `${base}/users`, body),
    userDelete: (username) => request('POST', `${base}/users/delete`, { username }),
    userKubeconfig: (username) => request('GET', `${base}/users/${encodeURIComponent(username)}/kubeconfig`),
    // pt-k8s-debug-collector. Keyed to the frame because the capture is of the
    // whole cluster, not of the k3s node it happens to be taken through.
    collectStatus: () => request('GET', `${base}/collect`),
    collectStart: () => request('POST', `${base}/collect`),
    collectDumps: () => request('GET', `${base}/collect/dumps`),
    opSummary: () => request('POST', `${base}/opsummary`),
    // Cross-cluster replication between two PXC-operator clusters (see app/k3drepl.go).
    // `replication` is read-only and safe to poll; `reseed` restores the replica again from a
    // fresh backup of its source and replaces its data, so it is a deliberate action.
    replication: () => request('GET', `${base}/replication`),
    // The cluster's TLS Secrets, parsed and checked live (app/k3dcerts.go).
    certs: () => request('GET', `${base}/certs`),
    reseed: () => request('POST', `${base}/replication/reseed`),
    // Kubernetes States (app/k3dstates.go): one sample of every object in the cluster —
    // its tone, its summary, its toned properties and the warnings against it. Safe to
    // poll; it is three `kubectl get`s and writes nothing. What the canvas does with a
    // series of samples — highlight changes, keep tombstones — is lib/k8sStates.js.
    states: () => request('GET', `${base}/states`),
    // One container's log, and one object's YAML — the two panes the states canvas can pin
    // beside a card. Both read-only; `previous` is the log of the run that died, which is
    // the only log a CrashLoopBackOff has anything in.
    stateLogs: ({ namespace, name, container, tail, previous }) => request('GET',
      `${base}/states/logs?namespace=${encodeURIComponent(namespace || '')}&name=${encodeURIComponent(name)}`
      + `${container ? `&container=${encodeURIComponent(container)}` : ''}`
      + `${tail ? `&tail=${tail}` : ''}${previous ? '&previous=1' : ''}`),
    stateManifest: ({ kind, namespace, name }) => request('GET',
      `${base}/states/manifest?kind=${encodeURIComponent(kind)}&namespace=${encodeURIComponent(namespace || '')}`
      + `&name=${encodeURIComponent(name)}`),
    // The custom resource editor (app/k3dcrform.go). `cr` returns the operator's own CRD as a
    // form model plus the live spec; `crPatch` sends a merge patch, always server-side dry-run
    // first — pass dryRun to check a change without applying it.
    cr: () => request('GET', `${base}/cr`),
    crPatch: (patch, dryRun) => request('POST', `${base}/cr`, { patch, dryRun: !!dryRun }),
    // Secrets and ConfigMaps (app/k3dobjects.go). `objects` lists a namespace — key names and
    // sizes, never values; `object` reads one, with its text values decoded and its binary keys
    // reported as size only; `objectPatch` writes keys or removes them, always server-side
    // dry-run first. The same contract the cr.yaml editor has, for the same reason: these are
    // objects an operator reconciles, and a write here restarts pods.
    objects: (kind, namespace) => request('GET',
      `${base}/objects?kind=${encodeURIComponent(kind)}${namespace ? `&namespace=${encodeURIComponent(namespace)}` : ''}`),
    object: (kind, namespace, name) => request('GET',
      `${base}/object?kind=${encodeURIComponent(kind)}&namespace=${encodeURIComponent(namespace)}&name=${encodeURIComponent(name)}`),
    objectPatch: (body) => request('POST', `${base}/object`, body),
    // Logical replicas of a Percona PostgreSQL cluster (app/k3dlogrepl.go). `logicalReplicas` is
    // read-only and safe to poll. The three mutating calls all rewrite spec.logicalReplicas: a
    // replica cannot be edited in place, so the only verbs are add, reseed and remove — and
    // remove always destroys the replica's volume.
    logicalReplicas: () => request('GET', `${base}/logicalreplicas`),
    logicalReplicaAdd: (body) => request('POST', `${base}/logicalreplicas`, body),
    logicalReplicaRemove: (name) => request('POST', `${base}/logicalreplicas/remove`, { name }),
    logicalReplicaReseed: (name) => request('POST', `${base}/logicalreplicas/reseed`, { name }),
    logicalReplicaBootstrapLog: (name) => request('GET',
      `${base}/logicalreplicas/bootstraplog?name=${encodeURIComponent(name)}`),
    // Volumes (app/k3dstorage.go). `storage` is read-only and safe to poll: each PVC, its size,
    // capacity and use, and whether the cluster can grow them. `storageGrow` writes a larger
    // database volume size into the custom resource; the operator resizes. There is no shrink.
    storage: () => request('GET', `${base}/storage`),
    storageGrow: (sizeGiB) => request('POST', `${base}/storage`, { sizeGiB }),
    // Backups and restores (app/k3dbackup.go). `backups` lists both tables and the store they go
    // to; the mutating calls each apply one custom resource and archive the manifest they applied
    // under the operator's deploy/backup, and hand that manifest back so the panel can show what
    // it did. Pass dryRun to get the manifest without applying it.
    backups: () => request('GET', `${base}/backups`),
    backupCreate: (body) => request('POST', `${base}/backups`, body),
    backupDelete: (name, data) => request('POST', `${base}/backups/delete`, { name, data: !!data }),
    restore: (body) => request('POST', `${base}/restores`, body),
    restoreDelete: (name) => request('POST', `${base}/restores/delete`, { name }),
    // The archive itself: every manifest the panel has ever applied, on the node.
    backupManifests: (name) => request('GET',
      `${base}/backups/manifests${name ? `?name=${encodeURIComponent(name)}` : ''}`),
    // The object store, through a toolbox pod running the AWS CLI on the cluster
    // (app/k3dbucket.go). `bucket` lists one prefix; `bucketDelete` removes an object or a whole
    // prefix (dryRun reports what would go); the download URL is a plain href the browser GETs
    // itself, sending the session cookie, so the file lands as a download.
    bucket: (prefix, after) => request('GET',
      `${base}/bucket?prefix=${encodeURIComponent(prefix || '')}${after ? `&after=${encodeURIComponent(after)}` : ''}`),
    bucketDelete: (body) => request('POST', `${base}/bucket/delete`, body),
    bucketDownloadURL: (key) => `${base}/bucket/download?key=${encodeURIComponent(key)}`,
    toolbox: () => request('GET', `${base}/bucket/toolbox`),
    toolboxAction: (action) => request('POST', `${base}/bucket/toolbox`, { action }),
  }
}


// Per-node MongoDB management (`nid` is the design node id). Re-issue the node's
// Intranet-CA cert (overwrites /etc/mongo/certs in place, no mongod restart).
export function mongoNodeApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}`
  return {
    certInfo: () => request('GET', `${base}/mongo/cert`),
    certGenerate: (value, unit) => request('POST', `${base}/mongo/cert`, { value, unit }),
  }
}

// repmgr cluster (frame) management. `fid` is the design frame id.
// Streaming replication cluster (frame) management. `fid` is the design frame id.
export function pgStreamApi(id, fid) {
  const base = `/api/stacks/${id}/frames/${fid}`
  return {
    // A pgBackRest full backup on whichever member is primary now.
    backup: () => request('POST', `${base}/pgstream/backup`),
  }
}

export function repmgrApi(id, fid) {
  const base = `/api/stacks/${id}/frames/${fid}`
  return {
    // Run an on-demand Barman cloud backup on the current primary.
    backup: () => request('POST', `${base}/barman/backup`),
  }
}

// Promote a Percona PostgreSQL operator standby cluster on a K3D frame; the server also deletes
// its standby link from the design (app/k3dpgstandby.go).
export const k3dPGPromote = (id, fid) => request('POST', `/api/stacks/${id}/frames/${fid}/k3d/pg/promote`)

// Patroni cluster (frame) management. `fid` is the design frame id.
export function patroniApi(id, fid) {
  const base = `/api/stacks/${id}/frames/${fid}`
  return {
    // Run an on-demand pgBackRest full backup on the current leader.
    backup: () => request('POST', `${base}/patroni/backup`),
    // The cluster's backup sets (read on the leader), and restoring the whole cluster from
    // one — see app/patronirestore.go for what that does to every member.
    backups: () => request('GET', `${base}/patroni/backups`),
    restore: (body) => request('POST', `${base}/patroni/restore`, body),
    // Rotate the cluster's pg_tde principal key, on the leader.
    tdeRotate: () => request('POST', `${base}/patroni/tde/rotate`),
    pgbench: (body) => request('POST', `${base}/patroni/pgbench`, body),
    // Standby clusters (app/patronistandby.go): the links and live state, and promoting a
    // standby to a primary cluster, which also deletes its link from the design.
    standby: () => request('GET', `${base}/patroni/standby`),
    promote: () => request('POST', `${base}/patroni/promote`),
  }
}

// On-node diagnostic captures (pg_gather for PostgreSQL, pt-stalk for MySQL family).
// `nid` is the design node id. The *DownloadURL helpers return a plain href (the browser
// GETs it directly, sending the session cookie, so the file downloads).
export function diagApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}`
  return {
    pgGatherStatus: () => request('GET', `${base}/pggather`),
    pgGatherStart: (database) => request('POST', `${base}/pggather`, { database }),
    pgGatherDownloadURL: () => `${base}/pggather/download`,
    ptStalkStatus: () => request('GET', `${base}/ptstalk`),
    ptStalkStart: () => request('POST', `${base}/ptstalk`),
    ptStalkDownloadURL: () => `${base}/ptstalk/download`,
  }
}

// Samba AD DC node management. `nid` is the design node id. The *URL helpers return a plain
// href the browser GETs directly (session cookie rides along) to download the file.
export function sambaApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}/samba`
  return {
    users: () => request('GET', `${base}/users`),
    userCreate: (body) => request('POST', `${base}/users`, body),
    userUpdate: (body) => request('POST', `${base}/users/update`, body),
    userPassword: (username, password) => request('POST', `${base}/users/password`, { username, password }),
    userDelete: (username) => request('POST', `${base}/users/delete`, { username }),
    groups: () => request('GET', `${base}/groups`),
    groupCreate: (group) => request('POST', `${base}/groups`, { group }),
    groupMembers: (group, uids) => request('POST', `${base}/groups/members`, { group, uids }),
    groupDelete: (group) => request('POST', `${base}/groups/delete`, { group }),
    krb5URL: () => `${base}/krb5`,
    targets: () => request('GET', `${base}/targets`),
    principals: () => request('GET', `${base}/principals`),
    principalCreate: (service, fqdn) => request('POST', `${base}/principals`, { service, fqdn }),
    keytabURL: (principal) => `${base}/keytab?principal=${encodeURIComponent(principal)}`,
    certGenerate: (value, unit) => request('POST', `${base}/cert`, { value, unit }),
  }
}

// Intranet node management (Phase 3). `nid` is the design node id.
export function intranetApi(id, nid) {
  const base = `/api/stacks/${id}/nodes/${nid}`
  return {
    emailList: () => request('GET', `${base}/email/users`),
    emailAdd: (username, password) => request('POST', `${base}/email/users`, { username, password }),
    emailPassword: (username, password) => request('POST', `${base}/email/users/password`, { username, password }),
    emailDelete: (username) => request('POST', `${base}/email/users/delete`, { username }),

    ldapUsers: () => request('GET', `${base}/ldap/users`),
    ldapUserCreate: (body) => request('POST', `${base}/ldap/users`, body),
    ldapUserUpdate: (body) => request('POST', `${base}/ldap/users/update`, body),
    ldapUserPassword: (uid, password) => request('POST', `${base}/ldap/users/password`, { uid, password }),
    ldapUserDelete: (uid) => request('POST', `${base}/ldap/users/delete`, { uid }),

    ldapGroups: () => request('GET', `${base}/ldap/groups`),
    ldapGroupCreate: (cn) => request('POST', `${base}/ldap/groups`, { cn }),
    ldapGroupMembers: (cn, uids) => request('POST', `${base}/ldap/groups/members`, { cn, uids }),
    ldapGroupDelete: (cn) => request('POST', `${base}/ldap/groups/delete`, { cn }),

    dnsList: () => request('GET', `${base}/dns`),
    dnsAdd: (rec) => request('POST', `${base}/dns/records`, rec),
    dnsUpdate: (rec) => request('POST', `${base}/dns/records/update`, rec),
    dnsDelete: (id) => request('POST', `${base}/dns/records/delete`, { id }),

    certInfo: () => request('GET', `${base}/cert`),
    certGenerate: (value, unit) => request('POST', `${base}/cert`, { value, unit }),

    dbCertList: () => request('GET', `${base}/dbcerts`),
    dbCertGenerate: (username, value, unit) => request('POST', `${base}/dbcerts`, { username, value, unit }),
    dbCertGet: (username) => request('GET', `${base}/dbcerts/${encodeURIComponent(username)}`),
    dbCertDelete: (username) => request('POST', `${base}/dbcerts/delete`, { username }),
  }
}

export const DEPLOY_TONE = {
  pending: 'muted',
  provisioning: 'warning',
  running: 'success',
  stopped: 'muted',
  error: 'danger',
}

// PRODUCT_OS_FAMILIES — the OS families DBCanvas installs database products on.
// `make images` also builds Debian bases (see images/build.sh), but those exist for
// the Linux Client jump box, where nothing is installed at all: no product's install
// path is exercised on Debian. So the forms that pick an OS straight from the generic
// images catalog (HAProxy, All in One) filter the catalog through this list, and
// validateStack in app/intranet.go rejects the same combination server-side.
export const PRODUCT_OS_FAMILIES = ['oraclelinux', 'ubuntu']

// mongoDownloadURL builds the link for a MongoDB node's diagnostic bundle: its
// diagnostic.data and its log, in one .tar.gz. A URL rather than a fetch, for the
// same reason the file manager uses one — a plain navigation hands a multi-gigabyte
// archive to the browser's own download machinery instead of buffering it in JS.
// What goes in it, and the name of the directory it unpacks to, are the server's
// business (app/mongodl.go); nothing here knows where mongod keeps its log.
export const mongoDownloadURL = (stackId, nodeId) =>
  `/api/stacks/${stackId}/nodes/${nodeId}/mongo/diagnostic`

// k8sPods — every pod in the cluster a Kubernetes server node runs, with each pod's
// containers and their state (app/k3dpods.go). This is what the canvas's pod-console
// menu is built from, and it is fetched on every open of that menu rather than cached:
// the operator deletes and recreates pods on its own schedule, so a list a minute old
// offers shells into containers that are gone.
export const k8sPods = (stackId, nodeId) =>
  request('GET', `/api/stacks/${stackId}/nodes/${nodeId}/k8s/pods`)

// imageApi — the images a node needs beyond the operating-system bases, and
// building a missing one (a missing image is why a deploy will not start).
export const imageApi = {
  list: () => request('GET', '/api/images'),
  build: (id) => request('POST', `/api/images/${id}/build`),
}

// A Ceph node's state (app/ceph.go): health, capacity, and every RBD image with the PVC it backs.
export const cephApi = {
  status: (stackId, nodeId) => request('GET', `/api/stacks/${stackId}/nodes/${encodeURIComponent(nodeId)}/ceph`),
}
