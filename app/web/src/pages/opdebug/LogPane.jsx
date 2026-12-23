import { useEffect, useMemo, useRef, useState } from 'react'
import { Icon } from '../../components/Icons.jsx'
import { Help } from '../../components/Tooltip.jsx'
import { inputCls } from '../../components/ui.jsx'
import { copyText } from '../../lib/dbxApi.js'
import { logMatch, logText } from '../../lib/opdShell.js'
import { OPD_HELP } from '../../lib/opdHelp.js'
import { fmtDateTime, fmtTime, useTimeZone } from '../../lib/time.js'
import OpLog from './OpLog.jsx'

const INK = { error: 'text-danger', warn: 'text-warning', output: 'text-muted', info: 'text-fg' }
const WORD = { error: 'error', warn: 'warning' }
const PREFS = 'dbcanvas.opdebug.log'
const load = () => { try { return { open: false, height: 200, which: 'session', ...JSON.parse(localStorage.getItem(PREFS) || '{}') } } catch { return { open: false, height: 200, which: 'session' } } }
const tab = (on) => `rounded-md px-2 py-0.5 ${on ? 'bg-primary/15 font-semibold text-primary' : 'text-muted hover:text-fg'}`

// LogPane is the strip at the foot of the page: what the session did and who asked for it, or the
// operator's own log. Closed, it is one line with the newest entry.
export default function LogPane({ ctx, prefs: given }) {
  useTimeZone()
  const { log = [], notify } = ctx
  const [p, setP] = useState(() => given || load())
  const [q, setQ] = useState('')
  const [kind, setKind] = useState('all')
  const box = useRef(null)
  const stick = useRef(true)
  const set = (more) => setP((x) => { const n = { ...x, ...more }; try { localStorage.setItem(PREFS, JSON.stringify(n)) } catch { /* storage off */ } return n })
  const shown = useMemo(() => logMatch(log, q, kind), [log, q, kind])
  // The newest line stays in view until somebody scrolls back.
  useEffect(() => { if (stick.current && box.current) box.current.scrollTop = box.current.scrollHeight }, [shown, p.open, p.which])
  // Closed, the strip shows the newest line of the log that is picked.
  const op = (ctx.oplog || [])[(ctx.oplog || []).length - 1]
  const last = p.which === 'operator' ? op && { at: op.at, kind: op.level, text: [op.msg, op.err].filter(Boolean).join(': ') } : log[log.length - 1]
  const copy = async () => { const ok = await copyText(logText(shown, fmtDateTime)); notify?.(ok === false ? 'The browser did not allow copying.' : `Copied ${shown.length} ${shown.length === 1 ? 'line' : 'lines'}.`, ok === false ? 'warn' : 'ok') }
  const resize = (e) => {
    e.preventDefault()
    const from = e.clientY
    const was = p.height
    const move = (m) => setP((x) => ({ ...x, height: Math.max(96, Math.min(innerHeight * 0.6, was + from - m.clientY)) }))
    const up = () => { removeEventListener('pointermove', move); removeEventListener('pointerup', up); set({}) }
    addEventListener('pointermove', move); addEventListener('pointerup', up)
  }
  const byKey = (e) => { const d = { ArrowUp: 24, ArrowDown: -24 }[e.key]; if (d) { e.preventDefault(); set({ height: Math.max(96, Math.min(innerHeight * 0.6, p.height + d)) }) } }
  return (
    <section aria-label="Logs" className={`relative flex flex-col rounded-xl border bg-surface text-xs ${p.open ? 'min-h-24 shrink' : 'shrink-0'}`} style={p.open ? { height: p.height } : undefined}>
      {p.open && <div role="separator" aria-orientation="horizontal" aria-label="Height of the log" aria-valuenow={Math.round(p.height)} tabIndex={0} onPointerDown={resize} onKeyDown={byKey} className="absolute -top-1 left-0 right-0 z-10 h-2 cursor-row-resize rounded focus-visible:bg-primary/30 focus-visible:outline-none" />}
      <div className={`flex shrink-0 items-center gap-2 px-2 py-1 ${p.open ? 'border-b' : ''}`}>
        <button type="button" aria-expanded={p.open} aria-label={p.open ? 'Close the log' : 'Open the log'} onClick={() => set({ open: !p.open })} className="rounded p-1 text-muted hover:bg-surface2 hover:text-fg"><Icon.Chevron size={13} className={p.open ? '' : 'rotate-180'} /></button>
        <button type="button" aria-pressed={p.which === 'session'} className={tab(p.which === 'session')} onClick={() => set({ which: 'session', open: true })}>Session log</button>
        <button type="button" aria-pressed={p.which === 'operator'} className={tab(p.which === 'operator')} onClick={() => set({ which: 'operator', open: true })}>Operator log</button>
        <Help text={OPD_HELP.log} />
        {!p.open && last && <span className={`min-w-0 flex-1 truncate font-mono text-[11px] ${INK[last.kind] || 'text-muted'}`}>{fmtTime(last.at)} {last.by ? `${last.by}: ` : ''}{last.text}</span>}
        {p.open && p.which === 'session' && (
          <span className="ml-auto flex items-center gap-1.5">
            <input aria-label="Filter the session log" placeholder="Filter" className={`${inputCls} w-48 py-0.5 text-xs`} value={q} onChange={(e) => setQ(e.target.value)} />
            <select aria-label="Which lines" className={`${inputCls} w-auto py-0.5 text-xs`} value={kind} onChange={(e) => setKind(e.target.value)}>
              <option value="all">All lines</option><option value="session">Without the debugger’s own output</option><option value="problems">Warnings and errors</option>
            </select>
            <button type="button" disabled={!shown.length} onClick={copy} title="Copy the lines shown" className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-muted hover:bg-surface2 hover:text-fg disabled:opacity-40"><Icon.Copy size={13} /> Copy</button>
          </span>
        )}
      </div>
      {p.open && p.which === 'operator' && <div className="flex min-h-0 flex-1 flex-col overflow-hidden"><OpLog ctx={ctx} embedded /></div>}
      {p.open && p.which === 'session' && (
        <div ref={box} tabIndex={0} aria-label="Session log lines" onScroll={(e) => { const el = e.currentTarget; stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24 }} className="min-h-0 flex-1 overflow-auto px-3 py-1.5 font-mono text-[11px] leading-[17px]">
          {!shown.length && <p className="font-sans text-muted">{log.length ? 'No line matches.' : 'Nothing yet. Every command of the session is written here with the name of who gave it.'}</p>}
          {shown.map((l, i) => (
            <div key={i} className={`[overflow-wrap:anywhere] ${INK[l.kind] || 'text-muted'}`} title={fmtDateTime(l.at)}>
              <span className="text-muted">{fmtTime(l.at)} </span>{WORD[l.kind] && <span className="font-semibold">{WORD[l.kind]} </span>}{l.by && <span className="font-semibold">{l.by}: </span>}{l.text}
            </div>
          ))}
        </div>
      )}
    </section>
  )
}
