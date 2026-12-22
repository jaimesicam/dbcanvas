// connections.js: what a connection is to an application, read from its kind, its place in the
// design and, when it is known, the role the server reports (GET /api/stacks/{id}/live).

// proxyOf is the proxy a connection goes through, '' for none. Its kind can say more: which port of
// it (haproxy-read), that an operator runs it (k8s-proxysql), or which account (k8s-pgbouncer-app).
export const proxyOf = (c) => (/^(?:k8s-)?(proxysql|pgbouncer|haproxy|router)(?:-|$)/.exec(c?.kind || '') || [])[1] || ''

// connKind is how the pickers list a connection: a proxy's port (HAProxy, ProxySQL, PgBouncer,
// MySQL Router), a whole cluster (a replica set, a Valkey cluster), or a node.
export function connKind(c) {
  const k = c?.kind || ''
  if (proxyOf(c)) return 'proxy'
  // A set's members have the set's own kind; their id says they are one node.
  if ((k === 'psmrs' || k === 'valkeycluster' || k === 'valkeysentinel') && String(c.id || '').split('~')[1] !== 'n') return 'cluster'
  return 'node'
}

// isEntry: what an application would connect to. A proxy's read port is one too, for its reads;
// PMM's own databases are for nobody's application.
export const isEntry = (c) => !!c && !c.policy && (!!c.preferred || connKind(c) === 'proxy')

// clusterOf is the cluster a member stands in: members are labelled "cluster · node".
export const clusterOf = (c) => {
  const i = (c.label || '').indexOf(' · ')
  return connKind(c) === 'node' && c.role !== 'instance' && i > 0 ? c.label.slice(0, i) : ''
}

// arrange puts one engine's connections in the order an application meets them: the entry points,
// then the members of each cluster, then the servers that stand alone. A heading is left out when
// there is only one kind to list.
export function arrange(list) {
  const entry = []; const alone = []; const clusters = new Map()
  for (const c of list) {
    const cl = clusterOf(c)
    if (connKind(c) !== 'node' || c.role === 'router' || (c.preferred && cl)) entry.push(c)
    else if (cl) { if (!clusters.has(cl)) clusters.set(cl, []); clusters.get(cl).push(c) }
    else alone.push(c)
  }
  const out = []
  if (entry.length) out.push({ id: 'entry', label: 'Entry points', hint: 'Where an application connects', conns: entry })
  for (const [name, conns] of clusters) out.push({ id: `m-${name}`, label: `Members of ${name}`, hint: 'Each server on its own', conns })
  if (alone.length) out.push({ id: 'alone', label: 'Servers', hint: '', conns: alone })
  if (out.length === 1 && out[0].id === 'alone') out[0].label = ''
  return out
}

// liveRoleOf picks a node's live role. Only a node's own connection has one: a proxy's node is the
// proxy, and an All-in-One node holds several servers.
export const liveRoleOf = (c, roles) => (c && roles && connKind(c) === 'node' && String(c.id).split('~')[1] === 'n' ? ((roles[c.stackId] || {})[c.nodeId] || {}).role || null : null)

const secs = (n) => (n < 10 ? n.toFixed(1).replace(/\.0$/, '') : String(Math.round(n)))

// roleText is a connection's role in a word or two, with how far behind it is.
export function roleText(c, live) {
  if (live && live.down) return { text: 'not answering', title: live.error || 'The database does not answer.', tone: 'text-danger' }
  if (live && live.role && !live.error) {
    const name = live.role === 'standalone' ? '' : live.role
    const access = live.access === 'ro' && !['replica', 'secondary', 'arbiter'].includes(live.role) ? 'read only' : ''
    const lag = live.lagSec != null ? `${secs(live.lagSec)} s behind` : ''
    const bad = (live.problems || [])[0]
    return {
      text: [name, access, lag].filter(Boolean).join(' · '),
      title: [`As the server reports it: ${[live.role, live.access === 'rw' ? 'takes writes' : live.access === 'ro' ? 'refuses writes' : '', live.state].filter(Boolean).join(', ')}.`, bad].filter(Boolean).join(' '),
      tone: bad || (live.lagSec || 0) >= 10 ? 'text-warning' : 'text-muted',
    }
  }
  if (connKind(c) === 'proxy') {
    const k = c.kind || ''
    return { text: /-(read|ro|pool-ro)$/.test(k) || c.role === 'replica' ? 'reads' : proxyOf(c) === 'proxysql' ? 'reads and writes' : 'writes', title: c.note || '', tone: 'text-muted' }
  }
  const r = { member: 'member', replica: 'replica', router: 'router', config: 'config server' }[c.role] || ''
  return { text: r, title: r ? 'From the design. The server’s own role is not known.' : '', tone: 'text-muted' }
}

// tabEdge is the colour at a tab's edge and what it says: what a statement typed there would reach.
export function tabEdge(tab, c, live) {
  if (!c) return null
  if (tab.armed && c.unlockable) return { color: 'var(--danger)', text: 'An internal database with writes armed' }
  if (isEntry(c) && !(connKind(c) === 'node' && live)) return { color: 'var(--primary)', text: 'An entry point: where an application connects' }
  const role = live ? (live.access || (['replica', 'secondary'].includes(live.role) ? 'ro' : live.role === 'primary' ? 'rw' : '')) : c.role === 'replica' ? 'ro' : ''
  if (role === 'ro') return { color: 'var(--accent)', text: 'A reader: it refuses writes' }
  if (role === 'rw') return { color: 'var(--success)', text: 'A writer: it takes writes' }
  return isEntry(c) ? { color: 'var(--primary)', text: 'An entry point: where an application connects' } : null
}
