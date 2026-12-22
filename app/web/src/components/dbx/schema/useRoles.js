// useRoles: the role each server reports now, by stack and node, for the list and the tabs' edges.
import { useEffect, useState } from 'react'
import { request } from '../../../lib/dbxApi.js'
import { usePageVisible } from '../../../lib/usePolling.jsx'

const EVERY = 30000

// The stack of the tab in use is asked every 30 seconds while the page is on screen, the others when
// the connections are read: a role that moved matters where statements are typed.
export function useRoles(conns, stackId) {
  const [roles, setRoles] = useState({})
  const visible = usePageVisible()
  const ids = [...new Set(conns.map((c) => c.stackId))].join(',')
  const read = (id) => request('GET', `/api/stacks/${id}/live`).then((d) => setRoles((r) => ({ ...r, [id]: d.nodes || {} }))).catch(() => {})
  useEffect(() => { if (visible) ids.split(',').filter(Boolean).forEach(read) }, [conns, ids, visible]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!visible || !stackId) return undefined
    const t = setInterval(() => read(stackId), EVERY)
    return () => clearInterval(t)
  }, [visible, stackId])
  return roles
}
