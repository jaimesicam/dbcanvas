// Repeat: a statement N times on this tab's connection, one after another. Kept small on purpose:
// more runs, more sessions, a rate or a stop rule are the Query Runner's.
import { useState } from 'react'
import { Button, inputCls } from '../../ui.jsx'
import { fmtDuration } from '../../../lib/dbxApi.js'
import { useDialog } from '../../Dialog.jsx'
import { call, measureApi } from './lib.js'
import { Panel, Problem, Spark } from './parts.jsx'
import { repeatCell } from '../../../lib/dbxKeep.js'
import { KeepButton } from '../KeepButton.jsx'

export const REPEAT_MAX = 1000

export function RepeatResult({ r }) {
  return (
    <div className="flex flex-wrap items-center gap-x-5 gap-y-1 tabular-nums">
      <span><span className="text-muted">first run</span> <b>{fmtDuration(r.firstMs)}</b></span>
      {r.runs > 1 && [['fastest', r.minMs], ['median', r.medianMs], ['p95', r.p95Ms], ['slowest', r.maxMs]].map(([k, v]) => (
        <span key={k}><span className="text-muted">{k}</span> <b>{fmtDuration(v)}</b></span>
      ))}
      <Spark values={r.timesMs} width={140} height={18} />
      <span className="text-muted">
        {r.runs} run{r.runs === 1 ? '' : 's'}{r.stopped ? `, stopped ${r.stopped} of ${r.asked} asked for` : ''}. {r.runs > 1 ? 'The first is kept out of the other figures.' : ''}
      </span>
    </div>
  )
}

export function RepeatPanel({ tab, conn, patch, selRef, onLoop, onClose }) {
  const [runs, setRuns] = useState(20)
  const [err, setErr] = useState('')
  const [dialog, ask] = useDialog()
  const n = Math.trunc(Number(runs)) || 0
  const over = n > REPEAT_MAX
  const go = async () => {
    setErr('')
    const sql = selRef?.current ? selRef.current() : ''
    try {
      let d = await call(measureApi.repeat, { tab, conn, patch, sql, extra: { runs: n } })
      if (d.ask) {
        if (!await ask.confirm({ title: `Run it ${n} times?`, body: d.ask, confirmLabel: `Run it ${n} times`, danger: true })) return
        d = await call(measureApi.repeat, { tab, conn, patch, sql, extra: { runs: n, confirm: true } })
      }
      patch({ repeat: d.repeat, repeatOf: sql || tab.sql || tab.command || '' })
    } catch (e) {
      setErr(e.message)
      if (e.data?.repeat?.runs) patch({ repeat: e.data.repeat })
    }
  }
  return (
    <Panel title="Repeat" note="One session, one run after another, for 60 seconds at most." onClose={onClose}>
      {dialog}
      <div className="flex flex-wrap items-center gap-2">
        <label className="flex items-center gap-1 text-muted">Runs
          <input type="number" min="1" max={REPEAT_MAX} value={runs} onChange={(e) => setRuns(e.target.value)} className={`${inputCls} w-24 py-1 text-xs`} />
        </label>
        <Button size="sm" onClick={go} disabled={tab.running || n < 1 || over} why={tab.running ? 'Something is running in this tab.' : over ? `Repeat stops at ${REPEAT_MAX} runs.` : 'Say how many runs.'}>Repeat</Button>
        {onLoop
          ? <Button size="sm" variant={over ? 'primary' : 'subtle'} onClick={() => onLoop(n)} title="More runs, several sessions, a rate or a stop rule">Loop it in Query Runner</Button>
          : over && <span className="text-warning">Repeat stops at {REPEAT_MAX} runs. The Query Runner does more: open this statement there.</span>}
      </div>
      <Problem>{err}</Problem>
      {tab.repeat && <div className="flex flex-wrap items-center gap-3"><RepeatResult r={tab.repeat} /><KeepButton cell={() => repeatCell({ tab: { ...tab, ranSql: tab.repeatOf }, conn, r: tab.repeat, fmt: fmtDuration })} /></div>}
    </Panel>
  )
}
