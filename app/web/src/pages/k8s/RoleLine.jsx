import { useEffect, useState } from 'react'
import { fmtDateTime } from '../../lib/time.js'
import { agoText } from '../../lib/k8sBoard.js'

// RoleLine: what a database pod is to its cluster, on its card and in its pane, with the mark of
// the member that takes the writes. Props: { role } (app/k8sroles.go).
//
// role.source says where it was read. A reading taken from the database itself has role.at, and
// the line says how old it is; everything else is what Kubernetes holds, as fresh as the card.
export default function RoleLine({ role }) {
  if (!role?.text) return null
  const read = Date.parse(role.at || '')
  const title = [role.source && `Read from: ${role.source}.`, read && `The database answered at ${fmtDateTime(role.at)}.`].filter(Boolean).join('\n')
  return (
    <div className="flex min-w-0 items-center gap-1.5 text-[11px] text-muted" title={title || undefined}>
      {role.writer && <WriterMark />}
      <span className="min-w-0 truncate">{role.text}</span>
      {read ? <Age at={read} /> : null}
    </div>
  )
}

export function WriterMark() {
  return <span className="shrink-0 rounded bg-primary/15 px-1 text-[10px] font-semibold leading-4 text-primary" title="It takes the writes">writes</span>
}

function Age({ at }) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    setNow(Date.now())
    const t = setInterval(() => setNow(Date.now()), 5000)
    return () => clearInterval(t)
  }, [at])
  return <span className="ml-auto shrink-0 tabular-nums">{`${agoText(now - at)} ago`}</span>
}
