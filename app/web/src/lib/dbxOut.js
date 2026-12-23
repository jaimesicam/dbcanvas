// dbxOut.js — what leaves the Explorer for another tool: which node it is about, and notebook cells
// (lib/dbxKeep.js makes most), which an investigation and the Scratchboard take as one page of text.
import { request } from './dbxApi.js'
import { runnerNodeId } from './dbxLoop.js'
import { addToNotebook, connName, newCell, notebookApi } from './dbxNotebook.js'
import { waitCell } from './dbxKeep.js'
import { casesApi } from './casesApi.js'
import { nudgeHandoff, sendHandoff } from './handoff.js'
import { sendToScratchboard } from './scratch/bus.js'

const ses = (id) => `/api/dbexplorer/sessions/${encodeURIComponent(id)}/capture`
export const outApi = {
  node: (cid, q = {}) => request('GET', `/api/dbexplorer/connections/${encodeURIComponent(cid)}/node?${new URLSearchParams(q)}`),
  capturePlan: (id) => request('POST', `${ses(id)}/plan`),
  capture: (id, body) => request('POST', ses(id), body),
  captureEnd: (id, body) => request('POST', `${ses(id)}/end`, body),
  pmm: (body) => request('POST', '/api/dbexplorer/pmm', body),
  takeCore: (body) => request('POST', '/api/gdb/cores/take', body),
}

// ---- where to ----

// nodeOf is the node of the server that answers a tab, or that server names. It throws the reason
// when there is none.
export async function nodeOf(conn, { session = '', server = '' } = {}) {
  const d = await outApi.node(conn.id, { ...(session ? { session } : {}), ...(server ? { server } : {}) })
  if (!d.node) throw new Error(d.why || 'The node is not known.')
  return d.node
}

function go(key, value, hash) {
  sendHandoff(key, JSON.stringify(value))
  location.hash = hash
  nudgeHandoff()
}

// lastRunAt is when the tab's last run ended: the time of its error.
export function lastRunAt(tab, now = Date.now()) {
  const s = (tab?.steps || [])[(tab?.steps || []).length - 1]
  return s ? s.at + (s.ms ?? now - s.at) : now
}

export const openLogAt = (node, atMs) => go('ls.at', { stackId: node.stackId, nodeId: node.nodeId, at: atMs / 1000 }, 'diagnose/logs')
export const openNode = (node) => { location.hash = `stacks/${node.stackId}/${String(node.nodeId).split('#')[0]}` }

// openLoadTool opens the Data Generator or Benchmark on a server and, with ref, on a table. Both
// know a proxy by its own id, but read a table's columns from a node behind it.
export async function openLoadTool(tool, conn, tab, ref) {
  const own = runnerNodeId(conn)
  let node = ''
  if (own.startsWith('proxy:')) node = await nodeOf(conn, { session: tab?.session?.id || '' }).then((n) => n.nodeId).catch(() => '')
  const nodeIds = [...new Set((ref && node ? [node, own] : [own, node, conn.nodeId]).filter(Boolean).map(String))]
  go(`${tool}.open`, { stackId: conn.stackId, nodeIds, label: conn.label, database: (ref && ref.database) || tab?.database || '', schema: (ref && ref.schema) || '', table: (ref && ref.name) || '' },
    tool === 'dg' ? 'data-generator' : 'benchmark')
}

// pmmAddress is Query Analytics on a statement, as an address to open; it throws the reason when
// there is none.
export async function pmmAddress(tab, conn, atMs) {
  const d = await outApi.pmm({ connectionId: conn.id, sessionId: tab.session?.id || '', database: tab.database || '', statement: tab.ranSql || tab.sql || tab.command || '', atMs })
  if (!d.pmm) throw new Error(d.why || 'PMM could not be asked.')
  const p = d.pmm
  return { url: `${p.httpsPort ? 'https' : 'http'}://${location.hostname}:${p.httpsPort || p.httpPort}${p.path}`, note: p.note || '' }
}

// captureReason is why a connection's traffic cannot be captured, '' when it can.
export function captureReason(conn) {
  if (!conn) return 'Pick a connection first.'
  if (conn.policy === 'pmm-internal') return 'PMM\u2019s own databases are reached inside their container: nothing crosses the network.'
  if (conn.engine === 'clickhouse' || conn.transport === 'exec') return 'This database is reached inside its container: nothing crosses the network.'
  if (String(conn.id).split('~')[1] === 'k8s') return 'This database is a pod in Kubernetes. Record it from its pod in Kubernetes States: Packets, record this pod.'
  return ''
}

// takeCore asks, then takes a live core of a node. It resolves to what to say, '' when it was not
// done. A cluster member is confirmed by its name, as on the Core dump page.
export async function takeCore(ask, node) {
  if (node.noCore) return node.noCore
  const body = `The server on ${node.label} is paused while its memory is copied, usually for a few seconds. It then goes on. The core holds what is in memory, data and passwords too.`
  let confirm = ''
  if (node.cluster) {
    confirm = await ask.prompt({ title: `Take a core of ${node.label}?`, body: `${body} It is a cluster member: while it is paused the others may leave it out. Type its name to go ahead.`,
      label: 'Node name', placeholder: node.label, confirmLabel: 'Take the core' })
    if (!confirm) return ''
  } else if (!await ask.confirm({ title: `Take a core of ${node.label}?`, body, confirmLabel: 'Take the core', danger: true })) return ''
  const req = { stackId: node.stackId, nodeId: node.nodeId, kind: 'live', confirm }
  try {
    await outApi.takeCore(req)
  } catch (e) {
    // A server with much memory pauses for longer, and is asked about by name too.
    if (confirm || !/^type the node's name/.test(e.message)) throw e
    confirm = await ask.prompt({ title: `Take a core of ${node.label}?`, body: `It holds much memory, so the pause is longer. ${e.message}.`, label: 'Node name', placeholder: node.label, confirmLabel: 'Take the core' })
    if (!confirm) return ''
    await outApi.takeCore({ ...req, confirm })
  }
  sendHandoff('dbcanvas.gdbTarget', `${node.stackId}/${node.nodeId}`)
  return `The core of ${node.label} was taken. The Core dump page lists it once it is collected.`
}

// ---- evidence ----

const col = (name) => ({ name, semanticType: 'string' })
const table = (names, rows) => ({ columns: names.map(col), rows, rowCount: rows.length })
const result = (conn, sets, extra = {}) => ({ at: new Date().toISOString().replace(/\.\d+Z$/, 'Z'), connection: connName(conn), product: conn?.product || '', version: conn?.version || '', durationMs: 0, sets, warnings: [], ...extra })
const kept = (title, from, conn, sets, extra = {}) => newCell('kept', { title, from, engine: conn?.engine || '', ...extra, result: result(conn, sets) })

// errorCells is an error with what is known about it (WaitPanel's HelpView).
export function errorCells({ err, help, statement, conn, wait }) {
  const points = [help?.title && `**${help.title}**`, ...(help?.points || [])].filter(Boolean)
  const d = help?.deadlock
  return [
    newCell('kept', { title: 'The error', from: 'Error', engine: conn?.engine || '', text: statement, result: result(conn, [], { error: err }) }),
    ...(points.length ? [newCell('note', { text: points.join('\n\n') })] : []),
    ...(help?.figures?.length ? [kept('Figures', 'Error', conn, [table(['', 'Value'], help.figures.map((f) => [f.label, f.value]))])] : []),
    ...(d ? [kept('The deadlock', 'Error', conn, [table(['Transaction', 'Statement', 'Held', 'Wanted', ''], d.txs.map((t) => [t.thread || String(t.n), t.statement || 'not known', t.holds || '', t.waitsFor || '', t.victim ? 'rolled back' : '']))])] : []),
    ...(wait?.last ? [waitCell({ conn, tab: { ranSql: statement }, view: wait.last, sentence: wait.sentence })] : []),
  ]
}

const file = (title) => `${String(title).toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 60) || 'explorer'}.md`

// sendEvidence puts cells in the notebook, on the Scratchboard, or in an investigation ('case' for a
// new one, 'case:<id>' for one of yours). It resolves to what to say, '' when the page changes.
// Passwords are masked and outside addresses replaced by the export, on the server.
export async function sendEvidence(to, { title, cells, back }) {
  if (to === 'notebook') {
    let nb
    for (const c of cells) nb = await addToNotebook(c)
    return `Added to ${nb.title}.`
  }
  const md = await notebookApi.export({ notebook: { title, cells }, format: 'md' })
  if (to === 'board') {
    sendToScratchboard({ type: 'note', title, input: md, back: { hash: 'database-explorer', label: back || 'Back to the Explorer' } })
    return ''
  }
  const own = to.startsWith('case:') ? Number(to.slice(5)) : 0
  const id = own || (await casesApi.create(title)).id
  await casesApi.add(id, { files: [new File([md], file(title), { type: 'text/markdown' })] })
  if (own) return 'Added to the investigation.'
  sendHandoff('case.open', String(id))
  location.hash = 'diagnose/analysis'
  nudgeHandoff()
  return ''
}

