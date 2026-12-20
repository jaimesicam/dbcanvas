import { useCallback, useEffect, useState } from 'react'
import { api } from '../lib/api.js'
import { usePolling } from '../lib/usePolling.jsx'
import { Icon } from './Icons.jsx'

// DockerNotice is the banner over every page while Docker does not answer (app/dockerstate.go).
// The service checks Docker every 15 seconds; this asks it as often, at once when the bell's
// live stream brings a docker.down or docker.up notification (the 'dbcanvas:docker' event),
// and when Check again is pressed. It goes away by itself when Docker answers again.
export const DOCKER_EVENT = 'dbcanvas:docker'

export function DockerNotice() {
  const [health, setHealth] = useState(null)
  const [checking, setChecking] = useState(false)

  const load = useCallback(() => {
    api.docker().then(setHealth).catch(() => { /* say nothing when the service cannot say */ })
  }, [])
  usePolling(load, 15000)

  useEffect(() => {
    if (typeof window === 'undefined') return undefined
    window.addEventListener(DOCKER_EVENT, load)
    return () => window.removeEventListener(DOCKER_EVENT, load)
  }, [load])

  const checkNow = () => {
    setChecking(true)
    api.dockerCheck().then(setHealth).catch(() => {}).finally(() => setChecking(false))
  }
  return <DockerDownBanner health={health} checking={checking} onCheck={checkNow} />
}

// DockerDownBanner draws the banner for one answer, or nothing while Docker answers (or before
// the first answer).
export function DockerDownBanner({ health, checking, onCheck }) {
  if (!health || health.up) return null
  const since = sinceLabel(health.since)
  const hint = health.hint ? health.hint.charAt(0).toUpperCase() + health.hint.slice(1) : 'Start Docker'
  return (
    <div role="alert" className="flex shrink-0 items-start gap-2 border-b border-warning/30 bg-warning/10 px-3 py-2 text-xs text-warning">
      <span className="mt-px shrink-0"><Icon.StatusWarn size={14} /></span>
      <span className="min-w-0">
        <strong className="font-semibold">Docker is not running</strong>
        {': '}nothing answers on <span className="font-mono">{health.endpoint}</span>{since && <> since {since}</>}.
        {' '}{hint}. Stacks can be designed meanwhile; deploys, terminals and the file manager need it.
        Nothing about your stacks is lost, and their containers start again with Docker.
      </span>
      {onCheck && (
        <button type="button" onClick={onCheck} disabled={checking}
          className="ml-auto shrink-0 rounded border border-warning/40 px-2 py-0.5 hover:bg-warning/20 disabled:opacity-60">
          {checking ? 'Checking…' : 'Check again'}
        </button>
      )}
    </div>
  )
}

// sinceLabel is when Docker went down: the time today, else the date and time.
function sinceLabel(iso) {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const time = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  return d.toDateString() === new Date().toDateString() ? time : `${d.toLocaleDateString()} ${time}`
}
