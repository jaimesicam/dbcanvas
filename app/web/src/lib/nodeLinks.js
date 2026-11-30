// nodeWebLinks lists the web UIs a deployed node publishes — the same addresses its
// properties panel links to — for the canvas right-click menu and "Open in VNC Browser". Each is
// { label, url, action }: label names the page ("Webmail"), action is the menu's verb for it
// ("Open webmail") — a menu of "Open" items reads as a list of the same word. The first is the
// node's main page.
//
// The panels build these one by one (VNCManager, PMMManager, SimDashboardLink, …), so
// a node type that gains a web UI there needs a line here too.
const SIMS = ['mclusteradmin', 'supportsim', 'pgvectorsim', 'ledgersim', 'stocksim', 'perfsim', 'pagerpanic', 'clustercadet']

export function nodeWebLinks(type, dep) {
  const cfg = dep?.config || {}
  const host = typeof location !== 'undefined' ? location.hostname : 'localhost'
  const http = (port, path = '/') => (port ? `http://${host}:${port}${path}` : null)
  const out = []
  const add = (label, url, action = `Open ${label}`) => { if (url) out.push({ label, url, action }) }
  switch (type) {
    case 'vnc':
      add('Web desktop', http(cfg.webPort, '/vnc.html'), 'Open the desktop')
      break
    case 'pmm':
    case 'pmm2':
      add('PMM (HTTPS)', cfg.httpsPort ? `https://${host}:${cfg.httpsPort}/` : null, 'Open PMM')
      add('PMM (HTTP)', http(cfg.httpPort), 'Open PMM over HTTP')
      break
    case 'psm':
    case 'psmrs':
    case 'psmdb':
    case 'linuxclient':
      // Big Hole, when installed (app/bighole.go). Always localhost: the app needs a secure
      // context (see BigHoleLink).
      add('Big Hole', cfg.bigHolePort ? `http://localhost:${cfg.bigHolePort}/` : null)
      break
    case 'orchestrator':
      add('Orchestrator', http(cfg.exportPort))
      break
    case 'haproxy':
      add('Stats page', http(cfg.statsPort), 'Open the stats page')
      break
    case 'seaweedfs':
      add('SeaweedFS UI', http(cfg.webPort, '/ui/index.html'), 'Open the SeaweedFS UI')
      break
    case 'repository':
      add('Repository', http(cfg.httpPort), 'Open the repository page')
      break
    case 'intranet':
      add('Webmail', http(cfg.webmailPort), 'Open webmail')
      break
    case 'k3d':
      if (cfg.operator === 'everest') add('OpenEverest', http(cfg.everestHostPort))
      break
    case 'aio':
      for (const r of cfg.instances || []) {
        for (const w of r.web || []) {
          if (w.hostPort > 0) add(`${r.inst} · ${w.label}`, http(w.hostPort, w.path || '/'), `Open ${r.inst} ${w.label}`)
        }
      }
      break
    default:
      if (SIMS.includes(type)) {
        add('Dashboard', http(cfg.httpPort), 'Open the dashboard')
        if (type === 'stocksim') add('Report', http(cfg.httpPort, '/report'), 'Open the report')
      }
  }
  return out
}

// nodeDesktopPages lists the pages a deployed node offers only on the stack network,
// which no host port reaches, so only "Open in VNC Browser" can show them. Each is
// { label, page } where page is what POST /api/browse/desktop takes in place of a url.
export function nodeDesktopPages(type, dep) {
  if (dep?.state !== 'running' || !dep.stackId) return []
  const page = { stackId: dep.stackId, nodeId: dep.nodeId }
  switch (type) {
    case 'keycloak':
      return [{ label: 'Admin console', page }]
    default:
      return []
  }
}
