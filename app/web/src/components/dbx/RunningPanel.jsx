// RunningPanel: a statement running in a tab that holds no connection (ClickHouse, PMM's databases,
// a database inside Kubernetes). There is no session to read, so what it waits for cannot be shown:
// this says that it runs, for how long, and why no more is known (WaitPanel.jsx has the other case).
// RunningStrip is the same on one line, over something of an earlier run.
import { useEffect, useState } from 'react'
import { Icon } from '../Icons.jsx'
import { Button } from '../ui.jsx'
import { offReason } from './SessionBar.jsx'
import { secs } from './WaitPanel.jsx'

function useElapsed(since) {
  const [from] = useState(() => since || Date.now())
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 500)
    return () => clearInterval(t)
  }, [])
  return Math.max(0, now - (since || from))
}

// cancelOf says what Cancel does here. A client run in a container is let go of: the server is not told.
export function cancelOf(conn) {
  if (conn?.transport === 'exec' && conn.capabilities?.queryCancel === false) {
    return { label: 'Stop waiting for it', note: 'This route has no way to cancel it on the server, where it can go on until it ends or its time is up.' }
  }
  return { label: 'Cancel', note: '' }
}

export function RunningPanel({ tab, conn, onCancel }) {
  const ms = useElapsed(tab.runningSince)
  const why = offReason(tab, conn)
  const c = cancelOf(conn)
  return (
    <div className="h-full overflow-auto p-4 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <Icon.Pulse size={15} className="text-primary" />
        <span className="font-medium" role="status">{why || tab.session ? 'Running.' : 'Opening the connection of this tab.'}</span>
        <span className="font-mono text-xs tabular-nums text-muted">{secs(ms)}</span>
        <span className="flex-1" />
        {onCancel && tab.queryId && <Button size="sm" variant="outline" onClick={onCancel} title={c.note || undefined}>{c.label}</Button>}
      </div>
      <pre className="mt-3 max-h-60 overflow-auto whitespace-pre-wrap break-words rounded-md border bg-bg p-2 font-mono text-xs">{tab.runningSql || tab.ranSql}</pre>
      {why && <p className="mt-3 text-xs text-muted">What it waits for cannot be shown here. {why}</p>}
      {c.note && <p className="mt-1 text-xs text-muted">{c.note}</p>}
    </div>
  )
}

export function RunningStrip({ since, what = 'This is from the last run.', onCancel }) {
  const ms = useElapsed(since)
  return (
    <div className="flex shrink-0 flex-wrap items-center gap-2 border-b bg-primary/5 px-3 py-1 text-xs" role="status">
      <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-primary" />
      <span className="font-medium">Running</span><span className="font-mono tabular-nums text-muted">{secs(ms)}</span>
      <span className="text-muted">{what}</span>
      {onCancel && <button type="button" className="ml-auto text-primary hover:underline" onClick={onCancel}>Cancel</button>}
    </div>
  )
}
