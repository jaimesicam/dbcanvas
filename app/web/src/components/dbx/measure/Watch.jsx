// Watch: a read run again every few seconds, with what moved and how fast.
import { useEffect, useRef, useState } from 'react'
import { Button, inputCls } from '../../ui.jsx'
import { cellDisplay } from '../../../lib/dbxApi.js'
import { LoopDialog } from '../LoopHandoff.jsx'
import { gateFrom, loopReason } from '../../../lib/dbxLoop.js'
import { call, fmtRate, measureApi, watchStep, watchTable } from './lib.js'
import { Panel, Problem, Spark } from './parts.jsx'
import { WatchLog } from '../../../lib/dbxNotebook.js'
import { watchCell, watchedMembers } from '../../../lib/dbxKeep.js'
import { KeepButton } from '../KeepButton.jsx'

const EVERY = [1, 2, 5, 10, 30]
const FOR = [1, 5, 10, 30]
const SHOW = 300
const picker = `${inputCls} w-auto py-1 text-xs`

// Watched is a value as it stands. onPick takes a number as a Query Runner card's run condition.
const Watched = ({ c, onPick }) => (onPick && c.num !== null
  ? <button type="button" onClick={onPick} className="tabular-nums hover:text-primary hover:underline" title="Use it as the run condition of a Query Runner card">{cellDisplay(c.value)}</button>
  : cellDisplay(c.value))

// WatchRecord is a watched result of one row, read vertically as Records shows it, with the change
// per second beside each line. What moved since the last reading is marked.
export function WatchRecord({ state, onlyMoved, onPick }) {
  const lines = state.columns.map((name, i) => ({ name, i, c: state.rows[0].cells[i] })).filter(({ c }) => c && (!onlyMoved || c.moved))
  if (!lines.length) return <p className="text-muted">Nothing has changed yet.</p>
  return (
    <dl className="grid max-h-[45vh] grid-cols-[minmax(6rem,max-content)_minmax(0,1fr)_max-content] gap-x-3 overflow-auto rounded border bg-surface px-2 py-1 font-mono text-xs leading-5">
      {lines.map(({ name, i, c }) => (
        <div key={i} className="contents">
          <dt className="max-w-[18rem] truncate text-right text-muted" title={name}>{name}</dt>
          <dd className={`min-w-0 whitespace-pre-wrap break-words ${c.changed ? 'bg-warning/10' : ''} ${c.num !== null ? 'tabular-nums' : ''}`}><Watched c={c} onPick={onPick && (() => onPick(state.rows[0], i))} /></dd>
          <dd className="flex items-center gap-2 text-primary tabular-nums">{c.rate !== null && c.rate !== 0 ? fmtRate(c.rate) : ''}{c.hist.length > 2 && c.hist.some((v) => v !== c.hist[0]) && <Spark values={c.hist} />}</dd>
        </div>
      ))}
    </dl>
  )
}

export function WatchTable({ state, onlyMoved, onPick }) {
  if (state.rows.length === 1 && state.columns.length > 1) return <WatchRecord state={state} onlyMoved={onlyMoved} onPick={onPick} />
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
                  <Watched c={c} onPick={onPick && (() => onPick(r, i))} />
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

// useWatch reads again and again while on, for a limited time and never on a hidden page. sample
// resolves to { table, at }, or to nothing when it could not read just now (why says why).
export function useWatch({ sample, why = '' }) {
  const [every, setEvery] = useState(2)
  const [mins, setMins] = useState(5)
  const [on, setOn] = useState(false)
  const [state, setState] = useState(null)
  const [note, setNote] = useState('')
  const [err, setErr] = useState('')
  const now = useRef(null)
  const log = useRef(new WatchLog()) // every reading, as a notebook keeps them
  now.current = { sample, why }
  useEffect(() => {
    if (!on) return undefined
    const until = Date.now() + mins * 60000
    log.current = new WatchLog()
    let live = true
    let timer = null
    let cur = null
    const stop = (text) => { if (live) { live = false; setNote(text); setOn(false) } }
    const hidden = () => { if (document.hidden) stop('Stopped: this page was hidden.') }
    document.addEventListener('visibilitychange', hidden)
    const tick = async () => {
      if (!live) return
      if (Date.now() > until) { stop(`Stopped after ${mins} minute${mins === 1 ? '' : 's'}.`); return }
      try {
        const r = await now.current.sample()
        if (!live) return
        if (r && r.stop) { stop(r.stop); return }
        if (r) { cur = watchStep(cur, r.table, r.at); setState(cur); log.current.add(r.table, cur.key, r.at) }
        setNote(r ? r.note || '' : now.current.why)
      } catch (e) {
        if (!live) return
        setErr(e.message); stop('Stopped by an error.'); return
      }
      if (live) timer = setTimeout(tick, every * 1000)
    }
    setErr(''); setNote('')
    tick()
    return () => { live = false; clearTimeout(timer); document.removeEventListener('visibilitychange', hidden) }
  }, [on]) // eslint-disable-line react-hooks/exhaustive-deps
  return {
    every, setEvery, mins, setMins, on, state, note, err, setNote, kept: () => log.current.result(every, mins * 60),
    start: () => { setState(null); setOn(true) }, stop: () => { setOn(false); setNote('Stopped.') },
  }
}

export function WatchControls({ w, disabled, why, onPick, children }) {
  const [onlyMoved, setOnlyMoved] = useState(false)
  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        <label className="flex items-center gap-1 text-muted">every
          <select value={w.every} disabled={w.on} onChange={(e) => w.setEvery(Number(e.target.value))} className={picker}>{EVERY.map((n) => <option key={n} value={n}>{n} s</option>)}</select>
        </label>
        <label className="flex items-center gap-1 text-muted">for
          <select value={w.mins} disabled={w.on} onChange={(e) => w.setMins(Number(e.target.value))} className={picker}>{FOR.map((n) => <option key={n} value={n}>{n} min</option>)}</select>
        </label>
        {children}
        {w.on
          ? <Button size="sm" variant="danger" onClick={w.stop}>Stop</Button>
          : <Button size="sm" onClick={w.start} disabled={disabled} why={why}>Watch</Button>}
        <label className="flex items-center gap-1 text-muted"><input type="checkbox" checked={onlyMoved} onChange={(e) => setOnlyMoved(e.target.checked)} /> only what changed</label>
        <span className="text-muted" role="status">{w.state ? `${w.state.n} reading${w.state.n === 1 ? '' : 's'}. ` : ''}{w.note}</span>
      </div>
      <Problem>{w.err}</Problem>
      {w.state && <WatchTable state={w.state} onlyMoved={onlyMoved} onPick={onPick} />}
    </>
  )
}

export function WatchPanel({ tab, conn, patch, selRef, onClose, across }) {
  const [all, setAll] = useState(false)
  const text = useRef('')
  const at = useRef(null)
  at.current = { tab, conn, patch }
  const w = useWatch({
    why: 'Waiting: this tab is running something else.',
    sample: async () => {
      if (all) return across.sample(text.current)
      if (at.current.tab.connectionId !== tab.connectionId) return { stop: 'Stopped: this tab went to another connection.' }
      if (at.current.tab.running) return null
      try {
        const d = await call(measureApi.sample, { ...at.current, sql: text.current, quiet: true })
        return { table: watchTable(d.result), at: d.at }
      } catch (e) {
        if (e.code === 'DBX_BUSY') return null
        throw e
      }
    },
  })
  const [gate, setGate] = useState(null)
  const pick = (row, col) => {
    const g = gateFrom(conn, { sql: text.current, columns: w.state.columns, key: w.state.key, rows: w.state.rows.length, row, col })
    if (g.why) { w.setNote(g.why); return }
    // What this tab ran last besides the watched statement is the likely one to loop.
    const last = [...(tab.steps || [])].reverse().find((s) => s.sql && s.sql !== text.current.trim() && !/^(SHOW|SET|USE|BEGIN|COMMIT|ROLLBACK|START)\b/i.test(s.sql))
    setGate({ ...g, body: last ? last.sql : '' })
  }
  const loopable = conn && !loopReason(conn) && !all
  const start = () => { text.current = (selRef?.current ? selRef.current() : '') || (conn?.engine === 'valkey' || conn?.engine === 'mongodb' ? tab.command : tab.sql); w.start() }
  return (
    <Panel title="Watch" note={all ? 'Runs the statement on every member, on a connection of its own for each reading. Reads only.' : "Runs the statement again and again on this tab's connection. Reads only."} onClose={onClose}>
      <WatchControls w={{ ...w, start }} disabled={tab.running && !all} why="Something is running in this tab." onPick={loopable ? pick : undefined}>
        {across && across.members > 1 && (
          <label className="flex items-center gap-1 text-muted"><input type="checkbox" checked={all} disabled={w.on} onChange={(e) => setAll(e.target.checked)} /> on all {across.members} members</label>
        )}
      </WatchControls>
      {w.state && (
        <KeepButton title="Put this watch in the open notebook, with its readings" cell={() => (all ? watchedMembers({ conn, sql: text.current, watch: w.kept(), database: tab.database })
          : watchCell({ tab, conn, text: text.current, every: w.every, mins: w.mins, watch: w.kept() }))} />
      )}
      {w.state && loopable && <p className="text-muted">Click a number to loop a statement in the Query Runner only while it is above, or below, a value.</p>}
      {gate && <LoopDialog tab={tab} conn={conn} sources={[{ id: 'gate', label: 'Statement', text: '' }]} gate={gate} onClose={() => setGate(null)} />}
    </Panel>
  )
}
