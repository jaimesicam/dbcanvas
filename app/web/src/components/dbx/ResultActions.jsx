// ResultActions: what to do with a tab's statement and result, at the end of the result toolbar:
// add it to a notebook, or take it to another tool on the same server.
import { Button, inputCls } from '../ui.jsx'
import { investigate } from '../../lib/sharedTarget.js'
import { withTarget } from '../../lib/route.js'
import { nudgeHandoff, sendHandoff } from '../../lib/handoff.js'
import { sendToScratchboard } from '../../lib/scratch/bus.js'
import { casesApi } from '../../lib/casesApi.js'
import { request } from '../../lib/dbxApi.js'
import { addToNotebook, chartOf, newCell, notebookApi, tabCell } from '../../lib/dbxNotebook.js'

// qanURL is PMM Query Analytics for a node, on the PMM server of its stack that monitors it.
async function qanURL(conn) {
  const st = await request('GET', `/api/stacks/${conn.stackId}`)
  const design = (typeof st.design === 'string' ? JSON.parse(st.design) : st.design) || {}
  const node = (design.nodes || []).find((n) => n.id === conn.nodeId)
  const frame = node && (design.frames || []).find((f) => f.id === node.frameId)
  const pmm = node && (node.pmmNodeId || (frame && frame.pmmNodeId))
  const dep = pmm && (st.deployments || []).find((d) => d.nodeId === pmm && d.state === 'running')
  const cfg = (dep && dep.config) || {}
  const base = cfg.httpsPort ? `https://${location.hostname}:${cfg.httpsPort}` : cfg.httpPort ? `http://${location.hostname}:${cfg.httpPort}` : ''
  return base ? `${base}/graph/d/pmm-qan/pmm-query-analytics?var-service_name=${encodeURIComponent(node.label)}` : ''
}

// targets are the places a tab can go: [id, label], for the engine and what the tab shows.
export function targets(tab, conn, res) {
  if (!conn || !conn.nodeId) return res ? [['board', 'Scratchboard'], ['case', 'New investigation']] : []
  const mine = ['mysql', 'postgres', 'mongodb'].includes(conn.engine)
  return [
    ...(res ? [['board', 'Scratchboard'], ['case', 'New investigation']] : []),
    ['packets', 'Packets: capture on this server'],
    ['logs', res && res.error ? 'Log Summary: its log around this error' : 'Log Summary: its log'],
    ...(mine ? [['pmm', 'PMM Query Analytics'], ['bench', 'Benchmark']] : []),
    ...(mine && tab.object && ['table', 'collection'].includes(tab.object.ref.kind) ? [['fill', 'Data Generator: fill a table here']] : []),
    ...(conn.engine !== 'clickhouse' ? [['core', 'Core dump: take one of this server']] : []),
  ]
}

const PAGE = { packets: 'diagnose/packets', logs: 'diagnose/logs', bench: 'benchmark', fill: 'data-generator', core: 'diagnose/core-dump' }

export function ResultActions({ tab, conn, say }) {
  const res = tab.view === 'explain' ? tab.explain : tab.result
  const list = targets(tab, conn, res)
  const cell = () => tabCell(tab, conn, res)
  const markdown = () => notebookApi.export({ notebook: { title: tab.title, cells: [cell()] }, format: 'md' })
  const doing = (fn) => async () => { try { await fn() } catch (e) { say(e.message) } }

  const add = doing(async () => {
    const c = cell()
    const to = await addToNotebook(c)
    // A chart goes with the result it draws.
    if (tab.view === 'chart' && c.result) await addToNotebook(newCell('chart', { chart: chartOf({ chart: { from: c.id, spec: tab.chart } }, [c]) }))
    say(`Added to ${to.title}.`)
  })
  const go = (id) => doing(async () => {
    if (id === 'board') return sendToScratchboard({ type: 'note', title: tab.title, input: await markdown(), back: { hash: 'database-explorer', label: 'Back to the query' } })
    if (id === 'case') {
      const text = await markdown()
      const c = await casesApi.create(tab.title)
      await casesApi.add(c.id, { files: [new File([text], 'explorer.md', { type: 'text/markdown' })] })
      sendHandoff('case.open', String(c.id))
      location.hash = 'diagnose/analysis'
      return nudgeHandoff()
    }
    const t = { stackId: conn.stackId, nodeId: conn.nodeId, label: conn.label, engine: conn.engine }
    if (id === 'pmm') {
      const w = window.open('', '_blank') // opened now: after the wait a browser would refuse it
      const url = await qanURL(conn).catch(() => '')
      if (url && w) { w.opener = null; w.location = url } else { if (w) w.close(); say(url ? 'The browser did not allow a new tab.' : 'No running PMM server monitors this node.') }
      return undefined
    }
    if (id === 'core') sendHandoff('dbcanvas.gdbTarget', `${conn.stackId}/${conn.nodeId}`)
    investigate(t)
    location.hash = withTarget(PAGE[id], t)
    return nudgeHandoff()
  })()

  return (
    <span className="flex shrink-0 items-center gap-1 whitespace-nowrap">
      <Button size="sm" variant="ghost" onClick={add} disabled={!res || !conn} why="Run something first.">Add to notebook</Button>
      {list.length > 0 && (
        <select aria-label="Send to" value="" onChange={(e) => go(e.target.value)} className={`${inputCls} w-24 py-0.5 text-xs`} title="Take this to another tool, on the same server">
          <option value="">Send to…</option>
          {list.map(([id, label]) => <option key={id} value={id}>{label}</option>)}
        </select>
      )}
    </span>
  )
}
