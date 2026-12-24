import { useEffect, useState } from 'react'
import { Button } from '../../components/ui.jsx'
import { usePolling } from '../../lib/usePolling.jsx'
import { Failed, Panel } from './bits.jsx'

// Reading: a capture is being opened. A large one is read whole once and takes a while, so the page
// says how far it is, when the server tells: GET /api/opsummary/opening { reading, percent }.
export function ReadingView({ seconds, progress }) {
  const known = progress?.reading && progress.percent > 0
  const pct = known ? Math.min(100, Math.round(progress.percent)) : 0
  return (
    <Panel>
      <div role="status" className="space-y-2 text-sm">
        <div className="font-medium">Reading the capture{known ? `, ${pct} %` : '…'}</div>
        <div role="progressbar" aria-label="Reading the capture" aria-valuemin={0} aria-valuemax={100} aria-valuenow={known ? pct : undefined} className="h-1.5 overflow-hidden rounded-full bg-surface2">
          <div className={`h-full rounded-full bg-primary ${known ? 'transition-[width]' : 'w-1/4 animate-pulse'}`} style={known ? { width: `${pct}%` } : undefined} />
        </div>
        <div className="text-xs text-muted">{seconds >= 3 ? `${seconds} s. A large archive is read whole once; after that every tab is quick.` : 'Objects, events, logs and the databases’ own files.'}</div>
      </div>
    </Panel>
  )
}

export default function Reading({ ctx, since, error }) {
  const [now, setNow] = useState(() => Date.now())
  const [progress, setProgress] = useState(null)
  const [tells, setTells] = useState(true)
  useEffect(() => { setTells(true); setProgress(null) }, [ctx.src])
  usePolling(() => {
    setNow(Date.now())
    if (tells && since && Date.now() - since > 1200) ctx.api.get('opening').then((p) => setProgress(p)).catch(() => setTells(false))
  }, 1000, { enabled: !error })
  return (
    <div className="space-y-3">
      <h1 className="text-xl font-semibold leading-tight">Operator Summary</h1>
      {error
        ? <><Failed error={`This capture could not be opened: ${error}`} onAgain={ctx.reload} /><Button variant="outline" onClick={ctx.openCaptures}>All captures</Button></>
        : <ReadingView seconds={since ? Math.max(0, Math.round((now - since) / 1000)) : 0} progress={progress} />}
    </div>
  )
}
