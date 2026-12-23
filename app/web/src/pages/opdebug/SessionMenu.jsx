import { useEffect, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Button, inputCls } from '../../components/ui.jsx'
import { Help } from '../../components/Tooltip.jsx'
import { copyText } from '../../lib/dbxApi.js'
import { OPD_HELP } from '../../lib/opdHelp.js'
import { NARROW } from './Header.jsx'
import Popover, { useUnder } from './Popover.jsx'

const IDLE = [[120, 'after 2 minutes'], [300, 'after 5 minutes'], [900, 'after 15 minutes'], [3600, 'after an hour'], [0, 'never (careful)']]
const AUTO = [[0, 'off'], [30, 'over 30 seconds'], [60, 'over 1 minute'], [120, 'over 2 minutes'], [300, 'over 5 minutes']]
const BUDGET = [1, 2, 5, 10, 25]
const secs = (s) => (s % 60 ? `${s} seconds` : `${s / 60} minutes`)
const withOwn = (list, v, label) => (list.some(([x]) => x === v) ? list : [...list, [v, label(v)]])

function Row({ label, help, children }) {
  return <div className="flex items-center justify-between gap-3 py-1.5"><span className="flex items-center gap-1 text-fg">{label}<Help text={help} /></span>{children}</div>
}
const select = `${inputCls} w-auto py-1 text-xs`

// SessionSettings is the menu's content: how this session behaves, for everybody in it.
export function SessionSettings({ ctx, onClose }) {
  const { state, send, driving, api, notify, target } = ctx
  const s = state || {}
  const no = !driving
  const on = s.status === 'running' || s.status === 'stopped'
  const written = (s.skip || []).join('\n')
  const [skip, setSkip] = useState(written)
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  useEffect(() => { setSkip(written) }, [written])
  const idle = s.idleSeconds ?? 300
  const auto = s.autoSnapshotSec || 0
  const budget = s.trace?.budgetPct || 2
  const report = async (how) => {
    setBusy(true)
    try {
      const md = await api.sessionReport()
      if (how === 'copy') notify((await copyText(md)) === false ? 'The browser did not allow copying. Save it instead.' : 'The session’s report is copied, as Markdown.', 'ok')
      else {
        const a = document.createElement('a')
        a.href = URL.createObjectURL(new Blob([md], { type: 'text/markdown' }))
        a.download = `operator-session-${target?.label || 'report'}.md`
        a.click()
        setTimeout(() => URL.revokeObjectURL(a.href), 10000)
      }
    } catch (e) { notify(`No report: ${e.message}`, 'danger') }
    setBusy(false)
  }
  const defaults = async () => {
    try { const r = await api.skipList(); setSkip((r?.patterns || r?.skip || []).join('\n')) } catch (e) { notify(e.message, 'danger') }
  }
  if (target?.level !== 'step') {
    return <><h3 className="text-sm font-semibold">Session</h3><p className="py-2 text-muted">This operator can only be watched, so there is no debugger to set up.</p><Report busy={busy} run={report} /></>
  }
  return (
    <>
    <fieldset disabled={no} className="min-w-0">
      <legend className="text-sm font-semibold">Session</legend>
      <p className="pb-1 pt-0.5 text-muted">{no ? 'Somebody else drives. Take over to change these.' : 'For everybody in this session.'}</p>
      <Row label="Run on by itself" help={OPD_HELP.idle}>
        <select aria-label="Run on by itself" className={select} value={idle} onChange={(e) => send('idle', { seconds: Number(e.target.value) })}>{withOwn(IDLE, idle, (v) => `after ${secs(v)}`).map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
      </Row>
      <Row label="Stop on a panic" help={OPD_HELP.panic}><Switch label="Stop on a panic" on={s.stopOnPanic} set={(v) => send('stopOnPanic', { on: v })} /></Row>
      <Row label="Stop when a pass returns an error" help={OPD_HELP.onError}><Switch label="Stop when a pass returns an error" on={s.stopOnError} set={(v) => send('stopOnError', { on: v })} /></Row>
      <Row label="Allow function calls" help={OPD_HELP.calls}><Switch label="Allow function calls" on={s.allowCalls} set={(v) => send('allowCalls', { on: v })} /></Row>
      <div className="my-1 border-t" />
      <Row label="Snapshot of a long pass" help={OPD_HELP.snapshot}>
        <select aria-label="Snapshot of a long pass" className={select} value={auto} onChange={(e) => send('autoSnapshot', { seconds: Number(e.target.value) })}>{withOwn(AUTO, auto, (v) => `over ${secs(v)}`).map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
      </Row>
      <Row label="Trace budget" help={OPD_HELP.budget}>
        <select aria-label="Trace budget" className={select} value={budget} onChange={(e) => send('budget', { pct: Number(e.target.value) })}>{[...new Set([...BUDGET, budget])].sort((a, b) => a - b).map((v) => <option key={v} value={v}>{v} % of the time</option>)}</select>
      </Row>
      <div className="py-1.5">
        <button type="button" aria-expanded={open} className="flex items-center gap-1 text-fg hover:text-primary" onClick={() => setOpen(!open)}><Icon.Chevron size={12} className={open ? '' : '-rotate-90'} />Step into skips {(s.skip || []).length || 'nothing'}{(s.skip || []).length ? ' patterns' : ''}</button>
        {open && (
          <div className="mt-1.5 space-y-1.5">
            <p className="text-muted">{OPD_HELP.skip}</p>
            <textarea aria-label="What Step into skips" rows={6} spellCheck={false} className={`${inputCls} w-full font-mono text-[11px]`} value={skip} onChange={(e) => setSkip(e.target.value)} />
            <div className="flex gap-2">
              <Button size="sm" disabled={no || skip === written} why="Nothing changed." onClick={() => send('skip', { patterns: skip.split('\n').map((x) => x.trim()).filter(Boolean) })}>Save the list</Button>
              <Button size="sm" variant="outline" onClick={defaults} title="Fills in the list that comes with this operator. Save it to use it.">The operator’s own list</Button>
            </div>
          </div>
        )}
      </div>
    </fieldset>
      <Report busy={busy} run={report} />
      <div className="mt-2 flex items-center justify-between gap-2 border-t pt-2.5">
        <span className="flex items-center gap-1 text-muted">{on ? 'The debugger is attached.' : 'The debugger is not attached.'}<Help text={OPD_HELP.detach} /></span>
        {on ? <Button size="sm" variant="outline" disabled={no} onClick={() => { onClose?.(); send('detach') }}>Detach</Button>
          : <Button size="sm" disabled={no || s.status === 'attaching'} onClick={() => { onClose?.(); send('attach') }}>Attach</Button>}
      </div>
      {ctx.openMake && <button type="button" className="mt-2 text-primary hover:underline" onClick={() => { onClose?.(); ctx.openMake() }} title="Restarts the operator without the debugger, as it was released">Back to the release build…</button>}
    </>
  )
}

const Switch = ({ on, set, label }) => <button type="button" role="switch" aria-checked={!!on} aria-label={label} onClick={() => set(!on)} className={`relative h-5 w-9 shrink-0 rounded-full border transition disabled:opacity-50 ${on ? 'border-primary bg-primary' : 'bg-surface2'}`}><span className={`absolute left-0.5 top-0.5 h-3.5 w-3.5 rounded-full bg-white shadow transition-transform ${on ? 'translate-x-4' : ''}`} /></button>

const Report = ({ busy, run }) => (
  <div className="flex items-center justify-between gap-2 border-t pt-2.5">
    <span className="text-muted">Report of this session, secrets masked</span>
    <span className="flex gap-2"><Button size="sm" variant="outline" disabled={busy} onClick={() => run('copy')}>Copy</Button><Button size="sm" variant="outline" disabled={busy} onClick={() => run('save')}>Save</Button></span>
  </div>
)

export default function SessionMenu({ ctx }) {
  const [at, toggle, close] = useUnder()
  return (
    <>
      <Button size="sm" variant="outline" aria-haspopup="dialog" aria-expanded={!!at} onClick={toggle} title="How this session behaves: when it runs on by itself, what stops it, the trace budget, the report"><Icon.Sliders size={14} /> <span className={NARROW}>Session</span></Button>
      {at && <Popover at={at} label="Session settings" width={400} onClose={close}><SessionSettings ctx={ctx} onClose={close} /></Popover>}
    </>
  )
}
