// ResultActions: what to do with a tab's statement and result, at the end of the result toolbar:
// add it to a notebook, or take it to another tool on the same server.
import { Button, inputCls } from '../ui.jsx'
import { useDialog } from '../Dialog.jsx'
import { captureReason, lastRunAt, nodeOf, openLoadTool, openLogAt, pmmAddress, sendEvidence, takeCore } from '../../lib/dbxOut.js'
import { addToNotebook, chartOf, newCell, tabCell } from '../../lib/dbxNotebook.js'
import { costCell, planCell } from '../../lib/dbxKeep.js'
import { amount } from './measure/Cost.jsx'

// targets are the places a tab can go: [id, label], for the engine and what the tab shows.
export function targets(tab, conn, res) {
  const evidence = res ? [['board', 'Scratchboard'], ['case', 'New investigation']] : []
  if (!conn || !conn.nodeId) return evidence
  const mine = ['mysql', 'postgres', 'mongodb'].includes(conn.engine)
  const wire = !captureReason(conn)
  const table = tab.object && ['table', 'collection'].includes(tab.object.ref.kind)
  return [
    ...evidence,
    ...(wire ? [['packets', 'Packets: capture this statement'], ['logs', res && res.error ? 'Log Summary: its log at this error' : 'Log Summary: its log at this time']] : []),
    ...(mine ? [...(wire ? [['pmm', 'PMM Query Analytics: this statement']] : []), ['bench', table ? 'Benchmark: this table' : 'Benchmark: this server']] : []),
    ...(mine && table ? [['fill', 'Data Generator: fill this table']] : []),
    ...(wire && conn.engine !== 'clickhouse' ? [['core', 'Core dump: take one of this server']] : []),
  ]
}

// onCapture({sql}) opens the capture question (CaptureDialog.jsx).
export function ResultActions({ tab, conn, say, onCapture }) {
  const [dialog, ask] = useDialog()
  const res = tab.view === 'explain' ? tab.explain : tab.result
  const list = targets(tab, conn, res)
  const cell = () => (tab.view === 'explain' && conn && res ? planCell({ tab, conn })
    : tab.view === 'cost' && conn && res && res.extra && res.extra.cost ? costCell({ tab, conn, res, amount }) : tabCell(tab, conn, res))
  const doing = (fn) => async () => { try { await fn() } catch (e) { say(e.message) } }

  const add = doing(async () => {
    const c = cell()
    const to = await addToNotebook(c)
    // A chart goes with the result it draws.
    if (tab.view === 'chart' && c.result) await addToNotebook(newCell('chart', { chart: chartOf({ chart: { from: c.id, spec: tab.chart } }, [c]) }))
    say(`Added to ${to.title}.`)
  })
  const go = (id) => doing(async () => {
    if (id === 'board' || id === 'case') {
      const t = await sendEvidence(id, { title: tab.title, cells: [cell()], back: 'Back to the query' })
      return t && say(t)
    }
    const sql = tab.ranSql || tab.sql || tab.command || ''
    if (id === 'packets') return sql.trim() ? onCapture({ sql, running: !!tab.running }) : say('Write a statement first.')
    if (id === 'fill') return openLoadTool('dg', conn, tab, tab.object.ref)
    if (id === 'bench') return openLoadTool('bm', conn, tab, tab.object && tab.object.ref)
    if (id === 'pmm') {
      const w = window.open('', '_blank') // opened now: after the wait a browser would refuse it
      try {
        const p = await pmmAddress(tab, conn, lastRunAt(tab))
        if (w) { w.opener = null; w.location = p.url }
        return say(w ? p.note || 'Query Analytics opened in a new tab.' : 'The browser did not allow a new tab.')
      } catch (e) { if (w) w.close(); throw e }
    }
    const node = await nodeOf(conn, { session: tab.session?.id || '' })
    if (id === 'logs') return openLogAt(node, lastRunAt(tab))
    const t = await takeCore(ask, node)
    return t && say(t)
  })()

  return (
    <span className="flex shrink-0 items-center gap-1 whitespace-nowrap">
      {dialog}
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
