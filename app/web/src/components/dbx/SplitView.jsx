// SplitView: two tabs side by side as Session A and Session B, with one record of what ran in
// which order. Each half is an ordinary tab, drawn by the page (render), so each has its own
// connection, editor and result, and closing the split leaves both.
// Props: a, b (tabs), connA, connB, focus (the key in use), onFocus(key), render(tab),
//   onClear() starts the record over, onClose() ends the split.
import { useEffect, useRef, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Button } from '../ui.jsx'
import { fmtDuration } from '../../lib/dbxApi.js'
import { loopReason, sharedLog, splitCards } from '../../lib/dbxLoop.js'
import { LoopDialog } from './LoopHandoff.jsx'
import { clock } from './SessionBar.jsx'

const TONE = { A: 'bg-primary/15 text-primary', B: 'bg-accent/15 text-accent' }
const Side = ({ id }) => <span className={`inline-flex h-4 w-4 shrink-0 items-center justify-center rounded text-[10px] font-bold ${TONE[id]}`}>{id}</span>

export function SplitView({ a, b, connA, connB, focus, onFocus, render, onClear, onClose }) {
  const [loop, setLoop] = useState(null)
  const log = sharedLog(a, b, a.splitAt)
  const why = loopReason(connA) || loopReason(connB) || (a.running || b.running ? 'Wait until both sessions have finished.' : '')
    || (log.length || ((a.sql || '').trim() && (b.sql || '').trim()) ? '' : 'Run something in both sessions first.')
  const halves = [['A', a, connA], ['B', b, connB]]
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b px-3 py-1 text-xs">
        <Icon.Split size={12} className="text-muted" />
        <span className="font-medium">Two sessions side by side</span>
        <span className="text-muted">{connA && connB ? (connA.id === connB.id ? `both on ${connA.label}` : `${connA.label} and ${connB.label}`) : ''}</span>
        <span className="ml-auto flex items-center gap-1.5">
          <Button size="sm" variant="outline" disabled={!!why} why={why} title="Send both sessions to the Query Runner as two cards, in the order they ran here."
            onClick={() => setLoop(splitCards({ tab: a, conn: connA }, { tab: b, conn: connB }, a.splitAt))}>Loop it in Query Runner</Button>
          <Button size="sm" variant="subtle" onClick={onClose} title="Both sessions stay, each in a tab of its own.">Close split</Button>
        </span>
      </div>
      <div className="grid min-h-0 flex-1 grid-cols-2">
        {halves.map(([id, t, c]) => (
          <section key={t.key} aria-label={`Session ${id}`} onFocusCapture={() => focus !== t.key && onFocus(t.key)} onPointerDownCapture={() => focus !== t.key && onFocus(t.key)}
            className={`flex min-h-0 min-w-0 flex-col ${id === 'B' ? 'border-l' : ''}`}>
            <header className={`flex shrink-0 items-center gap-1.5 border-b px-3 py-1 text-xs ${focus === t.key ? 'bg-primary/5' : 'bg-surface2/50'}`}>
              <Side id={id} /><b className="font-medium">Session {id}</b><span className="truncate text-muted">{c ? c.label : 'no connection'}</span>
              {t.running && <Running since={t.runningSince} />}
            </header>
            {render(t)}
          </section>
        ))}
      </div>
      <StepLog log={log} onClear={onClear} />
      {loop && <LoopDialog cards={loop.cards} notes={loop.notes} onClose={() => setLoop(null)} />}
    </div>
  )
}

function useNow(on) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!on) return undefined
    const t = setInterval(() => setNow(Date.now()), 500)
    return () => clearInterval(t)
  }, [on])
  return now
}

function Running({ since }) {
  const now = useNow(true)
  return <span className="ml-auto flex shrink-0 items-center gap-1.5 tabular-nums text-warning"><span className="h-1.5 w-1.5 animate-pulse rounded-full bg-warning" />running {clock(now - (since || now))}</span>
}

export function StepLog({ log, onClear }) {
  const now = useNow(log.some((s) => s.ms === null))
  const end = useRef(null)
  useEffect(() => { const el = end.current; if (el) el.scrollTop = el.scrollHeight }, [log.length])
  const from = log.length ? log[0].at : 0
  return (
    <section aria-label="What ran, in order" className="shrink-0 border-t">
      <header className="flex items-center gap-2 bg-surface2/50 px-3 py-1 text-xs">
        <span className="font-medium">What ran, in order</span>
        {log.length > 0 && <button type="button" onClick={onClear} className="ml-auto text-muted hover:text-fg hover:underline">Clear</button>}
      </header>
      {!log.length ? <p className="px-3 py-2 text-xs text-muted">Each statement run in either session is listed here, in the order it was started.</p> : (
        <div ref={end} className="max-h-36 overflow-auto">
          <ol>
            {log.map((s, i) => (
              <li key={s.id} className="flex items-baseline gap-2 border-b px-3 py-0.5 text-xs last:border-0">
                <span className="w-5 shrink-0 text-right tabular-nums text-muted">{i + 1}</span>
                <span className="w-16 shrink-0 text-right font-mono text-[11px] tabular-nums text-muted">+{((s.at - from) / 1000).toFixed(1)} s</span>
                <Side id={s.side} />
                <span className="min-w-0 flex-1 truncate font-mono text-[11px]" title={s.sql}>{s.sql.replace(/\s+/g, ' ')}</span>
                {s.ms === null ? <span className="shrink-0 tabular-nums text-warning">running {clock(now - s.at)}</span>
                  : s.error ? <span className="max-w-[45%] shrink-0 truncate text-danger" title={s.error.message}>{s.error.code ? `${s.error.code} · ` : ''}{fmtDuration(s.ms)}</span>
                    : <span className="shrink-0 tabular-nums text-muted">{s.affected ? `${s.affected} changed · ` : s.rows ? `${s.rows} rows · ` : ''}{fmtDuration(s.ms)}</span>}
              </li>
            ))}
          </ol>
        </div>
      )}
    </section>
  )
}
