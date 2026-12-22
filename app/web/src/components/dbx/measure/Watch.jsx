// Watch: a read run again every few seconds, with what moved and how fast.
import { useEffect, useRef, useState } from 'react'
import { Button, inputCls } from '../../ui.jsx'
import { cellDisplay } from '../../../lib/dbxApi.js'
import { call, fmtRate, measureApi, watchStep, watchTable } from './lib.js'
import { Panel, Problem, Spark } from './parts.jsx'

const EVERY = [1, 2, 5, 10, 30]
const FOR = [1, 5, 10, 30]
const SHOW = 300
const picker = `${inputCls} w-auto py-1 text-xs`

export function WatchTable({ state, onlyMoved }) {
  const rows = onlyMoved ? state.rows.filter((r) => r.moved) : state.rows
  if (!rows.length) return <p className="text-muted">{state.rows.length ? 'Nothing has changed yet.' : 'The statement returned no rows.'}</p>
  return (
    <div className="max-h-[45vh] overflow-auto rounded border bg-surface">
      <table className="w-full">
        <thead className="sticky top-0 bg-surface2 text-left text-muted">
          <tr><th className="w-3" />{state.columns.map((c, i) => <th key={i} className="px-2 py-1 font-medium">{c}</th>)}</tr>
        </thead>
        <tbody>
          {rows.slice(0, SHOW).map((r) => (
            <tr key={r.id} className={`border-t ${r.changed ? 'bg-warning/10' : ''}`}>
              <td className="text-center text-warning" title={r.changed ? 'Changed since the last reading' : ''}>{r.changed ? '•' : ''}</td>
              {r.cells.map((c, i) => (
                <td key={i} className={`whitespace-nowrap px-2 py-0.5 ${c.num !== null ? 'tabular-nums' : 'max-w-[320px] truncate'}`}>
                  {cellDisplay(c.value)}
                  {c.rate !== null && c.rate !== 0 && <span className="ml-2 text-primary">{fmtRate(c.rate)}</span>}
                  {c.hist.length > 2 && c.hist.some((v) => v !== c.hist[0]) && <span className="ml-2"><Spark values={c.hist} /></span>}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
      {rows.length > SHOW && <p className="border-t px-2 py-1 text-muted">The first {SHOW} of {rows.length} rows.</p>}
    </div>
  )
}

export function WatchPanel({ tab, conn, patch, selRef, onClose }) {
  const [every, setEvery] = useState(2)
  const [mins, setMins] = useState(5)
  const [on, setOn] = useState(false)
  const [state, setState] = useState(null)
  const [note, setNote] = useState('')
  const [err, setErr] = useState('')
  const [onlyMoved, setOnlyMoved] = useState(false)
  const now = useRef(null)
  now.current = { tab, conn, patch }

  useEffect(() => {
    if (!on) return undefined
    const sql = selRef?.current ? selRef.current() : ''
    const text = sql || tab.sql
    const until = Date.now() + mins * 60000
    let live = true
    let timer = null
    let cur = null
    const stop = (why) => { if (live) { live = false; setNote(why); setOn(false) } }
    const hidden = () => { if (document.hidden) stop('Stopped: this page was hidden.') }
    document.addEventListener('visibilitychange', hidden)
    const tick = async () => {
      if (!live) return
      if (Date.now() > until) { stop(`Stopped after ${mins} minute${mins === 1 ? '' : 's'}.`); return }
      const at = now.current
      if (at.tab.connectionId !== tab.connectionId) { stop('Stopped: this tab went to another connection.'); return }
      if (!at.tab.running) {
        try {
          const d = await call(measureApi.sample, { ...at, sql: text, quiet: true })
          if (!live) return
          cur = watchStep(cur, watchTable(d.result), d.at)
          setState(cur)
          setNote('')
        } catch (e) {
          if (!live) return
          if (e.code !== 'DBX_BUSY') { setErr(e.message); stop('Stopped by an error.'); return }
          setNote('Waiting: this tab is running something else.')
        }
      } else setNote('Waiting: this tab is running something else.')
      if (live) timer = setTimeout(tick, every * 1000)
    }
    setErr(''); setNote('')
    tick()
    return () => { live = false; clearTimeout(timer); document.removeEventListener('visibilitychange', hidden) }
  }, [on]) // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <Panel title="Watch" note="Runs the statement again and again on this tab's connection. Reads only." onClose={onClose}>
      <div className="flex flex-wrap items-center gap-2">
        <label className="flex items-center gap-1 text-muted">every
          <select value={every} disabled={on} onChange={(e) => setEvery(Number(e.target.value))} className={picker}>{EVERY.map((n) => <option key={n} value={n}>{n} s</option>)}</select>
        </label>
        <label className="flex items-center gap-1 text-muted">for
          <select value={mins} disabled={on} onChange={(e) => setMins(Number(e.target.value))} className={picker}>{FOR.map((n) => <option key={n} value={n}>{n} min</option>)}</select>
        </label>
        {on
          ? <Button size="sm" variant="danger" onClick={() => { setOn(false); setNote('Stopped.') }}>Stop</Button>
          : <Button size="sm" onClick={() => { setState(null); setOn(true) }} disabled={tab.running} why="Something is running in this tab.">Watch</Button>}
        <label className="flex items-center gap-1 text-muted"><input type="checkbox" checked={onlyMoved} onChange={(e) => setOnlyMoved(e.target.checked)} /> only rows that changed</label>
        <span className="text-muted" role="status">{state ? `${state.n} reading${state.n === 1 ? '' : 's'}. ` : ''}{note}</span>
      </div>
      <Problem>{err}</Problem>
      {state && <WatchTable state={state} onlyMoved={onlyMoved} />}
    </Panel>
  )
}
